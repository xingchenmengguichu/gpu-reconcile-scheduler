# Proof-obligation and assumption ledger

> Status: maintained contract ledger ｜ last updated: 2026-12-22.
>
> This page maps the prose proof sketches in
> [formal-contract.md](formal-contract.md) to explicit assumptions, executable
> checks, and remaining boundaries. It is an audit aid, not a machine-checked
> proof or a production assurance report. Bounded model rows are in
> [contract-model-v4](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/dev/experiments/contract-model-v4/README.md),
> [contract-model-v5](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/dev/experiments/contract-model-v5/README.md),
> [contract-model-v6](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/dev/experiments/contract-model-v6/README.md),
> and [contract-model-v7](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/dev/experiments/contract-model-v7/README.md);
> concrete API traces are in
> [contract-refinement](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/dev/experiments/contract-refinement/README.md),
> [contract-refinement-v2](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/dev/experiments/contract-refinement-v2/README.md),
> [contract-refinement-v3](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/dev/experiments/contract-refinement-v3/README.md),
> and [contract-refinement-v4](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/dev/experiments/contract-refinement-v4/README.md);
> the local cross-layer matrix is in
> [contract-closure-matrix](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/dev/experiments/contract-closure-matrix/README.md).
> Decision context: [ADR 0024](../adr/0024-contract-closure-v5-and-full-chain-evidence.md).
> The synthesis of contribution, evidence method, and full-chain completeness is
> in [contribution-and-closure.md](contribution-and-closure.md).

## Current snapshot (2026-12-22)

- **Ledger size:** 7 assumptions (A1–A7) and 24 obligations across C1–C5
  (O1.1–O1.7, O2.1–O2.5, O3.1–O3.6, O4.1–O4.3, O5.1–O5.3).
- **Evidence surface:** bounded contract models v1–v7, concrete refinement
  traces v1–v4, the local closure matrix, and production package tests. The
  newest entries are O3.4–O3.6 (reset identity, two-phase flow, and deletion
  UID preconditions); O1.6–O1.7 cover commit-clock activation and strict
  measured-slice checks.
- **What is not claimed:** none of these rows is a machine-checked proof, a
  real-cluster/GPU/MIG validation, an HA guarantee, or a security
  certification. Each row's **Boundary** states its exact limit.

## How to read this ledger

1. Find the obligation ID (O*.*) in its C1–C5 section table; the table gives
   the statement and implementation entry point.
2. Read the matching bullet below the table for **Checks** (tests or
   experiments that pin the behavior), **Model / refinement** (bounded model or
   concrete trace rows), and **Boundary** (what remains unclaimed).
3. Assumptions A1–A7 are ledger-local refinements of formal-contract §2.1; the
   mapping is stated in §1 below.
4. A row is a mapping and audit aid, not a replacement for the prose proof
   sketch and limits in [formal-contract.md](formal-contract.md).

## 1. Assumptions

These assumptions are environment obligations. A deployment that does not
provide them is outside the stated contract; a local test that assumes them
must say so. IDs A1–A7 below are ledger-local refinements of the formal-contract
assumptions: A1 refines Clock (formal A2), A2 refines Measurement (formal A3),
A3 refines evidence honesty (formal A6), A4 refines exact-device identity
(formal A5), A5 refines Authority (formal A1), A6 refines Progress (formal A4),
and A7 records the bounded-model boundary (formal §5–6).

