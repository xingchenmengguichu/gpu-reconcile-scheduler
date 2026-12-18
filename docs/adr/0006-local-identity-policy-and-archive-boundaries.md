# 0006: Local identity, opt-in topology/fragmentation policy, console concurrency, and archive boundaries

- Status: Accepted
- Date: 2026-12-18

## Context

After ADR 0005 proposed keeping G-98–G-101 open, a local audit of the active
scheduler, operator console, and archived `gpu-sched-helper` research repository
identified concrete correctness and integration gaps that can be addressed
without a cluster:

- The local kube-scheduler `Reserve` path rebuilt a fresh directory on every
  call, so concurrent cycles could both read the same free card and oversubscribe
  it; `pkg/gang` reserved pods one at a time outside a transaction; extender
  `/readyz` ignored the configured telemetry max-age.
- Cards had no stable optional identity (UUID/PCI), node matching was exact
  string equality, and the new topology model had no configuration loader or
  scoring hook.
- The operator console hard-coded five settings, had no read-only runtime status,
  accepted unconditional overwrites, and kept audit entries without old/new
  values. Helm and kustomize did not expose the same extender settings.
- The archive contained planner-only partition layout/repartition logic,
  preemption protection/minimum-runtime ideas, a decision-flip trust helper, and
  an offline shadow-policy diff approach that had not been ported.

All of this is local/fixture work. No owner cluster, GPU/MIG hardware, registry
push, upstream benchmark, or external security certification is available in
this scope; ADR 0005's opt-in scope decisions remain Proposed and G-98–G-101
remain open.

## Decision

### 1. Serialize local reservation and make group reservation transactional

- In local adapter mode (`Config.Admission == nil` and `Config.Direct == nil`),
  the kube-scheduler `Reserve` critical section (`effectiveCards -> Filter/Score
  -> core.Reserve`) is serialized by a plugin-level mutex. Remote/direct modes
  are not locked across network calls; the admission service or transactional
  store remains the commit authority. Local multi-replica scheduling is still
  not supported without remote/direct authority.
- `pkg/gang` group reservation runs inside `Executor.WithTransaction` with
  `Tx.Reserve`/`Tx.Unreserve`; failure rolls back capacity before the executor
  lock is released and buffers recorder events until commit. Lease history may
  retain a terminal failed attempt, but no partial pending group is observable.
- Extender `/readyz` applies the configured telemetry max-age gate and returns
  503 when every configured snapshot card is stale, matching the filter path.

### 2. Optional stable identity and strict node alias mapping

- `model.Card` and the wire protocol gain optional `UUID` and `PCIAddress`
  fields. Existing `<node>/card-<index>` IDs, snapshot fields, journals, and
  four-column nvidia-smi CSV parsing remain compatible; identities are never
  inferred or used to rewrite IDs.
- UUIDs must be unique across a merged snapshot/collection; PCI addresses are
  node-local and must be unique within one node, allowing the same bus address
  on different hosts. Duplicate/conflicting or malformed identities fail closed.
- `pkg/nodemap` provides strict canonical-node/alias resolution from JSON.
  Admission, extender, and kube-scheduler card sources may use it to compare
  canonical node labels without rewriting Card IDs or existing leases. Unknown,
  conflicting, chained, or cyclic aliases fail closed by default.
- Shared identity validation lives in `pkg/model`; snapshot/parser paths in
  `pkg/telemetry` and the three card sources reuse it. DRA `gpu-N` identity and
  occupancy authority remain separate and open (see G-102).

### 3. Topology/fragmentation stays explicitly opt-in

- `pkg/topology` gains strict JSON `DecodeSpec`/`LoadSpec`, a read-only
  `topology validate` CLI command, and an MCP `validate_topology` tool. Existing
  `Rank` semantics remain unchanged.
- Deterministic aggregate-capacity proxies are added for card fragmentation and
  node/switch/rack/domain residual headroom. They are documented capacity
  proxies only: no allocation-interval map, real bandwidth, fabric discovery,
  or collective-communication model is claimed.
