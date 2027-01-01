# 0039: Read-only operations console and local role visibility

- Status: Accepted
- Date: 2027-01-01

## Context

The default-off `panel` subcommand is a GET-only operator view with one
server-side admission bearer token. Operators need a read-only view of API
and CLI operations, bounded output logs, and role-specific record visibility
without exposing credentials, enabling panel write routes, or introducing an
identity provider. The legacy operator console remains frozen.

## Decision

The panel keeps GET and HEAD as its only methods. It adds `/operations`,
`GET /api/operations`, and `GET /api/operations/{id}` as read-only views over
two sources:

- API operation records derived from admission `GET /events` audit entries.
- CLI operation records read from an optional append-only local JSONL log.
  The `status` and `catalog` commands can append sanitized, size-bounded
  operation records when `-operations-log` is configured; the `operations`
  command reads the same contract.

An operation record carries `id`, `source`, `request_id`, optional
`idempotency_key`, `actor`, `role`, `scope`, `action`, optional `command`,
`target`, `started_at_millis`, optional `ended_at_millis`, `status`, optional
`exit_status`, bounded `output` lines, bounded `error`, and optional
`audit_sequence`. Logs are capped per line and per record, and credentials or
authorization values are redacted before storage or rendering. Pagination is
bounded; unknown filters and malformed cursors return `400`.

`-rbac-file` enables optional local server-side RBAC. The file contains named
users, a role in `viewer`, `operator`, or `admin`, and a per-user salted
PBKDF2-HMAC-SHA256 verifier (`password_salt`, `password_hash`, and optional
`password_iterations` defaulting to `100000`, allowed range `10000` to
`1000000`). Browser requests use HTTP Basic authentication verified by the panel;
credentials never enter HTML, JavaScript, URLs, logs, or operation records.
Without `-rbac-file`, the existing single read-only token mode remains and
behaves as the `operator` role for read-only routes.

Role visibility is enforced before serialization:

| Role | Read visibility |
|---|---|
| `viewer` | Core read pages and APIs; operations metadata without output, error, detail, or command; no audit events or operation detail. Component errors are redacted. |
| `operator` | All read-only pages and APIs; events; operation list and detail with bounded output; records whose recorded role is `admin` are excluded. |
| `admin` | All read-only pages and APIs; events; operation list and detail including records recorded with role `admin`. |

No POST, PUT, PATCH, or DELETE route and no write operation are added. A
future write-operation contract requires a separate accepted ADR covering
allowlisted actions, authorization, audit, idempotency keys, explicit
confirmation, CSRF/session handling, rate limits, and rollback.

## Alternatives

- Enabling write routes in the panel would bypass the admission authority and
  require an authorization and CSRF design before any action can be safe.
- OIDC or multi-tenant identity would add deployment and dependency surface
  outside the local operator boundary.
- Reading only admission audit events would omit CLI output logs; keeping CLI
  logs in a separate bounded file preserves single-writer admission state.

## Consequences

- Operators can inspect API and CLI operations and role-filtered records
  without exposing admission credentials to browsers.
- The local RBAC file is a local authentication boundary, not a multi-tenant
  or internet-facing identity system; trusted reverse proxies are documented
  as future integration points.
- Write operations, live notification delivery, and arbitrary URL proxying
  remain out of scope until separately approved.
