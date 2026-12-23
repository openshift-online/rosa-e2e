//go:build E2Etests

package e2e

import (
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"

	"github.com/openshift-online/rosa-e2e/pkg/framework"
	"github.com/openshift-online/rosa-e2e/pkg/reporting"
)

const (
	autoscalingDiagnosticsWarning = "WARNING: autoscaling failure diagnostics could not be written, stage: "
	// A collector panic is contained here: a best-effort snapshot must not turn a failed
	// assertion into a panicking teardown that hides it.
	autoscalingStagePanicked = "collector-panicked"
	// Budget for the OCM read the snapshot annotates itself with. The spec's own polling
	// has already stopped by the time this runs, so the read is additional work and is
	// kept short: with the collector's own budget it stays well inside Ginkgo's
	// interrupt grace period, which this capture shares with the namespace deletion.
	autoscalingOCMTimeout = 4 * time.Second
)

// registerAutoscalingFailureDiagnostics arranges one best-effort snapshot for a failed
// HCP node pool autoscaling spec. It must be called after the workload namespace cleanup
// is registered: DeferCleanup runs callbacks in reverse order, so registering later makes
// the snapshot run earlier, while the load pods and their events still exist.
func registerAutoscalingFailureDiagnostics(tc *framework.TestContext, poolID, workloadNamespace string) {
	deferAutoscalingFailureDiagnostics(
		func(cleanup func()) { DeferCleanup(cleanup) },
		func() bool { return CurrentSpecReport().Failed() },
		func() error { return collectAutoscalingFailureSnapshot(tc, poolID, workloadNamespace) },
	)
}

// collectAutoscalingFailureSnapshot resolves the scope from whatever the spec managed to
// initialize. Management-cluster namespaces are absent whenever the spec ran without MC
// access, and the collector records those sections as unavailable instead of failing.
func collectAutoscalingFailureSnapshot(tc *framework.TestContext, poolID, workloadNamespace string) error {
	// No label selector: the namespace is created by this spec for this workload alone,
	// so listing it whole cannot drift away from the deployment's labels.
	scope := reporting.AutoscalingScope{
		WorkloadNamespace: workloadNamespace,
		NodePoolID:        poolID,
	}
	if namespaces := tc.HCPNamespaces(); namespaces != nil {
		scope.ClusterName = namespaces.ClusterName
		scope.HCNamespace = namespaces.HCNamespace
		scope.HCPNamespace = namespaces.HCPNamespace
	}
	// The OCM state is read only once the collector is known to have a scope to work
	// with, so a spec that failed before it had anything to read issues no request at
	// all. As a call argument it would be evaluated before the collector's own check.
	var state *reporting.OCMNodePoolState
	if tc.HCKubeClient() != nil && workloadNamespace != "" && poolID != "" {
		state = autoscalingOCMNodePoolState(tc, poolID)
	}
	return reporting.WriteAutoscalingFailureDiagnostics(context.Background(), tc.HCKubeClient(), tc.MCKubeClient(),
		tc.MCDynamicClient(), scope, state)
}

// autoscalingOCMNodePoolState re-reads the node pool the assertion polled, so the
// snapshot states the OCM replica view at teardown next to the cluster-side evidence. A
// failed or impossible read yields nil, which the collector records as unavailable.
func autoscalingOCMNodePoolState(tc *framework.TestContext, poolID string) *reporting.OCMNodePoolState {
	if tc.Connection() == nil || tc.Config() == nil || tc.Config().ClusterID == "" || poolID == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), autoscalingOCMTimeout)
	defer cancel()
	pool, err := framework.GetNodePool(ctx, tc.Connection(), tc.Config().ClusterID, poolID)
	if err != nil || pool == nil {
		return nil
	}
	state := reporting.OCMNodePoolState{
		ID:              pool.ID(),
		CurrentReplicas: pool.Status().CurrentReplicas(),
	}
	if autoscaling := pool.Autoscaling(); autoscaling != nil {
		state.AutoscalingMin = autoscaling.MinReplica()
		state.AutoscalingMax = autoscaling.MaxReplica()
	} else if replicas, ok := pool.GetReplicas(); ok {
		state.DesiredReplicas = &replicas
	}
	return &state
}

func deferAutoscalingFailureDiagnostics(register func(func()), failed func() bool, collect func() error) {
	register(func() { collectAutoscalingFailureDiagnostics(failed(), collect) })
}

// collectAutoscalingFailureDiagnostics runs the collector only for a failed spec and
// reports a stage name if no snapshot was written. It returns nothing: the spec's verdict
// is already decided and this capture must not change it.
func collectAutoscalingFailureDiagnostics(failed bool, collect func() error) {
	if !failed {
		return
	}
	stage := autoscalingDiagnosticsStage(collect)
	if stage != "" {
		GinkgoWriter.Println(autoscalingDiagnosticsWarning + stage)
	}
}

// autoscalingDiagnosticsStage names the stage that stopped the snapshot, mapping a panic
// onto its own stage. The stage always comes from a closed set, so no error text, path or
// API detail reaches the output.
func autoscalingDiagnosticsStage(collect func() error) (stage string) {
	defer func() {
		if recovered := recover(); recovered != nil {
			stage = autoscalingStagePanicked
		}
	}()
	return reporting.DiagnosticsStage(collect())
}
