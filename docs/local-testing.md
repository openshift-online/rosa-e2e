# Local Testing Guide

How to run rosa-e2e tests from your laptop against staging clusters. The test suite supports ROSA HCP, ROSA Classic STS, and (planned) OSD GCP topologies.

## Prerequisites

- Go 1.24+
- `ocm` CLI logged into staging: `ocm login --use-auth-code --url stage`
- `rosa` CLI (for cluster provisioning)
- `osdctl` CLI (for AWS credentials)
- `ocm-backplane` CLI (for management cluster access)

## Provision Your Own Cluster

Don't use someone else's cluster. Provision a dedicated one with known configuration:

```bash
# Step 1: Get AWS credentials for your dev account
# List your accounts:
osdctl account mgmt list -u <your-username> -p osd-staging-2

# Get credentials (exports AWS env vars):
eval $(echo "y" | osdctl account cli -i <ACCOUNT_ID> -p osd-staging-2 -r us-east-2 -oenv 2>/dev/null | tr '\n' ' ' | sed 's/.*AWS_ACCESS/AWS_ACCESS/')

# Step 2: Provision (creates VPC, account roles, OIDC, and cluster)
./scripts/provision-e2e-cluster.sh

# Step 3: Wait for cluster to be ready (~15 min)
rosa logs install -c rosa-e2e-$(date +%m%d) --watch

# Step 4: Run tests
source /tmp/rosa-e2e-cluster.env
OCM_TOKEN=$(ocm token) make test

# Step 5: Clean up when done
source /tmp/rosa-e2e-cluster.env
./scripts/deprovision-e2e-cluster.sh
```

Customize with environment variables:
```bash
CLUSTER_NAME=my-test REGION=us-west-2 COMPUTE_NODES=3 ./scripts/provision-e2e-cluster.sh
```

## Provision a Cluster with External Authentication

External authentication (external OIDC / BYO identity provider) is a **day-1, immutable** HCP
feature — it can only be enabled at cluster creation, not added later. To exercise the External Auth
Provider tests you need a cluster created with `--external-auth-providers-enabled`.

```bash
# Step 1: AWS credentials (same as above)
eval $(echo "y" | osdctl account cli -i <ACCOUNT_ID> -p osd-staging-2 -r us-east-2 -oenv 2>/dev/null | tr '\n' ' ' | sed 's/.*AWS_ACCESS/AWS_ACCESS/')

# Step 2: Provision WITH external auth enabled
EXTERNAL_AUTH_ENABLED=true ./scripts/provision-e2e-cluster.sh

# Step 3: Wait for the cluster to be ready (~15 min)
rosa logs install -c rosa-e2e-$(date +%m%d) --watch

# Step 4: Add an external auth provider
source /tmp/rosa-e2e-cluster.env
./scripts/create-external-auth-provider.sh

# Step 5: Run the external auth tests
OCM_TOKEN=$(ocm token) LABEL_FILTER="Area:CustomerFeatures" make test
```

By default `create-external-auth-provider.sh` points the provider at the cluster's ROSA/AWS STS OIDC
issuer (derived from `OIDC_CONFIG_ID`). That issuer publishes a valid discovery document + JWKS, so
it satisfies the config-level (`VerifyExternalAuthProviders`) and reachability
(`VerifyExternalAuthIssuerReachable`) checks with no extra IdP infrastructure. It has **no login/token
endpoint and no human users**, so it cannot be used for an interactive end-to-end login.

For a real, login-capable identity provider (Keycloak, Microsoft Entra ID, etc.), override the
issuer and client parameters:
```bash
source /tmp/rosa-e2e-cluster.env
ISSUER_URL=https://keycloak.example.com/realms/rosa \
ISSUER_AUDIENCES=rosa-hcp \
USERNAME_CLAIM=email \
CONSOLE_CLIENT_ID=<client-id> \
CONSOLE_CLIENT_SECRET=<client-secret> \
  ./scripts/create-external-auth-provider.sh
```

Without external auth enabled at creation, the External Auth Provider spec skips gracefully, and
`rosa create external-auth-provider` fails with "External authentication configuration is not enabled".

## Provision a Cluster with FIPS

FIPS is a **day-1, immutable** cluster property — it can only be enabled at
create time (`rosa create cluster ... --fips`). HCP FIPS also requires etcd
encryption with a customer-managed KMS ARN.

