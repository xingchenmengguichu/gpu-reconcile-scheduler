# kube-scheduler plugin

Status: **core lifecycle stable, framework adapter alpha (tagged CI)**. The
scheduler-agnostic core is in `pkg/plugin` and has tests. The kube-scheduler
adapter pins `k8s.io/kube-scheduler` and `k8s.io/api` v0.35.12, compiles behind
the `k8s` build tag, and delegates PreFilter, Filter, Score, Reserve, PreBind,
Unreserve, and Bind to the shared lifecycle. CI's `plugin module` job compiles
and tests both the untagged and `k8s`-tagged forms.

## What the adapter implements

| Hook | Adapter behavior |
|---|---|
| PreFilter | Convert and cache the pod in `CycleState`; reject invalid requests; mark DRA-claim pods as unmanaged and pass them through so the separate DRA path can handle them; deliberately does not prune nodes or implement `PreFilterExtensions` ([boundary](../../docs/architecture/prefilter-boundary.md)) |
| Filter | Convert `v1.Pod`; apply `reconcile.Gate` and `feasibility.Checker` against the node's cards; reject a missing card source for GPU pods |
| Score | Best feasible card score, clamped to 0..100; CPU-only pods are neutral |
| Reserve | Select the best feasible card, hold capacity with a pending lease, and store the lease/placement in `CycleState` |
| PreBind | `PreBindPreFlight` skips pods without an adapter lease; `PreBind` activates the pending lease |
| Unreserve | Roll back a pending lease or abort an active one; idempotent because the framework may call it without Reserve |
| Bind | Call the injected `BindFunc`; without one return `Skip` so the scheduler's bind plugin owns the API call |

`pkg/plugin` remains the scheduler-agnostic lifecycle and the source of
`Filter`/`Score`/`Reserve`/`PreBind`/`Unreserve`/`Abort`/`Bind`. The adapter
never imports a Kubernetes client; binding is an injected callback. This module
is a framework plugin library, not a standalone scheduler binary. A separate
local HTTP `policy/v1` Eviction client adapter and `NewEvictionHook` bridge live
in `pkg/preempt` with `httptest` coverage; they load no kubeconfig or
service-account credentials. A local kind smoke harness
(`experiments/eviction-smoke` and `test/e2e/kind/eviction.sh`) calls the
Eviction API with an explicit API URL, token file, and CA file and checks the
hook's local lease transition. It is fixture evidence only:
[ADR 0005](../../docs/adr/0005-local-gap-scope.md) (Accepted, G-100 open) keeps
this framework/library boundary, and real kube-scheduler cluster conformance
remains open as G-30.

## Card source

`framework.NodeInfo` carries Kubernetes node and pod state, not measured GPU
memory. The adapter therefore takes an explicit `CardSource`:

```go
type CardSource interface {
    NodeCards(nodeName string) ([]model.Card, error)
}

// Optional capability used by the opt-in topology/fragmentation policy:
type ClusterCardSource interface {
    CardSource
    AllCards() ([]model.Card, error)
}
```

`StaticCardSource` is provided for tests and fixtures. `SnapshotCardSource`
reads the collector's JSON snapshots from one file (`Path`) or a directory of
`*.json` files (`Dir`), re-reading on each call through `pkg/telemetry.Load`:

```go
cards := kubescheduler.SnapshotCardSource{
    Dir:          "/var/lib/gpu/telemetry",
    MaxAgeMillis: 10_000,
}
```

It rejects duplicate card IDs across files and returns an error for a node with
no cards; stale flags are left on the cards so `Filter` reports the rejection
reason. Both built-in sources also implement `AllCards`; the opt-in
topology/fragmentation policy requires a `ClusterCardSource` whose inventory
covers every declared topology endpoint, and fails closed on missing coverage.
This is file-backed telemetry, not a DCGM/Prometheus client or a Kubernetes
informer: live metric collection and informer wiring remain outside this
module. With no `CardSource`, a GPU pod is rejected (fail-closed) rather than
treated as CPU-only. Pending leases created by Reserve are always overlaid onto
the fresh card view, and active leases whose activation timestamp (or legacy
start timestamp) is at or after the telemetry sample timestamp are overlaid
until a newer sample reflects them; this applies to local, remote HTTP, and
direct store-backed leases. In remote and direct
modes the adapter overlays only pending/active leases it reserved in this
process by default; that overlay is per-process and resets on adapter restart.
`Config.HydrateLeases` (with `Config.LeaseRefresh`) opts into cross-replica and
restart visibility: remote mode requires an `AdmissionClient` that implements
`LiveLeaseSource` (served by `GET /live-leases`), and direct mode reads the
authoritative store snapshot; the merge is TTL-cached, deduplicated by lease ID,
and invalidated on local lifecycle transitions. Filter/Score visibility remains
advisory—remote mode still relies on the admission service's atomic conflict
check and direct mode retains the store-backed commit-time capacity check inside
Reserve. `Config.FormPolicy` optionally enforces strict card forms; legacy is
the default.

