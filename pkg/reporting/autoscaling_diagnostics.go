package reporting

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
)

// Bounds for the autoscaling snapshot. Every read shares the total deadline, so a
// management cluster that stops answering costs the failed spec at most this much
// teardown time; reads the deadline overtakes report "timeout" instead of data. The
// total is kept well inside Ginkgo's interrupt grace period, which this capture shares
// with the workload namespace deletion that follows it.
const (
	autoscalingTotalTimeout   = 15 * time.Second
	autoscalingRequestTimeout = 2 * time.Second
	autoscalingPodLimit       = 24
	autoscalingMachineLimit   = 24
	autoscalingResourceLimit  = 8
	autoscalingEventListLimit = 200
	autoscalingEventLimit     = 25
	autoscalingConditionLimit = 24
	autoscalingDirectory      = "autoscaling-failure-diagnostics"
)

// Condition allowlists per resource family. A type outside its list is dropped rather
// than described, so an unexpected condition cannot carry free text into the artifact.
var (
	autoscalingPodConditions = map[string]bool{
		"PodScheduled": true, "Ready": true, "ContainersReady": true, "Initialized": true,
	}
	autoscalingNodePoolConditions = map[string]bool{
		"Ready": true, "AutoscalingEnabled": true, "AutorepairEnabled": true,
		"UpdatingVersion": true, "UpdatingConfig": true, "ReachedIgnitionEndpoint": true,
		"ValidPlatformImage": true, "ValidMachineConfig": true, "ValidTuningConfig": true,
		"ValidReleaseImage": true, "AllMachinesReady": true, "AllNodesHealthy": true,
	}
	// One list covers MachineDeployment, Machine and AWSMachine: the three share most
	// condition types and the collector reports them with the same projection.
	autoscalingMachineConditions = map[string]bool{
		"Ready": true, "Available": true, "Paused": true, "Resized": true,
		"BootstrapReady": true, "InfrastructureReady": true, "NodeHealthy": true,
		"InstanceReady": true, "ScalingUp": true, "ScalingDown": true, "Remediated": true,
		"MachineDeploymentAvailable": true, "MachineSetReady": true,
	}
	autoscalingDeploymentConditions = map[string]bool{
		"Available": true, "Progressing": true, "ReplicaFailure": true,
	}
)

// Event reasons worth keeping. These are the scheduler and autoscaler verdicts that
// separate "the autoscaler never tried" from "it tried and no machine arrived". An
// event whose reason is not listed is dropped entirely, never bucketed with its text.
var autoscalingEventReasons = map[string]bool{
	"FailedScheduling": true, "Scheduled": true, "TriggeredScaleUp": true,
	"NotTriggerScaleUp": true, "ScaleUpTimedOut": true, "FailedScaleUp": true,
	"MaxNodesTotalReached": true, "NoScaleUp": true, "ScaleDown": true,
	"SuccessfulCreate": true, "FailedCreate": true, "SuccessfulDelete": true,
	"FailedDelete": true, "InsufficientInstanceCapacity": true, "FailedQuota": true,
}

// Kinds whose object name may be published. A name is only as safe as the kind that
// owns it: Node names embed the private address of the host, which is why nodes are
// outside this collector entirely, and an allowlisted reason recorded against a Node
// must not smuggle one in. An event about any other kind keeps its reason and loses
// its object name.
var autoscalingEventObjectKinds = map[string]bool{
	"Pod": true, "Deployment": true, "ReplicaSet": true, "StatefulSet": true,
	"Machine": true, "MachineSet": true, "MachineDeployment": true,
	"AWSMachine": true, "NodePool": true,
}

// Phases and instance states accepted verbatim. AWS instance states contain a hyphen,
// which safeIdentifier rejects, so the enum is matched against this closed set instead.
var autoscalingPhases = map[string]bool{
	"Pending": true, "Provisioning": true, "Provisioned": true, "Running": true,
	"Deleting": true, "Deleted": true, "Failed": true, "Unknown": true,
	"pending": true, "running": true, "shutting-down": true, "terminated": true,
	"stopping": true, "stopped": true,
}

// Candidate GroupVersions, tried in order. CAPI and CAPA serve the same resources under
// different versions across HyperShift releases, so the collector probes rather than
// pinning one version and reporting a healthy cluster as unreadable.
var (
	autoscalingNodePoolGVRs = []schema.GroupVersionResource{
		{Group: "hypershift.openshift.io", Version: "v1beta1", Resource: "nodepools"},
	}
	autoscalingMachineDeploymentGVRs = []schema.GroupVersionResource{
		{Group: "cluster.x-k8s.io", Version: "v1beta1", Resource: "machinedeployments"},
		{Group: "cluster.x-k8s.io", Version: "v1beta2", Resource: "machinedeployments"},
	}
	autoscalingMachineGVRs = []schema.GroupVersionResource{
		{Group: "cluster.x-k8s.io", Version: "v1beta1", Resource: "machines"},
		{Group: "cluster.x-k8s.io", Version: "v1beta2", Resource: "machines"},
	}
	autoscalingAWSMachineGVRs = []schema.GroupVersionResource{
		{Group: "infrastructure.cluster.x-k8s.io", Version: "v1beta2", Resource: "awsmachines"},
		{Group: "infrastructure.cluster.x-k8s.io", Version: "v1beta1", Resource: "awsmachines"},
	}
)

