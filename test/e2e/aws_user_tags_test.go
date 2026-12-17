//go:build E2Etests

package e2e

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"reflect"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/openshift-online/rosa-e2e/pkg/framework"
	"github.com/openshift-online/rosa-e2e/pkg/labels"
	"github.com/openshift-online/rosa-e2e/pkg/verifiers"
)

// AWS user tags, day-2 edits (ROSAENG-77761): OCM user-tag edits must reach the
// cluster's running EC2 workers without replacing them. OCM read-back alone
// is never sufficient to pass — the assertion is on EC2 state, with the
// instance-ID set checked on every poll so a worker replacement cannot be
// mistaken for tag propagation. This is the coverage the CLI suite dropped
// when it split CLI/OCM behavior from AWS-side reconciliation
// (openshift/rosa#3770, ROSAENG-77552).
//
// Selection: Area:CustomerFeatures puts the specs in every ROSA CX E2E
// row's default customer tail — no dedicated job, per the card's "runs in
// an existing HCP staging periodic". Serial because cluster-level tags are
// shared state other specs read.

const (
	userTagClusterKey = "rosa-e2e-user-tags-cluster"
	userTagPoolKey    = "rosa-e2e-user-tags-pool"

	userTagOCMPollTimeout  = 2 * time.Minute
	userTagOCMPollInterval = 10 * time.Second
	userTagPropagation     = 5 * time.Minute
	userTagPropagationPoll = 15 * time.Second
	userTagRestoreTimeout  = 2 * time.Minute
)

// userTagContext carries the shared setup the tag specs need, including the
// worker baseline verified non-empty during setup — the identity set every
// later assertion must observe unchanged.
type userTagContext struct {
	tc        *framework.TestContext
	poolID    string
	clusterID string
	workerIDs []string
}

// setupUserTags runs the gates common to both specs: prerequisites, version,
// and a ready target pool. Each failure mode is reported distinctly so a
// skipped run is visible and an unusable pool fails for the reason it
// actually has.
func setupUserTags(ctx context.Context) *userTagContext {
	if cfg.ClusterID == "" {
		Skip("CLUSTER_ID not set")
	}

	tc := framework.NewTestContext(cfg, conn)

	By("Initializing AWS clients")
	err := tc.InitAWSClients(ctx)
	if err != nil || !tc.HasAWSAccess() {
		Skip("no AWS credentials available; EC2-side verification is not possible on this row")
	}

	By("Checking control-plane version for day-2 tag support")
	resp, err := tc.Connection().ClustersMgmt().V1().Clusters().Cluster(cfg.ClusterID).Get().SendContext(ctx)
	Expect(err).NotTo(HaveOccurred())
	rawVersion := resp.Body().Version().RawID()
	if !verifiers.SupportsUserTagEdits(rawVersion) {
		Skip(fmt.Sprintf("control plane %s does not support day-2 AWS tag edits (needs 4.20+)", rawVersion))
	}

	// The autoscaling row scales the pool its spec targets, so worker
	// identities churn by design and the ID-stability assertion would
	// attribute that churn to tag edits (the card's "avoid concurrent
	// changes to the same test cluster or pool").
	if os.Getenv("FEATURE_AUTOSCALING") == "true" {
		Skip("autoscaling row: the pool's worker identities churn by design, ID stability is not assertable")
	}

	// On shared-VPC rows the workers live in the tenant's account, which the
	// profile credentials cannot see: discovery would report an empty pool
	// and the readiness gate below would misreport that as a pool failure.
	// Worker visibility itself cannot be probed separately — no instances is
	// indistinguishable from an invisible pool — so gate on the row's
	// configuration and skip visibly instead.
	if os.Getenv("FEATURE_SHARED_VPC") == "true" {
		Skip("shared-VPC row: workers live in the tenant account, invisible to the profile credentials")
	}

	By("Selecting a ready, stable machine pool")
	pools, err := tc.Connection().ClustersMgmt().V1().Clusters().Cluster(cfg.ClusterID).
		NodePools().List().SendContext(ctx)
	Expect(err).NotTo(HaveOccurred())
	Expect(pools.Status()).To(Equal(http.StatusOK))
	items := pools.Items().Slice()
	Expect(items).NotTo(BeEmpty(), "cluster has no machine pools to verify tag propagation on")

	// Deterministic choice: the lowest ID, independent of list order.
	poolID := items[0].ID()
	for _, pool := range items[1:] {
		if pool.ID() < poolID {
			poolID = pool.ID()
		}
	}

	// Pool readiness is its own failure (the Dec 7 CLI-suite lesson): a
	// pool that never reported running workers cannot support the
	// propagation assertion and must fail loudly rather than skip. The
	// baseline must also be stable — every live instance running, with
	// only stale terminated residue tolerated — or the first EC2 poll
	// would report churn the tag edit never caused.
	var running []string
	Eventually(func(ctx context.Context) ([]string, error) {
		instances, err := verifiers.GetPoolInstances(ctx, tc.EC2Client(), cfg.ClusterID, poolID)
		if err != nil {
			return nil, err
		}
		for _, instance := range instances {
			if instance.State == nil {
				return nil, fmt.Errorf("instance %s reported no state", *instance.InstanceId)
			}
			switch instance.State.Name {
			case types.InstanceStateNameRunning, types.InstanceStateNameTerminated:
			default:
				return nil, fmt.Errorf("instance %s is %s; waiting for a stable baseline before any tag edit",
					*instance.InstanceId, instance.State.Name)
			}
		}
		running = verifiers.RunningInstanceIDs(instances)
		return running, nil
	}, userTagPropagation, userTagPropagationPoll).WithContext(ctx).ShouldNot(BeEmpty(),
		"target pool %s has no stable running workers; pool readiness is a prerequisite of tag verification", poolID)

	GinkgoWriter.Printf("day-2 tag target: pool %s with running instances %v (version %s)\n", poolID, running, rawVersion)
	return &userTagContext{tc: tc, poolID: poolID, clusterID: cfg.ClusterID, workerIDs: running}
}

