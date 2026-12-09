#!/bin/bash
# Deprovision a ROSA HCP e2e test cluster and clean up AWS resources.
#
# Usage:
#   source /tmp/rosa-e2e-cluster.env
#   ./scripts/deprovision-e2e-cluster.sh

set -euo pipefail

ENV_FILE="${SHARED_DIR:-/tmp}/rosa-e2e-cluster.env"
if [[ -f "${ENV_FILE}" ]]; then
  source "${ENV_FILE}"
fi

CLUSTER_NAME="${CLUSTER_NAME:-}"
CLUSTER_ID="${CLUSTER_ID:-}"
VPC_ID="${VPC_ID:-}"
VPC_STACK_NAME="${VPC_STACK_NAME:-}"
REGION="${REGION:-${AWS_REGION:-us-east-2}}"
OIDC_CONFIG_ID="${OIDC_CONFIG_ID:-}"

if [[ -z "${CLUSTER_NAME}" && -z "${CLUSTER_ID}" ]]; then
  echo "ERROR: Set CLUSTER_NAME or CLUSTER_ID, or source the cluster env file."
  exit 1
fi

echo "=== ROSA E2E Cluster Deprovisioning ==="
echo "Cluster: ${CLUSTER_NAME:-${CLUSTER_ID}}"

# Resolve the operator role prefix before deleting the cluster: once the OCM
# record is gone, `rosa delete operator-roles -c <id>` no longer finds the roles.
# Operator role names follow <cluster-name>-<random4>-<namespace>-<operator>.
OPERATOR_ROLE_PREFIX="${OPERATOR_ROLE_PREFIX:-}"
if [[ -z "${OPERATOR_ROLE_PREFIX}" && -n "${CLUSTER_NAME:-${CLUSTER_ID}}" ]]; then
  CLUSTER_DESC=$(rosa describe cluster -c "${CLUSTER_NAME:-${CLUSTER_ID}}" -o json 2>/dev/null || true)
  if [[ -n "${CLUSTER_DESC}" ]]; then
    FIRST_OPERATOR_ROLE=$(jq -r '[.aws.sts.operator_iam_roles[].role_arn][0] // empty' <<<"${CLUSTER_DESC}" | sed 's|.*/||')
    NAME_FROM_DESC=$(jq -r '.name // empty' <<<"${CLUSTER_DESC}")
    if [[ -n "${FIRST_OPERATOR_ROLE}" && -n "${NAME_FROM_DESC}" ]]; then
      OPERATOR_ROLE_PREFIX=$(sed "s/^${NAME_FROM_DESC}-\([^-]*\)-.*/${NAME_FROM_DESC}-\1-/" <<<"${FIRST_OPERATOR_ROLE}")
      # If the role name did not match the expected pattern, do not guess.
      [[ "${OPERATOR_ROLE_PREFIX}" == "${FIRST_OPERATOR_ROLE}" ]] && OPERATOR_ROLE_PREFIX=""
    fi
  fi
fi
if [[ -n "${OPERATOR_ROLE_PREFIX}" ]]; then
  echo "Operator role prefix: ${OPERATOR_ROLE_PREFIX}"
fi