// errAutoscalingNoCandidates guards a programming error: a resource probed with no
// candidate GroupVersion. It is never produced by a cluster.
var errAutoscalingNoCandidates = errors.New("no candidate group versions")

// AutoscalingScope is the resolved target of one snapshot. The workload namespace
// addresses the guest cluster; the namespace fields address the management cluster and
// are empty when the spec ran without management-cluster access.
type AutoscalingScope struct {
	WorkloadNamespace string
	NodePoolID        string
	// ClusterName anchors pool-object names exactly; when it is empty the association
	// falls back to a hyphen-anchored suffix match.
	ClusterName  string
	HCNamespace  string
	HCPNamespace string
}

// OCMNodePoolState is the OCM-side replica view the assertion itself polled. The caller
// supplies it; the collector performs no OCM request of its own, so a snapshot can never
// extend the spec's API usage or depend on OCM still answering at teardown.
type OCMNodePoolState struct {
	ID              string `json:"id"`
	AutoscalingMin  int    `json:"autoscalingMin"`
	AutoscalingMax  int    `json:"autoscalingMax"`
	CurrentReplicas int    `json:"currentReplicas"`
	DesiredReplicas *int   `json:"desiredReplicas,omitempty"`
}

// autoscalingCondition is healthCondition plus an allowlisted reason. The reason is the
// field that separates "pending because unschedulable" from "pending while an image
// pulls", and it is admitted only when it is a bare identifier.
type autoscalingCondition struct {
	Type               string `json:"type"`
	Status             string `json:"status"`
	Reason             string `json:"reason,omitempty"`
	ObservedGeneration int64  `json:"observedGeneration,omitempty"`
	LastTransitionTime string `json:"lastTransitionTime,omitempty"`
}

type autoscalingPod struct {
	Name          string                 `json:"name"`
	Phase         string                 `json:"phase"`
	Unschedulable bool                   `json:"unschedulable"`
	Conditions    []autoscalingCondition `json:"conditions,omitempty"`
}

type autoscalingWorkload struct {
	Namespace     string           `json:"namespace"`
	Total         int              `json:"total"`
	Pending       int              `json:"pending"`
	Running       int              `json:"running"`
	Unschedulable int              `json:"unschedulable"`
	Pods          []autoscalingPod `json:"pods,omitempty"`
}

// autoscalingResource is the shared projection of a NodePool, MachineDeployment, Machine,
// AWSMachine or the cluster-autoscaler Deployment: identity, replica arithmetic and
// allowlisted conditions. Absent numbers stay absent rather than defaulting to zero, so a
// field the API never set is not read as "zero replicas".
type autoscalingResource struct {
	Kind                string                 `json:"kind"`
	Name                string                 `json:"name"`
	Namespace           string                 `json:"namespace"`
	Generation          int64                  `json:"generation,omitempty"`
	Created             metav1.Time            `json:"created"`
	Phase               string                 `json:"phase,omitempty"`
	AutoscalingMin      *int64                 `json:"autoscalingMin,omitempty"`
	AutoscalingMax      *int64                 `json:"autoscalingMax,omitempty"`
	SpecReplicas        *int64                 `json:"specReplicas,omitempty"`
	StatusReplicas      *int64                 `json:"statusReplicas,omitempty"`
	ReadyReplicas       *int64                 `json:"readyReplicas,omitempty"`
	AvailableReplicas   *int64                 `json:"availableReplicas,omitempty"`
	UpdatedReplicas     *int64                 `json:"updatedReplicas,omitempty"`
	UnavailableReplicas *int64                 `json:"unavailableReplicas,omitempty"`
	ObservedGeneration  int64                  `json:"observedGeneration,omitempty"`
	Conditions          []autoscalingCondition `json:"conditions,omitempty"`
}

type autoscalingEvent struct {
	Reason       string      `json:"reason"`
	Type         string      `json:"type,omitempty"`
	ObjectKind   string      `json:"objectKind,omitempty"`
	ObjectName   string      `json:"objectName,omitempty"`
	Count        int32       `json:"count"`
	LastObserved metav1.Time `json:"lastObserved"`
}

