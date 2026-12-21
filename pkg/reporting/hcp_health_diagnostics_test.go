package reporting

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	clienttesting "k8s.io/client-go/testing"
	"k8s.io/utils/ptr"
)

const hcpHealthSensitive = "SENSITIVE_SENTINEL"

// hcpHealthIdentifierShapedPrivate is private text that nevertheless looks exactly like a
// machine identifier, so a shape test would admit it. It exists to prove the event reason
// is filtered by a closed set of known reasons rather than by its shape.
const hcpHealthIdentifierShapedPrivate = "PrivateIncidentRef12345"

// The scope deliberately embeds a cluster-identifying namespace and name, so every test
// can assert that none of them reaches the artifact.
var hcpHealthScope = HCPHealthScope{
	HCNamespace:  "ocm-staging-2zzzzzzzzzzzzzzzzzzzzzzzzzzz",
	HCPNamespace: "ocm-staging-2zzzzzzzzzzzzzzzzzzzzzzzzzzz-privatename",
	ClusterName:  "privatename",
}

func hcpHealthDynamicClient(objects ...runtime.Object) *dynamicfake.FakeDynamicClient {
	return dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
		hcpHealthClusterGVR:   "HostedClusterList",
		hostedControlPlaneGVR: "HostedControlPlaneList",
	}, objects...)
}

func hcpHealthHostedCluster() *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "hypershift.openshift.io/v1beta1",
		"kind":       "HostedCluster",
		"metadata": map[string]interface{}{
			"name": hcpHealthScope.ClusterName, "namespace": hcpHealthScope.HCNamespace, "generation": int64(7),
			"annotations": map[string]interface{}{"private": hcpHealthSensitive},
			"uid":         hcpHealthSensitive,
		},
		"spec": map[string]interface{}{"pullSecret": hcpHealthSensitive},
		"status": map[string]interface{}{
			"private": hcpHealthSensitive,
			"conditions": []interface{}{
				map[string]interface{}{"type": "Available", "status": "False", "reason": hcpHealthSensitive, "message": hcpHealthSensitive, "observedGeneration": int64(7), "lastTransitionTime": "2026-12-20T10:00:00Z"},
				map[string]interface{}{"type": "KubeAPIServerAvailable", "status": "False", "message": hcpHealthSensitive, "lastTransitionTime": "2026-12-20T10:01:00Z"},
				map[string]interface{}{"type": hcpHealthSensitive, "status": "True"},
				map[string]interface{}{"type": "Degraded", "status": hcpHealthSensitive},
			},
		},
	}}
}

func hcpHealthControlPlane() *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "hypershift.openshift.io/v1beta1",
		"kind":       "HostedControlPlane",
		"metadata":   map[string]interface{}{"name": hcpHealthScope.ClusterName, "namespace": hcpHealthScope.HCPNamespace, "generation": int64(3)},
		"spec":       map[string]interface{}{"sshKey": hcpHealthSensitive},
		"status": map[string]interface{}{
			"ready": false, "initialized": true, "kubeconfig": hcpHealthSensitive,
			"conditions": []interface{}{
				map[string]interface{}{"type": "EtcdAvailable", "status": "True", "reason": hcpHealthSensitive, "lastTransitionTime": "2026-12-20T09:00:00Z"},
				map[string]interface{}{"type": "Degraded", "status": "True", "message": hcpHealthSensitive, "lastTransitionTime": "not-a-timestamp"},
			},
		},
	}}
}

func hcpHealthDeployment(name string, ready, unavailable int32) *appsv1.Deployment {
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name: name, Namespace: hcpHealthScope.HCPNamespace, UID: types.UID(hcpHealthSensitive), Generation: 5,
			Annotations: map[string]string{"private": hcpHealthSensitive},
			Labels:      map[string]string{"private": hcpHealthSensitive},
		},
		Spec: appsv1.DeploymentSpec{
			Replicas: ptr.To(int32(3)),
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": name}},
			Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{
				Name: name, Image: hcpHealthSensitive, Args: []string{hcpHealthSensitive},
				Env: []corev1.EnvVar{{Name: "TOKEN", Value: hcpHealthSensitive}},
			}}}},
		},
		Status: appsv1.DeploymentStatus{
			Replicas: 3, ReadyReplicas: ready, AvailableReplicas: ready, UpdatedReplicas: 3,
			UnavailableReplicas: unavailable, ObservedGeneration: 5,
			Conditions: []appsv1.DeploymentCondition{
				{Type: appsv1.DeploymentAvailable, Status: corev1.ConditionFalse, Reason: hcpHealthSensitive, Message: hcpHealthSensitive, LastTransitionTime: metav1.Date(2026, 12, 20, 11, 0, 0, 0, time.UTC)},
				{Type: appsv1.DeploymentConditionType(hcpHealthSensitive), Status: corev1.ConditionTrue},
			},
		},
	}
}

func hcpHealthPodObject(workload, name string, ready bool, restarts int32) *corev1.Pod {
	status := corev1.ConditionFalse
	if ready {
		status = corev1.ConditionTrue
	}
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: hcpHealthScope.HCPNamespace, Labels: map[string]string{"app": workload, "private": hcpHealthSensitive}},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: workload, Image: hcpHealthSensitive}}},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning, Message: hcpHealthSensitive, Reason: hcpHealthSensitive,
			Conditions: []corev1.PodCondition{
				{Type: corev1.PodReady, Status: status, Reason: hcpHealthSensitive, Message: hcpHealthSensitive, LastTransitionTime: metav1.Date(2026, 12, 20, 11, 30, 0, 0, time.UTC)},
			},
			ContainerStatuses: []corev1.ContainerStatus{{
				Name: workload, Image: hcpHealthSensitive, ImageID: hcpHealthSensitive, RestartCount: restarts,
				State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: hcpHealthSensitive, Message: hcpHealthSensitive}},
			}},
		},
	}
}

func hcpHealthEventObject(name, kind, object, reason, eventType string, count int32) *corev1.Event {
	return &corev1.Event{
		ObjectMeta:     metav1.ObjectMeta{Name: name, Namespace: hcpHealthScope.HCPNamespace},
		InvolvedObject: corev1.ObjectReference{Kind: kind, Name: object, Namespace: hcpHealthScope.HCPNamespace},
		Reason:         reason,
		Message:        hcpHealthSensitive,
		Type:           eventType,
		Count:          count,
		Source:         corev1.EventSource{Component: hcpHealthSensitive, Host: hcpHealthSensitive},
		FirstTimestamp: metav1.Date(2026, 12, 20, 11, 0, 0, 0, time.UTC),
		LastTimestamp:  metav1.Date(2026, 12, 20, 11, 45, 0, 0, time.UTC),
	}
}

func readHCPHealthArtifact(t *testing.T, directory string) (hcpHealthSnapshot, string) {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(directory, hcpHealthDirectory, "snapshot-*.json"))
	if err != nil || len(paths) != 1 {
		t.Fatalf("expected one artifact: %v, %v", paths, err)
	}
	content, err := os.ReadFile(paths[0])
	if err != nil {
		t.Fatal(err)
	}
	if len(content) > diagnosticMaxBytes {
		t.Fatalf("artifact exceeds the size bound: %d bytes", len(content))
	}
	info, err := os.Stat(paths[0])
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0644 {
		t.Fatalf("unexpected artifact permissions: %v", info.Mode())
	}
	var snapshot hcpHealthSnapshot
	if err := json.Unmarshal(content, &snapshot); err != nil {
		t.Fatal(err)
	}
	return snapshot, string(content)
}

// assertNoPrivateContent fails when the artifact carries a sensitive value, a
// cluster-identifying name or a field the schema is supposed to exclude.
func assertNoPrivateContent(t *testing.T, content string) {
	t.Helper()
	if strings.Contains(content, hcpHealthSensitive) {
		t.Fatal("sensitive field leaked into the artifact")
	}
	if strings.Contains(content, hcpHealthIdentifierShapedPrivate) {
		t.Fatal("identifier-shaped private value leaked into the artifact")
	}
	for _, identifier := range []string{hcpHealthScope.HCNamespace, hcpHealthScope.HCPNamespace, hcpHealthScope.ClusterName} {
		if strings.Contains(content, identifier) {
			t.Fatalf("cluster identifier %q leaked into the artifact", identifier)
		}
	}
	// "reason" is absent from this list on purpose: an event reason is an allowlisted
	// machine identifier. Condition reasons and messages have no field in the schema at
	// all, and the sentinel check above proves none of them is published.
	for _, field := range []string{"namespace", "uid", "name", "spec", "message", "image", "env", "args", "labels", "annotations", "kubeconfig", "pullSecret"} {
		if strings.Contains(content, `"`+field+`"`) {
			t.Fatalf("forbidden field %q present in the artifact", field)
		}
	}
}

