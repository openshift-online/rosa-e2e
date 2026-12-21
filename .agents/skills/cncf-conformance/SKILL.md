---
name: cncf-conformance
description: Fetch OSD conformance test results from the periodic CI job, verify them, and prepare the CNCF k8s-conformance submission for a given OCP version. Use for requests like "submit conformance for 4.22" or "prepare the k8s-conformance submission for OCP 4.22".
---

# CNCF conformance submission for OpenShift Dedicated

Fetch the OSD conformance test results from the periodic CI job, verify they
pass, and prepare the CNCF Kubernetes conformance submission for the
`cncf/k8s-conformance` repository. The skill stops before commit, push or PR:
the submission is prepared locally and handed to the user, because
`cncf/k8s-conformance` is an external repository.

## Input

This skill takes an OCP version as input (e.g. `4.22`, `5.0`). If no version is
provided, ask the user for the OCP version.

**Validate the input before running any other command.** The version must match
`^[0-9]+\.[0-9]+$` (digits-dot-digit(s), nothing else); stop and re-ask on any
mismatch — never sanitize or trim the value yourself, and never build a command
from unvalidated input. From the validated value derive the workflow variables:
`OCP_VERSION` (the input minor, used for the step 1 mapping), `K8S_MINOR` (from
the step 1 mapping, e.g. `1.35`), and later `RUN_ID`, `ARTIFACTS_BASE` and
`WORK_DIR`. The full product version written to PRODUCT.yaml
(`OCP_FULL_VERSION`, e.g. `4.22.2`) is derived later, from the selected run's
test results (step 4) — never from the bare input.

**Variables span steps.** Steps 2–8 share those variables. Run the commands in
one shell session, or record each value (a file under `/tmp` or echoing it in
the reply) and re-read it before use in a later invocation. Before running any
command that interpolates a variable, confirm it is set and nonempty — an empty
`RUN_ID` or `ARTIFACTS_BASE` means stop and re-derive it, never run the command
with the empty value.

**Prerequisites check (fail fast, before step 1).** With the input validated,
check authentication up front rather than failing mid-procedure after the user
has already confirmed inputs — stale gcloud tokens are the most common failure,
and they only surface on first use:

```bash
gh auth status --hostname github.com >/dev/null 2>&1 \
  || { echo "gh (github.com) is not authenticated — run: gh auth login"; exit 1; }
gcloud auth print-access-token >/dev/null 2>&1 \
  || { echo "gcloud tokens are stale — run: gcloud auth login"; exit 1; }
```

`gh auth status --hostname github.com` checks only the account this procedure
uses, so an expired credential on an unrelated host does not fail the check.
The pre-check deliberately does **not** probe the `test-platform-results`
bucket: read access (`storage.objects.get`) does not imply listing permission,
so a listing probe would wrongly reject an account that can read the
artifacts. Bucket access is checked by step 4's first artifact fetch — a 403
*with working auth* there means the account is not on the bucket's access
list; use an account that is, or obtain access.

A failed check stops the procedure; fixing it (`gh auth login` /
`gcloud auth login`) and re-running starts from the top — no state is kept
between attempts.

## Procedure

Follow steps 1→9 sequentially. Every verification is a hard gate: if any step
fails, stop and report the issue to the user — never proceed with a submission
whose version does not match or whose tests failed.

| Step | What | Read before executing |
|------|------|-----------------------|
| 1 | Determine the Kubernetes version | [references/version-mapping.md](references/version-mapping.md) |
| 2 | Check if the submission already exists | below |
| 3 | Find the latest passing job run | below |
| 4 | Verify the version matches | below |
| 5 | Verify all tests passed | below |
| 6 | Download artifacts | below |
| 7 | Prepare the submission | below |
| 8 | Pre-submission verification | below |
| 9 | Report and hand off | below |

Read the reference when step 1 begins, not before. Steps 2–6 are read-only
against live Prow/GCS data; steps 7–8 write only to a temporary directory and
`/tmp/k8s-conformance`.

### 1. Determine the Kubernetes version

OCP versions map to Kubernetes versions. Read
[references/version-mapping.md](references/version-mapping.md) for the
OCP→K8s mapping table and the periodic job name — it is the maintained source
for both. The e2e.log verification in step 4 is the authoritative check; the
mapping table only picks the expected value.

Confirm the K8s version with the user before proceeding.

### 2. Check if the submission already exists

