package reconciler

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/kyma-project/keda-manager/api/v1alpha1"
	"github.com/kyma-project/keda-manager/pkg/addon"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const istioInjectionLabel = "istio-injection"

// ensureNamespace creates the add-on namespace if it is missing and keeps its
// istio-injection label in sync with the add-on's Istio injection setting.
//
// The label is required, not optional: Kyma's Istio sidecar injector only
// injects into a namespace labelled istio-injection=enabled (the per-Deployment
// sidecar.istio.io/inject=true annotation alone does not trigger injection in
// this configuration). Before #1014 the add-on could land in kyma-system, which
// carries injection via other means; now it lives in its own dedicated
// namespace that we create, so we must set the label ourselves or the add-on
// Pods never get a sidecar and cannot join the mesh. When injection is
// disabled we remove the label so the namespace does not force-inject.
func ensureNamespace(ctx context.Context, r *fsm, namespace string, istioInjection bool) error {
	ns := &corev1.Namespace{}
	err := r.Get(ctx, client.ObjectKey{Name: namespace}, ns)
	if apierrors.IsNotFound(err) {
		ns = &corev1.Namespace{
			ObjectMeta: metav1.ObjectMeta{
				Name:   namespace,
				Labels: namespaceInjectionLabels(nil, istioInjection),
			},
		}
		if err := r.Create(ctx, ns); err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("failed to create namespace %s: %w", namespace, err)
		}
		r.log.Infof("created namespace %s (istio-injection=%t)", namespace, istioInjection)
		return nil
	}
	if err != nil {
		return fmt.Errorf("failed to get namespace %s: %w", namespace, err)
	}

	// Namespace exists: reconcile the injection label to the desired state.
	desired := namespaceInjectionLabels(ns.Labels, istioInjection)
	if labelsEqual(ns.Labels, desired) {
		return nil
	}
	ns.Labels = desired
	if err := r.Update(ctx, ns); err != nil {
		return fmt.Errorf("failed to update namespace %s labels: %w", namespace, err)
	}
	r.log.Infof("updated namespace %s istio-injection=%t", namespace, istioInjection)
	return nil
}

// namespaceInjectionLabels returns a copy of base with the istio-injection
// label set to "enabled" when inject is true, or removed when false.
func namespaceInjectionLabels(base map[string]string, inject bool) map[string]string {
	out := map[string]string{}
	for k, v := range base {
		out[k] = v
	}
	if inject {
		out[istioInjectionLabel] = "enabled"
	} else {
		delete(out, istioInjectionLabel)
	}
	return out
}

func labelsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

const (
	istioExcludeInboundPortsAnnotation = "traffic.sidecar.istio.io/excludeInboundPorts"
	istioExcludeInboundPortsValue      = "9090"
	istioSidecarInjectAnnotation       = "sidecar.istio.io/inject"
	kymaModuleLabel                    = "kyma-project.io/module"
	kymaModuleLabelValue               = "keda"

	// interceptorDeploymentName / interceptorContainerName identify the HTTP
	// add-on interceptor-proxy within the fetched upstream manifest.
	interceptorDeploymentName = "keda-add-ons-http-interceptor"
	interceptorContainerName  = "interceptor"
	// directPodRoutingEnvName controls whether the interceptor dials the
	// backend Pod IP directly (add-on 0.16.0 default "true") instead of the
	// ClusterIP Service. Direct Pod routing is incompatible with a STRICT
	// mTLS mesh: dialing a bare Pod IP falls through the interceptor's Istio
	// sidecar to the plaintext PassthroughCluster, which the backend's STRICT
	// sidecar rejects (filter_chain_not_found), returning HTTP 503. When Istio
	// injection is enabled we default it to "false" so traffic goes via the
	// Service and keeps mTLS, but we leave any explicit value in the manifest
	// untouched so an operator can override.
	directPodRoutingEnvName = "KEDA_HTTP_DIRECT_POD_ROUTING"

	httpScaledObjectGroup   = "http.keda.sh"
	httpScaledObjectVersion = "v1alpha1"
	httpScaledObjectKind    = "HTTPScaledObject"

	guardAddonInUseRequeue = 30 * time.Second
	// addonRetryRequeue is how long to wait before retrying the add-on install
	// after a transient failure (API-server 429/503 on namespace ensure, add-on
	// manifest fetch, or migration cleanup). Without a requeue these paths stop
	// with no requeue and the install stalls until an unrelated watch event wakes
	// the controller — which may be minutes away or never.
	addonRetryRequeue = 30 * time.Second
)

