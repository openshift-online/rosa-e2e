# ROSA CI permafail ladder

Daily enforcement pass over open `[ci-failure]` Jiras (ROSAENG-75797, part of the ROSAENG-309 ownership model). The daily health report and its remediation follow-ups **file** failures and route them to owning teams; this task makes sure those Jiras do not silently rot. It never fixes, transitions, or closes anything itself: it measures clocks, escalates misses, and reports. Enforcement actions stay with the owning teams and the CI Watcher.

## Rollout hold (monitor-only mode)

Temporary hold while the ladder rolls out to ROSA engineering (knowledge transfer session: ROSAENG-78315). Remove this section to resume full enforcement.

While this section is present, it overrides the rungs and ping rules below:

- Run the daily query and post the digest as usual, but **send no pings**: no T+1 reminders and no T+2 escalations, neither to team channels nor to this task's channel.
- Do not add the `ci-consequence-eligible` label, and post no `[ci-ladder]` marker comments. With no markers written, no rung is ever consumed, so enforcement resumes with full history the day this section is removed.
- In the digest, still report the counts each rung would have produced, and treat the Step 4 template's delivered wording as replaced: the Summary renders "{N} T+1 reminders (held)", "{N} T+2 escalations (held)", and "{N} consequence-eligible (T+14) (held)" rather than implying pings went out or the label was added, and the "Ack overdue (T+2) delivered" section renders as "*Ack overdue (T+2) held:*" with links only (no "escalation pinged {person}" phrasing, no marker-write-failure line, since no markers are posted). Step 4's premise that every T+14 issue already has a marker comment and the label does not apply during the hold: those rungs count without writing. Build the T+2 section's filter from the keys of the held issues rather than delivered ones; a held issue is one the rung's own eligibility rules select (for T+2: still `New` and past the 2-business-day deadline), and during the hold the 10-ping cap never applies, so every eligible issue counts, with no ping-budget truncation. Omit the "Pings not delivered" section; with no pings attempted there is nothing to report there.
- The T+3/T+5 CI Watcher flag and the T+7 weekly table still run: they are reporting, not enforcement.
- Grace (`ci-grace`) handling is unchanged.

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
| T+2 business days | still `New` (ack missed) | Escalation contact named in the team's channel (or, if that channel is unreachable, the same escalation in this task's channel) + `[ci-ladder]` comment on the issue |
| T+3 business days (gating) / T+5 (informing) | acked but no `ci-triaged-*` label (triage missed) | Flagged in the digest for the on-shift CI Watcher to investigate |
| T+7 calendar days | still unresolved | Listed in the weekly-table section of the digest, with team names |
| T+14 calendar days | still unresolved | Labeled `ci-consequence-eligible` + `[ci-ladder]` comment on the issue (consequence mechanics are ROSAENG-75798, not this task) |

Marker-backed rungs (T+2, T+14) fire once per issue: before acting, check the issue's comments for an existing `[ci-ladder] T+<N>` marker and skip if present; when one acts, record it as a Jira comment starting with `[ci-ladder] T+<N> <date>` so the audit trail lives on the issue. Digest-listing rungs (T+1 reminder, T+3/T+5 flag, T+7 weekly table, T+2 retries) act on every pass their condition holds, subject to the selection rules in Step 3; the T+7 weekly table posts its full rows on Mondays only (Step 4), contributing the Summary count on every pass.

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
- The T+3/T+5 watcher flag and the T+7 weekly-table listing post no markers and never count as a fired rung; the watcher flag acts on every pass while its condition holds, while the weekly table posts its full rows on Mondays only and contributes the Summary count on every pass.
- For a still-`New` issue, T+1 and T+2 are mutually exclusive: once T+2 applies, do not also send the T+1 reminder.

