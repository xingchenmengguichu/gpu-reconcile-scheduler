# Persistence and HA boundary

> Status: design record ｜ last updated: 2026-12-21.
>
> This page defines the restart and same-host shared-journal guarantees the
> repository now implements and the multi-replica guarantee it does not. The
> implementation is in `pkg/lease/journal.go`, `pkg/lease/lock*.go`,
> `pkg/admission`, and `internal/cli/serve.go`; the acceptance tests are in
> `pkg/lease/*_test.go`, `pkg/admission/*_test.go`, `pkg/admission/client`,
> and the tagged kube-scheduler adapter tests.

## Question

A restart currently loses cards, leases, events, and metrics because the core is
in memory ([operations](../operations/README.md)). What is the smallest
persistence design that preserves occupancy across a restart without claiming
high availability?

## Decision

1. **One JSON journal per writer.** `lease.Journal` stores the full lease
   snapshot: a schema version plus the `model.Lease` records (including an
   optional caller and idempotency `request_id`). Cards come from a fresh
   measured snapshot and the directory is rebuilt from it. Admission decision
   and lifecycle audit events are a separate optional append-only log
   ([audit log](../operations/audit-log.md)), not part of the lease journal.
2. **Writers sharing one journal on one host serialize.** Every `Store`
   mutation and `Snapshot`/`CheckWritable` takes an advisory sibling `.lock`
   file. Mutations reload/validate before writing; `Save` checks the expected
   revision without reloading; `Epoch`, `Revision`, and the in-memory `Manager`
   accessor are local reads. Every journal rewrite advances a monotonic
   `revision`; `Admit`/`Reserve` reload under the lock and save only while disk
   state is unchanged, and `Save` returns `ErrStaleRevision` instead of
   overwriting a newer journal. The exported `lease.Journal.Save` uses the same
   advisory lock and checks the revision this `Journal` last loaded
   (`Journal.Load`) or saved before advancing it; a fresh `Journal` adopts the
   lock-protected on-disk revision as its baseline. A `Store` sharing the file
   must `Reload` or reopen after an external `Journal.Save`, whose stale save
   returns `ErrStaleRevision`. A restarted process, an ordered handoff, or a
   concurrent sibling writer sharing the journal on the same host therefore
   cannot admit capacity that the previous writer already saved. The advisory
   lock assumes a local or lock-honoring filesystem and is not leader election
   or multi-host fencing.
3. **Atomic replacement.** `Journal.Save` writes a temp file in the journal
   directory, syncs it, chmods it `0600`, and renames it over the target, then
   fsyncs the parent directory on Unix. A crash leaves the old complete file or
   the new complete file, never a partial one. If the rename succeeds but the
   parent-directory fsync fails, the save returns `ErrCommitUncertain`: the new
   snapshot is already visible on disk, so `Store` operations keep the
   committed in-memory state and revision instead of rolling back and surface
   the durability error to the caller.
4. **Fail closed.** A missing journal is an empty store. A corrupt journal, an
   unknown version, or an invalid lease is an error; the process must not start
   and silently discard live leases.
5. **No multi-host HA claim.** There is no leader election, distributed lock,
   distributed fencing token, or shared database. Separate hosts writing the
   same journal are unsupported; the same-host advisory lock and revision guard
   are not a substitute. The journal is a restart and shared-filesystem
   handoff aid, not a replication protocol.
6. **Reservation controller state is single-host.** The optional
   `reservation-controller` queue and notification outbox are separate JSON
   files on its ReadWriteOnce state volume, written with atomic replacement,
   parent-directory fsync, and same-host advisory writer locks (including
   `-requeue-failed`). They are not part of the admission lease journal, not
   backed by etcd, and provide no multi-replica coordination or HA; a second
   controller process is rejected at startup by its non-blocking queue/outbox
   writer locks.

## Restart protocol

The caller, not the journal, owns directory reconstruction:

1. Read a fresh measured snapshot and build the directory.
2. `lease.OpenStore(path)` loads and validates the journal.
3. Rebuild directory occupancy from the restored active and pending leases.
   Validate the result against the measured snapshot; a lease on a card that no
   longer exists, or occupancy above the measured capacity, is a reconciliation
   error, not something to ignore.
