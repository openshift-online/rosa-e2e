# ROSA CI permafail ladder

Daily enforcement pass over open `[ci-failure]` Jiras (ROSAENG-75797, part of the ROSAENG-309 ownership model). The daily health report and its remediation follow-ups **file** failures and route them to owning teams; this task makes sure those Jiras do not silently rot. It never fixes, transitions, or closes anything itself: it measures clocks, escalates misses, and reports. Enforcement actions stay with the owning teams and the CI Watcher.

## Vocabulary (Jira state machine)

All state is Jira-native; no external tracking. Labels auto-create in Jira Cloud on first use.

- **Filed (T+0)**: remediation creates a Bug with summary `[ci-failure] <Job display name>: ...`, the owning team in the Team field (`customfield_10001`), and the registry labels (always includes `ci-failure`).
- **Ack**: any transition out of `New` by the owning team. A comment alone is not an ack.
- **Triage**: the team adds exactly one classification label: `ci-triaged-test-bug`, `ci-triaged-product-bug`, `ci-triaged-infra`, or `ci-triaged-upstream`.
- **Grace**: the team adds `ci-grace` plus a due date on the issue (e.g., waiting on an upstream release). While `ci-grace` is set and the due date is today or later, the ladder's queries exclude the issue, so no rungs fire. Clocks are not extended: ages still count from `created`, so when the due date passes, the issue's highest unfired rung applies on the next pass.

## Clocks

Two clock kinds, measured from the issue's `created` date:

- **Business-day clocks** (Mon-Fri; skip Sat/Sun, do not skip holidays): ack due at T+2, triage due at T+3 (gating) or T+5 (informing).
- **Calendar-day clocks**: T+7 weekly-table naming, T+14 consequence-eligible.

Business-day math: count days from `created`, excluding Saturdays and Sundays. An issue created Thursday is at T+2 business days on Monday.

Gating vs informing per issue: fetch the generated job registry (URL below), find the category whose job `name` matches the job display name in the issue summary (fall back to matching the issue's labels against category `labels`). The job is **gating** if the category sets `gating: true` and the job itself does not override `gating: false`; otherwise **informing**.

## Rungs

| Rung | Condition | Action |
|------|-----------|--------|
| T+1 business day | still `New` | Reminder posted to the team's channel |
| T+2 business days | still `New` (ack missed) | Escalation contact named in the team's channel + `[ci-ladder]` comment on the issue |
| T+3 business days (gating) / T+5 (informing) | acked but no `ci-triaged-*` label (triage missed) | Flagged in the digest for the on-shift CI Watcher to investigate |
| T+7 calendar days | still unresolved | Listed in the weekly-table section of the digest, with team names |
| T+14 calendar days | still unresolved | Labeled `ci-consequence-eligible` + `[ci-ladder]` comment on the issue (consequence mechanics are ROSAENG-75798, not this task) |

Marker-backed rungs (T+2, T+14) fire once per issue: before acting, check the issue's comments for an existing `[ci-ladder] T+<N>` marker and skip if present; when one acts, record it as a Jira comment starting with `[ci-ladder] T+<N> <date>` so the audit trail lives on the issue. Digest-listing rungs (T+1 reminder, T+3/T+5 flag, T+7 weekly table, T+2 retries) act on every pass their condition holds, subject to the selection rules in Step 3.

## Step 1: Gather data

1. Query all open ladder issues with `query_jira` (pass `customfield_10001` in `extra_fields` so the Team field comes back):

   ```
   project = ROSAENG AND labels = "ci-failure" AND resolution = Unresolved AND NOT (labels = "ci-grace" AND duedate >= startOfDay()) ORDER BY created ASC
   ```

   One query covers every rung (T+1 through T+14): acked and triaged issues stay in scope because the T+7 and T+14 rungs apply to any unresolved issue, whatever its state. Classify each issue from the fields the query already returns: `status = New` is unacked; any other status without a `ci-triaged-*` label is acked-but-untriaged; any other status with a `ci-triaged-*` label is triaged (only T+7/T+14 can still fire for it).

   `query_jira` returns at most 50 issues per call and has no page token. If a call returns exactly 50, re-run with the same predicates plus a `created` bound, placed **before** the `ORDER BY`, walking forward in time:

   ```
   project = ROSAENG AND labels = "ci-failure" AND resolution = Unresolved AND NOT (labels = "ci-grace" AND duedate >= startOfDay()) AND created >= "<created of the last returned issue, truncated to yyyy-MM-dd HH:mm>" ORDER BY created ASC
   ```

   Use the last returned issue's `created` value, truncated to minutes (`yyyy-MM-dd HH:mm`, the finest format Jira's JQL documents for date literals), as an **inclusive** `>=` bound. An inclusive bound re-fetches issues already seen across the page boundary, so track issue keys across pages and act on each key only once. Keep paging until a call returns fewer than 50. If a page adds no new keys, the run cannot advance safely (more than 50 open issues share one creation minute, or the bound was not honored): stop paging and report the scan as incomplete in the digest, covering only the fetched issues. Stop at 200 unique issues total; when the run stops there, say in the digest that it covered the oldest 200 open issues and did not examine newer ones (a backlog state the CI Watcher should address). If a paging re-run fails, retry once, then continue with what was fetched and note the failure in the digest.

2. Fetch the generated job registry with `fetch_web_content`:
   `https://raw.githubusercontent.com/openshift-online/rosa-e2e/main/configs/generated/ci-status-jobs.yaml`
   (gating classification and team slack channels)

3. Fetch the org team snapshot with `fetch_web_content`:
   `https://raw.githubusercontent.com/openshift-online/rosa-e2e/main/configs/generated/org-teams.yaml`
   (escalation contacts, keyed by `jira_team_id`)

