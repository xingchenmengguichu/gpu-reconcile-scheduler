# Local operations panel

The `panel` subcommand serves an optional local operations and admission
panel from the same binary and container image as the other commands. It has
its own listener, embedded static pages, GET JSON endpoints backed by the
admission API, an optional local CLI operation log, and configured component
readiness probes, plus one narrow authenticated alert-confirmation form.

The panel is not the [legacy operator console](control-panel.md). The legacy
console stays frozen in the compatibility `extender` mode. The panel has no
configuration editor, GPU/lease/admission write action, OIDC or multi-tenant
access model, and no claim-grade evidence role. Its write routes are
`POST /alerts/confirm`, which consumes one short-lived QR handle and queues one
credential-free alert in a local outbox after authentication, role validation,
target/template preview, and explicit confirmation, plus the three session and
webhook binding routes from ADR 0044; the default sender is dry-run. See
[ADR 0039](../adr/0039-read-only-operations-console-and-local-rbac.md),
[ADR 0040](../adr/0040-alert-templates-outbox-and-qr-confirmation.md),
[ADR 0041](../adr/0041-panel-alert-confirmation-endpoint.md),
[ADR 0042](../adr/0042-feishu-rate-limits-alert-cooldown-and-panel-access-audit.md),
and [ADR 0044](../adr/0044-panel-sessions-and-qr-webhook-binding.md).
The admission server remains the lease and identity authority.

## Pages

| Page | Path | Content | Units |
|---|---|---|---|
| Overview | `/`, `/overview` | Admission readiness, lease counts, stale telemetry, and declared-versus-measured gap summary. | count, MiB |
| Leases | `/leases` | State, card, and node filters; lease details and `transition_history` ordered by sequence with time and `request_id`. | MiB, UTC |
| Cards | `/cards` | Card capacity, node, optional zone, declared and measured free memory, gap, freshness age, stale flag, and live lease count. | MiB, seconds |
| Catalog | `/catalog` | Declared and measured card views merged with live lease occupancy, status, available capacity, slice accounting, conflicts, and differences; filters by node, zone, and status. | count, MiB, slices |
| Topology | `/topology` | Cards, stale telemetry, positive gap, declared and measured free memory, and live leases grouped by node and optional availability zone. | count, MiB |
| Components | `/components` | Readiness, HTTP status, latency, and bounded error summary for each configured component. | milliseconds |
| Events / Audit | `/events` | Read-only audit-event tail, newest first, with page-size and offset controls and explicit empty or unavailable states. | count, UTC |
| Operations | `/operations` | Read-only API audit records merged with bounded CLI operation records, filters by source/status, pagination, and bounded output details. | count, UTC |
| Alert confirmation | `/alerts/confirm?action=<handle>` | Authenticated, role-checked target and Feishu template preview, single-use expiry display, explicit confirmation checkbox, and dry-run outbox result. Not linked from navigation; reached from a QR confirmation URL. | count, UTC |

Every page has its own title, heading, description, and navigation entry except
the direct-link Alert confirmation page. The pages use light and dark color
schemes, stack controls on narrow viewports, and respect
`prefers-reduced-motion`. The navigation contains no write action.

## API

The panel serves GET JSON endpoints and one narrow POST route. Every method or
path other than `GET`/`HEAD` and `POST /alerts/confirm` returns `405`; mutation
methods on `/alerts/confirm` return `405` with `Allow: GET, HEAD, POST`. The
panel has no arbitrary upstream proxy route.

`POST /alerts/confirm` accepts only bounded
`application/x-www-form-urlencoded` forms with exactly `action`, `csrf_token`,
and `confirmation=confirm`. It requires authentication, role rank at least the
handle's `required_role`, a same-origin `Origin`/`Sec-Fetch-Site` check, a
valid HMAC CSRF token bound to the handle and actor, and a live single-use
handle. Success consumes the handle, queues one alert under its effective
dedupe key, flushes the local outbox (dry-run by default), appends an audit
record, and returns the alert ID, idempotency key, outbox state, and delivered
and failed attempt counts. `GET` never consumes a handle, queues an alert, or
sends network traffic.

POST attempts are limited per actor and client address
(default 10 per minute, configurable); `429` includes `Retry-After` and is
audited. Error responses use `400`, `401`, `403`, `404`, `409` (already used),
`410` (expired), `413`, `415`, `429`, `500`, or `503`. The full contract and
error-code table is in
[alert confirmation integration](alert-confirmation-integration.md).