4. Run reclaim over the restored pending/active leases before admitting new
   work, so a lease that expired during downtime returns its capacity.
5. Serve. Each admission takes the writer lock, reloads the journal, checks the
   card, and saves before returning.

The journal does not store cards, directory reservations, or metrics. Cards
come from a fresh telemetry snapshot, per-request metrics remain process-local,
and lease-state gauges derive from a journal snapshot. Admission audit events
survive only when `serve -audit-log` is configured and appends succeed; cards
and metrics are not made durable by the journal, and the assessment records
that boundary.

## Shared-journal writer boundary

`Store.Admit` is safe across a **sequential** handoff:

- Writer A admits pod 1 on card C and saves.
- Writer A stops.
- Writer B opens the same journal, sees pod 1, and rejects a second admission
  that would overcommit C or duplicate pod 1.

This is the acceptance case in `TestStoreRejectsDoubleAdmitAfterRestart`.

Two writers sharing the journal on the same host are serialized by the advisory
`.lock` file and the revision guard. A second writer reloads under the lock,
sees the first writer's admission, and either conflicts or writes the next
revision; a store that still holds an older in-memory snapshot returns
`ErrStaleRevision` from `Save` rather than overwriting the journal.
`TestStoreConcurrentAdmitSerializesAcrossStores`,
`TestStoreSaveRejectsStaleRevision`, and
`TestWriterLockBlocksAcrossProcesses` cover this behavior. The lock is
advisory: it covers a local filesystem or a shared filesystem that honors the
platform lock. It does not cover separate hosts or an NFS-like mount that does
not provide those semantics.

A multi-replica deployment still needs:

- leader election (for example a Kubernetes `Lease` object) so only one host
  is the active writer, and
- a linearizable fencing mechanism so a paused old leader cannot write after a
  new leader takes over.

`Store.Takeover` provides an ordered-handoff epoch guard: it reloads the
journal under the writer lock, increments and persists the epoch and revision,
and a stale store returns `ErrFenced` on its next `Admit`, `Save`, `Reload`, or
`Compact`. This is not leader election or a distributed lock. Combining the
epoch guard with the same-host lock and revision check removes the local
read-check-write race, but a separate host or a non-lock-honoring filesystem
remains outside its protection. The deployment contract across hosts is still
one writer, and the scorecard does not claim HA.

## etcd transactional backend (G-26 in progress)

The owner selected etcd transactions on 2026-12-17. `pkg/lease` exposes a
`SnapshotBackend` compare-and-swap contract without adding dependencies to the
root module, and `backends/etcd` implements it with `client/v3`:

- leadership uses an etcd election session; each term is recorded in a
  persistent fence key checked by every read and write;
- the lease snapshot is one key guarded by `ModRevision`; every mutation is a
  transaction comparing the election key's create revision, the state key's
  `ModRevision`, and then writing the next snapshot;
- a stale or paused old leader returns `ErrFenced` before mutating; a lost
  session stops serving; ambiguous etcd outcomes return `ErrOutcomeUnknown`
  (HTTP `outcome_unknown`) instead of the file backend's `ErrCommitUncertain`;