## Pod conversion

`pkg/extender`'s stable annotations are reused: `gpu-reconcile/slices`,
`gpu-reconcile/memory-mib`, `gpu-reconcile/sensitive`, and
`gpu-reconcile/tenant`. Requests use `nvidia.com/gpu` and `nvidia.com/gpumem`
with Kubernetes aggregation: containers and restartable (`restartPolicy:
Always`) init sidecars add to the base request, regular init containers use
the maximum rule, and `spec.overhead` is added after the maximum. Exact
non-negative integer quantity forms agree with the standard extender, and
annotations may raise but never lower the declared GPU request. Fractional
GPU results are rejected with invalid requests. Pods using DRA
`resourceClaims`/`resources.claims` are marked unmanaged and passed through
without leasing or scoring; the adapter does not resolve a claim to a card,
so the separate DRA path handles them.

## Enable

```bash
cd plugins/kube-scheduler
go test -tags k8s ./...
go build -tags k8s ./...
```

The module pins `k8s.io/api` and `k8s.io/kube-scheduler` to v0.35.12 because the
staged framework package is absent in v0.32 and v0.35.12 is the first consistent
set. The kind fixtures use `kindest/node:v1.35.8` and kube-scheduler v1.35.8,
matching the adapter's Kubernetes 1.35 line; the compiled adapter is covered in
CI, while real kube-scheduler cluster conformance remains open.

## Closed-loop boundary

The adapter's Reserve, PreBind, and Bind sequence is the optional
scheduler-integrated handoff: Reserve creates a pending lease through the
configured lease authority, PreBind activates it, and Bind invokes the injected
callback after activation. The standard HTTP extender applies the measured gate
only and never creates a lease; lease ownership belongs to the admission
service or to the adapter's configured remote or direct authority. This module
is a framework plugin library, not a shipped custom scheduler binary, and this
handoff is not part of the default single-node deployment path. The code-level
composition test covering Filter, Reserve, PreBind, Bind, observer-only
completion evidence, returned capacity, and stale-telemetry rejection is
`TestActiveRemoteAdapterClosedLoopLifecycle` in `active_loop_test.go`.

## Local Eviction smoke harness

```bash
bash test/e2e/kind/eviction.sh
```

The optional harness creates its own isolated `KUBECONFIG`, namespace, service
account token, and CA file in a kind cluster. It runs
`experiments/eviction-smoke` against the explicit API URL and asserts that a
PodDisruptionBudget-protected pod receives a 429 PDB rejection and remains
running, an unprotected pod is evicted and disappears, and an optional
`NewEvictionHook` probe observes the remote eviction and local lease transition.
The helper reads no kubeconfig or implicit credentials. When Docker or kind is
unavailable the script prints SKIP and exits 0. This is local fixture evidence
only; it does not make the adapter a scheduler binary and does not claim G-30
real-cluster conformance or GPU/device enforcement.

## Lease ownership modes

The adapter supports three mutually exclusive lease ownership modes:

| Mode | Configuration | Ownership and persistence |
|---|---|---|
| Local in-memory | default (`Config.Admission == nil`, `Config.Direct == nil`) | `pkg/lease.Manager` in this process; no persistence; local helpers below |
| Remote HTTP admission | `Config.Admission` | single-writer `serve`/`serve-etcd` service over HTTP; adapter never touches the store |
| Direct etcd-backed store | `NewWithDirectConfig(Config{Direct: &DirectConfig{Backend, Caller}})` | adapter opens `lease.OpenStoreWithBackend` against a backend that already holds leadership (for example `backends/etcd.Backend` constructed with `Authority: etcd.AuthorityAdapter`) |

Direct mode requires a `CardSource` and a stable logical `Caller`; `Direct` and
`Admission` are mutually exclusive, and `NewWithConfig` fails closed if
`Direct` is set.

