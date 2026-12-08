//go:build E2Etests

package e2e

import (
	"context"
	"strings"
	"testing"

	. "github.com/onsi/gomega"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"

	"github.com/openshift-online/rosa-e2e/pkg/framework"
	"github.com/openshift-online/rosa-e2e/pkg/reporting"
	"github.com/openshift-online/rosa-e2e/pkg/verifiers"
)

const hostedClusterDiagnosticsHeader = "HostedCluster failure diagnostics"

func hostedClusterFixture(degraded string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "hypershift.openshift.io/v1beta1", "kind": "HostedCluster",
		"metadata": map[string]interface{}{"name": "example", "namespace": "clusters"},
		"status": map[string]interface{}{"conditions": []interface{}{
			map[string]interface{}{"type": "Available", "status": "True"},
			map[string]interface{}{"type": "Degraded", "status": degraded, "reason": "UnavailableReplicas", "message": "unavailable replicas: 1"},
		}},
	}}
}

// TestHostedClusterDiagnosticsKeepsHealthVerdict pins the two properties the snapshot must not
// cost: Available=True with Degraded=False still passes and Degraded=True still fails, with the
// original failure text intact. The test context carries no management cluster clients, so it also
// covers the case where every diagnostic sub-query is unanswerable.
func TestHostedClusterDiagnosticsKeepsHealthVerdict(t *testing.T) {
	for _, test := range []struct {
		name        string
		degraded    string
		wantFailure bool
	}{
		{name: "degraded", degraded: "True", wantFailure: true},
		{name: "healthy", degraded: "False", wantFailure: false},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme(), hostedClusterFixture(test.degraded))
			describe := hostedClusterFailureDescription(framework.NewTestContext(nil, nil))
			described := 0
			// A local Gomega captures the failure instead of the suite-wide handler, which only
			// exists while Ginkgo is running the specs.
			var failure string
			NewGomega(func(message string, _ ...int) { failure = message }).
				Expect(verifiers.VerifyHostedClusterHealthy(context.Background(), client, "clusters", "example")).
				To(Succeed(), func() string { described++; return describe() })
			if test.wantFailure != (failure != "") {
				t.Fatalf("health verdict changed: failure=%q", failure)
			}
			if !test.wantFailure {
				if described != 0 {
					t.Fatalf("diagnostics collected %d times for a passing assertion", described)
				}
				return
			}
			if described != 1 {
				t.Fatalf("diagnostics collected %d times, want once", described)
			}
			message := failure
			if !strings.Contains(message, "Degraded=True") {
				t.Fatalf("original failure text is missing:\n%s", message)
			}
			if !strings.Contains(message, hostedClusterDiagnosticsHeader) || !strings.Contains(message, "readStatus") {
				t.Fatalf("diagnostics are missing from the failure output:\n%s", message)
			}
		})
	}
}

// TestDiagnosticNamespacesOf pins the field mapping, which the verdict test cannot reach because
// a TestContext carries no namespaces unless a management cluster resolved them.
func TestDiagnosticNamespacesOf(t *testing.T) {
	for _, test := range []struct {
		name     string
		resolved *framework.HCPNamespaces
		want     reporting.MCNamespaces
	}{
		{name: "unresolved", resolved: nil, want: reporting.MCNamespaces{}},
		{
			name:     "resolved",
			resolved: &framework.HCPNamespaces{HCNamespace: "ocm-staging-2abc3def", HCPNamespace: "ocm-staging-2abc3def-example", ClusterName: "example"},
			want:     reporting.MCNamespaces{HCNamespace: "ocm-staging-2abc3def", HCPNamespace: "ocm-staging-2abc3def-example", ClusterName: "example"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := diagnosticNamespacesOf(test.resolved); got != test.want {
				t.Fatalf("namespaces are %+v, want %+v", got, test.want)
			}
		})
	}
}
