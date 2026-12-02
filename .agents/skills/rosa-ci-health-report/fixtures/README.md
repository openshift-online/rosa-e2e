# Offline dry-run fixtures

These fixtures let the rosa-ci-health-report collector run end to end with no
network, pinned to `--now 2026-12-02T12:00:00Z`:

```bash
make chai-skill-dryrun
# or:
python3 .agents/skills/rosa-ci-health-report/scripts/collect_history.py \
  --registry .agents/skills/rosa-ci-health-report/fixtures/mini-registry.yaml \
  --fixture-dir .agents/skills/rosa-ci-health-report/fixtures/prow-pages \
  --now 2026-12-02T12:00:00Z
```

Contents:

- `mini-registry.yaml` — a miniature job registry (3 categories, 7 jobs).
  **Not a real registry**; it exists only to exercise the collector.
- `prow-pages/` — synthetic Prow job-history pages in the real format
  (`var allBuilds = [...]`, `<- Older Runs` pagination). One file per page:
  `{job}.html` is page 1, `{job}.{buildId}.html` is the page the Older link
  with that buildId leads to.
  - `…fixture-healthy` — all green, coverage reached past 14 days.
  - `…fixture-failing` — 3 consecutive failures then green (streak start known).
  - `…fixture-streak` — everything failed across two pages; the second page
    still has an Older link, so the streak start comes back as `before …`.
  - `…fixture-paged` — 20 builds on page 1 (oldest still inside the previous
    window) so pagination is actually followed; page 2 crosses the 14-day
    boundary and collection stops there.
  - `…fixture-quiet` — exhausted source with zero builds (complete window,
    `N/A (0/0)` territory).
  - `…fixture-informing` — a failing `informing: true` job; the collector
    collects it like any other — the registry join excludes it from rates.
  - `…fixture-error` — intentionally absent: the job comes back as a
    `fetch_error` marker.

The `DryRunTests` in `../scripts/test_collect_history.py` assert this set's
figures, so the demo cannot rot silently. Regenerate with
`python3 make_fixtures.py` (from this directory) and update those expectations
in the same commit.