`NewActiveWithConfig` and `NewActiveWithDirectConfig` are the strict
constructors for the active contract. They reject a non-positive max age,
disabled freshness, a missing or untrusted card source, and mixed
`Admission`+`Direct` authority; they force freshness and fresh activation, use
the active lease manager or strict-evidence direct store, revalidate the
trusted card source at PreBind (local, direct, and remote adapter side), and
require an active lease before local Bind calls `BindFunc`. Local in-memory
mode remains in-process only and loses its leases on restart; the durable
single-node deployment uses the HTTP extender and one admission authority
(`serve`), not this Go adapter. The plugin module is an optional integration
outside the single-node active evidence boundary and required active CI; the
historical CI job runs its tests, including the `k8s`-tagged strict-constructor
tests. The plugin module defines its own `LeadershipBackend`
interface (`lease.SnapshotBackend` plus `Done() <-chan struct{}`) so it does not
import an etcd client. Reserve submits through `Store.ReserveWithOptions` with
a commit-time `Check` callback that recomputes effective card capacity from the
latest store leases and applies the gate and feasibility check under the store
writer lock; same-cycle retries reuse the create request ID. PreBind uses
`ActivateWithOptions`; Unreserve and failed Bind use `AbortWithOptions` with
persisted transition keys; Bind verifies ownership and an active lease through
the store before invoking `BindFunc`. When `Done` closes, `ErrFenced` is
returned, or an ambiguous commit cannot be reconciled, the adapter latches
authority lost and refuses further mutations until a new backend/plugin is
constructed. Ambiguous commits are reconciled by request ID and authoritative
state before latching; a confirmed-unapplied transition keeps its key so the
same request key can be retried. `CompleteDirectLease(leaseID, requestID,
nowMillis)` and leader-only `ReclaimDirectLeases(nowMillis, idleAfterMillis)`
are explicit embedding-controller responsibilities because kube-scheduler has
no completion or reclaim hook; the controller must stop reclaim when `Done`
closes. Local helpers return `ErrRemoteAdmissionLeases` and `LocalLeases`
returns nil in direct mode.

Direct mode is tested with a fake linearizable backend in
`plugins/kube-scheduler/direct_test.go` and against a local real etcd endpoint
in `test/integration/etcd-adapter` (a separate module so the plugin module does
not import etcd). The etcd prefix is bound to one authority mode (`serve` for
`serve-etcd`, `adapter` for direct mode); a mismatched mode is rejected with
`ErrFenced`. It is local evidence only, not owner-cluster HA validation. See
[RFC 0001](../../docs/rfcs/0001-leader-election-fencing.md) and
[etcd local evidence](../../evidence/etcd-ha.md).

## Lifecycle

```text
PreFilter (validate/cache) -> Filter -> Score -> Reserve (pending)
                                                   |
                                     PreBind (active) -> Bind (injected callback)
                                                   |
                                     Unreserve (failed, capacity returned)
```

A pending lease that never reaches PreBind expires through `Executor.Reclaim`,
so a lost reservation cannot hold capacity forever. A repeated `Reserve` within
the same scheduling cycle reuses the pending lease recorded in `CycleState`
instead of creating a duplicate reservation, for local, remote, and direct
lease ownership. Remote reserves write a bounded printable-ASCII attempt key
(hash of pod, node, card, and scheduling timestamp, at most 128 bytes) into
`CycleState` before the HTTP call and reuse it on same-cycle retries, including
retries after a lost response. Remote `PreBind` activations and aborts likewise
store an activate/abort key in `CycleState` before the call and reuse the same
key on retry after a lost response or 409, so the admission service replays the
committed transition instead of the adapter misreporting failure or aborting a
committed active lease. Ambiguous transition retries require the same key; a
missing or different key cannot replay. Direct mode uses the same
create/activate/abort/complete request IDs against the Store, reconciles
ambiguous commits by request ID and authoritative state, and fails closed once
ownership is lost. `Unreserve` replays a lost Reserve response with an
independent bounded background context (5s default), not the caller context, so
caller cancellation does not leak a pending lease (direct mode recovers a
committed lease with `LookupCreate` by request ID instead). `Unreserve` and
failed `Bind` retain the lease ID and abort key in `CycleState` when the abort
call fails so a later retry can still release it.
Pending leases (local, remote, and direct) and active leases whose activation
timestamp (or legacy start timestamp) is at or after the telemetry sample are
overlaid in Filter/Score until activation, abort, or a newer telemetry sample
reflects them; the remote/direct pending overlay is
per-process and resets on adapter restart, and cross-replica visibility of
pending leases relies on the admission service's atomic conflict check or the
direct Store commit-time check. Kubernetes quantity conversion reuses the extender's
exact-integer arbitrary-precision parser, so fractional, negative, and overflow
values are rejected identically.

