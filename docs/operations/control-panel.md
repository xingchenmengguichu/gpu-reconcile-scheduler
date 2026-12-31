# Operator console

> **Historical frozen scope.** The operator console belongs to the frozen
> legacy `extender` compatibility mode and is not part of the active loop.
> `docs/scope.md` lists the production control plane, including this console,
> under frozen areas. The active loop has no built-in panel: Helm `activeLoop`
> rejects `admin.enabled` (`admin.enabled is only supported in the legacy
> extender mode; activeLoop uses the shared telemetry volume`), and no
> active-loop template deploys this listener. Active-loop runtime visibility
> comes from Prometheus/Grafana, component `/readyz` and `/metrics`, and the
> read-only `status` CLI command instead of this console. Maintenance changes
> here keep the legacy console truthful and safe; they do not wire it into the
> active loop.

The extender can expose a small operator console on a separate listener. The
listener is disabled by default (`-admin-addr` empty). The console edits
runtime settings:

| Setting | Effect |
|---|---|
| `reconcile_enabled` | Pre-bind gate switch. The `extender` command runs the strict active contract, so the gate must stay enabled; `PUT /admin/config` rejects `false` with `400` and `/admin/overview` reports `capabilities.can_disable_gate=false`. |
| `margin_mib` | Headroom subtracted from measured free memory. |
| `max_age_ms` | Maximum telemetry sample age. The strict active contract requires a positive value; `0` is rejected with `400` and `/admin/overview` reports `capabilities.can_zero_max_age=false`. |
| `weights` | Interference, gap, and packing weights. At least one must be positive. |

`capabilities.require_freshness` is `true` on the CLI listener; legacy library
handlers that do not enable strict freshness may still report the permissive
`can_disable_gate`/`can_zero_max_age` values. The server validation is
authoritative, and the console mirrors the reported capabilities.

Every accepted update increments `config_revision`, appends an audit entry, and
sets `feature_enabled{feature="reconcile"}`. The console never changes the
directory, leases, or a cluster.

## Run

`-admin-addr` defaults to empty, which disables the admin listener. Enabling it
requires an admin credential: `-admin-token` (default from
`EXTENDER_ADMIN_TOKEN`) or `-admin-auth-config`. Prefer the environment variable
so the token is not part of the process arguments.

### Local HTTP (loopback only)

Plain HTTP is for `127.0.0.1` only; do not bind it to a shared interface.

```bash
export EXTENDER_ADMIN_TOKEN="$(openssl rand -hex 16)"
gpu-reconcile-scheduler extender \
  -addr=:8080 \
  -admin-addr=127.0.0.1:8081
```

Open <http://127.0.0.1:8081/ui> and paste the token.

### TLS

Generate a local self-signed certificate with a `127.0.0.1` subject
alternative name, or use `mkcert 127.0.0.1` and pass its outputs.

```bash
openssl req -x509 -newkey rsa:2048 -nodes -days 7 \
  -keyout admin-tls.key \
  -subj "/CN=127.0.0.1" \
  -addext "subjectAltName=IP:127.0.0.1" > admin-tls.crt

export EXTENDER_ADMIN_TOKEN="$(openssl rand -hex 16)"
gpu-reconcile-scheduler extender \
  -addr=:8080 \
  -admin-addr=127.0.0.1:8081 \
  -admin-tls-cert=admin-tls.crt \
  -admin-tls-key=admin-tls.key
```

Open <https://127.0.0.1:8081/ui>. A browser warns until the certificate or its
issuer is trusted; `mkcert 127.0.0.1` avoids the local warning. TLS requires both
`-admin-tls-cert` and `-admin-tls-key` plus `-admin-addr`. Add
`-admin-client-ca <pem>` and the TLS flags to require and verify a client
certificate (mTLS); client certificates do not replace bearer authentication.
Certificates are not hot-reloaded, and this is not a security certification.

The token stays in the browser tab's session storage, not in a cookie or the
page source. Prometheus metrics remain on the scheduling API listener
(`/metrics` on `:8080` by default); the admin listener does not serve or proxy
`/metrics` and the console does not link to it.

### Tokens and identities

Omitting `-admin-ingest-token` keeps the single-token behavior: telemetry
ingestion also accepts the admin token. With both tokens set, the collector can
use the ingest token for `POST /admin/telemetry` without gaining access to
`/admin/config` or `/admin/audit`.

An optional `-admin-auth-config` file (strict JSON, mounted read-only from a
Secret; Helm `admin.authConfigSecret`/`admin.authConfigKey`/
`admin.authConfigMountPath`) adds static named bearer identities:

| Role | Allowed routes | `overview.access.can_write` |
|---|---|---|
| `viewer` | GET `/admin/config`, `/admin/overview`, `/admin/audit` | `false` |
| `operator` | viewer routes plus PUT `/admin/config` | `true` |
| `admin` | all admin routes | `true` |
| `ingest` | POST `/admin/telemetry` only | no overview access |

The overview reports the authenticated caller's `access.role` and
`access.can_write`; the admin listener stays authoritative. Legacy
`-admin-token` and `-admin-ingest-token` remain additive compatibility
credentials with roles `admin` and `ingest` and actor names `admin` and
`ingest`. Duplicate tokens are rejected and tokens are never logged or
returned. The config file reloads atomically on content change: a valid reload
swaps identities without restarting, while a corrupt, missing, oversized, or
duplicate-union reload is rejected and keeps the previous identities serving.

An `ingest` identity may optionally declare `"nodes":["node-a","node-b"]` to
limit telemetry ingestion to those node names. Duplicate, empty, or invalid
node names, an empty `nodes` array, and `nodes` on a non-`ingest` role fail
startup. A scoped identity receives `403` for a node outside its list before
any file write; legacy tokens and identities without `nodes` keep all-node
compatibility. This is static per-node scoping, not full RBAC or token rotation.

### Legacy Helm admin Service

In the frozen extender chart (`activeLoop.enabled=false` and
`admission.enabled=false`), `admin.enabled=true` requires
`admin.existingSecret` (token key `admin.tokenKey`, default `token`). The chart
renders an in-pod `-admin-addr=:<admin.port>` and exposes it as a ClusterIP
Service; `admin.port` defaults to `9091`. The Service name is the chart fullname:
the release name when it already contains `gpu-reconcile-scheduler`, otherwise
`<release>-gpu-reconcile-scheduler`.

```bash
kubectl port-forward svc/<service-name> 9091:9091
```

Open `http://127.0.0.1:9091/ui` for plain HTTP, or `https://127.0.0.1:9091/ui`
when `admin.tls.enabled=true` (the Secret needs `tls.crt`/`tls.key`; optional
`admin.tls.clientCASecret` enables mTLS).

An optional `-runtime-config-file <path>` persists runtime configuration to a
strict JSON file (`schema_version: 1`, state, audit ring). An existing file is
loaded at startup and takes precedence over startup weight and gate overrides.
Corrupt, truncated, unknown-field, invalid, trailing, or duplicate-key files
fail startup without overwriting the file.

Each update takes a same-host advisory lock on `<path>.lock`, reads the
persisted revision under that lock, and rejects a stale in-memory store with
`ErrRevisionConflict` instead of overwriting a newer revision. It then writes a
temp file in the same directory, fsyncs it, renames it over the target, and
fsyncs the directory. Revision numbers and audit entries (actor, reason,
old/new values) continue across restarts.

Failures before the atomic rename (encode, temp write/chmod/fsync, or rename)
return `500` and leave the in-memory state, revision, and audit ring unchanged.
If the rename succeeds but the parent-directory fsync fails, the save is
commit-uncertain. The new snapshot is on disk and the committed in-memory
state, revision, and audit ring are retained rather than rolled back. The API
reports `500`; the operator must use `Reload` or `GET /admin/config` to confirm
the current revision before retrying.

The advisory lock and revision check serialize cooperating local processes on
one host (or a filesystem that honors advisory locks). They are not distributed
fencing or multi-replica consistency, so deploy one host writer group and
reload stale stores. Empty keeps the default process-local behavior that resets
on restart.

Helm enables the file with `admin.runtimeConfigFile` and mounts a ReadWriteOnce
PVC at `admin.runtimeConfig.mountPath` (or `admin.runtimeConfig.existingClaim`)
while keeping one replica and `Recreate`. `/admin/overview` reports
`process_local: false` and a file-backed `persistence` description when enabled.

## Console behavior

- **Connection.** Settings stay disabled until `GET /admin/config` succeeds.
  On success the token is stored in `sessionStorage` and the password field is
  cleared; it is never written back into the DOM, rendered, or logged. A page
  refresh with a stored token reconnects automatically without pre-filling the
  field. While connected, `Connect` is hidden until a new token is typed, at
  which point it becomes `Switch token`.
