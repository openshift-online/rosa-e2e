package reporting

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
)

// The HostedCluster health assertion fails with the conditions it read and nothing else, so a
// failed run says that the control plane is unavailable without saying what the management
// cluster looked like at that moment. This file rebuilds that context for the failure message.
//
// What it emits is deliberately narrow: counters, enumerated states and timestamps. Names,
// namespaces, UIDs, images, labels, node references and every free-form field (condition and
// event messages, container state messages, API error strings) are never read into the snapshot,
// so the output cannot identify a cluster, a tenant or a host. Event type is kept only when it is
// Normal or Warning, condition types and all reasons are kept only when they match
// diagnosticIdentifier, and every other value, including an unexpected condition status or pod
// phase, becomes diagnosticUnavailable.
//
// Collection is best-effort and advisory. Every sub-query is bounded by its own timeout, failures
// are recorded as a readStatus marker rather than an error, and the result is a string that only
// annotates an assertion that has already decided its verdict.
const (
	hcDiagnosticsTotalTimeout   = 8 * time.Second
	hcDiagnosticsRequestTimeout = 2 * time.Second

	// hcDiagnosticsComponent is the control plane Deployment this snapshot describes. It is a
	// fixed component name compiled into the suite, never a value read from a cluster.
	hcDiagnosticsComponent = "openshift-apiserver"

	hcDiagnosticsMaxConditions = 32
	hcDiagnosticsMaxPods       = 32
	hcDiagnosticsMaxEvents     = 32

	// hcConditionAvailable and hcConditionDegraded are the two conditions the health assertion
	// judges. They are ordered ahead of the condition cap so that the snapshot explaining a
	// verdict always carries the conditions that produced it.
	hcConditionAvailable = "Available"
	hcConditionDegraded  = "Degraded"

	// hcDiagnosticsEventScanLimit bounds the single namespace-wide event list. The component
	// filter is applied to the result, and an HCP namespace runs tens of deployments, so a
	// budget of diagnosticLimit would often be spent entirely on other components and leave
	// this section empty. Events expire, so the list stays small in practice.
	hcDiagnosticsEventScanLimit = 500

	hcDiagnosticsHeader = "HostedCluster failure diagnostics (sanitized, best-effort, advisory only):"

	// Markers recorded in readStatus for a sub-query that produced no data. They are constants in
	// this file: an API error is classified into one of them and its text is never emitted.
	hcDiagnosticsClientUnavailable   = "client-unavailable"
	hcDiagnosticsInputUnavailable    = "input-unavailable"
	hcDiagnosticsSelectorUnavailable = "selector-unavailable"
)

var (
	hostedClusterGVR = schema.GroupVersionResource{Group: "hypershift.openshift.io", Version: "v1beta1", Resource: "hostedclusters"}

	// errInvalidConditions keeps a malformed status out of the snapshot without emitting what it
	// contained.
	errInvalidConditions = errors.New("invalid conditions")
)

type hcDiagnosticCondition struct {
	Type               string `json:"type"`
	Status             string `json:"status"`
	Reason             string `json:"reason"`
	LastProbeTime      string `json:"lastProbeTime,omitempty"`
	LastTransitionTime string `json:"lastTransitionTime,omitempty"`
}

type hcDiagnosticDeploymentCondition struct {
	Type               string `json:"type"`
	Status             string `json:"status"`
	Reason             string `json:"reason"`
	LastUpdateTime     string `json:"lastUpdateTime,omitempty"`
	LastTransitionTime string `json:"lastTransitionTime,omitempty"`
}

type hcDiagnosticDeployment struct {
	DesiredReplicas     *int32                            `json:"desiredReplicas,omitempty"`
	Replicas            int32                             `json:"replicas"`
	ReadyReplicas       int32                             `json:"readyReplicas"`
	AvailableReplicas   int32                             `json:"availableReplicas"`
	UpdatedReplicas     int32                             `json:"updatedReplicas"`
	UnavailableReplicas int32                             `json:"unavailableReplicas"`
	Conditions          []hcDiagnosticDeploymentCondition `json:"conditions,omitempty"`
}