### Local lease completion and reclaim

With `Config.Admission == nil` and `Config.Direct == nil` the adapter owns
leases in memory and exposes three local-only helpers for an embedding
controller or tests:

- `LocalLeases()` returns a copy of the lease records.
- `CompleteLocalLease(leaseID, nowMillis)` moves an active local lease to
  `released` (already-released is idempotent) after the workload finishes.
- `ReclaimLocalLeases(nowMillis, idleAfterMillis)` expires idle pending or
  active local leases and returns them.

These helpers only update the adapter's in-memory lease records: the adapter
rebuilds its card view from the `CardSource` on every call, so local completion
and reclaim do not release a persisted directory entry, and leases are lost on
adapter restart. kube-scheduler has no completion hook; an embedding controller
must call them explicitly. With `Config.Admission` set, Reserve/PreBind/Unreserve/Bind delegate to the
admission service, which owns lease persistence and fixed-window reclaim, and
these local helpers return `ErrRemoteAdmissionLeases` (use the client's `CompleteWithRequestID` etc.
instead). With `Config.Direct` set, the Store owns persistence and the parent
automatically reclaims idle leases; use `CompleteDirectLease` and
`ReclaimDirectLeases` from the embedding controller instead, and the local
helpers also return `ErrRemoteAdmissionLeases`. The adapter does not choose or
attach a device; device identity remains the DRA driver's path, as described in
`docs/architecture/device-enforcement.md`.

## Lease lifecycle controller

`plugins/kube-scheduler/cmd/lease-controller` reconciles observed Pod state with
admission leases for the remote-adapter and DRA-driver paths. It uses a
client-go Pod informer (or `-once` direct list), a pure `pkg/leaseagent` state
machine, and the admission client. It has two separately configured roles that
use different credentials:

- `-role=owner` (default) reads status, heartbeats Running leases, and cleans
  up legacy pending leases. With `-require-terminal-evidence=true` it defers
  active and bound-pending terminal transitions to the observer instead of
  sending evidence with the owner token; legacy `-require-terminal-evidence=false`
  behavior is unchanged.
- `-role=observer` uses the `evidence_observer` credential (default token env
  `ADMISSION_OBSERVER_TOKEN`) only for `/complete` and `/abort`, and never calls
  status, heartbeat, reserve, bind, or activate. It hydrates active and
  bound-pending leases from `GET /live-leases` with a separate read-only
  admission client (`-lease-read-url`, default token env
  `ADMISSION_READ_TOKEN`, optional `-lease-read-ca`), keyed by lease ID, so a
  restarted observer still sees leases after Pod deletion. Pod lease
  annotations are consistency assertions: a missing annotation does not hide a
  lease, and a conflicting annotation blocks evidence. The observer records
  Pod-gone time per lease, loads the telemetry snapshot from
  `-device-release-snapshot` once per reconcile pass, and submits `/complete`
  or `/abort` with complete identity-bound evidence only when a fresh
  device-release sample is observed at or after Pod-gone. Single-namespace
  watches ignore leases whose identity cannot be proven to be in that
  namespace. Missing, stale, mismatched, or incomplete observations leave the
  active lease and its capacity committed; repeated completions replay or are
  rejected without returning capacity twice. Pod-only evidence is never
  synthesized. The admission service enforces the corresponding evidence age
  bound with `-evidence-max-age`.

A Running pod heartbeats its lease cadence; Succeeded completes an active lease
(or aborts a pending one), Failed/deleting aborts, and a missing pod UID is
aborted only after `-missing-grace`. Legacy leases without `pod_uid` are left
alone rather than guessed from pod names. Actions use deterministic request
IDs and exponential retry backoff. `-admission-token-env` selects the token
environment per role and `-admission-ca` is optional; credentials are never
logged. `-kubeconfig` must be explicit; when empty it uses in-cluster config
and never reads an implicit home kubeconfig. `-metrics-addr` exposes
action/error counters. In observer mode, a candidate Pod absence from the
informer snapshot is confirmed with a direct Kubernetes API GET of the
`namespace/name` identity from the live lease (or the previously observed pod
identity). The returned Pod UID is compared with the lease-bound UID: a cache
miss with the same UID keeps the Pod present, a recreated same-name Pod with a
different UID confirms the original UID is gone, and an API error, identity
mismatch, or conflicting lease annotation blocks release evidence. This is a
local controller/test path, not a real-cluster conformance claim.

