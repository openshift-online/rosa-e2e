//go:build E2Etests

package e2e

import (
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/openshift-online/rosa-e2e/pkg/framework"
	"github.com/openshift-online/rosa-e2e/pkg/labels"
	"github.com/openshift-online/rosa-e2e/pkg/verifiers"
)

var _ = Describe("ROSA HCP HostedCluster Health", labels.Critical, labels.Positive, labels.HCP, labels.ManagedService, labels.MCAccess, func() {
	// HostedCluster status conditions are reconciled asynchronously, so a
	// condition such as Degraded=True/UnavailableReplicas can lag behind the
	// control plane workloads it describes. Poll the CR for a bounded period
	// rather than reading it once: a cluster that is genuinely unhealthy stays
	// unhealthy and still fails with the verifier's own message.
	const (
		hostedClusterHealthTimeout = 3 * time.Minute
		hostedClusterHealthPoll    = 15 * time.Second
	)

	It("should have all HCP namespace deployments healthy", func(ctx context.Context) {
		tc := framework.NewTestContext(cfg, conn)

		if !tc.HasMCAccess() {
			Skip("MANAGEMENT_CLUSTER_ID not configured, skipping HCP namespace health test")
		}

		By("Initializing management cluster clients")
		Expect(tc.InitMCClients()).To(Succeed())

		ns := tc.HCPNamespaces()
		Expect(ns).NotTo(BeNil(), "could not resolve HCP namespaces on MC")

		By("Verifying all deployments in " + ns.HCPNamespace + " are healthy")
		Expect(verifiers.VerifyHCPNamespaceHealthy(ctx, tc.MCKubeClient(), ns.HCPNamespace)).To(Succeed())
	})

	It("should have healthy HostedCluster CR", func(ctx context.Context) {
		tc := framework.NewTestContext(cfg, conn)

		if !tc.HasMCAccess() {
			Skip("MANAGEMENT_CLUSTER_ID not configured, skipping HostedCluster CR test")
		}

		By("Initializing management cluster clients")
		Expect(tc.InitMCClients()).To(Succeed())

		ns := tc.HCPNamespaces()
		Expect(ns).NotTo(BeNil(), "could not resolve HCP namespaces on MC")

		By("Verifying HostedCluster CR in " + ns.HCNamespace)
		Eventually(func(ctx context.Context) error {
			return verifiers.VerifyHostedClusterHealthy(ctx, tc.MCDynamicClient(), ns.HCNamespace, ns.ClusterName)
		}).WithContext(ctx).
			WithTimeout(hostedClusterHealthTimeout).
			WithPolling(hostedClusterHealthPoll).
			Should(Succeed())
	})

	It("should have healthy NodePool CRs", func(ctx context.Context) {
		tc := framework.NewTestContext(cfg, conn)

		if !tc.HasMCAccess() {
			Skip("MANAGEMENT_CLUSTER_ID not configured, skipping NodePool CR test")
		}

		By("Initializing management cluster clients")
		Expect(tc.InitMCClients()).To(Succeed())

		ns := tc.HCPNamespaces()
		Expect(ns).NotTo(BeNil(), "could not resolve HCP namespaces on MC")

		By("Verifying NodePool CRs in " + ns.HCNamespace)
		Expect(verifiers.VerifyNodePoolHealthy(ctx, tc.MCDynamicClient(), ns.HCNamespace, ns.ClusterName)).To(Succeed())
	})
})
