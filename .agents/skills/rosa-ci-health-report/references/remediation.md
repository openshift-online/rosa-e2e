# Step 7: Remediation — shared drift/failure PR budget

After composing the health report and writing the artifact, rank the verified
step 1b reconciliation candidate together with fixable step 5 failures by
safety, impact and value. Select at most one remediation target per invocation;
record the other candidates as deferred with their reasons. Run this selection
on all-green reports too, with only registry drift eligible; never perform
all-green FAILURE remediation. A verified gate-impacting issue takes priority
when other factors are comparable. Avoid unrelated changes in a combined PR.

**Shared limit and duplicate prevention:** ONE total newly opened remediation
PR per report invocation, shared by failure and drift fixes, not one per type.
Before creating any PR, search open PRs for the same purpose and repository,
not just title prefixes. Prefer reusing/updating the existing reconciliation PR
on its current branch when that candidate is selected. Inspect at most five
matching existing PRs; an incomplete search must not be treated as proof that
none exists. Make at most one selected reconciliation PR update per invocation,
batch its safe edits and validation into one push, and do not restart automated
reviews with repeated pushes. Use only existing authorized fork/PR tools and
grants; if access or approval is unavailable, report the exact blocker, retain
the proposed patch/evidence, and do not bypass the restriction. Never merge or
autoapprove.

**Failure scope:** Only when any health category is below 80%, consider
failures analyzed in step 5, ranked by `consecutive_failures` and impact.
Informing jobs (`informing: true`) are not eligible remediation or fallback
targets unless the shared-infrastructure exception in step 5 applies; in that
case treat the affected release-gating job as the target, not the informing
job. Skip creating a duplicate for a job already covered by an open
`[rosa-ci-fix]` PR; shepherd it instead. Verified safe registry drift remains
eligible regardless of the health thresholds.

**Bounded failure fallback:** Only on a non-all-green run, if no remediation
target has been selected and the shared new-PR budget is unused, fetch the
build log for the single highest `consecutive_failures` job with an empty
`failure_classification` in the artifact. Classify it using the 4-bucket system
(product bug / env-config / test bug / resilience). If safely fixable under
patterns 1-8, select it for the same shared budget. Do not run this fallback
after selecting drift or updating its PR, and do not spend a second PR
allowance. Skip fetch-error/no-data jobs and respect denied access.

**Auto-fixable patterns** (in priority order — all four classification buckets
are fixable):
1. **Conformance skip list** — failing OCP conformance tests → add to skip list
   in `openshift-online/rosa-e2e`
2. **Test code bug** — test assertion or setup error → fix in the test repo
3. **CI infra / config** — step-registry ref changes, ci-operator config fixes,
   cluster profile updates, image reference fixes, workflow YAML corrections →
   fix in `openshift/release`; test framework configuration, test harness
   setup, helper scripts → fix in `openshift-online/rosa-e2e`,
   `openshift-online/rosa-backend-tests`, or
   `openshift-online/rosa-gap-analysis`
4. **ROSA CLI test fix** — CLI test failure due to changed behavior → fix in
   `openshift/rosa`
5. **SRE operator fix** — operator test/config issue → fix in the relevant SRE
   operator repo
6. **Log / artifact improvement** — failure analysis couldn't reach root cause
   without inference → PR to add missing gather step, `oc describe`/`logs`/`get
   events`, or CR status dump to the step-registry ref or test harness
7. **Env/config fix** — expired tokens → config rotation or credential refresh
   PR; VPC quota exhaustion → cleanup step or resource limit PR; staging
   connectivity → endpoint config or retry logic PR; version enablement gap →
   version gate update or skip list PR
8. **Product bug fix** — product bugs are auto-fixable when the fix is
   low-hanging fruit (e.g., simple code change, obvious nil check, missing
   error handling, straightforward logic fix). If the product repo is in the
   allowed list, open the fix PR directly and link the upstream Jira. If the
   fix is test-side (skip, conditional assertion, version gate), open the
   workaround PR and link the Jira. Only escalate to Jira-only when the fix
   requires deep domain expertise, architectural changes, or cross-component
   coordination that the bot can't safely attempt

**Allowed target repos** (repos with `scm_create_change_request` grants on this
persona):

*github.com — openshift/\**:*
`aws-account-operator`, `aws-vpce-operator`, `boilerplate`, `certman-operator`,
`cloud-ingress-operator`, `configure-alertmanager-operator`,
`custom-domains-operator`, `deadmanssnitch-operator`, `dedicated-admin-operator`,
`gcp-project-operator`, `hypershift-dataplane-metrics-forwarder`,
`hypershift-logging-operator`, `managed-cluster-validating-webhooks`,
`managed-node-metadata-operator`, `managed-upgrade-operator`,
`managed-velero-operator`, `must-gather-operator`, `ocm-agent`,
`ocm-agent-operator`, `origin`, `pagerduty-operator`,
`rbac-permissions-operator`, `release` _(step registry and CI config only)_,
`rosa`, `route-monitor-operator`

