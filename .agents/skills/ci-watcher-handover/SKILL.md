---
name: ci-watcher-handover
description: "Produce the weekly ROSA CI Watcher handover message in #wg-rosa-cicd — last week's triage activity (failure threads, Jiras, fix PRs), the CI health snapshot from the daily report's artifact, role reminders, and the monthly rotation-pool sync. Use when running the scheduled CI watcher handover, or when asked to draft the weekly handover."
---

# ROSA CI Watcher weekly handover

You are running a **cron** scheduled task that posts a weekly handover
message for the incoming CI Watcher shift. The message tags the
`@rosa-ci-watcher` user group in #wg-rosa-cicd so the incoming ICs know what
happened last week and what to pick up.

**Always produce a report.** **Never** call `no_action_required()`.

## Goal

Collect all CI triage activity from the past 7 days — failure threads in
#rosa-prow-info, ROSA CI team Jiras, merged/open CI fix PRs, and the current
CI health data — and post a handover message with:

1. What was fixed, what's in progress, what's still open
2. Unresolved #rosa-prow-info threads the incoming watcher needs to pick up
3. Merged and open PRs needing attention
4. Links to key dashboards and tools
5. Role reminders from the CI Watcher docs

## Procedure

Follow steps 1→5 sequentially. Read each reference when its step begins, not
all at once — the run's context budget is tight and the references load on
demand.

| Step | What | Read before executing |
|------|------|-----------------------|
| 1–3 | Gather activity: prow-info threads, triage Jiras, fix PRs | [references/sources.md](references/sources.md) |
| 4 | Build the CI health snapshot from the daily report's artifact | [references/ci-health-snapshot.md](references/ci-health-snapshot.md) |
| 5 | Compose the handover message, run the monthly maintenance when it applies, add its report line, **then post** | [references/message-template.md](references/message-template.md) |
| — | Monthly rotation-pool sync (first week of month only) | [references/schedule-maintenance.md](references/schedule-maintenance.md) |

The monthly maintenance runs **only** when today's UTC day-of-month is
between 1 and 7 (the first Monday handover of the month); otherwise skip it
entirely. It runs after the handover message is composed and **before it is
posted**, so its report line lands in the main message (a threaded reply is
the fallback only when the main message is near the 2500-character limit).

**Never re-derive pass rates from Prow in this conversation** — the
full-registry history sweep is far too large to fetch inline; it is the same
sweep that overflows the context window and fails the daily report itself.
The snapshot comes from the daily health report's handoff artifact (step 4)
or not at all.

## Constraints

- **Always include the CI Health snapshot, "Before you start", "Role
  reminders", and "Docs" sections**, even if there are no Jiras or PRs to
  report. Omit empty sections entirely — never include a section with no
  items.
- Always produce a report, even with no triage activity ("No CI triage
  activity this week" plus the snapshot — or its freshness-gate unavailable
  line — and role reminders).
- Keep the message under 2500 characters. The message is a handover brief,
  not a report. If there are too many items, summarize and link to the Jira
  filter.
- Keep Jira summaries to one line; include the most recent comment only if
  it adds context the summary doesn't have.
- For open PRs, include only those related to CI health; skip WIP/draft PRs
  unless they're blocking something. Verify PR merge status before claiming
  "merged."
- If there are unresolved #rosa-prow-info threads, the main message shows
  only the count; the individual thread links go in a single **threaded
  reply** (see [references/message-template.md](references/message-template.md)).
- Use `<!subteam^S0B7Q6G7XQR>` (the Slack API syntax for user group mention),
  not `@rosa-ci-watcher`.
- Do not include the `[Scheduled task: ...]` metadata line in the output.

## Local run and test

This skill lives under `.agents/skills/` (the agent-generic location: Codex
discovers it natively, and Chai's workspace manager installs it into both
`.claude/skills/` and `.agents/skills/` on pods). For a local Claude Code
walkthrough, create an **uncommitted** symlink
`mkdir -p .claude && ln -sfn ../.agents/skills .claude/skills` — never commit
that symlink: Chai's clone reads refuse symlinked skill directories, and the
workspace bundle extracts regular files only.

1. **Advisory dry run** (the primary local check): steps 1–3 are read-only
   searches (Slack/Jira/GitHub queries), step 4 reads one small YAML
   artifact, and step 5 composes the message. Run the procedure locally and
   **draft the message without posting it** — delivery is production-only.
   A dry run also **skips the monthly schedule-maintenance step**: it opens
   MRs against app-interface, so it never runs in advisory mode regardless
   of the date. A dry run with no artifact reachable exercises the
   freshness-gate unavailable line, which is a designed outcome, not a
   failure.
2. **Discoverability check**: after creating the symlink, start a session in
   this repo and confirm the `ci-watcher-handover` skill is discovered and
   that "draft the weekly handover" routes to it in advisory mode.