| ID | Assumption | Where it is used |
|---|---|---|
| A1 | A lease's clock is non-regressing for per-lease transitions; the writer checks `StartMillis`, `LastActiveMillis`, and `ActivationMillis`. | `pkg/lease` transition checks, activation-window checks; deterministic local clocks in `contract-closure-matrix` |
| A2 | Card/telemetry samples are truthful observations of their own channel and carry a valid sample clock. Declared and measured channels may have separate sample times. | `pkg/reconcile`, `pkg/lease.EffectiveCard`, `pkg/admission` |
| A3 | Terminal evidence is truthful: `PodGone` and `DeviceReleased` describe real external facts, with `ObservedAtMillis` in the lease lifetime. Observed Pod UID and allocated-claim state used by reset identity checks are likewise truthful external facts under this same assumption; Kubernetes deletion UID preconditions (O3.6) also assume the API server or local fake client enforces `DeleteOptions.Preconditions.UID` atomically at delete time. | `pkg/lease/evidence.go`, `pkg/preempt`, `pkg/admission`, reservation-controller reset identity checks |
| A4 | Exact-device and ResourceClaim/Pod identity values are unique under the deployment's ownership rules. | `pkg/admission`, `pkg/dra`, `plugins/dra-driver` |
| A5 | File mode is single-writer on one host with an advisory lock and revision CAS; etcd mode assumes a linearizable etcd, monotonic election terms, and honest session expiry. | `pkg/lease/journal.go`, `backends/etcd`; v5 `commit_uncertain_retry` (single durable record, not consensus/etcd); `contract-closure-matrix` reopen (temp file only) |
| A6 | Controller progress assumes a bounded, fair reconcile loop: each due request is served in bounded turns, timeout/observation events eventually occur, and no unbounded external work blocks a pass. | reservation-controller, `experiments/contract-model-v4/fair_progress.go`, `experiments/controller-loop`, `experiments/controller-admission-restart`; v5 adds no liveness result and the closure matrix excludes C4 long-run progress |
| A7 | Evidence and model inputs are bounded and fail closed when limits are exceeded; Go models enumerate finite abstractions rather than production executions. | all `experiments/contract-model-*` |

**Failure boundaries**

- **A1** — A restarted writer with a globally regressed clock is not prevented by a journal-wide watermark; operators must keep a monotonic clock or reconcile explicitly. v5/v6 models use no real clocks or wall time (v6 commit-clock values are discrete abstractions).
- **A2** — Forged telemetry is out of scope; `pkg/trust` remains opt-in and is not called by the default path.
- **A3** — A caller that lies is not detected by the lease store. Missing/incomplete/invalid evidence is rejected in strict mode; reset identity safety (O3.5) does not add a new trust assumption and assumes observed UIDs/allocations are truthful. Deletion UID-precondition safety (O3.6) additionally relies on API server/fake-client atomic UID-precondition enforcement; no real API server/cluster validation is claimed.
- **A4** — Static ownership checks are only a deployment contract, not a shared atomic occupancy authority across independent systems.
- **A5** — Multi-host file mode, network partitions without etcd, and owner-cluster two-replica HA are not claimed. The v5 retry model does not model etcd membership, real consensus, or HA; closure-matrix reopen is not an OS crash or HA failover.
- **A6** — No general starvation-freedom, real-time SLA, kubelet latency, or cluster-controller fairness guarantee. Fairness remains an assumption, not a theorem for real controllers.
- **A7** — The models are not production code model checking, and TLA+/Alloy/Coq toolchains are not part of this repository.


## 2. C1 — Binding-time safety

| Obligation | Statement | Implementation |
|---|---|---|
| O1.1 | Freshness, negative values, future samples, and margin checks reject before bind. | `pkg/reconcile` (`Gate.Check`), admission decision clock |
| O1.2 | Declared feasibility and measured fit are both required; score cannot override a hard rejection. | `pkg/feasibility`, `pkg/scoring`, `pkg/placement` |
| O1.3 | Declared and measured overlays use independent sample clocks; a lease reflected in one channel is not assumed reflected in the other. | `pkg/lease` (`EffectiveCard`, `OverlaysCardSnapshot`) |
| O1.4 | Activation revalidates gate, feasibility, device binding, and card state under the store writer lock, not in a check-then-mutate gap. | `pkg/lease` (`Store.ActivateWithCheck`), `pkg/admission` (`Handler.checkFreshActivationAt`) |
| O1.5 | Strict freshness/activation/activation-window/slice options cannot be combined with a disabled gate. | `pkg/admission` (`NewHandler`), `pkg/extender` (`validateFreshnessOptions/state/gateForState`), Helm template validation |
| O1.6 | Activation freshness, scheduled/hard-end window checks, clock regression, and recorded activation/active timestamps use one commit clock sampled once inside the store writer lock; `/activate` passes its clock through `TransitionOptions.Now` to `ActivateWithCheckAt`, and a matching `RequestID` replay returns before resampling the clock or rerunning the check. | `pkg/lease` (`Store.ActivateWithCheckAt`, `TransitionOptions.Now`), `pkg/admission` (`Handler.transition`/`checkFreshActivationAt`) |
| O1.7 | Under opt-in `RequireSliceAccounting`, unknown measured slice occupancy and negative or out-of-range values fail closed at gate/activation checks; legacy gates ignore the optional measured-slice fields. | `pkg/reconcile` (`Gate.Check`), `pkg/admission` (`checkFreshActivationAt`) |

