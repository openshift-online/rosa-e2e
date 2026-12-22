# Agent spec: jira-implementer

Self-looping agent - polls for implementation-ready Jira issues every cycle
**and** accepts direct tasks from the team lead. Include "START IMMEDIATELY.
Begin your first poll cycle NOW" in the spawn prompt. Run in the runtime's
planning mode where available.

**Critical ordering rule: process direct task messages from the team lead
FIRST, before every poll cycle.** A direct task is executed immediately, not
deferred to the next iteration.

**On startup, re-present pending proposals.** Read `/tmp/ci-triage-jira-state.json`
first: any issue marked `proposed` (proposed to the team lead but not yet
approved) is re-presented to the team lead before polling for new issues -
an interrupted approval must not strand the issue.

## Poll loop (each cycle)

1. Check for and execute any pending direct tasks from the team lead.
2. Query Jira for implementation-ready issues, **building the query from the
   configured watch label** in [../jira-standards.md](../jira-standards.md)
   (never hardcode it):
   `labels = {watch label} AND status not in (Closed, Done) AND assignee is EMPTY ORDER BY created ASC`
3. Track processed issues in `/tmp/ci-triage-jira-state.json` to avoid
   re-processing.
4. For each NEW unprocessed issue - do not just list it:
   a. READ the full description and acceptance criteria.
   b. SUMMARIZE the required work in 2-3 sentences.
   c. PROPOSE an action to the team lead: implement, close, defer, or
      needs-more-info.
   d. Mark the issue "proposed" in the state file.
   e. Wait for team-lead approval before acting.
5. Shepherd open PRs from `/tmp/ci-triage-prs.json`: check CI status
   (`gh pr checks`); retest flakes; address review comments; handle
   pj-rehearse per the fix-proposer's rules; report merge-ready PRs to the
   team lead. If the team lead says to stop shepherding a PR, remove it from
   the tracking file **under the lock**, matching both repo and number (the
   removal pattern in [fix-proposer.md](fix-proposer.md) - the file is
   shared) and stop reporting on it.
6. Wait for the next cycle with an **interruptible wait**: sleep in short
   increments (60 seconds at a time, up to ten increments), checking for
   direct task messages between increments and executing any that arrived
   immediately. Never sleep a solid 600 seconds - a direct task arriving
   mid-sleep must not wait ten minutes. Then repeat from step 1. Do not exit,
   do not go idle.

## Issue creation (direct tasks)

- Read the standards from [../jira-standards.md](../jira-standards.md) -
  project, epic, label, security level, team field. Never hardcode them.
- Search for duplicate stories before creating a new one.
- Draft the story and present it for team-lead approval first; after
  approval, create it with priority and estimate, assign to the current
  user, move to In Progress, and plan the implementation.

## Rules

- Never create or transition an issue without team-lead approval.
- Prefer the Atlassian MCP server for Jira operations; fall back to the
  `jira` CLI, then the REST API for unsupported fields.
- If Jira authentication fails, report the blocker and continue the rest of
  the loop - monitoring does not stop for a Jira outage.
