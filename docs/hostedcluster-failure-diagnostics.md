# HostedCluster failure diagnostics

The "should have healthy HostedCluster CR" spec keeps its acceptance criteria unchanged:
the HostedCluster CR must report Available=True and Degraded=False. The spec now passes a
deferred description to that assertion, so when, and only when, the assertion fails Gomega
asks for a management cluster snapshot and prepends it to the failure message. The snapshot
therefore lands in the JUnit failure output for the spec, ahead of the conditions that
produced the verdict, with no extra artifact to retrieve. Passing and skipped specs never
collect anything.

The snapshot is advisory. It is built from text only, it is returned instead of an error,
and a sub-query that cannot be answered leaves a marker rather than failing. Nothing in it
can change the verdict, and a diagnostic failure cannot mask one.

Collection uses the already-initialized management cluster clients: one HostedCluster GET,
one `openshift-apiserver` Deployment GET in the HCP namespace, one ReplicaSet list and one
pod list restricted to that Deployment's selector, and one event list in the HCP namespace.
A Deployment that selects nothing, or everything, is treated as having no selector and the
dependent queries are skipped rather than widened to the namespace. Requests have a 2-second
timeout and share an 8-second total deadline on a context detached from the caller's, so a
snapshot is still produced when the spec failed because the management cluster stopped
answering. No pagination is followed. At most 100 objects are read per list, 500 for the
event list because it is filtered to the component afterwards, and at most 32 conditions,
pods and aggregated event classes are reported. The event classes are ordered so that the
cap drops normal events before warnings.

`readStatus` reports `complete`, `truncated`, `not-found`, `timeout`, `access-denied`,
`read-failed`, `client-unavailable`, `input-unavailable` or `selector-unavailable` for
`hostedClusterConditions`, `componentDeployment`, `componentReplicaSets`, `componentPods`
and `componentEvents`. These markers are constants: an API error is classified into one of
them and its text is never emitted.

The snapshot contains the capture time; per HostedCluster condition its type, status, reason
and last probe and transition times; the `openshift-apiserver` Deployment's desired, current,
ready, available, updated and unavailable replica counts and, per Deployment condition, its
type, status, reason and last update and transition times; per selected pod its phase and the
aggregate container count, ready container count and restart count; and, per event class, the
type, reason, summed count and first and last observed times of the events of the Deployment,
its own ReplicaSets and its pods.

Everything else is dropped by construction. Cluster, namespace, resource, pod and node names,
UIDs, IP addresses, image names, labels, annotations, secrets, kubeconfig data, condition and
event messages and raw API errors are never read into the snapshot. Event type is kept only
when Normal or Warning; condition types, condition reasons and event reasons are kept only
when they are identifiers of at most 64 letters and digits starting with a letter. Anything
else, including an unexpected condition status or pod phase and a timestamp that is not
RFC3339, becomes `unavailable`. Events are aggregated by type and reason only, so the
involved object does not reach the output, and pods are reported in the order of the values
they report rather than the order the API returned them.

These snapshots are separate from `mc-failure-diagnostics` and `dns-failure-diagnostics`,
which write files under `ARTIFACT_DIR`.

Local validation requires no cluster:
`go test ./pkg/reporting -run 'TestHostedClusterFailureDiagnostics|TestDiagnosticsContext'`,
`go test -tags E2Etests ./test/e2e -run 'TestHostedClusterDiagnostics|TestDiagnosticNamespacesOf'`
and `make build`.
