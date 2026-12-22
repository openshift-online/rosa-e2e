#!/usr/bin/env python3
"""Unit tests for the rosa-ci-health-report collector.

Runnable offline with no third-party dependencies:
    python3 -I -m unittest discover -s .agents/skills/rosa-ci-health-report/scripts -p 'test_*.py'
No fixture files are committed: the end-to-end test generates the
offline fixture set into a temp dir via make_fixtures.py, and the
accurate local signal is a live run against today's Prow data.
"""

from __future__ import annotations

import datetime as dt
import json
import os
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

import collect_history as ch  # noqa: E402

NOW = dt.datetime(2026, 12, 2, 12, 0, 0, tzinfo=dt.timezone.utc)
CURRENT_START = NOW - dt.timedelta(days=7)   # 2026-11-25T12:00:00Z
PREVIOUS_START = NOW - dt.timedelta(days=14)  # 2026-11-18T12:00:00Z


def iso(day: str, hour: int = 3) -> str:
    return f"{day}T{hour:02d}:00:00Z"


def day(i: int, hour: int = 3) -> str:
    """Day-string i days before NOW (0 = 2026-12-02)."""
    return (NOW - dt.timedelta(days=i)).strftime("%Y-%m-%d")


def last_days(n: int) -> list[str]:
    """The last n day-strings ending 2026-12-02 (newest first)."""
    return [day(i) for i in range(n)]


def build(bid: str, day: str, result: str, hour: int = 3) -> dict:
    started = dt.datetime.fromisoformat(iso(day, hour).replace("Z", "+00:00"))
    return {
        "SpyglassLink": f"/view/gs/test-platform-results/logs/job/{bid}",
        "ID": bid,
        "Started": iso(day, hour),
        "Duration": int((started.timestamp() % 3600) * 1e9),
        "Result": result,
        "Refs": None,
    }


def page(builds: list[dict], older_build_id: str | None = None) -> str:
    arr = json.dumps(builds)
    older = ""
    if older_build_id:
        older = (f'<a href="/job-history/gs/test-platform-results/logs/job'
                 f'?buildId={older_build_id}">&lt;- Older Runs</a>')
    return f"<html><script>var allBuilds = {arr};</script>{older}</html>"


def write_fixture(tmp: Path, job: str, builds: list[dict],
                  older_build_id: str | None = None,
                  build_id: str | None = None) -> None:
    name = f"{job}.{build_id}.html" if build_id else f"{job}.html"
    (tmp / name).write_text(page(builds, older_build_id), encoding="utf-8")


class ParseTests(unittest.TestCase):
    def test_parses_real_page_format(self):
        html = ('<script>var allBuilds = [{"SpyglassLink":"/view/gs/x/1",'
                '"ID":"2127961371709542400","Started":"2026-12-02T03:01:46Z",'
                '"Duration":5711000000000,"Result":"SUCCESS","Refs":null},'
                '{"SpyglassLink":"/view/gs/x/2","ID":"2127961371709542300",'
                '"Started":"2026-12-01T03:01:49Z","Duration":5002000000000,'
                '"Result":"FAILURE","Refs":null}];</script>')
        builds = ch.parse_builds(html)
        self.assertEqual(len(builds), 2)
        self.assertEqual(builds[0]["state"], "SUCCESS")
        self.assertEqual(builds[0]["url"], "https://prow.ci.openshift.org/view/gs/x/1")
        self.assertEqual(builds[0]["started"].year, 2026)
        # Duration is nanoseconds; completion is after the start.
        self.assertGreater(builds[0]["completed"], builds[0]["started"])

    def test_missing_allbuilds_is_an_error(self):
        with self.assertRaises(ValueError):
            ch.parse_builds("<html>no data here</html>")

    def test_all_builds_unparseable_is_an_error(self):
        # Real history where nothing parses is a parsing failure, not a
        # quiet job: raising prevents a confident "no runs" (complete 0/0
        # windows) over history the page did contain.
        html = ('<script>var allBuilds = [{"ID":"1","Started":"garbage",'
                '"Result":"SUCCESS","Duration":1000000000},'
                '{"ID":"2","Started":"","Result":"SUCCESS",'
                '"Duration":1000000000}];</script>')
        with self.assertRaises(ValueError):
            ch.parse_builds(html)

    def test_empty_allbuilds_is_still_quiet(self):
        # An empty allBuilds array is a legitimately quiet page (exhausted
        # source): no raise, so windows complete with zero builds.
        self.assertEqual(ch.parse_builds(page([], None)), [])

    def test_older_link(self):
        self.assertIsNone(ch.older_link(page([], None)))
        link = ch.older_link(page([], "42"))
        self.assertEqual(link,
                         "https://prow.ci.openshift.org/job-history/gs/"
                         "test-platform-results/logs/job?buildId=42")


