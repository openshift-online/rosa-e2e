# Steps 1–3: Gather the week's triage activity

Three sources, merged into the fixed / in-progress / still-open buckets the
handover message reports. Capture links — the incoming watcher starts from
this message.

## 1. Scan #rosa-prow-info failure threads

The primary source of CI triage activity is `#rosa-prow-info`
(`C0AT31ERJLS`). Search the channel for messages from the past 7 days using
Slack tools.

For each failure notification thread found:

- Read the thread replies to determine its current state
- Classify as: **Resolved** (root cause identified, fix merged or
  skip-listed), **In Progress** (actively being investigated, has recent
  replies), or **Unresolved** (no replies, or stale with no conclusion)
- Capture: job name, failure summary, thread link, and current state

Focus on threads with failure notifications (red builds, test failures,
infrastructure errors). Skip informational posts and green build
notifications.

Unresolved threads are the most important output of this step. These are
what the incoming watcher needs to pick up and run to resolution.

## 2. Gather CI triage Jiras

Supplement the thread data with Jira context. Run two queries and merge the
results (deduplicate by issue key):

**Query A: ROSA CI team issues (last 7 days)**
```
project = ROSAENG AND "Team" = "ROSA CI" AND updated >= -7d ORDER BY status ASC, updated DESC
```
The `Team` field is `customfield_10001` (value
`97412673-7d28-430b-bdee-ce3d1eb702b2`). This catches manually created CI
issues and any OCM Bot issues that were assigned to the team.

**Query B: OCM Bot auto-filed failures (last 14 days)**
```
project = ROSAENG AND reporter = "OCM Bot" AND created >= -14d ORDER BY created DESC
```
The OCM Bot reporter account ID is
`712020:638f9112-afac-4c1c-9f45-ff7a265267d6`. Not all OCM Bot issues are
assigned to ROSA CI, so this query uses a wider 14-day window to catch
failures that may not have been triaged yet.

Fields to fetch: `summary`, `status`, `assignee`, `priority`, `labels`,
`updated`, `resolutiondate`, `reporter`, `comment` (most recent comment
only) — `resolutiondate` is what the Fixed bucket's `resolved >= -7d`
rule is judged on; `updated` alone cannot establish it.

Merge both result sets and categorize into three buckets:

- **Fixed** (status = Done or Closed AND `resolved >= -7d`)
- **In Progress** (status = In Progress, Code Review, Fix In Progress, or
  similar active states)
- **Still Open** (any other non-closed status with recent activity)

For each Jira, capture: key, summary, current status, and the most recent
comment (for context in the handover).

If neither query returned results, note "No CI triage Jiras this week" and
continue to the next step.

## 3. Gather CI fix PRs from GitHub

Search for PRs related to CI work across key repos, using GitHub tools or
`fetch_web_content` on the GitHub API.

**Merged PRs (last 7 days):** search for recently merged PRs authored by the
bot or referencing CI fix patterns in:

- `openshift-online/rosa-e2e`
- `openshift-online/rosa-backend-tests`
- `openshift/release` (filter to ROSA-related: step registry, rosa
  workflows)

Look for PRs with `[ci-fix]` in the title or referencing ROSA CI team Jiras.

**Open PRs needing attention:** search for open PRs with `[ci-fix]` in the
title or referencing ROSA CI team Jiras across the same repos. Also search
for open chai-bot PRs using:
```
is:pr author:redhat-chai-bot state:open archived:false sort:updated-desc
```
These are PRs the incoming watcher may need to shepherd (request review,
retest, address CodeRabbit comments).

Keep to the most impactful 5–8 PRs. Skip dependency bumps and unrelated
changes. Verify merge status before classifying a PR as merged.
