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

	"github.com/onsi/ginkgo/v2"
	"github.com/openshift-online/rosa-e2e/pkg/framework"
	"github.com/openshift-online/rosa-e2e/pkg/reporting"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"
)

const diagnosticSensitive = "SENSITIVE_SENTINEL"

var diagnosticScope = reporting.MCNamespaces{HCPNamespace: "hcp", HCNamespace: "clusters", ClusterName: "example"}

func TestMCFailureDiagnosticsDoesNotChangeVerdict(t *testing.T) {
	for _, test := range []struct {
		name    string
		failed  bool
		err     error
		warning string
	}{
		{name: "passing"},
		{name: "failing", failed: true},
		{name: "unclassified error", failed: true, err: errors.New("private error must not be logged"), warning: "stage: unknown"},
		{name: "scope unavailable", failed: true, err: collectMCFailureSnapshot(&framework.TestContext{}), warning: "stage: scope-unavailable"},
		{name: "wrapped artifact failure", failed: true, err: fmt.Errorf("private context: %w", artifactFailure(t)), warning: "stage: artifact-directory-unavailable"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var warning bytes.Buffer
			ginkgo.GinkgoWriter.TeeTo(&warning)
			defer ginkgo.GinkgoWriter.ClearTeeWriters()
			called := false
			collectMCFailureDiagnostics(test.failed, func() error { called = true; return test.err })
			if called != test.failed {
				t.Fatalf("collector called=%v for failed=%v", called, test.failed)
			}
			if strings.Contains(warning.String(), "private error") || strings.Contains(warning.String(), "private context") {
				t.Fatal("private error leaked to warning output")
			}
			if test.err == nil {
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

// artifactFailure produces a real artifact error from the collector, so the warning test
// is pinned to an error the suite can actually receive rather than to a literal.
func artifactFailure(t *testing.T) error {
	t.Helper()
	blocked := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocked, nil, 0644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ARTIFACT_DIR", blocked)
	err := reporting.WriteMCFailureDiagnostics(context.Background(), fake.NewClientset(), dynamicfake.NewSimpleDynamicClient(runtime.NewScheme()), diagnosticScope)
	if err == nil {
		t.Fatal("expected an artifact failure")
	}
	return err
}

// TestMCFailureSnapshotWithoutNamespaces covers the unavailable-data path: a spec that
// failed before its HCP namespaces resolved reports a stage instead of reading anything.
func TestMCFailureSnapshotWithoutNamespaces(t *testing.T) {
	err := collectMCFailureSnapshot(&framework.TestContext{})
	if err == nil {
		t.Fatal("an unresolved scope was collected")
	}
	if stage := reporting.DiagnosticsStage(err); stage != "scope-unavailable" {
		t.Fatalf("unexpected stage: %q", stage)
	}
}

// TestMCFailureDiagnosticsCleanupExecution exercises the registered cleanup over a fake
// management cluster: a failed spec captures the audit-webhook deployment's presence and
// readiness before teardown, an absent deployment is distinguishable from an unreadable
// one, a passing spec captures nothing, and no outcome is altered by the capture.
func TestMCFailureDiagnosticsCleanupExecution(t *testing.T) {
	for _, test := range []struct {
		name    string
		objects []runtime.Object
		present bool
	}{
		{name: "audit-webhook absent"},
		{name: "audit-webhook present", objects: []runtime.Object{auditWebhookDeployment()}, present: true},
	} {
		for _, failed := range []bool{false, true} {
			t.Run(test.name+"/"+map[bool]string{false: "passing spec", true: "failed spec"}[failed], func(t *testing.T) {
				directory := t.TempDir()
				t.Setenv("ARTIFACT_DIR", directory)
				var cleanup func()
				// verdict is assigned only after registration, so the cleanup must read the
				// spec outcome when it runs rather than when it was registered.
				verdict := false
				deferMCFailureDiagnostics(func(callback func()) { cleanup = callback }, func() bool { return verdict }, func() error {
					return reporting.WriteMCFailureDiagnostics(context.Background(), fake.NewClientset(test.objects...), dynamicfake.NewSimpleDynamicClient(runtime.NewScheme()), diagnosticScope)
				})
				if cleanup == nil {
					t.Fatal("failure cleanup was not registered")
				}
				verdict = failed
				cleanup()
				paths, err := filepath.Glob(filepath.Join(directory, "mc-failure-diagnostics", "*.json"))
				if err != nil {
					t.Fatal(err)
				}
				if !failed {
					if len(paths) != 0 {
						t.Fatalf("passing spec performed capture: %v", paths)
					}
					if _, err := os.Stat(filepath.Join(directory, "mc-failure-diagnostics")); !os.IsNotExist(err) {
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
					Deployments []struct {
						Name        string `json:"name"`
						Replicas    int32  `json:"replicas"`
						Ready       int32  `json:"ready"`
						Available   int32  `json:"available"`
						Unavailable int32  `json:"unavailable"`
					} `json:"deployments"`
					ReadStatus map[string]string `json:"readStatus"`
				}
				if err := json.Unmarshal(content, &snapshot); err != nil {
					t.Fatal(err)
				}
				// A complete listing is what makes an absent deployment evidence of absence
				// rather than of an unreadable management cluster.
				if snapshot.ReadStatus["deployments"] != "complete" {
					t.Fatalf("missing collection status: %+v", snapshot.ReadStatus)
				}
				if !test.present {
					for _, deployment := range snapshot.Deployments {
						if deployment.Name == "audit-webhook" {
							t.Fatal("absent audit-webhook reported as present")
						}
					}
					return
				}
				if len(snapshot.Deployments) != 1 || snapshot.Deployments[0].Name != "audit-webhook" {
					t.Fatalf("missing audit-webhook presence evidence: %+v", snapshot.Deployments)
				}
				if snapshot.Deployments[0].Replicas != 2 || snapshot.Deployments[0].Ready != 1 || snapshot.Deployments[0].Available != 1 || snapshot.Deployments[0].Unavailable != 1 {
					t.Fatalf("missing audit-webhook readiness evidence: %+v", snapshot.Deployments[0])
				}
			})
		}
	}
}

func auditWebhookDeployment() *appsv1.Deployment {
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:        "audit-webhook",
			Namespace:   diagnosticScope.HCPNamespace,
			Annotations: map[string]string{"private": diagnosticSensitive},
			Labels:      map[string]string{"private": diagnosticSensitive},
		},
		Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "audit-webhook", Image: diagnosticSensitive}}}}},
		Status: appsv1.DeploymentStatus{
			Replicas:            2,
			ReadyReplicas:       1,
			AvailableReplicas:   1,
			UnavailableReplicas: 1,
			Conditions:          []appsv1.DeploymentCondition{{Type: appsv1.DeploymentAvailable, Status: corev1.ConditionFalse, Reason: diagnosticSensitive, Message: diagnosticSensitive}},
		},
	}
}
