# Architecture overview

`gpu-reconcile-scheduler` is a reconciliation-first GPU scheduling loop and kube-scheduler extender. It is a research prototype, not a production scheduler.

The core loop is Observe, Reconcile, Feasibility, Score, Execute, Reclaim, and Evaluate. Goals, claims, tests, evidence, and owner-gated boundaries are mapped in [requirements traceability](requirements-traceability.md).

The formal/contract positioning is in [formal-contract.md](formal-contract.md), [related work](../comparisons/related-work.md), and [ADR 0019](../adr/0019-formal-contract-positioning-and-evidence-scope.md). Opt-in enforcement refinements and bounded model v2 are in [ADR 0020](../adr/0020-contract-enforcement-refinements-and-model-v2.md).

Strict-enforcement production integration, durable policy, measured-slice accounting, and deployment/provenance closure are in [ADR 0021](../adr/0021-strict-enforcement-production-integration.md).

This does not claim machine-checked proofs, first identification of the gap, or real-cluster/GPU results.

The repository separates the scheduling loop into seven stages. Each stage has one package, one interface, and a narrow responsibility.

![The scheduling loop](../assets/loop.svg)

## Stages

| Stage | Package | Responsibility | Failure response |
|---|---|---|---|
| Observe | `pkg/directory` | Keep declared and measured card state; return an immutable snapshot | Mark a stale card; the gate rejects it |
| Reconcile | `pkg/reconcile` | Compare measured free memory and the request plus margin | Reject the card with a reason |
| Feasibility | `pkg/feasibility` | Check free slices, declared memory, and freshness | Skip the card |
| Score | `pkg/scoring` | Rank feasible cards by measured interference for sensitive pods, gap, and packing | Deterministic tie-break |
| Execute | `pkg/execute` | Bind the pod, update the directory, open a lease, record the event | A partial bind is a defect; stop and repair it |
| Reclaim | `pkg/lease`, `pkg/execute` | Track five lease states; expire idle active leases and return their capacity | The executor returns capacity in the same operation |
| Evaluate | `pkg/evaluate` | Record audit events and aggregate metrics | Keep the event |

The domain types live in `pkg/model/types.go`. The interfaces live in `pkg/model/interfaces.go` and are documented in [interfaces/README.md](../interfaces/README.md).

The cumulative fairness ledger is in `pkg/ledger`. It is a policy library used by the reference simulator and exporter, not one of the seven stage interfaces, and no HTTP or plugin adapter consumes it yet.

Gang placement (`pkg/gang`), opt-in idle CUSUM (`pkg/execute.IdleCUSUM`), and cross-channel trust checks (`pkg/trust`) follow the same library/opt-in boundary. [ADR 0005](../adr/0005-local-gap-scope.md) (Accepted) records the scope decision and G-98 is closed without changing default service behavior.

## Control flow

A scheduling attempt follows this order:

```text
snapshot := directory.Snapshot()
for each card in snapshot:
    if gate.Check(pod, card) rejects: continue
    if !feasibility.Fits(pod, card): continue
    rank card by scorer.Score(pod, card)
select the best card
executor.Bind(pod, placement, now)
recorder.Record(event)
expired := executor.Reclaim(now, idleAfter)
```

The order matters. A cheap declared pre-check may skip a card before the gate; it never replaces the gate. The gate runs before feasibility, and feasibility runs before scoring. A score cannot rescue a card that fails the gate or a hard constraint.

The reference simulator in `pkg/scenarios/scenarios.go` wires the directory, gate, scorer, executor, lease manager, and recorder for the scenarios it exercises.

## State

| State | Owner | Lifetime | Notes |
|---|---|---|---|
| Cards | `directory.Directory` | Process | Declared and measured counters, guarded by a read-write lock |
| Snapshot | Caller | One decision | A copy; later directory changes do not mutate it |
| Leases | `lease.Manager` | Process | In-memory map by default; an opt-in single-writer journal can persist it. Active leases carry an optional activation timestamp so post-sample PreBind activation remains in capacity overlays |
| Events and metrics | `evaluate.Recorder` | Process | In-memory slices and counters, guarded by a mutex |

