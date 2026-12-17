package addon

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestValidateVersion(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    string
		wantErr bool
	}{
		{"plain semver", "0.13.0", "0.13.0", false},
		{"with lowercase v", "v0.13.0", "0.13.0", false},
		{"with uppercase V", "V1.2.3", "1.2.3", false},
		{"invalid - text", "latest", "", true},
		{"invalid - partial", "1.2", "", true},
		{"invalid - empty", "", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ValidateVersion(tt.input)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}
}

func TestLoadResources(t *testing.T) {
	// bundledVersion must stay in sync with the files vendored under manifests/
	// and with api/v1alpha1.DefaultAddonVersion.
	const bundledVersion = "0.16.0"

	t.Run("loads vendored manifests with no network", func(t *testing.T) {
		objs, err := LoadResources(bundledVersion)
		require.NoError(t, err)
		// Upstream 0.16.0: the -crds.yaml file (2 CRDs) plus the main manifest
		// (23 docs, 2 of which are the same CRDs again) = 25 objects total.
		require.Len(t, objs, 25)
	})

	t.Run("accepts a leading v", func(t *testing.T) {
		withV, err := LoadResources("v" + bundledVersion)
		require.NoError(t, err)
		plain, err := LoadResources(bundledVersion)
		require.NoError(t, err)
		require.Len(t, withV, len(plain))
		// Same objects, not merely the same count: compare kind/name/namespace
		// in order so a bug that returned a different same-length set is caught.
		for i := range plain {
			require.Equal(t, plain[i].GroupVersionKind(), withV[i].GroupVersionKind(), "object %d GVK", i)
			require.Equal(t, plain[i].GetName(), withV[i].GetName(), "object %d name", i)
			require.Equal(t, plain[i].GetNamespace(), withV[i].GetNamespace(), "object %d namespace", i)
		}
	})

	t.Run("CRDs come first so dependent resources apply after them", func(t *testing.T) {
		objs, err := LoadResources(bundledVersion)
		require.NoError(t, err)

		// The invariant is ordering, not the exact CRD count: all CRDs must sit
		// at the front, before any non-CRD object. Upstream 0.16.0 happens to
		// ship the two add-on CRDs in BOTH the -crds.yaml file and the main
		// manifest, so the prefix is 4 CRDs today (2 + 2 duplicates). The
		// duplication is pre-existing (the old runtime fetch produced it too)
		// and harmless — SSA apply of the same CRD under the same field owner is
		// idempotent. Assert >= 2 so a future upstream that deduplicates does not
		// fail this test spuriously; the strict "no CRD after the prefix" loop
		// below is the real ordering guarantee.
		crdCount := 0
		for _, o := range objs {
			if o.GetKind() != "CustomResourceDefinition" {
				break
			}
			crdCount++
		}
		require.GreaterOrEqual(t, crdCount, 2, "both add-on CRDs must precede the component resources")

		// And no CRD may appear after the prefix (nothing interleaved).
		for _, o := range objs[crdCount:] {
			require.NotEqual(t, "CustomResourceDefinition", o.GetKind(),
				"no CRD may appear after the leading CRD block")
		}
	})

	t.Run("unknown version errors instead of silently returning nothing", func(t *testing.T) {
		_, err := LoadResources("9.9.9")
		require.Error(t, err)
		require.Contains(t, err.Error(), "not vendored")
	})

	t.Run("invalid version errors", func(t *testing.T) {
		_, err := LoadResources("not-a-version")
		require.Error(t, err)
	})
}