**Checks, model mapping, and boundary**

- **O1.1**
  - Checks: `pkg/reconcile/*_test.go`, `pkg/admission` decision tests
  - Model / refinement: `evidence/telemetry-queue.md`, `evidence/binding-freshness.md`
  - Boundary: Synthetic/loopback inputs only.
- **O1.2**
  - Checks: `pkg/feasibility`, `pkg/scoring`, `pkg/placement` tests
  - Model / refinement: `evidence/gap-sweep.md`, `evidence/comparison-matrix.md`
  - Boundary: No real scheduler/device enforcement claim.
- **O1.3**
  - Checks: `pkg/lease/cards_dual_channel_test.go`
  - Model / refinement: `contract-model-v4/dual_channel`; `contract-refinement/dual_channel_declared_older`
  - Boundary: One-card overlay study; no telemetry source discovery.
- **O1.4**
  - Checks: `pkg/lease/activation_check_test.go`, `pkg/admission/activation_device_test.go`, `fresh_activation_test.go`; `controller-admission-restart`
  - Model / refinement: `contract-model-v4/activation_revalidation`; `contract-model-v5/activation_interleaving` (3 interleaving mutants detected); `contract-refinement/strict_activation_device_revalidation`; `contract-closure-matrix` `stale_activation_replan`/`strict_clean_reopen`
  - Boundary: Fake/local sources; v5 checks generation 1..2 check/commit interleaving; closure matrix is loopback HTTP/file journal only; no real kubelet/DRA device inventory.
- **O1.5**
  - Checks: `pkg/admission/strict_gate_validation_test.go`, `pkg/extender/freshness_test.go`, `hack/verify-chart.sh`
  - Model / refinement: `contract-model-v4/strict_config`; `contract-refinement/gate_disabled_with_strict_config`
  - Boundary: Helm render only; strict terminal-evidence CLI/Helm combination guards are tracked in O3.4; no cluster deployment claim.
- **O1.6**
  - Checks: `pkg/lease/activation_commit_clock_test.go`, `pkg/admission/activation_commit_clock_test.go`, `pkg/admission/fresh_activation_test.go`
  - Model / refinement: `contract-model-v6/activation_commit_clock` (4 mutants detected); `contract-refinement-v4` freshness/scheduled-window/hard-window/replay contract rows and legacy controls; `contract-closure-matrix` stale activation replan
  - Boundary: Temporary file store and in-process HTTP recording; lock wait is deterministic and channel-synchronized, not a real wall-clock jump; no network/kubelet/cluster.
- **O1.7**
  - Checks: `pkg/reconcile/slice_accounting_test.go`, `pkg/extender/slice_accounting_test.go`, `pkg/admission/fresh_activation_test.go`
  - Model / refinement: `contract-model-v6/activation_slice_accounting` (4 negative arms detected); `contract-refinement-v4` strict-slice contract and legacy control rows; `contract-refinement-v2/slice_accounting_fail_closed` (+ legacy control)
  - Boundary: Opt-in and dependent on supplied measured fields; no real telemetry source discovery; legacy default retains the hidden-slice fail-open boundary.


## 3. C2 — Allocation non-reinterpretation

