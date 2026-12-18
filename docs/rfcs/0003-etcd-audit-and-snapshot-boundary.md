# 0003: Shared etcd audit sink and etcd snapshot backup/restore boundary

- Status: Proposed; no implementation claim (open for owner decision)
- Date: 2026-12-18
- Scope: audit durability and etcd snapshot backup/restore for the opt-in etcd lease backend
- Tracking: [G-26](../operations/gap-register.md); related [ADR 0004](../adr/0004-etcd-authority-audit-backup-boundaries.md), [RFC 0001](0001-leader-election-fencing.md), [evidence/etcd-ha.md](../../evidence/etcd-ha.md)

## Summary

[ADR 0004](../adr/0004-etcd-authority-audit-backup-boundaries.md) records two
explicit boundaries for the etcd lease backend:

1. etcd mode has no shared etcd audit sink: `serve-etcd` does not write a
   per-pod audit file, Helm disables the local file audit in multi-replica etcd
   mode, and no durable multi-replica audit claim is made;
2. the repository's `backup create|verify|restore` workflow covers file
   journal+audit pairs only, not etcd snapshots; operators own any external
   etcd snapshot/restore procedure, and no repository command is shipped.

This RFC proposes a direction for closing those two operational gaps without
pretending they are implemented now. Nothing in this RFC changes ADR 0004,
the file audit path, the etcd state machine, or the G-26 status. The
owner-cluster two-replica validation required by RFC 0001 remains blocked by
the owner environment, so no HA claim is made.

## Current boundary and failure model

The implemented etcd mode stores lease state under one key (`<prefix>/state`)
with `ModRevision` compare-and-swap, a persistent fence term
(`<prefix>/fence`), an election key, and an authority marker
(`<prefix>/authority`). Every mutation checks the current election session and
fence term. That protects lease transitions, but it does not answer two
operator questions:

- **Where is the audit trail?** In file mode, `<journal>` and `<audit>` are
  paired on one PVC and the backup CLI validates and restores them together.
  In etcd mode, multiple replicas share lease state but not a local audit
  file; a local file would diverge across pods, and the Helm etcd mode
  intentionally omits local audit mounting. An external log pipeline may
  collect pod logs, but it does not give a transactional ordering guarantee
  against committed lease mutations, and silently dropping events is possible.
- **What is a valid etcd backup?** An etcd snapshot is a whole-cluster
  snapshot, not a per-prefix or per-lease export. It may contain other
  prefixes, auth users/roles, and membership metadata; restoring it can roll
  back the election key, fence term, authority marker, and state key together.
  Restoring while a writer is active (or restoring a snapshot from before a
  term advance) risks resurrecting an old ownership view or reusing an older
  state revision. The file restore marker and revision guard do not apply to
  etcd keys.

## Proposed direction: shared audit sink (not implemented)

When audit retention is required for etcd mode, a future implementation should
choose one of these options and record it as an ADR:

| Option | Sketch | Trade-offs |
|---|---|---|
| Transactional audit in etcd | Write the lease state and an append-only audit record atomically in one etcd transaction (or ordered per-prefix audit keys) with monotonic audit sequence, term, request ID, caller, lease transition, and result. | Strong ordering with lease commits and naturally multi-replica; adds transaction size/latency and requires bounded retention/compaction and a read/export path. Still subject to etcd cluster restore loss/rollback. |
| External durable log pipeline | Emit structured audit events to a configured append-only sink (for example a collector/sidecar or managed log service), with retry/buffer and explicit failure behavior. | Avoids etcd write amplification and keeps audit independent of etcd availability; ordering against commits is not automatically atomic, delivery can duplicate/drop unless the sink idempotently keys on request ID/term, and operators must secure retention. |
| Dedicated audit service | A separate linearizable audit service owns the event log; admission calls it around or within the commit. | Clear ownership and retention boundary; introduces another dependency, failure mode, and consistency protocol in the admission path. |

Minimum requirements if this is taken forward:

- every accepted or rejected state-changing request produces an audit record
  keyed by `(term, request_id)` where a request ID exists, with caller, pod,
  card/node, transition, timestamp, and result; secrets and tokens are never
  recorded;
