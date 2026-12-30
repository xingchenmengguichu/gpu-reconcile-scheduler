# Operator console

> **Historical frozen scope.** The operator console belongs to the frozen
> legacy `extender` compatibility mode and is not part of the active loop.
> `docs/scope.md` lists the production control plane, including this console,
> under frozen areas. Helm `activeLoop` rejects `admin.enabled` with
> `admin.enabled is only supported in extender mode`, and no active-loop
> template deploys this listener. Active-loop runtime visibility comes from
> Prometheus/Grafana, the scheduling listener's `/readyz` and `/metrics`, and
> read-only CLI diagnostics instead of this console. Maintenance changes here
> keep the legacy console truthful and safe; they do not wire it into the
> active loop.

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
both flags and `-admin-addr`. Add `-admin-client-ca <pem>` together with the
admin TLS flags to require and verify a client certificate (mTLS); it requires
`-admin-addr` and incomplete combinations fail startup. Client certificates do
not replace bearer authentication. The default remains server-only TLS, Helm
exposes `admin.tls.clientCASecret`/`admin.tls.clientCAKey`/
`admin.tls.clientCAMountPath`, certificates are not hot-reloaded, and this is
not a security certification.

An optional `-admin-auth-config` file (strict JSON, mounted read-only from a
Secret; Helm `admin.authConfigSecret`/`admin.authConfigKey`/`admin.authConfigMountPath`)
adds static named bearer identities with fixed roles `viewer` (GET config,
overview, audit), `operator` (viewer plus PUT config), `ingest` (POST telemetry
only), or `admin` (all admin routes). A viewer or operator session gets a
read-only or writable console according to the server-returned
`overview.access`; the admin listener remains authoritative. Legacy
`-admin-token` and `-admin-ingest-token` remain additive compatibility
credentials with actor names `admin` and `ingest`; duplicate tokens are
rejected and tokens are never logged or returned. The config file is checked
for content changes and reloaded atomically; a valid reload swaps identities
without restarting, while a corrupt, missing, oversized, or duplicate-union
reload is rejected and keeps the previous identities serving.

An `ingest` identity may optionally declare `"nodes":["node-a","node-b"]` to
limit telemetry ingestion to those valid node names. Duplicate, empty, or
invalid node names, an empty `nodes` array, and `nodes` on a non-`ingest` role
fail startup. A scoped identity receives `403` for a node outside its list
before any file write; legacy tokens and identities without `nodes` keep
all-node compatibility. This is static per-node scoping, not full RBAC or token
rotation.

An optional `-runtime-config-file <path>` persists runtime configuration to a
strict JSON file (`schema_version: 1`, state, audit ring). An existing file is
loaded at startup and takes precedence over startup weight/gate overrides;
corrupt, truncated, unknown-field, invalid, trailing, or duplicate-key files
fail startup without overwriting the file. Each update takes a same-host
advisory lock on `<path>.lock`, reads the persisted revision under that lock,
rejects a stale in-memory store with `ErrRevisionConflict` instead of
overwriting a newer revision, then writes a temp file in the same directory,
fsyncs it, renames it over the target, and fsyncs the directory; revision
numbers and audit entries (actor, reason, old/new values) continue across
restarts. Failures before the atomic rename (encode, temp write/chmod/fsync, or
rename) return `500` and leave the in-memory state, revision, and audit ring
unchanged. If the rename succeeds but the parent-directory fsync fails, the
save is commit-uncertain: the new snapshot is on disk and the committed
in-memory state, revision, and audit ring are retained rather than rolled
back; the API reports `500` and the operator must use `Reload`/`GET
/admin/config` to confirm the current revision before retrying. The advisory
lock and revision check serialize cooperating local processes on one host (or
a filesystem that honors advisory locks); they are not distributed fencing or
multi-replica consistency, so deploy one host writer group and reload stale
stores. Empty keeps the default process-local behavior that resets on restart.
Helm enables the file with `admin.runtimeConfigFile` and mounts a
ReadWriteOnce PVC at `admin.runtimeConfig.mountPath` (or
`admin.runtimeConfig.existingClaim`) while keeping one replica and `Recreate`.
`/admin/overview` reports `process_local: false` and a file-backed `persistence`
description when enabled.