type hcDiagnosticPod struct {
	Phase           string `json:"phase"`
	ContainersTotal int32  `json:"containersTotal"`
	ContainersReady int32  `json:"containersReady"`
	Restarts        int32  `json:"restarts"`
}

type hcDiagnosticEvent struct {
	Type          string `json:"type"`
	Reason        string `json:"reason"`
	Count         int32  `json:"count"`
	FirstObserved string `json:"firstObserved,omitempty"`
	LastObserved  string `json:"lastObserved,omitempty"`
}

type hostedClusterDiagnostics struct {
	CapturedAt              time.Time               `json:"capturedAt"`
	HostedClusterConditions []hcDiagnosticCondition `json:"hostedClusterConditions,omitempty"`
	ComponentDeployment     *hcDiagnosticDeployment `json:"openshiftAPIServerDeployment,omitempty"`
	ComponentPods           []hcDiagnosticPod       `json:"openshiftAPIServerPods,omitempty"`
	ComponentEvents         []hcDiagnosticEvent     `json:"openshiftAPIServerEvents,omitempty"`
	ReadStatus              map[string]string       `json:"readStatus"`
}

// diagnosticRead records the outcome of one bounded sub-query under its resource key. The
// collectors below report through it instead of returning errors.
type diagnosticRead func(resource string, collect func(context.Context) (bool, error))

// eventKey aggregates occurrences of the same event class across the Deployment, its ReplicaSets
// and its pods. The involved object is intentionally not part of the key: keeping it would let the
// number of distinct keys carry per-pod identity back into the output.
type eventKey struct {
	eventType string
	reason    string
}

type eventAggregate struct {
	key           eventKey
	count         int32
	firstObserved metav1.Time
	lastObserved  metav1.Time
}

// diagnosticIdentifierOrUnavailable emits a value only when it has the shape of a machine
// identifier. A reason carrying free-form text is replaced by the marker.
func diagnosticIdentifierOrUnavailable(value string) string {
	return orUnavailable(safeIdentifier(value))
}

func diagnosticConditionStatus(value string) string {
	switch value {
	case string(corev1.ConditionTrue), string(corev1.ConditionFalse), string(corev1.ConditionUnknown):
		return value
	}
	return diagnosticUnavailable
}

// diagnosticTimestamp renders a timestamp as UTC RFC3339. An unset timestamp is omitted; a set but
// unparseable one is reported as the marker so it is not mistaken for absent.
func diagnosticTimestamp(value metav1.Time) string {
	if value.IsZero() {
		return ""
	}
	return value.UTC().Format(time.RFC3339)
}

func diagnosticTimestampString(value string) string {
	if value == "" {
		return ""
	}
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return diagnosticUnavailable
	}
	return parsed.UTC().Format(time.RFC3339)
}

func diagnosticPodPhase(phase corev1.PodPhase) string {
	switch phase {
	case corev1.PodPending, corev1.PodRunning, corev1.PodSucceeded, corev1.PodFailed, corev1.PodUnknown:
		return string(phase)
	}
	return diagnosticUnavailable
}

// eventFirstObserved mirrors eventOccurrence for the earliest observation: events recorded through
// events.k8s.io leave the legacy firstTimestamp empty and carry the time in eventTime. The series
// holds the latest observation only, so there is nothing else to fall back to and an event without
// either field reports no first observation rather than a wrong one.
func eventFirstObserved(event *corev1.Event) metav1.Time {
	observed := event.FirstTimestamp
	if observed.IsZero() && !event.EventTime.IsZero() {
		observed = metav1.NewTime(event.EventTime.Time)
	}
	return observed
}

// diagnosticsContext detaches collection from the caller's deadline. The snapshot documents a
// failure that may itself be a timeout or a cancelled spec, so inheriting that context would
// reliably produce an empty snapshot in the case it exists for.
func diagnosticsContext(ctx context.Context, totalTimeout time.Duration) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithTimeout(context.WithoutCancel(ctx), totalTimeout)
}

