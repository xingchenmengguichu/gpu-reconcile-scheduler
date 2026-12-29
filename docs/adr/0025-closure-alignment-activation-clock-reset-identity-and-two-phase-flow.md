# 0025 — Closure alignment: approved topic correction, commit-time activation clock, reset identity safety, restart-v2 observation, and two-phase local flow

- Status: Accepted
- Date: 2026-12-22

## Context

ADR 0024 closed the local P0/P1 cleanup fixes and added the v5/refinement-v2
evidence. A final closure pass merged four related local changes and their
evidence:

- the admission `/activate` path could revalidate freshness and activation
  windows using the request-entry clock rather than the clock at which the
  transition commits under the store writer lock;
- reservation-controller reset identity checks needed to fail closed when a
  Pod/Claim UID was absent or mismatched and when a same-name Pod was reused or
  an allocated claim was present;
- the v1 restart matrix reported `safety_violation` and `restart_preserved` as
  scenario literals rather than independent snapshot observations, and needed
  an explicit observation-based v2 matrix;
- two-phase eviction was reachable from package tests and experiments but not
  from the local `flow` runner, and its boundary needed to stay
  library/local-adapter only rather than implying a deployed eviction
  controller.

The approved thesis title remains 《共享 GPU 集群调度系统的设计与实验》.
Mechanism-first wording is a subtitle/slogan only and does not replace the
approved title. External opening-report and thesis materials remain
owner-owned and outside this repository; `docs/architecture/thesis-alignment-2026-12.md`
§4 is the in-repository title reference.

## Decision

1. **Record the approved-topic correction without changing repository claims.**
   The approved external title is authoritative; this repository does not
   rename the project, edit external DOCX/LaTeX files, or promote a slogan into
   a title. Any later external title correction is recorded as a provenance
   note with owner confirmation and does not change code, evidence, gap
   status, or assessment scores.
2. **Use the commit-time clock for strict activation validation.**
   `lease.TransitionOptions.Now`, `lease.ActivationCheckAt`, and
   `Store.ActivateWithCheckAt` sample one commit clock inside the store writer
   lock. Admission `/activate` passes its clock through `TransitionOptions.Now`
   and performs freshness, gate/feasibility revalidation, device binding,
   scheduled/hard-end window checks, clock-regression validation, and recorded
   activation/active timestamps against that same commit clock. A matching
   `RequestID` replay returns before resampling the clock or rerunning the
   check. Evidence: `pkg/lease/activation_commit_clock_test.go`,
   `pkg/admission/activation_commit_clock_test.go`, model v6
   `activation_commit_clock` (4 mutants detected), refinement v4
   freshness/window/replay rows, and
   [contract-model-v6](../../evidence/contract-model-v6.md) /
   [contract-refinement-v4](../../evidence/contract-refinement-v4.md).
   Strict behavior remains opt-in; legacy defaults are unchanged.
3. **Preserve reset identity safety end to end.** Reservation-controller
   `StopPod`, `DeleteClaim`, and `CancelHold` verify the recorded Pod/Claim UID
   or, when the UID was not persisted before a crash, the allocation/lease
   annotations; missing or mismatched identity fails closed. Pre-activation
   reset waits for Pod disappearance, never deletes an allocated claim or
   drops the request/booking, preserves the pending lease/claim/booking until
   safe, and persists the `resetting` marker before unreserving so retries
   converge. Evidence: `reset_identity_test.go`, `reset_fault_test.go`,
   `runtime_test.go`, model v6 `reservation_reset_identity` (delete Pod by
   name, delete allocated claim, and drop request mutants detected), and
   [contract-model-v6](../../evidence/contract-model-v6.md). Observed Pod UIDs
   and claim allocation state are truthful external facts under A3; tests use
   fake clients/local flow adapters, not a real kubelet or cluster.
4. **Add restart-v2 observation evidence without overstating it.** The v2
   matrix in [controller-admission-restart-v2](../../evidence/controller-admission-restart-v2.md)
   runs the real reservation-controller loop over loopback admission HTTP and
   a file-backed lease journal while an independent observer reads lease-store
   and reservation-queue snapshots after every tick/restart boundary. All 15
   rows (5 scenarios × 3 seeds) complete with zero stuck/safety/oracle
   violations across 84 snapshots; `restart_kind=none|admission|controller`
   and `restart_preserved=1` apply only to the 6 actual restart rows, and
   observer negative controls detect constructed duplicate, resurrection, and
   booking-inconsistency cases. This supersedes the v1 observation conclusion;
   frozen v1 CSV/repeat/sidecar bytes remain unchanged. Evidence:
   [controller-admission-restart-v2.md](../../evidence/controller-admission-restart-v2.md),
   [controller-admission-restart.md](../../evidence/controller-admission-restart.md)
   (v1 historical), and `plugins/kube-scheduler/cmd/reservation-controller/controller_admission_restart_v2_test.go`.
   Restarts remain same-process/same-host local evidence, not OS power-loss,
   multi-host failover, or HA.
