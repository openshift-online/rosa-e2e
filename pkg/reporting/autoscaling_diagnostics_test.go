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
	"sync/atomic"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	clienttesting "k8s.io/client-go/testing"
)

// autoscalingSecret is planted in every field the collector must not publish verbatim:
// messages, labels, annotations, free-form spec, AWS instance identity, and the enum and
// timestamp fields the projection does read and sanitize.
const autoscalingSecret = "AUTOSCALING_SENSITIVE_SENTINEL"

// autoscalingNodeName is the shape that makes event object names risky: a node hostname
// with an embedded private address.
const autoscalingNodeName = "ip-10-0-128-45.ec2.internal"

const (
	autoscalingTestPool      = "workers"
	autoscalingTestWorkload  = "e2e-autoscaling-test"
	autoscalingTestHC        = "ocm-staging-123"
	autoscalingTestHCP       = "ocm-staging-123-example"
	autoscalingTestCluster   = "example"
	autoscalingTestMD        = "example-workers"
	autoscalingTestSiblingMD = "example-workers-2"
	autoscalingTestTime      = "2026-12-23T06:05:00Z"
)

var autoscalingTestScope = AutoscalingScope{
	WorkloadNamespace: autoscalingTestWorkload,
	NodePoolID:        autoscalingTestPool,
	ClusterName:       autoscalingTestCluster,
	HCNamespace:       autoscalingTestHC,
	HCPNamespace:      autoscalingTestHCP,
}

func autoscalingListKinds() map[schema.GroupVersionResource]string {
	return map[schema.GroupVersionResource]string{
		autoscalingNodePoolGVRs[0]:          "NodePoolList",
		autoscalingMachineDeploymentGVRs[0]: "MachineDeploymentList",
		autoscalingMachineGVRs[0]:           "MachineList",
		autoscalingAWSMachineGVRs[0]:        "AWSMachineList",
	}
}

func autoscalingUnstructured(gvr schema.GroupVersionResource, kind, namespace, name string, content map[string]interface{}) *unstructured.Unstructured {
	object := map[string]interface{}{
		"apiVersion": gvr.GroupVersion().String(),
		"kind":       kind,
		"metadata": map[string]interface{}{
			"name":              name,
			"namespace":         namespace,
			"generation":        int64(3),
			"creationTimestamp": "2026-12-23T06:00:00Z",
			"labels":            map[string]interface{}{"pool": autoscalingSecret},
			"annotations":       map[string]interface{}{"note": autoscalingSecret},
		},
	}
	for key, value := range content {
		object[key] = value
	}
	return &unstructured.Unstructured{Object: object}
}

// autoscalingRawCondition builds one unstructured condition. transition is supplied so a
// test can plant an unparseable timestamp where the projection must drop it.
func autoscalingRawCondition(kind, status, reason, transition string) map[string]interface{} {
	return map[string]interface{}{
		"type":               kind,
		"status":             status,
		"reason":             reason,
		"message":            autoscalingSecret,
		"lastTransitionTime": transition,
		"observedGeneration": int64(3),
	}
}

func autoscalingNodePoolObject(name string, min, max int64) *unstructured.Unstructured {
	return autoscalingUnstructured(autoscalingNodePoolGVRs[0], "NodePool", autoscalingTestHC, name, map[string]interface{}{
		"spec": map[string]interface{}{
			"clusterName": autoscalingSecret,
			"autoScaling": map[string]interface{}{"min": min, "max": max},
		},
		"status": map[string]interface{}{
			"replicas":           int64(2),
			"observedGeneration": int64(3),
			"conditions": []interface{}{
				autoscalingRawCondition("Ready", "False", "ScalingUp", autoscalingTestTime),
				// An unparseable transition time must be dropped, not echoed.
				autoscalingRawCondition("AutoscalingEnabled", "True", "AsExpected", autoscalingSecret),
				// Dropped: the type is outside the allowlist.
				autoscalingRawCondition("SomethingElse", "True", "AsExpected", autoscalingTestTime),
				// Dropped: the status is not a Kubernetes condition status.
				autoscalingRawCondition("Ready", autoscalingSecret, "AsExpected", autoscalingTestTime),
			},
		},
	})
}

func autoscalingMachineDeploymentObject(name string) *unstructured.Unstructured {
	return autoscalingUnstructured(autoscalingMachineDeploymentGVRs[0], "MachineDeployment", autoscalingTestHCP, name, map[string]interface{}{
		"spec": map[string]interface{}{"replicas": int64(4)},
		"status": map[string]interface{}{
			"replicas":            int64(2),
			"readyReplicas":       int64(2),
			"availableReplicas":   int64(2),
			"unavailableReplicas": int64(2),
			"conditions": []interface{}{
				autoscalingRawCondition("Available", "False", "WaitingForAvailableMachines", autoscalingTestTime),
			},
		},
	})
}

func autoscalingMachineObject(name, phase string) *unstructured.Unstructured {
	return autoscalingUnstructured(autoscalingMachineGVRs[0], "Machine", autoscalingTestHCP, name, map[string]interface{}{
		"status": map[string]interface{}{
			"phase": phase,
			"conditions": []interface{}{
				autoscalingRawCondition("Ready", "False", "InstanceProvisionFailed", autoscalingTestTime),
			},
		},
	})
}

func autoscalingAWSMachineObject(name, instanceState string) *unstructured.Unstructured {
	return autoscalingUnstructured(autoscalingAWSMachineGVRs[0], "AWSMachine", autoscalingTestHCP, name, map[string]interface{}{
		"spec": map[string]interface{}{"providerID": "aws:///us-east-1a/i-" + autoscalingSecret},
		"status": map[string]interface{}{
			"instanceState": instanceState,
			"instanceID":    "i-" + autoscalingSecret,
			"conditions": []interface{}{
				autoscalingRawCondition("InstanceReady", "False", "InsufficientInstanceCapacity", autoscalingTestTime),
			},
		},
	})
}

func autoscalingPodObject(name, namespace string, phase corev1.PodPhase, scheduled bool, reason string) *corev1.Pod {
	status := corev1.ConditionTrue
	if !scheduled {
		status = corev1.ConditionFalse
	}
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:        name,
			Namespace:   namespace,
			Labels:      map[string]string{"app": "autoscaling-load", "secret": autoscalingSecret},
			Annotations: map[string]string{"note": autoscalingSecret},
		},
		Status: corev1.PodStatus{
			Phase: phase,
			Conditions: []corev1.PodCondition{{
				Type:    corev1.PodScheduled,
				Status:  status,
				Reason:  reason,
				Message: autoscalingSecret,
			}},
		},
	}
}

func autoscalingEventObject(namespace, name, reason, kind, object string, observed time.Time) *corev1.Event {
	return &corev1.Event{
		ObjectMeta:     metav1.ObjectMeta{Name: name, Namespace: namespace},
		Reason:         reason,
		Type:           corev1.EventTypeWarning,
		Message:        autoscalingSecret,
		Count:          4,
		LastTimestamp:  metav1.NewTime(observed),
		InvolvedObject: corev1.ObjectReference{Kind: kind, Name: object, Namespace: namespace},
	}
}

