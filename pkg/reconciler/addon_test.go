package reconciler

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kyma-project/keda-manager/api/v1alpha1"
	"github.com/kyma-project/keda-manager/pkg/addon"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	apiruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func TestReadAddonCfg(t *testing.T) {
	tests := []struct {
		name        string
		annotations map[string]string
		want        v1alpha1.AddonCfg
	}{
		{"nil annotations", nil, v1alpha1.AddonCfg{}},
		{"empty annotations", map[string]string{}, v1alpha1.AddonCfg{}},
		{
			"enabled",
			map[string]string{
				v1alpha1.AnnotationAddonEnabled: "true",
			},
			v1alpha1.AddonCfg{Enabled: true},
		},
		{
			"addon-namespace annotation is ignored",
			map[string]string{
				v1alpha1.AnnotationAddonEnabled:        "true",
				"keda.kyma-project.io/addon-namespace": "attacker-ns",
			},
			v1alpha1.AddonCfg{Enabled: true},
		},
		{
			"enabled case insensitive",
			map[string]string{v1alpha1.AnnotationAddonEnabled: "True"},
			v1alpha1.AddonCfg{Enabled: true},
		},
		{
			"disabled explicitly",
			map[string]string{v1alpha1.AnnotationAddonEnabled: "false"},
			v1alpha1.AddonCfg{Enabled: false},
		},
		{
			"istio injection enabled",
			map[string]string{
				v1alpha1.AnnotationAddonEnabled:        "true",
				v1alpha1.AnnotationAddonIstioInjection: "true",
			},
			v1alpha1.AddonCfg{Enabled: true, IstioInjection: true},
		},
		{
			"istio injection disabled explicitly",
			map[string]string{
				v1alpha1.AnnotationAddonEnabled:        "true",
				v1alpha1.AnnotationAddonIstioInjection: "false",
			},
			v1alpha1.AddonCfg{Enabled: true, IstioInjection: false},
		},
		{
			"istio injection absent defaults to false",
			map[string]string{
				v1alpha1.AnnotationAddonEnabled: "true",
			},
			v1alpha1.AddonCfg{Enabled: true, IstioInjection: false},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			instance := &v1alpha1.Keda{ObjectMeta: metav1.ObjectMeta{Annotations: tt.annotations}}
			require.Equal(t, tt.want, v1alpha1.ReadAddonCfg(instance))
		})
	}
}

func TestEffectiveNamespace(t *testing.T) {
	t.Run("always returns the hardcoded dedicated namespace", func(t *testing.T) {
		require.Equal(t, "keda-http-addon-system", v1alpha1.DefaultAddonNamespace)
		require.Equal(t, v1alpha1.DefaultAddonNamespace, v1alpha1.AddonCfg{}.EffectiveNamespace())
		require.Equal(t, v1alpha1.DefaultAddonNamespace, v1alpha1.AddonCfg{Enabled: true}.EffectiveNamespace())
	})
}

func TestSetAnnotation(t *testing.T) {
	t.Run("set on nil annotations", func(t *testing.T) {
		instance := &v1alpha1.Keda{}
		v1alpha1.SetAnnotation(instance, "key", "value")
		require.Equal(t, "value", instance.GetAnnotations()["key"])
	})
	t.Run("update existing", func(t *testing.T) {
		instance := &v1alpha1.Keda{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{"key": "old"}}}
		v1alpha1.SetAnnotation(instance, "key", "new")
		require.Equal(t, "new", instance.GetAnnotations()["key"])
	})
	t.Run("delete when empty value", func(t *testing.T) {
		instance := &v1alpha1.Keda{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{"key": "val"}}}
		v1alpha1.SetAnnotation(instance, "key", "")
		_, exists := instance.GetAnnotations()["key"]
		require.False(t, exists)
	})
}

func TestOverrideNamespace(t *testing.T) {
	t.Run("sets namespace on namespaced resources", func(t *testing.T) {
		objs := []unstructured.Unstructured{{Object: map[string]interface{}{
			"apiVersion": "v1", "kind": "Service",
			"metadata": map[string]interface{}{"name": "svc", "namespace": "old-ns"},
		}}}
		overrideNamespace(objs, "new-ns", false)
		require.Equal(t, "new-ns", objs[0].GetNamespace())
		// Top-level Service metadata gets the standard Kyma module labels.
		labels := objs[0].GetLabels()
		require.Equal(t, kymaModuleLabelValue, labels[kymaModuleLabel])
		require.Equal(t, "keda-manager", labels["app.kubernetes.io/part-of"])
		require.Equal(t, "keda-manager", labels["app.kubernetes.io/managed-by"])
	})
	t.Run("skips cluster-scoped resources", func(t *testing.T) {
		objs := []unstructured.Unstructured{{Object: map[string]interface{}{
			"apiVersion": "rbac.authorization.k8s.io/v1", "kind": "ClusterRole",
			"metadata": map[string]interface{}{"name": "cr"},
		}}}
		overrideNamespace(objs, "new-ns", false)
		require.Empty(t, objs[0].GetNamespace())
		// Cluster-scoped resources still get the standard module labels.
		require.Equal(t, kymaModuleLabelValue, objs[0].GetLabels()[kymaModuleLabel])
	})
	t.Run("patches ClusterRoleBinding subjects", func(t *testing.T) {
		objs := []unstructured.Unstructured{{Object: map[string]interface{}{
			"apiVersion": "rbac.authorization.k8s.io/v1", "kind": "ClusterRoleBinding",
			"metadata": map[string]interface{}{"name": "crb"},
			"subjects": []interface{}{
				map[string]interface{}{"kind": "ServiceAccount", "name": "sa", "namespace": "old-ns"},
			},
		}}}
		overrideNamespace(objs, "new-ns", false)
		subjects, _, _ := unstructured.NestedSlice(objs[0].Object, "subjects")
		require.Equal(t, "new-ns", subjects[0].(map[string]interface{})["namespace"])
	})
	t.Run("patches Deployment env vars and istio when enabled", func(t *testing.T) {
		objs := []unstructured.Unstructured{{Object: map[string]interface{}{
			"apiVersion": "apps/v1", "kind": "Deployment",
			"metadata": map[string]interface{}{"name": "dep", "namespace": "old-ns"},
			"spec": map[string]interface{}{"template": map[string]interface{}{
				"metadata": map[string]interface{}{},
				"spec": map[string]interface{}{"containers": []interface{}{
					map[string]interface{}{"name": "c1", "env": []interface{}{
						map[string]interface{}{"name": "KEDA_HTTP_OPERATOR_NAMESPACE", "value": "old-ns"},
						map[string]interface{}{"name": "OTHER", "value": "keep"},
					}},
				}},
			}},
		}}}
		overrideNamespace(objs, "new-ns", true)

		containers, _, _ := unstructured.NestedSlice(objs[0].Object, "spec", "template", "spec", "containers")
		envList := containers[0].(map[string]interface{})["env"].([]interface{})
		require.Equal(t, "new-ns", envList[0].(map[string]interface{})["value"])
		require.Equal(t, "keep", envList[1].(map[string]interface{})["value"])

		ann, _, _ := unstructured.NestedStringMap(objs[0].Object, "spec", "template", "metadata", "annotations")
		require.Equal(t, "9090", ann[istioExcludeInboundPortsAnnotation])
		require.Equal(t, "true", ann[istioSidecarInjectAnnotation])

		// Top-level Deployment metadata gets the standard module labels.
		topLabels := objs[0].GetLabels()
		require.Equal(t, kymaModuleLabelValue, topLabels[kymaModuleLabel])
		require.Equal(t, "keda-manager", topLabels["app.kubernetes.io/part-of"])
		require.Equal(t, "keda-manager", topLabels["app.kubernetes.io/managed-by"])

		// Pod template gets only the Kyma module label — we must not overwrite
		// upstream selector keys like app.kubernetes.io/part-of on the template.
		podLabels, _, _ := unstructured.NestedStringMap(objs[0].Object, "spec", "template", "metadata", "labels")
		require.Equal(t, kymaModuleLabelValue, podLabels[kymaModuleLabel])
		require.NotContains(t, podLabels, "app.kubernetes.io/part-of")
		require.NotContains(t, podLabels, "app.kubernetes.io/managed-by")
	})
	t.Run("sets sidecar inject false annotation when istio disabled", func(t *testing.T) {
		objs := []unstructured.Unstructured{{Object: map[string]interface{}{
			"apiVersion": "apps/v1", "kind": "Deployment",
			"metadata": map[string]interface{}{"name": "dep", "namespace": "old-ns"},
			"spec": map[string]interface{}{"template": map[string]interface{}{
				"metadata": map[string]interface{}{},
				"spec": map[string]interface{}{"containers": []interface{}{
					map[string]interface{}{"name": "c1", "env": []interface{}{
						map[string]interface{}{"name": "KEDA_HTTP_OPERATOR_NAMESPACE", "value": "old-ns"},
					}},
				}},
			}},
		}}}
		overrideNamespace(objs, "new-ns", false)

		containers, _, _ := unstructured.NestedSlice(objs[0].Object, "spec", "template", "spec", "containers")
		envList := containers[0].(map[string]interface{})["env"].([]interface{})
		require.Equal(t, "new-ns", envList[0].(map[string]interface{})["value"])

		ann, _, _ := unstructured.NestedStringMap(objs[0].Object, "spec", "template", "metadata", "annotations")
		require.Empty(t, ann[istioExcludeInboundPortsAnnotation])
		require.Equal(t, "false", ann[istioSidecarInjectAnnotation])

		// Module label lands on top-level (full set) and on pod template (only kyma-project.io/module).
		require.Equal(t, kymaModuleLabelValue, objs[0].GetLabels()[kymaModuleLabel])
		podLabels, _, _ := unstructured.NestedStringMap(objs[0].Object, "spec", "template", "metadata", "labels")
		require.Equal(t, kymaModuleLabelValue, podLabels[kymaModuleLabel])
		require.NotContains(t, podLabels, "app.kubernetes.io/part-of")
		require.NotContains(t, podLabels, "app.kubernetes.io/managed-by")
	})
}