| Endpoint | Behavior |
|---|---|
| `GET /api/overview` | Calls `GET /readyz`, `GET /status`, and optional `GET /cards`. Reports admission readiness, lease counts, card summary, and `degraded` with `degraded_reasons`. |
| `GET /api/leases?state=&card=&node=` | Reads `GET /status` and filters by exact state, card ID, or node. Unknown parameters return `400`. |
| `GET /api/leases/{id}` | Returns one lease and its `transition_history` from `GET /status`; an unknown lease returns `404`. |
| `GET /api/cards` | Reads `GET /cards` and adds `gap_mib`, `freshness_age_millis`, node/zone counts, and the optional `zone` field returned by admission. |
| `GET /api/catalog?node=&zone=&status=&kind=&limit=&offset=` | Reads `GET /catalog` and returns filtered, paged reconciled entries and differences with summary counts and `total_entries`/`matched_entries` metadata. |
| `GET /api/topology` | Reads `GET /cards` and groups capacity, stale counts, positive gaps, free memory, and live leases by node and optional zone. |
| `GET /api/events?limit=&offset=` | Reads the `GET /events?limit=N` tail and returns newest-first pages. `limit` defaults to `50` and is at most `200`; `offset` plus `limit` is at most `500`. |
| `GET /api/components` | Probes each configured `<component-url>/readyz` in parallel and returns status, latency, and a bounded error summary in configured order; viewer role receives no component error text. |
| `GET /api/operations?source=&status=&role=&actor=&scope=&action=&target=&limit=&offset=` | Merges admission audit events (`api`) and the optional local CLI operation log (`cli`), applies server-side role visibility, filters, and returns newest-first pages. |
| `GET /api/operations/{id}` | Returns one visible operation record with bounded output; viewer role is denied and admin-role records are hidden from operator. |
| `GET /api/alerts/confirmation?action=<handle>` | Returns the normalized alert target, required role, idempotency key, expiry, deterministic Feishu card preview, and CSRF token when confirmation is enabled and the role is sufficient; `503` when disabled, `404`/`410`/`409` for unknown/expired/used handles. |
| `POST /alerts/confirm` | Consumes one handle after authentication, role, CSRF, origin, and explicit form checks; queues and flushes one idempotent local outbox alert; appends a bounded audit record. |
| `GET /healthz` | Reports panel process liveness only; upstream state appears on the pages. |

When admission returns `404` or `403` for `GET /cards`, `GET /catalog`, or
`GET /events`, the panel returns `200` with `"available": false`,
`"state": "unavailable"`, a message, and a null data array. The UI shows an
explicit unavailable or not enabled notice instead of an empty table. Other upstream failures return a
JSON error with `502`, `503`, or `504` and a bounded message. The panel caps an
upstream response at 4 MiB, does not follow redirects, and bounds every
upstream request with `-timeout` and the request context.

## Flags