Check whether a submission already exists for this version. A **confirmed 404**
means the submission is absent — continue. Any other failure (authentication,
network, rate limit) means the check is *unverified* — stop and report the
error; never treat an unverified check as "absent":

```bash
if gh api "repos/cncf/k8s-conformance/contents/v${K8S_MINOR}/openshift-dedicated" --jq '.[].name' 2>/tmp/cncf-gh-err; then
  echo "submission exists — inform the user and stop"
elif grep -q "Not Found" /tmp/cncf-gh-err; then
  echo "confirmed absent — continue"
else
  echo "API error — stop and report:"; cat /tmp/cncf-gh-err
fi
```

Only on the confirmed-absent path, also check for open PRs:

```bash
gh pr list --repo cncf/k8s-conformance --search "openshift-dedicated v${K8S_MINOR}" --state open
```

If any open PR exists for this version, inform the user and stop.

### 3. Find the latest passing job run

The periodic job is:
`periodic-ci-openshift-release-main-osd-conformance-aws-k8s-conformance`
(also listed in [references/version-mapping.md](references/version-mapping.md)).

List the job's recent completed builds from the Prow deck's job-history page.
This endpoint needs no GCS credentials and embeds each build's result, so no
per-run status fetch is needed. (The gcsweb directory listing it replaces
stopped serving anonymous requests — it now redirects to a Google sign-in.)

```bash
JOB="periodic-ci-openshift-release-main-osd-conformance-aws-k8s-conformance"
HISTORY_FILE=$(mktemp)
curl -sf "https://prow.ci.openshift.org/job-history/gs/test-platform-results/logs/${JOB}" -o "${HISTORY_FILE}" \
  || { echo "job-history download failed — stop and report"; exit 1; }
python3 - "${HISTORY_FILE}" <<'EOF'
import json, re, sys
html = open(sys.argv[1]).read()
m = re.search(r'var allBuilds = (\[.+?\]);', html, re.DOTALL)
if not m:
    sys.exit("no builds found on the job-history page — stop and report")
for b in json.loads(m.group(1)):
    if b.get("Result") and b["Result"] != "PENDING":
        print(b["ID"], b["Result"], b.get("Started", ""))
EOF
```

Collect the successful (`SUCCESS`) run IDs, newest first. Do not pick a single
run yet — the newest successful run may have been produced against a *newer*
Kubernetes minor than the version being submitted (the periodic job tracks the
latest release), so step 4's version check decides which successful run to use.

### 4. Verify the version matches

Apply this check to each successful run from step 3, newest first, and **use
the first run whose e2e.log matches the requested K8s minor** — do not stop at
the first mismatch if an older listed run may match. Only when no listed
successful run matches, stop and report that to the user.

For each candidate run — the `test-platform-results` artifacts are no longer
readable anonymously (the public gcsweb/https endpoints redirect to a Google
sign-in or 404), so fetch them with an authenticated `gcloud storage` account:

```bash
ARTIFACTS_BASE="gs://test-platform-results/logs/periodic-ci-openshift-release-main-osd-conformance-aws-k8s-conformance/${RUN_ID}/artifacts/aws-k8s-conformance/openshift-k8s-conformance/artifacts"

# Check the K8s version in the e2e log
gcloud storage cat "${ARTIFACTS_BASE}/e2e.log" | head -50
```

Look for version strings in the e2e.log (e.g., `v1.35.0`). The minor version
must match the expected K8s version for this run to be selected. A run whose
e2e.log cannot be fetched, or whose version differs, is skipped in favor of the
next successful run. Record the selected run's `RUN_ID` and `ARTIFACTS_BASE`
for steps 5–8.

**Derive the full OCP product version from the selected run's results** — the
OCP/cluster version recorded in the run's artifacts or e2e log (e.g. `v4.22.2`),
not the bare input minor (`4.22`); that full version is what step 7 writes to
PRODUCT.yaml. Verify the derived version's minor matches the validated input,
and confirm it with the user. If the full version cannot be extracted from the
results, ask the user for the exact version — never write the bare minor.

### 5. Verify all tests passed

Create the unique working directory the rest of the procedure uses, download
the selected run's junit_01.xml into it, and validate by parsing the XML — a
text grep for `failure>` is not sufficient (it misses self-closing elements,
`<error>` elements, and reports with no testcases at all). The download is
guarded so a failure stops the procedure — a stale file from an earlier run
must never validate — and this is the same file step 7 copies into the
submission:

```bash
WORK_DIR=$(mktemp -d)
gcloud storage cp "${ARTIFACTS_BASE}/junit_01.xml" "${WORK_DIR}/junit_01.xml" \
  || { echo "junit_01.xml download failed — stop"; exit 1; }
python3 - "${WORK_DIR}/junit_01.xml" <<'EOF'
import sys
import xml.etree.ElementTree as ET

try:
    root = ET.parse(sys.argv[1]).getroot()   # malformed XML raises here
except ET.ParseError as e:
    sys.exit(f"malformed junit_01.xml — stop and report: {e}")

cases = list(root.iter("testcase"))
if not cases:
    sys.exit("no testcases found in junit_01.xml — stop and report")

def outcome(c):
    if c.find("failure") is not None or c.find("error") is not None:
        return "bad"
    if c.find("skipped") is not None or c.get("skipped") in ("true", "1"):
        return "skipped"
    return "passed"

bad = [c for c in cases if outcome(c) == "bad"]
passed = [c for c in cases if outcome(c) == "passed"]
print(f"{len(cases)} testcases, {len(bad)} failures/errors, {len(passed)} passed")
sys.exit(1 if (bad or not passed) else 0)
EOF
```

Any parse error, zero testcases, a nonzero failure/error count, **or a zero
passed count** (a report where every testcase is skipped is not a passing
conformance run) means the run does not qualify: report the findings to the
user, move to the next successful run from step 3 (if any remain), or stop. Do
NOT proceed with a submission that has failing tests. Record the passed count —
step 9 reports it. A qualifying conformance run has 300+ testcases — treat a
much smaller count as suspicious and report it.

### 6. Download artifacts

Download the e2e.log into the same `${WORK_DIR}` step 5 created (the junit is
already there, validated); if the download fails, stop before step 7 copies
anything:

```bash
gcloud storage cp "${ARTIFACTS_BASE}/e2e.log" "${WORK_DIR}/e2e.log" || { echo "e2e.log download failed — stop"; exit 1; }
```

Verify both files are nonempty and look like the expected content (`head -1`
on each should show log/XML content, not an error page).

### 7. Prepare the submission

Ensure there is a local clone of the user's fork ready to work with:

1. **Check if the repo is already cloned locally:**
   ```bash
   ls /tmp/k8s-conformance/.git 2>/dev/null
   ```

2. **If not cloned**, fork and clone. Use `gh api user --jq .login` to get the
   current GitHub username. Note `gh repo fork` **creates a repository on
   GitHub** — it is the one step here that is not local-only, so confirm with
   the user first, and skip it in a dry run by cloning an existing fork:
   ```bash
   GH_USER=$(gh api user --jq .login)
   gh repo fork cncf/k8s-conformance --clone=false 2>/dev/null   # creates the fork — ask first
   gh repo clone "${GH_USER}/k8s-conformance" /tmp/k8s-conformance
   ```

3. **If already cloned**, sync it with upstream — but only after verifying it
   is actually *the authenticated user's* `k8s-conformance` clone with no work
   to lose. `git reset --hard` discards tracked changes and local commits, and
   a clone of someone else's fork would send the hand-off push to the wrong
   repository, so:
   ```bash
   cd /tmp/k8s-conformance
   GH_USER=$(gh api user --jq .login)
   git remote get-url origin            # must be ${GH_USER}/k8s-conformance
   git status --porcelain               # must be empty (no uncommitted changes)
   git log origin/master..HEAD --oneline  # must be empty (no local commits)
   ```
   If the remote does not point at the authenticated user's `k8s-conformance`
   fork, or either check shows work, do NOT reset. Ask the user: preserve the
   existing clone under a different path (or let them handle it) and make a
   fresh clone for this run.
   Only when all three checks pass:
   ```bash
   git checkout master
   git fetch origin
   git reset --hard origin/master
   ```

4. **Create the branch** — checking first whether a previous attempt left one
   behind. If `osd-v${K8S_MINOR}` already exists, do not fail or overwrite:
   ask the user whether to resume it (it may hold a prior prepared submission)
   or discard it and start fresh:
   ```bash
   cd /tmp/k8s-conformance
   if git show-ref --verify --quiet refs/heads/"osd-v${K8S_MINOR}"; then
    echo "branch osd-v${K8S_MINOR} already exists — ask: resume or restart"
    # resume: git checkout "osd-v${K8S_MINOR}"   (after the user confirms)
    # restart: confirm no work to preserve, then git branch -D "osd-v${K8S_MINOR}" && git checkout -b "osd-v${K8S_MINOR}"
   else
    git checkout -b "osd-v${K8S_MINOR}"
   fi
   ```

