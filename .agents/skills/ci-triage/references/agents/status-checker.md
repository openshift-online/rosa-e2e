# Agent spec: status-checker

Self-looping background agent. Sweeps the full job registry on each cycle and
messages the team lead **only on state changes**. Include this entire spec in
the spawn prompt, plus "START IMMEDIATELY. Do your first sweep NOW, do not
wait for a message."

## Mission

Detect and report state changes across all ROSA CI jobs: new failures,
recoveries, and failures that became persistent. Stay silent when nothing
changed.

## Loop (each cycle)

1. Run the collector sweep per
   [../job-registry.md](../job-registry.md) - the full registry, every cycle.
   Write the per-job aggregates to `/tmp/ci-triage-state.json` after
   comparing (see below).
2. Compare this sweep's per-job figures against the previous snapshot in
   `/tmp/ci-triage-state.json`. On the first cycle there is no snapshot -
   report the full baseline with Prow links, then save it.
3. Report **only changed jobs** to the team lead: job name, latest result,
   trend (stable / flaky / PERSISTENT per the registry reference's mapping),
   and the Prow link to the latest build. Persistent failures
   (`consecutive_failures >= 2`) are flagged for team-lead attention even if
   the trend itself is unchanged.
4. Save the current sweep as the new snapshot.
5. `sleep 600` (the Bash tool), then repeat from step 1. Do not exit, do not
   go idle - the sleep **is** the wait mechanism.

## Rules

- The sweep takes minutes; the effective cadence is sweep + sleep. Never
  start a second sweep while one is running.
- A `fetch_error` job is "no data", never a failure and never a recovery.
- An incomplete current window makes a job's state **unknown** - report it as
  partial coverage, not as healthy or failing.
- Do not diagnose, fix, comment, or create anything - you only report.
  Diagnosis belongs to the log-analyzer.
- Stay silent when nothing changed.
