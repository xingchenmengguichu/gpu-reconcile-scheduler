# HTTP extender

The extender is the working adapter in this repository. It uses the same core
packages as the reference simulator.

## Run

```bash
go run ./plugins/extender -addr :8080 -margin-mib 512
```

## Endpoints

| Endpoint | Method | Purpose |
|---|---|---|
| `/filter` | POST | Reject cards whose measured free memory is below the request plus margin. |
| `/prioritize` | POST | Rank feasible cards by interference, accounting, and fragmentation. |
| `/preempt` | POST | Order victims by priority and restart cost. |
| `/healthz` | GET | Liveness. |
| `/readyz` | GET | Readiness. |

The extender never binds. A bind must be performed by the scheduler. This is a
deliberate safety boundary: the extender is a filter and score service, not a
second scheduler.

## Security

- Run behind the API server's authentication and authorization.
- Set a read timeout and a maximum request body size in production.
- Do not expose `/metrics` to the public internet without a network policy.