func autoscalingClusterAutoscalerDeployment() *appsv1.Deployment {
	replicas := int32(1)
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:        "cluster-autoscaler",
			Namespace:   autoscalingTestHCP,
			Annotations: map[string]string{"note": autoscalingSecret},
		},
		Spec: appsv1.DeploymentSpec{Replicas: &replicas},
		Status: appsv1.DeploymentStatus{
			Replicas: 1, ReadyReplicas: 0, AvailableReplicas: 0, UnavailableReplicas: 1,
			Conditions: []appsv1.DeploymentCondition{{
				Type:    appsv1.DeploymentAvailable,
				Status:  corev1.ConditionFalse,
				Reason:  "MinimumReplicasUnavailable",
				Message: autoscalingSecret,
			}},
		},
	}
}

// autoscalingReadSnapshot runs a capture into a temporary ARTIFACT_DIR and returns the
// single snapshot's raw bytes together with its decoded form.
func autoscalingReadSnapshot(t *testing.T, hcClient kubernetes.Interface, mcClient kubernetes.Interface, mcDynamic dynamic.Interface, scope AutoscalingScope, pool *OCMNodePoolState) ([]byte, autoscalingSnapshot) {
	t.Helper()
	directory := t.TempDir()
	t.Setenv("ARTIFACT_DIR", directory)
	if err := WriteAutoscalingFailureDiagnostics(context.Background(), hcClient, mcClient, mcDynamic, scope, pool); err != nil {
		t.Fatalf("capture returned %v (stage %q)", err, DiagnosticsStage(err))
	}
	paths, err := filepath.Glob(filepath.Join(directory, autoscalingDirectory, "snapshot-*.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != 1 {
		t.Fatalf("expected exactly one snapshot, got %v", paths)
	}
	content, err := os.ReadFile(paths[0])
	if err != nil {
		t.Fatal(err)
	}
	var snapshot autoscalingSnapshot
	if err := json.Unmarshal(content, &snapshot); err != nil {
		t.Fatalf("snapshot is not valid JSON: %v", err)
	}
	return content, snapshot
}

var autoscalingBase = time.Date(2026, 12, 23, 6, 10, 0, 0, time.UTC)

// autoscalingFullFakes builds a management cluster that also hosts a sibling pool and
// routine control-plane churn, which the capture must not attribute to the pool.
func autoscalingFullFakes() (kubernetes.Interface, kubernetes.Interface, dynamic.Interface) {
	hcClient := fake.NewClientset(
		autoscalingPodObject("load-1", autoscalingTestWorkload, corev1.PodRunning, true, ""),
		autoscalingPodObject("load-2", autoscalingTestWorkload, corev1.PodPending, false, "Unschedulable"),
		// A reason that is free text rather than an identifier must be dropped.
		autoscalingPodObject("load-3", autoscalingTestWorkload, corev1.PodPending, false, "0/3 nodes are available: "+autoscalingSecret),
		autoscalingEventObject(autoscalingTestWorkload, "load-2.1", "FailedScheduling", "Pod", "load-2", autoscalingBase),
		autoscalingEventObject(autoscalingTestWorkload, "load-2.2", "NotTriggerScaleUp", "Pod", "load-2", autoscalingBase.Add(time.Minute)),
		// Outside the reason allowlist: dropped entirely, never bucketed with its text.
		autoscalingEventObject(autoscalingTestWorkload, "load-2.3", "Noise"+autoscalingSecret, "Pod", "load-2", autoscalingBase),
		// An allowlisted reason recorded against a Node: the reason is kept, the
		// hostname is not.
		autoscalingEventObject(autoscalingTestWorkload, "node.1", "ScaleDown", "Node", autoscalingNodeName, autoscalingBase),
	)
	mcClient := fake.NewClientset(
		autoscalingClusterAutoscalerDeployment(),
		autoscalingEventObject(autoscalingTestHCP, "md.1", "FailedCreate", "MachineSet", autoscalingTestMD+"-abc", autoscalingBase),
		// Control-plane churn in the same namespace, and a sibling pool's failure:
		// neither concerns the pool under test.
		autoscalingEventObject(autoscalingTestHCP, "kas.1", "SuccessfulCreate", "ReplicaSet", "kube-apiserver-5d9", autoscalingBase),
		autoscalingEventObject(autoscalingTestHCP, "sibling.1", "FailedCreate", "MachineSet", autoscalingTestSiblingMD+"-abc", autoscalingBase),
	)
	mcDynamic := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), autoscalingListKinds(),
		autoscalingNodePoolObject(autoscalingTestMD, 2, 4),
		// Other pools in the same namespaces must not appear in the snapshot.
		autoscalingNodePoolObject(autoscalingTestSiblingMD, 1, 9),
		autoscalingNodePoolObject("example-infra", 1, 9),
		autoscalingMachineDeploymentObject(autoscalingTestMD),
		autoscalingMachineDeploymentObject(autoscalingTestSiblingMD),
		autoscalingMachineObject(autoscalingTestMD+"-abc-1", "Provisioning"),
		// A phase outside the closed set must be dropped rather than copied.
		autoscalingMachineObject(autoscalingTestMD+"-abc-2", autoscalingSecret),
		autoscalingMachineObject(autoscalingTestSiblingMD+"-abc-1", "Running"),
		autoscalingAWSMachineObject(autoscalingTestMD+"-abc-1", "pending"),
		autoscalingAWSMachineObject(autoscalingTestMD+"-abc-2", autoscalingSecret),
	)
	return hcClient, mcClient, mcDynamic
}

