# Threat model

This page names the assets, the actors, the trust boundaries, and the threats the reference core does and does not handle. It is not a certification; the incomplete external scan is recorded in [scan-limitations.md](scan-limitations.md).

## Assets

- GPU capacity and the lease ledger.
- The measured telemetry channel.
- Tenant fairness history.
- The extender's admission decisions, runtime configuration, and the admission service's journal/audit records.
- The optional reservation queue/outbox files, managed Pod/ResourceClaim records, and reservation notification content.
- The local panel's session store, the AES-256-GCM key file named by `PANEL_SECRET_KEY_FILE`, and the encrypted Feishu webhook store (ADR 0044).

## Actors

| Actor | Trust |
|---|---|
| Tenant (pod spec) | Untrusted input |
| Node root | Trusted for the node; can forge both channels |
| Device plugin and telemetry adapter | Trusted to report; may be stale or buggy |
| kube-scheduler and extender caller | Trusted in-cluster; the extender supports TLS and an optional shared bearer token, but does not identify the caller |
| Admission API caller | Named bearer token with optional tenant allow-list (`-auth-config`) and optional `evidence_observer` role, or shared token (`default`); creates are recorded and lease ownership is checked; `GET /live-leases` is full-visibility only |
| Panel operator | Untrusted network client until authenticated by an RBAC password over HTTP Basic or a session cookie; role `viewer`, `operator`, or `admin` decides visibility and the two admin-only write routes |
| Contributor | Untrusted until review |

**Admission API caller detail.**

- The creating caller is recorded and checked on later lease transitions.
- A named caller marked `"evidence_observer": true` may submit terminal
  release evidence on the active path. The server records the authenticated
  caller name as `observed_by`; a lease owner without the role cannot
  self-attest its own terminal transition. Evidence authorization does not
  make the observation truthful: a compromised observer token can fabricate
  release evidence.
- An `evidence_observer` is a privileged cross-tenant terminal-completion
  identity for the active single-node service. Pod UID strictness (bound
  leases require a matching, non-empty Pod UID in terminal evidence) and
  server-owned `observed_by` are active-path requirements; legacy compatibility
  paths retain reduced enforcement.
- Open mode (no authentication) and shared-token mode remain
  self-attestation-compatible and must not be used for the active claim.
- The shared token is the admin compatibility mode: full `/status`, any
  tenant, and any lease or unowned legacy lease.
- Named callers with an empty tenant list keep the full `/status` view and may
  admit any tenant but still own only their own leases.
- `GET /live-leases` is readable only by full-visibility callers (shared/admin,
  tenant-unrestricted named callers, or legacy open mode); tenant-scoped named
  callers receive 403 and the response omits pod/tenant/caller/request fields
  and terminal history.

## Trust boundaries

### 1. Pod spec to scheduler

Request, tenant, and sensitive flag are untrusted values.

### 2. Telemetry adapter to directory

Measured values can be stale, delayed, or wrong.

### 3. Extender HTTP

- TLS is available and an optional bearer token gates the API paths. Neither
  identifies the scheduler; it assumes a trusted network or an authenticating
  proxy.
- The admin listener is plain HTTP by default unless
  `-admin-tls-cert`/`-admin-tls-key` (Helm `admin.tls`) are set; an optional
  `-admin-client-ca` (Helm `admin.tls.clientCASecret`) requires and verifies a
  client certificate on that TLS listener while bearer authentication still
  applies.
- Admin config/audit require the admin token; telemetry ingestion accepts an
  optional separate `-admin-ingest-token` (Helm `admin.ingestTokenKey`) so a
  compromised collector does not also hold config/audit privileges. Without
  that split, the default remains one shared admin token.
- The optional `-admin-auth-config` file adds static named bearer identities
  with four fixed process roles (`viewer`, `operator`, `ingest`, `admin`);
  legacy and configured tokens form an additive union only when tokens are
  unique, and the file is never logged.
- Its content is checked for changes and reloaded atomically: a valid update
  swaps identities, while a corrupt, missing, oversized, or duplicate-union
  reload is rejected and keeps the previous identities serving.
- An `ingest` identity may optionally list allowed `nodes`; telemetry ingestion
  rejects a node outside that list with 403 while unscoped and legacy tokens
  keep all-node compatibility.