type autoscalingSnapshot struct {
	CapturedAt         time.Time             `json:"capturedAt"`
	NodePoolID         string                `json:"nodePoolID"`
	OCMNodePool        *OCMNodePoolState     `json:"ocmNodePool,omitempty"`
	Workload           autoscalingWorkload   `json:"workload"`
	WorkloadEvents     []autoscalingEvent    `json:"workloadEvents,omitempty"`
	NodePools          []autoscalingResource `json:"nodePools,omitempty"`
	MachineDeployments []autoscalingResource `json:"machineDeployments,omitempty"`
	Machines           []autoscalingResource `json:"machines,omitempty"`
	AWSMachines        []autoscalingResource `json:"awsMachines,omitempty"`
	ClusterAutoscaler  *autoscalingResource  `json:"clusterAutoscaler,omitempty"`
	ManagementEvents   []autoscalingEvent    `json:"managementEvents,omitempty"`
	ReadStatus         map[string]string     `json:"readStatus"`
}

// autoscalingProjectCondition applies the caller's allowlist to one condition and admits
// its reason only as a bare identifier. It deliberately duplicates safeCondition instead
// of extending it: safeCondition is being reshaped by an open change, and this collector
// needs the reason field that shape does not carry. The two fold together once that
// work lands.
func autoscalingProjectCondition(allowed map[string]bool, kind, status, reason string, generation int64, transition string) (autoscalingCondition, bool) {
	if !allowed[kind] {
		return autoscalingCondition{}, false
	}
	if status != "True" && status != "False" && status != "Unknown" {
		return autoscalingCondition{}, false
	}
	// An unset transition time formats as the zero instant; report it as absent rather
	// than as a transition in year 1.
	// Reformatting from the parsed value normalizes it and bounds its length: RFC3339
	// accepts arbitrarily many fractional-second digits, which would otherwise be the
	// one unbounded string in the artifact.
	if parsed, err := time.Parse(time.RFC3339, transition); err != nil || parsed.IsZero() {
		transition = ""
	} else {
		transition = parsed.UTC().Format(time.RFC3339)
	}
	return autoscalingCondition{
		Type:               kind,
		Status:             status,
		Reason:             safeIdentifier(reason),
		ObservedGeneration: generation,
		LastTransitionTime: transition,
	}, true
}

func autoscalingPodPhase(phase corev1.PodPhase) string {
	switch phase {
	case corev1.PodPending, corev1.PodRunning, corev1.PodSucceeded, corev1.PodFailed, corev1.PodUnknown:
		return string(phase)
	default:
		return "Unknown"
	}
}

func autoscalingPhase(value string) string {
	if autoscalingPhases[value] {
		return value
	}
	return ""
}

// autoscalingPoolObject matches the names HyperShift derives directly from a node pool:
// the pool ID itself and "<cluster>-<pool>". With the cluster name known the match is
// exact, which excludes both a sibling pool whose ID extends this one ("workers-2"
// beside "workers") and an unrelated pool whose ID ends with it ("extra-workers").
// Without it the match falls back to a hyphen-anchored suffix, which still excludes the
// first but not the second. Association is by name because the alternative, publishing
// each object's labels, would put arbitrary key/value pairs in the artifact.
func autoscalingPoolObject(name, poolID, clusterName string) bool {
	if poolID == "" || name == "" {
		return false
	}
	if name == poolID {
		return true
	}
	if clusterName != "" {
		return name == clusterName+"-"+poolID
	}
	return strings.HasSuffix(name, "-"+poolID)
}

// autoscalingTrimSegments drops the last count hyphen-separated segments, recovering the
// owner CAPI derived a Machine's name from. It returns the name unchanged when there is
// nothing left to keep.
func autoscalingTrimSegments(name string, count int) string {
	parts := strings.Split(name, "-")
	if len(parts) <= count {
		return name
	}
	return strings.Join(parts[:len(parts)-count], "-")
}

// autoscalingOwningDeployment returns the longest listed MachineDeployment name that
// prefixes this object's name. The longest must win: "example-workers-2-abc" is
// prefixed by both "example-workers" and "example-workers-2", and only the longer one
// owns it. Resolving the owner against every deployment in the namespace, rather than
// against the pool's own name alone, is what keeps a sibling pool's MachineSets and
// Machines out of this pool's snapshot; a name alone cannot say whether the segment
// after "example-workers-" opens the sibling's ID or the MachineSet's hash.
// How many name segments CAPI appends below a MachineDeployment. The count is part of
// the identity test: without it "example-workers-2-abc" is read as a machine set of
// "example-workers" when it is really one of the sibling pool "workers-2".
const (
	autoscalingMachineSetTail = 1 // <deployment>-<hash>
	autoscalingMachineTail    = 2 // <deployment>-<hash>-<suffix>
)