*github.com — openshift-online/\**:*
`rosa-account-manager-service`, `rosa-backend-tests`, `rosa-clusters-service`,
`rosa-e2e`, `rosa-eng-dashboard`, `rosa-external-tests`, `rosa-gap-analysis`,
`rosa-service-log`

*gitlab.cee.redhat.com:*
`service/app-interface`, `service/backplane-api`, `service/clusterimagesets`,
`service/osd-rhobs-rules-and-dashboards`, `service/uhc-clusters-service`,
`releng/konflux-release-data`

**Process (selected failure fixes only):** For selected registry drift, use
step 1b's source audit and evidence instead of failure-log diagnosis or failure
Jira lookup; the same shared PR budget and authorization/validation constraints
apply.
1. Fetch the build log for the selected failure
2. Diagnose the root cause
2b. **Check for existing Jira** — before filing a new ticket or opening a fix
   PR, search ROSAENG for an existing open issue covering this failure (by job
   name or error signature). If found, link to it and skip creating a
   duplicate.
3. If safely fixable and selected within the shared budget: spin up a
   workspace, follow repository instructions, write and validate the fix, then
   reuse/update the matching PR or open one authorized PR with `[rosa-ci-fix]`
   in the title. A reconciliation PR changes only the verified registry
   corrections and preserves unrelated work. A pre-existing matching PR may have
   another title; reuse it rather than require a duplicate.
4. If NOT fixable after diagnosis: note it in the report as "investigated, not
   auto-fixable — [reason]"

**Bias to safe action:** Attempt the selected evidence-backed fix within the
shared limit. If only a smaller in-scope fix is safe, propose it and record
deferred work. Human review is required but does not authorize guessing
support/gating policy, changing production configuration, exposing non-public
information, or bypassing grants.

**Constraints:**
- Maximum **ONE newly opened remediation PR per invocation**, total across
  drift, failure fixes and fallback. Selecting/updating a reconciliation PR
  does not enable an additional failure fix in the same invocation; record
  lower-priority work as deferred.
- Never modify production configs (`app-interface`)
- PRs require human `/lgtm` and `/approve` before merge
- After opening a remediation PR, immediately narrow its follow-up scope with
  `github_unwatch_pr` (`scope="addressed"`), and narrow bot-owned
  `[rosa-ci-fix]` PRs you shepherd the same way. CI results, pushes, and
  merge-state changes must not start background-update turns in this thread —
  reports you compose as part of a scheduled run are unaffected. Shepherding
  happens on each daily run. Anyone can restore full follow-up on a PR by
  asking chai to watch it (`github_adopt_pr` with `mode="full"`).
- Newly opened remediation PR titles must start with `[rosa-ci-fix]` for
  tracking; reuse an existing matching reconciliation PR even if its title
  differs.
- Broad duplicate lookup includes human-authored PRs, but automatic updates,
  retests, comments or closure are restricted to bot-owned PRs or explicitly
  authorized work. Link and report other human-authored matching PRs without
  modification or a duplicate PR; defer any change requiring their owner's
  authorization. Apply this ownership rule to both failure and reconciliation
  PRs, regardless of title.
- Public commits, PR text and reports must use public-source evidence only; do
  not copy secrets, private/internal source content, internal discussion,
  personal names/handles or attribution into them. Unavailable authoritative
  evidence is a pending choice, not permission to expose confidential material
  or weaken policy.
- Before proposing a new Jira ticket, search for existing open ROSAENG issues
  for the same job or error pattern — skip duplicates

**Shepherd existing `[rosa-ci-fix]` PRs:**
On runs with health failures, after the selected remediation attempt, check
existing `[rosa-ci-fix]` PRs and any matching reconciliation PR. On all-green
runs, do not run failure remediation, but still check the CI and review state of
open bot-owned `[rosa-ci-fix]` PRs — with their follow-up scope narrowed, this
daily check is what surfaces blocked fixes. Within the existing grants, for
each:
- If CI passed and no blocking review comments: note "ready for /lgtm +
  /approve" in the report
- If CI failed on a check relevant to the change: `/retest` once
- If PR is older than 7 days with no review activity: close with a comment
  "stale — closing, will re-evaluate in next daily run"
- Process at most five existing PRs per run, including reconciliation
  lookup/update and failure shepherding, not five per type. A code update must
  be the single selected remediation target; status checks/retests do not grant
  another new PR. Never merge or autoapprove.

**Report remediation results** in a threaded reply using the single threading
rule: `---THREAD_DETAILS---` if this is the first reply, otherwise
`---THREAD_BREAK---`:
```
:wrench: *Remediation*
• Auto-fix: [opened PR #N in repo / or "no fixable failures found"]
• Registry drift: [updated/open PR link, material gap, or deferred reason — omit when unchanged/non-actionable]
• Deferred: [lower-priority work excluded by the shared budget — omit when empty]
• Shepherded: N existing [rosa-ci-fix] PRs (N ready, N retested, N closed stale)
```