// DescribeHostedClusterFailure returns a sanitized snapshot of the HostedCluster conditions and of
// the openshift-apiserver Deployment, its pods and its events on the management cluster. It is
// intended as the deferred description of the HostedCluster health assertion, so it is only
// evaluated when that assertion has already failed and it never reports an error of its own: a
// sub-query that cannot be answered leaves a marker in readStatus.
//
// Gomega evaluates this inside the failing assertion, so a panic here would replace the verdict
// with a stack trace. The recover keeps that last failure mode out of the spec output, and the
// recovered value is discarded rather than reported because it may carry server text.
func DescribeHostedClusterFailure(ctx context.Context, client kubernetes.Interface, dynamicClient dynamic.Interface, namespaces MCNamespaces) (description string) {
	defer func() {
		if recovered := recover(); recovered != nil {
			description = hcDiagnosticsHeader + " " + diagnosticUnavailable
		}
	}()

	ctx, cancel := diagnosticsContext(ctx, hcDiagnosticsTotalTimeout)
	defer cancel()

	snapshot := hostedClusterDiagnostics{CapturedAt: time.Now().UTC(), ReadStatus: make(map[string]string)}
	read := func(resource string, collect func(context.Context) (bool, error)) {
		requestCtx, requestCancel := context.WithTimeout(ctx, hcDiagnosticsRequestTimeout)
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

	snapshot.collectHostedClusterConditions(read, dynamicClient, namespaces)
	selector, deploymentUID := snapshot.collectComponentDeployment(read, client, namespaces)
	replicaSets := snapshot.collectComponentReplicaSets(read, client, namespaces, selector, deploymentUID)
	pods := snapshot.collectComponentPods(read, client, namespaces, selector)
	snapshot.collectComponentEvents(read, client, namespaces, replicaSets, pods)

	output, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		return hcDiagnosticsHeader + " " + diagnosticUnavailable
	}
	return hcDiagnosticsHeader + "\n" + string(output)
}

func (snapshot *hostedClusterDiagnostics) collectHostedClusterConditions(read diagnosticRead, dynamicClient dynamic.Interface, namespaces MCNamespaces) {
	const resource = "hostedClusterConditions"
	switch {
	case dynamicClient == nil:
		snapshot.ReadStatus[resource] = hcDiagnosticsClientUnavailable
		return
	case namespaces.HCNamespace == "" || namespaces.ClusterName == "":
		snapshot.ReadStatus[resource] = hcDiagnosticsInputUnavailable
		return
	}
	read(resource, func(ctx context.Context) (bool, error) {
		hostedCluster, err := dynamicClient.Resource(hostedClusterGVR).Namespace(namespaces.HCNamespace).Get(ctx, namespaces.ClusterName, metav1.GetOptions{})
		if err != nil {
			return false, err
		}
		raw, _, err := unstructured.NestedFieldNoCopy(hostedCluster.Object, "status", "conditions")
		if err != nil {
			return false, errInvalidConditions
		}
		conditions, ok := raw.([]interface{})
		if raw != nil && !ok {
			return false, errInvalidConditions
		}
		items := make([]hcDiagnosticCondition, 0, min(len(conditions), diagnosticLimit))
		for _, item := range conditions[:min(len(conditions), diagnosticLimit)] {
			condition, ok := item.(map[string]interface{})
			if !ok {
				continue
			}
			conditionType, _, _ := unstructured.NestedString(condition, "type")
			status, _, _ := unstructured.NestedString(condition, "status")
			reason, _, _ := unstructured.NestedString(condition, "reason")
			probe, _, _ := unstructured.NestedString(condition, "lastProbeTime")
			transition, _, _ := unstructured.NestedString(condition, "lastTransitionTime")
			items = append(items, hcDiagnosticCondition{
				Type:               diagnosticIdentifierOrUnavailable(conditionType),
				Status:             diagnosticConditionStatus(status),
				Reason:             diagnosticIdentifierOrUnavailable(reason),
				LastProbeTime:      diagnosticTimestampString(probe),
				LastTransitionTime: diagnosticTimestampString(transition),
			})
		}
		slices.SortStableFunc(items, func(left, right hcDiagnosticCondition) int {
			return cmp.Or(
				cmp.Compare(hcConditionPriority(left.Type), hcConditionPriority(right.Type)),
				cmp.Compare(left.Type, right.Type),
			)
		})
		snapshot.HostedClusterConditions = items[:min(len(items), hcDiagnosticsMaxConditions)]
		return len(conditions) > diagnosticLimit || len(items) > hcDiagnosticsMaxConditions, nil
	})
}