| Flag | Default | Meaning |
|---|---|---|
| `-listen` | `127.0.0.1:8090` | Panel listen address as `host:port`. |
| `-admission-url` | required | Admission base URL with `http` or `https`; no user info, query, or fragment. |
| `-token-env` | `ADMISSION_TOKEN` | Environment variable holding the admission `read_only` bearer token. |
| `-token-file` | empty | File holding the admission `read_only` bearer token; takes precedence over `-token-env`. |
| `-ca` | empty | Optional PEM CA bundle for an https admission or component URL. |
| `-component` | repeatable | Readiness target as `name=url`; the panel polls `<url>/readyz` without credentials. |
| `-timeout` | `5s` | Upstream request timeout; must be greater than zero. |
| `-rbac-file` | empty | Local RBAC JSON file with named users, roles, and per-user salted PBKDF2-HMAC-SHA256 verifiers (`password_salt`, `password_hash`, optional `password_iterations`); required when alert confirmation is enabled unless an explicit loopback mode is selected. Enables HTTP Basic authentication and server-side role visibility. |
| `-operations-log` | empty | Append-only JSONL operation and audit log read by the Operations page; required when alert confirmation is enabled so preview/confirm/denied attempts are audited. |
| `-access-audit-log` | empty | Optional append-only JSONL audit log for authenticated page/API accesses and denied authentication or authorization attempts; must be distinct from the confirmation store, alert outbox, and operations log when configured. |
| `-confirmation-file` | empty | Optional short-lived single-use alert confirmation store; requires `-alert-outbox` and `-operations-log` with distinct paths. |
| `-alert-outbox` | empty | Optional local alert outbox path flushed after confirmation; requires `-confirmation-file` and `-operations-log`. The panel CLI has no webhook URL flag: delivery is dry-run until an admin binds a webhook (ADR 0044). |
| `-confirmation-auth-mode` | `rbac` | Alert confirmation authentication boundary: `rbac` (default, requires `-rbac-file`), `loopback-dev` (explicit local development identity; loopback `-listen` only; cannot combine with RBAC), or `proxy` (loopback trusted `X-Panel-User`/`X-Panel-Role` headers; loopback `-listen` and loopback peer only; cannot combine with RBAC). |
| `-confirm-rate-limit` | `10` | Maximum `POST /alerts/confirm` attempts per actor and client address per window; must be positive. |
| `-confirm-rate-window` | `1m` | Fixed rate-limit window for confirmation POST attempts; must be positive. |
| `-session-file` | empty | Optional session store that enables cookie login and logout (ADR 0044); requires `-rbac-file` and `-operations-log`; the file is written atomically with mode `0600`. |
| `-login-rate-limit` | `5` | Maximum `POST /session/login` attempts per client address per window; must be positive. |
| `-login-rate-window` | `1m` | Fixed rate-limit window for login attempts; must be positive. |
| `-notify-secret-file` | empty | Optional AES-256-GCM encrypted Feishu webhook store (ADR 0044); requires alert confirmation; binding answers `503` until the environment variable `PANEL_SECRET_KEY_FILE` names a restricted key file. |
| `-external-base-url` | empty | Optional `http`/`https` base URL a phone can reach; used only to build the QR binding URL; requires `-notify-secret-file`. |
| `-bind-rate-limit` | `10` | Maximum `POST /notify/webhook` attempts per actor and client address per window; must be positive. |
| `-bind-rate-window` | `1m` | Fixed rate-limit window for binding attempts; must be positive. |

The panel accepts no token flag and no webhook flag. The AES key file is named
only by the environment variable `PANEL_SECRET_KEY_FILE`: an absolute path to a
regular `0600` file holding exactly 32 raw bytes or their base64 encoding.
Prefer a token file with mode `0600` or an
environment variable over process arguments. The token value is held by the
panel process and is never printed, stored in HTML or JavaScript, placed in a
URL, returned to the browser, or sent to a component readiness probe.

## Local role visibility

Without `-rbac-file`, the single read-only token mode remains available when
alert confirmation is disabled and behaves as the `operator` role for read-only
routes. With `-rbac-file`, browser requests use HTTP Basic credentials verified
against PBKDF2-HMAC-SHA256 verifiers in a mode-restricted file; usernames,
roles, salts, hashes, and iteration counts are validated at startup. Enabling
confirmation requires `-rbac-file` unless `-confirmation-auth-mode=loopback-dev`
or `proxy` is explicitly selected; both explicit modes require a loopback
listener, and `proxy` also requires a loopback immediate peer.
The role is enforced before response serialization:

| Role | Read visibility |
|---|---|
| `viewer` | Core pages and APIs; operations metadata without output, error, command, request ID, idempotency key, or audit sequence; no Events / Audit page or API, no operation detail; component errors redacted. |
| `operator` | All read-only pages and APIs including Events / Audit and operation detail with bounded output; records recorded with role `admin` are hidden. |
| `admin` | All read-only pages and APIs including records recorded with role `admin`. |

