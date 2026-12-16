package verifiers

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
)

// VerifyACMHub verifies at least one MultiClusterHub CR exists and is Running.
func VerifyACMHub(ctx context.Context, dynamicClient dynamic.Interface) error {
	gvr := schema.GroupVersionResource{
		Group:    "operator.open-cluster-management.io",
		Version:  "v1",
		Resource: "multiclusterhubs",
	}

	list, err := dynamicClient.Resource(gvr).List(ctx, metav1.ListOptions{})
	if err != nil {
		return fmt.Errorf("listing multiclusterhubs: %w", err)
	}

	if len(list.Items) == 0 {
		return fmt.Errorf("no multiclusterhub CRs found")
	}

	// Check if at least one hub is running
	for _, hub := range list.Items {
		status, found, err := getNestedField(hub.Object, "status", "phase")
		if err != nil || !found {
			continue
		}
		if status == "Running" {
			return nil
		}
	}

	return fmt.Errorf("no multiclusterhub CR has status.phase = Running")
}

// VerifyCertManager verifies the cert-manager deployment is available.
func VerifyCertManager(ctx context.Context, client kubernetes.Interface) error {
	return verifyDeploymentInNamespace(ctx, client, "cert-manager", "cert-manager")
}

// VerifyHiveControllers verifies the hive-controllers deployment is available.
func VerifyHiveControllers(ctx context.Context, client kubernetes.Interface) error {
	return verifyDeploymentInNamespace(ctx, client, "hive", "hive-controllers")
}

// VerifyMCE verifies at least one MultiClusterEngine CR exists and is Available.
func VerifyMCE(ctx context.Context, dynamicClient dynamic.Interface) error {
	gvr := schema.GroupVersionResource{
		Group:    "multicluster.openshift.io",
		Version:  "v1",
		Resource: "multiclusterengines",
	}

	list, err := dynamicClient.Resource(gvr).List(ctx, metav1.ListOptions{})
	if err != nil {
		return fmt.Errorf("listing multiclusterengines: %w", err)
	}

	if len(list.Items) == 0 {
		return fmt.Errorf("no multiclusterengine CRs found")
	}

	// Check if at least one MCE is available
	for _, mce := range list.Items {
		status, found, err := getNestedField(mce.Object, "status", "phase")
		if err != nil || !found {
			continue
		}
		if status == "Available" {
			return nil
		}
	}

	return fmt.Errorf("no multiclusterengine CR has status.phase = Available")
}

// VerifySCManagementClusterRegistration checks that the assigned MC is joined and available on the SC.
func VerifySCManagementClusterRegistration(ctx context.Context, client dynamic.Interface, mcName string) error {
	managedClusters := schema.GroupVersionResource{Group: "cluster.open-cluster-management.io", Version: "v1", Resource: "managedclusters"}
	cluster, err := client.Resource(managedClusters).Get(ctx, mcName, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("getting ManagedCluster %s: %w", mcName, err)
	}
	for _, conditionType := range []string{"ManagedClusterJoined", "ManagedClusterConditionAvailable"} {
		if err := checkSCCondition(cluster, conditionType, "True", true); err != nil {
			return err
		}
	}
	return nil
}

// VerifySCManifestWork checks that the SC delivered the HostedCluster manifest to its assigned MC.
func VerifySCManifestWork(ctx context.Context, client dynamic.Interface, mcName, clusterID string) error {
	works := schema.GroupVersionResource{Group: "work.open-cluster-management.io", Version: "v1", Resource: "manifestworks"}
	list, err := client.Resource(works).Namespace(mcName).List(ctx, metav1.ListOptions{
		LabelSelector: labels.Set{"api.openshift.com/id": clusterID}.AsSelector().String(),
	})
	if err != nil {
		return fmt.Errorf("listing ManifestWorks for HCP %s in %s: %w", clusterID, mcName, err)
	}

	foundHostedCluster := false
	for i := range list.Items {
		work := &list.Items[i]
		if work.GetDeletionTimestamp() != nil {
			continue
		}
		manifests, _, err := unstructured.NestedSlice(work.Object, "spec", "workload", "manifests")
		if err != nil {
			return fmt.Errorf("reading manifests from ManifestWork %s/%s: %w", mcName, work.GetName(), err)
		}
		if !slices.ContainsFunc(manifests, func(raw any) bool {
			manifest, _ := raw.(map[string]any)
			apiVersion, _ := manifest["apiVersion"].(string)
			return manifest["kind"] == "HostedCluster" && strings.HasPrefix(apiVersion, "hypershift.openshift.io/")
		}) {
			continue
		}

		foundHostedCluster = true
		if err := checkSCCondition(work, "Applied", "True", true); err != nil {
			return err
		}
		if err := checkSCCondition(work, "Available", "True", false); err != nil {
			return err
		}
	}
	if !foundHostedCluster {
		return fmt.Errorf("no active ManifestWork in %s delivers a HostedCluster for HCP %s", mcName, clusterID)
	}
	return nil
}