- Audit attribution uses the authenticated identity name, with the legacy
  admin token mapped to `admin`; the request `X-Operator` header is ignored.
- Optional `-runtime-config-file` (Helm `admin.runtimeConfigFile`) persists
  runtime configuration to a strict JSON file loaded at startup with a
  same-host advisory lock, persisted revision check, atomic
  temp-write/fsync/rename, and revision/audit continuity; corrupt or invalid
  files fail closed and stale in-memory writers fail with a revision conflict.
- Pre-rename persistence failures leave in-memory state unchanged, while a
  post-rename parent-directory fsync failure is commit-uncertain: the snapshot
  is on disk and the committed in-memory state/revision/audit entry is
  retained, and operators must reload or verify before retrying.
- The lock/CAS are same-host coordination only, not distributed fencing or
  multi-replica consistency.
- Collector push supports HTTPS with `-push-ca` for private roots, and
  collector sample timestamps come from an explicit option or a conservative
  collection timestamp rather than a later parse clock.

### 4. Admission HTTP and caller config

- TLS and bearer auth are optional; `-auth-config` carries tokens and must be
  protected as a secret.
- Optional `-client-ca` requires and verifies a client certificate when TLS is
  configured; it is off by default, still pairs with bearer authentication,
  and certificates are not hot-reloaded (kubelet HTTP probes cannot present
  client certificates).
- Named callers constrain tenants and lease ownership, while shared-token mode
  maps every caller to `default` with admin compatibility: full `/status`,
  admission for any tenant, and mutation/replay of any lease including
  unowned legacy leases.
- On the active path, only a named caller marked `evidence_observer` may
  submit terminal release evidence; the server records the authenticated
  caller as `observed_by` and requires Pod UID strictness. A lease owner
  without the role cannot self-attest. Evidence authorization does not make
  observations truthful, and the observer is a privileged cross-tenant
  terminal-completion identity for the active single-node service: a
  compromised observer token can fabricate release evidence.
- Open and shared-token compatibility modes remain self-attestation-compatible
  and must not be used for the active claim; legacy compatibility paths retain
  reduced enforcement.
- Treat the shared token as a superuser credential and prefer named callers
  with tenant allow-lists.
- `/status` is scoped by tenant allow-list, not by caller; callers sharing a
  tenant see each other's lease views.
- `/live-leases` is limited to full-visibility credentials and returns only
  pending/active capacity summaries without pod/tenant/caller/request fields or
  terminal history; a tenant-scoped named caller receives 403.
- Optional `-ownership-file` restricts new creates to `lease`-owned cards with
  matching identity while preserving replays/transitions.
- Optional `-rate-limit-per-second`/`-rate-limit-burst` limits each
  authenticated credential name in process memory (shared token maps to
  `default`) and returns 429 with `Retry-After`/code `rate_limited`.
- Forwarded headers are not trusted for identity or limiting;
  health/readiness/metrics remain exempt.
- Named-caller transition errors and duplicate-pod conflicts avoid disclosing
  whether a lease ID exists or which lease a duplicate pod holds.

### 5. Lease store and audit log

- The library lease manager defaults to in-memory storage; the shipped
  `serve`/`recover` paths use a single-writer file journal with mode `0600`
  storing pod, tenant, placement, caller, and request identifiers, not
  credentials.
- The audit log is an optional append-only `0600` JSONL file on the same
  volume with the same identifier class; it is not tamper-evident.
- The opt-in etcd backend stores the same lease snapshot in etcd under a
  prefix with election/fence keys; it has no shipped shared audit sink or
  backup/restore workflow, and cluster validation remains open (G-26).

### 6. Reservation controller (optional, Helm `reservationController.enabled`)

- A single-host single-writer controller reads
  telemetry/topology/device-map files, writes advisory-locked and
  directory-fsynced queue/outbox JSON on a ReadWriteOnce volume, calls the
  admission HTTP API, optionally creates/deletes only its own managed Pods and
  ResourceClaims when workload management is enabled, and sends notifications
  over SMTP.
