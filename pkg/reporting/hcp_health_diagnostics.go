package reporting

import (
	"context"
	"encoding/json"
	"slices"
	"sort"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
)

const (
	// A capture makes at most seven requests: one HostedCluster, one HostedControlPlane,
	// one Deployment and one Pod list for each of the two targeted workloads, and one
	// event list. Seven at hcpHealthRequestTimeout each fit inside hcpHealthTotalTimeout,
	// so a uniformly slow management cluster cannot starve the last read of its budget.
	hcpHealthTotalTimeout   = 18 * time.Second
	hcpHealthRequestTimeout = 2 * time.Second
	hcpHealthPodLimit       = 12
	hcpHealthEventListLimit = 200
	hcpHealthEventLimit     = 25
	hcpHealthConditionLimit = 32
	hcpHealthContainerLimit = 32
	hcpHealthDirectory      = "hcp-health-failure-diagnostics"
)

// A resource status is labelled with where its values came from, so a reader can tell the
// conditions the verifier's verdict was computed from apart from everything read after the
// spec had already failed.
const (
	hcpHealthSourceVerifier = "verifier-observation"
	hcpHealthSourceSnapshot = "post-failure-snapshot"
)

// hcpHealthWorkloads are the fixed control-plane workload identifiers this collector
// targets: the hosted cluster's OpenShift API server and OAuth API server. Both names are
// HyperShift component constants, so the Deployment in the control-plane namespace carries
// exactly this name (openshift/hypershift
// control-plane-operator/controllers/hostedcontrolplane/v2/oapi/component.go and
// .../v2/oauth_apiserver/component.go both declare ComponentName). They are constants of
// the HyperShift control-plane layout, not values derived from the cluster under test, so
// publishing them discloses nothing about it. openshift-oauth-apiserver is legitimately
// absent on a cluster configured for external OIDC, which the not-found status reports.
var hcpHealthWorkloads = []string{"openshift-apiserver", "openshift-oauth-apiserver"}

// hcpHealthEventReasons is the closed set of warning-event reasons this collector
// publishes. A reason is a machine identifier, but an identifier-shaped value is not
// automatically a known one, so anything outside this set is reported as
// hcpHealthReasonOther rather than echoed into the artifact.
var hcpHealthEventReasons = map[string]bool{
	// kubelet: image, container and probe failures
	"BackOff":                         true,
	"ErrImagePull":                    true,
	"Failed":                          true,
	"FailedCreatePodSandBox":          true,
	"FailedKillPod":                   true,
	"FailedPostStartHook":             true,
	"FailedPreStopHook":               true,
	"FailedSync":                      true,
	"FailedToRetrieveImagePullSecret": true,
	"InspectFailed":                   true,
	"NetworkNotReady":                 true,
	"ProbeWarning":                    true,
	"Unhealthy":                       true,
	// kubelet: admission and eviction
	"DNSConfigForming":         true,
	"Evicted":                  true,
	"NodeAffinity":             true,
	"NodeNotReady":             true,
	"OOMKilling":               true,
	"OutOfcpu":                 true,
	"OutOfmemory":              true,
	"UnexpectedAdmissionError": true,
	// volume attach/mount
	"FailedAttachVolume": true,
	"FailedDetachVolume": true,
	"FailedMount":        true,
	"FailedUnmount":      true,
	// scheduler
	"FailedScheduling": true,
	// deployment and replica-set controllers
	"FailedCreate":          true,
	"FailedDelete":          true,
	"ReplicaSetCreateError": true,
}

// hcpHealthReasonOther stands in for a warning whose reason is not in the closed set, so
// the occurrence is still counted without publishing an unreviewed string.
const hcpHealthReasonOther = "Other"

// hcpHealthEventReason maps an event reason onto the closed set above.
func hcpHealthEventReason(reason string) string {
	if hcpHealthEventReasons[reason] {
		return reason
	}
	return hcpHealthReasonOther
}

var (
	hostedControlPlaneGVR = schema.GroupVersionResource{Group: "hypershift.openshift.io", Version: "v1beta1", Resource: "hostedcontrolplanes"}
	hcpHealthClusterGVR   = schema.GroupVersionResource{Group: "hypershift.openshift.io", Version: "v1beta1", Resource: "hostedclusters"}
)