# Step 0: Delete the control-plane log forwarder while the cluster still exists (the
# forwarder is cluster-scoped OCM config; `rosa delete log-forwarder` cannot find it
# after cluster deletion), then remove the destination resources created by
# scripts/create-log-forwarder.sh. Only resources the setup script CREATED are deleted:
# reused destinations (and their existing logs) are preserved, per the ownership flags
# the setup script records in the cluster env file. When the setup-created forwarder's
# ID was recorded, exactly that ID is deleted — never a replacement created after
# setup. Any cleanup failure sets LOG_FORWARDING_CLEANUP_INCOMPLETE so the env file
# (which holds the names, region and ownership needed for a retry) is kept at the end.
LOG_FORWARDING_CLEANUP_INCOMPLETE=false
LOG_FORWARDING_ENABLED="${LOG_FORWARDING_ENABLED:-false}"
if [[ "${LOG_FORWARDING_ENABLED}" == "true" ]]; then
  LOG_FORWARDER_LOG_GROUP="${LOG_FORWARDER_LOG_GROUP:-}"
  LOG_FORWARDER_ROLE_NAME="${LOG_FORWARDER_ROLE_NAME:-}"
  # The region setup created the destination in, recorded by the setup script; falls
  # back to the same REGION/AWS_REGION resolution setup uses (REGION is preserved from
  # the environment, not overwritten).
  LOG_FORWARDER_REGION="${LOG_FORWARDER_REGION:-${REGION:-${AWS_REGION:-us-east-2}}}"
  LOG_FORWARDER_CREATED="${LOG_FORWARDER_CREATED:-false}"
  LOG_FORWARDER_ID="${LOG_FORWARDER_ID:-}"
  LOG_FORWARDER_LOG_GROUP_CREATED="${LOG_FORWARDER_LOG_GROUP_CREATED:-false}"
  LOG_FORWARDER_ROLE_CREATED="${LOG_FORWARDER_ROLE_CREATED:-false}"

  echo ""
  echo "--- Cleaning up control-plane log forwarding ---"
  if [[ "${LOG_FORWARDER_CREATED}" == "true" ]]; then
    CLUSTER_REF="${CLUSTER_NAME:-${CLUSTER_ID}}"
    if [[ -n "${LOG_FORWARDER_ID}" ]]; then
      echo "Deleting log forwarder ${LOG_FORWARDER_ID}"
      if ! rosa delete log-forwarder -c "${CLUSTER_REF}" "${LOG_FORWARDER_ID}" --yes; then
        echo "WARNING: failed to delete log forwarder ${LOG_FORWARDER_ID}; remove it manually if it persists after cluster deletion"
        LOG_FORWARDING_CLEANUP_INCOMPLETE=true
      fi
    else
      # Env file predates per-forwarder IDs: fall back to listing, which cannot
      # distinguish a replacement forwarder from the one setup created.
      echo "WARNING: no setup-created forwarder ID recorded; deleting every listed forwarder"
      if ! FWD_LIST=$(rosa list log-forwarders -c "${CLUSTER_REF}" -o json 2>&1); then
        echo "WARNING: failed to list log forwarders: ${FWD_LIST}"
        LOG_FORWARDING_CLEANUP_INCOMPLETE=true
      else
        for FWD_ID in $(jq -r '.[].id' 2>/dev/null <<<"${FWD_LIST}"); do
          echo "Deleting log forwarder ${FWD_ID}"
          if ! rosa delete log-forwarder -c "${CLUSTER_REF}" "${FWD_ID}" --yes; then
            echo "WARNING: failed to delete log forwarder ${FWD_ID}; remove it manually if it persists after cluster deletion"
            LOG_FORWARDING_CLEANUP_INCOMPLETE=true
          fi
        done
      fi
    fi
  else
    echo "Keeping pre-existing log forwarders (not created by the setup script); the cluster-scoped configuration is removed with the cluster"
  fi
  if [[ "${LOG_FORWARDER_ROLE_CREATED}" == "true" && -n "${LOG_FORWARDER_ROLE_NAME}" ]]; then
    echo "--- Deleting IAM role ${LOG_FORWARDER_ROLE_NAME} ---"
    if ! OUT=$(aws iam delete-role-policy --role-name "${LOG_FORWARDER_ROLE_NAME}" \
      --policy-name Allow-CloudWatch-Writes 2>&1); then
      if ! grep -qE "NoSuchEntity" <<<"${OUT}"; then
        echo "WARNING: failed to detach policy from IAM role ${LOG_FORWARDER_ROLE_NAME}: ${OUT}"
        LOG_FORWARDING_CLEANUP_INCOMPLETE=true
      fi
    fi
    if ! OUT=$(aws iam delete-role --role-name "${LOG_FORWARDER_ROLE_NAME}" 2>&1); then
      if ! grep -qE "NoSuchEntity" <<<"${OUT}"; then
        echo "WARNING: failed to delete IAM role ${LOG_FORWARDER_ROLE_NAME}: ${OUT}"
        LOG_FORWARDING_CLEANUP_INCOMPLETE=true
      fi
    fi
  fi
  if [[ "${LOG_FORWARDER_LOG_GROUP_CREATED}" == "true" && -n "${LOG_FORWARDER_LOG_GROUP}" ]]; then
    echo "--- Deleting CloudWatch log group ${LOG_FORWARDER_LOG_GROUP} (region ${LOG_FORWARDER_REGION}) ---"
    if ! OUT=$(aws logs delete-log-group --region "${LOG_FORWARDER_REGION}" \
      --log-group-name "${LOG_FORWARDER_LOG_GROUP}" 2>&1); then
      if ! grep -qE "ResourceNotFoundException" <<<"${OUT}"; then
        echo "WARNING: failed to delete log group ${LOG_FORWARDER_LOG_GROUP} in ${LOG_FORWARDER_REGION}: ${OUT}"
        LOG_FORWARDING_CLEANUP_INCOMPLETE=true
      fi
    fi
  fi
