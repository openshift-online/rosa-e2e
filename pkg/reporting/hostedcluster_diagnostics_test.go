package reporting

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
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
	clienttesting "k8s.io/client-go/testing"
	"k8s.io/utils/ptr"
)

const (
	hcDiagnosticsSensitive   = "SENSITIVE_SENTINEL"
	hcDiagnosticsNamespace   = "ocm-staging-2abc3def-sentinel-cluster"
	hcDiagnosticsClusterName = "sentinel-cluster"
	hcDiagnosticsPodName     = "openshift-apiserver-6d9bf9f8c4-sentinelpod"
	hcDiagnosticsNodeName    = "ip-10-0-7-42.ec2.internal"
	hcDiagnosticsReplicaSet  = "openshift-apiserver-6d9bf9f8c4"
	hcDiagnosticsPodIP       = "10.128.4.17"
	hcDiagnosticsHostIP      = "10.0.7.42"
	hcDiagnosticsPodUID      = "pod-uid"
)

var (
	hcDiagnosticsFixtureNamespaces = MCNamespaces{
		HCPNamespace: hcDiagnosticsNamespace,
		HCNamespace:  "ocm-staging-2abc3def",
		ClusterName:  hcDiagnosticsClusterName,
	}
	hcDiagnosticsSelector = map[string]string{"app": hcDiagnosticsSensitive}
	hcDiagnosticsStatuses = []string{"hostedClusterConditions", "componentDeployment", "componentReplicaSets", "componentPods", "componentEvents"}
)

func hcDiagnosticsTime(t *testing.T, value string) metav1.Time {
	t.Helper()
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		t.Fatal(err)
	}
	return metav1.NewTime(parsed)
}

// hcDiagnosticsPod builds a pod that declares exactly the containers it reports a status for,
// which is the shape of a pod whose kubelet has already reported on everything it runs.
func hcDiagnosticsPod(name, phase string, containers ...corev1.ContainerStatus) *corev1.Pod {
	return hcDiagnosticsPodWithSpec(name, phase, len(containers), containers...)
}

// hcDiagnosticsPodWithSpec builds a pod whose spec declares configured containers while its status
// reports only the given ones. A pod that has not started yet declares its containers and reports
// no status for any of them, so the two counts are independent.
func hcDiagnosticsPodWithSpec(name, phase string, configured int, containers ...corev1.ContainerStatus) *corev1.Pod {
	spec := corev1.PodSpec{NodeName: hcDiagnosticsNodeName}
	for index := range configured {
		spec.Containers = append(spec.Containers, corev1.Container{Name: hcDiagnosticsContainerName(index), Image: hcDiagnosticsSensitive})
	}
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: hcDiagnosticsNamespace, UID: types.UID(hcDiagnosticsPodUID), Labels: hcDiagnosticsSelector},
		Spec:       spec,
		Status: corev1.PodStatus{
			Phase: corev1.PodPhase(phase), Reason: hcDiagnosticsSensitive, Message: hcDiagnosticsSensitive,
			PodIP: hcDiagnosticsPodIP, HostIP: hcDiagnosticsHostIP,
			PodIPs:            []corev1.PodIP{{IP: hcDiagnosticsPodIP}},
			ContainerStatuses: containers,
		},
	}
}

// hcDiagnosticsContainerName names the containers a control plane openshift-apiserver pod runs,
// so the fixture pods declare a realistic spec.
func hcDiagnosticsContainerName(index int) string {
	names := []string{hcDiagnosticsComponent, "audit-logs"}
	if index < len(names) {
		return names[index]
	}
	return fmt.Sprintf("%s-%d", hcDiagnosticsComponent, index)
}

func hcDiagnosticsContainer(ready bool, restarts int32) corev1.ContainerStatus {
	return corev1.ContainerStatus{
		Name: hcDiagnosticsComponent, Image: hcDiagnosticsSensitive, ImageID: hcDiagnosticsSensitive,
		Ready: ready, RestartCount: restarts,
		State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: hcDiagnosticsSensitive, Message: hcDiagnosticsSensitive}},
	}
}

func hcDiagnosticsEvent(t *testing.T, name, kind, involved, eventType, reason string, count int32, first, last string) *corev1.Event {
	t.Helper()
	return &corev1.Event{
		ObjectMeta:     metav1.ObjectMeta{Name: name, Namespace: hcDiagnosticsNamespace},
		InvolvedObject: corev1.ObjectReference{Kind: kind, Name: involved, Namespace: hcDiagnosticsNamespace},
		Type:           eventType, Reason: reason, Message: hcDiagnosticsSensitive, Count: count,
		FirstTimestamp: hcDiagnosticsTime(t, first), LastTimestamp: hcDiagnosticsTime(t, last),
	}
}

