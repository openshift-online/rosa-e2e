---
name: rosa-ci-health-report
description: "Produce the ROSA CI daily health report from the job registry and Prow build history. Runs as a scheduled task: registry reconciliation, per-category pass rates and trends, threaded failure analysis, YAML handoff artifact, and one bounded remediation PR. Use when running the scheduled ROSA CI daily health report."
---

# ROSA CI daily health report

You are running a **cron** scheduled task that produces a daily CI health report
for ROSA (Red Hat OpenShift Service on AWS) jobs. Keep the report **as concise
as possible** to minimize channel noise. The choice on each run is between
staying silent and posting the required summary — never between the required
summary and an abbreviated one. When a report is delivered, the header line plus
the `*Gating:*` and `*Non-gating:*` rollup lines are the floor it may shrink to
(see [channel-response.md](references/channel-response.md)); brevity drops
optional detail, never those lines. Brevity also never costs a category its line
or its figures: every configured category except informing-only ones keeps its
own line in the first message (informing-only categories — all jobs
`informing: true` — move to the thread breakdown instead), and when the
per-category list does not fit the summary the per-category `(jobs)` links are
shed — green/yellow/white first, red last — rather than moving any category into
the thread. Only expand into detail when something needs attention. When
nothing merits a report at all, retain scheduled silence (step 7 and
Constraints) rather than shrinking the report below that floor.

## Goal

Check the pass/fail history (last completed builds over 7 days per job) for all
ROSA CI periodic jobs across all categories defined in the job registry. Report
per-category pass rates, 7-day trends, and failure classifications. Every
invocation also performs full two-way registry reconciliation (step 1b),
independently of job health. Write the YAML handoff artifact before delivery.
Step 7 selects the highest-value safe drift or failure fix under ONE total
newly opened remediation PR per invocation, shared by both types, and shepherds
existing PRs — all inline, no follow-up chaining. On all-green reports, skip
failure remediation, but still check and safely remediate registry drift. When
no action, meaningful change, or materially incomplete reconciliation merits
reporting, retain scheduled silence with `no_action_required()` after the
artifact and required checks; do not emit an ordinary healthy report just to
say there is no drift.

## Procedure

Follow steps 1→1b→2→3→4→5→6→7 sequentially. Do not use broad CI analysis
tools as a shortcut for steps 1-3. The job registry is the authoritative source
for which jobs to check and how to categorize them.

| Step | What | Read before executing |
|------|------|-----------------------|
| 1 | Load job registry | below |
| 1b | Full two-way registry reconciliation | [references/reconciliation.md](references/reconciliation.md) |
| 2 | Collect build history | [references/collect-history.md](references/collect-history.md) + this file's "Collection script" |
| 3 | Compute pass rates and trends | [references/pass-rates.md](references/pass-rates.md) |
| 4 | Channel response (top-level summary) | [references/channel-response.md](references/channel-response.md) |
| 5 | Failure analysis (threaded replies) | [references/failure-analysis.md](references/failure-analysis.md) |
| 6 | Write handoff artifact | [references/handoff-artifact.md](references/handoff-artifact.md) |
| 7 | Remediation — shared drift/failure PR budget | [references/remediation.md](references/remediation.md) |
| — | Complete category breakdown reply (when required by step 4) | [references/category-breakdown.md](references/category-breakdown.md) |
| — | Phase-breakdown follow-up reply (every delivered report) | [references/phase-breakdown.md](references/phase-breakdown.md) |

Read each reference when its step begins, not all at once: the report run has
a tight context budget and the references are loaded on demand.

### 1. Load job registry

Fetch the job registry (generated from the lean source plus the org team
snapshot):
`https://raw.githubusercontent.com/openshift-online/rosa-e2e/main/configs/generated/ci-status-jobs.yaml`

Use `fetch_web_content` to retrieve this YAML file. It defines all jobs
organized into categories. Each category has an `id`, `name`, and list of
`jobs` with `name` (display name) and `prow_job` (full Prow job name). There is
also a top-level `sippy_url` for the dashboard link.

If the fetch fails, report the error and skip the health check. Do not use a
hardcoded fallback (it goes stale and causes incorrect "no runs" reports).

## Collection script

Step 2's build-history sweep runs through this skill's committed collector —
`scripts/collect_history.py` — not a script written at run time. The full
contract (what it returns, category rules, the context-overflow guardrails) is
in [references/collect-history.md](references/collect-history.md); this section
is how to invoke it.

**On a Remote Workspace goal or code sandbox** (production path — the skill is
pre-installed on the pod):

```bash
python3 scripts/collect_history.py \
  --registry https://raw.githubusercontent.com/openshift-online/rosa-e2e/main/configs/generated/ci-status-jobs.yaml \
  --out /workspace/.work/health_history.json
```

Then bring the goal's per-job aggregates back into the conversation and join
them to the registry by `prow_job`. The `failed_runs_current` records are **not**
part of what the conversation ingests: they stay in
`/workspace/.work/health_history.json` on the workspace for the phase-breakdown
goal (see the collection contract for the exact shape). The script prints a
compact per-job JSON summary — never raw HTML or logs. Options:

- `--registry URL_OR_PATH` — registry YAML (needs PyYAML) **or** a JSON file
  that is just a list of `prow_job` names (`--job-list` as an alias). When
  step 1 pinned a registry revision, pass that pinned URL or job list instead
  of re-reading main, so a mid-run registry change cannot silently drop or
  add jobs between the join and the sweep.
- `--out FILE` — write JSON to a file instead of stdout.
- `--only JOB` — debug only; repeatable; never use in a report run (the sweep
  must cover every registry job).
