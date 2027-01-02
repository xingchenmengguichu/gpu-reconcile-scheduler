# Alert confirmation integration contract

Status: active local engineering contract; last updated: 2027-01-02.
This page is the integration contract for the same-host QR, CLI, and panel
confirmation flow defined by
[ADR 0040](../adr/0040-alert-templates-outbox-and-qr-confirmation.md),
[ADR 0041](../adr/0041-panel-alert-confirmation-endpoint.md),
[ADR 0042](../adr/0042-feishu-rate-limits-alert-cooldown-and-panel-access-audit.md),
and
[ADR 0043](../adr/0043-local-qr-cli-panel-integration-and-state-locks.md).
It does not describe a production identity provider, a distributed queue, or
an enabled real Feishu sender.

## Components and flow

```text
alert JSON / event JSON
        |
        v
  alerts request ---- deterministic QR (SVG/PNG, opaque handle only)
        |                         |
        | current_user scans QR   v
        |                 GET /alerts/confirm?action=<handle>
        |                 GET /api/alerts/confirmation?action=<handle>
        v                         |
confirmation store  <----> panel auth (RBAC / loopback proxy)
 (hash only, lock)            |
        |                     v
        |             POST /alerts/confirm (form + CSRF + role + rate limit)
        |                     |
        +-------> confirmation consumed once + audit (operations JSONL)
                              |
                              v
                    local outbox (dry-run by default, lock)
                              |
                              v
             optional owner-gated FeishuSender (not wired into panel/CLI)

component event JSON -> alerts dispatch -> AlertSuppressor (cooldown/silence, lock)
                                     -> local outbox -> dry-run
```

The panel remains read-only except `POST /alerts/confirm`. The CLI never
accepts a webhook URL and never sends a network request. Real delivery is only
through an independently configured `FeishuSender` or the owner-gated live
test script described in
[local GPU and Feishu validation](local-gpu-and-feishu-validation.md).

## CLI contract

| Command | Required flags | Optional flags | Output and exit behavior |
|---|---|---|---|
| `alerts request` | `-file`, `-confirmation-file` | `-required-role operator\|viewer\|admin`, `-ttl`, `-confirm-base`, `-qr-out`, `-operations-log`, `-actor`, `-role` | Prints JSON with `alert_id`, `required_role`, `expires_at_millis`, `handle`, and optional `confirmation_url` and QR metadata. Exit `0` success, `1` runtime/store/QR-write failure, `2` usage or unsafe path/flag input. |
| `alerts preview` | `-confirmation-file`, `-handle` | `-operations-log`, `-actor`, `-role` (default `operator`) | Prints alert fields and Feishu card preview. Enforces role rank against the handle's `required_role`; exit `1` on unknown/expired/used/role failure, `2` usage errors. |
| `alerts confirm` | `-confirmation-file`, `-handle`, `-actor`, `-role`, `-outbox` | `-flush-dry-run`, `-operations-log` | Consumes the single-use handle, queues one outbox message under its dedupe key, prints alert ID/confirmed_by/outbox_enqueued/dry_run_flushed. Exit `1` on role/expiry/replay/store failure, `2` usage errors. |
| `alerts dispatch` | `-event-file`, `-outbox` | `-suppressor-state`, `-cooldown`, `-silence-file`, `-operations-log`, `-actor`, `-role`, `-flush-dry-run` | Prints JSON decision (`allowed`, `reason`, `retry_at_millis`, `suppression_key`, `enqueued`, `duplicate`, `outbox_state`, `dry_run_flushed`). Dry-run only; exit `1` on invalid event/state/store failure. |

`-actor` and `-role` for CLI commands populate local audit labels only. They
are not authentication and do not prove who ran the command. `alerts request`
prints the opaque handle and confirmation URL to stdout by design; do not
paste that output into logs or shared channels. The confirmation store keeps
only the SHA-256 handle hash.

### QR metadata

