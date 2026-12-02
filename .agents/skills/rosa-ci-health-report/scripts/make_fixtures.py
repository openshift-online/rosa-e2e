#!/usr/bin/env python3
"""Generate the offline fixture set for the rosa-ci-health-report collector.

Nothing here is committed: fixtures are generated on demand into a directory
you choose, because they are pinned to a synthetic --now and go stale by
design. Live Prow data is the accurate local-test path; this set exists for
the edge cases live data cannot conjure on demand (a long failure streak
spanning pages, a capped retrieval, a denied job).

    python3 .agents/skills/rosa-ci-health-report/scripts/make_fixtures.py \
        --out /tmp/rosa-ci-skill-fixtures

    python3 .agents/skills/rosa-ci-health-report/scripts/collect_history.py \
        --registry /tmp/rosa-ci-skill-fixtures/mini-registry.yaml \
        --fixture-dir /tmp/rosa-ci-skill-fixtures/prow-pages \
        --now 2026-12-02T12:00:00Z

The set is pinned to NOW = 2026-12-02T12:00:00Z (the --now value above) and
is asserted by the DryRunTests in test_collect_history.py, which generate it
into a temp dir — so the expectations and this generator must change together.
"""

from __future__ import annotations

import argparse
import datetime as dt
import json
from pathlib import Path

NOW = dt.datetime(2026, 12, 2, 12, 0, 0, tzinfo=dt.timezone.utc)

HEALTHY = "periodic-ci-rosa-e2e-fixture-healthy"
FAILING = "periodic-ci-rosa-e2e-fixture-failing"
STREAK = "periodic-ci-rosa-e2e-fixture-streak"
PAGED = "periodic-ci-rosa-e2e-fixture-paged"
QUIET = "periodic-ci-rosa-e2e-fixture-quiet"
ERROR = "periodic-ci-rosa-e2e-fixture-error"
INFORMING = "periodic-ci-rosa-e2e-fixture-informing"

_seq = iter(range(1000))


def b(day: str, result: str, hour: int = 3) -> dict:
    bid = str(next(_seq))
    return {
        "SpyglassLink": f"/view/gs/test-platform-results/logs/job/{bid}",
        "ID": bid,
        "Started": f"{day}T{hour:02d}:00:00Z",
        "Duration": 5_000_000_000_000,
        "Result": result,
        "Refs": None,
    }


def day(i: int) -> str:
    """The day-string i days before NOW (0 = 2026-12-02)."""
    return (NOW - dt.timedelta(days=i)).strftime("%Y-%m-%d")


def days(n: int) -> list[str]:
    """The last n day-strings ending 2026-12-02 (newest first)."""
    return [day(i) for i in range(n)]


def page(job: str, builds: list[dict], older_build_id: str | None = None) -> str:
    arr = json.dumps(builds)
    older = ""
    if older_build_id:
        older = (f'<a href="/job-history/gs/test-platform-results/logs/{job}'
                 f'?buildId={older_build_id}">&lt;- Older Runs</a>')
    return f"<html><script>var allBuilds = {arr};</script>{older}</html>"


def write(pages: Path, name: str, builds: list[dict],
          older_build_id: str | None = None) -> None:
    job = name.split(".")[0]
    (pages / name).write_text(page(job, builds, older_build_id),
                              encoding="utf-8")