The adapter conversion now copies the Kubernetes Pod UID into `model.Pod` and
remote lease requests include optional `pod_uid`, `duration_millis`, `device_id`,
and `partition_id` fields. Legacy callers that omit them remain compatible.

## Lease gate controller

`plugins/kube-scheduler/cmd/lease-gate-controller` enrols single-node GPU Pods
in the active closed-loop path. It watches Pods through a shared informer (or a
direct list with `-once`) and only processes non-DRA Pods that both request
`nvidia.com/gpu` or `nvidia.com/gpumem` (or raise them through the
`gpu-reconcile/*` annotations) and carry the scheduling gate
`gpu-reconcile/lease-bound`.

Required controller flags are `-admission-url` and `-card`; `-node` is optional
and auto-discovers the unique cluster node, failing closed when the node cannot
be determined. `-admission-token-env` names the environment variable holding
the owner bearer token (default `ADMISSION_TOKEN`), `-namespace` narrows the
Pod watch, and `-interval`, `-resync`, `-retry-base`, and `-retry-max` bound
reconcile timing and retry backoff. `-kubeconfig` must be explicit; an empty
value uses in-cluster configuration.

For each eligible Pod the controller creates or replays one admission lease
with a deterministic create request key, binds the real Pod UID, activates the
lease, writes `gpu-reconcile/lease-id`, `gpu-reconcile/lease-card-id`, and
`gpu-reconcile/lease-node`, and removes only the `gpu-reconcile/lease-bound`
gate. Annotation and gate-removal patches are JSON Patch documents with atomic
`test` operations on `metadata.uid` and `metadata.resourceVersion`; a changed
Pod or stale annotation keeps the gate and retries with bounded backoff. Before
bind, activation, and gate removal the controller verifies that the live lease
matches the Pod identity and request: Pod ID and UID, node, card, slices,
memory, and state. Delete, terminal, and missing-UID Pods never create a new
lease. The opt-in `-unscheduled-timeout` deletes an unscheduled Pod that still
holds a verified active or bound-pending lease (pending with the Pod UID and
identity bound), using UID and resourceVersion delete preconditions and
leaving the lease for the normal observer evidence path. A scheduled Pod,
terminal Pod, unbound pending lease, or conflicting lease identity is not
deleted. Each deletion increments
`lease_gate_controller_unscheduled_timeout_total{lease_state}` and logs the
`unscheduled_timeout` reason; zero disables the timeout and remains the
default. The controller owns no lease ledger and submits no terminal evidence.

The same binary can serve an optional mutating admission webhook for Pod
CREATE when `-webhook-listen`, `-webhook-cert`, and `-webhook-key` are set. It
decodes AdmissionReview and Pod objects strictly, rejecting duplicate keys and
unknown fields. With `-webhook-scheduler-name` unset (the gate-only path) it
adds `gpu-reconcile/lease-bound` only to GPU Pods that do not already carry
the gate; CPU Pods, DRA Pods, non-create requests, and non-Pod resources pass
through unchanged. With `-webhook-scheduler-name` set, matching GPU Pods get
the gate and `schedulerName` set to the configured closed-loop scheduler;
empty and `default-scheduler` values are treated as the default and rewritten.
A GPU Pod that explicitly requests another scheduler is denied unless
`-webhook-enforce-scheduler=false` or its labels match the explicitly
configured `-webhook-exemption-label key=value`; exempt Pods pass through
unchanged without enrollment. CPU and DRA Pods still pass through unchanged.
The webhook-only mode omits `-admission-url`.

`-metrics-addr` exposes `/metrics`, `/healthz`, and `/readyz` in
controller-only, webhook-only, and combined modes. The registry reports
`lease_gate_controller_ready`, `lease_gate_controller_reconcile_total{outcome}`,
`lease_gate_controller_webhook_requests_total{outcome}` (when webhook metrics
are enabled), and `lease_gate_controller_unscheduled_timeout_total{lease_state}`.
The controller is a single replica and single writer without leader election
or high availability; metrics and probes describe one process. Strict GPU
preemption is rejected fail-closed by the lease-aware extender with
`lease_preempt_unsupported` and counted by
`extender_preemption_rejections_total{method,reason}`.

The command is tested with `go test -race ./cmd/lease-gate-controller` in this
module using a fake Kubernetes client, an `httptest` active admission handler,
and admission-review fixtures. This is local controller/webhook evidence, not
real-cluster conformance.
