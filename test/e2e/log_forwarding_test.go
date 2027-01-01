//go:build E2Etests

package e2e

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"time"

	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs/types"
	cmv1 "github.com/openshift-online/ocm-sdk-go/clustersmgmt/v1"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/openshift-online/rosa-e2e/pkg/framework"
	"github.com/openshift-online/rosa-e2e/pkg/labels"
	"github.com/openshift-online/rosa-e2e/pkg/verifiers"
)

// Log-forwarding row of the ROSAENG-308 provision x validate matrix (ROSAENG-76366).
//
// Control-plane (audit) log forwarding on ROSA HCP is a Red Hat-managed forwarder
// outside the cluster, configured through OCM (`rosa create log-forwarder`) to ship
// to a customer-owned CloudWatch log group or S3 bucket; audit records are carried
// by the "api" log group. A config step (rosa-conf-log-forwarding, release repo)
// creates the CloudWatch destination and the CustomerLogDistribution IAM role in
// the CI AWS account and records feature_flags.log_forwarding, exported to the
// validate tails as FEATURE_LOG_FORWARDING together with LOG_FORWARDER_LOG_GROUP.
//
// Both planes share one validation primitive: generate an audit event with a
// unique marker (the create/delete of a marker namespace via the customer
// kubeconfig), then assert the marker arrives at the destination — not just that
// the forwarder configuration was accepted.

const (
	defaultAuditDeliveryTimeout = 10 * time.Minute
	defaultSplunkQueryTimeout   = 15 * time.Minute
)

// skipUnlessLogForwarding gates the suite on the contract flag recorded by the
// config step (feature_flags.log_forwarding, exported as FEATURE_LOG_FORWARDING
// by rosa-e2e-validate-customer/-platform).
func skipUnlessLogForwarding() {
	if cfg.ClusterID == "" {
		Skip("CLUSTER_ID not set")
	}
	if os.Getenv("FEATURE_LOG_FORWARDING") != "true" {
		Skip("Cluster has no control-plane log forwarder (feature_flags.log_forwarding not set)")
	}
}

// envDuration reads a duration env var, failing loudly on a malformed value.
func envDuration(name string, def time.Duration) time.Duration {
	GinkgoHelper()
	v := os.Getenv(name)
	if v == "" {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		Fail(fmt.Sprintf("invalid %s=%q: %v", name, v, err))
	}
	return d
}

// markerNamespace returns a unique namespace name whose create/delete audit
// records are the marker events asserted at the forwarding destinations.
func markerNamespace() string {
	buf := make([]byte, 4)
	if _, err := rand.Read(buf); err != nil {
		Fail("generating marker suffix: " + err.Error())
	}
	return "e2e-audfwd-" + hex.EncodeToString(buf)
}

// createMarkerNamespace creates the marker namespace and records the time just
// before creation, so destination queries can be windowed from it.
func createMarkerNamespace(ctx context.Context, tc *framework.TestContext) (string, time.Time) {
	GinkgoHelper()
	By("Initializing hosted cluster clients")
	Expect(tc.InitHCClients()).To(Succeed())

	namespace := markerNamespace()
	By("Creating marker namespace " + namespace + " (its audit records are the marker)")
	startTime := time.Now()
	cleanup, err := framework.CreateTestNamespace(ctx, tc.HCKubeClient(), namespace)
	if cleanup != nil {
		DeferCleanup(cleanup)
	}
	Expect(err).NotTo(HaveOccurred(), "creating marker namespace")
	return namespace, startTime
}

// ── Customer plane: forwarder config and CloudWatch delivery ───────────────
// The setup script forwards every control-plane log group whose applications
// run on rosa-CLI-provisioned clusters by default (api, authentication,
// controller manager, scheduler — see scripts/create-log-forwarder.sh; the
// karpenter-only "autoscaling" group is excluded because the rosa CLI cannot
// provision karpenter clusters). Log forwarding is not only the audit path:
// the specs below validate the configuration and prove delivery end-to-end
// twice over — per log group (every forwarded type must have a delivering
// stream in the destination) and through the audit-bearing "api" group, whose
// records carry a unique marker asserted down to the audit-record shape.
// Per-group resolution is validated on the management plane from the forwarder
// status.

