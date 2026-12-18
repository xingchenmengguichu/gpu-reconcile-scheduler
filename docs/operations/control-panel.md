# Operator console

The extender can expose a small operator console on a separate listener. It is
disabled by default. The console edits four runtime settings:

| Setting | Effect |
|---|---|
| `reconcile_enabled` | Turns the pre-bind gate on or off. Off admits declared-only fits; use only for a documented rollback. |
| `margin_mib` | Headroom subtracted from measured free memory. |
| `max_age_ms` | Maximum telemetry sample age. Zero disables the age check. |
| `weights` | Interference, gap, and packing weights. At least one must be positive. |

Every accepted update increments `config_revision`, appends an audit entry, and
sets `feature_enabled{feature="reconcile"}`. The console never changes the
directory, leases, or a cluster.

## Run

```bash
export EXTENDER_ADMIN_TOKEN="$(openssl rand -hex 16)"
export EXTENDER_ADMIN_INGEST_TOKEN="$(openssl rand -hex 16)"
gpu-reconcile-scheduler extender \
  -addr=:8080 \
  -admin-addr=127.0.0.1:8081 \
  -admin-token="$EXTENDER_ADMIN_TOKEN" \
  -admin-ingest-token="$EXTENDER_ADMIN_INGEST_TOKEN" \
  -admin-tls-cert=admin-tls.crt \
  -admin-tls-key=admin-tls.key
```

Omitting `-admin-ingest-token` keeps the single-token behavior: telemetry
ingestion also accepts the admin token. With both tokens set, the collector can
use the ingest token for `POST /admin/telemetry` without gaining access to
`/admin/config` or `/admin/audit`. Omitting `-admin-tls-cert`/`-admin-tls-key`
keeps the admin listener on plain HTTP for backward compatibility; TLS requires
both flags and `-admin-addr`.

Open <http://127.0.0.1:8081/ui> and paste the token. The token is kept in the
browser tab's session storage, not in a cookie or the page source.

## Console behavior

- **Connection.** Settings stay disabled until `GET /admin/config` succeeds.
  On success the token is stored in `sessionStorage` and the password field is
  cleared; it is never written back into the DOM, rendered, or logged. A page
  refresh with a stored token reconnects automatically without pre-filling the
  field. While connected, `Connect` is hidden until a new token is typed, at
  which point it becomes `Switch token`. `Disconnect` clears the stored token
  and resets the settings and audit view. A `401` clears the token and returns
  the console to the disconnected state.
- **Switch and fields.** `Gate enabled` is a native checkbox with
  `role="switch"`, synced `aria-checked`, visible On/Off text, and keyboard
  operation; it is disabled while connecting, loading, or saving. The numbers
  and switch are wrapped in a disabled fieldset until connected. Labels,
  hints, and inline errors are associated with their inputs.
- **Editing and applying.** The console tracks the last server snapshot. It
  enables `Apply changes` only when a field differs from that snapshot and
  marks unsaved edits. Applying is non-optimistic and sends a partial `PUT`
  containing only the changed fields (`weights` is sent as one object when any
  weight changes). The server response replaces the local form and revision,
  then the audit table refreshes. Buttons, fields, and the token input are
  disabled while a request is in flight; overlapping requests are prevented
  and stale responses are ignored.
- **Errors and validation.** Client-side validation mirrors the server:
  `margin_mib` and `max_age_ms` must be non-negative integers (`0` is valid),
  each weight must be finite and `>= 0`, and the weight total must be finite
  and greater than `0`. Invalid fields show inline messages, set
  `aria-invalid`, and receive focus on submit. A rejected `PUT` keeps the local
  edits and the previous server snapshot so the operator can correct and
  retry. `Reload` discards unsaved edits and says so in the status message.
  Requests time out after 15 seconds. A failed audit refresh after a successful
  config load or save is reported as a warning instead of replacing the
  success message. After an ambiguous timeout, use `Reload` to confirm the
  server revision before applying again.
- **Layout and audit.** The page is fully static HTML, CSS, and JavaScript
  served from the embedded assets: no build step, external fonts, CDN, or
  third-party dependencies. It follows light/dark `color-scheme`, stacks
  fields and buttons on narrow screens, stacks the audit table into labelled
  rows below 560px, and respects `prefers-reduced-motion`. Audit rows are
  built with DOM text nodes (`textContent`), never HTML injection; values from
  the API are rendered as text. The audit table shows newest entries first and
  an explicit empty state. Status messages use a live region (`role="status"`).