// hcDiagnosticsFixture builds a management cluster whose every free-form field carries a sentinel
// and whose enumerated fields include values the allowlists must reject, so a sanitizer that
// stopped sanitizing would show up in the leak assertions.
func hcDiagnosticsFixture(t *testing.T) (*fake.Clientset, *dynamicfake.FakeDynamicClient) {
	t.Helper()
	owner := metav1.ObjectMeta{Name: hcDiagnosticsComponent, Namespace: hcDiagnosticsNamespace, UID: types.UID("deployment-uid"), Labels: hcDiagnosticsSelector, Annotations: map[string]string{"private": hcDiagnosticsSensitive}}
	deployment := &appsv1.Deployment{
		ObjectMeta: owner,
		Spec: appsv1.DeploymentSpec{
			Replicas: ptr.To(int32(3)),
			Selector: &metav1.LabelSelector{MatchLabels: hcDiagnosticsSelector},
			Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: hcDiagnosticsSelector}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: hcDiagnosticsComponent, Image: hcDiagnosticsSensitive}}}},
		},
		Status: appsv1.DeploymentStatus{
			Replicas: 3, ReadyReplicas: 1, AvailableReplicas: 1, UpdatedReplicas: 2, UnavailableReplicas: 2,
			Conditions: []appsv1.DeploymentCondition{{
				Type: appsv1.DeploymentAvailable, Status: corev1.ConditionFalse,
				Reason: "MinimumReplicasUnavailable", Message: hcDiagnosticsSensitive,
				LastUpdateTime:     hcDiagnosticsTime(t, "2026-05-04T10:10:00Z"),
				LastTransitionTime: hcDiagnosticsTime(t, "2026-05-04T10:11:00Z"),
			}, {
				Type: appsv1.DeploymentProgressing, Status: corev1.ConditionStatus(hcDiagnosticsSensitive),
				Reason: hcDiagnosticsSensitive + " free form", Message: hcDiagnosticsSensitive,
			}},
		},
	}
	replicaSet := &appsv1.ReplicaSet{ObjectMeta: metav1.ObjectMeta{
		Name: hcDiagnosticsReplicaSet, Namespace: hcDiagnosticsNamespace, UID: types.UID("replicaset-uid"), Labels: hcDiagnosticsSelector,
		OwnerReferences: []metav1.OwnerReference{{Kind: "Deployment", Name: owner.Name, UID: owner.UID, Controller: ptr.To(true)}},
	}}
	unownedReplicaSet := &appsv1.ReplicaSet{ObjectMeta: metav1.ObjectMeta{Name: "unowned-replicaset", Namespace: hcDiagnosticsNamespace, UID: types.UID("unowned-uid"), Labels: hcDiagnosticsSelector}}
	otherPod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "kube-apiserver-0", Namespace: hcDiagnosticsNamespace, Labels: map[string]string{"app": "kube-apiserver"}},
		Status:     corev1.PodStatus{Phase: corev1.PodFailed},
	}
	seriesEvent := &corev1.Event{
		ObjectMeta:     metav1.ObjectMeta{Name: "e8", Namespace: hcDiagnosticsNamespace},
		InvolvedObject: corev1.ObjectReference{Kind: "Pod", Name: hcDiagnosticsPodName},
		Type:           corev1.EventTypeWarning, Reason: "Killing", Message: hcDiagnosticsSensitive,
		EventTime: metav1.NewMicroTime(hcDiagnosticsTime(t, "2026-05-04T10:03:00Z").Time),
		Series:    &corev1.EventSeries{Count: 4, LastObservedTime: metav1.NewMicroTime(hcDiagnosticsTime(t, "2026-05-04T10:14:00Z").Time)},
	}
	eventTimeOnlyEvent := &corev1.Event{
		ObjectMeta:     metav1.ObjectMeta{Name: "e7", Namespace: hcDiagnosticsNamespace},
		InvolvedObject: corev1.ObjectReference{Kind: "Pod", Name: hcDiagnosticsPodName},
		Type:           corev1.EventTypeWarning, Reason: "ProbeFailure", Message: hcDiagnosticsSensitive,
		EventTime: metav1.NewMicroTime(hcDiagnosticsTime(t, "2026-05-04T10:13:00Z").Time),
	}
	client := fake.NewClientset(
		deployment, replicaSet, unownedReplicaSet, otherPod,
		hcDiagnosticsPod(hcDiagnosticsPodName, string(corev1.PodRunning), hcDiagnosticsContainer(true, 4), hcDiagnosticsContainer(false, 1)),
		hcDiagnosticsPod("openshift-apiserver-6d9bf9f8c4-pendingpod", string(corev1.PodPending), hcDiagnosticsContainer(false, 0)),
		// A pod still waiting to be scheduled declares its two containers and reports no status
		// for either of them.
		hcDiagnosticsPodWithSpec("openshift-apiserver-6d9bf9f8c4-unstartedpod", string(corev1.PodPending), 2),
		hcDiagnosticsPod("openshift-apiserver-6d9bf9f8c4-readypod", string(corev1.PodRunning), hcDiagnosticsContainer(true, 0), hcDiagnosticsContainer(true, 0)),
		hcDiagnosticsPod("openshift-apiserver-6d9bf9f8c4-oddpod", hcDiagnosticsSensitive, hcDiagnosticsContainer(false, 0)),
		hcDiagnosticsEvent(t, "e1", "Deployment", hcDiagnosticsComponent, corev1.EventTypeNormal, "ScalingReplicaSet", 1, "2026-05-04T10:00:00Z", "2026-05-04T10:00:00Z"),
		hcDiagnosticsEvent(t, "e2", "ReplicaSet", replicaSet.Name, corev1.EventTypeWarning, "FailedCreate", 3, "2026-05-04T10:01:00Z", "2026-05-04T10:05:00Z"),
		hcDiagnosticsEvent(t, "e3", "Pod", hcDiagnosticsPodName, corev1.EventTypeWarning, "FailedCreate", 2, "2026-05-04T10:02:00Z", "2026-05-04T10:09:00Z"),
		hcDiagnosticsEvent(t, "e4", "Pod", otherPod.Name, corev1.EventTypeWarning, "OtherComponentEvent", 7, "2026-05-04T10:03:00Z", "2026-05-04T10:04:00Z"),
		hcDiagnosticsEvent(t, "e5", "ReplicaSet", unownedReplicaSet.Name, corev1.EventTypeWarning, "UnownedReplicaSetEvent", 9, "2026-05-04T10:03:00Z", "2026-05-04T10:04:00Z"),
		hcDiagnosticsEvent(t, "e6", "Node", hcDiagnosticsNodeName, corev1.EventTypeWarning, "NodeNotReady", 5, "2026-05-04T10:03:00Z", "2026-05-04T10:04:00Z"),
		hcDiagnosticsEvent(t, "e9", "Pod", hcDiagnosticsPodName, hcDiagnosticsSensitive, "Unhealthy", 1, "2026-05-04T10:15:00Z", "2026-05-04T10:16:00Z"),
		eventTimeOnlyEvent, seriesEvent,
	)
	hostedCluster := &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "hypershift.openshift.io/v1beta1", "kind": "HostedCluster",
		"metadata": map[string]interface{}{"name": hcDiagnosticsClusterName, "namespace": hcDiagnosticsFixtureNamespaces.HCNamespace, "annotations": map[string]interface{}{"private": hcDiagnosticsSensitive}},
		"spec":     map[string]interface{}{"pullSecret": hcDiagnosticsSensitive},
		"status": map[string]interface{}{"kubeconfig": hcDiagnosticsSensitive, "conditions": []interface{}{
			map[string]interface{}{"type": "Available", "status": "True", "reason": "AsExpected", "lastProbeTime": "2026-05-04T09:58:00Z", "lastTransitionTime": "2026-05-04T09:59:00Z", "message": hcDiagnosticsSensitive},
			map[string]interface{}{"type": "Degraded", "status": "True", "reason": "UnavailableReplicas", "lastTransitionTime": "2026-05-04T10:12:00Z", "message": hcDiagnosticsSensitive},
			map[string]interface{}{"type": "ClusterVersionSucceeding", "status": "Unknown", "reason": hcDiagnosticsSensitive + " not an identifier", "message": hcDiagnosticsSensitive},
			map[string]interface{}{"type": "ValidConfiguration", "status": hcDiagnosticsSensitive, "reason": "AsExpected", "lastTransitionTime": "not a timestamp " + hcDiagnosticsSensitive},
			"not a condition",
		}},
	}}
	return client, dynamicfake.NewSimpleDynamicClient(runtime.NewScheme(), hostedCluster)
}