// resolveCloudWatchForwarder returns the cluster's CloudWatch log forwarder
// and the log group it targets. LOG_FORWARDER_LOG_GROUP (the local-testing
// flow records it in the cluster env file) overrides the derived destination
// and also pins the expected one.
func resolveCloudWatchForwarder(ctx context.Context) (*cmv1.LogForwarder, string) {
	GinkgoHelper()
	expectedLogGroup := os.Getenv("LOG_FORWARDER_LOG_GROUP")
	By("Listing control-plane log forwarders via OCM")
	forwarders, err := verifiers.ListLogForwarders(ctx, conn, cfg.ClusterID)
	Expect(err).NotTo(HaveOccurred(), "listing log forwarders")
	Expect(forwarders).NotTo(BeEmpty(), "no control-plane log forwarder configured for the cluster")
	fw, err := verifiers.FindCloudWatchLogForwarder(forwarders, expectedLogGroup)
	Expect(err).NotTo(HaveOccurred(), "validating CloudWatch log forwarder")
	logGroup := fw.Cloudwatch().LogGroupName()
	Expect(logGroup).NotTo(BeEmpty(), "forwarder has no CloudWatch log group configured")
	return fw, logGroup
}

// The customer-plane specs share one Ordered container because the negative
// spec deletes the forwarder the positive specs depend on. Ginkgo shuffles
// top-level containers per suite seed, so as separate containers the deletion
// could run first and strand the positive specs without a forwarder. Specs in
// an Ordered container are one execution group and are never shuffled, which
// pins the deletion after the positive specs for every seed, with and without
// --randomize-all, and keeps the group on one process under `ginkgo -p`.
// ContinueOnFailure preserves the previous behaviour of independent containers:
// a failing positive spec does not stop the deletion spec from running.
//
// Grouping the specs must not re-identify them: a spec's reported name is its
// container texts plus its own text, and the JUnit reporter appends the labels
// in container-then-leaf order, so both the texts and the label order are part
// of the identity CI history is keyed on. The container text is therefore
// "Log Forwarding:" with the original container names kept as the nested
// contexts ("Log Forwarding: Control Plane Logs …", "Log Forwarding: Stopped
// …"), and only labels.Medium — the first label of both original containers —
// moves to the parent, with the rest repeated per context in their original
// order. Each spec keeps byte-identical name, label set and label order, so
// the positive-only, negative-only and platform selectors are unchanged.
var _ = Describe("Log Forwarding:", Ordered, ContinueOnFailure, labels.Medium, func() {
	BeforeEach(func() {
		skipUnlessLogForwarding()
	})

	Context("Control Plane Logs",
		labels.Positive, labels.HCP, labels.LogForwarding, labels.CustomerFeatures, labels.DataPlane, func() {
			It("should expose the control-plane log forwarder via OCM", func(ctx context.Context) {
				fw, _ := resolveCloudWatchForwarder(ctx)

				By("Reporting the forwarder configuration")
				GinkgoWriter.Printf("log forwarder %s: groups=%v applications=%v cloudwatch log group=%s role=%s\n",
					fw.ID(), verifiers.ForwarderGroupIDs(fw), fw.Applications(),
					fw.Cloudwatch().LogGroupName(), fw.Cloudwatch().LogDistributionRoleArn())
				if status := fw.Status(); status != nil && !status.Empty() {
					GinkgoWriter.Printf("log forwarder status: state=%q message=%q resolved applications=%v\n",
						status.State(), status.Message(), status.ResolvedApplications())
				}
			})

			It("should deliver logs from every forwarded log group to the CloudWatch destination", func(ctx context.Context) {
				fw, logGroup := resolveCloudWatchForwarder(ctx)

				tc := framework.NewTestContext(cfg, conn)
				By("Initializing AWS clients")
				Expect(tc.InitAWSClients(ctx)).To(Succeed())

				// Streams in the destination are named after the producing pod
				// (<app>-<replicaset-hash>-<pod-hash>); a group is delivering when
				// one of its applications has a stream with a recent event. The
				// freshness window covers the cluster's installation (control-plane
				// applications log during rollout), so a quiet but healthy
				// application still counts.
				window := envDuration("LOG_FORWARDER_GROUP_DELIVERY_WINDOW", time.Hour)
				notBefore := time.Now().Add(-window)

				timeout := envDuration("LOG_FORWARDER_DELIVERY_TIMEOUT", defaultAuditDeliveryTimeout)
				By("Waiting for every forwarded log group to deliver to " + logGroup)
				Expect(verifiers.VerifyGroupDelivery(ctx, tc.CloudWatchLogsClient(), fw, logGroup,
					notBefore, timeout)).To(Succeed(), "every forwarded log group must deliver")
			})

			It("should deliver audit events to the CloudWatch destination", func(ctx context.Context) {
				_, logGroup := resolveCloudWatchForwarder(ctx)

				tc := framework.NewTestContext(cfg, conn)
				namespace, startTime := createMarkerNamespace(ctx, tc)

				By("Initializing AWS clients")
				Expect(tc.InitAWSClients(ctx)).To(Succeed())

				timeout := envDuration("LOG_FORWARDER_DELIVERY_TIMEOUT", defaultAuditDeliveryTimeout)
				By("Waiting for the marker's audit events in CloudWatch log group " + logGroup)
				events, err := verifiers.WaitForAuditMarkerInCloudWatch(ctx, tc.CloudWatchLogsClient(),
					logGroup, namespace, startTime, timeout)
				Expect(err).NotTo(HaveOccurred(), "waiting for the marker in CloudWatch")
				By("Marker events found in the destination")
				for _, event := range events {
					GinkgoWriter.Printf("cloudwatch event: %s\n", truncateForLog(eventMessage(event), 400))
				}

				By("Validating the audit record shape")
				audit, err := verifiers.AuditEventForMarker(events, namespace)
				if err != nil {
					// Delivery is proven; only the record shape is not what we expect.
					// The api log group payload is confirmed on staging (raw
					// audit.k8s.io/v1 JSON), so the shape assertion is strict by
					// default; opt out with LOG_FORWARDER_STRICT_AUDIT_SHAPE=false.
					if os.Getenv("LOG_FORWARDER_STRICT_AUDIT_SHAPE") != "false" {
						Fail(err.Error())
					}
					GinkgoWriter.Printf("WARNING: %v\n", err)
					return
				}
				GinkgoWriter.Printf("audit record: verb=%s object=%s stage=%s\n",
					audit["verb"], namespace, audit["stage"])
			})
		})

	// ── Customer plane (negative): delivery stops when forwarding is disabled ──
	// Deleting the forwarder IS the disable (there is no disable flag): this spec
	// deletes the cluster's CloudWatch log forwarder and then verifies that
	// nothing is delivered anymore — a marker namespace created AFTER the
	// deletion must never arrive at the destination, and no event timestamped
	// after the deletion may arrive either. Selected via
	// Feature:LogForwarding && Positivity:Negative. Declared last inside the
	// Ordered container above, so it always runs after the positive
	// customer-plane specs, whatever the suite seed.
	//
	// The management-plane forwarder status spec below is a separate container
	// carrying Area:ManagementPlane, so the customer and platform label filters
	// select the two planes into separate suite runs. It is not ordered against
	// this spec: a single run that selects both planes (for example the bare
	// Feature:LogForwarding filter) can still execute it after the forwarder is
	// gone, where it fails on the empty forwarder list rather than skipping.
	Context("Stopped",
		labels.Negative, labels.HCP, labels.LogForwarding, labels.CustomerFeatures, labels.DataPlane, func() {
			It("should stop delivering logs once the log forwarder is deleted", func(ctx context.Context) {
				// The destination cannot be derived from the forwarder after this
				// spec deletes it: the contract or the local-testing env file must
				// carry it.
				logGroup := os.Getenv("LOG_FORWARDER_LOG_GROUP")
				if logGroup == "" {
					Skip("LOG_FORWARDER_LOG_GROUP not set — the destination cannot be derived once the forwarder is deleted")
				}

				By("Deleting the control-plane log forwarder (deletion is the disable)")
				deleted, err := verifiers.DeleteCloudWatchLogForwarders(ctx, conn, cfg.ClusterID)
				Expect(err).NotTo(HaveOccurred(), "deleting the log forwarder")
				if deleted == 0 {
					Skip("no control-plane log forwarder configured — nothing to disable")
				}
				deletedAt := time.Now()

				tc := framework.NewTestContext(cfg, conn)
				namespace, _ := createMarkerNamespace(ctx, tc)

				By("Initializing AWS clients")
				Expect(tc.InitAWSClients(ctx)).To(Succeed())

				window := envDuration("LOG_FORWARDING_STOP_TIMEOUT", 5*time.Minute)
				By(fmt.Sprintf("Verifying nothing is delivered to %s for %s (marker %s, deleted at %s)",
					logGroup, window, namespace, deletedAt.Format(time.RFC3339)))
				Expect(verifiers.WaitForNoDelivery(ctx, tc.CloudWatchLogsClient(), logGroup,
					namespace, deletedAt, window)).To(Succeed(), "delivery must stop once the forwarder is deleted")
				By("No marker or post-deletion events arrived — forwarding stopped")
			})
		})
})

