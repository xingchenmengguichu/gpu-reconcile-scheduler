# Regional plan delivery and convergence

Status: deterministic model defined by
[ADR 0035](../adr/0035-regional-plan-delivery-and-convergence.md). It composes
the [capacity ledger](capacity-ledger.md) with region-local lease authorities.
The model is in-memory and does not add a deployed controller, transport, or
storage backend.

## Ownership and flow

The local authority owns capacity and leases in its region. The controller
owns ledger quota reservations and plan delivery; it never creates or
terminates a local lease.

```text
Controller.Prepare
  -> ledger reserves regional capacity and tenant quota
  -> immutable Plan(region, reservation, epoch, plan_version)
Controller.Deliver
  -> LocalAuthority.Apply (all-or-none)
       accepted -> lease created -> ledger.Settle (reserved -> inuse)
       rejected -> ledger.Compensate (reserved -> free/quota available)
LocalAuthority.Release with evidence
  -> Controller.Terminate -> ledger.Release (inuse -> free/quota available)
```

## Fencing and idempotency

A plan is accepted locally only when its region matches, its epoch equals the
local epoch, and its plan version is newer than the last accepted plan. A
stale epoch or plan fails before capacity changes; a controller that reserved
ledger capacity for that rejected plan compensates the reservation.

`Prepare` validates the derived plan and lease identities before reserving
ledger capacity. `Deliver` submits settlement or compensation at the ledger's
current fenced epoch and plan version when those have advanced past the plan,
so a known rejection or lost result after an epoch bump still converges.

Applying the same plan ID and payload again returns the stored local result.
Reusing a plan ID with a different payload fails closed. An epoch bump fences
stale controllers while keeping existing local leases held. Local reports list
active leases in deterministic lease-ID order, and returned release evidence
is a copy.

## Failure and convergence

| Failure | Local state | Ledger state | Convergence path |
|---|---|---|---|
| Partition before delivery | Unchanged | Reservation held | Deliver later; or compensate/retry |
| Local reject (epoch/plan/capacity) | Unchanged | Reservation held | Controller compensates; capacity returns |
| Result lost after local apply | Lease active | Reservation held | Retry `Deliver`: local replays result, ledger settles |
| Partition before local release report | Lease released locally | In-use held | `Reconcile` reports missing/in-use gaps; retry `Terminate` with evidence |
| Local epoch bump after recovery | Lease state held | Old epoch in ledger | `SyncEpoch`, then new plan with newer version |
| Duplicate plan delivery | Same lease/result | Same settled position | Idempotent replay |

Reconciliation differences are reports, not automatic repairs. The model
requires an explicit retry or compensating operation so a stale or partitioned
planner cannot silently overwrite local state.

## Boundaries and verification

No distributed transport, persistent storage, leader election, multi-region
deployment, or HA is provided. A proposed controller, storage, transport, and
recovery contract is recorded in
[ADR 0038](../adr/0038-capacity-ledger-storage-and-controller-contract.md);
it is not adopted. Verification:

```bash
go test -race ./pkg/regionalplan
```

Tests cover reserve/deliver/settle/terminate, duplicate delivery, plan
conflicts, stale epoch compensation and recovery, compensation at the current
fenced epoch, oversized derived identifiers, capacity overflow rejection,
insufficient local capacity, lost result settlement, partitioned local release
convergence, evidence-copy isolation, deterministic reports, and invalid
evidence/plan rejection.
