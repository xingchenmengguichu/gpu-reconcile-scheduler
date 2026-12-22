# Contribution and closure: contract, evidence, and chain completeness

> Module: thesis contribution and full-chain closure synthesis ｜ Maintainer: repo owner ｜ Status: stable synthesis page; local contract evidence is recorded, production path is not closed ｜ Last updated: 2026-12-22.

This page answers three questions with pointers to the authoritative artifacts: what the formal/contract contribution is, how complete the local full chain is, and what design/functional completeness means for this repository.

It is a synthesis over existing code, tests, bounded models, concrete traces, and evidence pages; it introduces no new measurement and no production claim.

The bounded proof boundary is in [formal-contract.md](formal-contract.md) §5 and [proof-obligations.md](proof-obligations.md). The decisions are in [ADR 0019](../adr/0019-formal-contract-positioning-and-evidence-scope.md), [ADR 0024](../adr/0024-contract-closure-v5-and-full-chain-evidence.md), [ADR 0025](../adr/0025-closure-alignment-activation-clock-reset-identity-and-two-phase-flow.md), and [ADR 0026](../adr/0026-delete-uid-preconditions-and-reset-fault-matrix.md).

## 1. Formal and contract contribution

### 1.1 Contract C1–C5 and proof sketches

The formal increment is the **conjunction** of a binding-time declared/measured consistency gate and an immutable allocation/terminal-occupancy lease contract for the same occupancy, including reservation windows, hard ends, cancellation, and recovery.

It is closed in a reference implementation with explicit assumptions and limits. It is proof sketches plus deterministic executable checks, not a machine-checked proof, and it does not claim first identification of the gap or a new scheduling algorithm (`docs/comparisons/related-work.md`).

**C1 — Binding-time safety.**

- Statement: A default decision satisfies `G(p,c) ∧ F(p,c)`; a score cannot override a hard rejection; opt-in strict activation revalidates gate/feasibility/device binding before `pending → active`.
- Proof sketch: Case analysis over admission/placement/reserve/activate transitions; freshness, margin, and feasibility are evaluated before capacity commit under the store writer lock.
- Executable coverage: Models v1–v6 (`activation_interleaving`, `activation_commit_clock`, `activation_slice_accounting`); concrete refinement v1–v4; closure matrix `strict_clean_reopen`/`stale_activation_replan`; commit-clock `ActivateWithCheckAt`/`TransitionOptions.Now` tests; `pkg/reconcile`, `pkg/feasibility`, `pkg/placement`, `pkg/admission` tests.
- Boundary: Default is measured-memory gate plus declared-slice feasibility; hidden slice occupancy is fail-open unless `RequireSliceAccounting` and measured fields are supplied; forged channels, real kubelet/DRA inventory, and real GPU are outside the model.

**C2 — Allocation non-reinterpretation.**

- Statement: Committed live allocation/claim/device identity cannot be reinterpreted; snapshots/restore cannot resurrect terminal capacity; at most one live exact claim holds a device/partition under the authority lock.
- Proof sketch: Induction over transitions; identity/conflict checks and restore validation under the store lock; DRA stale claims keep blocking until release.
- Executable coverage: Model v2/v4 (`restore_conflict`, `replacepool_stale`, `replay_evidence`); refinement v2 `dra_stale_release_reuse`; refinement v3 `restore_conflict_live_identity`; closure matrix `dra_stale_generation`; `pkg/lease`, `pkg/dra`, driver tests.
- Boundary: One lease authority under the static disjoint-ownership contract (A5); DRA and lease authorities do not share one atomic occupancy database; terminal history may repeat old identities.

**C3 — Terminal occupancy and conservation.**

- Statement: Five lease states; one terminal exit per live lease; capacity returns once; opt-in strict mode requires truthful Pod-gone and device-release evidence and two-phase eviction never resurrects a victim; cleanup deletes bind the observed non-empty UID (O3.6).
- Proof sketch: State-machine induction and single-owner reclaim; strict evidence boundaries and terminal absorption; two-phase lifecycle observation order; UID-precondition check/delete atomicity.
- Executable coverage (models and refinement):
  - Models v2/v4/v5/v6/v7 (`recovery_capacity`, `evidence_bounds`, `preempt_two_phase_crash`, `reservation_reset_identity`, `pod_delete_precondition`/`claim_delete_precondition`/`claim_cleanup_precondition`).
  - Refinement v2 `eviction_evidence_order`/`strict_evidence_completion`; refinement v3 `recovery_capacity_terminal_durable`/`evidence_bounds_zero_or_future`/`eviction_snapshot_restart`; closure matrix evidence/reopen rows.
- Executable coverage (matrices and tests): `controller-admission-restart-v2` snapshot-observed 15-row matrix; `controller-reset-faults` 18-row local fault matrix; `pkg/lease`, `pkg/execute`, `pkg/preempt`, `pkg/flow` tests; `pkg/admission/process_restart_test.go` OS process kill/restart; reset identity/fault and UID-precondition tests.
- Boundary (legacy and assumptions): Legacy raw completion/abort/eviction remains an unmetered escape hatch; strict mode assumes caller evidence honesty (A3) and observed Pod/claim identity truthfulness.
- Boundary (checks and scope): Reset rejects missing/mismatched Pod/claim UIDs or annotations and allocated claims; delete preconditions assume atomic API-server/fake-client enforcement; device-bound release belongs to kubelet/DRA unprepare, not the lease controller; two-phase is a library/local flow adapter only.

