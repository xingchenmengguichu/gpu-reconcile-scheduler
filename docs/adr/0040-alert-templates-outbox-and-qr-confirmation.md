# 0040: Alert templates, outbox, and QR confirmation contract

- Status: Accepted
- Date: 2027-01-01

## Context

The repository has a local notification outbox and SMTP sender plus a demo
Alertmanager webhook sink, but no versioned alert templates, Feishu webhook
adapter, deduplication contract, or safe scan-to-confirm flow. Sending a real
message is an external side effect and must not be reachable through an
unapproved panel write route or leak a webhook secret into a QR code, log, or
browser.

## Decision

`pkg/notify` adds a versioned alert model and Feishu message-card template
renderer. An alert carries an id, type, severity, status, dedupe key, source,
cluster/region/zone/node/card/lease scope, observed timestamp, template
version, summary, and bounded detail. Rendered cards contain no credentials
and redact secret-like values.

A Feishu sender is disabled by default and only accepts an `https` webhook URL
on a configured allowed-host list. It rejects user info, fragments, query
values used as credentials, loopback, private, link-local, and reserved IP
addresses before dialing, does not follow redirects, bounds timeout and
response size, and never logs or returns the webhook URL or secret. Runtime
configuration comes only from environment variables, restricted files, or
Kubernetes Secrets. Local tests use an injected fake transport or dry-run
sender and never send real messages.

The local outbox contract keeps dedupe by alert idempotency key, bounded
attempts with backoff, explicit pending/sent/failed states, and sanitized
errors. Dry-run delivery records intent without network access.

QR confirmation is modeled as a short-lived, single-use action handle. The QR
payload contains only a panel confirmation URL and the opaque handle; it
contains no webhook secret, admission token, session cookie, or long-lived
credential. Scanning opens an authenticated confirmation view that checks the
actor role, previews the alert target and template, and requires explicit
confirmation before an idempotent outbox send. GET requests have no send side
effect; expired, replayed, unauthorized, and duplicate confirmations are
rejected and audited. The confirmation send endpoint is not enabled by this
ADR because the panel write-operation contract is not approved; the handle
model, template preview, dry-run, outbox, and fake-delivery tests are
implemented locally for later activation.

## Alternatives

- Embedding the Feishu webhook or a signed long-lived token in the QR code
  would leak sending authority to anyone who scans or photographs the code.
- Enabling automatic network delivery in tests would make CI nondeterministic
  and could send real alerts.
- Using an external queue or database would add dependencies before a
  durable multi-node delivery contract exists.

## Consequences

- Alert rendering, dedupe, retry, URL validation, dry-run, and QR handle rules
  are testable without external credentials or network access.
- Live Feishu delivery, the authenticated panel confirmation POST route, and
  public exposure require a later owner-approved activation decision and
  deployment configuration.
- Existing SMTP, outbox, admission, and panel read-only behavior remain
  unchanged.
