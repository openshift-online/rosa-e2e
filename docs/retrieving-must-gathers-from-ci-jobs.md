# Retrieving Must-Gathers and Log Bundles from Failed CI Jobs

When a Prow job fails during cluster provisioning or early lifecycle, the usual
must-gather is often missing from the job's artifacts. This doc explains where
the diagnostics actually land and how to pull them down.

## Check the Prow artifacts first

Job artifacts are public and need no authentication. From the job page on
prow.ci.openshift.org, open the Artifacts tab and look for a must-gather
directory before going any further.

Most rosa-e2e workflows include a `rosa-e2e-gather-cluster-diagnostics` step
that collects targeted diagnostics into the `cluster-diagnostics` artifacts
directory when a cluster ID is present in `SHARED_DIR`: oauth-apiserver and
etcd pod status, logs and events, plus the `authentication` ClusterOperator
YAML. It is not a full must-gather, but it is often enough. Jobs that create
clusters inside the test runner (ocm-fvt jobs especially) do not write the ID
there, so the step logs:

```
WARNING: No cluster ID found in SHARED_DIR. Skipping diagnostics.
```

When that happens, the only diagnostics are the log bundles the installer
uploaded to S3 during the failed provision. That is what the rest of this doc
covers.

## Find the S3 location in the build log

The installer prints the destination right before uploading. To fetch the build
log, take the storage path from the Prow job URL: a job page at
`https://prow.ci.openshift.org/view/gs/<bucket>/<rest>` serves its build log at
`https://storage.googleapis.com/<bucket>/<rest>/build-log.txt`.

For periodic and postsubmit jobs `<rest>` is `logs/<job-name>/<run-id>`, for
presubmits it is `pr-logs/pull/<org>_<repo>/<pr-number>/<job-name>/<run-id>`.
For example:

```bash
curl -s "https://storage.googleapis.com/test-platform-results-public/logs/<job-name>/<run-id>/build-log.txt" \
  | grep -o 's3://hive-[^ ]*/'
```

You will get a line like:

```
s3://hive-stage-storage-01/usr-ntxzlphhcqj-uhc-staging-2ue4t3sa4pc29qu6jov7juomnt2klepo/
```

The prefix is `<deployment-name>-<ocm-cluster-id>`, one directory per cluster
attempt.

If the grep comes back empty, do not conclude there is no bundle yet: an empty
result can also mean the build-log request itself failed. Open the build log
from the Prow job page to check. If the installer really failed before
uploading anything, there is no bundle to pull and the build log itself holds
the error.

## Download from the hive storage bucket

The three hive storage buckets live in the App SRE AWS account `950916221866`,
which is not in the SAML-federated account list. Running `aws s3` with your
usual federated account returns AccessDenied. Reach the bucket by assuming
`OrganizationAccountAccessRole` from the `rh-control` billing account:

| environment | bucket |
|---|---|
| integration | `hive-integration-storage-01` |
| stage | `hive-stage-storage-01` |
| production | `hive-production-storage-01` |

All buckets are in `us-east-1`.

Start a SAML session and assume into the App SRE account:

```bash
rh-aws-saml-login rh-control
```

That drops you into a subshell with rh-control credentials. Then:

```bash
ASSUME_JSON="$(mktemp)"   # created 0600, keeps the session creds private

aws sts assume-role \
  --role-arn arn:aws:iam::950916221866:role/OrganizationAccountAccessRole \
  --role-session-name log-bundle \
  --output json > "$ASSUME_JSON" || exit 1   # keep the SAML creds intact on failure

export AWS_ACCESS_KEY_ID="$(jq -r .Credentials.AccessKeyId "$ASSUME_JSON")"
export AWS_SECRET_ACCESS_KEY="$(jq -r .Credentials.SecretAccessKey "$ASSUME_JSON")"
export AWS_SESSION_TOKEN="$(jq -r .Credentials.SessionToken "$ASSUME_JSON")"
rm -f "$ASSUME_JSON"

# <bucket> is the hive-<env>-storage-01 bucket from the S3 location found in
# the build log, not always the stage bucket
aws s3 ls "s3://<bucket>/<deployment>-<cluster-id>/"
aws s3 cp "s3://<bucket>/<deployment>-<cluster-id>/<bundle>.tar.gz" .
```

Object names vary by uploader:

- `*-log-bundle-*.tar.gz`: installer log bundle, uploaded by the OCM installer
  on failed provisions (the `Uploading log(s) to S3` line in the build log).
- `*-must-gather.tar.gz`: Hive failed-provision gather, collected when a
  ClusterInstall fails with a retryable reason.

Bundles are small (hundreds of KB to a few MB).

## What is inside

An installer log bundle contains:

- `clusterapi/`: CAPI object dumps (Cluster, GCPCluster, Machine, GCPMachine,
  namespace) plus `etcd.log` and `kube-apiserver.log`
- `serial/`: per-node serial console logs, usually the fastest way to see why
  a node never came up

```bash
mkdir bundle && tar -xzf <bundle>.tar.gz -C bundle
```

A Hive must-gather contains the standard must-gather layout
(cluster-scoped and namespaced resource dumps) under a timestamped directory.

## Notes

- Prerequisites: an SRE Kerberos ticket, `rh-aws-saml-login`, and permission to
  assume `OrganizationAccountAccessRole` in account `950916221866` from
  `rh-control` (the default SAML login role has this). If the assume-role
  fails with AccessDenied, the bucket access policy is
  `data/aws/app-sre/policies/HiveLogsAccess.yml` in app-interface, ask its
  owners to be added.
- Bucket ownership and IAM policy are defined in app-interface:
  `data/services/hive/namespaces/hive-<env>-01/hive-<env>.yml` and
  `data/aws/app-sre/policies/HiveLogsAccess.yml`.
- The S3 objects are separate from the cluster, so pulling them down does not
  depend on the cluster still existing. Do not count on them surviving long
  after the failure though, pull them when you triage.
