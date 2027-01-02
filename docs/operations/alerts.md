# Alert templates, outbox, and QR confirmation

Status: active engineering contract for local templates, dry-run delivery,
confirmation handles, and the narrow authenticated panel confirmation flow,
defined by
[ADR 0040](../adr/0040-alert-templates-outbox-and-qr-confirmation.md),
[ADR 0041](../adr/0041-panel-alert-confirmation-endpoint.md),
[ADR 0042](../adr/0042-feishu-rate-limits-alert-cooldown-and-panel-access-audit.md),
and [ADR 0043](../adr/0043-local-qr-cli-panel-integration-and-state-locks.md).
The full interface and lock contract is in
[alert confirmation integration](alert-confirmation-integration.md).
Real Feishu network delivery remains disabled and owner-gated; the panel can
preview and confirm one handle into the local outbox with the dry-run sender.

## Scope

`pkg/notify` provides a credential-free `Alert` model, a deterministic Feishu
message-card template, an outbox integration, a Feishu webhook sender that is
disabled without explicit configuration, and short-lived single-use
confirmation handles. The package is dependency-free and never sends network
traffic in tests or dry-run mode.

| Element | Contract |
|---|---|
| Alert | Bounded id/type/severity/status/dedupe key/source, optional cluster/region/zone/node/card/lease scope, observed time, template version, summary/detail, and runbook reference |
| Template | Version `v1` interactive card with red/orange/blue/green header, plain-text fields, observed UTC time, scope, runbook reference, and redacted secret-like text |
| Outbox | Existing local outbox dedupes by effective key, retries failed deliveries with bounded attempts/backoff, and records `dry_run` state when no sender is configured |
| Cooldown and suppression | `AlertSuppressor` applies bounded persisted cooldown, severity-escalation bypass, resolved reset, and explicit scope silence rules before the outbox dedupe/retry path |
| Feishu sender | Default off; requires an `https` URL on an explicit allowed-host list, rejects user info/query/fragment, non-443 ports, loopback/private/reserved addresses before dialing, does not follow redirects, bounds timeout and response size, and never exposes the webhook URL or secret in errors |
| Feishu rate limit | `FeishuRateLimit` bounds requests per time window and in-flight requests with defaults 20 per minute and 4 concurrent; waiting respects context cancellation and returns a redacted rate-limit error; limits are local per sender instance |
| Feishu response contract | Delivery requires HTTP 2xx and a JSON body whose `code` is `0` (and whose optional legacy `StatusCode` is `0`); Feishu reports keyword, address allowlist, signature, and request errors as HTTP 200 with a non-zero code. Errors carry only the HTTP status or the numeric code, never the body |
| QR handle | 32-byte opaque handle returned once; only its SHA-256 hash and the alert preview are persisted. The QR payload is a panel-base URL plus `action=<handle>` and contains no webhook secret, admission token, session cookie, or long-lived credential |
| Confirmation | Requires a live handle, role rank at least the configured required role, and explicit confirmation; role rank is `viewer < operator < admin`. Duplicate/expired/unknown handles are rejected; the outbox idempotency key prevents duplicate enqueue |
| Panel confirmation endpoint | `GET /alerts/confirm?action=<handle>` and `GET /api/alerts/confirmation?action=<handle>` preview the target/template without consuming or sending; `POST /alerts/confirm` requires authentication, role rank, a handle/actor/role-bound HMAC CSRF token, same-origin form submission, and `confirmation=confirm`, then consumes once, queues/flushes the local outbox, and appends an audit record. Default sender is dry-run; no webhook URL flag exists |
| QR output | Pure-Go byte-mode encoder (versions 1 through 15, level M, 412-byte capacity) renders deterministic SVG/PNG with fixed scale 8 and quiet zone 4; `alerts request -qr-out` writes one file atomically with mode `0600` and reports `qr_sha256` and geometry metadata |
| Shared state locks | `pkg/filelock` advisory locks on `<path>.lock`, atomic `0600` writes, reload-before-mutate for file-backed outbox and suppressor state, locked operations/access append; single-host cooperative scope only |
| CLI audit and role | `alerts request`/`preview`/`confirm`/`dispatch` accept `-operations-log` and local `-actor`/`-role` audit labels; preview/confirm enforce role rank; audits omit raw handles, URLs, and secrets; actor/role are not network authentication |
| Event dispatch | `alerts dispatch` maps bounded JSON event types to alerts, applies cooldown/silence policy, and queues into the dry-run outbox; no background sender or webhook flag exists |
| Panel confirmation authentication and limit | Confirmation requires `-rbac-file` by default; explicit `loopback-dev` and loopback `proxy` modes require a loopback listener and cannot combine with RBAC; POST `/alerts/confirm` is limited per actor/client address (default 10 per minute) with `429` and `Retry-After` |

## Feishu sender rate limit

`FeishuSender.RateLimit` takes `RequestsPerWindow`, `Window`, and
`MaxConcurrent`. Zero fields use the bounded defaults (`20`, one minute, `4`);
negative values fail before any network request. Each sender instance owns a
fixed request window and a concurrency semaphore; an attempt waits until a slot
is available or its context ends, then returns `ErrFeishuRateLimit` without
including the webhook URL, body, or credentials. This is local pacing, not a
distributed quota across processes or replicas.

## Feishu response contract

Feishu answers rejected messages with HTTP 200 and a JSON body whose `code` is
non-zero, so the sender parses the bounded body and reports delivery only when
`code` is `0` and the optional legacy `StatusCode` is `0`. A 2xx response that
is not JSON or lacks `code` is a failure. Errors name only the HTTP status or
the numeric code; the body is never logged or returned.

