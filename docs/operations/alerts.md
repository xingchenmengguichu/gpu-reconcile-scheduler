# Alert templates, outbox, and QR confirmation

Status: active engineering contract for local templates, dry-run delivery, and
confirmation handles, defined by
[ADR 0040](../adr/0040-alert-templates-outbox-and-qr-confirmation.md). Real
Feishu delivery and the authenticated panel send endpoint are not enabled.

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

## Local CLI dry-run flow

The `alerts` CLI exposes the local contract without adding panel write routes
or a network sender:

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

The package and CLI tests render deterministic cards, verify redaction and
validation, exercise dry-run and fake-transport delivery, reject insecure
webhook URLs and non-public resolved addresses, and prove single-use/expiry/
role checks on the confirmation handle contract. They perform no real network
requests.

## Activation boundary

1. Real delivery requires owner approval and deployment configuration from
   environment variables or a Kubernetes Secret; no webhook URL or credential
   may be placed in source, examples, tests, panel JavaScript, or QR content.
2. The alert model and card template are ready for a future notification worker or
   panel confirmation endpoint, but this round adds no panel write route and no
   background alert dispatcher.
3. The panel confirmation page and POST confirmation route remain deferred
   until a write-operation ADR approves permissions, audit, idempotency,
   CSRF/session protection, rate limits, and rollback.
4. A real Feishu send test, secret rotation drill, egress policy validation, and
   cluster deployment remain owner-gated and unrun.
