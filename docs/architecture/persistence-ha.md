# Persistence and HA boundary

> Status: design record ｜ last updated: 2026-12-15.
>
> This page defines the restart guarantee the repository now implements and the
> multi-replica guarantee it does not. The implementation is in
> `pkg/lease/journal.go`; the acceptance tests are in `pkg/lease/journal_test.go`.

## Question

A restart currently loses cards, leases, events, and metrics because the core is
in memory ([operations](../operations/README.md)). What is the smallest
persistence design that preserves occupancy across a restart without claiming
high availability?

## Decision

1. **One JSON journal per writer.** `lease.Journal` stores the full lease
   snapshot: a schema version plus the `model.Lease` records. The journal holds
   lease state only; cards come from a fresh measured snapshot and the directory
   is rebuilt from it.
2. **Single writer.** Only the process that owns the journal may call
   `Store.Admit` or `Store.Save`. The store reloads the journal before every
   admission, checks the card's live occupancy, then acquires and persists the
   lease. A restarted process or a handoff to a standby therefore cannot admit
   capacity that the previous writer already saved.
3. **Atomic replacement.** `Journal.Save` writes a temp file in the journal
   directory, syncs it, chmods it `0600`, and renames it over the target. A crash
   leaves the old complete file or the new complete file, never a partial one.
4. **Fail closed.** A missing journal is an empty store. A corrupt journal, an
   unknown version, or an invalid lease is an error; the process must not start
   and silently discard live leases.
5. **No HA claim.** There is no leader election, distributed lock, fencing
   token, or shared database. Two concurrent writers are unsupported. The
   journal is a restart and failover aid, not a replication protocol.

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
5. Serve. Each admission reloads the journal, checks the card, and saves before
   returning.

The journal does not store cards, directory reservations, events, or metrics.
Those remain reconstructed or lost, and the assessment records that boundary.

## Double-admit boundary

`Store.Admit` is safe across a **sequential** handoff:

- Writer A admits pod 1 on card C and saves.
- Writer A stops.
- Writer B opens the same journal, sees pod 1, and rejects a second admission
  that would overcommit C or duplicate pod 1.

This is the acceptance case in `TestStoreRejectsDoubleAdmitAfterRestart`.
It is not safe for two writers running at the same time: both can read the same
journal before either writes, and the atomic rename does not serialize them. A
concurrent deployment needs:

- leader election (for example a Kubernetes `Lease` object) so only one writer
  admits, and
- a fencing mechanism so a paused old leader cannot write after a new leader
  takes over.

`Store.Takeover` provides an ordered-handoff epoch guard: it reloads the
journal, increments and persists the epoch, and a stale store returns
`ErrFenced` on its next `Admit`, `Save`, or `Reload`. This is not leader
election or a distributed lock: the epoch check and write are not atomic, so a
paused writer that has not yet observed the takeover remains a concurrent-write
hazard. The deployment contract is still one writer, and the scorecard does not
claim HA.

## Failure modes

| Failure | Behavior | Operator action |
|---|---|---|
| Crash before `Save` | The lease exists only in memory and is lost; the directory is rebuilt from measurement | Reconcile the measured occupancy; the unsaved admission never returned success |
| Crash after rename | The journal has the completed admission; restart restores it | None |
| Crash during temp write | The old journal remains; the temp file is ignored | Remove the stale temp if it persists |
| Corrupt or unknown-version journal | `OpenStore` returns an error and the process must not serve | Restore the last good journal or explicitly start empty after reconciliation |
| Disk full or rename failure | `Admit` marks the new lease failed and returns an error; the caller must not treat the placement as admitted | Fix storage and retry |
| Stale pending lease | `Restore` keeps it; the caller runs reclaim before new admissions | Confirm the reservation timeout and reclaim |
| Stale writer after takeover | The old `Store` returns `ErrFenced` on `Admit`, `Save`, or `Reload`; the journal keeps the new epoch | Stop the old writer and restart it from the journal |
| Concurrent writers | Unsupported; last rename wins and both writers can overcommit | Elect one writer; do not run two |

The journal retains terminal leases so sequence numbers and audit history
survive. `Store.Compact(beforeMillis)` removes terminal leases whose `EndMillis`
is strictly before the cutoff, keeps live and newer terminal leases, and
persists `next_seq` so a later admission cannot reuse a removed lease ID.
`Compact` is a single-writer maintenance operation under the current epoch;
there is still no automatic retention scheduler or service wiring (G-27).

