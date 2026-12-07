#!/bin/bash
# Configure control-plane (audit) log forwarding on a ROSA HCP cluster.
#
# Control-plane log forwarding is a Red Hat-managed forwarder OUTSIDE the cluster, enabled
# post-provision (day-2) via `rosa create log-forwarder`. It ships to a customer-owned
# CloudWatch log group; audit records are carried by the "api" log group (kube-apiserver,
# openshift-apiserver, openshift-oauth-apiserver, oauth-openshift, audit-webhook, ...).
# This is NOT ClusterLogForwarder on the guest cluster (workload logs only).
#
# The script creates, in the AWS account of your current credentials:
#   - a CloudWatch log group
#   - an IAM role named CustomerLogDistribution-* that trusts the Red Hat central log
#     distribution role (staging by default; override for other environments), with the
#     CloudWatch write policy from the product documentation attached
# and then enables the forwarder on the cluster with the control-plane log groups whose
# applications run on rosa-CLI-provisioned clusters by default (api, authentication,
# controller manager, scheduler — override with LOG_FORWARDER_GROUPS).
#
# The existing forwarder configuration is validated BEFORE any resource is created, so a
# mismatched destination or group selection aborts without leaving new resources behind.
# Re-running the script is safe: existing resources are reused. Ownership of created
# resources (and the created forwarder's ID) is persisted to the cluster env file as soon
# as each resource is created, so deprovisioning deletes exactly what setup created even
# when a later step aborts.
#
# Prerequisites:
#   - rosa CLI installed, OCM logged in: ocm login --use-auth-code --url stage
#   - AWS credentials exported for the account that owns the destination
#     (see docs/local-testing.md "Adding AWS Access")
#
# Usage:
#   source /tmp/rosa-e2e-cluster.env
#   ./scripts/create-log-forwarder.sh
#
#   # Custom destination names or central role (e.g. production):
#   LOG_FORWARDER_LOG_GROUP=my-group LOG_FORWARDER_ROLE_NAME=CustomerLogDistribution-my \
#   CENTRAL_LOG_DISTRIBUTION_ROLE_ARN=arn:aws:iam::859037107838:role/ROSA-CentralLogDistributionRole-241c1a86 \
#     ./scripts/create-log-forwarder.sh

set -euo pipefail