func decodeHostedClusterDiagnostics(t *testing.T, output string) hostedClusterDiagnostics {
	t.Helper()
	header, body, found := strings.Cut(output, "\n")
	if !found || header != hcDiagnosticsHeader {
		t.Fatalf("unexpected diagnostics header: %q", output)
	}
	var snapshot hostedClusterDiagnostics
	if err := json.Unmarshal([]byte(body), &snapshot); err != nil {
		t.Fatalf("diagnostics are not valid JSON: %v", err)
	}
	return snapshot
}

func assertReadStatus(t *testing.T, snapshot hostedClusterDiagnostics, want map[string]string) {
	t.Helper()
	for resource, status := range want {
		if got := snapshot.ReadStatus[resource]; got != status {
			t.Fatalf("read status of %s is %q, want %q", resource, got, status)
		}
	}
}

func allReadStatuses(status string) map[string]string {
	statuses := make(map[string]string, len(hcDiagnosticsStatuses))
	for _, resource := range hcDiagnosticsStatuses {
		statuses[resource] = status
	}
	return statuses
}

func TestHostedClusterFailureDiagnosticsReportsRequestedFields(t *testing.T) {
	client, dynamicClient := hcDiagnosticsFixture(t)
	output := DescribeHostedClusterFailure(context.Background(), client, dynamicClient, hcDiagnosticsFixtureNamespaces)
	snapshot := decodeHostedClusterDiagnostics(t, output)

	if snapshot.CapturedAt.IsZero() {
		t.Fatal("capture time missing")
	}
	assertReadStatus(t, snapshot, allReadStatuses("complete"))

	wantConditions := []hcDiagnosticCondition{
		{Type: "Available", Status: "True", Reason: "AsExpected", LastProbeTime: "2026-05-04T09:58:00Z", LastTransitionTime: "2026-05-04T09:59:00Z"},
		{Type: "Degraded", Status: "True", Reason: "UnavailableReplicas", LastTransitionTime: "2026-05-04T10:12:00Z"},
		{Type: "ClusterVersionSucceeding", Status: "Unknown", Reason: diagnosticUnavailable},
		{Type: "ValidConfiguration", Status: diagnosticUnavailable, Reason: "AsExpected", LastTransitionTime: diagnosticUnavailable},
	}
	if got := snapshot.HostedClusterConditions; !slices.Equal(got, wantConditions) {
		t.Fatalf("HostedCluster conditions are %+v, want %+v", got, wantConditions)
	}

	wantConditionSet := []hcDiagnosticDeploymentCondition{
		{Type: "Available", Status: "False", Reason: "MinimumReplicasUnavailable", LastUpdateTime: "2026-05-04T10:10:00Z", LastTransitionTime: "2026-05-04T10:11:00Z"},
		{Type: "Progressing", Status: diagnosticUnavailable, Reason: diagnosticUnavailable},
	}
	deployment := snapshot.ComponentDeployment
	if deployment == nil {
		t.Fatal("component deployment missing")
	}
	if deployment.DesiredReplicas == nil || *deployment.DesiredReplicas != 3 || deployment.Replicas != 3 ||
		deployment.ReadyReplicas != 1 || deployment.AvailableReplicas != 1 || deployment.UpdatedReplicas != 2 ||
		deployment.UnavailableReplicas != 2 || !slices.Equal(deployment.Conditions, wantConditionSet) {
		t.Fatalf("component deployment is %+v", deployment)
	}

	wantPods := []hcDiagnosticPod{
		{Phase: "Pending", ContainersTotal: 1, ContainersReady: 0, Restarts: 0},
		{Phase: "Pending", ContainersTotal: 2, ContainersReady: 0, Restarts: 0},
		{Phase: "Running", ContainersTotal: 2, ContainersReady: 1, Restarts: 5},
		{Phase: "Running", ContainersTotal: 2, ContainersReady: 2, Restarts: 0},
		{Phase: diagnosticUnavailable, ContainersTotal: 1, ContainersReady: 0, Restarts: 0},
	}
	if got := snapshot.ComponentPods; !slices.Equal(got, wantPods) {
		t.Fatalf("component pods are %+v, want %+v", got, wantPods)
	}

	wantEvents := []hcDiagnosticEvent{
		{Type: corev1.EventTypeWarning, Reason: "FailedCreate", Count: 5, FirstObserved: "2026-05-04T10:01:00Z", LastObserved: "2026-05-04T10:09:00Z"},
		{Type: corev1.EventTypeWarning, Reason: "Killing", Count: 4, FirstObserved: "2026-05-04T10:03:00Z", LastObserved: "2026-05-04T10:14:00Z"},
		{Type: corev1.EventTypeWarning, Reason: "ProbeFailure", Count: 1, FirstObserved: "2026-05-04T10:13:00Z", LastObserved: "2026-05-04T10:13:00Z"},
		{Type: diagnosticUnavailable, Reason: "Unhealthy", Count: 1, FirstObserved: "2026-05-04T10:15:00Z", LastObserved: "2026-05-04T10:16:00Z"},
		{Type: corev1.EventTypeNormal, Reason: "ScalingReplicaSet", Count: 1, FirstObserved: "2026-05-04T10:00:00Z", LastObserved: "2026-05-04T10:00:00Z"},
	}
	if got := snapshot.ComponentEvents; !slices.Equal(got, wantEvents) {
		t.Fatalf("component events are %+v, want %+v", got, wantEvents)
	}
}