5. **Integrate two-phase eviction into the local flow as a library/local
   adapter boundary.** `pkg/flow.RunWithOptions` with
   `Options{TwoPhaseEviction: true}` (CLI `flow -two-phase-eviction`) calls
   `pkg/preempt.TwoPhaseEviction` and the snapshot store end to end over the
   in-memory executor: it submits two victim evictions, rejects early/partial
   rebinds, saves/loads/restores a mid-drain snapshot, observes PodGone and
   DeviceReleased in mixed order, returns each victim's capacity once, and
   rebinds the incoming pod. Default `flow.Run` output is unchanged and
   contains no eviction lines. Evidence:
   [two-phase-local-flow.md](../../evidence/two-phase-local-flow.md) and
   `pkg/flow/flow_test.go`. This is a library plus local flow adapter/CLI
   opt-in only: there is no deployed two-phase controller, no real eviction
   hook, and no real-cluster Eviction conformance claim (G-100/G-30 remain
   open).
6. **Reconcile evidence accounting from the final manifest.** The final
   deterministic artifact count is 43: the pre-existing artifact set plus
   `contract-model-v6`, `contract-refinement-v4`, and
   `controller-admission-restart-v2`. `hack/verify-evidence-repro.sh`
   regenerates and byte-compares all 43 artifacts; the experiment inventory,
   evidence index, docs index, MkDocs navigation, traceability/assessment/
   contributions pages, and CHANGELOG are synchronized. Frozen historical
   artifacts remain unchanged and are not rewritten.

## Alternatives considered

- **Edit the external thesis and report title to a mechanism-first title.**
  Rejected: the approved title is fixed by the owner, the slogan is not a
  title, and external submission files are outside this repository.
- **Keep using the request/decision clock for `/activate` and document the
  race.** Rejected: a writer-lock wait or scheduling delay could let a
  stale-window or expired activation pass; the commit clock matches the
  freshness invariant used by other submit paths.
- **Reset by deleting the claim or dropping the booking on UID mismatch.**
  Rejected: an allocated claim may still be attached to a deleting Pod, and a
  UID mismatch indicates an identity conflict rather than permission to clean
  up. Fail-closed and wait for kubelet unprepare remains the safe boundary.
- **Rewrite the existing restart artifact as restart-v2.** Rejected: frozen
  artifacts and evidence history are immutable; v2 is additive and keeps the
  old artifact valid as history with its observation conclusion explicitly
  superseded.
- **Treat the two-phase flow adapter or kind smoke as a deployed controller.**
  Rejected: the implementation is a library/local adapter and the kind run is
  synthetic single-node evidence, not a deployed controller or real-cluster
  conformance.
- **Keep old counts hardcoded in overview docs.** Rejected: the final manifest
  is 43 deterministic artifacts and is now checked by the repro script; summary
  docs derive their count from that final result.

## Consequences

- Activation validation is tied to commit-time state, and reset identity
  failures remain visible and fail closed rather than being silently cleaned
  up.
- Restart-v2 and two-phase flow evidence are bounded, additive local evidence;
  earlier artifacts remain frozen and two-phase eviction remains a
  library/local-flow-adapter path (`local-partial` on the chain matrix) with
  no deployed controller.
- Strict terminal-evidence, activation/freshness/window/slice behavior remains
  opt-in; legacy defaults and frozen baselines are unchanged.
- All new evidence is deterministic, local, and synthetic. There is no
  machine-checked proof, no real-cluster/kubelet/kube-scheduler result, no real
  GPU/MIG/NVIDIA DRA/CDI validation, no owner-cluster etcd HA validation, and no
  security-certification claim.
- G-26 and G-106 remain `in-progress`; G-100, G-101, and G-105 remain `open`;
  G-04/G-05/G-06/G-07/G-16/G-30 remain `blocked (owner)`; no assessment score
  changes.
