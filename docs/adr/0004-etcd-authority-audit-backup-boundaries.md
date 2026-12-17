# 0004: Etcd authority, audit, and backup boundaries

- Status: Accepted
- Date: 2026-12-18

## Context

The etcd transactional backend introduces a multi-replica ownership path next to
the file-backed single-writer journal. The owner selected etcd v3 transactions
and dual serve/adapter deployment modes (RFC 0001 D1–D6). Three operational
questions need explicit boundaries so deployments do not accidentally mix
authorities or assume unsupported durability:

- one etcd prefix could otherwise be used by both `serve-etcd` and a direct
  adapter backend, creating two independent authority loops;
- the file audit log is local to the journal PVC and is intentionally rejected
  in Helm's multi-replica etcd mode;
- the file backup/verify/restore CLI operates on the journal and audit files,
  not on etcd snapshots.

## Decision

1. **One authority per prefix.** On first leadership the etcd backend writes a
   persistent `<prefix>/authority` marker containing either `serve`
   (`serve-etcd`) or `adapter` (direct adapter mode). A backend requesting the
   other mode fails closed with `lease.ErrFenced`; same-mode replicas may fail
   over normally. Changing authority requires an explicit operator migration
   and prefix cleanup, not an in-process switch.
2. **No shared etcd audit sink in this scope.** Etcd mode does not write a
   per-pod audit file and does not claim durable multi-replica audit logging.
   Deployments that require audit retention must use file mode with its PVC or
   provide an external log pipeline; a shared transactional audit sink is a
   future RFC/ADR if required.
3. **No shipped etcd backup/restore workflow in this scope.** `backup
   create|verify|restore` remains file journal+audit only. Operators must stop
   etcd writers and use an external etcd snapshot/restore procedure they own;
   the one-way stopped-writer migration/rollback rule in RFC 0001 D4 remains.
4. **Validation boundary.** Local real-etcd tests, Helm render fixtures, and the
   separate real-etcd adapter integration module are local evidence only. Owner
   cluster two-replica validation remains blocked by the owner environment; no
   HA claim is made.

## Alternatives

- **Allow mixed serve/adapter on one prefix.** Rejected: two authority loops
  could overwrite or misinterpret lease state despite per-transaction fencing.
- **Reuse a local per-pod audit file in etcd mode.** Rejected: replicas would
  write divergent local logs, while Helm explicitly disables local audit for
  multi-replica etcd mode.
- **Make etcd backup/restore look like the file backup CLI.** Rejected: etcd
  cluster snapshot semantics differ from journal+audit file pairs; pretending
  parity would hide operational requirements.

## Consequences

- Operators get a fast fail-closed error on accidental mixed-authority use.
- Multi-replica etcd deployments currently have no repository-provided audit
  durability or backup automation; these are explicit gaps, not silent defaults.
- The direct adapter real-etcd integration test remains in its own module so
  `plugins/kube-scheduler` stays free of an etcd client dependency.