- `--max-pages N` (default 20), `--timeout SECS` (default 30) — bounded
  retrieval; hitting the page cap without exhausting the source marks the
  affected windows incomplete rather than guessing.
- `--fixture-dir DIR --now ISO` — offline mode for local testing; see below.

**Guardrails the script enforces:** every registry job gets an entry (a failed
or denied retrieval is a per-job `fetch_error` marker, never a silent skip);
PENDING builds are excluded; the output carries per-window completeness flags
computed from what was actually retrieved; nothing but compact figures is
returned. Respect denied history access — the script records it, and neither
it nor you retries a denied sweep.

## Local run and test

This skill lives under `.agents/skills/` (the agent-generic location: Codex
discovers it natively, and Chai's workspace manager installs it into both
`.claude/skills/` and `.agents/skills/` on pods regardless of where it comes
from). For a local Claude Code walkthrough, create an **uncommitted** symlink
`mkdir -p .claude && ln -sfn ../.agents/skills .claude/skills` — never commit
that symlink: Chai's clone reads refuse symlinked skill directories, and the
workspace bundle extracts regular files only.

1. **Unit tests** (no network):
   `python3 -m unittest discover -s .agents/skills/rosa-ci-health-report/scripts -p 'test_*.py'`
   (or `make skill-test` from the repo root, which also runs every other
   skill's suite — the same command CI runs).
   Covers the Prow page parser, window bucketing and completeness,
   `consecutive_failures`, the streak-start `before` qualifier, pagination
   exhaustion vs page-cap, fetch-error markers, and registry parsing
   (job-level `gating`/`informing` overrides). No fixture files are
   committed: the end-to-end test generates its offline set into a temp
   dir on the fly.
2. **Live run against today's data** (the accurate local signal): the
   collector hits real Prow job-history pages and `--now` defaults to the
   current time, so the windows are today's. Smoke-test one `prow_job` with
   `--only` and verify the JSON shape and that the Prow URLs resolve, or run
   the full sweep the way a report would. Do not run the full sweep from a
   laptop on a schedule.
3. **Offline dry run** (no network, for edge cases live data cannot conjure
   on demand — a streak spanning pages, a capped retrieval, a denied job):
   generate the fixture set locally, then run the collector against it —
   `python3 .agents/skills/rosa-ci-health-report/scripts/make_fixtures.py --out /tmp/rosa-ci-skill-fixtures`,
   then `collect_history.py --registry /tmp/rosa-ci-skill-fixtures/mini-registry.yaml --fixture-dir /tmp/rosa-ci-skill-fixtures/prow-pages --now 2026-12-02T12:00:00Z`.
   The fixtures are generated, never committed — they are pinned to a
   synthetic date and go stale by design.
4. **Full skill walkthrough**: start a Claude Code session in this repo and ask
   it to run the skill in *advisory mode* — execute steps 1–3 with live
   data and draft (but do not post) the step 4 summary. Delivery,
   artifact pushes and remediation PRs are production-only actions.

When editing this skill, keep the fixtures and tests in sync with any change
to the collector's output contract: the step 3/4/6 references and the
remediation follow-ups all consume it.

## Constraints

- Keep the top-level summary within 2900 characters — a safe margin under
  Slack's ~3000-character single-message ceiling, past which a reply is
  truncated — except step 4's irreducible headline-block-plus-footer floor,
  which is delivered as it stands. The message is a scannable scoreboard of every
  configured category, one line each; all detailed per-job analysis goes in
  threaded replies.
- Every delivered summary contains the mandatory headline block: the header
  line plus `*Gating:*` and `*Non-gating:*` directly beneath it. Brevity, an
  all-green run, a zero denominator, missing comparison history and the
  character limit are all reasons to shorten *fields and notes*, never reasons
  to omit those lines. Run the pre-delivery structural checklist in step 4
  before composing the response.
- A delivered report shows every configured category as its own line in the
  first message, except informing-only categories (all jobs `informing: true`),
  which move to the complete category breakdown thread reply — they are already
  represented in the headline `*Informing:*` rollup. The overflow rule keeps the
  summary within budget by shedding per-category `(jobs)` links
  (green/yellow/white first, red last), not by moving categories to the thread;
  when any link is shed, or any informing-only category is held out, the complete
  category breakdown reply carries every category with its link and the footer
  points at it. Only an oversized registry whose bare lines exceed the Slack
  ceiling falls back to moving the healthiest bands to the thread, never a yellow
  or red line while a healthier one remains.
- Never add sections, headers, or bullet lists below the category lines. The
  only thing after the last category line is the footer, which may contain the
  one concise actionable/materially incomplete drift clause allowed by step 4;
  detailed drift evidence goes in the existing thread.
- If more than half the jobs return no data, warn about possible Prow/GCS
  issues at the top.
- Before sending: if any category is below 80%, verify your response content
  contains `---THREAD_DETAILS---` followed by at least one **failure-analysis**
  reply section. The complete-category-breakdown, drift, remediation and phase
  replies do not satisfy this check. If these delimiters are missing, your
  threaded replies will not be posted — go back to step 5.
- Always write the handoff artifact (step 6) before calling `send_response()`,
  even if all categories are green.
- `send_response()` ends the turn immediately — no tool calls after it.
- On the all-green path (all categories >= 80%), skip failure analysis and
  FAILURE remediation, not step 1b reconciliation or step 7's safe drift
  remediation. After the required artifact/checks, use `no_action_required()`
  when no action/change or newly material incomplete result merits reporting;
  do not post unchanged healthy/no-drift noise.
