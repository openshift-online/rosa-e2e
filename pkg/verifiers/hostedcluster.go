package verifiers

import (
	"context"
	"fmt"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
)

var (
	hostedClusterGVR = schema.GroupVersionResource{
		Group:    "hypershift.openshift.io",
		Version:  "v1beta1",
		Resource: "hostedclusters",
	}
	nodePoolGVR = schema.GroupVersionResource{
		Group:    "hypershift.openshift.io",
		Version:  "v1beta1",
		Resource: "nodepools",
	}
)

// VerifyHostedClusterHealthy verifies that a HostedCluster CR has Available=True and Degraded=False.
func VerifyHostedClusterHealthy(ctx context.Context, dynamicClient dynamic.Interface, namespace, name string) error {
	_, _, err := ObserveHostedClusterHealth(ctx, dynamicClient, namespace, name)
	return err
}

// ObserveHostedClusterHealth applies exactly the criteria and the single read of
// VerifyHostedClusterHealthy and additionally returns the HostedCluster the verdict was
// computed from, together with the time that read completed. It exists so a failed spec
// can report the conditions the assertion actually judged instead of re-reading the CR;
// it adds no retry, grace period or further request. The object is nil when the read
// failed, and callers must treat it as read-only.
func ObserveHostedClusterHealth(ctx context.Context, dynamicClient dynamic.Interface, namespace, name string) (*unstructured.Unstructured, time.Time, error) {
	hc, err := dynamicClient.Resource(hostedClusterGVR).Namespace(namespace).Get(ctx, name, metav1.GetOptions{})
	observedAt := time.Now().UTC()
	if err != nil {
		return nil, observedAt, fmt.Errorf("getting HostedCluster %s/%s: %w", namespace, name, err)
	}

	return hc, observedAt, verifyConditions(hc, "HostedCluster", namespace, name)
}

// VerifyNodePoolHealthy verifies that all NodePool CRs in a namespace are healthy.
// NodePools use Ready and AllNodesHealthy conditions (not Available/Degraded like HostedClusters).
func VerifyNodePoolHealthy(ctx context.Context, dynamicClient dynamic.Interface, namespace, _ string) error {
	list, err := dynamicClient.Resource(nodePoolGVR).Namespace(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return fmt.Errorf("listing NodePools in %s: %w", namespace, err)
	}

	if len(list.Items) == 0 {
		return fmt.Errorf("no NodePools found in namespace %s", namespace)
	}

	var unhealthy []string
	for _, np := range list.Items {
		name := np.GetName()
		conditions, found, err := getConditions(np.Object)
		if err != nil || !found {
			unhealthy = append(unhealthy, fmt.Sprintf("NodePool %s/%s: no conditions found", namespace, name))
			continue
		}

		ready := false
		nodesHealthy := false
		var details []string

		for _, cond := range conditions {
			condType, _ := cond["type"].(string)
			condStatus, _ := cond["status"].(string)

			if condType == "Ready" {
				if condStatus == "True" {
					ready = true
				}
				details = append(details, fmt.Sprintf("Ready=%s", condStatus))
			}
			if condType == "AllNodesHealthy" {
				if condStatus == "True" {
					nodesHealthy = true
				}
				details = append(details, fmt.Sprintf("AllNodesHealthy=%s", condStatus))
			}
		}

		if !ready || !nodesHealthy {
			unhealthy = append(unhealthy, fmt.Sprintf("NodePool %s/%s: %v", namespace, name, details))
		}
	}

	if len(unhealthy) > 0 {
		return fmt.Errorf("%d unhealthy NodePools:\n%s", len(unhealthy), strings.Join(unhealthy, "\n"))
	}

	return nil
}