// Condition types are published only when they appear in one of these closed allowlists.
// Anything else, including condition reasons and messages, is dropped as possibly
// free-form text.
var (
	hcpHealthControlPlaneConditions = map[string]bool{
		"Available":                            true,
		"Degraded":                             true,
		"Progressing":                          true,
		"EtcdAvailable":                        true,
		"KubeAPIServerAvailable":               true,
		"InfrastructureReady":                  true,
		"ValidConfiguration":                   true,
		"ValidReleaseImage":                    true,
		"SupportedHostedCluster":               true,
		"ValidHostedControlPlaneConfiguration": true,
		"ReconciliationActive":                 true,
		"ReconciliationSucceeded":              true,
		"ClusterVersionAvailable":              true,
		"ClusterVersionProgressing":            true,
		"ClusterVersionSucceeding":             true,
		"ClusterVersionFailing":                true,
	}
	hcpHealthWorkloadConditions = map[string]bool{"Available": true, "Progressing": true, "ReplicaFailure": true}
	hcpHealthPodConditions      = map[string]bool{"Ready": true, "ContainersReady": true, "Initialized": true, "PodScheduled": true}
)

// HCPHealthScope is the exact scope resolved for the spec under test. The collector reads
// only these namespaces; none of their names reach the artifact.
type HCPHealthScope struct {
	HCNamespace  string
	HCPNamespace string
	ClusterName  string
}

// HostedClusterObservation carries the HostedCluster a verifier's verdict was computed
// from, together with the time that read completed. Passing it keeps the object and its
// timestamp together, so a snapshot can report the conditions the assertion actually
// judged instead of a later re-read. Object must be treated as read-only.
type HostedClusterObservation struct {
	Object     *unstructured.Unstructured
	ObservedAt time.Time
}

type hcpHealthResource struct {
	Source      string            `json:"source"`
	ObservedAt  time.Time         `json:"observedAt"`
	Generation  int64             `json:"generation,omitempty"`
	Ready       *bool             `json:"ready,omitempty"`
	Initialized *bool             `json:"initialized,omitempty"`
	Conditions  []healthCondition `json:"conditions,omitempty"`
}

type hcpHealthPod struct {
	Index      int               `json:"index"`
	Phase      string            `json:"phase"`
	Ready      bool              `json:"ready"`
	Restarts   int64             `json:"restarts"`
	Conditions []healthCondition `json:"conditions,omitempty"`
}

type hcpHealthEvent struct {
	ObjectKind    string      `json:"objectKind"`
	ObjectRole    string      `json:"objectRole"`
	Reason        string      `json:"reason"`
	Count         int32       `json:"count"`
	FirstObserved metav1.Time `json:"firstObserved"`
	LastObserved  metav1.Time `json:"lastObserved"`
}

type hcpHealthWorkload struct {
	Workload           string            `json:"workload"`
	Desired            *int32            `json:"desired,omitempty"`
	Replicas           int32             `json:"replicas"`
	Ready              int32             `json:"ready"`
	Available          int32             `json:"available"`
	Updated            int32             `json:"updated"`
	Unavailable        int32             `json:"unavailable"`
	ObservedGeneration int64             `json:"observedGeneration,omitempty"`
	Conditions         []healthCondition `json:"conditions,omitempty"`
	// ObservedPods is the number of pods the bounded list request returned for this
	// workload's own selector, which is at most hcpHealthPodLimit+1. It is not the total
	// number of matching pods: a larger set is reported through readStatus as truncated.
	ObservedPods  int              `json:"observedPods"`
	Pods          []hcpHealthPod   `json:"pods,omitempty"`
	WarningEvents []hcpHealthEvent `json:"warningEvents,omitempty"`
}

type hcpHealthSnapshot struct {
	CapturedAt         time.Time           `json:"capturedAt"`
	TargetedWorkloads  []string            `json:"targetedWorkloads"`
	HostedCluster      *hcpHealthResource  `json:"hostedCluster,omitempty"`
	HostedControlPlane *hcpHealthResource  `json:"hostedControlPlane,omitempty"`
	Workloads          []hcpHealthWorkload `json:"workloads"`
	ReadStatus         map[string]string   `json:"readStatus"`
}

