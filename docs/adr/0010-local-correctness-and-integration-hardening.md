# 0010: Local correctness and integration hardening

- Status: Accepted
- Date: 2026-12-18

## Context

After ADR 0009, several local correctness and integration edges remained
between the scheduler plugin, admission service, extender, telemetry collector,
runtime configuration, and supporting libraries. They could cause stale or
mismatched capacity accounting, reject a valid whole-card request under the
default margin, mis-handle DRA-claim pods on the lease path, or hide
persistence and validation failures. The owner-gated cluster, GPU/MIG,
registry, upstream-comparison, and HA evidence items remain unavailable; this
decision is local only.

## Decision

### 1. Lease activation timestamp and snapshot overlay

`model.Lease` gains an optional activation timestamp recorded when a pending
lease becomes active. Pending leases always overlay a card snapshot. Active
leases overlay based on activation/start semantics: when an activation
timestamp is present, an active lease overlays a sample taken at or before that
activation (same-millisecond activation stays conservative, treated as
post-sample); direct-acquire active leases and legacy restored leases without
an activation timestamp fall back to their start timestamp. This fixes the
PreBind case where a lease reserved before the sample but activated after the
sample no longer disappeared from the capacity overlay. The shared overlay
helper is used by admission effective-card accounting, restore paths, and the
adapter's effective-card view; older journals without the activation field
remain readable.

### 2. Strict whole/vGPU memory fit

`FormPolicy=strict` keeps `timeslice` aggregate sharing. `whole` and `vgpu`
remain exclusive full-card forms: the card must have positive capacity and be
empty (`UsedSlices == 0`, `DeclaredFreeMiB == MemoryMiB`), and the pod must
reserve all card slices (`Pod.Slices == Card.SliceCount`) with a positive
memory request no larger than card capacity
(`0 < Pod.MemoryMiB <= Card.MemoryMiB`). The normal gate margin, freshness, and
measured-free check and the feasibility declared-memory check still apply to
that memory request. This replaces the earlier requirement that the request
equal total card memory, which conflicted with the default margin and real
usable capacity. Empty or unknown forms still fail with `form_policy`; legacy
behavior is unchanged, and the shared check stays wired through scheduling,
admission, plugin, preemption, extender, MCP, adapter, and CLI/config/Helm.

### 3. Integration and readiness alignment

- **Remote validation and error classification.** Admission client/adapter
  remote request validation and response/error classification are tightened so
  malformed inputs or responses and ambiguous or unknown remote outcomes fail
  closed with classified errors instead of being accepted or treated as
  ordinary retryable failures.
- **DRA-claim pass-through.** The lease scheduler plugin treats pods that
  request devices through DRA resource claims as unmanaged and passes them
  through so the separate DRA path can handle them instead of globally
  rejecting them on the lease path. No lease or card capacity is consumed for
  those pods.
- **Full-cluster topology inventory.** The tagged adapter's opt-in
  fragmentation/topology policy requires and evaluates the full-cluster card
  inventory when its weights are enabled, rather than only the node-local card
  set, so node/rack/domain headroom is computed against all known cards and
  missing or inconsistent cluster coverage fails closed.
- **Readiness.** Extender readiness aligns with ownership-filtered and
  disabled-gate decision behavior: it applies the same lease-ownership filter
  and current gate state as decisions, requires at least one fresh lease-owned
  card when a telemetry source is configured and the gate is enabled, and does
  not fail solely because cards are stale when the gate is disabled. Admission
  readiness additionally checks card-source freshness and lease-owned card
  availability in addition to journal writability and audit health.

### 4. Telemetry collector explicit sample timestamp

The collector parser/CLI keep an explicit sample timestamp option
(`-sampled-at`, Unix milliseconds). When it is omitted, the parser/CLI use a
conservative collection timestamp rather than a later post-parse clock, so slow
conversion or push work cannot make an old sample appear fresher. A generated
or explicit timestamp must be positive; future samples remain rejected by
ingestion and gate policy. The DCGM Prometheus adapter remains an offline
fixture parser with explicit timestamps; no live DCGM/Prometheus scraping,
deployment, or fabricated live sample is claimed (G-16 remains owner-gated).

### 5. Persistence commit uncertainty and validation hardening

- **Runtime config persistence.** `pkg/runtimeconfig` distinguishes pre-commit
  failures from commit uncertainty. Encode, temp-write, chmod, fsync, or rename
  failures leave in-memory state, revision, and the audit ring unchanged. Once
  the atomic rename succeeds, a later parent-directory fsync failure is
  commit-uncertain: the new snapshot is on disk and the store retains the
  committed in-memory state, revision, and audit entry rather than rolling
  back. The admin API returns HTTP 500 for the failure; operators must reload
  or verify the current revision before retrying. Persisted config/audit
  loading remains strict (schema/version/state/audit continuity, unknown,
  trailing, or duplicate JSON keys rejected, corrupt files fail closed).
