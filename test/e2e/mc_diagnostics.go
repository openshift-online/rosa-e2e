//go:build E2Etests

package e2e

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	"github.com/openshift-online/rosa-e2e/pkg/framework"
	"github.com/openshift-online/rosa-e2e/pkg/reporting"
)

func registerMCFailureDiagnostics(tc *framework.TestContext) {
	deferMCFailureDiagnostics(func(cleanup func()) { DeferCleanup(cleanup) }, func() bool { return CurrentSpecReport().Failed() }, func() error {
		return collectMCFailureSnapshot(tc)
	})
}

// collectMCFailureSnapshot passes the resolved scope to the collector. A spec that failed
// before its HCP namespaces resolved sends an empty scope, which the collector rejects as
// a scope error rather than reading anything from the management cluster.
func collectMCFailureSnapshot(tc *framework.TestContext) error {
	var scope reporting.MCNamespaces
	if namespaces := tc.HCPNamespaces(); namespaces != nil {
		scope = reporting.MCNamespaces{HCPNamespace: namespaces.HCPNamespace, HCNamespace: namespaces.HCNamespace, ClusterName: namespaces.ClusterName}
	}
	return reporting.WriteMCFailureDiagnostics(context.Background(), tc.MCKubeClient(), tc.MCDynamicClient(), scope)
}

func deferMCFailureDiagnostics(register func(func()), failed func() bool, collect func() error) {
	register(func() { collectMCFailureDiagnostics(failed(), collect) })
}

func collectMCFailureDiagnostics(failed bool, collect func() error) {
	if !failed {
		return
	}
	// The stage comes from the collector's closed allowlist, so the warning says which
	// stage stopped the snapshot without ever emitting the error itself.
	if err := collect(); err != nil {
		GinkgoWriter.Println("WARNING: MC failure diagnostics could not be written, stage: " + reporting.DiagnosticsStage(err))
	}
}
