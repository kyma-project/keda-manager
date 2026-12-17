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
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type zero interface {
	zero() string
}

var (
	testNilOperatorLogLevel      *LogLevel
	testNilLogFormat             *LogFormat
	testNilLogTimeEncoding       *LogTimeEncoding
	testNilMetricsServerLogLevel *LogLevel

	testZeroOperatorLogLevel      LogLevel
	testZeroLogFormat             LogFormat
	testZeroLogTimeEncoding       LogTimeEncoding
	testZeroMetricsServerLogLevel LogLevel

	testOperatorLogLevelDebug   = CommonLogLevelDebug
	testOperatorLogLevelInfo    = CommonLogLevelInfo
	testOperatorLogLevelError   = CommonLogLevelError
	testLogFormatJSON           = LogFormatJSON
	testLogFormatConsole        = LogFormatConsole
	testTimeEncodingEpoch       = TimeEncodingEpoch
	testTimeEncodingMillis      = TimeEncodingMillis
	testTimeEncodingNano        = TimeEncodingNano
	testTimeEncodingISO8601     = TimeEncodingISO8601
	testTimeEncodingRFC3339     = TimeEncodingRFC3339
	testTimeEncodingRFC3339Nano = TimeEncodingRFC3339Nano
)

func Test_zero(t *testing.T) {
	type test struct {
		name string
		f    zero
		want string
	}

	tests := []test{
		{
			name: "OperatorLogLevel zero value",
			want: "info",
			f:    testNilOperatorLogLevel,
		},
		{
			name: "OperatorLogLevel nil",
			want: "info",
			f:    &testZeroOperatorLogLevel,
		},
		{
			name: "LogFormat zero value",
			want: "console",
			f:    &testZeroLogFormat,
		},
		{
			name: "LogFormat nil",
			want: "console",
			f:    testNilLogFormat,
		},
		{
			name: "LogTimeEncoding zero value",
			want: "rfc3339",
			f:    &testZeroLogTimeEncoding,
		},
		{
			name: "LogTimeEncoding nil",
			want: "rfc3339",
			f:    testNilLogTimeEncoding,
		},
		{
			name: "MetricsServerLogLevel zero value",
			want: "info",
			f:    &testZeroMetricsServerLogLevel,
		},
		{
			name: "MetricsServerLogLevel nil",
			want: "info",
			f:    testNilMetricsServerLogLevel,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.f.zero()
			if got != tt.want {
				t.Errorf("zero() = %s, want %s", got, tt.want)
			}
		})
	}
}

func Test_string(t *testing.T) {
	type test struct {
		name     string
		stringer fmt.Stringer
		want     string
	}
	tests := []test{
		{
			name:     "OperatorLogLevelDebug",
			stringer: &testOperatorLogLevelDebug,
			want:     "--zap-log-level=debug",
		},
		{
			name:     "OperatorLogLevelInfo",
			stringer: &testOperatorLogLevelInfo,
			want:     "--zap-log-level=info",
		},
		{
			name:     "OperatorLogLevelError",
			stringer: &testOperatorLogLevelError,
			want:     "--zap-log-level=error",
		},
		{
			name:     "LogFormatJSON",
			stringer: &testLogFormatJSON,
			want:     "--zap-encoder=json",
		},
		{
			name:     "LogFormatConsole",
			stringer: &testLogFormatConsole,
			want:     "--zap-encoder=console",
		},
		{
			name:     "TimeEncodingEpoch",
			stringer: &testTimeEncodingEpoch,
			want:     "--zap-time-encoding=epoch",
		},
		{
			name:     "TimeEncodingMillis",
			stringer: &testTimeEncodingMillis,
			want:     "--zap-time-encoding=millis",
		},
		{
			name:     "TimeEncodingNano",
			stringer: &testTimeEncodingNano,
			want:     "--zap-time-encoding=nano",
		},
		{
			name:     "TimeEncodingISO8601",
			stringer: &testTimeEncodingISO8601,
			want:     "--zap-time-encoding=iso8601",
		},
		{
			name:     "TimeEncodingRFC3339",
			stringer: &testTimeEncodingRFC3339,
			want:     "--zap-time-encoding=rfc3339",
		},
		{
			name:     "TimeEncodingRFC3339Nano",
			stringer: &testTimeEncodingRFC3339Nano,
			want:     "--zap-time-encoding=rfc3339nano",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.stringer.String()
			if got != tt.want {
				t.Errorf("String() = %s, want %s", got, tt.want)
			}
		})
	}
}

