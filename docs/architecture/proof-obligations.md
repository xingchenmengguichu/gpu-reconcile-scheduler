# Proof-obligation and assumption ledger

> Status: maintained contract ledger ｜ last updated: 2026-12-22.
>
> This page maps the prose proof sketches in
> [formal-contract.md](formal-contract.md) to explicit assumptions, executable
> checks, and remaining boundaries. It is an audit aid, not a machine-checked
> proof or a production assurance report. Bounded model rows are in
> [contract-model-v4](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/dev/experiments/contract-model-v4/README.md); concrete
> API traces are in
> [contract-refinement](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/dev/experiments/contract-refinement/README.md).

## 1. Assumptions

These assumptions are environment obligations. A deployment that does not
provide them is outside the stated contract; a local test that assumes them
must say so. IDs A1–A7 below are ledger-local refinements of the formal-contract
assumptions: A1 refines Clock (formal A2), A2 refines Measurement (formal A3),
A3 refines evidence honesty (formal A6), A4 refines exact-device identity
(formal A5), A5 refines Authority (formal A1), A6 refines Progress (formal A4),
and A7 records the bounded-model boundary (formal §5–6).

| ID | Assumption | Where it is used | Failure boundary |
|---|---|---|---|
| A1 | A lease's clock is non-regressing for per-lease transitions; the writer checks `StartMillis`, `LastActiveMillis`, and `ActivationMillis`. | `pkg/lease` transition checks, activation-window checks | A restarted writer with a globally regressed clock is not prevented by a journal-wide watermark; operators must keep a monotonic clock or reconcile explicitly. |
| A2 | Card/telemetry samples are truthful observations of their own channel and carry a valid sample clock. Declared and measured channels may have separate sample times. | `pkg/reconcile`, `pkg/lease.EffectiveCard`, `pkg/admission` | Forged telemetry is out of scope; `pkg/trust` remains opt-in and is not called by the default path. |
| A3 | Terminal evidence is truthful: `PodGone` and `DeviceReleased` describe real external facts, with `ObservedAtMillis` in the lease lifetime. | `pkg/lease/evidence.go`, `pkg/preempt`, `pkg/admission` | A caller that lies is not detected by the lease store. Missing/incomplete/invalid evidence is rejected in strict mode. |
| A4 | Exact-device and ResourceClaim/Pod identity values are unique under the deployment's ownership rules. | `pkg/admission`, `pkg/dra`, `plugins/dra-driver` | Static ownership checks are only a deployment contract, not a shared atomic occupancy authority across independent systems. |
| A5 | File mode is single-writer on one host with an advisory lock and revision CAS; etcd mode assumes a linearizable etcd, monotonic election terms, and honest session expiry. | `pkg/lease/journal.go`, `backends/etcd` | Multi-host file mode, network partitions without etcd, and owner-cluster two-replica HA are not claimed. |
| A6 | Controller progress assumes a bounded, fair reconcile loop: each due request is served in bounded turns, timeout/observation events eventually occur, and no unbounded external work blocks a pass. | reservation-controller, `experiments/contract-model-v4/fair_progress.go`, `experiments/controller-loop`, `experiments/controller-admission-restart` | No general starvation-freedom, real-time SLA, kubelet latency, or cluster-controller fairness guarantee. |
| A7 | Evidence and model inputs are bounded and fail closed when limits are exceeded; Go models enumerate finite abstractions rather than production executions. | all `experiments/contract-model-*` | The models are not production code model checking, and TLA+/Alloy/Coq toolchains are not part of this repository. |

## 2. C1 — Binding-time safety