func TestPatchDeploymentIstioExcludePortsAnnotation(t *testing.T) {
	t.Run("adds annotation when missing", func(t *testing.T) {
		obj := &unstructured.Unstructured{Object: map[string]interface{}{
			"apiVersion": "apps/v1", "kind": "Deployment",
			"metadata": map[string]interface{}{"name": "dep"},
			"spec":     map[string]interface{}{"template": map[string]interface{}{"metadata": map[string]interface{}{}}},
		}}
		patchDeploymentIstioExcludePortsAnnotation(obj)
		ann, _, _ := unstructured.NestedStringMap(obj.Object, "spec", "template", "metadata", "annotations")
		require.Equal(t, istioExcludeInboundPortsValue, ann[istioExcludeInboundPortsAnnotation])
	})
	t.Run("no-op when already set", func(t *testing.T) {
		obj := &unstructured.Unstructured{Object: map[string]interface{}{
			"apiVersion": "apps/v1", "kind": "Deployment",
			"metadata": map[string]interface{}{"name": "dep"},
			"spec": map[string]interface{}{"template": map[string]interface{}{"metadata": map[string]interface{}{
				"annotations": map[string]interface{}{istioExcludeInboundPortsAnnotation: istioExcludeInboundPortsValue},
			}}},
		}}
		patchDeploymentIstioExcludePortsAnnotation(obj)
		ann, _, _ := unstructured.NestedStringMap(obj.Object, "spec", "template", "metadata", "annotations")
		require.Equal(t, istioExcludeInboundPortsValue, ann[istioExcludeInboundPortsAnnotation])
	})
}

func TestPatchDeploymentIstioSidecarAnnotation(t *testing.T) {
	t.Run("adds true annotation when missing", func(t *testing.T) {
		obj := &unstructured.Unstructured{Object: map[string]interface{}{
			"apiVersion": "apps/v1", "kind": "Deployment",
			"metadata": map[string]interface{}{"name": "dep"},
			"spec":     map[string]interface{}{"template": map[string]interface{}{"metadata": map[string]interface{}{}}},
		}}
		patchDeploymentIstioSidecarAnnotation(obj, "true")
		ann, _, _ := unstructured.NestedStringMap(obj.Object, "spec", "template", "metadata", "annotations")
		require.Equal(t, "true", ann[istioSidecarInjectAnnotation])
	})
	t.Run("adds false annotation when missing", func(t *testing.T) {
		obj := &unstructured.Unstructured{Object: map[string]interface{}{
			"apiVersion": "apps/v1", "kind": "Deployment",
			"metadata": map[string]interface{}{"name": "dep"},
			"spec":     map[string]interface{}{"template": map[string]interface{}{"metadata": map[string]interface{}{}}},
		}}
		patchDeploymentIstioSidecarAnnotation(obj, "false")
		ann, _, _ := unstructured.NestedStringMap(obj.Object, "spec", "template", "metadata", "annotations")
		require.Equal(t, "false", ann[istioSidecarInjectAnnotation])
	})
	t.Run("no-op when already set to same value", func(t *testing.T) {
		obj := &unstructured.Unstructured{Object: map[string]interface{}{
			"apiVersion": "apps/v1", "kind": "Deployment",
			"metadata": map[string]interface{}{"name": "dep"},
			"spec": map[string]interface{}{"template": map[string]interface{}{"metadata": map[string]interface{}{
				"annotations": map[string]interface{}{istioSidecarInjectAnnotation: "true"},
			}}},
		}}
		patchDeploymentIstioSidecarAnnotation(obj, "true")
		ann, _, _ := unstructured.NestedStringMap(obj.Object, "spec", "template", "metadata", "annotations")
		require.Equal(t, "true", ann[istioSidecarInjectAnnotation])
	})
	t.Run("overwrites true with false", func(t *testing.T) {
		obj := &unstructured.Unstructured{Object: map[string]interface{}{
			"apiVersion": "apps/v1", "kind": "Deployment",
			"metadata": map[string]interface{}{"name": "dep"},
			"spec": map[string]interface{}{"template": map[string]interface{}{"metadata": map[string]interface{}{
				"annotations": map[string]interface{}{istioSidecarInjectAnnotation: "true"},
			}}},
		}}
		patchDeploymentIstioSidecarAnnotation(obj, "false")
		ann, _, _ := unstructured.NestedStringMap(obj.Object, "spec", "template", "metadata", "annotations")
		require.Equal(t, "false", ann[istioSidecarInjectAnnotation])
	})
	t.Run("preserves existing annotations", func(t *testing.T) {
		obj := &unstructured.Unstructured{Object: map[string]interface{}{
			"apiVersion": "apps/v1", "kind": "Deployment",
			"metadata": map[string]interface{}{"name": "dep"},
			"spec": map[string]interface{}{"template": map[string]interface{}{"metadata": map[string]interface{}{
				"annotations": map[string]interface{}{"existing": "value"},
			}}},
		}}
		patchDeploymentIstioSidecarAnnotation(obj, "false")
		ann, _, _ := unstructured.NestedStringMap(obj.Object, "spec", "template", "metadata", "annotations")
		require.Equal(t, "false", ann[istioSidecarInjectAnnotation])
		require.Equal(t, "value", ann["existing"])
	})
}

// interceptorEnv returns the KEDA_HTTP_DIRECT_POD_ROUTING env var on the
// interceptor container of a Deployment unstructured object, or nil if absent.
func interceptorEnv(t *testing.T, obj *unstructured.Unstructured) map[string]interface{} {
	t.Helper()
	containers, _, _ := unstructured.NestedSlice(obj.Object, "spec", "template", "spec", "containers")
	for _, rawC := range containers {
		c, ok := rawC.(map[string]interface{})
		if !ok {
			continue
		}
		if name, _ := c["name"].(string); name != interceptorContainerName {
			continue
		}
		envList, _ := c["env"].([]interface{})
		for _, rawE := range envList {
			e, ok := rawE.(map[string]interface{})
			if !ok {
				continue
			}
			if n, _ := e["name"].(string); n == directPodRoutingEnvName {
				return e
			}
		}
	}
	return nil
}

func interceptorDeployment(containerEnv []interface{}) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "apps/v1", "kind": "Deployment",
		"metadata": map[string]interface{}{"name": interceptorDeploymentName},
		"spec": map[string]interface{}{"template": map[string]interface{}{"spec": map[string]interface{}{
			"containers": []interface{}{
				map[string]interface{}{
					"name": interceptorContainerName,
					"env":  containerEnv,
				},
			},
		}}},
	}}
}

