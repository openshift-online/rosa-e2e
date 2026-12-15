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

var _ = Describe("Infrastructure: Service Cluster Health", labels.High, labels.Positive, labels.HCP, labels.Infrastructure, labels.SCAccess, func() {
	const (
		reconcileTimeout = 3 * time.Minute
		pollInterval     = 10 * time.Second
	)
	var tc *framework.TestContext

	BeforeEach(func() {
		tc = framework.NewTestContext(cfg, conn)
		if !tc.HasSCAccess() {
			Skip("SC_KUBECONFIG or SERVICE_CLUSTER_ID must be configured")
		}

		By("Initializing service cluster clients")
		Expect(tc.InitSCClients()).To(Succeed())
	})

	It("should have ACM hub running", func(ctx context.Context) {
		By("Verifying ACM hub is running")
		Expect(verifiers.VerifyACMHub(ctx, tc.SCDynamicClient())).To(Succeed())
	})

	It("should have cert-manager operational", func(ctx context.Context) {
		By("Verifying cert-manager is available")
		Expect(verifiers.VerifyCertManager(ctx, tc.SCKubeClient())).To(Succeed())
	})

	It("should have Hive controllers running", func(ctx context.Context) {
		By("Verifying hive-controllers is available")
		Expect(verifiers.VerifyHiveControllers(ctx, tc.SCKubeClient())).To(Succeed())
	})

	It("should have MCE components healthy", func(ctx context.Context) {
		By("Verifying MultiClusterEngine is available")
		Expect(verifiers.VerifyMCE(ctx, tc.SCDynamicClient())).To(Succeed())
	})

	Context("for the hosted cluster under test", func() {
		BeforeEach(func() {
			if cfg.ClusterID == "" {
				Skip("CLUSTER_ID must be configured for hosted cluster checks")
			}
		})

		It("should have its management cluster joined and available", func(ctx context.Context) {
			By("Resolving the management cluster assigned to the hosted cluster")
			mcName, err := framework.ResolveManagementClusterName(ctx, conn, cfg.ClusterID)
			Expect(err).NotTo(HaveOccurred())

			By("Waiting for the management cluster to join and become available on the service cluster")
			Eventually(func() error {
				return verifiers.VerifySCManagementClusterRegistration(ctx, tc.SCDynamicClient(), mcName)
			}).WithContext(ctx).WithTimeout(reconcileTimeout).WithPolling(pollInterval).Should(Succeed())
		})

		It("should deliver the HostedCluster manifest to its management cluster", func(ctx context.Context) {
			By("Resolving the management cluster assigned to the hosted cluster")
			mcName, err := framework.ResolveManagementClusterName(ctx, conn, cfg.ClusterID)
			Expect(err).NotTo(HaveOccurred())

			By("Waiting for the provisioning ManifestWork to be applied")
			Eventually(func() error {
				return verifiers.VerifySCManifestWork(ctx, tc.SCDynamicClient(), mcName, cfg.ClusterID)
			}).WithContext(ctx).WithTimeout(reconcileTimeout).WithPolling(pollInterval).Should(Succeed())
		})

		It("should have a ready and unexpired default ingress certificate", func(ctx context.Context) {
			By("Waiting for the service cluster to report the default ingress certificate and its issuer ready")
			Eventually(func() error {
				return verifiers.VerifySCIngressCertificate(ctx, tc.SCDynamicClient(), cfg.ClusterID)
			}).WithContext(ctx).WithTimeout(reconcileTimeout).WithPolling(pollInterval).Should(Succeed())
		})
	})
})