- `serve-etcd` is the first authority mode; the Helm chart exposes it only as
  an opt-in `admission.etcd` mode that requires endpoints/prefix, renders
  multiple replicas without a journal PVC, and rejects a non-empty local audit
  log. Its audit log is intentionally not wired to a per-pod file: a
  multi-replica deployment needs a shared durable sink before audit logging can
  be claimed. Each etcd prefix is bound on first leadership to an authority
  marker (`prefix/authority`): `serve-etcd` binds `serve`, direct adapter
  deployments bind `adapter`, and a backend requesting the other mode fails
  closed with `ErrFenced` instead of mixing authorities on one prefix. The
  tagged kube-scheduler adapter can also own leases directly through
  `NewWithDirectConfig`/`DirectConfig` using a `LeadershipBackend`
  (already-elected etcd backend, no etcd import in the plugin module): Reserve
  rechecks capacity under the store writer lock, PreBind/Unreserve/Bind use
  keyed store transitions and fail closed when `Done` closes or `ErrFenced` is
  observed, and ambiguous commits are reconciled by request ID before latching.
  The Helm opt-in `admission.etcd` mode additionally renders multi-replica
  PDB, preferred anti-affinity, and topology spread fixtures (documented in
  [runbook](../operations/runbook.md)); local `TestEtcdHADrillAgainstRealEtcd`
  automates two-process pause/resume takeover, stale-writer fencing, and
  snapshot save/restore. These remain local/fixture evidence; no production
  backup CLI or shared audit sink is added.
  Direct mode has fake-backend tests plus a separate local real-etcd integration
  module (`test/integration/etcd-adapter`); the two-replica owner-cluster
  evidence remains open. The owner reported on 2026-12-17 that no writable or
  read-only cluster and no real GPU are available, so cluster validation is
  deferred and no HA claim is made.

## Failure modes

| Failure | Behavior | Operator action |
|---|---|---|
| Crash before `Save` | The lease exists only in memory and is lost; the directory is rebuilt from measurement | Reconcile the measured occupancy; the unsaved admission never returned success |
| Crash after rename | The journal has the completed admission; restart restores it | None |
| Directory fsync fails after rename | The save returns `ErrCommitUncertain`; the new snapshot is visible on disk and the in-memory state/revision stay committed rather than rolling back. Admission returns HTTP 500 with `ErrorResponse.Code = "commit_uncertain"` and increments `admission_commit_uncertain_total`; the lease state is committed, but durability is uncertain | Verify storage durability and the journal before retrying; treat the operation as committed with uncertain durability, not as uncommitted, and reconcile or replay with the original `request_id` |
| Crash during temp write | The old journal remains; the temp file is ignored | Remove the stale temp if it persists |
| Corrupt or unknown-version journal | `OpenStore` returns an error and the process must not serve; direct `Journal.Save` returns the load error and leaves the file untouched | Restore the last good journal or explicitly start empty after reconciliation |
| Disk full or rename failure | `Admit` marks the new lease failed and returns an error; the caller must not treat the placement as admitted | Fix storage and retry |
| Stale pending lease | `Restore` keeps it; the caller runs reclaim before new admissions | Confirm the reservation timeout and reclaim |
| Stale writer after takeover | The old `Store` returns `ErrFenced` on `Admit`, `Save`, `Reload`, or `Compact`; the journal keeps the new epoch | Stop the old writer and restart it from the journal |
| Stale writer after a newer save at the same epoch | The old `Store` returns `ErrStaleRevision` from `Save`; the journal keeps the newer revision | Reload or reopen the store before writing |
| Concurrent writers on one lock-honoring filesystem | Operations serialize under the advisory lock; one admission wins and the other conflicts, or an older store's `Save` returns `ErrStaleRevision` | Keep one logical writer; retry after reload on conflict |
| Concurrent writers across hosts or a non-lock-honoring filesystem | Unsupported; last rename wins and both hosts can overcommit | Elect one host; do not run two replicas on the same journal |

The journal retains terminal leases so sequence numbers and audit history
survive. `Store.Compact(beforeMillis)` removes terminal leases whose `EndMillis`
is strictly before the cutoff, keeps live and newer terminal leases, and
persists `next_seq` so a later admission cannot reuse a removed lease ID.
`Compact` takes the writer lock and advances the revision. `RecoveryService`
takes an optional `TerminalRetentionMillis` (zero disables) and `recover -watch`
exposes it as `-retention`; each pass compacts terminal leases whose `EndMillis`
is strictly before `now - retention`.

## Single-writer admission service

`gpu-reconcile-scheduler serve -journal <path>` exposes a single-writer,
journal-backed admission API from `pkg/admission`:

- `POST /admit` resolves a pod's `card_id`/`node` from a trusted snapshot
  source (`-telemetry-snapshot` or `-telemetry-dir`), subtracts live leases that
  postdate the card sample from the free values, applies the measured gate and
  feasibility checks under the writer lock (`Store.AdmitWithOptions`), and
  persists an active lease; `-allow-request-cards` is an explicit unsafe
  development-only fallback;
