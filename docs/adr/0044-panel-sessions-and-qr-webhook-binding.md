# 0044: Panel sessions and QR binding of the Feishu webhook

- Status: Accepted
- Date: 2027-01-02

## Context

The panel's confirmation path ends in dry-run: CLI wiring leaves the outbox
sender nil because no webhook flag or environment input feeds the panel
(ADR 0041 and ADR 0043 forbid a webhook URL flag). The webhook is created in
the Feishu mobile app, so the operator holds it on a phone while the panel
runs elsewhere. The panel authenticates every request with HTTP Basic and has
no login, logout, or session, so a phone browser re-prompts for credentials.
ADR 0041 keeps `POST /alerts/confirm` as the only write route.

The owner asked for scan-to-bind from the panel, logout, encrypted or hidden
storage, empty images, and no secret in the repository. This ADR extends the
write surface by three routes and nothing else.

## Decision

### Sessions

`POST /session/login` accepts an `application/x-www-form-urlencoded` `name`
and `password` and verifies them against the existing RBAC file (salted
PBKDF2-HMAC-SHA256). Success mints a 32-byte random opaque session identifier
kept in a server-side file session store (JSON version 1, atomic `0600` write
under `pkg/filelock`, eight-hour expiry, at most 64 sessions with the oldest
evicted). The cookie `gpu_reconcile_panel_session` is `HttpOnly`,
`SameSite=Strict`, `Path=/`, `Max-Age=28800`, and `Secure` when the request
arrived over TLS.

Each session carries its own random CSRF token. `POST /session/logout`
requires it, deletes the session, and clears the cookie. Login attempts are
limited per client address (default 5 per minute), same-origin checked, and
recorded in the access audit; unknown users run a bounded dummy verifier.
HTTP Basic keeps working for scripts, and a valid session cookie authenticates
first. `GET /session/login` is the only page served without authentication,
and its `next` parameter accepts only a local `/bind` path.

### QR webhook binding

`GET /bind` (role `admin`) renders the binding page: current status (SHA-256
fingerprint prefix, bound time, bound actor; never the value), a QR image, and
a direct-entry form. The QR encodes `<external-base-url>/bind?code=<code>`
where the code is a 32-byte random one-time value that records the admin user
who rendered it, expiring after 60 seconds, single use, with at most eight
live codes per session. `-external-base-url` is optional; without it the page
shows the direct-entry form only.

`POST /notify/webhook` (role `admin`) accepts either `code` plus `webhook`
(phone flow: the caller is a logged-in admin session of the same user that
rendered the code, and the code is consumed on success) or `csrf_token` plus
`webhook` (direct entry by the same session). The webhook must pass
`notify.ValidateFeishuWebhookURL` against the fixed allowlist
`open.feishu.cn` and `open.larksuite.com`.

The webhook is stored AES-256-GCM encrypted with the key read only from the
restricted file named by the environment variable `PANEL_SECRET_KEY_FILE`
(exactly 32 bytes, POSIX mode `0600`). The store is `-notify-secret-file`
(JSON version 1: nonce and ciphertext, fingerprint prefix, bound time, bound
actor), written atomically with mode `0600` under `pkg/filelock`. Without a
key or a store path the routes answer `503` and nothing is stored.
`GET /api/notify/webhook` (role `admin`) returns only `bound`, `fingerprint`,
`bound_at_millis`, `bound_by`, and `enabled`.

After a successful bind, and at startup when a store decrypts, the panel
builds a `notify.FeishuSender` from the decrypted webhook and installs it as
the outbox sender, so confirmed alerts are delivered. No other component reads
the webhook.

### Boundaries

- Single host: sessions, codes, and the secret store are local files with
  advisory locks, not shared or multi-replica state.
- Plain HTTP exposes the session cookie and the pasted webhook on the network;
  loopback or TLS termination in front of the panel is required outside a
  trusted local network.
- A leaked key file decrypts the store; re-binding replaces the webhook but
  there is no key rotation.
- Images and examples carry no key, password hash, or webhook; Kubernetes
  examples use Secret references and placeholders.

## Alternatives

- Keep dry-run only and leave real delivery to a separate process: rejected;
  the owner needs the panel to deliver after confirmation.
- Accept the webhook through a CLI or panel flag: rejected by ADR 0041,
  ADR 0043, and the owner; flags leak into process lists and shell history.
- Keep the webhook in an environment variable read by the panel: adequate for
  Kubernetes, but it gives no scan-to-bind flow and cannot change without a
  restart.
- In-memory sessions: rejected by the owner's requirement of server-side file
  sessions.

## Consequences

- The panel gains real delivery capability. It stays off until a key, a store
  path, and a bound webhook all exist; dry-run remains the default.
- The write surface is four routes: `POST /alerts/confirm`,
  `POST /session/login`, `POST /session/logout`, and `POST /notify/webhook`.
  Everything else stays GET/HEAD.
- Tests cover login success, failure, and rate limit; cookie attributes;
  logout invalidation; code expiry, replay, and use by another user; role
  denial; missing key; ciphertext permissions; no echo; audit; and CSRF and
  Origin rejection. `hack/panel-browser-check.py` drives login, bind, and
  logout.
- `docs/security/threat-model.md`, `docs/operations/panel.md`, and
  `deploy/examples/alert-panel` document the new assets and routes.
