# Idle occupancy and reclaim

## Claim

Every occupancy is a lease with a terminal state. Idle reclaim removes occupancy that no longer has work and returns its capacity. In the reference demo, one 2 GiB lease expires after the idle window and measured free memory returns from 6144 to 8192 MiB.

## Setup

| State | Entered when | Capacity returned by |
|---|---|---|
| Pending | `Reserve` opens a reservation before PreBind | `Unreserve` or idle reclaim |
| Active | `Acquire` opens the lease on bind | Not yet |
| Released | The workload completes | The executor |
| Expired | Idle reclaim passes the idle window | The executor |
| Failed | Eviction or a failed PreBind | The executor |

`Reserve` creates a pending lease; `Activate` promotes it to active. `Acquire` creates an active lease directly for the bind path without a reservation phase.

`Executor.Reclaim` scans active and pending leases, expires those whose last active time is at least the idle window in the past, and releases their slices and memory back to the directory in the same operation. `LeaseManager.Reclaim` only changes the lease record; the executor is the caller that returns capacity.

The reference demo binds one 2 GiB pod on an 8 GiB card, advances the clock past the idle window, and reclaims it.

## Baseline

The baseline is the same lease without calling `Executor.Reclaim`: the lease
stays active and measured free memory remains 6144 MiB. The tested path calls
reclaim after the idle window. The lease, pod, card, and clock are identical.

## Result

| Measurement | Before | After |
|---|---|---|
| Reference demo: active leases | 1 | 0 |
| Reference demo: measured free memory | 6144 MiB | 8192 MiB |

The demo shows the full transition: bind opens an active lease and subtracts 2 GiB; reclaim expires the lease and returns the same 2 GiB. A larger controlled trace is not reproduced in this repository.

## Boundary

- The reference demo and library default lease store are in memory; the shipped single-writer `serve -journal` admission service persists leases through the journal and runs its background reclaim/compaction loop ([persistence and HA](../docs/architecture/persistence-ha.md)). Cards, events, and metrics still reset.
- `LeaseManager.Reclaim` alone does not update the directory; use `Executor.Reclaim` when capacity must be returned.
- The idle window is a policy input. A short window can reclaim work that is slow to report; a long window keeps capacity idle.
- The reference core and `serve` are single-host single-writer designs, not a multi-host HA controller; there is no leader election or distributed fencing.
- A crashed runtime that never reports again depends on the lease expiry policy; the page does not claim that every idle source is covered.

## Reproduce

```bash
make demo
go run ./cmd/gpu-reconcile-scheduler sim -scenario reclaim
```

Expected line:

```text
scenario=reclaim active_before=1 reclaimed=1 free_mib=6144->8192
```

The lease store is in `pkg/lease/lease.go`. Capacity return on completion, eviction, and reclaim is in `pkg/execute/execute.go`.
