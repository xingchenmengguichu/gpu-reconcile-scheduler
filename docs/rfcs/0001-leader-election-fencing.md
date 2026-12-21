# 0001: Leader election and distributed fencing for the lease journal

- Status: Draft; owner selected etcd transactions and dual deployment modes on 2026-12-17 (no HA claim until acceptance)
- Date: 2026-12-15 (decision records updated 2026-12-17)
- Scope: multi-replica lease admission, reclaim, and journal ownership
- Tracking: [G-26](../operations/gap-register.md); related [persistence and HA boundary](../architecture/persistence-ha.md) and [ADR 0003](../adr/0003-lease-terminal-state.md)

## Summary

The active repository has a JSON lease journal with atomic replacement, an
ordered-handoff epoch guard, and a same-host advisory writer lock plus monotonic
revision guard. Those guards make restart, ordered handoff, and concurrent
writers sharing one lock-honoring filesystem safe. They do not provide multi-host
leader election or distributed fencing: two replicas on separate hosts can still
admit from the same stale snapshot and overcommit a card.

This RFC defines the failure model, the minimum safety requirements, the storage
options, and the acceptance tests that must be recorded before the project may
claim multi-replica consistency or high availability. The owner selected etcd
v3 transactions and dual serve/adapter authority modes on 2026-12-17 (D1–D6);
the `SnapshotBackend`/`backends/etcd` implementation, `serve-etcd`, Helm render
mode, and direct adapter mode exist as local implementations with local tests.
The owner-cluster two-replica validation remains blocked by the owner
environment, so this RFC makes no HA claim.

## Failure model

Consider two replicas A and B sharing a lease store:

1. A is the current writer and reads card C with one free slice.
2. A pauses before writing the admission for pod P1.
3. A's ownership expires; B becomes the writer and admits pod P2 on C.
4. A resumes and writes or executes its earlier decision for P1.

The result is two admissions for one slice. The same interleaving applies to
reclaim, completion, eviction, compaction, and any other state transition. An
in-process mutex, a local file lock, or a remote `Renew` call alone does not stop
step 4: the old process can still reach local code or a different storage client
after its ownership was lost.

A Kubernetes `Lease` object is useful for choosing a holder and renewing
ownership, but it is not a fencing token. A paused old holder can resume after a
new holder is elected. Correctness requires that every state-changing operation
carries a token that the authoritative storage checks atomically with the
mutation, or that every downstream side effect rejects a stale token before
acting. Clock skew, process pauses, network partitions, and ambiguous renew
responses must all fail closed.

## Requirements

- **R1 Ownership.** At most one writer epoch may commit mutations. Ownership can
  move only through a recorded term/epoch transition.
- **R2 Linearizable compare-and-swap.** The authoritative store must atomically
  validate the caller's epoch/revision and apply the mutation. A read followed
  by a separate write in process memory is not sufficient.
- **R3 Fencing on every mutation.** Admission, activation, unreserve, abort,
  completion, eviction, reclaim, and compaction must all check the token before
  any side effect. A stale token must return a fenced error without mutation.
- **R4 Fail closed.** If ownership or commit outcome is uncertain, the replica
  must stop serving and must not write the journal or call mutating hooks until
  it reacquires ownership or reconciles from the authoritative store.
- **R5 Restart and handoff.** A new writer reads the latest committed state,
  rebuilds occupancy, runs reclaim under its token, and only then serves. Local
  journal files are not authoritative in a multi-host mode.
- **R6 Observability.** Expose current holder identity, epoch/revision, renew or
  commit failures, and fenced rejections; never log credentials or tokens.
  Partial status: the single-writer file implementation exposes epoch/revision
  and an optional operator-supplied `holder` label on `/status` and
  `admission_journal_holder_info`, plus `admission_fenced_total`,
  `admission_stale_writer_total`, and `admission_commit_uncertain_total`
  counters. The etcd backend adds election-session ownership, persistent fence
  terms, `ErrFenced`/`ErrOutcomeUnknown`, and local real-etcd tests; direct
  adapter mode exposes ownership-loss latching. The `holder` label remains
  observability metadata, not proof of a cluster-validated HA deployment.
- **R7 Evidence gate.** G-26 closes only with tests against the real chosen
  storage primitive, including process pause/failure injection, and a recorded
  deployment configuration. Synthetic mocks alone do not satisfy the gate.
- **R8 Compatibility.** The existing single-writer file backend remains the
  default and is never silently treated as multi-replica safe. Moving a journal
  to a new backend is an explicit migration.

## Implemented guards, etcd path, and test references

The repository implements same-host/ordered-handoff file guards, plus the local
etcd backend and adapter/server paths. They do not yet satisfy the full R1–R7
acceptance evidence because the owner-cluster two-replica run and related
cluster validation are blocked by the owner environment; G-26 remains
in-progress:

- `TestStoreRejectsDoubleAdmitAfterRestart` — sequential handoff sees saved
  leases and rejects overcommit or duplicate admission.
