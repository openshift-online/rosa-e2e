# Step 4: Build the CI health snapshot

**Do not query Prow for pass rates in this conversation** — the
full-registry history sweep is far too large to fetch inline; it is the same
sweep that overflows the context window and fails the daily report itself.
The snapshot comes from the daily health report's handoff artifact, or not
at all.

## 1. Read the artifact

Read `/workspace/.work/daily_health_latest.yaml` from the workspace — that
is where the daily health report's step 6 has written the artifact since
rosa-e2e #474 (it used to be pushed to the bot's fork, which stopped when
the artifact gained non-public per-job diagnosis fields). This is one small
YAML file, not a history sweep. If the file is not reachable from this
task's workspace, the freshness gate below applies.

## 2. Build the snapshot

Build the snapshot from the artifact's `categories`: each category's
`pass_rate` and `health` come straight from the artifact; the
`({pass}/{total})` counts are the sums of that category's job `pass_count`
and `total`, skipping jobs with `pass_count: -1` (fetch errors) and jobs
marked `informing: true` (a missing `informing` key counts as `false` —
artifacts written before the field existed carry no such key, and their
rates were computed over all their jobs, so the sums and the rate stay
consistent). Informing jobs are pre-GA project validation, not release
signal — same exclusions as the daily report.

Sort ascending by pass rate so red/yellow are first. Map the artifact's
`health` field to the same indicators the daily report prints:

- :large_green_circle: green (>= 80%)
- :large_yellow_circle: yellow (>= 40% and < 80%)
- :red_circle: red (< 40%)

A category whose `pass_rate` is `null` or `-1` is unmeasured, not a rate:
print the same `N/A` form the daily report uses (`N/A (0/0)` for `null` — a
complete window with no completed builds; `N/A (data unavailable)` for `-1`
— an incomplete window), show :white_circle: for it, and sort it after
every measured category. Never print an unmeasured category as a
percentage, and never let it sort above a measured red.

## 3. Freshness gate

The gate assumes the daily report's **every-day 14:30 UTC** cadence (the
chai-bot scheduled task runs `30 14 * * *`, weekends included): a healthy
artifact is never more than ~24 hours old at a Monday 04:00 handover. If the
artifact is missing or its `generated_at` is older than 48 hours, that means
roughly two scheduled runs were missed — do not fall back to querying Prow
inline. Print a single snapshot line instead — `CI Health snapshot unavailable
(last successful report: {generated_at, or "none"})` — with the dashboard
link from the template, and continue with the rest of the handover.

This gives the incoming watcher the same numbers the daily report
published, with no second sweep.