Without the lease journal, a restart loses leases; per-request metrics reset. The journal serializes same-host shared-journal writers with an advisory lock and revision guard.

`gpu-reconcile-scheduler serve` exposes a single-writer admission API. It provides trusted snapshots, named callers, `request_id` idempotency, persisted lease lifecycle, reclaim/retention, an optional fsynced audit log, the Go client/adapter lease delegation path, and Prometheus metrics.

It is still not a multi-host leader election or distributed coordination mechanism. See [persistence and HA](persistence-ha.md); treat the rest as future work, not hidden behavior.

## Configuration

`pkg/config/config.go` defines the public surface:

| Group | Keys | Effect |
|---|---|---|
| Cluster | `nodes`, `cards_per_node`, `memory_mib`, `slice_count` | Simulated shape |
| Telemetry | `max_age`, `sample_interval` | Freshness policy; the gate rejects a sample older than `max_age` or later than the scheduling clock |
| Reconcile | `enabled`, `margin_mib` | Pre-bind gate; `enabled=false` is an explicit operator override |
| Scoring | `interference_weight`, `gap_weight`, `packing_weight` | Score weights |
| Topology | `file`, `fragmentation_weight`, `topology_weight` | Optional startup-only opt-in scoring policy; zero/missing weights keep legacy scoring |
| Form policy | `form_policy` | Optional `legacy` (default) or `strict` exclusive full-card policy; strict requires empty `whole`/`vgpu` cards, all card slices reserved, and `0 < pod memory <= card capacity` under the normal gate |

Defaults live in `config.Default()`. `Config.Validate` rejects negative margins, negative weights, a configuration with no scoring signal, invalid form-policy values, and non-finite/negative topology weights. A change to a default is a behavior change and needs a test and an evidence update. The unimplemented `governance` and `fault` sections were removed so the public surface has no dead switches.

The HTTP extender can load this file with `-config` at startup. The file supplies the margin, max age, gate switch, scoring weights, optional form policy, and optional topology policy. Explicit flags win, and the scenarios and exporter use the same schema for their defaults.

After startup, runtime gate/weight changes go through `/admin/config`; the file is not reloaded in place and topology/form-policy inputs are startup-only. Strict `whole`/`vgpu` placement still enforces the normal gate margin, freshness, and measured-free check against the pod's memory request instead of requiring total card memory (ADR 0010).

## Failure modes

| Failure | Where it appears | Response |
|---|---|---|
| Stale telemetry | `Card.Stale` or an old sample | Reject the card; do not fall back to declared state |
| Measured shortfall | Gate check | Reject before bind |
| Slice exhaustion | Feasibility check | Skip the card |
| Partial bind | Executor and directory update | Release the lease and restore the directory |
| Lease leak | Active lease with no work | Expire after the idle window; the executor returns capacity to the directory |
| Double release | Executor or caller | Check the state before release; return false on an unknown or inactive lease |
| Clock skew | Idle calculation | Use one clock source; log the sample time |
| Lost state | Process restart | Restore leases from the opt-in journal (`recover`/`RestoreFromJournal`) and rebuild occupancy from a fresh snapshot; drain otherwise |

## Integration surfaces