// autoscalingOwningDeployment returns the longest listed MachineDeployment name that
// owns this object: one that prefixes the name and leaves exactly tail segments behind
// it. The longest must win, because "example-workers-2-abc" is prefixed by both
// "example-workers" and "example-workers-2". A name that is itself a listed deployment
// owns nothing; it is a deployment, not a machine below one.
func autoscalingOwningDeployment(name string, tail int, deployments []string) string {
	// A name that is itself a listed deployment owns nothing, whichever other
	// deployment happens to prefix it: "example-workers-2" is the sibling pool's
	// deployment, not a machine set of "example-workers".
	for _, deployment := range deployments {
		if name == deployment {
			return ""
		}
	}
	owner := ""
	for _, deployment := range deployments {
		if deployment == "" || !strings.HasPrefix(name, deployment+"-") {
			continue
		}
		if strings.Count(strings.TrimPrefix(name, deployment+"-"), "-") != tail-1 {
			continue
		}
		if len(deployment) > len(owner) {
			owner = deployment
		}
	}
	return owner
}

// autoscalingPoolMachine decides whether a Machine, AWSMachine or MachineSet belongs to
// the pool; tail says how many segments its kind appends below the MachineDeployment.
// When the MachineDeployment listing returned names, the owning deployment decides it
// exactly, and an object no listed deployment owns is excluded rather than guessed at.
// Only when no deployment name is known at all does it fall back to trimming the tail,
// which still rejects a sibling pool's objects in both shapes.
func autoscalingPoolMachine(name, poolID, clusterName string, tail int, matched, listed []string) bool {
	if poolID == "" || name == "" {
		return false
	}
	if len(listed) > 0 {
		owner := autoscalingOwningDeployment(name, tail, listed)
		if owner == "" {
			return false
		}
		for _, deployment := range matched {
			if deployment == owner {
				return true
			}
		}
		return false
	}
	return autoscalingPoolObject(autoscalingTrimSegments(name, tail), poolID, clusterName)
}

// autoscalingPoolEvent decides whether an event concerns the pool. The involved kind
// selects the identity test: a MachineDeployment or NodePool is matched as the object it
// is, machines and machine sets through their owning deployment with their own tail
// length, and any other kind — control-plane pods and replica sets share these reasons —
// is left out.
func autoscalingPoolEvent(event corev1.Event, poolID, clusterName string, matched, listed []string) bool {
	name := event.InvolvedObject.Name
	if autoscalingPoolObject(name, poolID, clusterName) {
		return true
	}
	switch event.InvolvedObject.Kind {
	case "Machine", "AWSMachine":
		return autoscalingPoolMachine(name, poolID, clusterName, autoscalingMachineTail, matched, listed)
	case "MachineSet":
		return autoscalingPoolMachine(name, poolID, clusterName, autoscalingMachineSetTail, matched, listed)
	default:
		return false
	}
}

func autoscalingNestedInt64(object map[string]interface{}, fields ...string) *int64 {
	value, found, err := unstructured.NestedInt64(object, fields...)
	if !found || err != nil {
		return nil
	}
	return &value
}

// autoscalingFirstNestedInt64 returns the first of several spellings that is present,
// so one projection serves API versions that renamed a field.
func autoscalingFirstNestedInt64(object map[string]interface{}, paths ...[]string) *int64 {
	for _, path := range paths {
		if value := autoscalingNestedInt64(object, path...); value != nil {
			return value
		}
	}
	return nil
}

func autoscalingUnstructuredConditions(object *unstructured.Unstructured, allowed map[string]bool) ([]autoscalingCondition, bool) {
	raw, _, err := unstructured.NestedFieldNoCopy(object.Object, "status", "conditions")
	if err != nil {
		return nil, false
	}
	conditions, ok := raw.([]interface{})
	if !ok {
		return nil, false
	}
	truncated := len(conditions) > autoscalingConditionLimit
	var projected []autoscalingCondition
	for _, entry := range conditions[:min(len(conditions), autoscalingConditionLimit)] {
		condition, ok := entry.(map[string]interface{})
		if !ok {
			continue
		}
		kind, _, _ := unstructured.NestedString(condition, "type")
		status, _, _ := unstructured.NestedString(condition, "status")
		reason, _, _ := unstructured.NestedString(condition, "reason")
		generation, _, _ := unstructured.NestedInt64(condition, "observedGeneration")
		transition, _, _ := unstructured.NestedString(condition, "lastTransitionTime")
		if safe, ok := autoscalingProjectCondition(allowed, kind, status, reason, generation, transition); ok {
			projected = append(projected, safe)
		}
	}
	return projected, truncated
}