`scripts/provision-e2e-cluster.sh` does not set `--fips` yet. For full
steps (CI periodics, local Classic/HCP provision, rosa-e2e `Feature:FIPS`
filters, and SRE operator e2e on FIPS), see
[`fips-operator-testing.md`](fips-operator-testing.md).

Quick local run against an existing FIPS cluster:

```bash
export OCM_TOKEN=$(ocm token) OCM_ENV=staging CLUSTER_ID=<fips-cluster-id>
LABEL_FILTER="Feature:FIPS" make test
```

## Provision a Cluster with KMS Encryption

KMS encryption with a customer-managed key is a **day-1, immutable** HCP feature — EBS storage
encryption can only be enabled at cluster creation, not added later. To exercise the KMS specs
(`Feature:KMS`) you need a cluster created with a customer-managed KMS key.

```bash
# Step 1: AWS credentials (same as above)
eval $(echo "y" | osdctl account cli -i <ACCOUNT_ID> -p osd-staging-2 -r us-east-2 -oenv 2>/dev/null | tr '\n' ' ' | sed 's/.*AWS_ACCESS/AWS_ACCESS/')

# Step 2: Provision WITH KMS enabled (creates a KMS key scoped to the cluster's
# account/operator roles, enables EBS storage + etcd encryption)
KMS_ENABLED=true ./scripts/provision-e2e-cluster.sh

# To reuse an existing key instead of creating one:
# KMS_ENABLED=true KMS_KEY_ARN=arn:aws:kms:... ./scripts/provision-e2e-cluster.sh

# Step 3: Wait for the cluster to be ready (~15 min)
rosa logs install -c rosa-e2e-$(date +%m%d) --watch

# Step 4: Run the KMS tests
source /tmp/rosa-e2e-cluster.env
OCM_TOKEN=$(ocm token) LABEL_FILTER="Feature:KMS" make test
```

Cleanup via `./scripts/deprovision-e2e-cluster.sh` schedules the created KMS key
for deletion after the cluster is gone.

## Provision a Cluster with Shared VPC

Shared VPC DNS is a **day-1, immutable** HCP feature — the cluster's API and
ingress records are served from a private hosted zone reached through a dedicated
IAM role (`--route53-role-arn`). To exercise the shared VPC specs
(`Feature:SharedVPC`) you need a cluster created with those flags.

```bash
# Step 1: AWS credentials (same as above)
eval $(echo "y" | osdctl account cli -i <ACCOUNT_ID> -p osd-staging-2 -r us-east-2 -oenv 2>/dev/null | tr '\n' ' ' | sed 's/.*AWS_ACCESS/AWS_ACCESS/')

# Step 2: Provision WITH shared VPC (creates the private hosted zone, shared
# role and policy in your account, pre-creates the operator roles, and claims
# an unreserved HCP dnsdomain as the base domain)
SHARED_VPC_ENABLED=true ./scripts/provision-e2e-cluster.sh

# To reuse a specific dnsdomain instead of auto-picking one:
# SHARED_VPC_ENABLED=true SHARED_VPC_BASE_DOMAIN=xxxx.s3.devshift.org ./scripts/provision-e2e-cluster.sh

# Step 3: Wait for the cluster to be ready (~15 min)
rosa logs install -c rosa-e2e-$(date +%m%d) --watch

# Step 4: Run the shared VPC tests (the cluster env file pre-sets SHARED_VPC_*)
source /tmp/rosa-e2e-cluster.env
OCM_TOKEN=$(ocm token) LABEL_FILTER="Feature:SharedVPC" make test
```

Locally the private hosted zone, shared role and policy are created in your own
AWS account (CI provisions them in a second account via
`.awscred_shared_account`), so the cross-account trust mechanics are exercised
end-to-end only in CI — locally you still get the PHZ record, base-domain and
role-trust assertions. Cleanup via `./scripts/deprovision-e2e-cluster.sh` also
deletes the hosted zone, shared role and policy after the cluster is gone.

## Provision a Cluster with Zero Egress

Zero egress is a **day-1, immutable** cluster property — image content is served
from a regional ECR mirror reached through VPC endpoints, and the private
subnets' NAT routes are removed so worker nodes have no internet egress. To
exercise the zero egress specs (`Feature:ZeroEgress`) you need a cluster created
with `--properties zero_egress:true` on an ECR-enabled provision shard.