**C4 — Conditional liveness/progress.**

- Statement: Under fairness and honest progress assumptions, finite work is held, activated, or explicitly rejected; timeouts/cancel paths return work to planning.
- Proof sketch: Bounded reconcile pass with explicit advance or rejection; no terminal stuck step under the fairness assumption.
- Executable coverage: Model v2 `progress_queue`, v4 `fair_progress`; `controller-loop` (27 rows: 15 contract terminal, 12 negative/legacy nonterminal); `controller-admission-restart-v2` (15 snapshot-observed rows; v1 observation conclusion superseded); `contract-model-v6` reset identity safety rows; reservation-controller tests.
- Boundary: Fairness is an assumption (A6), not a theorem about real cluster controllers; no starvation-freedom, SLA, real-time kubelet latency, or HA failover claim; v5 adds interleaving/durability models, not a new liveness theorem.

**C5 — Reservation and time windows.**

- Statement: Half-open `[start,end)` intervals; planned commits begin at `hold_start`; `RespectHoldIntervals` validates the full hold/execution interval; `StrictHardEnd` keeps active occupancy blocking until terminal evidence.
- Proof sketch: Timeline construction with conservative unbounded active ends; earliest-fit search; hold-safe interval validation; strict hard end keeps occupancy until evidence.
- Executable coverage: Model v4 `window_terminal`, v5 `hold_interval_planning`, v6 `activation_commit_clock` (commit-time window); refinement v2 strict-hard-end and hold-safe contract/control rows; refinement v3 `placement_terminal_capacity_projection`; refinement v4 scheduled/hard-window rows; closure matrix `strict_hard_end_restart`; hold-safe/strict-hard-end evidence.
- Boundary: Planner is a deterministic greedy heuristic with no optimality/makespan guarantee; legacy default retains the documented pre-start hold-interval overlap boundary; future telemetry at a future start is not predicted.

### 1.2 Assumptions A1–A7

The ledger in [proof-obligations.md](proof-obligations.md) refines the formal contract assumptions into environment obligations. The formal contract states A1–A6 (Authority, Clock, Measurement, Progress, Exact device identity, External honesty); the ledger uses A1–A7 as an audit-oriented crosswalk.

| Ledger ID | Assumption | Crosswalk | Failure boundary and closure evidence |
|---|---|---|---|
| A1 | Per-lease transition clocks are non-regressing; writer checks clock fields. | Clock (formal A2) | No journal-wide clock watermark; globally regressed clock after restart is operational. Closure matrix uses deterministic local clocks; v5/v6 models use no real clocks (v6 commit-clock values are discrete abstractions). |
| A2 | Card/telemetry samples are truthful for their own channel; declared and measured clocks are independent. | Measurement (formal A3) | Forged/colluding telemetry is out of scope; `pkg/trust` is opt-in. Reconcile/feasibility/dual-channel tests; refinement v2 slice-accounting fail-closed and legacy control; v6 `activation_slice_accounting` and refinement v4 strict-slice rows. |
| A3 | Terminal evidence (`PodGone`, `DeviceReleased`) is truthful and in-lifetime; observed Pod UIDs and claim allocation state are truthful. | External honesty (formal A6) | Caller can lie; missing/invalid evidence is rejected fail-closed in strict mode. v5 `preempt_two_phase_crash`; v6 `reservation_reset_identity`; refinement v2 strict-evidence contract/control; closure matrix strict evidence gate. |
| A4 | Exact-device and claim/Pod identity values are unique under deployment ownership rules. | Exact device identity (formal A5) | Static ownership is not a shared atomic authority across independent systems. Refinement v2 DRA stale release; closure matrix DRA generation rows; v4 restore/replacepool models. |
| A5 | File mode is single-writer on one host with advisory lock and revision CAS; etcd mode assumes linearizable etcd, monotonic terms, honest session expiry. | Authority (formal A1) | Multi-host file mode and owner-cluster two-replica HA are not claimed. v5 `commit_uncertain_retry` abstracts one durable record, not consensus/etcd; local closure matrix reopens a temp journal only; G-26 owner-cluster validation remains open. |
| A6 | Controller progress assumes bounded fair reconcile turns, eventual timeout/observation events, and no unbounded external block. | Progress (formal A4) | No general starvation-freedom, real-time SLA, or real-controller timing theorem. v4 `fair_progress` plus `controller-loop`/`controller-admission-restart-v2`; v5 adds no liveness/fairness result; closure matrix focuses C1/C2/C3/C5 wiring/recovery. |
| A7 | Evidence/model inputs are bounded and fail closed at limits; Go models enumerate finite abstractions. | Bounded-model boundary (formal §5–6) | Not production model checking; no TLA+/Alloy/Coq toolchain. v1–v6 BFS caps, refinement v1–v4 fixed traces, closure matrix deterministic scenarios; all remain bounded/local. |

### 1.3 Mechanism and reference-implementation contribution

The repository claims **formalized mechanism integration and contract closure in a reference implementation**, not a new placement algorithm, machine theorem, or first problem report. The concrete mechanism contribution is:

- The binding-time declared/measured gate with freshness, margin, opt-in measured-slice accounting, and no score override.
- The five-state lease with immutable allocation/claim/Pod/device identity, commit-time activation revalidation (`Store.ActivateWithCheck`/`ActivateWithCheckAt`, `TransitionOptions.Now`), durable strict evidence policy, single-owner terminal exit, two-phase eviction, and fail-closed reset identity checks.
- Reservation kernels with shared placement windows, hold-safe planning, and strict hard-end occupancy, driven by a single-host reservation controller.
- DRA exact-device generation/stale blocking and preallocation/adoption paths, plus strict terminal-evidence integration for lease-controller and DRA driver.
- Fail-closed strict configuration validation in admission/extender gate state/Helm and the explicit `-device-release-observer=pod-only` guard.
- Deterministic local evidence machinery across code tests, bounded models v1–v6, concrete refinement traces v1–v4, the closure matrix, restart-v2 observation evidence, and the opt-in two-phase local flow adapter.

### 1.4 Explicit non-claims

- **Not first identification:** nearest work already identifies accounting-gap and allocation-reinterpretation problems (`docs/comparisons/related-work.md`).
- **Not a new algorithm:** scoring/planning are deterministic heuristics; no optimality, makespan, or fairness-improvement claim is made.
- **Not a machine-checked proof:** no Coq/Lean/TLA+/Alloy proof or toolchain is present; proof sketches and bounded models are conditional and finite.
- **Not a real-environment result:** no real cluster, kube-scheduler runtime, kubelet/DRA hardware, GPU/MIG, NVIDIA CDI, etcd HA, or multi-host deployment result is claimed; no security certification, upstream win, or registry digest-pinned deployment is claimed.

## 2. Executable evidence system

### 2.1 Artifact ladder

The ladder is bounded and local. Each artifact records its own limits and evidence page.

**Contract model v1** — [contract-model](../../evidence/contract-model.md)

- Result: Abstract contract arm 0 violations across 18,792 states / 254,352 transitions; constructed mutants detect 2,208 unsafe admits, 360 duplicate/resurrected-capacity, and 54,000 premature-release violations.
- Limit: Bounded abstract exploration; mutants are constructed controls.

**Contract model v2** — [contract-model-v2](../../evidence/contract-model-v2.md)

- Result: 6 contract arms 0 violations (1,322 states / 24,168 transitions); 13 mutants detected; adds `progress_queue` under honest-progress abstraction.
- Limit: Bounded abstraction; no production code model checking.

**Contract model v3** — [contract-model-v3](../../evidence/contract-model-v3.md)

- Result: 8 rows: 4 contract arms zero violations; 4 mutants detected.
- Limit: Bounded; frozen historical evidence.

**Contract model v4** — [contract-model-v4](../../evidence/contract-model-v4.md)

- Result: 16 models / 62 rows: 16 contract arms zero violations; 45 mutants + 1 legacy control detected; covers dual clocks, restore, activation, DRA stale blocker, replay, reclaim, config, snapshot, etcd fencing, and fair bounded progress.
- Limit: Bounded audit-gap models; fair progress assumes two requests, bounded turns/timeout, ≤8 steps.

**Contract model v5** — [contract-model-v5](../../evidence/contract-model-v5.md)

- Result: 4 models / 14 rows: 4 contract arms zero violations; 10 negative controls detected (nine constructed mutants plus one legacy hold-interval control); covers activation interleaving, two-phase preemption crash durability, uncertain commit retry, and hold-interval planning.
- Limit: Bounded synthetic state machines with BFS caps; hold-interval profile is not a multi-request scheduler; commit-uncertain is one record, not consensus/etcd.

**Contract model v6** — [contract-model-v6](../../evidence/contract-model-v6.md)

- Result: 3 models / 14 rows: 3 contract arms zero violations; 11 negative controls detected (10 constructed mutants plus 1 legacy slice control); covers commit-clock activation freshness/window, strict measured-slice accounting, and reservation reset identity.
- Limit: Bounded synthetic state machines with BFS caps; no wall clocks, GPU/DRA/etcd, or real controller; not model checking of production code.

**Contract model v7** — [contract-model-v7](../../evidence/contract-model-v7.md)

- Result: 3 models / 21 rows: 3 contract arms zero violations; 18 constructed negative controls detected (6 per model); covers Pod/ResourceClaim deletion UID-precondition TOCTOU and preallocated-claim cleanup.
- Limit: Bounded synthetic local fake-client contract; assumes API server/fake-client atomic UID-precondition enforcement; no real API server/cluster; not a machine proof.

**Concrete refinement v1** — [contract-refinement](../../evidence/contract-refinement.md)

- Result: 10 exported-API traces all match abstract labels.
- Limit: Fixed local traces only; not exhaustive refinement.

**Concrete refinement v2** — [contract-refinement-v2](../../evidence/contract-refinement-v2.md)

- Result: 10 traces: 6 contract rows match labels, 4 legacy negative controls detected (`strict_hard_end`, `hold_interval`, `slice_accounting`, `strict_evidence`).
- Limit: Fixed local traces only; no exhaustive state space, real Kubernetes/GPU, or production model checking.

**Concrete refinement v3** — [contract-refinement-v3](../../evidence/contract-refinement-v3.md)

- Result: Fixed exported-API traces (contract rows match labels; legacy negative controls detected; row counts are recorded in the evidence page): covers durable recovery capacity, terminal evidence timestamp bounds, two-phase eviction snapshot restart, live restore identity conflicts, and terminal placement projection.
- Limit: Fixed local traces only; temporary files/in-memory preemption; no real Kubernetes/GPU/etcd or production model checking.