func Test_LoggingCommonCfg_Sanitize(t *testing.T) {
	t.Run("should sanitize text format to console", func(t *testing.T) {
		format := LogFormat("text")
		cfg := LoggingCommonCfg{
			Format: &format,
		}
		cfg.Sanitize()
		if *cfg.Format != LogFormatConsole {
			t.Errorf("Sanitize() format = %s, want %s", *cfg.Format, LogFormatConsole)
		}
	})

	t.Run("should handle nil format", func(t *testing.T) {
		cfg := LoggingCommonCfg{
			Format: nil,
		}
		cfg.Sanitize() // should not panic
	})
}

func TestReadAddonCfg(t *testing.T) {
	tests := []struct {
		name        string
		annotations map[string]string
		want        AddonCfg
	}{
		{"nil annotations", nil, AddonCfg{}},
		{"empty annotations", map[string]string{}, AddonCfg{}},
		{
			"enabled",
			map[string]string{
				AnnotationAddonEnabled: "true",
			},
			AddonCfg{Enabled: true},
		},
		{
			// SECURITY (#1014): the removed addon-namespace annotation must be
			// inert. A value supplied here must not end up anywhere in AddonCfg.
			"addon-namespace annotation is ignored",
			map[string]string{
				AnnotationAddonEnabled:                 "true",
				"keda.kyma-project.io/addon-namespace": "attacker-ns",
			},
			AddonCfg{Enabled: true},
		},
		{
			"enabled case insensitive",
			map[string]string{AnnotationAddonEnabled: "True"},
			AddonCfg{Enabled: true},
		},
		{
			"disabled explicitly",
			map[string]string{AnnotationAddonEnabled: "false"},
			AddonCfg{Enabled: false},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			instance := &Keda{ObjectMeta: metav1.ObjectMeta{Annotations: tt.annotations}}
			require.Equal(t, tt.want, ReadAddonCfg(instance))
		})
	}
}

func TestEffectiveNamespace(t *testing.T) {
	t.Run("always returns the hardcoded dedicated namespace", func(t *testing.T) {
		require.Equal(t, "keda-http-addon-system", DefaultAddonNamespace)
		require.Equal(t, DefaultAddonNamespace, AddonCfg{}.EffectiveNamespace())
		require.Equal(t, DefaultAddonNamespace, AddonCfg{Enabled: true}.EffectiveNamespace())
	})
}

// envByName returns the value of the first env var with the given name, and
// whether it was present. For protected vars that use a fieldRef (POD_NAME,
// POD_NAMESPACE) the value is empty but the presence flag and ValueFrom matter.
func envByName(envs EnvVars, name string) (corev1.EnvVar, bool) {
	for _, e := range envs {
		if e.Name == name {
			return e, true
		}
	}
	return corev1.EnvVar{}, false
}

// countByName counts how many entries carry the given name.
func countByName(envs EnvVars, name string) int {
	n := 0
	for _, e := range envs {
		if e.Name == name {
			n++
		}
	}
	return n
}