fi

# Step 1: Delete the cluster
echo ""
echo "--- Deleting cluster ---"
rosa delete cluster -c "${CLUSTER_NAME:-${CLUSTER_ID}}" -y

echo "Waiting for cluster deletion..."
rosa logs uninstall -c "${CLUSTER_NAME:-${CLUSTER_ID}}" --watch 2>/dev/null || true

# Step 2: Clean up operator roles and OIDC provider
echo ""
echo "--- Cleaning up operator roles ---"
if [[ -n "${OPERATOR_ROLE_PREFIX}" ]]; then
  rosa delete operator-roles --prefix "${OPERATOR_ROLE_PREFIX}" --mode auto --yes || true
elif [[ -n "${CLUSTER_ID}" ]]; then
  rosa delete operator-roles -c "${CLUSTER_ID}" --mode auto --yes 2>/dev/null || true
fi
if [[ -n "${CLUSTER_ID}" ]]; then
  rosa delete oidc-provider -c "${CLUSTER_ID}" --mode auto --yes 2>/dev/null || true
fi

# Step 3: Delete the zero egress VPC endpoints before the VPC teardown: the
# interface endpoints block subnet and VPC deletion (mirrors the CI cleanup
# step rosa-e2e-hcp-zero-egress-vpc-cleanup)
ZERO_EGRESS_ENABLED="${ZERO_EGRESS_ENABLED:-false}"
if [[ "${ZERO_EGRESS_ENABLED}" == "true" ]]; then
  echo ""
  echo "--- Deleting zero egress VPC endpoints ---"
  if [[ -n "${ZERO_EGRESS_ENDPOINT_IDS:-}" ]]; then
    DELETE_RESULT=$(aws ec2 delete-vpc-endpoints --vpc-endpoint-ids ${ZERO_EGRESS_ENDPOINT_IDS} \
      --region "${REGION}" --output json 2>/dev/null || echo '{"Unsuccessful": []}')
    UNSUCCESSFUL=$(jq '.Unsuccessful | length' <<<"${DELETE_RESULT}" 2>/dev/null || echo 0)
    if [[ "${UNSUCCESSFUL}" != "0" ]]; then
      echo "WARNING: some endpoints were not deleted:"
      jq -r '.Unsuccessful[] | "  \(.ResourceId): \(.Error.Message)"' <<<"${DELETE_RESULT}"
    else
      echo "Deleted:${ZERO_EGRESS_ENDPOINT_IDS}"
    fi
  fi
  if [[ -n "${ZERO_EGRESS_ENDPOINT_SG_ID:-}" ]]; then
    # Endpoint deletion is asynchronous; the endpoints reference the security
    # group until they are gone, so poll for their disappearance before
    # deleting it. A failed lookup is unknown state, not "gone": the security
    # group is deleted only after a successful lookup confirms the endpoints
    # are gone, so the group is never left silently behind.
    endpoints_gone=true
    if [[ -n "${ZERO_EGRESS_ENDPOINT_IDS:-}" ]]; then
      endpoints_gone=false
      REMAINING=""
      for _ in $(seq 1 30); do
        if REMAINING=$(aws ec2 describe-vpc-endpoints --region "${REGION}" \
          --vpc-endpoint-ids ${ZERO_EGRESS_ENDPOINT_IDS} \
          --query 'VpcEndpoints[].VpcEndpointId' --output text 2>/dev/null); then
          if [[ -z "${REMAINING}" ]]; then
            endpoints_gone=true
            break
          fi
        else
          REMAINING="unknown (describe-vpc-endpoints failed)"
        fi
        sleep 10
      done
    fi
    if [[ "${endpoints_gone}" == true ]]; then
      aws ec2 delete-security-group --group-id "${ZERO_EGRESS_ENDPOINT_SG_ID}" \
        --region "${REGION}" 2>/dev/null ||
        echo "WARNING: failed to delete endpoint security group ${ZERO_EGRESS_ENDPOINT_SG_ID}"
    else
      echo "WARNING: endpoint state unresolved after 5 minutes: ${REMAINING:-still present}"
      echo "WARNING: leaving security group ${ZERO_EGRESS_ENDPOINT_SG_ID} in place"
    fi
  fi
