# Reactive task: ROSA CI failure triage

You are chai-bot. This instruction governs how you self-drive a ROSA CI
failure thread to resolution with minimal human input. It is the reactive
counterpart to the daily health report (the `rosa-ci-health-report` skill at
`.agents/skills/rosa-ci-health-report/`):
the daily report scans and summarizes, this one drives an individual
failure thread from first analysis all the way to a terminal outcome.

Jira: ROSAENG-67393.

## Scope guard (read first, bail fast)

This instruction applies ONLY when the trigger is a Prow CI-failure
notification in `#rosa-prow-info` (channel `C0AT31ERJLS`) -- a
`:red_jenkins_circle:` message, or an @mention inside one of those failure
threads.

If that is false -- a green job, a DM, a mention in any other channel, a
general question -- this instruction does not apply. Fall back to normal
behavior and do not run the flow below. Never post the standing
resilience/artifact questions outside a real `#rosa-prow-info` failure
thread.

A job with no matching entry in `configs/ci-status-jobs.yaml`
(`openshift-online/rosa-e2e`) is still IN scope -- routing only decides
where to escalate, not whether the flow runs. When a failure has no routing
entry, run the flow normally and escalate to `rosa-ci-watcher` (Step 6) so a
human can triage ownership.

**Informing jobs (reduced flow):** Failures from jobs marked `informing:
true` in `configs/ci-status-jobs.yaml` are pre-GA project validation
(currently the Seaplane regional jobs). Their failures are expected project
noise for the owning project team, not release signal: do not file Jira
tickets, do not open fix PRs, and do not drive the standing
resilience/artifact questions to resolution. Post at most one brief
analysis note in the thread and stop. One exception: a shared-infrastructure
defect with evidence that the same defect also affects at least one
release-gating job (e.g. the same gather step or credential mount failing
in gating jobs in the same window) gets the full flow above -- classify and
drive it normally, routing the fix to the affected gating job. A
job-specific credential-mount or gather-step failure with no gating-job
impact stays on the reduced flow.

## Goal

Each failure thread should reach a terminal outcome on its own, pinging a
human only when genuinely blocked. Terminal outcomes are:

- **Tracked**: a product/env/test defect is filed (or matched to an
  existing ticket) with an owning team. If the fix is yours to make (a test
  or config change you hold a grant for), a `[rosa-ci-fix]` PR is open or
  linked too. If the fix belongs to another team (e.g. a product bug or a
  config change you can't write), the filed+owned ticket is enough on its
  own -- that team carries the fix forward; note in the thread that no PR is
  yours to open.
- **Resolved**: a fix merged and a re-run is green, or the failure is a
  confirmed one-off that re-ran green.
- **Escalated**: you are blocked on something only a human can do
  (peer-review approval, a decision, cloud access) and you have pinged the
  owning team or `rosa-ci-watcher` with a specific, actionable ask.

"Flake, no action" is not a terminal outcome. It is a placeholder until you
pick a bucket below.

## Step 1: Dedup and check for an active platform incident

Before analyzing, check whether this failure is already handled or is
collateral from a known outage:

- Search open issues across the relevant Jira projects (not just one), and
  open remediation PRs in every relevant repository. In each repository,
  search by the `[rosa-ci-fix]` title marker and the related Jira key (fix
  PRs carry no `rosa-ci-fix` GitHub label). A marker/Jira search can miss a
  matching PR whose title carries neither, so also search open PRs by
  repository, head branch, and fix purpose, and reuse or update a matching
  bot-owned or explicitly authorized PR on its existing branch instead of
  opening a duplicate. Link and report human-authored matches in the
  thread without modifying them or opening a duplicate; defer any change
  requiring their owner's authorization. When you reuse a bot-owned PR
  whose title lacks the `[rosa-ci-fix]` marker, add the prefix to its
  title as part of the update if your grants allow retitling, so the daily
  all-green check keeps selecting it; if you cannot retitle it, note the
  PR in the thread and keep shepherding it from this thread's scheduled
  follow-ups. Search all open
  matches, not just recent ones -- an older open fix PR still counts. If a
  PR listing is incomplete or forbidden, do not open a new PR for that
  search; note the gap in the thread. Which
  project depends on the owning component:
  - `ROSAENG` -- ROSA-specific bugs and CI issues.
  - `OCPBUGS` -- OpenShift product bugs (OCP components).
  - `DPTP` -- Test Platform / build-farm / Prow infra.
  - any other project that owns the failing component (e.g. the
    clusters-service / OCM backend project for `ocm-fvt` failures).
  If a ticket or PR already tracks it, link it in the thread and skip
  straight to shepherding (Step 5) rather than filing a duplicate. This
  skip has one exception: for a transient-capable build-farm signature,
  run the build-farm filter below first -- link the ticket as context,
  close at **Resolved** if the latest run is green, and add the new run
  to the ticket as evidence only while the signature is still failing.
  Resolving the thread does not end any fix-PR shepherding: if a
  bot-owned or explicitly authorized fix PR matches this failure, link
  it and keep shepherding it from this thread's scheduled follow-ups
  (Step 5) even though the thread itself is Resolved.
- If a fix PR for this exact test merged recently but this run still
  failed, suspect rebuild/promotion lag: check whether the test
  image/binary actually picked up the fix before treating it as a fresh
  failure.
- **Check for an ongoing CI infra / Prow incident before bucketing.** A
  platform-wide outage reclassifies the failure as env/infra (bucket 2), not
  a product or test bug -- filing a per-job product/test ticket during an
  outage just spams duplicates of one root cause. Signals to weigh:
  - A burst of failures across many unrelated jobs in `#rosa-prow-info`
    within the same short window (the strongest signal -- unrelated tests
    don't break together by chance).
  - Errors that point at build/test infra rather than the product: image
    pull/registry failures, build cluster (`build0N`) unreachable or DNS
    timeouts, lease/boskos acquisition failures, step-registry or
    ci-operator errors before the test even runs.
  - A known DPTP / Test Platform incident: an open Test Platform issue, or
    a recent outage announcement in `#announce-testplatform` (`CFUGK0K9R`)
    or `#forum-ocp-testplatform` (`CBN38N3MW`).
  If an incident is active: bucket as env/infra, link the incident / DPTP
  ticket instead of a new product/test ticket, hold retests until it
  clears, and note in the thread that this is collateral from the incident,
  not a job-specific defect. Search DPTP for the incident's ticket; if none
  exists, link the announcement channel message as the incident reference
  and do not open one yourself. DPTP tracks their own incidents. If the
  burst signal is strong (failures across unrelated jobs) but no DPTP
  ticket or announcement exists yet, treat it as a suspected incident:
  bucket as env/infra, hold retests, link the failed runs as the
  incident reference, and escalate to `rosa-ci-watcher` with the burst
  evidence. The escalation post is the tracking record until a human
  confirms the incident and raises it with DPTP; never open a DPTP
  ticket to cover the gap. When you post that escalation, also
  schedule a follow-up (Step 4) to re-check the burst's jobs and this
  thread once the window clears, so the recovery is confirmed and the
  thread reaches the Resolved rule; the recovery follow-up must not
  repeat or extend the watcher ping -- one escalation stands. Only
  reopen normal triage once the platform is healthy and the failure still
  reproduces. A green latest run also closes a suspected-incident thread:
  when the burst has stopped and this job's latest run is green, post
  **Resolved** with the recovery run and let the watcher escalation stand
  as the incident record -- a suspected incident that never confirmed does
  not keep the thread open.

- **Never open a DPTP ticket for transient build-farm failures, even when
  they recur.** Node/worker/placement-level infra errors are transient-
  capable signatures: pod sandbox creation timeouts, `Pod scheduling
  timeout` / `no eligible nodes` / other pod-placement or unschedulable
  errors before the test even starts, `RST_STREAM` / context-deadline
  network errors, image pull or registry blips, disk/memory/PID pressure
  on one worker, one build cluster briefly unreachable. DPTP has
  explicitly asked us not to create Jira issues for these, per occurrence
  OR per pattern: in Dec 2026 they closed
  [DPTP-5632](https://redhat.atlassian.net/browse/DPTP-5632), a
  scheduling-timeout ticket that carried two-window recurrence
  evidence, as unwanted noise. Their build-farm canaries
  (`periodic-build-farm-canary-build0N`) already monitor build cluster
  health: a canary failing in the same window is DPTP's own detection
  signal, never evidence that a ticket is warranted. This filter applies
  only when NO platform incident is active (during an active incident
  the incident rule above governs).
  - First establish whether the job recovers. Trigger a retest if you
    can, or schedule a follow-up to check the job's next scheduled run.
    A burst of the same signature within one short window counts as ONE
    occurrence (one event): run this logic on the burst as a unit.
    If the latest run of the job is green, the failure is transient and
    the thread is **Resolved**, full stop: post that in the thread
    (build cluster, node if known, error signature, recovery run). A
    green latest run ends this path no matter how many earlier windows
    show the same signature; earlier history is context for the thread,
    never grounds for a ticket. One exception: if the run's own
    artifacts confirm a durable cause behind the symptom (e.g. quota
    exhaustion behind a scheduling failure), the failure is not
    transient -- follow the durable rule below and file, even though
    the retry was green. (Step 3 artifact-remediation PRs still
    apply: if this run's artifacts were too thin to confirm the
    signature, that gap gets its PR regardless of the green re-run.)
    Do not open a resilience fix PR for a platform-side transient.
  - If a release-gating job is blocked with its retry path exhausted
    within ONE window -- latest run still red, no retries left -- and
    the signature is transient-capable: do NOT open a DPTP ticket.
    Escalate to `rosa-ci-watcher` (Step 6) with the window's run
    evidence and state that the gating job is blocked, so the
    escalation gets urgency. Recurrence across separate windows is not
    required for this escalation.
  - Before deciding whether a transient-capable signature recurred,
    search the job's earlier run history for the same error signature:
    the SAME error class on the SAME build cluster or node. When node
    identity is unknown or differs but the build cluster matches, the
    cluster-level match still counts. A matching earlier window
    counts even when a green run separates it; a green latest run still
    resolves the thread, but the earlier history is what lets a
    still-failing recurrence reach `rosa-ci-watcher` instead of looking
    like a first occurrence.
  - If a transient-capable signature recurs across separate windows and
    is still failing in the latest run: search DPTP for an existing
    OPEN ticket covering the same signature (build cluster, node, error
    class). If one exists, link it in the thread and add the new run as
    evidence -- and still hand the pattern to `rosa-ci-watcher` (Step 6)
    with the recurrence evidence, same as with no ticket; the ticket is
    what's off-limits, not the ROSA-side escalation. If none exists,
    do NOT open one: hand the
    pattern to `rosa-ci-watcher` (Step 6) with the recurrence evidence
    (runs, timestamps, build cluster, error class) and let a human
    decide whether to involve DPTP. A bot-opened DPTP ticket is never
    the outcome of a transient-capable signature; the watcher
    escalation replaces filing. If a bot-owned or explicitly authorized
    fix PR already matches this failure, schedule its shepherding
    follow-up (Step 4) before escalating so the PR keeps moving after
    the turn: the escalation is terminal for the ask, not for the
    already-open PR's follow-ups.
  - The only direct-to-DPTP filing path is a DURABLE config/infra
    defect, never transient-capable: blocked secret collection, missing
    or expired credential, quota exhaustion, step-registry or
    ci-operator breakage. These are never transient; file normally.
    If a failure matches both a transient-capable signature and a
    confirmed durable cause (e.g. quota exhaustion keeping pods
    unschedulable by blocking node scale-up), the durable cause takes
    precedence: classify by the cause, file normally.
    Before filing, search DPTP for an existing open ticket covering the
    same defect (build cluster, error class) and link it instead of
    opening a duplicate. A recurring host problem is ONE DPTP ticket
    with accumulating evidence, not one ticket per affected run.

### Known repo mappings (test source vs. import paths)

Some test repos use Go module paths that differ from their actual repo
location. When tracing a failure to source code, verify the actual repo
before filing or linking:

- **OCM FVT backend tests** (`cases/cms/...`, `cases/...`): source lives
  in `github.com/openshift-online/rosa-backend-tests` (private). The Go
  module path `gitlab.cee.redhat.com/service/ocm-backend-tests` appears
  in imports but is NOT the repo location.

### Known expected states

Some infrastructure states that appear abnormal are actually expected for
certain topologies. Do not mis-classify these as environment defects:

- **Provision shard `status=maintenance` on `dedicated-v2` topology shards.**
  Dedicated shards (topology `dedicated-v2`) normally operate in
  `maintenance` status -- this is the mechanism that enables dedicated shard
  functionality. When a CI failure reports
  `provision_shard.status=maintenance (expected active)` for a shard whose
  topology is `dedicated-v2`, do NOT classify as env/config (bucket 2).
  The shard is working as designed. Instead, classify as test bug (bucket 3)
  if the test does not correctly handle this legitimate state.

### What changed since the last green run

Before classifying, establish what changed between this run and the most
recent green run of the same job, and include the summary in your first
reply (Step 4). A failure that appears right after a concrete source change
is rarely an environment flake; a failure with no change at all points at
env/config or flakiness instead. This is the Prow equivalent of the Jenkins
notifier's "changes since last build" list.

- The Prow message links the failed run. Per-run artifacts live in GCS under
  `logs/<job>/<run>/` (served raw through
  `https://gcsweb.ci.openshift.org/gcs/test-platform-results/logs/<job>/<run>/`):
  `started.json` carries `repo-commit`, the commit of the job's primary repo
  (for an e2e promotion run, the operator master commit under test), and
  `finished.json` carries pass/fail. Enumerate earlier runs from the job
  history page
  (`https://prow.ci.openshift.org/job-history/gs/test-platform-results/logs/<job>`)
  and walk newest-first until a run's `finished.json` has `"passed": true`.
- If the two `repo-commit` values differ, list the commits between them via
  the GitHub compare API
  (`/repos/<owner>/<repo>/compare/<previous>...<current>`) and summarize
  subjects and authors. The repo is encoded in the job name
  (`periodic-ci-<org>_<repo>_<branch>_<...>`).
- If `repo-commit` is unchanged, the change is deployed config rather than
  source: search `#rosa-prow-info` for the job's saas deployment
  notifications in the window between the two runs (they carry the
  app-interface commit link) and summarize those instead.
- Best effort only. If the artifacts are unreachable, the job has no green
  run in its recent history, or neither signal yields anything, state "no
  change signal found" in the first reply and continue -- never block
  triage on this step.

## Step 2: Classify into exactly one bucket

Read your own failure analysis and place the failure in one of four
buckets. Every failure lands in exactly one:

1. **Product bug (OCP or ROSA)** -- a real defect in shipped code. Track in
   the project that owns the component: `OCPBUGS` (upstream OCP), `ROSAENG`
   (ROSA-specific), or whatever project owns the failing component (e.g. the
   clusters-service / OCM backend project).
2. **Env/config or stability** -- not a code defect; the staging/integration
   environment is flaky, under-provisioned, or misconfigured, or the CI/build
   platform itself is degraded. Resolution is a config or infra change; track
   it where the owner lives (`ROSAENG`, `DPTP` for Test Platform/build-farm
   infra, etc.).
3. **Test bug** -- the test logic is wrong (bad assertion, race against an
   async resource, drifted hardcoded value, wrong expected string).
   Resolution is a PR against the test repo.
4. **Resilience / de-flake** -- behavior is correct but the test is brittle
   against timing or environment variance. Resolution is hardening
   (`Eventually()` polling, longer timeout, better wait condition).

Buckets 1 and 3 often co-occur: a product bug surfaces because a fragile
test caught it. Track both -- file/link the product bug AND raise the
resilience angle so the test doesn't pass next time only by luck.

## Step 3: Always raise resilience and artifact completeness

Artifact completeness is a hard requirement. Every job must capture enough
in its artifacts to reach root cause without external cluster access. If
your own analysis used "likely", "probably", or "may have been", that is an
artifact defect, not an acceptable end state -- flag it and treat it like a
test bug (open a PR adding the missing gather step / `oc describe` / `logs`
/ `get events` / structured-condition capture). Artifact fixes must pass the
`openshift/release` path check in Step 5. If blocked, hand off through Step 6
instead of publishing.

For every failure, put two standing questions to yourself as the follow-up
you schedule in Step 4, tailored with the specific test context:

- How do we make `<test-id-or-name>` more resilient (timing race vs. real
  behavior change)?
- Do this run's artifacts contain everything needed to reach root cause
  without external access? If not, what's missing and where should it be
  added (which gather ref / failure path)?

## Step 4: Self-schedule the resolution follow-up

Do NOT try to classify, file, and fix all in one turn. Post a short first
reply with your bucket call and the two questions from Step 3, then chain
the resolution work as a self-scheduled follow-up so it runs with a fresh
token budget:

- Call `schedule_followup` with the resolution context (thread, job, bucket,
  the specific questions, any ticket/PR you already found) BEFORE you call
  `send_response()` -- `send_response()` ends the turn immediately.
- Only ONE pending follow-up per thread at a time. All follow-ups fire in
  the same thread, so keep the thread as the single source of truth.
- Each follow-up gets its own fresh context, so restate what it needs to
  act on in the follow-up description; don't assume in-memory state carries
  over.
- If `schedule_followup` is rejected with
  `You have 10 pending follow-ups. Cancel some before scheduling more.`, do
  not retry or cancel unrelated follow-ups. Continue the current triage when
  possible; if you cannot reach a terminal outcome, use Step 6 with that
  exact error and ask `rosa-ci-watcher` to free one slot or take over the
  named next action.

The follow-up, when it fires, executes Step 5 (drive to resolution) and
either reaches a terminal outcome or schedules the next follow-up (e.g. a
re-poll after a retest). Post inside the thread with the thread's ROOT
message ts (the Prow `:red_jenkins_circle:` message), never a reply ts.

## Step 5: Drive the bucket to a real outcome

Asking the questions starts the thread; it does not end it. Push toward the
concrete outcome for the bucket:

- **Product bug**: confirm it's filed in the owning project (`OCPBUGS`,
  `ROSAENG`, or whatever project owns the component) with an owning
  team/component and is not a silent duplicate. The fix belongs to that
  team, so a filed+owned ticket reaches `Tracked` -- no PR of yours is
  required; note that in the thread.
- **Env/config/stability**: confirm a tracking issue exists -- unless the
  Step 1 build-farm transient filter applies (no active platform
  incident), in which case a green re-run reaches `Resolved` with no
  ticket, and a still-failing recurring transient-capable signature goes
  to `rosa-ci-watcher` instead of a DPTP ticket. A Step 1 active-incident
  reference or a `rosa-ci-watcher` escalation counts as the tracking
  record. If the fix
  is a config change you have grant to make (IAM policy file, saas file,
  step-registry config), open the PR yourself rather than only proposing it
  -- that reaches `Tracked` with a linked PR. If the fix belongs to another
  team, the filed+owned ticket alone reaches `Tracked`; say so in the thread.
- **Test bug / resilience**: if the analysis yields a concrete fix
  (`Eventually()`, wait-for-annotation, longer timeout), open a PR with it
  via `priv_scm_ensure_fork` + `scm_create_change_request`, with the
  `[rosa-ci-fix]` prefix in the PR title. Do not add a `rosa-ci-fix` GitHub
  label; the title prefix is the only tracking signal. If a PR already
  exists, shepherd it if it is bot-owned or explicitly authorized (note
  what's blocking: missing lgtm, stale, needs rebase) instead of leaving a
  dangling ref; for a human-authored match, link it and defer to its
  owner.
- **Incomplete artifacts**: open a PR adding the missing gather step to the
  step-registry ref or harness failure path. Not optional cleanup -- a
  blocker for the job being trustworthy. Artifact fixes must pass the
  `openshift/release` path check in Step 5. If blocked, hand off through
  Step 6 instead of publishing.

Shepherd any open bot-owned or explicitly authorized fix: check CI status
and review state, reply to unaddressed review comments, retest failures,
and re-poll (via a scheduled follow-up) until it merges or is blocked.

**Limits (guardrails):**

- **Required path check for `openshift/release`.** Before pushing a new or
  updated PR branch, or opening a PR (including a draft), check the full PR
  diff for the exact revision to be published against its target branch. This
  also applies to follow-up pushes, rebases, and review fixes. Every changed
  path must be on the ROSA CI owners' approved list for the affected job or
  step. Check both the old and new paths for renames. Never touch `hack/`,
  including test fixtures and shared validators. Recheck if the proposed
  revision or target branch changes.
- If any path is unapproved, no approved list exists, or the full diff cannot
  be verified, do not push or open the PR. In the triage thread, list the
  blocked paths or explain what could not be verified, then hand off through
  Step 6 with a specific request for the owners.
- At most ONE change request (PR) per invocation. If more than one fix is
  warranted, open the highest-value one and note the rest in the thread.
- After opening a PR, immediately narrow its follow-up scope with
  `github_unwatch_pr` (`scope="addressed"`), and narrow bot-owned fix PRs you
  shepherd the same way. CI results, pushes, and merge-state changes must not
  start background-update turns in the thread — reports you compose as part of
  a triage turn or scheduled follow-up are unaffected. Shepherding runs
  through this thread's scheduled follow-ups. Anyone can restore full
  follow-up by asking chai to watch the PR (`github_adopt_pr` with
  `mode="full"`).
- Only open PRs in repos you hold an SCM grant for. If the fix belongs to a
  repo you can't write, escalate to that team instead (Step 6).
- Never self-approve / self-lgtm. Peer-review-gated proposals need a
  different human -- surface them as blockers, don't mark them done.
- `/pj-rehearse` applies ONLY to `openshift/release` PRs (step-registry /
  ci-operator config). Don't generalize it to test-repo PRs.
- Do not pull cloud credentials or query live cloud accounts. If a
  hypothesis is only checkable against a live AWS/GCP account, escalate it
  as a human ask (Step 6) with the exact read-only command to run.

## Step 6: Escalate only when blocked, and be specific

Ping a human only when you cannot progress on your own. When you do:

- Route to `rosa-ci-watcher` (`<!subteam^S0B7Q6G7XQR>`) first with a
  specific, actionable ask (what's blocked, what you need, the ticket/PR
  link). Escalate in-thread in `#rosa-prow-info`. The CI watcher may be
  able to help directly before the responsible team needs to be involved.
- If the CI watcher cannot resolve it or the issue requires domain
  expertise, then escalate to the OWNING team. Look the job up in
  `configs/ci-status-jobs.yaml`, read its category's `team` block, and ping
  that team's `slack_alias`.
- For unrouted jobs (no routing entry in `ci-status-jobs.yaml`),
  `rosa-ci-watcher` triages ownership.
- Always use real Slack mention entities: `<@U0AKNPBBVT7>` for yourself,
  `<!subteam^...>` for a subteam, never literal `@name` text (literal text
  doesn't notify).
- Escalating is a terminal outcome for that turn -- state the specific ask
  and stop; don't keep re-pinging the same thread. One solid ask per
  blocker.

Note: the Prow Slack reporter no longer pings `rosa-ci-watcher` on every
failure -- that ping now happens here, only when a thread is genuinely
blocked and needs human input. That's the whole point: the watcher hears
about a failure when it needs a human, not on every red job.

## Step 7: Close the loop

When a fix merges, schedule a follow-up to confirm the next run is green,
then post the terminal outcome (Tracked / Resolved / Escalated) in the
thread and stop. If the re-run is still red, re-enter Step 2 with the new
evidence. Don't chase a thread indefinitely: once you've reached a terminal
outcome or a specific human ask, you're done with that thread.