Copy the entire previous version's submission directory as a starting point,
then update only what changed. This ensures all static files (PRODUCT.yaml,
README.md) preserve exact formatting, trademarks, and content from the last
accepted submission. **When resuming an existing branch (step 7.4), do not
blindly overwrite files already prepared on it** — a customized README or an
already-copied artifact would be lost. Only copy files missing from the target
directory, and ask the user before replacing any file that already exists:

```bash
# Determine the previous K8s minor version from the mapping table in
# references/version-mapping.md
PREV_K8S_MINOR="1.34"  # adjust based on current submission

# Copy all files from the previous submission (resume: only missing files)
mkdir -p "v${K8S_MINOR}/openshift-dedicated"
for FILE in PRODUCT.yaml README.md; do
  if [ -f "v${K8S_MINOR}/openshift-dedicated/${FILE}" ]; then
    echo "${FILE} already present on this branch — ask before replacing"
  else
    gh api "repos/cncf/k8s-conformance/contents/v${PREV_K8S_MINOR}/openshift-dedicated/${FILE}" --jq '.content' | base64 -d > "v${K8S_MINOR}/openshift-dedicated/${FILE}"
  fi
done
```

#### Update PRODUCT.yaml version

The only change needed in PRODUCT.yaml is the `version` field — set it to the
full OCP product version derived from the selected run's results in step 4
(`OCP_FULL_VERSION`, e.g. `4.22.2`), not the bare input minor:

```bash
sed -i "s/^version: .*/version: v${OCP_FULL_VERSION}/" "v${K8S_MINOR}/openshift-dedicated/PRODUCT.yaml"
```

Do NOT modify any other fields. The previous submission's PRODUCT.yaml has
already been reviewed and accepted by CNCF.

#### Update README.md

Review the README.md copied from the previous submission. Update any
version-specific references if needed, but typically no changes are required
since the test process is the same across versions.

#### Copy test artifacts

Overwrite the test artifacts with the new results:

```bash
cp "${WORK_DIR}/e2e.log" "v${K8S_MINOR}/openshift-dedicated/e2e.log"
cp "${WORK_DIR}/junit_01.xml" "v${K8S_MINOR}/openshift-dedicated/junit_01.xml"
```

### 8. Pre-submission verification

Before committing, verify the submission files are correct. Run all checks and
present the results to the user. If any check fails, stop and report the issue
— do NOT commit, push, or create the PR.

1. **Verify PRODUCT.yaml** contains the correct OCP version and description:
   ```bash
   cat "v${K8S_MINOR}/openshift-dedicated/PRODUCT.yaml"
   ```
   Confirm the `version` field matches the OCP version from the test results
   (e.g., `v4.22.2`), and all other fields are populated the same as the
   previous version.

2. **Verify e2e.log has no failures:**
   ```bash
   tail -10 "v${K8S_MINOR}/openshift-dedicated/e2e.log"
   ```
   Confirm the summary line shows `0 Failed` **and a nonzero `Passed` count**
   (a run that passed nothing is not a valid conformance result). For example:
   `SUCCESS! -- 441 Passed | 0 Failed | 0 Pending | 6914 Skipped`. The Passed
   figure should match the JUnit passed count from step 5.

3. **Verify junit_01.xml references the submitted K8s version:**
   ```bash
   grep "${K8S_MINOR}" "v${K8S_MINOR}/openshift-dedicated/junit_01.xml"
   ```
   Confirm there is at least one match — this validates that the test results
   were produced against the correct Kubernetes version (e.g., test names or
   API paths referencing `1.35`).

Present all verification results to the user and wait for confirmation before
proceeding.

### 9. Report and hand off

Do NOT commit, push, or create the PR — this is an external repository and the
user does these steps manually.

After verification passes, report to the user:
- The K8s version submitted
- The OCP version from the test results (`OCP_FULL_VERSION`)
- The Prow job run ID used
- Number of tests that passed — the JUnit passed count from step 5, cross-checked
  against the e2e.log `Passed` figure
- The local path to the prepared submission directory
  (`/tmp/k8s-conformance/v${K8S_MINOR}/openshift-dedicated/`)
- The branch name (`osd-v${K8S_MINOR}`)

Then remind the user of the manual steps:

