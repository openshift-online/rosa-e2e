# Job registry

The authoritative source for which jobs the watch covers. Read this before
any sweep.

**Canonical registry (generated):**
`https://raw.githubusercontent.com/openshift-online/rosa-e2e/main/configs/generated/ci-status-jobs.yaml`

This is the file the daily health report and chai-bot consume; it is
generated (`make configs`) from the hand-edited lean source
(`configs/ci-status-jobs.yaml`) plus the org-teams snapshot, and a lint test
in rosa-e2e enforces its freshness. Do **not** point a sweep at the lean
source - the generated file is the canonical, complete form. New categories
and jobs added upstream are picked up automatically on the next sweep.

## Sweep

Every sweep covers **every job in the registry** - never trim to a subset of
categories. Run the committed collector from the sibling skill (it implements
the parsing, window bucketing, completeness and streak counting, with unit
tests; never improvise a parser):

```bash
SKILLS_DIR="<path to the .agents/skills tree>"
python3 "${SKILLS_DIR}/rosa-ci-health-report/scripts/collect_history.py" \
  --registry "https://raw.githubusercontent.com/openshift-online/rosa-e2e/main/configs/generated/ci-status-jobs.yaml" \
  --out /tmp/ci-triage-history.json
```

The sweep takes minutes for the full registry. Its output is compact per-job
JSON (per-window pass/fail counts, completeness flags, `consecutive_failures`,
`last_failure` with Prow URL) - read [the collector's
contract](../../rosa-ci-health-report/references/collect-history.md) for the
exact shape. Two rules from that contract apply verbatim here:

- A failed or denied retrieval is a per-job `fetch_error` marker, never a
  silent skip; never treat a fetch error as "no runs".
- If a sweep pinned a registry revision (e.g. mid-run upstream change),
  prefer the same revision within that report cycle.

## Trend semantics

For the watcher's purposes, map the collector's figures to triage language:

- `consecutive_failures >= 2` → **PERSISTENT** (needs team-lead attention)
- `consecutive_failures == 0` and current window has failures → **flaky**
- current window all passes → **stable**
- incomplete current window → **unknown data** (counts toward partial
  coverage, never reported as healthy or failing)
- `fetch_error` → **no data** (not a failure)

## Prow links

- Job history: `https://prow.ci.openshift.org/job-history/gs/test-platform-results/logs/{JOB}`
- Build view: `https://prow.ci.openshift.org/view/gs/test-platform-results/logs/{JOB}/{BUILD_ID}`
- All ROSA periodic jobs: `https://prow.ci.openshift.org/?type=periodic&job=*rosa*`
- Sippy: `https://sippy.dptools.openshift.org/sippy-ng/release/rosa-stage`
  (API: `https://sippy.dptools.openshift.org/api/jobs?release=rosa-stage&limit=100`;
  if Sippy ingestion lags, job-history is the source of truth)