// expectWorkerTags asserts the tag value on every recorded worker while
// checking, on every poll, that the running instance-ID set is unchanged:
// propagation must not roll out or replace workers. A worker-identity change
// is terminal (StopTrying) — retrying would let a later poll match the new
// set and discard the violation; only tag mismatches and recoverable
// discovery errors stay retryable. Any live non-running instance during the
// edit is likewise terminal: the spec's premise is that a tag edit causes no
// instance churn, so a pending/stopping/stopped/shutting-down worker — even
// alongside an unchanged running set — means that premise broke. Only stale
// terminated instances are ignored (DescribeInstances returns them long
// after replacement, and they are indistinguishable from months-old
// residue); the running-set identity check is the guard for those.
func (d *userTagContext) expectWorkerTags(ctx context.Context, key, value string) {
	workerIDs := d.workerIDs
	Expect(workerIDs).NotTo(BeEmpty(), "worker baseline must be nonempty before tag verification")

	Eventually(func(ctx context.Context) error {
		instances, err := verifiers.GetPoolInstances(ctx, d.tc.EC2Client(), d.clusterID, d.poolID)
		if err != nil {
			return err
		}
		// First pass — every live instance's state, before any retryable
		// tag error can end the poll early: a stopping/pending/stateless
		// instance later in the list must not be missed because an earlier
		// running instance lacks the tag.
		for _, instance := range instances {
			if instance.State == nil {
				return StopTrying(fmt.Sprintf("instance %s reported no state during the tag edit",
					*instance.InstanceId))
			}
			switch instance.State.Name {
			case types.InstanceStateNameRunning, types.InstanceStateNameTerminated:
				// Running: verified below. Terminated: stale DescribeInstances
				// residue, guarded by the identity check instead.
			default:
				return StopTrying(fmt.Sprintf(
					"instance %s is %s during the tag edit; a tag edit must not cause instance churn",
					*instance.InstanceId, instance.State.Name))
			}
		}
		current := verifiers.RunningInstanceIDs(instances)
		if !reflect.DeepEqual(current, workerIDs) {
			return StopTrying(fmt.Sprintf(
				"worker identities changed during the tag edit: before %v, after %v", workerIDs, current))
		}
		// Second pass — the retryable tag check on the running workers.
		for _, instance := range instances {
			if instance.State.Name != types.InstanceStateNameRunning {
				continue
			}
			actual, found := verifiers.InstanceTagValue(instance, key)
			if !found || actual != value {
				return fmt.Errorf("instance %s tag %s is %q (present=%t), expected %q",
					*instance.InstanceId, key, actual, found, value)
			}
		}
		return nil
	}, userTagPropagation, userTagPropagationPoll).WithContext(ctx).Should(Succeed(),
		fmt.Sprintf("pool %s workers must keep their IDs and carry %s=%q", d.poolID, key, value))
}