- **Overview and concurrency.** The read-only Runtime status card loads
  `GET /admin/overview`: effective config/revision, readiness, telemetry
  source/age/fresh/stale counts or last error, inventory state, and optional
  topology policy summary. It never renders tokens. `GET /admin/config`
  returns an ETag revision and the UI sends `If-Match` with each partial PUT;
  a concurrent change returns `409`, keeps local edits, and asks the operator
  to Reload. Older clients that omit `If-Match` keep unconditional behavior.
  The UI sends a bounded `X-Audit-Reason` note; audit entries render changed
  old/new values and the reason. Disabling the gate or setting
  `max_age_ms=0` requires explicit confirmation. Runtime changes are
  process-local and reset on restart; they are never persisted or replicated
  by this console.

## API

```bash
curl -s -H "Authorization: Bearer $EXTENDER_ADMIN_TOKEN" \
  http://127.0.0.1:8081/admin/config

curl -s -X PUT \
  -H "Authorization: Bearer $EXTENDER_ADMIN_TOKEN" \
  -H 'Content-Type: application/json' \
  -H 'If-Match: "1"' \
  -H 'X-Audit-Reason: margin rollback' \
  -d '{"margin_mib":256}' \
  http://127.0.0.1:8081/admin/config

curl -s -H "Authorization: Bearer $EXTENDER_ADMIN_TOKEN" \
  http://127.0.0.1:8081/admin/overview

curl -s -H "Authorization: Bearer $EXTENDER_ADMIN_TOKEN" \
  http://127.0.0.1:8081/admin/audit
```

`GET /admin/config` returns the current revision and settings plus an ETag.
`PUT` accepts a partial JSON object; unknown fields are rejected by the
decoder. Optional `If-Match` accepts a revision in ETag form and returns `409`
with the current ETag when it does not match; omitting it keeps legacy
unconditional behavior. `X-Audit-Reason` is sanitized and bounded. The audit
ring holds the last 100 entries and records per-field old/new values for
changed non-secret settings. Audit entries record the fixed actor `admin`; a
client-supplied `X-Operator` header is ignored rather than trusted for
attribution. `GET /admin/overview` is admin-token-only and returns read-only
runtime, readiness, telemetry, inventory, and optional topology summary
without secrets. Admin listener bind/TLS load failures abort extender startup,
and a runtime admin listener failure stops the process instead of leaving a
partially available console.

## Security

- The admin listener is separate from the scheduling API and is disabled unless
  both `-admin-addr` and `-admin-token` are set.
- The token is compared in constant time and defaults to `EXTENDER_ADMIN_TOKEN`; the `-admin-token` flag is also accepted, but an environment variable is preferred so it does not appear in the process list. Do not
  put it in a flag in a shared process list or in git.
- Bind the admin listener to localhost or a management network. The chart can
  expose it as a ClusterIP Service port when `admin.enabled` is true, with the
  token read from `admin.existingSecret`; do not put it behind a public ingress.
  Set `admin.tls.enabled=true` and `admin.tls.secretName` to serve the admin
  listener over TLS (the Secret needs `tls.crt`/`tls.key`); the default remains
  plain HTTP unless that block is enabled.
  Restrict the port to the operator and collector networks with a NetworkPolicy
  (`networkPolicy.enabled` plus `adminFrom`/`apiFrom` in the chart).
- The same listener accepts `POST /admin/telemetry?node=<node>` to ingest one
  node's snapshot. It requires the ingest token when `-admin-ingest-token` is
  set (the admin token is also accepted), or the admin token in single-token
  mode, plus `-telemetry-dir`; it writes the file atomically for the standard
  extender to merge.
- Helm `admin.ingestTokenKey` names an optional key in `admin.existingSecret`
  for the ingest token and passes it to the extender and collector by default.
  The default remains one admin token with access to all admin routes.
- The console is an operator convenience, not a multi-tenant control plane. It
  has no per-user identity or role model; audit attribution is the fixed
  `admin` actor (the `X-Operator` header is not trusted), and admin bind/TLS
  configuration errors fail startup. Runtime configuration is process-local
  and resets on restart; there is no durable or cross-replica configuration
  store (G-105 open).
- Console assets are served with a self-only Content-Security-Policy (no inline
  script or style, no external origins), `X-Content-Type-Options: nosniff`,
  `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer`, and
  `Cache-Control: no-store`. Only `GET` and `HEAD` are accepted on `/ui` and
  its assets; unknown `/ui/*` paths return `404`. The UI HTML and assets never
  contain the admin token.
