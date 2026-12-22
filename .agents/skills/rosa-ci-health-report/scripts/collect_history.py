#!/usr/bin/env python3
"""ROSA CI daily health report — build-history collector.

Implements step 2 of the rosa-ci-health-report skill: fetch each registry
job's completed-build history from the Prow job-history pages, covering the
last 14 days (current + previous 7-day window), and return ONLY compact
per-job figures. The full registry sweep is far too large to fetch inside a
model conversation; this script runs in a Remote Workspace goal or code
sandbox and its JSON output is what the report run ingests.

Contract (see references/collect-history.md):
- every registry job gets an entry; a failed/denied retrieval is a per-job
  fetch_error marker, never a silent skip and never partial data;
- PENDING builds are excluded; pass = SUCCESS, fail = FAILURE, other terminal
  results are reported separately and never counted as passes;
- per-window completeness is computed from what was actually retrieved
  (reached past the window start, or the source ran out); a retrieval capped
  by --max-pages without either proof marks the affected windows incomplete;
- no raw HTML, no log content, no passed-run records in the output.

Local testing: a plain run hits live Prow with today's data (--now defaults
to the current time); for an offline run, generate the fixture set with
scripts/make_fixtures.py --out DIR and pass --fixture-dir DIR/prow-pages.
"""

from __future__ import annotations

import argparse
import datetime as dt
import hashlib
import json
import re
import sys
import time
import urllib.error
import urllib.request
from pathlib import Path

PROW_BASE = "https://prow.ci.openshift.org"
JOB_HISTORY_URL = PROW_BASE + "/job-history/gs/test-platform-results/logs/{job}"

# The public GCS bucket backing Prow results. Listing a job's prefix is the
# zero-build proof: when a job's history page fails, an empty listing for that
# job's build prefix demonstrates the job has zero completed builds (a Prow
# job's history page 500s rather than rendering an empty page for a job that
# never ran).
GCS_LIST_URL = ("https://storage.googleapis.com/"
                "test-platform-results-public?list-type=2"
                "&prefix=logs/{job}/&delimiter=/&max-keys=25")
DEFAULT_REGISTRY = (
    "https://raw.githubusercontent.com/openshift-online/rosa-e2e/main"
    "/configs/generated/ci-status-jobs.yaml"
)

WINDOW_DAYS = 7      # reporting window
COVERAGE_DAYS = 14   # current + previous window
PASS_RESULT = "SUCCESS"
FAIL_RESULT = "FAILURE"
# Allow-list: only these count as completed builds. Anything else (PENDING,
# RUNNING, an unexpected value) is not terminal and is excluded entirely.
TERMINAL_RESULTS = {"SUCCESS", "FAILURE", "ABORTED", "ERROR", "UNKNOWN"}

ALL_BUILDS_RE = re.compile(r"var allBuilds = (\[.*?\]);", re.S)
OLDER_LINK_RE = re.compile(r'<a href="([^"]+)"[^>]*>&lt;- Older Runs</a>')


def log(msg: str) -> None:
    print(f"collect_history: {msg}", file=sys.stderr)


# ---------------------------------------------------------------------------
# Registry loading
# ---------------------------------------------------------------------------

def load_registry(source: str, timeout: float = 30.0) -> list[dict]:
    """Return [{'id': category_id, 'jobs': [prow_job, ...]}] from a YAML
    registry URL/path, or accept a JSON file that is a plain list of
    prow_job names (one implicit category)."""
    data = _read_text(source, timeout)
    if source.endswith(".json"):
        names = json.loads(data)
        if not isinstance(names, list) or not all(isinstance(n, str) for n in names):
            raise ValueError("JSON job list must be a list of prow_job strings")
        return [{"id": "all", "jobs": names}]
    try:
        import yaml  # type: ignore
    except ImportError:
        raise SystemExit(
            "PyYAML is required to read a YAML registry (pip install pyyaml), "
            "or pass --registry a .json file holding a plain list of prow_job "
            "names."
        )
    doc = yaml.safe_load(data)
    categories = []
    for cat in doc.get("categories") or []:
        jobs = [j["prow_job"] for j in cat.get("jobs") or [] if j.get("prow_job")]
        categories.append({"id": cat.get("id", ""), "jobs": jobs})
    if not categories:
        raise ValueError("registry has no categories/jobs")
    return categories


def _read_text(source: str, timeout: float) -> str:
    if source.startswith(("http://", "https://")):
        return _fetch(source, timeout)["body"]
    return Path(source).read_text(encoding="utf-8")