// TestAutoscalingDiagnosticsCapturesScalingEvidence is the behavioral core: one capture
// must separate unschedulable workload pods, the OCM replica view and the management
// cluster's own machine-level state for the pool under test.
func TestAutoscalingDiagnosticsCapturesScalingEvidence(t *testing.T) {
	hcClient, mcClient, mcDynamic := autoscalingFullFakes()
	desired := 4
	pool := &OCMNodePoolState{ID: autoscalingTestPool, AutoscalingMin: 2, AutoscalingMax: 4, CurrentReplicas: 2, DesiredReplicas: &desired}
	_, snapshot := autoscalingReadSnapshot(t, hcClient, mcClient, mcDynamic, autoscalingTestScope, pool)

	if snapshot.NodePoolID != autoscalingTestPool {
		t.Fatalf("pool identity %q", snapshot.NodePoolID)
	}
	// (a) workload: three pods, two pending and unschedulable.
	if snapshot.Workload.Total != 3 || snapshot.Workload.Pending != 2 || snapshot.Workload.Running != 1 {
		t.Fatalf("workload counters: %+v", snapshot.Workload)
	}
	if snapshot.Workload.Unschedulable != 2 {
		t.Fatalf("expected two unschedulable pods, got %d", snapshot.Workload.Unschedulable)
	}
	var sawReason bool
	for _, pod := range snapshot.Workload.Pods {
		for _, condition := range pod.Conditions {
			if condition.Type == "PodScheduled" && condition.Reason == "Unschedulable" {
				sawReason = true
			}
			if strings.Contains(condition.Reason, " ") {
				t.Fatalf("free-text reason survived projection: %q", condition.Reason)
			}
		}
	}
	if !sawReason {
		t.Fatal("the Unschedulable reason was not captured")
	}
	// (b) OCM replica state as the assertion saw it.
	if snapshot.OCMNodePool == nil || snapshot.OCMNodePool.CurrentReplicas != 2 || snapshot.OCMNodePool.AutoscalingMax != 4 {
		t.Fatalf("OCM state: %+v", snapshot.OCMNodePool)
	}
	// (c) management cluster: this pool's objects only.
	if len(snapshot.NodePools) != 1 || snapshot.NodePools[0].Name != autoscalingTestMD {
		t.Fatalf("node pools: %+v", snapshot.NodePools)
	}
	if snapshot.NodePools[0].AutoscalingMin == nil || *snapshot.NodePools[0].AutoscalingMin != 2 ||
		snapshot.NodePools[0].AutoscalingMax == nil || *snapshot.NodePools[0].AutoscalingMax != 4 {
		t.Fatalf("node pool bounds: %+v", snapshot.NodePools[0])
	}
	if len(snapshot.NodePools[0].Conditions) != 2 {
		t.Fatalf("node pool conditions were not filtered to the allowlist: %+v", snapshot.NodePools[0].Conditions)
	}
	if len(snapshot.MachineDeployments) != 1 || snapshot.MachineDeployments[0].Name != autoscalingTestMD ||
		snapshot.MachineDeployments[0].SpecReplicas == nil || *snapshot.MachineDeployments[0].SpecReplicas != 4 {
		t.Fatalf("machine deployments: %+v", snapshot.MachineDeployments)
	}
	if len(snapshot.Machines) != 2 {
		t.Fatalf("machines: %+v", snapshot.Machines)
	}
	for _, machine := range snapshot.Machines {
		if strings.HasPrefix(machine.Name, autoscalingTestSiblingMD) {
			t.Fatalf("a sibling pool's machine was attributed to this pool: %q", machine.Name)
		}
	}
	if snapshot.Machines[0].Phase != "Provisioning" {
		t.Fatalf("machine phase: %q", snapshot.Machines[0].Phase)
	}
	if len(snapshot.AWSMachines) != 2 || snapshot.AWSMachines[0].Phase != "pending" {
		t.Fatalf("aws machines: %+v", snapshot.AWSMachines)
	}
	if snapshot.ClusterAutoscaler == nil || snapshot.ClusterAutoscaler.ReadyReplicas == nil || *snapshot.ClusterAutoscaler.ReadyReplicas != 0 {
		t.Fatalf("cluster autoscaler: %+v", snapshot.ClusterAutoscaler)
	}
	if snapshot.ClusterAutoscaler.UnavailableReplicas == nil || *snapshot.ClusterAutoscaler.UnavailableReplicas != 1 {
		t.Fatalf("cluster autoscaler availability: %+v", snapshot.ClusterAutoscaler)
	}
	for resource, status := range snapshot.ReadStatus {
		if status != "complete" {
			t.Fatalf("read %q reported %q with every fake answering", resource, status)
		}
	}
}

// TestAutoscalingDiagnosticsEventSelection covers what reaches the two event sections:
// allowlisted reasons only, newest first, the pool's own objects on the management side,
// and never a node hostname.
func TestAutoscalingDiagnosticsEventSelection(t *testing.T) {
	hcClient, mcClient, mcDynamic := autoscalingFullFakes()
	_, snapshot := autoscalingReadSnapshot(t, hcClient, mcClient, mcDynamic, autoscalingTestScope, nil)

	reasons := map[string]string{}
	for _, event := range snapshot.WorkloadEvents {
		reasons[event.Reason] = event.ObjectName
	}
	if _, ok := reasons["FailedScheduling"]; !ok {
		t.Fatalf("the scheduler verdict was dropped: %+v", snapshot.WorkloadEvents)
	}
	if _, ok := reasons["NotTriggerScaleUp"]; !ok {
		t.Fatalf("the autoscaler verdict was dropped: %+v", snapshot.WorkloadEvents)
	}
	if len(snapshot.WorkloadEvents) != 3 {
		t.Fatalf("unlisted event reasons were kept: %+v", snapshot.WorkloadEvents)
	}
	if name, ok := reasons["ScaleDown"]; !ok || name != "" {
		t.Fatalf("a Node object name reached the artifact: %q", name)
	}
	// Newest first, so a capped section keeps the latest verdicts.
	if snapshot.WorkloadEvents[0].Reason != "NotTriggerScaleUp" {
		t.Fatalf("events are not ordered newest first: %+v", snapshot.WorkloadEvents)
	}
	if len(snapshot.ManagementEvents) != 1 || snapshot.ManagementEvents[0].ObjectName != autoscalingTestMD+"-abc" {
		t.Fatalf("management events were not narrowed to the pool: %+v", snapshot.ManagementEvents)
	}
}

// TestAutoscalingDiagnosticsPrivacy pins the artifact's privacy contract: the sentinel is
// planted in every message, label, annotation, free-form spec field, AWS instance
// identity, enum and timestamp the fakes expose, and none of it may reach the file.
func TestAutoscalingDiagnosticsPrivacy(t *testing.T) {
	hcClient, mcClient, mcDynamic := autoscalingFullFakes()
	content, snapshot := autoscalingReadSnapshot(t, hcClient, mcClient, mcDynamic, autoscalingTestScope,
		&OCMNodePoolState{ID: autoscalingTestPool, AutoscalingMax: 4})
	if strings.Contains(string(content), autoscalingSecret) {
		t.Fatalf("sensitive content reached the artifact:\n%s", content)
	}
	if strings.Contains(string(content), autoscalingNodeName) {
		t.Fatalf("a node hostname reached the artifact:\n%s", content)
	}
	for _, forbidden := range []string{"message", "labels", "annotations", "instanceID", "providerID", "kubeconfig", "token"} {
		if strings.Contains(string(content), `"`+forbidden+`"`) {
			t.Fatalf("artifact contains a %q field", forbidden)
		}
	}
	// The sanitizers are load-bearing, not incidental: an out-of-set phase and an
	// unparseable transition time must be absent rather than echoed.
	var sawDroppedPhase, sawDroppedTransition bool
	for _, machine := range snapshot.Machines {
		if machine.Phase == "" {
			sawDroppedPhase = true
		}
	}
	for _, condition := range snapshot.NodePools[0].Conditions {
		if condition.Type == "AutoscalingEnabled" && condition.LastTransitionTime == "" {
			sawDroppedTransition = true
		}
		if condition.Type == "Ready" && condition.LastTransitionTime != autoscalingTestTime {
			t.Fatalf("a valid transition time was lost: %+v", condition)
		}
	}
	if !sawDroppedPhase {
		t.Fatal("an out-of-set phase was not dropped")
	}
	if !sawDroppedTransition {
		t.Fatal("an unparseable transition time was not dropped")
	}
	// The schema itself is closed: only the documented top-level keys may appear.
	var decoded map[string]interface{}
	if err := json.Unmarshal(content, &decoded); err != nil {
		t.Fatal(err)
	}
	allowed := map[string]bool{
		"capturedAt": true, "nodePoolID": true, "ocmNodePool": true, "workload": true,
		"workloadEvents": true, "nodePools": true, "machineDeployments": true, "machines": true,
		"awsMachines": true, "clusterAutoscaler": true, "managementEvents": true, "readStatus": true,
	}
	for key := range decoded {
		if !allowed[key] {
			t.Fatalf("unexpected top-level key %q", key)
		}
	}
}

