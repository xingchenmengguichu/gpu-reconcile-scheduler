# 0033: Capacity and quota ledger with regional fencing and reconciliation

- Status: Accepted
- Date: 2026-12-31

## Context

The active loop has one local lease authority per cluster. A regional or global
planner cannot create or release those leases, but it still needs a durable,
auditable record of capacity and quota allocations, reservations, transfers,
borrowings, compensation, and reconciliation gaps. The existing `pkg/ledger`
is a frozen fairness allocator with a negative wiring result; it is not a
capacity ledger.

## Decision

Add `pkg/capacityledger` as a dependency-free deterministic library for the
capacity/quota accounting layer:

- every ledger transaction is append-only and balanced per resource (`cards`
  and `memory_mib`) across debit and credit entries;
- account balances outside opening supply accounts never go negative;
- transactions carry an idempotency key; a replay with the same canonical
  payload returns the stored transaction and a reused key with another payload
  fails closed; retries remain idempotent after epoch or plan changes;
- regional transactions require a current region epoch and a positive plan
  version; stale epochs and older plan versions fail closed, and epochs/plans
  only increase;
- account names are deterministic: regional `free`, `reserved`, and `inuse`
  capacity accounts; tenant `quota_available`, `quota_reserved`, and
  `quota_inuse` quota-token accounts; opening `supply` accounts and the
  separate `quota_supply` account are the only negative balances; identifiers
  reject `/`, and composite transaction keys escape separators;
- a coordinator model exercises reserve, settle, release, compensate,
  borrow, repay, transfer, and region-level reconciliation over the ledger
  without creating or releasing local leases itself;
- reconciliation compares a regional report at its current epoch with settled
  ledger positions and reports deterministic differences; a mismatched epoch
  returns only a fail-closed epoch difference.

## Scope boundaries

This decision adds a deterministic core library and model tests only. It does
not add a database, CRD, controller, network protocol, production global
planner, or cross-cluster deployment. It makes no multi-cluster or HA claim.
A future controller or storage backend must add persistence, transaction
recovery, and owner-gated multi-cluster validation in a separate decision.

## Consequences

- Capacity and quota accounting can be tested deterministically for
  conservation, no double spend, stale-epoch rejection, and reconciliation
  gaps before any distributed integration.
- The local lease authority remains unchanged: ledger reservations and
  settlements are projections over local evidence, not lease ownership.
- `pkg/ledger` stays frozen as fairness history; new work uses
  `pkg/capacityledger` for capacity/quota accounting.