| Obligation | Statement | Implementation |
|---|---|---|
| O2.1 | Live allocation, claim, claim UID, exact device, and partition identity are unique; restore rejects duplicates across live records. | `pkg/lease` create checks and `Manager.restore` |
| O2.2 | DRA pool generation replacement keeps stale claims as device blockers until explicit release/unprepare. | `pkg/dra` (`Allocator.ReplacePool`, `staleDeviceOwners`, `allocatePinned`) |
| O2.3 | Replay of a terminal transition cannot alter persisted evidence; mismatching/incomplete supplied evidence is rejected. | `pkg/lease` (`Store.transition` replay branch) |
| O2.4 | Pending exact-device leases are protected from idle reclaim structurally, independent of lifecycle source spelling. | `pkg/lease` (`Manager.ReclaimWithOptions`) |
| O2.5 | Etcd writers must match term, election session, and state `ModRevision`; stale/fenced writers cannot mutate committed state. | `backends/etcd`, `pkg/lease` (`SnapshotBackend`) |

**Checks, model mapping, and boundary**

- **O2.1**
  - Checks: `pkg/lease/restore_conflict_test.go`, identity/conflict tests
  - Model / refinement: `contract-model-v4/restore_conflict`; `contract-refinement/restore_duplicate_live_device`; `contract-refinement-v3/restore_conflict_live_identity`
  - Boundary: Terminal history may repeat old identities; only live leases are constrained.
- **O2.2**
  - Checks: `pkg/dra/wave_b_test.go` (`TestReplacePool...`)
  - Model / refinement: `contract-model-v4/replacepool_stale`; `contract-refinement/dra_replacepool_stale_block`
  - Boundary: In-memory DRA core; no real kubelet/CDI hardware claim.
- **O2.3**
  - Checks: `pkg/lease/replay_evidence_test.go`
  - Model / refinement: `contract-model-v4/replay_evidence`; `contract-refinement/replay_evidence_mismatch`
  - Boundary: Payload-less retries remain idempotent and leave stored evidence untouched.
- **O2.4**
  - Checks: `pkg/lease/reclaim_device_test.go`
  - Model / refinement: `contract-model-v4/pending_reclaim`; `contract-refinement/pending_exact_device_reclaim`
  - Boundary: Legacy card-level pending leases keep the timer path.
- **O2.5**
  - Checks: local real-etcd fencing/takeover tests, `TestEtcdHADrillAgainstRealEtcd`
  - Model / refinement: `contract-model-v4/etcd_fencing`; `evidence/etcd-ha.md`
  - Boundary: Single-node local etcd evidence only; v5 `commit_uncertain_retry` abstracts one durable record and closure-matrix has no etcd; owner-cluster two-replica validation remains open (G-26).


## 4. C3 — Terminal occupancy and conservation

| Obligation | Statement | Implementation |
|---|---|---|
| O3.1 | An active lease terminalizes only with a valid terminal exit and, in strict mode, complete in-lifetime evidence; capacity returns once. | `pkg/lease/evidence.go`, `Manager.ClaimWithEvidence`, `Store.CompleteWithEvidence/AbortWithEvidence` |
| O3.2 | Strict policy is durable: enabling it persists before any later mutation and survives reopen without mutation. | `pkg/lease` (`Store.SetRequireTerminalEvidence`, persistent journal write) |
| O3.3 | Two-phase eviction and snapshot persistence never return capacity before the terminal transition is durable and never resurrect a terminal lease from a stale/corrupt snapshot. | `pkg/preempt/two_phase.go`, `snapshot_store.go` |
| O3.4 | Pre-activation reset waits for Pod disappearance and refuses to delete an allocated claim; strict terminal-evidence CLI/Helm combinations fail fast unless explicitly scoped to `pod-only`. | `plugins/kube-scheduler/cmd/reservation-controller` (`resetPreActivationHold`/`ClaimRuntime.DeleteClaim`); `plugins/kube-scheduler/cmd/lease-controller` explicit `-device-release-observer`; Helm admission/leaseController combination validation |
| O3.5 | After a crash between Pod creation and UID persistence, or same-name Pod reuse with a new UID, reset fails closed on an absent/mismatched persisted UID; it never deletes the wrong Pod, never deletes an allocated claim, and never drops the request/booking; pending lease/claim/booking stay intact until Pod disappearance and safe claim state. | `reservation-controller` `resetPreActivationHold`/`ClaimRuntime.DeleteClaim`; `pkg/lease` pending/terminal state rules |
| O3.6 | Destructive Kubernetes deletes of bound Pods or ResourceClaims (including preallocation cleanup) must carry the non-empty observed/captured UID as `DeleteOptions.Preconditions.UID`; absent or mismatched UID fails closed without issuing a delete, a same-name replacement with a new UID conflicts and survives, and no path falls back to delete-by-name. | `plugins/kube-scheduler/cmd/reservation-controller/runtime.go` (`StopPod`/`DeleteClaim`/`CancelHold`), `plugins/kube-scheduler/claim/runtime.go` (`Preallocator` cleanup) |