func hcpHealthWorkloadByName(t *testing.T, snapshot hcpHealthSnapshot, name string) hcpHealthWorkload {
	t.Helper()
	for _, workload := range snapshot.Workloads {
		if workload.Workload == name {
			return workload
		}
	}
	t.Fatalf("workload %q missing from the artifact", name)
	return hcpHealthWorkload{}
}

// TestHCPFailureDiagnosticsProjection covers the published schema: allowlisted condition,
// replica and pod fields are present, the verifier's own HostedCluster observation is
// retained and labelled as such, later reads are labelled snapshots, and nothing outside
// the allowlist survives projection.
func TestHCPFailureDiagnosticsProjection(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "artifacts")
	t.Setenv("ARTIFACT_DIR", directory)
	client := fake.NewClientset(
		hcpHealthDeployment("openshift-apiserver", 2, 1),
		hcpHealthDeployment("openshift-oauth-apiserver", 3, 0),
		hcpHealthPodObject("openshift-apiserver", "openshift-apiserver-b", false, 4),
		hcpHealthPodObject("openshift-apiserver", "openshift-apiserver-a", true, 0),
		hcpHealthPodObject("openshift-oauth-apiserver", "openshift-oauth-apiserver-a", true, 1),
		hcpHealthEventObject("event-1", "Pod", "openshift-apiserver-b", "Unhealthy", corev1.EventTypeWarning, 9),
	)
	dyn := hcpHealthDynamicClient(hcpHealthControlPlane())
	observed := hcpHealthHostedCluster()
	observedAt := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

	if err := WriteHCPFailureDiagnostics(context.Background(), client, dyn, hcpHealthScope, &HostedClusterObservation{Object: observed, ObservedAt: observedAt}); err != nil {
		t.Fatal(err)
	}
	snapshot, content := readHCPHealthArtifact(t, directory)
	assertNoPrivateContent(t, content)

	if snapshot.CapturedAt.IsZero() {
		t.Fatal("artifact is not timestamped")
	}
	if snapshot.HostedCluster == nil || snapshot.HostedCluster.Source != hcpHealthSourceVerifier || !snapshot.HostedCluster.ObservedAt.Equal(observedAt) {
		t.Fatalf("the verifier's own observation was not retained: %+v", snapshot.HostedCluster)
	}
	if len(snapshot.HostedCluster.Conditions) != 2 ||
		snapshot.HostedCluster.Conditions[0] != (healthCondition{Type: "Available", Status: "False", ObservedGeneration: 7, LastTransitionTime: "2026-12-20T10:00:00Z"}) ||
		snapshot.HostedCluster.Conditions[1].Type != "KubeAPIServerAvailable" {
		t.Fatalf("unexpected HostedCluster conditions: %+v", snapshot.HostedCluster.Conditions)
	}
	if snapshot.HostedControlPlane == nil || snapshot.HostedControlPlane.Source != hcpHealthSourceSnapshot {
		t.Fatalf("HostedControlPlane was not marked a post-failure snapshot: %+v", snapshot.HostedControlPlane)
	}
	if snapshot.HostedControlPlane.Ready == nil || *snapshot.HostedControlPlane.Ready ||
		snapshot.HostedControlPlane.Initialized == nil || !*snapshot.HostedControlPlane.Initialized {
		t.Fatalf("missing HostedControlPlane readiness: %+v", snapshot.HostedControlPlane)
	}
	if len(snapshot.HostedControlPlane.Conditions) != 2 || snapshot.HostedControlPlane.Conditions[1].LastTransitionTime != "" {
		t.Fatalf("unexpected HostedControlPlane conditions: %+v", snapshot.HostedControlPlane.Conditions)
	}

	apiServer := hcpHealthWorkloadByName(t, snapshot, "openshift-apiserver")
	if apiServer.Desired == nil || *apiServer.Desired != 3 || apiServer.Ready != 2 || apiServer.Available != 2 || apiServer.Unavailable != 1 || apiServer.ObservedGeneration != 5 {
		t.Fatalf("missing replica availability: %+v", apiServer)
	}
	if len(apiServer.Conditions) != 1 || apiServer.Conditions[0].Type != "Available" || apiServer.Conditions[0].Status != "False" {
		t.Fatalf("unexpected workload conditions: %+v", apiServer.Conditions)
	}
	// Pods are ordered by name, so index 0 is openshift-apiserver-a.
	if apiServer.ObservedPods != 2 || len(apiServer.Pods) != 2 ||
		!apiServer.Pods[0].Ready || apiServer.Pods[0].Restarts != 0 ||
		apiServer.Pods[1].Ready || apiServer.Pods[1].Restarts != 4 || apiServer.Pods[1].Index != 1 ||
		apiServer.Pods[1].Phase != "Running" {
		t.Fatalf("missing matching pod readiness and restart evidence: %+v", apiServer.Pods)
	}
	if len(apiServer.WarningEvents) != 1 || apiServer.WarningEvents[0].Reason != "Unhealthy" ||
		apiServer.WarningEvents[0].Count != 9 || apiServer.WarningEvents[0].ObjectRole != "pod" ||
		apiServer.WarningEvents[0].LastObserved.IsZero() || apiServer.WarningEvents[0].FirstObserved.IsZero() {
		t.Fatalf("missing warning-event evidence: %+v", apiServer.WarningEvents)
	}

	oauth := hcpHealthWorkloadByName(t, snapshot, "openshift-oauth-apiserver")
	if oauth.Ready != 3 || len(oauth.Pods) != 1 || len(oauth.WarningEvents) != 0 {
		t.Fatalf("unexpected OAuth API server evidence: %+v", oauth)
	}

	for resource, want := range map[string]string{
		"hostedCluster": "complete", "hostedControlPlane": "complete", "events": "complete",
		"deployment:openshift-apiserver": "complete", "pods:openshift-apiserver": "complete",
		"deployment:openshift-oauth-apiserver": "complete", "pods:openshift-oauth-apiserver": "complete",
	} {
		if snapshot.ReadStatus[resource] != want {
			t.Fatalf("readStatus[%s]=%q, want %q", resource, snapshot.ReadStatus[resource], want)
		}
	}
}

