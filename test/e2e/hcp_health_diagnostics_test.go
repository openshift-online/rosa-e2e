//go:build E2Etests

package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/ginkgo/v2/types"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
	"k8s.io/utils/ptr"

	"github.com/openshift-online/rosa-e2e/pkg/framework"
	"github.com/openshift-online/rosa-e2e/pkg/reporting"
)

var hcpHealthDiagnosticScope = reporting.HCPHealthScope{HCNamespace: "clusters", HCPNamespace: "clusters-example", ClusterName: "example"}

func hcpHealthFakeClients() (*fake.Clientset, *dynamicfake.FakeDynamicClient) {
	deployment := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "openshift-apiserver", Namespace: hcpHealthDiagnosticScope.HCPNamespace, Annotations: map[string]string{"private": diagnosticSensitive}},
		Spec: appsv1.DeploymentSpec{
			Replicas: ptr.To(int32(3)),
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "openshift-apiserver"}},
			Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "openshift-apiserver", Image: diagnosticSensitive}}}},
		},
		Status: appsv1.DeploymentStatus{Replicas: 3, ReadyReplicas: 1, AvailableReplicas: 1, UnavailableReplicas: 2},
	}
	dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
		{Group: "hypershift.openshift.io", Version: "v1beta1", Resource: "hostedclusters"}:      "HostedClusterList",
		{Group: "hypershift.openshift.io", Version: "v1beta1", Resource: "hostedcontrolplanes"}: "HostedControlPlaneList",
	})
	return fake.NewClientset(deployment), dyn
}

func hcpHealthObservation() *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "hypershift.openshift.io/v1beta1", "kind": "HostedCluster",
		"metadata": map[string]interface{}{"name": "example", "namespace": "clusters"},
		"status": map[string]interface{}{"conditions": []interface{}{
			map[string]interface{}{"type": "Available", "status": "False", "reason": diagnosticSensitive, "message": diagnosticSensitive},
		}},
	}}
}

// TestHCPHealthDiagnosticsDoesNotChangeVerdict covers the assertion-preserving contract:
// the collector runs only for a failed spec, a collection failure degrades to a warning
// naming a stage from the fixed set, and no error text ever reaches the output.
func TestHCPHealthDiagnosticsDoesNotChangeVerdict(t *testing.T) {
	for _, test := range []struct {
		name string
		// produce builds the collector error inside the subtest, so a case that needs a
		// temporary directory or an environment variable cannot leak either into the
		// other cases through the table literal.
		produce func(*testing.T) error
		failed  bool
		warning string
	}{
		{name: "passing"},
		{name: "failing", failed: true},
		{name: "unclassified error", failed: true, produce: func(*testing.T) error { return errors.New("private error must not be logged") }, warning: "stage: unknown"},
		{name: "scope unavailable", failed: true, produce: func(*testing.T) error { return collectHCPHealthFailureSnapshot(&framework.TestContext{}, nil) }, warning: "stage: scope-unavailable"},
		{name: "wrapped artifact failure", failed: true, produce: func(t *testing.T) error {
			return fmt.Errorf("private context: %w", hcpHealthArtifactFailure(t))
		}, warning: "stage: artifact-directory-unavailable"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var collectorErr error
			if test.produce != nil {
				collectorErr = test.produce(t)
			}
			var warning bytes.Buffer
			ginkgo.GinkgoWriter.TeeTo(&warning)
			defer ginkgo.GinkgoWriter.ClearTeeWriters()
			called := false
			collectHCPHealthFailureDiagnostics(test.failed, func() error { called = true; return collectorErr })
			if called != test.failed {
				t.Fatalf("collector called=%v for failed=%v", called, test.failed)
			}
			if strings.Contains(warning.String(), "private error") || strings.Contains(warning.String(), "private context") {
				t.Fatal("private error leaked to warning output")
			}
			if collectorErr == nil {
				if warning.Len() != 0 {
					t.Fatalf("unexpected warning: %q", warning.String())
				}
				return
			}
			if !strings.Contains(warning.String(), "WARNING") || !strings.Contains(warning.String(), test.warning) {
				t.Fatalf("warning %q does not report %q", warning.String(), test.warning)
			}
		})
	}
}

// TestHCPHealthDiagnosticsCannotFailAPassingSpec covers the strongest failure a collector
// could inflict on a spec. A passing spec never reaches the collector at all, so even a
// collector that panics outright cannot turn that spec red; the surrounding test would
// itself panic if the guard were removed.
func TestHCPHealthDiagnosticsCannotFailAPassingSpec(t *testing.T) {
	defer func() {
		if recovered := recover(); recovered != nil {
			t.Fatalf("a passing spec reached the collector: %v", recovered)
		}
	}()
	collectHCPHealthFailureDiagnostics(false, func() error { panic("the collector must not run for a passing spec") })
}