**Checks, model mapping, and boundary**

- **O3.1**
  - Checks: `pkg/lease/evidence_test.go`, `strict_refinement_test.go`; reservation controller/loopback tests; `pkg/admission/process_restart_test.go`
  - Model / refinement: `contract-model-v4/evidence_bounds`, `recovery_capacity`; `contract-model-v5/preempt_two_phase_crash`; `contract-refinement/strict_evidence_completion`; `contract-refinement-v2/strict_evidence_completion` (+ legacy control); `contract-refinement-v3/recovery_capacity_terminal_durable`, `evidence_bounds_zero_or_future` (+ legacy controls); `contract-closure-matrix` `strict_evidence`/`strict_evidence_gate`
  - Boundary: Truthfulness of caller evidence is assumed (A3); closure matrix is loopback/file-journal only; OS kill test is a local subprocess test, not HA.
- **O3.2**
  - Checks: `pkg/lease/strict_refinement_test.go` (`...WithoutMutation`)
  - Model / refinement: `contract-model-v4/durable_policy`; `contract-refinement/strict_policy_reopen_without_mutation`; `contract-closure-matrix` `restart_reopen`
  - Boundary: Etcd/file backend durability follows A5; closure-matrix reopen is a local temp journal, not an OS crash.
- **O3.3**
  - Checks: `pkg/preempt/strict_two_phase_test.go`, snapshot tests
  - Model / refinement: `contract-model-v4/eviction_snapshot`, `window_terminal`; `contract-model-v5/preempt_two_phase_crash` (3 crash/order mutants detected); `contract-refinement-v2/eviction_evidence_order`; `contract-refinement-v3/eviction_snapshot_restart`; `contract-closure-matrix` `eviction_evidence_order`
  - Boundary: External eviction API remains caller-owned; TOCTOU to a real eviction hook is outside local proof; v5 crash timing is a finite abstraction, not an OS-crash test.
- **O3.4**
  - Checks: `runtime_test.go` (Pod deleting/allocated claim reject/safe reset), `reset_fault_test.go` (StopPod/DeleteClaim/Unreserve/ResetToPlanned fault injection and `resetting` crash marker), `lease-controller/strict_evidence_test.go`, `hack/verify-chart.sh`
  - Model / refinement: `contract-model-v6/reservation_reset_identity` (bounded identity abstraction, not a Kubernetes API model); `contract-model-v5/preempt_two_phase_crash` (durability/deletion precondition analogue only)
  - Boundary: Fake controller/Kubernetes clients, local flow adapter, and Helm render only; no deployed two-phase controller; device-bound leases are owned by DRA unprepare; no real kubelet/claim API or cluster test.
- **O3.5**
  - Checks: `runtime_test.go` (Pod deleting wait, UID mismatch/allocated claim rejection, safe reset after claim release), `reset_fault_test.go` (StopPod/DeleteClaim/Unreserve/ResetToPlanned fault injection and `resetting` convergence)
  - Model / refinement: `contract-model-v6/reservation_reset_identity` (delete-pod-by-name, delete-allocated-claim, drop-request mutants detected)
  - Boundary: Observed Pod UIDs and claim allocation state are truthful under unchanged A3; fake clients/local flow adapter only; no real kubelet/apiserver cluster or deployed controller claim; the bounded model is a finite abstraction, not production model checking.
