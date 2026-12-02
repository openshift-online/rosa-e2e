#!/usr/bin/env python3
"""Regenerate the offline dry-run fixtures for the rosa-ci-health-report
collector. Run from anywhere; writes into this directory:

    python3 .agents/skills/rosa-ci-health-report/fixtures/make_fixtures.py

The fixture set is pinned to NOW = 2026-12-02T12:00:00Z (the --now value
the documented dry-run command passes) and is asserted by the DryRunTests in
../scripts/test_collect_history.py — regenerate and update those expectations
together.
"""

from __future__ import annotations

import datetime as dt
import json
from pathlib import Path

NOW = dt.datetime(2026, 12, 2, 12, 0, 0, tzinfo=dt.timezone.utc)
HERE = Path(__file__).resolve().parent
PAGES = HERE / "prow-pages"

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
    started = dt.datetime.fromisoformat(f"{day}T{hour:02d}:00:00+00:00")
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


def write(name: str, builds: list[dict], older_build_id: str | None = None) -> None:
    PAGES.mkdir(parents=True, exist_ok=True)
    job = name.split(".")[0]
    (PAGES / name).write_text(page(job, builds, older_build_id),
                              encoding="utf-8")


def main() -> None:
    # Healthy: all SUCCESS, 12-02 back past the previous window's start.
    write(f"{HEALTHY}.html", [b(d, "SUCCESS") for d in days(16)])

    # Failing: 3 consecutive failures, then successes back past coverage.
    failing = ([b(day(0), "FAILURE"), b(day(1), "FAILURE"),
                b(day(2), "FAILURE")]
               + [b(d, "SUCCESS") for d in days(16)[3:]])
    write(f"{FAILING}.html", failing)

    # Streak: everything failed; page 2 reaches past the previous window's
    # start but still has an Older link, so the streak start is only known
    # as "before" the oldest retrieved build.
    streak_p1 = [b(d, "FAILURE") for d in days(13)]  # 12-02 .. 11-20
    write(f"{STREAK}.html", streak_p1, older_build_id=streak_p1[-1]["ID"])
    streak_p2 = [b("2026-11-19", "FAILURE"), b("2026-11-18", "FAILURE"),
                 b("2026-11-17", "FAILURE")]
    write(f"{STREAK}.{streak_p1[-1]['ID']}.html", streak_p2,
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
    write(f"{PAGED}.html", paged_p1, older_build_id=paged_p1[-1]["ID"])
    paged_p2 = [b("2026-11-18", "SUCCESS"), b("2026-11-17", "SUCCESS"),
                b("2026-11-16", "SUCCESS")]
    write(f"{PAGED}.{paged_p1[-1]['ID']}.html", paged_p2,
          older_build_id="999")

    # Quiet: exhausted source, zero builds.
    write(f"{QUIET}.html", [])

    # Error: intentionally no fixture file -> fetch_error marker.

    # Informing: pre-GA job with failures; collected like any other, the
    # registry join (not the collector) excludes it from rates.
    write(f"{INFORMING}.html",
          [b(day(0), "FAILURE"), b(day(1), "SUCCESS"),
           b(day(2), "FAILURE")]
          + [b(d, "SUCCESS") for d in days(16)[3:]])

    (HERE / "mini-registry.yaml").write_text(
        "# Offline fixture registry for the rosa-ci-health-report dry run.\n"
        "# NOT a real registry; see fixtures/README.md.\n"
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
    print(f"wrote fixtures under {PAGES} and mini-registry.yaml")


if __name__ == "__main__":
    main()
