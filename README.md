# gpu-reconcile-scheduler

> Reconcile the books before scheduling.

[![ci](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/actions/workflows/ci.yml)
[![go](https://img.shields.io/badge/go-1.27.5-00ADD8)](https://go.dev)
[![license](https://img.shields.io/badge/license-Apache--2.0-blue)](LICENSE)
[![status](https://img.shields.io/badge/status-research%20prototype-orange)](#status)

[中文](README.zh-CN.md)

## Five-minute path

Read the problem and contract in [Current scope](#current-scope) and the
[formal contract](docs/architecture/formal-contract.md). Then follow the
[contributions and evidence map](docs/architecture/contributions-and-evidence.md)
for the six mechanisms, invariants, and pinned evidence. The
[artifact evaluation guide](docs/artifact-evaluation.md) lists the exact
`make verify`, demo, QR decode, and cross-process commands with expected
results. Local alert and panel boundaries are in [alerts](docs/operations/alerts.md)
and [open boundaries](docs/architecture/open-boundaries.md).

## Current scope

The active claim is a binding-time measured gate plus an evidence-gated terminal lease on one node with one GPU. The contract is C1-C3 in the [formal contract](docs/architecture/formal-contract.md). [Project scope](docs/scope.md) and its [evidence matrix](docs/scope.md#evidence-boundary) define the validation surface and the evidence classes. Policy, reservation, production control-plane, and production DRA/MIG areas are frozen history; the default-off ADR 0031/0032 synthetic experiments and deterministic core libraries remain active engineering scope.

| Area | Current state | Evidence and boundary |
|---|---|---|
| Active gate and terminal lease | The active `extender` rejects a disabled gate and a non-positive max age. The active `serve` path requires fresh telemetry and named callers, and terminalizes an active lease only after Pod-gone plus device-release evidence. | C1-C3 in the [formal contract](docs/architecture/formal-contract.md); required CI tests |
| Active single-node closed loop | Opt-in ADR 0027 and ADR 0028 mode: read-only `/status` and `/live-leases`, live-lease overlay with `-require-lease`, a lease-gate controller with webhook, and an independent `evidence_observer` role. | Deterministic synthetic experiment and kind functional smoke; wiring only, not claim-grade OOM evidence |
| Multi-card DRA experiment | Default-off ADR 0031 path for one node with multiple cards, one card per Pod, one live lease per card, exact DRA claims, and arbitrary Pod webhook/gate enrollment. Deterministic model, synthetic kind spike, and local multi-card API/UI demo only. | [Multi-card flow](docs/architecture/multicard-flow.md), [ADR 0031](docs/adr/0031-multicard-dra-claim-and-lease.md), [model experiment](experiments/active-multicard/README.md), [DRA spike](evidence/multicard-dra-spike.md); not real multi-card, NVIDIA DRA, or claim-grade |
| Multi-node and multi-zone experiment | Default-off ADR 0032 extension within one cluster: shared per-node telemetry directory, optional zone-constrained selection, node-independent gate reconciliation, and directory-backed observer evidence. | [Multi-node flow](docs/architecture/multinode-flow.md), [ADR 0032](docs/adr/0032-multinode-multizone-active-loop.md), two-node synthetic kind run `test/e2e/multinode/run.sh`; not real multi-node GPU, NVIDIA DRA, HA, multi-cluster, or claim-grade |
| Capacity and quota ledger core | Deterministic ADR 0033 core library for double-entry capacity/quota accounting, idempotency, epoch and plan fencing, borrow/transfer, compensation, and regional reconciliation differences. | [Ledger model](docs/architecture/capacity-ledger.md), [ADR 0033](docs/adr/0033-capacity-quota-ledger-and-regional-reconciliation.md); deterministic in-memory library only, no deployed global ledger or multi-cluster claim |
| Prefill/decode role placement model | Deterministic ADR 0034 core library for paired prefill/decode gang placement, KV topology constraints, group failure states, evidence-gated release, and compensation policy. | [Role placement](docs/architecture/role-placement.md), [ADR 0034](docs/adr/0034-role-group-placement-and-lifecycle.md); deterministic library only, no inference runtime, KV router, or performance claim |
| Regional plan delivery model | Deterministic ADR 0035 core library for fenced plan delivery to region-local lease authorities, duplicate/lost-result replay, partition compensation, and reconciliation convergence. | [Regional planning](docs/architecture/regional-planning.md), [ADR 0035](docs/adr/0035-regional-plan-delivery-and-convergence.md); in-memory model only, no deployed controller, transport, storage, or multi-cluster claim |
| Virtual catalog reconciliation core | Deterministic ADR 0036 model merging declared/measured card views with epoch ordering, staleness, identity/ownership conflicts, available capacity, gap, and live-lease differences; ADR 0037 adds read-only admission `GET /catalog` and panel `/catalog` projection. | [Catalog reconciliation](docs/architecture/catalog-reconciliation.md), [ADR 0036](docs/adr/0036-virtual-catalog-reconciliation.md), [ADR 0037](docs/adr/0037-read-only-catalog-projection.md); read-only projection only, no telemetry reader or admission decision change |
| Local operations panel | Default-off `panel` subcommand and optional chart component with server-side `read_only` token; GET pages/APIs show overview, leases, cards, filterable catalog reconciliation, nodes/zones topology, components, audit events, and Operations (API audit plus bounded CLI logs), with optional local Basic RBAC (`viewer`/`operator`/`admin`) visibility. ADR 0041 adds one narrow authenticated alert-confirmation POST (`/alerts/confirm`) with role/CSRF/origin checks, target/template preview, explicit confirmation, idempotent dry-run outbox flush, and audit; ADR 0042 adds optional separate access audit, sender-local window/concurrency rate limits, and bounded alert cooldown/silence policy; no GPU/lease/config writes, no live Feishu delivery, and no cluster owner validation. | [Local panel](docs/operations/panel.md), [ADR 0039](docs/adr/0039-read-only-operations-console-and-local-rbac.md), [ADR 0041](docs/adr/0041-panel-alert-confirmation-endpoint.md), [alert templates](docs/operations/alerts.md); legacy `extender` console stays frozen and separate |
| Lease lifecycle deterministic experiment | Fixed-hash `active-lifecycle` matrix covers the five lease states, evidence gate, replay/restart/compaction, concurrent terminal completion, multi-card/node/zone occupancy, DRA claim failure rollback, role-group hold/compensate, and ledger settle/release/compensate conservation (`claim_grade=false`). | [Lifecycle experiment](experiments/active-lifecycle/README.md), [requirements traceability](docs/architecture/requirements-traceability.md) |
| Deterministic optimization experiment | Fixed-hash `active-optimization` compares naive scans with indexed lookup structures for catalog duplicate identities, operation filtering, and ledger idempotency using counted work units, production-result equivalence, property tests, and optional local benchmarks (`claim_grade=false`). | [Optimization experiment](experiments/active-optimization/README.md), [requirements traceability](docs/architecture/requirements-traceability.md) |
| Packaged active loop and release | Helm `activeLoop` is the supported installer. `v0.0.8` was published on 2026-12-30 with five GHCR images: four active-loop images and frozen compatibility `dra-driver`. `VERSION` is `0.0.9` (unpublished candidate); publication requires owner approval. | [Install](docs/getting-started/install.md#active-loop-profile-activeloop), [v0.0.8 release record](docs/operations/releases/v0.0.8.md), [v0.0.9 draft](docs/operations/releases/v0.0.9.md), [ADR 0029](docs/adr/0029-deployable-active-loop.md), [ADR 0030](docs/adr/0030-release-assurance-and-active-loop-hardening.md) |
| Claim-grade single-node evidence | Not yet shown. The first collect run on Windows/WDDM and the page-touch probes on Windows/WDDM and WSL2 were negative platform results. The native Linux phases are owner-gated and unrun. | [Single-node results](experiments/single-node/RESULTS.md); [evidence matrix](docs/scope.md#evidence-boundary) |
| Platform-limited functional run | A WSL2 lease-only run passed with `claim_grade=false`; its raw preflight and k3s smoke logs were not archived, so those stages are not independently auditable. | [Platform-limited archive](experiments/single-node/platform-limited/README.md) |
| Required CI | Runs active package tests, active loopback smoke, single-node protocol and runner tests, observability and dashboard checks, provenance locks, nested module tests, chart and image checks, and repository guards. | [Project scope](docs/scope.md); non-required historical checks reproduce frozen experiments |
| Frozen areas | Policy experiments, reservation and batch paths, the operator console, production DRA/MIG, production multi-node/multi-cluster, HA, and Kustomize are outside active claims and required CI; default-off ADR 0031/0032 synthetic experiments remain active engineering. | [Frozen areas](docs/scope.md#frozen-areas) and [History](#history) |

Toolchain: the root module declares Go 1.24; the nested `plugins/kube-scheduler`, `plugins/dra-driver`, and `backends/etcd` modules declare Go 1.26; required CI and container images use Go 1.27.5. The Go badge shows the tested CI toolchain, not the module minimum.

Kubernetes schedules a GPU from a declared request. The card may already hold memory and compute that the request never sees. A pod that passes the declared check can still fail at startup; a sensitive job can land beside a noisy neighbor; capacity can sit in an occupancy record with no terminal state.

This repository makes a binding-time contract operational: verify the declared request against measured state before the bind, and give every occupancy an immutable allocation identity with an evidence-gated terminal lease. The frozen historical archive also contains a cumulative fairness ledger whose wiring experiment is a documented negative result; it is not part of the active path or a claimed fairness improvement.

![The scheduling loop](docs/assets/loop.svg)

## The failure, in one card

A 24 GiB card advertises 20 GiB free. A side process holds 9 GiB outside Kubernetes, so the device reports 11 GiB. A 12 GiB pod passes the declared check. Without a gate, the scheduler binds it and the container dies at startup.

![One card, two views](docs/assets/gap.svg)

With the gate:

```text
measured 11 GiB − margin 0.5 GiB = 10.5 GiB < request 12 GiB  → reject
```

The pod waits. When the holder releases, the same pod is admitted. The rest of the loop exists to make that decision consistent, auditable, and recoverable.

## What the loop does

| Mechanism | Rule | Code |
|---|---|---|
| Measured gate before bind | Reject a card when the measured sample is missing, stale, or in the future, or when measured free memory minus the margin is below the request. The active `extender` rejects a disabled gate and a non-positive max age. | `pkg/reconcile`, `pkg/feasibility` |
| Evidence-gated terminal lease | Every bind opens a lease with immutable allocation, claim, and Pod identity and a terminal state. The active path releases an active lease only after Pod-gone and device-release evidence, returns capacity once, and never timer-reclaims an active lease. | `pkg/lease`, `pkg/execute`, `pkg/admission` |
| Cumulative fairness ledger (frozen historical) | Allocate from cumulative usage rather than one instant's share; library and experiment only, with a negative wiring result. | `pkg/ledger` |

A hard constraint is checked before a score is used. A missing, stale, or future measured sample is rejected, not guessed; the scorer and feasibility hard constraints have regression tests.

An active `extender` rejects `-reconcile-enabled=false` and `-max-age <= 0`. The active `serve` entry requires fresh telemetry and Pod-gone plus device-release evidence before an active lease terminalizes; it returns capacity once and never timer-reclaims an active lease.

The opt-in single-node closed loop in [ADR 0027](docs/adr/0027-active-single-node-closed-loop.md) and [ADR 0028](docs/adr/0028-closed-loop-evidence-and-recovery.md) adds a read-only lease reader, live-lease overlay with `-require-lease`, a scheduling-gate controller, and an independent observer with a separate `evidence_observer` credential. ADR 0028 adds ordered terminal evidence, observer recovery, uniform strict paths, and gate-controller preconditions.

[ADR 0029](docs/adr/0029-deployable-active-loop.md) makes the loop deployable. Helm `activeLoop` is the supported installer for digest-pinned images, the persistent-journal admission service, the strict lease-aware extender, the webhook-enrolled lease-gate controller, the independent observer, and the shared-snapshot collector; see [install on Kubernetes](docs/getting-started/install.md#active-loop-profile-activeloop).

A deterministic synthetic functional experiment is in [experiments/active-loop](experiments/active-loop/README.md), and a kind functional smoke is in `test/e2e/active-loop/README.md`; neither is OOM or claim-grade evidence. The native closed-loop deployment phase is pre-registered in [experiments/single-node/README.md](experiments/single-node/README.md), but it is owner-gated and unrun.

The default-off multi-card DRA experiment in [ADR 0031](docs/adr/0031-multicard-dra-claim-and-lease.md) and the [multi-card flow](docs/architecture/multicard-flow.md) targets one node with multiple cards, one card per Pod, one live lease per card, exact claim binding, and arbitrary Pod webhook/gate enrollment. [ADR 0032](docs/adr/0032-multinode-multizone-active-loop.md) and the [multi-node flow](docs/architecture/multinode-flow.md) extend it, default off, to one cluster with multiple nodes and availability zones. DRA (`resource.k8s.io/v1`) is a prerequisite for card-level enforcement. The deterministic [model experiment](experiments/active-multicard/README.md), [synthetic kind spike](evidence/multicard-dra-spike.md), two-node synthetic run, and local loopback [operations panel](docs/operations/panel.md) demo do not validate real multi-card or multi-node hardware, NVIDIA DRA, cluster deployment, or claim-grade behavior.

The single-writer `serve` admission service persists journaled leases. It rejects invalid scheduled windows before lease state or journal revision changes, reports an idempotent create replay that resolves to a terminal lease distinctly, and preserves `pod_bound_millis` in lease status views so bound-pending timeouts use the bind time. The default extender does not create leases or consume the ledger. The reference simulator and exporter still own the frozen historical lease, reclaim, and ledger demonstrations.

### Frozen historical integrations

The local `flow` command, reservation controller, DRA driver, observability records, and operator console are retained as pre-v0.0.8 history. They are outside the active scope and required CI claims. The operator console is frozen legacy `extender`-mode tooling; Helm `activeLoop` rejects `admin.enabled`, so active deployments use Prometheus/Grafana, `/readyz`, `/metrics`, and CLI read-only diagnostics instead.

| Frozen area | Historical record |
|---|---|
| Local full-flow closure | [End-to-end flow audit](docs/architecture/end-to-end-flow.md), [ADR 0012](docs/adr/0012-end-to-end-closure.md), [evidence/full-flow-local.md](evidence/full-flow-local.md) |
| Reservation controller | [reservation-controller-local.md](evidence/reservation-controller-local.md), [reservation-runtime-local.md](evidence/reservation-runtime-local.md), [ADR 0017](docs/adr/0017-allocation-identity-runtime-controller-and-occupancy.md) through [ADR 0026](docs/adr/0026-delete-uid-preconditions-and-reset-fault-matrix.md) |
| Device provider and DRA preparation | `pkg/deviceprovider` is an offline provider-neutral inventory contract and parser with synthetic profile and CDI fixture validation; not NVML, NVIDIA DRA, or a real CDI runtime. |
| Release and gap records | [v0.0.8 release record](docs/operations/releases/v0.0.8.md), [gap register](docs/operations/gap-register.md), [assessment](docs/architecture/assessment-2026-12.md) |

Older status tables and the full frozen integration narrative moved to the [requirements traceability archive](docs/architecture/requirements-traceability-archive.md) and remain in git history.

## Deterministic simulator check in 60 seconds

```bash
git clone https://github.com/xingchenmengguichu/gpu-reconcile-scheduler.git
cd gpu-reconcile-scheduler
make demo
```

The demo runs five deterministic synthetic scenarios and a hardware-anchor arithmetic replay. It needs no GPU and no cluster and is not a real-cluster or production measurement. The table translates the simulator output into the question each scenario checks:

| Question | Baseline | With the loop | What the change means |
|---|---|---|---|
| How many pods start on the first pass? | 4 of 8 | 0 of 8 | Same 4 cards, 8 pods, release point, and retry budget. The stock path binds on the declared view; the gate defers every bind until the holder releases. |
| How many pods fail the measured startup check? | 4 | 0 | The stock path binds four pods that cannot start; the gate avoids those failures. Both paths eventually start 8 of 8, so the gain is fewer failed starts, not more eventual placement. |
| How many sensitive pods are isolated on a quiet card? | 0 of 8 pods | 8 of 8 pods | The stock path mixes sensitive and noisy pods; the score moves sensitive pods to the quiet card. |
| Historical timer reclaim: how much capacity came back? | lease stays active | 2 GiB returned | Retained frozen legacy scenario: one 2 GiB lease is idle for 10 seconds and the legacy timer path expires it. This is not active lease semantics; the active path requires Pod-gone and device-release evidence and never timer-reclaims an active lease. |
| How far from the target share? | 8.33 pp | 1.67 pp | Frozen historical count-only demo over a fixed 12-round trace (not a duration-aware or active-path fairness claim; the `ledger-wiring` experiment is a documented negative result). Lower is better. |

On the same simulated cards, the gate removes four avoidable startup failures and isolates all eight sensitive pods. The 2 GiB timer-reclaim row and the count-only ledger row are retained frozen historical demonstrations, not active lease or fairness claims. Eventual placement is 8 of 8 in both paths; the gate trades a wait for zero failed starts.

The pre-registered `ledger-wiring` experiment found the weighted ledger worse than FIFO on its active-occupancy metric. Every scenario line is printed by the demo. The reclaim row reproduces the frozen legacy timer path; the active contract does not timer-reclaim active leases.

<details>
<summary>Raw demo output (excerpt)</summary>

```text
scenario=reconcile-gate stock_started=8/8 stock_startup_failures=4 gate_started=8/8 gate_startup_failures=0
scenario=interference stock_sensitive=0/8 aware_sensitive=8/8
scenario=reclaim active_before=1 reclaimed=1 free_mib=6144->8192
scenario=ledger instantaneous=8.33pp cumulative=1.67pp
scenario=real-gap H=0..6144 gap=1088+H spearman=1.0
scenario=dense pods=5000 cards=80 declared_started=5000 declared_startup_failures=8690 gate_started=5000 gate_startup_failures=0 scored_started=5000 scored_startup_failures=0
```

</details>

The `real-gap` scenario also prints one line per hidden hold, from `H=0MiB gap=1088MiB` to `H=6144MiB gap=7232MiB`.

| Scenario | Setup | What it isolates |
|---|---|---|
| `reconcile` | 4 cards, 8 pods of 3.7 GiB; declared 8 GiB, measured 4 GiB; margin 0.5 GiB | Active reference simulation of the admission timing and startup-failure count; output label `reconcile-gate` |
| `interference` | 2 cards, 16 pods, half sensitive | Frozen historical neighbor-choice demonstration |
| `reclaim` | One 2 GiB lease, idle for 10 s | Frozen legacy timer reclaim; not active lease semantics |
| `ledger` | 3 tenants, 12 rounds, target 50/30/20 | Frozen historical count-only fairness demonstration |
| `dense` | 5,000 pods, 80 small cards, 512 MiB hidden hold | Frozen historical dense admission and packing demonstration |
| `real-gap` | `1088 + H` MiB replay | The declared-versus-measured gap arithmetic |

Three additional capability demos are not part of `make demo`: `sim -scenario preempt` prints a victim plan, `sim -scenario gang` prints an all-or-none placement result, and `sim -scenario trace` replays a 1,000-pod deterministic trace.

The baseline and with-loop columns in each row use the same cards, pods, release point, and retry budget; only the admission rule or the score changes. The gain comes from the decision, not from more hardware.

### What the demo does not show

The demo uses small deterministic inputs. It does not reproduce the larger controlled matrix from an earlier research archive, and those historical numbers are not evidence produced by this repository.

Each evidence page states the setup, the result, and the boundary. Read [evidence/README.md](evidence/README.md) before repeating a number.

## What the contribution is — and what is not new

Nearest work already recognizes adjacent problems: No Capacity Resurrection (arXiv:2612.26410) defines allocation non-reinterpretation and information-loss monotonicity for Kubernetes DRA, while duration-aware GPU-time accounting and learning-augmented Kueue admission are active directions. This repository does not claim to be first to identify a declared-measured or accounting gap, and it does not claim a new scheduling algorithm or upstream win. See [related work and contract comparison](docs/comparisons/related-work.md) and the [formal contract](docs/architecture/formal-contract.md).

1. **Binding-time measured gate, not a metric.** A card is rejected before bind when the measured sample is missing, stale, or in the future, or when measured free memory minus the margin is below the request. A score cannot override the hard constraint. The active `extender` path rejects a disabled gate and a non-positive max age; the active gate reads the measured channel and feasibility checks the declared channel. When no allocator declared view is configured the gap is structurally zero. Declared-freshness and cross-channel trust checks are frozen historical extensions. (`pkg/reconcile`, `pkg/feasibility`, `pkg/extender`, `pkg/admission`)
2. **Occupancy is an evidence-gated terminal contract.** Every bind or reservation creates a five-state lease with immutable allocation, claim, and Pod identity. On the active path an active lease ends only after Pod-gone and device-release evidence, capacity is returned exactly once, terminal states are absorbing, and active leases are never timer-reclaimed. The active `serve` path enforces terminal evidence; legacy compatibility entry points are frozen historical records. Reservation windows, hold-safe planning, strict hard end, two-phase preemption, exact-device DRA, and quarantine remain frozen historical extensions. (`pkg/lease`, `pkg/execute`, `pkg/admission`)
3. **A reproducible active evidence boundary.** The active contribution is the conjunction of the gate and the evidence-gated occupancy contract in one reference implementation, with proof sketches and explicit proof and real-environment boundaries. It is not a theorem-proved system, production scheduler, DRA or MIG system, HA deployment, or fleet measurement. The canonical evidence classes are in the [scope matrix](docs/scope.md#evidence-boundary): deterministic core and model checks, the deterministic synthetic active loop, kind functional wiring, WSL2 platform-limited checks (`claim_grade=false`), and native Linux owner-gated evidence.

The active empirical evidence is the preregistered single-node protocol and its registered native Linux runs; see [single-node results](experiments/single-node/RESULTS.md) and the [formal contract](docs/architecture/formal-contract.md). The deterministic active-loop experiment and kind smoke validate wiring only. The first collect run found no actual allocation failures on WDDM, so the gate's effect there remains a negative platform result. Later page-touch probes on Windows/WDDM and WSL2 still overcommitted and failed platform validity, so the claim-grade failure experiment requires a native Linux single-GPU host; the cluster phase and the native closed-loop deployment phase remain unrun.

Frozen historical evidence pages and bounded models remain available as records, not active claims or required CI scope: [contract-model.md](evidence/contract-model.md), [contract-model-v2.md](evidence/contract-model-v2.md), [gap-sweep.md](evidence/gap-sweep.md), [recovery-comparison.md](evidence/recovery-comparison.md), [gate-sensitivity.md](evidence/gate-sensitivity.md), [reservation-ablation.md](evidence/reservation-ablation.md), [binding-freshness.md](evidence/binding-freshness.md), [lifecycle-evidence.md](evidence/lifecycle-evidence.md), [hold-safe.md](evidence/hold-safe.md), [deadline-queue.md](evidence/deadline-queue.md), [telemetry-queue.md](evidence/telemetry-queue.md), [duration-fairness.md](evidence/duration-fairness.md), [integrated-stress.md](evidence/integrated-stress.md), [contract-model-v3.md](evidence/contract-model-v3.md), [lease-identity.md](evidence/lease-identity.md), [slice-accounting.md](evidence/slice-accounting.md), [strict-hard-end.md](evidence/strict-hard-end.md), and [controller-progress.md](evidence/controller-progress.md).

The core vocabulary follows Kubernetes scheduling. The HTTP decision service exposes two surfaces: a card-based protocol for a controller that already knows the cards, and the standard kube-scheduler extender protocol under `/extender` for an upstream scheduler. The frozen historical tagged framework adapter implements PreFilter, Filter, Score, Reserve, PreBind, Unreserve, and Bind over an injected CardSource; it has no real kube-scheduler cluster run or device enforcement. The extender does not choose or attach a device.

The seven-stage split is this project's structure; the contribution is the formalized gate and evidence-gated occupancy contract with an honest single-node evidence boundary, not a new scheduling algorithm.

## Status

| Component | Current state |
|---|---|
| Reference core and simulator | Stable; deterministic; no cluster required |
| HTTP decision service and extender | Beta; card protocol and `/extender/{filter,prioritize,preempt}`; the active path requires the gate |
| Admission service (`serve`) | Beta; single-writer journal API, strict telemetry, named callers, and evidence-gated active lease terminalization |
| Active single-node closed loop | Opt-in; Helm `activeLoop` is supported; kind functional wiring passed; native Linux deployment phase is owner-gated and unrun |
| Telemetry collector | Beta; nvidia-smi CSV and bounded Prometheus/DCGM pull; v0.0.8 image published on `ghcr.io` |
| Release and images | `VERSION` is `0.0.9` (unpublished release candidate); v0.0.8 GitHub Release and five GHCR images published on 2026-12-30; 0.0.9 tag, release, and image publication require owner approval |
| Operator console, reservation controller, DRA driver, partition planner, and policy libraries | Frozen historical or opt-in library surfaces; not active claims |
| Real GPU cluster and claim-grade startup failure | Unrun; the single-node collect run is a negative platform result; a native Linux host is required |

Historical status records from 2026-12-17 and 2026-12-21 are preserved in the [requirements traceability archive](docs/architecture/requirements-traceability-archive.md) and [ROADMAP.md](ROADMAP.md). Current status is this table, [Project scope](docs/scope.md), and [requirements traceability](docs/architecture/requirements-traceability.md).

## History

- [Current requirements traceability](docs/architecture/requirements-traceability.md) and [archive](docs/architecture/requirements-traceability-archive.md)
- [Historical roadmap](ROADMAP.md)
- [Gap register](docs/operations/gap-register.md) and [assessment](docs/architecture/assessment-2026-12.md)
- [v0.0.8 release record](docs/operations/releases/v0.0.8.md)
- [Evidence index](evidence/README.md) and [changelog](CHANGELOG.md)

## Why not X

| Project | What it does | What this project adds | What we do not claim |
|---|---|---|---|
| Volcano | batch pipeline, gang, queue, vGPU memory ratio | pre-bind reconciliation, measured interference, evidence-gated lease terminal release | no same-workload win over Volcano |
| Kueue | quota admission, cohort borrowing | device-level feasibility and reconciliation under the quota layer | does not replace Kueue |
| KAI | fractional GPU, consolidation | reconciliation-first admission and terminal occupancy | no better consolidation claim |
| HAMi | extender, per-pod device memory and core ratios | declared-vs-measured gap, stale telemetry, terminal leases | no HAMi compatibility or win claim |

## Repository map

| Path | What it is |
|---|---|
| `cmd/gpu-reconcile-scheduler` | The only command entry point |
| `pkg/` | Importable library packages; each subdirectory is one Go package |
| `internal/` | Private CLI, MCP, and generated version code |
| `api/` | HTTP wire types |
| `plugins/` | Adapter artifacts: the DRA driver, the partition planner, and the kube-scheduler adapter |
| `deploy/`, `test/`, `hack/` | Deployment assets, tests, and verification scripts |
| `docs/`, `evidence/` | Documentation site and one page per public claim |

`pkg/` is the public library surface, not an application layer. The package table, stability notes, and the rules for adding code are in [Repository layout](docs/architecture/repository-layout.md).

## Documentation

- [Quickstart](docs/getting-started/quickstart.md)
- [Repository layout](docs/architecture/repository-layout.md)
- [First principles](docs/architecture/first-principles.md)
- [Interfaces](docs/interfaces/README.md)
- [Evidence](evidence/README.md)
- [Design review](docs/architecture/design-review.md)
- [Design and evidence overview](docs/architecture/design-implementation-and-evidence.md)
- [Thesis completeness and interrogation](docs/architecture/thesis-completeness-and-interrogation-2026-12.md)
- [Requirements traceability](docs/architecture/requirements-traceability.md)
- [Contribution and closure](docs/architecture/contribution-and-closure.md)
- [Assessment](docs/architecture/assessment-2026-12.md) · [Gap register](docs/operations/gap-register.md)
- [Comparisons](docs/comparisons/upstream.md)
- [Operations](docs/operations/README.md)
- [Local testing](docs/operations/local-testing.md)
- [Observability stack](docs/operations/observability.md)
- [Alerting](docs/operations/alerting.md) · [Runbook](docs/operations/runbook.md)
- [Operator console](docs/operations/control-panel.md)
- [CLI](docs/integrations/cli.md) · [MCP](docs/integrations/mcp.md)
- [Branch protection](docs/operations/branch-protection.md)
- [Metrics](docs/operations/metrics.md) · [Dashboards](deploy/dashboards/README.md)
- [Security](docs/security/threat-model.md)
- [Contributing](CONTRIBUTING.md) · [Review guide](docs/contributing/review.md)

## Contributing

Read [CONTRIBUTING.md](CONTRIBUTING.md), the [review guide](docs/contributing/review.md), and [AGENTS.md](AGENTS.md). The short version: small PRs, a test with every behavior change, conventional commits, DCO sign-off, and no opaque identifiers.

## License

Apache-2.0. See [LICENSE](LICENSE) and [NOTICE](NOTICE).