class CollectJobTests(unittest.TestCase):
    def collect(self, job: str, tmp: Path, max_pages: int = 20) -> dict:
        return ch.collect_job(job, ch.PageSource(tmp, timeout=5), NOW, max_pages)

    def test_documented_consecutive_failures_example(self):
        # [FAIL, FAIL, FAIL, PASS, FAIL, PASS, PASS] newest-first -> 3,
        # streak starts at the third build.
        with tempfile.TemporaryDirectory() as d:
            tmp = Path(d)
            days = [day(i) for i in range(1, 10)]  # 12-01 back to 11-23
            results = ["FAILURE", "FAILURE", "FAILURE", "SUCCESS", "FAILURE",
                       "SUCCESS", "SUCCESS", "SUCCESS", "SUCCESS"]
            builds = [build(str(i), d, res)
                      for i, (d, res) in enumerate(zip(days, results))]
            write_fixture(tmp, "job", builds)
            out = self.collect("job", tmp)
        self.assertEqual(out["consecutive_failures"], 3)
        self.assertEqual(out["streak_start"], iso(day(3)))
        self.assertEqual(out["current"]["fail"], 4)
        self.assertEqual(out["current"]["pass"], 2)
        self.assertEqual(out["previous"]["pass"], 3)
        self.assertTrue(out["current"]["complete"])
        self.assertTrue(out["previous"]["complete"])
        self.assertEqual(len(out["failed_runs_current"]), 4)
        self.assertEqual(out["last_failure"]["id"], "0")
        # latest_build is the newest terminal build, whatever its result —
        # here a FAILURE (id 0, the newest of the fixture).
        self.assertEqual(out["latest_build"]["id"], "0")
        self.assertEqual(out["latest_build"]["state"], "FAILURE")

    def test_latest_build_is_newest_even_when_passing(self):
        # Newest build passed: latest_build still reports it (id + result +
        # Prow URL), which "latest result" reporting needs and the
        # last_failure field cannot provide.
        with tempfile.TemporaryDirectory() as d:
            tmp = Path(d)
            days = [day(i) for i in range(1, 10)]
            results = ["SUCCESS", "FAILURE", "FAILURE", "SUCCESS",
                       "SUCCESS", "SUCCESS", "SUCCESS", "SUCCESS", "SUCCESS"]
            builds = [build(str(i), d, res)
                      for i, (d, res) in enumerate(zip(days, results))]
            write_fixture(tmp, "job", builds)
            out = self.collect("job", tmp)
        self.assertEqual(out["latest_build"]["id"], "0")
        self.assertEqual(out["latest_build"]["state"], "SUCCESS")
        self.assertIn("/logs/job/0", out["latest_build"]["url"])
        self.assertEqual(out["consecutive_failures"], 0)
        self.assertEqual(out["last_failure"]["id"], "1")

    def test_all_fail_not_exhausted_gets_before_qualifier(self):
        with tempfile.TemporaryDirectory() as d:
            tmp = Path(d)
            builds = [build(str(i), day(i), "FAILURE")
                      for i in range(1, 13)]  # 12-01 back to 11-20, all failing
            write_fixture(tmp, "job", builds,
                          older_build_id=builds[-1]["ID"])
            # Page 2 reaches past the previous window's start (so collection
            # stops there) but still has an Older link: the source is not
            # exhausted and the streak may extend further back.
            write_fixture(tmp, "job",
                          [build("100", day(13), "FAILURE"),
                           build("101", day(14), "FAILURE"),
                           build("102", day(15), "FAILURE")],
                          older_build_id="999",
                          build_id=builds[-1]["ID"])
            out = self.collect("job", tmp)
        self.assertEqual(out["consecutive_failures"], 15)
        self.assertEqual(out["streak_start"], "before " + iso(day(15)))

    def test_all_fail_exhausted_gets_exact_streak_start(self):
        with tempfile.TemporaryDirectory() as d:
            tmp = Path(d)
            builds = [build(str(i), day(i), "FAILURE")
                      for i in range(1, 13)]
            write_fixture(tmp, "job", builds, older_build_id=None)
            out = self.collect("job", tmp)
        self.assertEqual(out["consecutive_failures"], 12)
        self.assertEqual(out["streak_start"], iso(day(12)))

    def test_pending_excluded_aborted_is_other_terminal(self):
        with tempfile.TemporaryDirectory() as d:
            tmp = Path(d)
            builds = [
                build("1", day(1), "SUCCESS"),
                build("2", day(2), "ABORTED"),
                build("3", day(3), "PENDING"),
                build("4", day(4), "FAILURE"),
                build("5", day(12), "SUCCESS"),
            ]
            write_fixture(tmp, "job", builds)
            out = self.collect("job", tmp)
        self.assertEqual(out["current"]["pass"], 1)
        self.assertEqual(out["current"]["fail"], 1)
        self.assertEqual(out["current"]["other_terminal"], 1)  # ABORTED
        self.assertEqual(out["consecutive_failures"], 0)  # newest passed
        self.assertIsNone(out["streak_start"])

    def test_quiet_exhausted_source_is_complete(self):
        with tempfile.TemporaryDirectory() as d:
            tmp = Path(d)
            write_fixture(tmp, "job", [], older_build_id=None)
            out = self.collect("job", tmp)
        self.assertEqual(out["current"]["pass"], 0)
        self.assertEqual(out["current"]["fail"], 0)
        self.assertTrue(out["current"]["complete"])
        self.assertTrue(out["previous"]["complete"])
        self.assertEqual(out["failed_runs_current"], [])

    def test_page_cap_marks_windows_incomplete(self):
        with tempfile.TemporaryDirectory() as d:
            tmp = Path(d)
            # One page: oldest retrieved 11-20 (inside the previous window),
            # with an Older link we are not allowed to follow (max_pages=1).
            builds = [build(str(i), day(i), "SUCCESS")
                      for i in range(1, 13)]
            write_fixture(tmp, "job", builds,
                          older_build_id=builds[-1]["ID"])
            out = self.collect("job", tmp, max_pages=1)
        self.assertTrue(out["current"]["complete"])   # reached past 11-25
        self.assertFalse(out["previous"]["complete"])  # capped before 11-18
        self.assertFalse(out["source_exhausted"])

    def test_pagination_and_overlap_dedup(self):
        with tempfile.TemporaryDirectory() as d:
            tmp = Path(d)
            page1 = [build(str(i), day(i), "SUCCESS")
                     for i in range(1, 8)]  # 12-01 .. 11-25
            oldest_id = page1[-1]["ID"]
            page2 = [  # repeats the boundary build, then reaches past 11-18
                page1[-1],
                build("100", day(8), "SUCCESS"),
                build("101", day(9), "SUCCESS"),
                build("102", day(10), "SUCCESS"),
                build("103", day(11), "SUCCESS"),
                build("104", day(12), "SUCCESS"),
                build("105", day(15), "SUCCESS"),  # past previous start
            ]
            write_fixture(tmp, "job", page1, older_build_id=oldest_id)
            write_fixture(tmp, "job", page2, older_build_id="999",
                          build_id=oldest_id)
            out = self.collect("job", tmp)
        self.assertEqual(out["pages_fetched"], 2)
        # Current window [11-25T12, now): 12-01..11-26 (the 11-25T03 build
        # falls in the previous window); previous: 11-25T03 + 11-24..11-20.
        self.assertEqual(out["current"]["pass"], 6)
        self.assertEqual(out["previous"]["pass"], 6)
        self.assertTrue(out["previous"]["complete"])

    def test_builds_after_now_are_excluded(self):
        # Pages can contain builds newer than the pinned --now (clock skew,
        # or a later fetch); the windows end at `now`, so such builds count
        # nowhere — not in the rates and not as streak-breakers.
        with tempfile.TemporaryDirectory() as d:
            tmp = Path(d)
            builds = [
                build("1", day(0), "FAILURE", hour=15),  # after NOW (12:00)
                build("2", day(0), "SUCCESS"),
                build("3", day(1), "FAILURE"),
                build("4", day(12), "SUCCESS"),
            ]
            write_fixture(tmp, "job", builds)
            out = self.collect("job", tmp)
        self.assertEqual(out["consecutive_failures"], 0)  # newest is the 03:00 pass
        self.assertEqual(out["current"]["pass"], 1)
        self.assertEqual(out["current"]["fail"], 1)
        self.assertEqual(len(out["failed_runs_current"]), 1)

    def test_missing_fixture_is_an_error(self):
        # collect_job raises; main() turns any such failure into the per-job
        # fetch_error marker (covered end to end by the dry-run fixtures'
        # intentionally absent error job).
        with tempfile.TemporaryDirectory() as d:
            tmp = Path(d)
            with self.assertRaises(Exception):
                self.collect("no-such-job", tmp)

    def test_zero_builds_marker_confirms_never_ran(self):
        # A failed history page plus a zero-build proof (the fixture-mode
        # marker standing in for an empty GCS prefix listing) yields a
        # never_ran result with complete empty windows, not a fetch_error:
        # one never-run job must not blank an otherwise-green category.
        with tempfile.TemporaryDirectory() as d:
            tmp = Path(d)
            source = ch.PageSource(tmp, timeout=5)
            self.assertIsNone(source.confirms_zero_builds("some-job"))
            (tmp / "zero-builds.some-job.txt").write_text("", encoding="utf-8")
            self.assertTrue(source.confirms_zero_builds("some-job"))
            # job with builds elsewhere: no marker -> no proof -> fetch_error
            self.assertIsNone(source.confirms_zero_builds("other-job"))

    def test_main_never_ran_not_an_error(self):
        # End to end: a registry job whose fixture is missing but which
        # carries the zero-builds marker is never_ran with complete 0/0
        # windows, and jobs_ok counts it as collected.
        import make_fixtures
        tmp = Path(tempfile.mkdtemp())
        make_fixtures.main(["--out", str(tmp)])
        fd = tmp / "prow-pages"
        reg = tmp / "jobs.json"
        reg.write_text(json.dumps(["periodic-ci-never-ran",
                                   "periodic-ci-rosa-e2e-fixture-quiet"]),
                       encoding="utf-8")
        (fd / "zero-builds.periodic-ci-never-ran.txt").write_text(
            "", encoding="utf-8")
        out = tmp / "out.json"
        rc = ch.main(["--registry", str(reg), "--fixture-dir", str(fd),
                      "--now", NOW.isoformat(), "--out", str(out)])
        self.assertEqual(rc, 0)
        doc = json.loads(out.read_text(encoding="utf-8"))
        self.assertEqual(doc["jobs_total"], 2)
        self.assertEqual(doc["jobs_ok"], 2)  # never_ran is not an error
        self.assertEqual(doc["jobs_never_ran"], 1)
        self.assertEqual(doc["jobs_error"], 0)
        nr = doc["jobs"]["periodic-ci-never-ran"]
        self.assertTrue(nr["never_ran"])
        self.assertIsNone(nr["error"])
        self.assertTrue(nr["current"]["complete"])
        self.assertEqual(nr["current"]["pass"], 0)
        # still collected normally alongside the never-ran job
        self.assertEqual(doc["jobs"]["periodic-ci-rosa-e2e-fixture-quiet"]
                         ["current"]["pass"], 0)
        self.assertTrue(doc["jobs"]["periodic-ci-rosa-e2e-fixture-quiet"]
                        ["current"]["complete"])

    def test_out_parent_created_when_missing(self):
        # A fresh workspace's --out parent (e.g. /workspace/.work) may not
        # exist: main() must create it, not lose the sweep's output to
        # FileNotFoundError after the last request already finished.
        import make_fixtures
        tmp = Path(tempfile.mkdtemp())
        make_fixtures.main(["--out", str(tmp)])
        missing_parent = tmp / "a" / "b" / "does-not-exist"
        out = missing_parent / "out.json"
        rc = ch.main([
            "--registry", str(tmp / "mini-registry.yaml"),
            "--fixture-dir", str(tmp / "prow-pages"),
            "--now", NOW.isoformat(), "--out", str(out),
        ])
        self.assertEqual(rc, 0)
        doc = json.loads(out.read_text(encoding="utf-8"))
        self.assertEqual(doc["jobs_total"],
                         doc["jobs_ok"] + doc["jobs_error"])