// hcpHealthTransition renders a condition transition time. A never-set timestamp is
// omitted rather than published as a year-one date, and the rest are normalized to UTC.
func hcpHealthTransition(value metav1.Time) string {
	if value.IsZero() {
		return ""
	}
	return value.UTC().Format(time.RFC3339)
}

// hcpHealthUnstructuredConditions projects status.conditions of a HyperShift CR. It
// returns the projected conditions, whether the source list was longer than the bound,
// and whether everything it read had the type its field declares.
//
// A value that is not typed as declared makes its own condition malformed: that entry is
// dropped and wellFormed is false, so the read is reported with the fixed read-failed
// code rather than published as a zero value a reader would take for an observation. The
// siblings that did read cleanly are still returned, because one malformed entry is no
// reason to discard the evidence next to it. An absent optional field is not malformed.
func hcpHealthUnstructuredConditions(object *unstructured.Unstructured) (projected []healthCondition, truncated, wellFormed bool) {
	raw, found, err := unstructured.NestedFieldNoCopy(object.Object, "status", "conditions")
	if err != nil {
		return nil, false, false
	}
	if !found || raw == nil {
		return nil, false, true
	}
	conditions, ok := raw.([]interface{})
	if !ok {
		return nil, false, false
	}
	wellFormed = true
	seen := make(map[string]bool)
	for _, entry := range conditions[:min(len(conditions), hcpHealthConditionLimit)] {
		condition, ok := entry.(map[string]interface{})
		if !ok {
			wellFormed = false
			continue
		}
		kind, _, err := unstructured.NestedString(condition, "type")
		if err != nil {
			wellFormed = false
			continue
		}
		status, _, err := unstructured.NestedString(condition, "status")
		if err != nil {
			wellFormed = false
			continue
		}
		// observedGeneration and lastTransitionTime are optional: absent is normal, but a
		// present value of the wrong type is malformed like any other, because a
		// condition carrying a generation the CR does not hold would be read as evidence.
		generation, _, err := unstructured.NestedInt64(condition, "observedGeneration")
		if err != nil {
			wellFormed = false
			continue
		}
		transition, _, err := unstructured.NestedString(condition, "lastTransitionTime")
		if err != nil {
			wellFormed = false
			continue
		}
		if safe, ok := safeCondition(hcpHealthControlPlaneConditions, kind, status, generation, transition); ok && !seen[kind] {
			projected = append(projected, safe)
			seen[kind] = true
		}
	}
	return projected, len(conditions) > hcpHealthConditionLimit, wellFormed
}

func hcpHealthOptionalBool(object *unstructured.Unstructured, field string) *bool {
	value, found, err := unstructured.NestedBool(object.Object, "status", field)
	if err != nil || !found {
		return nil
	}
	return &value
}

// hcpHealthEventStart returns the first observation time, falling back to the event-time
// that events.k8s.io records when the legacy firstTimestamp is empty.
func hcpHealthEventStart(event corev1.Event) metav1.Time {
	if !event.FirstTimestamp.IsZero() {
		return event.FirstTimestamp
	}
	if !event.EventTime.IsZero() {
		return metav1.NewTime(event.EventTime.Time)
	}
	return metav1.Time{}
}

// WriteHCPFailureDiagnostics records a bounded, failure-only diagnosis of a hosted
// cluster's control-plane health under ARTIFACT_DIR/hcp-health-failure-diagnostics, using
// only the management-cluster clients and the namespaces the spec already resolved.
//
// observation is the HostedCluster the verifier's verdict was computed from; when it is
// nil the collector takes its own snapshot instead, and every value read after the
// verdict is marked as a post-failure snapshot rather than as the observation judged.
//
// Collection is best effort: a read that fails is recorded in readStatus with a fixed code
// and never aborts the rest of the capture or changes the spec's outcome.
func WriteHCPFailureDiagnostics(ctx context.Context, client kubernetes.Interface, dynamicClient dynamic.Interface, scope HCPHealthScope, observation *HostedClusterObservation) error {
	return writeHCPFailureDiagnostics(ctx, client, dynamicClient, scope, observation, hcpHealthTotalTimeout, hcpHealthRequestTimeout, diagnosticMaxBytes)
}