- `TestStoreConcurrentAdmitSerializesAcrossStores` — two stores sharing one
  journal on one host produce one winner and no overcommit.
- `TestStoreSaveRejectsStaleRevision` and
  `TestJournalSaveRejectsStaleRevisionAgainstStore` — stale in-memory writers
  return `ErrStaleRevision` instead of overwriting newer state.
- `TestWriterLockBlocksAcrossProcesses`, `TestJournalSaveWaitsForWriterLock`,
  and `TestJournalSaveSerializesWithConcurrentStoreWrites` — the advisory
  writer lock serializes same-host processes.
- `TestStoreTakeoverFencesOldWriter` and
  `TestStoreTakeoverStartsEpochOnMissingJournal` — `Store.Takeover` advances
  the persisted epoch and the old store returns `ErrFenced`; this is an
  ordered-handoff guard, not leader election.
- `TestStoreRejectsOlderRevisionSameEpoch`,
  `TestTakeoverRestoresStateOnSaveFailure`, and
  `TestTakeoverCommitUncertainAdoptsEpoch` — restore/takeover fail closed.
- `TestStoreCheckWritableAndSnapshotFencing` — writable and snapshot fencing
  after takeover.
- `TestBackendFencingAndTakeoverAgainstRealEtcd` (`backends/etcd`, local real
  etcd v3.7.5) — election-session ownership, persistent fence term, stale
  writer recall across the mutation matrix, takeover terms 2/3, and idempotent
  replay; [local evidence](../../evidence/etcd-ha.md) also records a two-process
  HTTP failover.
- `plugins/kube-scheduler/direct_test.go` — fake linearizable backend tests for
  direct adapter commit-time capacity checks, keyed lifecycle transitions,
  ambiguous-outcome reconciliation, `Done`/`ErrFenced` sticky fail-closed
  latching, completion/reclaim hooks; `hack/verify-chart.sh` covers Helm
  `admission.etcd` render fixtures.

The `holder` label on `/status` and `admission_journal_holder_info` is
operator-supplied observability metadata, not proof of cluster-validated HA;
the fenced/outcome counters are observability, not an ownership protocol. There
is no owner-cluster two-replica test yet: the owner reported no available
cluster/GPU on 2026-12-17; local real-etcd and fake-backend tests are the
current evidence only.

## Options

| Option | Ownership | Atomic fencing | Assessment |
|---|---|---|---|
| Kubernetes `Lease` + local journal | Yes | No | Not sufficient: a paused old leader can still write local state after a new holder is elected. Useful only for choosing which replica attempts a write. |
| Kubernetes `Lease` + transactional Kubernetes object | Yes | Yes, if every mutation is a `resourceVersion`-guarded API update | Viable for a Kubernetes-only deployment. Every admission becomes an API write; latency, object size, and API-server availability become part of the admission path. |
| External linearizable database or etcd | Yes | Yes, with a transaction or revision-guarded compare-and-swap and a monotonic term | **Selected by owner 2026-12-17**; `backends/etcd` implements election-session ownership, persistent fence terms, and transaction-checked `ModRevision` CAS. Adds a deployment dependency; local real-etcd tests pass, cluster validation remains blocked. |
| Shared filesystem with `flock`/`LockFileEx` | Same host / lock-honoring mount | Same host only | Implemented as G-35 for one shared journal. Locks are advisory, do not provide a durable fencing token across hosts, and are not a multi-replica protocol. |
| Last-writer-wins JSON journal | No | No | Rejected: concurrent writers can overcommit and overwrite newer state. |

## Proposed direction (for review)

Do not build multi-replica correctness on top of a shared file. If HA is
required, move lease state to a linearizable store with an explicit fencing
contract; use Kubernetes `Lease` election only as an ownership optimization,
not as the safety boundary.

The implemented backend boundary is `pkg/lease.SnapshotBackend`
(`Load`, `CompareAndSwap`, `CheckWritable`, `Term`), consumed by
`pkg/lease.Store` and owned by `backends/etcd`. The etcd backend verifies the
election key's create revision and persistent fence term in every mutating
transaction and returns `ErrFenced` for stale writers or `ErrOutcomeUnknown`
for ambiguous commits. The `serve-etcd` leader loop acquires ownership,
reconciles from the authoritative store, runs reclaim under its token, and
serves; the direct adapter requires an already-elected backend and latches
authority lost when ownership ends. Bind and eviction hooks still need
idempotency or their own fencing because a Kubernetes API call may have reached
the API server before a timeout.

## Owner decision checklist and decision records

This RFC records the owner direction selected on 2026-12-17. Implementation
details that are not yet validated remain explicit follow-ups; an `Open` item
means no owner decision is recorded.

