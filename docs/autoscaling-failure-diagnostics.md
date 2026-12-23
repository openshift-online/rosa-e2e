# Autoscaling failure diagnostics

The HCP Node Pool Autoscaling spec registers a best-effort cleanup after creating its
workload namespace. Only that spec collects anything, and only when it fails: it then
makes one best-effort attempt to write `autoscaling-failure-diagnostics/snapshot-*.json`
under `ARTIFACT_DIR` (or `/tmp`) as the spec ends. Registration happens after the
namespace cleanup is registered, and `DeferCleanup` runs callbacks last-in-first-out, so
the snapshot observes the load pods and their events before the namespace is deleted. A
spec that passes or is skipped writes nothing, and an attempt that does not produce a
snapshot leaves the spec's result unchanged. The workload, the CPU request, the replica
assertion, the 30- and 60-minute timeouts, the 30-second polling interval and the spec's
labels are untouched; the snapshot asserts nothing and cannot fail a passing spec or pass
a failing one.

The snapshot is intended to separate three explanations the assertion's own message
cannot distinguish, because it reports only the integer OCM replica count:

- **The workload never became pending.** `workload` carries the load pods' total,
  pending, running and unschedulable counts, which cover every pod on the listed page
  even when the per-pod detail below them is capped, plus each captured pod's phase and
  allowlisted conditions; `workloadEvents` carries the scheduler's `FailedScheduling`
  verdicts.
- **The pool was never asked to grow, or was asked and did not.** `ocmNodePool` records
  the autoscaling bounds and the current replica count the assertion polled, and
  `workloadEvents` records the autoscaler's own `TriggeredScaleUp` and
  `NotTriggerScaleUp` verdicts, which HyperShift's cluster-autoscaler writes against the
  guest cluster's pods.
- **Machines were requested but never arrived.** `nodePools`, `machineDeployments`,
  `machines`, `awsMachines`, `clusterAutoscaler` and `managementEvents` carry the
  management cluster's replica arithmetic, phases, instance states and allowlisted
  condition types, statuses and reasons for this one pool.

A snapshot is attribution evidence. It does not establish the cause of a stalled scale-up,
and a partial capture does not imply a healthy resource.

## Bounds

Collection uses only the clients the spec already initialized: two namespace-scoped
lists in the guest cluster, five namespace-scoped lists and one named `Deployment` GET
on the management cluster. Three of those lists probe a second GroupVersion when the
first is absent, so the worst case is eight management-cluster list requests. The
collector makes no OCM request; the caller passes the node pool state it reads under its
own 4-second budget, and a failed read is reported as an absent `ocmNodePool` rather
than a retry.

Requests have a 2-second timeout and share a 15-second total deadline, so a management
cluster that stops answering costs a failed spec at most that much teardown time. The
per-request timeout keeps one unresponsive section from spending the whole budget, and
once the total is spent the remaining sections report `timeout` without issuing a
request; together they keep the capture inside the interrupt grace period it shares with
the namespace deletion that follows it.

No pagination is followed. At most 24 pods, 24 machines, 24 AWS machines, 8 node pools,
8 machine deployments, 25 events per source and 24 conditions per object are kept, and
the JSON artifact is at most 512 KiB including its newline. The pod cap bounds the
per-pod detail only; the workload counters above it cover the whole listed page. Events
are listed 200 at a time and the newest 25 of that page are kept — the API server
returns events in key order, not time order, so "newest" orders within the page rather
than across the namespace. Byte truncation removes tail entries, least valuable section
first, and marks the affected section truncated.
`readStatus` records `complete`, `truncated`, `timeout`, `access-denied`, `read-failed`,
`not-found` or `unavailable` per section; `unavailable` means the spec had no client or
namespace for that section, which is the normal shape when it ran without
`MC_KUBECONFIG`/`MANAGEMENT_CLUSTER_ID`. Missing prerequisites, read failures and write
failures produce only a warning, never a new test failure, and a panic inside the
collector is contained and reported as a stage.

CAPI and CAPA serve `machinedeployments`, `machines` and `awsmachines` under different
versions across HyperShift releases, so the collector probes its candidate
GroupVersions in order and treats an absent version as "try the next" rather than as a
read failure.

Objects are associated with the pool under test by name, because the alternative —
publishing each object's labels — would put arbitrary key/value pairs in the artifact.
NodePools and MachineDeployments match the pool ID itself or exactly
`<cluster>-<pool>`, which excludes both a sibling pool whose ID extends this one
(`workers-2` beside `workers`) and an unrelated pool whose ID ends with it
(`extra-workers`).

Machines, AWSMachines and the MachineSets that events name are attributed through their
owning MachineDeployment: the longest listed deployment name that prefixes them and
leaves exactly the tail their kind appends — one segment for a MachineSet, two for a
Machine or AWSMachine. Both halves of that rule are load-bearing. Every deployment name
in the namespace is read, not only the pool's, because `example-workers-2-abc` is
prefixed by both `example-workers` and `example-workers-2` and only the longer one owns
it; and the tail length is what distinguishes that sibling MachineSet from a MachineSet
of `example-workers`. A name that is itself a listed deployment owns nothing. An object
no listed deployment owns is excluded rather than guessed at, and when the deployment
listing is unavailable the fallback trims the kind's tail and matches the pool directly,
which still rejects a sibling. Only the names are read; nothing about another pool
reaches the artifact.

`managementEvents` is filtered the same way, by the involved object's kind: the HCP
namespace hosts the whole control plane, whose routine pod and ReplicaSet churn shares
these reasons and would otherwise spend the cap.

## Warning

When no snapshot is written the spec logs
`WARNING: autoscaling failure diagnostics could not be written, stage: <stage>`, naming
the collection stage from a fixed set: `scope-unavailable`, `serialization-failed`,
`size-limit-exceeded`, `artifact-directory-unavailable`, `artifact-file-unavailable`,
`artifact-write-failed`, `collector-panicked` or `unknown`. `reporting.DiagnosticsStage`
maps the collector's sentinel errors onto that set; an error it does not recognize
reports only `unknown`, so no error text, path or API detail reaches the output. A spec
that failed before its workload namespace or node pool was resolved reports
`scope-unavailable` without reading anything.

## What the artifact deliberately omits

The output schema is explicit and closed: resource kind, name, namespace, generation,
creation time, numeric replica and autoscaling-bound fields, observed generation,
allowlisted condition type/status/reason/transition time, pod phase, event reason, type,
involved object kind and name, occurrence count and last observation time. Condition and
event reasons are admitted only as bare identifiers, so a controller that puts a sentence
in a reason yields an empty reason rather than free text. Condition and event **messages
are never read**: they routinely name nodes, images, instance types and quota detail.
Also excluded are raw specs, labels, annotations, container configuration, logs,
kubeconfigs, credentials, AWS instance IDs, provider IDs and raw API errors. Event reasons
outside the allowlist are dropped entirely rather than bucketed alongside their text.

Two omissions are worth stating because they cost evidence. Guest-cluster **node objects
are not collected at all**, so the snapshot cannot show that a machine joined the cluster
but stayed `NotReady`; node names embed private addresses, and the pool-level machine
state covers most of the same ground. The scheduler's `FailedScheduling` **message**,
which names the exact insufficient resource, is dropped for the reason above; the
`Unschedulable` reason and the pod's CPU-driven pending state remain.

## Local validation

No cluster is required:

```bash
go test ./pkg/reporting -run TestAutoscaling
go test -tags E2Etests ./test/e2e -run TestAutoscaling
make build
```