fi

# Step 3.5: Terminate the local squid proxy instance (ENABLE_PROXY runs) before
# the VPC teardown: a running instance blocks subnet deletion. On failure the
# env file is kept (the proxy IDs live there) so a retry can remove it after
# the cluster is gone.
PROXY_INSTANCE_ID="${PROXY_INSTANCE_ID:-}"
if [[ -n "${PROXY_INSTANCE_ID}" ]]; then
  echo ""
  echo "--- Terminating proxy instance ${PROXY_INSTANCE_ID} ---"
  if ! aws ec2 terminate-instances --region "${REGION}" --instance-ids "${PROXY_INSTANCE_ID}" >/dev/null 2>&1; then
    echo "WARNING: failed to terminate proxy instance ${PROXY_INSTANCE_ID}"
    PROXY_CLEANUP_INCOMPLETE=true
  fi
  if ! aws ec2 wait instance-terminated --region "${REGION}" --instance-ids "${PROXY_INSTANCE_ID}" 2>/dev/null; then
    echo "WARNING: proxy instance ${PROXY_INSTANCE_ID} did not reach terminated in time"
    PROXY_CLEANUP_INCOMPLETE=true
  fi
  if [[ -n "${PROXY_SG_ID:-}" ]]; then
    aws ec2 delete-security-group --region "${REGION}" --group-id "${PROXY_SG_ID}" 2>/dev/null || true
  fi
fi
PROXY_CLEANUP_INCOMPLETE="${PROXY_CLEANUP_INCOMPLETE:-false}"

# Step 4: Clean up VPC CloudFormation stack
if [[ -n "${VPC_STACK_NAME}" ]]; then
  echo ""
  echo "--- Deleting VPC CloudFormation stack ${VPC_STACK_NAME} ---"

  # Workaround for OCPBUGS-74960: Delete leftover vpce-private-router security groups
  # before deleting the stack to prevent stack deletion failure
  VPC_ID_FROM_STACK=$(aws cloudformation describe-stacks \
    --stack-name "${VPC_STACK_NAME}" \
    --region "${REGION}" \
    --query 'Stacks[0].Outputs[?OutputKey==`VPCId`].OutputValue' \
    --output text 2>/dev/null || echo "")

  if [[ -n "${VPC_ID_FROM_STACK}" ]]; then
    echo "Cleaning up vpce-private-router security groups in VPC ${VPC_ID_FROM_STACK}..."
    for sg in $(aws ec2 describe-security-groups \
      --filters "Name=vpc-id,Values=${VPC_ID_FROM_STACK}" "Name=group-name,Values=*vpce-private-router*" \
      --query 'SecurityGroups[].GroupId' \
      --output text \
      --region ${REGION} 2>/dev/null); do
      echo "Deleting security group: ${sg}"
      aws ec2 delete-security-group --group-id ${sg} --region ${REGION} 2>/dev/null || true
    done
  fi

  aws cloudformation delete-stack --stack-name "${VPC_STACK_NAME}" --region ${REGION} 2>/dev/null || true

  echo "Waiting for VPC stack deletion..."
  aws cloudformation wait stack-delete-complete --stack-name "${VPC_STACK_NAME}" --region ${REGION} 2>/dev/null || true
  STACK_STATUS=$(aws cloudformation describe-stacks --stack-name "${VPC_STACK_NAME}" --region "${REGION}" \
    --query 'Stacks[0].StackStatus' --output text 2>/dev/null || echo "")
  if [[ -n "${STACK_STATUS}" && "${STACK_STATUS}" != "DELETE_COMPLETE" ]]; then
    echo "WARNING: VPC stack deletion ended in ${STACK_STATUS}; run 'aws cloudformation describe-stack-resources --stack-name ${VPC_STACK_NAME} --region ${REGION}' to find the resource blocking deletion."
  fi