func TestPatchInterceptorDirectPodRouting(t *testing.T) {
	t.Run("adds env false when absent (0.16.0 shape: no explicit env)", func(t *testing.T) {
		obj := interceptorDeployment([]interface{}{
			map[string]interface{}{"name": "KEDA_HTTP_PROXY_PORT", "value": "8080"},
		})
		patchInterceptorDirectPodRouting(obj)
		e := interceptorEnv(t, obj)
		require.NotNil(t, e, "env must be injected")
		require.Equal(t, "false", e["value"])
		require.NotContains(t, e, "valueFrom")
	})
	t.Run("adds env false when container has no env list at all", func(t *testing.T) {
		obj := interceptorDeployment(nil)
		patchInterceptorDirectPodRouting(obj)
		e := interceptorEnv(t, obj)
		require.NotNil(t, e)
		require.Equal(t, "false", e["value"])
	})
	t.Run("preserves explicit user value (true) — default false but overridable", func(t *testing.T) {
		obj := interceptorDeployment([]interface{}{
			map[string]interface{}{"name": directPodRoutingEnvName, "value": "true"},
		})
		patchInterceptorDirectPodRouting(obj)
		e := interceptorEnv(t, obj)
		require.NotNil(t, e)
		require.Equal(t, "true", e["value"], "an explicit user value must win over the default false")
	})
	t.Run("preserves explicit valueFrom — leaves operator override untouched", func(t *testing.T) {
		obj := interceptorDeployment([]interface{}{
			map[string]interface{}{
				"name":      directPodRoutingEnvName,
				"valueFrom": map[string]interface{}{"configMapKeyRef": map[string]interface{}{"name": "x", "key": "y"}},
			},
		})
		patchInterceptorDirectPodRouting(obj)
		e := interceptorEnv(t, obj)
		require.NotNil(t, e)
		require.Contains(t, e, "valueFrom", "explicit valueFrom override must be left in place")
		require.NotContains(t, e, "value", "we must not inject a literal value over an explicit valueFrom")
	})
	t.Run("no-op on non-interceptor Deployment", func(t *testing.T) {
		obj := &unstructured.Unstructured{Object: map[string]interface{}{
			"apiVersion": "apps/v1", "kind": "Deployment",
			"metadata": map[string]interface{}{"name": "keda-add-ons-http-operator"},
			"spec": map[string]interface{}{"template": map[string]interface{}{"spec": map[string]interface{}{
				"containers": []interface{}{
					map[string]interface{}{"name": "operator", "env": []interface{}{}},
				},
			}}},
		}}
		patchInterceptorDirectPodRouting(obj)
		containers, _, _ := unstructured.NestedSlice(obj.Object, "spec", "template", "spec", "containers")
		c := containers[0].(map[string]interface{})
		envList, _ := c["env"].([]interface{})
		require.Empty(t, envList, "operator Deployment must not be patched")
	})
	t.Run("only injected in istio mode via overrideNamespace", func(t *testing.T) {
		// Real 0.16.0 interceptor shape: no explicit KEDA_HTTP_DIRECT_POD_ROUTING
		// env (the add-on default comes from envDefault:"true" in-process).
		mk := func() []unstructured.Unstructured {
			return []unstructured.Unstructured{*interceptorDeployment([]interface{}{
				map[string]interface{}{"name": "KEDA_HTTP_PROXY_PORT", "value": "8080"},
			})}
		}
		// istioInjection=false: env left absent (add-on keeps its own default)
		off := mk()
		overrideNamespace(off, "ns", false)
		require.Nil(t, interceptorEnv(t, &off[0]),
			"must NOT inject the env outside istio mode")
		// istioInjection=true: env injected false
		on := mk()
		overrideNamespace(on, "ns", true)
		eon := interceptorEnv(t, &on[0])
		require.NotNil(t, eon, "must inject the env in istio mode")
		require.Equal(t, "false", eon["value"], "must default false in istio mode")
	})
	t.Run("explicit value survives istio mode via overrideNamespace", func(t *testing.T) {
		// If an operator pins the env to true, istio mode must respect it.
		objs := []unstructured.Unstructured{*interceptorDeployment([]interface{}{
			map[string]interface{}{"name": directPodRoutingEnvName, "value": "true"},
		})}
		overrideNamespace(objs, "ns", true)
		e := interceptorEnv(t, &objs[0])
		require.NotNil(t, e)
		require.Equal(t, "true", e["value"], "explicit override must survive istio mode")
	})
}

func TestPatchDeploymentPodTemplateLabels(t *testing.T) {
	t.Run("adds kyma module label when missing", func(t *testing.T) {
		obj := &unstructured.Unstructured{Object: map[string]interface{}{
			"apiVersion": "apps/v1", "kind": "Deployment",
			"metadata": map[string]interface{}{"name": "dep"},
			"spec":     map[string]interface{}{"template": map[string]interface{}{"metadata": map[string]interface{}{}}},
		}}
		patchDeploymentPodTemplateLabels(obj)
		labels, _, _ := unstructured.NestedStringMap(obj.Object, "spec", "template", "metadata", "labels")
		require.Equal(t, kymaModuleLabelValue, labels[kymaModuleLabel])
		// Pod template MUST NOT receive the part-of/managed-by labels — those
		// would overwrite immutable selector keys on upstream Deployments.
		require.NotContains(t, labels, "app.kubernetes.io/part-of")
		require.NotContains(t, labels, "app.kubernetes.io/managed-by")
	})
	t.Run("no-op when already set", func(t *testing.T) {
		obj := &unstructured.Unstructured{Object: map[string]interface{}{
			"apiVersion": "apps/v1", "kind": "Deployment",
			"metadata": map[string]interface{}{"name": "dep"},
			"spec": map[string]interface{}{"template": map[string]interface{}{"metadata": map[string]interface{}{
				"labels": map[string]interface{}{
					kymaModuleLabel: kymaModuleLabelValue,
				},
			}}},
		}}
		patchDeploymentPodTemplateLabels(obj)
		labels, _, _ := unstructured.NestedStringMap(obj.Object, "spec", "template", "metadata", "labels")
		require.Equal(t, kymaModuleLabelValue, labels[kymaModuleLabel])
	})
	t.Run("preserves existing labels and does not touch part-of", func(t *testing.T) {
		obj := &unstructured.Unstructured{Object: map[string]interface{}{
			"apiVersion": "apps/v1", "kind": "Deployment",
			"metadata": map[string]interface{}{"name": "dep"},
			"spec": map[string]interface{}{"template": map[string]interface{}{"metadata": map[string]interface{}{
				"labels": map[string]interface{}{
					"app":                       "interceptor",
					"app.kubernetes.io/part-of": "keda",
				},
			}}},
		}}
		patchDeploymentPodTemplateLabels(obj)
		labels, _, _ := unstructured.NestedStringMap(obj.Object, "spec", "template", "metadata", "labels")
		require.Equal(t, kymaModuleLabelValue, labels[kymaModuleLabel])
		require.Equal(t, "interceptor", labels["app"])
		// Critically, part-of stays at the upstream value, NOT "keda-manager".
		require.Equal(t, "keda", labels["app.kubernetes.io/part-of"])
	})
	t.Run("template.labels stays consistent with upstream selector.matchLabels", func(t *testing.T) {
		// Regression for the http-add-on Deployment: spec.selector.matchLabels
		// is immutable and includes app.kubernetes.io/part-of: keda. The
		// API server rejects the apply if our patch changes template.labels
		// in a way that breaks selector == template invariant.
		obj := &unstructured.Unstructured{Object: map[string]interface{}{
			"apiVersion": "apps/v1", "kind": "Deployment",
			"metadata": map[string]interface{}{"name": "keda-add-ons-http-operator"},
			"spec": map[string]interface{}{
				"selector": map[string]interface{}{
					"matchLabels": map[string]interface{}{
						"app.kubernetes.io/component": "add-on",
						"app.kubernetes.io/instance":  "operator",
						"app.kubernetes.io/name":      "http",
						"app.kubernetes.io/part-of":   "keda",
					},
				},
				"template": map[string]interface{}{
					"metadata": map[string]interface{}{
						"labels": map[string]interface{}{
							"app.kubernetes.io/component": "add-on",
							"app.kubernetes.io/instance":  "operator",
							"app.kubernetes.io/name":      "http",
							"app.kubernetes.io/part-of":   "keda",
						},
					},
				},
			},
		}}
		patchDeploymentPodTemplateLabels(obj)

		selector, _, _ := unstructured.NestedStringMap(obj.Object, "spec", "selector", "matchLabels")
		template, _, _ := unstructured.NestedStringMap(obj.Object, "spec", "template", "metadata", "labels")
		for k, v := range selector {
			require.Equal(t, v, template[k],
				"template.labels[%q] must equal selector.matchLabels[%q]; the API server otherwise rejects the Deployment", k, k)
		}
		// And we did add our marker.
		require.Equal(t, kymaModuleLabelValue, template[kymaModuleLabel])
	})
}

func TestApplyCommonMetadataLabels(t *testing.T) {
	t.Run("adds labels when metadata has none", func(t *testing.T) {
		obj := &unstructured.Unstructured{Object: map[string]interface{}{
			"apiVersion": "v1", "kind": "Service",
			"metadata": map[string]interface{}{"name": "svc"},
		}}
		applyCommonMetadataLabels(obj)
		labels := obj.GetLabels()
		require.Equal(t, kymaModuleLabelValue, labels[kymaModuleLabel])
		require.Equal(t, "keda-manager", labels["app.kubernetes.io/part-of"])
		require.Equal(t, "keda-manager", labels["app.kubernetes.io/managed-by"])
	})
	t.Run("merges with existing labels", func(t *testing.T) {
		obj := &unstructured.Unstructured{Object: map[string]interface{}{
			"apiVersion": "v1", "kind": "Service",
			"metadata": map[string]interface{}{
				"name":   "svc",
				"labels": map[string]interface{}{"app": "interceptor"},
			},
		}}
		applyCommonMetadataLabels(obj)
		labels := obj.GetLabels()
		require.Equal(t, kymaModuleLabelValue, labels[kymaModuleLabel])
		require.Equal(t, "interceptor", labels["app"])
	})
}

