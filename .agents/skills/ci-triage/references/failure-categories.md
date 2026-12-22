# Failure categories

Classify every diagnosed failure into exactly one of these buckets. **The
category is assigned after investigating the failing behavior, never from the
signal alone** - a Ginkgo assertion failure is only a test bug once the
product has been shown to behave correctly; if the product genuinely returns
the wrong result, it is a **product regression** (its own row below), routed
to the owning service team, not a test change. The category determines the
remediation route and, in the fix-proposer's terms, which repo a fix lands
in.

| Category | Signal | Disposition |
|----------|--------|-------------|
| **Infra flake** | AWS API errors, timeouts, Boskos lease failures | **Retry** - no code change, no patch |
| **Test bug** | Ginkgo assertion failure where the product behaves correctly and the test is wrong (verify first) | **Patch**: fix the test code in the owning repo |
| **Product regression** | The product genuinely misbehaves (verified against expected behavior; not a test bug) | **Route**: file against the owning service team's component - never a test change |
| **OCP payload issue** | Conformance failures in OCP-owned tests on the latest nightly | **Patch** (skip-list) or **wait** for a fixed payload - only skip-list when the failure is confirmed upstream, not ROSA-specific |
| **Config drift** | Step-script errors, missing env vars, credential issues | **Patch**: fix in the `openshift/release` step registry |
| **STS policy gap** | "Version X.Y may not have published policies" | **Patch**: the account-roles fallback logic |
| **Cluster provisioning failure** | ROSA cluster create fails early | **Investigate**: OCM staging health first - not a patch and not a test problem |

Check [known-failures.md](known-failures.md) before deep analysis - a signal
that matches a known pattern is diagnosed by reference, not re-investigated
(the known-failure entry must still match the job, step and symptom, not just
a similar signal).

Only the **Patch** dispositions reach the fix-proposer. Product regressions
are filed against the owning service team (via the jira-implementer, with the
component set), infra flakes are retried by shepherding, and provisioning
failures route to a health investigation - sending any of those to the
fix-proposer produces a wrong fix.