// TestHostedClusterFailureDiagnosticsCountsConfiguredContainers pins the readiness denominator to
// the containers a pod declares rather than to the container statuses it has reported. Counting
// statuses described a pending pod waiting for two containers as 0 containers total, which reads
// as a healthy pod with nothing left to start.
func TestHostedClusterFailureDiagnosticsCountsConfiguredContainers(t *testing.T) {
	client, dynamicClient := hcDiagnosticsFixture(t)
	output := DescribeHostedClusterFailure(context.Background(), client, dynamicClient, hcDiagnosticsFixtureNamespaces)
	snapshot := decodeHostedClusterDiagnostics(t, output)
	assertReadStatus(t, snapshot, map[string]string{"componentPods": "complete"})

	unstarted := hcDiagnosticPod{Phase: string(corev1.PodPending), ContainersTotal: 2, ContainersReady: 0, Restarts: 0}
	if !slices.Contains(snapshot.ComponentPods, unstarted) {
		t.Fatalf("component pods are %+v, want the pod configured with two containers and no reported status as %+v", snapshot.ComponentPods, unstarted)
	}
	// Readiness and restarts keep coming from the reported statuses, so a fully reported pod
	// carries the same counts it did before.
	reported := hcDiagnosticPod{Phase: string(corev1.PodRunning), ContainersTotal: 2, ContainersReady: 1, Restarts: 5}
	if !slices.Contains(snapshot.ComponentPods, reported) {
		t.Fatalf("component pods are %+v, want the fully reported pod as %+v", snapshot.ComponentPods, reported)
	}
}