func TestPatchSubjectsNamespace(t *testing.T) {
	t.Run("updates ServiceAccount namespace", func(t *testing.T) {
		obj := &unstructured.Unstructured{Object: map[string]interface{}{
			"apiVersion": "rbac.authorization.k8s.io/v1", "kind": "ClusterRoleBinding",
			"metadata": map[string]interface{}{"name": "crb"},
			"subjects": []interface{}{
				map[string]interface{}{"kind": "ServiceAccount", "name": "sa", "namespace": "old"},
				map[string]interface{}{"kind": "Group", "name": "grp", "namespace": "old"},
			},
		}}
		patchSubjectsNamespace(obj, "new")
		subjects, _, _ := unstructured.NestedSlice(obj.Object, "subjects")
		require.Equal(t, "new", subjects[0].(map[string]interface{})["namespace"])
		require.Equal(t, "old", subjects[1].(map[string]interface{})["namespace"])
	})
	t.Run("no-op when namespace already matches", func(t *testing.T) {
		obj := &unstructured.Unstructured{Object: map[string]interface{}{
			"apiVersion": "rbac.authorization.k8s.io/v1", "kind": "RoleBinding",
			"metadata": map[string]interface{}{"name": "rb"},
			"subjects": []interface{}{
				map[string]interface{}{"kind": "ServiceAccount", "name": "sa", "namespace": "same"},
			},
		}}
		patchSubjectsNamespace(obj, "same")
		subjects, _, _ := unstructured.NestedSlice(obj.Object, "subjects")
		require.Equal(t, "same", subjects[0].(map[string]interface{})["namespace"])
	})
	t.Run("no-op when no subjects", func(t *testing.T) {
		obj := &unstructured.Unstructured{Object: map[string]interface{}{
			"apiVersion": "rbac.authorization.k8s.io/v1", "kind": "ClusterRoleBinding",
			"metadata": map[string]interface{}{"name": "crb"},
		}}
		patchSubjectsNamespace(obj, "ns")
	})
}

func TestPatchDeploymentEnvNamespace(t *testing.T) {
	t.Run("overrides matching env vars", func(t *testing.T) {
		obj := &unstructured.Unstructured{Object: map[string]interface{}{
			"apiVersion": "apps/v1", "kind": "Deployment",
			"metadata": map[string]interface{}{"name": "dep"},
			"spec": map[string]interface{}{"template": map[string]interface{}{"spec": map[string]interface{}{
				"containers": []interface{}{map[string]interface{}{
					"name": "c1", "env": []interface{}{
						map[string]interface{}{"name": "KEDA_HTTP_SCALER_TARGET_ADMIN_NAMESPACE", "value": "old"},
						map[string]interface{}{"name": "KEDA_HTTP_OPERATOR_NAMESPACE", "value": "old"},
						map[string]interface{}{"name": "UNRELATED", "value": "keep"},
					},
				}},
			}}},
		}}
		patchDeploymentEnvNamespace(obj, "new-ns")
		containers, _, _ := unstructured.NestedSlice(obj.Object, "spec", "template", "spec", "containers")
		envList := containers[0].(map[string]interface{})["env"].([]interface{})
		require.Equal(t, "new-ns", envList[0].(map[string]interface{})["value"])
		require.Equal(t, "new-ns", envList[1].(map[string]interface{})["value"])
		require.Equal(t, "keep", envList[2].(map[string]interface{})["value"])
	})
	t.Run("overrides valueFrom env vars and drops valueFrom", func(t *testing.T) {
		// Add-on 0.16.0 sources these namespace vars via downward-API valueFrom
		// (no "value" key). Overriding must set the literal value AND drop
		// valueFrom, else the Deployment is rejected: env[N].valueFrom may not
		// be specified when value is not empty.
		fieldRef := func(name string) map[string]interface{} {
			return map[string]interface{}{
				"name": name,
				"valueFrom": map[string]interface{}{
					"fieldRef": map[string]interface{}{"fieldPath": "metadata.namespace"},
				},
			}
		}
		obj := &unstructured.Unstructured{Object: map[string]interface{}{
			"apiVersion": "apps/v1", "kind": "Deployment",
			"metadata": map[string]interface{}{"name": "dep"},
			"spec": map[string]interface{}{"template": map[string]interface{}{"spec": map[string]interface{}{
				"containers": []interface{}{map[string]interface{}{
					"name": "c1", "env": []interface{}{
						fieldRef("KEDA_HTTP_SCALER_TARGET_ADMIN_NAMESPACE"),
						fieldRef("KEDA_HTTP_OPERATOR_NAMESPACE"),
					},
				}},
			}}},
		}}
		patchDeploymentEnvNamespace(obj, "new-ns")
		containers, _, _ := unstructured.NestedSlice(obj.Object, "spec", "template", "spec", "containers")
		envList := containers[0].(map[string]interface{})["env"].([]interface{})
		for _, raw := range envList {
			e := raw.(map[string]interface{})
			require.Equal(t, "new-ns", e["value"], "env %s must get literal namespace value", e["name"])
			_, hasValueFrom := e["valueFrom"]
			require.False(t, hasValueFrom, "env %s must not keep valueFrom alongside value", e["name"])
		}
	})
	t.Run("no-op when no containers", func(t *testing.T) {
		obj := &unstructured.Unstructured{Object: map[string]interface{}{
			"apiVersion": "apps/v1", "kind": "Deployment",
			"metadata": map[string]interface{}{"name": "dep"},
			"spec":     map[string]interface{}{"template": map[string]interface{}{"spec": map[string]interface{}{}}},
		}}
		patchDeploymentEnvNamespace(obj, "ns")
	})
}

func TestSFnHandleAddon(t *testing.T) {
	t.Run("disabled addon switches to guard", func(t *testing.T) {
		s := &systemState{instance: v1alpha1.Keda{ObjectMeta: metav1.ObjectMeta{
			Annotations: map[string]string{v1alpha1.AnnotationAddonEnabled: "false"},
		}}}
		fn, result, err := sFnHandleAddon(context.TODO(), nil, s)
		require.NoError(t, err)
		require.Nil(t, result)
		requireEqualFunc(t, sFnGuardAddonInUse, fn)
	})
	t.Run("enabled addon switches to apply", func(t *testing.T) {
		s := &systemState{instance: v1alpha1.Keda{ObjectMeta: metav1.ObjectMeta{
			Annotations: map[string]string{v1alpha1.AnnotationAddonEnabled: "true"},
		}}}
		fn, result, err := sFnHandleAddon(context.TODO(), nil, s)
		require.NoError(t, err)
		require.Nil(t, result)
		requireEqualFunc(t, sFnApplyAddon, fn)
	})
}

func newHTTPScaledObject(namespace, name string) *unstructured.Unstructured {
	hso := &unstructured.Unstructured{}
	hso.SetGroupVersionKind(schema.GroupVersionKind{
		Group:   httpScaledObjectGroup,
		Version: httpScaledObjectVersion,
		Kind:    httpScaledObjectKind,
	})
	hso.SetNamespace(namespace)
	hso.SetName(name)
	return hso
}

func TestHTTPScaledObjectsInUse(t *testing.T) {
	t.Run("returns zero when no HTTPScaledObjects exist", func(t *testing.T) {
		c := fake.NewClientBuilder().Build()
		count, err := httpScaledObjectsInUse(context.Background(), c)
		require.NoError(t, err)
		require.Equal(t, 0, count)
	})
	t.Run("counts all HTTPScaledObjects across namespaces", func(t *testing.T) {
		c := fake.NewClientBuilder().WithObjects(
			newHTTPScaledObject("ns-a", "foo"),
			newHTTPScaledObject("ns-a", "bar"),
			newHTTPScaledObject("ns-b", "baz"),
		).Build()
		count, err := httpScaledObjectsInUse(context.Background(), c)
		require.NoError(t, err)
		require.Equal(t, 3, count)
	})
	t.Run("treats NoKindMatchError as zero", func(t *testing.T) {
		c := fake.NewClientBuilder().WithInterceptorFuncs(interceptor.Funcs{
			List: func(_ context.Context, _ client.WithWatch, _ client.ObjectList, _ ...client.ListOption) error {
				return &meta.NoKindMatchError{GroupKind: schema.GroupKind{Group: httpScaledObjectGroup, Kind: httpScaledObjectKind}}
			},
		}).Build()
		count, err := httpScaledObjectsInUse(context.Background(), c)
		require.NoError(t, err)
		require.Equal(t, 0, count)
	})
	t.Run("treats IsNotFound as zero", func(t *testing.T) {
		c := fake.NewClientBuilder().WithInterceptorFuncs(interceptor.Funcs{
			List: func(_ context.Context, _ client.WithWatch, _ client.ObjectList, _ ...client.ListOption) error {
				return apierrors.NewNotFound(schema.GroupResource{Group: httpScaledObjectGroup, Resource: "httpscaledobjects"}, "")
			},
		}).Build()
		count, err := httpScaledObjectsInUse(context.Background(), c)
		require.NoError(t, err)
		require.Equal(t, 0, count)
	})
	t.Run("surfaces other list errors (fail-closed)", func(t *testing.T) {
		c := fake.NewClientBuilder().WithInterceptorFuncs(interceptor.Funcs{
			List: func(_ context.Context, _ client.WithWatch, _ client.ObjectList, _ ...client.ListOption) error {
				return apierrors.NewForbidden(schema.GroupResource{Group: httpScaledObjectGroup, Resource: "httpscaledobjects"}, "", errors.New("rbac"))
			},
		}).Build()
		_, err := httpScaledObjectsInUse(context.Background(), c)
		require.Error(t, err)
		require.ErrorContains(t, err, "list HTTPScaledObjects")
	})
}