// TestHCPHealthDiagnosticsContainsAPanic covers the failing-spec half: a collector that
// panics must not escape the cleanup, because an escaping panic becomes a second failure
// competing with the assertion the spec already recorded. The panic value is arbitrary
// text that has been through no projection, so it must not reach the output either; the
// warning reports only the fixed stage.
func TestHCPHealthDiagnosticsContainsAPanic(t *testing.T) {
	for _, test := range []struct {
		name  string
		panic any
	}{
		{name: "string value", panic: "PANIC_" + diagnosticSensitive},
		{name: "error value", panic: errors.New("PANIC_" + diagnosticSensitive)},
		{name: "runtime nil dereference", panic: nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			var warning bytes.Buffer
			ginkgo.GinkgoWriter.TeeTo(&warning)
			defer ginkgo.GinkgoWriter.ClearTeeWriters()

			// A panic escaping this call would surface as a second spec failure
			// competing with the assertion the spec already recorded.
			func() {
				defer func() {
					if recovered := recover(); recovered != nil {
						t.Fatalf("the panic escaped the cleanup: %v", recovered)
					}
				}()
				collectHCPHealthFailureDiagnostics(true, func() error {
					if test.panic == nil {
						// A real defect rather than an explicit panic value.
						var scope *reporting.HCPHealthScope
						_ = scope.ClusterName
						return nil
					}
					panic(test.panic)
				})
			}()
			if strings.Contains(warning.String(), diagnosticSensitive) || strings.Contains(warning.String(), "PANIC_") {
				t.Fatalf("the panic value was published: %q", warning.String())
			}
			if !strings.Contains(warning.String(), hcpHealthDiagnosticsWarning+hcpHealthStagePanicked) {
				t.Fatalf("warning %q does not report the fixed panic stage", warning.String())
			}
			// Exactly one warning line, so nothing competes with the spec's own failure.
			if lines := strings.Count(strings.TrimRight(warning.String(), "\n"), "\n"); lines != 0 {
				t.Fatalf("the cleanup emitted more than one line: %q", warning.String())
			}
		})
	}
}

// TestHCPHealthDiagnosticsPassesGinkgoControlFlowThrough pins the invariant that makes
// the recover safe to keep. Ginkgo signals Fail, Skip and AbortSuite by panicking with a
// types.GinkgoError; that is control flow, not a collector defect, so it must reach
// Ginkgo rather than being swallowed and reported as a panicking collector.
func TestHCPHealthDiagnosticsPassesGinkgoControlFlowThrough(t *testing.T) {
	var warning bytes.Buffer
	ginkgo.GinkgoWriter.TeeTo(&warning)
	defer ginkgo.GinkgoWriter.ClearTeeWriters()

	signal := types.GinkgoError{Heading: "Your Test Panicked"}
	var recovered any
	func() {
		defer func() { recovered = recover() }()
		collectHCPHealthFailureDiagnostics(true, func() error { panic(signal) })
	}()
	if got, ok := recovered.(types.GinkgoError); !ok || got.Heading != signal.Heading {
		t.Fatalf("a Ginkgo control-flow panic was swallowed: %#v", recovered)
	}
	if warning.Len() != 0 {
		t.Fatalf("control flow was reported as a collector panic: %q", warning.String())
	}
}

// TestHCPHealthDiagnosticsPartialReadKeepsTheVerdict covers the ordinary degraded case: a
// capture in which a read was denied still succeeds, so the cleanup stays silent and the
// spec's own assertion remains its only failure.
func TestHCPHealthDiagnosticsPartialReadKeepsTheVerdict(t *testing.T) {
	directory := t.TempDir()
	t.Setenv("ARTIFACT_DIR", directory)
	client, dyn := hcpHealthFakeClients()
	client.PrependReactor("get", "deployments", func(action clienttesting.Action) (bool, runtime.Object, error) {
		if action.(clienttesting.GetAction).GetName() == "openshift-oauth-apiserver" {
			return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "deployments"}, "openshift-oauth-apiserver", errors.New(diagnosticSensitive))
		}
		return false, nil, nil
	})

	var warning bytes.Buffer
	ginkgo.GinkgoWriter.TeeTo(&warning)
	defer ginkgo.GinkgoWriter.ClearTeeWriters()
	collectHCPHealthFailureDiagnostics(true, func() error {
		return reporting.WriteHCPFailureDiagnostics(context.Background(), client, dyn, hcpHealthDiagnosticScope, nil)
	})

	if warning.Len() != 0 {
		t.Fatalf("a denied read produced a warning that competes with the assertion: %q", warning.String())
	}
	paths, err := filepath.Glob(filepath.Join(directory, "hcp-health-failure-diagnostics", "*.json"))
	if err != nil || len(paths) != 1 {
		t.Fatalf("a denied read lost the whole snapshot: %v, %v", paths, err)
	}
	content, err := os.ReadFile(paths[0])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(content), diagnosticSensitive) {
		t.Fatal("the denial's error text reached the artifact")
	}
	var snapshot struct {
		ReadStatus map[string]string `json:"readStatus"`
	}
	if err := json.Unmarshal(content, &snapshot); err != nil {
		t.Fatal(err)
	}
	if snapshot.ReadStatus["deployment:openshift-oauth-apiserver"] != "access-denied" ||
		snapshot.ReadStatus["deployment:openshift-apiserver"] != "complete" {
		t.Fatalf("unexpected partial result: %+v", snapshot.ReadStatus)
	}
}