// tagChanges builds a nullable changes map from a desired delta.
func tagChanges(desired map[string]string) map[string]*string {
	changes := make(map[string]*string, len(desired))
	for key, value := range desired {
		v := value
		changes[key] = &v
	}
	return changes
}

// tagRestore builds the nullable changes map that restores an original tag
// set: every original key re-set, every test key deleted via JSON null.
func tagRestore(original map[string]string, testKeys ...string) map[string]*string {
	restore := make(map[string]*string, len(original)+len(testKeys))
	for key, value := range original {
		v := value
		restore[key] = &v
	}
	for _, key := range testKeys {
		restore[key] = nil
	}
	return restore
}

// mergeTags returns base with overrides layered on top.
func mergeTags(base, overrides map[string]string) map[string]string {
	merged := make(map[string]string, len(base)+len(overrides))
	for key, value := range base {
		merged[key] = value
	}
	for key, value := range overrides {
		merged[key] = value
	}
	return merged
}

var _ = Describe("AWS User Tags", labels.High, labels.Positive, labels.HCP,
	labels.CustomerFeatures, Serial, func() {
		It("should propagate cluster tag edits to running EC2 workers without replacing them", func(ctx context.Context) {
			d := setupUserTags(ctx)

			By("Snapshotting the original tag state")
			original, err := verifiers.GetClusterUserTags(ctx, d.tc.Connection(), d.clusterID)
			Expect(err).NotTo(HaveOccurred())
			Expect(original).NotTo(HaveKey(userTagClusterKey),
				"cluster fixture must not already carry the test tag")
			poolTags, err := verifiers.GetNodePoolUserTags(ctx, d.tc.Connection(), d.clusterID, d.poolID)
			Expect(err).NotTo(HaveOccurred())
			Expect(poolTags).NotTo(HaveKey(userTagClusterKey),
				"target pool must not override the cluster-level test tag")

			// Restore registered before the first edit so the original state —
			// including the row's usage-* provisioning tags — is recovered even
			// when an assertion fails, and verified against OCM. The restore
			// gets a finite deadline so a stalled OCM request cannot hang the
			// cleanup (the Eventually timeout does not bound the request).
			DeferCleanup(func() {
				restoreCtx, cancel := context.WithTimeout(context.Background(), userTagRestoreTimeout)
				defer cancel()
				// Ambiguous PATCH errors (applied but response lost, transient
				// OCM hiccup) retry within the deadline after reading the
				// current state: only a fixture still carrying the test tag
				// keeps retrying; permanent errors stay visible via the
				// final attempt's failure.
				Eventually(func() bool {
					if err := verifiers.UpdateClusterTags(restoreCtx, d.tc.Connection(), d.clusterID,
						tagRestore(original, userTagClusterKey)); err == nil {
						return true
					}
					current, readErr := verifiers.GetClusterUserTags(restoreCtx, d.tc.Connection(), d.clusterID)
					if readErr != nil {
						return false
					}
					_, stillEdited := current[userTagClusterKey]
					return !stillEdited
				}, userTagRestoreTimeout, userTagOCMPollInterval).Should(BeTrue(),
					"cluster tag restore must succeed or the fixture must already be clean")
				Eventually(func(ctx context.Context) (map[string]string, error) {
					return verifiers.GetClusterUserTags(ctx, d.tc.Connection(), d.clusterID)
				}, userTagOCMPollTimeout, userTagOCMPollInterval).WithContext(restoreCtx).Should(Equal(original),
					"cluster tags must return to the original set after the restore")
			})

			for _, value := range []string{"release-assurance", "user-tags"} {
				By(fmt.Sprintf("Setting cluster tag %s=%s and verifying propagation", userTagClusterKey, value))
				Expect(verifiers.UpdateClusterTags(ctx, d.tc.Connection(), d.clusterID,
					tagChanges(map[string]string{userTagClusterKey: value}))).
					NotTo(HaveOccurred(), "editing cluster tags via OCM")
				// OCM read-back is a step along the way, never the assertion.
				Eventually(func(ctx context.Context) (map[string]string, error) {
					return verifiers.GetClusterUserTags(ctx, d.tc.Connection(), d.clusterID)
				}, userTagOCMPollTimeout, userTagOCMPollInterval).WithContext(ctx).Should(
					Equal(mergeTags(original, map[string]string{userTagClusterKey: value})),
					"OCM must reflect the cluster tag edit")
				d.expectWorkerTags(ctx, userTagClusterKey, value)
			}
		})

		It("should propagate machine pool tag edits to running EC2 workers without replacing them", func(ctx context.Context) {
			d := setupUserTags(ctx)

			By("Snapshotting the original tag state")
			clusterTags, err := verifiers.GetClusterUserTags(ctx, d.tc.Connection(), d.clusterID)
			Expect(err).NotTo(HaveOccurred())
			originalPool, err := verifiers.GetNodePoolUserTags(ctx, d.tc.Connection(), d.clusterID, d.poolID)
			Expect(err).NotTo(HaveOccurred())
			// A key absent from the cluster set makes the pool's own tag
			// unambiguous in the effective view the API reports.
			Expect(clusterTags).NotTo(HaveKey(userTagPoolKey),
				"test key must not collide with an inherited cluster tag")
			Expect(originalPool).NotTo(HaveKey(userTagPoolKey),
				"target pool must not already carry the test tag")

			DeferCleanup(func() {
				restoreCtx, cancel := context.WithTimeout(context.Background(), userTagRestoreTimeout)
				defer cancel()
				// The pool GET returns the effective view — the pool's own tags
				// merged underneath the inherited cluster tags — so restoring
				// that whole snapshot would write inherited cluster entries
				// into the pool's own tag map, where they would override and
				// mask future cluster edits. The spec only ever set the test
				// key, so the restore is only its deletion; other keys were
				// never touched. The read-back below verifies against the
				// effective view, which must return to the original.
				// Ambiguous PATCH errors retry within the deadline after
				// reading the effective view; the delta stays deletion-only.
				Eventually(func() bool {
					restore := map[string]*string{userTagPoolKey: nil}
					if err := verifiers.UpdateNodePoolTags(restoreCtx, d.tc.Connection(), d.clusterID, d.poolID,
						restore); err == nil {
						return true
					}
					current, readErr := verifiers.GetNodePoolUserTags(restoreCtx, d.tc.Connection(), d.clusterID, d.poolID)
					if readErr != nil {
						return false
					}
					_, stillEdited := current[userTagPoolKey]
					return !stillEdited
				}, userTagRestoreTimeout, userTagOCMPollInterval).Should(BeTrue(),
					"machine pool tag restore must succeed or the fixture must already be clean")
				Eventually(func(ctx context.Context) (map[string]string, error) {
					return verifiers.GetNodePoolUserTags(ctx, d.tc.Connection(), d.clusterID, d.poolID)
				}, userTagOCMPollTimeout, userTagOCMPollInterval).WithContext(restoreCtx).Should(Equal(originalPool),
					"machine pool tags must return to the original set after the restore")
			})

			for _, value := range []string{"release-assurance", "user-tags"} {
				By(fmt.Sprintf("Setting pool tag %s=%s and verifying propagation", userTagPoolKey, value))
				Expect(verifiers.UpdateNodePoolTags(ctx, d.tc.Connection(), d.clusterID, d.poolID,
					tagChanges(map[string]string{userTagPoolKey: value}))).
					NotTo(HaveOccurred(), "editing machine pool tags via OCM")
				Eventually(func(ctx context.Context) (map[string]string, error) {
					return verifiers.GetNodePoolUserTags(ctx, d.tc.Connection(), d.clusterID, d.poolID)
				}, userTagOCMPollTimeout, userTagOCMPollInterval).WithContext(ctx).Should(
					Equal(mergeTags(originalPool, map[string]string{userTagPoolKey: value})),
					"OCM must reflect the machine pool tag edit")
				d.expectWorkerTags(ctx, userTagPoolKey, value)
			}
		})
	})