- **CUSUM validation and soft gaps.** The opt-in sequential gate validates its
  configuration (unknown mode, invalid or negative/non-finite thresholds or
  reference, and invalid warmup values fail closed), and gaps at or below
  `SoftMiB` take the fixed-gate pass outcome in both hysteresis and baseline
  modes instead of raising a CUSUM alarm.
- **Partition work bounds.** Partition catalog and planner validation enforces
  profile/layout/instance/candidate/search-step caps and fails closed beyond
  them so planner work remains bounded.
- **Duplicate JSON keys.** The shared strict JSON decoder used by node maps,
  persisted runtime config, and partition-plugin requests rejects duplicate
  object keys (including case-only duplicates) in addition to unknown fields
  and trailing values; topology keeps its own duplicate-key loader. ADR 0011
  extends the shared decoder to admission/extender request bodies and
  caller/admin auth configs. Other existing JSON decoders retain their current
  unknown-field/trailing-data behavior with no broader claim.
- **Preemption duplicates.** Duplicate victim lease IDs in plans or requests
  are rejected instead of being double-counted or double-evicted.
- **Trust clocks.** The opt-in trust check rejects negative clock or
  configuration inputs and invalid negative lease timestamps instead of
  treating them as zero or disabled.
- **Ledger pruning.** The service ledger prunes decayed or negligible tenant
  state entries so long-lived processes with churning tenant names keep bounded
  memory while preserving ordering and weights for active tenants and the
  prior disabled behavior.
- **Replay policy names.** Replay runners reject unknown admission policy names
  instead of falling through to a default path.
- **DRA stale/pool refresh.** DRA refresh and pool-replacement paths revalidate
  prepared claims and stale generations, fail closed on stale, mixed, or
  unknown generations, and keep stale claims non-allocatable until kubelet
  unprepares and re-prepares them.

## Alternatives

- Enforce whole/vGPU exclusivity only through memory equality: rejected because
  the default margin and real usable capacity make a full-total memory request
  infeasible; reserving all card slices expresses exclusivity while letting
  the normal gate margin protect measured free memory.
- Reject DRA-claim pods on the lease scheduler path: rejected because the lease
  plugin is not the DRA allocator; a global rejection blocks a separate DRA
  path that should handle those pods.
- Roll back in-memory runtime config after a post-rename directory-sync
  failure: rejected because the new snapshot is already on disk; memory and
  disk would disagree. Report commit uncertainty like the lease journal.
- Keep stamping telemetry at parse completion when no explicit timestamp is
  given: rejected because delayed parsing can make an old sample look fresher.
- Let invalid CUSUM/trust modes or negative clocks disable checks silently:
  rejected; configuration and boundary values fail closed.

## Consequences

- Local capacity overlays, strict whole/vGPU fit, DRA-claim pass-through,
  readiness, collector timestamps, persistence error semantics, and validation
  boundaries are aligned with the agreed target behavior; legacy/default paths
  remain unchanged unless the corresponding opt-in option is enabled.
- The standard node-level extender remains stateless and has no Reserve/Bind
  callback or lease authority: multiple decisions against one telemetry
  snapshot can still over-admit time-sliced memory, and the selected card is not
  enforced by the kubelet/device plugin. Card-level admission needs the
  framework adapter or DRA path; this ADR does not close that architectural
  boundary.
- Fixed-window reclaim of active leases still relies on callers sending
  `/heartbeat` (or completing the lease) before `-idle-after`; no kubelet/plugin
  integration currently sends automatic heartbeats. Operators must supply that
  lifecycle integration or disable idle reclaim for long-running workloads;
  this ADR does not claim automatic runtime liveness detection.
- No new real-cluster, real-GPU/MIG, HA, registry, upstream-comparison,
  production, or security-certification evidence is created, and no assessment
  score is raised by this ADR.
- Owner-gated G-04, G-05, G-06, G-07, G-16, and G-30 remain blocked; G-26
  remains in-progress; G-100, G-101, and G-105 retain their remaining open
  boundaries; G-98 and G-99 remain accepted scope decisions from ADR 0005.
- Docs aligned with the local wave: the lease overlay model, strict form
  policy, DRA/ownership and replay-layout drift, runtime-config persistence
  semantics, collector timestamp option, requirements traceability, design
  interrogation, and gap-register change log.