- `POST /reserve`, `/activate`, `/unreserve`, `/complete`, and `/abort` move
  leases through `Store.ReserveWithOptions` / `ActivateAs` / `UnreserveAs` /
  `CompleteAs` / `AbortAs`; `POST /heartbeat` updates persisted activity for
  active or pending leases;
- callers authenticate with a named token (`-auth-config`) or the legacy
  shared token (`default`). Named callers may be restricted to tenant
  allow-lists; the creating caller is recorded on the lease and checked on
  later transitions. Named callers cannot mutate or replay unowned legacy
  leases, while the shared-token compatibility path can still release them
  during migration. `/admit` and `/reserve` accept an optional `request_id`
  persisted on the lease; an identical retry returns the original lease with
  `replayed=true` without advancing the journal revision, while a different
  payload or caller conflicts. New leases also persist the create operation
  kind (`admit` or `reserve`) and pod priority/deadline so replay compares all
  create payload fields; legacy journals without these fields keep their
  historical replay semantics. Snapshot freshness and feasibility are
  re-evaluated under the writer lock with a commit-time clock, so a sample that
  aged out while waiting for the lock returns 409 without creating a lease.
  Retention compaction moves removed create `request_id` values into bounded
  journal tombstones; a retry returns 409 (`ErrRequestCompacted`/compacted-lease
  reason) instead of creating a second lease until the tombstone is pruned
  after the retention window. Lifecycle transitions persist the most recent
  keyed `last_transition`/`last_transition_request_id` and replay an identical
  retry without rewriting the journal; a different kind or caller conflicts,
  and an unkeyed transition clears the prior key;
- `pkg/admission/client` wraps the HTTP API with timeout, strict decoding, and
  typed lifecycle helpers; an oversized response returns an explicit
  `ErrResponseTooLarge` rather than a truncated decode. The tagged
  kube-scheduler adapter can delegate Reserve/PreBind/Unreserve lease ownership
  to `serve` through `Config.Admission` (completion remains a
  workload/controller client call) or own leases directly through
  `NewWithDirectConfig` (`Direct` and `Admission` are mutually exclusive,
  require a `CardSource` and stable `Caller`, and fail closed on lost
  ownership); direct completion/reclaim use `CompleteDirectLease` and
  `ReclaimDirectLeases` from the embedding controller;
- `GET /status` reports a consistent `Store.Snapshot` (epoch, revision,
  optional operator-supplied `holder` label from `Config.Holder`,
  `audit_sequence` when audit is enabled, lease counts, and lease views). A
  named caller with a tenant allow-list sees only leases in its allowed
  tenants; the shared token, empty tenant list, and unauthenticated mode keep
  the full view. A fenced or stale writer returns HTTP 503. `holder` is
  observability metadata for the active single writer, not a leader-election
  claim or a fencing token. `/metrics` publishes `admission_journal_epoch`,
  `admission_journal_revision`, `admission_journal_holder_info`, and the
  `admission_fenced_total`, `admission_stale_writer_total`, and
  `admission_commit_uncertain_total` counters (labelled by `method`); a
  mutation that returns `ErrCommitUncertain` maps to HTTP 500 with
  `ErrorResponse.Code = "commit_uncertain"` because the lease state is
  committed while durability is uncertain;
- `GET /live-leases` is an additive read-only visibility route for cross-replica
  capacity hydration. It returns only pending/active summaries (`id`, `node`,
  `card_id`, `state`, `start_millis`, `slices`, `memory_mib`), optionally
  filtered by exact `node`; it omits pod, tenant, caller, request id, and
  terminal history. Shared/admin credentials, named callers without a tenant
  restriction, and the legacy unauthenticated mode may read it; named callers
  with a tenant allow-list receive HTTP 403. Existing `/status` handling is
  unchanged. The tagged kube-scheduler adapter can opt into TTL-cached
  hydration through `HydrateLeases`/`LeaseRefresh` (from this route in remote
  mode or from the direct store snapshot); lease-ID dedupe, TTL refresh, and
  local-transition invalidation keep the overlay advisory, and commit-time store checks remain authoritative;