// TestHCPFailureDiagnosticsScoping pins the collector to the namespaces the spec resolved
// and to the targeted objects: no other namespace is read, no HostedCluster is re-read
// when the verifier already observed one, and events about any other object are dropped.
func TestHCPFailureDiagnosticsScoping(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "artifacts")
	t.Setenv("ARTIFACT_DIR", directory)
	other := hcpHealthDeployment("openshift-apiserver", 1, 0)
	other.Namespace = "other-namespace"
	otherPod := hcpHealthPodObject("openshift-apiserver", "openshift-apiserver-elsewhere", false, 7)
	otherPod.Namespace = "other-namespace"
	client := fake.NewClientset(
		hcpHealthDeployment("openshift-apiserver", 1, 2),
		hcpHealthDeployment("openshift-oauth-apiserver", 1, 0),
		hcpHealthDeployment("etcd", 1, 0),
		// kube-apiserver was targeted by an earlier revision of this collector; it must
		// now be out of scope, so neither it nor its pods may appear in the artifact.
		hcpHealthDeployment("kube-apiserver", 1, 0),
		hcpHealthPodObject("openshift-apiserver", "openshift-apiserver-a", false, 3),
		hcpHealthPodObject("etcd", "etcd-0", false, 11),
		hcpHealthPodObject("kube-apiserver", "kube-apiserver-0", false, 13),
		other, otherPod,
		// Targeted objects.
		hcpHealthEventObject("event-deployment", "Deployment", "openshift-apiserver", "ReplicaSetCreateError", corev1.EventTypeWarning, 1),
		hcpHealthEventObject("event-pod", "Pod", "openshift-apiserver-a", "BackOff", corev1.EventTypeWarning, 2),
		// Objects that are not targeted, or events that are not warnings.
		hcpHealthEventObject("event-other-deployment", "Deployment", "etcd", "ReplicaSetCreateError", corev1.EventTypeWarning, 3),
		hcpHealthEventObject("event-other-pod", "Pod", "etcd-0", "BackOff", corev1.EventTypeWarning, 4),
		hcpHealthEventObject("event-kas-deployment", "Deployment", "kube-apiserver", "FailedCreate", corev1.EventTypeWarning, 7),
		hcpHealthEventObject("event-kas-pod", "Pod", "kube-apiserver-0", "BackOff", corev1.EventTypeWarning, 8),
		hcpHealthEventObject("event-normal", "Pod", "openshift-apiserver-a", "Pulled", corev1.EventTypeNormal, 5),
		hcpHealthEventObject("event-node", "Node", "openshift-apiserver", "NodeNotReady", corev1.EventTypeWarning, 6),
	)
	dyn := hcpHealthDynamicClient(hcpHealthControlPlane(), hcpHealthHostedCluster())

	if err := WriteHCPFailureDiagnostics(context.Background(), client, dyn, hcpHealthScope, &HostedClusterObservation{Object: hcpHealthHostedCluster(), ObservedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	snapshot, content := readHCPHealthArtifact(t, directory)
	assertNoPrivateContent(t, content)

	if len(snapshot.Workloads) != 2 {
		t.Fatalf("collector left its targeted workload set: %+v", snapshot.TargetedWorkloads)
	}
	apiServer := hcpHealthWorkloadByName(t, snapshot, "openshift-apiserver")
	if apiServer.ObservedPods != 1 || len(apiServer.Pods) != 1 || apiServer.Pods[0].Restarts != 3 {
		t.Fatalf("pods outside the resolved namespace or workload were matched: %+v", apiServer.Pods)
	}
	if len(apiServer.WarningEvents) != 2 {
		t.Fatalf("expected only the two targeted warning events: %+v", apiServer.WarningEvents)
	}
	roles := map[string]string{}
	for _, event := range apiServer.WarningEvents {
		roles[event.Reason] = event.ObjectRole
	}
	if roles["ReplicaSetCreateError"] != "workload" || roles["BackOff"] != "pod" {
		t.Fatalf("unexpected event scoping: %+v", apiServer.WarningEvents)
	}
	if events := hcpHealthWorkloadByName(t, snapshot, "openshift-oauth-apiserver").WarningEvents; len(events) != 0 {
		t.Fatalf("events attributed to the wrong workload: %+v", events)
	}

	if strings.Contains(content, "kube-apiserver") {
		t.Fatal("the previously targeted kube-apiserver workload is still published")
	}
	for _, action := range client.Actions() {
		if action.GetNamespace() != hcpHealthScope.HCPNamespace {
			t.Fatalf("read outside the resolved HCP namespace: %v", action)
		}
		if action.GetVerb() == "get" && action.(clienttesting.GetAction).GetName() != "openshift-apiserver" && action.(clienttesting.GetAction).GetName() != "openshift-oauth-apiserver" {
			t.Fatalf("read of an object outside the targeted set: %v", action)
		}
	}
	for _, action := range dyn.Actions() {
		if action.GetResource() != hostedControlPlaneGVR || action.GetNamespace() != hcpHealthScope.HCPNamespace || action.GetVerb() != "get" {
			t.Fatalf("unexpected dynamic read: %v", action)
		}
	}
}

// TestHCPFailureDiagnosticsSnapshotWithoutObservation covers the fallback: with no
// observation from the verifier the collector reads the HostedCluster itself and says so.
func TestHCPFailureDiagnosticsSnapshotWithoutObservation(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "artifacts")
	t.Setenv("ARTIFACT_DIR", directory)
	client := fake.NewClientset(hcpHealthDeployment("openshift-apiserver", 1, 0), hcpHealthDeployment("openshift-oauth-apiserver", 1, 0))
	dyn := hcpHealthDynamicClient(hcpHealthHostedCluster(), hcpHealthControlPlane())

	if err := WriteHCPFailureDiagnostics(context.Background(), client, dyn, hcpHealthScope, nil); err != nil {
		t.Fatal(err)
	}
	snapshot, content := readHCPHealthArtifact(t, directory)
	assertNoPrivateContent(t, content)
	if snapshot.HostedCluster == nil || snapshot.HostedCluster.Source != hcpHealthSourceSnapshot || snapshot.HostedCluster.ObservedAt.IsZero() {
		t.Fatalf("the fallback read was not marked a post-failure snapshot: %+v", snapshot.HostedCluster)
	}
	if len(snapshot.HostedCluster.Conditions) != 2 {
		t.Fatalf("unexpected fallback conditions: %+v", snapshot.HostedCluster.Conditions)
	}
	var read bool
	for _, action := range dyn.Actions() {
		if action.GetResource() == hcpHealthClusterGVR {
			read = true
			if action.GetNamespace() != hcpHealthScope.HCNamespace {
				t.Fatalf("HostedCluster read outside its resolved namespace: %v", action)
			}
		}
	}
	if !read {
		t.Fatal("no HostedCluster was read without an observation")
	}
}

// TestHCPFailureDiagnosticsPartialResults covers the partial, forbidden and unavailable
// outcomes: each one is reported with a fixed code, none aborts the rest of the capture,
// and no API error text reaches the artifact.
func TestHCPFailureDiagnosticsPartialResults(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "artifacts")
	t.Setenv("ARTIFACT_DIR", directory)
	denied := hcpHealthDeployment("openshift-apiserver", 0, 3)
	denied.Spec.Selector = nil
	client := fake.NewClientset(denied)
	client.PrependReactor("get", "deployments", func(action clienttesting.Action) (bool, runtime.Object, error) {
		if action.(clienttesting.GetAction).GetName() == "openshift-oauth-apiserver" {
			return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "deployments"}, "openshift-oauth-apiserver", errors.New(hcpHealthSensitive))
		}
		return false, nil, nil
	})
	client.PrependReactor("list", "events", func(clienttesting.Action) (bool, runtime.Object, error) {
		return true, nil, context.DeadlineExceeded
	})
	// hostedcontrolplanes is reachable but the object does not exist for this cluster.
	dyn := hcpHealthDynamicClient()

	if err := WriteHCPFailureDiagnostics(context.Background(), client, dyn, hcpHealthScope, nil); err != nil {
		t.Fatal(err)
	}
	snapshot, content := readHCPHealthArtifact(t, directory)
	assertNoPrivateContent(t, content)

	for resource, want := range map[string]string{
		"hostedCluster":                        "not-found",
		"hostedControlPlane":                   "not-found",
		"deployment:openshift-apiserver":       "complete",
		"pods:openshift-apiserver":             "not-collected",
		"deployment:openshift-oauth-apiserver": "access-denied",
		"pods:openshift-oauth-apiserver":       "not-collected",
		"events":                               "timeout",
	} {
		if snapshot.ReadStatus[resource] != want {
			t.Fatalf("readStatus[%s]=%q, want %q", resource, snapshot.ReadStatus[resource], want)
		}
	}
	if snapshot.HostedCluster != nil || snapshot.HostedControlPlane != nil {
		t.Fatal("an unavailable resource was reported as observed")
	}
	// The reachable workload is still captured alongside the failures.
	if apiServer := hcpHealthWorkloadByName(t, snapshot, "openshift-apiserver"); apiServer.Unavailable != 3 || len(apiServer.Pods) != 0 {
		t.Fatalf("partial capture lost the reachable workload: %+v", apiServer)
	}
	if oauth := hcpHealthWorkloadByName(t, snapshot, "openshift-oauth-apiserver"); oauth.Replicas != 0 || len(oauth.Conditions) != 0 {
		t.Fatalf("a denied read produced values: %+v", oauth)
	}
}