class RegistryTests(unittest.TestCase):
    def test_json_job_list(self):
        with tempfile.TemporaryDirectory() as d:
            p = Path(d) / "jobs.json"
            p.write_text(json.dumps(["job-a", "job-b"]), encoding="utf-8")
            cats = ch.load_registry(str(p))
        self.assertEqual(cats, [{"id": "all", "jobs": ["job-a", "job-b"]}])

    def test_yaml_registry(self):
        try:
            import yaml  # noqa: F401
        except ImportError:
            self.skipTest("PyYAML not installed")
        with tempfile.TemporaryDirectory() as d:
            p = Path(d) / "reg.yaml"
            p.write_text(
                "categories:\n"
                "  - id: cat-a\n"
                "    name: Cat A\n"
                "    jobs:\n"
                "      - name: A1\n"
                "        prow_job: job-a\n"
                "  - id: cat-b\n"
                "    jobs:\n"
                "      - name: B1\n"
                "        prow_job: job-b\n",
                encoding="utf-8")
            cats = ch.load_registry(str(p))
        self.assertEqual([c["id"] for c in cats], ["cat-a", "cat-b"])
        self.assertEqual(cats[0]["jobs"], ["job-a"])


class DryRunTests(unittest.TestCase):
    """End-to-end against the offline fixture set, generated on the fly by
    make_fixtures.py into a temp dir (the same set the documented dry-run
    commands use). Nothing fixture-shaped is committed."""

    def test_dry_run_output(self):
        try:
            import yaml  # noqa: F401
        except ImportError:
            self.skipTest("PyYAML not installed")
        import make_fixtures
        tmp = Path(tempfile.mkdtemp())
        make_fixtures.main(["--out", str(tmp)])
        out = tmp / "out.json"
        rc = ch.main([
            "--registry", str(tmp / "mini-registry.yaml"),
            "--fixture-dir", str(tmp / "prow-pages"),
            "--now", NOW.isoformat(),
            "--out", str(out),
        ])
        self.assertEqual(rc, 0)
        doc = json.loads(out.read_text(encoding="utf-8"))
        self.assertEqual(doc["jobs_total"], doc["jobs_ok"] + doc["jobs_error"])
        jobs = doc["jobs"]
        self.assertEqual(len(jobs), doc["jobs_total"])

        healthy = jobs["periodic-ci-rosa-e2e-fixture-healthy"]
        self.assertEqual(healthy["current"]["pass"], 7)
        self.assertTrue(healthy["current"]["complete"])

        failing = jobs["periodic-ci-rosa-e2e-fixture-failing"]
        self.assertEqual(failing["consecutive_failures"], 3)
        self.assertEqual(failing["streak_start"], iso("2026-11-30"))
        self.assertEqual(len(failing["failed_runs_current"]), 3)

        streak = jobs["periodic-ci-rosa-e2e-fixture-streak"]
        self.assertTrue(streak["streak_start"].startswith("before "))

        quiet = jobs["periodic-ci-rosa-e2e-fixture-quiet"]
        self.assertEqual(quiet["current"]["pass"], 0)
        self.assertTrue(quiet["current"]["complete"])

        broken = jobs["periodic-ci-rosa-e2e-fixture-error"]
        self.assertIsNotNone(broken["error"])

        paged = jobs["periodic-ci-rosa-e2e-fixture-paged"]
        self.assertEqual(paged["pages_fetched"], 2)
        self.assertTrue(paged["previous"]["complete"])


if __name__ == "__main__":
    unittest.main()