func Test_EnvVars_Sanitize(t *testing.T) {
	t.Run("nil pointer does not panic and stays nil", func(t *testing.T) {
		var v *EnvVars
		require.NotPanics(t, func() { v.Sanitize() })
	})

	t.Run("empty list gets all six reserved defaults", func(t *testing.T) {
		v := EnvVars{}
		v.Sanitize()

		require.Len(t, v, 6)
		for _, name := range []string{
			"WATCH_NAMESPACE", "POD_NAME", "POD_NAMESPACE", "OPERATOR_NAME",
			"KEDA_HTTP_DEFAULT_TIMEOUT", "KEDA_HTTP_MIN_TLS_VERSION",
		} {
			_, ok := envByName(v, name)
			require.Truef(t, ok, "reserved var %s must be present", name)
			require.Equalf(t, 1, countByName(v, name), "reserved var %s must appear exactly once", name)
		}
	})

	// SECURITY (#1038): a Keda CR editor must not be able to override a protected
	// reserved var. A user-supplied WATCH_NAMESPACE / POD_NAME / POD_NAMESPACE /
	// OPERATOR_NAME must be dropped and replaced by the safe default.
	t.Run("protected var supplied by user is replaced by the safe default", func(t *testing.T) {
		v := EnvVars{
			{Name: "WATCH_NAMESPACE", Value: "attacker-ns"},
			{Name: "OPERATOR_NAME", Value: "evil-operator"},
			{Name: "POD_NAME", Value: "spoofed-pod"},
			{Name: "POD_NAMESPACE", Value: "spoofed-ns"},
		}
		v.Sanitize()

		wn, ok := envByName(v, "WATCH_NAMESPACE")
		require.True(t, ok)
		require.Equal(t, "", wn.Value, "WATCH_NAMESPACE must be the empty-string default, not the user value")
		require.Equal(t, 1, countByName(v, "WATCH_NAMESPACE"))

		on, ok := envByName(v, "OPERATOR_NAME")
		require.True(t, ok)
		require.Equal(t, "keda-operator", on.Value, "OPERATOR_NAME must be the fixed default")
		require.Equal(t, 1, countByName(v, "OPERATOR_NAME"))

		pn, ok := envByName(v, "POD_NAME")
		require.True(t, ok)
		require.Equal(t, "", pn.Value)
		require.NotNil(t, pn.ValueFrom, "POD_NAME must use the fieldRef default, not the user string value")
		require.Equal(t, "metadata.name", pn.ValueFrom.FieldRef.FieldPath)

		pns, ok := envByName(v, "POD_NAMESPACE")
		require.True(t, ok)
		require.NotNil(t, pns.ValueFrom)
		require.Equal(t, "metadata.namespace", pns.ValueFrom.FieldRef.FieldPath)
	})

	// Zero regression: documented tuning knobs stay user-overridable.
	t.Run("non-protected reserved vars keep the user value", func(t *testing.T) {
		v := EnvVars{
			{Name: "KEDA_HTTP_MIN_TLS_VERSION", Value: "TLS13"},
			{Name: "KEDA_HTTP_DEFAULT_TIMEOUT", Value: "5000"},
		}
		v.Sanitize()

		tls, ok := envByName(v, "KEDA_HTTP_MIN_TLS_VERSION")
		require.True(t, ok)
		require.Equal(t, "TLS13", tls.Value, "documented TLS override must be preserved")
		require.Equal(t, 1, countByName(v, "KEDA_HTTP_MIN_TLS_VERSION"))

		to, ok := envByName(v, "KEDA_HTTP_DEFAULT_TIMEOUT")
		require.True(t, ok)
		require.Equal(t, "5000", to.Value, "documented timeout override must be preserved")
		require.Equal(t, 1, countByName(v, "KEDA_HTTP_DEFAULT_TIMEOUT"))
	})

	// Zero regression: arbitrary user env vars are untouched and the full set of
	// reserved defaults is still appended.
	t.Run("arbitrary user vars are preserved alongside reserved defaults", func(t *testing.T) {
		v := EnvVars{
			{Name: "MY_CUSTOM", Value: "hello"},
			{Name: "ANOTHER", ValueFrom: &corev1.EnvVarSource{
				SecretKeyRef: &corev1.SecretKeySelector{Key: "k"},
			}},
		}
		v.Sanitize()

		mc, ok := envByName(v, "MY_CUSTOM")
		require.True(t, ok)
		require.Equal(t, "hello", mc.Value)

		an, ok := envByName(v, "ANOTHER")
		require.True(t, ok)
		require.NotNil(t, an.ValueFrom.SecretKeyRef)

		for _, name := range []string{
			"WATCH_NAMESPACE", "POD_NAME", "POD_NAMESPACE", "OPERATOR_NAME",
			"KEDA_HTTP_DEFAULT_TIMEOUT", "KEDA_HTTP_MIN_TLS_VERSION",
		} {
			require.Equalf(t, 1, countByName(v, name), "reserved var %s must be present exactly once", name)
		}
		require.Len(t, v, 8, "2 user vars + 6 reserved defaults")
	})

	// A Deployment env list must carry each name once. Duplicate user entries
	// (protected or not) must collapse; the first occurrence of a non-protected
	// name wins, protected names are fully stripped and replaced by the default.
	t.Run("duplicate names collapse to exactly one entry", func(t *testing.T) {
		v := EnvVars{
			{Name: "KEDA_HTTP_DEFAULT_TIMEOUT", Value: "5000"},
			{Name: "KEDA_HTTP_DEFAULT_TIMEOUT", Value: "9999"},
			{Name: "MY_CUSTOM", Value: "first"},
			{Name: "MY_CUSTOM", Value: "second"},
			{Name: "WATCH_NAMESPACE", Value: "attacker-a"},
			{Name: "WATCH_NAMESPACE", Value: "attacker-b"},
		}
		v.Sanitize()

		to, ok := envByName(v, "KEDA_HTTP_DEFAULT_TIMEOUT")
		require.True(t, ok)
		require.Equal(t, "5000", to.Value, "first occurrence of a non-protected var wins")
		require.Equal(t, 1, countByName(v, "KEDA_HTTP_DEFAULT_TIMEOUT"))

		mc, ok := envByName(v, "MY_CUSTOM")
		require.True(t, ok)
		require.Equal(t, "first", mc.Value)
		require.Equal(t, 1, countByName(v, "MY_CUSTOM"))

		wn, ok := envByName(v, "WATCH_NAMESPACE")
		require.True(t, ok)
		require.Equal(t, "", wn.Value, "protected var is the safe default regardless of how many times supplied")
		require.Equal(t, 1, countByName(v, "WATCH_NAMESPACE"))

		// Every name present exactly once overall.
		seen := map[string]int{}
		for _, e := range v {
			seen[e.Name]++
		}
		for name, n := range seen {
			require.Equalf(t, 1, n, "name %s must appear exactly once", name)
		}
	})

	// Idempotency: the resulting set is stable. Sanitize may reorder (it strips
	// protected user entries and re-appends the defaults), but running it again
	// must not add, drop, or change any entry.
	t.Run("is idempotent as a set", func(t *testing.T) {
		v := EnvVars{
			{Name: "WATCH_NAMESPACE", Value: "attacker-ns"},
			{Name: "MY_CUSTOM", Value: "hello"},
		}
		v.Sanitize()
		first := make(EnvVars, len(v))
		copy(first, v)
		v.Sanitize()
		require.ElementsMatch(t, first, v)
		require.Len(t, v, len(first))
	})
}

func TestSetAnnotation(t *testing.T) {
	t.Run("set on nil annotations", func(t *testing.T) {
		instance := &Keda{}
		SetAnnotation(instance, "key", "value")
		require.Equal(t, "value", instance.GetAnnotations()["key"])
	})
	t.Run("update existing", func(t *testing.T) {
		instance := &Keda{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{"key": "old"}}}
		SetAnnotation(instance, "key", "new")
		require.Equal(t, "new", instance.GetAnnotations()["key"])
	})
	t.Run("delete when empty value", func(t *testing.T) {
		instance := &Keda{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{"key": "val"}}}
		SetAnnotation(instance, "key", "")
		_, exists := instance.GetAnnotations()["key"]
		require.False(t, exists)
	})
}