// VerifySCIngressCertificate checks the SC-issued default ingress certificate for the hosted cluster.
func VerifySCIngressCertificate(ctx context.Context, client dynamic.Interface, clusterID string) error {
	const namespace = "openshift-acm-policies"
	certificates := schema.GroupVersionResource{Group: "cert-manager.io", Version: "v1", Resource: "certificates"}
	cert, err := client.Resource(certificates).Namespace(namespace).Get(ctx, clusterID, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("getting ingress Certificate %s/%s: %w", namespace, clusterID, err)
	}
	if err := checkSCCondition(cert, "Ready", "True", true); err != nil {
		return err
	}

	notAfter, _, err := unstructured.NestedString(cert.Object, "status", "notAfter")
	if err != nil {
		return fmt.Errorf("reading ingress Certificate %s/%s expiry: %w", namespace, clusterID, err)
	}
	expires, err := time.Parse(time.RFC3339, notAfter)
	if err != nil {
		return fmt.Errorf("ingress Certificate %s/%s has no valid expiry timestamp: %w", namespace, clusterID, err)
	}
	if !time.Now().Before(expires) {
		return fmt.Errorf("ingress Certificate %s/%s expired at %s", namespace, clusterID, expires.Format(time.RFC3339))
	}

	issuerRef, _, err := unstructured.NestedStringMap(cert.Object, "spec", "issuerRef")
	if err != nil {
		return fmt.Errorf("reading ingress Certificate %s/%s issuerRef: %w", namespace, clusterID, err)
	}
	issuerName, issuerKind, issuerGroup := issuerRef["name"], issuerRef["kind"], issuerRef["group"]
	if issuerName == "" {
		return fmt.Errorf("ingress Certificate %s/%s has no issuer name", namespace, clusterID)
	}
	if issuerGroup != "" && issuerGroup != certificates.Group {
		return fmt.Errorf("ingress Certificate %s/%s references unsupported issuer group %q", namespace, clusterID, issuerGroup)
	}

	var issuerResource dynamic.ResourceInterface
	switch issuerKind {
	case "", "Issuer":
		issuers := schema.GroupVersionResource{Group: certificates.Group, Version: certificates.Version, Resource: "issuers"}
		issuerResource = client.Resource(issuers).Namespace(namespace)
	case "ClusterIssuer":
		issuers := schema.GroupVersionResource{Group: certificates.Group, Version: certificates.Version, Resource: "clusterissuers"}
		issuerResource = client.Resource(issuers)
	default:
		return fmt.Errorf("ingress Certificate %s/%s references unsupported issuer kind %q", namespace, clusterID, issuerKind)
	}
	issuer, err := issuerResource.Get(ctx, issuerName, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("getting issuer %q for ingress Certificate %s/%s: %w", issuerName, namespace, clusterID, err)
	}
	return checkSCCondition(issuer, "Ready", "True", true)
}

func checkSCCondition(obj *unstructured.Unstructured, conditionType, expectedStatus string, required bool) error {
	name := obj.GetName()
	if namespace := obj.GetNamespace(); namespace != "" {
		name = namespace + "/" + name
	}
	conditions, _, err := getConditions(obj.Object)
	if err != nil {
		return fmt.Errorf("reading conditions for %s %s: %w", obj.GetKind(), name, err)
	}
	for _, condition := range conditions {
		if condition["type"] != conditionType {
			continue
		}
		if status := condition["status"]; status != expectedStatus {
			return fmt.Errorf("%s %s has %s=%v, want %s (reason: %v)",
				obj.GetKind(), name, conditionType, status, expectedStatus, condition["reason"])
		}
		return nil
	}
	if required {
		return fmt.Errorf("%s %s has no %s condition", obj.GetKind(), name, conditionType)
	}
	return nil
}

// getNestedField safely retrieves a nested field from an unstructured object.
func getNestedField(obj map[string]interface{}, fields ...string) (string, bool, error) {
	val, found, err := getNestedValue(obj, fields...)
	if !found || err != nil {
		return "", found, err
	}
	str, ok := val.(string)
	if !ok {
		return "", false, fmt.Errorf("field %v is not a string", fields)
	}
	return str, true, nil
}

// getNestedValue safely retrieves a nested value from an unstructured object.
func getNestedValue(obj map[string]interface{}, fields ...string) (interface{}, bool, error) {
	current := obj
	for i, field := range fields {
		if i == len(fields)-1 {
			val, found := current[field]
			return val, found, nil
		}
		next, found := current[field]
		if !found {
			return nil, false, nil
		}
		nextMap, ok := next.(map[string]interface{})
		if !ok {
			return nil, false, fmt.Errorf("field %s is not a map", field)
		}
		current = nextMap
	}
	return nil, false, nil
}