// TestAutoscalingDiagnosticsWithoutManagementAccess covers the common CI shape: the spec
// runs without MC credentials, so the guest-cluster half is still captured and the
// management-cluster half is reported as unavailable rather than silently absent.
func TestAutoscalingDiagnosticsWithoutManagementAccess(t *testing.T) {
	hcClient := fake.NewClientset(autoscalingPodObject("load-1", autoscalingTestWorkload, corev1.PodPending, false, "Unschedulable"))
	scope := AutoscalingScope{WorkloadNamespace: autoscalingTestWorkload, NodePoolID: autoscalingTestPool}
	_, snapshot := autoscalingReadSnapshot(t, hcClient, nil, nil, scope, nil)

	if snapshot.Workload.Unschedulable != 1 {
		t.Fatalf("guest-cluster evidence was lost: %+v", snapshot.Workload)
	}
	if snapshot.OCMNodePool != nil {
		t.Fatalf("absent OCM state was invented: %+v", snapshot.OCMNodePool)
	}
	for _, resource := range []string{"nodePools", "machineDeployments", "machines", "awsMachines", "clusterAutoscaler", "managementEvents"} {
		if snapshot.ReadStatus[resource] != "unavailable" {
			t.Fatalf("read %q reported %q without management access", resource, snapshot.ReadStatus[resource])
		}
	}
	if snapshot.ReadStatus["workloadPods"] != "complete" {
		t.Fatalf("workload read reported %q", snapshot.ReadStatus["workloadPods"])
	}
}

// TestAutoscalingDiagnosticsScopeRejected proves the collector reads nothing when the
// spec failed before it had something to read.
func TestAutoscalingDiagnosticsScopeRejected(t *testing.T) {
	for _, test := range []struct {
		name   string
		client kubernetes.Interface
		scope  AutoscalingScope
	}{
		{name: "no client", scope: autoscalingTestScope},
		{name: "no workload namespace", client: fake.NewClientset(), scope: AutoscalingScope{NodePoolID: autoscalingTestPool}},
		{name: "no pool", client: fake.NewClientset(), scope: AutoscalingScope{WorkloadNamespace: autoscalingTestWorkload}},
	} {
		t.Run(test.name, func(t *testing.T) {
			directory := t.TempDir()
			t.Setenv("ARTIFACT_DIR", directory)
			err := WriteAutoscalingFailureDiagnostics(context.Background(), test.client, nil, nil, test.scope, nil)
			if stage := DiagnosticsStage(err); stage != "scope-unavailable" {
				t.Fatalf("stage %q for %v", stage, err)
			}
			if _, err := os.Stat(filepath.Join(directory, autoscalingDirectory)); !os.IsNotExist(err) {
				t.Fatal("a rejected scope created the artifact directory")
			}
		})
	}
}

// TestAutoscalingDiagnosticsBestEffortReads shows a denied, timing-out or missing read
// is classified in readStatus and never returned, so a partial snapshot still lands.
func TestAutoscalingDiagnosticsBestEffortReads(t *testing.T) {
	hcClient := fake.NewClientset()
	hcClient.PrependReactor("list", "pods", func(clienttesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, "", errors.New("denied"))
	})
	hcClient.PrependReactor("list", "events", func(clienttesting.Action) (bool, runtime.Object, error) {
		return true, nil, context.DeadlineExceeded
	})
	mcClient := fake.NewClientset()
	mcDynamic := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), autoscalingListKinds())

	_, snapshot := autoscalingReadSnapshot(t, hcClient, mcClient, mcDynamic, autoscalingTestScope, nil)
	expected := map[string]string{
		"workloadPods":      "access-denied",
		"workloadEvents":    "timeout",
		"clusterAutoscaler": "not-found",
		"nodePools":         "complete",
	}
	for resource, want := range expected {
		if snapshot.ReadStatus[resource] != want {
			t.Fatalf("read %q reported %q, want %q", resource, snapshot.ReadStatus[resource], want)
		}
	}
}

// autoscalingCrowdedPods exceeds the per-pod detail cap, so the summary counters and the
// captured detail have to disagree.
const autoscalingCrowdedPods = autoscalingPodLimit + 6

func autoscalingCrowdedFakes(t *testing.T) (kubernetes.Interface, dynamic.Interface) {
	t.Helper()
	var objects []runtime.Object
	for i := 0; i < autoscalingCrowdedPods; i++ {
		objects = append(objects, autoscalingPodObject(fmt.Sprintf("load-%d", i), autoscalingTestWorkload, corev1.PodPending, false, "Unschedulable"))
	}
	for i := 0; i < autoscalingEventLimit+5; i++ {
		objects = append(objects, autoscalingEventObject(autoscalingTestWorkload, fmt.Sprintf("load-%d.evt", i),
			"FailedScheduling", "Pod", fmt.Sprintf("load-%d", i), autoscalingBase.Add(time.Duration(i)*time.Minute)))
	}
	machines := []runtime.Object{}
	for i := 0; i < autoscalingMachineLimit+4; i++ {
		machines = append(machines, autoscalingMachineObject(fmt.Sprintf("%s-abc-%d", autoscalingTestMD, i), "Provisioning"))
	}
	return fake.NewClientset(objects...), dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), autoscalingListKinds(), machines...)
}

// TestAutoscalingDiagnosticsBounded covers the collection bounds: over-long lists are
// capped and marked truncated, the newest events survive the cap, and the artifact stays
// inside its byte budget.
func TestAutoscalingDiagnosticsBounded(t *testing.T) {
	hcClient, mcDynamic := autoscalingCrowdedFakes(t)
	content, snapshot := autoscalingReadSnapshot(t, hcClient, fake.NewClientset(), mcDynamic, autoscalingTestScope, nil)

	if len(snapshot.Workload.Pods) != autoscalingPodLimit {
		t.Fatalf("pods were not capped: %d", len(snapshot.Workload.Pods))
	}
	// The counters describe the workload, not just the pods whose detail was kept, or a
	// pool with more than 24 pending pods would report exactly 24 of them.
	if snapshot.Workload.Total != autoscalingCrowdedPods || snapshot.Workload.Unschedulable != autoscalingCrowdedPods {
		t.Fatalf("counters were capped with the detail: %+v", snapshot.Workload)
	}
	if len(snapshot.WorkloadEvents) != autoscalingEventLimit {
		t.Fatalf("events were not capped: %d", len(snapshot.WorkloadEvents))
	}
	if len(snapshot.Machines) != autoscalingMachineLimit {
		t.Fatalf("machines were not capped: %d", len(snapshot.Machines))
	}
	// The cap keeps the newest events, not an arbitrary page of them.
	newest := autoscalingBase.Add(time.Duration(autoscalingEventLimit+4) * time.Minute)
	if !snapshot.WorkloadEvents[0].LastObserved.Time.Equal(newest) {
		t.Fatalf("the capped section dropped the newest event: %v", snapshot.WorkloadEvents[0].LastObserved)
	}
	for _, resource := range []string{"workloadPods", "workloadEvents", "machines"} {
		if snapshot.ReadStatus[resource] != "truncated" {
			t.Fatalf("capped read %q reported %q", resource, snapshot.ReadStatus[resource])
		}
	}
	if len(content) > diagnosticMaxBytes {
		t.Fatalf("artifact exceeded its byte budget: %d", len(content))
	}
}