| Obligation | Statement | Implementation | Checks | Model / refinement | Boundary |
|---|---|---|---|---|---|
| O1.1 | Freshness, negative values, future samples, and margin checks reject before bind. | `pkg/reconcile.Gate.Check`, admission decision clock | `pkg/reconcile/*_test.go`, `pkg/admission` decision tests | `evidence/telemetry-queue.md`, `evidence/binding-freshness.md` | Synthetic/loopback inputs only. |
| O1.2 | Declared feasibility and measured fit are both required; score cannot override a hard rejection. | `pkg/feasibility`, `pkg/scoring`, `pkg/placement` | `pkg/feasibility`, `pkg/scoring`, `pkg/placement` tests | `evidence/gap-sweep.md`, `evidence/comparison-matrix.md` | No real scheduler/device enforcement claim. |
| O1.3 | Declared and measured overlays use independent sample clocks; a lease reflected in one channel is not assumed reflected in the other. | `pkg/lease.EffectiveCard`, `OverlaysCardSnapshot` | `pkg/lease/cards_dual_channel_test.go` | `contract-model-v4/dual_channel`; `contract-refinement/dual_channel_declared_older` | One-card overlay study; no telemetry source discovery. |
| O1.4 | Activation revalidates gate, feasibility, device binding, and card state under the store writer lock, not in a check-then-mutate gap. | `lease.Store.ActivateWithCheck`, `admission.Handler.checkFreshActivationAt` | `pkg/lease/activation_check_test.go`, `pkg/admission/activation_device_test.go`, `fresh_activation_test.go` | `contract-model-v4/activation_revalidation`; `contract-refinement/strict_activation_device_revalidation` | Fake/local sources; no real kubelet/DRA device inventory. |
| O1.5 | Strict freshness/activation/activation-window/slice options cannot be combined with a disabled gate. | `admission.NewHandler`, `extender.validateFreshnessOptions/state/gateForState`, Helm template validation | `pkg/admission/strict_gate_validation_test.go`, `pkg/extender/freshness_test.go`, `hack/verify-chart.sh` | `contract-model-v4/strict_config`; `contract-refinement/gate_disabled_with_strict_config` | Helm render only; no cluster deployment claim. |

## 3. C2 — Allocation non-reinterpretation

| Obligation | Statement | Implementation | Checks | Model / refinement | Boundary |
|---|---|---|---|---|---|
| O2.1 | Live allocation, claim, claim UID, exact device, and partition identity are unique; restore rejects duplicates across live records. | `pkg/lease` create checks and `Manager.restore` | `pkg/lease/restore_conflict_test.go`, identity/conflict tests | `contract-model-v4/restore_conflict`; `contract-refinement/restore_duplicate_live_device` | Terminal history may repeat old identities; only live leases are constrained. |
| O2.2 | DRA pool generation replacement keeps stale claims as device blockers until explicit release/unprepare. | `pkg/dra.Allocator.ReplacePool`, `staleDeviceOwners`, `allocatePinned` | `pkg/dra/wave_b_test.go` (`TestReplacePool...`) | `contract-model-v4/replacepool_stale`; `contract-refinement/dra_replacepool_stale_block` | In-memory DRA core; no real kubelet/CDI hardware claim. |
| O2.3 | Replay of a terminal transition cannot alter persisted evidence; mismatching/incomplete supplied evidence is rejected. | `pkg/lease.Store.transition` replay branch | `pkg/lease/replay_evidence_test.go` | `contract-model-v4/replay_evidence`; `contract-refinement/replay_evidence_mismatch` | Payload-less retries remain idempotent and leave stored evidence untouched. |
| O2.4 | Pending exact-device leases are protected from idle reclaim structurally, independent of lifecycle source spelling. | `pkg/lease.Manager.ReclaimWithOptions` | `pkg/lease/reclaim_device_test.go` | `contract-model-v4/pending_reclaim`; `contract-refinement/pending_exact_device_reclaim` | Legacy card-level pending leases keep the timer path. |
| O2.5 | Etcd writers must match term, election session, and state `ModRevision`; stale/fenced writers cannot mutate committed state. | `backends/etcd`, `pkg/lease.SnapshotBackend` | local real-etcd fencing/takeover tests, `TestEtcdHADrillAgainstRealEtcd` | `contract-model-v4/etcd_fencing`; `evidence/etcd-ha.md` | Single-node local etcd evidence only; owner-cluster two-replica validation remains open (G-26). |

## 4. C3 — Terminal occupancy and conservation

