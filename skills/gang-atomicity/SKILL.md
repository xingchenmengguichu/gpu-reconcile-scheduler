---
name: gang-atomicity
description: Design or review all-or-nothing gang placement. Use when adding a gang executor, a gang feature gate, or partial-bind recovery.
---

# Gang atomicity

## When to use

- Implementing or reviewing gang placement.
- Changing gang placement or adding a gang feature gate.
- Handling a partial bind, a mid-gang eviction, or a gang timeout.
- Writing a scenario where a group of pods must land together.

## Procedure

1. Read `docs/architecture/overview.md` and `pkg/execute/execute.go`.
2. Define the gang: member IDs, size, placement constraints, and the timeout budget.
3. Reserve every member before the first bind. A reservation holds capacity without opening an active lease.
4. Bind in a deterministic order. Create one lease per member and record one audit event per transition.
5. On any failure, release every reservation and every lease opened for the gang. The result is all members or none.
6. Make the failure path idempotent. A retry after a rollback must not double-release capacity.
7. Test: success, one member too large, mid-gang eviction, timeout, duplicate member, retry after rollback.
8. Record the outcome in the audit trail. A gang failure without a reason is a defect.

```bash
go test ./pkg/gang ./pkg/execute ./pkg/lease
go run ./cmd/gpu-reconcile-scheduler sim -scenario gang
```

`pkg/gang` implements `PlanPlacements` (all-or-none on a card copy), `Reserve`
(rollback on failure), `Activate`, and `Unreserve`. It is a planning library,
not a scheduler wiring; the reference core still has no gang controller.

## Pitfalls

- Binding members as they are found. That is a partial gang, not a gang.
- Holding reservations with no expiry. A failed gang then leaks capacity.
- Treating a gang as one pod with a larger request. Feasibility and leases are per member.
- Rolling back leases but not the directory, or the reverse.
- Releasing a lease twice because the rollback path runs on every retry.
- Shipping a gang feature gate before the failure tests exist.

## Code pointers

- `pkg/gang/gang.go`
- `pkg/execute/execute.go`
- `pkg/lease/lease.go`
- `pkg/model/types.go`
- `pkg/feasibility/feasibility.go`

## Evidence

- `docs/architecture/overview.md`
- `evidence/idle-reclaim.md`
- `evidence/boundaries.md`
