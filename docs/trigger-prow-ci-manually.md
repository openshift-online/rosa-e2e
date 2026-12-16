# Triggering CI Jobs Manually via Gangway API

Use the Gangway API on `core-ci` to start a configured Prow periodic on demand.

## Prerequisites

- Red Hat SSO access to `core-ci`
- `oc`, `curl`, and `jq` installed locally

## 1. Sign in to `core-ci`

Open the browser login from your terminal and sign in with Red Hat SSO.

```bash
oc login --web https://api.master.ci.devcluster.openshift.com:6443
oc whoami --show-server
```

If your `oc` does not support browser login, open the
[core-ci token page](https://oauth-openshift.apps.master.ci.devcluster.openshift.com/oauth/token/request),
sign in, select **Display Token**, and run the displayed `oc login` command.

## 2. Trigger the periodic

Set `JOB_NAME` to the full name from [Prow](https://prow.ci.openshift.org/) or
the generated job definitions in [openshift/release](https://github.com/openshift/release/tree/main/ci-operator/jobs/openshift-online/rosa-e2e).
This example starts the ROSA HCP Z-stream upgrade controller.

```bash
JOB_NAME=periodic-ci-openshift-online-rosa-e2e-main-upgrade-rosa-hcp-z-stream-upgrade-controller

(
  token=$(oc whoami -t) || exit 1
  payload=$(jq -nc --arg job_name "${JOB_NAME}" \
    '{job_name: $job_name, job_execution_type: "1"}') || exit 1

  printf 'Authorization: Bearer %s\n' "${token}" |
    curl -sS --fail-with-body -H @- -H 'Content-Type: application/json' \
      --data "${payload}" \
      'https://gangway-ci.apps.master.ci.devcluster.openshift.com/v1/executions'
)
```

Use `job_execution_type: "1"` for periodics. The response includes an execution
ID. Follow the run in [Prow](https://prow.ci.openshift.org/) by its job name, or
use the same authentication to query `GET /v1/executions/<id>` on the Gangway
host.

### HTTP 403

The `core-ci` Gangway route requires a token issued by `core-ci`. If you get
HTTP 403, check the server with `oc whoami --show-server` and sign in again if
needed. If the error persists, run `oc auth can-i get namespaces` on `core-ci`
to check the permission Gangway's OAuth proxy requires.

## References

- [Triggering Prow Jobs via REST](https://docs.ci.openshift.org/how-tos/triggering-prowjobs-via-rest/)