Open <http://127.0.0.1:8081/ui> and paste the token. The token is kept in the
browser tab's session storage, not in a cookie or the page source. Prometheus
metrics remain on the scheduling API listener (`/metrics` on `:8080` by
default); the admin listener does not serve or proxy `/metrics` and the console
does not link to it.

## Console behavior

- **Connection.** Settings stay disabled until `GET /admin/config` succeeds.
  On success the token is stored in `sessionStorage` and the password field is
  cleared; it is never written back into the DOM, rendered, or logged. A page
  refresh with a stored token reconnects automatically without pre-filling the
  field. While connected, `Connect` is hidden until a new token is typed, at
  which point it becomes `Switch token`. `Disconnect` clears the stored token
  and resets the settings, overview, and audit view. A `401` clears the token
  and returns the console to the disconnected state. Disconnecting or switching
  tokens with unsaved configuration edits or an audit reason asks for
  confirmation first, and a `beforeunload` guard asks the browser to confirm
  leaving the page while edits or an audit reason are unsaved.
- **Switch and fields.** `Gate enabled` is a native checkbox with
  `role="switch"`, synced `aria-checked`, visible On/Off text, and keyboard
  operation; it is disabled while connecting, loading, or saving. The numbers,
  switch, and optional audit reason are wrapped in a disabled fieldset until
  connected. Labels, hints, and inline errors are associated with their inputs.
- **Audit reason.** `Audit reason (optional)` accepts printable ASCII up to 200
  characters. Leading/trailing whitespace is trimmed, internal whitespace is
  collapsed, and control or non-ASCII characters are removed before sending.
  The normalized value is sent in `X-Audit-Reason` only when non-empty and is
  cleared after a successful apply. Failed applies and rejected risky changes
  keep the text so the operator can retry.
- **Editing and applying.** The console tracks the last server snapshot. It
  enables `Apply changes` only when a configuration field differs from that
  snapshot and marks unsaved edits. Applying is non-optimistic and sends a
  partial `PUT` containing only the changed fields (`weights` is sent as one
  object when any weight changes). The server response replaces the local form
  and revision, then the audit and overview refresh. Buttons, fields, and the
  token input are disabled while a request is in flight; overlapping requests
  are prevented and stale responses are ignored.
- **Errors and validation.** Client-side validation mirrors the server:
  `margin_mib` and `max_age_ms` must be non-negative integers (`0` is valid),
  each weight must be finite and `>= 0`, and the weight total must be finite
  and greater than `0`. Invalid fields show inline messages, set
  `aria-invalid`, and receive focus on submit. A rejected `PUT` keeps the local
  edits and the previous server snapshot so the operator can correct and
  retry. Full `Reload` discards unsaved edits and says so in the status message;
  it asks for confirmation first when configuration edits or an audit reason
  are unsaved. Requests
  time out after 15 seconds. A failed audit refresh after a successful config
  load or save is reported as a warning instead of replacing the success
  message. After an ambiguous timeout, use `Reload` to confirm the server
  revision before applying again.
- **Status refresh.** `Refresh status` reloads only `GET /admin/overview` and
  `GET /admin/audit` and updates the `Updated HH:MM:SS UTC` timestamp. It never
  refetches `/admin/config`, so unsaved form edits, the dirty badge, and the
  Apply state are preserved. If the overview refresh fails, the previous
  overview remains visible with a card-level error and the status message
  reports the failure. Full `Reload` remains the separate destructive action
  that refetches configuration, audit, and overview.
