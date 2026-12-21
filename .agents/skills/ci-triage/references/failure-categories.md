# Failure categories

Classify every diagnosed failure into exactly one of these buckets. The
category determines the remediation route and, in the fix-proposer's terms,
which repo a fix lands in.

| Category | Signal | Action |
|----------|--------|--------|
| **Infra flake** | AWS API errors, timeouts, Boskos lease failures | Retry; no code change |
| **Test bug** | Ginkgo assertion failure in rosa-e2e or an operator e2e suite | Fix the test code in the owning repo |
| **OCP payload issue** | Conformance failures in OCP-owned tests on the latest nightly | Wait for a fixed payload, or skip-list the test if confirmed upstream |
| **Config drift** | Step-script errors, missing env vars, credential issues | Fix in the `openshift/release` step registry |
| **STS policy gap** | "Version X.Y may not have published policies" | Check the fallback logic in the account-roles step |
| **Cluster provisioning failure** | ROSA cluster create fails early | Check OCM staging health before touching tests |

Check [known-failures.md](known-failures.md) before deep analysis - a signal
that matches a known pattern is diagnosed by reference, not re-investigated.

All four classification buckets are fixable within the fix-proposer's
auto-fixable patterns; the category picks the repo, the fix-proposer picks
the patch.
