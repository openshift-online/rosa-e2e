# Step 5: Compose and post the handover message

Post one Slack message to the `#wg-rosa-cicd` channel. Use Slack `mrkdwn`
formatting. The message tags `<!subteam^S0B7Q6G7XQR>` to notify the incoming
`@rosa-ci-watcher` ICs.

**Template:**

```
:wave: <!subteam^S0B7Q6G7XQR> CI Watcher Handover (week of {WEEK_START_DATE})

*CI Health snapshot:*
{emoji} *{Category}:* {rate}% ({pass}/{total})  -- measured category
{emoji} *{Category}:* {rate}  -- unmeasured category: the step 4 N/A form, which already carries its own counts or "data unavailable" suffix, printed once — never append ({pass}/{total}) to it
...
{one line per category with data, using the measured form for measured categories and the unmeasured form for unmeasured ones, sorted by pass rate ascending so red/yellow are first}

{IF unresolved threads}
:rotating_light: *{unresolved_count} unresolved #rosa-prow-info threads need attention* (see thread below)
{END}

{IF fixed items}
:large_green_circle: *Fixed this week:*
{FOR each fixed Jira}
- <{jira_url}|{key}>: {summary}
{END}
{END}

{IF in_progress items}
:large_yellow_circle: *In progress / monitoring:*
{FOR each in_progress Jira}
- <{jira_url}|{key}>: {summary} ({status})
{END}
{END}

{IF still_open items}
:red_circle: *Still open:*
{FOR each open Jira}
- <{jira_url}|{key}>: {summary} ({status})
{END}
{END}

{IF merged PRs}
*Merged this week:*
{FOR each merged PR}
- <{url}|{repo}#{number}>: {title}
{END}
{END}

{IF open PRs needing review}
*Open PRs needing review/shepherd:*
{FOR each open PR}
- <{url}|{repo}#{number}>: {title}
{END}
{END}

*Before you start:*
- <https://rosa-eng-dashboard.apps.engineering.openshift.org/executive#ci-health|CI Health dashboard> -- check triage states for in-progress items from last week
- <https://redhat-internal.slack.com/archives/C0AT31ERJLS|#rosa-prow-info> -- weekend/overnight failure notifications
- <https://redhat.atlassian.net/issues?filter=116619|Active CI investigations> -- open ROSA CI issues
- Run `/ci-triage` in Claude Code to get current status (the skill ships from <https://github.com/openshift-online/rosa-e2e|rosa-e2e> itself — one-time setup in <https://github.com/openshift-online/rosa-e2e/blob/main/docs/ci-watcher/README.md#getting-started|the CI watcher README>, no plugin install needed)

*Role reminders:*
:white_check_mark: Every failure thread in <https://redhat-internal.slack.com/archives/C0AT31ERJLS|#rosa-prow-info> must be run to resolution (root cause identified, fix merged or skip-listed, thread updated)
:white_check_mark: Triage within 24h of new failures
:white_check_mark: Read the logs before routing -- classify every failure first (<https://github.com/openshift-online/rosa-e2e/blob/main/docs/ci-watcher/role-and-responsibilities.md#triage-before-routing|triage checklist>)
:white_check_mark: Post daily status as a reply to the chai-bot thread in <https://redhat-internal.slack.com/archives/C0ADGRNAT8U|#wg-rosa-cicd>
:white_check_mark: Update triage state on the <https://rosa-eng-dashboard.apps.engineering.openshift.org/executive#ci-health|CI Health dashboard> as you investigate
:white_check_mark: File Jiras in the ROSAENG project with the `ci-watcher` label and assign to the ROSA CI team for persistent failures (2+ consecutive)
:white_check_mark: Do not page on-call for a red nightly

*Docs:* <https://github.com/openshift-online/rosa-e2e/tree/main/docs/ci-watcher|CI Watcher docs> · <https://github.com/openshift-online/rosa-e2e/blob/main/docs/ci-watcher/runbook.md|Runbook> · <https://sippy.dptools.openshift.org/sippy-ng/release/rosa-stage|Sippy>
```

## Section rules

- **Always include the CI Health snapshot, "Before you start", "Role
  reminders", and "Docs" sections**, even if there are no Jiras or PRs to
  report.
- If there are no items in a section (no fixed Jiras, no open PRs), omit
  that section entirely. Do NOT include empty sections.
- Keep the main message scannable. If there are unresolved #rosa-prow-info
  threads, post a single **threaded reply** listing each one:
  ```
  *Unresolved #rosa-prow-info threads:*
  - <{thread_url}|{job_name}>: {failure_summary}
  - <{thread_url}|{job_name}>: {failure_summary}
  ...
  ```
  Only the thread reply contains individual links. The main message just
  shows the count.
- If the monthly schedule maintenance (its own reference) ran, its report
  line goes in the main message, or a threaded reply if the main message is
  near the 2500-character limit.