# Remove temporary policy/config files on any exit, including failures. The helper sets
# TEMP_PATH in the parent shell: command substitution would run it in a subshell and
# lose the TEMP_FILES registration.
TEMP_FILES=()
cleanup_temp_files() {
  if ((${#TEMP_FILES[@]} > 0)); then rm -f -- "${TEMP_FILES[@]}"; fi
}
trap cleanup_temp_files EXIT
TEMP_PATH=""
new_temp_file() {
  TEMP_PATH=$(mktemp)
  TEMP_FILES+=("${TEMP_PATH}")
}

ENV_FILE="${SHARED_DIR:-/tmp}/rosa-e2e-cluster.env"
if [[ -f "${ENV_FILE}" ]]; then
  source "${ENV_FILE}"
fi

# ensure_env_file creates the cluster env file with the cluster basics when it does not
# exist (e.g. CLUSTER_ID supplied directly): the specs and deprovisioning both read it.
ensure_env_file() {
  if [[ ! -f "${ENV_FILE}" ]]; then
    mkdir -p "$(dirname "${ENV_FILE}")"
    cat >"${ENV_FILE}" <<EOF
export CLUSTER_ID=${CLUSTER_ID}
export CLUSTER_NAME=${CLUSTER_NAME}
export OCM_ENV=${OCM_ENV:-staging}
export REGION=${REGION}
EOF
    echo "Created ${ENV_FILE}"
  fi
}

# persist_env_var upserts a single export line in the env file immediately. Ownership
# records are written this way the moment a resource is created, so a later abort
# (failed policy attach, failed forwarder creation, mismatch error) cannot leak an
# unrecorded resource.
persist_env_var() {
  local name="$1" value="$2"
  ensure_env_file
  grep -v "^export ${name}=" "${ENV_FILE}" >"${ENV_FILE}.tmp" || true
  mv "${ENV_FILE}.tmp" "${ENV_FILE}"
  echo "export ${name}=${value}" >>"${ENV_FILE}"
}

CLUSTER_ID="${CLUSTER_ID:-}"
CLUSTER_NAME="${CLUSTER_NAME:-}"
REGION="${REGION:-${AWS_REGION:-us-east-2}}"

# The staging central log distribution role (Red Hat staging account 319165777666,
# alias 319165777666-hcp-log). Production uses account 859037107838 — see the header.
CENTRAL_LOG_DISTRIBUTION_ROLE_ARN="${CENTRAL_LOG_DISTRIBUTION_ROLE_ARN:-arn:aws:iam::319165777666:role/ROSA-CentralLogDistributionRole-64e32671}"

# Destination names: the role MUST carry the CustomerLogDistribution- prefix (enforced by OCM).
LOG_FORWARDER_LOG_GROUP="${LOG_FORWARDER_LOG_GROUP:-rosa-e2e-cplogs-${CLUSTER_NAME:-${CLUSTER_ID:-cluster}}}"
LOG_FORWARDER_ROLE_NAME="${LOG_FORWARDER_ROLE_NAME:-CustomerLogDistribution-${CLUSTER_NAME:-${CLUSTER_ID:-cluster}}}"

# Control-plane log groups to forward (comma-separated). Defaults to every
# group whose applications run on rosa-CLI-provisioned HCP clusters, so the
# specs can validate each forwarded type, not just the audit-bearing "api"
# group. The "autoscaling" group (karpenter, karpenter-operator) is excluded:
# its workloads only run on karpenter-provisioned control planes, and the rosa
# CLI has no option to provision those — add it back via this variable once
# such clusters exist.
LOG_FORWARDER_GROUPS="${LOG_FORWARDER_GROUPS:-api,authentication,controller manager,scheduler}"

# Ownership of the destination resources, recorded for deprovisioning: a resource this
# run found already existing is reused but not recorded as created, so deprovisioning
# leaves it (and its logs) alone. Ownership is seeded from the values a previous run of
# this script recorded in the env file (sourced above), so reruns do not lose it.
LOG_GROUP_CREATED="${LOG_FORWARDER_LOG_GROUP_CREATED:-false}"
ROLE_CREATED="${LOG_FORWARDER_ROLE_CREATED:-false}"
FORWARDER_CREATED="${LOG_FORWARDER_CREATED:-false}"
LOG_FORWARDER_ID="${LOG_FORWARDER_ID:-}"

if [[ -z "${CLUSTER_ID}" && -z "${CLUSTER_NAME}" ]]; then
  echo "ERROR: Set CLUSTER_ID (or CLUSTER_NAME) or source the cluster env file (${ENV_FILE})."
  exit 1
fi

echo "--- Checking prerequisites ---"
if ! ocm whoami &>/dev/null; then
  echo "ERROR: OCM not logged in. Run: ocm login --use-auth-code --url stage"
  exit 1
fi
if ! aws sts get-caller-identity &>/dev/null; then
  echo "ERROR: No AWS credentials. Export them for the account that owns the destination"
  echo "(see docs/local-testing.md \"Adding AWS Access\")."
  exit 1
fi
AWS_ACCOUNT_ID=$(aws sts get-caller-identity --query Account --output text)
LOG_GROUP_ARN="arn:aws:logs:${REGION}:${AWS_ACCOUNT_ID}:log-group:${LOG_FORWARDER_LOG_GROUP}"
ROLE_ARN="arn:aws:iam::${AWS_ACCOUNT_ID}:role/${LOG_FORWARDER_ROLE_NAME}"
CLUSTER_REF="${CLUSTER_ID:-${CLUSTER_NAME}}"

echo ""
echo "=== Configuring control-plane log forwarding ==="
echo "Cluster:          ${CLUSTER_NAME:-${CLUSTER_ID}}"
echo "Region:           ${REGION}"
echo "Log group:        ${LOG_FORWARDER_LOG_GROUP}"
echo "IAM role:         ${LOG_FORWARDER_ROLE_NAME}"
echo "Groups:           ${LOG_FORWARDER_GROUPS}"
echo "Central role:     ${CENTRAL_LOG_DISTRIBUTION_ROLE_ARN}"
echo ""

# --- Validate the existing forwarder BEFORE creating any resource ---------------------
# A forwarder targeting a different destination would leave the marker specs searching
# a log group nothing is written to, and one selecting different groups would leave the
# per-group specs validating nothing — refuse both before anything is created, so an
# abort cannot leave new, unrecorded resources behind.
normalize_groups() { jq -Rrn --arg groups "$1" \
  '$groups | split(",") | map(gsub("^ +| +$";"") | ascii_downcase | gsub("[ _-]";"")) | sort | join(",")'; }

EXISTING_FORWARDERS=$(rosa list log-forwarders -c "${CLUSTER_REF}" -o json 2>/dev/null || echo '[]')
MATCHING_FORWARDERS=$(jq --arg group "${LOG_FORWARDER_LOG_GROUP}" \
  '[.[] | select((.cloudwatch.log_group_name // "") == $group)] | length' <<<"${EXISTING_FORWARDERS}")
if [[ "${MATCHING_FORWARDERS}" -gt 0 ]]; then
  EXISTING_GROUPS=$(jq -r --arg group "${LOG_FORWARDER_LOG_GROUP}" \
    '[.[] | select((.cloudwatch.log_group_name // "") == $group)][0].groups // [] |
     map(.id | ascii_downcase | gsub("[ _-]";"")) | sort | join(",")' <<<"${EXISTING_FORWARDERS}")
  REQUESTED_GROUPS=$(normalize_groups "${LOG_FORWARDER_GROUPS}")
  if [[ "${EXISTING_GROUPS}" != "${REQUESTED_GROUPS}" ]]; then
    echo "ERROR: the existing log forwarder targeting ${LOG_FORWARDER_LOG_GROUP} selects different groups"
    echo "  existing: ${EXISTING_GROUPS}"
    echo "  requested: ${REQUESTED_GROUPS}"
    echo "Delete it (rosa delete log-forwarders -c ${CLUSTER_REF} <id>) or set LOG_FORWARDER_GROUPS to match."
    exit 1
  fi
  echo "--- A log forwarder targeting ${LOG_FORWARDER_LOG_GROUP} already exists (reusing) ---"
  if [[ "${FORWARDER_CREATED}" == "true" && -z "${LOG_FORWARDER_ID}" ]]; then
    # Backfill the ID for forwarders created before per-ID recording existed, so
    # deprovisioning deletes exactly this forwarder.
    LOG_FORWARDER_ID=$(jq -r --arg group "${LOG_FORWARDER_LOG_GROUP}" \
      '[.[] | select((.cloudwatch.log_group_name // "") == $group)][0].id // empty' <<<"${EXISTING_FORWARDERS}")
    persist_env_var LOG_FORWARDER_ID "${LOG_FORWARDER_ID}"
  fi
elif [[ "$(jq 'length' <<<"${EXISTING_FORWARDERS}")" -gt 0 ]]; then
  echo "ERROR: the cluster already has a log forwarder targeting a different destination:"
  jq -r '.[] | "  \(.id) -> \(.cloudwatch.log_group_name // "<none>")"' <<<"${EXISTING_FORWARDERS}"
  echo "Delete it (rosa delete log-forwarders -c ${CLUSTER_REF} <id>) or set"
  echo "LOG_FORWARDER_LOG_GROUP to the existing destination."
  exit 1
fi

# --- CloudWatch log group -------------------------------------------------------------
if aws logs describe-log-groups --region "${REGION}" \
  --log-group-name-prefix "${LOG_FORWARDER_LOG_GROUP}" \
  --query "logGroups[?logGroupName=='${LOG_FORWARDER_LOG_GROUP}']" \
  --output text | grep -q "${LOG_FORWARDER_LOG_GROUP}"; then
  echo "--- Log group ${LOG_FORWARDER_LOG_GROUP} already exists (reusing) ---"
else
  echo "--- Creating log group ${LOG_FORWARDER_LOG_GROUP} ---"
  aws logs create-log-group --region "${REGION}" --log-group-name "${LOG_FORWARDER_LOG_GROUP}"
  LOG_GROUP_CREATED=true
  persist_env_var LOG_FORWARDER_LOG_GROUP_CREATED true
fi

# --- CustomerLogDistribution IAM role ------------------------------------------------
# Trust policy from the product documentation: the managed forwarder assumes this role
# from the Red Hat central log distribution role. A reused role is checked against the
# requested principal and re-trusted when it differs (mirroring the write policy, which
# is also re-applied unconditionally on reuse).
render_trust_policy() {
  cat <<EOF
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Effect": "Allow",
      "Principal": {
        "AWS": "${CENTRAL_LOG_DISTRIBUTION_ROLE_ARN}"
      },
      "Action": "sts:AssumeRole"
    }
  ]
}
EOF
}

if aws iam get-role --role-name "${LOG_FORWARDER_ROLE_NAME}" &>/dev/null; then
  echo "--- IAM role ${LOG_FORWARDER_ROLE_NAME} already exists (reusing) ---"
  TRUST_DOC=$(aws iam get-role --role-name "${LOG_FORWARDER_ROLE_NAME}" \
    --query 'Role.AssumeRolePolicyDocument' --output json)
  TRUSTED_PRINCIPALS=$(jq -r '[.Statement[].Principal.AWS | if type == "array" then .[] else . end] | join(",")' \
    <<<"${TRUST_DOC}")
  if [[ "${TRUSTED_PRINCIPALS}" != *"${CENTRAL_LOG_DISTRIBUTION_ROLE_ARN}"* ]]; then
    echo "--- Re-trusting ${LOG_FORWARDER_ROLE_NAME} with ${CENTRAL_LOG_DISTRIBUTION_ROLE_ARN} ---"
    echo "  previous principals: ${TRUSTED_PRINCIPALS:-<none>}"
    new_temp_file
    TRUST_POLICY="${TEMP_PATH}"
    render_trust_policy >"${TRUST_POLICY}"
    aws iam update-assume-role-policy \
      --role-name "${LOG_FORWARDER_ROLE_NAME}" \
      --policy-document "file://${TRUST_POLICY}"
  fi
else
  echo "--- Creating IAM role ${LOG_FORWARDER_ROLE_NAME} ---"
  new_temp_file
  TRUST_POLICY="${TEMP_PATH}"
  render_trust_policy >"${TRUST_POLICY}"
  aws iam create-role \
    --role-name "${LOG_FORWARDER_ROLE_NAME}" \
    --assume-role-policy-document "file://${TRUST_POLICY}"
  ROLE_CREATED=true
  persist_env_var LOG_FORWARDER_ROLE_CREATED true
fi

echo "--- Attaching CloudWatch write policy to ${LOG_FORWARDER_ROLE_NAME} ---"
new_temp_file
CW_POLICY="${TEMP_PATH}"
cat >"${CW_POLICY}" <<EOF
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Sid": "CreatePutLogs",
      "Effect": "Allow",
      "Action": [
        "logs:CreateLogStream",
        "logs:PutLogEvents"
      ],
      "Resource": "${LOG_GROUP_ARN}:*"
    },
    {
      "Sid": "DescribeLogs",
      "Effect": "Allow",
      "Action": [
        "logs:DescribeLogGroups",
        "logs:DescribeLogStreams"
      ],
      "Resource": "*"
    }
  ]
}
EOF
aws iam put-role-policy \
  --role-name "${LOG_FORWARDER_ROLE_NAME}" \
  --policy-name Allow-CloudWatch-Writes \
  --policy-document "file://${CW_POLICY}"

