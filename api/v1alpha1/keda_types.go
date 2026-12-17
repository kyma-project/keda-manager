/*
Copyright 2022.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package v1alpha1

import (
	"fmt"
	"strings"

	"k8s.io/apimachinery/pkg/api/meta"

	"github.com/kyma-project/keda-manager/pkg/reconciler/api"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type ConditionReason string

type ConditionType string

const (
	StateReady      = "Ready"
	StateError      = "Error"
	StateWarning    = "Warning"
	StateProcessing = "Processing"
	StateDeleting   = "Deleting"

	ServedTrue  = "True"
	ServedFalse = "False"

	ConditionReasonDeploymentUpdateErr      = ConditionReason("KedaDeploymentUpdateErr")
	ConditionReasonNetworkPolicyUpdateErr   = ConditionReason("NetworkPolicyUpdateErr")
	ConditionReasonVerificationErr          = ConditionReason("VerificationErr")
	ConditionReasonVerified                 = ConditionReason("Verified")
	ConditionReasonDeploymentReplicaFailure = ConditionReason("DeploymentReplicaFailure")
	ConditionReasonApplyObjError            = ConditionReason("ApplyObjError")
	ConditionReasonVerification             = ConditionReason("Verification")
	ConditionReasonValidationErr            = ConditionReason("ValidationErr")
	ConditionReasonInitialized              = ConditionReason("Initialized")
	ConditionReasonKedaDuplicated           = ConditionReason("KedaDuplicated")
	ConditionReasonDeletion                 = ConditionReason("Deletion")
	ConditionReasonDeletionErr              = ConditionReason("DeletionErr")
	ConditionReasonDeleted                  = ConditionReason("Deleted")

	ConditionTypeDeploymentFailure = ConditionType("DeploymentFailure")
	ConditionTypeInstalled         = ConditionType("Installed")
	ConditionTypeDeleted           = ConditionType("Deleted")

	CommonLogLevelDebug = LogLevel("debug")
	CommonLogLevelInfo  = LogLevel("info")
	CommonLogLevelError = LogLevel("error")

	LogFormatJSON    = LogFormat("json")
	LogFormatConsole = LogFormat("console") // alias for text

	KymaBootstraperRegistryUrlMutation        = "rt-cfg.kyma-project.io/alter-img-registry"
	KymaBootstraperAddImagePullSecretMutation = "rt-cfg.kyma-project.io/add-img-pull-secret"
	KymaBootstrapperSetFipsMode               = "rt-cfg.kyma-project.io/set-fips-mode"

	TimeEncodingEpoch       = LogTimeEncoding("epoch")
	TimeEncodingMillis      = LogTimeEncoding("millis")
	TimeEncodingNano        = LogTimeEncoding("nano")
	TimeEncodingISO8601     = LogTimeEncoding("iso8601")
	TimeEncodingRFC3339     = LogTimeEncoding("rfc3339")
	TimeEncodingRFC3339Nano = LogTimeEncoding("rfc3339nano")

	Finalizer = "keda-manager.kyma-project.io/deletion-hook"

	zapLogLevel     = "--zap-log-level"
	zapEncoder      = "--zap-encoder"
	zapTimeEncoding = "--zap-time-encoding"

	conditionTypeAddon = "AddonInstalled"

	ConditionReasonAddonInstalled  = "HTTPAddonInstalled"
	ConditionReasonAddonDeleted    = "HTTPAddonDeleted"
	ConditionReasonAddonInstallErr = "HTTPAddonInstallErr"
	ConditionReasonAddonDisabled   = "HTTPAddonDisabled"
	ConditionReasonAddonInUse      = "HTTPAddonInUse"

	AnnotationAddonEnabled        = "keda.kyma-project.io/addon-enabled"
	AnnotationAddonIstioInjection = "keda.kyma-project.io/addon-istio-injection"

	AnnotationAddonInstalledVersion   = "keda.kyma-project.io/addon-installed-version"
	AnnotationAddonInstalledNamespace = "keda.kyma-project.io/addon-installed-namespace"

	// DefaultAddonNamespace is the dedicated, non-configurable namespace the
	// HTTP add-on is always installed into. It is intentionally separate from
	// kyma-system (where core KEDA and keda-manager run) and is NOT derived from
	// any user-supplied annotation: the install namespace used to be selectable
	// via keda.kyma-project.io/addon-namespace, which let a principal with
	// update on the Keda CR aim the operator's cluster-scoped ServiceAccount at
	// any namespace (confused-deputy / privilege escalation, issue #1014). The
	// annotation was removed and the namespace hardcoded here.
	DefaultAddonNamespace = "keda-http-addon-system"
	DefaultAddonVersion   = "0.16.1"
)

// +kubebuilder:validation:Enum=debug;info;error
type LogLevel string

func (l *LogLevel) zero() string {
	return string(CommonLogLevelInfo)
}

func (l *LogLevel) String() string {
	value := l.zero()
	if l != nil {
		value = string(*l)
	}
	return fmt.Sprintf("%s=%s", zapLogLevel, value)
}

func (l *LogLevel) Match(s *string) bool {
	return strings.HasPrefix(*s, zapLogLevel)
}

// +kubebuilder:validation:Enum=json;text;console
type LogFormat string

func (f *LogFormat) zero() string {
	return string(LogFormatConsole)
}

func (f *LogFormat) String() string {
	value := f.zero()
	if f != nil {
		value = string(*f)
	}
	return fmt.Sprintf("%s=%s", zapEncoder, value)
}

func (f *LogFormat) Match(s *string) bool {
	return strings.HasPrefix(*s, zapEncoder)
}

// +kubebuilder:validation:Enum=epoch;millis;nano;iso8601;rfc3339;rfc3339nano
type LogTimeEncoding string

func (e *LogTimeEncoding) zero() string {
	return string(TimeEncodingRFC3339)
}

func (e *LogTimeEncoding) String() string {
	value := e.zero()
	if e != nil {
		value = string(*e)
	}
	return fmt.Sprintf("%s=%s", zapTimeEncoding, value)
}

func (e *LogTimeEncoding) Match(s *string) bool {
	return strings.HasPrefix(*s, zapTimeEncoding)
}

type LoggingCommonCfg struct {
	Level        *LogLevel        `json:"level,omitempty"`
	Format       *LogFormat       `json:"format,omitempty"`
	TimeEncoding *LogTimeEncoding `json:"timeEncoding,omitempty"`
}

func (o *LoggingCommonCfg) list() []api.MatchStringer {
	return []api.MatchStringer{
		o.Level,
		o.Format,
		o.TimeEncoding,
	}
}

func (o *LoggingCommonCfg) UpdateArg(arg *string) {
	for _, cfgProp := range o.list() {
		if !cfgProp.Match(arg) {
			continue
		}
		*arg = cfgProp.String()
	}
}

// AppendMissingArgs returns logging args that are not present in the existing args
func (o *LoggingCommonCfg) AppendMissingArgs(existingArgs []string) []string {
	var missingArgs []string
	for _, cfgProp := range o.list() {
		found := false
		for _, arg := range existingArgs {
			if cfgProp.Match(&arg) {
				found = true
				break
			}
		}
		if !found {
			missingArgs = append(missingArgs, cfgProp.String())
		}
	}
	return missingArgs
}

// Sanitize converts "text" to "console" for the Format field since zap only accepts "console" or "json"
func (o *LoggingCommonCfg) Sanitize() {
	if o.Format != nil && *o.Format == "text" {
		*o.Format = LogFormatConsole
	}
}

type IstioCfg struct {
	EnabledSidecarInjection bool `json:"enabledSidecarInjection,omitempty"`
}

type Istio struct {
	Operator     *IstioCfg `json:"operator,omitempty"`
	MetricServer *IstioCfg `json:"metricServer,omitempty"`
}

type LoggingCfg struct {
	Operator         *LoggingCommonCfg `json:"operator,omitempty"`
	MetricsServer    *LoggingCommonCfg `json:"metricServer,omitempty"`
	AdmissionWebhook *LoggingCommonCfg `json:"admissionWebhook,omitempty"`
}

type Resources struct {
	Operator         *corev1.ResourceRequirements `json:"operator,omitempty"`
	MetricsServer    *corev1.ResourceRequirements `json:"metricServer,omitempty"`
	AdmissionWebhook *corev1.ResourceRequirements `json:"admissionWebhook,omitempty"`
}

type PodAnnotations struct {
	Operator         map[string]string `json:"operator,omitempty"`
	MetricsServer    map[string]string `json:"metricServer,omitempty"`
	AdmissionWebhook map[string]string `json:"admissionWebhook,omitempty"`
}

// KedaSpec defines the desired state of Keda
type KedaSpec struct {
	Istio          *Istio          `json:"istio,omitempty"`
	Logging        *LoggingCfg     `json:"logging,omitempty"`
	Resources      *Resources      `json:"resources,omitempty"`
	Env            EnvVars         `json:"env,omitempty"`
	PodAnnotations *PodAnnotations `json:"podAnnotations,omitempty"`
}

type EnvVars []corev1.EnvVar

var (
	watchNamespace = corev1.EnvVar{
		Name:  "WATCH_NAMESPACE",
		Value: "",
	}
	podName = corev1.EnvVar{
		Name: "POD_NAME",
		ValueFrom: &corev1.EnvVarSource{
			FieldRef: &corev1.ObjectFieldSelector{
				FieldPath: "metadata.name",
			},
		},
	}
	podNamespace = corev1.EnvVar{
		Name: "POD_NAMESPACE",
		ValueFrom: &corev1.EnvVarSource{
			FieldRef: &corev1.ObjectFieldSelector{
				FieldPath: "metadata.namespace",
			},
		},
	}
	operatorName = corev1.EnvVar{
		Name:  "OPERATOR_NAME",
		Value: "keda-operator",
	}
	kedaHTTPdefaultTimeout = corev1.EnvVar{
		Name:  "KEDA_HTTP_DEFAULT_TIMEOUT",
		Value: "3000",
	}
	kedaHTTPMinTLSVersion = corev1.EnvVar{
		Name:  "KEDA_HTTP_MIN_TLS_VERSION",
		Value: "TLS12",
	}
)

func (v *EnvVars) zero() []corev1.EnvVar {
	return []corev1.EnvVar{
		watchNamespace,
		podName,
		podNamespace,
		operatorName,
		kedaHTTPdefaultTimeout,
		kedaHTTPMinTLSVersion,
	}
}

// protected returns the reserved env vars whose value defines the KEDA
// operator's identity and watch scope. Their safe default must always win over
// a user-supplied spec.env entry: these components run in the privileged
// kyma-system namespace, so letting a Keda CR editor override them (for example
// WATCH_NAMESPACE or OPERATOR_NAME) would let an end-user with the
// kyma-keda-edit role re-scope or disrupt the shared operator (CWE-20/CWE-668,
// issue #1038).
//
// Reserved vars NOT listed here (KEDA_HTTP_DEFAULT_TIMEOUT,
// KEDA_HTTP_MIN_TLS_VERSION) stay user-overridable: they are documented tuning
// knobs (docs/user/01-20-configuration.md) with no cross-tenant impact.
func (v *EnvVars) protected() []corev1.EnvVar {
	return []corev1.EnvVar{
		watchNamespace,
		podName,
		podNamespace,
		operatorName,
	}
}

func contains(envs []corev1.EnvVar, e corev1.EnvVar) bool {
	for _, env := range envs {
		if env.Name == e.Name {
			return true
		}
	}
	return false
}

// Sanitize normalizes the env list before it is applied to the KEDA
// deployments. It (1) drops any user-supplied entry whose name is a protected
// reserved var so the safe default always wins, and collapses duplicate names
// to their first occurrence, then (2) appends the reserved defaults that are
// still missing. Non-protected reserved vars and all other user entries are
// preserved, so documented overrides keep working. Every name appears exactly
// once in the result.
func (v *EnvVars) Sanitize() {
	if v == nil {
		return
	}

	// (1) Keep the first occurrence of each non-protected name. Protected names
	// are dropped entirely so their safe default (re-added in step 2) wins;
	// duplicate names collapse to the first entry so the result never carries a
	// name twice (a Deployment env list must have unique names).
	protected := v.protected()
	kept := make(EnvVars, 0, len(*v))
	for _, env := range *v {
		if contains(protected, env) {
			continue
		}
		if contains(kept, env) {
			continue
		}
		kept = append(kept, env)
	}

	// (2) Append the reserved defaults that are not already present. Protected
	// ones were just stripped, so their default is re-added here; non-protected
	// defaults are only added when the user did not already supply them, which
	// preserves documented user overrides.
	var required []corev1.EnvVar
	for _, env := range v.zero() {
		if !contains(kept, env) {
			required = append(required, env)
		}
	}

	*v = append(kept, required...)
}

//+kubebuilder:object:root=true
//+kubebuilder:subresource:status
//+kubebuilder:resource:categories={kyma-modules,kyma-keda}
//+kubebuilder:printcolumn:name="generation",type="integer",JSONPath=".metadata.generation"
//+kubebuilder:printcolumn:name="age",type="date",JSONPath=".metadata.creationTimestamp"
//+kubebuilder:printcolumn:name="state",type="string",JSONPath=".status.state"

// Keda is the Schema for the kedas API
type Keda struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata"`

	Spec   KedaSpec `json:"spec"`
	Status Status   `json:"status,omitempty"`
}

func (k *Keda) RemoveCondition(c ConditionType) {
	_ = meta.RemoveStatusCondition(&k.Status.Conditions, string(c))
}

func (k *Keda) UpdateStateReplicaFailure(c ConditionType, r ConditionReason, msg string) {
	k.Status.State = StateError
	condition := metav1.Condition{
		Type:               string(c),
		Status:             "True",
		LastTransitionTime: metav1.Now(),
		Reason:             string(r),
		Message:            msg,
	}
	meta.SetStatusCondition(&k.Status.Conditions, condition)
}

func (k *Keda) UpdateStateFromErr(c ConditionType, r ConditionReason, err error) {
	k.Status.State = StateError
	condition := metav1.Condition{
		Type:               string(c),
		Status:             "False",
		LastTransitionTime: metav1.Now(),
		Reason:             string(r),
		Message:            err.Error(),
	}
	meta.SetStatusCondition(&k.Status.Conditions, condition)
}

func (k *Keda) UpdateStateFromWarning(c ConditionType, r ConditionReason, err error) {
	k.Status.State = StateWarning
	condition := metav1.Condition{
		Type:               string(c),
		Status:             "False",
		LastTransitionTime: metav1.Now(),
		Reason:             string(r),
		Message:            err.Error(),
	}
	meta.SetStatusCondition(&k.Status.Conditions, condition)
}

func (k *Keda) UpdateStateReady(c ConditionType, r ConditionReason, msg string) {
	k.Status.State = StateReady
	condition := metav1.Condition{
		Type:               string(c),
		Status:             "True",
		LastTransitionTime: metav1.Now(),
		Reason:             string(r),
		Message:            msg,
	}
	meta.SetStatusCondition(&k.Status.Conditions, condition)
}

func (k *Keda) UpdateStateProcessing(c ConditionType, r ConditionReason, msg string) {
	k.Status.State = StateProcessing
	condition := metav1.Condition{
		Type:               string(c),
		Status:             "Unknown",
		LastTransitionTime: metav1.Now(),
		Reason:             string(r),
		Message:            msg,
	}
	meta.SetStatusCondition(&k.Status.Conditions, condition)
}

func (k *Keda) UpdateStateDeletion(c ConditionType, r ConditionReason, msg string) {
	k.Status.State = StateDeleting
	condition := metav1.Condition{
		Type:               string(c),
		Status:             "Unknown",
		LastTransitionTime: metav1.Now(),
		Reason:             string(r),
		Message:            msg,
	}
	meta.SetStatusCondition(&k.Status.Conditions, condition)
}

func (k *Keda) UpdateStateDeletionTrue(c ConditionType, r ConditionReason, msg string) {
	k.Status.State = StateDeleting
	condition := metav1.Condition{
		Type:               string(c),
		Status:             "True",
		LastTransitionTime: metav1.Now(),
		Reason:             string(r),
		Message:            msg,
	}
	meta.SetStatusCondition(&k.Status.Conditions, condition)
}

func (k *Keda) UpdateServed(served string) {
	k.Status.Served = served
}

func (k *Keda) IsServedEmpty() bool {
	return k.Status.Served == ""
}

type Status struct {
	State       string             `json:"state"`
	Served      string             `json:"served"`
	KedaVersion string             `json:"kedaVersion,omitempty"`
	Conditions  []metav1.Condition `json:"conditions,omitempty"`
}

//+kubebuilder:object:root=true

// KedaList contains a list of Keda
type KedaList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata"`
	Items           []Keda `json:"items"`
}

// SetAddonCondition sets an addon-specific condition on the Keda CR status.
func SetAddonCondition(instance *Keda, status metav1.ConditionStatus, reason, msg string) {
	condition := metav1.Condition{
		Type:               conditionTypeAddon,
		Status:             status,
		LastTransitionTime: metav1.Now(),
		Reason:             reason,
		Message:            msg,
	}
	meta.SetStatusCondition(&instance.Status.Conditions, condition)
}

// AddonCfg holds the addon configuration read from the Keda CR annotations.
// The install namespace is intentionally NOT part of this struct: it is fixed
// to DefaultAddonNamespace and must never be derived from user input (#1014).
type AddonCfg struct {
	Enabled        bool
	IstioInjection bool
}

// EffectiveNamespace returns the namespace the HTTP add-on is installed into.
// It is always DefaultAddonNamespace; the value is hardcoded and cannot be
// influenced by any annotation on the Keda CR (#1014).
func (a AddonCfg) EffectiveNamespace() string {
	return DefaultAddonNamespace
}

func ReadAddonCfg(instance *Keda) AddonCfg {
	ann := instance.GetAnnotations()
	if ann == nil {
		return AddonCfg{}
	}
	return AddonCfg{
		Enabled:        strings.EqualFold(ann[AnnotationAddonEnabled], "true"),
		IstioInjection: strings.EqualFold(ann[AnnotationAddonIstioInjection], "true"),
	}
}

// SetAnnotation updates (or removes when value is empty) an annotation on the Keda CR in-memory.
func SetAnnotation(instance *Keda, key, value string) {
	ann := instance.GetAnnotations()
	if ann == nil {
		ann = map[string]string{}
	}
	if value == "" {
		delete(ann, key)
	} else {
		ann[key] = value
	}
	instance.SetAnnotations(ann)
}