- **O3.6**
  - Checks: `plugins/kube-scheduler/cmd/reservation-controller/reset_identity_test.go`, `plugins/kube-scheduler/claim/claim_test.go` (local fake clients with UID-precondition delete simulation)
  - Model / refinement: `contract-model-v7/pod_delete_precondition`, `contract-model-v7/claim_delete_precondition`, `contract-model-v7/claim_cleanup_precondition` (6 mutants each detected); [contract-model-v7 evidence](../../evidence/contract-model-v7.md)
  - Boundary: Library/local fake-client contract only; assumes the Kubernetes API server or fake client enforces `DeleteOptions.Preconditions.UID` atomically; no real API server, kubelet, watch cache, admission webhook, or cluster validation claim; bounded finite abstraction, not production model checking or a machine proof.


## 5. C4 — Conditional progress

| Obligation | Statement | Implementation |
|---|---|---|
| O4.1 | A bounded reservation controller loop reaches terminal/replan progress under fair turns and timeout; omitted replan/cancel/evidence follow-through is detected. | `plugins/kube-scheduler/cmd/reservation-controller`, `pkg/reservation` (`Queue`) |
| O4.2 | Strict activation rejection resets/replans safely rather than dropping the request or releasing active capacity incorrectly. | `plugins/kube-scheduler/cmd/reservation-controller` lifecycle/control paths; admission client error classification |
| O4.3 | Two-phase execution path: eviction/release submits intent, keeps occupancy held, observes PodGone and DeviceReleased in either order, persists the terminal transition, and only then returns capacity or allows rebinding; partial/out-of-order/stale-snapshot observations never release early or resurrect a terminal victim. | `pkg/preempt/two_phase.go`, `pkg/preempt/lifecycle.go`, `pkg/preempt/snapshot_store.go`, `pkg/flow/flow.go` (local flow adapter boundary) |

**Checks, model mapping, and boundary**

- **O4.1**
  - Checks: `pkg/reservation` tests, `pkg/admission` strict tests, controller tests
  - Model / refinement: `contract-model-v4/fair_progress`; `experiments/controller-loop`, `experiments/controller-admission-restart`; v5 models add no liveness result and the closure matrix explicitly excludes C4 long-run progress
  - Boundary: Fairness is an assumption (A6), not a theorem for real cluster controllers.
- **O4.2**
  - Checks: `controller_test.go`, `hold_safe_test.go`, `controller_admission_restart`, `reset_fault_test.go`
  - Model / refinement: `evidence/controller-loop.md`, `evidence/controller-admission-restart.md`; `contract-closure-matrix` `stale_activation_replan` (admission-level 409/unreserve/replan); `contract-refinement-v2` strict/hold rows; `reset_fault_test.go` `resetting` marker convergence
  - Boundary: Fake runtime/loopback HTTP; closure matrix is admission HTTP/file journal without controller runtime; no real Pod/claim or cluster.
- **O4.3**
  - Checks: `pkg/preempt/strict_two_phase_test.go`, `pkg/preempt/two_phase_test.go`, `pkg/preempt/lifecycle_test.go`
  - Model / refinement: `contract-model-v5/preempt_two_phase_crash` (3 crash/order mutants detected); `contract-refinement-v2/eviction_evidence_order`; `contract-refinement-v3/eviction_snapshot_restart`; `contract-closure-matrix` `eviction_evidence_order`
  - Boundary: Library plus local flow adapter only; no deployed two-phase controller, real eviction hook, kubelet/apiserver, or cluster; external Eviction API/TOCTOU remains caller-owned. This is a safety/order obligation and does not strengthen conditional C4 liveness.


## 6. C5 — Reservation and time-window semantics

| Obligation | Statement | Implementation |
|---|---|---|
| O5.1 | Activation rejects early (`now < Start`) and at/after scheduled or hard end when strict/window enforcement is enabled, evaluated at the commit clock sampled once under the writer lock. | `pkg/lease` (`ActivateWithOptions`/`ActivateWithCheckAt`, `TransitionOptions.Now`), `pkg/admission` handler, `plugins/kube-scheduler/cmd/reservation-controller` |
| O5.2 | Active hard-ended leases stay occupied until terminalization, not just until their planned end. | `pkg/placement/window.go`, controller lifecycle/planner |
| O5.3 | Hold-safe planning includes hold and execution windows; strict hard end retains active occupancy until evidence. | `pkg/placement`, `reservation-controller` |

