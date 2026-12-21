# OCP → Kubernetes version mapping

Maintained source for the OCP→K8s mapping and the periodic conformance job name
that [SKILL.md](../SKILL.md) step 1 and step 3 consume. Update this file when a
new OCP version ships; the e2e.log version check (SKILL.md step 4) remains the
authoritative verification either way.

## Mapping rule

Within an OCP major version, K8s minor = OCP minor + 13 (OCP 4.19 → Kubernetes
1.32). The shortcut does **not** cross a major-version boundary: OCP 5.0
continues the sequence at Kubernetes 1.36, not 1.(5+13). Anchor points
confirmed by accepted submissions in `cncf/k8s-conformance`:
`v1.35/openshift-dedicated` = OCP v4.22.2, `v1.36/openshift-dedicated` =
OCP v5.0.1.

## Table

| OCP version | Kubernetes minor | Expected e2e.log version |
|-------------|------------------|--------------------------|
| 4.18        | 1.31             | v1.31.x                  |
| 4.19        | 1.32             | v1.32.x                  |
| 4.20        | 1.33             | v1.33.x                  |
| 4.21        | 1.34             | v1.34.x                  |
| 4.22        | 1.35             | v1.35.x                  |
| 5.0         | 1.36             | v1.36.x                  |

When adding a row, also confirm the mapping against the OCP release notes
(https://docs.openshift.com/) or a live cluster — never assume the shortcut
held for the new release; the table is what the skill trusts.

## Periodic job

- `periodic-ci-openshift-release-main-osd-conformance-aws-k8s-conformance`
- Run history (no credentials needed):
  `https://prow.ci.openshift.org/job-history/gs/test-platform-results/logs/<job>/`
  — the page embeds `var allBuilds = [{ID, Result, Started, ...}];` per build.
- Artifacts (authenticated `gcloud storage`, an account with read access to
  `test-platform-results`):
  `gs://test-platform-results/logs/<job>/<run-id>/artifacts/aws-k8s-conformance/openshift-k8s-conformance/artifacts`
- The public gcsweb/https artifact URLs stopped serving anonymous requests
  (redirect to a Google sign-in or 404); do not fall back to them.

If the job is ever renamed or moved, update SKILL.md steps 3–6 together with
this file — the job name appears in the URLs there.