- `/healthz`, `/readyz`, and `/metrics` are unauthenticated when bearer auth is
  configured; API routes require `Authorization: Bearer <token>`. `/readyz`
  rechecks journal writability/fencing with a bounded writer-lock wait and
  checks audit-log health, returning 503 on corruption, a busy lock beyond the
  probe timeout, or a broken/last-failed audit append. `/healthz` stays a
  process-liveness probe, and startup still runs a journal writability probe
  before listening;
- ordinary Store operations and HTTP requests respect `-operation-timeout`
  (Helm/kustomize default 5s; `0` waits indefinitely): waiting for the
  in-process mutex or advisory writer lock beyond the deadline returns
  `ErrWriterBusy` and HTTP 503 instead of hanging. The background
  reclaim/compaction loop logs and skips a busy pass rather than terminating
  the service. This bounds lock waits on one host; it is not leader election
  or distributed fencing.

`serve` performs an initial reclaim and optional retention compaction before
listening, runs a background `Store.Reclaim` loop on `-interval`, compacts
terminal leases older than `-retention`, appends reclaim/compaction events to
the optional audit log, and shuts down gracefully, waiting for the reclaim
loop. `-idle-after=0` disables fixed-window reclaim; long-running clients must
call `/heartbeat` to keep leases active. TLS (`-tls-cert`/`-tls-key`) and
bearer auth (`ADMISSION_AUTH_TOKEN`, `-auth-token`, or `-auth-config`) are
optional. The Helm chart runs this file mode with `admission.enabled=true`,
mounting a ReadWriteOnce journal PVC with a `Recreate` rollout, retaining the
chart-created PVC on uninstall by default, requiring auth or an explicit
unauthenticated opt-out, enabling `/var/lib/gpu-reconcile/events.jsonl` as the
audit log and 24h lease compaction by default, and rejecting extender-only
admin/collector/telemetry/config options. With `admission.etcd.enabled=true`
it instead renders `serve-etcd` with `admission.etcd.replicas` replicas, no
journal PVC or local audit, etcd endpoints/prefix and optional etcd TLS/auth;
non-leader replicas stay unready while campaigning. This chart mode is
render-tested only and not cluster-validated. The `deploy/kustomize/admission`
base and dev overlay provide a render-tested single-writer alternative. Both
render mode-aware admission alerts and metrics.

The audit log is append-only JSONL with fsync per event and strict sequence
validation on startup. It is not a transactional outbox: the lease journal is
committed first, and an audit append failure from either request handling or
maintenance is logged and counted by `admission_audit_write_errors_total`
without rolling back the lease. The last write error remains visible to
`/readyz` until a later successful append clears it; a broken rotation or
partial-write latch stays failed. Size-based
rotation (`-audit-max-bytes`/`-audit-backups`, Helm/kustomize defaults 100 MiB
and 5 backups) retains `.1..N` segments with contiguous-sequence validation and
recovery from the newest backup; partial writes are repaired or latch the log
broken, and a corrupt or truncated segment still fails startup closed.
`-audit-compress` / Helm `admission.auditCompress` optionally gzips newly
rotated segments as `.N.gz`; plain and gzip segments can coexist while older
plain segments age out, and open rejects corrupt gzip or duplicate plain/gzip
indexes. Backup/verify/restore preserves the segment names and hashes
([audit log](../operations/audit-log.md), G-46).

`gpu-reconcile-scheduler backup create|verify|restore` adds an offline backup
workflow over the journal and audit segments: a SHA-256 manifest records sizes,
hashes, journal epoch/revision, and audit last sequence; restore verifies the
manifest and journal/audit continuity, stages all target files in their target
directories with fsync, preserves existing targets for rollback during
installation, installs audit segments/current before the journal last, removes
stale target audit segments only with `-force`, and writes targets with mode
`0600`. A `<journal>.restore-in-progress` marker is created before targets are
replaced and removed only after a successful install plus rollback cleanup;
`OpenStore`/`Journal` fail closed while the marker exists, and an existing
marker is refused by a new restore. The writer must be stopped: the probe
detects a concurrent transaction, not an idle `serve`; manifest hashes verify
backup contents and detect corruption rather than providing signatures or
adversarial tamper-evidence (G-47, G-61).

