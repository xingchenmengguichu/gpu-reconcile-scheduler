# gpu-reconcile-scheduler

> Reconcile the books before scheduling.

[![ci](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/actions/workflows/ci.yml)
[![go](https://img.shields.io/badge/go-1.24%2B-00ADD8)](https://go.dev)
[![license](https://img.shields.io/badge/license-Apache--2.0-blue)](LICENSE)
[![status](https://img.shields.io/badge/status-research%20prototype-orange)](#status)

[中文](README.zh-CN.md)

> **Active scope (2026-12-30):** the thesis core is the binding-time measured
> gate plus the evidence-gated terminal lease, scoped to one node with one
> GPU. The active CLI paths enforce fresh measured telemetry and release an
> active lease only after Pod-gone and device-release evidence; active leases
> are never timer-reclaimed. The policy, reservation, control-plane, and DRA
> areas described later in this file are frozen historical records and are not
> active claims. The contract is C1-C3 in
> [the formal contract](docs/architecture/formal-contract.md); see
> [Project scope](docs/scope.md) and its
> [evidence matrix](docs/scope.md#evidence-boundary). The deterministic
> synthetic active-loop experiment and the kind closed-loop smoke validate
> functional wiring only. The claim-grade single-node failure experiment has
> not run: the first collect on Windows/WDDM and the page-touch canaries on
> Windows/WDDM and WSL2 were negative platform results, so prevention of a real
> out-of-memory failure remains unshown. A platform-limited WSL2 functional run
> of the k3s smoke and lease-only flow passed under
> `experiments/single-node/platform-limited/` (`claim_grade=false`; its raw
> preflight and k3s smoke logs were not archived, so those stages are not
> independently auditable) and is not OOM evidence. The native closed-loop
> deployment phase is pre-registered but owner-gated and unrun. ADR 0029 makes
> active-loop image build, Helm `activeLoop` packaging/deployment, and packaged
> build/Helm/kind verification active engineering scope with digest-pinned
> images. ADR 0030 makes GitHub release packaging, signing, and publication
> active owner-gated engineering work with a five-image release matrix
> (`extender`, `lease-controller`, `lease-gate-controller`, `collector`, and
> frozen compatibility `dra-driver`; `activeLoop` supports the first four).
> Registry publishing is a separate owner-gated workflow, the chart accepts
> digest-pinned references, structural OpenSSF Scorecard limits are recorded
> rather than gamed, and supply-chain certification remains outside scope.
> v0.0.8 was published on 2026-12-30 as a GitHub Release with signed assets and
> provenance, and its five matrix images were promoted to `ghcr.io` by the
> owner-gated workflow; verified digests and remaining boundaries are in the
> [v0.0.8 release record](docs/operations/releases/v0.0.8.md). Kustomize remains
> a legacy admission-only sample, and DRA, MIG, multi-node, and HA remain
> frozen. Later releases require the same owner approval gate.

Kubernetes schedules a GPU from a declared request. The card may already hold memory and compute that the request never sees. A pod that passes the declared check can still fail at startup; a sensitive job can land beside a noisy neighbor; capacity can sit in an occupancy record with no terminal state.

This repository makes a binding-time contract operational: verify the declared request against measured state before the bind (measured gate plus declared feasibility), and give every occupancy an immutable allocation identity with an evidence-gated terminal lease. The frozen historical archive also contains a cumulative fairness ledger whose wiring experiment is a documented negative result; it is not part of the active path or a claimed fairness improvement.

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
| Evidence-gated terminal lease | Every bind opens a lease with immutable allocation/claim/Pod identity and a terminal state. The active path releases an active lease only after Pod-gone and device-release evidence, returns capacity once, and never timer-reclaims an active lease. The active `serve` entry enforces this; compatibility paths remain frozen history | `pkg/lease`, `pkg/execute`, `pkg/admission` |
| Cumulative fairness ledger (frozen historical) | Allocate from cumulative usage rather than one instant's share; library/experiment only, with a negative wiring result | `pkg/ledger` |

A hard constraint is checked before a score is used. A missing, stale, or future measured sample is rejected, not guessed; the scorer and feasibility hard constraints have regression tests.

The standard HTTP extender applies the gate and the score; its active path
rejects `-reconcile-enabled=false` and `-max-age <= 0`. The opt-in single-node
closed loop in [ADR 0027](docs/adr/0027-active-single-node-closed-loop.md) and
[ADR 0028](docs/adr/0028-closed-loop-evidence-and-recovery.md) adds a read-only
lease reader, live-lease overlay with `-require-lease`, a scheduling-gate
controller, and an independent observer with a separate `evidence_observer`
credential; ADR 0028 adds ordered terminal evidence, observer recovery, uniform
strict paths, and gate-controller preconditions. [ADR 0029](docs/adr/0029-deployable-active-loop.md)
makes the loop deployable: Helm `activeLoop` is the supported installer for
digest-pinned images, the persistent-journal admission service, the strict
lease-aware extender, the webhook-enrolled lease-gate controller, the
independent observer, and the shared-snapshot collector; see
[install on Kubernetes](docs/getting-started/install.md#active-loop-profile-activeloop).
A deterministic synthetic functional experiment is in
[experiments/active-loop](experiments/active-loop/README.md), and a kind
functional smoke is in
`test/e2e/active-loop/README.md`; neither is
OOM or claim-grade evidence. The native closed-loop deployment phase is
pre-registered in
[experiments/single-node/README.md](experiments/single-node/README.md) but is
owner-gated and unrun. The single-writer `serve` admission service persists
journaled leases and releases an active lease only with Pod-gone plus
device-release evidence; it does not timer-reclaim active leases. Admission
rejects invalid scheduled windows before lease state or journal revision
changes, reports an idempotent create replay that resolves to a terminal lease
distinctly so a controller can choose a fresh request ID, and preserves
`pod_bound_millis` in lease status views so bound-pending timeouts use the bind
time. The default extender still does not create leases or consume the ledger.
The reference simulator and exporter still own the frozen historical
lease/reclaim/ledger demonstrations.

### Frozen historical integrations

The local `flow` command, reservation controller, DRA driver, and
observability records below are retained as pre-v0.0.8 history. They are
outside the active scope and are not required CI claims.

The operator console (`docs/operations/control-panel.md`) is likewise frozen
legacy `extender`-mode tooling. Helm `activeLoop` rejects `admin.enabled`, so
active-loop deployments use Prometheus/Grafana, `/readyz`, `/metrics`, and CLI
read-only diagnostics instead of this console.

The local `flow` command demonstrates one closure scenario over real packages:
topology-constrained placement, the admission HTTP service, exact-device leases
and DRA allocation, reservation estimates/holds/reminders, lifecycle
heartbeat/completion, local notifications, and the console overview. It uses
synthetic devices, loopback HTTP, a fake clock, and a capture sender; at that
time the deployable runtime still lacked real-cluster/GPU/MIG/HA and
external-email validation. The [end-to-end flow audit](docs/architecture/end-to-end-flow.md)
and [ADR 0012](docs/adr/0012-end-to-end-closure.md) record each link and
remaining boundary; the transcript is in
[evidence/full-flow-local.md](evidence/full-flow-local.md).

The optional single-writer `reservation-controller` (nested module
`plugins/kube-scheduler/cmd/reservation-controller`) extends that local closure
with claim-at-hold/Pod-at-start binding, crash adoption and committed-window
replay, Pod-aware lifecycle and active cancel, live-Pod terminal-lease
fail-closed handling, UID-preconditioned cleanup deletes for Pods/claims (empty
UID fails closed; same-name replacement survives), reset fault-injection
evidence, quarantined device blocking, and the optional Helm
`reservationController` component (explicit input ConfigMap or state-volume
opt-in, fsGroup/non-root, optional TLS, `/readyz`, node-get RBAC,
`allowedPodImages`, NetworkPolicy metrics port, conditional reservation alerts).
`pkg/deviceprovider` is an offline provider-neutral inventory contract/parser
with a strict synthetic profile model (model/MIG geometry, attribute domain,
CDI vendor/class mapping) and synthetic whole-GPU/MIG CDI fixture validation in
the DRA driver tests; it is not NVML, NVIDIA DRA, or a real CDI runtime.
Synthetic/loopback and synthetic single-node kind runs (`50479995937`, final
`50481319134`, and `50708508718`) passed the reservation path; see
[ADR 0017](docs/adr/0017-allocation-identity-runtime-controller-and-occupancy.md),
[ADR 0018](docs/adr/0018-lifecycle-recovery-deploy-hardening-and-provider-prep.md),
[ADR 0022](docs/adr/0022-local-ha-provider-profile-and-experiment-closure.md),
[ADR 0023](docs/adr/0023-contract-refinement-and-atomic-enforcement.md),
[ADR 0024](docs/adr/0024-contract-closure-v5-and-full-chain-evidence.md),
[ADR 0025](docs/adr/0025-closure-alignment-activation-clock-reset-identity-and-two-phase-flow.md),
[ADR 0026](docs/adr/0026-delete-uid-preconditions-and-reset-fault-matrix.md),
[reservation-controller-local.md](evidence/reservation-controller-local.md), and
[reservation-runtime-local.md](evidence/reservation-runtime-local.md). At the
time of that historical wave, G-106 remained `in-progress` and real GPU/MIG,
owner-cluster etcd/HA, external SMTP, registry, and security-certification
evidence remained open. v0.0.8 later published the GitHub Release and registry
images recorded in the [v0.0.8 release record](docs/operations/releases/v0.0.8.md);
those frozen integrations, target-cluster deployment, and security
certification remain outside active claims.

## Deterministic simulator check in 60 seconds

```bash
git clone https://github.com/xingchenmengguichu/gpu-reconcile-scheduler.git
cd gpu-reconcile-scheduler
make demo
```

The demo runs five deterministic synthetic scenarios and a hardware-anchor
arithmetic replay. It needs no GPU and no cluster and is not a real-cluster or
production measurement. The table translates the simulator output into the
question each scenario checks:

| Question | Baseline | With the loop | What the change means |
|---|---|---|---|
| How many pods start on the first pass? | 4 of 8 | 0 of 8 | Same 4 cards, 8 pods, release point, and retry budget. The stock path binds on the declared view; the gate defers every bind until the holder releases. |
| How many pods fail the measured startup check? | 4 | 0 | The stock path binds four pods that cannot start; the gate avoids those failures. Both paths eventually start 8 of 8, so the gain is fewer failed starts, not more eventual placement. |
| How many sensitive pods are isolated on a quiet card? | 0 of 8 pods | 8 of 8 pods | The stock path mixes sensitive and noisy pods; the score moves sensitive pods to the quiet card. |
| Historical timer reclaim: how much capacity came back? | lease stays active | 2 GiB returned | Retained frozen legacy scenario: one 2 GiB lease is idle for 10 seconds and the legacy timer path expires it. This is not active lease semantics; the active path requires Pod-gone and device-release evidence and never timer-reclaims an active lease. |
| How far from the target share? | 8.33 pp | 1.67 pp | Frozen historical count-only demo over a fixed 12-round trace (not a duration-aware or active-path fairness claim; the `ledger-wiring` experiment is a documented negative result). Lower is better. |

On the same simulated cards, the gate removes four avoidable startup failures
and isolates all eight sensitive pods. The 2 GiB timer-reclaim row and the
count-only ledger row are retained frozen historical demonstrations, not
active lease or fairness claims. Eventual placement is 8 of 8 in both paths;
the gate trades a wait for zero failed starts. The scenarios are small; the
direction and the mechanism are the point. The pre-registered `ledger-wiring`
experiment found the weighted ledger worse than FIFO on its active-occupancy
metric.

Every scenario line is printed by the demo. The reclaim row reproduces the
frozen legacy timer path; the active contract does not timer-reclaim active
leases. Percentages and GiB values are arithmetic on the printed lines. The
raw output:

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

The demo uses small deterministic inputs. It does not reproduce the larger
controlled matrix from an earlier research archive, and those historical numbers
are not evidence produced by this repository. Each evidence page states only
what the shipped command prints.

Each evidence page states the setup, the result, and the boundary. Read [evidence/README.md](evidence/README.md) before repeating a number.

## What the contribution is — and what is not new

Nearest work already recognizes adjacent problems: No Capacity Resurrection
(arXiv:2612.26410) defines allocation non-reinterpretation and information-loss
monotonicity for Kubernetes DRA, while duration-aware GPU-time accounting and
learning-augmented Kueue admission are active directions. This repository does
not claim to be first to identify a declared-measured or accounting gap, and it
does not claim a new scheduling algorithm or upstream win. See
[related work and contract comparison](docs/comparisons/related-work.md) and the
[formal contract](docs/architecture/formal-contract.md).

1. **Binding-time measured gate, not a metric.** A card is rejected before
   bind when the measured sample is missing, stale, or in the future, or when
   measured free memory minus the margin is below the request. A score cannot
   override the hard constraint. The active `extender` path rejects a disabled
   gate and a non-positive max age; the active gate reads the measured channel
   and feasibility checks the declared channel. When no allocator declared view
   is configured the gap is structurally zero. Declared-freshness and
   cross-channel trust checks are frozen historical extensions. (`pkg/reconcile`,
   `pkg/feasibility`, `pkg/extender`, `pkg/admission`)
2. **Occupancy is an evidence-gated terminal contract.** Every bind or
   reservation creates a five-state lease with immutable allocation/claim/Pod
   identity. On the active path an active lease ends only after Pod-gone and
   device-release evidence, capacity is returned exactly once, terminal states
   are absorbing, and active leases are never timer-reclaimed. The active
   `serve` path enforces terminal evidence; legacy compatibility entry points
   are frozen historical records. Reservation windows, hold-safe planning,
   strict hard end, two-phase preemption, exact-device DRA, and quarantine
   remain frozen historical extensions. (`pkg/lease`, `pkg/execute`,
   `pkg/admission`)
3. **A reproducible active evidence boundary.** The active contribution is the
   conjunction of the gate and the evidence-gated occupancy contract in one
   reference implementation, with proof sketches and explicit
   proof/real-environment boundaries — not a theorem-proved system, production
   scheduler, DRA/MIG system, HA deployment, or fleet measurement. The
   canonical evidence classes are in the
   [scope matrix](docs/scope.md#evidence-boundary): deterministic core/model
   checks, the deterministic synthetic active loop, kind functional wiring,
   WSL2 platform-limited checks (`claim_grade=false`), and native Linux
   owner-gated evidence. Active empirical evidence is the preregistered
   single-node protocol and its registered native Linux runs; see
   [single-node results](experiments/single-node/RESULTS.md) and the
   [formal contract](docs/architecture/formal-contract.md). The deterministic
   active-loop experiment and kind smoke validate wiring only. The first
   collect run found no actual allocation failures on WDDM, so the gate's
   effect there remains a negative platform result. Later page-touch probes on
   Windows/WDDM and WSL2 still overcommitted and failed platform validity, so
   the claim-grade failure experiment requires a native Linux single-GPU host;
   the cluster phase and the native closed-loop deployment phase remain unrun.

Frozen historical evidence pages and bounded models remain available as
records, not active claims or required CI scope:
[contract-model.md](evidence/contract-model.md),
[contract-model-v2.md](evidence/contract-model-v2.md),
[gap-sweep.md](evidence/gap-sweep.md),
[recovery-comparison.md](evidence/recovery-comparison.md),
[gate-sensitivity.md](evidence/gate-sensitivity.md),
[reservation-ablation.md](evidence/reservation-ablation.md),
[binding-freshness.md](evidence/binding-freshness.md),
[lifecycle-evidence.md](evidence/lifecycle-evidence.md),
[hold-safe.md](evidence/hold-safe.md),
[deadline-queue.md](evidence/deadline-queue.md),
[telemetry-queue.md](evidence/telemetry-queue.md),
[duration-fairness.md](evidence/duration-fairness.md),
[integrated-stress.md](evidence/integrated-stress.md),
[contract-model-v3.md](evidence/contract-model-v3.md),
[lease-identity.md](evidence/lease-identity.md),
[slice-accounting.md](evidence/slice-accounting.md),
[strict-hard-end.md](evidence/strict-hard-end.md), and
[controller-progress.md](evidence/controller-progress.md).

The core vocabulary follows Kubernetes scheduling. The HTTP decision service
exposes two surfaces: a card-based protocol for a controller that already knows
the cards, and the standard kube-scheduler extender protocol under `/extender`
for an upstream scheduler. The frozen historical tagged framework adapter
implements PreFilter, Filter, Score, Reserve, PreBind, Unreserve, and Bind over
an injected CardSource; it has no real kube-scheduler cluster run or device
enforcement. The extender does not choose or attach a device. The seven-stage
split is this project's structure; the contribution is the formalized gate and
evidence-gated occupancy contract with an honest single-node evidence boundary,
not a new scheduling algorithm.

## Status

Historical inventory (2026-12-21): the table records the repository inventory
at that date. Rows outside the active gate and lease scope are frozen historical
records, not current requirements; see [Project scope](docs/scope.md).

| Component | State | Notes |
|---|---|---|
| Reference core and simulator | stable | deterministic; no cluster required |
| Core exporter (reference) | beta | scenario and snapshot sources; production adapters replace it |
| Plugin core | beta | Filter, Score, Reserve, PreBind, Unreserve, Bind hooks |
| HTTP decision service | beta | card-based filter, prioritize, and preemption planning; no bind |
| Admission service | beta | single-writer journal-backed HTTP API (`serve`) with trusted snapshot checks, named callers/tenant allow-lists, per-lease ownership, tenant-scoped `/status`, commit-time freshness, create/transition `request_id` idempotency and compaction tombstones, lifecycle/reclaim/retention, bounded operation timeouts/HTTP 503 busy mapping, bounded rotatable audit log, backup/verify/restore, Prometheus metrics, and Go client/adapter lease delegation. The active path requires positive max age/freshness and Pod-gone plus device-release evidence before an active lease terminalizes, returns capacity once, and never timer-reclaims active leases. Declared-freshness, activation revalidation/window, measured-slice accounting, and etcd mode are frozen historical extensions; no HA |
| Reservation controller | beta | nested-module single-writer `reservation-controller`: replan/hold/activate, exact claim/Pod creation at hold/start, crash adoption/committed-window replay, Pod-aware lifecycle and active cancel through Pod deletion plus unprepare wait, live-Pod terminal-lease fail-closed handling, quarantine device blocking, user-created Pod claim binding, managed Pod security context/`activeDeadlineSeconds`, reminders/outbox SMTP, metrics/`/readyz`, optional authenticated submit/cancel endpoints; optional Helm `reservationController` component with inputs ConfigMap or state-volume opt-in, fsGroup/non-root, optional TLS, node-get RBAC, `allowedPodImages`, NetworkPolicy metrics port, conditional reservation alerts, and opt-in `holdSafePlanning`/`strictHardEnd` controller flags; optional render-only Helm `leaseController` and one-shot `placementController` components expose the controller Dockerfiles with RBAC/read-only security contexts and are disabled by default; synthetic/loopback and synthetic kind evidence only (run `50708508718`), no HA or real-cluster/GPU claim |
| Standard kube-scheduler extender | beta | `/extender/{filter,prioritize,preempt}`; node-level, needs a telemetry snapshot; Kubernetes sidecar/overhead pod conversion and annotation lower bounds; no device enforcement |
| Gang and preemption planning | beta | all-or-none transactional placement, victim selection with optional Never/BestEffort protections and minimum runtime, and a transactional executor over injected hooks; a local HTTP `policy/v1` Eviction client adapter with `httptest` tests and a synthetic single-node kind smoke (run `50430233947`; [evidence/eviction-kind.md](evidence/eviction-kind.md)); not wired to a real cluster |
| Topology model | prototype (opt-in) | strict JSON validation of caller-declared hierarchy and explicit PCIe/NVLink links, deterministic filtering/integer ranking, and opt-in fragmentation/headroom policy with zero-weight legacy parity; not wired into default scoring and no fabric discovery/collective model |
| DRA driver (fixture) | prototype | `plugins/dra-driver`: Kubernetes 1.35 GA `resource.k8s.io/v1`/`dra.v1`, ResourceSlice, CDI, kubelet registration; single/two-node kind conformance; synthetic devices |
| Partition planner | prototype | placement plans plus planner-only layout/repartition planning with explicit in-use protection; DRA and CDI are not implemented; not a release image |
| CLI and MCP server | beta | one binary, read-only MCP tools, capacity audit, plus `recover` and the single-writer `serve` admission API |
| Observability stack | beta | Prometheus, Alertmanager, Grafana, file telemetry, runbook |
| Operator console | frozen legacy | admin listener off by default; legacy extender mode only, not part of Helm `activeLoop` (which rejects `admin.enabled`); optional named roles and file config; no multi-replica consistency or full RBAC |
| Telemetry collector | beta | nvidia-smi CSV and Prometheus/DCGM pull; local/CI evidence only; v0.0.8 image published on ghcr.io |
| kube-scheduler adapter | alpha | tagged adapter and local tests; no real-cluster run |
| Real GPU cluster | not yet | single-card anchor only; no production claim |

> Historical gap ledger (2026-12-21): the [gap register](docs/operations/gap-register.md) and [assessment](docs/architecture/assessment-2026-12.md) are retained as history; they are not current status or CI requirements. The earlier P0 findings F-01, F-02, F-03, and F-04 have regression tests (G-17, G-18, G-19, G-22); G-43–G-66 cover admission caller identity/create and transition idempotency, client/adapter lease delegation and local lifecycle helpers, the restorable/crash-recoverable rotatable audit log and backup CLI, Helm/kustomize named-caller/TLS parity, optional admin/collector TLS, tenant-scoped status, commit-time freshness and named-caller disclosure minimization, compaction request-id tombstones, bounded readiness/audit health and ordinary operation timeouts, pod conversion parity, admin ingest-token separation, strict offline upstream protocol validation and raw-log scoring, concurrent and restart-cutover loopback admission evidence, snapshot-aware recovery/revision fencing, adapter retry/pending hardening, DRA multi-device recovery, preempt/gang validation, shared Helm recording rules, and a Kubernetes 1.35 matrix across modules, chart, and kind fixtures. G-97 is closed by action/base-image pins, clean unsuppressed nested govulncheck scans, and the recorded release-environment reviewer; G-33 is an owner-accepted external-scan limitation (not a security certification). G-26 is in-progress: the etcd v3 backend, `serve-etcd`, local real-etcd tests (including proxy partition, concurrent takeover, auth/ACL, and a local TLS listener), Helm opt-in `admission.etcd` render mode, and direct adapter etcd mode with fake-backend plus a separate local real-etcd integration module exist, while shared etcd audit durability, etcd backup/restore, owner-cluster TLS/ACL validation, and owner-cluster two-replica validation remain open and blocked by owner environment. G-98 and G-99 are closed by accepted ADR 0005 (opt-in mechanisms remain library/opt-in; partition stays planner-only with its image removed from release lists); G-100, G-101, and G-105 remain open for their remaining boundaries. ADR 0006 records the local 2026-12-18 correctness/identity/topology-policy/console/archive wave and added residual rows G-102–G-105; ADR 0007 records the opt-in strict card form policy, minimized full-visibility live lease hydration, and DRA canonical identity/static ownership contract that close G-102–G-104; ADR 0008 records browser-tested console fixes/screenshots, static named admin roles, bilateral static ownership enforcement, per-process rate limiting, dense repeats/metadata sidecars, and the default-path opt-in guard, leaving G-100, G-101, and G-105 open for their remaining boundaries (shared atomic occupancy, durable/cross-replica config, real cluster/GPU evidence); ADR 0009 records the local k3s real-GPU smoke evidence, local Eviction harness, single-writer file-backed runtime config, optional mTLS/node-scoped ingest, and local real-etcd fault evidence with RFC 0003; it does not close owner-gated items. The largest remaining gaps are real telemetry and cluster validation (G-04, G-16), real GPU DRA/MIG (G-05), the unrun upstream comparison (G-06), the registry/release path (G-07), and owner-cluster etcd validation for HA (G-26). G-67 is closed by the synthetic live-stack run recorded in [evidence/observability-live.md](evidence/observability-live.md); G-93–G-96 close the round-6 core, adapter, evidence, and CI/release hardening. ADR 0010–0018 record the subsequent local correctness/integration hardening, pre-live closure, end-to-end flow audit and closure waves (exact device authority, shared placement/reservation windows, the optional reservation-controller runtime/Helm component, exact-selector preallocation/driver adoption, lifecycle/crash-recovery/quarantine hardening, chart deployment guards, and offline `pkg/deviceprovider` preparation). ADR 0019 records formal-contract positioning and offline evidence scope; ADR 0020 records opt-in enforcement refinements and bounded model v2 (terminal evidence/two-phase eviction, activation revalidation, strict freshness/declared freshness, hold-safe planning, strict hard-end; historical pre-active defaults). ADR 0022 adds multi-replica etcd PDB/anti-affinity/topology-spread render fixtures, an automated real-etcd failover and snapshot restore drill, offline provider profile/CDI fixtures, experiment inventory/byte-reproduction closure, and the provider-profile-cdi/slice-accounting-e2e/controller-loop experiments; local evidence only. G-106 is `in-progress` pending framework-runtime/custom-scheduler conformance, real device-provider/NVIDIA DRA integration, and owner-gated real-environment evidence, with no assessment-score change.

Historical branch, release, and build state (2026-12-17): `VERSION` is 0.0.7 and v0.0.7 was published as a GitHub Release from main merge `658851c` with annotated tag `v0.0.7`, without a registry push. v0.0.6 remains the previously published release. CI files pin Go 1.27.5. The required `ci gate` runs `build and test`, `repository guards`, and `dco sign-off`; the nested plugin, DRA, and etcd module checks that need Go 1.26 (`golang.org/x/net` v0.64.0) run in the non-required `historical checks` job and in `make verify-plugins`, and the `go 1.24+` badge covers the root module (Go 1.24). The goal-to-code/test/evidence map and owner decisions are historical records in [requirements traceability](docs/architecture/requirements-traceability.md).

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

`pkg/` is the public library surface, not an application layer. The package
table, stability notes, and the rules for adding code are in
[Repository layout](docs/architecture/repository-layout.md).

## Documentation

- [Quickstart](docs/getting-started/quickstart.md)
- [Repository layout](docs/architecture/repository-layout.md)
- [First principles](docs/architecture/first-principles.md)
- [Interfaces](docs/interfaces/README.md)
- [Evidence](evidence/README.md)
- [Design review](docs/architecture/design-review.md)
- [Design & evidence overview](docs/architecture/design-implementation-and-evidence.md)
- [Thesis completeness & interrogation](docs/architecture/thesis-completeness-and-interrogation-2026-12.md)
- [Requirements traceability](docs/architecture/requirements-traceability.md)
- [Contribution and closure](docs/architecture/contribution-and-closure.md)
- [Assessment](docs/architecture/assessment-2026-12.md) · [Gap register](docs/operations/gap-register.md)
- [Comparisons](docs/comparisons/upstream.md)
- [Operations](docs/operations/README.md)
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