// hcConditionPriority orders the conditions so that the cap keeps the verdict's own: a
// HostedCluster reports on the order of thirty conditions, so truncating in the order the API
// returned them could drop Available and Degraded from the snapshot that explains a verdict
// reached from exactly those two.
func hcConditionPriority(conditionType string) int {
	switch conditionType {
	case hcConditionAvailable:
		return 0
	case hcConditionDegraded:
		return 1
	default:
		return 2
	}
}

// collectComponentDeployment records the component replica counts and conditions and returns the
// pod selector and UID the dependent sub-queries need. Neither is ever emitted.
func (snapshot *hostedClusterDiagnostics) collectComponentDeployment(read diagnosticRead, client kubernetes.Interface, namespaces MCNamespaces) (labels.Selector, types.UID) {
	const resource = "componentDeployment"
	switch {
	case client == nil:
		snapshot.ReadStatus[resource] = hcDiagnosticsClientUnavailable
		return nil, ""
	case namespaces.HCPNamespace == "":
		snapshot.ReadStatus[resource] = hcDiagnosticsInputUnavailable
		return nil, ""
	}
	var selector labels.Selector
	var uid types.UID
	read(resource, func(ctx context.Context) (bool, error) {
		deployment, err := client.AppsV1().Deployments(namespaces.HCPNamespace).Get(ctx, hcDiagnosticsComponent, metav1.GetOptions{})
		if err != nil {
			return false, err
		}
		uid = deployment.UID
		// LabelSelectorAsSelector maps a nil selector to labels.Nothing(), whose Empty() is false
		// but whose String() is the match-everything list option, so the string is what has to be
		// checked: an unselective query would report unrelated pods as this component's.
		if parsed, err := metav1.LabelSelectorAsSelector(deployment.Spec.Selector); err == nil && parsed.String() != "" {
			selector = parsed
		}
		item := hcDiagnosticDeployment{
			DesiredReplicas:     deployment.Spec.Replicas,
			Replicas:            deployment.Status.Replicas,
			ReadyReplicas:       deployment.Status.ReadyReplicas,
			AvailableReplicas:   deployment.Status.AvailableReplicas,
			UpdatedReplicas:     deployment.Status.UpdatedReplicas,
			UnavailableReplicas: deployment.Status.UnavailableReplicas,
		}
		conditions := deployment.Status.Conditions
		for _, condition := range conditions[:min(len(conditions), hcDiagnosticsMaxConditions)] {
			item.Conditions = append(item.Conditions, hcDiagnosticDeploymentCondition{
				Type:               diagnosticIdentifierOrUnavailable(string(condition.Type)),
				Status:             diagnosticConditionStatus(string(condition.Status)),
				Reason:             diagnosticIdentifierOrUnavailable(condition.Reason),
				LastUpdateTime:     diagnosticTimestamp(condition.LastUpdateTime),
				LastTransitionTime: diagnosticTimestamp(condition.LastTransitionTime),
			})
		}
		snapshot.ComponentDeployment = &item
		return len(conditions) > hcDiagnosticsMaxConditions, nil
	})
	return selector, uid
}