- The Helm component requires an explicit input ConfigMap or state-volume
  opt-in, runs non-root with fsGroup 65532, read-only root filesystem, and
  dropped capabilities, optionally serves the metrics/control listener over
  TLS, uses a `get`-only nodes ClusterRole when managing workloads, accepts an
  optional `allowedPodImages` allowlist (empty permits any image and is for
  local/demo use), disables control endpoints unless a bearer token environment
  variable is named, and takes SMTP credentials from environment variables or a
  secret file.
- It is not HA; queue/outbox files are single-host state, control-token and
  SMTP secret handling remain deployment responsibilities, and external
  SMTP/Alertmanager delivery plus real-cluster install/upgrade are unvalidated.

### 7. Local operations panel (ADR 0039 to ADR 0044)

- A single-host process holds the admission `read_only` bearer token server-side, serves GET/HEAD pages and JSON views, and exposes four write routes: `POST /alerts/confirm`, `POST /session/login`, `POST /session/logout`, and `POST /notify/webhook`. Everything else stays read-only.
- Authentication is an RBAC file with salted PBKDF2-HMAC-SHA256 password verifiers over HTTP Basic, or an opaque session cookie (`HttpOnly`, `SameSite=Strict`, `Secure` under TLS) backed by a file session store with an eight-hour expiry. Login and confirmation POSTs are rate limited per client address and same-origin checked.
- The Feishu webhook exists only as AES-256-GCM ciphertext in `-notify-secret-file`; the key comes only from the `0600` file named by `PANEL_SECRET_KEY_FILE`. No route, template, log, or QR payload returns the webhook; only an eight-character SHA-256 fingerprint prefix is shown.
- A QR binding code is a 60-second single-use random value that records the admin user who rendered it; redemption needs an admin session of that same user. The QR carries the panel base URL and that code, nothing else.
- Sessions, codes, and the secret store are local files with advisory locks. Plain HTTP exposes the cookie and the pasted webhook on the network; loopback or TLS termination in front of the panel is required outside a trusted local network. A leaked key file decrypts the store; there is no key rotation.

## Threats and mitigations

### Forged declared request

- **Impact:** overcommit.
- **Mitigation:** feasibility check and measured gate.
- **Residual risk:** a tenant can still request more than it uses.

### Forged measured value

- **Impact:** unsafe bind or false reject.
- **Mitigation:** stale rejection and the margin gate; opt-in `pkg/trust`
  cross-channel check exists but is not wired into the default gate or
  extender and fails closed on negative clock/configuration inputs.
- **Residual risk:** a privileged node root can forge both channels; collusion
  and in-tolerance false reports are not detected.

### Stale replay

- **Impact:** unsafe bind.
- **Mitigation:** `Card.Stale` and the telemetry max-age policy.
- **Residual risk:** the adapter must set the flag correctly.

### Lease leak

- **Impact:** stranded capacity.
- **Mitigation:** terminal states, `Executor.Reclaim`, and
  `RestoreFromJournal` reclaim-before-serving (G-13).
- **Residual risk:** unsaved leases are lost on a crash before save; the file
  path has no multi-host leader election or distributed fencing (G-02/G-26
  boundary), while same-host writers share an advisory lock and revision guard
  (G-35); the opt-in etcd path has local fencing tests only and no
  owner-cluster validation.

### Extender/admission spoofing

- **Impact:** wrong admission decisions.
- **Mitigation:** TLS, bearer token, in-cluster network policy; optional admin
  ingest-token split, per-ingest node allow-lists, static named admin roles,
  admission named callers, tenant allow-lists, per-lease caller ownership,
  `evidence_observer` separation, scoped `/status`, minimized
  full-visibility `/live-leases`, optional static
  ownership enforcement, per-credential in-memory rate limits, optional
  client-CA mTLS on admin/admission TLS listeners, optional single-writer
  file-backed runtime config, and commit-time snapshot/`request_id` replay.
