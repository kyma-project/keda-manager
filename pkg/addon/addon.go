// Package addon handles loading and managing the KEDA HTTP add-on resources.
//
// The add-on manifests (CRDs + components) are vendored under manifests/ and
// compiled into the binary via go:embed, so the operator installs the add-on
// fully offline instead of fetching from GitHub at reconcile time (issue #1010).
// Bump the vendored version with hack/update-addon-manifests.sh.
package addon

import (
	"embed"
	"fmt"
	"regexp"
	"strings"

	"github.com/kyma-project/keda-manager/pkg/yaml"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// manifestsFS holds the vendored add-on manifests. The glob intentionally
// matches only *.yaml so the sibling SHA256SUMS file is not embedded.
//
//go:embed manifests/*.yaml
var manifestsFS embed.FS

const manifestsDir = "manifests"

// versionRe validates a semver-like version without a leading "v". Anchored at
// both ends so a trailing path-traversal or suffix (e.g. "0.16.0/../x") is
// rejected here rather than relying on embed.FS to contain it.
var versionRe = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)

// ValidateVersion trims a leading "v"/"V" and returns an error if the result is
// not a valid MAJOR.MINOR.PATCH string. The anchored regex also rejects
// path-traversal input before it is used to derive the embedded filename in
// LoadResources; embed.FS additionally refuses to resolve "..", so this is
// defense in depth, not the sole guard.
func ValidateVersion(version string) (string, error) {
	version = strings.TrimPrefix(strings.TrimPrefix(version, "v"), "V")
	if !versionRe.MatchString(version) {
		return "", fmt.Errorf("addon version %q is not a valid semver (expected format: MAJOR.MINOR.PATCH)", version)
	}
	return version, nil
}

// LoadResources returns the vendored http-add-on CRDs and manifest for the
// given version, parsed into unstructured objects with the CRDs first so they
// are applied before the resources that depend on them.
//
// The manifests are read from the embedded filesystem — there is no network
// access. If the requested version is not vendored (e.g. a cluster recorded an
// older AnnotationAddonInstalledVersion that a later build dropped), it returns
// an explicit error rather than silently installing/deleting nothing.
func LoadResources(version string) ([]unstructured.Unstructured, error) {
	version, err := ValidateVersion(version)
	if err != nil {
		return nil, err
	}

	crdFile := fmt.Sprintf("%s/keda-add-ons-http-%s-crds.yaml", manifestsDir, version)
	manifestFile := fmt.Sprintf("%s/keda-add-ons-http-%s.yaml", manifestsDir, version)

	crdObjs, err := loadEmbedded(crdFile, version)
	if err != nil {
		return nil, fmt.Errorf("failed to load addon CRDs: %w", err)
	}

	objs, err := loadEmbedded(manifestFile, version)
	if err != nil {
		return nil, fmt.Errorf("failed to load addon manifest: %w", err)
	}

	// CRDs first: the manifest's custom resources depend on them. yaml.LoadData
	// already floats CRD docs to the front within a single file; keeping the CRD
	// file ahead of the manifest file preserves that order across both.
	return append(crdObjs, objs...), nil
}

// loadEmbedded reads one vendored file and parses it into unstructured objects.
func loadEmbedded(name, version string) ([]unstructured.Unstructured, error) {
	data, err := manifestsFS.ReadFile(name)
	if err != nil {
		return nil, fmt.Errorf("addon manifests for version %s are not vendored (%s): %w (run hack/update-addon-manifests.sh)", version, name, err)
	}

	objs, err := yaml.LoadData(strings.NewReader(string(data)))
	if err != nil {
		return nil, fmt.Errorf("failed to parse %s: %w", name, err)
	}

	return objs, nil
}
