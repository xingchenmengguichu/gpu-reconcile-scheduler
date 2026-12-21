# 0008: Console hardening, named admin roles, bilateral ownership enforcement, rate limiting, and local evidence upkeep

- Status: Accepted
- Date: 2026-12-18

## Context

After ADR 0007, the remaining local gaps and design-review findings were:

- The embedded console had no browser-level or visual verification and no
  checked-in screenshots. Static UI tests missed a broken `/metrics` link on
  the admin listener, an unrendered audit reason, a destructive-only Reload
  path, and unclear overview formatting.
- `G-105` remained open for roles and useful least-privilege access, while
  `G-100` still lacked admission rate limiting. Both can be improved locally
  with static, process-local mechanisms without claiming durability or HA.
- `G-102` ownership enforcement was one-sided: the DRA driver checked the
  ownership manifest, but admission, extender, and the kube-scheduler adapter
  could still choose or lease a DRA-owned card.
- `G-101` lacked checked-in dense repeat artifacts and metadata sidecars;
  `G-98` had no contract guard proving default service paths do not consume
  opt-in mechanisms. Several architecture/interface documents also drifted
  from the implemented form, topology, live-lease, and DRA boundaries.

## Decision

### 1. Console behavior and visual evidence

The embedded console fixes the admin-listener `/metrics` link (metrics remain
on the scheduling API listener, not exposed unauthenticated on the admin
listener), accepts an optional bounded audit reason that is sent as
`X-Audit-Reason` and rendered in the audit table, and offers a non-destructive
`Refresh status` action that refreshes overview and audit without replacing
local edits. Dirty Reload, Disconnect, and token switching require
confirmation, and a `beforeunload` guard warns about unsaved changes.

The overview formats weights by name and normalized percentage, durations,
topology summaries, health/telemetry/inventory badges, and associated error
states. When `/admin/overview` returns `access.can_write=false`, the console
runs in read-only mode; missing `access` keeps legacy writable behavior. A
checked-in optional Python Playwright script uses local Playwright/Chromium and
deterministic synthetic fixtures to assert browser behavior and capture
light, dark, mobile, and read-only screenshots under `docs/assets`. It is a
local verification aid, not a required Go/CI dependency; the screenshots
complement, not replace, API/command evidence.

### 2. Static named admin roles and actor attribution

The extender admin listener accepts an optional strict JSON auth config
(`-admin-auth-config`, Secret-mounted in Helm) with fixed roles:

- `viewer`: GET config, overview, and audit;
- `operator`: viewer plus PUT config;
- `ingest`: POST telemetry only;
- `admin`: all admin routes and config writes.

Routes enforce both route and method permissions with constant-time token
comparison and 401/403 distinctions. Legacy `-admin-token` remains a full
admin compatibility credential and `-admin-ingest-token` remains ingest-only;
when both sources are configured, tokens must be unique and are additive.
Audit entries use the authenticated identity name (legacy remains `admin`),
and `runtimeconfig` rejects invalid actors before mutation. `/admin/overview`
adds read-only `access` (`role`, `can_write`) and `form_policy` fields without
tokens. This is a static bearer-identity model; no rotation, SSO, mTLS,
fine-grained resource permissions, durability, or HA is claimed.

### 3. Bilateral static ownership enforcement

The strict ownership manifest and validation move to the shared pure package
`pkg/cardownership`; `pkg/dra` retains compatible exported aliases/wrappers.
The manifest binds node/card_id/UUID/PCI identity to `dra` or `lease` and
reuses `model.ValidateCardIdentities`; form and capacity are not part of this
manifest.

- **Admission**: optional `-ownership-file` (`serve` and `serve-etcd`) checks
  new `admit`/`reserve` creates after authoritative card resolution and before
  store mutation, rejecting unlisted, DRA-owned, or conflicting cards with
  HTTP 409 and code `card_ownership` without journal mutation. Early
  idempotent replays, transitions, completion, and reclaim stay unaffected;
  request-supplied cards cannot be combined with ownership enforcement.
- **Extender**: optional `-ownership-file` filters standard snapshot cards to
  `lease`-owned cards and rejects caller-supplied non-lease/unlisted cards in
  the card API.
- **kube-scheduler adapter**: optional `Config.Ownership` filters node cards
  and guards Filter/Score/Reserve for local, remote, and direct modes so direct
  etcd mode cannot bypass the static policy. Remote admission remains the
  final authority.
- **DRA driver**: continues to require its published cards to be assigned to
  `dra` and now uses the shared package.

All processes must mount the same manifest; a stale or misconfigured manifest
can still double-book. This is not a shared atomic occupancy authority or a
replacement for a transactional cross-component store.

### 4. Opt-in per-credential admission rate limiting

`pkg/admission` adds `RateLimit{PerSecond, Burst}` disabled by zero values.
When enabled, authentication is required (open mode is rejected) and a fixed
in-memory token bucket is keyed by the authenticated credential name: each
named caller has its own bucket, while the shared legacy token maps to one
`default` bucket. Forwarded headers and remote addresses are not trusted;
unauthenticated requests do not create or consume bucket state. Health,
readiness, and metrics stay exempt; other authenticated routes are limited.

Exceeded limits return HTTP 429 with `Retry-After`, JSON code `rate_limited`,
and metrics `admission_rate_limited_total{method}` plus
`admission_errors_total{code="rate_limited"}`. `serve` and `serve-etcd` expose
`-rate-limit-per-second` and `-rate-limit-burst`; Helm renders optional
`admission.rateLimit` values and omits flags by default. Limits are
process-local, reset on restart, apply per replica in etcd mode, and do not
protect against unauthenticated token guessing, queue work, or replace an
external gateway.

### 5. Local evidence and boundary guards

Dense capacity and dense sensitivity runners were rerun deterministically and
genuine byte-identical repeat CSVs are checked in beside frozen baselines,
with equality and pinned-hash tests; baseline bytes/hashes are unchanged. A
strict `artifactmeta/v1` sidecar helper/schema records artifact SHA-256,
source commit (or explicit unknown), working-tree state, timestamp, command,
runner, and environment for new artifacts without retroactively annotating
frozen history. A contract test pins that default service paths do not import
or construct opt-in gang/ledger/trust/IdleCUSUM/ServiceLedger mechanisms,
without a repository-wide ban.

## Alternatives

- Add durable roles or cross-replica rate limits now: rejected; the repository
  has no shared config authority and the accepted boundary remains
  process-local.
- Make ownership enforcement atomic across DRA and leases: rejected for this
  scope; it requires a shared transactional authority and real-cluster
  evidence. The static manifest is enforced on both sides but remains an
  operator agreement.
- Rely only on static UI tests: rejected; both concrete console defects
  escaped them, so optional browser checks and screenshots are added.
- Keep dense repeat evidence as a prose claim or rewrite frozen CSVs: rejected;
  artifacts must be genuine and historical bytes stay pinned.

## Consequences

- G-102 is enforced on both lease and DRA paths for the static identity
  contract, but shared atomic occupancy remains out of scope. G-105 remains
  open for durable/cross-replica configuration and a full identity model;
  G-100 is improved by rate limiting but kind/cluster Eviction and other
  hardening limits remain open. G-101 is advanced by repeats and sidecars;
  DRA 1.35 raw logs and durable observability raw logs remain open. G-98 has a
  default-path guard but its owner scope decision and ADR 0005 remain open.
- G-99 release-artifact changes still require owner approval. No real-cluster,
  GPU, registry, HA, or security-certification claim follows from this ADR.
