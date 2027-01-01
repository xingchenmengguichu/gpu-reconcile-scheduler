# Read-only admission panel

The `panel` subcommand serves an optional read-only admission panel from the
same binary and container image as the other commands. It has its own
listener, embedded static pages, and GET-only JSON endpoints backed by the
admission API and configured component readiness probes.

The panel is not the [legacy operator console](control-panel.md). The legacy
console stays frozen in the compatibility `extender` mode. The panel has no
write routes, no configuration editor, no lease actions, no OIDC or
multi-tenant access model, and no claim-grade evidence role. It reports
data from configured read-only sources; the admission server remains the
lease and identity authority.

## Pages

| Page | Path | Content | Units |
|---|---|---|---|
| Overview | `/`, `/overview` | Admission readiness, lease counts, stale telemetry, and declared-versus-measured gap summary. | count, MiB |
| Leases | `/leases` | State, card, and node filters; lease details and `transition_history` ordered by sequence with time and `request_id`. | MiB, UTC |
| Cards | `/cards` | Card capacity, node, optional zone, declared and measured free memory, gap, freshness age, stale flag, and live lease count. | MiB, seconds |
| Catalog | `/catalog` | Declared and measured card views merged with live lease occupancy, status, available capacity, slice accounting, conflicts, and differences. | count, MiB, slices |
| Topology | `/topology` | Cards, stale telemetry, positive gap, declared and measured free memory, and live leases grouped by node and optional availability zone. | count, MiB |
| Components | `/components` | Readiness, HTTP status, latency, and bounded error summary for each configured component. | milliseconds |
| Events / Audit | `/events` | Read-only audit-event tail, newest first, with page-size and offset controls and explicit empty or unavailable states. | count, UTC |

Every page has its own title, heading, description, and navigation entry. The
pages use light and dark color schemes, stack controls on narrow viewports, and
respect `prefers-reduced-motion`. The navigation contains no write action.

## API

The panel serves GET-only JSON endpoints. Other methods, including POST, PUT,
PATCH, and DELETE, return `405` with `Allow: GET, HEAD`. The panel has no
mutation route and no arbitrary upstream proxy route.

| Endpoint | Behavior |
|---|---|
| `GET /api/overview` | Calls `GET /readyz`, `GET /status`, and optional `GET /cards`. Reports admission readiness, lease counts, card summary, and `degraded` with `degraded_reasons`. |
| `GET /api/leases?state=&card=&node=` | Reads `GET /status` and filters by exact state, card ID, or node. Unknown parameters return `400`. |
| `GET /api/leases/{id}` | Returns one lease and its `transition_history` from `GET /status`; an unknown lease returns `404`. |
| `GET /api/cards` | Reads `GET /cards` and adds `gap_mib`, `freshness_age_millis`, node/zone counts, and the optional `zone` field returned by admission. |
| `GET /api/catalog` | Reads `GET /catalog` and returns reconciled entries, differences, and summary counts from the admission authority. |
| `GET /api/topology` | Reads `GET /cards` and groups capacity, stale counts, positive gaps, free memory, and live leases by node and optional zone. |
| `GET /api/events?limit=&offset=` | Reads the `GET /events?limit=N` tail and returns newest-first pages. `limit` defaults to `50` and is at most `200`; `offset` plus `limit` is at most `500`. |
| `GET /api/components` | Probes each configured `<component-url>/readyz` in parallel and returns status, latency, and a bounded error summary in configured order. |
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

The panel accepts no token flag. Prefer a token file with mode `0600` or an
environment variable over process arguments. The token value is held by the
panel process and is never printed, stored in HTML or JavaScript, placed in a
URL, returned to the browser, or sent to a component readiness probe.

## Local demo

`hack/local-ui-demo.sh` runs the complete loop on loopback with no cluster and
no GPU. It builds the binary into a temporary directory, creates a synthetic
three-card snapshot, starts `serve` with a named owner, evidence observer, and
read-only caller, seeds one active, one pending, and one released lease through
the local admission API, and starts the panel.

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

Local acceptance on 2027-01-01 passed the desktop, mobile, state, unauthorized,
and stale-response checks against synthetic loopback data. This records
browser behavior for the read-only panel only; it is not a security
certification, claim-grade evidence, or cluster validation.

## Chart deployment

The panel is an optional active-loop component owned by the Helm chart. The
chart passes these container arguments and environment variable:

```text
panel -listen=:8080 -admission-url=http://<admission-service>:8080 -token-env=ADMISSION_TOKEN -component=admission=http://<admission-service>:8080
```

`ADMISSION_TOKEN` comes from the credentials Secret and holds a `read_only`
admission caller token. The panel container serves plain HTTP inside the
cluster on port `8080`; probes can use `GET /healthz`. Forward the port to a
local browser:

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

Run the focused tests and syntax check locally:

```bash
go test -race ./internal/panel ./internal/cli
bash -n hack/local-ui-demo.sh
```