func TestHostedClusterFailureDiagnosticsLeaksNothing(t *testing.T) {
	client, dynamicClient := hcDiagnosticsFixture(t)
	output := DescribeHostedClusterFailure(context.Background(), client, dynamicClient, hcDiagnosticsFixtureNamespaces)
	snapshot := decodeHostedClusterDiagnostics(t, output)

	// Absence only proves something when the snapshot actually collected the cluster.
	assertReadStatus(t, snapshot, allReadStatuses("complete"))
	if len(snapshot.HostedClusterConditions) == 0 || snapshot.ComponentDeployment == nil ||
		len(snapshot.ComponentDeployment.Conditions) == 0 || len(snapshot.ComponentPods) == 0 || len(snapshot.ComponentEvents) == 0 {
		t.Fatalf("the leak assertions would be vacuous on this snapshot: %s", output)
	}

	for _, forbidden := range []string{
		hcDiagnosticsSensitive,
		hcDiagnosticsNamespace,
		hcDiagnosticsFixtureNamespaces.HCNamespace,
		hcDiagnosticsClusterName,
		hcDiagnosticsPodName,
		hcDiagnosticsNodeName,
		hcDiagnosticsComponent,
		hcDiagnosticsReplicaSet,
		"deployment-uid",
		"replicaset-uid",
		"kube-apiserver",
		"OtherComponentEvent",
		"UnownedReplicaSetEvent",
		"NodeNotReady",
		hcDiagnosticsPodIP,
		hcDiagnosticsHostIP,
		hcDiagnosticsPodUID,
		"message",
		"pullSecret",
		"kubeconfig",
	} {
		if strings.Contains(output, forbidden) {
			t.Fatalf("diagnostics leak %q:\n%s", forbidden, output)
		}
	}
}