- **Layout and audit.** The page is fully static HTML, CSS, and JavaScript
  served from the embedded assets: no build step, external fonts, CDN, or
  third-party dependencies. It follows light/dark `color-scheme`, stacks
  fields and buttons on narrow screens, stacks the audit and flow tables into
  labelled rows below 560px, and respects `prefers-reduced-motion`. Audit rows
  and flow rows (cards, leases, reservations, notifications) are built with
  DOM text nodes (`textContent`), never HTML injection; each flow cell carries
  a real `.cell-label` span plus `.cell-value` so mobile rows keep their
  column meaning when `thead` is hidden. Values from the API are rendered as
  text. The audit table shows newest entries first,
  includes `Time (UTC)`, `Actor`, `Revision`, `Reason`, `Fields`, and `Changes`
  columns (empty reasons render as `—`), and has an explicit empty state.
  Status messages use a live region (`role="status"`).
- **Overview and concurrency.** The read-only Runtime status card loads
  `GET /admin/overview`. Effective config labels each weight
  (`Interference`, `Gap`, `Packing`) with a normalized percentage when the
  weight total is positive. Durations such as `max_age_ms` and telemetry sample
  age are formatted in human-readable units (ms, s, min, h). The card shows
  health, readiness, telemetry, and pod inventory state badges, the service
  `version` and process `started_at` (UTC RFC3339), a formatted topology policy
  summary, and `form_policy` when present. It also renders `process_local` and
  `persistence` from the overview so file-backed and process-local modes are
  distinguishable, and `health.status` is `ok` only when readiness is true,
  telemetry and inventory are not in error, and an optional flow view is not
  degraded; otherwise it is `degraded`. Telemetry and
  inventory errors are rendered inside their items with `has-error` styling and
  `aria-describedby`/`aria-live` associations; overview fetch failures use a
  card-level error region. `GET /admin/config` returns an ETag revision and the
  UI sends `If-Match` with each partial PUT; a concurrent change returns `409`,
  keeps local edits, and asks the operator to Reload. If an overview response
  reports a revision above the form's baseline revision, the console shows a
  stale notice with a Reload action, disables Apply, and refuses to submit the
  old form, so a newer server revision is not overwritten by stale local state.
  Older clients that omit `If-Match` keep unconditional behavior. Disabling the
  gate or setting `max_age_ms=0` requires explicit confirmation. Runtime changes
  are process-local and reset on restart by default; optional
  `-runtime-config-file` persists them through a same-host advisory lock and
  revision check, and they are never replicated across hosts or replicas by
  this console.
- **Capabilities and strict controls.** `GET /admin/overview` includes
  `capabilities` with `require_freshness`, `can_disable_gate`, and
  `can_zero_max_age`. The values mirror the `PUT /admin/config` validation on
  the server. When `can_disable_gate` is false (strict freshness), the console
  disables the gate switch and shows a strict note; when `can_zero_max_age` is
  false, it sets the max-age minimum to `1`, rejects `0` in client validation,
  and shows a strict note. Older servers that omit `capabilities` keep the
  permissive writable behavior.
- **Request generations.** Overview requests are tracked with a generation
  counter and an `AbortController`; a newer overview request aborts the older
  one and an older response is ignored before it can render the overview or
  flow view. Config loads and writes likewise carry a generation and abort
  controller, and flow rendering carries its own generation guard, so
  auto-refresh, post-save refresh, and manual refresh cannot overwrite newer
  state with a late response.
