# Admission audit log

> Status: implemented ｜ last updated: 2026-12-16.
>
> The durable lease journal remains the authoritative occupancy state. The
> optional append-only audit log records admission decisions, lifecycle
> outcomes, reclaim, and compaction for operators and incident review. It does
> not add multi-replica coordination or device enforcement.

## Enabling it

`gpu-reconcile-scheduler serve -audit-log <path>` opens the JSONL file at
startup and appends one record per event with `fsync` after every line. The
Helm and kustomize admission modes enable it by default on the journal PVC:

```yaml
admission:
  auditLog: /var/lib/gpu-reconcile/events.jsonl
  auditMaxBytes: 104857600
  auditBackups: 5
```

Set `admission.auditLog=""` to disable the log, or `admission.auditMaxBytes: 0`
to disable rotation. The path must be under `admission.persistence.mountPath`,
like `admission.journalPath`. The file is created mode `0600` and its parent
directory mode `0750`.

## Event shape

Each line is one JSON object with a strictly increasing `sequence` and a
non-negative `at_millis`:

```json
{"sequence":1,"at_millis":1760000000000,"kind":"admit","outcome":"ok","method":"admit","caller":"scheduler-a","request_id":"attempt-1","pod_id":"team-a/pod-1","card_id":"card-0","node":"node-a","lease_id":"lease-1","state":"active"}
{"sequence":2,"at_millis":1760000001000,"kind":"reject","outcome":"error","method":"admit","caller":"scheduler-a","request_id":"attempt-2","pod_id":"team-a/pod-2","card_id":"card-0","node":"node-a","reason":"gate: measured_shortfall"}
```

| Field | Meaning |
|---|---|
| `sequence` | Log-assigned strictly increasing sequence; continues across restarts |
| `at_millis` | Admission clock timestamp in Unix milliseconds |
| `kind` | `admit`, `reserve`, `reject`, `activate`, `unreserve`, `complete`, `abort`, `heartbeat`, `reclaim`, or `compact` |
| `outcome` | `ok`, `replay` (idempotent create or transition replay), or `error` |
| `method` | HTTP route or maintenance operation |
| `caller` | Authenticated caller name from `-auth-config`, `default` for the shared token, or empty when unauthenticated |
| `request_id` | Optional create key or most recent lifecycle-transition idempotency key |
| `pod_id`, `card_id`, `node`, `lease_id` | Affected identifiers when known |
| `state` | Resulting lease state when a lease exists |
| `reason` | Gate/feasibility/validation error or reclaim reason |
| `detail` | Free-form maintenance detail such as `removed=1 cutoff=...` |

## What is persisted and what is not

| State | Durability |
|---|---|
| Leases and their `request_id`/`caller`/last-transition metadata | Durable in the lease journal; authoritative |
| Admission decisions and lifecycle outcomes | Durable in the audit log when `-audit-log` is set and appends succeed |
| Reclaim and compaction events | Durable in the audit log when maintenance writes succeed |
| Per-request admission metrics (`admission_requests_total`, errors, latency) | Process-local; reset on restart |
| Lease-state gauges, journal epoch, and revision | Derived from a consistent journal snapshot on scrape; not stored separately |
| Cards | Loaded from the configured trusted telemetry snapshot source on each request; the admission service does not own card durability |
| Caller tokens | Loaded from `-auth-config` or the environment at startup; never written to the journal or audit log (only the caller name is recorded) |

The audit log is not a transactional outbox. A lease commit is persisted to
the journal first; the handler then appends the event. If the append fails,
the request still reflects the committed lease, the service logs the error,
and `admission_audit_write_errors_total` increments. Maintenance reclaim and
compaction audit failures increment the same counter. The audit log tracks the
last append error and a broken latch; `/readyz` returns 503 while an error is
unresolved, and a later successful append clears a transient error. An operator
should alert on the counter and investigate the disk. The lease journal is the
reconciliation source of truth.

## Rotation and bounds

`serve` accepts `-audit-max-bytes <bytes>` (default `0`, disabled) and
`-audit-backups <n>` (default `5`, required `>= 1` when rotation is enabled).
Helm defaults to `104857600` bytes (100 MiB) with `5` backups; kustomize uses
the same defaults. Before appending a record that would cross the threshold,
the service closes the current file, shifts older segments to `.2`...`.N`,
removes the oldest segment beyond `N`, atomically renames the current file to
`<path>.1`, fsyncs the parent directory, and opens a new current file.
`sequence` remains monotonic across all segments and restarts. A single record
larger than the threshold is written to an empty current file rather than
looping.

The rotated segments are ordinary audit files with the same format and mode.
Operators must archive or ship them before they age out. The service does not
upload them, and it deletes segments beyond `auditBackups` during rotation.

`-audit-compress` (Helm `admission.auditCompress`, default `false`) gzips newly
rotated segments as `<path>.N.gz` after the atomic `.N` rename. It then removes
the plain `.N` and fsyncs the directory; it requires `-audit-log` and
`-audit-max-bytes > 0`. Existing plain `.N` segments remain readable, shift
without recompression, and age out normally, so compression can be enabled on
an existing log.