**Concrete refinement v4** — [contract-refinement-v4](../../evidence/contract-refinement-v4.md)

- Result: 9 traces: 5 contract rows match labels; 4 legacy/entry-clock negative controls detected; covers commit-time activation freshness/window, activation replay idempotency, and strict measured-slice unknown/negative accounting.
- Limit: Fixed local traces only; temporary files/in-process HTTP recording; no exhaustive refinement relation or real Kubernetes/GPU/cluster.

**Closure matrix** — [contract-closure-matrix](../../evidence/contract-closure-matrix.md)

- Result: 4 scenarios × 3 seeds = 66 stage rows, all `pass=1`, covering placement → admission HTTP → strict evidence → file-journal reopen, stale activation replan, strict hard-end restart, and DRA stale generation + two-phase eviction.
- Limit: Loopback HTTP/temp file journals/synthetic DRA/in-memory preemption; controller runtime and C4 long-run progress are covered separately; no real cluster/GPU/HA.

**Local integration layers**

- `controller-loop`: 27 rows (15 contract terminal, 12 negative/legacy nonterminal) — [controller-loop](../../evidence/controller-loop.md).
- `controller-admission-restart-v2`: 15 snapshot-observed rows with 84 observations (v1 observation conclusion superseded) — [controller-admission-restart-v2](../../evidence/controller-admission-restart-v2.md) (v1 [historical](../../evidence/controller-admission-restart.md)).
- `controller-reset-faults`: 6 scenarios × 3 seeds = 18 rows all pass — [controller-reset-faults](../../evidence/controller-reset-faults.md).
- `slice-accounting-e2e`: 36 rows — [slice-accounting-e2e](../../evidence/slice-accounting-e2e.md).
- `controller-progress`: 36 rows — [controller-progress](../../evidence/controller-progress.md).
- Limit: Synthetic/loopback/fake clients only; v2 restarts are same-process/same-host, not OS kill/power-loss/HA.

**Two-phase local flow adapter** — [two-phase-local-flow](../../evidence/two-phase-local-flow.md)

- Result: Opt-in `flow -two-phase-eviction` / `flow.RunWithOptions({TwoPhaseEviction:true})` exercises `TwoPhaseEviction` and snapshot save/load/restore through the local flow; default transcript has no eviction lines.
- Limit: Library plus local flow adapter/CLI opt-in only; in-memory state and a temporary snapshot file; no deployed controller, real Eviction API, kubelet, or cluster.

### 2.2 Deterministic evidence method

Every new artifact follows the same reproducible protocol:

1. **Pre-register before running.** The experiment README states the question, grid, expected contract criteria, negative controls, and boundaries before generated data is recorded.
2. **Fail closed on criteria.** Runners validate every row and refuse to write a CSV if a contract arm violates or a negative control is missed.
3. **Freeze and reproduce bytes.** Each artifact records a CSV plus an independent repeat CSV, asserts byte equality, pins SHA-256 in a frozen test, and carries a clean `artifactmeta/v1` sidecar with source commit/command/environment/working-tree state. `hack/verify-evidence-repro.sh` reproduces all 45 deterministic artifacts classified as `byte-repro` in the experiment inventory.
4. **Keep history immutable.** Earlier frozen model/refinement artifacts and experiment bytes/hashes are not rewritten; new rules go into a new artifact version.
5. **Retain negative and cost results.** Negative controls and experiment costs are recorded in [negative-results.md](negative-results.md) beside positive claims; a detected negative control proves the check can fail, not that a deployment is unsafe.
6. **Separate layers.** Unit/race tests, bounded models, fixed concrete traces, closure matrix, and controller-loop/restart evidence stay separately visible; one passing layer does not substitute for another.

## 3. Full-chain completeness matrix

Status values:

- `local-done`: local implementation and local evidence exist; external environment still bounded by the named gap.
- `local-partial`: local path exists but a named local or owner-gated boundary remains inside the stage.
- `owner-gated`: completion requires an owner-approved external environment.

### Request / input（请求） — `local-done`

- Code: `pkg/model`, `api/protocol`, `pkg/admission`, `pkg/placement`, `plugins/kube-scheduler/convert.go`.
- Evidence: Admission/placement/flow tests; closure matrix `plan_window`/`admission_reserve`; [full-flow-local](../../evidence/full-flow-local.md).
- Remaining boundary: Real kube-scheduler runtime/registration and external caller deployment are owner-gated/absent (G-30, G-04); no device enforcement from extender.

### Observation gate（观测门控） — `local-partial`

- Code: `pkg/reconcile`, `pkg/feasibility`, `pkg/telemetry`, `pkg/admission`, `pkg/extender`.
- Evidence: Reconcile/feasibility/telemetry tests; v1/v2/v4/v6 models (`activation_slice_accounting`); refinement v2 slice contract/control; refinement v4 strict-slice rows; [binding-freshness](../../evidence/binding-freshness.md), [slice-accounting](../../evidence/slice-accounting.md), [contract-model-v6](../../evidence/contract-model-v6.md), [contract-refinement-v4](../../evidence/contract-refinement-v4.md).
- Remaining boundary: Real DCGM/Prometheus telemetry is owner-gated (G-16); hidden slice occupancy is fail-open without the opt-in measured-slice channel/flag; declared fallback is structurally zero; forged channels out of scope.

