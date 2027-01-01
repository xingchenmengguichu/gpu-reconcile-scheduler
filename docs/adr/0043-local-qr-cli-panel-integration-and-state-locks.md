# 0043: Local QR, CLI, and panel integration with cross-process state locks

- Status: Accepted
- Date: 2027-01-02

## Context

ADR 0040 defined credential-free alert templates, local outbox dedupe/retry,
single-use confirmation handles, and a QR payload URL. ADR 0041 added the
authenticated form preview and confirmation endpoint. ADR 0042 added sender
rate limits, persisted alert cooldown, and panel access audit. Four local
integration gaps remained.

The CLI could request a handle and URL but could not render a deterministic
QR image. CLI and panel processes could share confirmation, outbox, audit, and
cooldown files without serializing writes, so concurrent local use could lose
records or duplicate delivery attempts. CLI alert actions had no common audit
contract or role-rank check, and the panel's legacy no-auth mode could preview
or confirm handles from non-loopback network clients when confirmation was
enabled. The panel also had no POST confirmation request limit and no local
entry point to convert component events into alerts through the cooldown and
outbox policy.

## Decision

### Deterministic QR output

`pkg/qr` is a dependency-free byte-mode QR encoder supporting versions 1
through 15 at error-correction level M (412-byte capacity). It renders
deterministic SVG and PNG with module scale 8 and quiet zone 4, and exposes a
SHA-256 matrix digest so fixed inputs can be pinned. `alerts request -qr-out
<path.svg|path.png>` requires `-confirm-base`, validates the output path
(parent directory must exist; parent segments and symbolic links are rejected),
and writes the file atomically with mode `0600`. The QR payload is only the
`/alerts/confirm?action=<opaque-handle>` URL; no admission token, webhook URL,
secret, or alert detail is encoded.

The request JSON adds `qr_path`,
`qr_format`, `qr_sha256`, version, module count, mask, scale, quiet zone, and
error-correction metadata. Local verification decodes generated PNG files with
OpenCV; Go tests pin the matrix and render hashes without external runtime
dependencies.

### Same-host state locks

All shared file states use the existing advisory exclusive lock in
`pkg/filelock` with lock path `<state-file>.lock` and atomic temp-file rename:
confirmation create/preview/confirm, every file-backed outbox mutation and
flush, operations/access audit append, and alert suppressor evaluate. File-backed
outbox operations reload the on-disk state under the lock before mutating, so
independent CLI and panel instances observe each other's writes; flush holds the
lock across selection, send/dry-run transition, and save so two processes do
not send the same message. Corrupt state, lock acquisition failure, and
unusable paths fail closed. In-memory outbox behavior is unchanged. This is a
single-host advisory lock; it is not leader election, multi-host fencing, or
safe coordination on filesystems that do not honor advisory locks.

### CLI audit, roles, and dispatch

`alerts request`, `preview`, `confirm`, and `dispatch` accept an optional
`-operations-log` and local `-actor`/`-role` audit labels written through the
bounded `internal/operations` JSONL contract with scope
`alert-confirmation`. Actor and role flags are local CLI labels, not network
authentication; documentation states this explicitly. `preview` and `confirm`
enforce the same `viewer < operator < admin` role rank as `pkg/notify`.
Success, role denial, expiry, replay, unknown handle, invalid input, and audit
failure paths are tested; raw handles, confirmation URLs, and alert secrets are
never written to the audit log.

`alerts dispatch` maps bounded JSON events to `notify.Alert` through the
canonical types `admission_failure`, `lease_stale`, `catalog_conflict`,
`catalog_capacity_gap`, `observer_stale_telemetry`, and `operation_failure`,
applies the persisted suppressor policy, and queues into the local outbox. The
CLI always uses the dry-run sender; no webhook flag or background sender is
added.

### Panel confirmation authentication and request limiting

Enabling confirmation requires `-rbac-file` by default. Two explicit local
modes are added: `loopback-dev` permits the legacy operator identity only when
the CLI also verifies that `-listen` is a loopback address; `proxy` accepts
`X-Panel-User` and `X-Panel-Role` only when the immediate peer and listener are
loopback, and the reverse proxy must strip client-supplied headers. Neither
mode can be combined with `-rbac-file`. `POST /alerts/confirm` is limited per
actor and client address by a bounded fixed-window limiter (default 10 requests
per minute; configurable with `-confirm-rate-limit` and
`-confirm-rate-window`), returning `429` with `Retry-After` and an audit record
when exceeded.

Explicit confirmation bypasses automatic alert cooldown and
silence policy because it is a deliberate human action on one live handle;
single-use handles and outbox idempotency still prevent duplicate effects.
Automatic dispatch applies the suppressor before the outbox.

### Activation boundary

The panel keeps `POST /alerts/confirm` as its only write route. No remote
handle-creation API, general write operation, or panel webhook URL flag is
added. A real Feishu verification is an independent owner-gated test that reads
`FEISHU_TEST_WEBHOOK_URL` or a restricted `FEISHU_TEST_WEBHOOK_FILE` and skips
with an explicit result when absent; it uses `FeishuSender` URL, host
allowlist, public-address, timeout, response-size, and rate limits, and never
logs the webhook value. The release candidate version surfaces are prepared
without creating a tag, GitHub Release, or registry push.

## Alternatives

- Adding a QR library dependency was rejected to keep the core dependency-free
  and reproducible.
- A remote panel API that creates handles would enlarge the write surface and
  was explicitly excluded.
- Holding state in memory only, or using one process to own all files, would
  break the approved same-host CLI plus panel workflow.
- Relying on deployment convention for confirmation authentication left the
  legacy no-auth panel reachable on non-loopback listeners; explicit modes make
  that boundary testable.

## Consequences

- Local operators can generate and scan a deterministic QR file on the same
  host that runs the panel, with shared state serialized across processes.
- Cooldown and outbox state survive restarts and concurrent local processes,
  while cluster/multi-host coordination remains an owner storage design task.
- Confirmation from network clients requires RBAC or an explicitly configured
  loopback proxy; loopback development remains available but explicit.
- Rate-limited and rejected confirmation attempts are auditable without
  exposing handles, query strings, passwords, tokens, or alert secrets.
- The full QR matrix and render outputs are pinned by tests and local decode
  verification; no production-scale QR or Feishu guarantee is implied.
