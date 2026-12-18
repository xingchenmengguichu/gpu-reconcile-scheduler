# 0002: Admission service integration, caller identity, and idempotency

- Status: Implementation record for G-43; open for discussion (no ADR claim)
- Date: 2026-12-16
- Scope: HTTP admission client, caller identity, request idempotency, and kube-scheduler adapter lease delegation
- Tracking: [G-43](../operations/gap-register.md); related [persistence and HA](../architecture/persistence-ha.md), [RFC 0001](0001-leader-election-fencing.md)

## Summary

The single-writer `serve` admission API is a standalone HTTP service. This
RFC defines how a scheduler-side caller integrates with it without pretending
that the service is a cluster scheduler or a device enforcer:

1. **Caller identity.** A request carries a bearer token that resolves to a
   named caller. Named callers may be restricted to a tenant allow-list; the
   creating caller is recorded on the lease and checked on later transitions.
2. **Idempotent create.** `/admit` and `/reserve` accept an optional
   `request_id`. Replaying the same id with the same pod, placement, and
   resource payload returns the original lease (`replayed=true`) without a
   journal write. Reusing the id for a different request is a conflict.
3. **Lifecycle mapping.** `Reserve` creates a pending lease, `PreBind` maps to
   `/activate`, bind failure or framework `Unreserve` maps to `/abort`, and
   completion maps to `/complete`. The kube-scheduler adapter can delegate
   lease ownership to the service through `AdmissionClient`; it records create,
   activate, and abort request ids in `CycleState` and reuses the same key on
   ambiguous retries. Completion stays outside the framework hooks because
   kube-scheduler has no completion hook.
4. **In-process versus remote ownership.** The adapter keeps its in-memory
   lease manager by default. Setting `Config.Admission` replaces local lease
   ownership with remote calls; the card source still lives on the adapter for
   Filter/Score, and the admission service re-validates the card snapshot and
   live occupancy atomically under its writer lock.

## Wire contract

### Identity configuration

`pkg/admission.Config.Callers` (and `serve -auth-config <json>`) accepts named
callers:

```json
{
  "callers": [
    {"name": "scheduler-a", "token": "<secret-a>", "tenants": ["team-a"]},
    {"name": "scheduler-b", "token": "<secret-b>"}
  ]
}
```

- Token and Callers are mutually exclusive. The legacy single `Token` maps to
  the caller name `default`.
- Names and tokens must be non-empty and unique; tenant lists must not contain
  empty or duplicate values.
- Tokens are compared in constant time. Callers without a tenant list may admit
  any tenant; a call-tenant mismatch returns HTTP 403.
- The lease records `caller` for audit; lifecycle transition routes require the
  caller to match the lease owner. Named callers cannot mutate or replay a
  legacy lease with an empty caller; the shared-token compatibility path
  (`default` outside named-caller mode) can still release unowned leases during
  migration.
- The caller config file contains secrets and should be mounted mode `0600`.

### Create and replay

`POST /admit` and `POST /reserve` accept:

```json
{
  "pod": {"id": "ns/pod", "slices": 1, "memory_mib": 1024, "tenant": "team-a"},
  "card_id": "card-0",
  "node": "node-a",
  "request_id": "optional-up-to-128-printable-ascii"
}
```

- The service resolves the card from the trusted snapshot source, computes the
  effective free capacity after post-sample live leases, and runs gate
  (including sample freshness) and feasibility checks under the store writer
  lock using a fresh commit-time clock. A snapshot that aged out while waiting
  for the lock returns HTTP 409 and does not create a lease.
- `request_id` is optional. When present it must be 1–128 printable ASCII
  characters without whitespace.
- A replay with the same id, operation (`/admit` versus `/reserve`), pod
  identity, placement, resource request, tenant, sensitivity, priority, and
  deadline returns HTTP 200 with the original lease and `"replayed": true`; the
  journal revision does not advance. A terminal original lease is returned as
  terminal. Legacy journals without create-operation/priority/deadline metadata
  retain the historical comparison for retries of those older leases.
- A different payload or caller under the same id returns HTTP 409 or 403,
  including a named caller replaying an unowned legacy request. A duplicate
  live pod with a new id still returns HTTP 409 with the existing lease ID in
  the error text.
- Idempotency protects create retries across process restart because the key is
  stored on the lease in the journal. When retention compaction removes the
  terminal lease, its create `request_id` moves to a bounded tombstone; a late
  retry returns HTTP 409 with a compacted-lease reason instead of creating a
  second lease. Tombstones are pruned after one further retention window, after
  which the old id is no longer protected; the guarantee window is documented in
  the CLI/runbook.

### Lifecycle transition replay

`POST /complete`, `/abort`, `/activate`, `/unreserve`, and `/heartbeat` accept
an optional `request_id` in the same body as `lease_id`:

```json
{"lease_id": "lease-1", "request_id": "complete-attempt-1"}
```

- The most recent keyed transition is persisted on the lease as `last_transition`
  and `last_transition_request_id`; both survive restart.
