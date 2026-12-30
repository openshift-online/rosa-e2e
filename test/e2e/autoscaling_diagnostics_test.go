//go:build E2Etests

package e2e

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onsi/ginkgo/v2"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/openshift-online/rosa-e2e/pkg/framework"
	"github.com/openshift-online/rosa-e2e/pkg/reporting"
)

const autoscalingDiagnosticsSensitive = "AUTOSCALING_HOOK_SENSITIVE"

// TestAutoscalingFailureDiagnosticsDoesNotChangeVerdict is the hook's contract: the
// collector runs only for a failed spec, every failure to capture is reported as a bare
// stage, a panicking collector is contained, and nothing escapes to the spec's result.
func TestAutoscalingFailureDiagnosticsDoesNotChangeVerdict(t *testing.T) {
	for _, test := range []struct {
		name    string
		failed  bool
		err     error
		panics  bool
		warning string
	}{
		{name: "passing spec"},
		{name: "failed spec, snapshot written", failed: true},
		{name: "unclassified error", failed: true, err: errors.New("private error " + autoscalingDiagnosticsSensitive), warning: "stage: unknown"},
		{name: "scope unavailable", failed: true, err: collectAutoscalingFailureSnapshot(&framework.TestContext{}, "workers", "e2e-autoscaling-test"), warning: "stage: scope-unavailable"},
		{name: "wrapped artifact failure", failed: true, err: fmt.Errorf("private context %s: %w", autoscalingDiagnosticsSensitive, autoscalingArtifactFailure(t)), warning: "stage: artifact-directory-unavailable"},
		{name: "panicking collector", failed: true, panics: true, warning: "stage: collector-panicked"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var warning bytes.Buffer
			ginkgo.GinkgoWriter.TeeTo(&warning)
			defer ginkgo.GinkgoWriter.ClearTeeWriters()
			called := false
			collect := func() error {
				called = true
				if test.panics {
					panic("collector panicked " + autoscalingDiagnosticsSensitive)
				}
				return test.err
			}

			// The hook must never propagate anything to the caller; a panic escaping here
			// would abort teardown and bury the assertion that actually failed.
			collectAutoscalingFailureDiagnostics(test.failed, collect)

			if called != test.failed {
				t.Fatalf("collector called=%v for failed=%v", called, test.failed)
			}
			if strings.Contains(warning.String(), autoscalingDiagnosticsSensitive) {
				t.Fatalf("private detail leaked to the warning: %q", warning.String())
			}
			if test.warning == "" {
				if warning.Len() != 0 {
					t.Fatalf("unexpected warning: %q", warning.String())
				}
				return
			}
			if !strings.Contains(warning.String(), "WARNING") {
				t.Fatal("missing best-effort warning")
			}
			if !strings.Contains(warning.String(), test.warning) {
				t.Fatalf("warning %q does not report %q", warning.String(), test.warning)
			}
		})
	}
}

// autoscalingArtifactFailure produces a real artifact error from the collector, so the
// warning test is pinned to an error the suite can actually receive.
func autoscalingArtifactFailure(t *testing.T) error {
	t.Helper()
	blocked := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocked, nil, 0644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ARTIFACT_DIR", blocked)
	err := reporting.WriteAutoscalingFailureDiagnostics(context.Background(), fake.NewClientset(), nil, nil,
		reporting.AutoscalingScope{WorkloadNamespace: "e2e-autoscaling-test", NodePoolID: "workers"}, nil)
	if err == nil {
		t.Fatal("expected an artifact failure")
	}
	return err
}