Alert confirmation uses the same identity/role boundary: preview and confirm
require role rank at least the handle's `required_role` (`viewer < operator <
admin`). In explicit `loopback-dev` mode the legacy identity behaves as
`operator` for confirmation on a loopback listener; in `proxy` mode the
loopback reverse proxy supplies `X-Panel-User` and `X-Panel-Role` and must strip
client-supplied values. A viewer cannot preview or confirm an
operator-required alert. RBAC is a local single-host visibility control, not
OIDC, multi-tenancy, or an internet-facing authentication gateway. Keep the
panel on loopback or behind an external authenticating proxy; the admission
bearer token is configured separately and never reaches the browser.

## Access audit

When `-access-audit-log` is configured, the panel appends a bounded JSONL
operations record for each authenticated page/API access and each
unauthenticated or forbidden request. Records carry `scope=panel-access`,
`action=panel.access`, actor, role, method, HTTP status, and the request path
only; query strings, alert action handles, request bodies, passwords, admission
tokens, and response bodies are never recorded. Static assets and `/healthz`
are skipped. Access records are best-effort diagnostics appended after the
response; the sensitive alert preview/confirm audit in the operations log
remains required and fail-closed. Browser regression verifies viewer, operator,
and admin accesses, denied viewer requests, and confirmation accesses without
token, password, or handle disclosure.

## Alert confirmation flow

1. An operator generates a handle and deterministic QR image with
   `gpu-reconcile-scheduler alerts request -file alert.json
   -confirmation-file <path> -confirm-base <panel-url> -qr-out <file.svg|png>`.
   The encoded URL contains only `/alerts/confirm?action=<opaque-handle>`; no
   admission token, webhook secret, session cookie, or long-lived credential is
   present. The SVG/PNG output uses fixed scale 8, quiet zone 4, level M, and
   reports `qr_sha256` and geometry metadata.
2. The authenticated user opens the URL. The panel fetches the stored preview
   and rendered card, shows target scope, alert fields, expiry, required role,
   idempotency key, and template JSON, and keeps the confirm button disabled
   until the explicit consent checkbox is selected.
3. Submitting the form consumes the handle once, queues one alert in the local
   outbox under its dedupe key, flushes with the configured sender (nil
   dry-run by default), and appends an audit record. Replay, expiry, wrong
   role, cross-origin requests, invalid CSRF, missing confirmation, and
   rate-limit denials are rejected and audited. Explicit confirmation bypasses
   automatic alert cooldown/silence policy; single-use handle state and outbox
   dedupe still prevent duplicate effects.

Enable it explicitly:

```bash
gpu-reconcile-scheduler panel -admission-url http://127.0.0.1:8080 \
  -rbac-file rbac.json -operations-log operations.jsonl \
  -access-audit-log access-audit.jsonl \
  -confirmation-file confirmations.json -alert-outbox alert-outbox.json
```

The confirmation store, outbox, and operations log must be distinct paths;
combined with `-rbac-file` and loopback binding this keeps the default
read-only posture. CLI and panel processes sharing these files coordinate
through same-host advisory locks (`<path>.lock`) with atomic `0600` writes; this
is not a multi-replica or distributed lock. Real Feishu delivery happens only
after an admin binds a webhook as described below; the CLI still has no webhook
flag. See
[alert confirmation integration](alert-confirmation-integration.md) and the
[deployment examples](../../deploy/examples/alert-panel/README.md).

## Sessions and webhook binding

ADR 0044 adds three write routes to the one confirmation route and nothing
else. Every route requires a same-origin request, is rate limited, and is
audited; every other page and API route stays GET/HEAD.

| Route | Role | Behavior |
|---|---|---|
| `GET /session/login` | public | The only unauthenticated page. The embedded script and stylesheet are also public so the page loads before any credential exists. |
| `POST /session/login` | public | Form `name`, `password`, optional `next`. Verifies the PBKDF2 verifier, mints a session, sets the cookie, answers JSON `{status, next, role}`. `next` accepts only `/overview` or a `/bind` path. |
| `POST /session/logout` | session | Form `csrf_token`. Deletes the server-side session and clears the cookie. |
| `GET /bind` | admin | Binding status (fingerprint prefix, bound time, bound actor), a QR when `-external-base-url` is set and the caller has a session, and a direct-entry form. |
| `POST /notify/webhook` | admin | Form `code` plus `webhook` (phone flow) or `csrf_token` plus `webhook` (direct entry). Validates against the fixed allowlist `open.feishu.cn` and `open.larksuite.com`, stores AES-256-GCM ciphertext, installs the Feishu sender, answers only the fingerprint and binding time. |
| `GET /api/notify/webhook` | admin | Status only: `bound`, `fingerprint`, `bound_at_millis`, `bound_by`, `enabled`, `delivery_active`. |

The cookie `gpu_reconcile_panel_session` is `HttpOnly`, `SameSite=Strict`,
`Path=/`, `Max-Age=28800`, and `Secure` under TLS. Sessions live in
`-session-file` (JSON version 1, at most 64, oldest evicted, eight-hour expiry)
and survive a restart; logout deletes the record, so a copied cookie stops
working. HTTP Basic keeps working for scripts and a valid session cookie is
preferred over Basic.

The QR encodes `<external-base-url>/bind?code=<code>` where the code is a
32-byte random value that records the admin user who rendered it, expires after
60 seconds, works once, and is burned by a rejected attempt. The phone logs in
with the same admin account, opens the link, and pastes the webhook; the
desktop page polls the status route and reports the binding. The code is not a
secret: another admin can bind directly anyway.

The webhook is never echoed. The store holds the nonce and ciphertext only;
the key comes only from `PANEL_SECRET_KEY_FILE`. Without a key or a store path
the binding routes answer `503` and nothing is stored. At startup an existing
store is decrypted and the Feishu sender installed; a store that cannot be
decrypted with the configured key stops the panel with an error.

```bash
head -c 32 /dev/urandom > "$HOME/.gpu-reconcile/notify.key" && chmod 0600 "$HOME/.gpu-reconcile/notify.key"
export PANEL_SECRET_KEY_FILE="$HOME/.gpu-reconcile/notify.key"
gpu-reconcile-scheduler panel -admission-url http://127.0.0.1:8080 \
  -rbac-file rbac.json -operations-log operations.jsonl \
  -confirmation-file confirmations.json -alert-outbox alert-outbox.json \
  -session-file panel-sessions.json -notify-secret-file notify-secret.json \
  -external-base-url https://panel.example
