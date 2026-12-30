package reporting

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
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
	diagnosticLimit    = 100
	diagnosticMaxBytes = 512 * 1024
)

// The failure-diagnostics collectors in this package return one of these sentinels, so
// DiagnosticsStage can name the stage that stopped a snapshot without any caller reading
// an error's text. The messages are fixed, collector-neutral, and carry no API, cluster
// or filesystem detail.
var (
	errDiagnosticsScope         = errors.New("diagnostics require initialized clients and a resolved scope")
	errDiagnosticsSerialization = errors.New("diagnostics serialization failed")
	errDiagnosticsSizeLimit     = errors.New("diagnostics size limit exceeded")
	errDiagnosticsDirectory     = errors.New("diagnostics directory unavailable")
	errDiagnosticsFile          = errors.New("diagnostics file unavailable")
	errDiagnosticsWrite         = errors.New("diagnostics write failed")
)

// The stages DiagnosticsStage can report. The set is closed: an unrecognized error is
// reported as stageUnknown rather than described.
const (
	stageScopeUnavailable     = "scope-unavailable"
	stageSerializationFailed  = "serialization-failed"
	stageSizeLimitExceeded    = "size-limit-exceeded"
	stageDirectoryUnavailable = "artifact-directory-unavailable"
	stageFileUnavailable      = "artifact-file-unavailable"
	stageWriteFailed          = "artifact-write-failed"
	stageUnknown              = "unknown"
)

// DiagnosticsStage names the collection stage a WriteMCFailureDiagnostics error stopped
// at, so a failed spec can report why no snapshot exists. The result always comes from
// the allowlist above; the error's own text is never used. A nil error reports no stage.
func DiagnosticsStage(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, errDiagnosticsScope):
		return stageScopeUnavailable
	case errors.Is(err, errDiagnosticsSerialization):
		return stageSerializationFailed
	case errors.Is(err, errDiagnosticsSizeLimit):
		return stageSizeLimitExceeded
	case errors.Is(err, errDiagnosticsDirectory):
		return stageDirectoryUnavailable
	case errors.Is(err, errDiagnosticsFile):
		return stageFileUnavailable
	case errors.Is(err, errDiagnosticsWrite):
		return stageWriteFailed
	default:
		return stageUnknown
	}
}

type MCNamespaces struct {
	HCPNamespace string
	HCNamespace  string
	ClusterName  string
}

type rolloutIdentity struct {
	Name       string      `json:"name"`
	Namespace  string      `json:"namespace"`
	UID        string      `json:"uid"`
	Generation int64       `json:"generation"`
	Created    metav1.Time `json:"created"`
}

type healthCondition struct {
	Type               string `json:"type"`
	Status             string `json:"status"`
	ObservedGeneration int64  `json:"observedGeneration,omitempty"`
	LastTransitionTime string `json:"lastTransitionTime,omitempty"`
}

type rolloutSnapshot struct {
	rolloutIdentity
	Revision           int64             `json:"revision,omitempty"`
	OwnerName          string            `json:"ownerName,omitempty"`
	OwnerUID           string            `json:"ownerUID,omitempty"`
	Desired            *int32            `json:"desired,omitempty"`
	Replicas           int32             `json:"replicas"`
	Ready              int32             `json:"ready"`
	Available          int32             `json:"available"`
	Updated            int32             `json:"updated,omitempty"`
	Unavailable        int32             `json:"unavailable,omitempty"`
	ObservedGeneration int64             `json:"observedGeneration,omitempty"`
	Conditions         []healthCondition `json:"conditions,omitempty"`
}

type podSnapshot struct {
	rolloutIdentity
	OwnerName  string            `json:"ownerName,omitempty"`
	OwnerUID   string            `json:"ownerUID,omitempty"`
	Phase      string            `json:"phase"`
	Conditions []healthCondition `json:"conditions,omitempty"`
	Restarts   int64             `json:"restarts"`
}