- **Disconnect and leave guards.** `Disconnect` clears the stored token and
  resets the settings, overview, and audit view. A `401` clears the token and
  returns the console to the disconnected state. Disconnecting or switching
  tokens with unsaved configuration edits or an audit reason asks for
  confirmation first. A `beforeunload` guard asks the browser to confirm leaving
  the page while edits or an audit reason are unsaved.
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
  `margin_mib` must be a non-negative integer; `max_age_ms` must be positive
  when `capabilities.can_zero_max_age` is false (otherwise `0` is valid); each
  weight must be finite and `>= 0`; and the weight total must be finite and
  greater than `0`. Invalid fields show inline messages, set `aria-invalid`,
  and receive focus on submit.
- **Rejected writes, reload, and timeout.** A rejected `PUT` keeps the local
  edits and the previous server snapshot so the operator can correct and retry.
  Full `Reload` discards unsaved edits and says so in the status message; it
  asks for confirmation first when configuration edits or an audit reason are
  unsaved. Requests time out after 15 seconds. A failed audit refresh after a
  successful config load or save is reported as a warning instead of replacing
  the success message. After an ambiguous timeout, use `Reload` to confirm the
  server revision before applying again.
- **Status refresh.** `Refresh status` reloads only `GET /admin/overview` and
  `GET /admin/audit` and updates the `Updated HH:MM:SS UTC` timestamp. It never
  refetches `/admin/config`, so unsaved form edits, the dirty badge, and the
  Apply state are preserved. If the overview refresh fails, the previous
  overview remains visible with a card-level error and the status message
  reports the failure. Full `Reload` remains the separate destructive action
  that refetches configuration, audit, and overview.
- **Layout.** The page is fully static HTML, CSS, and JavaScript served from
  the embedded assets: no build step, external fonts, CDN, or third-party
  dependencies. It follows light/dark `color-scheme`, stacks fields and buttons
  on narrow screens, stacks the audit and flow tables into labelled rows below
  560px, and respects `prefers-reduced-motion`.
- **Audit and flow rendering.** Audit rows and flow rows (cards, leases,
  reservations, notifications) are built with DOM text nodes (`textContent`),
  never HTML injection. Each flow cell carries a real `.cell-label` span plus
  `.cell-value` so mobile rows keep their column meaning when `thead` is hidden.
  Values from the API are rendered as text. The audit table shows newest entries
  first, includes `Time (UTC)`, `Actor`, `Revision`, `Reason`, `Fields`, and
  `Changes` columns (empty reasons render as `—`), and has an explicit empty
  state. Status messages use a live region (`role="status"`).
- **Overview rendering.** The read-only Runtime status card loads
  `GET /admin/overview`. It shows health, readiness, telemetry, and pod
  inventory state badges, plus `version`, `started_at` (UTC RFC3339), a
  formatted topology summary, `form_policy`, `process_local`, and `persistence`.
  Effective config labels weights (`Interference`, `Gap`, `Packing`) with a
  normalized percentage when the total is positive, and durations render in
  human-readable units. Readiness uses the same ownership-filtered,
  handler-clock decision as `/readyz`, so a stale or filtered-out snapshot is
  not reported ready while the probe returns 503. `health.status` is `ok` only
  when readiness is true, telemetry and inventory are not in error, and an
  optional flow view is not degraded; otherwise it is `degraded`.
- **Overview errors.** Telemetry and inventory errors render inside their items
  with `has-error` styling and `aria-describedby`/`aria-live` associations;
  overview fetch failures use a card-level error region.
- **Config concurrency.** `GET /admin/config` returns an ETag revision and the
  UI sends `If-Match` with each partial PUT; a concurrent change returns `409`,
  keeps local edits, and asks the operator to Reload. If an overview reports a
  revision above the form baseline, the console shows a stale notice, disables
  Apply, and refuses to submit the old form. Older clients that omit `If-Match`
  keep unconditional behavior. When the capabilities allowed it, disabling the
  gate or setting `max_age_ms=0` required explicit confirmation; the strict
  active listener rejects both.
- **Capabilities and strict controls.** `GET /admin/overview` includes
  `capabilities` with `require_freshness`, `can_disable_gate`, and
  `can_zero_max_age`; the values mirror the `PUT /admin/config` validation.
  When `require_freshness` is true (`extender` CLI), both mutation capabilities
  are false: the console disables the gate switch, sets the max-age minimum to
  `1`, rejects `0`, and shows strict notes. Older servers that omit
  `capabilities` keep permissive writable behavior.