- **T+1 reminder** (`send_message` to the team's `slack_channel` if set; skip silently if not): one line, issue link, "{issue link} was filed {N} business day(s) ago and is still sitting in `New` (nobody has acknowledged it). If your team owns it, please ack it: move it out of `New` in Jira." Do not mention individuals at this rung.
- **T+2 escalation** (same channel): mention the escalation contact as a live Slack mention (`<@USER_ID>` form) whenever their kerberos id resolves to a Slack user ID; otherwise name them in bold (e.g., "*njean*"). Plain language, no ladder jargon: "<mention or name> {issue link} was filed {created date} and is still in `New` — the 2-business-day ack deadline ({deadline date}) has passed. Please ack it: move it out of `New` in Jira so we know a human owns it, then triage with a `ci-triaged-*` label by {triage deadline date} (3 business days from filing for gating, 5 for informing). A comment alone does not count as an ack; the issue must leave `New`. If this deadline came from the degraded-mode default (registry fetch failed, gating defaulted to informing), do not present it as definite: state the {T+5 date} but say the deadline may be as early as {T+3 date} if the issue is gating." Only after the ping succeeds, post the `[ci-ladder]` Jira comment via `comment_on_jira_issue`. If the send to the team's channel fails (the channel does not resolve, is not in the tool's allowed list, or the call errors), do not drop the escalation: post the same message to this task's channel (`#rosa-prow-info`) via `send_message`, prefixed with one line naming the unreachable channel (e.g., "Team channel #team-rosa-services is unreachable, escalating here instead."); post fallbacks only after the pass's team-channel attempts finish, per the ordering rule below. A fallback delivery counts as delivered in every respect: it consumes a delivered-ping slot and, once it succeeds, the `[ci-ladder]` Jira comment follows. If the fallback also fails, the escalation is undelivered and retries next pass. Unrouted issues are the exception: with no registry category there is no team channel to have failed, so they never attempt a fallback and stay in the digest under "Unrouted" until routing is fixed.
- **T+3/T+5 watcher flag**: no team ping; the issue is listed in the digest under the CI Watcher section with a one-line "triage overdue, acked {date}".
- **T+14 consequence-eligible**: add the `ci-consequence-eligible` label via `manage_jira_labels`; only after the label write succeeds, post the `[ci-ladder]` Jira comment via `comment_on_jira_issue`. If the label write fails, do not post the marker (a marker without the label would suppress the rung forever): list the issue in the digest with the failure reason, and the rung retries on the next pass. Do not change status, priority, or any other field.

