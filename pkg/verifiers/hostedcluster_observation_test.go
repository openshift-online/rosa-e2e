package verifiers

import (
	"context"
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"
)

func observationHostedClusterWithoutStatus() *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "hypershift.openshift.io/v1beta1", "kind": "HostedCluster",
		"metadata": map[string]interface{}{"name": "example", "namespace": "clusters"},
	}}
}

func observationHostedCluster(conditions ...map[string]interface{}) *unstructured.Unstructured {
	entries := make([]interface{}, 0, len(conditions))
	for _, condition := range conditions {
		entries = append(entries, condition)
	}
	return &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "hypershift.openshift.io/v1beta1", "kind": "HostedCluster",
		"metadata": map[string]interface{}{"name": "example", "namespace": "clusters"},
		"status":   map[string]interface{}{"conditions": entries},
	}}
}

// TestObserveHostedClusterHealthKeepsVerdict pins the verdict to the criteria the spec
// applied before failure diagnostics were wired onto it: Available=True and
// Degraded=False, both conditions required to be present, judged from exactly one read
// and with no retry or grace period. The expectations are stated independently of the
// implementation, so collapsing the two entry points onto one another cannot hide a
// change in which clusters the suite accepts.
func TestObserveHostedClusterHealthKeepsVerdict(t *testing.T) {
	for _, test := range []struct {
		name    string
		object  *unstructured.Unstructured
		healthy bool
		reports string
	}{
		{
			name:    "available and not degraded",
			object:  observationHostedCluster(map[string]interface{}{"type": "Available", "status": "True"}, map[string]interface{}{"type": "Degraded", "status": "False"}),
			healthy: true,
		},
		{
			name:    "degraded",
			object:  observationHostedCluster(map[string]interface{}{"type": "Available", "status": "True"}, map[string]interface{}{"type": "Degraded", "status": "True"}),
			reports: "Degraded=True",
		},
		{
			name:    "unavailable",
			object:  observationHostedCluster(map[string]interface{}{"type": "Available", "status": "False"}, map[string]interface{}{"type": "Degraded", "status": "False"}),
			reports: "Available=False",
		},
		{
			name:    "available condition absent",
			object:  observationHostedCluster(map[string]interface{}{"type": "Degraded", "status": "False"}),
			reports: "Available condition not found",
		},
		{
			name:    "degraded condition absent",
			object:  observationHostedCluster(map[string]interface{}{"type": "Available", "status": "True"}),
			reports: "Degraded condition not found",
		},
		{
			name:    "condition list empty",
			object:  observationHostedCluster(),
			reports: "Available condition not found",
		},
		{
			name:    "status absent",
			object:  observationHostedClusterWithoutStatus(),
			reports: "has no status conditions",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme(), test.object)
			observed, observedAt, err := ObserveHostedClusterHealth(context.Background(), client, "clusters", "example")

			if test.healthy && err != nil {
				t.Fatalf("healthy HostedCluster rejected: %v", err)
			}
			if !test.healthy {
				if err == nil {
					t.Fatal("unhealthy HostedCluster accepted")
				}
				if !strings.Contains(err.Error(), test.reports) {
					t.Fatalf("verdict %q does not report %q", err, test.reports)
				}
			}
			if observed == nil || observed.GetName() != "example" {
				t.Fatalf("the judged HostedCluster was not returned: %+v", observed)
			}
			if observedAt.IsZero() {
				t.Fatal("the observation is not timestamped")
			}
			// One read and no re-read is what makes the verdict free of any retry or
			// grace period that diagnostics could have introduced.
			if actions := client.Actions(); len(actions) != 1 || actions[0].GetVerb() != "get" {
				t.Fatalf("observation changed the read pattern: %v", actions)
			}

			// The public wrapper the rest of the suite calls must report the same verdict.
			wrapper := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme(), test.object)
			if verified := VerifyHostedClusterHealthy(context.Background(), wrapper, "clusters", "example"); (verified == nil) != test.healthy {
				t.Fatalf("VerifyHostedClusterHealthy disagrees with the expected verdict: %v", verified)
			}
		})
	}
}

// TestObserveHostedClusterHealthReadFailure covers the read-failure path: no object is
// returned and the error is the one the original verifier produced.
func TestObserveHostedClusterHealthReadFailure(t *testing.T) {
	client := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme())
	client.PrependReactor("get", "hostedclusters", func(clienttesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewNotFound(hostedClusterGVR.GroupResource(), "example")
	})
	observed, observedAt, err := ObserveHostedClusterHealth(context.Background(), client, "clusters", "example")
	if observed != nil {
		t.Fatal("a failed read returned an object")
	}
	if observedAt.IsZero() {
		t.Fatal("a failed read is not timestamped")
	}
	if err == nil || !strings.Contains(err.Error(), "getting HostedCluster clusters/example") {
		t.Fatalf("unexpected error: %v", err)
	}
}