# --- Log forwarder -------------------------------------------------------------------
if [[ "${MATCHING_FORWARDERS}" -gt 0 ]]; then
  : # validated and reused above
else
  echo "--- Creating log forwarder (groups: ${LOG_FORWARDER_GROUPS}) ---"
  # Render the comma-separated group list as a YAML block sequence nested in
  # the cloudwatch mapping (the rosa CLI's parser rejects flow sequences
  # ([a, b]) for this field, and groups/applications live under the
  # destination, not at the top level).
  GROUPS_YAML=$(jq -Rrn --arg groups "${LOG_FORWARDER_GROUPS}" \
    '($groups | split(",") | map(gsub("^ +| +$"; ""))) | map("    - \"" + . + "\"") | join("\n")')
  new_temp_file
  FWD_CONFIG="${TEMP_PATH}"
  cat >"${FWD_CONFIG}" <<EOF
cloudwatch:
  cloudwatch_log_role_arn: "${ROLE_ARN}"
  cloudwatch_log_group_name: "${LOG_FORWARDER_LOG_GROUP}"
  groups:
${GROUPS_YAML}
EOF
  rosa create log-forwarder -c "${CLUSTER_REF}" --log-fwd-config "${FWD_CONFIG}"
  FORWARDER_CREATED=true
  # Persist the created forwarder's ID immediately: deprovisioning deletes
  # exactly this ID, never a replacement created after setup.
  LOG_FORWARDER_ID=$(rosa list log-forwarders -c "${CLUSTER_REF}" -o json \
    | jq -r --arg group "${LOG_FORWARDER_LOG_GROUP}" \
      '[.[] | select((.cloudwatch.log_group_name // "") == $group)][0].id // empty')
  persist_env_var LOG_FORWARDER_CREATED true
  persist_env_var LOG_FORWARDER_ID "${LOG_FORWARDER_ID}"