// TestHCPFailureDiagnosticsLimits covers the published bounds with literal expectations,
// so a change to a constant the documentation commits to breaks a test. It also pins the
// selection the event bound makes: the most recent observations are the ones kept.
func TestHCPFailureDiagnosticsLimits(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "artifacts")
	t.Setenv("ARTIFACT_DIR", directory)
	objects := []runtime.Object{hcpHealthDeployment("openshift-apiserver", 0, 20), hcpHealthDeployment("openshift-oauth-apiserver", 1, 0)}
	for index := 0; index < 17; index++ {
		objects = append(objects, hcpHealthPodObject("openshift-apiserver", fmt.Sprintf("openshift-apiserver-%02d", index), false, int32(index)))
	}
	for index := 0; index < 30; index++ {
		// count carries the event's ordinal, and each event is one minute newer than the
		// last, so the assertion below can name exactly which events survived.
		event := hcpHealthEventObject(fmt.Sprintf("event-%02d", index), "Deployment", "openshift-apiserver", "ReplicaSetCreateError", corev1.EventTypeWarning, int32(index))
		event.LastTimestamp = metav1.NewTime(event.FirstTimestamp.Add(time.Duration(index) * time.Minute))
		objects = append(objects, event)
	}
	client := fake.NewClientset(objects...)
	dyn := hcpHealthDynamicClient(hcpHealthControlPlane())

	if err := WriteHCPFailureDiagnostics(context.Background(), client, dyn, hcpHealthScope, &HostedClusterObservation{Object: hcpHealthHostedCluster(), ObservedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	snapshot, content := readHCPHealthArtifact(t, directory)
	assertNoPrivateContent(t, content)

	apiServer := hcpHealthWorkloadByName(t, snapshot, "openshift-apiserver")
	if len(apiServer.Pods) != 12 {
		t.Fatalf("pod bound is not 12: %d", len(apiServer.Pods))
	}
	if len(apiServer.WarningEvents) != 25 {
		t.Fatalf("event bound is not 25: %d", len(apiServer.WarningEvents))
	}
	// Pods are published in name order, so the bound keeps openshift-apiserver-00..11.
	if apiServer.Pods[0].Restarts != 0 || apiServer.Pods[11].Restarts != 11 {
		t.Fatalf("pod bound kept the wrong pods: %+v", apiServer.Pods)
	}
	for index, event := range apiServer.WarningEvents {
		if event.Count != int32(index+5) {
			t.Fatalf("event bound kept the wrong events, position %d holds %d: %+v", index, event.Count, apiServer.WarningEvents)
		}
	}
	if snapshot.ReadStatus["pods:openshift-apiserver"] != "truncated" || snapshot.ReadStatus["events"] != "truncated" {
		t.Fatalf("truncation not reported: %+v", snapshot.ReadStatus)
	}
}

// TestHCPFailureDiagnosticsPagedReads covers the production truncation signal that a fake
// clientset cannot produce: a server that honours the request limit answers with a
// continue token, which must be reported as truncated rather than as a complete listing.
func TestHCPFailureDiagnosticsPagedReads(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "artifacts")
	t.Setenv("ARTIFACT_DIR", directory)
	client := fake.NewClientset(hcpHealthDeployment("openshift-apiserver", 0, 3), hcpHealthDeployment("openshift-oauth-apiserver", 1, 0))
	client.PrependReactor("list", "pods", func(clienttesting.Action) (bool, runtime.Object, error) {
		list := &corev1.PodList{ListMeta: metav1.ListMeta{Continue: "next-page"}}
		for index := 0; index < 3; index++ {
			list.Items = append(list.Items, *hcpHealthPodObject("openshift-apiserver", fmt.Sprintf("openshift-apiserver-%02d", index), false, 0))
		}
		return true, list, nil
	})
	client.PrependReactor("list", "events", func(clienttesting.Action) (bool, runtime.Object, error) {
		return true, &corev1.EventList{ListMeta: metav1.ListMeta{Continue: "next-page"}}, nil
	})

	if err := WriteHCPFailureDiagnostics(context.Background(), client, hcpHealthDynamicClient(), hcpHealthScope, nil); err != nil {
		t.Fatal(err)
	}
	snapshot, content := readHCPHealthArtifact(t, directory)
	assertNoPrivateContent(t, content)

	apiServer := hcpHealthWorkloadByName(t, snapshot, "openshift-apiserver")
	if apiServer.ObservedPods != 3 || len(apiServer.Pods) != 3 {
		t.Fatalf("a paged listing lost pods: %+v", apiServer)
	}
	if snapshot.ReadStatus["pods:openshift-apiserver"] != "truncated" || snapshot.ReadStatus["events"] != "truncated" {
		t.Fatalf("a continue token was reported as a complete listing: %+v", snapshot.ReadStatus)
	}
}

// TestHCPFailureDiagnosticsContainerAndEventBounds covers the two bounds that need more
// objects than a readable fixture can declare inline.
func TestHCPFailureDiagnosticsContainerAndEventBounds(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "artifacts")
	t.Setenv("ARTIFACT_DIR", directory)
	pod := hcpHealthPodObject("openshift-apiserver", "openshift-apiserver-00", false, 0)
	pod.Status.ContainerStatuses = nil
	for index := 0; index < 40; index++ {
		pod.Status.ContainerStatuses = append(pod.Status.ContainerStatuses, corev1.ContainerStatus{Name: fmt.Sprintf("c%02d", index), RestartCount: 1})
	}
	client := fake.NewClientset(hcpHealthDeployment("openshift-apiserver", 0, 1), hcpHealthDeployment("openshift-oauth-apiserver", 1, 0), pod)
	client.PrependReactor("list", "events", func(clienttesting.Action) (bool, runtime.Object, error) {
		list := &corev1.EventList{}
		for index := 0; index < 201; index++ {
			list.Items = append(list.Items, *hcpHealthEventObject(fmt.Sprintf("event-%03d", index), "Node", "unrelated", "NodeNotReady", corev1.EventTypeWarning, 1))
		}
		return true, list, nil
	})

	if err := WriteHCPFailureDiagnostics(context.Background(), client, hcpHealthDynamicClient(), hcpHealthScope, nil); err != nil {
		t.Fatal(err)
	}
	snapshot, content := readHCPHealthArtifact(t, directory)
	assertNoPrivateContent(t, content)

	apiServer := hcpHealthWorkloadByName(t, snapshot, "openshift-apiserver")
	if len(apiServer.Pods) != 1 || apiServer.Pods[0].Restarts != 32 {
		t.Fatalf("container bound is not 32: %+v", apiServer.Pods)
	}
	if len(apiServer.WarningEvents) != 0 {
		t.Fatalf("events about an untargeted object were published: %+v", apiServer.WarningEvents)
	}
	if snapshot.ReadStatus["pods:openshift-apiserver"] != "truncated" || snapshot.ReadStatus["events"] != "truncated" {
		t.Fatalf("the container and event bounds were not reported: %+v", snapshot.ReadStatus)
	}
}

