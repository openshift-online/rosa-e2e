# HCP health failure diagnostics

The ROSA HCP HostedCluster CR health spec registers a best-effort cleanup after it has
initialized its management-cluster clients and resolved the hosted cluster's namespaces.
Only that spec collects anything, and only when it fails: it then makes one attempt to
write `hcp-health-failure-diagnostics/snapshot-*.json` under `ARTIFACT_DIR` (or `/tmp`)
as the spec ends, before the suite tears down. Prow publishes everything under
`ARTIFACT_DIR`, which is the same path the suite already uses for `junit-report.xml`,
`mc-failure-diagnostics` and `dns-failure-diagnostics`, so the snapshot needs no new
CI wiring. It exists because post-test collection in `openshift/release` runs later and
is not guaranteed to cover the cluster this spec tested; a snapshot taken by the spec
itself is bound to the cluster that actually failed.

A spec that passes or is skipped writes nothing, and an attempt that does not produce a
snapshot leaves the spec's result unchanged. The verdict itself is untouched: the spec
still reads the HostedCluster exactly once, still requires `Available=True` and
`Degraded=False`, and still has no retry and no grace period. `ObserveHostedClusterHealth`
returns the object that single read produced alongside the verdict, so the artifact can
report the conditions the assertion actually judged — marked
`source: verifier-observation` — instead of a later re-read. Everything else is read
after the spec has already failed and is marked `source: post-failure-snapshot`. A
snapshot is attribution evidence; it does not establish the cause of a failure.

## What is captured

- HostedCluster: generation and allowlisted conditions, from the verifier's observation.
- HostedControlPlane in the resolved HCP namespace: generation, `ready`, `initialized`
  and allowlisted conditions.
- For each of the two fixed targeted workloads, `openshift-apiserver` and
  `openshift-oauth-apiserver`: desired/current/ready/available/updated/unavailable
  replica counts, observed generation and allowlisted deployment conditions.
- The pods matched by each deployment's own label selector: phase, readiness, total
  container restart count and allowlisted pod conditions. `observedPods` is how many
  pods the bounded request returned, not the size of the whole matching set.
- Warning events whose involved object is one of those deployments or one of the pods
  matched to it: involved object kind, the workload role, the event reason, the
  occurrence count and the first and last observation times.

Both workload identifiers are HyperShift component constants -- `ComponentName` in
`control-plane-operator/controllers/hostedcontrolplane/v2/oapi` and
`.../v2/oauth_apiserver` -- so the Deployment in the control-plane namespace carries
exactly that name. They are constants of the layout, not values derived from the cluster
under test. `openshift-oauth-apiserver` is legitimately absent on a cluster configured
for external OIDC; that is reported as `not-found` and does not fail anything.

## Bounds

Collection uses only the clients the spec already initialized, and makes at most seven
requests: one HostedControlPlane GET, one deployment GET and one label-selected pod LIST
per targeted workload, one warning-event LIST in the resolved HCP namespace, and one
HostedCluster GET only when no observation was handed over. No new permission,
kubeconfig or API is required, and no request leaves the two resolved namespaces. Each
request has a 2-second timeout and they share an 18-second total deadline, so all seven
fit inside the budget. No pagination is followed; a continue token is reported as
truncated. At most 12 pods and 25 warning events are published per workload, at most 32
conditions and 32 container restart counters are read per object, at most 200 events are
examined, and the JSON artifact is at most 512 KiB including its newline. Any list cut by
one of these bounds is reported as `truncated`, pod conditions included: a pod whose
`Ready` condition sits past the bound is published as not ready, and the truncated code is
what tells a reader that the readiness was read from a cut list. Byte
truncation removes the oldest warning events first, then pods, then conditions, marking
each affected read truncated — the same preference the per-workload event bound applies.
A read that already reports a worse outcome keeps its own code rather than being
relabelled as merely truncated.

## Partial, forbidden and unavailable outcomes

`readStatus` reports every read under a fixed key — `hostedCluster`,
`hostedControlPlane`, `events`, `deployment:<workload>` and `pods:<workload>` — with one
of the fixed codes `complete`, `truncated`, `not-found`, `not-collected`, `timeout`,
`access-denied` or `read-failed`. `not-collected` means the collector declined to read:
no usable selector was obtained, either because the deployment declares none or because
the deployment itself was not read, so its pods cannot be matched exactly and are not
guessed at by name. On an external-OIDC cluster, for instance,
`deployment:openshift-oauth-apiserver` is `not-found` and `pods:openshift-oauth-apiserver`
is then `not-collected`. A selector that is present but unparseable, and a CR whose
`status` does not have the expected shape, are reported as `read-failed` instead. A
condition field that is not typed as the CRD declares it counts as that: the condition is
dropped rather than published with a zero value a reader would take for an observation,
the read is `read-failed`, and the conditions beside it that did read cleanly are still
published. An absent optional field is not malformed and is simply omitted. A
failed read never aborts the rest of the capture and never fails the spec. Partial
capture remains useful and does not imply a healthy resource.

When no snapshot can be written at all, the spec emits a warning naming the stage that
stopped it, taken from the same fixed set `reporting.DiagnosticsStage` already uses:
`scope-unavailable`, `serialization-failed`, `size-limit-exceeded`,
`artifact-directory-unavailable`, `artifact-file-unavailable`, `artifact-write-failed` or
`unknown`, plus the fixed literal `collector-panicked`. No error text, path or API detail
reaches the output.

A panic in the collector is contained rather than allowed to escape, because an escaping
panic would become a second failure competing with the assertion the spec already
recorded. Its value is never printed, since a panic payload has been through no
projection. Ginkgo signals `Fail`, `Skip` and `AbortSuite` by panicking with a
`types.GinkgoError`; that is control flow rather than a collector defect, so it is passed
on untouched. A spec that failed before
its namespaces resolved registers no cleanup at all and writes nothing. The collector
still rejects an empty scope as `scope-unavailable` without reading anything, so the
guard holds if the registration ever moves earlier.

## What is never published

Condition types come from closed allowlists and condition statuses must be one of `True`,
`False` or `Unknown`; anything else is dropped rather than described. Event reasons come
from a closed set of known Kubernetes warning reasons (kubelet, scheduler, Deployment and
ReplicaSet controller reasons); a reason outside that set is published as the fixed value
`Other`, so the occurrence is still counted but no unreviewed string is emitted. Looking
like a machine identifier is not sufficient -- the reason must be one the set names.

The artifact carries no namespace, no cluster name
or ID, no UID, no pod name, no condition reason or message, no event message or source,
no raw resource, pod spec, container image, arguments, environment, logs, secrets,
configuration, credentials or API error body. Workloads appear only under their fixed
identifiers and pods only under an index within their workload.

## Local validation

No cluster is required:

```bash
go test ./pkg/reporting ./pkg/verifiers
go test -tags E2Etests ./test/e2e -run 'TestHCPHealth'
make build
```
