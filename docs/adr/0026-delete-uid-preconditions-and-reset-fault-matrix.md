# 0026 — Delete UID preconditions and reset fault matrix

- Status: Accepted
- Date: 2026-12-22

## Context

ADR 0025 made reservation-controller pre-activation reset fail closed on Pod/claim
identity mismatches and preserved the pending lease and booking until the Pod
disappeared and an allocated claim was released. The remaining cleanup paths
validated identity with a `Get` and then issued a name-only delete with empty
`metav1.DeleteOptions{}`:

- `plugins/kube-scheduler/cmd/reservation-controller/runtime.go` `StopPod`,
  `DeleteClaim`, and `CancelHold`;
- `plugins/kube-scheduler/claim/runtime.go` cleanup after preallocation fails
  to create or bind a Pod or claim.

A delete by name is not atomic with the preceding identity check. If the
observed Pod or ResourceClaim is deleted and a same-name replacement appears
between the `Get` and the `Delete`, the controller can remove the replacement.
This is a check/use TOCTOU race even when the `Get` correctly matched the booking
UID or its allocation/lease annotations.

The integration round adds two deterministic local artifacts without changing
the prior frozen history:

- `contract-model-v7`: 3 bounded models / 21 rows for the Pod/Claim
  delete-precondition race (deterministic artifact 44);
- `controller-reset-faults`: 6 reset/cleanup scenarios × 3 seeds = 18 rows for
  the reservation-controller reset fault-injection matrix (deterministic
  artifact 45).

The final deterministic artifact count is **45** (43 at ADR 0025 plus these two),
verified by the actual output of `hack/verify-evidence-repro.sh`. The formal
obligation O3.6 for delete-precondition cleanup safety is recorded in
[proof-obligations.md](../architecture/proof-obligations.md).

## Decision

1. **Bind cleanup deletes to the observed Kubernetes UID.**
   `StopPod`, `DeleteClaim`, and `CancelHold` in the reservation-controller
   runtime, and the cleanup delete in `plugins/kube-scheduler/claim/runtime.go`,
   pass `Preconditions{UID: &observedUID}` in the delete options after their
   existing identity checks. A failed precondition is an identity conflict, not
   a successful cleanup: the controller does not release the pending lease or
   booking and retries/fails closed through the normal reconcile path. If the
   observed object is already absent (`NotFound`), the delete remains a no-op.
   If no non-empty observed UID is available after reading the object, the
   delete fails closed instead of issuing an unconditional name-only delete.

2. **Keep ADR 0025 reset invariants unchanged.**
   UID preconditions are additive to the existing rules: a Pod/claim UID or
   recorded allocation/lease annotation must match before deletion; allocated
   claims are refused; pre-activation reset waits for Pod disappearance and
   preserves the request, booking, and pending lease until cleanup is safe; and
   the `resetting` marker is persisted before unreserving so retries converge.
   The precondition closes the gap between identity validation and deletion; it
   does not replace the identity check, a Pod-disappearance wait, or kubelet/DRA
   unprepare ownership of device release.

3. **Model the precondition race as `contract-model-v7`.**
   The bounded model is a deterministic local Go experiment over a synthetic
   Pod/claim lifecycle with same-name replacement, a check-then-delete
   interleaving, UID-preconditioned deletes, and negative controls for
   unconditioned deletes and missing/empty UID handling. It reports 3 models /
   21 rows: 3 contract arms with zero violations (`pod_delete_precondition`,
   `claim_delete_precondition`, `claim_cleanup_precondition`) and 18/18
   constructed negative-control arms detected (six per model). Frozen CSV
   SHA-256: `e9642451010b3b672c09a3e5527881058f1fe38986eebb6b2cdfb51bc9318ce4`.
   It is an additional bounded check with explicit caps and constructed negative
   controls, not a proof of Kubernetes API-server behavior or production
   controller code. Evidence:
   [contract-model-v7](../../evidence/contract-model-v7.md) and
   `experiments/contract-model-v7/README.md`.

