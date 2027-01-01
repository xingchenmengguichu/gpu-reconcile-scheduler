# 0041: Narrow panel alert-confirmation endpoint

- Status: Accepted
- Date: 2027-01-01

## Context

ADR 0039 keeps the panel read-only and defers any mutation route until an
approved write-operation contract exists. ADR 0040 defines alert templates,
outbox deduplication, and short-lived QR action handles, but defers the
authenticated confirmation endpoint. The active engineering goal requires the
complete scan-to-confirm flow: authenticate and validate the role, show the
alert target and template preview, require explicit confirmation, queue an
idempotent outbox delivery, and append an audit record without leaking
credentials or enabling general GPU or lease writes.

## Decision

Add exactly one mutation route, `POST /alerts/confirm`, as a narrow exception
to the read-only panel. Every other non-GET/HEAD method and path still returns
`405`; no GPU, admission, lease, catalog, or configuration write route is
added.

- `GET /alerts/confirm?action=<handle>` serves the confirmation page and
  `GET /api/alerts/confirmation?action=<handle>` returns the normalized alert
  target, required role, idempotency key, expiry, deterministic Feishu template
  preview, and a short-lived CSRF token. GET never consumes a handle, queues an
  outbox message, or sends network traffic; it may append a preview audit
  record.
- The flow is disabled unless `-confirmation-file`, `-alert-outbox`, and
  `-operations-log` are all configured as distinct paths. Enabling requires
  local HTTP Basic authentication or the legacy read-only caller; the role
  rank (`viewer < operator < admin`) must be at least the handle's
  `required_role` for preview and confirmation. Unauthorized roles receive
  `403`; unknown, expired, and used handles return `404`, `410`, and `409`.
- POST accepts only bounded `application/x-www-form-urlencoded` forms
  containing exactly `action`, `csrf_token`, and `confirmation=confirm`. The
  CSRF token is HMAC-SHA256 over the handle, actor name, and role using a fresh
  server key; cross-origin `Origin`/`Sec-Fetch-Site` requests and invalid tokens
  are rejected before any state change.
- On explicit confirmation, `notify.ConfirmAlert` consumes the single-use
  handle once, queues the Feishu card under its dedupe key, and the panel
  flushes the local outbox with a bounded context. The default sender is nil
  (dry-run state); tests inject a fake sender. The panel CLI exposes no webhook
  URL flag, so real Feishu delivery remains disabled and owner-gated.
- Every preview, successful confirmation, and rejected attempt appends a
  bounded, redacted `alert.preview` or `alert.confirm` operation record with
  actor, role, action, target, idempotency key, status, counts, and no raw
  handle, webhook secret, or admission token. The confirmation store persists
  only the handle hash; the page and JS never render the admission token or
  persist the handle or CSRF token in storage.

## Alternatives

- Leaving the panel endpoint deferred would keep ADR 0039's literal no-write
  rule but leave the scan confirmation flow unfinished and force operators to
  copy handles into a shell.
- Adding a general panel write API would bypass the admission lease authority
  and require a much broader authorization, CSRF, rollback, and audit model.
- Putting a webhook URL, admission token, or session cookie in the QR payload
  would let anyone who photographs the code send or read with long-lived
  authority.

## Consequences

- ADR 0039's read-only rule applies to all panel routes except this single
  authenticated, local-outbox confirmation endpoint. The legacy console remains
  frozen and separate.
- Operators can complete a QR scan with role validation, target and template
  preview, explicit confirmation, idempotent outbox queueing, and audit.
- Real Feishu delivery, public exposure, OIDC/multi-tenancy, and any GPU or
  lease mutation still require a separate owner-approved decision.
