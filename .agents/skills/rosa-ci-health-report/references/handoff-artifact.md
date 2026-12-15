# Step 6: Write handoff artifact

**Before** calling `send_response()`, write a YAML handoff artifact for the
remediation follow-ups. This step runs even if all categories are green (step 7
uses the artifact for PR shepherding of previously opened PRs).

**Artifact location:** Write to the run's **workspace**, co-located with the
collector output from step 2, at `/workspace/.work/daily_health_latest.yaml`.
This is the same private workspace volume that already holds
`health_history.json` and its `failed_runs_current` records (see
[collect-history.md](collect-history.md) and the SKILL's "Collection script"
section). Keep the artifact there — **never push it to a public repository.**
The artifact carries per-job `diagnosis`, `failure_summary`, `failing_tests` and
log excerpts derived from CI build artifacts reachable only through authorized
tools; publishing those to any public location — including the bot's fork of the
public `openshift-online/rosa-e2e` — would expose non-public evidence, which
step 7's public-source-only rule forbids. Step 7 runs inline on this same
workspace and reads the file directly from this path, so no fork, clone, commit
or SHA pinning is needed.

**Steps:**
1. Compose the YAML artifact (schema below), with `generated_at` set to this
   run's timestamp.
2. Remove any artifact an earlier run may have left at
   `/workspace/.work/daily_health_latest.yaml` (the workspace volume can outlive
   a single run), then write this run's YAML to that path.
3. Verify the write succeeded and the file is **this run's** artifact: it exists
   at that path, parses as YAML, and its `generated_at` equals the value composed
   in step 1. A file that exists but carries a different `generated_at` is a stale
   leftover and fails this check. If writing or this check fails, include a
   warning in the top-level response delivered by step 7: ":warning: Handoff
   artifact write failed — remediation will not run today." Do NOT call
   `no_action_required()` without a successful, verified write, and step 7 must
   read only an artifact that passes this check — the artifact is required for the
   remediation follow-ups.

**YAML schema:**

```yaml
report_date: "2026-07-25"
generated_at: "2026-07-25T14:45:00Z"
overall_pass_rate: 66
gating_pass_rate: 90
non_gating_pass_rate: 72
format_violations: []
job_registry_url: "https://raw.githubusercontent.com/openshift-online/rosa-e2e/main/configs/generated/ci-status-jobs.yaml"
categories:
  - id: "rosa-hcp-e2e"
    name: "ROSA HCP E2E"
    pass_rate: 85
    trend: "stable"
    health: "green"
    jobs:
      - name: "HCP Day1 Validation"
        prow_job: "periodic-ci-openshift-online-rosa-e2e-master-..."
        gating: true
        informing: false
        pass_count: 6
        fail_count: 1
        total: 7
        pass_rate: 86
        last_failure_url: "https://prow.ci.openshift.org/view/gs/..."
        last_failure_date: "2026-07-23"
        failure_classification: "VPC cleanup timeout"
        consecutive_failures: 0
        failing_tests:
          - "[sig-apps] Deployment should run the lifecycle of a Deployment"
        failure_summary: "Conformance test failure in sig-apps Deployment lifecycle test"
        diagnosis: "Test fails on OCP 4.18 nightly, upstream regression. Not ROSA-specific."
        team:
          id: "97412673-7d28-430b-bdee-ce3d1eb702b2"
          name: "ROSA CI"
          slack_channel: "#rosa-ci"
          slack_alias: "@rosa-ci-team"
        labels:
          - "ci-failure"
          - "rosa-hcp"
        components:
          - "rosa-cli"
```

**Field notes:**
- Include **ALL** categories and **ALL** jobs, not just failing ones. The
  remediation follow-ups need the full picture.
- `gating_pass_rate` / `non_gating_pass_rate`: the two weighted pass rates from
  step 3.
- `gating`: per-job effective gating value (job-level `gating` overrides the
  category default). Remediation should prioritize gate failures
  (`gating: true`) when picking auto-fix targets.
- `informing`: per-job value from the registry (`informing: true` marks pre-GA
  project validation, excluded from all pass rates). Failure analysis and
  remediation must skip these jobs — they are project noise for the owning
  team, not remediation targets — unless a shared-infrastructure defect is
  confirmed to also affect release-gating jobs, in which case route the fix to
  the affected gating job, not the informing job.
- `trend`: `improving`, `degrading`, `stable`, or `unavailable` when either
  comparison window was incomplete (step 3). Never record `stable` for a trend
  that was not measured. This is a value convention on the existing field, not
  a schema change.
- `pass_rate` (top-level, category and job): integer percentage, or `null`
  when a complete current window held no pass/fail population — no completed
  build at all, or only other-terminal results such as `ABORTED` (the build
  ran, but nothing with a pass/fail outcome to measure). Never record `0` for
  a zero denominator — `0` asserts measured and all-failing. The existing `-1` /
  `fetch_error` convention below covers **any** incomplete current window, not
  only a fetch error, so a figure from a partly retrieved window is never
  recorded as a confirmed rate. These are value conventions on existing fields,
  not schema changes.
- `format_violations`: violations of the pre-delivery structural checklist that
  remained in the delivered summary after the bounded self-verification fix loop
  (e.g., "category lines not in color-band order"). Empty list when the pass
  was clean. Recorded so format drift in a delivered message is visible in the
  artifact rather than silent.
- `consecutive_failures`: count of consecutive recent failed builds (0 if the
  latest passed).
- `failure_classification`: short label from your analysis (e.g., "conformance
  skip list", "STS account-roles crash", "Boskos lease timeout"). Empty string
  if the job is passing.
- `failing_tests`: list of specific test names or step names that are failing.
  Empty list if the job is passing. The remediation follow-up uses these to
  create skip-list PRs and accurate Jira ticket descriptions.
- `failure_summary`: one-line human-readable summary of the failure diagnosis
  from step 5. Empty string if the job is passing.
- `diagnosis`: structured diagnostic evidence including error messages,
  cs-telemetry findings, or log excerpts. Empty string if the job is passing.
- `team` and `labels`: from the job registry
  (`configs/generated/ci-status-jobs.yaml`, generated from the lean source plus
  the org snapshot). Include them verbatim. If a job overrides the
  category-level team/labels, use the job-level values.
- `components`: from the job registry, verbatim (empty list for
  platform/upstream-scope categories). The Jira remediation follow-up uses it
  to set the Jira component on filed tickets.
- If a job had a fetch error in step 2, set `pass_count` and `fail_count` to -1,
  `total` to 0, `pass_rate` to -1, `consecutive_failures` to 0, and
  `failure_classification` to "fetch_error". This signals that no valid data
  was retrieved — remediation follow-ups must skip these jobs entirely (they
  are not real failures).