// noKindMatchErr removed — we use meta.NoKindMatchError directly in the tests
// above.
func TestSFnGuardAddonInUse(t *testing.T) {
	t.Run("no HTTPScaledObjects → switches to delete", func(t *testing.T) {
		c := fake.NewClientBuilder().Build()
		r := &fsm{K8s: K8s{Client: c}}
		s := &systemState{instance: v1alpha1.Keda{}}

		fn, result, err := sFnGuardAddonInUse(context.Background(), r, s)
		require.NoError(t, err)
		require.Nil(t, result)
		requireEqualFunc(t, sFnDeleteAddon, fn)
	})
	t.Run("HTTPScaledObjects exist → warning + requeue", func(t *testing.T) {
		c := fake.NewClientBuilder().WithObjects(
			newHTTPScaledObject("demo-app", "http-echo"),
			newHTTPScaledObject("billing", "api"),
		).Build()
		r := &fsm{K8s: K8s{Client: c}}
		s := &systemState{instance: v1alpha1.Keda{}}

		_, _, err := sFnGuardAddonInUse(context.Background(), r, s)
		require.NoError(t, err)
		require.Equal(t, v1alpha1.StateWarning, s.instance.Status.State)
		cond := metav1.Condition{}
		for _, c := range s.instance.Status.Conditions {
			if c.Reason == v1alpha1.ConditionReasonAddonInUse {
				cond = c
				break
			}
		}
		require.Equal(t, v1alpha1.ConditionReasonAddonInUse, cond.Reason)
		require.Equal(t, metav1.ConditionFalse, cond.Status)
		require.Contains(t, cond.Message, "2 HTTPScaledObject(s)")
	})
	t.Run("list error → warning + requeue with verification message", func(t *testing.T) {
		c := fake.NewClientBuilder().WithInterceptorFuncs(interceptor.Funcs{
			List: func(_ context.Context, _ client.WithWatch, _ client.ObjectList, _ ...client.ListOption) error {
				return apierrors.NewForbidden(schema.GroupResource{Group: httpScaledObjectGroup, Resource: "httpscaledobjects"}, "", errors.New("rbac"))
			},
		}).Build()
		r := &fsm{K8s: K8s{Client: c}}
		s := &systemState{instance: v1alpha1.Keda{}}

		_, _, err := sFnGuardAddonInUse(context.Background(), r, s)
		require.NoError(t, err)
		require.Equal(t, v1alpha1.StateWarning, s.instance.Status.State)
		var found bool
		for _, c := range s.instance.Status.Conditions {
			if c.Reason == v1alpha1.ConditionReasonAddonInUse {
				require.Contains(t, c.Message, "Cannot verify HTTPScaledObject usage")
				found = true
			}
		}
		require.True(t, found)
	})
}

func TestAttachIstioAddonResources(t *testing.T) {
	t.Run("adds PeerAuthentication only when Istio injection is enabled", func(t *testing.T) {
		objs := attachIstioAddonResources(nil, "kyma-system", true)
		require.True(t, hasPeerAuthentication(objs))

		objs = attachIstioAddonResources(nil, "kyma-system", false)
		require.False(t, hasPeerAuthentication(objs))
	})
}

func TestDeletePeerAuthentication(t *testing.T) {
	t.Run("deletes existing PeerAuthentication", func(t *testing.T) {
		pa := addon.PeerAuthentication("kyma-system")
		c := fake.NewClientBuilder().WithObjects(&pa).Build()
		r := &fsm{K8s: K8s{Client: c}}

		require.NoError(t, deletePeerAuthentication(context.Background(), r, "kyma-system"))

		got := addon.PeerAuthentication("kyma-system")
		err := c.Get(context.Background(), client.ObjectKey{Name: got.GetName(), Namespace: got.GetNamespace()}, &got)
		require.True(t, apierrors.IsNotFound(err))
	})
	t.Run("ignores missing PeerAuthentication", func(t *testing.T) {
		c := fake.NewClientBuilder().Build()
		r := &fsm{K8s: K8s{Client: c}}
		require.NoError(t, deletePeerAuthentication(context.Background(), r, "kyma-system"))
	})
	t.Run("ignores missing PeerAuthentication CRD", func(t *testing.T) {
		c := fake.NewClientBuilder().WithInterceptorFuncs(interceptor.Funcs{
			Delete: func(_ context.Context, _ client.WithWatch, _ client.Object, _ ...client.DeleteOption) error {
				return &meta.NoKindMatchError{GroupKind: schema.GroupKind{Group: "security.istio.io", Kind: "PeerAuthentication"}}
			},
		}).Build()
		r := &fsm{K8s: K8s{Client: c}}
		require.NoError(t, deletePeerAuthentication(context.Background(), r, "kyma-system"))
	})
}

func hasPeerAuthentication(objs []unstructured.Unstructured) bool {
	for i := range objs {
		if objs[i].GetKind() == "PeerAuthentication" && objs[i].GetName() == "keda-add-ons-http-envoy-metrics" {
			return true
		}
	}
	return false
}

func TestInstalledNamespaceOrDefault(t *testing.T) {
	tests := []struct {
		name string
		ann  map[string]string
		want string
	}{
		{"nil annotations -> default", nil, v1alpha1.DefaultAddonNamespace},
		{"empty annotations -> default", map[string]string{}, v1alpha1.DefaultAddonNamespace},
		{
			"current default is accepted",
			map[string]string{v1alpha1.AnnotationAddonInstalledNamespace: v1alpha1.DefaultAddonNamespace},
			v1alpha1.DefaultAddonNamespace,
		},
		{
			"legacy kyma-system is accepted (migration)",
			map[string]string{v1alpha1.AnnotationAddonInstalledNamespace: "kyma-system"},
			"kyma-system",
		},
		{
			"attacker-controlled namespace is rejected -> default",
			map[string]string{v1alpha1.AnnotationAddonInstalledNamespace: "victim-ns"},
			v1alpha1.DefaultAddonNamespace,
		},
		{
			"kube-system is rejected -> default",
			map[string]string{v1alpha1.AnnotationAddonInstalledNamespace: "kube-system"},
			v1alpha1.DefaultAddonNamespace,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, installedNamespaceOrDefault(tt.ann))
		})
	}
}

// addonRewriteTransport redirects every request to the given test server while
// preserving the path (so the "crds" vs manifest switch in the handler still
// works). Mirrors prefixRewriteTransport in the addon package test.
type addonRewriteTransport struct {
	base  http.RoundTripper
	toURL string
}

func (t *addonRewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.URL.Scheme = "http"
	req.URL.Host = strings.TrimPrefix(t.toURL, "http://")
	return t.base.RoundTrip(req)
}

// addonManifestServer returns an httptest server that serves a minimal but
// valid add-on CRD + manifest for any version, so sFnApplyAddon / cleanupOldAddon
// can run end-to-end without reaching GitHub. The single Deployment is named
// like a real add-on resource so namespace overriding and delete-by-coordinate
// behave realistically.
func addonManifestServer(t *testing.T) *httptest.Server {
	t.Helper()
	const crdYAML = `apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata:
  name: httpscaledobjects.http.keda.sh
`
	const manifestYAML = `apiVersion: apps/v1
kind: Deployment
metadata:
  name: keda-add-ons-http-operator
  namespace: placeholder
`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "crds") {
			_, _ = w.Write([]byte(crdYAML))
			return
		}
		_, _ = w.Write([]byte(manifestYAML))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestSFnApplyAddonMigration proves the #1014 migration path: an existing
