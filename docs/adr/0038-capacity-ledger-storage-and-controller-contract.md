# 0038: Capacity ledger storage and regional controller contract

- Status: Proposed
- Date: 2027-01-01

## Context

`pkg/capacityledger` and `pkg/regionalplan` are deterministic in-memory models.
They establish double-entry conservation, idempotent replay, region epoch and
plan fencing, compensation, and reconciliation differences, but they do not
provide durable storage, a controller process, authenticated transport, or
crash recovery. The active local lease authority remains the single-writer
file journal or optional etcd backend behind `serve`; it must not absorb a
global ledger or regional planner state.

A deployed regional or multi-cluster layer needs one explicit contract before
any dependency, database service, CRD, or controller binary is added.

## Decision

### Ownership boundary

Keep three stores and authorities separate:

| Layer | Authority | State | Forbidden |
|---|---|---|---|
| Region-local lease authority | One region process | Local leases, immutable identities, transition history, terminal evidence, journal revision/epoch | Creating or mutating global ledger rows directly |
| Global capacity/quota ledger | One logical ledger store | Opening capacity, quota balances, reservations, plans, settlements, compensations, releases, outbox | Creating, activating, or terminating a local lease |
| Regional plan controller | One controller process per ledger scope | Prepared and delivered plans, retry state, reconciliation reports, outbox deliveries | Treating a plan as a local lease or silently overwriting local state |

The controller reserves and settles ledger positions, delivers fenced plans,
and reconciles local observations. A local authority accepts a plan only when
its region matches, its epoch equals the local epoch, and its plan version is
newer than the last accepted plan. A stale or conflicting plan fails closed or
remains an explicit pending reconciliation difference.

### Proposed durable schema

The preferred implementation is a relational store with unique constraints,
foreign keys, transactions, and optimistic version checks. A concrete
database and driver remain owner-gated; no database dependency or service is
adopted by this decision. The schema contract contains at least:

| Relation | Purpose | Required constraints |
|---|---|---|
| `regions` | One row per region; current epoch, plan version, optimistic version | Primary key `region_id`; `epoch >= 0`; `plan_version >= 0`; epoch and plan version may only increase |
| `transactions` | Append-only ledger transaction header | Primary key `transaction_id`; unique `idempotency_key`; payload hash; region foreign key when region-scoped; `at_millis >= 0` |
| `entries` | Append-only balanced entries | Primary key `(transaction_id, line_no)`; foreign key to `transactions`; `delta <> 0`; no update or delete privileges |
| `accounts` | Current account/resource projection | Primary key `(account, resource)`; `resource in ('cards','memory_mib')`; non-negative balance except opening supply accounts |
| `reservations` | Reservation lifecycle and local lease binding | Primary key `reservation_id`; region foreign key; status in `reserved`, `settled`, `compensated`, `released`; resources non-negative and not both zero; optimistic `version` |
| `plans` | Fenced regional plans | Primary key `plan_id`; region foreign key; `(region_id, reservation_id)` uniqueness; epoch and plan version positive; payload hash |
| `ledger_leases` | Projection of settled local lease positions | Primary key `lease_id`; region and reservation foreign keys; status in `active`, `released`; optimistic `version` |
| `reconciliation_reports` | Latest accepted local report per region/epoch | Primary key `(region_id, epoch, report_id)`; JSON payload hash; bounded size |
| `outbox` | Transactional delivery work | Primary key `outbox_id`; aggregate/type/payload; unique idempotency key; retry count; nullable delivery timestamp |

Key invariants must be enforced by database constraints and one transaction,
not only by a background scan:

- Each resource is balanced to zero for every accepted transaction.
- Non-supply account balances never go negative; supply accounts can only be
  debited by opening transactions.
- An idempotency key becomes effective once; an identical canonical payload
  returns the stored transaction even after epoch or plan advancement, while a
  changed payload fails closed.
- Region epoch and plan version are monotonic; stale epochs and older plans
  fail before balance mutation.
- Reservation and lease statuses are absorbing when terminal; immutable
  transaction and entry rows reject update and delete operations.
- A local lease ID maps to at most one ledger projection row; a device or card
  has at most one active occupancy in the local authority, not in this ledger.

All external query values use parameter binding. No SQL or query DSL is built
by string concatenation. List operations require a maximum page size and
either keyset or bounded offset pagination; unbounded scans are rejected.

### Controller, outbox, and recovery contract

- `Prepare` writes the reservation, plan, and outbox row atomically when an
  outbox delivery is required; a lost response is resolved by re-reading the
  idempotency key and plan identity.
- `Deliver` retries the same plan ID and payload; the local authority replays
  the stored result. Settlement and compensation use the ledger's current
  fenced epoch and plan version when those have advanced past the plan.
- Delivery and payment-like steps are not distributed transactions. After a
  commit-uncertain result, the controller queries both sides and either
  replays idempotently or records a reconciliation difference; it never
  decrements or returns capacity twice.
- Outbox workers deliver at least once and consumers deduplicate by immutable
  plan, reservation, lease, and evidence identities. Failed deliveries remain
  visible with bounded retry metadata.
- Reconciliation compares the local authority's report at its current epoch
  with ledger positions. Differences are immutable reports; repair requires an
  explicit retry or compensation, never a silent overwrite.
- Transport requires authenticated, encrypted calls and per-caller identity;
  credentials come from the environment or a secret store and never from
  source, documentation, tests, or logs.

### Migration, retention, and backup

- Schema changes are forward-only, versioned migrations; destructive changes
  require an owner-approved migration and backup plan.
- Transactions, entries, terminal statuses, and reconciliation reports are
  retained for audit; archival may move old rows only with checksum and
  verification. Compaction must not remove the proof of terminal release or
  double-spend prevention.
- Backup restore must verify ledger balance, account non-negativity, region
  fencing, and idempotency uniqueness before serving. The local journal backup
  and restore path remains separate.

## Alternatives

| Option | Why not the default | What would make it acceptable |
|---|---|---|
| Extend the local JSON journal | Couples local lease authority with global accounting and loses relational cross-entity constraints | Rejected without a new decision |
| etcd as the ledger store | CAS and watch are available, but joins, queries, pagination, and multi-row accounting constraints require application-maintained indexes | Only with an explicit proof of equivalent uniqueness, ordering, fencing, and recovery constraints |
| Event log with materialized views | Gives ordered history but adds broker operation, duplicate handling, and projection lag | Only with explicit idempotent consumers, replayable projections, and owner-approved operations |
| Relational store | Directly expresses uniqueness, foreign keys, balance constraints, optimistic versions, and transactional outbox | Preferred candidate; backend, driver, deployment, and migration remain owner-gated |

## Scope and approval gates

This ADR is proposed only. It adds no dependency, database client, server,
CRD, deployment manifest, or controller binary. Root `pkg/` remains
dependency-free. Implementing any part requires an owner-approved storage
selection, a separate nested module or controller decision if a new binary is
needed, and tests for partition, stale epoch, duplicate plan, commit-uncertain,
lost result, compensation, backup, and restore. The local single-writer active
loop and `v0.0.8` release surface remain unchanged until that approval.

The deterministic multi-region model and adapter tests may proceed without a
database dependency only inside the existing in-memory packages and
experiments, with `claim_grade=false` and no deployed-controller claim.

## Consequences

- Storage, controller, and transport decisions become reviewable before any
  new dependency or service is introduced.
- The active local lease authority keeps its single-writer and evidence-gated
  semantics; global accounting remains a separate projection with explicit
  fencing and reconciliation.
- Actual persistence, multi-region deployment, high availability, and
  production performance remain open owner-gated work.