// TestAutoscalingDiagnosticsByteBudget covers the shrink loop itself: a budget the full
// snapshot does not fit in still produces a file, the dropped sections are marked
// truncated, and a budget nothing fits in reports a stage and writes nothing.
func TestAutoscalingDiagnosticsByteBudget(t *testing.T) {
	hcClient, mcDynamic := autoscalingCrowdedFakes(t)

	t.Run("shrunk to fit", func(t *testing.T) {
		directory := t.TempDir()
		t.Setenv("ARTIFACT_DIR", directory)
		const budget = 6 * 1024
		if err := writeAutoscalingFailureDiagnostics(context.Background(), hcClient, fake.NewClientset(), mcDynamic,
			autoscalingTestScope, nil, autoscalingTotalTimeout, autoscalingRequestTimeout, budget); err != nil {
			t.Fatalf("a shrinkable snapshot was abandoned: %v (stage %q)", err, DiagnosticsStage(err))
		}
		paths, err := filepath.Glob(filepath.Join(directory, autoscalingDirectory, "*.json"))
		if err != nil {
			t.Fatal(err)
		}
		if len(paths) != 1 {
			t.Fatalf("expected one snapshot, got %v", paths)
		}
		content, err := os.ReadFile(paths[0])
		if err != nil {
			t.Fatal(err)
		}
		if len(content) > budget {
			t.Fatalf("the shrunk artifact is %d bytes, over its %d budget", len(content), budget)
		}
		var snapshot autoscalingSnapshot
		if err := json.Unmarshal(content, &snapshot); err != nil {
			t.Fatalf("the shrunk artifact is not valid JSON: %v", err)
		}
		// Shrinking drops the least valuable sections first and must say so, or a
		// partial artifact reads as a whole one.
		if len(snapshot.Machines) >= autoscalingMachineLimit {
			t.Fatalf("nothing was shrunk: %d machines", len(snapshot.Machines))
		}
		if snapshot.ReadStatus["machines"] != "truncated" {
			t.Fatalf("a shrunk section reported %q", snapshot.ReadStatus["machines"])
		}
		// The summary counters survive the shrink, so the pod count remains readable
		// even when the per-pod detail does not.
		if snapshot.Workload.Total != autoscalingCrowdedPods {
			t.Fatalf("the workload summary was lost: %+v", snapshot.Workload)
		}
	})

	t.Run("marks a section collection reported complete", func(t *testing.T) {
		// The crowded fakes already report workloadPods/machines as truncated, so a
		// missing marker there is invisible. Node pools are read complete, and the
		// shrink loop reaches them only after the sections below them are exhausted.
		var pools []runtime.Object
		for i := 0; i < autoscalingResourceLimit; i++ {
			pools = append(pools, autoscalingNodePoolObject(fmt.Sprintf("%s-%d", autoscalingTestMD, i), 2, 4))
		}
		pools = append(pools, autoscalingNodePoolObject(autoscalingTestMD, 2, 4))
		dynamicClient := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), autoscalingListKinds(), pools...)
		directory := t.TempDir()
		t.Setenv("ARTIFACT_DIR", directory)

		// Sized so the node pool section itself has to give ground.
		const budget = 900
		if err := writeAutoscalingFailureDiagnostics(context.Background(), fake.NewClientset(), nil, dynamicClient,
			autoscalingTestScope, nil, autoscalingTotalTimeout, autoscalingRequestTimeout, budget); err != nil {
			t.Fatalf("a shrinkable snapshot was abandoned: %v (stage %q)", err, DiagnosticsStage(err))
		}
		paths, err := filepath.Glob(filepath.Join(directory, autoscalingDirectory, "*.json"))
		if err != nil {
			t.Fatal(err)
		}
		if len(paths) != 1 {
			t.Fatalf("expected one snapshot, got %v", paths)
		}
		content, err := os.ReadFile(paths[0])
		if err != nil {
			t.Fatal(err)
		}
		var snapshot autoscalingSnapshot
		if err := json.Unmarshal(content, &snapshot); err != nil {
			t.Fatal(err)
		}
		if snapshot.ReadStatus["nodePools"] != "truncated" {
			t.Fatalf("a shrunk section still reports %q, so a partial capture reads as a whole one",
				snapshot.ReadStatus["nodePools"])
		}
	})

	t.Run("impossible budget", func(t *testing.T) {
		directory := t.TempDir()
		t.Setenv("ARTIFACT_DIR", directory)
		err := writeAutoscalingFailureDiagnostics(context.Background(), hcClient, fake.NewClientset(), mcDynamic,
			autoscalingTestScope, nil, autoscalingTotalTimeout, autoscalingRequestTimeout, 16)
		if stage := DiagnosticsStage(err); stage != "size-limit-exceeded" {
			t.Fatalf("stage %q for an impossible byte budget", stage)
		}
		paths, globErr := filepath.Glob(filepath.Join(directory, autoscalingDirectory, "*.json"))
		if globErr != nil {
			t.Fatal(globErr)
		}
		if len(paths) != 0 {
			t.Fatalf("an oversized snapshot was written: %v", paths)
		}
	})
}

// TestAutoscalingDiagnosticsArtifactStages maps the two filesystem failures onto their
// stages without exposing the path that failed.
func TestAutoscalingDiagnosticsArtifactStages(t *testing.T) {
	blocked := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocked, nil, 0644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ARTIFACT_DIR", blocked)
	err := WriteAutoscalingFailureDiagnostics(context.Background(), fake.NewClientset(), nil, nil,
		AutoscalingScope{WorkloadNamespace: autoscalingTestWorkload, NodePoolID: autoscalingTestPool}, nil)
	if stage := DiagnosticsStage(err); stage != "artifact-directory-unavailable" {
		t.Fatalf("stage %q for an unusable ARTIFACT_DIR", stage)
	}
	if err != nil && strings.Contains(err.Error(), blocked) {
		t.Fatal("the sentinel error carries the artifact path")
	}
}