var namespaceEnvVars = map[string]struct{}{
	"KEDA_HTTP_SCALER_TARGET_ADMIN_NAMESPACE": {},
	"KEDA_HTTP_OPERATOR_NAMESPACE":            {},
}

func overrideNamespace(objs []unstructured.Unstructured, namespace string, istioInjection bool) {
	for i := range objs {
		obj := &objs[i]
		if obj.GetNamespace() != "" {
			obj.SetNamespace(namespace)
		}
		applyCommonMetadataLabels(obj)
		switch obj.GetKind() {
		case "ClusterRoleBinding", "RoleBinding":
			patchSubjectsNamespace(obj, namespace)
		case "Deployment":
			patchDeploymentEnvNamespace(obj, namespace)
			patchDeploymentPodTemplateLabels(obj)
			if istioInjection {
				patchDeploymentIstioExcludePortsAnnotation(obj)
				patchDeploymentIstioSidecarAnnotation(obj, "true")
				patchInterceptorDirectPodRouting(obj)
			} else {
				patchDeploymentIstioSidecarAnnotation(obj, "false")
			}
		}
	}
}

// applyCommonMetadataLabels stamps the standard Kyma module labels
// (kyma-project.io/module=keda, app.kubernetes.io/part-of=keda-manager,
// app.kubernetes.io/managed-by=keda-manager) on the object's top-level
// metadata so add-on resources (Deployments, Services, etc.) are discoverable
// via the same label selectors as the rest of the Keda module.
func applyCommonMetadataLabels(obj *unstructured.Unstructured) {
	labels := obj.GetLabels()
	if labels == nil {
		labels = map[string]string{}
	}
	obj.SetLabels(setCommonLabels(labels))
}

func patchDeploymentIstioExcludePortsAnnotation(obj *unstructured.Unstructured) {
	annotations, _, _ := unstructured.NestedStringMap(obj.Object, "spec", "template", "metadata", "annotations")
	if annotations == nil {
		annotations = map[string]string{}
	}
	if annotations[istioExcludeInboundPortsAnnotation] == istioExcludeInboundPortsValue {
		return
	}
	annotations[istioExcludeInboundPortsAnnotation] = istioExcludeInboundPortsValue
	_ = unstructured.SetNestedStringMap(obj.Object, annotations, "spec", "template", "metadata", "annotations")
}

func patchDeploymentIstioSidecarAnnotation(obj *unstructured.Unstructured, value string) {
	annotations, _, _ := unstructured.NestedStringMap(obj.Object, "spec", "template", "metadata", "annotations")
	if annotations == nil {
		annotations = map[string]string{}
	}
	if annotations[istioSidecarInjectAnnotation] == value {
		return
	}
	annotations[istioSidecarInjectAnnotation] = value
	_ = unstructured.SetNestedStringMap(obj.Object, annotations, "spec", "template", "metadata", "annotations")
}