func writeHCPFailureDiagnostics(ctx context.Context, client kubernetes.Interface, dynamicClient dynamic.Interface, scope HCPHealthScope, observation *HostedClusterObservation, totalTimeout, requestTimeout time.Duration, maxBytes int) error {
	if client == nil || dynamicClient == nil || scope.HCNamespace == "" || scope.HCPNamespace == "" || scope.ClusterName == "" {
		return errDiagnosticsScope
	}
	ctx, cancel := context.WithTimeout(ctx, totalTimeout)
	defer cancel()

	snapshot := hcpHealthSnapshot{
		CapturedAt:        time.Now().UTC(),
		TargetedWorkloads: hcpHealthWorkloads,
		Workloads:         []hcpHealthWorkload{},
		ReadStatus:        make(map[string]string),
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

	if observation != nil && observation.Object != nil {
		conditions, truncated, wellFormed := hcpHealthUnstructuredConditions(observation.Object)
		snapshot.HostedCluster = &hcpHealthResource{
			Source:     hcpHealthSourceVerifier,
			ObservedAt: observation.ObservedAt.UTC(),
			Generation: observation.Object.GetGeneration(),
			Conditions: conditions,
		}
		switch {
		case !wellFormed:
			snapshot.ReadStatus["hostedCluster"] = "read-failed"
		case truncated:
			snapshot.ReadStatus["hostedCluster"] = "truncated"
		default:
			snapshot.ReadStatus["hostedCluster"] = "complete"
		}
	} else {
		read("hostedCluster", func(requestCtx context.Context) (bool, error) {
			hostedCluster, err := dynamicClient.Resource(hcpHealthClusterGVR).Namespace(scope.HCNamespace).Get(requestCtx, scope.ClusterName, metav1.GetOptions{})
			if err != nil {
				return false, err
			}
			conditions, truncated, wellFormed := hcpHealthUnstructuredConditions(hostedCluster)
			snapshot.HostedCluster = &hcpHealthResource{
				Source:     hcpHealthSourceSnapshot,
				ObservedAt: time.Now().UTC(),
				Generation: hostedCluster.GetGeneration(),
				Conditions: conditions,
			}
			if !wellFormed {
				// The conditions that read cleanly are kept, and read-failed is reported
				// in place of any truncation because it is the worse outcome of the two.
				return false, errDiagnosticsSerialization
			}
			return truncated, nil
		})
	}

	read("hostedControlPlane", func(requestCtx context.Context) (bool, error) {
		controlPlane, err := dynamicClient.Resource(hostedControlPlaneGVR).Namespace(scope.HCPNamespace).Get(requestCtx, scope.ClusterName, metav1.GetOptions{})
		if err != nil {
			return false, err
		}
		conditions, truncated, wellFormed := hcpHealthUnstructuredConditions(controlPlane)
		snapshot.HostedControlPlane = &hcpHealthResource{
			Source:      hcpHealthSourceSnapshot,
			ObservedAt:  time.Now().UTC(),
			Generation:  controlPlane.GetGeneration(),
			Ready:       hcpHealthOptionalBool(controlPlane, "ready"),
			Initialized: hcpHealthOptionalBool(controlPlane, "initialized"),
			Conditions:  conditions,
		}
		if !wellFormed {
			return false, errDiagnosticsSerialization
		}
		return truncated, nil
	})

	// podNames maps a targeted workload onto the pods matched for it, so the event
	// projection can admit an event only when its involved object is one of the objects
	// this collector already targeted.
	podNames := make(map[string]map[string]bool, len(hcpHealthWorkloads))
	for _, name := range hcpHealthWorkloads {
		workload := hcpHealthWorkload{Workload: name}
		var selector string
		var selectorErr error
		read("deployment:"+name, func(requestCtx context.Context) (bool, error) {
			deployment, err := client.AppsV1().Deployments(scope.HCPNamespace).Get(requestCtx, name, metav1.GetOptions{})
			if err != nil {
				return false, err
			}
			workload.Desired = deployment.Spec.Replicas
			workload.Replicas = deployment.Status.Replicas
			workload.Ready = deployment.Status.ReadyReplicas
			workload.Available = deployment.Status.AvailableReplicas
			workload.Updated = deployment.Status.UpdatedReplicas
			workload.Unavailable = deployment.Status.UnavailableReplicas
			workload.ObservedGeneration = deployment.Status.ObservedGeneration
			for _, condition := range deployment.Status.Conditions[:min(len(deployment.Status.Conditions), hcpHealthConditionLimit)] {
				if safe, ok := safeCondition(hcpHealthWorkloadConditions, string(condition.Type), string(condition.Status), 0, hcpHealthTransition(condition.LastTransitionTime)); ok {
					workload.Conditions = append(workload.Conditions, safe)
				}
			}
			if deployment.Spec.Selector != nil {
				parsed, err := metav1.LabelSelectorAsSelector(deployment.Spec.Selector)
				if err != nil {
					selectorErr = err
				} else if !parsed.Empty() {
					selector = parsed.String()
				}
			}
			return len(deployment.Status.Conditions) > hcpHealthConditionLimit, nil
		})

		switch {
		case selectorErr != nil:
			// The deployment was read but its selector cannot be parsed, which is a
			// different outcome from a deployment that declares no usable selector.
			snapshot.ReadStatus["pods:"+name] = "read-failed"
		case selector == "":
			// Without the deployment's own selector there is no way to match pods to this
			// workload exactly, so none are read rather than guessed at by name.
			snapshot.ReadStatus["pods:"+name] = "not-collected"
		default:
			matched := make(map[string]bool)
			read("pods:"+name, func(requestCtx context.Context) (bool, error) {
				list, err := client.CoreV1().Pods(scope.HCPNamespace).List(requestCtx, metav1.ListOptions{LabelSelector: selector, Limit: hcpHealthPodLimit + 1})
				if err != nil {
					return false, err
				}
				pods := list.Items
				sort.Slice(pods, func(i, j int) bool { return pods[i].Name < pods[j].Name })
				workload.ObservedPods = len(pods)
				truncated := list.Continue != "" || len(pods) > hcpHealthPodLimit
				for index, pod := range pods[:min(len(pods), hcpHealthPodLimit)] {
					matched[pod.Name] = true
					// Readiness is read from the same bounded window the conditions are
					// projected from, so a condition list past its bound is reported as
					// truncated: that code is what tells a reader the readiness below
					// was taken from a cut list.
					truncated = truncated ||
						len(pod.Status.Conditions) > hcpHealthConditionLimit ||
						len(pod.Status.ContainerStatuses) > hcpHealthContainerLimit
					item := hcpHealthPod{Index: index, Phase: diagnosticPodPhase(pod.Status.Phase)}
					for _, condition := range pod.Status.Conditions[:min(len(pod.Status.Conditions), hcpHealthConditionLimit)] {
						if condition.Type == corev1.PodReady && condition.Status == corev1.ConditionTrue {
							item.Ready = true
						}
						if safe, ok := safeCondition(hcpHealthPodConditions, string(condition.Type), string(condition.Status), 0, hcpHealthTransition(condition.LastTransitionTime)); ok {
							item.Conditions = append(item.Conditions, safe)
						}
					}
					for _, container := range pod.Status.ContainerStatuses[:min(len(pod.Status.ContainerStatuses), hcpHealthContainerLimit)] {
						item.Restarts += int64(container.RestartCount)
					}
					workload.Pods = append(workload.Pods, item)
				}
				return truncated, nil
			})
			podNames[name] = matched
		}
		snapshot.Workloads = append(snapshot.Workloads, workload)
	}

	read("events", func(requestCtx context.Context) (bool, error) {
		// The request narrows to warning events in the resolved HCP namespace; the
		// projection below then admits an event only when its involved object is one of
		// the targeted deployments or one of the pods matched to them.
		list, err := client.CoreV1().Events(scope.HCPNamespace).List(requestCtx, metav1.ListOptions{
			FieldSelector: "type=" + corev1.EventTypeWarning,
			Limit:         hcpHealthEventListLimit,
		})
		if err != nil {
			return false, err
		}
		truncated := list.Continue != "" || len(list.Items) > hcpHealthEventListLimit
		perWorkload := make(map[string][]hcpHealthEvent, len(hcpHealthWorkloads))
		for _, event := range list.Items[:min(len(list.Items), hcpHealthEventListLimit)] {
			if event.Type != corev1.EventTypeWarning {
				continue
			}
			owner, role := hcpHealthEventOwner(event.InvolvedObject.Kind, event.InvolvedObject.Name, podNames)
			if owner == "" {
				continue
			}
			observed, count := eventOccurrence(event)
			perWorkload[owner] = append(perWorkload[owner], hcpHealthEvent{
				ObjectKind:    event.InvolvedObject.Kind,
				ObjectRole:    role,
				Reason:        hcpHealthEventReason(event.Reason),
				Count:         count,
				FirstObserved: hcpHealthEventStart(event),
				LastObserved:  observed,
			})
		}
		for index := range snapshot.Workloads {
			events := perWorkload[snapshot.Workloads[index].Workload]
			sort.SliceStable(events, func(i, j int) bool { return events[i].LastObserved.Before(&events[j].LastObserved) })
			if len(events) > hcpHealthEventLimit {
				// Keep the most recent observations; the rest are reported as truncated.
				events, truncated = events[len(events)-hcpHealthEventLimit:], true
			}
			snapshot.Workloads[index].WarningEvents = events
		}
		return truncated, nil
	})

	output, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		return errDiagnosticsSerialization
	}
	for len(output)+1 > maxBytes {
		if !hcpHealthShrink(&snapshot) {
			return errDiagnosticsSizeLimit
		}
		output, err = json.MarshalIndent(snapshot, "", "  ")
		if err != nil {
			return errDiagnosticsSerialization
		}
	}
	return writeDiagnosticArtifact(hcpHealthDirectory, output)
}