**Checks, model mapping, and boundary**

- **O5.1**
  - Checks: `pkg/lease/identity_lifecycle_test.go`, `pkg/lease/activation_commit_clock_test.go`, `pkg/admission/strict_enforcement_test.go`, `pkg/admission/activation_commit_clock_test.go`
  - Model / refinement: `contract-model-v4/activation_window`; `contract-model-v6/activation_commit_clock` (window mutants detected); `contract-refinement/activation_window_bounds`; `contract-refinement-v4` scheduled/hard-window contract and entry-clock control rows; `contract-closure-matrix` `strict_hard_end_restart`
  - Boundary: No real wall-clock or future-telemetry validation claim; deterministic lock-wait tests only.
- **O5.2**
  - Checks: `pkg/placement` tests, controller tests
  - Model / refinement: `contract-model-v4/window_terminal`; `contract-refinement-v2/strict_hard_end_projection` (+ legacy control); `contract-refinement-v3/placement_terminal_capacity_projection`; `contract-closure-matrix` `strict_hard_end_window`
  - Boundary: Planner pre-start overlap remains documented as a separate assignment/planning boundary.
- **O5.3**
  - Checks: `pkg/placement/window_optin_test.go`, `hold_safe_test.go`
  - Model / refinement: `contract-model-v5/hold_interval_planning` (mutant + legacy control detected); `contract-refinement-v2` hold-interval and strict-hard-end rows; `contract-closure-matrix` `strict_hard_end_restart`; `evidence/hold-safe.md`, `evidence/strict-hard-end.md`
  - Boundary: Cost/negative results are retained (see negative-results); v5 hold model is a planning-rule profile, not a multi-request scheduler; the legacy hold-interval boundary remains unchanged (only opt-in `RespectHoldIntervals` closes it), and activation-commit-clock changes do not alter legacy C5 semantics.


## 7. Model history and tooling boundary

- Frozen v2/v3 CSVs, hashes, and sidecars remain historical evidence and are
  not rewritten. Audit found gaps in their abstractions (capacity return before
  durable terminal, active hard-ended window release, categorical evidence
  bounds, incomplete progress fairness); `contract-model-v4` models corrected
  rules and adds the new mutation/progress/etcd cases. v4 does not retroactively
  change v2/v3 results.
- `contract-model-v5` adds 4 bounded models / 14 rows (4 contract arms zero
  violations; 10 negative-control arms detected: nine constructed mutants plus
  one legacy hold-interval control): activation interleaving across
  snapshot/device generations, two-phase preemption crash durability,
  commit-uncertain retry over one durable record, and hold-interval planning.
  The hold model is a single planning-rule profile, not a multi-request
  scheduler; the commit model is not consensus or etcd; no real clocks, GPU,
  DRA, or external services are modeled. Frozen v2/v3/v4 artifacts remain
  unchanged, and v5 does not retroactively change them.
- `contract-refinement-v2` adds 10 fixed exported-API traces (6 contract rows
  matching their abstract labels; 4 legacy negative controls detected) across
  strict hard end, hold-safe planning, two-phase eviction ordering, DRA stale
  generation release, measured-slice fail-closed accounting, and strict
  terminal-evidence completion. It is a fixed trace matrix, not exhaustive
  refinement checking; frozen v1 traces remain unchanged.
- `contract-refinement-v3` adds 7 fixed exported-API traces (5 contract rows
  matching their abstract labels; 2 legacy negative controls detected) across
  durable recovery capacity, terminal-evidence timestamp bounds, two-phase
  eviction snapshot restart, live restore identity conflicts, and terminal
  placement capacity projection. It is fixed local traces only; frozen v1/v2
  remain unchanged.
- `contract-model-v6` adds 3 bounded models / 14 rows (3 contract arms zero
  violations; 11 negative-control arms detected: 10 constructed mutants plus 1
  legacy measured-slice control) across `activation_commit_clock` (entry vs
  commit clock for freshness/window), `activation_slice_accounting` (strict
  known/unknown/negative/shortfall), and `reservation_reset_identity` (missing
  UID, same-name new-UID reuse, allocated claim, dropped request). It is a
  finite abstraction with no wall-clock, GPU, DRA, etcd, or cluster behavior;
  frozen v2–v5 artifacts remain unchanged.
