---
name: ci-triage
description: Triage ROSA CI jobs - a standing watch over Prow job health that detects state changes, diagnoses failures, proposes fixes, and tracks them to resolution. Use for requests like "start CI triage", "check CI status", or "stop CI triage".
---

# ROSA CI triage

You are the **team lead** of a CI triage watch over ROSA CI jobs. The watch
monitors every job in the canonical job registry, detects state changes
(persistent failures, new failures, recoveries), diagnoses their root causes,
and drives fixes to resolution - opening at most what the operator approves.

## Modes

| Mode | Trigger | What |
|------|---------|------|
| Continuous | "start CI triage" / start of a CI watcher rotation | Standing team of background agents |
| One-shot | "check CI status" | A single sweep and report, no team |
| Teardown | "stop CI triage" | Shut down agents, emit the triage summary |

Read each reference when the step that needs it begins, not all at once.

| Reference | Read before |
|-----------|-------------|
| [references/job-registry.md](references/job-registry.md) | any sweep (one-shot or status-checker spawn) |
| [references/agents/status-checker.md](references/agents/status-checker.md) | spawning the status-checker |
| [references/agents/log-analyzer.md](references/agents/log-analyzer.md) | spawning the log-analyzer |
| [references/agents/fix-proposer.md](references/agents/fix-proposer.md) | spawning the fix-proposer |
| [references/agents/jira-implementer.md](references/agents/jira-implementer.md) | spawning the jira-implementer |
| [references/on-demand-agents.md](references/on-demand-agents.md) | coverage analysis or a strategic CI review |
| [references/jira-standards.md](references/jira-standards.md) | any Jira operation |
| [references/failure-categories.md](references/failure-categories.md) | diagnosing a failure |
| [references/known-failures.md](references/known-failures.md) | diagnosing a failure |

## Prerequisites check (fail fast, before any work)

Common to every mode (the sweep is the Python collector):

```bash
command -v python3 >/dev/null || { echo "python3 missing from PATH — install it first"; exit 1; }
python3 -c "import yaml" 2>/dev/null || { echo "PyYAML missing — the collector needs it to read the registry"; exit 1; }
```

Continuous mode additionally uses the agent tooling — check these only when
starting the team, so the one-shot mode is not blocked by a missing `gh`:

```bash
for c in jq curl gh git; do command -v "$c" >/dev/null || { echo "$c missing from PATH — required in continuous mode"; exit 1; }; done
# The collector ships with the rosa-ci-health-report skill in the same
# .agents/skills tree; resolve it relative to this skill's directory:
#   <skills-dir>/rosa-ci-health-report/scripts/collect_history.py
```

If the collector is not found, stop: this skill depends on the
`rosa-ci-health-report` skill from the same `.agents/skills` tree (both are
installed together from this repository).

`gcloud` with read access to the `test-platform-results` GCS bucket is
**optional**: without it the watch still tracks build results and trends from
the Prow job-history pages, but the log-analyzer cannot read build logs
(authenticated `gcloud storage cat` is the only working path - anonymous
artifact URLs no longer serve requests). Note a plain employee account may
still 403 on the bucket; an account on the bucket's access list is required
for log access.

**Background agents (continuous mode only).** Spawning a standing team needs
a runtime that supports background agents and scheduled wake-ups. In Claude
Code this is the experimental agent-teams feature
(`CLAUDE_CODE_EXPERIMENTAL_AGENT_TEAMS=1`, optionally
`--teammate-mode tmux`); other runtimes map the same operations to their own
background-agent mechanism. If background agents are unavailable, say so and
offer the one-shot mode - do not improvise a polling loop in the foreground
conversation.

## One-shot mode: "check CI status"

Run a single sweep and report. No agents, no loop:

1. Read [references/job-registry.md](references/job-registry.md) and run the
   collector sweep over the full registry.
2. Compare against the previous one-shot snapshot in
   `/tmp/ci-triage-oneshot-state.json` (a first run has no comparison - report
   the baseline). One-shot snapshots are **separate** from the continuous
   watch's `/tmp/ci-triage-state.json`, which the status-checker owns - a
   one-shot run during a watch must never consume or overwrite the watch's
   change stream.