// TestHostedClusterFailureDiagnosticsBounded pins the caps: a management cluster that returns more
// than the snapshot is willing to report must be truncated, not copied.
func TestHostedClusterFailureDiagnosticsBounded(t *testing.T) {
	client, _ := hcDiagnosticsFixture(t)
	conditions := make([]interface{}, 0, hcDiagnosticsMaxConditions+10)
	for index := range hcDiagnosticsMaxConditions + 8 {
		conditions = append(conditions, map[string]interface{}{"type": fmt.Sprintf("Condition%d", index), "status": "False", "reason": "AsExpected"})
	}
	// Last in API order: the cap must keep the conditions the health verdict is made of.
	conditions = append(conditions,
		map[string]interface{}{"type": hcConditionAvailable, "status": "False", "reason": "AsExpected"},
		map[string]interface{}{"type": hcConditionDegraded, "status": "True", "reason": "AsExpected"},
	)
	hostedCluster := &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "hypershift.openshift.io/v1beta1", "kind": "HostedCluster",
		"metadata": map[string]interface{}{"name": hcDiagnosticsClusterName, "namespace": hcDiagnosticsFixtureNamespaces.HCNamespace},
		"status":   map[string]interface{}{"conditions": conditions},
	}}
	dynamicClient := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme(), hostedCluster)

	pods := &corev1.PodList{ListMeta: metav1.ListMeta{Continue: "next-page"}}
	for index := range hcDiagnosticsMaxPods + 8 {
		pods.Items = append(pods.Items, *hcDiagnosticsPod(fmt.Sprintf("pod-%d", index), string(corev1.PodRunning), hcDiagnosticsContainer(false, int32(index))))
	}
	client.PrependReactor("list", "pods", func(clienttesting.Action) (bool, runtime.Object, error) { return true, pods, nil })

	events := &corev1.EventList{}
	for index := range hcDiagnosticsMaxEvents + 8 {
		events.Items = append(events.Items, *hcDiagnosticsEvent(t, fmt.Sprintf("event-%d", index), "Deployment", hcDiagnosticsComponent, corev1.EventTypeWarning, fmt.Sprintf("Reason%d", index), 1, "2026-05-04T10:00:00Z", "2026-05-04T10:00:00Z"))
	}
	events.Items = append(events.Items, *hcDiagnosticsEvent(t, "normal", "Deployment", hcDiagnosticsComponent, corev1.EventTypeNormal, "ScalingReplicaSet", 1, "2026-05-04T10:00:00Z", "2026-05-04T10:00:00Z"))
	client.PrependReactor("list", "events", func(clienttesting.Action) (bool, runtime.Object, error) { return true, events, nil })

	snapshot := decodeHostedClusterDiagnostics(t, DescribeHostedClusterFailure(context.Background(), client, dynamicClient, hcDiagnosticsFixtureNamespaces))
	assertReadStatus(t, snapshot, map[string]string{"hostedClusterConditions": "truncated", "componentPods": "truncated", "componentEvents": "truncated"})
	if len(snapshot.HostedClusterConditions) != hcDiagnosticsMaxConditions {
		t.Fatalf("reported %d conditions, want %d", len(snapshot.HostedClusterConditions), hcDiagnosticsMaxConditions)
	}
	if got := []string{snapshot.HostedClusterConditions[0].Type, snapshot.HostedClusterConditions[1].Type}; !slices.Equal(got, []string{hcConditionAvailable, hcConditionDegraded}) {
		t.Fatalf("the condition cap dropped the verdict's own conditions, leading with %v", got)
	}
	if len(snapshot.ComponentPods) != hcDiagnosticsMaxPods {
		t.Fatalf("reported %d pods, want %d", len(snapshot.ComponentPods), hcDiagnosticsMaxPods)
	}
	if len(snapshot.ComponentEvents) != hcDiagnosticsMaxEvents {
		t.Fatalf("reported %d event classes, want %d", len(snapshot.ComponentEvents), hcDiagnosticsMaxEvents)
	}
	for _, event := range snapshot.ComponentEvents {
		if event.Type != corev1.EventTypeWarning {
			t.Fatalf("the event cap dropped a warning in favour of %+v", event)
		}
	}
}

