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
Helm admission mode enables it by default on the journal PVC:

```yaml
admission:
  auditLog: /var/lib/gpu-reconcile/events.jsonl
```

Set `admission.auditLog=""` to disable it. The path must be under
`admission.persistence.mountPath`, like `admission.journalPath`. The file is
created mode `0600` and its parent directory mode `0750`.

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
| `outcome` | `ok`, `replay` (idempotent create replay), or `error` |
| `method` | HTTP route or maintenance operation |
| `caller` | Authenticated caller name from `-auth-config`, `default` for the shared token, or empty when unauthenticated |
| `request_id` | Optional create idempotency key |
| `pod_id`, `card_id`, `node`, `lease_id` | Affected identifiers when known |
| `state` | Resulting lease state when a lease exists |
| `reason` | Gate/feasibility/validation error or reclaim reason |
| `detail` | Free-form maintenance detail such as `removed=1 cutoff=...` |

## What is persisted and what is not

| State | Durability |
|---|---|
| Leases and their `request_id`/`caller` metadata | Durable in the lease journal; authoritative |
| Admission decisions and lifecycle outcomes | Durable in the audit log when `-audit-log` is set and appends succeed |
| Reclaim and compaction events | Durable in the audit log when maintenance writes succeed |
| Per-request admission metrics (`admission_requests_total`, errors, latency) | Process-local; reset on restart |
| Lease-state gauges, journal epoch, and revision | Derived from a consistent journal snapshot on scrape; not stored separately |
| Cards | Loaded from the configured trusted telemetry snapshot source on each request; the admission service does not own card durability |
| Caller tokens | Loaded from `-auth-config` or the environment at startup; never written to the journal or audit log (only the caller name is recorded) |

The audit log is not a transactional outbox. A lease commit is persisted to
the journal first; the handler then appends the event. If the append fails,
the request still reflects the committed lease, the service logs the error,
and `admission_audit_write_errors_total` increments. An operator should alert
on that counter and investigate the disk. The lease journal is the
reconciliation source of truth.

## Fail-closed startup and integrity

`OpenAuditLog` validates every existing line before appending. An unknown
field, missing `kind`, non-increasing `sequence`, negative timestamp, empty
line, or truncated trailing line fails startup instead of silently rewriting
or dropping audit history. A crash during an append can leave at most a
truncated last line; copy the file aside, inspect it, and truncate the partial
line only after an explicit decision, or restore from backup.

There is no automatic audit-log rotation, compression, or retention in this
version. The file is append-only on the journal PVC; archive it with your
cluster log/backup tooling. Lease compaction via `-retention` only removes old
terminal leases from the lease journal and does not delete audit records.

## Checks and acceptance

```bash
go test ./pkg/admission -run 'TestAuditLogAppendReopenAndContinue|TestAuditLogRejectsCorruptLogs|TestAuditLogConcurrentAppend|TestHandlerAuditEvents|TestServerMaintainRecordsReclaimAndCompactAudit' -v
go test ./pkg/admission ./internal/cli
bash test/e2e/local/run.sh
```

- `TestAuditLogAppendReopenAndContinue` proves sequence continuity across
  close/reopen and mode-safe append after close.
- `TestAuditLogRejectsCorruptLogs` proves malformed, empty, out-of-order, and
  truncated logs fail closed.
- `TestAuditLogConcurrentAppend` proves concurrent appends have unique ordered
  sequences.
- `TestHandlerAuditEvents` proves admit, replay, complete, and error events
  include caller/request/lease fields and that `/status` reports the audit
  sequence.
- `TestServerMaintainRecordsReclaimAndCompactAudit` proves maintenance records
  reclaim and compact events.
- The local loopback smoke runs `serve -audit-log` and checks the file contains
  admit and complete events.

## Related

- [Persistence and HA](../architecture/persistence-ha.md)
- [Metrics](metrics.md)
- [Runbook](runbook.md)
- [CLI](../integrations/cli.md)
- [Gap register](gap-register.md)