fi

echo ""
echo "--- Configured log forwarders ---"
rosa list log-forwarders -c "${CLUSTER_REF}"

# --- Record the env contract for the specs --------------------------------------------
persist_env_var LOG_FORWARDING_ENABLED true
persist_env_var FEATURE_LOG_FORWARDING true
persist_env_var LOG_FORWARDER_LOG_GROUP "${LOG_FORWARDER_LOG_GROUP}"
persist_env_var LOG_FORWARDER_ROLE_NAME "${LOG_FORWARDER_ROLE_NAME}"
persist_env_var LOG_FORWARDER_REGION "${REGION}"
persist_env_var LOG_FORWARDER_LOG_GROUP_CREATED "${LOG_GROUP_CREATED}"
persist_env_var LOG_FORWARDER_ROLE_CREATED "${ROLE_CREATED}"
persist_env_var LOG_FORWARDER_CREATED "${FORWARDER_CREATED}"
if [[ -n "${LOG_FORWARDER_ID}" ]]; then
  persist_env_var LOG_FORWARDER_ID "${LOG_FORWARDER_ID}"
fi
echo "Recorded FEATURE_LOG_FORWARDING / LOG_FORWARDER_* in ${ENV_FILE}"

echo ""
echo "=== Done ==="
echo "Run the log forwarding specs:"
echo "  source ${ENV_FILE}"
echo "  OCM_TOKEN=\$(ocm token) AWS_REGION=${REGION} LABEL_FILTER=\"Feature:LogForwarding\" make test"
