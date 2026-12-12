# HTTP extender

The extender is the working adapter in this repository. It uses the same core
packages as the reference simulator.

## Run

```bash
go run ./cmd/gpu-reconcile-scheduler extender -addr :8080 -margin-mib 512 -max-age 10s
```

TLS:

```bash
go run ./cmd/gpu-reconcile-scheduler extender -addr :8080 -tls-cert /path/tls.crt -tls-key /path/tls.key
```

Both TLS flags are required together. The scheduler extender config must trust
the same CA.

Authentication:

```bash
EXTENDER_AUTH_TOKEN=secret go run ./cmd/gpu-reconcile-scheduler extender -addr :8080
```

When the token is set, filter, prioritize, and preempt require
`Authorization: Bearer <token>`. `/metrics`, `/healthz`, and `/readyz` stay
open for the scrape and the probes.

## Endpoints

| Endpoint | Method | Purpose |
|---|---|---|
| `/filter` | POST | Apply the reconciliation gate (margin and max sample age), then the feasibility check; return the cards that pass and the first rejection reason when none do. |
| `/prioritize` | POST | Rank feasible cards by interference, accounting, and fragmentation. |
| `/preempt` | POST | Order victims by priority and restart cost. |
| `/metrics` | GET | Prometheus text metrics for traffic, decisions, gaps, and stale cards. |
| `/healthz` | GET | Liveness. |
| `/readyz` | GET | Readiness. |

The extender never binds. A bind must be performed by the scheduler. This is a
deliberate safety boundary: the extender is a filter and score service, not a
second scheduler.

Requests are limited to 1 MiB, and the server sets read, write, and idle
timeouts. The metrics contract is in [docs/operations/metrics.md](../../docs/operations/metrics.md).

## Security

- Run behind the API server's authentication and authorization.
- TLS encrypts transport and the optional bearer token gates the API paths. Neither identifies the scheduler; use network policy or an authenticating proxy for that.
- Keep the request body limit and the server timeouts in production.
- Do not expose `/metrics` to the public internet without a network policy.