The service is still single-writer: it uses the same-host advisory lock,
revision guard, and ordered-handoff epoch guard, does not elect a leader, has
no distributed fencing, and does not attach a device. Integration with the
adapter covers the lease lifecycle contract and is not real-cluster
conformance or device enforcement. It is not a high availability deployment.

## Leader election boundary

[RFC 0001](../rfcs/0001-leader-election-fencing.md) records the owner decisions
for multi-host ownership and fencing and the local etcd implementation. The
file-backed journal path remains single-writer/same-host guarded; the etcd path
has local real-etcd tests and adapter fake-backend tests, not cluster-validated
HA.

1. **Ownership.** `backends/etcd` uses an etcd election session and persistent
   fence term; `serve-etcd` campaigns for it and the Helm chart exposes the
   opt-in `admission.etcd` render mode. Direct adapter etcd mode requires an
   already-elected backend supplied by the embedding process. Ownership is not
   implemented for the file journal, and only local tests cover the etcd path.
2. **Fencing epoch and revision.** The journal records an optional `epoch` (0
   when absent) and `revision` (0 when absent); `Store.Takeover` increments and
   persists the epoch and stale stores/file saves return `ErrFenced` or
   `ErrStaleRevision`. The etcd backend additionally compares the election
   key's create revision and persistent term in every transaction, with
   `ErrFenced` for stale writers and `ErrOutcomeUnknown` for ambiguous commits;
   direct adapter mode reconciles or latches authority lost. These guard the
   local path but are not cluster-validated or an HA SLA.
3. **Takeover.** `serve-etcd` campaigns, reloads through the leased backend,
   and serves on promotion; direct adapter mode relies on the backend's
   leadership and refuses mutations once `Done` closes or fencing is observed.
   `RestoreFromJournal`/the `recover` CLI cover file-journal reload and reclaim.
   A two-replica owner-cluster run with failure injection remains required
   before closing G-26; the owner reported no available cluster/GPU on
   2026-12-17, so it is currently blocked.

The file-journal cross-host deployment contract remains one replica with a
persistent volume, or a manual stop-before-start handoff. Same-host writers
sharing the journal serialize, but no HA is claimed.

## Reclaim after restart

Restoring a lease does not return capacity by itself. Reclaim is a separate
operation over restored pending/active leases. `execute.RestoreFromJournal`
implements the restart sequence in one call:

1. open and validate the journal;
2. rebuild directory occupancy from pending leases and active leases that
   started at or after the snapshot sample; active leases that started strictly
   before the sample are assumed already reflected in the snapshot and are not
   subtracted twice;
3. fail closed when a lease names a missing card or its request can never fit
   the card; post-sample/pending leases must also fit the snapshot's free view;
4. run `Executor.Reclaim` when `idleAfterMillis > 0` (zero disables fixed-window
   reclaim, matching `serve`) before the process serves and return any idle
   capacity;
5. save the post-reclaim journal so the next admission sees the terminal states.

`TestRestoreFromJournalReclaimsIdleAndKeepsLiveCapacity` proves the idle lease
expires and its capacity returns while a live lease remains, and a third
process reads the saved result without double-returning capacity. A running
`Store` also rejects an offline restore that rewinds the same-epoch journal
revision (`ErrStaleRevision`), while a newly opened process may intentionally
start from the restored older journal. The `gpu-reconcile-scheduler recover`
command exposes this sequence to an operator: it loads a telemetry snapshot,
rejects stale/invalid timestamps and invalid occupancy, reclaims idle leases
when `-idle-after > 0`, and saves the result
([CLI](../integrations/cli.md)).
Its optional `-watch` mode uses `execute.RecoveryService` to run a foreground
single-writer reclaim loop, save the journal after each reclaiming pass, and
shut down cleanly on interrupt; `-retention` optionally compacts terminal
leases older than the retention window (zero disables, requires `-watch`). It
serves no admissions and, as a file-backed tool, has no multi-host leader
election or distributed fencing. The separate `serve` command is the
single-writer file admission API described above; the opt-in etcd path is
described in the leader election boundary section. The library helpers and
file CLIs remain single-writer tools; G-13
closes at the library/CLI boundary, G-27 at the journal-backed reclaim loop,
and G-36 at optional retention wiring, not as a highly available scheduling
daemon.

