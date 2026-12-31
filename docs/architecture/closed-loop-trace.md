# Active closed-loop trace: hop to implementation and evidence

> Status: active hop mapping; last updated: 2026-12-31.

This page maps each hop of the opt-in active single-node loop from Pod creation
to capacity reuse. Each row names the implementation, the automated check or
contract, the deterministic synthetic active-loop scenario, the kind scenario,
the real GPU or native state, and the failure mode. The canonical claim
classes are in [`docs/scope.md`](../scope.md#evidence-boundary).

Lease state transition history is recorded by the lease state-machine
document. The synthetic experiment pins `summary.txt` with `scenarios=10`,
`rows=500`, `checks=500`, and `failures=0`; the kind manifest pins the 20
scenario names in `test/e2e/active-loop/expected-scenarios.json`. Neither
class is native Linux claim-grade evidence; the native closed loop is
owner-gated and unrun.

## Hop table

| Hop | Implementation | Automated check and contract | Synthetic active-loop scenario | Kind scenario | Real GPU and native state | Failure mode |
|---|---|---|---|---|---|---|
| Pod CREATE and namespace watch | `plugins/kube-scheduler/cmd/lease-gate-controller/main.go` `runControllerLoop` uses a namespace-scoped Pod informer; `controller.go` `ReconcileOnce` and `eligibleGatedPod` filter candidates; `webhook.go` serves `/mutate`; chart `active-loop-webhook.yaml` and `active-loop-admission.yaml` validate namespace selectors | `webhook_test.go`, `controller_test.go`, `hack/verify-chart.sh` namespace-selector fixtures, `test/e2e/active-loop/run.sh`; ADR 0027 and ADR 0029 | Not modeled; the synthetic driver starts at `POST /reserve` | `packaged_chart_install`, `closed_loop_bind`, `finalizer_stuck_pod_keeps_lease` | Unrun; `run_native_closed_loop.sh` deploys the production components on an owner-gated native Linux single-GPU host | Informer cache sync failure refuses to serve; node discovery fails closed unless exactly one node is found or `-node` is set; namespace mismatch ignores Pods; transient controller errors keep the gate and retry with bounded backoff |
| Mutating webhook injects scheduling gate and scheduler name | `webhook.go` `handleMutatePodWithConfig`, `mutatePodAdmissionWithConfig`, `schedulingGatePatch`, `enrollmentPatch`; `pod.go` `schedulingGateName` (`gpu-reconcile/lease-bound`) and `hasResourceClaims`; chart `MutatingWebhookConfiguration` with `failurePolicy: Fail` | `TestWebhookInjectsGateForGPUPodCreate`, `TestWebhookHandlesExistingSchedulingGates`, `TestWebhookLeavesCPUDRANonCreateAndOtherKindsUnchanged`, `TestWebhookSchedulerEnrollmentDefaults`, `TestWebhookSchedulerEnrollmentDeniesExplicitOtherScheduler`, `TestWebhookNamespaceExemptionsSkipEnforcementAndEnrollment`, `TestWebhookRequestMetricRecordsAllowedAndDenied`, chart fixtures | Not modeled; the webhook and Pod enrollment path are outside the synthetic driver | `webhook_gate_injection`, `packaged_chart_install`, `strict_lease_rejection` | Unrun; production webhook and scheduler enrollment are prepared in the native closed-loop phase | Malformed AdmissionReview, missing Pod object, or decode failure denies; a GPU Pod explicitly requesting another scheduler is denied unless an exemption applies; CPU Pods, DRA-claim Pods, and non-CREATE operations pass unchanged; missing TLS files refuse; chart rejects unsupported namespace selectors |
| Lease-gate controller reserves, binds, and activates | `controller.go` `ReconcileOnce`, `reserveBindActivate`, `reserveCreateLease`, `bindAndActivate`, `annotatePod`, `removeSchedulingGate`, `continueAnnotatedPod`, `reconcileUnscheduledTimeouts`; admission routes and `pkg/lease` bind and journal transitions | `TestReconcileReservesBindsActivatesAnnotatesAndRemovesGate`, `TestRepeatedReconcileDoesNotCreateSecondLease`, `TestAdmissionUnreachableKeepsGate`, `TestAdmissionRejectionsKeepGate`, `TestBindFailureKeepsGateAndRetriesSameLease`, `TestActivateFailureKeepsGateAndRetries`, `TestStaleActivationKeepsGateAndRetries`, `TestGateControllerJSONPatchPreconditions`, terminal replay and recovery tests; `TestActiveHandlerEnforcesFreshActivationAndTerminalEvidence`; ADR 0028 to ADR 0030 | `pod_delete_without_device_release`, `concurrent_capacity_admit`, `concurrent_capacity_reserve`, `telemetry_freshness`, `journal_restart`, `admission_outage_fail_closed` through the synthetic `bindAndActivateLease` driver | `closed_loop_bind`, `idempotent_duplicate_retry`, `restart_while_pods_exist`, `admission_outage_fail_closed`, `crash_after_reserve_before_bind`, `bound_pending_unscheduled_timeout`, `unsatisfiable_unscheduled_timeout` | Unrun; the prepared native phase requires controller-created leases, real Pod UIDs, activation before gate removal, and zero harness lease mutations | Admission or card-source failure rejects reserve or activation and keeps the gate; stale activation is rejected at the commit clock; annotation and gate-removal patches test UID and resourceVersion; repeated reconcile is idempotent; a terminal create replay derives a fresh request ID; unscheduled timeout deletes only with UID and resourceVersion preconditions |
| kube-scheduler extender filter with lease overlay and measured gate | `pkg/extender/standard.go` `standardFilter` and `standardPrioritize`; `pkg/extender/lease.go` `ConfigureLease`, `liveLeaseSnapshot`, `effectiveLeaseCatalog`; `pkg/reconcile.Gate` and `pkg/feasibility.Checker` | `TestStandardFilterLiveLeaseOverlayReducesCapacity`, `TestStandardFilterOwnLiveLeaseIsNotDoubleCounted`, `TestStandardFilterRequireLeaseRejectsMissingLease`, `TestStandardFilterLeaseFeedFailureFailsClosed`, `TestStandardFilterLeaseAwareRealAdmissionClosedLoop`, `TestStandardFilterLeaseAwareConcurrent`, gate and feasibility tests; contract C1 | `lease_overlay_self_exclusion`, `lease_feed_outage_fail_closed`, `telemetry_freshness` | `strict_lease_rejection`, `admission_outage_fail_closed`, `closed_loop_bind`, `packaged_chart_install` | Unrun; the native phase uses the production lease-aware extender with real node telemetry | A missing matching live lease rejects with `lease_missing`; an unreachable or invalid lease feed fails closed with `lease_unavailable` and prioritize returns 503; stale or measured-shortfall cards are rejected; a Pod's own lease is excluded from its own overlay; strict GPU preemption is rejected; CPU and unmanaged DRA Pods pass unchanged |
| Pod bind and run | Upstream kube-scheduler binding and kubelet startup; the gate controller removes `gpu-reconcile/lease-bound` only after the active lease and annotations are verified; lease identity remains in the journal | Kind checks for scheduled Pod, running Pod, annotations, active lease, and gate removal; synthetic driver binds a synthetic Pod UID and activates; no real container startup in the synthetic arm | `pod_delete_without_device_release`, `journal_restart`, `evidence_validation` (synthetic Pod bound and active; no container start) | `closed_loop_bind`, `succeeded_pod_complete`, `finalizer_stuck_pod_keeps_lease` | Unrun; the native phase waits for the probe `ALLOCATED` line and verifies measured used memory on the real card | A Pod without a lease or gate stays Pending; wrong-scheduler Pods are denied; a missing or changed lease annotation blocks gate removal; activation failure keeps the gate; an active lease without a bound Pod UID is rejected by the active identity policy |
| Pod gone | Kubernetes Pod deletion or terminal phase; `plugins/kube-scheduler/cmd/lease-controller/observer.go` `observerPodTerminal` and direct API lookup confirm Pod-gone; `pkg/leaseagent` `Plan` receives Pod observations | `TestRunningDeletingPodIsNotPodGone`, `TestObserverRunningDeletingPodDoesNotRelease`, `TestObserverTerminalPodWithDeletionTimestampReleases`, `TestObserverDirectLookupConfirmsPodGone`, `TestObserverDirectLookupRejectsIdentityMismatch`, `TestObserverAnnotationsAreConsistencyAssertions` | `pod_delete_without_device_release`, `evidence_validation`, `journal_restart`, `leaseagent_terminal_evidence` | `terminal_evidence_gate`, `succeeded_pod_complete`, `observer_hydration_after_pod_gone`, `observer_direct_pod_gone`, `finalizer_stuck_pod_keeps_lease`, `bound_pending_unscheduled_timeout` | Unrun; the native phase waits for real Pod-gone and device release before observer terminal evidence | A deletion timestamp alone is not Pod-gone; a same-name replacement with a new UID is not the bound Pod until direct API lookup compares UIDs; a finalizer-stuck Running Pod keeps capacity committed; a missing bound Pod after grace falls through to the abort path for bound pending leases |
| Independent observer observes Pod-gone and device release | `observer.go` `observerReconciler.Reconcile` and `observerPassReleaseSource.ObserveDeviceRelease`; `device_release.go` `telemetrySnapshotDeviceReleaseSource.ObserveDeviceRelease`; `pkg/leaseagent` `Plan` and `DeviceReleaseSource`; separate `evidence_observer` and `read_only` credentials; chart observer configuration | `TestObserverReconcileRequiresPodGoneAndIndependentRelease`, `TestObserverRejectsMissingOrMismatchedDeviceReleaseSource`, `TestObserverRejectsStaleSnapshotSamples`, `TestObserverBlocksOverlappingLeasesOnCard`, `TestObserverBlocksReallocationBeforeSample`, `TestObserverLoopbackAdmissionHTTPCapacityReturnedOnce`, `TestStrictEvidenceActiveLeaseRequiresIndependentDeviceRelease`, `TestObserverRestartAfterPodDeletionRecoversFromAdmission`, `TestObserverLoopbackRestartAfterPodDeletionRecoversLease` | `pod_delete_without_device_release` with the synthetic observer and device-release source, `leaseagent_terminal_evidence` with `StaticDeviceReleaseSource`, `journal_restart` | `terminal_evidence_gate`, `observer_hydration_after_pod_gone`, `observer_direct_pod_gone`, `succeeded_pod_complete`, `collector_fixture_telemetry`, `restart_while_pods_exist`, `packaged_chart_install` | Unrun; the native phase uses the production observer with real collector telemetry, a preflight baseline median plus 256 MiB, and `-device-release-source=static-capacity` | Missing, partial, stale, or wrong-identity evidence is rejected; a competing live lease or background occupancy blocks the card-wide baseline; a sample observed before Pod-gone is ignored; observer restart hydrates live leases from `GET /live-leases`; the read-only credential cannot submit evidence |
| Admission completes or aborts with evidence | `pkg/admission/handler.go` `/complete` and `/abort`; `pkg/lease/evidence.go` `RequiresTerminalEvidence`, `validateTransitionEvidence`, `validateEvidenceIdentity`; `pkg/lease/lease.go` `releaseLocked` and `claimLocked`; `pkg/lease/journal.go` persistence; `pkg/admission/client` `CompleteLeaseWithEvidence` and `AbortLeaseWithEvidence` | `TestActiveHandlerEnforcesFreshActivationAndTerminalEvidence`, `TestActiveHandlerRejectsEvidenceWithMissingOrWrongPodUID`, `TestTerminalEvidenceRequiredRejectsActiveCompletionWithoutEvidence`, `TestTerminalEvidenceRequiredAbortRejectsWithoutEvidence`, `TestActiveAdmissionTerminalEvidenceReplayNormalizesObservedTimestamp`, `TestConcurrentTerminalEvidenceReplayIsDeterministic`, `pkg/lease/evidence_test.go`, strict evidence agent tests, `TestObserverLoopbackAdmissionBoundPendingFallsBackToAbort` | `evidence_validation`, `pod_delete_without_device_release`, `journal_restart`, `leaseagent_terminal_evidence`; abort is not modeled in the synthetic active-loop arm | `evidence_rejections`, `terminal_evidence_gate`, `idempotent_duplicate_retry`, `succeeded_pod_complete`, `observer_hydration_after_pod_gone`, `observer_direct_pod_gone`, `unsatisfiable_unscheduled_timeout`, `admission_restart_state`, `persistent_journal` | Unrun; the native phase requires observer-owned terminal evidence with zero harness lease mutations | Missing, partial, wrong-identity, future, stale, or pre-activation evidence is rejected; owner evidence and unauthenticated calls are rejected; an evidence observer is limited to terminal routes; replay with the same request ID is idempotent; a duplicate new request ID is rejected; rejected evidence leaves the lease and journal revision unchanged |
| Capacity returned and reused | `pkg/lease` terminal transition returns capacity exactly once and replay restores terminal state; `pkg/admission` live-lease accounting and `-max-live-leases-per-card`; `pkg/extender` live-lease overlay; `pkg/leaseagent` suppresses duplicate actions | Active-loop count checks in `TestActiveLoopDeterminismAndPins`, `TestObserverLoopbackAdmissionHTTPCapacityReturnedOnce`, `TestMaxLiveLeasesPerCardRejectsSecondCreateAndPreservesReplay`, `TestMaxLiveLeasesPerCardConcurrentSingleWinner`, admission recovery tests, `TestActiveLoopDeterminismAndPins` and `TestTimerBaselineMatchesActiveFreshnessControls` | `pod_delete_without_device_release` (premature reuse rejected, reusable after evidence), `evidence_validation` (`capacity_returned_once`), `journal_restart`, `concurrent_capacity_admit`, `concurrent_capacity_reserve` (`unique_capacity`) | `capacity_reuse`, `terminal_evidence_gate`, `unsatisfiable_unscheduled_timeout`, `finalizer_stuck_pod_keeps_lease`, `admission_restart_state`, `persistent_journal` | Unrun; the native phase requires a post-release reuse Pod with a distinct lease and unique capacity return | Premature reuse while the device is held is rejected; a terminal lease cannot be reused or resurrected; duplicate completion returns capacity once; restart preserves occupancy and terminal state; a second live lease on the card is rejected |

## Experimental multi-card extension

[ADR 0031](../adr/0031-multicard-dra-claim-and-lease.md) adds a separate,
default-off single-node multi-card path with one card per Pod and one live
lease per card. The sequence is reserve, create the exact ResourceClaim, bind
claim and Pod identities, activate the lease, then remove the scheduling gate;
scheduler allocation and kubelet prepare follow gate removal. This path is not
part of the single-card hop table. The deterministic
[model experiment](../../experiments/active-multicard/README.md) and synthetic
[DRA spike](../../evidence/multicard-dra-spike.md) (`claim_grade=false`) do not
add a real GPU, NVIDIA DRA, admission/gate-controller deployment, or
claim-grade hop. The read-only panel is separate deployment/UI work.

## Reproduce

```bash
go test -count=1 ./experiments/active-loop
go run ./experiments/active-loop
go test -count=1 ./experiments/active-faults
go test -count=1 ./experiments/active-multicard
go test -count=1 ./test/provenance
bash hack/verify-active-docs.sh
```

The component checks run with the root and plugin module tests:

```bash
go test -count=1 ./pkg/admission ./pkg/extender ./pkg/lease ./pkg/leaseagent
(cd plugins/kube-scheduler && go test -count=1 ./cmd/lease-gate-controller ./cmd/lease-controller)
```

The kind run uses Docker and kind and is required in CI as `kind active-loop
chart`; it is not a local verification substitute for the native Linux run:

```bash
bash test/e2e/active-loop/run.sh
```

## Boundary

This table is a mapping, not a new result. Synthetic active-loop counts and
kind functional wiring remain in their claim classes. They do not establish
out-of-memory prevention, real device release, or native Linux claim-grade
behavior. The isolated multi-card experiment is a deterministic model and
synthetic DRA API spike only and remains `claim_grade=false`. The long-lived
external boundaries are listed in [open-boundaries.md](open-boundaries.md), and
the canonical evidence matrix is in
[`docs/scope.md`](../scope.md#evidence-boundary).
