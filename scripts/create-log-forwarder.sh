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
# and then enables the forwarder on the cluster with `groups: ["api"]`.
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

ENV_FILE="${SHARED_DIR:-/tmp}/rosa-e2e-cluster.env"
if [[ -f "${ENV_FILE}" ]]; then
  source "${ENV_FILE}"
fi

CLUSTER_ID="${CLUSTER_ID:-}"
CLUSTER_NAME="${CLUSTER_NAME:-}"
REGION="${REGION:-${AWS_REGION:-us-east-2}}"

# The staging central log distribution role (Red Hat staging account 319165777666,
# alias 319165777666-hcp-log). Production uses account 859037107838 — see the header.
CENTRAL_LOG_DISTRIBUTION_ROLE_ARN="${CENTRAL_LOG_DISTRIBUTION_ROLE_ARN:-arn:aws:iam::319165777666:role/ROSA-CentralLogDistributionRole-64e32671}"

# Destination names: the role MUST carry the CustomerLogDistribution- prefix (enforced by OCM).
LOG_FORWARDER_LOG_GROUP="${LOG_FORWARDER_LOG_GROUP:-rosa-e2e-cplogs-${CLUSTER_NAME:-${CLUSTER_ID:-cluster}}}"
LOG_FORWARDER_ROLE_NAME="${LOG_FORWARDER_ROLE_NAME:-CustomerLogDistribution-${CLUSTER_NAME:-${CLUSTER_ID:-cluster}}}"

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

echo ""
echo "=== Configuring control-plane log forwarding ==="
echo "Cluster:          ${CLUSTER_NAME:-${CLUSTER_ID}}"
echo "Region:           ${REGION}"
echo "Log group:        ${LOG_FORWARDER_LOG_GROUP}"
echo "IAM role:         ${LOG_FORWARDER_ROLE_NAME}"
echo "Central role:     ${CENTRAL_LOG_DISTRIBUTION_ROLE_ARN}"
echo ""

# --- CloudWatch log group -------------------------------------------------------------
if aws logs describe-log-groups --region "${REGION}" \
  --log-group-name-prefix "${LOG_FORWARDER_LOG_GROUP}" \
  --query "logGroups[?logGroupName=='${LOG_FORWARDER_LOG_GROUP}']" \
  --output text | grep -q "${LOG_FORWARDER_LOG_GROUP}"; then
  echo "--- Log group ${LOG_FORWARDER_LOG_GROUP} already exists ---"
else
  echo "--- Creating log group ${LOG_FORWARDER_LOG_GROUP} ---"
  aws logs create-log-group --region "${REGION}" --log-group-name "${LOG_FORWARDER_LOG_GROUP}"
fi

# --- CustomerLogDistribution IAM role ------------------------------------------------
# Trust policy from the product documentation: the managed forwarder assumes this role
# from the Red Hat central log distribution role.
if aws iam get-role --role-name "${LOG_FORWARDER_ROLE_NAME}" &>/dev/null; then
  echo "--- IAM role ${LOG_FORWARDER_ROLE_NAME} already exists ---"
else
  echo "--- Creating IAM role ${LOG_FORWARDER_ROLE_NAME} ---"
  TRUST_POLICY=$(mktemp)
  cat >"${TRUST_POLICY}" <<EOF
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
  aws iam create-role \
    --role-name "${LOG_FORWARDER_ROLE_NAME}" \
    --assume-role-policy-document "file://${TRUST_POLICY}"
  rm -f "${TRUST_POLICY}"
fi

echo "--- Attaching CloudWatch write policy to ${LOG_FORWARDER_ROLE_NAME} ---"
CW_POLICY=$(mktemp)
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
rm -f "${CW_POLICY}"

# --- Log forwarder -------------------------------------------------------------------
CLUSTER_REF="${CLUSTER_ID:-${CLUSTER_NAME}}"
EXISTING_FORWARDERS=$(rosa list log-forwarder -c "${CLUSTER_REF}" -o json 2>/dev/null | jq 'length' || echo 0)
if [[ "${EXISTING_FORWARDERS}" != "0" ]]; then
  echo "--- A log forwarder already exists on the cluster ---"
else
  echo "--- Creating log forwarder (groups: [\"api\"]) ---"
  FWD_CONFIG=$(mktemp)
  cat >"${FWD_CONFIG}" <<EOF
cloudwatch:
  cloudwatch_log_role_arn: "${ROLE_ARN}"
  cloudwatch_log_group_name: "${LOG_FORWARDER_LOG_GROUP}"
  groups: ["api"]
EOF
  rosa create log-forwarder -c "${CLUSTER_REF}" --log-fwd-config "${FWD_CONFIG}"
  rm -f "${FWD_CONFIG}"
fi

echo ""
echo "--- Configured log forwarders ---"
rosa list log-forwarder -c "${CLUSTER_REF}"

# --- Record the env contract for the specs --------------------------------------------
if [[ -f "${ENV_FILE}" ]]; then
  cat >>"${ENV_FILE}" <<EOF
export LOG_FORWARDING_ENABLED=true
export FEATURE_LOG_FORWARDING=true
export LOG_FORWARDER_LOG_GROUP=${LOG_FORWARDER_LOG_GROUP}
export LOG_FORWARDER_ROLE_NAME=${LOG_FORWARDER_ROLE_NAME}
EOF
  echo "Appended FEATURE_LOG_FORWARDING / LOG_FORWARDER_* to ${ENV_FILE}"
fi

echo ""
echo "=== Done ==="
echo "Run the log forwarding specs:"
echo "  source ${ENV_FILE}"
echo "  OCM_TOKEN=\$(ocm token) AWS_REGION=${REGION} LABEL_FILTER=\"Feature:LogForwarding\" make test"