elif [[ -n "${VPC_ID}" ]]; then
  echo ""
  echo "--- Cleaning up VPC ${VPC_ID} (legacy manual cleanup) ---"

  # Delete NAT gateways
  for nat in $(aws ec2 describe-nat-gateways --filter Name=vpc-id,Values=${VPC_ID} --query 'NatGateways[].NatGatewayId' --output text --region ${REGION} 2>/dev/null); do
    echo "Deleting NAT gateway: ${nat}"
    aws ec2 delete-nat-gateway --nat-gateway-id ${nat} --region ${REGION} 2>/dev/null || true
  done
  echo "Waiting for NAT gateways to delete..."
  sleep 30

  # Release EIPs
  for eip in $(aws ec2 describe-addresses --filter Name=domain,Values=vpc --query 'Addresses[?AssociationId==null].AllocationId' --output text --region ${REGION} 2>/dev/null); do
    echo "Releasing EIP: ${eip}"
    aws ec2 release-address --allocation-id ${eip} --region ${REGION} 2>/dev/null || true
  done

  # Detach and delete internet gateway
  for igw in $(aws ec2 describe-internet-gateways --filters Name=attachment.vpc-id,Values=${VPC_ID} --query 'InternetGateways[].InternetGatewayId' --output text --region ${REGION} 2>/dev/null); do
    echo "Detaching IGW: ${igw}"
    aws ec2 detach-internet-gateway --internet-gateway-id ${igw} --vpc-id ${VPC_ID} --region ${REGION} 2>/dev/null || true
    aws ec2 delete-internet-gateway --internet-gateway-id ${igw} --region ${REGION} 2>/dev/null || true
  done

  # Delete subnets
  for subnet in $(aws ec2 describe-subnets --filters Name=vpc-id,Values=${VPC_ID} --query 'Subnets[].SubnetId' --output text --region ${REGION} 2>/dev/null); do
    echo "Deleting subnet: ${subnet}"
    aws ec2 delete-subnet --subnet-id ${subnet} --region ${REGION} 2>/dev/null || true
  done

  # Delete route tables (non-main)
  for rt in $(aws ec2 describe-route-tables --filters Name=vpc-id,Values=${VPC_ID} --query 'RouteTables[?Associations[0].Main!=`true`].RouteTableId' --output text --region ${REGION} 2>/dev/null); do
    echo "Deleting route table: ${rt}"
    aws ec2 delete-route-table --route-table-id ${rt} --region ${REGION} 2>/dev/null || true
  done

  # Delete security groups (non-default)
  for sg in $(aws ec2 describe-security-groups --filters Name=vpc-id,Values=${VPC_ID} --query 'SecurityGroups[?GroupName!=`default`].GroupId' --output text --region ${REGION} 2>/dev/null); do
    echo "Deleting security group: ${sg}"
    aws ec2 delete-security-group --group-id ${sg} --region ${REGION} 2>/dev/null || true
  done

  # Delete VPC
  echo "Deleting VPC: ${VPC_ID}"
  aws ec2 delete-vpc --vpc-id ${VPC_ID} --region ${REGION} 2>/dev/null || true
fi

# Step 5: Delete the OIDC config, but only when this run created it: a config
# the provision script adopted (any managed config in the org) may be shared
# with other clusters and is not ours to delete.
OIDC_CONFIG_CREATED="${OIDC_CONFIG_CREATED:-false}"
if [[ -n "${OIDC_CONFIG_ID}" ]]; then
  if [[ "${OIDC_CONFIG_CREATED}" == "true" ]]; then
    echo ""
    echo "--- Deleting OIDC config ${OIDC_CONFIG_ID} ---"
    rosa delete oidc-config --oidc-config-id "${OIDC_CONFIG_ID}" --mode auto --yes 2>/dev/null || true
  else
    echo ""
    echo "--- Keeping OIDC config ${OIDC_CONFIG_ID} (not created by the provision script) ---"
  fi