- **Scheduling flow view.** With any `-flow-*` source or `-topology-file`
  configured, `/admin/overview` also returns a read-only `flow` section and the
  console shows a Scheduling flow card: all topology endpoints (node, switch,
  rack, domain) and explicit links with class, card declared-versus-measured
  gap and slice usage (stale computed with the gate max age against the sample
  timestamp even when the gate is disabled), admission leases prioritized with
  live/active first and showing source, allocation/claim/Pod identity, exact
  node/card/device/partition, and scheduled window/hard end, reservation
  estimates with current (`planned`, `held`, `starting`, `active`,
  `cancelling`) rows before terminal history, showing
  claim/Pod bindings and separated requested-lead, live wait, and idle-gap
  fields, and notification outbox rows newest-first with kinds/states/sent/
  error. Counts are totals and `truncated` flags mark capped lists.
  `updated_at_millis` is the newest source file/telemetry timestamp, never the
  request time, so a stopped controller or stale files remain visibly stale.
  `flow.source_freshness` lists a bounded fixed set of sources (`telemetry`,
  `topology`, `leases`, `reservations`, `notifications`) with
  `{source, state, updated_at_millis}`; `state` is `ok`, `error`, or
  `disabled`, and the console shows each source freshness separately. Invalid,
  non-positive, or out-of-range flow timestamps render as `—` instead of
  `Invalid Date` or an exception. The lease source is an optional read-only
  admission client (`-flow-admission-url`, token from
  `-flow-admission-token-env`, optional CA); reservation and notification
  sections read optional local JSON journals (`-flow-reservations-file`,
  `-flow-notifications-file`). The card never shows recipient addresses or
  message bodies and never writes to admission or the journals.
  `-flow-admission-timeout` defaults to 10s and is wired into the admission
  HTTP client and `FlowConfig.Timeout`; console flow reads are clamped to at
  most 10s so the admin server's 15s `WriteTimeout` keeps a 5s response margin
  (`flow timeout + 5s <= WriteTimeout`). Source files have size caps (topology
  1 MiB, reservation/outbox 4 MiB). Error text is redacted before truncation:
  known paths and absolute path tokens become basenames, notification
  `last_error` values are sanitized the same way, and each text field stays
  bounded at 300 bytes. Corrupt or unavailable sources show a degraded flow
  state and error message without blocking the configuration/audit endpoints.
  The status view auto-refreshes `/admin/overview` every 15 s only while the
  session is connected, the `Auto-refresh status` box is checked, and the page
  is visible; hiding the page, disconnecting, closing the tab, or receiving a
  401 cancels the timer and any in-flight request. Auto-refresh never reloads
  configuration or the audit log and never changes data. This remains an
  operator read-only feedback view, not a multi-tenant user portal: a `viewer`
  identity can read the flow overview for all tenants/cards exposed by the
  configured sources, with no per-tenant filtering in this release.
- **Optional access and form policy fields.** `/admin/overview` may include
  `"access": {"role": "viewer|operator|admin|ingest", "can_write": bool}` and
  `"form_policy": "legacy|strict"`. When `access.can_write` is `false`, the
  console shows a `Read-only` badge, disables configuration fields, the audit
  reason input, and `Apply changes`, and keeps `Refresh status` and the audit
  view available; status messages also announce the read-only state. When
  `access` is absent, the console treats the session as writable for backward
  compatibility. `form_policy` is rendered as `Legacy` or `Strict` when
  present and hidden otherwise.

## Screenshots

The screenshots below use synthetic runtime, telemetry, inventory, and audit
fixtures only.

![Operator console in light mode](../assets/console-light.png)

![Operator console in dark mode](../assets/console-dark.png)

![Operator console on a 390px wide mobile viewport](../assets/console-mobile.png)

![Operator console with read-only access](../assets/console-readonly.png)

### Optional local capture

`hack/capture-console.py` captures the screenshots and checks the console in a
real browser. It builds the local extender, serves the real embedded `/ui`
assets (verifying security headers and CSP through the real server), mocks the
admin JSON endpoints with deterministic synthetic data, and checks desktop
light/dark rendering, a 390x844 mobile viewport, read-only mode, audit reason
submission and rendering, status refresh preserving dirty edits, dirty
confirmation dialogs, the `beforeunload` guard, and invalid-field focus/ARIA
behavior. It requires a local Python Playwright installation with Chromium and
a Go toolchain:

```bash
python hack/capture-console.py
```