When `-qr-out` is used the request JSON includes `qr_path`, `qr_format`
(`svg` or `png`), `qr_sha256`, `qr_version`, `qr_modules`, `qr_mask`,
`qr_scale` (`8`), `qr_quiet_zone` (`4`), and `qr_error_correction` (`M`).
`-qr-out` requires `-confirm-base`; `.svg` and `.png` are the only accepted
extensions. Parent directory segments (`..`), missing parent directories,
directories, and symbolic-link targets are rejected before a handle is
created. Files are written atomically with mode `0600`. The encoded bytes are
the confirmation URL only; they never contain the admission token, webhook URL,
or alert detail.

## Panel confirmation contract

`GET /alerts/confirm?action=<handle>` renders the local confirmation page.
`GET /api/alerts/confirmation?action=<handle>` returns the target, required
role, idempotency key, expiry metadata, deterministic Feishu template, and
CSRF token without consuming the handle. `POST /alerts/confirm` accepts one
bounded `application/x-www-form-urlencoded` body with exactly `action`,
`csrf_token`, and `confirmation=confirm`, a same-origin `Origin`/
`Sec-Fetch-Site` check, role rank at least the handle's required role, and a
live single-use handle. It consumes the handle, queues and flushes the local
outbox, and appends an operations audit record.

| Condition | HTTP status | Error code |
|---|---|---|
| Invalid query/action/form or explicit confirmation missing | `400` | `invalid_query`, `invalid_action`, `invalid_form`, `confirmation_required` |
| Missing authentication or invalid proxy identity | `401` | `unauthorized` |
| Role below required role, cross-origin, invalid CSRF | `403` | `confirmation_forbidden`, `cross_origin_rejected`, `invalid_csrf` |
| Unknown handle | `404` | `confirmation_not_found` |
| Handle already consumed | `409` | `confirmation_used` |
| Handle expired | `410` | `confirmation_expired` |
| Body too large or wrong content type | `413`, `415` | `form_too_large`, `invalid_content_type` |
| Confirmation rate limit exceeded | `429` | `rate_limited` with `Retry-After` |
| Outbox/audit/template/internal failure | `500` | `outbox_error`, `audit_unavailable`, `template_error`, `internal_error` |
| Confirmation not configured or store unavailable | `503` | `confirmation_unavailable` |
| Any method other than GET/HEAD and the four POST routes (`/alerts/confirm`, `/session/login`, `/session/logout`, `/notify/webhook`) | `405` | `method_not_allowed` |

Confirmation authentication mode is selected by `-confirmation-auth-mode`:

| Mode | Listener/peer requirement | Identity |
|---|---|---|
| `rbac` (default) | `-rbac-file` required | HTTP Basic or a session cookie (ADR 0044) against local PBKDF2 verifiers; no-auth read mode is not allowed while confirmation is enabled. |
| `loopback-dev` | `-listen` must be loopback; cannot combine with `-rbac-file` | Explicit development mode with the legacy operator identity. Never expose it on a network listener. |
| `proxy` | `-listen` and immediate `RemoteAddr` must be loopback; cannot combine with `-rbac-file` | Trusted `X-Panel-User` and `X-Panel-Role` headers from a loopback reverse proxy that strips client-supplied values. |

POST requests are limited per actor and client address by a bounded
fixed-window limiter. The defaults are 10 requests per minute; configure with
`-confirm-rate-limit` and `-confirm-rate-window` (both must be positive).
Exceeding the limit returns `429`, sets `Retry-After`, audits a denied
`alert.confirm` record, and changes no confirmation state.

Explicit confirmation bypasses automatic alert cooldown and silence policy: a
human is deliberately confirming one live handle. Single-use handle state and
outbox dedupe still prevent replay and duplicate messages. Automatic dispatch
(`alerts dispatch` or Go API) applies `AlertSuppressor` cooldown, escalation,
resolved reset, and silence rules before the outbox.

## Session and webhook binding contract