# ---------------------------------------------------------------------------
# Fetching (network or fixtures)
# ---------------------------------------------------------------------------

def _fetch(url: str, timeout: float):
    req = urllib.request.Request(
        url, headers={"User-Agent": "rosa-ci-health-report-collector/1",
                      "Accept-Encoding": "identity"})
    with urllib.request.urlopen(req, timeout=timeout) as resp:
        return {"body": resp.read().decode("utf-8", "replace"),
                "status": getattr(resp, "status", 200)}


class PageSource:
    """Fetches job-history pages over HTTP, or from a fixture directory."""

    def __init__(self, fixture_dir: Path | None, timeout: float, retries: int = 1):
        self.fixture_dir = fixture_dir
        self.timeout = timeout
        self.retries = retries

    def get(self, url: str) -> str:
        if self.fixture_dir is not None:
            path = self.fixture_dir / _fixture_name(url)
            if not path.is_file():
                raise FileNotFoundError(f"no fixture for {url}: {path}")
            return path.read_text(encoding="utf-8")
        last_exc = None
        for attempt in range(self.retries + 1):
            try:
                return _fetch(url, self.timeout)["body"]
            except urllib.error.HTTPError as exc:
                if exc.code in (401, 403):
                    # Denied access is not transient. Never retry it — the
                    # task's guardrail for denied history reads.
                    raise RuntimeError(
                        f"denied ({exc.code}) for {url}") from exc
                last_exc = exc
                if attempt < self.retries:
                    time.sleep(2 * (attempt + 1))
            except (urllib.error.URLError, TimeoutError, OSError) as exc:
                last_exc = exc
                if attempt < self.retries:
                    time.sleep(2 * (attempt + 1))
        raise RuntimeError(f"fetch failed for {url}: {last_exc}")

    def confirms_zero_builds(self, job: str) -> bool | None:
        """Zero-build proof for a job whose history page failed.

        Returns True when the job provably has no completed builds, False
        when builds exist (the history-page failure was transient or a
        parsing problem), None when no proof either way.

        Network mode lists the job's build prefix in the public results
        bucket: an empty listing proves zero builds. Fixture mode reads a
        ``zero-builds.<job>.txt`` marker fixture, so offline tests can
        exercise both the confirmed and unconfirmed paths.
        """
        if self.fixture_dir is not None:
            marker = self.fixture_dir / f"zero-builds.{job}.txt"
            return True if marker.is_file() else None
        try:
            doc = _fetch(GCS_LIST_URL.format(job=job), self.timeout)["body"]
        except Exception:  # noqa: BLE001 - probe failure means no proof
            return None
        if "<CommonPrefixes>" in doc or "<Contents>" in doc:
            return False
        return True


def _fixture_name(url: str) -> str:
    """Deterministic fixture filename: page 1 is {job}.html, older pages are
    {job}.{buildId}.html, matching the ?buildId= pagination."""
    m = re.match(r"/job-history/gs/test-platform-results/logs/([^/?]+)(?:\?buildId=(\d+))?",
                 url.split("prow.ci.openshift.org", 1)[-1])
    if not m:
        return hashlib.sha1(url.encode()).hexdigest() + ".html"
    job, build_id = m.group(1), m.group(2)
    return f"{job}.{build_id}.html" if build_id else f"{job}.html"


# ---------------------------------------------------------------------------
# Page parsing
# ---------------------------------------------------------------------------

def parse_builds(html: str) -> list[dict]:
    """Parse `var allBuilds = [...]` (newest first) into build dicts with
    parsed timestamps."""
    m = ALL_BUILDS_RE.search(html)
    if not m:
        raise ValueError("job-history page has no allBuilds data")
    raw = json.loads(m.group(1))
    builds = []
    for b in raw:
        started = _parse_ts(b.get("Started"))
        if started is None:
            continue
        duration_s = (b.get("Duration") or 0) / 1e9
        builds.append({
            "id": str(b.get("ID", "")),
            "state": b.get("Result") or "",
            "started": started,
            "completed": started + dt.timedelta(seconds=duration_s),
            "url": PROW_BASE + b.get("SpyglassLink", "") if b.get("SpyglassLink") else "",
        })
    if raw and not builds:
        # Non-empty raw history where nothing parsed is a parsing failure,
        # not a quiet job: report it (raise -> fetch_error, with the
        # zero-builds probe then deciding never_ran vs real failure) rather
        # than a confident "no runs" over real history the page did contain.
        raise ValueError(
            f"allBuilds held {len(raw)} builds but none parsed "
            f"(unparseable Started timestamps?)")
    return builds