// TestAutoscalingFailureSnapshotWithoutContext covers a spec that failed before it
// initialized any client: the snapshot reports a stage and reads nothing, including from
// OCM, rather than dereferencing an unset context.
func TestAutoscalingFailureSnapshotWithoutContext(t *testing.T) {
	directory := t.TempDir()
	t.Setenv("ARTIFACT_DIR", directory)
	err := collectAutoscalingFailureSnapshot(&framework.TestContext{}, "workers", "e2e-autoscaling-test")
	if stage := reporting.DiagnosticsStage(err); stage != "scope-unavailable" {
		t.Fatalf("unexpected stage: %q", stage)
	}
	if _, err := os.Stat(filepath.Join(directory, "autoscaling-failure-diagnostics")); !os.IsNotExist(err) {
		t.Fatal("an unavailable scope created the artifact directory")
	}
	if state := autoscalingOCMNodePoolState(&framework.TestContext{}, "workers"); state != nil {
		t.Fatalf("OCM state was invented without a connection: %+v", state)
	}
}

// TestAutoscalingFailureDiagnosticsRunsBeforeNamespaceCleanup pins the registration
// order the spec depends on. Ginkgo runs DeferCleanup callbacks last-in-first-out, so
// registering the snapshot after the namespace cleanup is what makes it observe the load
// pods before they are deleted.
func TestAutoscalingFailureDiagnosticsRunsBeforeNamespaceCleanup(t *testing.T) {
	var registered []func()
	register := func(cleanup func()) { registered = append(registered, cleanup) }

	var order []string
	// The spec registers the namespace cleanup first.
	register(func() { order = append(order, "namespace-cleanup") })
	// ...and the snapshot second, exactly as autoscaling_test.go does.
	deferAutoscalingFailureDiagnostics(register, func() bool { return true }, func() error {
		order = append(order, "snapshot")
		return nil
	})

	for i := len(registered) - 1; i >= 0; i-- {
		registered[i]()
	}
	if len(order) != 2 || order[0] != "snapshot" || order[1] != "namespace-cleanup" {
		t.Fatalf("cleanup order was %v, want the snapshot before the namespace deletion", order)
	}
}

// TestAutoscalingFailureDiagnosticsCaptureExecution exercises the registered cleanup
// end to end over a fake guest cluster: a failed spec records the unschedulable load
// pods before teardown, a passing spec records nothing at all, and neither outcome is
// altered by the capture.
func TestAutoscalingFailureDiagnosticsCaptureExecution(t *testing.T) {
	for _, failed := range []bool{false, true} {
		name := map[bool]string{false: "passing spec", true: "failed spec"}[failed]
		t.Run(name, func(t *testing.T) {
			directory := t.TempDir()
			t.Setenv("ARTIFACT_DIR", directory)
			client := fake.NewClientset(&corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: "autoscaling-load-1", Namespace: "e2e-autoscaling-test"},
				Status: corev1.PodStatus{
					Phase: corev1.PodPending,
					Conditions: []corev1.PodCondition{{
						Type: corev1.PodScheduled, Status: corev1.ConditionFalse, Reason: "Unschedulable",
					}},
				},
			})

			var cleanup func()
			// verdict is assigned only after registration, so the cleanup must read the
			// spec outcome when it runs rather than when it was registered.
			verdict := false
			deferAutoscalingFailureDiagnostics(func(callback func()) { cleanup = callback }, func() bool { return verdict }, func() error {
				return reporting.WriteAutoscalingFailureDiagnostics(context.Background(), client, nil, nil,
					reporting.AutoscalingScope{WorkloadNamespace: "e2e-autoscaling-test", NodePoolID: "workers"}, nil)
			})
			if cleanup == nil {
				t.Fatal("failure cleanup was not registered")
			}
			verdict = failed
			cleanup()

			paths, err := filepath.Glob(filepath.Join(directory, "autoscaling-failure-diagnostics", "*.json"))
			if err != nil {
				t.Fatal(err)
			}
			if !failed {
				if len(paths) != 0 {
					t.Fatalf("passing spec performed a capture: %v", paths)
				}
				if _, err := os.Stat(filepath.Join(directory, "autoscaling-failure-diagnostics")); !os.IsNotExist(err) {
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
			if !strings.Contains(string(content), `"unschedulable": 1`) {
				t.Fatalf("snapshot did not record the unschedulable pod:\n%s", content)
			}
		})
	}
}
