# Architecture overview

`gpu-reconcile-scheduler` is a reconciliation-first GPU scheduling loop and
kube-scheduler extender. It is a research prototype, not a production scheduler.

The active contribution is the binding-time measured gate plus the
evidence-gated terminal lease, scoped to one node with one GPU. Start with
[Project scope](../scope.md), [First principles](first-principles.md), and the
[Formal contract](formal-contract.md).

## Current documentation map

| Topic | Page |
|---|---|
| Active scope and frozen areas | [Project scope](../scope.md) |
| Failure model and design rules | [First principles](first-principles.md) |
| Active contract C1–C3, assumptions, limits | [Formal contract](formal-contract.md) |
| Active predicates and formulas | [Mathematical model](math-model.md) |
| Proof obligations and assumptions ledger | [Proof obligations](proof-obligations.md) |
| Lease transitions and transition history | [Lease state machine](lease-state-machine.md) |
| Active closed-loop design | [ADR 0027](../adr/0027-active-single-node-closed-loop.md), [ADR 0028](../adr/0028-closed-loop-evidence-and-recovery.md), [ADR 0029](../adr/0029-deployable-active-loop.md), [ADR 0030](../adr/0030-release-assurance-and-active-loop-hardening.md) |
| Active-loop functional evidence | [Synthetic experiment](../../experiments/active-loop/README.md), [kind smoke](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/main/test/e2e/active-loop/README.md) |
| Multi-card DRA experiment | [Multi-card flow](multicard-flow.md), [ADR 0031](../adr/0031-multicard-dra-claim-and-lease.md), [model experiment](../../experiments/active-multicard/README.md), [synthetic spike](../../evidence/multicard-dra-spike.md) |
| Single-node protocol and results | [Protocol](../../experiments/single-node/README.md), [RESULTS](../../experiments/single-node/RESULTS.md), [Platform-limited run](../../experiments/single-node/platform-limited/README.md) |
| Frozen contract and model | [formal-contract-frozen.md](formal-contract-frozen.md), [math-model-frozen.md](math-model-frozen.md) |
| Package and directory map | [Repository layout](repository-layout.md) |

## The active loop

![The scheduling loop](../assets/loop.svg)

Each stage has one package and a narrow responsibility.

| Stage | Package | Responsibility | Failure response |
|---|---|---|---|
| Observe | `pkg/directory` | Keep declared and measured card state; return an immutable snapshot | Mark a stale card; the gate rejects it |
| Reconcile | `pkg/reconcile` | Check measured free memory, margin, sample age, and declared provenance | Reject the card with a reason |
| Feasibility | `pkg/feasibility` | Check free slices, declared memory, and optional card form | Skip the card |
| Score | `pkg/scoring` | Rank feasible cards by measured interference, declared-measured gap, and packing | Deterministic tie-break |
| Execute | `pkg/execute` | Bind the pod, update the directory, open a lease, record the event | A partial bind is a defect; stop and repair it |
| Reclaim | `pkg/lease`, `pkg/execute` | Track five lease states; expire idle pending leases; end active leases only with Pod-gone and device-release evidence; return capacity once | Return capacity in the same operation; reject invalid evidence and keep capacity held |
| Evaluate | `pkg/evaluate` | Record audit events and aggregate metrics | Keep the event |

Feasibility does not check freshness; the gate owns the age check. A score
cannot rescue a card that fails the gate or a hard constraint.

## Control flow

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

The order matters. A declared pre-check may skip a card before the gate; it
never replaces the gate. The gate runs before feasibility, and feasibility runs
before scoring. Reclaim applies to pending leases; an active lease ends only
through an evidence-gated terminal transition.

The reference simulator in `pkg/scenarios/scenarios.go` wires the directory,
gate, scorer, executor, lease manager, and recorder for the scenarios it
exercises.

## Core packages

| Layer | Packages | Role |
|---|---|---|
| Domain and wire types | `pkg/model`, `api/protocol` | Card, pod, lease, decision, event, and interface types; HTTP wire types |
| State and telemetry | `pkg/directory`, `pkg/telemetry`, `pkg/config` | Card snapshots, telemetry ingestion and projection, configuration validation |
| Admission decision | `pkg/reconcile`, `pkg/feasibility`, `pkg/scoring` | Measured gate, declared hard constraints, bounded scoring |
| Occupancy | `pkg/execute`, `pkg/lease`, `pkg/leaseagent` | Bind/reserve/activate/complete/reclaim, journal, restore, effective-card overlay |
| Services and entry points | `pkg/admission`, `pkg/extender`, `internal/cli` | Single-writer admission API, kube-scheduler extender, CLI and `serve` |
| Reference evidence | `pkg/evaluate`, `pkg/scenarios` | Audit events, metrics, deterministic scenarios |
| Supporting active packages | `pkg/audit`, `pkg/catalog`, `pkg/capacityledger`, `pkg/regionalplan`, `pkg/roleplacement`, `pkg/metrics`, `pkg/strictjson`, `pkg/filelock`, `pkg/fsutil`, `pkg/admission/client` | Capacity audit, deterministic catalog reconciliation, capacity/quota ledger, regional plan delivery, prefill/decode role-placement cores, metrics, strict JSON, locks, atomic-write helpers, admission client |