- A retry with the same `request_id` and the same transition method returns
  HTTP 200 with the resulting lease and `"replayed": true`; the journal revision
  does not advance and the lease (including `end_millis`/`last_active_millis`)
  is unchanged. A heartbeat replay therefore does not extend activity.
- Reusing the same `request_id` for a different transition method returns HTTP
  409; another caller gets HTTP 403.
- A transition without `request_id` clears the previous key, so an older key is
  not mistakenly replayed after a newer unkeyed transition. Only the most recent
  keyed transition is retained; a retry of an older transition after a newer
  transition returns the normal invalid-transition/conflict error and callers
  resolve it with `/status`.
- `request_id` has the same 1–128 printable non-space ASCII constraint as the
  create routes.

### Lifecycle mapping

| Scheduler event | HTTP route | Lease transition |
|---|---|---|
| Admit now (decoupled caller) | `POST /admit` | create active |
| Reserve / choose card | `POST /reserve` | create pending |
| PreBind | `POST /activate` | pending → active |
| Unreserve / bind failure | `POST /abort` | pending or active → failed |
| Pending rollback only | `POST /unreserve` | pending → failed |
| Completion | `POST /complete` | active → released |
| Heartbeat | `POST /heartbeat` | refresh `last_active_millis` |

The Go client in `pkg/admission/client` wraps these routes with timeout,
JSON decoding, `Authorization: Bearer`, and `*APIError{StatusCode, Message}`
mapping. It also exposes model-typed helpers (`ReservePod`, `ActivateLease`,
`UnreserveLease`, `CompleteLease`, `AbortLease`, `HeartbeatLease`) used by the
kube-scheduler adapter.

### Live lease visibility addendum (ADR 0007/0008)

`GET /live-leases` is an additive read-only route (optional exact `node=`
query) returning only `pending` and `active` summaries: `id`, `node`,
`card_id`, `state`, `start_millis`, `slices`, and `memory_mib`, sorted by lease
ID. It omits pod, tenant, caller, request id, and terminal history. Only
full-visibility credentials may read it: the shared/admin token, a named caller
with no tenant allow-list, or the legacy unauthenticated mode; named callers
with a tenant allow-list receive HTTP 403. `GET /status` retains its existing
tenant-scoped shape. The client exposes `LiveLeases(ctx, node)`, and the
tagged adapter can opt into TTL-cached hydration through `HydrateLeases` /
`LeaseRefresh` (remote `/live-leases` or direct store snapshot) with lease-ID
dedupe, local-transition invalidation, and commit-time store checks remaining
authoritative.

Optional admission safeguards added by ADR 0008 do not change the lifecycle
contract: `-ownership-file` rejects new creates for unlisted/DRA/conflicting
cards with `card_ownership` before mutation while preserving replays and
transitions; `-rate-limit-per-second/-rate-limit-burst` limits authenticated
credentials per process and returns 429 with `Retry-After` and code
`rate_limited`. Neither claims durable/cross-replica coordination.

The adapter builds a bounded request id from the pod UID (or namespace/name),
card ID, and scheduling timestamp. A same-cycle retry replays the pending lease;
a later scheduling cycle gets a new key after reclaim or rollback. It also
derives bounded printable-ASCII activate and abort transition keys from the
lease ID and records them in `CycleState` before the remote call. The adapter
uses `/abort` for both framework `Unreserve` and failed binds because the
combined route covers pending and active leases and the framework does not
expose the current lease state.

Ambiguous transition retries require the same key: a request id is the only way
the service recognizes a lost response or 409 as a retry of the transition it
already committed. The adapter reuses the stored activate/abort key on retry so
an ambiguous activation replays the active lease rather than reporting failure
or leading to an abort of a committed active lease, and an ambiguous abort
replays the failed lease rather than lingering as an error.

## Retries and failure semantics

- **Timeout after commit:** retry the same create with the same `request_id`;
  the response replays the committed lease instead of double-admitting.
- **Timeout on a transition:** retry the same transition with the same
  `request_id`; the response replays the resulting lease with
  `"replayed": true`. Ambiguous retries require the same key: without a matching
  latest-transition key, an ambiguous retry can return 409; resolve with
  `/status`. Callers must not assume a 409 from a retry means the original call
  failed.
- **Fenced or stale writer:** `/status` and mutations return 503; the caller
  stops and operator intervention is required (single-writer boundary).
- **Transition replay scope:** only the most recent keyed transition per lease
  is retained. A retry of a superseded transition or a transition after a newer
  unkeyed transition is not replayed.

## Composition with `pkg/plugin`

`pkg/plugin` remains the dependency-free in-process lifecycle. The adapter's
`Config.Admission` field is optional:

- **Nil (default):** Reserve/PreBind/Unreserve/Bind use the adapter's in-memory
  `lease.Manager`, as before. Restart loses local leases. A repeated Reserve in
  the same scheduling cycle reuses the pending lease stored in `CycleState`.
  Local-mode callers can inspect and close embedded leases through
  `LocalLeases`, `CompleteLocalLease`, and `ReclaimLocalLeases`; these helpers
  update only in-memory lease records (the adapter rebuilds its card view from
  the CardSource each call), and there is no automatic pod-completion watcher.