// collectComponentReplicaSets returns the names of the ReplicaSets owned by the component
// Deployment. They are only used to decide which events belong to the component.
func (snapshot *hostedClusterDiagnostics) collectComponentReplicaSets(read diagnosticRead, client kubernetes.Interface, namespaces MCNamespaces, selector labels.Selector, deploymentUID types.UID) map[string]bool {
	const resource = "componentReplicaSets"
	names := make(map[string]bool)
	switch {
	case client == nil:
		snapshot.ReadStatus[resource] = hcDiagnosticsClientUnavailable
		return names
	case namespaces.HCPNamespace == "":
		snapshot.ReadStatus[resource] = hcDiagnosticsInputUnavailable
		return names
	case selector == nil || deploymentUID == "":
		snapshot.ReadStatus[resource] = hcDiagnosticsSelectorUnavailable
		return names
	}
	read(resource, func(ctx context.Context) (bool, error) {
		list, err := client.AppsV1().ReplicaSets(namespaces.HCPNamespace).List(ctx, metav1.ListOptions{LabelSelector: selector.String(), Limit: diagnosticLimit})
		if err != nil {
			return false, err
		}
		for _, replicaSet := range list.Items[:min(len(list.Items), diagnosticLimit)] {
			if _, ownerUID := rolloutOwner(replicaSet.ObjectMeta, "Deployment"); ownerUID == string(deploymentUID) {
				names[replicaSet.Name] = true
			}
		}
		return list.Continue != "" || len(list.Items) > diagnosticLimit, nil
	})
	return names
}

// collectComponentPods records the phase and the per-pod container aggregates of the pods the
// component Deployment selects, and returns their names for event filtering. Entries are sorted by
// their reported values so the output carries no residue of the listing order.
func (snapshot *hostedClusterDiagnostics) collectComponentPods(read diagnosticRead, client kubernetes.Interface, namespaces MCNamespaces, selector labels.Selector) map[string]bool {
	const resource = "componentPods"
	names := make(map[string]bool)
	switch {
	case client == nil:
		snapshot.ReadStatus[resource] = hcDiagnosticsClientUnavailable
		return names
	case namespaces.HCPNamespace == "":
		snapshot.ReadStatus[resource] = hcDiagnosticsInputUnavailable
		return names
	case selector == nil:
		snapshot.ReadStatus[resource] = hcDiagnosticsSelectorUnavailable
		return names
	}
	read(resource, func(ctx context.Context) (bool, error) {
		list, err := client.CoreV1().Pods(namespaces.HCPNamespace).List(ctx, metav1.ListOptions{LabelSelector: selector.String(), Limit: diagnosticLimit})
		if err != nil {
			return false, err
		}
		truncated := list.Continue != "" || len(list.Items) > diagnosticLimit
		items := make([]hcDiagnosticPod, 0, min(len(list.Items), diagnosticLimit))
		for _, pod := range list.Items[:min(len(list.Items), diagnosticLimit)] {
			names[pod.Name] = true
			item := hcDiagnosticPod{Phase: diagnosticPodPhase(pod.Status.Phase)}
			// The denominator is the number of containers the pod declares, not the number the
			// kubelet has reported on. A pending pod, which is the shape this snapshot most often
			// has to explain, carries its containers in the spec while its status is still empty,
			// and counting statuses would report it as 0/0 ready. It is a count of a field of the
			// pod rather than a list this snapshot reads, so it is reported in full. Readiness and
			// restarts stay with what was actually reported, under the bound below, so a fully
			// reported pod keeps its counts.
			item.ContainersTotal = int32(len(pod.Spec.Containers))
			statuses := pod.Status.ContainerStatuses
			truncated = truncated || len(statuses) > diagnosticLimit
			for _, container := range statuses[:min(len(statuses), diagnosticLimit)] {
				if container.Ready {
					item.ContainersReady++
				}
				item.Restarts += container.RestartCount
			}
			items = append(items, item)
		}
		slices.SortFunc(items, func(left, right hcDiagnosticPod) int {
			return cmp.Or(
				cmp.Compare(left.Phase, right.Phase),
				cmp.Compare(left.ContainersReady, right.ContainersReady),
				cmp.Compare(left.ContainersTotal, right.ContainersTotal),
				cmp.Compare(left.Restarts, right.Restarts),
			)
		})
		snapshot.ComponentPods = items[:min(len(items), hcDiagnosticsMaxPods)]
		return truncated || len(items) > hcDiagnosticsMaxPods, nil
	})
	return names
}