def older_link(html: str) -> str | None:
    m = OLDER_LINK_RE.search(html)
    return PROW_BASE + m.group(1) if m else None


def iso_z(value: dt.datetime) -> str:
    """ISO-8601 with a Z suffix, matching the Prow timestamps we parse."""
    return value.isoformat().replace("+00:00", "Z")


def _parse_ts(value) -> dt.datetime | None:
    if not value or not isinstance(value, str):
        return None
    try:
        return dt.datetime.fromisoformat(value.replace("Z", "+00:00"))
    except ValueError:
        return None


# ---------------------------------------------------------------------------
# Per-job collection
# ---------------------------------------------------------------------------

def collect_job(job: str, source: PageSource, now: dt.datetime,
                max_pages: int) -> dict:
    """Fetch one job's history. Returns the per-job result dict; raises on
    retrieval failure (the caller turns that into a fetch_error marker)."""
    previous_start = now - dt.timedelta(days=COVERAGE_DAYS)
    url = JOB_HISTORY_URL.format(job=job)
    builds: list[dict] = []
    pages = 0
    exhausted = False

    while True:
        html = source.get(url)
        page_builds = parse_builds(html)
        builds.extend(page_builds)
        pages += 1
        oldest = min((b["started"] for b in page_builds), default=None)
        nxt = older_link(html)
        if nxt is None:
            exhausted = True
            break
        if oldest is not None and oldest < previous_start:
            break  # coverage reached: past the previous window's start
        if pages >= max_pages:
            break  # capped without proof of exhaustion -> incomplete
        url = nxt

    # Newest first across pages (pages are newest-first but overlap at the
    # boundary build; deduplicate by ID, then sort).
    seen = {}
    for b in builds:
        seen.setdefault(b["id"], b)
    builds = sorted(seen.values(), key=lambda b: b["started"], reverse=True)

    # A page can contain builds that started after `now` (clock skew, or a
    # pinned --now): the reporting windows end at `now`, so exclude them.
    builds = [b for b in builds if b["started"] <= now]

    terminal = [b for b in builds if b["state"] in TERMINAL_RESULTS]
    current_start = now - dt.timedelta(days=WINDOW_DAYS)
    oldest_retrieved = min((b["started"] for b in terminal), default=None)

    def window_complete(start: dt.datetime) -> bool:
        if exhausted:
            return True
        if oldest_retrieved is None:
            return False  # nothing retrieved, no exhaustion proof
        return oldest_retrieved < start

    def window_counts(start: dt.datetime, end: dt.datetime | None) -> dict:
        w = [b for b in terminal if b["started"] >= start
             and (end is None or b["started"] < end)]
        return {
            "pass": sum(1 for b in w if b["state"] == PASS_RESULT),
            "fail": sum(1 for b in w if b["state"] == FAIL_RESULT),
            "other_terminal": sum(1 for b in w if b["state"] not in
                                  (PASS_RESULT, FAIL_RESULT)),
            "complete": window_complete(start),
        }

    current = window_counts(current_start, None)
    previous = window_counts(previous_start, current_start)

    # Consecutive failures: newest backward until a non-FAILURE build.
    consecutive = 0
    for b in terminal:
        if b["state"] == FAIL_RESULT:
            consecutive += 1
        else:
            break

    streak_start = None
    if consecutive > 0:
        oldest_streak_build = terminal[consecutive - 1]
        if consecutive < len(terminal) or exhausted:
            streak_start = iso_z(oldest_streak_build["started"])
        else:
            # The whole retrieved history failed and more builds may exist:
            # the streak begins at least this far back.
            streak_start = f"before {iso_z(oldest_streak_build['started'])}"

    last_failure = None
    for b in terminal:
        if b["state"] == FAIL_RESULT:
            last_failure = {
                "id": b["id"], "state": b["state"],
                "started": iso_z(b["started"]), "url": b["url"],
            }
            break

    # Latest completed build (newest terminal build), whatever its result —
    # consumers that report "latest result" need it even when it passed.
    latest_build = None
    if terminal:
        b = terminal[0]
        latest_build = {
            "id": b["id"], "state": b["state"],
            "started": iso_z(b["started"]), "url": b["url"],
        }

    failed_runs_current = [
        {"id": b["id"], "state": b["state"],
         "started": iso_z(b["started"]),
         "completed": iso_z(b["completed"]), "url": b["url"]}
        for b in terminal
        if b["state"] == FAIL_RESULT and b["started"] >= current_start
    ]

    return {
        "current": current,
        "previous": previous,
        "consecutive_failures": consecutive,
        "streak_start": streak_start,
        "last_failure": last_failure,
        "latest_build": latest_build,
        "failed_runs_current": failed_runs_current,
        "error": None,
        # Diagnostics (not part of the report contract; safe to ignore).
        "pages_fetched": pages,
        "source_exhausted": exhausted,
    }