The authoritative active package list, including the active experiments and
contract tests, is `hack/active-packages.txt`. `hack/verify-active.sh` runs
formatting, vet, build, and race tests for those packages.

## State and durability

| State | Owner | Lifetime | Notes |
|---|---|---|---|
| Cards | `directory.Directory` | Process | Declared and measured counters, guarded by a read-write lock |
| Snapshot | Caller | One decision | A copy; later directory changes do not mutate it |
| Leases | `lease.Manager` or journaled store | Process or single host | In-memory by default; the opt-in single-writer journal persists leases. Active leases carry an optional activation timestamp so post-sample PreBind activation remains in capacity overlays |
| Events and metrics | `evaluate.Recorder` | Process | In-memory slices and counters, guarded by a mutex |

Without the lease journal, a restart loses leases; per-request metrics reset.
The journal serializes same-host shared-journal writers with an advisory lock
and revision guard.

`gpu-reconcile-scheduler serve` exposes a single-writer admission API with
trusted snapshots, named callers, `request_id` idempotency, persisted lease
lifecycle, reclaim/retention, an optional fsynced audit log, and Prometheus
metrics. Active leases require Pod-gone and device-release evidence before
terminalization and are never timer-reclaimed. This is not a multi-host leader
election or distributed coordination mechanism; see
[persistence and HA](persistence-ha.md).

## Surface status

| Surface | State | Notes |
|---|---|---|
| Reference core and simulator | Stable | Seven interfaces; deterministic scenarios |
| Admission service | Beta | Single-writer journal-backed HTTP API; no HA or device enforcement |
| Standard kube-scheduler extender | Beta | Gate and score; opt-in ADR 0027/0028/0029 closed-loop path; no device enforcement |
| Helm `activeLoop` | Active installer | Digest-pinned single-node deployment for the opt-in closed loop |
| Multi-card DRA experiment | Default-off experimental | One node with multiple cards, one card per Pod, one live lease per card, exact DRA claims; deterministic model and synthetic kind spike only; no real multi-card, NVIDIA DRA, or claim-grade claim |
| Read-only admission panel | Default-off experimental | `panel` subcommand and optional chart component; GET-only overview, leases, cards, components, and events; local loopback demo only; see [Read-only panel](../operations/panel.md) |
| Operator console | Frozen legacy | Legacy extender mode only; not part of Helm `activeLoop`; see [Operator console](../operations/control-panel.md) |
| Legacy adapter, reservation controller, DRA driver, partition planner, Kustomize | Frozen historical | Outside the active claim; see [Project scope](../scope.md) and [Repository layout](repository-layout.md) |
| Policy libraries (`pkg/ledger`, `pkg/topology`, `pkg/trust`, CUSUM, gang, preemption) | Frozen historical or opt-in | Not wired into the default active path |

## Evidence boundary

| Boundary | Status | Where |
|---|---|---|
| Contract C1–C3 | Proof sketches plus deterministic package tests and the bounded active-contract model | [Formal contract](formal-contract.md), [`experiments/active-contract-model`](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/main/experiments/active-contract-model/README.md) |
| Single-node collect run | First run recorded; negative platform results on the tested hosts | [RESULTS](../../experiments/single-node/RESULTS.md) |
| Claim-grade single-node cluster phase | Pre-registered, owner-gated, unrun | [Single-node protocol](../../experiments/single-node/README.md) |
| Active-loop synthetic and kind smoke | Functional wiring and accounting only; not claim-grade | [Synthetic experiment](../../experiments/active-loop/README.md), [kind smoke](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/main/test/e2e/active-loop/README.md) |
| Multi-card model and DRA spike | Deterministic model and synthetic devices only; `claim_grade=false` | [Model experiment](../../experiments/active-multicard/README.md), [synthetic spike](../../evidence/multicard-dra-spike.md) |
| Platform-limited WSL2 run | Functional validation only; `claim_grade=false` | [Platform-limited run](../../experiments/single-node/platform-limited/README.md) |
| GitHub release packaging and publication | Active owner-gated engineering work; v0.0.8 record | [v0.0.8 release record](../operations/releases/v0.0.8.md) |

The repository does not claim machine-checked proofs, first identification of
the gap, or real-cluster, GPU, MIG, or HA results. Related work and positioning
are in [related-work.md](../comparisons/related-work.md) and
[ADR 0019](../adr/0019-formal-contract-positioning-and-evidence-scope.md).

## Frozen links

- [Frozen historical contract extensions](formal-contract-frozen.md)
- [Frozen historical mathematical models](math-model-frozen.md)
- [Project scope: frozen areas](../scope.md#frozen-areas)
- [Design review](design-review.md), [Assessment: December 2026](assessment-2026-12.md), and [Requirements traceability](requirements-traceability.md) are historical records, not current status.