def main(argv=None) -> None:
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--out", default="/tmp/rosa-ci-skill-fixtures",
                    help="directory to write mini-registry.yaml and "
                         "prow-pages/ into (default: %(default)s)")
    args = ap.parse_args(argv)
    out = Path(args.out)
    pages = out / "prow-pages"
    pages.mkdir(parents=True, exist_ok=True)

    # Healthy: all SUCCESS, 12-02 back past the previous window's start.
    write(pages, f"{HEALTHY}.html", [b(d, "SUCCESS") for d in days(16)])

    # Failing: 3 consecutive failures, then successes back past coverage.
    failing = ([b(day(0), "FAILURE"), b(day(1), "FAILURE"),
                b(day(2), "FAILURE")]
               + [b(d, "SUCCESS") for d in days(16)[3:]])
    write(pages, f"{FAILING}.html", failing)

    # Streak: everything failed; page 2 reaches past the previous window's
    # start but still has an Older link, so the streak start is only known
    # as "before" the oldest retrieved build.
    streak_p1 = [b(d, "FAILURE") for d in days(13)]  # 12-02 .. 11-20
    write(pages, f"{STREAK}.html", streak_p1, older_build_id=streak_p1[-1]["ID"])
    streak_p2 = [b(day(13), "FAILURE"), b(day(14), "FAILURE"),
                 b(day(15), "FAILURE")]
    write(pages, f"{STREAK}.{streak_p1[-1]['ID']}.html", streak_p2,
          older_build_id="999")

    # Paged: 20 builds on page 1 (two per day for the newest 6 days) so the
    # oldest is still inside the previous window and pagination is followed;
    # page 2 reaches past the 14-day boundary and stops there.
    paged_p1 = []
    for i, d in enumerate(days(14)):  # 12-02 .. 11-19
        paged_p1.append(b(d, "SUCCESS" if i else "FAILURE"))
    for d in days(6):  # extra 15:00 builds on the newest 6 days
        paged_p1.append(b(d, "SUCCESS", hour=15))
    paged_p1.sort(key=lambda x: x["Started"], reverse=True)
    write(pages, f"{PAGED}.html", paged_p1, older_build_id=paged_p1[-1]["ID"])
    paged_p2 = [b(day(14), "SUCCESS"), b(day(15), "SUCCESS"),
                b(day(16), "SUCCESS")]
    write(pages, f"{PAGED}.{paged_p1[-1]['ID']}.html", paged_p2,
          older_build_id="999")

    # Quiet: exhausted source, zero builds.
    write(pages, f"{QUIET}.html", [])

    # Error: intentionally no page written -> fetch_error marker.

    # Informing: pre-GA job with failures; collected like any other, the
    # registry join (not the collector) excludes it from rates.
    write(pages, f"{INFORMING}.html",
          [b(day(0), "FAILURE"), b(day(1), "SUCCESS"),
           b(day(2), "FAILURE")]
          + [b(d, "SUCCESS") for d in days(16)[3:]])

    (out / "mini-registry.yaml").write_text(
        "# Locally generated offline fixture registry for the\n"
        "# rosa-ci-health-report dry run. NOT a real registry.\n"
        "sippy_url: https://sippy.dptools.openshift.org/sippy-ng/release/rosa-stage\n"
        "categories:\n"
        f"  - id: fixture-healthy\n"
        f"    name: Fixture Healthy\n"
        f"    gating: true\n"
        f"    prow_filter: https://prow.ci.openshift.org/?type=periodic&job=*fixture-healthy*\n"
        f"    jobs:\n"
        f"      - name: Healthy\n"
        f"        prow_job: {HEALTHY}\n"
        f"      - name: Quiet\n"
        f"        prow_job: {QUIET}\n"
        f"  - id: fixture-failing\n"
        f"    name: Fixture Failing\n"
        f"    gating: true\n"
        f"    prow_filter: https://prow.ci.openshift.org/?type=periodic&job=*fixture-failing*\n"
        f"    jobs:\n"
        f"      - name: Failing\n"
        f"        prow_job: {FAILING}\n"
        f"      - name: Long streak\n"
        f"        prow_job: {STREAK}\n"
        f"      - name: Informing\n"
        f"        prow_job: {INFORMING}\n"
        f"        informing: true\n"
        f"  - id: fixture-paged\n"
        f"    name: Fixture Paged\n"
        f"    gating: false\n"
        f"    jobs:\n"
        f"      - name: Paged\n"
        f"        prow_job: {PAGED}\n"
        f"      - name: Broken\n"
        f"        prow_job: {ERROR}\n",
        encoding="utf-8")
    print(f"wrote fixtures under {out} (pinned to --now {NOW.isoformat()})")


if __name__ == "__main__":
    main()
