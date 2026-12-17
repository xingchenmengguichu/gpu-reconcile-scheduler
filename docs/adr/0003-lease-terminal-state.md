# 0003: Lease as an occupancy contract

- Status: Accepted
- Date: 2026-12-12

## Context

A bind record says a pod was placed. It does not say whether the pod still has work, who returns the capacity, or what happens when a runtime disappears. Capacity can stay occupied with no terminal state.

## Decision

Every occupancy is a lease with an owner, a placement, a start time, and a state. The states are pending, active, released, expired, and failed. `Executor.Complete`, `Executor.Evict`, and `Executor.Reclaim` move the lease and return capacity in one operation.

## Alternatives

- Keep bind records and garbage-collect from pod watches. Rejected: a watch can miss an event, and the capacity return is implicit.
- Let the caller release capacity after a reclaim. Rejected: a caller can forget, and the lease would expire while still holding memory.
- Persist leases in the core. Deferred: the reference core is in-memory; persistence needs a storage design and an RFC.

## Consequences

- Every occupancy has one exit and one capacity return.
- Update 2026-12-15: a restart loses in-memory leases unless the opt-in single-writer journal is used; `RestoreFromJournal` and the `recover` CLI rebuild occupancy and reclaim before serving.
- A production controller still needs multi-host leader election and distributed fencing; the journal's same-host advisory lock, epoch guard, and revision check are not a distributed lock (future work).
