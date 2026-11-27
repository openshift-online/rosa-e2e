//go:build E2Etests

package e2e

import (
	"context"
	"os"
	"strconv"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/openshift-online/rosa-e2e/pkg/framework"
	"github.com/openshift-online/rosa-e2e/pkg/labels"
	"github.com/openshift-online/rosa-e2e/pkg/verifiers"
)

var _ = Describe("ROSA Cluster Monitoring", labels.Critical, labels.Positive, labels.HCP, labels.Classic, labels.OSDGCP, labels.Monitoring, func() {
	It("should have no critical alerts firing", func(ctx context.Context) {
		// Monitoring tests run by default (SKIP_MONITOR defaults to false);
		// set SKIP_MONITOR=true to skip them.
		if skipMonitor() {
			Skip("SKIP_MONITOR is true, skipping monitoring tests")
		}
		if cfg.ClusterID == "" {
			Skip("CLUSTER_ID not configured, skipping monitoring test")
		}

		tc := framework.NewTestContext(cfg, conn)

		By("Initializing cluster clients")
		Expect(tc.InitHCClients()).To(Succeed())

		By("Verifying no critical alerts are firing")
		Expect(verifiers.VerifyNoCriticalAlerts(ctx, tc.HCKubeClient(), tc.HCDynamicClient(), cfg.ExcludeAlerts...)).To(Succeed())
	})
})

// skipMonitor reports whether monitoring tests should be skipped. SKIP_MONITOR
// defaults to false; an unset or unparseable value is treated as false.
func skipMonitor() bool {
	v := os.Getenv("SKIP_MONITOR")
	if v == "" {
		return false
	}
	skip, err := strconv.ParseBool(v)
	if err != nil {
		return false
	}
	return skip
}