- the audit sequence and lease state remain consistent across failover and
  idempotent replays, and a duplicate `request_id` does not produce a second
  logical mutation record;
- the deployment explicitly chooses fail-closed (reject admission when audit
  cannot be recorded) or fail-open with observable drop accounting; the choice
  must be documented and tested;
- retention, compaction, and backup/restore of the audit sink are described
  with the same honesty as the file audit path.

Until such an option is implemented and validated, etcd mode remains without a
repository-provided shared audit sink. Operators needing audit retention must
use file mode with its PVC or a separately owned pipeline, and must not treat
pod logs or external collection as equivalent to file/etcd durable audit.

## Proposed direction: etcd snapshot backup/restore boundary (not implemented)

The repository should document and (if useful) add a thin verification helper,
not reuse the file `backup` CLI for etcd:

1. **Ownership and scope.** Backups target the etcd cluster (or managed etcd
   service), not one lease prefix. The operator records the etcd endpoint,
   cluster/member identity, snapshot tool/version, snapshot hash, and the etcd
   revision/term at the time of the snapshot. Prefix scope and any other keys
   in the snapshot are operator-visible.
2. **Quiesce before restore.** Before restoring lease state, stop or fence all
   writers for the affected prefix (`serve-etcd` replicas and direct-adapter
   processes), confirm ownership loss/termination, and prevent traffic from
   reaching them. Restoring while a writer is live is unsupported.
3. **Restore and reconcile.** Restore via the operator's etcd tooling
   (`etcdutl snapshot restore` or managed equivalent) into the intended
   cluster, then verify: the authority marker matches the configured mode
   (`serve` or `adapter`), the persistent fence term is not older than the
   last term recorded by the operator's pre-restore state, the state key is
   readable and decodes as a valid lease journal, and a single new leader
   advances the term before serving. If the restored term is older than the
   last observed term, fail closed until an operator resolves it rather than
   letting an old term sign admissions.
4. **Migration/rollback.** RFC 0001 D4 remains one-way: export/import only
   from a stopped local journal into an empty etcd prefix, with no dual-write.
   Rollback stops etcd writers and restores the last local journal backup.
   Etcd snapshot restore is not a substitute for the file backup manifest and
   restore marker.

Proposed deliverable boundary (if the owner accepts):

- documentation/runbook steps and a validation checklist remain the minimum;
  a helper, if added, verifies snapshot/restore metadata and post-restore
  authority/fence/state consistency and does not silently manage etcd
  membership or credentials;
- no committed credentials, certificates, or snapshot binaries; local tests
  must use temporary data directories and generated credentials/certificates;
- authentication/TLS and ACL setup remain deployment-owned; tests cover only
  the local endpoint configuration supplied by the operator.

## Open questions for the owner

| ID | Question | Default until decided |
|---|---|---|
| Q1 | Is durable audit required for etcd mode, or is file mode/external pipeline acceptable? | No repository-provided shared audit sink; no audit-durability claim. |
| Q2 | If required, which sink option and what is the admission behavior when the sink is unavailable? | Not implemented; document the chosen option before code. |
| Q3 | Should etcd backup/restore stay operator documentation only, or include a repository verification helper? | Documentation boundary only; no shipped etcd backup/restore command. |
| Q4 | What cluster/namespace target and window validate audit and restore behavior? | None available as of 2026-12-18; owner-cluster validation remains blocked. |

## Acceptance evidence needed if implemented

- local multi-process tests against real etcd that record audit ordering,
  failover/replay deduplication, and sink failure behavior (fail-closed or
  bounded fail-open);
- local or staging restore drill from an etcd snapshot with writers stopped,
  verifying authority/fence/state reconciliation and a rejected restore while
  a writer is active or after a term rollback;
- recorded operator procedure with commands, configuration, and raw results;
- owner-cluster two-replica validation before any HA or durable-audit claim.

## What this RFC does not do

- It does not implement a shared audit sink or an etcd backup/restore command;
  it does not change ADR 0004 or claim parity with the file backup CLI.
- It does not close G-26 or claim HA, and it does not weaken existing file-mode
  audit/backup guarantees or the etcd fencing contract.
- It does not authorize real-cluster, GPU, registry, or release operations.
