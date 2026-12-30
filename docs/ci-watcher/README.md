# ROSA CI Watcher

The CI Watcher is a weekly rotating role where one person monitors ROSA CI job health, triages failures, and routes fixes to the owning team. It is separate from on-call — no paging, no SLA, no after-hours obligation.

## Getting Started

1. Join Slack: [#wg-rosa-cicd](https://redhat-internal.slack.com/archives/C0ADGRNAT8U), [#rosa-prow-info](https://redhat-internal.slack.com/archives/C0AT31ERJLS), and [#wg-rosa-ocp-release](https://redhat-internal.slack.com/archives/C07QEA1PDFX)
2. Verify `@rosa-ci-watcher` includes you among the current three ICs during your week (check the schedule in `data/teams/sd-sre/schedules/rosa-ci-watcher.yml` in app-interface)
3. Set up the `/ci-triage` skill — it ships from this repo at `.agents/skills/ci-triage/`; from a rosa-e2e checkout, follow the guarded link setup in the skill's ["Local run and test"](https://github.com/openshift-online/rosa-e2e/blob/main/.agents/skills/ci-triage/SKILL.md#local-run-and-test) section (Claude Code does not discover `.agents/skills/` on its own, and the guard avoids clobbering an existing `.claude/skills` directory)
4. Check the [CI Health dashboard](https://rosa-eng-dashboard.apps.engineering.openshift.org/executive#ci-health) triage states for any in-progress investigations from the previous watcher

## Key Tools

- [Sippy rosa-stage](https://sippy.dptools.openshift.org/sippy-ng/release/rosa-stage) — job pass rates and trends
- [Sippy component readiness](https://sippy-auth.dptools.openshift.org) — ROSA component readiness views
- [Prow CI](https://prow.ci.openshift.org/) — job results and build logs
- App-interface schedule (`data/teams/sd-sre/schedules/rosa-ci-watcher.yml`) — rotation management
- [ROSA Engineering Dashboard - CI Health](https://rosa-eng-dashboard.apps.engineering.openshift.org/executive#ci-health) — consolidated CI job health and pass rate trends
- [ROSA Engineering Dashboard - Delivery](https://rosa-eng-dashboard.apps.engineering.openshift.org/delivery) — component deployment status across environments
- [#rosa-prow-info](https://redhat-internal.slack.com/archives/C0AT31ERJLS) — real-time Prow job result notifications (failures tag `@rosa-ci-watcher`)
- Chai-bot daily health report — posted to [#wg-rosa-cicd](https://redhat-internal.slack.com/archives/C0ADGRNAT8U) at 14:30 UTC with category pass rates and failure analysis
- Weekly handover — posted to #wg-rosa-cicd every Monday 04:00 UTC with the week's triage activity, the CI health snapshot, and role reminders, plus the monthly rotation-pool sync in the first week of each month. Produced by the `ci-watcher-handover` skill (`.agents/skills/ci-watcher-handover/`) once the chai-bot scheduled task is flipped to it; until that cutover the task still runs the `.chai-bot` prompt file

## Key Contacts

| Role | Contact |
|------|---------|
| All rotation members | `@rosa-ci-team` in Slack |
| Current watcher | `@rosa-ci-watcher` in Slack |
| Escalation channel | [#wg-rosa-cicd](https://redhat-internal.slack.com/archives/C0ADGRNAT8U) |

## Documentation

- [Role and Responsibilities](role-and-responsibilities.md) — what the watcher does (and doesn't do), key principles, anti-patterns
- [Runbook](runbook.md) — step-by-step daily triage procedure, full job list, shift transitions, common scenarios
- [Escalation Paths](escalation-paths.md) — failure classification matrix, conformance SLAs, TRT interface, routing tables
- [Rotation Schedule](rotation-schedule.md) — app-interface schedule, sub-pillar rotation, PTO/swap process
