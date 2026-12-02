# Step 3: Compute pass rates and trends

**Per-category pass rate**: aggregate pass/fail across all jobs in each
category.

**Health indicators** (order by green first, then yellow, then red):
- :large_green_circle: pass rate >= 80%
- :large_yellow_circle: pass rate >= 40% and < 80%
- :red_circle: pass rate < 40%
- :white_circle: no data

**7-day trend**: compare pass rate for builds in the last 7 days vs the
previous 7 days:
- :chart_with_upwards_trend: improving (10+ percentage points higher)
- :chart_with_downwards_trend: degrading (10+ percentage points lower)
- :left_right_arrow: stable

**Window completeness**: a job's window (current or previous) is **complete**
when the retrieval demonstrably reached past its start — the oldest returned
build is older than the window start, pagination ran out, or the source
explicitly bounds its coverage. A quiet job with zero builds over an exhausted
source therefore has a complete window; returning fewer or older builds than
14 days is not by itself incomplete. A window is **incomplete** when the
response was capped, truncated, denied or errored with none of those proofs.
Record completeness per job and per window.

**Trend availability**: emit a trend emoji only when **both** windows are
complete for **every** non-informing registry job of the line, **and** each
window holds at least one completed build — two rates are needed to compare.
Otherwise emit the literal text `trend unavailable` where the emoji would go,
and leave the rest of the line unchanged. Never substitute :left_right_arrow:
(or any other emoji) for an unmeasured trend: "stable" is a measured result.

**Rate availability**: a rate and its counts need a complete **current**
window for every non-informing registry job of the line. Print, by what is
actually known:
- complete current window with at least one completed build → the percentage
  and its `({pass}/{total})` counts;
- complete current window with no pass/fail population anywhere (no
  completed build, or only other-terminal results such as `ABORTED`) →
  `N/A (0/0)` — never `0%`, which asserts measured and all-failing;
- incomplete current window → the figures cover the retrieved subset only and
  the run is flagged as partial coverage (step 4). Print the qualified form
  `{rate}% ({pass}/{total}, incomplete)` when that subset has builds, and
  `N/A (data unavailable)` when it does not. Never print `0/0` for an
  incomplete window: zero builds *retrieved* is not zero builds *run*.

The header carries no counts, so when the overall current window is incomplete
it is the footer's partial-data clause that qualifies it. Trend and rate
availability are decided separately: an incomplete previous window degrades
only the trend field. All four forms — `trend unavailable`, `N/A (0/0)`,
`N/A (data unavailable)` and the `, incomplete` qualifier — apply wherever a
trend or a rate is printed, in the summary and in the threaded replies alike.

**Consecutive failures**: For each job, examine the retrieved build history
(newest first, both windows — the streak is not capped at the current window)
and count `FAILURE` builds consecutively from the most recent build backward
until a non-FAILURE terminal result is found: a `SUCCESS` ends the streak, and
so does an `ABORTED`/`ERROR`/`UNKNOWN` build, because the streak is a run of
failures, not a run of not-passes. This count is `consecutive_failures`. If
the most recent terminal build did not fail, `consecutive_failures` is 0. If
every retrieved build failed, `consecutive_failures` equals the total number
of retrieved builds. Example: builds [FAIL, FAIL, FAIL, PASS, FAIL, PASS,
PASS] → consecutive_failures = 3 (the three most recent are failures).

**Gating vs non-gating pass rate**: The registry marks production
release-gating jobs with a `gating` field (see the header doc in
`ci-status-jobs.yaml`). A job gates if its category sets `gating: true`, unless
the job sets its own `gating` value, which overrides the category default (so a
job-level `gating: false` opts that single job out of a gating category).
Aggregate two separate weighted pass rates across all jobs with data: one for
gating jobs, one for non-gating jobs (total passes / total builds each, rounded
to nearest integer). Jobs with no data are excluded from both, same as the
overall rate; see "Rate availability" above for when that exclusion must be
qualified as incomplete rather than reported as a confirmed count.

**Informing jobs (excluded from pass rates)**: The registry marks pre-GA
project-validation jobs with a job-level `informing: true` (blocking vs
informing, OCP CI vocabulary; see the header doc in `ci-status-jobs.yaml`).
Their failures are expected project noise for the owning project team, not
release signal. Still collect their build history and still list them in the
step 6 artifact (with `informing: true`), but exclude them from the overall
rate, from the gating and non-gating rates, and from per-category pass rates
and health indicators. A category is not red or yellow because of its
informing jobs: compute category health from non-informing jobs only. Exclude
them from **both** comparison windows of every trend as well (current and
previous), so no trend measures a population different from the rate it
annotates. Their only appearance in the summary is the count-only `*Informing:*`
rollup in step 4.
