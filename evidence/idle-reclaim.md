# Idle occupancy and reclaim

## Claim

Every occupancy is a lease with a terminal state. Idle reclaim removes occupancy that no longer has work and returns its capacity. In the reference demo, one 2 GiB lease expires after the idle window and measured free memory returns from 6144 to 8192 MiB. In the controlled study, idle occupancy falls from 26.9% to 0.

## Setup

| State | Entered when | Capacity returned by |
|---|---|---|
| Pending | Defined for a future reservation phase | Nobody; the lease holds nothing |
| Active | `Acquire` opens the lease on bind | Not yet |
| Released | The workload completes | The executor |
| Expired | Idle reclaim passes the idle window | The executor |
| Failed | Eviction | The executor |

The current `Acquire` path creates an active lease directly. Pending exists in the type set but is not produced by the reference executor.

`Executor.Reclaim` scans active leases, expires those whose last active time is at least the idle window in the past, and releases their slices and memory back to the directory in the same operation. `LeaseManager.Reclaim` only changes the lease record; the executor is the caller that returns capacity.

The reference demo binds one 2 GiB pod on an 8 GiB card, advances the clock past the idle window, and reclaims. The 26.9% figure comes from the research matrix and uses a larger trace.

## Result

| Measurement | Before | After |
|---|---|---|
| Idle occupancy, controlled study | 26.9% | 0 |
| Reference demo: active leases | 1 | 0 |
| Reference demo: measured free memory | 6144 MiB | 8192 MiB |

The demo shows the full transition: bind opens an active lease and subtracts 2 GiB; reclaim expires the lease and returns the same 2 GiB. The controlled study measures the idle share over a larger trace.

## Boundary

- The lease store is in memory. A restart loses every lease, including active ones.
- `LeaseManager.Reclaim` alone does not update the directory; use `Executor.Reclaim` when capacity must be returned.
- The idle window is a policy input. A short window can reclaim work that is slow to report; a long window keeps capacity idle.
- The 26.9% result comes from the research matrix, not from the reference demo.
- The reference core has no production reclaim controller, no persistence, and no leader election.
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