| Surface | State | Short contract |
|---|---|---|
| Reference core and simulator | Stable | Seven interfaces; deterministic scenarios |
| Core exporter | Reference | CLI exporter; scenario or snapshot-file metrics, not a controller |
| Plugin core | Beta | `pkg/plugin` hooks; tagged kube-scheduler adapter tested in CI, no real cluster run |
| HTTP decision service | Beta | Card-based filter, prioritize, and preemption planning; no bind |
| Admission service | Beta | Single-writer journal-backed HTTP API in `pkg/admission` (`serve`); no HA or device enforcement |
| Reservation controller | Beta (local; optional Helm component) | Single-host single-writer runtime plus optional Helm component; synthetic/loopback/kind evidence only |
| Standard kube-scheduler extender | Beta | `/extender/{filter,prioritize,preempt}`; node-level; no device enforcement |
| Gang and preemption planning | Beta | Library/planner boundary; local HTTP Eviction client adapter is `httptest`-tested |
| Topology model | Prototype (opt-in) | Caller-declared hierarchy and links; not wired into default scheduling |
| CLI and MCP | Beta | Read-only MCP tools plus `recover` and the single-writer `serve` admission API |
| Operator console | Beta | Separate admin listener (disabled by default); process-local unless the file path is configured; G-105 open |
| Observability | Beta | Prometheus, Alertmanager, Grafana, file telemetry |
| Partition planner | Prototype | Planner-only JSON inventory to placement plan; no deployable runtime or release image |
| kube-scheduler framework adapter | Alpha | Tagged adapter hooks with injected CardSource; no real cluster conformance or device enforcement; G-100 open |

### Surface details

**Reference core and simulator.** Stable. Seven interfaces and deterministic scenarios.

**Core exporter.** Reference quality. `gpu-reconcile-scheduler exporter` serves scenario or snapshot-file metrics; it is not a controller.

**Plugin core.** Beta. `pkg/plugin` provides Filter, Score, Reserve, PreBind, Unreserve, and Bind callbacks; the tagged kube-scheduler adapter is tested in CI, with no real cluster run.

**HTTP decision service.** Beta. Card-based filter, prioritize, and preemption planning; it does not bind.

**Admission service.** Beta. `pkg/admission` (`serve`) is a single-writer journal-backed HTTP API.

- It supports trusted snapshots, named callers/tenant allow-lists, create/transition `request_id` idempotency, persisted lifecycle, reclaim/retention, a bounded rotatable audit log, offline backup/verify/restore, minimized full-visibility `/live-leases`, optional ownership-manifest enforcement for new creates, opt-in per-credential in-memory rate limiting, a Go client/adapter lease delegation path, metrics, and Helm/kustomize PVC and named-caller/TLS overlays.
- Readiness checks card-source freshness and lease-owned card availability.
- It has no HA or device enforcement.

**Reservation controller.** Beta (local; optional Helm component). The single-host single-writer `plugins/kube-scheduler/cmd/reservation-controller` runtime:

- replans/holds/activates leases, creates exact claims/Pods at hold/start, observes Pod scheduling/phase, and times out missing/unscheduled Pods;
- adopts live leases by allocation ID, replays committed windows after a crash, cancels active work through Pod deletion and unprepare wait, and fails closed on a live-Pod terminal lease;
- blocks quarantined claim/device reuse and binds user-created Pods referencing preallocated claims;
- runs managed Pods with non-root/read-only security context and `activeDeadlineSeconds`, sends reminders through a writer-locked outbox/SMTP, and exposes metrics/`/readyz` plus optional authenticated submit/cancel endpoints;
- has an optional Helm component with ConfigMap or state-volume opt-in inputs, fsGroup/non-root, optional TLS, node-get RBAC, `allowedPodImages`, NetworkPolicy metrics port, and conditional reservation alerts.

Synthetic/loopback and synthetic kind evidence only (run `50708508718`); not HA and no real-cluster/GPU/external-SMTP claim.

**Standard kube-scheduler extender.** Beta. `/extender/{filter,prioritize,preempt}` is node-level and needs a telemetry snapshot. It supports an optional opt-in strict `Card.Form` policy via `-form-policy` (legacy default), optional `-ownership-file` static lease-ownership filter, and optional admin named identities/roles. Readiness aligns with ownership-filtered and disabled-gate decision behavior; there is no device enforcement.