// ── Management plane: forwarder status and SRE destination ──────────────────

// This describe validates the status the OCM API reports for the CUSTOMER's
// log forwarder (state, message, resolved_applications) — the service-side view
// of the user-configured control-plane log forwarding, per
// /api/clusters_mgmt/v1/clusters/{id}/control_plane/log_forwarders. It is NOT
// about the SRE destination (Splunk): that path is implemented separately, and
// audit logs are shipped there regardless of whether the customer configures
// log forwarding. Asserting the SRE side is the Splunk spec below.

var _ = Describe("Log Forwarding: Forwarder Status",
	labels.Medium, labels.Positive, labels.HCP, labels.LogForwarding, labels.ManagementPlane, func() {
		BeforeEach(func() {
			skipUnlessLogForwarding()
		})

		It("should report a ready status with every forwarded log group resolved", func(ctx context.Context) {
			By("Listing control-plane log forwarders via OCM")
			forwarders, err := verifiers.ListLogForwarders(ctx, conn, cfg.ClusterID)
			Expect(err).NotTo(HaveOccurred(), "listing log forwarders")
			Expect(forwarders).NotTo(BeEmpty(), "no control-plane log forwarder configured for the cluster")

			fw, err := verifiers.FindCloudWatchLogForwarder(forwarders, "")
			Expect(err).NotTo(HaveOccurred(), "finding CloudWatch log forwarder")

			By("Verifying the forwarder status")
			Expect(verifiers.VerifyLogForwarderHealthy(fw)).To(Succeed())

			By("Verifying every forwarded log group resolved applications")
			Expect(verifiers.VerifyResolvedApplications(fw)).To(Succeed())

			if status := fw.Status(); status != nil && !status.Empty() {
				GinkgoWriter.Printf("log forwarder %s status: state=%q message=%q resolved applications=%v\n",
					fw.ID(), status.State(), status.Message(), status.ResolvedApplications())
			}
		})

		// The SRE destination is still in flux (Splunk vs Sumo, ROSA-678 Phase 3 /
		// SREP-3483), so this spec asserts content only where a CI-readable
		// destination exists: it skips cleanly until Splunk search credentials
		// are provided via SPLUNK_URL / SPLUNK_TOKEN / SPLUNK_INDEX.
		It("should deliver audit events to the SRE Splunk destination", func(ctx context.Context) {
			splunkURL := os.Getenv("SPLUNK_URL")
			splunkToken := os.Getenv("SPLUNK_TOKEN")
			splunkIndex := os.Getenv("SPLUNK_INDEX")
			if splunkURL == "" || splunkToken == "" || splunkIndex == "" {
				Skip("SPLUNK_URL / SPLUNK_TOKEN / SPLUNK_INDEX not set — SRE destination not CI-readable yet (ROSA-678 Phase 3)")
			}

			tc := framework.NewTestContext(cfg, conn)
			namespace, startTime := createMarkerNamespace(ctx, tc)

			timeout := envDuration("SPLUNK_QUERY_TIMEOUT", defaultSplunkQueryTimeout)
			By("Searching the SRE Splunk destination for the marker's audit events")
			deadline := time.Now().Add(timeout)
			var matches int
			var lastErr error
			for {
				matches, lastErr = verifiers.SearchSplunkForMarker(ctx, splunkURL, splunkToken,
					splunkIndex, namespace, startTime)
				if lastErr == nil && matches > 0 {
					break
				}
				if time.Now().After(deadline) {
					if lastErr != nil {
						Fail(lastErr.Error())
					}
					Fail(fmt.Sprintf("audit marker %q not found in Splunk index %s within %s: "+
						"the SRE audit log path is not delivering", namespace, splunkIndex, timeout))
				}
				select {
				case <-ctx.Done():
					Fail(ctx.Err().Error())
				case <-time.After(time.Minute):
				}
			}
			By("Marker audit events found in the SRE destination")
			GinkgoWriter.Printf("found %d Splunk events for marker %s\n", matches, namespace)
		})
	})

// eventMessage safely reads a CloudWatch event message.
func eventMessage(event cwtypes.FilteredLogEvent) string {
	if event.Message == nil {
		return ""
	}
	return *event.Message
}

// truncateForLog bounds a raw payload in log output.
func truncateForLog(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}