// autoscalingProjectResource projects one unstructured CAPI or HyperShift object. Only
// the named numeric and enum fields are read; spec, labels and annotations are not.
func autoscalingProjectResource(kind string, object *unstructured.Unstructured, allowed map[string]bool) (autoscalingResource, bool) {
	conditions, truncated := autoscalingUnstructuredConditions(object, allowed)
	phase, _, _ := unstructured.NestedString(object.Object, "status", "phase")
	if phase == "" {
		phase, _, _ = unstructured.NestedString(object.Object, "status", "instanceState")
	}
	observed := autoscalingNestedInt64(object.Object, "status", "observedGeneration")
	resource := autoscalingResource{
		Kind:       kind,
		Name:       boundedIdentity(object.GetName()),
		Namespace:  boundedIdentity(object.GetNamespace()),
		Generation: object.GetGeneration(),
		Created:    object.GetCreationTimestamp(),
		Phase:      autoscalingPhase(phase),
		AutoscalingMin: autoscalingFirstNestedInt64(object.Object,
			[]string{"spec", "autoScaling", "minSize"}, []string{"spec", "autoScaling", "min"}),
		AutoscalingMax: autoscalingFirstNestedInt64(object.Object,
			[]string{"spec", "autoScaling", "maxSize"}, []string{"spec", "autoScaling", "max"}),
		SpecReplicas:        autoscalingNestedInt64(object.Object, "spec", "replicas"),
		StatusReplicas:      autoscalingNestedInt64(object.Object, "status", "replicas"),
		ReadyReplicas:       autoscalingNestedInt64(object.Object, "status", "readyReplicas"),
		AvailableReplicas:   autoscalingNestedInt64(object.Object, "status", "availableReplicas"),
		UpdatedReplicas:     autoscalingNestedInt64(object.Object, "status", "updatedReplicas"),
		UnavailableReplicas: autoscalingNestedInt64(object.Object, "status", "unavailableReplicas"),
		Conditions:          conditions,
	}
	if observed != nil {
		resource.ObservedGeneration = *observed
	}
	return resource, truncated
}

// autoscalingProjectEvents keeps the allowlisted reasons from one event list, most
// recently observed first, so a capped section keeps the newest verdicts rather than an
// arbitrary page. keep narrows the list further and may be nil. Event messages are never
// read: they are free text that routinely names nodes, images and quota detail.
func autoscalingProjectEvents(items []corev1.Event, keep func(corev1.Event) bool) ([]autoscalingEvent, bool) {
	var events []autoscalingEvent
	for _, event := range items {
		if !autoscalingEventReasons[event.Reason] {
			continue
		}
		if keep != nil && !keep(event) {
			continue
		}
		observed, count := eventOccurrence(event)
		projected := autoscalingEvent{
			Reason:       safeIdentifier(event.Reason),
			Type:         eventType(event.Type),
			ObjectKind:   safeIdentifier(event.InvolvedObject.Kind),
			Count:        count,
			LastObserved: observed,
		}
		if autoscalingEventObjectKinds[event.InvolvedObject.Kind] {
			projected.ObjectName = boundedIdentity(event.InvolvedObject.Name)
		}
		events = append(events, projected)
	}
	sort.SliceStable(events, func(i, j int) bool {
		return events[j].LastObserved.Before(&events[i].LastObserved)
	})
	if len(events) > autoscalingEventLimit {
		return events[:autoscalingEventLimit], true
	}
	return events, false
}

// autoscalingListFirst lists the first candidate GroupVersion the API server serves. A
// version that is absent answers 404, which is not a read failure for the probe, so it
// continues; any other error is returned for readStatus to classify.
func autoscalingListFirst(ctx context.Context, client dynamic.Interface, namespace string, limit int64, candidates []schema.GroupVersionResource) (*unstructured.UnstructuredList, error) {
	if len(candidates) == 0 {
		return nil, errAutoscalingNoCandidates
	}
	var lastErr error
	for _, gvr := range candidates {
		list, err := client.Resource(gvr).Namespace(namespace).List(ctx, metav1.ListOptions{Limit: limit})
		if err == nil {
			return list, nil
		}
		lastErr = err
		if !apierrors.IsNotFound(err) {
			return nil, err
		}
	}
	return nil, lastErr
}

// WriteAutoscalingFailureDiagnostics records, for a failed HCP node pool autoscaling
// spec, the guest-cluster workload pods and scheduling events, the OCM replica state the
// assertion polled, and the management cluster's NodePool, MachineDeployment, Machine,
// AWSMachine and cluster-autoscaler state for that one pool. Collection is best-effort:
// a read that fails is recorded in readStatus and never returned, and the result is one
// JSON file under ARTIFACT_DIR/autoscaling-failure-diagnostics. The returned error names
// only a stage, through DiagnosticsStage.
func WriteAutoscalingFailureDiagnostics(ctx context.Context, hcClient kubernetes.Interface, mcClient kubernetes.Interface, mcDynamicClient dynamic.Interface, scope AutoscalingScope, nodePool *OCMNodePoolState) error {
	return writeAutoscalingFailureDiagnostics(ctx, hcClient, mcClient, mcDynamicClient, scope, nodePool,
		autoscalingTotalTimeout, autoscalingRequestTimeout, diagnosticMaxBytes)
}

