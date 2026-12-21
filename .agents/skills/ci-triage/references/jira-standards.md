# Jira standards

Configuration for Jira issues the watch creates or updates. These are
**values, not rules** - the rules (approval gates, duplicate search,
priorities) are identical regardless of the project.

| Setting | Value |
|---------|-------|
| Project | `ROSAENG` |
| Target epic | `ROSAENG-391` ([P1] ROSA CI: E2E Suite Reliability and Component Readiness) |
| Security level | Red Hat Employee (`10034`) |
| Team field | `customfield_10001`: `97412673-7d28-430b-bdee-ce3d1eb702b2` ([ROSA] Release Assurance — the team carried by the ROSAENG CI cards and by `configs/generated/ci-status-jobs.yaml`) |
| Watch label | `rosa-ci-triage-ready` (marks issues implementation-ready for the poll loop) |

If the epic or team assignment changes, update this file - the agents read
their values from here, and nothing is hardcoded in the agent specs.

## Rules for issue creation (unchanged by configuration)

- Always search for duplicates before creating a story (by job name or error
  signature); skip creation and link the existing issue when one is found.
- Always set a priority (Blocker/Critical/Major/Minor) and an estimate
  (1/2/3/5/8 points).
- Always get team-lead approval before creating anything.
- After approval: create the issue, assign to the current user, move to In
  Progress, plan the implementation.

## Tooling

Prefer the Atlassian MCP server for all Jira operations; fall back to the
`jira` CLI for simple operations and the REST API for fields the CLI does
not support. If Jira authentication fails entirely, report the blocker and
continue the watch without Jira - do not let a Jira outage stop monitoring.