- **Request generations.** Overview requests use a generation counter and an
  `AbortController`; a newer overview request aborts the older one and an older
  response cannot render over newer state. Config loads and writes carry the
  same generation and abort guard, and flow rendering has its own generation
  guard, so auto-refresh, post-save refresh, and manual refresh cannot overwrite
  newer state with a late response.
- **Flow view.** With any `-flow-*` source or `-topology-file` configured,
  `/admin/overview` returns a read-only `flow` section and the console shows a
  Scheduling flow card. It renders topology endpoints and links, cards with
  declared-versus-measured gap and slice usage, leases prioritized live/active
  first with source, allocation/claim/Pod identity, node/card/device/partition,
  and scheduled window/hard end, reservations ordered current before terminal
  history with claim/Pod bindings and lead/wait/idle-gap fields, and
  notifications newest-first. Counts are totals; `truncated` flags mark capped
  lists.
- **Flow liveness.** `updated_at_millis` is the newest source file or telemetry
  timestamp, never the request time, so a stopped controller or stale files
  remain visibly stale. `flow.source_freshness` lists `telemetry`, `topology`,
  `leases`, `reservations`, and `notifications` as
  `{source, state, updated_at_millis}` with `state` `ok`, `error`, or
  `disabled`; the console shows each source separately. Card staleness uses the
  gate max age against the sample timestamp even when the gate is disabled.
  Invalid, non-positive, or out-of-range timestamps render as `—` instead of an
  exception.
- **Flow sources and limits.** The lease source is an optional read-only
  admission client (`-flow-admission-url`, token from
  `-flow-admission-token-env`, optional CA); reservations and notifications
  read optional local JSON journals (`-flow-reservations-file`,
  `-flow-notifications-file`). The card never shows recipient addresses or
  message bodies and never writes to admission or the journals. Flow reads are
  time-bounded below the admin server write deadline, source files have size
  caps, and error text is redacted to basenames and bounded before display.
  Corrupt or unavailable sources degrade the flow view without blocking config
  or audit endpoints.
- **Flow visibility.** This is an operator read-only feedback view, not a
  multi-tenant user portal: a `viewer` identity can read the flow overview for
  all tenants and cards exposed by the configured sources, with no per-tenant
  filtering in this release.
- **Auto-refresh.** The status view polls `/admin/overview` every 15 s only
  while connected, `Auto-refresh status` is checked, and the page is visible.
  Hiding the page, disconnecting, closing the tab, or receiving a `401` cancels
  the timer and in-flight requests. Auto-refresh never reloads configuration or
  the audit log and never changes data.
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
unconditional behavior. `X-Audit-Reason` is sanitized and bounded.

The audit ring holds the last 100 entries and records per-field old and new
values for changed non-secret settings. Audit entries record the authenticated
identity name (`admin` or `ingest` for legacy tokens); a client-supplied
`X-Operator` header is ignored rather than trusted for attribution.

`GET /admin/overview` is readable by `viewer`, `operator`, and `admin`
identities and by the legacy admin token. Ingest-only credentials are rejected:
`403` for a named `ingest` identity and `401` on the legacy single-admin-token
mux. It returns read-only runtime, readiness, telemetry, inventory, optional
topology summary, `form_policy`, `access`, `capabilities`, `version`, and
`started_at` metadata without secrets.

Admin listener bind and TLS load failures abort extender startup. A runtime
admin listener failure stops the process instead of leaving a partially
available console.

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
  does not enforce roles on its own; server-side route and method checks enforce
  the optional static roles, and the console reflects `access.can_write` to
  disable editing affordances while the admin listener remains authoritative.
  Audit attribution is the authenticated identity name (legacy tokens map to
  `admin` or `ingest`; `X-Operator` is not trusted), and admin bind/TLS
  configuration errors fail startup.
- Runtime configuration is process-local and resets on restart by default.
  Optional `-runtime-config-file` / Helm `admin.runtimeConfigFile` persists it to
  a strict JSON file loaded at startup, with a same-host advisory lock and
  revision check, atomic temp-write/fsync/rename, strict schema validation,
  unchanged in-memory state on pre-rename failure, and commit-uncertain
  semantics on a post-rename directory-sync failure.
- There is still no multi-host fencing, multi-replica consistency, or shared
  durable store. Admin auth configs reload atomically on content change while
  keeping previous identities on error, but named identities remain static
  bearer tokens without rotation, SSO, or durable RBAC.
- Optional `-admin-client-ca` / Helm `admin.tls.clientCASecret` adds
  client-certificate verification on the admin TLS listener. It is off by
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