// patchInterceptorDirectPodRouting defaults KEDA_HTTP_DIRECT_POD_ROUTING to
// false on the interceptor-proxy container when the add-on runs in an Istio
// mesh, while leaving any explicit setting untouched so operators can override.
// The add-on 0.16.0 interceptor defaults this to true (dial the backend Pod IP
// directly). In a STRICT mTLS mesh that bare-Pod-IP dial bypasses the sidecar's
// mTLS cluster via PassthroughCluster plaintext, which the backend's STRICT
// sidecar rejects (filter_chain_not_found) -> upstream reset -> HTTP 503.
// Routing via the ClusterIP Service keeps the connection on the mTLS path.
// We only inject the env when it is absent; if the fetched manifest already
// carries it (an operator added it), the explicit value wins. No-op for every
// Deployment except the interceptor.
func patchInterceptorDirectPodRouting(obj *unstructured.Unstructured) {
	if obj.GetName() != interceptorDeploymentName {
		return
	}
	containers, found, err := unstructured.NestedSlice(obj.Object, "spec", "template", "spec", "containers")
	if err != nil || !found {
		return
	}
	changed := false
	for ci, rawC := range containers {
		container, ok := rawC.(map[string]interface{})
		if !ok {
			continue
		}
		if name, _ := container["name"].(string); name != interceptorContainerName {
			continue
		}
		envList, _ := container["env"].([]interface{})
		// Respect an explicit value: if the env is already present (set by the
		// operator / manifest), leave it as-is.
		alreadySet := false
		for _, rawE := range envList {
			envVar, ok := rawE.(map[string]interface{})
			if !ok {
				continue
			}
			if n, _ := envVar["name"].(string); n == directPodRoutingEnvName {
				alreadySet = true
				break
			}
		}
		if !alreadySet {
			envList = append(envList, map[string]interface{}{
				"name":  directPodRoutingEnvName,
				"value": "false",
			})
			container["env"] = envList
			containers[ci] = container
			changed = true
		}
	}
	if changed {
		_ = unstructured.SetNestedSlice(obj.Object, containers, "spec", "template", "spec", "containers")
	}
}

// patchDeploymentPodTemplateLabels stamps `kyma-project.io/module=keda` on
// the Deployment's pod template so add-on Pods (interceptor, operator, scaler)
// are discoverable via the standard Kyma module label selector.
func patchDeploymentPodTemplateLabels(obj *unstructured.Unstructured) {
	labels, _, _ := unstructured.NestedStringMap(obj.Object, "spec", "template", "metadata", "labels")
	if labels == nil {
		labels = map[string]string{}
	}
	if labels[kymaModuleLabel] == kymaModuleLabelValue {
		return
	}
	labels[kymaModuleLabel] = kymaModuleLabelValue
	_ = unstructured.SetNestedStringMap(obj.Object, labels, "spec", "template", "metadata", "labels")
}

func patchDeploymentEnvNamespace(obj *unstructured.Unstructured, namespace string) {
	containers, found, err := unstructured.NestedSlice(obj.Object, "spec", "template", "spec", "containers")
	if err != nil || !found {
		return
	}
	changed := false
	for ci, rawC := range containers {
		container, ok := rawC.(map[string]interface{})
		if !ok {
			continue
		}
		envList, ok := container["env"].([]interface{})
		if !ok {
			continue
		}
		for ei, rawE := range envList {
			envVar, ok := rawE.(map[string]interface{})
			if !ok {
				continue
			}
			name, _ := envVar["name"].(string)
			if _, match := namespaceEnvVars[name]; match && envVar["value"] != namespace {
				envVar["value"] = namespace
				// value and valueFrom are mutually exclusive; the add-on 0.16.0
				// manifest sources these namespace vars via valueFrom (downward
				// API), so clear it when we override with a literal namespace.
				delete(envVar, "valueFrom")
				envList[ei] = envVar
				changed = true
			}
		}
		container["env"] = envList
		containers[ci] = container
	}
	if changed {
		_ = unstructured.SetNestedSlice(obj.Object, containers, "spec", "template", "spec", "containers")
	}
}