```bash
# Step 1: AWS credentials (same as above)
eval $(echo "y" | osdctl account cli -i <ACCOUNT_ID> -p osd-staging-2 -r us-west-2 -oenv 2>/dev/null | tr '\n' ' ' | sed 's/.*AWS_ACCESS/AWS_ACCESS/')

# Step 2: Provision WITH zero egress (creates the ecr.api/ecr.dkr/s3 VPC
# endpoints, cuts the private route tables' NAT routes, and pins the cluster to
# the rosa-e2e sector shard, which is ECR-enabled — use us-west-2, where the
# shard has the ECR mirror configured)
ZERO_EGRESS_ENABLED=true REGION=us-west-2 ./scripts/provision-e2e-cluster.sh

# Step 3: Wait for the cluster to be ready (~15 min)
rosa logs install -c rosa-e2e-$(date +%m%d) --watch

# Step 4: Run the zero egress tests (the cluster env file pre-sets
# FEATURE_ZERO_EGRESS=true)
source /tmp/rosa-e2e-cluster.env
OCM_TOKEN=$(ocm token) LABEL_FILTER="Feature:ZeroEgress" make test
```

The specs pull a digest-pinned payload image through the ECR mirror (customer
plane) and assert the HostedCluster image content sources, ECR worker-role
annotation and ignition credential provider (platform plane, needs MC access as
described below). Cleanup via `./scripts/deprovision-e2e-cluster.sh` deletes the
VPC endpoints and their security group before the VPC teardown — the endpoints
otherwise block subnet deletion.

## Configure Control-Plane Log Forwarding

Unlike the features above, control-plane (audit) log forwarding is a **day-2**
setting — it is enabled after the cluster exists, so any provisioned cluster
works. Per [Forwarding control plane logs](https://docs.redhat.com/en/documentation/red_hat_openshift_service_on_aws/4/html/logging/rosa-forwarding-control-plane-logs),
it is a Red Hat-managed forwarder **outside the cluster** (`rosa create
log-forwarder` through OCM), shipping to a customer-owned CloudWatch log group;
audit records are carried by the **`api` log group**. It is not
ClusterLogForwarder on the guest, which only covers workload logs.

The destination lives in the AWS account of your exported credentials, so the
setup script applies the managed policies from the documentation:

- an IAM role named `CustomerLogDistribution-*` (the prefix is required by OCM)
  whose trust policy allows the Red Hat **central log distribution role** to
  assume it — for staging that is
  `arn:aws:iam::319165777666:role/ROSA-CentralLogDistributionRole-64e32671`
  (Red Hat staging account `319165777666` / `319165777666-hcp-log`; production
  uses account `859037107838`)
- the CloudWatch write policy attached to that role, scoped to the log group:

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Sid": "CreatePutLogs",
      "Effect": "Allow",
      "Action": ["logs:CreateLogStream", "logs:PutLogEvents"],
      "Resource": "arn:aws:logs:<region>:<account>:log-group:<group>:*"
    },
    {
      "Sid": "DescribeLogs",
      "Effect": "Allow",
      "Action": ["logs:DescribeLogGroups", "logs:DescribeLogStreams"],
      "Resource": "*"
    }
  ]
}
```

```bash
# Step 1: AWS credentials for the account that owns the destination
# (see "Adding AWS Access" below — the dev account from provisioning works)

# Step 2: Create the destination and enable the forwarder (creates the log
# group and CustomerLogDistribution-* role, then runs rosa create log-forwarder
# with the control-plane log groups whose applications run on rosa-CLI
# provisioned clusters by default — api, authentication, controller manager,
# scheduler — so each forwarded type can be validated; override with
# LOG_FORWARDER_GROUPS. Appends FEATURE_LOG_FORWARDING and LOG_FORWARDER_* to
# the cluster env file)
source /tmp/rosa-e2e-cluster.env
./scripts/create-log-forwarder.sh