**Gang and preemption planning.** Beta. `pkg/gang` all-or-none planning; `pkg/preempt` planner plus transactional executor over injected eviction/bind hooks and a local HTTP `policy/v1` Eviction client adapter with `httptest` tests. No kind/cluster Eviction conformance; library/planner boundary per [ADR 0005](../adr/0005-local-gap-scope.md) (Accepted).

**Topology model.** Prototype (opt-in). `pkg/topology` validates a caller-declared Node -> Switch -> Rack -> Domain hierarchy and explicit PCIe/NVLink links, filters constraints, ranks with deterministic int64 scores, and provides strict JSON plus aggregate fragmentation/headroom proxies.

`pkg/scheduling` composes base scoring only when explicit weights are configured. It is not wired into default scheduling, has no fabric discovery, and does not model collectives.

**CLI and MCP.** Beta. `cmd/gpu-reconcile-scheduler`; read-only MCP tools plus `recover` and the single-writer `serve` admission API.

**Operator console.** Beta. A separate admin listener (disabled by default) serves an embedded static console with browser-tested light/dark/mobile/read-only views and checked-in synthetic screenshots. It provides:

- session-only token, gate/margin/age/weight switches with non-optimistic partial PUTs, optional `If-Match` revision preconditions/409, explicit audit reasons and old/new values, non-destructive status refresh, and read-only `/admin/overview` status with optional access/form-policy fields;
- risky-change confirmations, responsive accessible UI, optional static named admin roles (`viewer`/`operator`/`ingest`/`admin`), optional single-writer file-backed runtime config, optional admin/admission client-CA mTLS, and per-node ingest scope;
- a legacy shared token that remains compatible; process-local unless the file path is configured (G-105 open; no cross-replica/full RBAC claim).

**Observability.** Beta. Prometheus, Alertmanager, Grafana, file telemetry.

**Partition planner.** Prototype. `plugins/partition` turns a JSON inventory into a placement plan using shared gang/feasibility libraries, plus `-mode layout` using `pkg/partitionlayout` maximum-free-span placement/minimum-destruction repartitioning with explicit in-use protection.

It is planner-only, with no DRA ResourceSlice/CDI/device-node/MIG/kubelet/bind/persistence. It is not a deployable runtime component or release image (G-99 done; [ADR 0005](../adr/0005-local-gap-scope.md) Accepted, [ADR 0006](../adr/0006-local-identity-policy-and-archive-boundaries.md)).

**kube-scheduler framework adapter.** Alpha. The tagged adapter implements PreFilter validation/caching, Filter/Score/Reserve/PreBind/Unreserve/Bind with an injected CardSource; local Reserve is serialized and gang reservation transactional.

- Supported options: node alias/identity, opt-in topology policy (requiring full-cluster inventory for fragmentation/topology weights), opt-in strict form policy, opt-in static ownership enforcement, and opt-in live-lease hydration (remote `/live-leases` or direct store snapshot).
- DRA-claim pods pass through as unmanaged so the separate DRA path can handle them; remote validation/error classification is hardened.
- No real cluster conformance or device enforcement; framework/library-only boundary with no standalone scheduler binary. The separate local HTTP Eviction client adapter is `httptest`-only; G-100 open.

ADRs: [ADR 0005](../adr/0005-local-gap-scope.md) Accepted, [ADR 0006](../adr/0006-local-identity-policy-and-archive-boundaries.md), [ADR 0007](../adr/0007-live-lease-form-and-dra-identity.md), [ADR 0008](../adr/0008-console-roles-ownership-rate-limit-and-evidence.md), [ADR 0010](../adr/0010-local-correctness-and-integration-hardening.md).

### Extender, adapter, and admission boundaries

The extender is a separate process. It serves a card-based API for a caller that already knows the cards, and the standard kube-scheduler extender protocol under `/extender` for a scheduler that sends nodes. The standard path reads a telemetry snapshot keyed by node and returns node names or scores; it never chooses or attaches a device.