- **Residual risk:**
  - The extender API token is shared and does not identify the scheduler;
    admin single-token mode grants config/audit; admin named identities are
    static, process-local, and lack rotation/SSO/full RBAC.
  - Client-CA mTLS is opt-in, not default, verifies certificates only without
    identity mapping, and does not hot-reload certificates; node-scoped ingest
    tokens are static configuration and not full RBAC/rotation.
  - File-backed runtime config is single-process with no cross-process lock,
    coordination, or multi-replica consistency and has no tamper-evident
    audit.
  - Admission shared-token mode maps to `default` and is an admin
    compatibility/superuser path; ownership manifests are a static agreement
    and can go stale.
  - Rate limits are per-process, do not defend unauthenticated token guessing,
    and do not coordinate replicas; a valid caller token does not prove
    Kubernetes pod identity.
  - `/status` is tenant-scoped so callers in one tenant see each other's
    leases; `/live-leases` exposes lease IDs and card occupancy to
    full-visibility callers.

### Forged terminal evidence

- **Impact:** premature capacity release and overcommit.
- **Mitigation:** active `serve` requires named callers with a caller marked
  `evidence_observer`, records the authenticated caller as `observed_by`, and
  requires Pod UID strictness on terminal evidence; a lease owner without the
  role cannot self-attest. Legacy compatibility paths retain reduced
  enforcement.
- **Residual risk:** evidence authorization does not make observations
  truthful. A compromised observer token can fabricate release evidence for
  any tenant because the observer is a privileged cross-tenant
  terminal-completion identity for the active single-node service. Open and
  shared-token compatibility modes remain self-attestation-compatible and must
  not be used for the active claim.

### Request flood

- **Impact:** CPU or memory denial of service.
- **Mitigation:** 1 MiB body limit, server timeouts, bounded operation
  timeouts, and optional per-credential in-memory rate limiting
  (`429`/`Retry-After`).
- **Residual risk:** a trusted network is assumed; rate limiting is disabled by
  default, per-process, resets on restart, does not throttle unauthenticated
  token guessing, and is not a distributed gateway limit.

### Malicious image

- **Impact:** supply-chain compromise.
- **Mitigation:** distroless base, SBOM, cosign signatures.
- **Residual risk:** image archives are signed release artifacts but are not
  pushed to a registry.

### Reservation controller or managed Pod compromise

- **Impact:** unauthorized Pod/claim creation or notification leak.
- **Mitigation:** optional single-writer Helm component with explicit input
  ConfigMap/state-volume opt-in, non-root/fsGroup/read-only root filesystem,
  `allowedPodImages` allowlist (optional; empty is unrestricted for local/demo
  use), optional listener TLS, token-gated control endpoints,
  node-get-only RBAC, writer-locked/fsynced queue/outbox files, and
  env/secret-file SMTP credentials; per-claim driver quarantine blocks a failed
  prepared device until unprepare.
- **Residual risk:** single-host, not HA; the image allowlist and
  control-token/SMTP secret handling are deployment choices; no external
  SMTP/Alertmanager or real-cluster install/upgrade validation.

### Privileged forgery

- **Impact:** both channels are untrusted.
- **Mitigation:** none.
- **Residual risk:** out of scope.

### Panel password guessing or session theft

- **Impact:** role-scoped read access to admission data; an admin session can confirm alerts and rebind the webhook.
- **Mitigation:** per-address login and confirmation rate limits, constant-time PBKDF2 verification with a dummy verifier for unknown users, opaque server-side sessions that logout deletes, `HttpOnly` and `SameSite=Strict` cookies, per-session CSRF tokens, and same-origin checks on every POST.
- **Residual risk:** plain HTTP on a non-loopback listener exposes the cookie; TLS termination is a deployment responsibility.

### Binding code replay or webhook disclosure

- **Impact:** an attacker replaces the webhook and receives confirmed alerts, or reads the webhook.
- **Mitigation:** codes expire after 60 seconds, are single use, and can only be redeemed by an admin session of the user who rendered them; the webhook is validated against the fixed Feishu allowlist, encrypted at rest, never echoed, and only an admin can bind or read its status.
- **Residual risk:** a stolen admin session or key file defeats the control; the key file and secret store are deployment-protected files.

## Out of scope

- Kernel-level forgery, compromised signing keys, and physical access.
- Kubernetes tenant authentication and authorization beyond admission caller tenant allow-lists.
- Network policy and admission control.
- A production audit or penetration test.

## Reporting

Follow [SECURITY.md](../../SECURITY.md). Do not open a public issue for a vulnerability.