// hcpHealthEventOwner resolves the targeted workload an event belongs to. Workloads are
// consulted in their fixed order, so attribution never depends on map iteration order.
func hcpHealthEventOwner(kind, name string, podNames map[string]map[string]bool) (string, string) {
	switch kind {
	case "Deployment":
		if slices.Contains(hcpHealthWorkloads, name) {
			return name, "workload"
		}
	case "Pod":
		for _, workload := range hcpHealthWorkloads {
			if podNames[workload][name] {
				return workload, "pod"
			}
		}
	}
	return "", ""
}

// hcpHealthMarkTruncated records a byte-pressure reduction of a read that was otherwise
// complete. A read already reporting a worse outcome keeps its own code: read-failed,
// access-denied, timeout and not-found each say something a cut list does not replace.
func hcpHealthMarkTruncated(snapshot *hcpHealthSnapshot, resource string) {
	switch snapshot.ReadStatus[resource] {
	case "", "complete", "truncated":
		snapshot.ReadStatus[resource] = "truncated"
	}
}

// hcpHealthShrink drops one element from the largest removable list, marking the affected
// read truncated. Warning events go first and the oldest of them go first of all, which
// is the same preference the per-workload event bound applies. It reports whether
// anything could be removed.
func hcpHealthShrink(snapshot *hcpHealthSnapshot) bool {
	for index := len(snapshot.Workloads) - 1; index >= 0; index-- {
		if events := snapshot.Workloads[index].WarningEvents; len(events) > 0 {
			snapshot.Workloads[index].WarningEvents = events[1:]
			hcpHealthMarkTruncated(snapshot, "events")
			return true
		}
	}
	for index := len(snapshot.Workloads) - 1; index >= 0; index-- {
		if pods := snapshot.Workloads[index].Pods; len(pods) > 0 {
			snapshot.Workloads[index].Pods = pods[:len(pods)-1]
			hcpHealthMarkTruncated(snapshot, "pods:"+snapshot.Workloads[index].Workload)
			return true
		}
	}
	if snapshot.HostedControlPlane != nil && len(snapshot.HostedControlPlane.Conditions) > 0 {
		conditions := snapshot.HostedControlPlane.Conditions
		snapshot.HostedControlPlane.Conditions = conditions[:len(conditions)-1]
		hcpHealthMarkTruncated(snapshot, "hostedControlPlane")
		return true
	}
	if snapshot.HostedCluster != nil && len(snapshot.HostedCluster.Conditions) > 0 {
		conditions := snapshot.HostedCluster.Conditions
		snapshot.HostedCluster.Conditions = conditions[:len(conditions)-1]
		hcpHealthMarkTruncated(snapshot, "hostedCluster")
		return true
	}
	return false
}