## Acceptance

```bash
go test ./pkg/lease -run 'TestJournalRoundTripAndSequence|TestStoreRejectsDoubleAdmitAfterRestart|TestStoreTakeoverFencesOldWriter|TestStoreTakeoverStartsEpochOnMissingJournal|TestStoreCompactRemovesOldTerminalLeasesAndPreservesSequence|TestStoreConcurrentAdmitSerializesAcrossStores|TestStoreSaveRejectsStaleRevision|TestWriterLockBlocksAcrossProcesses|TestOpenStoreAcceptsLegacyJournalWithoutRevision|TestStoreRejectsPodLargerThanCard|TestOpenStoreRejectsCorruptJournal|TestJournalMissingFileIsEmpty' -v
go test ./pkg/execute -run 'TestRestoreFromJournalReclaimsIdleAndKeepsLiveCapacity|TestRestoreFromJournalFailsClosedOnBadOccupancy|TestRecoveryServiceReclaimOnceCompactsTerminalLeases' -v
go test ./pkg/lease ./pkg/execute
go test ./pkg/admission ./pkg/admission/client ./internal/cli
go test ./internal/cli -run TestRecoverCommandReclaimsIdlePendingAndKeepsActive -v
go test ./pkg/admission -run 'TestAdmissionCallerIdentityTenantAndOwnership|TestAdmissionRequestIDIdempotency|TestAuditLogAppendReopenAndContinue|TestHandlerAuditEvents|TestServerMaintainRecordsReclaimAndCompactAudit' -v
bash hack/verify-kustomize.sh
```

- `TestJournalRoundTripAndSequence` restores active and terminal leases and
  continues the lease sequence.
- `TestStoreRejectsDoubleAdmitAfterRestart` opens the same journal in a second
  store and rejects an overcommit and a duplicate pod.
- `TestStoreTakeoverFencesOldWriter` bumps the journal epoch through `Takeover`,
  proves the old store returns `ErrFenced` on `Admit`/`Save`/`Reload`, and shows
  the new store can admit and reopen with the new epoch.
- `TestStoreTakeoverStartsEpochOnMissingJournal` starts at epoch 1 for a missing
  journal and fails closed when the journal disappears after takeover.
- `TestStoreCompactRemovesOldTerminalLeasesAndPreservesSequence` removes only
  terminal leases before the cutoff, preserves the epoch, and proves the next
  admission does not reuse a removed lease ID.
- `TestStoreConcurrentAdmitSerializesAcrossStores` starts two stores on one
  journal and one card; exactly one admission wins, the other returns
  `ErrConflict`, and the reopened journal has one active lease.
- `TestStoreSaveRejectsStaleRevision` advances one store and proves an older
  store's `Save` returns `ErrStaleRevision` without overwriting the newer journal.
- `TestWriterLockBlocksAcrossProcesses` starts a helper process that holds the
  advisory lock and proves the parent blocks until the helper releases it.
- `TestOpenStoreAcceptsLegacyJournalWithoutRevision` opens a v1 journal with no
  `revision` field and verifies the next admission writes a revision.
- `TestStoreRejectsPodLargerThanCard` rejects a pod that cannot fit an empty
  card.
- `TestOpenStoreRejectsCorruptJournal` fails closed on invalid JSON, an unknown
  version, an empty ID, and a live lease without a pod.
- `TestJournalMissingFileIsEmpty` treats a missing journal as empty and creates
  the file on the first save.
- `TestRestoreFromJournalReclaimsIdleAndKeepsLiveCapacity` rebuilds occupancy,
  reclaims an idle restored lease, keeps the live lease, saves the result, and
  refuses to double-return capacity across a third open.
