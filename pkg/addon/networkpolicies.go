package addon

import (
	"fmt"
	"os"

	yamlutil "github.com/kyma-project/keda-manager/pkg/yaml"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

const addonNetworkPoliciesFile = "keda-addon-networkpolicies.yaml"

// NetworkPolicies returns the NetworkPolicy objects required for the http-add-on
// components (scaler, interceptor, operator) to function correctly.
// Unlike the add-on CRDs and component manifest (issue #1010, go:embed in
// addon.go), this file is NOT embedded: it is read with os.Open from the
// process working directory, where the Dockerfile COPYs it. The namespace of
// each policy is overridden to the given value. Keeping it a loose COPY'd file
// is deliberate and out of scope for #1010.
func NetworkPolicies(namespace string) []unstructured.Unstructured {
	f, err := os.Open(addonNetworkPoliciesFile)
	if err != nil {
		panic(fmt.Sprintf("failed to open %s: %v", addonNetworkPoliciesFile, err))
	}
	defer f.Close()

	objs, err := yamlutil.LoadData(f)
	if err != nil {
		panic(fmt.Sprintf("failed to parse %s: %v", addonNetworkPoliciesFile, err))
	}

	for i := range objs {
		objs[i].SetNamespace(namespace)
	}

	return objs
}
