# Step 1b: Full two-way registry reconciliation

Run this source/config audit on every scheduled invocation, including all-green
health runs. It covers ALL tracked job families, not a fixed list of three HCP
FVT configs. Keep the pinned registry unchanged for this run's health
calculations; proposed registry edits take effect only after review and merge.

1. **Pin authoritative source and record completeness.** Resolve the current
   `openshift-online/rosa-e2e` main registry and current `openshift/release`
   default branch to commit SHAs using authorized source tools. Read files at
   those SHAs and record both audited SHAs, source paths, and any incomplete
   listings in the audit evidence. Confirm step 1's registry matches the pinned
   contents before proceeding. Use a complete source checkout or fully
   paginated repository/tree listings and file reads; never treat a truncated
   search result as a complete inventory. Fetch source once per snapshot, with
   a ten-minute reconciliation discovery budget. If a fetch is incomplete,
   forbidden, or times out, mark the affected coverage unverified and report
   the precise gap; do not infer absence or bypass the denial through other
   credentials, identities, or access paths. Continue independently verifiable
   corrections, not destructive guesses.

2. **Inventory every actual definition location.** Start from every category
   and `prow_job` in the current registry, then enumerate complete relevant
   Prow periodic definitions across `openshift/release`, including generated
   `ci-operator/jobs/` files and manually maintained definitions elsewhere in
   the repository. Resolve corresponding ci-operator configs, variant/branch
   metadata, test `as:` aliases, workflows and schedules rather than guessing a
   single filename or constructing all names with one template. Cover ROSA E2E
   staging/integration, hosted-operator upgrades, ALL OCM FVT
   HCP/Classic/GCP/OSDFM environments, HyperShift CI, HCP/Classic conformance,
   the separate CAPA variant, CLI, Terraform, GAP, SRE operator promotion tests
   and any additional families present in the registry. The family examples are
   not a permanent allowlist or a substitute for complete enumeration.

3. **Registry → source: audit EVERY tracked name.** Record an exact
   before/after disposition for every entry: exact match with definition path;
   proven rename with old/new names and public source/history evidence; proven
   removal; or unverified. Before claiming removal, search the complete
   relevant definition inventory and other actual locations for the exact old
   name, inspect the current producer config, and verify deletion/rename
   evidence. Missing one guessed file is not proof. Preserve the category and
   effective job/category `gating` override semantics for a proven rename. Run
   history is separate: an existing definition with genuinely empty history is
   an existing job with no runs, not a removed job. History fetch errors or
   forbidden/incomplete responses mean execution availability unverified, never
   no runs. Historical public run-history HTTP 403s do not block source
   reconciliation; do not repeat the earlier 182-job artifact probe sweep or
   retry a denied history read to establish definition existence.

4. **Source → registry: discover comparable missing coverage.** Compare
   current definitions in ALL relevant families against the full registry, not
   only known aliases or earlier spot checks. For every untracked candidate
   record its exact name, definition/config paths, workflow, actual schedule or
   verified external trigger, environment, supported version/topology,
   proposed category/scope, and inclusion or exclusion rationale. Include only
   tests/promotions demonstrably within documented registry scope. Explicitly
   exclude operational cleanup/lease utilities from E2E denominators; exclude
   unschedulable placeholders (including February-31 cron) and
   event-trigger-only candidates until actual trigger wiring and test scope are
   verified. Do not silently extend supported versions, topologies,
   environments or cross-major upgrade coverage. List these candidates and
   exact pending support decisions instead. Distinct repositories or
   simultaneous STS/GCP/HCP MC definitions are not duplicates or renames merely
   because names resemble each other.

5. **Verify gate evidence without changing gate policy.** Check actual
   authoritative gate consumers and trigger/deployment manifests, at recorded
   source revisions and only within existing access grants. For every audited
   gating claim, record that evidence or mark its actual gate role unverified;
   an existing registry marker preserves policy but is not independent proof of
   actual wiring. A job name containing `stage`, `gating` or `promotion`, a
   cron, or a generic bridge with an unspecified job parameter is not proof of
   deployed trigger wiring or a production gate. Preserve existing gating
   policy for proven renames; do not infer successor gate inheritance when an
   old job is removed or a topology/workflow changes. Require source evidence
   for every new category/scope and gating classification, including informing
   status. Use an explicit job-level `gating: false` for verified informing
   additions to a gating category, and mark pre-GA project-validation jobs with
   job-level `informing: true` so they stay out of pass rates (see step 3). If
   gate consumers, new classifications, or support scope remain materially
   ambiguous, leave the affected policy unchanged, separate safe edits, and
   report the exact pending choices and missing evidence rather than guess.

6. **Prepare one bounded, deduplicated remediation candidate.** Save a
   before/after audit covering all tracked names, all missing candidates and
   exclusions, replacement/deletion evidence, effective gating, source SHAs,
   and unresolved choices. Group compatible, verified registry corrections into
   a single reconciliation candidate for `openshift-online/rosa-e2e` main; do
   not alter release definitions, operational systems, bot configuration, or
   gate policy as part of this drift fix. Search open PRs by repository, head
   branch and reconciliation purpose, including PRs without `[rosa-ci-fix]`,
   before proposing a new one. Record a matching PR for reuse/update on its
   existing branch; do not create a duplicate or overwrite human work. If the
   PR listing is incomplete or forbidden, do not open a possibly duplicate PR.
   Submit the candidate to step 7's shared priority selection and ONE total
   newly opened PR budget, not an extra drift allowance. Check for concurrent
   registry/source or PR-head changes before editing; if the evidence is stale,
   defer rather than apply a stale destructive patch. Use existing repository
   generators/checks and the existing fork/PR authorization process; an
   approval requirement or denial is a reportable boundary, not permission to
   bypass it. Never merge or autoapprove.

7. **Report only actionable or materially incomplete drift.** Use a concise
   drift result and existing/new PR link, or a precise source/policy gap, as an
   optional clause in the existing footer (step 4). Put specific names,
   evidence, exclusions and deferred work in one threaded drift reply only when
   action or a material gap merits attention; use the existing
   `---THREAD_DETAILS---` / `---THREAD_BREAK---` mechanism, not a separate
   top-level message. Omit drift output when there is no actionable change or
   material incompleteness; unchanged, already-reported exclusions or policy
   questions alone do not justify repeat daily noise. Neither ordinary no-run
   data nor unavailable execution history is source drift. If a prior material
   gap is unchanged, keep its evidence without repeating an unchanged
   notification. Carry drift candidates through step 7 even if every health
   category is green.