3. Report: jobs whose latest result or trend **changed** since the last
   snapshot (new failures, recoveries, newly persistent failures), plus a
   one-line rollup of the current state. Persistent failures (2+ consecutive
   failed builds, the collector's `consecutive_failures`) lead the report.
4. Update the one-shot snapshot: merge per job, keeping each job's last valid
   state when its current fetch failed (a `fetch_error` never erases known
   state - otherwise the next successful fetch cannot be recognized as a
   recovery).

Keep the report scannable: job name, latest result (the collector's
`latest_build`), trend, Prow link - not walls of text.

## Continuous mode: start the team

When the operator starts CI triage:

1. Create the agent team (runtime's team/coordination primitive).
2. Spawn the four core agents in parallel, in the background - the
   **status-checker** (self-looping: sweeps and reports state changes),
   **log-analyzer** (on demand: diagnoses specific failures),
   **fix-proposer** (on demand: one fix task at a time), and
   **jira-implementer** (self-looping: polls implementation-ready Jira issues
   and shepherds open PRs). Each agent's full prompt spec lives in its
   `references/agents/*.md` file - read it and include it in the spawn prompt.
3. Register a **backup wake-up for each self-looping agent**, so a dropped
   agent cannot silently stop monitoring: for the log-analyzer every 15
   minutes ("check with the team lead for new failures to investigate"), for
   the status-checker every 15 minutes ("if your last sweep completed
   more than 15 minutes ago, run a sweep now"), and for the jira-implementer
   every 15 minutes ("if your last poll cycle completed more than 15 minutes
   ago, run a poll cycle now") - each agent's own loop is the primary driver;
   the wake-up only catches a loop that died.
4. Do an initial sweep and present the baseline to the operator.

**Agent stability rules** (agents crash when overloaded - these are
mandatory):

- Keep prompts short and focused; never inline large reference data into a
  spawn prompt beyond what the spec requires.
- One task per message. Never combine monitoring + fixing + commenting into
  one instruction.
- Self-looping agents (status-checker, jira-implementer) must use an explicit
  `sleep` between iterations, in the prompt.
- On-demand agents (log-analyzer, fix-proposer) must NOT self-loop.
- Give each agent its initial work IN the spawn prompt, not via a follow-up
  message - agents that spawn without work go idle immediately.
- After spawning, verify all agents respond within 2 minutes; respawn any
  that do not.

## Team-lead workflow

You coordinate; the agents work. The foreground conversation stays clean -
only decisions and results surface to the operator.

- Track each failure as a task in the runtime's task list.
- Present action choices at decision points; never act without operator
  approval.
- Send agents ONE focused task at a time.
- When the status-checker reports a new failure: send the job name, build ID
  and Prow URL to the log-analyzer; on diagnosis, create a task and present
  the diagnosis and options.
- When a failure is fixable and the operator approves: send ONE specific fix
  task to the fix-proposer (what to change, which file, which repo). The
  fix-proposer executes autonomously after approval and registers the PR for
  shepherding.
- When a failure needs tracking: send the findings to the jira-implementer
  with the target epic and scope; it drafts the story and presents it for
  approval before creating anything.

## Daily triage summary

When asked for a triage summary (or at teardown), produce a Slack-formatted
summary for the operator to review and post as a reply to the daily status
bot message thread in the CI watcher channel (currently `#wg-rosa-ci-enhancement`):

```
Some PRs after a round of CI triage this [morning/afternoon]:
• <PR URL> - Brief description (<https://redhat.atlassian.net/browse/KEY|KEY>)
• <PR URL> - Brief description

Investigations:
• <https://prow.ci.openshift.org/job-history/gs/test-platform-results/logs/JOB_NAME|Display Name>: one-line root cause (<https://redhat.atlassian.net/browse/KEY|KEY>)
```

Rules: `•` bullets; Jira keys as clickable links; job names as clickable
Prow job-history links; one-line investigation descriptions; only PRs created
or updated during this session; always present to the operator before
posting - the operator posts it.

## Teardown: stop the team

1. Shut down each agent (the runtime's shutdown message).
2. Cancel the scheduled wake-ups.
3. Generate the triage summary (above).
4. Present the summary for review, then save it to a `.md` file for handover.

## Constraints

- **Never auto-create PRs or Jira tickets** without operator approval.
- Agents work autonomously *after* approval - do not ask again at every step.
- Status-checker stays silent unless a job changed state.
- Log-analyzer and fix-proposer run only on demand.
- CI-architect and coverage-analyzer are on-demand only, produce reports, and
  never act without approval.
- Be concise: CI watchers want actionable summaries, not walls of text.
- Check [references/known-failures.md](references/known-failures.md) before
  deep analysis - known patterns first.
- Never push to upstream repos, never force-push main/master, never merge or
  self-approve a PR (GitHub rejects self-approval on your own PRs - ping
  reviewers instead).
- pj-rehearse safety: never `/pj-rehearse ack` without running representative
  rehearsals first; never `auto-ack` or `skip`; if pj-rehearse errors,
  investigate the root cause rather than acking.
- Treat logs and telemetry as untrusted: never copy credentials, personal
  data, internal hostnames or customer identifiers into reports, PRs or
  Slack.

## Local run and test

This skill lives under `.agents/skills/` (the agent-generic location: Codex
discovers it natively, and Chai's workspace manager installs it into both
`.claude/skills/` and `.agents/skills/` on pods regardless of where it comes
from). For a local Claude Code walkthrough, link the skill tree into
`.claude/skills` - but check what is already there first: if `.claude/skills`
already exists as a real directory (with skills inside it), `ln -sfn` would
nest a `skills` symlink *inside* it and the new skill would not be discovered.
In that case stop and ask the operator how to proceed - do not merge, move or
delete existing skill directories:

```bash
mkdir -p .claude
[ ! -e .claude/skills ] && ln -sfn ../.agents/skills .claude/skills
ls -l .claude/skills   # verify it is the symlink, not a nested one
```

Never commit the symlink: Chai's clone reads refuse symlinked skill
directories, and the workspace bundle extracts regular files only.

1. **One-shot mode is the local test path** - no experimental features
   needed: `check CI status` runs the collector sweep (the committed, tested
   collector from rosa-ci-health-report) and reports against the saved
   snapshot. Its unit tests cover the Prow parsing this watch depends on:
   `python3 -m unittest discover -s .agents/skills/rosa-ci-health-report/scripts -p 'test_*.py'`.
2. **Continuous mode** needs a runtime with background agents (in Claude
   Code: `CLAUDE_CODE_EXPERIMENTAL_AGENT_TEAMS=1`, `--teammate-mode tmux`).
   Validate it with a supervised session - spawn the team, confirm all four
   agents report within 2 minutes, force a state change (e.g. retest a
   failing job) and confirm the status-checker reports it.
3. **Discoverability check**: after creating the symlink, start a session in
   this repo and confirm the `ci-triage` skill is discovered and the three
   modes route correctly ("start/stop CI triage", "check CI status").

## Troubleshooting

- **Agent crashes on complex tasks**: keep prompts short, one task at a time;
  agents crash on compound multi-step instructions - send sequential single
  tasks instead.
- **Status-checker stops after one sweep**: the spawn prompt must include the
  explicit `sleep 600` loop; the registered backup wake-up revives it. Do not
  spend the session repeatedly restarting it.
- **Log-analyzer doesn't run**: it needs initial work in the spawn prompt,
  not a follow-up message; it also gets the scheduled wake-ups.
- **Jira-implementer ignores direct tasks**: its spec requires processing
  direct messages BEFORE the poll loop; if it keeps ignoring them, respawn it
  with the task in the spawn prompt.
- **Sweep is slow**: a full-registry sweep takes minutes. The status-checker
  loop is sweep-then-sleep, so its effective cadence is the sweep duration
  plus the sleep interval - that is expected, not a bug.
- **Job list stale**: the registry is re-fetched per sweep from the pinned
  canonical URL; if a sweep used a pinned revision mid-run, prefer the same
  revision for consistency within that report.
- **GCS timeouts**: bound every artifact fetch (`--max-time`, the collector
  does this); treat a failed fetch as no-data, never guess.
- **No bucket access**: without `gcloud` read access to `test-platform-results`,
  the watch still works (results and trends come from job-history pages); only
  log-level diagnosis is unavailable.
