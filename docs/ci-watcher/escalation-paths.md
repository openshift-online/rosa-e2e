# CI Failure Escalation Paths

Jira: [ROSAENG-1437](https://redhat.atlassian.net/browse/ROSAENG-1437)

## Core Principle: No Flakiness

Every failure has a root cause. The CI Watcher must investigate and classify, never dismiss a failure as "flaky" and retrigger.

Timeouts in particular are not infra noise. A timeout on cluster install is, in 99% of cases, hiding an issue in OSDFM, the Management Cluster, certificate rotation, or AWS quota exhaustion. Increasing the timeout only masks the problem and degrades the pipeline further.

## Classification Matrix

| Category | Indicators | Action | Route To |
|----------|-----------|--------|----------|
| Infrastructure issue | AWS timeout, GCS error, lease failure | Investigate root cause. Capture MC health (HC count, error ratio, node placement). File Jira with diagnostics | OCM / OSDFM team |
| Timeout | Cluster install/ready timeout, test timeout | Do NOT increase timeout. Capture MC diagnostics, check error cluster ratio, check certificate status. File Jira | OSDFM / HyperShift team |
| Test bug | Assertion failure, wrong expected value | File Jira, assign to test author | Test author |
| OCP payload | Conformance regression in new version | File upstream bug (OCPBUGS-\*), add skip only with tracked bug | TRT / OCP team |
| Config drift | Step registry mismatch, wrong env var | Fix in openshift/release | CI watcher (self-serve) |
| STS policy gap | IAM policy version mismatch | Check fallback logic, file Jira | IAM team |
| Untested profile | Private, external auth, or other profiles consistently failing or never running | Investigate feasibility. Create or fix the test. Do not leave in "no test" state | Test author / CI watcher |

## MC/SC Health Check

Before triaging individual test results, check the health of the CI management clusters and service clusters. Degraded infrastructure produces cascading failures that look like individual test bugs but are actually systemic.

Check for:
- **Error cluster ratio**: High proportion of HCPs in error state on the CI MC
- **Stuck deletions**: Clusters with deletionTimestamp set but still present (orphaned resources)
- **Developer HCPs on CI MCs**: Personal test clusters consuming capacity on CI infrastructure
- **Certificate issues**: STS AssumeRole failures, OIDC validation failures

If a MC is degraded (high error ratio, many stuck clusters), flag it immediately in [#wg-rosa-cicd](https://redhat-internal.slack.com/archives/C0ADGRNAT8U). Individual test failures on a degraded MC should be attributed to the infrastructure issue, not the tests.

Related: [OCM-23872](https://redhat.atlassian.net/browse/OCM-23872) tracks making dev SCs/MCs healthy to reduce CI noise.

## OCP Conformance Failures (TRT Interface)

ROSA HCP and Classic STS conformance jobs run openshift-tests against ROSA clusters on each OCP nightly. These jobs are the interface between OCP releases and ROSA, and TRT (Technical Release Team) monitors them to decide whether an OCP nightly is healthy enough to promote. A red ROSA conformance job can block an OCP release.

Conformance failures get a **faster response target** than other CI jobs.

### Response Targets

| Target | SLA | Notes |
|--------|-----|-------|
| Acknowledge | 4 business hours | Watcher confirms they've seen the failure and are investigating |
| Root cause identified | 24 business hours | Classified and routed to the owning team |
| Fix merged or skip-listed with tracked bug | 48 business hours | Job is green again, even if via temporary skip with OCPBUGS-\* |

### Inbound from TRT

TRT reports ROSA conformance failures by pinging `@rosa-ci-watcher` in [#wg-hcm-ocp-release-enablement](https://redhat-internal.slack.com/archives/C07QEA1PDFX). This reaches the current watcher directly, with no routing through SRE on-call.

| Channel | Priority | Notes |
|---------|----------|-------|
| `@rosa-ci-watcher` in [#wg-hcm-ocp-release-enablement](https://redhat-internal.slack.com/archives/C07QEA1PDFX) | Primary | Direct to the current watcher. Fastest response |
| `@rosa-ci-watcher` in [#wg-rosa-cicd](https://redhat-internal.slack.com/archives/C0ADGRNAT8U) | Secondary | If TRT is already in this channel |
| OHSS incident ([red.ht/ohss-incident](https://red.ht/ohss-incident)) | Fallback only | Goes to SRE on-call, not CI watcher. Use only if Slack is down or no response after 4 hours |

### Conformance Failure Routing

| Failure area | Route to |
|-------------|----------|
| HyperShift operator, HostedCluster lifecycle | HyperShift team |
| Hive, ClusterDeployment, ClusterImageSet | Hive team |
| Cluster provisioning, OSDFM | OCM / OSDFM team |
| OCP networking, ingress, DNS | OCP Networking team |
| OCP installer, bootstrap | OCP Installer team |
| STS roles, IAM policy | SRE IAM team |
| Unknown or cross-cutting | Create WebRCA, bring in all relevant teams |

## Escalation Triggers

| Situation | Action |
|-----------|--------|
| OCP conformance failure reported by TRT | Ack within 4 hours, classify and route within 24 hours |
| Multiple categories failing simultaneously | Post in [#wg-rosa-cicd](https://redhat-internal.slack.com/archives/C0ADGRNAT8U), tag `@rosa-ci-architect` |
| All conformance red for 48+ hours | Escalate to ROSA leadership as blocking for component readiness |
| Persistent failure (2+ consecutive red runs) | Promote to tracked failure, file Jira with root cause analysis |
| MC/SC degraded (high error cluster ratio) | Flag immediately, circuit-break further test triage until MC is healthy |
| Conformance failure unresolved after 24 hours | Create WebRCA incident, bring in relevant teams |

## Jira Conventions

- **Project**: File failure stories under [ROSAENG-391](https://redhat.atlassian.net/browse/ROSAENG-391) (E2E Suite Reliability)
- **Watcher rotation issues**: [ROSAENG-394](https://redhat.atlassian.net/browse/ROSAENG-394) (CI Watcher Role)
- Include the job name, build ID, Prow link, and failure classification in every Jira story
- Assign to the owning team based on the classification matrix above

## CI job category ownership

Category ownership is registry data, not a person table: each category in `configs/ci-status-jobs.yaml` references a team in the hybrid-platforms/org repo, and the vendored snapshot `configs/generated/org-teams.yaml` carries the Jira team ID, Slack channel, and escalation contact (team lead, else manager). The permafail ladder pings that escalation contact automatically when a team misses its clocks.

## Build-farm / Prow infrastructure issues -> DPTP

Not every CI failure is a ROSA-side problem. Build-farm/Prow infrastructure issues - `initializing_namespace` races, build0N cluster auth outages, DNS/proxy failures reaching backplane, ci-operator namespace/lease contention - are owned by DPTP (Developer Productivity Test Platform), not any ROSA team.

**Don't file a DPTP ticket for transient build-farm failures, recurring or not.** DPTP asked us to stop creating Jira issues for these: in Dec 2026 they closed [DPTP-5632](https://redhat.atlassian.net/browse/DPTP-5632), a scheduling-timeout ticket that carried two-window recurrence evidence, as noise. Their build-farm canaries (`periodic-build-farm-canary-build0N`) already monitor build cluster health, so a pattern we observe is a duplicate of their own signal. A run that recovered on its next try is transient no matter how many times it happened before. When you hit one:

1. Let chai-bot run its reactive triage (`.chai-bot/rosa_ci_reactive_triage.md`): a green latest run closes the thread at Resolved with no ticket.
2. If the signature recurs across windows and is still failing, have chai-bot search DPTP for an existing **open** ticket for the same signature. If one exists, link it and add the new run as evidence. If none exists, do not open one -- post the pattern (runs, timestamps, build cluster, error class) in the thread and decide as a human whether it's worth raising with DPTP.
3. Durable config/infra defects are different (blocked secret collection, credential outage, quota exhaustion, step-registry or ci-operator breakage): those get a DPTP ticket, and chai-bot files it directly in the triage flow.
4. If it's urgent (broad job impact, not just one PR), escalate directly in `#forum-ocp-testplatform` and ping `@dptp-triage` rather than waiting on a ticket.

Don't just write these off as "transient, no action" either, but the action is the forum escalation and evidence collection above, not a Jira on DPTP's board.
