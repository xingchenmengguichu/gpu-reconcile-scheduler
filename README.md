# gpu-reconcile-scheduler

> Reconcile the books before scheduling.

[![ci](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/actions/workflows/ci.yml)
[![go](https://img.shields.io/badge/go-1.24%2B-00ADD8)](https://go.dev)
[![license](https://img.shields.io/badge/license-Apache--2.0-blue)](LICENSE)
[![status](https://img.shields.io/badge/status-research%20prototype-orange)](#status)

[中文](README.zh-CN.md)

Kubernetes schedules a GPU from a declared request. The card may already hold memory and compute that the request never sees. A pod that passes the declared check can still fail at startup; a sensitive job can land beside a noisy neighbor; capacity can sit in an occupancy record with no terminal state.

This repository makes a binding-time contract operational: verify the declared request against measured state before the bind (measured gate plus declared feasibility), and give every occupancy an immutable allocation identity with a terminal-state lease. It also includes an opt-in cumulative fairness ledger whose wiring experiment is a documented negative result; it is not part of the default scheduler path or a claimed fairness improvement.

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
| Reconcile before bind | Reject a card when measured free memory minus the margin is below the request, or when the sample is missing or older than the max age | `pkg/reconcile` |
| Lease every occupancy | Every bind opens a lease with immutable allocation/claim/Pod identity and a terminal state; terminal transitions return capacity once. The opt-in strict path requires Pod-gone plus device-release evidence (and opt-in two-phase eviction) before an active lease terminalizes and returns capacity; legacy completion/eviction defaults are unchanged | `pkg/lease`, `pkg/execute` |
| Cumulative fairness ledger (opt-in) | Allocate from cumulative usage rather than one instant's share; library/experiment only, with a negative wiring result | `pkg/ledger` |

A hard constraint is checked before a score is used. A stale card is rejected, not guessed. The scorer's memory hard constraint and the gang reservation feasibility path have regression tests (G-17, G-18).

The standard HTTP extender applies the gate and the score. The single-writer
`serve` admission service can persist and reclaim journaled leases with a
trusted snapshot source; the reference simulator/exporter still own the
lease/reclaim/ledger demonstrations, and the extender does not create leases or
consume the ledger.

The local `flow` command demonstrates one closure scenario over real packages:
topology-constrained placement, the admission HTTP service, exact-device leases
and DRA allocation, reservation estimates/holds/reminders, lifecycle
heartbeat/completion, local notifications, and the console overview. It uses
synthetic devices, loopback HTTP, a fake clock, and a capture sender; the
deployable runtime still lacks real-cluster/GPU/MIG/HA and external-email
validation. The [end-to-end flow audit](docs/architecture/end-to-end-flow.md)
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
[reservation-runtime-local.md](evidence/reservation-runtime-local.md). G-106
remains `in-progress`; real GPU/MIG, owner-cluster etcd/HA, external SMTP,
registry, and security-certification evidence remain open.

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
| How much capacity comes back? | lease stays active | 2 GiB returned | One 2 GiB lease is idle for 10 seconds; reclaim expires it and returns the capacity to the card. |
| How far from the target share? | 8.33 pp | 1.67 pp | Count-only demo over a fixed 12-round trace (not a duration-aware or default-path fairness claim; the `ledger-wiring` experiment is a documented negative result). Lower is better. |

On the same simulated cards, the loop removes four avoidable startup failures, isolates all eight sensitive pods, returns 2 GiB from one idle lease, and shows the count-only ledger demo difference on a fixed trace. Eventual placement is 8 of 8 in both paths; the gate trades a wait for zero failed starts. The scenarios are small; the direction and the mechanism are the point. The ledger row is a count-based fixed-trace demonstration, not a fairness win; the pre-registered `ledger-wiring` experiment found the weighted ledger worse than FIFO on its active-occupancy metric.

Every scenario line is printed by the demo. The reclaim baseline is the same lease without reclaim; the demo exercises the reclaim path. Percentages and GiB values are arithmetic on the printed lines. The raw output:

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
| `reconcile` | 4 cards, 8 pods of 3.7 GiB; declared 8 GiB, measured 4 GiB; margin 0.5 GiB | The admission timing and startup-failure count; output label `reconcile-gate` |
| `interference` | 2 cards, 16 pods, half sensitive | The neighbor choice |
| `reclaim` | One 2 GiB lease, idle for 10 s | The terminal state and capacity return |
| `ledger` | 3 tenants, 12 rounds, target 50/30/20 | Cumulative versus stale-sample accounting |
| `dense` | 5,000 pods, 80 small cards, 512 MiB hidden hold | Dense admission and Packing at fleet scale |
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

1. **Binding-time reconciliation contract, not a metric.** The gate rejects
   stale/future/missing measured samples and measured shortfall below the
   request plus margin before bind, and a score cannot override the hard
   constraint. An optional declared-freshness check and an opt-in cross-channel
   trust library exist, but the default gate reads the measured channel and
   feasibility checks the declared channel; when no allocator declared view is
   configured the gap is structurally zero. (`pkg/reconcile`, `pkg/feasibility`)
2. **Occupancy is an immutable contract with a terminal state.** A five-state
   lease carries stable allocation/claim/Pod identity, is not timer-reclaimed
   while active on an exact device, and is released once. Active evidence-gated
   cancellation, two-phase preemption, quarantine, and recovery require
   Pod-gone/unprepare observations when the opt-in strict path is enabled
   (`RequireTerminalEvidence`, `*WithEvidence`, `preempt.TwoPhaseEviction`);
   legacy raw completion/eviction defaults remain unchanged and are not
   covered by that evidence claim. Reservation windows, hold commitments, and
   hard ends use the same conservative occupancy model, with opt-in hold-safe
   planning and strict hard-end projection (`RespectHoldIntervals`,
   `StrictHardEnd`). (`pkg/lease`, `pkg/execute`, `pkg/placement`,
   `pkg/reservation`, `pkg/preempt`)
3. **A reproducible contract reference implementation.** The contribution is
   the conjunction of the gate and the occupancy contract in one reference
   implementation with proof sketches, a bounded executable model, deterministic
   local experiments, and explicit proof/real-environment boundaries — not a
   theorem-proved system, production scheduler, or fleet measurement. New
   pre-registered offline evidence and negative results are in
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
   [strict-hard-end.md](evidence/strict-hard-end.md),
   [controller-progress.md](evidence/controller-progress.md),
   [contract-model-v5.md](evidence/contract-model-v5.md),
   [contract-refinement-v2.md](evidence/contract-refinement-v2.md),
   [contract-model-v6.md](evidence/contract-model-v6.md),
   [contract-model-v7.md](evidence/contract-model-v7.md),
   [contract-refinement-v4.md](evidence/contract-refinement-v4.md),
   [controller-admission-restart-v2.md](evidence/controller-admission-restart-v2.md),
   [controller-reset-faults.md](evidence/controller-reset-faults.md),
   [two-phase-local-flow.md](evidence/two-phase-local-flow.md), and
   [contract-closure-matrix.md](evidence/contract-closure-matrix.md).
   The contribution and closure boundary is summarized in
   [contribution-and-closure.md](docs/architecture/contribution-and-closure.md),
   [ADR 0024](docs/adr/0024-contract-closure-v5-and-full-chain-evidence.md),
   [ADR 0025](docs/adr/0025-closure-alignment-activation-clock-reset-identity-and-two-phase-flow.md),
   and [ADR 0026](docs/adr/0026-delete-uid-preconditions-and-reset-fault-matrix.md).

The core vocabulary follows Kubernetes scheduling. The HTTP decision service
exposes two surfaces: a card-based protocol for a controller that already knows
the cards, and the standard kube-scheduler extender protocol under `/extender`
for an upstream scheduler. The tagged framework adapter implements PreFilter,
Filter, Score, Reserve, PreBind, Unreserve, and Bind over an injected
CardSource; it is tested in CI but has no real kube-scheduler cluster run or
device enforcement. The extender does not choose or attach a device. The
seven-stage split is this project's structure; the contribution is the
formalized gate and occupancy contract with an honest local evidence boundary,
not a new scheduling algorithm.

## Status

| Component | State | Notes |
|---|---|---|
| Reference core and simulator | stable | deterministic, no cluster required |
| Core exporter (reference) | beta | scenario and snapshot-file sources; a production adapter replaces it |
| Plugin core (scheduler-agnostic) | beta | Filter, Score, Reserve, PreBind, Unreserve, Bind callback |
| HTTP decision service | beta | card-based filter, prioritize, and preemption planning; no bind |
| Admission service | beta | single-writer journal-backed HTTP API (`serve`) with trusted snapshot checks, named callers/tenant allow-lists, per-lease ownership, tenant-scoped `/status`, commit-time freshness, create/transition `request_id` idempotency and compaction tombstones, lifecycle/reclaim/retention, bounded operation timeouts/HTTP 503 busy mapping, bounded rotatable audit log with crash-recoverable optional gzip segments, bounded readiness/audit health, staged offline backup/verify/restore with rollback marker and stale-segment checks, Prometheus metrics, Go client and adapter lease delegation with local completion/reclaim helpers, Helm/kustomize PVC and named-caller/TLS overlays; opt-in strict freshness/declared-freshness, activation revalidation/window, terminal-evidence (durable sticky policy and lifetime bounds), and measured-slice (`-require-slice-accounting`) flags (`-require-freshness`, `-declared-max-age-millis`, `-require-fresh-activation`, `-require-activation-window`, `-require-terminal-evidence`, `-require-slice-accounting`) supported in both file and etcd modes with Go client evidence methods; legacy defaults unchanged; no HA |
| Reservation controller | beta | nested-module single-writer `reservation-controller`: replan/hold/activate, exact claim/Pod creation at hold/start, crash adoption/committed-window replay, Pod-aware lifecycle and active cancel through Pod deletion plus unprepare wait, live-Pod terminal-lease fail-closed handling, UID-preconditioned Pod/claim cleanup deletes (empty UID fail-closed), reset fault-injection matrix, quarantine device blocking, user-created Pod claim binding, managed Pod security context/`activeDeadlineSeconds`, reminders/outbox SMTP, metrics/`/readyz`, optional authenticated submit/cancel endpoints; optional Helm `reservationController` component with inputs ConfigMap or state-volume opt-in, fsGroup/non-root, optional TLS, node-get RBAC, `allowedPodImages`, NetworkPolicy metrics port, conditional reservation alerts, and opt-in `holdSafePlanning`/`strictHardEnd` controller flags; optional render-only Helm `leaseController` and one-shot `placementController` components expose the controller Dockerfiles with RBAC/read-only security contexts and are disabled by default; synthetic/loopback and synthetic kind evidence only (run `50708508718`), no HA or real-cluster/GPU claim |
| Standard kube-scheduler extender | beta | `/extender/{filter,prioritize,preempt}`; node-level, needs a telemetry snapshot; Kubernetes sidecar/overhead pod conversion and annotation lower bounds; no device enforcement |
| Gang and preemption planning | beta | all-or-none transactional placement, victim selection with optional Never/BestEffort protections and minimum runtime, and a transactional executor over injected hooks; a local HTTP `policy/v1` Eviction client adapter with `httptest` tests and a synthetic single-node kind smoke (run `50430233947`; [evidence/eviction-kind.md](evidence/eviction-kind.md)); not wired to a real cluster |
| Topology model | prototype (opt-in) | strict JSON validation of caller-declared hierarchy and explicit PCIe/NVLink links, deterministic filtering/integer ranking, and opt-in fragmentation/headroom policy with zero-weight legacy parity; not wired into default scoring and no fabric discovery/collective model |
| DRA driver (fixture) | prototype | `plugins/dra-driver`: Kubernetes 1.35 GA `resource.k8s.io/v1`/`dra.v1`, ResourceSlice, CDI, kubelet registration; single/two-node kind conformance; synthetic devices |
| Partition planner | prototype | placement plans plus planner-only layout/repartition planning with explicit in-use protection; DRA and CDI are not implemented; not a release image |
| CLI and MCP server | beta | one binary, read-only MCP tools, capacity audit, plus `recover` and the single-writer `serve` admission API |
| Observability stack | beta | Prometheus, Alertmanager, Grafana, file telemetry, runbook |
| Operator console | beta | separate admin listener, disabled by default; optional ingest-only telemetry token and optional static named `viewer`/`operator`/`ingest`/`admin` identities; browser-tested responsive light/dark/mobile/read-only console with session-only token, partial non-optimistic PUTs, optional `If-Match`/409, explicit audit reasons and old/new values, non-destructive status refresh, read-only `/admin/overview` status/access/form-policy metadata, risky-change confirmation, and hardened asset headers; in-memory runtime config by default with optional single-writer file-backed persistence (same-host advisory lock and revision CAS), legacy shared admin token compatibility, no cross-process/multi-replica consistency or full RBAC |
| Telemetry collector | beta | `telemetry collect` from nvidia-smi CSV or bounded Prometheus/DCGM HTTP pull and Helm DaemonSet; optional ingest-only admin credential; local/CI kind e2e checks the admin push and filter path; image not published |
| kube-scheduler adapter | alpha | tagged adapter implements PreFilter validation/caching, Kubernetes sidecar/overhead conversion with annotation lower bounds, and hooks over a CardSource with CI tests; local Reserve is serialized and gang reservation transactional; optional UUID/PCI identity and node aliases, opt-in topology policy, opt-in strict card form policy, opt-in static ownership enforcement, and opt-in live-lease hydration; lease ownership supports local memory, remote HTTP admission, and direct store-backed mode with local tests; no real cluster run or device enforcement |
| Real GPU cluster | not yet | single-card anchor only; no production claim |

> Known gaps and their current status are maintained in the [gap register](docs/operations/gap-register.md) and summarized in the [assessment](docs/architecture/assessment-2026-12.md). The earlier P0 findings F-01, F-02, F-03, and F-04 have regression tests (G-17, G-18, G-19, G-22); G-43–G-66 cover admission caller identity/create and transition idempotency, client/adapter lease delegation and local lifecycle helpers, the restorable/crash-recoverable rotatable audit log and backup CLI, Helm/kustomize named-caller/TLS parity, optional admin/collector TLS, tenant-scoped status, commit-time freshness and named-caller disclosure minimization, compaction request-id tombstones, bounded readiness/audit health and ordinary operation timeouts, pod conversion parity, admin ingest-token separation, strict offline upstream protocol validation and raw-log scoring, concurrent and restart-cutover loopback admission evidence, snapshot-aware recovery/revision fencing, adapter retry/pending hardening, DRA multi-device recovery, preempt/gang validation, shared Helm recording rules, and a Kubernetes 1.35 matrix across modules, chart, and kind fixtures. G-97 is closed by action/base-image pins, clean unsuppressed nested govulncheck scans, and the recorded release-environment reviewer; G-33 is an owner-accepted external-scan limitation (not a security certification). G-26 is in-progress: the etcd v3 backend, `serve-etcd`, local real-etcd tests (including proxy partition, concurrent takeover, auth/ACL, and a local TLS listener), Helm opt-in `admission.etcd` render mode, and direct adapter etcd mode with fake-backend plus a separate local real-etcd integration module exist, while shared etcd audit durability, etcd backup/restore, owner-cluster TLS/ACL validation, and owner-cluster two-replica validation remain open and blocked by owner environment. G-98 and G-99 are closed by accepted ADR 0005 (opt-in mechanisms remain library/opt-in; partition stays planner-only with its image removed from release lists); G-100, G-101, and G-105 remain open for their remaining boundaries. ADR 0006 records the local 2026-12-18 correctness/identity/topology-policy/console/archive wave and added residual rows G-102–G-105; ADR 0007 records the opt-in strict card form policy, minimized full-visibility live lease hydration, and DRA canonical identity/static ownership contract that close G-102–G-104; ADR 0008 records browser-tested console fixes/screenshots, static named admin roles, bilateral static ownership enforcement, per-process rate limiting, dense repeats/metadata sidecars, and the default-path opt-in guard, leaving G-100, G-101, and G-105 open for their remaining boundaries (shared atomic occupancy, durable/cross-replica config, real cluster/GPU evidence); ADR 0009 records the local k3s real-GPU smoke evidence, local Eviction harness, single-writer file-backed runtime config, optional mTLS/node-scoped ingest, and local real-etcd fault evidence with RFC 0003; it does not close owner-gated items. The largest remaining gaps are real telemetry and cluster validation (G-04, G-16), real GPU DRA/MIG (G-05), the unrun upstream comparison (G-06), the registry/release path (G-07), and owner-cluster etcd validation for HA (G-26). G-67 is closed by the synthetic live-stack run recorded in [evidence/observability-live.md](evidence/observability-live.md); G-93–G-96 close the round-6 core, adapter, evidence, and CI/release hardening. ADR 0010–0018 record the subsequent local correctness/integration hardening, pre-live closure, end-to-end flow audit and closure waves (exact device authority, shared placement/reservation windows, the optional reservation-controller runtime/Helm component, exact-selector preallocation/driver adoption, lifecycle/crash-recovery/quarantine hardening, chart deployment guards, and offline `pkg/deviceprovider` preparation). ADR 0019 records formal-contract positioning and offline evidence scope; ADR 0020 records opt-in enforcement refinements and bounded model v2 (terminal evidence/two-phase eviction, activation revalidation, strict freshness/declared freshness, hold-safe planning, strict hard-end; legacy defaults unchanged). ADR 0022 adds multi-replica etcd PDB/anti-affinity/topology-spread render fixtures, an automated real-etcd failover and snapshot restore drill, offline provider profile/CDI fixtures, experiment inventory/byte-reproduction closure, and the provider-profile-cdi/slice-accounting-e2e/controller-loop experiments; local evidence only. ADR 0023 adds contract-refinement fixes (dual-channel overlay clocks, restore live conflict validation, atomic activation/device revalidation, durable policy on enable, replay evidence matching, structural pending reclaim, DRA stale-device blocking, strict config validation), a proof-obligation ledger, contract-model-v4, contract-refinement, and controller-admission-restart evidence; bounded/local only, not a machine proof or real-environment validation. ADR 0024 adds the P0 closure fixes (reservation pre-activation cleanup waits for Pod deletion and allocated claim release before deleting a claim; strict terminal-evidence CLI and Helm combinations are rejected unless explicitly scoped, with `-device-release-observer=pod-only` and a matching Helm guard) plus `contract-model-v5`, `contract-refinement-v2`, and `contract-closure-matrix`, with byte reproduction covering the deterministic artifacts classified in the experiment inventory; the closure follow-up adds `contract-refinement-v3`, an OS process kill/restart admission test (`pkg/admission/process_restart_test.go`), and reservation reset fault-injection tests; ADR 0025 adds the commit-time activation clock, reset Pod/claim identity safety, `contract-model-v6` (3 models/14 rows), `contract-refinement-v4` (9 rows), snapshot-observed `controller-admission-restart-v2` (15 rows, 84 observations; superseding the v1 observation conclusion), and the opt-in two-phase local flow adapter; ADR 0026 adds UID-preconditioned cleanup deletes for Pods/claims (O3.6), `contract-model-v7` (3 models/21 rows: 3 contract arms zero violations, 18 mutants detected), and `controller-reset-faults` (6 scenarios × 3 seeds = 18 rows all pass), bringing `hack/verify-evidence-repro.sh` to 45 deterministic artifacts; bounded/local only, not a machine proof or real-environment/security-certification claim. G-106 is `in-progress` pending framework-runtime/custom-scheduler conformance, real device-provider/NVIDIA DRA integration, and owner-gated real-environment evidence, with no assessment-score change.

Branch, release, and build state (2026-12-17): `VERSION` is 0.0.7 and v0.0.7 was published as a GitHub Release from main merge `658851c` with annotated tag `v0.0.7`, without a registry push. v0.0.6 remains the previously published release. CI tests with Go 1.27.5; the `go 1.24+` badge covers the root module (Go 1.24), while `plugins/kube-scheduler`, `plugins/dra-driver`, and `backends/etcd` declare Go 1.26 (`golang.org/x/net` v0.64.0; `make verify-plugins` needs Go >= 1.26). The goal-to-code/test/evidence map and owner decisions are in [requirements traceability](docs/architecture/requirements-traceability.md).

## Why not X

| Project | What it does | What this project adds | What we do not claim |
|---|---|---|---|
| Volcano | batch pipeline, gang, queue, vGPU memory ratio | pre-bind reconciliation, measured interference, lease reclaim | no same-workload win over Volcano |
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