### Feasibility / scoring（可行打分） — `local-done`

- Code: `pkg/feasibility`, `pkg/scoring`, `pkg/placement`, opt-in `pkg/topology`/`pkg/scheduling`.
- Evidence: Feasibility/scoring/placement tests; [gap-sweep](../../evidence/gap-sweep.md), [comparison-matrix](../../evidence/comparison-matrix.md), [interference-placement](../../evidence/interference-placement.md).
- Remaining boundary: Heuristic ranking is not calibrated utility and has no optimality claim; form policy is opt-in; negative deadline/gap costs retained; real hardware validation open (G-05/G-30).

### Reservation time windows（预留时间窗） — `local-done`

- Code: `pkg/placement/window.go`, `pkg/reservation`, `reservation-controller`.
- Evidence: Window/hold-safe/reservation tests; v4 `window_terminal`, v5 `hold_interval_planning`, refinement v2 strict-hard-end/hold-safe rows, closure matrix `strict_hard_end_restart`; [hold-safe](../../evidence/hold-safe.md), [strict-hard-end](../../evidence/strict-hard-end.md), [reservation-ablation](../../evidence/reservation-ablation.md).
- Remaining boundary: Greedy earliest-fit has no optimality/makespan guarantee; legacy default retains pre-start hold-interval overlap boundary; future telemetry at future start is not predicted; controller is single-host.

### Lease storage（租约存储） — `local-partial`

- Code: `pkg/lease` journal/store, `pkg/admission` persistence, `backends/etcd`.
- Evidence: Lease journal/restore/replay/evidence tests; v4 restore/replay/durable-policy/snapshot models; v5 `commit_uncertain_retry`; refinement v3 recovery/restore cases; closure matrix `restart_reopen`; [lease-identity](../../evidence/lease-identity.md), [etcd-ha](../../evidence/etcd-ha.md).
- Remaining boundary: File mode is single-writer same-host only; etcd local real-etcd tests and render fixtures exist, but owner-cluster two-replica/TLS/ACL validation and shared audit/backup remain open (G-26).

### Bind / activation（绑定激活） — `local-done`

- Code: `pkg/lease.Store.ActivateWithCheckAt`, `TransitionOptions.Now`, `pkg/admission`, `reservation-controller`, driver adoption.
- Evidence (models): Activation/revalidation/commit-clock tests; v5 `activation_interleaving`; v6 `activation_commit_clock`; refinement v2 device/evidence paths; refinement v4 commit freshness/window/replay rows; closure matrix `stale_activation_replan`/`strict_clean_reopen`.
- Evidence (links): [contract-model-v6](../../evidence/contract-model-v6.md), [contract-refinement-v4](../../evidence/contract-refinement-v4.md), [contract-closure-matrix](../../evidence/contract-closure-matrix.md), [controller-admission-restart-v2](../../evidence/controller-admission-restart-v2.md).
- Remaining boundary: Trusted card/device source is fake/local; no real kubelet/DRA device inventory; legacy default does not revalidate activation unless the opt-in strict path is enabled; lock-wait clock tests are deterministic/channel-synchronized, not wall-clock jumps.

### DRA device path（DRA 设备） — `local-partial`

- Code: `pkg/dra`, `plugins/dra-driver`, `plugins/kube-scheduler/claim`, `pkg/deviceprovider`.
- Evidence: DRA/driver/claim tests; v4 `replacepool_stale`; refinement v2 `dra_stale_release_reuse`; closure matrix `dra_stale_generation`; [dra-conformance](../../evidence/dra-conformance.md), [dra-preallocation-local](../../evidence/dra-preallocation-local.md), [provider-profile-cdi](../../evidence/provider-profile-cdi.md).
- Remaining boundary: Kind conformance uses synthetic devices; real GPU/MIG, NVIDIA DRA driver, CDI hardware and pool-collision validation are owner-gated (G-05/G-30); extender does not choose devices.

### Terminal reclaim（终态回收） — `local-done`

- Code: `pkg/lease/evidence.go`, `pkg/execute`, `pkg/leaseagent`, `lease-controller`, driver unprepare, reservation-controller.
- Evidence (models and tests): Evidence/two-phase/controller-loop tests; v4 evidence/recovery models; v5 `preempt_two_phase_crash`; v6 `reservation_reset_identity`; refinement v2 strict-evidence contract/control; refinement v3 recovery/evidence-bounds cases; closure matrix strict evidence/reopen; controller-admission-restart-v2 observed matrix; reset identity/fault tests.
- Evidence (links): [lifecycle-evidence](../../evidence/lifecycle-evidence.md), [controller-loop](../../evidence/controller-loop.md), [controller-admission-restart-v2](../../evidence/controller-admission-restart-v2.md).
- Remaining boundary (protocol): Legacy raw complete/abort/eviction stays as compatibility escape hatch; strict mode assumes truthful caller evidence (A3) and observed Pod/claim identity; `lease-controller` strict scope is explicit `pod-only` and device-bound leases belong to DRA unprepare.
- Remaining boundary (validation): The OS process kill/restart test covers admission HTTP/file-journal recovery on one host only, with no power-loss storage proof, multi-host failover, or real kubelet/device test; reset identity checks use fake clients/local flow.

### Two-phase eviction（驱逐两阶段） — `local-partial`