// TestAutoscalingDiagnosticsTotalDeadline pins the aggregate budget: once it is spent,
// the collector stops issuing requests instead of paying the per-request timeout again
// for every remaining section.
//
// Scope and method: the client-go fake dispatches reactors in-process and never consults
// the request context, so a reactor cannot demonstrate cancellation. This test therefore
// drives real typed clients against an httptest server whose handler blocks until the
// request context is cancelled, which is the same transport path a live cluster uses.
// The assertion is on how many requests reach the server, not on wall-clock precision:
// four sections are reachable, each per-request budget is a third of the total, so an
// honoured aggregate deadline must leave at least one section without a request. It does
// not measure the deadline's accuracy, only that it bounds request issuance.
func TestAutoscalingDiagnosticsTotalDeadline(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		// Answer nothing: the client's own per-request deadline ends this.
		<-r.Context().Done()
	}))
	defer server.Close()

	client, err := kubernetes.NewForConfig(&rest.Config{Host: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	t.Setenv("ARTIFACT_DIR", directory)

	// Four sections are reachable with both clients set: workloadPods, workloadEvents,
	// clusterAutoscaler and managementEvents.
	const (
		reachableReads = 4
		requestTimeout = 200 * time.Millisecond
		totalTimeout   = 500 * time.Millisecond
	)
	started := time.Now()
	err = writeAutoscalingFailureDiagnostics(context.Background(), client, client, nil, autoscalingTestScope, nil,
		totalTimeout, requestTimeout, diagnosticMaxBytes)
	elapsed := time.Since(started)
	if err != nil {
		t.Fatalf("an unresponsive cluster failed the capture: %v (stage %q)", err, DiagnosticsStage(err))
	}

	issued := requests.Load()
	if issued == 0 {
		t.Fatal("no request was issued, so the budget was not exercised")
	}
	if issued >= reachableReads {
		t.Fatalf("%d of %d sections issued a request, so the total budget did not stop the later ones", issued, reachableReads)
	}
	// Generous, because this bound is about the collector returning rather than the
	// deadline's precision: without an aggregate deadline the four per-request budgets
	// alone would exceed it.
	if elapsed > 2*time.Second {
		t.Fatalf("capture ran for %s against a %s budget", elapsed, totalTimeout)
	}

	// The sections that were cut off are reported, not silently absent.
	paths, globErr := filepath.Glob(filepath.Join(directory, autoscalingDirectory, "*.json"))
	if globErr != nil {
		t.Fatal(globErr)
	}
	if len(paths) != 1 {
		t.Fatalf("expected one snapshot, got %v", paths)
	}
	content, readErr := os.ReadFile(paths[0])
	if readErr != nil {
		t.Fatal(readErr)
	}
	var snapshot autoscalingSnapshot
	if err := json.Unmarshal(content, &snapshot); err != nil {
		t.Fatal(err)
	}
	for _, resource := range []string{"workloadPods", "workloadEvents", "clusterAutoscaler", "managementEvents"} {
		if status := snapshot.ReadStatus[resource]; status != "timeout" {
			t.Fatalf("read %q reported %q against an unresponsive cluster", resource, status)
		}
	}
}

// TestAutoscalingListFirstFallsBack covers the version probe: a GroupVersion the cluster
// does not serve is skipped rather than reported as a read failure.
func TestAutoscalingListFirstFallsBack(t *testing.T) {
	listKinds := map[schema.GroupVersionResource]string{
		autoscalingMachineDeploymentGVRs[0]: "MachineDeploymentList",
		autoscalingMachineDeploymentGVRs[1]: "MachineDeploymentList",
	}
	client := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), listKinds)
	client.PrependReactor("list", "machinedeployments", func(action clienttesting.Action) (bool, runtime.Object, error) {
		if action.GetResource().Version == autoscalingMachineDeploymentGVRs[0].Version {
			return true, nil, apierrors.NewNotFound(schema.GroupResource{Group: action.GetResource().Group, Resource: "machinedeployments"}, "")
		}
		return false, nil, nil
	})
	list, err := autoscalingListFirst(context.Background(), client, autoscalingTestHCP, diagnosticLimit, autoscalingMachineDeploymentGVRs)
	if err != nil {
		t.Fatalf("the probe gave up instead of trying the next version: %v", err)
	}
	if list == nil {
		t.Fatal("the probe returned no list")
	}

	t.Run("other errors are not retried", func(t *testing.T) {
		denied := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), listKinds)
		attempts := 0
		denied.PrependReactor("list", "machinedeployments", func(clienttesting.Action) (bool, runtime.Object, error) {
			attempts++
			return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "machinedeployments"}, "", errors.New("denied"))
		})
		if _, err := autoscalingListFirst(context.Background(), denied, autoscalingTestHCP, diagnosticLimit, autoscalingMachineDeploymentGVRs); !apierrors.IsForbidden(err) {
			t.Fatalf("a denial was reclassified: %v", err)
		}
		if attempts != 1 {
			t.Fatalf("a denial was retried across versions: %d attempts", attempts)
		}
	})

	t.Run("no candidates", func(t *testing.T) {
		if _, err := autoscalingListFirst(context.Background(), client, autoscalingTestHCP, diagnosticLimit, nil); err == nil {
			t.Fatal("an empty candidate list returned no error")
		}
	})
}