The plugin core is tested; the tagged kube-scheduler framework adapter implements its hooks with an injected CardSource (including a file-snapshot source), but has no real kube-scheduler cluster run or device enforcement. The HTTP extender is stateless and owns no leases. The tagged adapter uses its in-process lease manager by default and can optionally delegate Reserve/PreBind/Unreserve lease ownership to the separate `serve` process through `AdmissionClient` (G-43).

The `serve` process owns the single-writer journaled admission API, optional durable audit log, and HTTP client. Real kube-scheduler cluster conformance, device enforcement, and HA remain open (G-26, G-30).

Per [ADR 0005](../adr/0005-local-gap-scope.md) (Accepted), the adapter stays a framework/library boundary without a standalone scheduler binary. The local HTTP Eviction client adapter has `httptest` tests and a synthetic kind smoke (`evidence/eviction-kind.md`, run `50430233947`) but no real-cluster conformance (G-100 partially closed). Admission keeps the documented shared-token compatibility path and prototype hardening limits.

[ADR 0007](../adr/0007-live-lease-form-and-dra-identity.md) records the opt-in strict form policy, minimized live-lease hydration, and DRA canonical identity/static ownership contract. Its cross-replica visibility is advisory and the static ownership manifest does not create a shared atomic occupancy authority.

[ADR 0010](../adr/0010-local-correctness-and-integration-hardening.md) records the local activation-overlay, strict whole/vGPU memory-fit, DRA-claim pass-through, collector timestamp, readiness, and persistence/validation hardening changes; it adds no owner-gated evidence or closure.

### Local closure wave (2026-12-19)

- `pkg/leaseagent` and `plugins/kube-scheduler/cmd/lease-controller` add pod-driven lease heartbeat/completion.
- `pkg/telemetry.HTTPSource` adds bounded Prometheus/DCGM fetching.
- `pkg/placement` composes gate, feasibility, scoring, topology constraints/link rank, and exact devices.
- The optional DRA driver admission client creates/activates exact-device leases on prepare and completes them on unprepare.
- `pkg/reservation` and `pkg/notify` provide estimate/hold/backfill plans and an outbox/SMTP sender; the console adds a read-only Scheduling flow card; and `gpu-reconcile-scheduler flow` runs one deterministic local closure scenario ([evidence/full-flow-local.md](../../evidence/full-flow-local.md)).
- These are synthetic/loopback/local-sender results. The framework adapter is still a library without real kube-scheduler runtime conformance.
- The reservation-controller runtime and optional Helm component add claim-at-hold/Pod-at-start binding, crash adoption/committed-window replay, Pod-aware lifecycle and active cancel, quarantine blocking, user-created Pod claim binding, managed Pod security context/`activeDeadlineSeconds`, and chart inputs/TLS/readyz/RBAC/allowed-image/NetworkPolicy hardening, with configurable exact-selector attributes.
- An offline provider-neutral `pkg/deviceprovider` contract/parser adds a strict synthetic profile model and synthetic whole-GPU/MIG CDI fixture validation (not NVML, NVIDIA DRA, or a real CDI runtime) (ADR 0017/0018/0022).
- Combined kind runs (`50479995937`, final `50481319134`, and `50708508718`) exercise admission + DRA driver + placement/reservation controllers with synthetic devices only. Real GPU/MIG, owner-cluster etcd/HA, and external email remain owner-gated.

## Design boundaries

The active scheduling path is deliberately small. By default it does not model network topology, collective communication, GPU model differences, or multi-node placement, and those remain research questions rather than production features.

An opt-in `pkg/topology` library validates a caller-declared hierarchy and explicit PCIe/NVLink links and provides deterministic integer filtering/ranking. `pkg/scheduling` wires it into the extender and kube-scheduler adapter only when explicit fragmentation/topology weights are configured and otherwise leaves the legacy gate/scorer/plugin path unchanged.

It does not discover real fabrics, measure bandwidth, or model collectives. The claim boundary is in [boundaries.md](../../evidence/boundaries.md).