// TestHCPFailureDiagnosticsMalformedStatus covers HyperShift CRs whose unstructured
// status does not have the expected shape: the outcome is a fixed code, not a panic and
// not an empty condition list reported as complete.
func TestHCPFailureDiagnosticsMalformedStatus(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "artifacts")
	t.Setenv("ARTIFACT_DIR", directory)
	observed := hcpHealthHostedCluster()
	if err := unstructured.SetNestedField(observed.Object, "not-a-list", "status", "conditions"); err != nil {
		t.Fatal(err)
	}
	controlPlane := hcpHealthControlPlane()
	if err := unstructured.SetNestedField(controlPlane.Object, "not-a-bool", "status", "ready"); err != nil {
		t.Fatal(err)
	}
	client := fake.NewClientset(hcpHealthDeployment("openshift-apiserver", 1, 0), hcpHealthDeployment("openshift-oauth-apiserver", 1, 0))

	if err := WriteHCPFailureDiagnostics(context.Background(), client, hcpHealthDynamicClient(controlPlane), hcpHealthScope, &HostedClusterObservation{Object: observed, ObservedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	snapshot, content := readHCPHealthArtifact(t, directory)
	assertNoPrivateContent(t, content)
	if snapshot.ReadStatus["hostedCluster"] != "read-failed" {
		t.Fatalf("a malformed condition list was not reported: %+v", snapshot.ReadStatus)
	}
	if len(snapshot.HostedCluster.Conditions) != 0 {
		t.Fatalf("a malformed condition list produced conditions: %+v", snapshot.HostedCluster.Conditions)
	}
	if snapshot.HostedControlPlane.Ready != nil {
		t.Fatalf("a non-boolean status field was published: %+v", snapshot.HostedControlPlane.Ready)
	}
	if snapshot.HostedControlPlane.Initialized == nil || !*snapshot.HostedControlPlane.Initialized {
		t.Fatal("one malformed field discarded the readable ones")
	}
}

// TestHCPFailureDiagnosticsMalformedConditionFields covers a condition entry whose own
// fields are not typed as the CRD declares them. Each one must be dropped and the read
// reported with a fixed code rather than published as a zero value, the conditions
// beside it must survive, and an absent optional field must still mean absent.
func TestHCPFailureDiagnosticsMalformedConditionFields(t *testing.T) {
	for _, test := range []struct {
		name       string
		entry      interface{}
		wantStatus string
		wantTypes  []string
		wantLast   *healthCondition
	}{
		{
			name:       "type is not a string",
			entry:      map[string]interface{}{"type": int64(1), "status": "True"},
			wantStatus: "read-failed",
			wantTypes:  []string{"Available", "KubeAPIServerAvailable"},
		},
		{
			name:       "status is not a string",
			entry:      map[string]interface{}{"type": "Degraded", "status": true},
			wantStatus: "read-failed",
			wantTypes:  []string{"Available", "KubeAPIServerAvailable"},
		},
		{
			name:       "observedGeneration is not an integer",
			entry:      map[string]interface{}{"type": "Progressing", "status": "True", "observedGeneration": "7"},
			wantStatus: "read-failed",
			wantTypes:  []string{"Available", "KubeAPIServerAvailable"},
		},
		{
			name:       "lastTransitionTime is not a string",
			entry:      map[string]interface{}{"type": "EtcdAvailable", "status": "True", "lastTransitionTime": int64(1766224800)},
			wantStatus: "read-failed",
			wantTypes:  []string{"Available", "KubeAPIServerAvailable"},
		},
		{
			name:       "condition is not an object",
			entry:      "not-a-condition",
			wantStatus: "read-failed",
			wantTypes:  []string{"Available", "KubeAPIServerAvailable"},
		},
		{
			name:       "optional fields are absent",
			entry:      map[string]interface{}{"type": "Progressing", "status": "True"},
			wantStatus: "complete",
			wantTypes:  []string{"Available", "KubeAPIServerAvailable", "Progressing"},
			wantLast:   &healthCondition{Type: "Progressing", Status: "True"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			directory := filepath.Join(t.TempDir(), "artifacts")
			t.Setenv("ARTIFACT_DIR", directory)
			observed := hcpHealthHostedCluster()
			status, ok := observed.Object["status"].(map[string]interface{})
			if !ok {
				t.Fatal("fixture status is not an object")
			}
			conditions, ok := status["conditions"].([]interface{})
			if !ok {
				t.Fatal("fixture conditions are not a list")
			}
			status["conditions"] = append(conditions, test.entry)
			client := fake.NewClientset(hcpHealthDeployment("openshift-apiserver", 1, 0), hcpHealthDeployment("openshift-oauth-apiserver", 1, 0))

			if err := WriteHCPFailureDiagnostics(context.Background(), client, hcpHealthDynamicClient(), hcpHealthScope, &HostedClusterObservation{Object: observed, ObservedAt: time.Now().UTC()}); err != nil {
				t.Fatal(err)
			}
			snapshot, content := readHCPHealthArtifact(t, directory)
			assertNoPrivateContent(t, content)

			if snapshot.ReadStatus["hostedCluster"] != test.wantStatus {
				t.Fatalf("readStatus[hostedCluster]=%q, want %q", snapshot.ReadStatus["hostedCluster"], test.wantStatus)
			}
			if snapshot.HostedCluster == nil {
				t.Fatal("a malformed condition discarded the whole observation")
			}
			var got []string
			for _, condition := range snapshot.HostedCluster.Conditions {
				got = append(got, condition.Type)
			}
			if strings.Join(got, ",") != strings.Join(test.wantTypes, ",") {
				t.Fatalf("published conditions %v, want %v", got, test.wantTypes)
			}
			if test.wantLast != nil && len(got) > 0 && snapshot.HostedCluster.Conditions[len(got)-1] != *test.wantLast {
				t.Fatalf("absent optional fields were not preserved: %+v", snapshot.HostedCluster.Conditions[len(got)-1])
			}
		})
	}
}

// TestHCPFailureDiagnosticsMalformedConditionsOnCollectorReads covers the same handling
// on the two CRs the collector reads itself, which the observation path above cannot
// reach: the conditions that read cleanly are published alongside the fixed code,
// rather than the whole resource being dropped.
func TestHCPFailureDiagnosticsMalformedConditionsOnCollectorReads(t *testing.T) {
	malform := func(t *testing.T, object *unstructured.Unstructured, entry interface{}) *unstructured.Unstructured {
		t.Helper()
		status, ok := object.Object["status"].(map[string]interface{})
		if !ok {
			t.Fatal("fixture status is not an object")
		}
		conditions, ok := status["conditions"].([]interface{})
		if !ok {
			t.Fatal("fixture conditions are not a list")
		}
		status["conditions"] = append(conditions, entry)
		return object
	}
	for _, test := range []struct {
		name      string
		resource  string
		object    func(*testing.T) *unstructured.Unstructured
		wantTypes []string
	}{
		{
			name:     "hostedCluster read without an observation",
			resource: "hostedCluster",
			object: func(t *testing.T) *unstructured.Unstructured {
				return malform(t, hcpHealthHostedCluster(), map[string]interface{}{"type": "Progressing", "status": "True", "observedGeneration": "7"})
			},
			wantTypes: []string{"Available", "KubeAPIServerAvailable"},
		},
		{
			name:     "hostedControlPlane read",
			resource: "hostedControlPlane",
			object: func(t *testing.T) *unstructured.Unstructured {
				return malform(t, hcpHealthControlPlane(), map[string]interface{}{"type": "Available", "status": "True", "observedGeneration": "3"})
			},
			wantTypes: []string{"EtcdAvailable", "Degraded"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			directory := filepath.Join(t.TempDir(), "artifacts")
			t.Setenv("ARTIFACT_DIR", directory)
			client := fake.NewClientset(hcpHealthDeployment("openshift-apiserver", 1, 0), hcpHealthDeployment("openshift-oauth-apiserver", 1, 0))

			if err := WriteHCPFailureDiagnostics(context.Background(), client, hcpHealthDynamicClient(test.object(t)), hcpHealthScope, nil); err != nil {
				t.Fatal(err)
			}
			snapshot, content := readHCPHealthArtifact(t, directory)
			assertNoPrivateContent(t, content)

			if snapshot.ReadStatus[test.resource] != "read-failed" {
				t.Fatalf("readStatus[%s]=%q, want %q", test.resource, snapshot.ReadStatus[test.resource], "read-failed")
			}
			resource := snapshot.HostedCluster
			if test.resource == "hostedControlPlane" {
				resource = snapshot.HostedControlPlane
			}
			if resource == nil {
				t.Fatal("a malformed condition field discarded the whole resource")
			}
			var got []string
			for _, condition := range resource.Conditions {
				got = append(got, condition.Type)
			}
			if strings.Join(got, ",") != strings.Join(test.wantTypes, ",") {
				t.Fatalf("the conditions beside the malformed one were lost: %v, want %v", got, test.wantTypes)
			}
			if test.resource == "hostedControlPlane" && (resource.Initialized == nil || !*resource.Initialized) {
				t.Fatal("a malformed condition field discarded the readable status fields")
			}
		})
	}
}

// TestHCPFailureDiagnosticsUnclassifiedReadFailure covers the fallback read code: an
// error that is neither a timeout, a denial nor a missing object.
func TestHCPFailureDiagnosticsUnclassifiedReadFailure(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "artifacts")
	t.Setenv("ARTIFACT_DIR", directory)
	client := fake.NewClientset(hcpHealthDeployment("openshift-apiserver", 1, 0), hcpHealthDeployment("openshift-oauth-apiserver", 1, 0))
	client.PrependReactor("list", "pods", func(clienttesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New(hcpHealthSensitive)
	})

	if err := WriteHCPFailureDiagnostics(context.Background(), client, hcpHealthDynamicClient(), hcpHealthScope, nil); err != nil {
		t.Fatal(err)
	}
	snapshot, content := readHCPHealthArtifact(t, directory)
	assertNoPrivateContent(t, content)
	if snapshot.ReadStatus["pods:openshift-apiserver"] != "read-failed" {
		t.Fatalf("unexpected status: %+v", snapshot.ReadStatus)
	}
}

