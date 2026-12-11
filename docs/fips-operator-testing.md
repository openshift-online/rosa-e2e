# Running Operator Tests on FIPS Clusters

How to validate managed / SRE operators on FIPS-enabled ROSA and OSD clusters —
locally and via CI.

FIPS is a **day-1, immutable** cluster property. You cannot enable it after
create. Every path below starts from a cluster provisioned with `--fips`.

## What “operator tests on FIPS” covers

There are two related layers:

| Layer | What it validates | Where it lives |
|-------|-------------------|----------------|
| **rosa-e2e FIPS suite** | Cluster FIPS posture + health of core ClusterOperators, Package Operator, and managed operator deployments / ClusterPackages | This repo (`test/e2e/fips_test.go`, label `Feature:FIPS`) |
| **SRE operator e2e** | A single operator’s Ginkgo suite after PKO install (RMO, CAMO, MUO, AVO, OAO, …) | Operator repos + `rosa-operator-e2e` / lease workflows in [openshift/release](https://github.com/openshift/release) |

Use the rosa-e2e FIPS suite for cross-cutting “does this managed stack stay healthy on FIPS?” checks. Use SRE operator e2e when you need that operator’s full functional suite on a FIPS cluster.

Managed operators covered by the rosa-e2e FIPS checks today (see
`pkg/verifiers/fips.go`):

- managed-node-metadata-operator
- managed-upgrade-operator
- managed-velero-operator
- rbac-permissions-operator
- route-monitor-operator
- splunk-forwarder-operator
- configure-alertmanager-operator
- ocm-agent-operator (ClusterPackage check)

## Prerequisites

- Go 1.24+
- `ocm` CLI logged into staging: `ocm login --use-auth-code --url stage`
- `rosa` CLI
- `osdctl` (for AWS credentials when provisioning)
- For HCP FIPS: ability to create an AWS KMS key (etcd encryption is required with `--fips --hosted-cp`)

## Option A — Use CI FIPS periodics (recommended for regression)

Weekly FIPS rosa-e2e jobs live under the `periodics-fips` variant in
openshift/release:

`ci-operator/config/openshift-online/rosa-e2e/openshift-online-rosa-e2e-main__periodics-fips.yaml`

Current coverage:

| Topology | Versions | Workflow |
|----------|----------|----------|
| ROSA HCP | 4.19–4.22, 5.0 | `rosa-e2e-hcp-fips` (`FIPS=true`, `ETCD_ENCRYPTION=true`, KMS key create/delete) |
| ROSA Classic STS | 4.19–4.22, 5.0 | `rosa-e2e-classic` + `FIPS=true` |
| OSD GCP | 4.22 | `rosa-e2e-osd-gcp` + `FIPS=true` |

Job name pattern:

```text
periodic-ci-openshift-online-rosa-e2e-main-periodics-fips-<test-as>
```

Examples:

```text
periodic-ci-openshift-online-rosa-e2e-main-periodics-fips-rosa-hcp-fips-e2e-staging-stable-4-22
periodic-ci-openshift-online-rosa-e2e-main-periodics-fips-rosa-classic-sts-fips-e2e-staging-stable-4-22
periodic-ci-openshift-online-rosa-e2e-main-periodics-fips-osd-gcp-fips-e2e-staging-stable-4-22
```

### Trigger a FIPS job manually

Follow [`trigger-prow-ci-manually.md`](trigger-prow-ci-manually.md), then:

```bash
curl -X POST \
  -H "Authorization: Bearer $(oc whoami -t)" \
  -d '{"job_name":"periodic-ci-openshift-online-rosa-e2e-main-periodics-fips-rosa-hcp-fips-e2e-staging-stable-4-22","job_execution_type":"1"}' \
  https://gangway-ci.apps.ci.l2s4.p1.openshiftapps.com/v1/executions
```

Tracked FIPS job names also appear under the FIPS sections of
`configs/ci-status-jobs.yaml`.

HCP FIPS `LABEL_FILTER` used in CI:

```text
Platform:HCP || (Feature:FIPS && !Platform:Classic)
```

Classic / OSD GCP FIPS filters similarly include `Feature:FIPS` with the matching
platform. Specs that require FIPS call OCM and `Skip` if the cluster is not
FIPS-enabled.

## Option B — Local: provision a FIPS cluster and run rosa-e2e

`scripts/provision-e2e-cluster.sh` does **not** set `--fips` yet. Provision
manually (same pattern as other day-1 features in
[`local-testing.md`](local-testing.md)).

### Classic STS FIPS

```bash
# AWS credentials
eval $(echo "y" | osdctl account cli -i <ACCOUNT_ID> -p osd-staging-2 -r us-east-2 -oenv 2>/dev/null | tr '\n' ' ' | sed 's/.*AWS_ACCESS/AWS_ACCESS/')

CLUSTER_NAME=rosa-e2e-fips-$(date +%m%d)
REGION=us-east-2

rosa create account-roles --mode auto --yes
# create OIDC / operator roles / VPC as you normally would for Classic STS

rosa create cluster -y --sts \
  --cluster-name "${CLUSTER_NAME}" \
  --region "${REGION}" \
  --version <x.y.z> \
  --channel-group stable \
  --replicas 2 \
  --fips

rosa logs install -c "${CLUSTER_NAME}" --watch
CLUSTER_ID=$(rosa describe cluster -c "${CLUSTER_NAME}" -o json | jq -r .id)
```

### HCP FIPS (requires etcd encryption KMS ARN)

ROSA CLI prompts for etcd encryption KMS ARN when `--fips` and `--hosted-cp`
are both set. Create a KMS key first (CI uses `rosa-sts-kms-key-create`), then:

```bash
# After VPC, OIDC, account/operator roles for HCP are ready:
KMS_KEY_ARN=arn:aws:kms:<region>:<account>:key/<id>

rosa create cluster -y --sts --hosted-cp \
  --cluster-name "${CLUSTER_NAME}" \
  --region us-west-2 \
  --version <x.y.z> \
  --channel-group stable \
  --replicas 3 \
  --subnet-ids <private>,<public>,... \
  --oidc-config-id <id> \
  --operator-roles-prefix "${CLUSTER_NAME}" \
  --fips \
  --etcd-encryption \
  --etcd-encryption-kms-arn "${KMS_KEY_ARN}"

rosa logs install -c "${CLUSTER_NAME}" --watch
CLUSTER_ID=$(rosa describe cluster -c "${CLUSTER_NAME}" -o json | jq -r .id)
```

Confirm FIPS in OCM:

```bash
ocm get "/api/clusters_mgmt/v1/clusters/${CLUSTER_ID}" | jq '.fips'
# expect: true
```

### Run rosa-e2e operator / FIPS specs

```bash
export OCM_TOKEN=$(ocm token)
export OCM_ENV=staging
export CLUSTER_ID=<cluster-id>

# All FIPS-labeled specs (node/HC FIPS checks + operator health)
LABEL_FILTER="Feature:FIPS" make test

# Managed-service / operator health slice only
LABEL_FILTER="Feature:FIPS && Area:ManagedService" make test

# HCP-only FIPS HostedCluster check
LABEL_FILTER="Feature:FIPS && Platform:HCP" make test

# Classic / OSD node MachineConfig FIPS check
LABEL_FILTER="Feature:FIPS && (Platform:Classic || Platform:OSD-GCP)" make test
```

Against an existing non-FIPS cluster, FIPS specs `Skip` rather than fail.

## Option C — SRE operator e2e on a FIPS cluster

Standard SRE operator Prow jobs use `rosa-operator-e2e` / cluster-lease workflows
and do **not** currently provision FIPS lease clusters. To exercise a single
operator’s e2e suite on FIPS:

### 1. Get a FIPS cluster

Use Option A (inspect a still-running CI cluster if available) or Option B
(local provision). For lease-based jobs, the lease inventory must include a
FIPS-labeled cluster — that is not the default pool today.

### 2. Install the operator under test (PKO)

Same flow as [`specs/operator-e2e-prow-migration.md`](../specs/operator-e2e-prow-migration.md):
build operator + PKO images, apply ClusterPackage, wait for Available.

In CI this is `rosa-operator-install`. Locally, follow the operator repo’s e2e /
PKO docs once you have `KUBECONFIG` for the FIPS cluster.

### 3. Run the operator e2e binary

```bash
# Example shape — exact flags vary by operator repo
export KUBECONFIG=/path/to/fips-cluster.kubeconfig
./bin/e2e.test -ginkgo.v
# or, via make in the operator repo:
make test-e2e
```

In Prow, `rosa-operator-e2e` runs `/usr/local/bin/e2e.test` from the
`operator-e2e` image against the leased / provisioned cluster.


## Verify FIPS and operator health quickly (manual)

```bash
# OCM
ocm get "/api/clusters_mgmt/v1/clusters/${CLUSTER_ID}" | jq '{fips,ccs_state:.state}'

# Classic / OSD: MachineConfig
oc get machineconfigs -o json | jq '[.items[].spec.fips] | unique'
# expect: [true]

# Deployments of managed operators
oc get deploy -A | grep -E 'route-monitor|configure-alertmanager|managed-upgrade|ocm-agent|splunk-forwarder|rbac-permissions|managed-velero|managed-node-metadata'

# ClusterPackages (PKO)
oc get clusterpackages
```

## Troubleshooting

| Symptom | Likely cause | Action |
|---------|--------------|--------|
| `Expected a valid value for etcd-encryption-kms-arn: EOF` | HCP `--fips` without KMS ARN | Pass `--etcd-encryption --etcd-encryption-kms-arn <arn>` (CI workflow `rosa-e2e-hcp-fips`) |
| FIPS specs all `Skip` | Cluster not FIPS | Check `.fips` in OCM; recreate with `--fips` |
| Operator deployment missing | Not installed on that topology / env | Confirm ClusterPackage / topology; Skip is expected if absent |
| Lease checkout never finds FIPS | Lease pool has no FIPS clusters | Use dedicated provision workflow with `FIPS=true`, or extend lease inventory |
| Local `provision-e2e-cluster.sh` cluster is non-FIPS | Script has no `FIPS_ENABLED` yet | Use manual `rosa create ... --fips` (Option B) |

## Related docs

- [`local-testing.md`](local-testing.md) — general local provision / `LABEL_FILTER` patterns
- [`ci-setup.md`](ci-setup.md) — how rosa-e2e runs in Prow
- [`trigger-prow-ci-manually.md`](trigger-prow-ci-manually.md) — Gangway triggers
- [`../specs/operator-e2e-prow-migration.md`](../specs/operator-e2e-prow-migration.md) — onboarding an SRE operator e2e job
- openshift/release: `ci-operator/config/openshift-online/rosa-e2e/openshift-online-rosa-e2e-main__periodics-fips.yaml`
- openshift/release: `ci-operator/step-registry/rosa/e2e/hcp/fips/rosa-e2e-hcp-fips-workflow.yaml`