// pre-fix install recorded in kyma-system is cleaned up there when the add-on
// moves to the hardcoded keda-http-addon-system, and a forged addon-namespace
// annotation does not influence the target.
//
// It asserts on the migration cleanup (a plain Delete, which the fake client
// supports) and on namespace creation, not on the full server-side-apply of
// the add-on manifest: controller-runtime's fake client cannot server-side
// apply the add-on's typed objects ("expected objects from the same schema"),
// which is a fake-client limitation unrelated to this fix. The cleanup +
// namespace assertions are what exercise the #1014 behavior.
func TestSFnApplyAddonMigration(t *testing.T) {
	// fetchAddonObjs loads keda-addon-networkpolicies.yaml via os.Open relative
	// to the working directory (addon.NetworkPolicies). Run from the repo root
	// so that file resolves; t.Chdir is scoped to this test and restored after.
	t.Chdir("../..")

	srv := addonManifestServer(t)
	httpClient := srv.Client()
	httpClient.Transport = &addonRewriteTransport{base: httpClient.Transport, toURL: srv.URL}

	scheme := apiruntime.NewScheme()
	require.NoError(t, v1alpha1.AddToScheme(scheme))
	require.NoError(t, corev1.AddToScheme(scheme))

	instance := v1alpha1.Keda{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "default",
			Namespace: "kyma-system",
			Annotations: map[string]string{
				v1alpha1.AnnotationAddonEnabled:            "true",
				v1alpha1.AnnotationAddonInstalledVersion:   v1alpha1.DefaultAddonVersion,
				v1alpha1.AnnotationAddonInstalledNamespace: "kyma-system",
				// Attacker-style value on the removed annotation: must be inert.
				"keda.kyma-project.io/addon-namespace": "victim-ns",
			},
		},
	}

	// A pre-fix add-on Deployment living in the legacy kyma-system namespace.
	// The migration must delete it (cleanupOldAddon) before (re)installing into
	// keda-http-addon-system.
	oldDeployment := &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "apps/v1", "kind": "Deployment",
		"metadata": map[string]interface{}{
			"name":      "keda-add-ons-http-operator",
			"namespace": "kyma-system",
		},
	}}

	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(&instance, oldDeployment).Build()
	r := &fsm{
		log: zap.NewNop().Sugar(),
		K8s: K8s{Client: c},
		Cfg: Cfg{HTTPClient: httpClient},
	}
	s := &systemState{instance: instance}

	_, _, err := sFnApplyAddon(context.Background(), r, s)
	require.NoError(t, err)

	// Migration cleanup: the old add-on Deployment in kyma-system is gone.
	gone := &unstructured.Unstructured{}
	gone.SetGroupVersionKind(schema.GroupVersionKind{Group: "apps", Version: "v1", Kind: "Deployment"})
	err = c.Get(context.Background(),
		client.ObjectKey{Name: "keda-add-ons-http-operator", Namespace: "kyma-system"}, gone)
	require.True(t, apierrors.IsNotFound(err),
		"pre-fix add-on Deployment in kyma-system must be removed during migration")

	// The dedicated target namespace was created.
	ns := &corev1.Namespace{}
	require.NoError(t, c.Get(context.Background(),
		client.ObjectKey{Name: v1alpha1.DefaultAddonNamespace}, ns),
		"the hardcoded keda-http-addon-system namespace must be created")
}

// TestSFnApplyAddonNoMigrationWhenAlreadyInPlace proves the steady-state case:
// when the add-on is already recorded in the dedicated namespace at the current
// version, sFnApplyAddon must NOT run the migration cleanup. A resource sitting
// in keda-http-addon-system must survive the reconcile (re-apply is idempotent;
// cleanup must not fire and delete it).
func TestSFnApplyAddonNoMigrationWhenAlreadyInPlace(t *testing.T) {
	t.Chdir("../..")

	srv := addonManifestServer(t)
	httpClient := srv.Client()
	httpClient.Transport = &addonRewriteTransport{base: httpClient.Transport, toURL: srv.URL}

	scheme := apiruntime.NewScheme()
	require.NoError(t, v1alpha1.AddToScheme(scheme))
	require.NoError(t, corev1.AddToScheme(scheme))

	instance := v1alpha1.Keda{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "default",
			Namespace: "kyma-system",
			Annotations: map[string]string{
				v1alpha1.AnnotationAddonEnabled:            "true",
				v1alpha1.AnnotationAddonInstalledVersion:   v1alpha1.DefaultAddonVersion,
				v1alpha1.AnnotationAddonInstalledNamespace: v1alpha1.DefaultAddonNamespace,
			},
		},
	}
	// An add-on resource already living in the dedicated namespace. A spurious
	// migration cleanup would delete it; a correct no-op leaves it in place.
	existing := &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "apps/v1", "kind": "Deployment",
		"metadata": map[string]interface{}{
			"name":      "keda-add-ons-http-operator",
			"namespace": v1alpha1.DefaultAddonNamespace,
		},
	}}
	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(&instance, existing).Build()
	r := &fsm{
		log: zap.NewNop().Sugar(),
		K8s: K8s{Client: c},
		Cfg: Cfg{HTTPClient: httpClient},
	}
	s := &systemState{instance: instance}

	_, _, err := sFnApplyAddon(context.Background(), r, s)
	require.NoError(t, err)

	// The resource in the dedicated namespace must still be there: no migration
	// cleanup should have run.
	still := &unstructured.Unstructured{}
	still.SetGroupVersionKind(schema.GroupVersionKind{Group: "apps", Version: "v1", Kind: "Deployment"})
	err = c.Get(context.Background(),
		client.ObjectKey{Name: "keda-add-ons-http-operator", Namespace: v1alpha1.DefaultAddonNamespace}, still)
	require.NoError(t, err,
		"no-op reconcile must not delete add-on resources already in keda-http-addon-system")
}

// TestSFnApplyAddonMigrationIsIdempotent proves crash-recovery: if the operator
// dies after the migration cleanup but before the install annotation is
// persisted, the next reconcile sees the same prevNS=kyma-system and simply
// re-runs the (now no-op) cleanup against kyma-system without erroring. The
// delete-by-coordinate path ignores NotFound, so a second pass is safe.
func TestSFnApplyAddonMigrationIsIdempotent(t *testing.T) {
	t.Chdir("../..")

	srv := addonManifestServer(t)
	httpClient := srv.Client()
	httpClient.Transport = &addonRewriteTransport{base: httpClient.Transport, toURL: srv.URL}

	scheme := apiruntime.NewScheme()
	require.NoError(t, v1alpha1.AddToScheme(scheme))
	require.NoError(t, corev1.AddToScheme(scheme))

	// Simulate the post-crash state: annotation still points at kyma-system, but
	// the old resources were already deleted there (nothing pre-seeded in
	// kyma-system).
	instance := v1alpha1.Keda{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "default",
			Namespace: "kyma-system",
			Annotations: map[string]string{
				v1alpha1.AnnotationAddonEnabled:            "true",
				v1alpha1.AnnotationAddonInstalledVersion:   v1alpha1.DefaultAddonVersion,
				v1alpha1.AnnotationAddonInstalledNamespace: "kyma-system",
			},
		},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(&instance).Build()
	r := &fsm{
		log: zap.NewNop().Sugar(),
		K8s: K8s{Client: c},
		Cfg: Cfg{HTTPClient: httpClient},
	}
	s := &systemState{instance: instance}

	// Cleanup of an already-empty kyma-system must not error (NotFound ignored).
	_, _, err := sFnApplyAddon(context.Background(), r, s)
	require.NoError(t, err, "re-running migration against an already-cleaned namespace must be safe")

	// The dedicated namespace is still (re)created on the retry.
	ns := &corev1.Namespace{}
	require.NoError(t, c.Get(context.Background(),
		client.ObjectKey{Name: v1alpha1.DefaultAddonNamespace}, ns))
}