- `pkg/scheduling` composes the existing `scoring.Scorer` with optional
  fragmentation/topology weights. Extender and kube-scheduler adapter accept
  startup-only topology file/weight options. A missing/partial topology mapping
  or invalid weight fails closed; zero/missing weights take the legacy scoring
  path with identical scores and deterministic tie-break. Topology is not part
  of default scoring, and no peer/group relationship is inferred implicitly.
- The topology policy configuration is static startup input, not a runtime
  console switch; runtime base weights remain process-local.

### 4. Operator console remains process-local with explicit concurrency

- Runtime config is intentionally process-local and resets on restart; no
  cross-replica or durable configuration store is introduced. Console/docs
  expose that boundary clearly.
- `GET /admin/config` returns an ETag revision and `PUT /admin/config` accepts
  optional `If-Match`/revision preconditions; stale updates return 409 without
  mutating revision or audit. Clients without `If-Match` keep legacy behavior.
- `runtimeconfig.Store` records bounded audit entries with sanitized optional
  reason and old/new changed values for non-secret settings. `GET
  /admin/overview` (admin token only) reports effective config, readiness,
  telemetry freshness/error state, inventory state, and optional topology
  summary without secrets.
- The console renders read-only status, requires explicit confirmation before
  disabling the gate or setting max-age to zero, keeps local edits on conflict,
  and renders audit changes with accessible labels. Auth remains one shared
  admin token (fixed `admin` actor), no roles, no persistence.
- Helm exposes first-class extender values for gate, margin, max-age, base
  weights, and require-telemetry with documented precedence; kustomize gains a
  dev-admin sample overlay and render tests. `serve-etcd` remains an explicitly
  documented separate image entrypoint; unused config fields are documented as
  reserved/offline only.

### 5. Archive supplements are local, opt-in, and planner-only

- `pkg/partitionlayout` ports the pure partition layout/repartition model:
  maximum-free-span placement and minimum-destruction repartitioning with
  deterministic tie-breaks and explicit caller-supplied in-use protection.
  `plugins/partition -mode layout` exposes strict JSON plans; it never touches
  DRA ResourceSlice, CDI, kubelet, MIG, or persistence.
- `pkg/preempt` adds optional `Never`/`BestEffort` protection classes,
  `Victim.StartMillis`, `Request.NowMillis`, and `Request.MinRuntimeMillis`.
  Zero/unset fields preserve legacy victim ordering and selection; invalid
  clocks/protections fail closed. This is a library policy, not cluster
  preemption conformance.
- `pkg/trust` adds a pure `CheckDecisionFlip` threshold helper returning band
  indexes and fallback recommendation. It is not a collusion detector and is
  not wired into the default gate.
- `experiments/shadow-policy` adds a deterministic offline JSONL baseline-vs-
  candidate gate/score/preempt diff harness with no bind/reserve/evict or lease
  mutation; results are synthetic/local only.

## Consequences and open work

- Default scheduling/scoring behavior is unchanged except the explicit
  correctness fixes for local reservation serialization, gang rollback, and
  readiness freshness. All new identity, policy, preemption, trust, partition,
  and shadow features are opt-in or library-only.
- New residual gaps remain open and are tracked in the gap register:
  - **G-102**: DRA device IDs and occupancy authority are not unified with
    telemetry/admission/lease IDs; using both paths can double-book.
  - **G-103**: Remote/direct adapter pending leases are not hydrated from the
    admission `/status` view after restart or from another replica; commit-time
    checks remain authoritative but Filter/Score visibility is process-local.
  - **G-104**: `model.Card.Form` is parsed but not yet enforced by feasibility,
    scoring, gang, or DRA; vGPU/whole-card exclusivity is not a hard constraint.
  - **G-105**: Runtime config is process-local and there is no optional durable
    file/backend, multi-replica consistency, per-user identity, or role model.
  - **G-98–G-101** remain open per ADR 0005; **G-26** remains in-progress;
    owner-gated G-04–G-07, G-16, and G-30 remain blocked. No HA, real-cluster,
    real-GPU/MIG, upstream, registry, or security-certification claim follows
    from this ADR.