- **Non-nil:** Reserve calls `ReservePod`, PreBind calls
  `ActivateLeaseWithRequestID`, and Unreserve or a failed Bind calls
  `AbortLeaseWithRequestID`. Filter/Score still use the adapter's card source
  and overlay pending leases reserved by this adapter until activation or
  abort. The remote pending overlay is per-process and resets on adapter
  restart: a second replica's pending leases remain visible only through the
  service's atomic reject/reserve check. The adapter writes a bounded
  printable-ASCII attempt key into `CycleState` before calling `ReservePod` so
  a same-cycle retry after a lost response reuses the same `request_id`; it
  likewise records activate and abort keys before those remote calls so a lost
  response/409 retry replays the same transition. Ambiguous retries require
  the same key; a failed abort retains the lease ID and abort key for retry.
  Replaying a lost Reserve response during Unreserve uses an independent
  bounded background context (5s default), not the scheduling caller's
  context, so caller cancellation cannot leak a committed pending lease. The
  admission service owns the persistent lease journal and atomic capacity
  check. Within-cycle Reserve reuse comes from `CycleState`; local-only helpers
  return `ErrRemoteAdmissionLeases`, and completion is reported by the
  workload/controller client using the admission client's
  `CompleteWithRequestID` or `CompleteLease`.

The adapter never calls a shell, Kubernetes API bind, or device driver. Device
enforcement remains [G-30](../operations/gap-register.md); this RFC proves the
client/lifecycle contract, not real-cluster conformance.

## Security boundaries

- A valid caller token authorizes calling the API; tenant allow-lists restrict
  admission to named tenants. The service does not authenticate Kubernetes pod
  identities or prove that a pod exists.
- Per-lease ownership is enforced for named callers; a named caller cannot
  mutate or replay a lease with an empty legacy caller. The shared-token mode
  records `default` and is the explicit admin compatibility mode: it can admit
  any tenant and mutate/replay any lease, including unowned legacy leases, so
  treat it as a superuser credential. Named callers with an empty tenant list
  may admit any tenant and keep the full `/status` view but still own only the
  leases they created.
- `/status` returns only leases in a named caller's tenant allow-list; an empty
  tenant list, the shared `default` token, and unauthenticated deployment mode
  keep the full view. `/status` is tenant-scoped, not caller-scoped: named
  callers in one tenant see each other's lease views. Named callers receive the
  same 403 for an unknown or foreign lease ID on transition routes, and a
  duplicate-pod conflict does not include the existing lease ID. Response bodies
  above the Go client's 4 MiB bound return an explicit `ErrResponseTooLarge`
  instead of a partial decode. `/live-leases` is limited to full-visibility
  credentials and returns minimized pending/active summaries only; tenant-scoped
  named callers receive 403.
- Optional per-credential rate limiting is in-process only and keyed by the
  authenticated credential name (`default` for the shared token); forwarded
  headers are ignored, health/readiness/metrics remain exempt, and unauthenticated
  requests do not consume buckets. It does not defend token guessing or impose
  cross-replica limits.
- `/metrics`, `/healthz`, and `/readyz` remain unauthenticated as documented.
- TLS is optional on the service; deployments should terminate TLS in front or
  configure `-tls-cert`/`-tls-key`.
- Audit events are separate from lease state and are covered by G-44.

## Acceptance for closing G-43

1. `pkg/lease` `AdmitWithOptions`/`ReserveWithOptions` persist `request_id` and
   `caller`; replay returns the same lease without advancing the revision;
   conflicts and cross-caller replay fail closed; ownership is enforced by
   `*As` transitions; concurrent idempotent creates serialize across stores.
2. `pkg/admission` validates named callers, enforces tenant restrictions and
   per-lease ownership, rejects invalid request ids, and replays creates with
   `replayed=true`. `LoadCallersFile` rejects unknown fields, duplicates, and
   empty lists.
3. `pkg/admission/client` exercises the full remote lifecycle and error mapping
   against a live handler; `serve -auth-config` loads the same config.
4. The tagged kube-scheduler adapter test runs Reserve → PreBind → Bind →
   Complete against the real HTTP handler, verifies Bind failure and Unreserve
   abort the lease, and verifies same-cycle retries replay one lease.
5. `test/e2e/local/run.sh` verifies idempotent create and transition replay
   through the `serve` binary on loopback.
6. `TestTransitionRequestIDReplayCompleteAndReopen`,
   `TestTransitionReplayAcrossLifecycleAndClock`,
   `TestConcurrentDuplicateCompleteReplay`,
   `TestAdmissionTransitionRequestIDIdempotency`, and the client transition
   request-id tests cover transition replay, conflicts, clock regressions,
   audit events, and restart persistence.

## What this RFC does not do

- It does not add multi-host leader election, distributed fencing, or HA
  (G-26).
- It does not attach devices or prove kube-scheduler cluster conformance (G-30).
- It retains only the most recent transition key per lease, does not make a
  superseded transition replayable, and does not provide a transactional outbox
  across the journal and an external bind API.
- It does not turn metrics, cards, or audit events into durable state beyond
  the G-44 work.