# Step 3: Run the log forwarding specs (customer plane: forwarder config via
# OCM + marker audit events delivered to CloudWatch; management plane:
# service-side forwarder status. The SRE Splunk spec skips without
# SPLUNK_URL/SPLUNK_TOKEN/SPLUNK_INDEX.)
source /tmp/rosa-e2e-cluster.env
OCM_TOKEN=$(ocm token) AWS_REGION=${REGION} LABEL_FILTER="Feature:LogForwarding" make test
```

`AWS_REGION` must match the region the log group was created in (the delivery
specs query CloudWatch through it). Delivery is proven twice over: every
forwarded log group must have a delivering stream in the destination (streams
are named after the producing pod, `<app>-<hash>`; a group passes when one of
its applications has a stream with a recent event), and the audit-bearing
`api` group is proven end-to-end through a marker — a uniquely named namespace
whose audit records must arrive, with the record shape asserted. The
destination is derived from the forwarder's own configuration via the OCM API
(`LOG_FORWARDER_LOG_GROUP` from the cluster env file overrides it and pins the
expected destination). The `api` group payload shape is asserted strictly by
default (confirmed on staging); opt out with
`LOG_FORWARDER_STRICT_AUDIT_SHAPE=false`.

To point at a different central role (e.g. production) or custom destination
names, override `CENTRAL_LOG_DISTRIBUTION_ROLE_ARN`,
`LOG_FORWARDER_LOG_GROUP` or `LOG_FORWARDER_ROLE_NAME`.

### Verify delivery stops when the forwarder is deleted

The negative spec deletes the forwarder itself (deletion is the disable —
there is no disable flag) and then verifies that a marker namespace created
after the deletion never arrives at the destination, and that no
post-deletion events arrive either (5-minute verification window,
`LOG_FORWARDING_STOP_TIMEOUT` to override):

```bash
source /tmp/rosa-e2e-cluster.env
OCM_TOKEN=$(ocm token) AWS_REGION=${REGION} \
  LABEL_FILTER="Feature:LogForwarding && Positivity:Negative" make test
```

It needs `LOG_FORWARDER_LOG_GROUP` (the cluster env file carries it) because
the destination cannot be derived from the forwarder once it is deleted, and
it skips when no forwarder is configured. A full `Feature:LogForwarding` run
also works: the spec is declared last, so the positive specs (including the
management-plane forwarder status) run before the forwarder is removed.

Cleanup via `./scripts/deprovision-e2e-cluster.sh` deletes the forwarder (while
the cluster still exists — it is cluster-scoped OCM config), the IAM role and
the log group. `rosa delete log-forwarder` alone does not delete stored logs.

## Quick Start: Test Against Any Existing Cluster

The simplest path. The framework auto-detects whether the cluster is HCP or Classic.

```bash
# Find a ready cluster in staging
ocm list clusters --parameter search="product.id='rosa' AND state='ready'" --columns id,name,region.id

# Run tests (topology auto-detected)
export OCM_TOKEN=$(ocm token)
export OCM_ENV=staging
export CLUSTER_ID=<cluster-id>
make test
```

This runs all tests applicable to the detected topology. Tests requiring MC, SC, or AWS access skip gracefully.

### Classic STS clusters

```bash
# Find a Classic STS cluster
ocm list clusters --parameter search="product.id='rosa' AND hypershift.enabled='false' AND state='ready'" --columns id,name,region.id

# Run Classic-only tests
export CLUSTER_ID=<classic-cluster-id>
LABEL_FILTER="Platform:Classic" make test
```

### HCP clusters

```bash
# Find an HCP cluster
ocm list clusters --parameter search="product.id='rosa' AND hypershift.enabled='true' AND state='ready'" --columns id,name,region.id

# Run HCP-only tests
export CLUSTER_ID=<hcp-cluster-id>
LABEL_FILTER="Platform:HCP" make test
```

## Filtering by Test Area

```bash
# Only data plane tests (workload, storage)
LABEL_FILTER="Area:DataPlane" make test

# Only managed service health (ClusterOperators, IAM, tags, HCP health)
LABEL_FILTER="Area:ManagedService" make test

# Only monitoring tests (critical alerts); skip them anywhere with SKIP_MONITOR=true
LABEL_FILTER="Area:Monitoring" make test
SKIP_MONITOR=true make test

# Only critical tests
LABEL_FILTER="Importance:Critical" make test

# Dry run to see what would execute
LABEL_FILTER="Area:ManagedService" make dry-run
```

### Feature-only tests (autoscaling)

Some slow, resource-heavy specs are excluded from the general Area/Platform
filters and run only in their dedicated CI job; locally they need an explicit
opt-in via their feature label. The HCP node pool autoscaling spec is one: it
runs ~30-60 minutes and provisions extra nodes, so an unfiltered
`make test` against an HCP cluster will pick it up unless you scope it:

```bash
# Only the autoscaling spec (dedicated CI job runs exactly this filter)
LABEL_FILTER="Feature:Autoscaling" make test

