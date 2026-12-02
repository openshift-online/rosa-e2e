# Step 5: Failure analysis (threaded replies)

After the top-level summary, include **separate threaded replies** for the
selected failing categories (see scope cap below) using the delimiter-based
threading system. Put `---THREAD_DETAILS---` after your main summary, then each
threaded reply separated by `---THREAD_BREAK---`. One reply per analyzed
category.

**Response delivery:** Compose your entire output — summary + all threaded
replies — as a single `set_response_element` call. The `---THREAD_DETAILS---`
delimiter separates the top-level message from threaded content. Do NOT use
separate `set_response_element` calls for the summary and threads — the
threading system splits on delimiters within a single element.

Example structure:
```
{top-level summary content}

---THREAD_DETAILS---

{first category failure analysis}

---THREAD_BREAK---

{second category failure analysis}
```

For each selected failing job in the category (up to the scope cap):
1. Fetch the build log from the most recent failure using Prow CI tools or
   `fetch_web_content` on the artifacts URL
2. Identify the specific failure: key error messages, failing test names,
   failing step
3. For OCM FVT jobs, also check the `cs-telemetry` logs in the Prow artifacts.
   These contain Clusters Service-side request/response data that can reveal CS
   errors, timeouts, or API failures that caused the test to fail. Look in the
   artifacts directory for files matching `cs-telemetry*` or `cs_telemetry*`.
4. Perform root cause analysis using Sippy, Prow CI tools, or other available
   tools
5. Classify the failure using the buckets below
6. Note how frequently the job has failed recently (e.g., "3 of 7 runs failed
   this week")
7. Link to the failing Prow job run(s)

**Classification buckets:** Classify each analyzed failure into one of four
categories:
- **Product bug** — a real defect in OCP or ROSA shipped code → track as
  OCPBUGS or ROSAENG Jira
- **Env/config issue** — staging environment is flaky, under-provisioned, or
  misconfigured → config change PR
- **Test bug** — test logic error: bad assertion, race condition, hardcoded
  value that drifted → test code PR (primary auto-fix target)
- **Resilience / de-flake** — underlying behavior is correct but test is
  brittle against timing or environment variance → hardening PR (Eventually,
  retries, timeouts)

Use these exact labels in the `failure_classification` artifact field.

For deeper pass rate analysis, query the Sippy API across all ROSA synthetic
releases and merge results:
- `https://sippy.dptools.openshift.org/api/jobs?release=rosa-stage&limit=200`
- `https://sippy.dptools.openshift.org/api/jobs?release=rosa-integration&limit=200`
- `https://sippy.dptools.openshift.org/api/jobs?release=rosa-production&limit=200`

Format each threaded reply like:

```
{emoji} *{Category} -- {rate}% pass rate* {trend}

*{Job Name}* -- {pass}/{total} (<job-history link>)
{Short summary of failure: key error, failing test/step}
Failing since {date}. {Root cause analysis.}

*{Job Name}* -- {pass}/{total} (<job-history link>)
{Short summary and analysis}
```

`Failing since` takes the streak's first-failure timestamp from the step 2
script output — the oldest build in the job's `consecutive_failures` run, which
may lie in the previous window. When the script reports the streak start as
`before {date}`, print that form (`Failing since before {date}.`) rather than
guessing a date. A job with `consecutive_failures` = 0 has no streak start (its
most recent build passed): omit the `Failing since` sentence entirely rather
than printing the latest failure's date as a streak start.

**Scope cap:** Analyze the 5 worst categories first (lowest pass rate). For
each, analyze at most 5 failing jobs (worst pass rate first). This keeps the
report actionable without requiring excessive tool calls. If more categories
are failing, note the count in the last failure-analysis reply (e.g., "2
additional categories below 80% — see Prow dashboard for details").

**Skip informing jobs in failure analysis.** Jobs with `informing: true` in the
registry are pre-GA project validation; do not select them for analysis and do
not let their failures pull a category into the analyzed set. Exception: an
informing-job failure whose root cause is a shared-infrastructure defect with
evidence that the same defect also affects at least one release-gating job
(e.g. the same gather step or credential mount failing in gating jobs in the
same window) is analyzed normally, with the fix routed to the affected gating
job.

## Reference: common failure patterns

These are patterns that come up often. Use them as hints, not a rigid
checklist. Classify failures however makes sense based on what you find in the
logs.

- STS account-roles fallback crash: log ends with "checking available
  versions..." then exits (`set -o pipefail`)
- Conformance skip list: OCP-owned test regressions on latest nightly, not
  ROSA-specific
- VPC cleanup: leftover ENIs or security groups blocking deletion, usually
  self-resolving
- OCM login: `Cannot login` or `401 Unauthorized`, expired SSO credentials
- Boskos lease timeout: `failed to acquire lease`, all quota slices in use
- Prometheus alert flakes: transient alerts firing on fresh clusters