```

Images and examples carry no key, password hash, or webhook. Plain HTTP on a
non-loopback listener exposes the cookie and the pasted webhook on the network;
use loopback or TLS termination in front of the panel. There is no key
rotation: re-bind after replacing the key file and deleting the store.

## CLI operation log

`catalog` can append bounded, redacted JSONL operation records when given
`-operations-log`; `operations list` and `operations show` read the same
contract, and the panel merges it with admission audit events. Records
carry operation/request IDs, actor/role/scope, action, target, timestamps,
status/exit code, bounded output lines, and bounded error text. Output lines
are truncated and credential-shaped values are redacted; malformed or
oversized logs fail closed or degrade the CLI source without hiding API audit
records.

## Local demo

`hack/local-ui-demo.sh` runs the complete loop on loopback with no cluster and
no GPU. It builds the binary into a temporary directory, creates a synthetic
three-card snapshot, starts `serve` with a named owner, evidence observer, and
read-only caller, seeds one active, one pending, and one released lease through
the local admission API, runs one read-only `catalog` CLI query into an
operations log, and starts the panel with that log.

```bash
bash hack/local-ui-demo.sh
```

The script prints the panel URL and the path of the read-only token file, then
waits until Ctrl-C. It never prints a token value; temporary processes and
files are removed by its exit trap. Set `ADMISSION_PORT` or `PANEL_PORT` to
choose loopback ports, or `LOCAL_UI_DEMO_NO_WAIT=1` to run the checks and exit.

The cards, topology, and events views require the admission `GET /cards` and
`GET /events` endpoints; the catalog view additionally requires `GET /catalog`.
The script supplies a synthetic node-to-zone catalog with `-node-zones-file`,
checks the topology view's node and zone counts, and exits with a clear error
when the configured admission build does not expose these endpoints.

## Browser regression

`hack/panel-browser-check.py` drives the real panel in headless Chromium. It
builds the binary, starts loopback admission and panel processes with a
synthetic three-card, two-node, two-zone snapshot, seeds active, pending, and
released leases, and checks every page on desktop and 390x844 dark mobile
viewports. It requires Python Playwright with Chromium and a Go toolchain:

```bash
python hack/panel-browser-check.py
```

The check covers empty, degraded, unavailable, and unauthorized states; CSP
and security headers; static asset loading; token non-disclosure in pages,
assets, APIs, browser storage, and requests; and semantic landmarks,
headings, labels, navigation state, live regions, table headers, skip-link
focus, and horizontal overflow. It also delays an older card response and an
older lease-detail response to confirm that a newer request wins and the
delayed result is discarded.

The script is an optional local check, not a required CI context. When Python
Playwright is unavailable it prints a skip message and exits successfully. It
uses loopback only, generates tokens in memory, removes temporary files and
processes on exit, and redacts error output.

The script also verifies the catalog filters, Operations page and bounded
detail log, a separate local-Basic RBAC instance where viewer, operator, and
admin sessions see different operation records and viewer cannot open Events /
Audit or operation detail, and the alert confirmation flow.

The confirmation checks cover unauthenticated/viewer rejection, target and
template preview, disabled-before-consent confirmation, explicit operator
confirm, dry-run outbox message, audit records, replay rejection,
expired-handle rejection, mobile preview semantics, CSRF-bound POST form
shape, and token non-disclosure in pages, requests, outbox, confirmation store,
and audit log. The RBAC checks also verify the separate access audit log
records viewer, operator, and admin accesses and denied requests without
passwords, tokens, query strings, or action handles.

Local acceptance on 2027-01-01 passed all desktop, mobile, state,
unauthorized, stale-response, catalog, Operations, RBAC, and
alert-confirmation browser checks against synthetic loopback data. This records
browser behavior only; it is not a security certification, claim-grade
evidence, or cluster validation.

## Chart deployment

The panel is an optional active-loop component owned by the Helm chart. The
chart passes these container arguments and environment variable:

```text
panel -listen=:8080 -admission-url=http://<admission-service>:8080 -token-env=ADMISSION_TOKEN -component=admission=http://<admission-service>:8080
```

`ADMISSION_TOKEN` comes from the credentials Secret and holds a `read_only`
caller token. The panel container serves plain HTTP inside the cluster on port
`8080`; probes can use `GET /healthz`. The chart does not yet render an
operations-log volume, an RBAC credential file, confirmation/outbox files, or
Feishu/alert Secrets; those features remain local/default-off engineering and
must be mounted or approved separately before a target-cluster trial. Forward the port to a local
browser:

```bash
kubectl port-forward deploy/<panel-deployment> 8090:8080
```

Open `http://127.0.0.1:8090/`. Do not expose the panel through an ingress or a
public service. It has no login, OIDC, or multi-tenant filtering, and the
container listener has no TLS configuration. The admission server enforces the
`read_only` caller role; the panel only reflects what that caller can read.