- `TestRestoreFromJournalFailsClosedOnBadOccupancy` rejects a restored lease on
  a missing card or a fresh card that cannot hold it.
- `TestRecoveryServiceReclaimOnceCompactsTerminalLeases` proves a retention
  pass removes an old terminal lease while keeping a live lease.
- `TestStoreCompleteAbortAndRevision` and `TestStoreReclaimPersistsExpiredLeases`
  cover persisted lifecycle transitions and reclaim rollback semantics.
- `TestStoreAdmitWithOptionsReplaysRequestID`, `TestStoreCallerOwnershipOnTransitions`,
  and `TestStoreConcurrentIdempotentAdmit` cover idempotent replay, conflict and
  caller checks, cross-store serialization, and caller ownership.
- `TestAdmissionCallerIdentityTenantAndOwnership`, `TestAdmissionRequestIDIdempotency`,
  `TestAdmissionTransitionRequestIDIdempotency`, `TestAdmissionReserveActivateReplayAndAudit`,
  `TestLoadCallersFile`, and `pkg/admission/client` tests cover named callers,
  tenant restrictions, create/transition replay wire responses, audit events,
  and the HTTP client.
- `TestTransitionRequestIDReplayCompleteAndReopen`,
  `TestTransitionReplayAcrossLifecycleAndClock`,
  `TestConcurrentDuplicateCompleteReplay`, and
  `TestRestoreRejectsMalformedTransitionMetadata` cover transition idempotency,
  persist/reopen, clock regression, conflicts, and legacy validation.
- `TestAdapterUsesRemoteAdmissionLifecycle`, `TestAdapterRemoteBindFailureAbortsLease`,
  `TestAdapterRemoteUnreserveAbortsLease`, and
  `TestAdapterRemoteReserveIsIdempotentWithinCycle` (tagged module) cover the
  optional kube-scheduler adapter lease delegation.
- `TestAuditLogAppendReopenAndContinue`, `TestAuditLogRejectsCorruptLogs`,
  `TestAuditLogConcurrentAppend`, `TestHandlerAuditEvents`, and
  `TestServerMaintainRecordsReclaimAndCompactAudit` cover durable audit
  append/reopen, integrity validation, and handler/maintenance events.
- `pkg/admission` tests cover HTTP admit/complete/abort/status, auth, validation,
  metrics, idempotency, audit, and the `serve` flag/corrupt-journal/caller/audit
  guards; `live_leases_test.go` covers minimized payloads, tenant-scoped 403,
  full-visibility access, deterministic ordering, and strict query/method
  validation. `plugins/kube-scheduler/livelease_test.go` covers opt-in
  remote/direct cross-replica and restart hydration, activation/terminal
  invalidation, TTL refresh failure, dedupe, noise handling, and cache
  concurrency. `test/e2e/local/run.sh` exercises `serve` replay and audit
  logging on loopback; `bash hack/verify-kustomize.sh` covers the admission
  overlay.

## Reproduce

```bash
go test ./pkg/lease -run TestStoreRejectsDoubleAdmitAfterRestart -v
go test ./pkg/lease -run TestJournalRoundTripAndSequence -v
go test ./pkg/lease -run 'TestStoreConcurrentAdmitSerializesAcrossStores|TestStoreSaveRejectsStaleRevision|TestWriterLockBlocksAcrossProcesses' -v
```

## What this does not claim

- No high availability, leader election, or multi-replica consistency.
- No multi-host concurrent-writer safety or distributed fencing; the advisory
  lock covers one host or a lock-honoring filesystem. The admission `holder`
  label and journal epoch/revision gauges are local observability, not
  ownership or fencing.
- No durable cards, directory reservations, or per-request metrics; cards come
  from telemetry snapshots, metrics are process-local, and lease gauges derive
  from the journal.
- No audit-log upload or tamper-evidence; rotation is size-based with optional
  gzip segments, and append failure does not roll back the committed lease.
  Backup manifests are hashes, not signatures, and require a quiesced writer.
- No transaction across the journal and the device layer.
- No production readiness; the assessment verdict and gap register remain the
  source of truth.