ADR 0044 adds cookie sessions and the one-time QR binding of the Feishu
webhook. Sessions need `-session-file` with `-rbac-file` and `-operations-log`;
binding needs `-notify-secret-file` with alert confirmation and a key file
named by the environment variable `PANEL_SECRET_KEY_FILE`. The three POST
routes share the confirmation checks: same-origin, bounded form body, rate
limit, and an operations audit record.

| Route | Form fields | Success | Main rejections |
|---|---|---|---|
| `POST /session/login` | `name`, `password`, optional `next` | `200` JSON `{status: "ok", next, role}` plus `HttpOnly` `SameSite=Strict` cookie | `400 invalid_form`, `401 invalid_credentials`, `403 cross_origin_rejected`, `429 rate_limited` |
| `POST /session/logout` | `csrf_token` | `200` JSON `{status: "logged_out"}` plus cookie clear | `401 unauthorized` without a session, `403 invalid_csrf`, `403 cross_origin_rejected` |
| `POST /notify/webhook` | `code` + `webhook` or `csrf_token` + `webhook` | `200` JSON `{status: "bound", fingerprint, bound_at_millis, delivery_active}` | `400 invalid_form`/`invalid_webhook`, `403 forbidden`/`session_required`/`invalid_binding_code`/`invalid_csrf`, `429 rate_limited`, `503 notify_binding_disabled` |
| `GET /api/notify/webhook` | none | `200` JSON status without the value | `403 forbidden` below admin |

Login attempts are limited per client address (default 5 per minute) and
binding attempts per actor and client address (default 10 per minute). A
binding code is minted when an admin session renders `GET /bind` with
`-external-base-url` set, lives 60 seconds, records the minting user, and is
burned by any redemption attempt; only a session of that user can redeem it.
The webhook is validated against `open.feishu.cn` and `open.larksuite.com`,
stored as AES-256-GCM ciphertext with AAD
`gpu-reconcile-panel-notify-webhook-v1`, and never appears in any response,
template, audit record, or log.

## Alert event mapping

`notify.AlertEvent` accepts a bounded JSON object with `id`, `type`,
`observed_at_millis`, optional `severity`, `status`, `dedupe_key`, `source`,
`cluster`, `region`, `zone`, `node`, `card_id`, `lease_id`, `summary`,
`detail`, and `runbook_ref`. `type` must be one of the following; empty
severity/source/summary/runbook fields receive deterministic defaults.

| Event type | Alert type | Default severity | Default source | Default runbook reference |
|---|---|---|---|---|
| `admission_failure` | `admission_failure` | `critical` | `admission` | `docs/operations/runbook.md#admission-failure` |
| `lease_stale` | `lease_stale` | `warning` | `lease` | `docs/operations/runbook.md#lease-stale` |
| `catalog_conflict` | `catalog_conflict` | `warning` | `catalog` | `docs/operations/runbook.md#catalog-conflict` |
| `catalog_capacity_gap` | `capacity_gap` | `warning` | `catalog` | `docs/operations/runbook.md#capacity-gap` |
| `observer_stale_telemetry` | `stale_telemetry` | `warning` | `observer` | `docs/operations/runbook.md#stale-card` |
| `operation_failure` | `operation_failure` | `warning` | `operations` | `docs/operations/runbook.md#operation-failure` |

Alert normalization redacts URL- and secret-shaped text. Invalid event types,
missing IDs, missing observation times, corrupt suppressor state, and corrupt
or full outbox state fail closed. The suppression key is the explicit dedupe
key when present; otherwise it is the alert type/source/scope without event ID.

## Shared state files and lock protocol

| File | Format | Writer operations | Lock |
|---|---|---|---|
| confirmation store | JSON `{"records":[...]}` with handle hashes only | create, preview (read under lock), confirm | `<path>.lock` |
| alert outbox | JSON `{"messages":[...]}` | enqueue, flush, cancel, fail, requeue, prune | `<path>.lock` |
| suppression state | JSON `{"version":1,"states":{...}}` | evaluate/resolve | `<path>.lock` |
| operations log | bounded JSONL records | CLI and panel append | `<path>.lock` |
| access audit log | bounded JSONL records | panel append | `<path>.lock` |