If either URL fails to fetch (e.g., the file is not on main yet), proceed with what is available: gating defaults to informing (T+5), and escalation pings fall back to naming the team only. Note the degraded mode in the digest.

## Step 2: Classify each issue

For every issue from the query, compute:

- **Team**: the `customfield_10001` UUID -> the registry category whose `team.id` matches -> `team.name`, `team.slack_channel`. If no category matches, the issue is **unrouted**: list it in the digest under "Unrouted" (no team to ping); do not guess.
- **Escalation contact**: the same UUID -> the org snapshot team with matching `jira_team_id` -> `escalation.person` (a kerberos id; render as a plain name, e.g., "njean").
- **Gating**: per the clock rules above.
- **Age**: business days and calendar days since `created`.

## Step 3: Act on rungs

For each issue, check each rung below; the `[ci-ladder]` comment markers (T+2 and T+14 only) are the fired-state record. One pass can act on several rungs for the same issue, with these rules:

- A still-`New` issue past T+2 business days with no `T+2` marker gets the escalation **even if it has also aged into T+7, T+14, or both**: an undelivered T+2 retries on every pass until its ping succeeds and the marker posts. The weekly-table listing never replaces or suppresses it.
- The T+3/T+5 watcher flag and the T+7 weekly-table listing post no markers and act on every pass while their conditions hold; they never count as a fired rung.
- For a still-`New` issue, T+1 and T+2 are mutually exclusive: once T+2 applies, do not also send the T+1 reminder.

- **T+1 reminder** (`send_message` to the team's `slack_channel` if set; skip silently if not): one line, issue link, "filed {N} business day(s) ago, still unacked". Do not mention individuals at this rung.
- **T+2 escalation** (same channel): name the escalation contact in bold (e.g., "*njean*") with the issue link and "ack overdue since {date}". Only after the ping succeeds, post the `[ci-ladder]` Jira comment via `comment_on_jira_issue`.
- **T+3/T+5 watcher flag**: no team ping; the issue is listed in the digest under the CI Watcher section with a one-line "triage overdue, acked {date}".
- **T+14 consequence-eligible**: add the `ci-consequence-eligible` label via `manage_jira_labels`; only after the label write succeeds, post the `[ci-ladder]` Jira comment via `comment_on_jira_issue`. If the label write fails, do not post the marker (a marker without the label would suppress the rung forever): list the issue in the digest with the failure reason, and the rung retries on the next pass. Do not change status, priority, or any other field.

Attempt team-channel pings in query order (oldest first; T+1 and T+2 combined). Cap **delivered** pings at 10 per run; a failed send does not consume a slot. The first time a send to a given channel fails, stop attempting further pings to that channel this pass, so one broken channel cannot starve the others' escalations: collapse that channel's remaining issues into a single digest entry under "Pings not delivered" naming the channel and the reason. Issues skipped because the delivered-ping cap was reached are listed in the same digest section as overflow.

Marker writes have their own circuit breaker: if two `[ci-ladder]` marker comments fail in one pass (`comment_on_jira_issue` erroring after a delivered ping), stop attempting further T+2 escalations and T+14 labels for the rest of the run and list the skipped issues in the digest as "escalations blocked by Jira write failures". An escalation that was pinged but never marked re-fires on the next pass, so capping the run early bounds that double-ping debt at two per degraded pass and keeps the 10-ping budget reachable again once Jira writes recover.

The `[ci-ladder]` marker comment is what makes a rung count as fired, so a marker is never posted when the rung's ping could not be delivered (no `slack_channel` is routed and known to `send_message`, the channel is not in the tool's allowed list, or the call fails): instead list the issue in the digest under "Pings not delivered" so the rung fires again on the next pass. Conversely, if the ping succeeded but posting the marker comment fails, say so in the digest — the rung may re-fire and double-ping the channel once.

T+1 reminders skip silently when the channel cannot be reached (a reminder is low-stakes; an unmarked re-fire would just be noise). T+2 escalations never skip silently.

Never: transition an issue's status, resolve or close issues, edit summaries/descriptions, or remove labels. This task adds labels only where a rung says so.

## Step 4: Digest

Compose ONE digest and post it with `send_response()`:

```
:ladder: *CI permafail ladder — {DATE}*

*Ack overdue (T+2):*
- {issue link} — {team name}, filed {date}, escalation pinged: {person}

*Triaged overdue (gating T+3 / informing T+5):*
- {issue link} — {team name}, acked {date}, awaiting classification (CI Watcher)

*Reminders sent (T+1):* {N}
*Consequence-eligible (T+14):* {issue links, or "none"}

*Weekly table (open 7+ calendar days):*
| Team | Issue | Age | State |
|------|-------|-----|-------|

*Unrouted:* {issue links with a note to fix the registry routing, or "none"}

*Pings not delivered:* {issue links and the reason, T+2 rungs that will re-fire next pass, or "none"}

*Scan coverage:* {only when the scan stopped early: "covered the oldest {N} open issues; newer issues not examined", plus the reason (200-issue cap reached, or paging could not advance past {minute} because more than 50 issues share it) — a backlog state the CI Watcher should address}
```

Only include sections that have content. The weekly-table section appears only when at least one issue is 7+ calendar days old (it is the raw material for the weekly review, ROSAENG-75800).

If the query returns zero issues, call `no_action_required()` — do not post an empty digest.

## Constraints

- Read-only on Jira state except: `ci-consequence-eligible` label and `[ci-ladder]` comments, exactly where a rung specifies.
- One digest per run in this task's channel; team-channel pings via `send_message` only for T+1/T+2 rungs, capped at 10.
- `send_response()` ends the turn immediately — compose everything, write all Jira comments and labels first, then post the digest.
- If a query fails, retry once, then post a degraded digest noting which data is missing rather than failing silently.