## Leader election boundary

A production design needs three pieces, only the handoff guard is implemented:

1. **Ownership.** A Kubernetes `Lease` or equivalent object names the active
   writer and renews it. Not implemented.
2. **Fencing epoch.** The journal records an optional `epoch` (0 when absent),
   `Store.Takeover` increments and persists it, and a stale store returns
   `ErrFenced` after the new epoch appears. This guards an ordered handoff; it
   does not make concurrent writes safe because the check and save are not
   atomic.
3. **Takeover.** A new leader reloads the journal, calls `Takeover`, reconciles
   the directory, runs reclaim, then serves. `RestoreFromJournal`/the `recover`
   CLI cover reload and reclaim; the election itself and an external lock remain
   unimplemented.

Until those exist, the deployment contract is one replica with a persistent
volume, or a manual stop-before-start handoff.

## Reclaim after restart

Restoring a lease does not return capacity by itself. Reclaim is a separate
operation over restored pending/active leases. `execute.RestoreFromJournal`
implements the restart sequence in one call:

1. open and validate the journal;
2. rebuild directory occupancy from every restored active/pending lease;
3. fail closed when a lease names a missing card or does not fit the fresh view;
4. run `Executor.Reclaim` before the process serves and return any idle capacity;
5. save the post-reclaim journal so the next admission sees the terminal states.

`TestRestoreFromJournalReclaimsIdleAndKeepsLiveCapacity` proves the idle lease
expires and its capacity returns while a live lease remains, and a third
process reads the saved result without double-returning capacity. The
`gpu-reconcile-scheduler recover` command exposes this sequence to an operator:
it loads a telemetry snapshot, rejects stale/invalid timestamps and invalid
occupancy, reclaims idle leases, and saves the result ([CLI](../integrations/cli.md)).
Its optional `-watch` mode uses `execute.RecoveryService` to run a foreground
single-writer reclaim loop, save the journal after each reclaiming pass, and
shut down cleanly on interrupt; it serves no admissions and still has no leader
election or fencing. The library helpers and CLI remain single-writer tools;
G-13 closes at the library/CLI boundary and G-27 at the journal-backed reclaim
loop, not as a highly available scheduling daemon.

## Acceptance

```bash
go test ./pkg/lease -run 'TestJournalRoundTripAndSequence|TestStoreRejectsDoubleAdmitAfterRestart|TestStoreTakeoverFencesOldWriter|TestStoreTakeoverStartsEpochOnMissingJournal|TestStoreCompactRemovesOldTerminalLeasesAndPreservesSequence|TestStoreRejectsPodLargerThanCard|TestOpenStoreRejectsCorruptJournal|TestJournalMissingFileIsEmpty' -v
go test ./pkg/execute -run 'TestRestoreFromJournalReclaimsIdleAndKeepsLiveCapacity|TestRestoreFromJournalFailsClosedOnBadOccupancy' -v
go test ./pkg/lease ./pkg/execute
go test ./internal/cli -run TestRecoverCommandReclaimsIdleAndKeepsLive -v
```

- `TestJournalRoundTripAndSequence` restores active and terminal leases and
  continues the lease sequence.
- `TestStoreRejectsDoubleAdmitAfterRestart` opens the same journal in a second
  store and rejects an overcommit and a duplicate pod.
- `TestStoreTakeoverFencesOldWriter` bumps the journal epoch through `Takeover`,
  proves the old store returns `ErrFenced` on `Admit`/`Save`/`Reload`, and shows
  the new store can admit and reopen with the new epoch.
- `TestStoreTakeoverStartsEpochOnMissingJournal` starts at epoch 1 for a missing
  journal and fails closed when the journal disappears after epoch 0.
- `TestStoreCompactRemovesOldTerminalLeasesAndPreservesSequence` removes only
  terminal leases before the cutoff, preserves the epoch, and proves the next
  admission does not reuse a removed lease ID.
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

## Reproduce

```bash
go test ./pkg/lease -run TestStoreRejectsDoubleAdmitAfterRestart -v
go test ./pkg/lease -run TestJournalRoundTripAndSequence -v
```

## What this does not claim

- No high availability, leader election, or multi-replica consistency.
- No durable cards, directory reservations, events, or metrics.
- No transaction across the journal and the device layer.
- No production readiness; the assessment verdict and gap register remain the
  source of truth.