type mcSnapshot struct {
	CapturedAt    time.Time         `json:"capturedAt"`
	Deployments   []rolloutSnapshot `json:"deployments"`
	ReplicaSets   []rolloutSnapshot `json:"replicaSets"`
	Pods          []podSnapshot     `json:"pods"`
	HostedCluster *rolloutIdentity  `json:"hostedCluster,omitempty"`
	HCConditions  []healthCondition `json:"hostedClusterConditions,omitempty"`
	ReadStatus    map[string]string `json:"readStatus"`
}

func diagnosticIdentity(meta metav1.ObjectMeta) rolloutIdentity {
	return rolloutIdentity{Name: boundedIdentity(meta.Name), Namespace: boundedIdentity(meta.Namespace), UID: boundedIdentity(string(meta.UID)), Generation: meta.Generation, Created: meta.CreationTimestamp}
}

func boundedIdentity(value string) string {
	if len(value) > 253 {
		return value[:253]
	}
	return value
}

func numericRevision(value string) int64 {
	if value == "" || len(value) > 19 {
		return 0
	}
	for _, digit := range value {
		if digit < '0' || digit > '9' {
			return 0
		}
	}
	revision, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return 0
	}
	return revision
}

func rolloutOwner(meta metav1.ObjectMeta, kind string) (string, string) {
	for _, owner := range meta.OwnerReferences {
		if owner.Kind == kind && owner.Controller != nil && *owner.Controller {
			return boundedIdentity(owner.Name), boundedIdentity(string(owner.UID))
		}
	}
	return "", ""
}

// mcDiagnosticConditions is the condition allowlist WriteMCFailureDiagnostics publishes.
var mcDiagnosticConditions = map[string]bool{
	"Available": true, "Degraded": true, "Progressing": true, "ReplicaFailure": true,
	"Ready": true, "ContainersReady": true, "Initialized": true, "PodScheduled": true,
}

// safeCondition projects one condition. A type outside the caller's allowlist, or a
// status outside the three Kubernetes condition statuses, is dropped rather than
// described, and a transition time that is not RFC3339 is omitted.
func safeCondition(allowed map[string]bool, kind, status string, generation int64, transition string) (healthCondition, bool) {
	if !allowed[kind] {
		return healthCondition{}, false
	}
	if status != "True" && status != "False" && status != "Unknown" {
		return healthCondition{}, false
	}
	if _, err := time.Parse(time.RFC3339, transition); err != nil {
		transition = ""
	}
	return healthCondition{Type: kind, Status: status, ObservedGeneration: generation, LastTransitionTime: transition}, true
}

// diagnosticPodPhase keeps an unexpected phase out of the artifact.
func diagnosticPodPhase(phase corev1.PodPhase) string {
	switch phase {
	case corev1.PodPending, corev1.PodRunning, corev1.PodSucceeded, corev1.PodFailed, corev1.PodUnknown:
		return string(phase)
	default:
		return "Unknown"
	}
}

// writeDiagnosticArtifact writes output as a new snapshot file under the given
// subdirectory of ARTIFACT_DIR, which is the path CI already publishes.
func writeDiagnosticArtifact(subdirectory string, output []byte) error {
	directory := os.Getenv("ARTIFACT_DIR")
	if directory == "" {
		directory = "/tmp"
	}
	directory = filepath.Join(directory, subdirectory)
	if err := os.MkdirAll(directory, 0755); err != nil {
		return errDiagnosticsDirectory
	}
	file, err := os.CreateTemp(directory, "snapshot-*.json")
	if err != nil {
		return errDiagnosticsFile
	}
	return writeDiagnosticFile(file, output)
}

func readStatus(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled), apierrors.IsTimeout(err), apierrors.IsServerTimeout(err):
		return "timeout"
	case apierrors.IsForbidden(err), apierrors.IsUnauthorized(err):
		return "access-denied"
	default:
		return "read-failed"
	}
}