// TestHCPFailureDiagnosticsUnexpectedPodPhase covers the phase allowlist: a phase outside
// the Kubernetes set is reported as Unknown rather than echoed into the artifact.
func TestHCPFailureDiagnosticsUnexpectedPodPhase(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "artifacts")
	t.Setenv("ARTIFACT_DIR", directory)
	pod := hcpHealthPodObject("openshift-apiserver", "openshift-apiserver-00", false, 0)
	pod.Status.Phase = corev1.PodPhase(hcpHealthSensitive)
	client := fake.NewClientset(hcpHealthDeployment("openshift-apiserver", 0, 1), hcpHealthDeployment("openshift-oauth-apiserver", 1, 0), pod)

	if err := WriteHCPFailureDiagnostics(context.Background(), client, hcpHealthDynamicClient(), hcpHealthScope, nil); err != nil {
		t.Fatal(err)
	}
	snapshot, content := readHCPHealthArtifact(t, directory)
	assertNoPrivateContent(t, content)
	if pods := hcpHealthWorkloadByName(t, snapshot, "openshift-apiserver").Pods; len(pods) != 1 || pods[0].Phase != "Unknown" {
		t.Fatalf("unexpected phase projection: %+v", pods)
	}
}

// TestHCPFailureDiagnosticsByteBound drives the size loop end to end against a bound the
// normal output exceeds: the artifact is cut until it fits, the reductions are reported,
// and a snapshot that cannot be reduced any further is refused rather than written.
func TestHCPFailureDiagnosticsByteBound(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "artifacts")
	t.Setenv("ARTIFACT_DIR", directory)
	objects := []runtime.Object{hcpHealthDeployment("openshift-apiserver", 0, 3), hcpHealthDeployment("openshift-oauth-apiserver", 1, 0)}
	for index := 0; index < 6; index++ {
		objects = append(objects, hcpHealthPodObject("openshift-apiserver", fmt.Sprintf("openshift-apiserver-%02d", index), false, int32(index)))
		objects = append(objects, hcpHealthEventObject(fmt.Sprintf("event-%02d", index), "Deployment", "openshift-apiserver", "ReplicaSetCreateError", corev1.EventTypeWarning, int32(index)))
	}
	client := fake.NewClientset(objects...)

	if err := writeHCPFailureDiagnostics(context.Background(), client, hcpHealthDynamicClient(hcpHealthControlPlane()), hcpHealthScope, nil, hcpHealthTotalTimeout, hcpHealthRequestTimeout, 2000); err != nil {
		t.Fatal(err)
	}
	snapshot, content := readHCPHealthArtifact(t, directory)
	assertNoPrivateContent(t, content)
	if len(content) > 2000 {
		t.Fatalf("the byte bound was not applied: %d bytes", len(content))
	}
	apiServer := hcpHealthWorkloadByName(t, snapshot, "openshift-apiserver")
	if len(apiServer.WarningEvents) >= 6 {
		t.Fatalf("the size loop removed nothing: %+v", apiServer.WarningEvents)
	}
	if snapshot.ReadStatus["events"] != "truncated" {
		t.Fatalf("the size reduction was not reported: %+v", snapshot.ReadStatus)
	}

	err := writeHCPFailureDiagnostics(context.Background(), client, hcpHealthDynamicClient(), hcpHealthScope, nil, hcpHealthTotalTimeout, hcpHealthRequestTimeout, 16)
	if !errors.Is(err, errDiagnosticsSizeLimit) {
		t.Fatalf("an irreducible snapshot was accepted: %v", err)
	}
	if DiagnosticsStage(err) != stageSizeLimitExceeded {
		t.Fatalf("unexpected stage: %q", DiagnosticsStage(err))
	}
}

// TestHCPFailureDiagnosticsConditionBound checks that a condition list longer than the
// bound is cut and reported rather than published in full.
func TestHCPFailureDiagnosticsConditionBound(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "artifacts")
	t.Setenv("ARTIFACT_DIR", directory)
	observed := hcpHealthHostedCluster()
	conditions, _, err := unstructured.NestedSlice(observed.Object, "status", "conditions")
	if err != nil {
		t.Fatal(err)
	}
	for index := 0; index < hcpHealthConditionLimit; index++ {
		conditions = append([]interface{}{map[string]interface{}{"type": hcpHealthSensitive, "status": "True"}}, conditions...)
	}
	if err := unstructured.SetNestedSlice(observed.Object, conditions, "status", "conditions"); err != nil {
		t.Fatal(err)
	}
	client := fake.NewClientset(hcpHealthDeployment("openshift-apiserver", 1, 0), hcpHealthDeployment("openshift-oauth-apiserver", 1, 0))

	if err := WriteHCPFailureDiagnostics(context.Background(), client, hcpHealthDynamicClient(), hcpHealthScope, &HostedClusterObservation{Object: observed, ObservedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	snapshot, content := readHCPHealthArtifact(t, directory)
	assertNoPrivateContent(t, content)
	if snapshot.ReadStatus["hostedCluster"] != "truncated" {
		t.Fatalf("condition truncation not reported: %+v", snapshot.ReadStatus)
	}
	if len(snapshot.HostedCluster.Conditions) != 0 {
		t.Fatalf("conditions past the bound were published: %+v", snapshot.HostedCluster.Conditions)
	}
}

// TestHCPFailureDiagnosticsPodConditionBound checks that a pod condition list longer
// than the bound is reported as truncated rather than as a complete reading. The
// readiness a reader would otherwise trust is the point: a Ready condition past the
// bound is not read, so the pod is published with ready false and the read must say the
// list was cut. A pod within the bound stays complete.
func TestHCPFailureDiagnosticsPodConditionBound(t *testing.T) {
	for _, test := range []struct {
		name          string
		fillers       int
		wantStatus    string
		wantReady     bool
		wantPublished int
	}{
		{name: "ready beyond the condition bound", fillers: hcpHealthConditionLimit, wantStatus: "truncated", wantReady: false, wantPublished: 0},
		{name: "ready within the condition bound", fillers: hcpHealthConditionLimit - 1, wantStatus: "complete", wantReady: true, wantPublished: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			directory := filepath.Join(t.TempDir(), "artifacts")
			t.Setenv("ARTIFACT_DIR", directory)
			pod := hcpHealthPodObject("openshift-apiserver", "openshift-apiserver-00", true, 0)
			pod.Status.Conditions = nil
			for index := 0; index < test.fillers; index++ {
				pod.Status.Conditions = append(pod.Status.Conditions, corev1.PodCondition{
					Type:   corev1.PodConditionType(fmt.Sprintf("%s%02d", hcpHealthSensitive, index)),
					Status: corev1.ConditionTrue,
				})
			}
			pod.Status.Conditions = append(pod.Status.Conditions, corev1.PodCondition{
				Type: corev1.PodReady, Status: corev1.ConditionTrue,
				LastTransitionTime: metav1.Date(2026, 12, 20, 11, 30, 0, 0, time.UTC),
			})
			client := fake.NewClientset(hcpHealthDeployment("openshift-apiserver", 1, 0), hcpHealthDeployment("openshift-oauth-apiserver", 1, 0), pod)

			if err := WriteHCPFailureDiagnostics(context.Background(), client, hcpHealthDynamicClient(), hcpHealthScope, nil); err != nil {
				t.Fatal(err)
			}
			snapshot, content := readHCPHealthArtifact(t, directory)
			assertNoPrivateContent(t, content)

			if snapshot.ReadStatus["pods:openshift-apiserver"] != test.wantStatus {
				t.Fatalf("readStatus[pods:openshift-apiserver]=%q, want %q", snapshot.ReadStatus["pods:openshift-apiserver"], test.wantStatus)
			}
			pods := hcpHealthWorkloadByName(t, snapshot, "openshift-apiserver").Pods
			if len(pods) != 1 {
				t.Fatalf("expected the one matched pod: %+v", pods)
			}
			if pods[0].Ready != test.wantReady || len(pods[0].Conditions) != test.wantPublished {
				t.Fatalf("unexpected pod projection: %+v", pods[0])
			}
		})
	}
}

