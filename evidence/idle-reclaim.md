# Idle occupancy and reclaim

## Claim

Every occupancy is a lease with a terminal state. Idle reclaim removes occupancy that no longer has work. In the controlled study, idle occupancy falls from 26.9% to 0.

## Setup

| State | Entered when | Capacity returned by |
|---|---|---|
| Pending | Defined for a future reservation phase | Nobody; the lease holds nothing |
| Active | `Acquire` opens the lease on bind | Not yet |
| Released | The workload completes | The executor |
| Expired | Idle reclaim passes the idle window | The caller |
| Failed | Eviction | The executor |

The current `Acquire` path creates an active lease directly. Pending exists in the type set but is not produced by the reference executor.

Reclaim scans active leases and expires those whose last active time is at least the idle window in the past. It changes the lease record. Returning the slices and memory to the directory is the caller's job; the reference executor does it on eviction and completion, not on a direct `Reclaim` call.

The reference demo does not print an idle ratio. It opens leases on bind and exposes the state machine and reclaim API. The 26.9% figure comes from the research matrix.

## Result

| Measurement | Before | After |
|---|---|---|
| Idle occupancy, controlled study | 26.9% | 0 |
| Reference demo | Leases open on bind; terminal transitions are not printed | No ratio printed |

The demo is qualitative because the scenario is small and deterministic. It shows lease creation; the terminal transitions are covered by the API and the tests, not by a printed ratio.

## Boundary

- The lease store is in memory. A restart loses every lease, including active ones.
- A direct `Reclaim` call marks a lease expired but does not update the directory. The caller must return capacity.
- The idle window is a policy input. A short window can reclaim work that is slow to report; a long window keeps capacity idle.
- The 26.9% result comes from the research matrix, not from the reference demo.
- The reference core has no production reclaim controller, no persistence, and no leader election.
- A crashed runtime that never reports again depends on the lease expiry policy; the page does not claim that every idle source is covered.

## Reproduce

```bash
make demo
go run ./cmd/sim -scenario reconcile
```

The demo opens leases on bind. To inspect the reclaim path directly:

```go
leases := lease.New()
opened := leases.Acquire(pod, placement, nowMS)
reclaimed := leases.Reclaim(nowMS+idleAfterMS, idleAfterMS)
// Reclaim changes the lease state; the caller returns capacity to the directory.
```

The implementation is in `pkg/lease/lease.go`. The executor releases capacity on completion and eviction in `pkg/execute/execute.go`.
