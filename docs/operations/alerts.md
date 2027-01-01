# Alert templates, outbox, and QR confirmation

Status: active engineering contract for local templates, dry-run delivery,
confirmation handles, and the narrow authenticated panel confirmation flow,
defined by
[ADR 0040](../adr/0040-alert-templates-outbox-and-qr-confirmation.md) and
[ADR 0041](../adr/0041-panel-alert-confirmation-endpoint.md). Real Feishu
network delivery remains disabled and owner-gated; the panel can preview and
confirm one handle into the local outbox with the dry-run sender.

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
| Feishu sender | Default off; requires an `https` URL on an explicit allowed-host list, rejects user info/query/fragment, non-443 ports, loopback/private/reserved addresses before dialing, does not follow redirects, bounds timeout and response size, and never exposes the webhook URL or secret in errors |
| QR handle | 32-byte opaque handle returned once; only its SHA-256 hash and the alert preview are persisted. The QR payload is a panel-base URL plus `action=<handle>` and contains no webhook secret, admission token, session cookie, or long-lived credential |
| Confirmation | Requires a live handle, role rank at least the configured required role, and explicit confirmation; role rank is `viewer < operator < admin`. Duplicate/expired/unknown handles are rejected; the outbox idempotency key prevents duplicate enqueue |
| Panel confirmation endpoint | `GET /alerts/confirm?action=<handle>` and `GET /api/alerts/confirmation?action=<handle>` preview the target/template without consuming or sending; `POST /alerts/confirm` requires authentication, role rank, a handle/actor/role-bound HMAC CSRF token, same-origin form submission, and `confirmation=confirm`, then consumes once, queues/flushes the local outbox, and appends an audit record. Default sender is dry-run; no webhook URL flag exists |

## Local CLI dry-run flow

The `alerts` CLI exposes the same contract as the panel confirmation endpoint
without a network sender:

```bash
# Render the versioned Feishu card from a credential-free alert JSON file.
gpu-reconcile-scheduler alerts render -file alert.json

# Create a single-use handle and optional confirmation URL for a QR renderer.
gpu-reconcile-scheduler alerts request -file alert.json \
  -confirmation-file confirmations.json \
  -confirm-base https://panel.example

# Preview and confirm with an explicit role; queue only into the local outbox.
gpu-reconcile-scheduler alerts preview -confirmation-file confirmations.json -handle <handle>
gpu-reconcile-scheduler alerts confirm -confirmation-file confirmations.json \
  -handle <handle> -actor operator-user -role operator \
  -outbox outbox.json -flush-dry-run
```

The `request` output contains the handle and confirmation URL and must not be
pasted into logs or public channels; the confirmation store persists only the
handle hash. `confirm -flush-dry-run` uses the nil dry-run sender and sends no
network request. There is no CLI flag that accepts a real webhook URL.

## Local verification and dry-run

Run the package tests:

```bash
go test -race ./pkg/notify
```

The package, CLI, and panel tests render deterministic cards, verify redaction
and validation, exercise dry-run and fake-transport delivery, reject insecure
webhook URLs and non-public resolved addresses, and prove single-use/expiry/
role, CSRF, explicit confirmation, outbox dedupe, and audit behavior on the
confirmation contract. `hack/panel-browser-check.py` also exercises the full
scan-preview-confirm-replay-expire browser flow on loopback. None of these
tests performs a real network export.

## Activation boundary

1. Real delivery requires owner approval and deployment configuration from
   environment variables or a Kubernetes Secret; no webhook URL or credential
   may be placed in source, examples, tests, panel JavaScript, or QR content.
2. The alert model, card template, outbox, and narrow panel confirmation
   endpoint per ADR 0041 are implemented. The panel CLI always uses the
   dry-run sender and exposes no webhook URL flag; no background alert
   dispatcher is added.
3. All panel routes other than `POST /alerts/confirm` remain read-only; GPU,
   lease, admission, and configuration writes are still absent. The
   confirmation route requires `-confirmation-file`, `-alert-outbox`, and
   `-operations-log` distinct paths and fails closed when they are absent.
4. A real Feishu send test, secret rotation drill, egress policy validation,
   confirmation rate limiting under a multi-client deployment, and cluster
   deployment remain owner-gated and unrun.