// collectComponentEvents aggregates the events of the component Deployment, its ReplicaSets and its
// pods by type and reason. Event messages and involved object identities are never read.
func (snapshot *hostedClusterDiagnostics) collectComponentEvents(read diagnosticRead, client kubernetes.Interface, namespaces MCNamespaces, replicaSets, pods map[string]bool) {
	const resource = "componentEvents"
	switch {
	case client == nil:
		snapshot.ReadStatus[resource] = hcDiagnosticsClientUnavailable
		return
	case namespaces.HCPNamespace == "":
		snapshot.ReadStatus[resource] = hcDiagnosticsInputUnavailable
		return
	}
	read(resource, func(ctx context.Context) (bool, error) {
		list, err := client.CoreV1().Events(namespaces.HCPNamespace).List(ctx, metav1.ListOptions{Limit: hcDiagnosticsEventScanLimit})
		if err != nil {
			return false, err
		}
		aggregates := make(map[eventKey]*eventAggregate)
		scanned := list.Items[:min(len(list.Items), hcDiagnosticsEventScanLimit)]
		for index := range scanned {
			event := &scanned[index]
			if !componentEvent(event, replicaSets, pods) {
				continue
			}
			lastObserved, count := eventOccurrence(*event)
			key := eventKey{eventType: eventType(event.Type), reason: diagnosticIdentifierOrUnavailable(event.Reason)}
			aggregate, found := aggregates[key]
			if !found {
				aggregate = &eventAggregate{key: key}
				aggregates[key] = aggregate
			}
			aggregate.count += max(count, 1)
			if firstObserved := eventFirstObserved(event); !firstObserved.IsZero() && (aggregate.firstObserved.IsZero() || firstObserved.Before(&aggregate.firstObserved)) {
				aggregate.firstObserved = firstObserved
			}
			if !lastObserved.IsZero() && lastObserved.After(aggregate.lastObserved.Time) {
				aggregate.lastObserved = lastObserved
			}
		}
		items := make([]hcDiagnosticEvent, 0, len(aggregates))
		for _, aggregate := range aggregates {
			items = append(items, hcDiagnosticEvent{
				Type:          orUnavailable(aggregate.key.eventType),
				Reason:        aggregate.key.reason,
				Count:         aggregate.count,
				FirstObserved: diagnosticTimestamp(aggregate.firstObserved),
				LastObserved:  diagnosticTimestamp(aggregate.lastObserved),
			})
		}
		slices.SortFunc(items, func(left, right hcDiagnosticEvent) int {
			return cmp.Or(
				cmp.Compare(eventTypePriority(left.Type), eventTypePriority(right.Type)),
				cmp.Compare(left.Reason, right.Reason),
				cmp.Compare(left.Count, right.Count),
			)
		})
		snapshot.ComponentEvents = items[:min(len(items), hcDiagnosticsMaxEvents)]
		return list.Continue != "" || len(list.Items) > hcDiagnosticsEventScanLimit || len(items) > hcDiagnosticsMaxEvents, nil
	})
}

// eventTypePriority orders the event classes so that the cap keeps the informative ones: warnings
// first, then types the allowlist did not recognize, then normal events.
func eventTypePriority(value string) int {
	switch value {
	case corev1.EventTypeWarning:
		return 0
	case corev1.EventTypeNormal:
		return 2
	default:
		return 1
	}
}

func componentEvent(event *corev1.Event, replicaSets, pods map[string]bool) bool {
	switch event.InvolvedObject.Kind {
	case "Deployment":
		return event.InvolvedObject.Name == hcDiagnosticsComponent
	case "ReplicaSet":
		return replicaSets[event.InvolvedObject.Name]
	case "Pod":
		return pods[event.InvolvedObject.Name]
	}
	return false
}