func patchSubjectsNamespace(obj *unstructured.Unstructured, namespace string) {
	subjects, found, err := unstructured.NestedSlice(obj.Object, "subjects")
	if err != nil || !found {
		return
	}
	changed := false
	for j, raw := range subjects {
		subj, ok := raw.(map[string]interface{})
		if !ok {
			continue
		}
		if kind, _, _ := unstructured.NestedString(subj, "kind"); kind != "ServiceAccount" {
			continue
		}
		if ns, _, _ := unstructured.NestedString(subj, "namespace"); ns != "" && ns != namespace {
			subj["namespace"] = namespace
			subjects[j] = subj
			changed = true
		}
	}
	if changed {
		_ = unstructured.SetNestedSlice(obj.Object, subjects, "subjects")
	}
}

func fetchAddonObjs(r *fsm, version, namespace string, istioInjection bool) ([]unstructured.Unstructured, error) {
	objs, err := addon.FetchResources(r.HTTPClient, version)
	if err != nil {
		return nil, err
	}
	overrideNamespace(objs, namespace, istioInjection)
	objs = append(objs, addon.NetworkPolicies(namespace)...)
	objs = attachIstioAddonResources(objs, namespace, istioInjection)
	return objs, nil
}

func attachIstioAddonResources(objs []unstructured.Unstructured, namespace string, istioInjection bool) []unstructured.Unstructured {
	if istioInjection {
		objs = append(objs, addon.PeerAuthentication(namespace))
	}
	return objs
}

func deletePeerAuthentication(ctx context.Context, r *fsm, namespace string) error {
	obj := addon.PeerAuthentication(namespace)
	err := r.Delete(ctx, &obj)
	if client.IgnoreNotFound(err) == nil || meta.IsNoMatchError(err) {
		return nil
	}
	return err
}

func applyObjects(ctx context.Context, r *fsm, objs []unstructured.Unstructured) error {
	var applyErr error
	for i := range objs {
		if err := r.Apply(ctx, client.ApplyConfigurationFromUnstructured(&objs[i]), client.ForceOwnership, client.FieldOwner("keda-manager")); err != nil {
			r.log.With("err", err).With("name", objs[i].GetName()).Error("addon apply error")
			applyErr = errors.Join(applyErr, err)
		}
	}
	return applyErr
}

func deleteObjects(ctx context.Context, r *fsm, objs []unstructured.Unstructured) error {
	var delErr error
	for i := range objs {
		if err := r.Delete(ctx, &objs[i]); client.IgnoreNotFound(err) != nil {
			r.log.With("err", err).With("name", objs[i].GetName()).Error("addon delete error")
			delErr = errors.Join(delErr, err)
		}
	}
	return delErr
}

func sFnHandleAddon(_ context.Context, _ *fsm, s *systemState) (stateFn, *ctrl.Result, error) {
	cfg := v1alpha1.ReadAddonCfg(&s.instance)
	if !cfg.Enabled {
		return switchState(sFnGuardAddonInUse)
	}
	return switchState(sFnApplyAddon)
}

// httpScaledObjectsInUse returns the number of HTTPScaledObjects on the
// cluster. A missing CRD (NoKindMatchError / IsNotFound) returns (0, nil) —
// there is nothing to block because the type doesn't exist. RBAC / API errors
// are returned to the caller so they can surface a Warning and requeue.
func httpScaledObjectsInUse(ctx context.Context, c client.Client) (int, error) {
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(schema.GroupVersionKind{
		Group:   httpScaledObjectGroup,
		Version: httpScaledObjectVersion,
		Kind:    httpScaledObjectKind + "List",
	})
	if err := c.List(ctx, list); err != nil {
		if meta.IsNoMatchError(err) || apierrors.IsNotFound(err) {
			return 0, nil
		}
		return 0, fmt.Errorf("list HTTPScaledObjects: %w", err)
	}
	return len(list.Items), nil
}

