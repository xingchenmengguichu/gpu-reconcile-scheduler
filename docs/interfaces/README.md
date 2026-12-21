# Interfaces

Seven interfaces connect the scheduling stages. They are defined in `pkg/model/interfaces.go` and use the types in `pkg/model/types.go`.

```go
type Directory interface {
    Snapshot() Snapshot
    Card(id string) (Card, bool)
}

type Reconciler interface {
    Check(pod Pod, card Card) Decision
}

type Feasibility interface {
    Fits(pod Pod, card Card) bool
}

type Scorer interface {
    Score(pod Pod, card Card) float64
}

type Executor interface {
    Bind(pod Pod, placement Placement, nowMillis int64) Lease
    Reserve(pod Pod, placement Placement, nowMillis int64) Lease
    Activate(leaseID string, nowMillis int64) bool
    Unreserve(leaseID string, nowMillis int64) bool
    Evict(leaseID, reason string, nowMillis int64) bool
    Reclaim(nowMillis, idleAfterMillis int64) []Lease
}

type LeaseManager interface {
    Acquire(pod Pod, placement Placement, nowMillis int64) Lease
    Release(id string, state LeaseState, nowMillis int64) (Lease, bool)
    Reclaim(nowMillis, idleAfterMillis int64) []Lease
}

type Evaluator interface {
    Record(event Event)
    Metrics() Metrics
}
```

## Contracts

| Interface | Contract | Invalid input |
|---|---|---|
| Directory | `Snapshot` returns a copy; later mutations do not change it. `Card` reports whether the card exists. | Unknown card returns the zero value and `false` |
| Reconciler | Pure decision. Reads the pod and the card; does not bind, acquire a lease, or mutate the directory. | A stale card is rejected, never admitted by default |
| Feasibility | Hard constraints only: freshness, free slices, declared memory. Optional `FormPolicy=strict` additionally requires `timeslice` sharing or an exclusive empty full-card `whole`/`vgpu` request that reserves all card slices with a positive memory request no larger than card capacity (`form_policy` rejection); the normal gate margin/freshness/measured-free check still applies to that memory request. Zero/`legacy` preserves the original rule. A score cannot override it. | A stale or too-small card, or a strict form-policy violation, returns `false`; empty/unknown forms fail in strict mode |
| Scorer | Higher is better. Pure function of the pod and the card. Deterministic for equal inputs. | A missing weight means that signal contributes zero |
| Executor | `Bind` validates and updates the directory atomically, opens an active lease, and records admission. `Reserve` holds capacity with a pending lease. `Activate` moves a pending lease to active after PreBind. `Unreserve` rolls a pending lease back and returns capacity. The concrete `execute.Executor` also exposes `Abort` to release an active or pending lease after a bind failure; it is not part of the `Executor` interface. `Evict` releases an active lease and returns capacity. `Reclaim` expires idle leases and returns their capacity in one operation. | `Bind` returns a zero lease for an unknown card or insufficient capacity; `Evict` returns `false` for an unknown or non-active lease; `Activate` and `Unreserve` return `false` for a lease in the wrong state |
| LeaseManager | The interface's `Acquire` creates an active lease and `Release` moves an active or pending lease to a terminal state. The concrete `lease.Manager` additionally exposes `Reserve`, `Activate`, `Claim`, `Snapshot`, and `Restore`; `lease.Store` adds an opt-in single-writer JSON journal and a reload-before-admit conflict check. `Reclaim` expires active or pending leases idle for at least the window; it changes lease state only. | `Release` returns `false` for an unknown ID, a non-terminal target state, or a lease already in a terminal state |
| Evaluator | `Record` appends an audit event. `Metrics` returns a copy. | A zero event is still recorded |

## State machine

![Lease lifecycle](../assets/lease-states.svg)

