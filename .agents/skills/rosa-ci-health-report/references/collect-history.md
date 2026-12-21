# Step 2: Collect build history

Collect build history **outside the conversation**. The full registry sweep is
far too large to fetch inline: it overflows the context window before the
report is written (this is what lost the November 29 report). Do not fetch
job-history pages with `fetch_web_content`, and do not use Prow CI tools
(`search_prow_jobs`, `query_prowjobs`, etc.) for the bulk history sweep — both
return raw results into the conversation. Individual fetches elsewhere in the
procedure (the step 1 registry file, a single build log for one analyzed
failure in step 5) are unaffected.

Run this skill's **committed collection script**
(`scripts/collect_history.py`, see SKILL.md "Collection script" for the exact
invocation) in a Remote Workspace goal or code sandbox. Pass it the pinned
registry (job list and pinned URL). The script implements this contract; when
its output and this document ever disagree, fix one of them in the same PR —
never paper over the difference at run time.

For each `prow_job` in the registry, the script:

- Fetches the job's completed-build history (exclude PENDING) covering the last
  **14 days** — the current 7-day window plus the previous one, which step 3's
  trend needs — paging the source until covered. Source: the job-history pages
  at
  `https://prow.ci.openshift.org/job-history/gs/test-platform-results/logs/{JOB_NAME}`
  (the HTML contains `var allBuilds = [{ID, Result, Started, Duration}];`,
  20 builds per page, newest first, `<- Older Runs` link paginating by
  `?buildId=`) or an equivalent Prow API. If the source filters by Sippy
  synthetic release, query `rosa-stage`, `rosa-integration` and
  `rosa-production` and merge, deduplicating by `prow_job` — limiting to
  `rosa-stage` alone misses integration and production jobs.
- Evaluates window completeness per job and per window from what it actually
  retrieved, using step 3's "Window completeness" definition. Retrieval is
  bounded (`--max-pages`, `--timeout`); a bound hit without proof of exhaustion
  marks the affected windows incomplete — the script never presents a capped
  retrieval as complete coverage.
- Returns **only** compact per-job results, keyed by `prow_job`: pass and fail
  counts per window, a completeness flag per window, `consecutive_failures`
  (step 3's definition), the most recent failed build's ID, timestamp and Prow
  URL, the current failure streak's first-failure timestamp — the oldest build
  in the `consecutive_failures` run, returned only when `consecutive_failures`
  is greater than zero (a job whose most recent build passed has no active
  streak and gets no streak start), which step 5's "Failing since" needs even
  when the streak began in the previous window, and returned as
  `before {timestamp of the oldest retrieved build}` when the 14-day retrieval
  does not reach past the streak's start — and the record list (build ID,
  terminal state, start/completion timestamps, Prow URL) of **failed** runs in
  the current window — the phase follow-up's sample input, filtered to
  non-informing jobs at the join (see "Reuse the report sample" in
  [phase-breakdown.md](phase-breakdown.md)). No raw HTML, no log content, no
  passed-run records: passed runs are represented by their counts alone.
- If a job's retrieval fails, times out or is denied, returns a fetch-error
  marker for that job rather than partial data.

**Counting convention (script):** `pass` counts builds whose Prow result is
`SUCCESS`; `fail` counts `FAILURE`. Other terminal results (`ABORTED`,
`ERROR`, `UNKNOWN`) are excluded from both and reported per window as
`other_terminal`, so a rate's `({pass}/{total})` denominator is
`pass + fail` and aborted runs never silently count as passes. PENDING (and
any other non-terminal state) is excluded entirely as not completed.

In-conversation, ingest from the script's result only the per-job aggregates
the steps need — window pass/fail counts, completeness flags,
`consecutive_failures`, `streak_start`, `last_failure` — and join them to the
registry by `prow_job`. The output also carries `latest_build` (the newest
completed build: ID, result, timestamp, Prow URL, whatever the result); **no
health-report step consumes it** — it exists for the ci-triage skill's status
reporting, which needs the latest build even when it passed (`last_failure`
cannot) — so ignore it in this run. The `failed_runs_current` records stay in
the output
file on the workspace for the phase-breakdown goal (which reads it there); a
large failure population must not be pulled into the report conversation. If
the script itself fails or returns no result for a job, that job is a fetch
error — same handling as an in-script failure below.

**Important: fetch ALL categories.** Derive categories and job counts from the
current pinned registry, not historical fixed counts. The script must process
every registry job; never trim the sweep to a subset of categories. If a job
comes back with a fetch-error marker, mark that job as "fetch error" (not "no
runs") and continue with the next job. Do not skip entire categories due to
fetch issues. A category should only show "no runs" if every job in it
genuinely returned zero completed builds in the data, not because the fetch
failed. Respect denied history access; record execution availability
unverified without retrying the denied probe sweep or treating it as a
source-reconciliation blocker.

**Category job sets come from the registry only.** The jobs counted for a
category are the entries in its `jobs` list, no others. `prow_filter` is a
display link, never a job source: do not discover, add or count jobs by
matching the filter against Prow or Sippy job names. If filter-based discovery
is ever unavoidable, apply the pattern with **suffix-anchored glob semantics**
(the Prow deck's), never substring/contains:
`*rosa-e2e-main-periodics-rosa-hcp-*staging` must match
`periodic-ci-openshift-online-rosa-e2e-main-periodics-rosa-hcp-kms-e2e-staging`
but must **not** match
`periodic-ci-openshift-online-rosa-e2e-main-periodics-rosa-hcp-e2e-staging-stable-4-22`,
whose "staging" sits mid-name. Substring matching once inflated the ROSA CX E2E
category to 12 jobs where the registry defines 6, sweeping in the version-pinned
smoke jobs that belong to the ROSA HCP E2E category and halving the reported
rate.

## Output contract (JSON)

The script writes (or prints) one JSON document:

```json
{
  "generated_at": "2026-12-02T14:00:00Z",
  "now": "2026-12-02T12:00:00Z",
  "registry_url": "…or fixture path…",
  "registry_categories": [{"id": "rosa-e2e-stg", "jobs": 30}],
  "jobs_total": 209, "jobs_ok": 205, "jobs_error": 4,
  "jobs": {
    "periodic-ci-…": {
      "current":  {"pass": 6, "fail": 1, "other_terminal": 0, "complete": true},
      "previous": {"pass": 7, "fail": 0, "other_terminal": 0, "complete": true},
      "consecutive_failures": 0,
      "streak_start": null,
      "last_failure": {"id": "…", "state": "FAILURE", "started": "…", "url": "https://prow.ci.openshift.org/view/gs/…"},
      "latest_build": {"id": "…", "state": "SUCCESS", "started": "…", "url": "https://prow.ci.openshift.org/view/gs/…"},
      "failed_runs_current": [{"id": "…", "state": "FAILURE", "started": "…", "completed": "…", "url": "…"}],
      "error": null
    },
    "periodic-ci-…broken…": {"error": "fetch_error: …", "current": null, …}
  }
}
```

`streak_start` is `null` when `consecutive_failures` is 0, an ISO timestamp
when the streak began inside the retrieved history, or the string
`before {timestamp}` when retrieval did not reach past the streak's start.
A job with `error` set carries no figures; the join treats it as a fetch error
in every window.
