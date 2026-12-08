//go:build E2Etests

package e2e

import (
	"context"

	"github.com/openshift-online/rosa-e2e/pkg/framework"
	"github.com/openshift-online/rosa-e2e/pkg/reporting"
)

// hostedClusterFailureDescription builds the deferred description of the HostedCluster health
// assertion. Gomega only calls it when that assertion has already failed, so the management
// cluster is read once, at the moment of the failure, and the snapshot reaches the JUnit failure
// output of the spec, ahead of the conditions that produced the verdict.
//
// The verdict itself stays with the assertion: this returns text and nothing else, and a snapshot
// that cannot be collected degrades to markers rather than to an error.
func hostedClusterFailureDescription(tc *framework.TestContext) func() string {
	return func() string {
		return reporting.DescribeHostedClusterFailure(context.Background(), tc.MCKubeClient(), tc.MCDynamicClient(), diagnosticNamespacesOf(tc.HCPNamespaces()))
	}
}

// diagnosticNamespacesOf maps resolved HCP namespaces onto the reporting input, and reports an
// empty input when namespace resolution did not happen, which the snapshot records as a marker.
func diagnosticNamespacesOf(namespaces *framework.HCPNamespaces) reporting.MCNamespaces {
	if namespaces == nil {
		return reporting.MCNamespaces{}
	}
	return reporting.MCNamespaces{
		HCPNamespace: namespaces.HCPNamespace,
		HCNamespace:  namespaces.HCNamespace,
		ClusterName:  namespaces.ClusterName,
	}
}