func WriteMCFailureDiagnostics(ctx context.Context, client kubernetes.Interface, dynamicClient dynamic.Interface, namespaces MCNamespaces) error {
	if client == nil || dynamicClient == nil || namespaces.HCPNamespace == "" || namespaces.HCNamespace == "" || namespaces.ClusterName == "" {
		return errDiagnosticsScope
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	snapshot := mcSnapshot{CapturedAt: time.Now().UTC(), ReadStatus: make(map[string]string)}
	options := metav1.ListOptions{Limit: diagnosticLimit}
	read := func(resource string, collect func(context.Context) (bool, error)) {
		requestCtx, requestCancel := context.WithTimeout(ctx, 3*time.Second)
		defer requestCancel()
		truncated, err := collect(requestCtx)
		if err != nil {
			snapshot.ReadStatus[resource] = readStatus(err)
		} else if truncated {
			snapshot.ReadStatus[resource] = "truncated"
		} else {
			snapshot.ReadStatus[resource] = "complete"
		}
	}
	read("deployments", func(requestCtx context.Context) (bool, error) {
		list, err := client.AppsV1().Deployments(namespaces.HCPNamespace).List(requestCtx, options)
		if err != nil {
			return false, err
		}
		truncated := list.Continue != "" || len(list.Items) > diagnosticLimit
		for _, deployment := range list.Items[:min(len(list.Items), diagnosticLimit)] {
			truncated = truncated || len(deployment.Status.Conditions) > 16
			revision := numericRevision(deployment.Annotations["deployment.kubernetes.io/revision"])
			item := rolloutSnapshot{rolloutIdentity: diagnosticIdentity(deployment.ObjectMeta), Revision: revision, Desired: deployment.Spec.Replicas, Replicas: deployment.Status.Replicas, Ready: deployment.Status.ReadyReplicas, Available: deployment.Status.AvailableReplicas, Updated: deployment.Status.UpdatedReplicas, Unavailable: deployment.Status.UnavailableReplicas, ObservedGeneration: deployment.Status.ObservedGeneration}
			for _, condition := range deployment.Status.Conditions[:min(len(deployment.Status.Conditions), 16)] {
				if safe, ok := safeCondition(mcDiagnosticConditions, string(condition.Type), string(condition.Status), 0, condition.LastTransitionTime.Format(time.RFC3339)); ok {
					item.Conditions = append(item.Conditions, safe)
				}
			}
			snapshot.Deployments = append(snapshot.Deployments, item)
		}
		return truncated, nil
	})
	read("replicaSets", func(requestCtx context.Context) (bool, error) {
		list, err := client.AppsV1().ReplicaSets(namespaces.HCPNamespace).List(requestCtx, options)
		if err != nil {
			return false, err
		}
		for _, replicaSet := range list.Items[:min(len(list.Items), diagnosticLimit)] {
			revision := numericRevision(replicaSet.Annotations["deployment.kubernetes.io/revision"])
			ownerName, ownerUID := rolloutOwner(replicaSet.ObjectMeta, "Deployment")
			snapshot.ReplicaSets = append(snapshot.ReplicaSets, rolloutSnapshot{rolloutIdentity: diagnosticIdentity(replicaSet.ObjectMeta), Revision: revision, OwnerName: ownerName, OwnerUID: ownerUID, Desired: replicaSet.Spec.Replicas, Replicas: replicaSet.Status.Replicas, Ready: replicaSet.Status.ReadyReplicas, Available: replicaSet.Status.AvailableReplicas, ObservedGeneration: replicaSet.Status.ObservedGeneration})
		}
		return list.Continue != "" || len(list.Items) > diagnosticLimit, nil
	})
	read("pods", func(requestCtx context.Context) (bool, error) {
		list, err := client.CoreV1().Pods(namespaces.HCPNamespace).List(requestCtx, options)
		if err != nil {
			return false, err
		}
		truncated := list.Continue != "" || len(list.Items) > diagnosticLimit
		for _, pod := range list.Items[:min(len(list.Items), diagnosticLimit)] {
			truncated = truncated || len(pod.Status.Conditions) > 16 || len(pod.Status.ContainerStatuses) > 32
			ownerName, ownerUID := rolloutOwner(pod.ObjectMeta, "ReplicaSet")
			item := podSnapshot{rolloutIdentity: diagnosticIdentity(pod.ObjectMeta), OwnerName: ownerName, OwnerUID: ownerUID, Phase: diagnosticPodPhase(pod.Status.Phase)}
			for _, condition := range pod.Status.Conditions[:min(len(pod.Status.Conditions), 16)] {
				if safe, ok := safeCondition(mcDiagnosticConditions, string(condition.Type), string(condition.Status), condition.ObservedGeneration, condition.LastTransitionTime.Format(time.RFC3339)); ok {
					item.Conditions = append(item.Conditions, safe)
				}
			}
			for _, container := range pod.Status.ContainerStatuses[:min(len(pod.Status.ContainerStatuses), 32)] {
				item.Restarts += int64(container.RestartCount)
			}
			snapshot.Pods = append(snapshot.Pods, item)
		}
		return truncated, nil
	})
	read("hostedCluster", func(requestCtx context.Context) (bool, error) {
		hostedCluster, err := dynamicClient.Resource(schema.GroupVersionResource{Group: "hypershift.openshift.io", Version: "v1beta1", Resource: "hostedclusters"}).Namespace(namespaces.HCNamespace).Get(requestCtx, namespaces.ClusterName, metav1.GetOptions{})
		if err != nil {
			return false, err
		}
		identity := diagnosticIdentity(metav1.ObjectMeta{Name: hostedCluster.GetName(), Namespace: hostedCluster.GetNamespace(), UID: hostedCluster.GetUID(), Generation: hostedCluster.GetGeneration(), CreationTimestamp: hostedCluster.GetCreationTimestamp()})
		snapshot.HostedCluster = &identity
		rawConditions, _, err := unstructured.NestedFieldNoCopy(hostedCluster.Object, "status", "conditions")
		if err != nil {
			return false, errors.New("invalid conditions")
		}
		conditions, ok := rawConditions.([]interface{})
		if rawConditions != nil && !ok {
			return false, errors.New("invalid conditions")
		}
		seen := make(map[string]bool)
		for _, raw := range conditions[:min(len(conditions), diagnosticLimit)] {
			condition, ok := raw.(map[string]interface{})
			if !ok {
				continue
			}
			kind, _, _ := unstructured.NestedString(condition, "type")
			status, _, _ := unstructured.NestedString(condition, "status")
			generation, _, _ := unstructured.NestedInt64(condition, "observedGeneration")
			transition, _, _ := unstructured.NestedString(condition, "lastTransitionTime")
			if safe, ok := safeCondition(mcDiagnosticConditions, kind, status, generation, transition); ok && !seen[kind] {
				snapshot.HCConditions = append(snapshot.HCConditions, safe)
				seen[kind] = true
			}
		}
		return len(conditions) > diagnosticLimit, nil
	})
	output, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		return errDiagnosticsSerialization
	}
	for len(output)+1 > diagnosticMaxBytes {
		switch {
		case len(snapshot.Pods) > 0:
			snapshot.Pods = snapshot.Pods[:len(snapshot.Pods)-1]
			snapshot.ReadStatus["pods"] = "truncated"
		case len(snapshot.ReplicaSets) > 0:
			snapshot.ReplicaSets = snapshot.ReplicaSets[:len(snapshot.ReplicaSets)-1]
			snapshot.ReadStatus["replicaSets"] = "truncated"
		case len(snapshot.Deployments) > 0:
			snapshot.Deployments = snapshot.Deployments[:len(snapshot.Deployments)-1]
			snapshot.ReadStatus["deployments"] = "truncated"
		default:
			return errDiagnosticsSizeLimit
		}
		output, err = json.MarshalIndent(snapshot, "", "  ")
		if err != nil {
			return errDiagnosticsSerialization
		}
	}
	return writeDiagnosticArtifact("mc-failure-diagnostics", output)
}

func writeDiagnosticFile(file *os.File, output []byte) error {
	_, writeErr := file.Write(append(output, '\n'))
	modeErr := file.Chmod(0644)
	closeErr := file.Close()
	if writeErr != nil || modeErr != nil || closeErr != nil {
		_ = os.Remove(file.Name())
		return errDiagnosticsWrite
	}
	return nil
}