// sFnGuardAddonInUse blocks the disable path of the HTTP add-on while at least
// one HTTPScaledObject exists on the cluster. The user must remove their
// HTTPScaledObjects before the add-on can be uninstalled — otherwise removing
// the CRD would leave orphaned resources of an unknown type.
func sFnGuardAddonInUse(ctx context.Context, r *fsm, s *systemState) (stateFn, *ctrl.Result, error) {
	count, err := httpScaledObjectsInUse(ctx, r.Client)
	if err != nil {
		msg := fmt.Sprintf("Cannot verify HTTPScaledObject usage: %v", err)
		v1alpha1.SetAddonCondition(&s.instance, metav1.ConditionFalse,
			v1alpha1.ConditionReasonAddonInUse, msg)
		s.instance.Status.State = v1alpha1.StateWarning
		return stopWithRequeueAfter(guardAddonInUseRequeue)
	}
	if count == 0 {
		return switchState(sFnDeleteAddon)
	}
	msg := fmt.Sprintf(
		"%d HTTPScaledObject(s) still exist on the cluster; delete them before disabling the HTTP add-on",
		count)
	v1alpha1.SetAddonCondition(&s.instance, metav1.ConditionFalse,
		v1alpha1.ConditionReasonAddonInUse, msg)
	s.instance.Status.State = v1alpha1.StateWarning
	return stopWithRequeueAfter(guardAddonInUseRequeue)
}

// legacyAddonNamespace is the only namespace, besides the current
// DefaultAddonNamespace, the add-on could previously have been installed into
// by default (kyma-system, alongside core KEDA). It is kept in the allowlist
// below purely so that an upgrade from a pre-#1014 install can clean up the old
// resources during migration.
const legacyAddonNamespace = "kyma-system"

// installedNamespaceOrDefault returns the namespace a previously-installed
// add-on should be cleaned up / deleted from, derived from the operator-written
// AnnotationAddonInstalledNamespace.
func installedNamespaceOrDefault(ann map[string]string) string {
	if ann == nil {
		return v1alpha1.DefaultAddonNamespace
	}
	switch ns := ann[v1alpha1.AnnotationAddonInstalledNamespace]; ns {
	case v1alpha1.DefaultAddonNamespace, legacyAddonNamespace:
		return ns
	default:
		return v1alpha1.DefaultAddonNamespace
	}
}