// VerifyNodePoolAutoScaling verifies that the NodePool CR for the given node
// pool has autoscaling configured with the expected min and max bounds.
// OCM node pool IDs map to NodePool CRs named <cluster-name>-<pool-id> (or the
// bare pool ID on some hypershift versions), so the CR is matched by name
// suffix. Accepts both the minSize/maxSize and min/max spec spellings used
// across hypershift versions.
func VerifyNodePoolAutoScaling(ctx context.Context, dynamicClient dynamic.Interface, namespace, nodePoolID string, minReplicas, maxReplicas int) error {
	list, err := dynamicClient.Resource(nodePoolGVR).Namespace(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return fmt.Errorf("listing NodePools in %s: %w", namespace, err)
	}

	var np *unstructured.Unstructured
	var names []string
	for i := range list.Items {
		name := list.Items[i].GetName()
		names = append(names, name)
		if name == nodePoolID || strings.HasSuffix(name, "-"+nodePoolID) {
			np = &list.Items[i]
			break
		}
	}
	if np == nil {
		return fmt.Errorf("no NodePool in %s matches pool ID %s (found: %s)",
			namespace, nodePoolID, strings.Join(names, ", "))
	}

	min, found, err := unstructured.NestedInt64(np.Object, "spec", "autoScaling", "minSize")
	if !found {
		min, found, err = unstructured.NestedInt64(np.Object, "spec", "autoScaling", "min")
	}
	if err != nil {
		return fmt.Errorf("reading autoScaling min of NodePool %s/%s: %w", namespace, np.GetName(), err)
	}
	if !found {
		return fmt.Errorf("NodePool %s/%s has no autoScaling in spec", namespace, np.GetName())
	}

	max, found, err := unstructured.NestedInt64(np.Object, "spec", "autoScaling", "maxSize")
	if !found {
		max, found, err = unstructured.NestedInt64(np.Object, "spec", "autoScaling", "max")
	}
	if err != nil {
		return fmt.Errorf("reading autoScaling max of NodePool %s/%s: %w", namespace, np.GetName(), err)
	}
	if !found {
		return fmt.Errorf("NodePool %s/%s has no autoScaling in spec", namespace, np.GetName())
	}

	if min != int64(minReplicas) || max != int64(maxReplicas) {
		return fmt.Errorf("NodePool %s/%s autoScaling bounds (min=%d, max=%d) do not match expected (min=%d, max=%d)",
			namespace, np.GetName(), min, max, minReplicas, maxReplicas)
	}

	return nil
}

func verifyConditions(obj *unstructured.Unstructured, kind, namespace, name string) error {
	conditions, found, err := unstructured.NestedSlice(obj.Object, "status", "conditions")
	if err != nil {
		return fmt.Errorf("extracting conditions from %s %s/%s: %w", kind, namespace, name, err)
	}
	if !found {
		return fmt.Errorf("%s %s/%s has no status conditions", kind, namespace, name)
	}

	var issues []string
	availableFound := false
	degradedFound := false

	for _, cond := range conditions {
		condMap, ok := cond.(map[string]interface{})
		if !ok {
			continue
		}

		condType, _ := condMap["type"].(string)
		condStatus, _ := condMap["status"].(string)
		condReason, _ := condMap["reason"].(string)
		condMessage, _ := condMap["message"].(string)

		if condType == "Available" {
			availableFound = true
			if condStatus != "True" {
				issues = append(issues, fmt.Sprintf("Available=%s (reason: %s, message: %s)",
					condStatus, condReason, condMessage))
			}
		}

		if condType == "Degraded" {
			degradedFound = true
			if condStatus != "False" {
				issues = append(issues, fmt.Sprintf("Degraded=%s (reason: %s, message: %s)",
					condStatus, condReason, condMessage))
			}
		}
	}

	if !availableFound {
		issues = append(issues, "Available condition not found")
	}
	if !degradedFound {
		issues = append(issues, "Degraded condition not found")
	}

	if len(issues) > 0 {
		return fmt.Errorf("%s %s/%s is not healthy:\n%s",
			kind, namespace, name, strings.Join(issues, "\n"))
	}

	return nil
}