- Code: `pkg/preempt/two_phase.go`, `pkg/preempt/lifecycle.go`, `snapshot_store.go`, `pkg/flow/flow.go`, `pkg/flow/eviction.go`, `internal/cli/flow.go`, admission client.
- Evidence: Two-phase/strict snapshot tests; v5 `preempt_two_phase_crash` (three crash/order mutants detected); refinement v2 `eviction_evidence_order`; refinement v3 `eviction_snapshot_restart`; closure matrix `eviction_evidence_order`; opt-in `two-phase-local-flow` adapter/CLI tests; [eviction-kind](../../evidence/eviction-kind.md), [two-phase-local-flow](../../evidence/two-phase-local-flow.md).
- Remaining boundary: Library plus local flow adapter/CLI opt-in only: there is no deployed two-phase controller or deployed eviction path; external eviction API/TOCTOU is caller-owned; real-cluster Eviction conformance remains open (G-100/G-30); the kind smoke is synthetic single-node; default flow transcript is unchanged.

### Restart / recovery（重启恢复） — `local-done`

- Code: `pkg/lease` restore/replay, `pkg/execute/restore`, `reservation-controller` adoption/replay, `lease` journal reopen.
- Evidence: Restore/replay tests; v4 restore/replay/eviction-snapshot/fair-progress; refinement v1–v4; closure matrix `restart_reopen`; OS process kill/restart admission test; reservation reset fault-injection/identity tests; snapshot-observed controller-admission-restart-v2 matrix; [controller-admission-restart-v2](../../evidence/controller-admission-restart-v2.md) (v1 observation superseded), [admission-restart](../../evidence/admission-restart.md).
- Remaining boundary: OS process kill/restart and restart-v2 observer are local subprocess/same-process tests on one host, not multi-host failover, power-loss storage proof, or HA; owner-cluster etcd validation open (G-26).

### etcd path（etcd 路径） — `owner-gated`

- Code: `backends/etcd`, `pkg/lease.SnapshotBackend`, `serve-etcd`, Helm `admission.etcd`, adapter direct mode.
- Evidence: Local real-etcd fencing/takeover/proxy-partition/TLS/ACL tests; v4 `etcd_fencing`; v5 `commit_uncertain_retry` is an abstract single record; [etcd-ha](../../evidence/etcd-ha.md).
- Remaining boundary: Owner-cluster two-replica/TLS/ACL validation, shared audit sink, and operator etcd backup/restore remain open (G-26); no HA claim.

### Deployment defaults（部署默认） — `local-partial`

- Code: `deploy/helm`, `deploy/kustomize`, `plugins/.../cmd/*`, `internal/cli`.
- Evidence: `hack/verify-chart.sh`/`verify-kustomize.sh`; strict config/CLI/Helm guards; controller-loop/restart evidence; [reservation-controller-local](../../evidence/reservation-controller-local.md).
- Remaining boundary: Strict flags and lease/placement controllers are opt-in/disabled by default; default listeners/tokens remain local/plaintext/shared-token; no real cluster deployment, controller failover, or registry digest-pinned default (G-07/G-30).

### 3.1 Honest closure conclusion

**Local protocol and synthetic chain closure is strong, but production closure is not complete.**

- The reference core maps C1–C5 to code, unit/race tests, bounded models v1–v7, fixed concrete traces v1–v4, a cross-layer closure matrix, snapshot-observed controller-admission-restart-v2 evidence, the controller-reset-faults matrix, and the opt-in two-phase local flow adapter.
- The closure matrix exercises planning, admission HTTP, strict evidence, file-journal reopen, stale activation replan, strict hard-end, DRA stale generation, and two-phase eviction in one deterministic matrix; all recorded stage rows pass.
- The final 45 deterministic artifacts are reproduced byte-for-byte by `hack/verify-evidence-repro.sh`. Negative/cost results and legacy escape hatches remain visible.

What is **not closed**:

- **Production deployment:** no real-cluster run, no real kube-scheduler runtime/conformance, no deployed controller failover, no deployed two-phase eviction controller or real-cluster Eviction conformance, no registry digest-pinned default (G-07/G-30/G-100/G-106).
- **Real hardware/telemetry:** no real GPU/MIG/NVIDIA DRA/CDI hardware, no live DCGM/Prometheus telemetry, no owner-cluster etcd two-replica HA validation (G-04/G-05/G-16/G-26/G-30).
- **Formal tooling:** the proof sketches remain informal and the models are bounded Go state machines/fixed traces, not machine-checked proofs.
- **Default strictness:** legacy defaults remain unchanged; strict terminal evidence/activation/freshness/window/slice behavior is opt-in, and hidden slice occupancy is fail-open without the measured-slice channel and flag.

### 3.2 Closure fixes and residual boundary items

Fixed locally by ADR 0024 (all with regression tests; local/synthetic only):

- **P0-1:** reservation-controller pre-activation reset waits for Pod disappearance before deleting a claim or resetting the booking; a Pod UID mismatch fails closed; kubelet unprepare still owns device release.
- **P0-2:** `DeleteClaim` rejects an allocated claim and keeps the pending lease/booking intact until Pod removal and device unprepare.
- **P1-1:** `lease-controller -require-terminal-evidence` requires an explicit `-device-release-observer=pod-only` and rejects unsupported observers; Helm passes the explicit observer only in strict mode, rejects non-`pod-only` values, and rejects `admission.requireTerminalEvidence` with an enabled `leaseController` whose strict mode is off. Admission handler comments now match the opt-in measured-slice behavior.