| ID | Decision | Options and what must be recorded | Recorded decision |
|---|---|---|---|
| D1 | Storage primitive | Kubernetes transactional object (`resourceVersion`-guarded API updates) vs etcd or another external linearizable database; record the store, consistency model, fencing-token representation, and whether cards/events/metrics share the backend or remain reconstructed views | **etcd v3 transactions** selected by owner 2026-12-17. Snapshot state is stored under one key with etcd `ModRevision` CAS; a persistent fence term and the election key's create revision are compared in every state-changing transaction. Cards remain telemetry-sourced, metrics remain process-local, and a local per-pod audit file is not made multi-replica durable. |
| D2 | Latency and availability budget | Per-admission latency budget (for example p50/p99) and behavior when the store is slow or unavailable; R2 puts a synchronous fencing commit on the admission path | Implementation default: 5s etcd operation timeout, fail closed on ownership loss or ambiguous outcome (`ErrOutcomeUnknown` reconciled before retry). No p50/p99 SLO is claimed until the approved-cluster run records it. |
| D3 | Authoritative admission owner | kube-scheduler framework adapter, HTTP extender, or standalone admission service; record which component owns the admission/reclaim transaction and how timeouts and retries map to `ErrFenced` or ambiguous commit outcomes | **Both standalone `serve` and kube-scheduler adapter supported as deployment modes** selected by owner 2026-12-17; they are mutually exclusive authority modes for one etcd prefix. `serve-etcd` is implemented with local real-etcd evidence; the direct adapter etcd mode (`NewWithDirectConfig` / `DirectConfig`) is implemented with fake-backend unit tests and a separate local real-etcd integration module covering commit-time capacity checks, request-ID replay, ambiguous-outcome reconciliation, `Done`/`ErrFenced` fail-closed latching, failover, and direct completion/reclaim hooks. `backends/etcd` binds each prefix to an authority marker (`serve` or `adapter`) and rejects a mixed authority with `ErrFenced`. Direct mode has not been exercised in an owner cluster; cluster validation remains blocked. |
| D4 | Migration and drain | How an existing local journal is exported, drained, or cut over; how the old writer is stopped or sealed; rollback to single-writer; interaction with backup and restore | One-way export/import from a stopped local journal into an empty etcd prefix; no dual-write. Rollback stops etcd writers and restores the last local journal backup; backup/restore remains file-oriented until an etcd snapshot procedure is recorded. |
| D5 | In-flight bind/eviction reconciliation | Idempotency and fencing for bind/eviction hooks that may reach the runtime API before a timeout; how a stale leader's in-flight side effects are detected and reconciled | Request IDs and existing idempotent hooks remain required; etcd fences lease commits, not external bind/eviction side effects. Direct adapter mode verifies store ownership and an active lease immediately before `BindFunc` and aborts the lease on bind failure, but it cannot undo an API bind that succeeded after a timeout. Real-cluster reconciliation evidence remains a G-26/G-30 follow-up; no claim until recorded. |
| D6 | Validation target and evidence | Approved cluster/namespace/window and deployment configuration for the two-replica run in the acceptance section; record commands, raw logs, and failure injections | No cluster target is available as of 2026-12-17: the owner reported no writable or read-only cluster, no real GPU/MIG environment, and no approval to create a validation namespace. Cluster validation is deferred and no cluster commands will be run. Local real-etcd tests, Helm render fixtures (`admission.etcd`), and adapter fake-backend unit tests remain the evidence; the two-replica cluster run is still required before G-26 closes. |

Decision record format (one note per decision): date, owner, decision,
alternatives rejected, rationale, required tests/evidence, and follow-up issue.

## Acceptance for closing G-26

Close G-26 only after the owner provides an approved cluster target and the
repository records the distributed tests below. The implemented same-host and
local tests listed above are not a substitute; for example, the
paused-old-leader and concurrent-replica tests must run on the approved cluster
target with the real chosen store, not only a local journal or synthetic mock.

1. A paused old leader test: the old leader is blocked after reading state and
   before committing; a new leader acquires a higher term and admits work; the old
   leader's write is rejected without side effects.
2. A concurrent-admission test under two replicas: exactly one admission per
   free capacity wins and the authoritative store has no overcommit.
3. A mutation matrix proving stale tokens are rejected for every transition and
   compaction, not only for admission.
4. An ownership-loss test proving renewal failure or loss of connectivity stops
   serving and does not write, while a new leader reconciles and continues.
5. Restart and retry tests proving committed state survives, idempotent retries
   do not double-count, and capacity is not returned twice.
6. A two-replica deployment run on the approved cluster target with recorded
   configuration, commands, raw logs, and failure injections. No HA claim is
   made before this evidence exists.

## What this RFC does not do

- It does not close G-26 or claim HA; the gap stays in-progress until the
  owner-cluster acceptance evidence exists.
- It does not make etcd the default file-journal path or weaken the same-host
  guarantee in G-35, and it does not claim the advisory file lock is a
  distributed fencing mechanism.
- It does not provide a shared etcd-mode audit sink or etcd backup/restore
  workflow yet; those remain explicit follow-ups (ADR 0004 records the
  boundary and the cross-mode authority guard is implemented).
- It does not authorize real-cluster, GPU, registry, or release operations.