func writeAutoscalingFailureDiagnostics(ctx context.Context, hcClient kubernetes.Interface, mcClient kubernetes.Interface, mcDynamicClient dynamic.Interface, scope AutoscalingScope, nodePool *OCMNodePoolState, totalTimeout, requestTimeout time.Duration, maxBytes int) error {
	if hcClient == nil || scope.WorkloadNamespace == "" || scope.NodePoolID == "" {
		return errDiagnosticsScope
	}
	ctx, cancel := context.WithTimeout(ctx, totalTimeout)
	defer cancel()

	snapshot := autoscalingSnapshot{
		CapturedAt: time.Now().UTC(),
		NodePoolID: boundedIdentity(scope.NodePoolID),
		Workload:   autoscalingWorkload{Namespace: boundedIdentity(scope.WorkloadNamespace)},
		ReadStatus: make(map[string]string),
	}
	if nodePool != nil {
		// Copied so the caller's value is left alone and every published identity is
		// length-bounded like the rest of the artifact.
		bounded := *nodePool
		bounded.ID = boundedIdentity(bounded.ID)
		snapshot.OCMNodePool = &bounded
	}
	read := func(resource string, collect func(context.Context) (bool, error)) {
		requestCtx, requestCancel := context.WithTimeout(ctx, requestTimeout)
		defer requestCancel()
		truncated, err := collect(requestCtx)
		switch {
		case apierrors.IsNotFound(err):
			snapshot.ReadStatus[resource] = "not-found"
		case err != nil:
			snapshot.ReadStatus[resource] = readStatus(err)
		case truncated:
			snapshot.ReadStatus[resource] = "truncated"
		default:
			snapshot.ReadStatus[resource] = "complete"
		}
	}
	// skip records a section the spec could not address rather than leaving its status
	// absent, so "no management-cluster access" never reads as "nothing was wrong there".
	skip := func(resource string) { snapshot.ReadStatus[resource] = "unavailable" }

	read("workloadPods", func(requestCtx context.Context) (bool, error) {
		// Listed with the generic limit so the summary counters describe the whole
		// workload; only the per-pod detail below is capped.
		list, err := hcClient.CoreV1().Pods(scope.WorkloadNamespace).List(requestCtx, metav1.ListOptions{Limit: diagnosticLimit})
		if err != nil {
			return false, err
		}
		truncated := list.Continue != "" || len(list.Items) > autoscalingPodLimit
		for index, pod := range list.Items {
			// Counted for every pod on the page, so the summary describes the workload
			// and not just the pods whose detail survived the cap below.
			unschedulable := false
			for _, condition := range pod.Status.Conditions {
				if condition.Type == corev1.PodScheduled && condition.Status == corev1.ConditionFalse {
					unschedulable = true
					break
				}
			}
			snapshot.Workload.Total++
			switch pod.Status.Phase {
			case corev1.PodPending:
				snapshot.Workload.Pending++
			case corev1.PodRunning:
				snapshot.Workload.Running++
			}
			if unschedulable {
				snapshot.Workload.Unschedulable++
			}
			if index >= autoscalingPodLimit {
				continue
			}
			truncated = truncated || len(pod.Status.Conditions) > autoscalingConditionLimit
			item := autoscalingPod{
				Name:          boundedIdentity(pod.Name),
				Phase:         autoscalingPodPhase(pod.Status.Phase),
				Unschedulable: unschedulable,
			}
			for _, condition := range pod.Status.Conditions[:min(len(pod.Status.Conditions), autoscalingConditionLimit)] {
				if safe, ok := autoscalingProjectCondition(autoscalingPodConditions, string(condition.Type), string(condition.Status),
					condition.Reason, condition.ObservedGeneration, condition.LastTransitionTime.Format(time.RFC3339)); ok {
					item.Conditions = append(item.Conditions, safe)
				}
			}
			snapshot.Workload.Pods = append(snapshot.Workload.Pods, item)
		}
		return truncated, nil
	})

	read("workloadEvents", func(requestCtx context.Context) (bool, error) {
		list, err := hcClient.CoreV1().Events(scope.WorkloadNamespace).List(requestCtx, metav1.ListOptions{Limit: autoscalingEventListLimit})
		if err != nil {
			return false, err
		}
		// The workload namespace belongs to this spec alone, so every allowlisted event
		// in it concerns the pods under test.
		events, truncated := autoscalingProjectEvents(list.Items, nil)
		snapshot.WorkloadEvents = events
		return truncated || list.Continue != "", nil
	})

	if mcDynamicClient == nil || scope.HCNamespace == "" {
		skip("nodePools")
	} else {
		read("nodePools", func(requestCtx context.Context) (bool, error) {
			list, err := autoscalingListFirst(requestCtx, mcDynamicClient, scope.HCNamespace, diagnosticLimit, autoscalingNodePoolGVRs)
			if err != nil {
				return false, err
			}
			resources, truncated := autoscalingMatching("NodePool", list, autoscalingResourceLimit, autoscalingNodePoolConditions,
				func(name string) bool { return autoscalingPoolObject(name, scope.NodePoolID, scope.ClusterName) })
			snapshot.NodePools = resources
			return truncated || list.GetContinue() != "", nil
		})
	}

	// Machine association resolves each machine's owning MachineDeployment against every
	// deployment in the namespace, not just the pool's own, so a sibling pool's machines
	// cannot be attributed to the pool under test.
	var machineDeploymentNames, listedDeploymentNames []string
	if mcDynamicClient == nil || scope.HCPNamespace == "" {
		skip("machineDeployments")
		skip("machines")
		skip("awsMachines")
	} else {
		read("machineDeployments", func(requestCtx context.Context) (bool, error) {
			list, err := autoscalingListFirst(requestCtx, mcDynamicClient, scope.HCPNamespace, diagnosticLimit, autoscalingMachineDeploymentGVRs)
			if err != nil {
				return false, err
			}
			resources, truncated := autoscalingMatching("MachineDeployment", list, autoscalingResourceLimit, autoscalingMachineConditions,
				func(name string) bool { return autoscalingPoolObject(name, scope.NodePoolID, scope.ClusterName) })
			snapshot.MachineDeployments = resources
			for _, resource := range resources {
				machineDeploymentNames = append(machineDeploymentNames, resource.Name)
			}
			// Every deployment in the namespace, including other pools', is remembered
			// so ownership can be resolved by longest prefix. Only the names are kept;
			// nothing about the other pools reaches the artifact.
			for i := range list.Items {
				listedDeploymentNames = append(listedDeploymentNames, list.Items[i].GetName())
			}
			return truncated || list.GetContinue() != "", nil
		})
		belongsToPool := func(name string) bool {
			return autoscalingPoolMachine(name, scope.NodePoolID, scope.ClusterName, autoscalingMachineTail,
				machineDeploymentNames, listedDeploymentNames)
		}
		// Listed with the generic limit rather than the machine cap: the page is filled
		// from every pool in the namespace before this filter runs, so a smaller page
		// could hide the pool's machines behind a larger pool's.
		read("machines", func(requestCtx context.Context) (bool, error) {
			list, err := autoscalingListFirst(requestCtx, mcDynamicClient, scope.HCPNamespace, diagnosticLimit, autoscalingMachineGVRs)
			if err != nil {
				return false, err
			}
			resources, truncated := autoscalingMatching("Machine", list, autoscalingMachineLimit, autoscalingMachineConditions, belongsToPool)
			snapshot.Machines = resources
			return truncated || list.GetContinue() != "", nil
		})
		read("awsMachines", func(requestCtx context.Context) (bool, error) {
			list, err := autoscalingListFirst(requestCtx, mcDynamicClient, scope.HCPNamespace, diagnosticLimit, autoscalingAWSMachineGVRs)
			if err != nil {
				return false, err
			}
			resources, truncated := autoscalingMatching("AWSMachine", list, autoscalingMachineLimit, autoscalingMachineConditions, belongsToPool)
			snapshot.AWSMachines = resources
			return truncated || list.GetContinue() != "", nil
		})
	}

	if mcClient == nil || scope.HCPNamespace == "" {
		skip("clusterAutoscaler")
		skip("managementEvents")
	} else {
		read("clusterAutoscaler", func(requestCtx context.Context) (bool, error) {
			deployment, err := mcClient.AppsV1().Deployments(scope.HCPNamespace).Get(requestCtx, "cluster-autoscaler", metav1.GetOptions{})
			if err != nil {
				return false, err
			}
			resource := autoscalingResource{
				Kind:                "Deployment",
				Name:                boundedIdentity(deployment.Name),
				Namespace:           boundedIdentity(deployment.Namespace),
				Generation:          deployment.Generation,
				Created:             deployment.CreationTimestamp,
				ObservedGeneration:  deployment.Status.ObservedGeneration,
				SpecReplicas:        autoscalingWidenPointer(deployment.Spec.Replicas),
				StatusReplicas:      autoscalingWiden(deployment.Status.Replicas),
				ReadyReplicas:       autoscalingWiden(deployment.Status.ReadyReplicas),
				AvailableReplicas:   autoscalingWiden(deployment.Status.AvailableReplicas),
				UpdatedReplicas:     autoscalingWiden(deployment.Status.UpdatedReplicas),
				UnavailableReplicas: autoscalingWiden(deployment.Status.UnavailableReplicas),
			}
			truncated := len(deployment.Status.Conditions) > autoscalingConditionLimit
			for _, condition := range deployment.Status.Conditions[:min(len(deployment.Status.Conditions), autoscalingConditionLimit)] {
				if safe, ok := autoscalingProjectCondition(autoscalingDeploymentConditions, string(condition.Type), string(condition.Status),
					condition.Reason, 0, condition.LastTransitionTime.Format(time.RFC3339)); ok {
					resource.Conditions = append(resource.Conditions, safe)
				}
			}
			snapshot.ClusterAutoscaler = &resource
			return truncated, nil
		})
		read("managementEvents", func(requestCtx context.Context) (bool, error) {
			list, err := mcClient.CoreV1().Events(scope.HCPNamespace).List(requestCtx, metav1.ListOptions{Limit: autoscalingEventListLimit})
			if err != nil {
				return false, err
			}
			// The HCP namespace hosts the whole control plane, whose routine pod and
			// ReplicaSet churn shares these reasons. Without this filter the cap would
			// spend itself on etcd and kube-apiserver events and drop the machine
			// events this section exists for.
			events, truncated := autoscalingProjectEvents(list.Items, func(event corev1.Event) bool {
				return autoscalingPoolEvent(event, scope.NodePoolID, scope.ClusterName,
					machineDeploymentNames, listedDeploymentNames)
			})
			snapshot.ManagementEvents = events
			return truncated || list.Continue != "", nil
		})
	}

	output, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		return errDiagnosticsSerialization
	}
	for len(output)+1 > maxBytes {
		if !autoscalingShrink(&snapshot) {
			return errDiagnosticsSizeLimit
		}
		output, err = json.MarshalIndent(snapshot, "", "  ")
		if err != nil {
			return errDiagnosticsSerialization
		}
	}

	// Written inline rather than through a shared helper: an open change introduces one
	// for the existing collectors, and this block collapses into it when that lands.
	directory := os.Getenv("ARTIFACT_DIR")
	if directory == "" {
		directory = "/tmp"
	}
	directory = filepath.Join(directory, autoscalingDirectory)
	if err := os.MkdirAll(directory, 0755); err != nil {
		return errDiagnosticsDirectory
	}
	file, err := os.CreateTemp(directory, "snapshot-*.json")
	if err != nil {
		return errDiagnosticsFile
	}
	return writeDiagnosticFile(file, output)
}