// TestAutoscalingPoolAssociation pins the name-based association, in particular that
// neither a sibling pool whose ID extends this one nor an unrelated pool whose ID ends
// with it is ever absorbed. The spec picks its pool by "workers" prefix, so "workers"
// beside "workers-2" and "extra-workers" are realistic cluster shapes.
func TestAutoscalingPoolAssociation(t *testing.T) {
	const cluster = autoscalingTestCluster
	for _, test := range []struct {
		name, object, pool, cluster string
		want                        bool
	}{
		{name: "pool id itself", object: "workers", pool: "workers", cluster: cluster, want: true},
		{name: "cluster-prefixed", object: "example-workers", pool: "workers", cluster: cluster, want: true},
		{name: "sibling pool", object: "example-workers-2", pool: "workers", cluster: cluster},
		// Anchoring on the cluster name is what rejects this one; a suffix test alone
		// would read it as this pool's object.
		{name: "pool whose id ends with this one", object: "example-extra-workers", pool: "workers", cluster: cluster},
		{name: "unrelated pool", object: "example-infra", pool: "workers", cluster: cluster},
		{name: "prefix without separator", object: "example-workersextra", pool: "workers", cluster: cluster},
		{name: "another cluster's object", object: "other-workers", pool: "workers", cluster: cluster},
		{name: "empty object", object: "", pool: "workers", cluster: cluster},
		{name: "empty pool", object: "example-workers", pool: "", cluster: cluster},
		// Without a cluster name the match falls back to a hyphen-anchored suffix.
		{name: "no cluster name, cluster-prefixed", object: "example-workers", pool: "workers", want: true},
		{name: "no cluster name, sibling pool", object: "example-workers-2", pool: "workers"},
	} {
		t.Run("object/"+test.name, func(t *testing.T) {
			if got := autoscalingPoolObject(test.object, test.pool, test.cluster); got != test.want {
				t.Fatalf("autoscalingPoolObject(%q, %q, %q) = %v, want %v", test.object, test.pool, test.cluster, got, test.want)
			}
		})
	}

	// both is the realistic namespace: the pool under test and a sibling whose ID
	// extends it, which is the case a prefix test alone gets wrong.
	both := []string{autoscalingTestMD, autoscalingTestSiblingMD}
	mine := []string{autoscalingTestMD}
	for _, test := range []struct {
		name, machine, pool string
		tail                int
		matched, listed     []string
		want                bool
	}{
		{name: "machine of the matched deployment", machine: "example-workers-abc-1", pool: "workers", tail: autoscalingMachineTail, matched: mine, listed: both, want: true},
		{name: "machine set of the matched deployment", machine: "example-workers-abc", pool: "workers", tail: autoscalingMachineSetTail, matched: mine, listed: both, want: true},
		// The regressions this predicate exists for: a sibling pool's MachineSet reads
		// exactly like a one-segment-suffix machine of the shorter deployment.
		{name: "sibling machine set", machine: "example-workers-2-abc", pool: "workers", tail: autoscalingMachineSetTail, matched: mine, listed: both},
		{name: "sibling machine", machine: "example-workers-2-abc-1", pool: "workers", tail: autoscalingMachineTail, matched: mine, listed: both},
		{name: "sibling machine set absent from the listing", machine: "example-workers-2-abc", pool: "workers", tail: autoscalingMachineSetTail, matched: mine, listed: mine},
		{name: "sibling machine absent from the listing", machine: "example-workers-2-abc-1", pool: "workers", tail: autoscalingMachineTail, matched: mine, listed: mine},
		{name: "machine of an unlisted deployment", machine: "example-infra-abc-1", pool: "workers", tail: autoscalingMachineTail, matched: mine, listed: both},
		// A deployment name is not a machine below a shorter deployment.
		{name: "the sibling deployment itself", machine: "example-workers-2", pool: "workers", tail: autoscalingMachineSetTail, matched: mine, listed: both},
		{name: "wrong tail length for the kind", machine: "example-workers-abc-1", pool: "workers", tail: autoscalingMachineSetTail, matched: mine, listed: both},
		{name: "fallback to the machine shape", machine: "example-workers-abc-1", pool: "workers", tail: autoscalingMachineTail, want: true},
		{name: "fallback to the machine set shape", machine: "example-workers-abc", pool: "workers", tail: autoscalingMachineSetTail, want: true},
		{name: "fallback rejects the sibling machine", machine: "example-workers-2-abc-1", pool: "workers", tail: autoscalingMachineTail},
		{name: "fallback rejects the sibling machine set", machine: "example-workers-2-abc", pool: "workers", tail: autoscalingMachineSetTail},
		{name: "fallback on a bare pool name", machine: "workers-abc-1", pool: "workers", tail: autoscalingMachineTail, want: true},
		{name: "empty machine", machine: "", pool: "workers", tail: autoscalingMachineTail, matched: mine, listed: both},
		{name: "empty pool", machine: "example-workers-abc-1", pool: "", tail: autoscalingMachineTail, matched: mine, listed: both},
	} {
		t.Run("machine/"+test.name, func(t *testing.T) {
			// The fallback cases pass no cluster name, matching the degraded shape in
			// which the deployment listing itself was unavailable.
			cluster := ""
			if len(test.listed) > 0 {
				cluster = autoscalingTestCluster
			}
			if got := autoscalingPoolMachine(test.machine, test.pool, cluster, test.tail, test.matched, test.listed); got != test.want {
				t.Fatalf("autoscalingPoolMachine(%q, %q, %q, %d, %v, %v) = %v, want %v",
					test.machine, test.pool, cluster, test.tail, test.matched, test.listed, got, test.want)
			}
		})
	}

	for _, test := range []struct {
		name, kind, object string
		want               bool
	}{
		{name: "this pool's machine deployment", kind: "MachineDeployment", object: autoscalingTestMD, want: true},
		{name: "the sibling's machine deployment", kind: "MachineDeployment", object: autoscalingTestSiblingMD},
		{name: "this pool's machine set", kind: "MachineSet", object: autoscalingTestMD + "-abc", want: true},
		{name: "the sibling's machine set", kind: "MachineSet", object: autoscalingTestSiblingMD + "-abc"},
		{name: "this pool's machine", kind: "Machine", object: autoscalingTestMD + "-abc-1", want: true},
		{name: "the sibling's machine", kind: "Machine", object: autoscalingTestSiblingMD + "-abc-1"},
		{name: "this pool's aws machine", kind: "AWSMachine", object: autoscalingTestMD + "-abc-1", want: true},
		// Control-plane churn shares the reasons but concerns no pool.
		{name: "a control-plane replica set", kind: "ReplicaSet", object: "kube-apiserver-5d9"},
		{name: "a pod named like a machine", kind: "Pod", object: autoscalingTestMD + "-abc-1"},
	} {
		t.Run("event/"+test.name, func(t *testing.T) {
			event := corev1.Event{InvolvedObject: corev1.ObjectReference{Kind: test.kind, Name: test.object}}
			if got := autoscalingPoolEvent(event, autoscalingTestPool, autoscalingTestCluster, mine, both); got != test.want {
				t.Fatalf("autoscalingPoolEvent(%s/%s) = %v, want %v", test.kind, test.object, got, test.want)
			}
		})
	}

	t.Run("owner resolution prefers the longest deployment", func(t *testing.T) {
		if owner := autoscalingOwningDeployment("example-workers-2-abc", autoscalingMachineSetTail, both); owner != autoscalingTestSiblingMD {
			t.Fatalf("owning deployment %q, want %q", owner, autoscalingTestSiblingMD)
		}
		if owner := autoscalingOwningDeployment("example-workers-abc", autoscalingMachineSetTail, both); owner != autoscalingTestMD {
			t.Fatalf("owning deployment %q, want %q", owner, autoscalingTestMD)
		}
		if owner := autoscalingOwningDeployment("example-infra-abc", autoscalingMachineSetTail, both); owner != "" {
			t.Fatalf("an unowned object resolved to %q", owner)
		}
		if owner := autoscalingOwningDeployment(autoscalingTestSiblingMD, autoscalingMachineSetTail, both); owner != "" {
			t.Fatalf("a listed deployment was treated as a machine of %q", owner)
		}
	})
}

// TestAutoscalingProjectionEdges covers the projections' defensive paths over data a
// real API server should never return.
func TestAutoscalingProjectionEdges(t *testing.T) {
	t.Run("conditions that are not a list", func(t *testing.T) {
		object := &unstructured.Unstructured{Object: map[string]interface{}{
			"metadata": map[string]interface{}{"name": "example-workers"},
			"status":   map[string]interface{}{"conditions": "not-a-list"},
		}}
		conditions, truncated := autoscalingUnstructuredConditions(object, autoscalingMachineConditions)
		if conditions != nil || truncated {
			t.Fatalf("malformed conditions were projected: %+v", conditions)
		}
	})

	t.Run("condition entries that are not maps", func(t *testing.T) {
		object := &unstructured.Unstructured{Object: map[string]interface{}{
			"metadata": map[string]interface{}{"name": "example-workers"},
			"status":   map[string]interface{}{"conditions": []interface{}{"nonsense", autoscalingRawCondition("Ready", "True", "AsExpected", autoscalingTestTime)}},
		}}
		conditions, _ := autoscalingUnstructuredConditions(object, autoscalingMachineConditions)
		if len(conditions) != 1 || conditions[0].Type != "Ready" {
			t.Fatalf("a malformed entry disturbed the projection: %+v", conditions)
		}
	})

	t.Run("unknown pod phase", func(t *testing.T) {
		if phase := autoscalingPodPhase(corev1.PodPhase(autoscalingSecret)); phase != "Unknown" {
			t.Fatalf("pod phase %q", phase)
		}
	})

	t.Run("absent replica pointer", func(t *testing.T) {
		if autoscalingWidenPointer(nil) != nil {
			t.Fatal("an absent replica count was invented")
		}
	})
}