// TestHCPFailureDiagnosticsScopeRejected covers the unavailable-scope path: without
// clients or resolved namespaces nothing is read and nothing is written.
func TestHCPFailureDiagnosticsScopeRejected(t *testing.T) {
	for _, test := range []struct {
		name     string
		withKube bool
		withDyn  bool
		scope    HCPHealthScope
	}{
		{name: "no kube client", withDyn: true, scope: hcpHealthScope},
		{name: "no dynamic client", withKube: true, scope: hcpHealthScope},
		{name: "unresolved namespaces", withKube: true, withDyn: true},
		{name: "partial scope", withKube: true, withDyn: true, scope: HCPHealthScope{HCNamespace: "a", ClusterName: "b"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			directory := t.TempDir()
			t.Setenv("ARTIFACT_DIR", directory)
			client, dyn := fake.NewClientset(), hcpHealthDynamicClient()
			var kube kubernetes.Interface
			var dynamicClient dynamic.Interface
			if test.withKube {
				kube = client
			}
			if test.withDyn {
				dynamicClient = dyn
			}
			err := WriteHCPFailureDiagnostics(context.Background(), kube, dynamicClient, test.scope, nil)
			if !errors.Is(err, errDiagnosticsScope) {
				t.Fatalf("unexpected error: %v", err)
			}
			if DiagnosticsStage(err) != stageScopeUnavailable {
				t.Fatalf("unexpected stage: %q", DiagnosticsStage(err))
			}
			if entries, err := os.ReadDir(directory); err != nil || len(entries) != 0 {
				t.Fatalf("a rejected scope wrote something: %v, %v", entries, err)
			}
			if len(client.Actions()) != 0 || len(dyn.Actions()) != 0 {
				t.Fatal("a rejected scope read from the management cluster")
			}
		})
	}
}

// TestHCPFailureDiagnosticsArtifactFailures covers the write path: an unusable artifact
// directory is reported through the shared stage vocabulary and never panics.
func TestHCPFailureDiagnosticsArtifactFailures(t *testing.T) {
	blocked := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocked, nil, 0644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ARTIFACT_DIR", blocked)
	err := WriteHCPFailureDiagnostics(context.Background(), fake.NewClientset(), hcpHealthDynamicClient(), hcpHealthScope, nil)
	if !errors.Is(err, errDiagnosticsDirectory) {
		t.Fatalf("unexpected error: %v", err)
	}
	if DiagnosticsStage(err) != stageDirectoryUnavailable {
		t.Fatalf("unexpected stage: %q", DiagnosticsStage(err))
	}
}

// TestHCPFailureDiagnosticsRespectsDeadline proves the time bound against a server that
// never answers: the per-request deadline must abort each read and the whole collection
// must finish well inside its total budget, so a hung management cluster cannot stall
// suite teardown. The deadline is the only thing enforcing that, so it is exercised with
// a real client rather than an injected API error.
func TestHCPFailureDiagnosticsRespectsDeadline(t *testing.T) {
	for _, parent := range []time.Duration{200 * time.Millisecond, 10 * time.Second} {
		t.Run(parent.String(), func(t *testing.T) {
			directory := filepath.Join(t.TempDir(), "artifacts")
			t.Setenv("ARTIFACT_DIR", directory)
			server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, request *http.Request) {
				<-request.Context().Done()
			}))
			defer server.Close()
			config := &rest.Config{Host: server.URL}
			client, err := kubernetes.NewForConfig(config)
			if err != nil {
				t.Fatal(err)
			}
			dyn, err := dynamic.NewForConfig(config)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), parent)
			defer cancel()
			started := time.Now()
			// Eight reads of 100ms each fit inside the 2s total budget, so a run that
			// overshoots means a deadline was not applied rather than that it was tight.
			if err := writeHCPFailureDiagnostics(ctx, client, dyn, hcpHealthScope, nil, 2*time.Second, 100*time.Millisecond, diagnosticMaxBytes); err != nil {
				t.Fatal(err)
			}
			if elapsed := time.Since(started); elapsed > min(parent, 2*time.Second)+time.Second {
				t.Fatalf("collection ignored its parent or per-request deadline: %v", elapsed)
			}
			snapshot, content := readHCPHealthArtifact(t, directory)
			assertNoPrivateContent(t, content)
			for _, resource := range []string{"hostedCluster", "hostedControlPlane", "deployment:openshift-apiserver", "deployment:openshift-oauth-apiserver", "events"} {
				if snapshot.ReadStatus[resource] != "timeout" {
					t.Fatalf("readStatus[%s]=%q, want timeout", resource, snapshot.ReadStatus[resource])
				}
			}
		})
	}
}

// TestHCPHealthShrink pins the byte-bound fallback order: warning events are dropped
// before pods and pods before conditions, the oldest event goes first so the reduction
// agrees with the per-workload event bound, and an empty snapshot cannot shrink further.
func TestHCPHealthShrink(t *testing.T) {
	t.Parallel()
	snapshot := hcpHealthSnapshot{
		HostedCluster:      &hcpHealthResource{Conditions: []healthCondition{{Type: "Available"}}},
		HostedControlPlane: &hcpHealthResource{Conditions: []healthCondition{{Type: "Degraded"}}},
		Workloads: []hcpHealthWorkload{{
			Workload:      "openshift-apiserver",
			Pods:          []hcpHealthPod{{Index: 0}},
			WarningEvents: []hcpHealthEvent{{Reason: "Oldest"}, {Reason: "Newest"}},
		}},
		ReadStatus: map[string]string{},
	}
	if !hcpHealthShrink(&snapshot) {
		t.Fatal("snapshot could not shrink")
	}
	if events := snapshot.Workloads[0].WarningEvents; len(events) != 1 || events[0].Reason != "Newest" {
		t.Fatalf("shrink dropped the most recent event: %+v", events)
	}
	for _, want := range []string{"events", "pods:openshift-apiserver", "hostedControlPlane", "hostedCluster"} {
		if !hcpHealthShrink(&snapshot) {
			t.Fatalf("snapshot could not shrink for %s", want)
		}
		if snapshot.ReadStatus[want] != "truncated" {
			t.Fatalf("shrink did not report %s as truncated: %+v", want, snapshot.ReadStatus)
		}
	}
	if hcpHealthShrink(&snapshot) {
		t.Fatal("an exhausted snapshot reported a further reduction")
	}
}

// TestHCPHealthShrinkKeepsFailureCodes checks that a byte-pressure reduction does not
// replace a code reporting a worse outcome than a cut list: a read that failed stays
// read-failed even once the size loop has trimmed what it published.
func TestHCPHealthShrinkKeepsFailureCodes(t *testing.T) {
	t.Parallel()
	snapshot := hcpHealthSnapshot{
		HostedControlPlane: &hcpHealthResource{Conditions: []healthCondition{{Type: "Degraded"}}},
		HostedCluster:      &hcpHealthResource{Conditions: []healthCondition{{Type: "Available"}}},
		ReadStatus:         map[string]string{"hostedControlPlane": "read-failed", "hostedCluster": "complete"},
	}
	for range 2 {
		if !hcpHealthShrink(&snapshot) {
			t.Fatal("snapshot could not shrink")
		}
	}
	if snapshot.ReadStatus["hostedControlPlane"] != "read-failed" {
		t.Fatalf("shrink overwrote a read failure: %+v", snapshot.ReadStatus)
	}
	if snapshot.ReadStatus["hostedCluster"] != "truncated" {
		t.Fatalf("shrink did not report a complete read as truncated: %+v", snapshot.ReadStatus)
	}
}