// TestSFnApplyAddonHostileInstalledNamespace is the confused-deputy regression
// for #1014 at the state-function level. TestInstalledNamespaceOrDefault proves
// the allowlist in isolation; this proves sFnApplyAddon honours it end-to-end:
// a forged keda.kyma-project.io/addon-installed-namespace pointing at an
// arbitrary victim namespace must NOT make the operator issue a Delete against
// that namespace during migration cleanup. The operator holds cluster-wide
// delete power, so a redirected cleanup is a privilege-escalation primitive.
//
// A Delete interceptor records the namespace of every delete the reconcile
// issues and fails the test the instant one targets victim-ns, which is a
// stronger assertion than "a decoy survived" (it also catches a delete issued
// under a different GVK than the decoy).
func TestSFnApplyAddonHostileInstalledNamespace(t *testing.T) {
	t.Chdir("../..")

	srv := addonManifestServer(t)
	httpClient := srv.Client()
	httpClient.Transport = &addonRewriteTransport{base: httpClient.Transport, toURL: srv.URL}

	scheme := apiruntime.NewScheme()
	require.NoError(t, v1alpha1.AddToScheme(scheme))
	require.NoError(t, corev1.AddToScheme(scheme))

	const victimNS = "victim-ns"

	instance := v1alpha1.Keda{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "default",
			Namespace: "kyma-system",
			Annotations: map[string]string{
				v1alpha1.AnnotationAddonEnabled:          "true",
				v1alpha1.AnnotationAddonInstalledVersion: v1alpha1.DefaultAddonVersion,
				// Forged install-namespace: an attacker aims cleanup at victim-ns.
				v1alpha1.AnnotationAddonInstalledNamespace: victimNS,
			},
		},
	}

	// A bystander resource in the victim namespace carrying the module label.
	// A redirected cleanup would delete it; the allowlist must leave it alone.
	decoy := &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "apps/v1", "kind": "Deployment",
		"metadata": map[string]interface{}{
			"name":      "innocent-workload",
			"namespace": victimNS,
			"labels":    map[string]interface{}{kymaModuleLabel: kymaModuleLabelValue},
		},
	}}

	var deletedNamespaces []string
	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(&instance, decoy).
		WithInterceptorFuncs(interceptor.Funcs{
			Delete: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
				if ns := obj.GetNamespace(); ns != "" {
					deletedNamespaces = append(deletedNamespaces, ns)
				}
				require.NotEqual(t, victimNS, obj.GetNamespace(),
					"sFnApplyAddon must never delete from the forged install namespace (#1014 confused deputy)")
				return cl.Delete(ctx, obj, opts...)
			},
		}).Build()

	r := &fsm{
		log: zap.NewNop().Sugar(),
		K8s: K8s{Client: c},
		Cfg: Cfg{HTTPClient: httpClient},
	}
	s := &systemState{instance: instance}

	_, _, err := sFnApplyAddon(context.Background(), r, s)
	require.NoError(t, err)

	// The bystander in victim-ns is untouched. This is a sanity backstop, not the
	// load-bearing assertion: cleanupOldAddon only deletes manifest-named objects,
	// so an arbitrarily-named decoy would survive even with the allowlist removed.
	// The Delete interceptor below is what actually proves the property.
	stillThere := &unstructured.Unstructured{}
	stillThere.SetGroupVersionKind(schema.GroupVersionKind{Group: "apps", Version: "v1", Kind: "Deployment"})
	require.NoError(t, c.Get(context.Background(),
		client.ObjectKey{Name: "innocent-workload", Namespace: victimNS}, stillThere),
		"a resource in the forged namespace must survive — cleanup must not be redirected there")

	// Load-bearing: no delete the reconcile issued targeted the victim namespace.
	// With the allowlist removed, installedNamespaceOrDefault returns victim-ns,
	// the migration branch fires, cleanupOldAddon rewrites the manifest Deployment
	// into victim-ns and deletes it there — which this assertion (and the
	// interceptor) catch.
	require.NotContains(t, deletedNamespaces, victimNS)

	// Cleanup was (correctly) aimed at the hardcoded namespace, and that
	// namespace was created for the fresh install.
	targetNS := &corev1.Namespace{}
	require.NoError(t, c.Get(context.Background(),
		client.ObjectKey{Name: v1alpha1.DefaultAddonNamespace}, targetNS),
		"the hardcoded keda-http-addon-system namespace must be created")

	// Note: we intentionally do NOT assert on the persisted
	// addon-installed-namespace annotation here. sFnApplyAddon only rewrites it
	// after a successful apply of the add-on manifest, and controller-runtime's
	// fake client cannot server-side apply the add-on's typed objects (the same
	// limitation documented on TestSFnApplyAddonMigration). The confused-deputy
	// property under test — that a forged namespace never redirects a delete — is
	// covered by the Delete interceptor above.
}

// TestSFnDeleteAddonHostileInstalledNamespace is the confused-deputy regression
// for the DELETE path (#1014). sFnDeleteAddon is the more direct attack surface
// than the apply path: it is the explicit uninstall flow and it reads the
// operator-written keda.kyma-project.io/addon-installed-namespace twice —
// to re-fetch the manifest for a by-coordinate delete (addon.go:545) and to
// delete the PeerAuthentication (addon.go:557). A forged value there, on a cold
// operator restart where r.AddonObjs is empty, must not aim either delete at an
// arbitrary namespace. installedNamespaceOrDefault's allowlist is what prevents
// it; this test proves it is honoured at the delete read site, not just the
// apply read site (a regression dropping the allowlist only at line 536 would
// otherwise pass every other test).
func TestSFnDeleteAddonHostileInstalledNamespace(t *testing.T) {
	t.Chdir("../..")

	srv := addonManifestServer(t)
	httpClient := srv.Client()
	httpClient.Transport = &addonRewriteTransport{base: httpClient.Transport, toURL: srv.URL}

	scheme := apiruntime.NewScheme()
	require.NoError(t, v1alpha1.AddToScheme(scheme))
	require.NoError(t, corev1.AddToScheme(scheme))

	const victimNS = "victim-ns"

	instance := v1alpha1.Keda{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "default",
			Namespace: "kyma-system",
			Annotations: map[string]string{
				// A version is recorded (so the delete does the by-coordinate
				// re-fetch) but the install namespace is forged.
				v1alpha1.AnnotationAddonInstalledVersion:   v1alpha1.DefaultAddonVersion,
				v1alpha1.AnnotationAddonInstalledNamespace: victimNS,
			},
		},
	}

	// Bystander in the victim namespace carrying the module label.
	decoy := &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "apps/v1", "kind": "Deployment",
		"metadata": map[string]interface{}{
			"name":      "innocent-workload",
			"namespace": victimNS,
			"labels":    map[string]interface{}{kymaModuleLabel: kymaModuleLabelValue},
		},
	}}

	var deletedNamespaces []string
	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(&instance, decoy).
		WithInterceptorFuncs(interceptor.Funcs{
			Delete: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
				if ns := obj.GetNamespace(); ns != "" {
					deletedNamespaces = append(deletedNamespaces, ns)
				}
				require.NotEqual(t, victimNS, obj.GetNamespace(),
					"sFnDeleteAddon must never delete from the forged install namespace (#1014 confused deputy)")
				return cl.Delete(ctx, obj, opts...)
			},
		}).Build()

	r := &fsm{
		log: zap.NewNop().Sugar(),
		K8s: K8s{Client: c},
		Cfg: Cfg{HTTPClient: httpClient},
	}
	// Cold restart: nothing cached, so delete must re-fetch by coordinate using
	// the (forged) installed-namespace annotation — the allowlist must rewrite it
	// to the hardcoded namespace before any delete fires.
	r.AddonObjs = nil
	s := &systemState{instance: instance}

	_, _, err := sFnDeleteAddon(context.Background(), r, s)
	require.NoError(t, err)

	// Guard against a vacuous pass: sFnDeleteAddon returns early (no fetch, no
	// delete) when no installed version is recorded. The forged CR sets
	// AnnotationAddonInstalledVersion, so the cold-restart re-fetch MUST run and
	// issue real deletes — assert at least one fired and that it (correctly)
	// targeted the hardcoded namespace, not the forged one.
	require.NotEmpty(t, deletedNamespaces,
		"delete flow must actually issue deletes, else the hostile assertion is vacuous")
	require.Contains(t, deletedNamespaces, v1alpha1.DefaultAddonNamespace,
		"deletes must be aimed at the hardcoded namespace")

	// No delete targeted the victim namespace.
	require.NotContains(t, deletedNamespaces, victimNS)

	// The bystander survives.
	stillThere := &unstructured.Unstructured{}
	stillThere.SetGroupVersionKind(schema.GroupVersionKind{Group: "apps", Version: "v1", Kind: "Deployment"})
	require.NoError(t, c.Get(context.Background(),
		client.ObjectKey{Name: "innocent-workload", Namespace: victimNS}, stillThere),
		"a resource in the forged namespace must survive the delete flow")
}

// addonCondition returns the "AddonInstalled" condition on the instance, or a
// zero Condition if absent. The type string mirrors v1alpha1's unexported
// conditionTypeAddon ("AddonInstalled").
func addonCondition(instance *v1alpha1.Keda) metav1.Condition {
	for _, c := range instance.Status.Conditions {
		if c.Type == "AddonInstalled" {
			return c
		}
	}
	return metav1.Condition{}
}

// driveToResult runs a state-fn chain to the terminal tuple that carries the
// ctrl.Result. sFnApplyAddon's stop* helpers embed the result inside the
// sFnUpdateStatus → sFnEmitEventfunc chain, so a single call never exposes it;
// this walks the chain with a status-capable client and a no-op event recorder.
// Returns nil when the chain terminates without a result (i.e. stopWithNoRequeue
// — which is exactly the pre-fix stall this guards against).
func driveToResult(t *testing.T, r *fsm, s *systemState, fn stateFn) *ctrl.Result {
	t.Helper()
	if r.EventRecorder == nil {
		r.EventRecorder = events.NewFakeRecorder(16)
	}
	var res *ctrl.Result
	for i := 0; fn != nil && i < 10; i++ {
		var err error
		fn, res, err = fn(context.Background(), r, s)
		require.NoError(t, err)
		if res != nil {
			return res
		}
	}
	return res
}