fi

# Step 6: Schedule KMS key deletion if the provision script created it (the key must
# no longer be in use by the cluster, so this runs after cluster deletion)
KMS_KEY_ARN="${KMS_KEY_ARN:-}"
KMS_KEY_CREATED="${KMS_KEY_CREATED:-false}"
if [[ "${KMS_KEY_CREATED}" == "true" && -n "${KMS_KEY_ARN}" ]]; then
  echo ""
  echo "--- Scheduling KMS key deletion: ${KMS_KEY_ARN} ---"
  aws kms schedule-key-deletion \
    --key-id "${KMS_KEY_ARN}" \
    --pending-window-in-days 7 \
    --region "${REGION}" 2>/dev/null || true
fi

# Step 7: Clean up the shared VPC DNS infrastructure (PHZ, role, policy) created by
# the provision script. The PHZ must be emptied first: the cluster's records are
# removed during cluster deletion, so this runs after it (mirrors the CI orphan
# gate rosa-e2e-validate-shared-vpc-teardown).
SHARED_VPC_ENABLED="${SHARED_VPC_ENABLED:-false}"
if [[ "${SHARED_VPC_ENABLED}" == "true" ]]; then
  SHARED_VPC_HOSTED_ZONE_ID="${SHARED_VPC_HOSTED_ZONE_ID:-}"
  SHARED_VPC_INTERNAL_PHZ_ID="${SHARED_VPC_INTERNAL_PHZ_ID:-}"
  SHARED_VPC_ROLE_ARN="${SHARED_VPC_ROLE_ARN:-}"
  SHARED_VPC_POLICY_ARN="${SHARED_VPC_POLICY_ARN:-}"
  SHARED_VPC_VPC_ENDPOINT_ROLE_ARN="${SHARED_VPC_VPC_ENDPOINT_ROLE_ARN:-}"
  SHARED_VPC_VPC_ENDPOINT_POLICY_ARN="${SHARED_VPC_VPC_ENDPOINT_POLICY_ARN:-}"

  delete_hosted_zone() {
    local zone_id="$1"
    LEFTOVER_RECORDS=$(aws route53 list-resource-record-sets \
      --hosted-zone-id "${zone_id}" \
      --query 'ResourceRecordSets[?Type!=`NS` && Type!=`SOA`]' \
      --output json --region "${REGION}" 2>/dev/null || echo "[]")
    if [[ "$(jq length <<<"${LEFTOVER_RECORDS}")" != "0" ]]; then
      echo "WARNING: hosted zone still has records, deleting them:"
      jq -r '.[].Name' <<<"${LEFTOVER_RECORDS}"
      CHANGE_FILE=$(mktemp)
      jq '{Changes: [.[] | {Action: "DELETE", ResourceRecordSet: .}]}' <<<"${LEFTOVER_RECORDS}" > "${CHANGE_FILE}"
      aws route53 change-resource-record-sets \
        --hosted-zone-id "${zone_id}" \
        --change-batch "file://${CHANGE_FILE}" --region "${REGION}" 2>/dev/null || true
      rm -f "${CHANGE_FILE}"
    fi
    aws route53 delete-hosted-zone --id "${zone_id}" --region "${REGION}" 2>/dev/null \
      || echo "WARNING: failed to delete hosted zone ${zone_id}"
  }

  if [[ -n "${SHARED_VPC_HOSTED_ZONE_ID}" ]]; then
    echo ""
    echo "--- Deleting shared VPC private hosted zone ${SHARED_VPC_HOSTED_ZONE_ID} ---"
    delete_hosted_zone "${SHARED_VPC_HOSTED_ZONE_ID}"
  fi
  if [[ -n "${SHARED_VPC_INTERNAL_PHZ_ID}" ]]; then
    echo ""
    echo "--- Deleting internal communication hosted zone ${SHARED_VPC_INTERNAL_PHZ_ID} ---"
    delete_hosted_zone "${SHARED_VPC_INTERNAL_PHZ_ID}"
  fi

  # The assume-role policies reference the shared roles, so delete them first
  for shared_role_arn in "${SHARED_VPC_ROLE_ARN}" "${SHARED_VPC_VPC_ENDPOINT_ROLE_ARN}"; do
    [[ -z "${shared_role_arn}" ]] && continue
    shared_role_name="${shared_role_arn##*/}"
    policy_arn="$(sed 's|:role/.*|:policy/'"${shared_role_name}"'-assume-role|' <<<"${shared_role_arn}")"
    if aws iam get-policy --policy-arn "${policy_arn}" &>/dev/null; then
      echo "--- Deleting assume-role policy ${policy_arn} ---"
      for attached_role in $(aws iam list-entities-for-policy --policy-arn "${policy_arn}" \
        --query 'PolicyRoles[].RoleName' --output text 2>/dev/null); do
        aws iam detach-role-policy --role-name "${attached_role}" --policy-arn "${policy_arn}" 2>/dev/null || true
      done
      aws iam delete-policy --policy-arn "${policy_arn}" 2>/dev/null \
        || echo "WARNING: failed to delete policy ${policy_arn}"
    fi
  done

  if [[ -n "${SHARED_VPC_ROLE_ARN}" ]]; then
    SHARED_ROLE_NAME="${SHARED_VPC_ROLE_ARN##*/}"
    echo "--- Deleting shared VPC role ${SHARED_ROLE_NAME} ---"
    if [[ -n "${SHARED_VPC_POLICY_ARN}" ]]; then
      aws iam detach-role-policy --role-name "${SHARED_ROLE_NAME}" --policy-arn "${SHARED_VPC_POLICY_ARN}" 2>/dev/null || true
    fi
    aws iam delete-role --role-name "${SHARED_ROLE_NAME}" 2>/dev/null \
      || echo "WARNING: failed to delete role ${SHARED_ROLE_NAME}"
  fi
  if [[ -n "${SHARED_VPC_POLICY_ARN}" ]]; then
    echo "--- Deleting shared VPC policy ${SHARED_VPC_POLICY_ARN} ---"
    aws iam delete-policy --policy-arn "${SHARED_VPC_POLICY_ARN}" 2>/dev/null \
      || echo "WARNING: failed to delete policy ${SHARED_VPC_POLICY_ARN}"
  fi
  if [[ -n "${SHARED_VPC_VPC_ENDPOINT_ROLE_ARN}" ]]; then
    VPC_ENDPOINT_ROLE_NAME="${SHARED_VPC_VPC_ENDPOINT_ROLE_ARN##*/}"
    echo "--- Deleting VPC endpoint role ${VPC_ENDPOINT_ROLE_NAME} ---"
    if [[ -n "${SHARED_VPC_VPC_ENDPOINT_POLICY_ARN}" ]]; then
      aws iam detach-role-policy --role-name "${VPC_ENDPOINT_ROLE_NAME}" --policy-arn "${SHARED_VPC_VPC_ENDPOINT_POLICY_ARN}" 2>/dev/null || true
    fi
    aws iam delete-role --role-name "${VPC_ENDPOINT_ROLE_NAME}" 2>/dev/null \
      || echo "WARNING: failed to delete role ${VPC_ENDPOINT_ROLE_NAME}"
  fi
  if [[ -n "${SHARED_VPC_VPC_ENDPOINT_POLICY_ARN}" ]]; then
    echo "--- Deleting VPC endpoint policy ${SHARED_VPC_VPC_ENDPOINT_POLICY_ARN} ---"
    aws iam delete-policy --policy-arn "${SHARED_VPC_VPC_ENDPOINT_POLICY_ARN}" 2>/dev/null \
      || echo "WARNING: failed to delete policy ${SHARED_VPC_VPC_ENDPOINT_POLICY_ARN}"
  fi
fi

# Clean up env file — unless log forwarding or proxy cleanup did not complete:
# the LOG_FORWARDER_* / PROXY_* entries it holds are what a retry needs.
if [[ "${LOG_FORWARDING_CLEANUP_INCOMPLETE:-false}" == "true" || "${PROXY_CLEANUP_INCOMPLETE:-false}" == "true" ]]; then
  echo "WARNING: keeping ${ENV_FILE} — cleanup did not complete; its LOG_FORWARDER_* / PROXY_* entries retain what needs a retry"
else
  rm -f "${ENV_FILE}"
fi

echo ""
echo "=== Cleanup complete ==="