A crash between installing identical `.N.gz` and removing the plain `.N` is
healed on open by verifying the decompressed bytes match and removing the
duplicate plain file. A differing or corrupt plain/gzip pair, corrupt gzip, or a
sequence/format error still fails closed. Compression is not encryption or
tamper-evidence.

`gpu-reconcile-scheduler backup create -audit-log <path>` discovers and
includes the current file plus contiguous `.1..N` segments (plain or `.gz`) in
its manifest, preserves compressed names, and restore writes them back under
the same names; see [CLI](../integrations/cli.md#backup-and-restore). Lease
compaction via `-retention` only removes old terminal leases from the lease
journal (while retaining bounded create-request tombstones for idempotency)
and does not delete audit records.

## Fail-closed startup and integrity

`OpenAuditLogWithOptions` validates the current segment and every retained
rotation backup before appending. An unknown field, missing `kind`, a
non-contiguous or duplicate `sequence`, multiple JSON values on one line,
negative timestamp, empty line, truncated trailing line, missing `.1` while
older backups exist, or a sequence gap between backups and the current file
fails startup instead of silently rewriting or dropping audit history.

If the current file is missing or empty after a rotation crash, the sequence
resumes from the newest surviving backup. A crash during an append can leave at
most a truncated last line; copy the file aside, inspect it, and truncate the
partial line only after an explicit decision, or restore from backup. A partial write
or rotation failure during runtime is repaired or latched as broken so
subsequent appends fail instead of corrupting the log.

## Checks and acceptance

```bash
go test ./pkg/admission -run 'TestAuditLogAppendReopenAndContinue|TestAuditLogRejectsCorruptLogs|TestAuditLogConcurrentAppend|TestAuditLogRotatesAndPreservesSequence|TestAuditLogPrunesOldBackups|TestAuditLogRotationRecoversSequenceFromBackup|TestAuditLogRotationRejectsCorruptBackup|TestAuditLogConcurrentAppendDuringRotation|TestAuditLogCompressedRotationPreservesSequence|TestAuditLogCompressedRotationRejectsCorruptGzipAndDuplicateForms|TestAuditLogMixedPlainAndCompressedBackups|TestBackupRestorePreservesCompressedAuditSegments|TestAuditLogRecoversCrashDuplicatePlainAndGzip|TestAuditLogRecoversCrashPlainBackupWithoutCompression|TestAuditLogRejectsDifferingDuplicateAuditForms|TestHandlerAuditEvents|TestServerMaintainRecordsReclaimAndCompactAudit' -v
go test ./pkg/admission ./internal/cli
bash test/e2e/local/run.sh
```

- `TestAuditLogAppendReopenAndContinue` proves sequence continuity across
  close/reopen and mode-safe append after close.
- `TestAuditLogRotatesAndPreservesSequence` and
  `TestAuditLogPrunesOldBackups` prove bounded rotation, backup pruning, and
  monotonic sequences across segments.
- `TestAuditLogRotationRecoversSequenceFromBackup` proves a missing current
  file resumes from the newest backup without reusing a sequence.
- `TestAuditLogRotationRejectsCorruptBackup` proves corrupt, truncated,
  missing-newest, and gapped backup sets fail closed.
- `TestAuditLogConcurrentAppendDuringRotation` proves concurrent appends stay
  well-formed and ordered while rotating.
- `TestAuditLogCompressedRotationPreservesSequence`,
  `TestAuditLogCompressedRotationRejectsCorruptGzipAndDuplicateForms`, and
  `TestAuditLogMixedPlainAndCompressedBackups` prove gzip rotation, corrupt
  gzip and duplicate-form rejection, sequence continuity across reopen, and
  migration from plain to compressed segments.
- `TestBackupRestorePreservesCompressedAuditSegments` proves backup/verify/
  restore preserves `.N.gz` names and detects tampering.
- `TestAuditLogRejectsCorruptLogs` proves malformed, empty, out-of-order,
  gapped, multi-value, and truncated logs fail closed.
- `TestAuditLogConcurrentAppend` proves concurrent appends have unique ordered
  sequences.
- `TestHandlerAuditEvents` proves admit, replay, complete, and error events
  include caller/request/lease fields and that `/status` reports the audit
  sequence.
- `TestServerMaintainRecordsReclaimAndCompactAudit` proves maintenance records
  reclaim and compact events.
- `TestCreateVerifyRestoreBackupRoundTrip` and `TestVerifyBackupDetectsTampering`
  prove audit rotation segments are included in backups, manifest hashes detect
  corruption, and restore preserves the journal/audit pair.
- The local loopback smoke runs `serve -audit-log` with rotation and checks the
  files contain admit and complete events.

## Related

- [Persistence and HA](../architecture/persistence-ha.md)
- [Metrics](metrics.md)
- [Runbook](runbook.md)
- [CLI](../integrations/cli.md)
- [Gap register](gap-register.md)