func sFnApplyAddon(ctx context.Context, r *fsm, s *systemState) (stateFn, *ctrl.Result, error) {
	cfg := v1alpha1.ReadAddonCfg(&s.instance)
	version := v1alpha1.DefaultAddonVersion
	targetNS := cfg.EffectiveNamespace()

	ann := s.instance.GetAnnotations()
	prevVersion := ""
	if ann != nil {
		prevVersion = ann[v1alpha1.AnnotationAddonInstalledVersion]
	}
	// prevNS is validated against the allowlist: a stale/forged
	// AnnotationAddonInstalledNamespace must not aim cleanup at an arbitrary
	// namespace (#1014).
	prevNS := installedNamespaceOrDefault(ann)

	if err := ensureNamespace(ctx, r, targetNS, cfg.IstioInjection); err != nil {
		r.log.With("err", err).Error("failed to ensure addon namespace")
		v1alpha1.SetAddonCondition(&s.instance, metav1.ConditionFalse, v1alpha1.ConditionReasonAddonInstallErr, err.Error())
		// Requeue: ensureNamespace does a Get before Create/Update, so a transient
		// API-server error (429/503) must retry, not stall until an external watch
		// event wakes the controller.
		return stopWithRequeueAfter(addonRetryRequeue)
	}

	if prevVersion != "" {
		switch {
		case prevNS != targetNS:
			r.log.Infof("addon namespace changed %s -> %s, removing old resources", prevNS, targetNS)
			if err := cleanupOldAddon(ctx, r, prevVersion, prevNS); err != nil {
				r.log.With("err", err).Error("failed to clean up old addon during namespace migration")
				v1alpha1.SetAddonCondition(&s.instance, metav1.ConditionFalse, v1alpha1.ConditionReasonAddonInstallErr, err.Error())
				// Do not install into the new namespace while old resources linger:
				// requeue so the migration cleanup is retried.
				return stopWithRequeueAfter(addonRetryRequeue)
			}
		case prevVersion != version:
			r.log.Infof("addon version changed %s -> %s, removing old resources", prevVersion, version)
			if err := cleanupOldAddon(ctx, r, prevVersion, targetNS); err != nil {
				r.log.With("err", err).Error("failed to clean up old addon during version upgrade")
				v1alpha1.SetAddonCondition(&s.instance, metav1.ConditionFalse, v1alpha1.ConditionReasonAddonInstallErr, err.Error())
				return stopWithRequeueAfter(addonRetryRequeue)
			}
		}
	}

	r.log.Infof("fetching HTTP add-on resources for version %s", version)
	objs, err := fetchAddonObjs(r, version, targetNS, cfg.IstioInjection)
	if err != nil {
		r.log.With("err", err).Error("failed to fetch addon resources")
		v1alpha1.SetAddonCondition(&s.instance, metav1.ConditionFalse, v1alpha1.ConditionReasonAddonInstallErr, err.Error())
		// Manifest fetch hits GitHub; a transient network/5xx failure must retry.
		return stopWithRequeueAfter(addonRetryRequeue)
	}

	if applyErr := applyObjects(ctx, r, objs); applyErr != nil {
		v1alpha1.SetAddonCondition(&s.instance, metav1.ConditionFalse, v1alpha1.ConditionReasonAddonInstallErr, applyErr.Error())
		return stopWithNoRequeue()
	}

	if !cfg.IstioInjection {
		if err := deletePeerAuthentication(ctx, r, targetNS); err != nil {
			r.log.With("err", err).Error("failed to delete addon PeerAuthentication after disabling Istio injection")
			v1alpha1.SetAddonCondition(&s.instance, metav1.ConditionFalse, v1alpha1.ConditionReasonAddonInstallErr, err.Error())
			return stopWithNoRequeue()
		}
	}

	r.AddonObjs = objs
	v1alpha1.SetAnnotation(&s.instance, v1alpha1.AnnotationAddonInstalledVersion, version)
	v1alpha1.SetAnnotation(&s.instance, v1alpha1.AnnotationAddonInstalledNamespace, targetNS)
	v1alpha1.SetAddonCondition(&s.instance, metav1.ConditionTrue, v1alpha1.ConditionReasonAddonInstalled,
		fmt.Sprintf("HTTP add-on v%s installed in namespace %s", version, targetNS))

	// Save desired status before r.Update, because r.Update overwrites s.instance
	// with the server response which contains the OLD status from the server
	// (status subresource is not updated by a regular Update call).
	desiredStatus := s.instance.Status.DeepCopy()

	// Persist annotations so next reconcile knows the installed version/namespace.
	if err := r.Update(ctx, &s.instance); err != nil {
		r.log.With("err", err).Error("failed to persist addon annotations after install")
	}

	// Restore desired status after Update (server response overwrites in-memory status).
	s.instance.Status = *desiredStatus

	r.log.Infof("HTTP add-on v%s installed in namespace %s", version, targetNS)
	return stopWithNoRequeue()
}

