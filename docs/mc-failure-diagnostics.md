# MC failure diagnostics

The HCP namespace deployment-revision stability spec and the audit-webhook spec each
register a best-effort cleanup after resolving management-cluster clients and namespaces.
Only a registered spec collects anything, and only when it fails: it then makes one
best-effort attempt to write `mc-failure-diagnostics/snapshot-*.json` under
`ARTIFACT_DIR` (or `/tmp`) as that spec ends, before the suite tears down. A spec that
registers no cleanup, and a registered spec that passes or is skipped, write nothing,
and an attempt that does not produce a snapshot leaves the spec's result unchanged.
Every assertion is unchanged, as are the revision spec's catalog coverage and its
30-second observation window. A snapshot provides attribution evidence; it does not establish the
cause of a revision change or of an unavailable component.

For the audit-webhook spec the snapshot answers presence and readiness from the
deployments the collector already lists in the HCP namespace: whether `audit-webhook`
is among them and, when it is, its desired, current, ready, available, updated and
unavailable replica counts and allowlisted conditions. A deployment absent from a
`complete` listing was not found; `readStatus` separates that from a listing that was
denied, timed out or truncated. A snapshot neither explains why the webhook is
unavailable nor substitutes for the spec's own failure message.

Collection uses only the existing clients: three namespace-scoped lists in the HCP
namespace and one named HostedCluster GET in its resolved namespace. Requests have
a 3-second timeout and share a 12-second total API deadline. No pagination is followed;
each list includes at most 100 objects, conditions and container restart counters
are bounded, and the JSON artifact is at most 512 KiB including its newline.
`readStatus` records complete, truncated, timeout, access-denied or read-failed
results. Byte truncation removes tail objects and marks the affected list truncated.
Missing prerequisites and write failures produce only a warning, never a new test
failure. Partial capture remains useful and does not imply a healthy resource.

The warning names the collection stage that stopped the snapshot, taken from a fixed
set: `scope-unavailable`, `serialization-failed`, `size-limit-exceeded`,
`artifact-directory-unavailable`, `artifact-file-unavailable`, `artifact-write-failed`
or `unknown`. `reporting.DiagnosticsStage` maps the collector's sentinel errors onto that
set; an error it does not recognize reports only `unknown`, so no error text, path or API
detail reaches the output. A spec that failed before its namespaces resolved sends an
empty scope, which the collector rejects as `scope-unavailable` without reading anything.

The explicit output schema includes resource identity, generation and creation time,
numeric deployment revision, desired/current/ready/available/updated/unavailable
replica counts, observed generation, allowlisted condition type/status/transition
time, pod phase and restart totals. Controller owner name/UID links ReplicaSets to
Deployments and pods to ReplicaSets. HostedCluster output contains only identity
and allowlisted conditions. No raw specs, labels, arbitrary annotations, condition
messages/reasons, container configuration, logs, events or raw API errors are saved.
The revision annotation is accepted only as a nonnegative decimal int64.

Local validation requires no cluster: `go test ./pkg/reporting ./pkg/verifiers`,
`go test -tags E2Etests ./test/e2e -run 'TestMCFailure'`, and `make build`.
