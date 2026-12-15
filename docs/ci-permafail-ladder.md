# CI Permafail Ladder

When CI failures are filed as `[ci-failure]` Jiras, they used to sit in `New` for weeks with nobody looking at them. The permafail ladder is an automated daily pass that keeps that from happening: it measures how long each open failure has gone without a human response and pings the owning team as deadlines pass. It is part of the [ROSAENG-309](https://redhat.atlassian.net/browse/ROSAENG-309) ownership model (enforcement tracked in [ROSAENG-75797](https://redhat.atlassian.net/browse/ROSAENG-75797)).

The ladder never fixes, transitions, or closes anything. Its actions are limited to Slack pings, digest summaries, `[ci-ladder]` comments, and the `ci-consequence-eligible` label at T+14. Ownership and every enforcement decision stay with the owning team and the on-shift [CI Watcher](ci-watcher/README.md).

## What it asks of you

Two deadlines, both counted in business days (Mon-Fri, holidays not skipped) from the day the issue was filed:

1. **Ack within 2 business days.** Ack means moving the issue out of `New` in Jira. A comment alone does not count: the issue must leave `New` so we know a human owns it.
2. **Triage within 3 business days (gating jobs) or 5 (informing jobs).** Triage means adding exactly one classification label: `ci-triaged-test-bug`, `ci-triaged-product-bug`, `ci-triaged-infra`, or `ci-triaged-upstream`. See [CI Jira Label Reference](ci-labels.md) for what each means.

A job is **gating** when its failures block releases, and **informing** when they do not. If you are unsure which applies to an issue, assume the shorter (3-day) deadline. (If a degraded run cannot classify the job, it defaults to informing, so the triage flag can arrive as late as T+5 even for a gating issue.)

## The rungs

| When | What happens |
|------|--------------|
| T+1 business day, still `New` | Reminder posted in your team's Slack channel |
| T+2 business days, still `New` | Escalation posted in the same channel naming your team's escalation contact, plus a `[ci-ladder]` comment on the issue |
| T+3 (gating) / T+5 (informing), acked but no triage label | Issue flagged in the daily digest for the CI Watcher |
| T+7 calendar days, still unresolved | Counted daily as "open 7+ days" in the digest; full weekly table posts on Mondays |
| T+14 calendar days, still unresolved | Issue labeled `ci-consequence-eligible` (consequence mechanics are [ROSAENG-75798](https://redhat.atlassian.net/browse/ROSAENG-75798)) |

The T+2 escalation and the T+14 label each fire at most once per issue: they record a `[ci-ladder]` comment on the issue, and that marker is what stops them repeating (an escalation whose ping could not be delivered retries on the next pass instead). The T+1 reminder and the T+3/T+5 digest flag re-apply on every daily pass while their condition holds; once a still-`New` issue reaches T+2, reminders stop and only the escalation applies. A pass can defer a reminder or an escalation retry once its daily ping budget is spent or if the run's scan stops early; when Jira write failures trip the run's circuit breaker, it stops attempting all further T+2 escalations and T+14 labels for the rest of the pass (reminders are unaffected; the [runbook](../.chai-bot/rosa_ci_permafail_ladder.md) covers those mechanics). T+7 issues count toward the digest's "open 7+ days" number daily, but the full weekly table posts only on Mondays, capped at 15 issues oldest first with a filter link for the complete list. The audit trail lives in Jira.

```mermaid
flowchart LR
    FAIL["CI job permafails"] --> FILE["chai-bot files a Bug\nwith the ci-failure label\nand the owning Team field"]
    FILE --> LADDER{"Ladder daily pass\nover open ci-failure issues"}
    LADDER -->|"T+1 bd, still New"| REMIND["Reminder in\nteam channel"]
    LADDER -->|"T+2 bd, still New"| ESC["Escalation in team channel\n+ ci-ladder comment on issue"]
    LADDER -->|"T+3/T+5 bd, acked,\nno triage label"| FLAG["Flagged in daily digest\nfor the CI Watcher"]
    LADDER -->|"T+7 cd"| WEEK["Weekly table in digest"]
    LADDER -->|"T+14 cd"| LABEL["ci-consequence-eligible\nlabel + comment"]
```

## Pausing the clock

If your team is waiting on an external dependency (an upstream release, a vendor fix), add the `ci-grace` label and set a due date on the issue. While the due date is today or later, the ladder skips the issue entirely. The clock is not extended: ages still count from the filing date, so once the due date passes, the next ladder run applies on the following pass.

## Where pings land

Reminders and escalations go to your team's Slack channel, which comes from the team registry in the [org repo](https://gitlab.cee.redhat.com/hybrid-platforms/org). If your team's channel is missing or wrong in that registry, pings silently fail and your issues pile up in the daily digest as "pings not delivered" or "unrouted" instead. Fixing that is a data change in the org repo: update the `slack` section of your team's file under `config/structures/hybrid_platforms/rosa/teams/`. One exception: a category-level `slack_channel` or `slack_alias` override in rosa-e2e's `configs/ci-status-jobs.yaml` takes precedence over the org repo channel, so if an org repo fix does not change where your pings land, check for an override there too. Either way, the ladder fetches the generated files from `main`, so a routing correction only takes effect once the regenerated files are merged.

One asymmetry to know: a reminder that cannot reach your channel is skipped without a digest entry, while an undelivered escalation is listed in the digest under "Pings not delivered" and retried on later passes until it lands, though the daily ping budget, an early scan stop, or Jira write failures tripping the run's circuit breaker can defer that retry (the digest carries those skips).

```mermaid
flowchart LR
    subgraph Sources["Sources of truth"]
        ORG["org repo\n(teams, channels,\nescalation contacts)"]
        REG["rosa-e2e configs/\nci-status-jobs.yaml\n(jobs, categories,\ngating)"]
    end
    SNAP["configs/generated/org-teams.yaml\n(vendored snapshot, make configs-snapshot)"]
    RESOLVED["configs/generated/ci-status-jobs.yaml\n(resolved registry, make configs)"]
    LADDER2["Ladder daily pass\n(fetches the generated files\nfrom main)"]
    CHAN["Team Slack channel"]

    ORG --> SNAP
    SNAP --> RESOLVED
    REG --> RESOLVED
    RESOLVED --> LADDER2
    LADDER2 --> CHAN
```

The daily digest posts to `#rosa-prow-info` every day the ladder finds anything, and the weekly review ([ROSAENG-75800](https://redhat.atlassian.net/browse/ROSAENG-75800)) uses its Monday table.

## How to stay ahead of it

Watch the open failures for your team:

[Open ci-failure issues](https://redhat.atlassian.net/issues/?jql=project%20%3D%20ROSAENG%20AND%20labels%20%3D%20%22ci-failure%22%20AND%20resolution%20%3D%20Unresolved%20ORDER%20BY%20created%20ASC)

That link shows every team's issues. Narrow it by adding `AND labels = "<classifier-label>"` to the JQL before the `ORDER BY` clause (for example `rosa-e2e` or `ocm-fvt`). Note that classifiers filter by failure area, not by owning team: one team typically owns several categories, so filter on all the labels relevant to your components, or filter by Team in the Jira UI.

Ack issues as your team picks them up, triage with a classification label once the root cause is known, and use `ci-grace` with a due date when the fix genuinely waits on someone else.

## Further reading

- [CI Jira Label Reference](ci-labels.md): the full label taxonomy and triage classification labels
- [CI Watcher rotation](ci-watcher/README.md): the on-shift role that acts on digest flags
- [Ladder runbook](../.chai-bot/rosa_ci_permafail_ladder.md): the operator-facing task definition chai-bot runs daily