Fixed locally by ADR 0025 (all with regression tests; local/synthetic only):

- **Commit-time activation clock:** `TransitionOptions.Now`, `ActivationCheckAt`, and `Store.ActivateWithCheckAt` sample one commit clock inside the store writer lock. `/activate` uses it for freshness, activation gate/device revalidation, scheduled/hard-end windows, clock validation, and recorded activation/active timestamps; keyed replay skips clock resampling and checks.
- Activation clock evidence: `pkg/lease/activation_commit_clock_test.go`, `pkg/admission/activation_commit_clock_test.go`, [contract-model-v6](../../evidence/contract-model-v6.md) `activation_commit_clock`, and [contract-refinement-v4](../../evidence/contract-refinement-v4.md).
- **Reset identity safety:** `StopPod`, `DeleteClaim`, and `CancelHold` validate recorded Pod/Claim UIDs or, when a crash preceded UID persistence, the allocation/lease annotations; missing/mismatched identity and allocated claims fail closed.
- Reset safety behavior: pre-activation reset waits for Pod disappearance, preserves the request/booking/pending lease until safe, and persists the `resetting` marker; tests cover same-name new-UID reuse, crash-before-UID, and fault injection ([contract-model-v6](../../evidence/contract-model-v6.md) `reservation_reset_identity`).
- **Restart-v2 observation evidence:** [controller-admission-restart-v2](../../evidence/controller-admission-restart-v2.md) records 15 rows / 84 snapshot observations with explicit `restart_kind=none|admission|controller`, observed `restart_preserved`, and observer negative controls; the v1 frozen artifact remains historical and its observation conclusion is superseded.
- **Two-phase local flow adapter:** [two-phase-local-flow](../../evidence/two-phase-local-flow.md) adds opt-in `flow -two-phase-eviction` / `flow.RunWithOptions({TwoPhaseEviction:true})` over `TwoPhaseEviction` and snapshot persistence; default flow output is unchanged. It remains library/local adapter/CLI only, with no deployed controller or real-cluster Eviction claim.

Fixed locally by ADR 0026 (all with regression tests; local/synthetic only):

- **Delete UID preconditions (O3.6):** `StopPod`, `DeleteClaim`, and `CancelHold` in the reservation-controller runtime and the `claim.Preallocator` cleanup delete pass the observed non-empty UID as `DeleteOptions.Preconditions.UID`; empty UID fails closed without a delete, a same-name replacement conflicts and survives, and no path falls back to delete-by-name.
- Delete UID evidence: [contract-model-v7](../../evidence/contract-model-v7.md) (3 models / 21 rows: 3 contract arms zero violations, 18 mutants detected) and [proof-obligations.md](proof-obligations.md) O3.6.
- **Reset fault matrix:** [controller-reset-faults](../../evidence/controller-reset-faults.md) freezes six reset/cleanup fault points × three seeds = 18 rows over the real controller loop, loopback admission HTTP/file journal, and fake claim/Pod runtime; all rows preserve the request, conserve capacity, observe fail-closed states, and recover. The matrix remains single-process local evidence, not kubelet/API-server/multi-host validation.

Still open/bounded after this round:

- Terminal evidence truthfulness (A3); legacy raw completion/abort/eviction escape hatch; API-server/fake-client UID precondition enforcement assumption for O3.6.
- Hidden slice occupancy without the opt-in channel; opt-in declared freshness; single-writer file journal vs multi-host HA.
- Owner-cluster etcd/TLS/ACL/shared audit/backup (G-26); real kube-scheduler conformance and device enforcement (G-30); real telemetry (G-16); real GPU/MIG/DRA (G-05); read-only cluster validation (G-04); upstream comparison (G-06).
- Registry/digest deployment (G-07); durable raw logs/evidence storage (G-101); tamper-evident audit/rate limits/full RBAC (G-100); multi-replica config/rotation/full RBAC (G-105).
- G-106 stays `in-progress`.

## 4. Research plan and thesis structure mapping

The official schedule and provenance rules are in [thesis-alignment-2026-12.md](thesis-alignment-2026-12.md). The repository only holds active-repo material; external task-book/opening-report/thesis files are not edited here.

The owner-approved topic/title correction is recorded in [ADR 0025](../adr/0025-closure-alignment-activation-clock-reset-identity-and-two-phase-flow.md); the approved external title remains authoritative and is not replaced by a mechanism-first slogan in repository claims.

**2026-11-19—12-05 选题与预研**

- Local work: Archive research corpus, pain points, scheduler comparisons; archive is frozen at commit `6e7bbd63` (`r84-partition-readability`) and cited only as archive evidence.
- Owner-gated / non-claim: No archive number is promoted into active evidence (G-31/G-32 scope decisions).

**12-06—12-14 开题与总体设计**

- Local work: Task book/opening report submitted outside the repo; active reference core and local deployment assets already exist.
- Owner-gated / non-claim: External DOCX edits and submission remain owner work.

**12-15—2027-01-31 事实层与评分层**