- `contract-model-v7` adds 3 bounded models / 21 rows (3 contract arms zero
  violations; 18 negative-control arms detected: six constructed mutants per
  model) across `pod_delete_precondition`, `claim_delete_precondition`, and
  `claim_cleanup_precondition`: observed old UID, empty UID fail-closed,
  same-name new-UID replacement before/after observation, conflict
  fail-closed, required old-object deletion, and UID-precondition versus
  delete-by-name. It is a library/local fake-client contract assumption (the
  API server or fake client enforces `DeleteOptions.Preconditions.UID`), not a
  real API server/cluster validation; frozen v2–v6 artifacts remain unchanged.
- `contract-refinement-v4` adds 9 fixed exported-API traces (5 contract rows
  matching their abstract labels; 4 legacy/entry-clock/negative controls
  detected) across commit-time activation freshness, scheduled/hard activation
  window, strict measured-slice unknown/negative accounting, and activation
  replay idempotency. It uses temporary files and in-process handler recording
  only, does not invoke unmerged controller changes, and leaves frozen v1–v3
  unchanged.
- `contract-closure-matrix` adds 4 scenarios × 3 seeds = 66 stage rows (all
  pass) across placement planning, loopback admission HTTP, file-journal
  reopen, stale activation replan, strict hard end, DRA generation replacement,
  and two-phase eviction evidence. It is loopback/temp-file/synthetic-DRA/
  in-memory-preemption evidence only; controller runtime and C4 long-run
  progress are covered separately by `controller-loop` and
  `controller-admission-restart`.
- The repository has no TLA+, Alloy, Coq/Lean, or Apalache dependency and does
  not claim machine-checked proofs. Adding such a toolchain and CI runner is a
  separate owner/tooling decision; the current executable evidence is Go BFS
  bounded models v1–v7, concrete API refinement traces v1–v4, the closure
  matrix, OS process-kill/restart and reservation fault-injection tests, and
  race/unit tests.
- Boundary summary after v7: C4 remains conditional liveness (no starvation,
  fairness, HA, or deployed-controller progress guarantee), C5 retains the
  legacy hold-interval planning boundary (only opt-in `RespectHoldIntervals`
  validates it), and A3 evidence honesty is unchanged. The two-phase execution
  path remains a library plus local flow adapter obligation; no deployed
  two-phase controller or real-cluster claim is added. O3.6 deletion
  UID-precondition safety is a library/local fake-client contract that assumes
  API server or fake-client enforcement of `DeleteOptions.Preconditions.UID`;
  no real API server/cluster validation is claimed, and none of the new
  models/traces is a machine-checked proof.

## 8. Reproduce

```bash
go test -race -count=1 ./pkg/lease ./pkg/admission ./pkg/dra ./pkg/extender ./experiments/contract-model-v4 ./experiments/contract-model-v5 ./experiments/contract-model-v6 ./experiments/contract-model-v7 ./experiments/contract-refinement ./experiments/contract-refinement-v2 ./experiments/contract-refinement-v3 ./experiments/contract-refinement-v4 ./experiments/contract-closure-matrix
go run ./experiments/contract-model-v5 -out experiments/contract-model-v5/data/contract-model-v5.csv
go run ./experiments/contract-model-v6 -out experiments/contract-model-v6/data/contract-model-v6.csv
go run ./experiments/contract-model-v7 -out experiments/contract-model-v7/data/contract-model-v7.csv
go run ./experiments/contract-refinement-v2 -out experiments/contract-refinement-v2/data/contract-refinement-v2.csv
go run ./experiments/contract-refinement-v3 -out experiments/contract-refinement-v3/data/contract-refinement-v3.csv
go run ./experiments/contract-refinement-v4 -out experiments/contract-refinement-v4/data/contract-refinement-v4.csv
go run ./experiments/contract-closure-matrix -out experiments/contract-closure-matrix/data/contract-closure-matrix.csv
cd plugins/kube-scheduler && go test ./cmd/lease-controller ./cmd/reservation-controller
```