The documented configuration codes `9499` (bad request), `19021` (signature or
timestamp), `19022` (address allowlist), and `19024` (keyword) are permanent:
the outbox moves such a message to the terminal `failed` state after its first
attempt. The rate-limit code `11232` and unknown codes stay retryable under the
bounded backoff. A bot with signature verification enabled rejects every
message from this sender because signing is not implemented; a test bot must use
no security setting or a keyword that the message contains.

## Alert cooldown and suppression

`AlertSuppressor` applies local cooldown and silence policy before outbox
dedupe. The suppression key uses an explicit dedupe key when present; otherwise
it uses the alert type/source/scope without the event ID so repeated firing
observations share a cooldown. A firing alert inside cooldown is suppressed
unless severity escalates; a resolved notification always passes and clears
the key; a silence rule matches exact non-empty scope fields (empty fields are
wildcards) until its `UntilMillis` timestamp. State is capped at 2048 keys,
persisted atomically with mode `0600` when a path is configured, and corrupt or
unsupported state fails closed. `QueueFeishuAlertWithPolicy` evaluates the
policy before `QueueFeishuAlert`; outbox dedupe and retry semantics are
unchanged.

## Local CLI dry-run flow

The `alerts` CLI exposes the same contract as the panel confirmation endpoint
without a network sender:

```bash
# Render the versioned Feishu card from a credential-free alert JSON file.
gpu-reconcile-scheduler alerts render -file alert.json

# Create a single-use handle, confirmation URL, and deterministic QR image.
gpu-reconcile-scheduler alerts request -file alert.json \
  -confirmation-file confirmations.json \
  -confirm-base https://panel.example \
  -qr-out alert-confirmation.svg \
  -operations-log operations.jsonl

# Preview and confirm with an explicit role; queue only into the local outbox.
gpu-reconcile-scheduler alerts preview -confirmation-file confirmations.json \
  -handle <handle> -role operator -operations-log operations.jsonl
gpu-reconcile-scheduler alerts confirm -confirmation-file confirmations.json \
  -handle <handle> -actor operator-user -role operator \
  -outbox outbox.json -flush-dry-run -operations-log operations.jsonl

# Convert one bounded event JSON record through cooldown/silence to dry-run outbox.
gpu-reconcile-scheduler alerts dispatch -event-file event.json \
  -outbox dispatch-outbox.json -suppressor-state suppressor.json \
  -cooldown 5m -operations-log operations.jsonl -flush-dry-run
```

The `request` output contains the handle and confirmation URL and must not be
pasted into logs or public channels; the confirmation store persists only the
handle hash. `-actor`/`-role` are local audit labels, not authentication. The
QR file encodes only the confirmation URL with its opaque handle. `confirm
-flush-dry-run` and `dispatch -flush-dry-run` use the nil dry-run sender and
send no network request. There is no CLI flag that accepts a real webhook URL.
The CLI actor boundary and cleanup checklist are in
[local GPU and Feishu validation](local-gpu-and-feishu-validation.md).

## Local verification and dry-run

Run the package tests:

```bash
go test -race ./pkg/qr ./pkg/notify ./internal/panel ./internal/cli ./internal/operations
python hack/verify-qr-decode.py
python hack/verify-cross-process-locks.py
```

The package, CLI, and panel tests render deterministic cards, pin the QR
matrix and SVG/PNG hashes, verify redaction and validation, exercise dry-run
and fake-transport delivery, reject insecure webhook URLs and non-public
resolved addresses, and prove single-use/expiry/role, CSRF, explicit
confirmation, outbox dedupe, and audit behavior on the confirmation contract.
They also cover rate-window waits, concurrency caps, context cancellation,
invalid rate-limit configuration, cooldown, escalation, resolved reset,
silence, persistence, lock contention, concurrent instances, and corrupt-state
failure without network access. `hack/verify-qr-decode.py` decodes generated
PNG files locally with OpenCV when available; `hack/verify-cross-process-locks.py`
starts independent CLI processes against shared state files. Neither is a
required CI dependency. `hack/panel-browser-check.py` exercises the full
scan-preview-confirm-replay-expire browser flow on loopback. None of these
tests performs a real network export.

## Activation boundary

1. Real delivery requires owner approval and deployment configuration from
   environment variables or a Kubernetes Secret; no webhook URL or credential
   may be placed in source, examples, tests, panel JavaScript, or QR content.
2. The alert model, card template, outbox, deterministic QR output, and narrow
   panel confirmation endpoint per ADR 0041/ADR 0043 are implemented. The
   panel CLI always uses the dry-run sender and exposes no webhook URL flag;
   `alerts dispatch` is a deterministic dry-run entry point, not a background
   network sender.
3. All panel routes other than `POST /alerts/confirm` remain read-only; GPU,
   lease, admission, and configuration writes are still absent. The
   confirmation route requires `-confirmation-file`, `-alert-outbox`, and
   `-operations-log` distinct paths and fails closed when they are absent. It
   requires `-rbac-file` by default; explicit loopback development or loopback
   proxy modes cannot be combined with RBAC and require a loopback listener.
4. Local sender rate limits, cooldown/suppression, panel access audit, shared
   state locks, CLI role/audit consistency, and per-actor confirmation request
   limiting are implemented and tested. A real Feishu send test, secret
   rotation drill, egress policy validation, distributed or multi-replica rate
   limits, multi-host shared state, and cluster deployment remain owner-gated;
   the controlled local test script and skip behavior are documented in
   [local GPU and Feishu validation](local-gpu-and-feishu-validation.md).