- Local work: Truth audit, formal contract C1–C5, proof-obligation ledger A1–A7/O3.6, models v1–v7, refinement v1–v4, closure matrix, OS process restart/fault-injection tests, restart-v2 observation, reset fault matrix, two-phase local flow adapter, 45-artifact deterministic evidence/repro, comparison foundation, opt-in CUSUM/trust libraries, negative-results ledger.
- Owner-gated / non-claim: Live telemetry (G-16), read-only cluster validation (G-04), real GPU/MIG (G-05), real-cluster conformance (G-30) remain owner-gated; upstream comparison (G-06) has an offline harness and empty result table only.

**02-01—03-15 机制增强与实验矩阵**

- Local work: Strict enforcement closure: terminal evidence/two-phase eviction, atomic activation/device revalidation, durable strict policy, hold-safe planning/strict hard-end, measured-slice opt-in channel, reservation controller/runtime, DRA preallocation/adoption, strict-evidence CLI/Helm guards. Scope decisions keep archive split/multi-leg frozen.
- Owner-gated / non-claim: Real provider/NVIDIA DRA/CDI integration, real kube-scheduler/custom-scheduler conformance, and owner-cluster etcd two-replica validation are open/owner-gated.

**03-16—04-30 评估与收尾**

- Local work: Evidence pages, frozen CSV/repeat/sidecar pinning, 45-artifact deterministic byte reproduction across the experiment inventory, negative/cost ledger, controller-loop/restart/reset-fault/closure matrix, OS process restart/fault-injection tests, assessment and contribution/closure synthesis, midterm-ready local material.
- Owner-gated / non-claim: Real-environment evaluation, owner-cluster etcd/TLS/ACL, registry/digest deployment (G-07), durable raw-log storage (G-101), and security certification remain open/owner-gated.

**05-01—06-10 论文与答辩**

- Local work: Provenance/claim matrix in [thesis-alignment-2026-12.md](thesis-alignment-2026-12.md), active-vs-archive policy, and this synthesis page give claim-level sources and boundaries.
- Owner-gated / non-claim: Owner edits the Chinese thesis and task-book materials outside the repository, defense, and open-source/registry preparation; no archive/active number mixing, no real-cluster/GPU/HA/registry/security claim.

### 4.1 Thesis-section evidence anchors

| Thesis/defense part | Repository anchor | Required qualification |
|---|---|---|
| Problem and related work | [related-work.md](../comparisons/related-work.md); [thesis-alignment-2026-12.md](thesis-alignment-2026-12.md) §3 | Nearest work is verified; the claim is contract integration and closure, not first identification. |
| Formal contract | [formal-contract.md](formal-contract.md); [proof-obligations.md](proof-obligations.md) | C1–C5/A1–A7 are proof sketches plus bounded checks; no machine proof; legacy defaults are separated from opt-in strict behavior. |
| Mechanism design and implementation | This page §1.3; [end-to-end-flow.md](end-to-end-flow.md); ADRs 0013–0026 | Local/reference implementation with explicit opt-in flags; adapter/DRA/controller production deployment is not claimed. |
| Experiments and evaluation | Evidence ladder in §2; all linked evidence pages; [negative-results.md](negative-results.md) | Results are synthetic/local/fixture-level; negative and cost findings stay alongside positive ones; upstream comparison table is empty. |
| Boundaries and future work | [gap-register.md](../operations/gap-register.md); [completion-roadmap.md](../operations/completion-roadmap.md) | G-26/G-106 are `in-progress`; G-100/G-101/G-105 are `open`; G-04/G-05/G-06/G-07/G-16/G-30 are `blocked (owner)`; no production-readiness claim. |

## 5. Reproduce

```bash
go test -race -count=1 ./experiments/contract-model-v5 ./experiments/contract-model-v6 ./experiments/contract-model-v7 ./experiments/contract-refinement-v2 ./experiments/contract-refinement-v4 ./experiments/contract-closure-matrix
go run ./experiments/contract-model-v6 -out experiments/contract-model-v6/data/contract-model-v6.csv
go run ./experiments/contract-model-v7 -out experiments/contract-model-v7/data/contract-model-v7.csv
go run ./experiments/contract-refinement-v4 -out experiments/contract-refinement-v4/data/contract-refinement-v4.csv
go run ./experiments/contract-closure-matrix -out experiments/contract-closure-matrix/data/contract-closure-matrix.csv
(cd plugins/kube-scheduler && go test -tags k8s -count=1 -run '^TestControllerResetFaultMatrix$' ./cmd/reservation-controller)
bash hack/verify-evidence-repro.sh
bash hack/verify-links.sh
go test ./test/provenance
```

Experiment READMEs are outside the MkDocs docs tree and are linked in this page as GitHub `blob/dev` URLs: [contract-model-v5][m-v5], [contract-model-v6][m-v6], [contract-model-v7][m-v7], [contract-refinement-v2][r-v2], [contract-refinement-v4][r-v4], [controller-reset-faults][c-rf], [controller-admission-restart-v2][c-r2], and [contract-closure-matrix][c-matrix].

[m-v5]: https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/dev/experiments/contract-model-v5/README.md
[m-v6]: https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/dev/experiments/contract-model-v6/README.md
[m-v7]: https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/dev/experiments/contract-model-v7/README.md
[r-v2]: https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/dev/experiments/contract-refinement-v2/README.md
[r-v4]: https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/dev/experiments/contract-refinement-v4/README.md
[c-rf]: https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/dev/experiments/controller-reset-faults/README.md
[c-r2]: https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/dev/experiments/controller-admission-restart-v2/README.md
[c-matrix]: https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/dev/experiments/contract-closure-matrix/README.md