// TestSFnApplyAddonRequeuesOnTransientNamespaceError is the regression for the
// stall bug: ensureNamespace does a Get before Create/Update, so a transient
// API-server error (429/503) on that Get returns an error. sFnApplyAddon used
// to answer that with stopWithNoRequeue, which parks the install until some
// unrelated watch event wakes the controller. It must requeue instead.
func TestSFnApplyAddonRequeuesOnTransientNamespaceError(t *testing.T) {
	t.Chdir("../..")

	scheme := apiruntime.NewScheme()
	require.NoError(t, v1alpha1.AddToScheme(scheme))
	require.NoError(t, corev1.AddToScheme(scheme))

	instance := v1alpha1.Keda{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "default",
			Namespace: "kyma-system",
			Annotations: map[string]string{
				v1alpha1.AnnotationAddonEnabled: "true",
			},
		},
	}

	// Inject a transient 503 on the add-on namespace Get (the first client call
	// sFnApplyAddon makes). Other objects are unaffected.
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(&instance).
		WithStatusSubresource(&instance).
		WithInterceptorFuncs(interceptor.Funcs{
			Get: func(ctx context.Context, cl client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if _, ok := obj.(*corev1.Namespace); ok && key.Name == v1alpha1.DefaultAddonNamespace {
					return apierrors.NewServiceUnavailable("apiserver is having a moment")
				}
				return cl.Get(ctx, key, obj, opts...)
			},
		}).Build()

	r := &fsm{log: zap.NewNop().Sugar(), K8s: K8s{Client: c}}
	s := &systemState{instance: instance}

	next, _, err := sFnApplyAddon(context.Background(), r, s)
	require.NoError(t, err)

	// The failure is surfaced on the CR...
	cond := addonCondition(&s.instance)
	require.Equal(t, v1alpha1.ConditionReasonAddonInstallErr, cond.Reason)
	require.Equal(t, metav1.ConditionFalse, cond.Status)

	// ...and the reconcile schedules a retry rather than stalling until an
	// unrelated watch event. Pre-fix this returned stopWithNoRequeue (nil result).
	res := driveToResult(t, r, s, next)
	require.NotNil(t, res, "transient namespace error must requeue, not stop")
	require.Positive(t, res.RequeueAfter, "requeue must schedule a retry")

	// The install did not proceed: the dedicated namespace was never created.
	gotNS := &corev1.Namespace{}
	require.Error(t,
		c.Get(context.Background(), client.ObjectKey{Name: v1alpha1.DefaultAddonNamespace}, gotNS),
		"no install side effects on a transient namespace error")
}

// TestSFnApplyAddonRequeuesOnMigrationCleanupError is the regression for the
// swallowed-cleanup bug: cleanupOldAddon used to return nothing, so a failed
// migration (old resources in kyma-system cannot be deleted) produced only a
// warn log and the reconcile proceeded to install into the new namespace,
// leaving the old copy orphaned with no CR signal. The error must now surface
// on the CR and requeue.
func TestSFnApplyAddonRequeuesOnMigrationCleanupError(t *testing.T) {
	t.Chdir("../..")

	srv := addonManifestServer(t)
	httpClient := srv.Client()
	httpClient.Transport = &addonRewriteTransport{base: httpClient.Transport, toURL: srv.URL}

	scheme := apiruntime.NewScheme()
	require.NoError(t, v1alpha1.AddToScheme(scheme))
	require.NoError(t, corev1.AddToScheme(scheme))

	// prevNS = kyma-system (legacy, allowlisted) differs from the hardcoded
	// target, so the namespace-migration branch fires and calls cleanupOldAddon.
	instance := v1alpha1.Keda{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "default",
			Namespace: "kyma-system",
			Annotations: map[string]string{
				v1alpha1.AnnotationAddonEnabled:            "true",
				v1alpha1.AnnotationAddonInstalledVersion:   v1alpha1.DefaultAddonVersion,
				v1alpha1.AnnotationAddonInstalledNamespace: legacyAddonNamespace,
			},
		},
	}
	oldDeployment := &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "apps/v1", "kind": "Deployment",
		"metadata": map[string]interface{}{
			"name":      "keda-add-ons-http-operator",
			"namespace": legacyAddonNamespace,
		},
	}}

	// Fail the cleanup delete in the legacy namespace with a non-NotFound error.
	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(&instance, oldDeployment).
		WithStatusSubresource(&instance).
		WithInterceptorFuncs(interceptor.Funcs{
			Delete: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
				if obj.GetNamespace() == legacyAddonNamespace {
					return apierrors.NewServiceUnavailable("cannot delete during migration")
				}
				return cl.Delete(ctx, obj, opts...)
			},
		}).Build()

	r := &fsm{
		log: zap.NewNop().Sugar(),
		K8s: K8s{Client: c},
		Cfg: Cfg{HTTPClient: httpClient},
	}
	s := &systemState{instance: instance}

	next, _, err := sFnApplyAddon(context.Background(), r, s)
	require.NoError(t, err)

	// Failure surfaced on the CR.
	cond := addonCondition(&s.instance)
	require.Equal(t, v1alpha1.ConditionReasonAddonInstallErr, cond.Reason)
	require.Equal(t, metav1.ConditionFalse, cond.Status)

	// Did NOT advance to installed: the installed-namespace annotation must not
	// have been flipped to the new namespace while the old copy still lingers.
	require.NotEqual(t, v1alpha1.DefaultAddonNamespace,
		s.instance.GetAnnotations()[v1alpha1.AnnotationAddonInstalledNamespace],
		"must not record a successful install while migration cleanup is failing")

	// And it requeues to retry the cleanup (pre-fix: swallowed → stopWithNoRequeue).
	res := driveToResult(t, r, s, next)
	require.NotNil(t, res, "failed migration cleanup must requeue, not stop")
	require.Positive(t, res.RequeueAfter)
}

// TestEnsureNamespace covers the istio-injection label handling on the add-on
// namespace. Kyma's Istio injector only injects sidecars into a namespace
// labelled istio-injection=enabled, so ensureNamespace must set that label when
// injection is on — otherwise add-on Pods never join the mesh (#1014 moved the
// add-on into a namespace we create ourselves, which does not inherit injection
// from kyma-system).
func TestEnsureNamespace(t *testing.T) {
	scheme := apiruntime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	const ns = "keda-http-addon-system"

	injLabel := func(t *testing.T, c client.Client) (string, bool) {
		t.Helper()
		got := &corev1.Namespace{}
		require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: ns}, got))
		v, ok := got.Labels[istioInjectionLabel]
		return v, ok
	}

	t.Run("creates namespace with injection label when injection enabled", func(t *testing.T) {
		c := fake.NewClientBuilder().WithScheme(scheme).Build()
		r := &fsm{log: zap.NewNop().Sugar(), K8s: K8s{Client: c}}
		require.NoError(t, ensureNamespace(context.Background(), r, ns, true))
		v, ok := injLabel(t, c)
		require.True(t, ok, "istio-injection label must be present")
		require.Equal(t, "enabled", v)
	})

	t.Run("creates namespace without injection label when injection disabled", func(t *testing.T) {
		c := fake.NewClientBuilder().WithScheme(scheme).Build()
		r := &fsm{log: zap.NewNop().Sugar(), K8s: K8s{Client: c}}
		require.NoError(t, ensureNamespace(context.Background(), r, ns, false))
		_, ok := injLabel(t, c)
		require.False(t, ok, "istio-injection label must be absent when injection disabled")
	})

	t.Run("adds injection label to a pre-existing unlabeled namespace", func(t *testing.T) {
		// The real-world upgrade case: the namespace already exists (created by
		// an earlier reconcile or leftover) without the injection label, and the
		// user then enables injection. ensureNamespace must patch it.
		existing := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
			Name:   ns,
			Labels: map[string]string{"kubernetes.io/metadata.name": ns},
		}}
		c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(existing).Build()
		r := &fsm{log: zap.NewNop().Sugar(), K8s: K8s{Client: c}}
		require.NoError(t, ensureNamespace(context.Background(), r, ns, true))
		v, ok := injLabel(t, c)
		require.True(t, ok)
		require.Equal(t, "enabled", v)
	})

	t.Run("removes injection label when injection turned off", func(t *testing.T) {
		existing := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
			Name:   ns,
			Labels: map[string]string{"istio-injection": "enabled", "kubernetes.io/metadata.name": ns},
		}}
		c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(existing).Build()
		r := &fsm{log: zap.NewNop().Sugar(), K8s: K8s{Client: c}}
		require.NoError(t, ensureNamespace(context.Background(), r, ns, false))
		_, ok := injLabel(t, c)
		require.False(t, ok, "injection label must be removed when injection disabled")
	})
}
