# Reservation runtime identity and claim binding

## Claim

The reservation controller now turns a planned booking into one pending
admission lease, one exact-selector ResourceClaim bound to that lease, and a
Pod created at the scheduled start whose real UID is bound before activation.
It adopts live leases by allocation ID and replays committed windows after a
crash, observes Pod scheduling/phase, times out missing or unscheduled Pods,
cancels active work through Pod deletion and an unprepare wait, fails closed
when a live Pod has a terminal lease, creates managed Pods with a non-root/
read-only security context and `activeDeadlineSeconds`, and binds user-created
Pods that reference the preallocated claim. The DRA driver adopts the same
lease only when the claim allocation annotation, claim UID, Pod UID, node, card,
device, and partition all match; unrecoverable prepared claims are quarantined
per claim and block device reuse until unprepare instead of preventing driver
startup.

This is synthetic/loopback evidence, not a real GPU, cluster, external email,
or HA run.

## Setup

- `TestControllerCreatesClaimAtHoldAndPodAtStart` in
  `plugins/kube-scheduler/cmd/reservation-controller/runtime_test.go` uses a
  real admission HTTP handler/journal, fake Kubernetes claim/Pod clients, a
  fake clock, and one synthetic exact device (`node-a/gpu-0` on
  `node-a/card-0`).
- The request has `pod_image`, namespace, slices/memory/duration, and an
  earliest start 1000 ms after the initial tick. Hold starts 500 ms before
  start; reminder lead is 1000 ms.
- At hold, the controller creates the pending lease and claim, binds the claim
  UID, and does not create the Pod. At start it creates the Pod, binds the real
  Pod UID, and activates the lease.
- `TestExactDeviceLeaseIdentityBindWindowAndReclaim` in
  `pkg/lease/identity_lifecycle_test.go` verifies early activation rejection,
  immutable bindings, active exact-device lease survival under idle reclaim,
  and same-name recreation after a terminal lease.
- `TestPrepareIgnoresTerminalLeaseFromOlderClaimUID` and
  `TestPrepareRejectsUnboundPreallocatedLease` in
  `plugins/dra-driver/internal/driver/lease_contract_test.go` verify driver
  identity checks. `TestRecoverQuarantinesUnrecoverableClaimsAndRecoversHealthyClaims`
  in `server_test.go` verifies per-claim quarantine while a healthy claim is
  still recovered.
- `TestControllerActiveCancelWaitsForUnprepareAndCleansClaim` verifies active
  cancellation deletes the Pod, leaves the active lease/claim until kubelet
  unprepare completes the lease, then removes the claim and cancels the booking.
- `TestControllerRecoversCrashBeforeQueueSave` creates the lease/claim before
  the queue has a booking, then reconciles after the original scheduled start
  has passed; the controller adopts the lease, replays the committed window,
  creates the Pod and activates the same lease.
- `TestControllerAdoptsUserCreatedPodReferencingPreallocatedClaim` verifies a
  user-created Pod with the allocation annotation and preallocated claim
  reference is adopted and bound instead of overwritten.
- `TestControllerDoesNotReleaseClaimWhenLeaseTerminalizesWhilePodLive` verifies
  an external terminal lease with a live Pod fails closed and keeps the claim.
- `TestQuarantinedClaimBlocksDeviceAfterRecovery` in the driver tests verifies a
  quarantined claim/allocation cannot prepare another device until unprepare.
- `TestControllerUnscheduledPodTimeoutResetsHoldAndReleasesPendingLease`,
  `TestControllerNodeNotReadyBlocksHoldAndActivationWithoutLeaking`,
  `TestControllerLiveLeaseWithUnhealthyPodFailsClosed`,
  `TestControllerActiveCancelSurvivesRestartAndLeavesNoDuplicates`,
  `TestControllerAmbiguousLiveReservationLeasesFailClosed`, and
  `TestControllerManagedPodSecurityContextAndOwnerBinding` verify Pod start
  timeout, node-readiness gating, fail-closed live/unhealthy Pod handling,
  restart-safe active cancel, and the managed Pod security context/owner binding.