# ---------------------------------------------------------------------------
# Main
# ---------------------------------------------------------------------------

def main(argv=None) -> int:
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--registry", "--job-list", dest="registry",
                    default=DEFAULT_REGISTRY,
                    help="registry YAML URL/path, or a .json list of prow_job "
                         "names (default: the rosa-e2e generated registry)")
    ap.add_argument("--out", help="write JSON here instead of stdout")
    ap.add_argument("--only", action="append", default=[],
                    help="debug only: collect just this prow_job (repeatable); "
                         "never use for a report run")
    ap.add_argument("--max-pages", type=int, default=20,
                    help="page cap per job (default 20); hitting it without "
                         "exhausting the source marks windows incomplete")
    ap.add_argument("--timeout", type=float, default=30,
                    help="per-request timeout in seconds (default 30)")
    ap.add_argument("--fixture-dir", type=Path,
                    help="offline mode: read pages from this directory instead "
                         "of the network (generate one with make_fixtures.py)")
    ap.add_argument("--now", help="ISO timestamp to run as (tests/fixtures); "
                                  "defaults to the current time")
    args = ap.parse_args(argv)

    now = (_parse_ts(args.now) if args.now else
           dt.datetime.now(dt.timezone.utc))
    if now is None:
        ap.error(f"--now is not an ISO timestamp: {args.now!r}")

    categories = load_registry(args.registry, args.timeout)
    jobs = {j for c in categories for j in c["jobs"]}
    if args.only:
        selected = [j for j in jobs if j in set(args.only)]
        missing = set(args.only) - set(selected)
        if missing:
            ap.error(f"--only names not in the registry: {sorted(missing)}")
    else:
        selected = sorted(jobs)

    source = PageSource(args.fixture_dir, args.timeout)
    results = {}
    errors = 0
    never_ran = 0
    for i, job in enumerate(selected, 1):
        try:
            results[job] = collect_job(job, source, now, args.max_pages)
        except Exception as exc:  # noqa: BLE001 - every failure is a marker
            # A failed history page is not always an unknown: when the job's
            # build prefix in the results bucket is provably empty, the job
            # has zero completed builds — a complete-empty window for both
            # windows, not a fetch error. One never-run job can then no
            # longer blank an otherwise-green category.
            if source.confirms_zero_builds(job) is True:
                never_ran += 1
                results[job] = {
                    "current": {"pass": 0, "fail": 0, "other_terminal": 0,
                                "complete": True},
                    "previous": {"pass": 0, "fail": 0, "other_terminal": 0,
                                 "complete": True},
                    "consecutive_failures": 0, "streak_start": None,
                    "last_failure": None, "latest_build": None,
                    "failed_runs_current": [],
                    "error": None, "never_ran": True,
                }
            else:
                errors += 1
                results[job] = {
                    "current": None, "previous": None,
                    "consecutive_failures": 0, "streak_start": None,
                    "last_failure": None, "latest_build": None,
                    "failed_runs_current": [],
                    "error": f"fetch_error: {exc}",
                }
        if i % 25 == 0 or i == len(selected):
            log(f"{i}/{len(selected)} jobs collected "
                f"({errors} errors, {never_ran} never ran)")

    doc = {
        "generated_at": iso_z(dt.datetime.now(dt.timezone.utc)),
        "now": iso_z(now),
        "registry_url": str(args.registry),
        "registry_categories": [{"id": c["id"], "jobs": len(c["jobs"])}
                                for c in categories],
        "jobs_total": len(selected),
        "jobs_ok": len(selected) - errors,
        "jobs_error": errors,
        "jobs_never_ran": never_ran,
        "jobs": results,
    }
    payload = json.dumps(doc, indent=1)
    if args.out:
        # mkdir before write: a fresh workspace's --out parent (e.g.
        # /workspace/.work) may not exist, and losing the sweep's output to
        # FileNotFoundError at the last moment wastes the whole run.
        out_path = Path(args.out)
        out_path.parent.mkdir(parents=True, exist_ok=True)
        out_path.write_text(payload + "\n", encoding="utf-8")
        log(f"wrote {args.out}")
    else:
        print(payload)
    return 0


if __name__ == "__main__":
    sys.exit(main())