func TestHostedClusterFailureDiagnosticsMarksUnavailableSubQueries(t *testing.T) {
	forbidden := apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, hcDiagnosticsPodName, errors.New(hcDiagnosticsSensitive))
	tests := []struct {
		name   string
		client func(*testing.T) (kubernetes.Interface, dynamic.Interface)
		want   map[string]string
	}{
		{
			name:   "no clients",
			client: func(*testing.T) (kubernetes.Interface, dynamic.Interface) { return nil, nil },
			want:   allReadStatuses(hcDiagnosticsClientUnavailable),
		},
		{
			name: "empty cluster",
			client: func(*testing.T) (kubernetes.Interface, dynamic.Interface) {
				return fake.NewClientset(), dynamicfake.NewSimpleDynamicClient(runtime.NewScheme())
			},
			want: map[string]string{
				"hostedClusterConditions": "not-found",
				"componentDeployment":     "not-found",
				"componentReplicaSets":    hcDiagnosticsSelectorUnavailable,
				"componentPods":           hcDiagnosticsSelectorUnavailable,
				"componentEvents":         "complete",
			},
		},
		{
			name: "access denied",
			client: func(t *testing.T) (kubernetes.Interface, dynamic.Interface) {
				client, dynamicClient := hcDiagnosticsFixture(t)
				client.PrependReactor("*", "*", func(clienttesting.Action) (bool, runtime.Object, error) { return true, nil, forbidden })
				dynamicClient.PrependReactor("*", "*", func(clienttesting.Action) (bool, runtime.Object, error) { return true, nil, forbidden })
				return client, dynamicClient
			},
			want: map[string]string{
				"hostedClusterConditions": "access-denied",
				"componentDeployment":     "access-denied",
				"componentReplicaSets":    hcDiagnosticsSelectorUnavailable,
				"componentPods":           hcDiagnosticsSelectorUnavailable,
				"componentEvents":         "access-denied",
			},
		},
		{
			name: "list timeout",
			client: func(t *testing.T) (kubernetes.Interface, dynamic.Interface) {
				client, dynamicClient := hcDiagnosticsFixture(t)
				client.PrependReactor("list", "*", func(clienttesting.Action) (bool, runtime.Object, error) {
					return true, nil, context.DeadlineExceeded
				})
				return client, dynamicClient
			},
			want: map[string]string{
				"hostedClusterConditions": "complete",
				"componentDeployment":     "complete",
				"componentReplicaSets":    "timeout",
				"componentPods":           "timeout",
				"componentEvents":         "timeout",
			},
		},
		{
			name: "list failure",
			client: func(t *testing.T) (kubernetes.Interface, dynamic.Interface) {
				client, dynamicClient := hcDiagnosticsFixture(t)
				client.PrependReactor("list", "*", func(clienttesting.Action) (bool, runtime.Object, error) {
					return true, nil, errors.New(hcDiagnosticsSensitive)
				})
				return client, dynamicClient
			},
			want: map[string]string{
				"componentReplicaSets": "read-failed",
				"componentPods":        "read-failed",
				"componentEvents":      "read-failed",
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			client, dynamicClient := test.client(t)
			output := DescribeHostedClusterFailure(context.Background(), client, dynamicClient, hcDiagnosticsFixtureNamespaces)
			assertReadStatus(t, decodeHostedClusterDiagnostics(t, output), test.want)
			if strings.Contains(output, hcDiagnosticsPodName) || strings.Contains(output, hcDiagnosticsSensitive) || strings.Contains(output, "forbidden") {
				t.Fatalf("diagnostics leak the API error:\n%s", output)
			}
		})
	}
}

func TestHostedClusterFailureDiagnosticsHandlesMalformedConditions(t *testing.T) {
	for _, test := range []struct {
		name       string
		status     map[string]interface{}
		want       string
		conditions int
	}{
		{name: "absent", status: map[string]interface{}{}, want: "complete"},
		{name: "wrong type", status: map[string]interface{}{"conditions": hcDiagnosticsSensitive}, want: "read-failed"},
		{
			name:       "non-map element",
			status:     map[string]interface{}{"conditions": []interface{}{hcDiagnosticsSensitive, map[string]interface{}{"type": "Degraded", "status": "True", "reason": "AsExpected"}}},
			want:       "complete",
			conditions: 1,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			client, _ := hcDiagnosticsFixture(t)
			hostedCluster := &unstructured.Unstructured{Object: map[string]interface{}{
				"apiVersion": "hypershift.openshift.io/v1beta1", "kind": "HostedCluster",
				"metadata": map[string]interface{}{"name": hcDiagnosticsClusterName, "namespace": hcDiagnosticsFixtureNamespaces.HCNamespace},
				"status":   test.status,
			}}
			output := DescribeHostedClusterFailure(context.Background(), client, dynamicfake.NewSimpleDynamicClient(runtime.NewScheme(), hostedCluster), hcDiagnosticsFixtureNamespaces)
			snapshot := decodeHostedClusterDiagnostics(t, output)
			assertReadStatus(t, snapshot, map[string]string{"hostedClusterConditions": test.want})
			if len(snapshot.HostedClusterConditions) != test.conditions {
				t.Fatalf("reported %d conditions, want %d", len(snapshot.HostedClusterConditions), test.conditions)
			}
			if strings.Contains(output, hcDiagnosticsSensitive) {
				t.Fatalf("malformed conditions leaked into the snapshot:\n%s", output)
			}
		})
	}
}