The script is not a required CI check. When Python Playwright is unavailable it
prints a skip message and exits successfully without modifying screenshots. It
generates a throwaway admin token per run in memory and never prints or stores
it.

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
changed non-secret settings. Audit entries record the authenticated identity
name (`admin`/`ingest` for legacy tokens); a client-supplied `X-Operator` header
is ignored rather than trusted for attribution. `GET /admin/overview` is
readable by `viewer`, `operator`, and `admin` identities and by the legacy
admin token; ingest-only credentials are rejected (`403` for a named `ingest`
identity, `401` on the legacy single-admin-token mux). It returns read-only
runtime, readiness, telemetry, inventory, optional topology summary,
`form_policy`, `access`, `capabilities`, `version`, and `started_at` metadata
without secrets. Admin listener bind/TLS load failures abort extender startup,
and a runtime admin listener failure stops the process instead of leaving a
partially available console.

## Security

- The admin listener is separate from the scheduling API and is disabled unless
  `-admin-addr` and an admin credential (`-admin-token` and/or a valid
  `-admin-auth-config`) are set.
- The token is compared in constant time and defaults to `EXTENDER_ADMIN_TOKEN`; the `-admin-token` flag is also accepted, but an environment variable is preferred so it does not appear in the process list. Do not
  put it in a flag in a shared process list or in git.
- Bind the admin listener to localhost or a management network. The chart can
  expose it as a ClusterIP Service port when `admin.enabled` is true, with the
  token read from `admin.existingSecret`; do not put it behind a public ingress.
  Set `admin.tls.enabled=true` and `admin.tls.secretName` to serve the admin
  listener over TLS (the Secret needs `tls.crt`/`tls.key`); the default remains
  plain HTTP unless that block is enabled. Optionally set
  `admin.tls.clientCASecret` and `admin.tls.clientCAKey` to require client
  certificates; this remains opt-in and off by default.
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
  does not enforce roles on its own; server-side route/method checks enforce the
  optional static roles, and the console reflects `access.can_write` to disable
  editing affordances while the admin listener remains authoritative. Audit
  attribution is the authenticated identity name (legacy tokens map to
  `admin`/`ingest`; `X-Operator` is not trusted), and admin bind/TLS
  configuration errors fail startup. Runtime configuration is process-local and
  resets on restart by default; optional `-runtime-config-file`/Helm
  `admin.runtimeConfigFile` persists it to a strict JSON file loaded at startup
  with a same-host advisory lock and revision check, atomic
  temp-write/fsync/rename, strict schema validation, unchanged in-memory state
  on pre-rename failure, and commit-uncertain semantics retaining the committed
  state/revision on a post-rename directory-sync failure. There is still no
  multi-host fencing, multi-replica consistency, or shared durable store
  (G-105 cross-replica boundary open); admin auth configs reload atomically on
  content change while keeping previous identities on error, but named
  identities remain static bearer tokens without rotation, SSO, or durable
  RBAC. Optional `-admin-client-ca`/Helm `admin.tls.clientCASecret` adds
  client-certificate verification on the admin TLS listener; it is off by
  default, does not hot-reload certificates, and is not a security
  certification.
- Console assets and admin responses are served with a self-only
  Content-Security-Policy for `/ui` (no inline script or style, no external
  origins), `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`,
  `Referrer-Policy: no-referrer`, `Permissions-Policy` disabling camera,
  microphone, geolocation, payment, and USB, `Cross-Origin-Resource-Policy:
  same-origin`, and `Cache-Control: no-store`. When the admin listener is
  configured with TLS, responses also include `Strict-Transport-Security:
  max-age=31536000`; plain HTTP admin listeners do not emit HSTS. Only `GET`
  and `HEAD` are accepted on `/ui` and its assets; unknown `/ui/*` paths return
  `404`. The UI HTML and assets never contain the admin token. The admin
  listener does not expose `/metrics`; scraping stays on the scheduling API
  listener.
