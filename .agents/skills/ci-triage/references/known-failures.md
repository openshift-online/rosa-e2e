# Known ROSA CI Failure Patterns

## STS Account-Roles Fallback Crash

**Jobs affected**: Classic STS conformance (4.19, 4.20, 4.22)
**Step**: rosa-sts-account-roles-create
**Signal**: Log ends with "Version X.Y may not have published policies, checking available versions..." and then exits
**Root cause**: `set -o pipefail` kills the script when the fallback pipeline fails
**Fix**: PR [release #77976](https://github.com/openshift/release/pull/77976) -- use `sort -Vu` and `|| true`
**File**: `ci-operator/step-registry/rosa/sts/account-roles/create/rosa-sts-account-roles-create-commands.sh`

## Conformance Skip List Needed

**Jobs affected**: HCP conformance, Classic STS conformance
**Step**: openshift-e2e-test (conformance-tests)
**Signal**: Blocking test failures in OCP-owned tests (sig-apps, sig-auth, sig-network) on latest nightly only
**Root cause**: OCP nightly payload has a regression, not ROSA-specific
**Fix**: Add test name to skip list in the workflow YAML:
- HCP: `rosa-aws-hcp-conformance-workflow.yaml`
- Classic: `rosa-aws-sts-conformance-workflow.yaml`
**Note**: Only skip if the failure is confirmed as an upstream OCP issue, not a ROSA-specific problem

## VPC Cleanup Failure

**Jobs affected**: rosa-e2e nightlies
**Step**: rosa-e2e-cleanup-vpc or aws-deprovision-stacks
**Signal**: VPC or subnet deletion fails due to leftover ENIs or security groups
**Root cause**: Cluster deprovision didn't fully clean up AWS resources
**Fix**: The VPC cleanup step handles retries. If persistent, check for leaked resources in the AWS account.
**File**: `ci-operator/step-registry/rosa/e2e/cleanup/vpc/`

## OCM Login Failure

**Jobs affected**: Any job using OCM SSO credentials
**Step**: Early in provision or test steps
**Signal**: `ERROR: Cannot login` or `401 Unauthorized` from OCM API
**Root cause**: SSO client credentials expired or rotated in the cluster profile
**Fix**: Rotate the credentials in the rosa-e2e cluster profile secrets (vault self-service)

## Boskos Lease Timeout

**Jobs affected**: Any job using cluster_profile with boskos
**Step**: Before any test steps (lease acquisition phase)
**Signal**: `failed to acquire lease` or `context deadline exceeded` in ci-operator log
**Root cause**: All boskos quota slices for the cluster profile are in use
**Fix**: Wait for other jobs to release their leases. If persistent, request more quota slices from DPTP.

## Prometheus Alert Conformance Flakes

**Jobs affected**: Classic STS conformance, HCP conformance
**Step**: openshift-e2e-test
**Signal**: `shouldn't report any alerts in firing state apart from Watchdog and AlertmanagerReceiversNotConfigured`
**Root cause**: Transient alert fires during conformance run. Common on fresh clusters.
**Fix**: Usually a flake. Retry. If persistent across multiple runs, investigate the specific alert firing.

## rosa-e2e Test Assertion Failures

**Jobs affected**: rosa-e2e nightlies
**Step**: rosa-e2e-test
**Signal**: Ginkgo test failure with `Expected ... to equal ...` or similar assertion
**Root cause**: Test code bug or environment change
**Fix**: Fix in `openshift-online/rosa-e2e` repo under `pkg/tests/`
**File**: Check JUnit XML in artifacts for the specific test name and file location