| Obligation | Statement | Implementation | Checks | Model / refinement | Boundary |
|---|---|---|---|---|---|
| O3.1 | An active lease terminalizes only with a valid terminal exit and, in strict mode, complete in-lifetime evidence; capacity returns once. | `pkg/lease/evidence.go`, `Manager.ClaimWithEvidence`, `Store.CompleteWithEvidence/AbortWithEvidence` | `pkg/lease/evidence_test.go`, `strict_refinement_test.go` | `contract-model-v4/evidence_bounds`, `recovery_capacity`; `contract-refinement/strict_evidence_completion` | Truthfulness of caller evidence is assumed (A3). |
| O3.2 | Strict policy is durable: enabling it persists before any later mutation and survives reopen without mutation. | `lease.Store.SetRequireTerminalEvidence` (persistent journal write) | `pkg/lease/strict_refinement_test.go` (`...WithoutMutation`) | `contract-model-v4/durable_policy`; `contract-refinement/strict_policy_reopen_without_mutation` | Etcd/file backend durability follows A5. |
| O3.3 | Two-phase eviction and snapshot persistence never return capacity before the terminal transition is durable and never resurrect a terminal lease from a stale/corrupt snapshot. | `pkg/preempt/two_phase.go`, `snapshot_store.go` | `pkg/preempt/strict_two_phase_test.go`, snapshot tests | `contract-model-v4/eviction_snapshot`, `window_terminal` | External eviction API remains caller-owned; TOCTOU to a real eviction hook is outside local proof. |

## 5. C4 — Conditional progress

| Obligation | Statement | Implementation | Checks | Model / refinement | Boundary |
|---|---|---|---|---|---|
| O4.1 | A bounded reservation controller loop reaches terminal/replan progress under fair turns and timeout; omitted replan/cancel/evidence follow-through is detected. | reservation-controller, `pkg/reservation.Queue` | `pkg/reservation` tests, `pkg/admission` strict tests, controller tests | `contract-model-v4/fair_progress`; `experiments/controller-loop`, `experiments/controller-admission-restart` | Fairness is an assumption (A6), not a theorem for real cluster controllers. |
| O4.2 | Strict activation rejection resets/replans safely rather than dropping the request or releasing active capacity incorrectly. | `plugins/kube-scheduler/cmd/reservation-controller` lifecycle/control paths; admission client error classification | `controller_test.go`, `hold_safe_test.go`, `controller_admission_restart` | `evidence/controller-loop.md`, `evidence/controller-admission-restart.md` | Fake runtime/loopback HTTP; no real Pod/claim or cluster. |

## 6. C5 — Reservation and time-window semantics

| Obligation | Statement | Implementation | Checks | Model / refinement | Boundary |
|---|---|---|---|---|---|
| O5.1 | Activation rejects early (`now < Start`) and at/after scheduled or hard end when strict/window enforcement is enabled. | `pkg/lease.ActivateWithOptions`, admission handler, reservation controller | `pkg/lease/identity_lifecycle_test.go`, `pkg/admission/strict_enforcement_test.go` | `contract-model-v4/activation_window`; `contract-refinement/activation_window_bounds` | No real wall-clock or future-telemetry validation claim. |
| O5.2 | Active hard-ended leases stay occupied until terminalization, not just until their planned end. | `pkg/placement/window.go`, controller lifecycle/planner | `pkg/placement` tests, controller tests | `contract-model-v4/window_terminal` | Planner pre-start overlap remains documented as a separate assignment/planning boundary. |
| O5.3 | Hold-safe planning includes hold and execution windows; strict hard end retains active occupancy until evidence. | `pkg/placement`, `reservation-controller` | `pkg/placement/window_optin_test.go`, `hold_safe_test.go` | `evidence/hold-safe.md`, `evidence/strict-hard-end.md` | Cost/negative results are retained (see negative-results). |

## 7. Model history and tooling boundary

- Frozen v2/v3 CSVs, hashes, and sidecars remain historical evidence and are
  not rewritten. Audit found gaps in their abstractions (capacity return before
  durable terminal, active hard-ended window release, categorical evidence
  bounds, incomplete progress fairness); `contract-model-v4` models corrected
  rules and adds the new mutation/progress/etcd cases. v4 does not retroactively
  change v2/v3 results.
- The repository has no TLA+, Alloy, Coq/Lean, or Apalache dependency and does
  not claim machine-checked proofs. Adding such a toolchain and CI runner is a
  separate owner/tooling decision; the current executable evidence is Go BFS
  bounded models plus concrete API refinement traces and race/unit tests.

## 8. Reproduce

```bash
go test -race -count=1 ./pkg/lease ./pkg/admission ./pkg/dra ./pkg/extender ./experiments/contract-model-v4 ./experiments/contract-refinement
go run ./experiments/contract-model-v4 -out experiments/contract-model-v4/data/contract-model-v4.csv
go run ./experiments/contract-refinement -out experiments/contract-refinement/data/contract-refinement.csv
```
