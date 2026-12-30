//go:build E2Etests

package e2e

import (
	"context"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/ginkgo/v2/types"

	"github.com/openshift-online/rosa-e2e/pkg/framework"
	"github.com/openshift-online/rosa-e2e/pkg/reporting"
)

// registerHCPHealthFailureDiagnostics arranges for one best-effort control-plane snapshot
// to be written as the current spec ends, and only when that spec failed. observation is
// the HostedCluster the verifier's verdict was computed from, so the artifact can report
// the conditions that were actually judged rather than a later re-read.
func registerHCPHealthFailureDiagnostics(tc *framework.TestContext, observation *reporting.HostedClusterObservation) {
	deferHCPHealthFailureDiagnostics(func(cleanup func()) { ginkgo.DeferCleanup(cleanup) }, func() bool { return ginkgo.CurrentSpecReport().Failed() }, func() error {
		return collectHCPHealthFailureSnapshot(tc, observation)
	})
}

// collectHCPHealthFailureSnapshot passes the resolved scope to the collector. The spec
// registers this cleanup only after its namespaces resolve; the guard below keeps an
// unresolved scope from reaching the management cluster if that ever changes.
func collectHCPHealthFailureSnapshot(tc *framework.TestContext, observation *reporting.HostedClusterObservation) error {
	var scope reporting.HCPHealthScope
	if namespaces := tc.HCPNamespaces(); namespaces != nil {
		scope = reporting.HCPHealthScope{HCNamespace: namespaces.HCNamespace, HCPNamespace: namespaces.HCPNamespace, ClusterName: namespaces.ClusterName}
	}
	return reporting.WriteHCPFailureDiagnostics(context.Background(), tc.MCKubeClient(), tc.MCDynamicClient(), scope, observation)
}

func deferHCPHealthFailureDiagnostics(register func(func()), failed func() bool, collect func() error) {
	register(func() { collectHCPHealthFailureDiagnostics(failed(), collect) })
}

// hcpHealthDiagnosticsWarning prefixes the only line this cleanup ever emits. Its stage
// comes from reporting.DiagnosticsStage for a returned error and is the fixed literal
// hcpHealthStagePanicked for a recovered panic, so the vocabulary stays closed.
const (
	hcpHealthDiagnosticsWarning = "WARNING: HCP health failure diagnostics could not be written, stage: "
	hcpHealthStagePanicked      = "collector-panicked"
)

func collectHCPHealthFailureDiagnostics(failed bool, collect func() error) {
	if !failed {
		return
	}
	// A snapshot is evidence, never a verdict. The collector runs only for a spec that
	// has already failed, so it cannot turn a passing spec red; containing a panic here
	// additionally keeps it from adding a second failure that would compete with the
	// spec's own assertion in the report. The recovered value decides nothing beyond
	// whether to warn and is never printed: a panic payload is arbitrary text that has
	// been through no projection. Ginkgo signals Fail, Skip and AbortSuite by panicking
	// with a types.GinkgoError, which is control flow rather than a collector defect, so
	// it is passed on untouched should the collection path ever acquire an assertion.
	defer func() {
		recovered := recover()
		if recovered == nil {
			return
		}
		if _, ginkgoControlFlow := recovered.(types.GinkgoError); ginkgoControlFlow {
			panic(recovered)
		}
		ginkgo.GinkgoWriter.Println(hcpHealthDiagnosticsWarning + hcpHealthStagePanicked)
	}()
	// The stage comes from the collector's closed allowlist, so the warning says which
	// stage stopped the snapshot without ever emitting the error itself.
	if err := collect(); err != nil {
		ginkgo.GinkgoWriter.Println(hcpHealthDiagnosticsWarning + reporting.DiagnosticsStage(err))
	}
}