// hcpHealthArtifactFailure produces a real artifact error from the collector, so the
// warning test is pinned to an error the suite can actually receive, not to a literal.
func hcpHealthArtifactFailure(t *testing.T) error {
	t.Helper()
	blocked := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocked, nil, 0644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ARTIFACT_DIR", blocked)
	client, dyn := hcpHealthFakeClients()
	err := reporting.WriteHCPFailureDiagnostics(context.Background(), client, dyn, hcpHealthDiagnosticScope, nil)
	if err == nil {
		t.Fatal("expected an artifact failure")
	}
	return err
}

// TestHCPHealthSnapshotWithoutNamespaces covers the unavailable-data path: a spec that
// failed before its HCP namespaces resolved reports a stage instead of reading anything.
func TestHCPHealthSnapshotWithoutNamespaces(t *testing.T) {
	err := collectHCPHealthFailureSnapshot(&framework.TestContext{}, nil)
	if err == nil {
		t.Fatal("an unresolved scope was collected")
	}
	if stage := reporting.DiagnosticsStage(err); stage != "scope-unavailable" {
		t.Fatalf("unexpected stage: %q", stage)
	}
}

// TestHCPHealthDiagnosticsCleanupExecution exercises the registered cleanup: a failed
// spec writes one snapshot under the CI artifact path carrying the API server's replica
// availability and the conditions the verifier judged, a passing spec writes nothing, and
// neither outcome is altered by the capture.
func TestHCPHealthDiagnosticsCleanupExecution(t *testing.T) {
	for _, failed := range []bool{false, true} {
		t.Run(map[bool]string{false: "passing spec", true: "failed spec"}[failed], func(t *testing.T) {
			directory := t.TempDir()
			t.Setenv("ARTIFACT_DIR", directory)
			client, dyn := hcpHealthFakeClients()
			observed := hcpHealthObservation()
			var cleanup func()
			// verdict is assigned only after registration, so the cleanup must read the
			// spec outcome when it runs rather than when it was registered.
			verdict := false
			deferHCPHealthFailureDiagnostics(func(callback func()) { cleanup = callback }, func() bool { return verdict }, func() error {
				return reporting.WriteHCPFailureDiagnostics(context.Background(), client, dyn, hcpHealthDiagnosticScope, &reporting.HostedClusterObservation{Object: observed, ObservedAt: time.Now().UTC()})
			})
			if cleanup == nil {
				t.Fatal("failure cleanup was not registered")
			}
			verdict = failed
			cleanup()

			paths, err := filepath.Glob(filepath.Join(directory, "hcp-health-failure-diagnostics", "*.json"))
			if err != nil {
				t.Fatal(err)
			}
			if !failed {
				if len(paths) != 0 {
					t.Fatalf("passing spec performed capture: %v", paths)
				}
				if _, err := os.Stat(filepath.Join(directory, "hcp-health-failure-diagnostics")); !os.IsNotExist(err) {
					t.Fatal("passing spec created the artifact directory")
				}
				return
			}
			if len(paths) != 1 {
				t.Fatalf("expected one snapshot, got %v", paths)
			}
			content, err := os.ReadFile(paths[0])
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(content), diagnosticSensitive) {
				t.Fatal("sensitive field leaked into the snapshot")
			}
			var snapshot struct {
				CapturedAt    time.Time `json:"capturedAt"`
				HostedCluster struct {
					Source     string `json:"source"`
					Conditions []struct {
						Type   string `json:"type"`
						Status string `json:"status"`
					} `json:"conditions"`
				} `json:"hostedCluster"`
				Workloads []struct {
					Workload    string `json:"workload"`
					Ready       int32  `json:"ready"`
					Unavailable int32  `json:"unavailable"`
				} `json:"workloads"`
				ReadStatus map[string]string `json:"readStatus"`
			}
			if err := json.Unmarshal(content, &snapshot); err != nil {
				t.Fatal(err)
			}
			if snapshot.CapturedAt.IsZero() {
				t.Fatal("snapshot is not timestamped")
			}
			if snapshot.HostedCluster.Source != "verifier-observation" ||
				len(snapshot.HostedCluster.Conditions) != 1 ||
				snapshot.HostedCluster.Conditions[0].Type != "Available" ||
				snapshot.HostedCluster.Conditions[0].Status != "False" {
				t.Fatalf("the verifier's observation was not retained: %+v", snapshot.HostedCluster)
			}
			if len(snapshot.Workloads) != 2 || snapshot.Workloads[0].Workload != "openshift-apiserver" ||
				snapshot.Workloads[0].Ready != 1 || snapshot.Workloads[0].Unavailable != 2 {
				t.Fatalf("missing API server replica availability: %+v", snapshot.Workloads)
			}
			if snapshot.ReadStatus["deployment:openshift-apiserver"] != "complete" ||
				snapshot.ReadStatus["deployment:openshift-oauth-apiserver"] != "not-found" {
				t.Fatalf("missing read outcomes: %+v", snapshot.ReadStatus)
			}
		})
	}
}
