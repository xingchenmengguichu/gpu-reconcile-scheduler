---
name: lease-lifecycle
description: Change or review lease states, reclaim, eviction, and completion. Use when editing pkg/lease, pkg/execute, or the idle window.
---

# Lease lifecycle

## When to use

- Editing `pkg/lease/lease.go` or the release paths in `pkg/execute/execute.go`.
- Adding a state, a transition, or a reclaim policy.
- Diagnosing a lease leak, a double release, or capacity that stays held.
- Changing the idle window or the executor's completion behavior.

## Procedure

1. Read `evidence/idle-reclaim.md` and `docs/interfaces/README.md`.
2. Keep the state set explicit: pending, active, released, expired, failed.
3. On acquire, record the pod, placement, start time, last active time, memory, slices, and tenant.
4. On completion, release to released. On eviction or bind failure, release to failed. On idle reclaim, expire to expired.
5. Return capacity exactly once. Check the current state before a manual release.
6. Emit an audit event for every transition. Include the lease ID, pod ID, card ID, time, and reason.
7. Test: acquire, complete, evict, reclaim at the boundary, reclaim before the boundary, unknown ID, double release.
8. Keep the idle calculation on one clock source. Log the sample time.

```bash
go test ./pkg/lease ./pkg/execute
go run ./cmd/sim -scenario reconcile
```

## Pitfalls

- Releasing a lease but not the directory, or the reverse.
- Expiring a pending lease that never became active.
- Reclaiming an active lease whose last activity is older than the window only because the workload does not report.
- Allowing a second release to overwrite a terminal state silently.
- Reusing a lease ID after a release.
- Assuming the in-memory store survives a restart. It does not.

## Code pointers

- `pkg/lease/lease.go`
- `pkg/execute/execute.go`
- `pkg/model/types.go`
- `pkg/model/interfaces.go`
- `pkg/evaluate/evaluate.go`

## Evidence

- `evidence/idle-reclaim.md`
- `evidence/governance-ledger.md`
- `evidence/boundaries.md`