# Everything except autoscaling
LABEL_FILTER="!Feature:Autoscaling" make test
```

The autoscaling spec validates the cluster's **default node pool**, so the
cluster must be provisioned with autoscaling enabled on it (the dedicated CI
job sets `ENABLE_AUTOSCALING=true`); against any other cluster the spec
skips. To provision such a cluster locally:

```bash
ENABLE_AUTOSCALING=true MIN_REPLICAS=2 MAX_REPLICAS=4 ./scripts/provision-e2e-cluster.sh
```
```

## Adding Management Cluster Access

Some tests (HCP namespace health, HostedCluster CR, managed operators) need access to the management cluster. This requires backplane.

### Step 1: Find the management cluster

```bash
# Find MCs for a region/sector
ocm get /api/osd_fleet_mgmt/v1/management_clusters \
  --parameter search="status='ready' AND region='us-west-2' AND sector='main'" \
  | jq -r '.items[] | .name + "\t" + .cluster_management_reference.cluster_id'
```

### Step 2: Login via backplane and save kubeconfig

```bash
# Login to the HC's MC (--manager flag)
ocm backplane login <cluster-id> --manager

# Copy the kubeconfig to a temporary location
cp ~/.kube/config /tmp/mc-kubeconfig.yaml
```

### Step 3: Run tests with MC access

```bash
# Export the MC kubeconfig path
export MC_KUBECONFIG=/tmp/mc-kubeconfig.yaml
export MANAGEMENT_CLUSTER_ID=<mc-cluster-id>

# Run with MC access (tests will now access MC)
OCM_TOKEN=$(ocm token) OCM_ENV=staging CLUSTER_ID=<cluster-id> make test
```

The tests will automatically discover the HCP namespace by querying the HostedCluster CR on the MC. No manual namespace configuration is needed.

## Adding AWS Access

CloudTrail IAM validation and EBS tag tests need AWS credentials for the cluster's AWS account.

### Option 1: Backplane cloud credentials

```bash
# Get AWS creds via backplane
ocm backplane cloud credentials <cluster-id>

# Export them
export AWS_ACCESS_KEY_ID=<from output>
export AWS_SECRET_ACCESS_KEY=<from output>
export AWS_SESSION_TOKEN=<from output>
export HTTPS_PROXY=http://squid.corp.redhat.com:3128

# Run with AWS access
OCM_TOKEN=$(ocm token) OCM_ENV=staging CLUSTER_ID=<id> make test
```

### Option 2: Direct AWS credentials

If you have direct access to the AWS account:

```bash
export AWS_ACCESS_KEY_ID=<key>
export AWS_SECRET_ACCESS_KEY=<secret>
export AWS_DEFAULT_REGION=us-west-2
```

## Finding Test Clusters by Sector

```bash
# List all sectors and their MCs
ocm get /api/osd_fleet_mgmt/v1/management_clusters \
  --parameter search="status='ready'" \
  | jq -r '.items[] | .name + "\t" + .region + "\t" + .sector' \
  | sort -k3

# Find HCP clusters in a specific sector's region
ocm list clusters --parameter search="product.id='rosa' AND hypershift.enabled='true' AND state='ready' AND region.id='us-west-2'" \
  --columns id,name,version.raw_id
```

## Example: Full Test Run

```bash
# Login to staging
ocm login --use-auth-code --url stage

# Pick a cluster
export CLUSTER_ID=2ou98sjcil73402c0uvols2il81dftiv  # ra-auto
export OCM_TOKEN=$(ocm token)
export OCM_ENV=staging

# Run all tests (MC/AWS tests will skip)
make test

# Run only data plane tests
LABEL_FILTER="Area:DataPlane" make test

# Build the test binary
make build

# Run directly with ginkgo flags
./test/e2e/e2e.test --ginkgo.label-filter="Area:DataPlane" --ginkgo.v
```

## What to Expect

### Tests that run on all topologies (HCP + Classic)

