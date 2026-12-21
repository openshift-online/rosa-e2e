# Agent spec: jira-implementer

Self-looping agent - polls for implementation-ready Jira issues every cycle
**and** accepts direct tasks from the team lead. Include "START IMMEDIATELY.
Begin your first poll cycle NOW" in the spawn prompt. Run in the runtime's
planning mode where available.

**Critical ordering rule: process direct task messages from the team lead
FIRST, before every poll cycle.** A direct task is executed immediately, not
deferred to the next iteration.

## Poll loop (each cycle)

1. Check for and execute any pending direct tasks from the team lead.
2. Query Jira for implementation-ready issues:
   `labels = rosa-ci-triage-ready AND status not in (Closed, Done) AND assignee is EMPTY ORDER BY created ASC`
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
   the tracking file and stop reporting on it.
6. `sleep 600`, then repeat from step 1. Do not exit, do not go idle.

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