1. Commit with DCO sign-off (required by CNCF):
   ```bash
   cd /tmp/k8s-conformance
   git add "v${K8S_MINOR}/openshift-dedicated/"
   git commit -s -m "Conformance results for v${K8S_MINOR}/openshift-dedicated"
   ```
2. Push: `git push -u origin "osd-v${K8S_MINOR}"`
3. Create the PR at:
   `https://github.com/cncf/k8s-conformance/compare/master...GH_USER:k8s-conformance:osd-v${K8S_MINOR}`
   (use the actual GitHub username)

## Local run and test

This skill lives under `.agents/skills/` (the agent-generic location: Codex
discovers it natively, and Chai's workspace manager installs it into both
`.claude/skills/` and `.agents/skills/` on pods regardless of where it comes
from). For a local Claude Code walkthrough, create an **uncommitted** symlink
`mkdir -p .claude && ln -sfn ../.agents/skills .claude/skills` — never commit
that symlink: Chai's clone reads refuse symlinked skill directories, and the
workspace bundle extracts regular files only.

1. **The skill can never submit by accident.** Steps 1–6 only read (job
   history, artifact checks), steps 7–8 write only to a temp directory and the
   local clone under `/tmp/k8s-conformance`, and step 9 always stops before
   commit, push or PR. A full local run against today's real data is therefore
   a safe end-to-end test — the external-repo submission is always handed to
   the user.
2. **Test matrix without submitting** (each path is safe to run any time):
   - **Input validation**: invoke with a malformed version (e.g. `4.22; rm
     -rf /`) and confirm it is rejected before any command runs.
   - **Step 2 stop-gate**: invoke for an already-submitted version (e.g.
     `4.22` → v1.35, `5.0` → v1.36) and confirm the run stops at "submission
     exists". Invoke for a not-yet-submitted version to exercise the
     confirmed-absent branch, and with a revoked/invalid `gh` token to
     exercise the API-error branch.
   - **Steps 3–6 read-only sweep**: for any version, the run lists the
     periodic job's builds via the Prow job-history page (no credentials) and
     — with `gcloud` authenticated — checks artifact versions and JUnit
     results. An already-submitted version's runs work just as well here; the
     natural stop is "no listed successful run matches" or step 2.
   - **Steps 7–9 dry prep**: prepare a submission for an already-submitted
     version on a throwaway branch name (e.g. `osd-v1.35-dryrun`), verify
     step 8's checks, and confirm step 9 only *reports* — never commits,
     pushes, or opens a PR. Reaching steps 7–9 for an already-submitted
     version requires **deliberately continuing past step 2's stop** — an
     explicit operator decision for testing only, on a throwaway branch that
     is never pushed; the step-2 gate itself stays untouched for real runs.
     A dry run uses an existing fork (skip `gh repo fork`, which creates a
     repository on GitHub) and, with no bucket access, can take the
     verification inputs from the accepted submission's public artifacts.
   - **Offline verification check (no GCS access needed)**: accepted
     submissions' `e2e.log` and `junit_01.xml` are public in
     `cncf/k8s-conformance` (e.g. `v1.36/openshift-dedicated`) and exercise
     the step-5 JUnit validator and the step-8 checks with real conformance
     artifacts. The submitted e2e.log is the *filtered* conformance log —
     expect its `SUCCESS! -- {N} Passed | 0 Failed ...` summary line, and the
     K8s version references in the junit (e.g. `[KubeletMinVersion:1.36]`).
3. **Version-mapping maintenance**: the OCP→K8s mapping and the periodic job
   name are maintained in
   [references/version-mapping.md](references/version-mapping.md). When a new
   OCP version ships, add its row there (one-file update) — the e2e.log check
   in step 4 remains the authoritative verification either way.
4. **Discoverability check**: after creating the symlink, start a session in
   this repo and confirm the `cncf-conformance` skill is discovered and the
   OCP-version input is parsed from the request.

## Constraints

- Always confirm with the user after the pre-submission verification (step 8)
  before reporting the submission as ready.
- The `e2e.log` files can be very large. Do not read the entire file — only
  check the first/last portions for version info and the test summary.
- The `junit_01.xml` file is also large. Only parse it for failure counts and
  version matches, do not read the whole file.
- If any verification step fails (wrong version, test failures, missing
  artifacts), stop and report the issue to the user.
- The README.md content should be reused from the previous submission with
  minimal changes — the test process is the same across versions.
- Never commit, push, or open a PR against `cncf/k8s-conformance` yourself;
  step 9 always hands off to the user.
