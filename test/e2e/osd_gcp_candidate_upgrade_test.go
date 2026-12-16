//go:build E2Etests

package e2e

import (
	"context"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	cmv1 "github.com/openshift-online/ocm-sdk-go/clustersmgmt/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/version"

	"github.com/openshift-online/rosa-e2e/pkg/framework"
	"github.com/openshift-online/rosa-e2e/pkg/labels"
	"github.com/openshift-online/rosa-e2e/pkg/verifiers"
)

// Both OSD upgrade specs use this selector so a suite run schedules one policy.
func osdGCPCandidateUpgradeSelected() bool {
	return cfg.ChannelGroup == "candidate" &&
		(cfg.OpenShiftVersion == "4.23" || strings.HasPrefix(cfg.OpenShiftVersion, "4.23.")) &&
		strings.HasPrefix(cfg.UpgradeTargetVersion, "5.0.")
}

var _ = Describe("Upgrade: OSD GCP candidate-5.0", labels.Critical, labels.Positive, labels.Slow, labels.OSDGCP, labels.Upgrade, func() {
	It("should upgrade a 4.23 WIF cluster on a BYO VPC to the offered 5.0 release", Serial, func(ctx SpecContext) {
		if cfg.ClusterID == "" || !osdGCPCandidateUpgradeSelected() {
			Skip("Requires CLUSTER_ID, CHANNEL_GROUP=candidate, OPENSHIFT_VERSION=4.23 and a 5.0.x UPGRADE_TARGET_VERSION")
		}

		By("Checking the prepared OSD GCP cluster and WIF templates")
		api := conn.ClustersMgmt().V1()
		cluster := api.Clusters().Cluster(cfg.ClusterID)
		resp, err := cluster.Get().SendContext(ctx)
		Expect(err).NotTo(HaveOccurred())
		c := resp.Body()
		Expect(c.Product().ID()).To(Equal("osd"))
		Expect(c.CloudProvider().ID()).To(Equal("gcp"))
		Expect(c.State()).To(Equal(cmv1.ClusterStateReady))
		source, target := c.OpenshiftVersion(), cfg.UpgradeTargetVersion
		sourceRelease, err := version.ParseSemantic(source)
		Expect(err).NotTo(HaveOccurred())
		Expect(sourceRelease.Major()).To(Equal(uint(4)))
		Expect(sourceRelease.Minor()).To(Equal(uint(23)))
		Expect(c.GCPNetwork().VPCName()).NotTo(BeEmpty())
		Expect(c.GCPNetwork().ControlPlaneSubnet()).NotTo(BeEmpty())
		Expect(c.GCPNetwork().ComputeSubnet()).NotTo(BeEmpty())
		Expect(c.GCPNetwork().ComputeSubnet()).NotTo(Equal(c.GCPNetwork().ControlPlaneSubnet()))
		wifID := c.GCP().Authentication().Id()
		Expect(wifID != "").To(BeTrue(), "expected a WIF configuration")
		wif, err := api.GCP().WifConfigs().WifConfig(wifID).Get().SendContext(ctx)
		Expect(err == nil).To(BeTrue(), "could not read the cluster's WIF configuration")
		Expect(wif.Body().WifTemplates()).To(ContainElements("v4.23", "v5.0"))

		tc := framework.NewTestContext(cfg, conn)
		Expect(tc.InitHCClients()).To(Succeed())
		cv := tc.HCDynamicClient().Resource(schema.GroupVersionResource{
			Group: "config.openshift.io", Version: "v1", Resource: "clusterversions",
		})
		readVersion := func(ctx context.Context) (candidateClusterVersion, error) {
			var version candidateClusterVersion
			obj, err := cv.Get(ctx, "version", metav1.GetOptions{})
			if err != nil {
				return version, err
			}
			err = runtime.DefaultUnstructuredConverter.FromUnstructured(obj.Object, &version)
			return version, err
		}

		By("Selecting the candidate-5.0 update channel")
		policies, err := cluster.UpgradePolicies().List().SendContext(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(policies.Total()).To(BeZero(), "expected a test cluster with no existing upgrade policy")
		if c.Channel() != "candidate-5.0" {
			patch, err := cmv1.NewCluster().Channel("candidate-5.0").Build()
			Expect(err).NotTo(HaveOccurred())
			_, err = cluster.Update().Body(patch).SendContext(ctx)
			Expect(err).NotTo(HaveOccurred())
		}

		By("Waiting for both OCM and ClusterVersion to offer the target on candidate-5.0")
		Eventually(func(g Gomega) {
			current, err := cluster.Get().SendContext(ctx)
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(current.Body().Channel()).To(Equal("candidate-5.0"))
			g.Expect(current.Body().Version().AvailableUpgrades()).To(ContainElement(target))
			version, err := readVersion(ctx)
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(version.Spec.Channel).To(Equal("candidate-5.0"))
			g.Expect(version.Status.AvailableUpdates).To(ContainElement(HaveField("Version", target)))
			g.Expect(version.Status.History).NotTo(BeEmpty())
			g.Expect(version.Status.History[0].Version).To(Equal(source))
			g.Expect(version.Status.History[0].State).To(Equal("Completed"))
		}).WithContext(ctx).WithTimeout(15 * time.Minute).WithPolling(30 * time.Second).Should(Succeed())

		By("Creating a workload that will remain on the cluster through the upgrade")
		namespaces := tc.HCKubeClient().CoreV1().Namespaces()
		ns, err := namespaces.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{GenerateName: "e2e-osd-upgrade-"}}, metav1.CreateOptions{})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func(ctx SpecContext) error { return namespaces.Delete(ctx, ns.Name, metav1.DeleteOptions{}) })
		_, err = framework.DeployTestWorkload(ctx, tc.HCKubeClient(), ns.Name)
		Expect(err).NotTo(HaveOccurred())

		By("Scheduling the OSD upgrade from " + source + " to " + target)
		Expect(framework.InitiateClusterUpgrade(conn, cfg.ClusterID, target)).To(Succeed())

		By("Waiting for OCM readiness and a completed ClusterVersion history entry")
		Eventually(func(g Gomega) {
			current, err := cluster.Get().SendContext(ctx)
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(current.Body().OpenshiftVersion()).To(Equal(target))
			g.Expect(current.Body().State()).To(Equal(cmv1.ClusterStateReady))
			version, err := readVersion(ctx)
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(len(version.Status.History)).To(BeNumerically(">=", 2))
			g.Expect(version.Status.History[1].Version).To(Equal(source))
			g.Expect(version.Status.History[1].State).To(Equal("Completed"))
			update := version.Status.History[0]
			g.Expect(update.Version).To(Equal(target))
			g.Expect(update.State).To(Equal("Completed"))
			g.Expect(update.StartedTime).NotTo(BeEmpty())
			g.Expect(update.CompletionTime).NotTo(BeEmpty())
			GinkgoWriter.Printf("Upgrade %s -> %s started %s and completed %s\n", source, target, update.StartedTime, update.CompletionTime)
		}).WithContext(ctx).WithTimeout(3 * time.Hour).WithPolling(30 * time.Second).Should(Succeed())

		By("Checking operator and node health and the original workload after rollout")
		Eventually(func(g Gomega) {
			g.Expect(verifiers.VerifyClusterOperatorsHealthy(ctx, tc.HCDynamicClient(), cfg.ExcludeClusterOperators...)).To(Succeed())
			g.Expect(verifiers.RunVerifiers(ctx, tc.HCKubeClient(), verifiers.VerifyAllNodesReady())).To(Succeed())
			g.Expect(verifiers.VerifyDeploymentAvailable(ctx, tc.HCKubeClient(), ns.Name, "test-nginx")).To(Succeed())
		}).WithContext(ctx).WithTimeout(10 * time.Minute).WithPolling(30 * time.Second).Should(Succeed())
	})
})

type candidateClusterVersion struct {
	Spec struct {
		Channel string `json:"channel"`
	} `json:"spec"`
	Status struct {
		AvailableUpdates []struct {
			Version string `json:"version"`
		} `json:"availableUpdates"`
		History []struct {
			Version        string `json:"version"`
			State          string `json:"state"`
			StartedTime    string `json:"startedTime"`
			CompletionTime string `json:"completionTime"`
		} `json:"history"`
	} `json:"status"`
}