- `TestFlowOverviewSortsCurrentReservationsAndNewestNotifications` verifies
  the panel shows current reservations before terminal history and newest
  notifications first, and uses a source timestamp instead of request time.
- `TestOutboxFailMatchingAndRequeueFailed` verifies expired reminders become
  failed entries and only the explicit requeue command returns them to queued.

## Result

- Hold: lease state `pending`, source `reservation`, allocation `r1`, claim
  UID and Pod name stored, lease Pod UID empty, no Pod created.
- Claim: deterministic claim name, annotations `allocation-id` and `lease-id`,
  selector matches node/card/device/partition, requested slices/memory
  annotations present.
- Start: one Pod created, lease Pod UID equals the Pod UID, claim UID unchanged,
  lease state `active`; repeating the tick creates no duplicate Pod or claim.
- A repeat of an identical bind is a no-op; changing a bound UID or binding a
  different live lease to the same claim UID fails with conflict.
- Active exact-device lease is not returned by `Reclaim`.
- Driver recovery with one invalid claim quarantines only that claim and
  recovers a healthy claim in the same state file.
- Active cancel waits for unprepare, crash recovery reuses the same lease and
  claim, user-owned Pods can bind the preallocated claim, and a live Pod with a
  terminal lease never loses its claim. Managed Pods carry a non-root
  security context and `activeDeadlineSeconds` matching the reserved duration.
- Driver prepare refuses a quarantined claim/device after recovery.

## Boundary

- Unit tests use synthetic Kubernetes clients, one synthetic device and one
  card; the combined kind run adds real kubelet/kube-scheduler/DRA driver gRPC
  and CDI against synthetic stand-in devices, not a real GPU.
- The combined synthetic-device kind script exercises the full controller →
  claim → Pod → driver path. GitHub Actions run 50479995937 (job 155759774855)
  passed: reservation lease `lease-2` became active on `gpu-0` for claim
  `dra-driver/gpu-res-d825f01e4812` with bound Pod UID
  `557004b4-0c5c-41d4-8ad1-840720f11c5f`, then released after deleting
  `gpu-res-d825f01e4812-pod`. Final rerun 50481319134 (commit `adf672a`)
  passed with Pod UID `b80319a8-ea07-41c9-b1ca-d410158a747f`; see
  [dra-preallocation-local.md](dra-preallocation-local.md). Rerun 50708508718
  (job 156473439705, head commit `88c590b`) passed with the new Pod security
  context and node-read RBAC: active `lease-2` had Pod UID
  `da258eff-dccc-41bc-aed7-c28a63339a44`; the downloaded transcript SHA-256 is
  `3d5d81d75de5c4535d6cdf06fdbe1ea4877198b01cf8fa6c04cbb90e3389f7e8`.
  The kind scenario still exercises the normal reservation path, not active
  cancel, crash recovery, or real hardware; the controller chart render
  fixtures in `hack/verify-chart.sh` cover inputs/TLS/readiness/RBAC/
  NetworkPolicy/allowed-image/conditional-rule guards.
- SMTP is not exercised in the runtime controller test (sender is dry-run);
  loopback STARTTLS/auth delivery is covered in `pkg/notify` and the separate
  controller loop tests.
- No multi-replica/HA queue, CRD-backed state, multi-device gang, CPU/NUMA, or
  real MIG profile support is claimed.

## Reproduce

```bash
go test ./pkg/lease -run TestExactDeviceLeaseIdentityBindWindowAndReclaim
go test ./pkg/placement -run TestPlanWindowsDoesNotFreeActiveLeaseAtScheduledEnd
go test ./pkg/placement -run TestPlanWindowsIncludesHoldWindowInCommitments
go test ./pkg/placement -run TestImmediateAndWindowMarginDecisionMatches
go test ./pkg/extender -run TestFlowOverviewSortsCurrentReservationsAndNewestNotifications
go test ./pkg/notify -run TestOutboxFailMatchingAndRequeueFailed
go test ./pkg/deviceprovider
go test ./pkg/admission
cd plugins/kube-scheduler && go test ./cmd/reservation-controller ./claim
cd ../dra-driver && go test ./internal/driver
```