| Test | Requires | Skips Without |
|------|----------|---------------|
| Workload Deployment | CLUSTER_ID, OCM_TOKEN | CLUSTER_ID |
| Storage PVC | CLUSTER_ID, OCM_TOKEN | CLUSTER_ID |
| ClusterOperators | CLUSTER_ID, OCM_TOKEN | CLUSTER_ID |
| Networking (DNS, connectivity) | CLUSTER_ID, OCM_TOKEN | CLUSTER_ID |
| RBAC, Ingress, Log Forwarding | CLUSTER_ID, OCM_TOKEN | CLUSTER_ID |
| KMS, PrivateLink | CLUSTER_ID, OCM_TOKEN | Skips if not configured |
| IAM Validation (CloudTrail) | AWS creds | AWS creds |
| Infrastructure Tags (EBS) | AWS creds | AWS creds |
| OCM API Health | OCM_TOKEN | - |
| Cluster Service Health | CLUSTER_ID, OCM_TOKEN | CLUSTER_ID |

### HCP-only tests

| Test | Requires | Skips Without |
|------|----------|---------------|
| HCP Namespace Health | MC_KUBECONFIG or MANAGEMENT_CLUSTER_ID | MC access |
| HostedCluster CR | MC_KUBECONFIG or MANAGEMENT_CLUSTER_ID | MC access |
| NodePool CR | MC_KUBECONFIG or MANAGEMENT_CLUSTER_ID | MC access |
| RMO RouteMonitors | MC_KUBECONFIG or MANAGEMENT_CLUSTER_ID | MC access |
| AVO VpcEndpoints | MC_KUBECONFIG or MANAGEMENT_CLUSTER_ID | MC access |
| Audit Webhook | MC_KUBECONFIG or MANAGEMENT_CLUSTER_ID | MC access |
| SC Health (ACM, Hive, MCE) | SERVICE_CLUSTER_ID | SC access |
| OSDFM Health | OCM_TOKEN with OSDFM access | 403 Forbidden |
| NodePool Upgrade | CLUSTER_ID, UPGRADE_TARGET_VERSION | Version not set |
| HCP Lifecycle (Full) | Full AWS infra + OIDC config | CLUSTER_ID (uses existing) |
| External Auth Provider | CLUSTER_ID with external auth enabled | External auth not enabled |
| Control-Plane Log Forwarding | FEATURE_LOG_FORWARDING, LOG_FORWARDER_LOG_GROUP + AWS creds (delivery), SPLUNK_* (SRE spec) | No log forwarder / no destination creds |

### Classic-only tests

| Test | Requires | Skips Without |
|------|----------|---------------|
| MachinePool List/Verify | CLUSTER_ID (Classic topology) | Non-Classic cluster |
| Classic Upgrade | CLUSTER_ID, UPGRADE_TARGET_VERSION | Version not set |
| Classic Lifecycle (Full) | Full AWS infra (no OIDC needed) | CLUSTER_ID (uses existing) |

## Scripts Reference

| Script | Purpose |
|--------|---------|
| `scripts/provision-e2e-cluster.sh` | Create VPC, account roles, OIDC config, and ROSA HCP cluster (`EXTERNAL_AUTH_ENABLED=true` for external auth) |
| `scripts/create-external-auth-provider.sh` | Add an external auth provider to an external-auth-enabled cluster |
| `scripts/create-log-forwarder.sh` | Configure control-plane log forwarding: CloudWatch log group + `CustomerLogDistribution-*` role + `rosa create log-forwarder` (all supported log groups by default) |
| `scripts/deprovision-e2e-cluster.sh` | Delete cluster, operator roles, OIDC provider, and VPC (plus the OIDC config, KMS key, log forwarder and its destination when the setup scripts created them) |
| `scripts/run-e2e.sh` | Run tests (works both locally and in Prow CI) |

## Known Issues

- **AWS credential validation**: The AWS SDK loads credentials lazily. `InitAWSClients` uses eager `Retrieve()` to fail fast and skip when creds are unavailable.
- **HCP regions**: Not all regions support HCP in staging. us-east-2 and us-west-2 are reliable choices.
- **Classic provisioning time**: Classic STS clusters take longer to provision (~30-45 min) compared to HCP (~15 min). The lifecycle test uses a 60-minute timeout.
- **Topology detection**: If `CLUSTER_TOPOLOGY` is not set, the framework queries the OCM API to detect topology. This adds one API call per test context creation. Set `CLUSTER_TOPOLOGY` explicitly to avoid this overhead.