// autoscalingMatching projects the listed objects that belong to the pool under test,
// keeping at most limit of them.
func autoscalingMatching(kind string, list *unstructured.UnstructuredList, limit int, allowed map[string]bool, belongs func(string) bool) ([]autoscalingResource, bool) {
	var resources []autoscalingResource
	truncated := false
	for i := range list.Items {
		item := &list.Items[i]
		if !belongs(item.GetName()) {
			continue
		}
		if len(resources) >= limit {
			truncated = true
			break
		}
		resource, conditionsTruncated := autoscalingProjectResource(kind, item, allowed)
		truncated = truncated || conditionsTruncated
		resources = append(resources, resource)
	}
	return resources, truncated
}

func autoscalingWidenPointer(value *int32) *int64 {
	if value == nil {
		return nil
	}
	return autoscalingWiden(*value)
}

func autoscalingWiden(value int32) *int64 {
	widened := int64(value)
	return &widened
}

// autoscalingShrink drops one tail entry from the largest optional section, least
// valuable first, and marks that section truncated. It reports false when only the
// summary counters, the OCM state and readStatus remain.
func autoscalingShrink(snapshot *autoscalingSnapshot) bool {
	switch {
	case len(snapshot.ManagementEvents) > 0:
		snapshot.ManagementEvents = snapshot.ManagementEvents[:len(snapshot.ManagementEvents)-1]
		snapshot.ReadStatus["managementEvents"] = "truncated"
	case len(snapshot.AWSMachines) > 0:
		snapshot.AWSMachines = snapshot.AWSMachines[:len(snapshot.AWSMachines)-1]
		snapshot.ReadStatus["awsMachines"] = "truncated"
	case len(snapshot.Machines) > 0:
		snapshot.Machines = snapshot.Machines[:len(snapshot.Machines)-1]
		snapshot.ReadStatus["machines"] = "truncated"
	case len(snapshot.WorkloadEvents) > 0:
		snapshot.WorkloadEvents = snapshot.WorkloadEvents[:len(snapshot.WorkloadEvents)-1]
		snapshot.ReadStatus["workloadEvents"] = "truncated"
	case len(snapshot.Workload.Pods) > 0:
		snapshot.Workload.Pods = snapshot.Workload.Pods[:len(snapshot.Workload.Pods)-1]
		snapshot.ReadStatus["workloadPods"] = "truncated"
	case len(snapshot.MachineDeployments) > 0:
		snapshot.MachineDeployments = snapshot.MachineDeployments[:len(snapshot.MachineDeployments)-1]
		snapshot.ReadStatus["machineDeployments"] = "truncated"
	case len(snapshot.NodePools) > 0:
		snapshot.NodePools = snapshot.NodePools[:len(snapshot.NodePools)-1]
		snapshot.ReadStatus["nodePools"] = "truncated"
	case snapshot.ClusterAutoscaler != nil:
		snapshot.ClusterAutoscaler = nil
		snapshot.ReadStatus["clusterAutoscaler"] = "truncated"
	default:
		return false
	}
	return true
}
