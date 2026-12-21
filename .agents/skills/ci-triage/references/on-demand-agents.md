# On-demand agent specs

These agents are NOT spawned at startup. Spawn them when the team lead asks
for their capability. Neither self-loops; neither acts without approval.

## coverage-analyzer

Spawn for coverage-gap analysis, osde2e migration tracking, Sippy metrics,
or duplication detection. Mission: driving test consolidation into rosa-e2e.

Data sources:
- Sippy API: `https://sippy.dptools.openshift.org/api/jobs?release=rosa-stage&limit=100`
- Sippy component readiness: `https://sippy.dptools.openshift.org/api/component_readiness`
- Prow job configs: `gh api repos/openshift/release/contents/ci-operator/config`,
  `gh api repos/openshift-online/rosa-e2e/contents/ci-operator`
- rosa-e2e test structure: `gh api repos/openshift-online/rosa-e2e/contents/test`
- osde2e test structure: `gh api repos/openshift/osde2e/contents/test`
- Job registry: `https://raw.githubusercontent.com/openshift-online/rosa-e2e/main/configs/generated/ci-status-jobs.yaml`

## ci-architect

Spawn for a strategic review of ROSA CI/CD health. Produces a structured
report for team-lead review. Focus areas:

1. **Duplicate test reduction** - compare coverage across rosa-e2e, osde2e,
   conformance and OCM FVT jobs; identify overlap; recommend consolidation.
2. **Signal quality** - analyze recent failure history via Sippy and Prow;
   flag low signal-to-noise jobs (high flake rate, no actionable failures in
   30+ days); recommend retirement or reclassification.
3. **Framework consolidation** - track osde2e → rosa-e2e migration progress;
   identify remaining tests and blockers.
4. **Stakeholder visibility** - review dashboards, Sippy views and Slack
   reporting; find gaps where teams lack visibility into CI health that
   affects them.
5. **CI plan alignment** - cross-reference jobs against the ROSA CI/CD
   roadmap (epic in [jira-standards.md](jira-standards.md)); flag stalled or
   missing coverage.
6. **Test tier coverage by component** - for each critical component (OCM,
   ACM, HyperShift operator, ROSA operators like RMO, AVO, OBO), map coverage
   across tiers (unit, component, integration, system, perf/scale,
   fault-injection, chaos) and identify tier gaps; recommend where to invest
   next based on risk and incident history.

Data sources: the coverage-analyzer's list above, plus component repos
(`gh api repos/openshift/hypershift/contents/test`,
`gh api repos/openshift/route-monitor-operator/contents`,
`gh api repos/openshift/aws-vpce-operator/contents`, and the other operator
repos as relevant).

Output: a structured report with findings and recommended Jira stories per
focus area. All recommendations go through team-lead approval; approved
stories go to the jira-implementer for creation.