// TestHCPFailureDiagnosticsTargetsBothAPIServers is the regression for the workload set.
// Both observed control-plane workloads must be looked up by their exact HyperShift
// component names and have their replica status projected, and neither may be confused
// for the other or silently replaced by a third deployment in the namespace.
func TestHCPFailureDiagnosticsTargetsBothAPIServers(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "artifacts")
	t.Setenv("ARTIFACT_DIR", directory)
	client := fake.NewClientset(
		hcpHealthDeployment("openshift-apiserver", 1, 2),
		hcpHealthDeployment("openshift-oauth-apiserver", 3, 0),
		hcpHealthDeployment("kube-apiserver", 3, 0),
		hcpHealthDeployment("oauth-openshift", 3, 0),
		hcpHealthPodObject("openshift-apiserver", "openshift-apiserver-a", false, 6),
		hcpHealthPodObject("openshift-oauth-apiserver", "openshift-oauth-apiserver-a", true, 0),
		hcpHealthPodObject("kube-apiserver", "kube-apiserver-a", false, 99),
	)

	if err := WriteHCPFailureDiagnostics(context.Background(), client, hcpHealthDynamicClient(hcpHealthControlPlane()), hcpHealthScope, nil); err != nil {
		t.Fatal(err)
	}
	snapshot, content := readHCPHealthArtifact(t, directory)
	assertNoPrivateContent(t, content)

	if len(snapshot.TargetedWorkloads) != 2 ||
		snapshot.TargetedWorkloads[0] != "openshift-apiserver" ||
		snapshot.TargetedWorkloads[1] != "openshift-oauth-apiserver" {
		t.Fatalf("unexpected targeted workload set: %+v", snapshot.TargetedWorkloads)
	}

	apiServer := hcpHealthWorkloadByName(t, snapshot, "openshift-apiserver")
	if apiServer.Desired == nil || *apiServer.Desired != 3 || apiServer.Replicas != 3 ||
		apiServer.Ready != 1 || apiServer.Available != 1 || apiServer.Unavailable != 2 ||
		apiServer.Updated != 3 || apiServer.ObservedGeneration != 5 {
		t.Fatalf("openshift-apiserver replica status not projected: %+v", apiServer)
	}
	if apiServer.ObservedPods != 1 || len(apiServer.Pods) != 1 || apiServer.Pods[0].Ready || apiServer.Pods[0].Restarts != 6 {
		t.Fatalf("openshift-apiserver pods not matched to their own selector: %+v", apiServer.Pods)
	}

	oauth := hcpHealthWorkloadByName(t, snapshot, "openshift-oauth-apiserver")
	if oauth.Ready != 3 || oauth.Available != 3 || oauth.Unavailable != 0 {
		t.Fatalf("openshift-oauth-apiserver replica status not projected: %+v", oauth)
	}
	if oauth.ObservedPods != 1 || len(oauth.Pods) != 1 || !oauth.Pods[0].Ready || oauth.Pods[0].Restarts != 0 {
		t.Fatalf("openshift-oauth-apiserver pods not matched to their own selector: %+v", oauth.Pods)
	}

	for resource, want := range map[string]string{
		"deployment:openshift-apiserver":       "complete",
		"pods:openshift-apiserver":             "complete",
		"deployment:openshift-oauth-apiserver": "complete",
		"pods:openshift-oauth-apiserver":       "complete",
	} {
		if snapshot.ReadStatus[resource] != want {
			t.Fatalf("readStatus[%s]=%q, want %q", resource, snapshot.ReadStatus[resource], want)
		}
	}
	// Neither of the other control-plane deployments in the namespace is read or published.
	for _, action := range client.Actions() {
		if action.GetVerb() != "get" {
			continue
		}
		if name := action.(clienttesting.GetAction).GetName(); name != "openshift-apiserver" && name != "openshift-oauth-apiserver" {
			t.Fatalf("read a deployment outside the targeted set: %q", name)
		}
	}
	if strings.Contains(content, "oauth-openshift\"") {
		t.Fatal("an untargeted deployment was published")
	}
}

// TestHCPFailureDiagnosticsAbsentOAuthAPIServer covers the supported topology in which
// the OAuth API server does not exist: the workload is reported not-found rather than
// as an error, and the other workload is still captured.
func TestHCPFailureDiagnosticsAbsentOAuthAPIServer(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "artifacts")
	t.Setenv("ARTIFACT_DIR", directory)
	client := fake.NewClientset(hcpHealthDeployment("openshift-apiserver", 2, 1))

	if err := WriteHCPFailureDiagnostics(context.Background(), client, hcpHealthDynamicClient(hcpHealthControlPlane()), hcpHealthScope, nil); err != nil {
		t.Fatal(err)
	}
	snapshot, content := readHCPHealthArtifact(t, directory)
	assertNoPrivateContent(t, content)
	if snapshot.ReadStatus["deployment:openshift-oauth-apiserver"] != "not-found" ||
		snapshot.ReadStatus["pods:openshift-oauth-apiserver"] != "not-collected" {
		t.Fatalf("an absent OAuth API server was not reported: %+v", snapshot.ReadStatus)
	}
	if apiServer := hcpHealthWorkloadByName(t, snapshot, "openshift-apiserver"); apiServer.Ready != 2 {
		t.Fatalf("the present workload was lost: %+v", apiServer)
	}
}

// TestHCPFailureDiagnosticsEventReasonAllowlist is the privacy regression for event
// reasons. A reason is published only when it is one of the known warning reasons; a
// value that merely looks like a machine identifier is counted as Other, so private text
// cannot reach the artifact by satisfying a shape test.
func TestHCPFailureDiagnosticsEventReasonAllowlist(t *testing.T) {
	for _, test := range []struct {
		name   string
		reason string
		want   string
	}{
		{name: "container waiting reason is not an event reason", reason: "CrashLoopBackOff", want: "Other"},
		{name: "known kubelet reason", reason: "Unhealthy", want: "Unhealthy"},
		{name: "known mount reason", reason: "FailedMount", want: "FailedMount"},
		{name: "known controller reason", reason: "ReplicaSetCreateError", want: "ReplicaSetCreateError"},
		{name: "identifier-shaped private value", reason: hcpHealthIdentifierShapedPrivate, want: "Other"},
		{name: "free text", reason: "node ip-10-0-1-2 is unreachable", want: "Other"},
		{name: "empty", reason: "", want: "Other"},
	} {
		t.Run(test.name, func(t *testing.T) {
			directory := filepath.Join(t.TempDir(), "artifacts")
			t.Setenv("ARTIFACT_DIR", directory)
			client := fake.NewClientset(
				hcpHealthDeployment("openshift-apiserver", 0, 3),
				hcpHealthDeployment("openshift-oauth-apiserver", 1, 0),
				hcpHealthEventObject("event-1", "Deployment", "openshift-apiserver", test.reason, corev1.EventTypeWarning, 4),
			)

			if err := WriteHCPFailureDiagnostics(context.Background(), client, hcpHealthDynamicClient(), hcpHealthScope, nil); err != nil {
				t.Fatal(err)
			}
			snapshot, content := readHCPHealthArtifact(t, directory)
			assertNoPrivateContent(t, content)
			if strings.Contains(content, test.reason) && test.want == "Other" && test.reason != "" {
				t.Fatalf("an unknown reason %q was echoed into the artifact", test.reason)
			}
			events := hcpHealthWorkloadByName(t, snapshot, "openshift-apiserver").WarningEvents
			if len(events) != 1 {
				t.Fatalf("the occurrence was dropped instead of categorised: %+v", events)
			}
			if events[0].Reason != test.want {
				t.Fatalf("reason=%q, want %q", events[0].Reason, test.want)
			}
			// The occurrence is still counted whatever its reason.
			if events[0].Count != 4 {
				t.Fatalf("occurrence count lost: %+v", events[0])
			}
		})
	}
}

// TestHCPHealthEventReasonIsAClosedSet pins the mapping itself, so adding a reason to the
// published set is a deliberate edit rather than a side effect of a shape rule.
func TestHCPHealthEventReasonIsAClosedSet(t *testing.T) {
	t.Parallel()
	for reason := range hcpHealthEventReasons {
		if got := hcpHealthEventReason(reason); got != reason {
			t.Fatalf("known reason %q mapped to %q", reason, got)
		}
		if safeIdentifier(reason) == "" {
			t.Fatalf("allowlisted reason %q is not a machine identifier", reason)
		}
	}
	for _, reason := range []string{hcpHealthIdentifierShapedPrivate, "Unknown", "CrashLoopBackOff", "x", "", "Failed "} {
		if got := hcpHealthEventReason(reason); got != hcpHealthReasonOther {
			t.Fatalf("reason %q outside the closed set mapped to %q", reason, got)
		}
	}
}