// TestAutoscalingDiagnosticsSanitizerEdges covers sanitizers whose absence the main
// fixtures cannot detect, each pinned by the shape that would otherwise be published.
func TestAutoscalingDiagnosticsSanitizerEdges(t *testing.T) {
	t.Run("unset transition time", func(t *testing.T) {
		// A pod condition always formats its timestamp, so an unset one arrives as the
		// zero instant and must not be published as a transition in year 1.
		pod := autoscalingPodObject("load-1", autoscalingTestWorkload, corev1.PodPending, false, "Unschedulable")
		pod.Status.Conditions[0].LastTransitionTime = metav1.Time{}
		scope := AutoscalingScope{WorkloadNamespace: autoscalingTestWorkload, NodePoolID: autoscalingTestPool}
		content, snapshot := autoscalingReadSnapshot(t, fake.NewClientset(pod), nil, nil, scope, nil)
		if strings.Contains(string(content), "0001-01-01") {
			t.Fatalf("the zero instant was published:\n%s", content)
		}
		if got := snapshot.Workload.Pods[0].Conditions[0].LastTransitionTime; got != "" {
			t.Fatalf("transition time %q", got)
		}
	})

	t.Run("overlong fractional seconds", func(t *testing.T) {
		// RFC3339 accepts unbounded fractional digits; republishing from the parsed
		// value keeps the one free-form timestamp field bounded.
		long := "2026-12-23T06:05:00." + strings.Repeat("1", 200) + "Z"
		condition, ok := autoscalingProjectCondition(autoscalingPodConditions, "PodScheduled", "False", "Unschedulable", 0, long)
		if !ok {
			t.Fatal("a valid RFC3339 timestamp was rejected")
		}
		if len(condition.LastTransitionTime) > len(time.RFC3339)+8 {
			t.Fatalf("timestamp was published unbounded: %q", condition.LastTransitionTime)
		}
	})

	t.Run("free-text involved object kind", func(t *testing.T) {
		event := autoscalingEventObject(autoscalingTestWorkload, "evt.1", "FailedScheduling",
			"Pod "+autoscalingSecret, "load-1", autoscalingBase)
		events, _ := autoscalingProjectEvents([]corev1.Event{*event}, nil)
		if len(events) != 1 {
			t.Fatalf("event was dropped: %+v", events)
		}
		if events[0].ObjectKind != "" {
			t.Fatalf("free-text kind survived: %q", events[0].ObjectKind)
		}
	})

	t.Run("more conditions than the cap", func(t *testing.T) {
		var conditions []interface{}
		for i := 0; i < autoscalingConditionLimit+4; i++ {
			conditions = append(conditions, autoscalingRawCondition("Ready", "False", "ScalingUp", autoscalingTestTime))
		}
		object := &unstructured.Unstructured{Object: map[string]interface{}{
			"metadata": map[string]interface{}{"name": autoscalingTestMD},
			"status":   map[string]interface{}{"conditions": conditions},
		}}
		projected, truncated := autoscalingUnstructuredConditions(object, autoscalingMachineConditions)
		if len(projected) != autoscalingConditionLimit {
			t.Fatalf("conditions were not capped: %d", len(projected))
		}
		if !truncated {
			t.Fatal("a capped condition list was not reported as truncated")
		}
	})

	t.Run("overlong OCM pool identity", func(t *testing.T) {
		scope := AutoscalingScope{WorkloadNamespace: autoscalingTestWorkload, NodePoolID: autoscalingTestPool}
		pool := &OCMNodePoolState{ID: strings.Repeat("p", 300)}
		_, snapshot := autoscalingReadSnapshot(t, fake.NewClientset(), nil, nil, scope, pool)
		if length := len(snapshot.OCMNodePool.ID); length != 253 {
			t.Fatalf("OCM pool identity was published at %d characters", length)
		}
		if len(pool.ID) != 300 {
			t.Fatal("the caller's own value was modified")
		}
	})
}

// TestAutoscalingDiagnosticsPerRequestDeadline is the companion to the total-deadline
// test: one unresponsive section must not consume the whole budget and strand the rest.
// It pins the per-request timeout, which the aggregate deadline alone does not.
func TestAutoscalingDiagnosticsPerRequestDeadline(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Only the pod listing hangs; everything else answers immediately.
		if strings.Contains(r.URL.Path, "/pods") {
			<-r.Context().Done()
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "/events") {
			_, _ = w.Write([]byte(`{"apiVersion":"v1","kind":"EventList","metadata":{},"items":[]}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"apiVersion":"v1","kind":"Status","status":"Failure","reason":"NotFound","code":404}`))
	}))
	defer server.Close()

	client, err := kubernetes.NewForConfig(&rest.Config{Host: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	t.Setenv("ARTIFACT_DIR", directory)

	if err := writeAutoscalingFailureDiagnostics(context.Background(), client, client, nil, autoscalingTestScope, nil,
		autoscalingTotalTimeout, 200*time.Millisecond, diagnosticMaxBytes); err != nil {
		t.Fatalf("capture failed: %v (stage %q)", err, DiagnosticsStage(err))
	}
	paths, globErr := filepath.Glob(filepath.Join(directory, autoscalingDirectory, "*.json"))
	if globErr != nil {
		t.Fatal(globErr)
	}
	if len(paths) != 1 {
		t.Fatalf("expected one snapshot, got %v", paths)
	}
	content, readErr := os.ReadFile(paths[0])
	if readErr != nil {
		t.Fatal(readErr)
	}
	var snapshot autoscalingSnapshot
	if err := json.Unmarshal(content, &snapshot); err != nil {
		t.Fatal(err)
	}
	if snapshot.ReadStatus["workloadPods"] != "timeout" {
		t.Fatalf("the hanging read reported %q", snapshot.ReadStatus["workloadPods"])
	}
	// Without a per-request bound the hanging pod read would spend the whole aggregate
	// budget and leave these reporting timeout as well.
	for _, resource := range []string{"workloadEvents", "managementEvents"} {
		if snapshot.ReadStatus[resource] != "complete" {
			t.Fatalf("read %q reported %q, so one hanging section stranded the others", resource, snapshot.ReadStatus[resource])
		}
	}
	if snapshot.ReadStatus["clusterAutoscaler"] != "not-found" {
		t.Fatalf("cluster autoscaler read reported %q", snapshot.ReadStatus["clusterAutoscaler"])
	}
}