Attempt team-channel pings in query order (oldest first; T+1 and T+2 combined). Cap **delivered** pings at 10 per run (team channel or fallback, both count); a failed send does not consume a slot. The first time a send to a given channel fails, stop attempting further pings to that channel this pass and queue that channel's remaining routed T+2 escalations for fallback delivery without another team-channel attempt, so one broken channel cannot starve the others' escalations. Deliver fallback posts (this task's channel) only after every team-channel attempt is done, still in query order: a broken channel's fallback traffic then draws on the budget healthy channels have already used, and a large backlog behind a broken channel can only overflow the cap, never displace a healthy channel's escalation. Collapse anything the delivered-ping cap or a failed fallback leaves behind into a single digest entry under "Pings not delivered" naming the channel and the reason. Issues skipped because the delivered-ping cap was reached are listed in the same digest section as overflow.

Marker writes have their own circuit breaker: if two `[ci-ladder]` marker comments fail in one pass (`comment_on_jira_issue` erroring after a delivered ping), stop attempting further T+2 escalations and T+14 labels for the rest of the run and list the skipped issues in the digest as "escalations blocked by Jira write failures". An escalation that was pinged but never marked re-fires on the next pass, so capping the run early bounds that double-ping debt at two per degraded pass and keeps the 10-ping budget reachable again once Jira writes recover.

The `[ci-ladder]` marker comment is what makes a rung count as fired, so a marker is never posted when the rung's ping could not be delivered to either the team's channel or the fallback (no `slack_channel` is routed and known to `send_message`, the channel is not in the tool's allowed list, or the call fails): instead list the issue in the digest under "Pings not delivered" so the rung fires again on the next pass. Conversely, if the ping succeeded but posting the marker comment fails, say so in the digest — the rung may re-fire and double-ping the channel once.

T+1 reminders skip silently when the channel cannot be reached (a reminder is low-stakes; an unmarked re-fire would just be noise; the fallback is for T+2 only). T+2 escalations never skip silently.

Never: transition an issue's status, resolve or close issues, edit summaries/descriptions, or remove labels. This task adds labels only where a rung says so.

## Step 4: Digest

Compose ONE compact digest and post it with `send_response()`. The digest is a daily signal for a shared channel, not a report: counts first, at most 3 example links per section, and a Jira filter link for the full list. Target under 30 lines; never split the digest across multiple top-level messages, no matter how much content a section holds. The audit trail lives on the issues themselves (marker comments, labels), not in the channel.

```
:ladder: *CI permafail ladder — {DATE}* — {N} open [ci-failure] issues

*Summary:* {N} T+1 reminders · {N} T+2 escalations delivered · {N} triage overdue (T+3/T+5) · {N} consequence-eligible (T+14) · {N} open 7+ days · {N} unrouted · {N} pings not delivered

*Ack overdue (T+2) delivered:* {up to 3 links, "{team}, escalation pinged {person}"}, +{N} more: {filter link}. When an escalation was delivered via the fallback, render it as "{team}, escalated in this channel (team channel unreachable: {channel})". When a delivered ping's marker write failed: "{N} marker writes failed after delivery (may re-fire next pass): {up to 3 links}, full list: {filter link}"

*Triaged overdue (gating T+3 / informing T+5, CI Watcher):* {up to 3 links with team}, +{N} more: {filter link}

*Pings not delivered:* one line per failed channel whose fallback was also attempted and failed, naming the channel and its send error plus the fallback's send error (covering that channel's issues whose fallbacks failed; fallbacks the cap skipped belong on the ping-cap-reached line instead), plus one line per other reason (ping cap reached); each line carries the count, up to 3 example links tagged T+1 or T+2 (the ping cap applies to both rungs), and a `key in` filter for its full set; unreachable T+1 reminders skip silently (Step 3) and never appear here; unrouted issues never appear here either (the Unrouted section below covers them until routing is fixed); T+2 escalations here retry next pass: under a failed channel's line the team-channel send failed and the fallback was attempted and also failed, while issues whose fallback was never attempted because the delivered-ping cap was reached appear under the ping-cap-reached line instead

*Unrouted:* {N} issues have no matching registry category; routing fix needed. Oldest: {up to 3 links}, full list: {`key in` filter}

*Scan coverage:* {only when the scan stopped early: "covered the oldest {N} open issues; newer issues not examined", plus the reason (200-issue cap reached, paging could not advance past {minute}, or a paging query failed after its retry) — a backlog state the CI Watcher should address; note that the weekly-table filter includes these unexamined issues}
```

- The Summary line carries the counts for T+1 reminders and T+14 consequence-eligible; do not list their issues (every T+14 issue already has a marker comment and the label, and every T+1 reminder was posted in its team channel). Exception: when a T+14 write failed (the label write failed, or the label succeeded but the marker comment failed) or the marker-write circuit breaker skipped issues, list those failures in the Summary section grouped by failure reason (label write failed, marker write failed, circuit breaker skip), one line per group with the count, up to 3 example links, and a `key in (...)` filter for the complete affected set (Step 3 requires the digest to carry every failure and its reason; these rungs retry next pass).
- Filter links: `https://redhat.atlassian.net/issues/?jql={URL-encoded JQL}`. Build a `key in (...)` filter from the exact set the pass classified wherever the condition is not expressible as a JQL predicate (business-day deadlines, marker state, write failures): T+2 uses the keys of the escalations **delivered this pass** (the 10-ping cap bounds the list), T+2 marker-write failures use the delivered-but-unmarked keys, triage-overdue uses the keys of issues past their T+3/T+5 deadline, and each T+14 failure group, each Pings-not-delivered line, and the unrouted section use their complete affected sets. The weekly-table filter stays a simple predicate, `... AND created < startOfDay(-6d)` (covers the entire seventh calendar day), since its condition is calendar-day; it deliberately includes issues past the scan cap when the scan stopped early — the Summary counts only examined issues, the filter exposes the true backlog, and the Scan coverage line flags that boundary. Build the filter even when a section fits in 3 links; it is the section's "full list" pointer.
- Weekly table (raw material for the weekly review, ROSAENG-75800): post the table only on Mondays; on other days the Summary count "open 7+ days" is all this section contributes. When it posts, cap it at 15 rows (oldest first) and end with a filter-link line (`... AND created < startOfDay(-6d)`, URL-encoded) rather than listing everything.
- Omit the acked date in a triage-overdue line when Jira did not return it; do not mention missing fields in the digest.
- Only include sections that have content.

If the query returns zero issues, call `no_action_required()` — do not post an empty digest.

## Constraints

- Read-only on Jira state except: `ci-consequence-eligible` label and `[ci-ladder]` comments, exactly where a rung specifies.
- One digest per run in this task's channel; team-channel pings and T+2 fallback posts via `send_message` only for T+1/T+2 rungs, capped at 10 delivered (team channel or fallback, both count).
- `send_response()` ends the turn immediately — compose everything, write all Jira comments and labels first, then post the digest.
- If a query fails, retry once, then post a degraded digest noting which data is missing rather than failing silently.