// TestHostedClusterFailureDiagnosticsSurvivesPanic covers the last way an advisory snapshot could
// cost the verdict: Gomega evaluates it inside the failing assertion, so a panic would escape the
// spec and replace the health failure with a stack trace.
func TestHostedClusterFailureDiagnosticsSurvivesPanic(t *testing.T) {
	client, dynamicClient := hcDiagnosticsFixture(t)
	client.PrependReactor("get", "deployments", func(clienttesting.Action) (bool, runtime.Object, error) {
		panic(hcDiagnosticsSensitive)
	})
	output := DescribeHostedClusterFailure(context.Background(), client, dynamicClient, hcDiagnosticsFixtureNamespaces)
	if want := hcDiagnosticsHeader + " " + diagnosticUnavailable; output != want {
		t.Fatalf("a panicking collector produced %q, want %q", output, want)
	}
}

// TestDiagnosticsContextDetachesFromCaller covers the reason collection runs on its own deadline:
// the assertion it describes may well have failed because its own context expired.
func TestDiagnosticsContextDetachesFromCaller(t *testing.T) {
	parent, cancelParent := context.WithCancel(context.Background())
	cancelParent()
	ctx, cancel := diagnosticsContext(parent, time.Minute)
	defer cancel()
	if err := ctx.Err(); err != nil {
		t.Fatalf("a cancelled caller context must not cancel collection: %v", err)
	}
	deadline, ok := ctx.Deadline()
	if !ok || time.Until(deadline) <= 0 {
		t.Fatalf("collection must run under its own deadline, got %v (set: %v)", deadline, ok)
	}
	var missing context.Context
	absentCtx, cancelAbsent := diagnosticsContext(missing, time.Minute)
	defer cancelAbsent()
	if absentCtx.Err() != nil {
		t.Fatal("a missing caller context must still yield a usable one")
	}
}

func TestHostedClusterFailureDiagnosticsRejectsUnresolvedNamespaces(t *testing.T) {
	client, dynamicClient := hcDiagnosticsFixture(t)
	snapshot := decodeHostedClusterDiagnostics(t, DescribeHostedClusterFailure(context.Background(), client, dynamicClient, MCNamespaces{}))
	assertReadStatus(t, snapshot, allReadStatuses(hcDiagnosticsInputUnavailable))
	if snapshot.ComponentDeployment != nil || snapshot.ComponentPods != nil || snapshot.ComponentEvents != nil || snapshot.HostedClusterConditions != nil {
		t.Fatalf("unresolved namespaces must collect nothing: %+v", snapshot)
	}
}

// TestHostedClusterFailureDiagnosticsIgnoresUnselectiveDeployment guards the selector: a Deployment
// without one must not turn the pod and ReplicaSet queries into namespace-wide listings.
func TestHostedClusterFailureDiagnosticsIgnoresUnselectiveDeployment(t *testing.T) {
	for _, test := range []struct {
		name     string
		selector *metav1.LabelSelector
	}{
		{name: "nil selector", selector: nil},
		{name: "empty selector", selector: &metav1.LabelSelector{}},
	} {
		t.Run(test.name, func(t *testing.T) {
			client, dynamicClient := hcDiagnosticsFixture(t)
			client.PrependReactor("get", "deployments", func(clienttesting.Action) (bool, runtime.Object, error) {
				return true, &appsv1.Deployment{
					ObjectMeta: metav1.ObjectMeta{Name: hcDiagnosticsComponent, Namespace: hcDiagnosticsNamespace, UID: types.UID("deployment-uid")},
					Spec:       appsv1.DeploymentSpec{Selector: test.selector},
				}, nil
			})
			snapshot := decodeHostedClusterDiagnostics(t, DescribeHostedClusterFailure(context.Background(), client, dynamicClient, hcDiagnosticsFixtureNamespaces))
			assertReadStatus(t, snapshot, map[string]string{
				"componentDeployment":  "complete",
				"componentReplicaSets": hcDiagnosticsSelectorUnavailable,
				"componentPods":        hcDiagnosticsSelectorUnavailable,
			})
			if len(snapshot.ComponentPods) != 0 {
				t.Fatalf("an unselective Deployment reported %d pods", len(snapshot.ComponentPods))
			}
		})
	}
}