## Security boundary

- Browser requests reach only the panel. The admission token stays in the
  panel process and is sent only to the configured admission base URL on fixed
  GET paths. The panel does not use environment proxies for upstream requests.
- Static assets are embedded in the binary. JavaScript writes API values with
  `textContent`; the HTML has no inline script or style and no external origin.
  Responses send a self-only Content-Security-Policy, `X-Content-Type-Options:
  nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer`,
  `Cache-Control: no-store`, and `Cross-Origin-Resource-Policy: same-origin`.
- Upstream error and readiness text is whitespace-collapsed, bounded, and
  redacts the configured token. Error responses never include upstream URLs or
  redirect targets.
- This is a single-process operator view, not a security certification, an
  identity provider, or a claim-grade evidence surface. It adds no multi-tenant
  isolation and claims no availability guarantee.

## Failure modes

| Condition | Panel response |
|---|---|
| Admission `/readyz` returns `503` | Overview shows not ready with the bounded detail and `degraded=true`. |
| Admission `/status` rejects the panel credential (`401` or `403`) | JSON error `502`; the UI explains that the panel needs a `read_only` caller token. |
| Admission `/cards` or `/events` is missing (`404`) or denied (`403`) | JSON `200` with `available=false`; the UI shows an unavailable or not enabled notice. |
| Admission is unavailable or times out | JSON `503` or `504` with a timeout or failure message. |
| A configured component is not ready | Components page shows not ready, the HTTP status, latency, and a bounded error summary. |
| Cards report stale telemetry | Cards page marks each stale card; Topology counts it per node and zone; Overview sets `degraded=true` and counts stale cards. |
| Admission has no node-zone catalog | Cards omit `zone`; Topology groups cards under the unassigned zone; no error is raised. |
| Local operations log is missing, malformed, or oversized | CLI source is unavailable or empty; API audit records remain visible when admission responds, otherwise the page shows an unavailable notice. |
| RBAC credential missing or wrong | HTTP `401` with a Basic challenge; no record or credential is returned. |
| Authenticated role lacks a page or record | HTTP `403` for API/page access; operation/role records are filtered before serialization and never hidden only in the browser. |

Run the focused tests and syntax check locally:

```bash
go test -race ./internal/panel ./internal/cli ./internal/operations
go test -race ./pkg/notify
bash -n hack/local-ui-demo.sh
```