func sFnDeleteAddon(ctx context.Context, r *fsm, s *systemState) (stateFn, *ctrl.Result, error) {
	objs := r.AddonObjs

	ann := s.instance.GetAnnotations()
	lastVersion := ""
	if ann != nil {
		lastVersion = ann[v1alpha1.AnnotationAddonInstalledVersion]
	}
	// lastNS is validated against the allowlist so a forged
	// AnnotationAddonInstalledNamespace cannot aim the by-coordinate delete at
	// an arbitrary namespace (#1014).
	lastNS := installedNamespaceOrDefault(ann)

	if len(objs) == 0 {
		if lastVersion == "" {
			v1alpha1.SetAddonCondition(&s.instance, metav1.ConditionFalse, v1alpha1.ConditionReasonAddonDisabled, "HTTP add-on is disabled")
			return stopWithNoRequeue()
		}
		r.log.Infof("re-fetching manifest for version %s to delete from namespace %s", lastVersion, lastNS)
		var err error
		objs, err = fetchAddonObjs(r, lastVersion, lastNS, false)
		if err != nil {
			r.log.With("err", err).Error("failed to re-fetch addon manifest for deletion")
			v1alpha1.SetAddonCondition(&s.instance, metav1.ConditionFalse, v1alpha1.ConditionReasonAddonDeleted, err.Error())
			return stopWithNoRequeue()
		}
	}

	if delErr := deleteObjects(ctx, r, objs); delErr != nil {
		v1alpha1.SetAddonCondition(&s.instance, metav1.ConditionFalse, v1alpha1.ConditionReasonAddonInstallErr, delErr.Error())
		return stopWithNoRequeue()
	}
	if err := deletePeerAuthentication(ctx, r, lastNS); err != nil {
		v1alpha1.SetAddonCondition(&s.instance, metav1.ConditionFalse, v1alpha1.ConditionReasonAddonInstallErr, err.Error())
		return stopWithNoRequeue()
	}

	r.AddonObjs = nil
	v1alpha1.SetAnnotation(&s.instance, v1alpha1.AnnotationAddonInstalledVersion, "")
	v1alpha1.SetAnnotation(&s.instance, v1alpha1.AnnotationAddonInstalledNamespace, "")
	v1alpha1.SetAddonCondition(&s.instance, metav1.ConditionFalse, v1alpha1.ConditionReasonAddonDeleted, "HTTP add-on removed")

	// Save desired status before r.Update, because r.Update overwrites s.instance
	// with the server response which contains the OLD status from the server
	// (status subresource is not updated by a regular Update call).
	desiredStatus := s.instance.Status.DeepCopy()

	// Persist annotation removal on the CR.
	if err := r.Update(ctx, &s.instance); err != nil {
		r.log.With("err", err).Error("failed to persist addon annotations after delete")
	}

	// Restore desired status after Update (server response overwrites in-memory status).
	s.instance.Status = *desiredStatus

	r.log.Info("HTTP add-on removed")
	return stopWithNoRequeue()
}

// cleanupOldAddon removes the add-on resources recorded at a previous version
// and/or namespace during a migration or upgrade. It returns an error if the
// old manifest cannot be fetched or any resource fails to delete, so the caller
// can surface it on the CR and requeue instead of silently installing the new
// copy while the old resources linger.
func cleanupOldAddon(ctx context.Context, r *fsm, version, namespace string) error {
	objs, err := fetchAddonObjs(r, version, namespace, false)
	if err != nil {
		return fmt.Errorf("fetch old addon manifest for cleanup (v%s, ns %s): %w", version, namespace, err)
	}
	var cleanupErr error
	if err := deleteObjects(ctx, r, objs); err != nil {
		cleanupErr = errors.Join(cleanupErr, err)
	}
	if err := deletePeerAuthentication(ctx, r, namespace); err != nil {
		cleanupErr = errors.Join(cleanupErr, err)
	}
	return cleanupErr
}

func deleteAddonObjs(ctx context.Context, r *fsm) error {
	var delErr error
	namespaces := map[string]struct{}{v1alpha1.DefaultAddonNamespace: {}}
	for _, obj := range r.AddonObjs {
		o := unstructured.Unstructured{}
		o.SetGroupVersionKind(obj.GroupVersionKind())
		o.SetName(obj.GetName())
		o.SetNamespace(obj.GetNamespace())
		if ns := obj.GetNamespace(); ns != "" {
			namespaces[ns] = struct{}{}
		}
		if err := r.Delete(ctx, &o); client.IgnoreNotFound(err) != nil {
			delErr = errors.Join(delErr, err)
		}
	}
	for ns := range namespaces {
		if err := deletePeerAuthentication(ctx, r, ns); err != nil {
			delErr = errors.Join(delErr, err)
		}
	}
	return delErr
}
