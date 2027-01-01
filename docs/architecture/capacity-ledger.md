# Capacity and quota ledger

Status: deterministic core library defined by
[ADR 0033](../adr/0033-capacity-quota-ledger-and-regional-reconciliation.md).
It is not a deployed global ledger, controller, or storage backend. The local
lease authority remains the only creator and terminator of local leases.

## Accounts and entries

The ledger is an append-only double-entry book over two resources: whole
cards and memory MiB. Every transaction has one or more entries with an
account, resource, and signed delta; deltas must sum to zero for each resource.
Non-supply account balances never become negative.

| Account | Holds | Opening or mutation |
|---|---|---|
| `supply/<region>` | Negative regional capacity contra balance | Opening only |
| `free/<region>` | Available regional capacity | Reserve debits, release/compensate credits |
| `reserved/<region>/<tenant>` | Regional capacity reserved for a tenant | Reserve credits, settle/compensate debits |
| `inuse/<region>/<tenant>` | Regional capacity settled against active leases | Settle credits, release debits |
| `quota_supply` | Negative tenant-quota contra balance (separate from `supply/<region>`) | Opening only |
| `quota_available/<tenant>` | Tenant quota tokens ready to reserve or borrow | Opening, reserve debit, release/compensate/repay/transfer credit |
| `quota_reserved/<tenant>` | Tenant quota tokens reserved but not settled | Reserve credit, settle/compensate debit |
| `quota_inuse/<tenant>` | Tenant quota tokens settled into active leases | Settle credit, release debit |

Region, tenant, reservation, lease, and move identifiers are printable
non-space ASCII without `/`; a region named `quota` cannot collide with the
quota supply account. Composite transaction keys escape `%`, `:`, and `/` so
colon-bearing identifiers cannot collide across different region/reservation
splits.

The unit of account is capacity/quota, not billing, pricing, or fair-share
accounting. A transaction is immutable after append and carries an
idempotency key, optional reference ID, region, epoch, plan version, and time.

## Transaction flow

```text
open region/quota -- opening supply debit + free/quota credit
reserve -- free -> reserved and quota_available -> quota_reserved
settle -- reserved -> inuse and quota_reserved -> quota_inuse
release -- inuse -> free and quota_inuse -> quota_available
compensate -- reserved -> free and quota_reserved -> quota_available
borrow / transfer -- quota_available/lender -> quota_available/borrower
repay -- quota_available/borrower -> quota_available/lender
```

A regional transaction is accepted only at the region's current epoch and a
positive plan version not older than the last accepted plan. A stale epoch or
older plan fails closed before balances change. An idempotent replay with the
same key and canonical payload returns the stored transaction even after the
epoch or plan advances; a reused key with a different payload fails closed.

## Reconciliation

`Coordinator.Reconcile` accepts a regional report at an epoch and returns
deterministic differences. It checks:

- stale or unknown region epochs fail closed;
- settled active leases missing from the report or unexpected local active
  leases;
- per-lease tenant, card, and memory mismatches;
- active in-use and pending reserved aggregate balances against ledger
  positions, including tenants that only hold an unsettled reservation;
- an identical `Reserve` retry after settlement or compensation replays the
  stored transaction without changing reservation state.

Differences are reports, not automatic mutations. A local authority and the
ledger must resolve them through the existing lease/evidence path or an
explicit compensation transaction; the library never creates or releases a
local lease.

## Boundaries and verification

The library and coordinator are in-memory deterministic models. They do not
provide persistence, crash recovery, a network protocol, cross-cluster
transport, authentication, or HA. A proposed storage, schema, controller, and
retention contract is recorded in
[ADR 0038](../adr/0038-capacity-ledger-storage-and-controller-contract.md);
it is not adopted and adds no dependency, service, or deployment. A future
controller needs owner approval of that contract and owner-gated validation.

Local verification:

```bash
go test -race ./pkg/capacityledger
```

Tests cover balanced entries, non-negative balances, opening immutability,
idempotent replay and conflicts, epoch and plan fencing, quota borrow,
repayment, transfer, regional capacity isolation, collision-safe identifiers
and account keys, reservation-only reconciliation tenants, concurrent
reservation without double spend, ledger/local reconciliation gaps, and
capacity conservation across a multi-region lifecycle.