`LeasePending` is created by `Manager.Reserve` and promoted to active by
`Manager.Activate`; `Acquire` creates an active lease directly. A reservation
protocol that needs a pending phase uses `Reserve`/`Activate`/`Release` and must
test every transition. `Executor.Reserve`, `Executor.Activate`, and
`Executor.Unreserve` wrap those methods and keep the directory and the lease in
step. Active leases carry an optional activation timestamp used by the shared
snapshot overlay: pending leases always overlay, and active leases overlay a
sample when their activation timestamp (or start timestamp for direct-acquire
or legacy leases without one) is at or after the sample timestamp, with a
same-millisecond timestamp treated conservatively as post-sample.

Capacity return and the terminal state are two sides of the same transition. `Executor.Evict`, `Executor.Complete`, and `Executor.Reclaim` update the directory and the lease together. A direct `LeaseManager.Release` or `LeaseManager.Reclaim` updates only the lease record; use the executor when capacity must be returned. `Release` rejects a lease that is already terminal; the executor checks the active state before completion or eviction.

## Type notes

| Type | Fields that matter to a decision |
|---|---|
| `Card` | `SliceCount`, `UsedSlices`, `MemoryMiB`, `DeclaredFreeMiB`, `MeasuredFreeMiB`, `MeasuredUsedMiB`, `MeasuredAtMillis`, `Stale`, `Form`, optional `UUID`, optional `PCIAddress` |
| `Pod` | `Slices`, `MemoryMiB`, `DurationMillis`, `DeadlineMillis`, `Tenant`, `Sensitive` |
| `Lease` | `ID`, `PodID`, `Placement`, `State`, `StartMillis`, optional activation timestamp, `LastActiveMillis`, `MemoryMiB`, `Slices`, `Tenant` |
| `Decision` | `Admit`, `Reason` |
| `Metrics` | Admission, rejection, startup failure, completion, deadline, reclaim, and gap counters |

`GapMiB()` returns declared free memory minus measured free memory. A positive value means the declared view overstates free capacity. `MeasuredAtMillis` is the sample time; the gate rejects a sample older than the configured max age or later than the scheduling clock, and a card with no timestamp is stale when the age check is enabled. Optional `Form`, `UUID`, and `PCIAddress` are additive metadata; strict form enforcement is opt-in, and card identity validation lives in `pkg/model/identity.go` (UUID globally unique, PCI node-local). `pkg/cardownership` adds a static `dra`/`lease` ownership manifest used by DRA/admission/extender/adapter policy paths without changing the seven interfaces.

## Error handling

The interfaces return values, not errors. A rejection is a `Decision` with `Admit=false` and a reason, a feasibility failure is `false`, and a missing lease is a `false` boolean. This keeps the core loop branch-free at the call site and makes the reason part of the audit record.

A caller that needs an error channel wraps the interface. The core does not introduce one for an expected scheduling outcome.

## Compatibility

- The interfaces are stable within a major version.
- Adding a method is a breaking change for every implementation. Open an RFC before it.
- Changing a signature, a field meaning, or a default is a behavior change. It needs a test, a documentation update, and an evidence review.
- The configuration keys in `pkg/config/config.go` follow the same rule.

`pkg/plugin` composes these interfaces into the scheduler lifecycle: Filter, Score, Reserve, PreBind, Unreserve, and a Bind callback. The core never calls the Kubernetes API.

`LeaseManager` also exposes `Snapshot` and `Restore` for a persistence adapter. `Restore` is for a process restart, not for multi-replica coordination; HA still needs leader election and a linearizable shared store (the same-host advisory lock covers one shared journal only).

## Where the implementations live

| Interface | Implementation |
|---|---|
| Directory | `pkg/directory/directory.go` |
| Reconciler | `pkg/reconcile/reconcile.go` |
| Feasibility | `pkg/feasibility/feasibility.go` |
| Scorer | `pkg/scoring/scoring.go` |
| Executor | `pkg/execute/execute.go` |
| LeaseManager | `pkg/lease/lease.go` |
| Evaluator | `pkg/evaluate/evaluate.go` |

`execute.Executor` also has a `Complete` method that releases an active lease after a successful run. It is a concrete method, not part of the interface.

The reference simulator wires the implementations in `pkg/scenarios/scenarios.go`.