4. **Freeze reset fault behavior as `controller-reset-faults`.**
   The deterministic matrix exercises six reset failure points
   (`stop_pod_error`, `pod_delete_wait`, `delete_claim_error`,
   `unreserve_response_lost`, `reset_to_planned_persist_error`,
   `cancel_hold_error`) across three seeds (18 rows) over the real
   reservation-controller loop, loopback admission HTTP, file-backed
   journal/queue, and fake claim/Pod runtime. All 18 rows have
   `expected == observed`, `request_preserved=1`, `capacity_conserved=1`,
   `fail_closed_observed=1`, `recovered=1`, `oracle_violation=0`, and
   `verdict=pass`; frozen CSV SHA-256:
   `2c572d1c3b4405e345c21d72561dbe76a420b36d1c472ca81f72c5d220eb0a50`. It does
   not create a deployed reset controller or claim a real kubelet/API-server
   failure result. Evidence:
   [controller-reset-faults](../../evidence/controller-reset-faults.md) and
   `experiments/controller-reset-faults/README.md`.

5. **Record O3.6 in the proof-obligation ledger.**
   [O3.6 in proof-obligations.md](../architecture/proof-obligations.md) states
   the cleanup safety obligation: after identity validation, a cleanup delete
   removes only the object whose UID and booking identity were observed; a
   replacement object with the same name is not deleted, and missing or
   conflicting identity fails closed without releasing occupancy. The obligation
   is supported by the precondition implementation/tests, `contract-model-v7`,
   and `controller-reset-faults`, with the same bounded local evidence limits as
   the existing C1–C5 obligations.

6. **Reconcile evidence accounting from the merged manifest.**
   The final deterministic artifact count is **45** (43 at ADR 0025 +
   `contract-model-v7` + `controller-reset-faults`) as reported by
   `hack/verify-evidence-repro.sh`. Evidence pages, experiment inventory,
   clean sidecars, indices, and repro commands are synchronized.
   Frozen historical artifacts, including ADR 0025's 43-artifact record, remain
   unchanged and are not rewritten.

7. **Keep all prior scope boundaries unchanged.** No real-cluster, real
   Kubernetes API-server/kubelet, real GPU/MIG/DRA, etcd HA, upstream, or
   security-certification claim is added. Two-phase eviction remains an opt-in
   library/local-flow-adapter path with no deployed controller (G-100/G-30 stay
   open); strict behavior remains opt-in with legacy defaults unchanged; G-26
   and G-106 remain `in-progress`, G-100/G-101/G-105 remain `open`, and no
   assessment score changes.

## Alternatives considered

- **Keep Get-then-delete-by-name.** Rejected: the identity check and delete are
  separate API calls, so a same-name replacement can be deleted in the window
  between them.
- **Skip the identity read and delete by name.** Rejected: this reintroduces
  the ADR 0025 failure mode where a same-name Pod/claim or a live replacement
  is removed.
- **Use finalizers or owner references instead of UID preconditions.** Rejected:
  owner references do not protect a same-name replacement with no controller
  owner, and finalizers change lifecycle/cleanup semantics and deployment
  behavior beyond this local fix.
- **Rely only on unit fault tests without a bounded model.** Rejected: the
  bounded model makes the check/delete interleaving and its negative controls
  explicit, while the frozen fault matrix records controller reset behavior at
  each failure point.
- **Treat `contract-model-v7` or `controller-reset-faults` as real-cluster or
  machine-proof evidence.** Rejected: both are bounded/local deterministic
  checks over synthetic state, fake clients, and local files; they do not
  validate a real API server, kubelet, or device.

## Consequences

- Cleanup deletion is conditioned on the observed object UID, closing the
  check/delete TOCTOU window while preserving ADR 0025's fail-closed identity,
  allocated-claim, and reset-marker rules.
- The controller must observe a non-empty UID before deleting and must surface
  precondition conflicts as retryable/fail-closed identity conflicts rather
  than successful cleanup.
- Two additive deterministic artifacts (`contract-model-v7` and
  `controller-reset-faults`) extend the evidence ladder; the final byte-repro
  count is 45, confirmed by `hack/verify-evidence-repro.sh`.
- All behavior and evidence added by this decision are local/synthetic:
  fake/local Kubernetes clients, local files, and bounded models only. There is
  no real-cluster/kubelet/kube-scheduler/GPU/MIG/DRA/etcd-HA/security-
  certification claim, no machine-checked proof, no deployed two-phase eviction
  controller, and no change to legacy defaults or opt-in strict behavior.
- G-26 and G-106 remain `in-progress`; G-100, G-101, and G-105 remain `open`;
  G-04/G-05/G-06/G-07/G-16/G-30 remain `blocked (owner)`; no assessment score
  changes.