File-backed outbox operations reload the on-disk state under the lock before
mutation; flush holds the lock across delivery attempts and the final save so
cooperating processes do not send the same queued message twice. Confirmation
store and suppression writes use unique temporary files in the target
directory, mode `0600`, fsync, atomic rename, and directory sync. Declared
paths for the confirmation store, outbox, operations log, and access audit log
must be distinct; collisions fail startup.

These are cooperative same-host advisory locks using `pkg/filelock`. They are
not distributed locks, leader election, network filesystem guarantees, or
protection against a process that ignores the lock. Run one panel instance per
shared state directory; multi-replica or shared-volume deployments require an
owner-approved storage/queue design that is not part of this contract.

## Deployment boundaries

Same-host deployment uses one shared directory owned by the CLI and panel
users, loopback panel listen address, RBAC file, and the three required state
paths. The panel should use `-rbac-file`; `loopback-dev` is only for a
developer's loopback testing. A QR file is generated on the CLI host and scanned
when the browser can reach the panel listener. See
[deploy/examples/alert-panel/README.md](../../deploy/examples/alert-panel/README.md)
for a reverse-proxy TLS example, Kubernetes Secret/PVC/NetworkPolicy sketch,
and cleanup notes.

Remote or phone scanning requires an HTTPS reverse proxy and a network path to
the panel. The panel itself has no TLS listener; terminate TLS at the proxy and
bind the panel to loopback whenever the proxy runs on the same host or pod.
The default deployment uses local RBAC behind the proxy. The `proxy` mode is
only for a loopback sidecar proxy that authenticates the user and strips
client-supplied `X-Panel-User` and `X-Panel-Role` headers before forwarding.
Do not expose `loopback-dev`, the raw panel listener, or the state directory to
untrusted networks. Real Feishu delivery remains owner-gated and off by
default; no panel or CLI flag accepts a webhook URL.

## Verification and risk matrix

Local checks:

```bash
go test -race ./pkg/qr ./pkg/notify ./internal/panel ./internal/cli ./internal/operations
python hack/verify-qr-decode.py
python hack/verify-cross-process-locks.py
python hack/panel-browser-check.py
bash hack/verify-active.sh
```

| Risk | Mitigation and evidence | Remaining boundary |
|---|---|---|
| QR encodes a secret or untrusted path | Only opaque confirmation URL encoded; path validation; permissions `0600`; `pkg/qr` and CLI tests | Local CLI path is trusted; OS-level filesystem permissions and endpoint security remain operator responsibilities. |
| Concurrent CLI/panel writes lose or duplicate state | File locks, reload-before-mutate, atomic writes; Go race tests and `hack/verify-cross-process-locks.py` | Not a multi-host/distributed lock; network filesystems with broken advisory locks are unsupported. |
| Confirmation exposed over network without authentication | Confirmation requires RBAC by default; loopback-dev/proxy require loopback listener; proxy requires loopback peer and strips headers | TLS termination and proxy header sanitization remain deployment responsibilities; not an OIDC or multi-tenant gateway. |
| Brute-force or replay of confirmation handles | Single-use handle, TTL, CSRF, role check, per-actor/address rate limit, audit | Rate limiter is per-process local state; restart resets windows. |
| Secret leakage in logs, QR, or outbox | Redaction, no handle/URL in audit, no webhook flags, browser and CLI tests | Real Feishu credentials and egress policy remain owner-gated. |
| Lock failure or corrupt state silently proceeds | Lock, parse, and validation errors fail closed; tests cover corrupt and unusable paths | Recovery requires operator repair or restoring a valid backup; no automatic repair. |

This contract is local functional evidence only. It does not claim production
availability, distributed coordination, native Linux claim-grade behavior, or
security certification.
