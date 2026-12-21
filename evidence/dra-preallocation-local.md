# DRA exact-selector preallocation local evidence

## Claim

The DRA-first preallocation path is covered locally: admission persists and
replays `claim_id`, the DRA publisher exposes exact node/device/card/partition
attributes, the claim builder produces a v1 `ResourceClaim` selector that the
Kubernetes DRA CEL compiler evaluates to true only for the target device, the
placement preallocator reserves a pending placement lease before creating the
claim/Pod and fails before claim creation on admission conflict, and the DRA
driver adopts/activates the preallocated lease during prepare and releases it
on unprepare. The combined synthetic-kind scenario passed in GitHub-hosted
Actions runs 50467158988 (one-shot path), 50479995937 with final rerun
50481319134, and 50708508718 (reservation path) with synthetic devices.

## Setup

- `plugins/kube-scheduler/claim` tests:
  - `TestExactSelectorSupportsConfigurableAttributeContract` verifies the
    selector attribute domain and device type can be configured for a future
    non-synthetic provider.
  - `TestExactSelectorMatchesOnlyTarget` compiles the selector with
    `k8s.io/dynamic-resource-allocation/cel.GetCompiler` and evaluates the
    target device plus mutations of driver, node, device_id, card_id, and
    partition_id (C-identifier attribute names required by the API server).
  - `TestBuildResourceClaimAndPodExactTarget` checks the `Exactly` request
    shape (DeviceClass, ExactCount=1, CEL selector) and Pod claim references.
  - `TestPreallocateReservesLeaseThenCreatesExactClaimAndPod` uses a real
    admission HTTP handler over loopback with a file journal and fake
    Kubernetes claim/pod clients, asserts the pending `source=placement` lease
    is visible before claim creation, verifies idempotent retry, and confirms a
    competing request for the same device fails at admission without creating a
    claim.
  - `TestPreallocateAbortsLeaseWhenClaimCreationFails` verifies the pending
    lease is aborted to `failed` when ResourceClaim creation fails.
  - `TestControllerCreatesClaimAtHoldAndPodAtStart` in
    `cmd/reservation-controller/runtime_test.go` drives the reservation
    controller with real admission HTTP and fake Kubernetes clients: hold
    creates the pending lease plus exact claim and binds the claim UID; start
    creates the Pod and binds the real Pod UID before activation.
  - `TestExactDeviceLeaseIdentityBindWindowAndReclaim` validates immutable
    bindings, early activation rejection, active exact-device lease survival
    under idle reclaim, and same-name recreation after a terminal lease.
- `plugins/dra-driver/internal/driver` tests:
  - `TestPrepareAdoptsPreallocatedPlacementLease` prepares a claim with a
    preallocated pending `source=placement` lease and verifies the same lease
    ID is activated and persisted in prepared state, then released by
    `NodeUnprepareResources`.
  - `TestPrepareRejectsMismatchedPreallocatedLease` verifies a preallocated
    lease naming another device fails closed without changing the lease or
    leaving a live allocator allocation.
  - `TestPrepareIgnoresTerminalLeaseFromOlderClaimUID` and
    `TestPrepareRejectsUnboundPreallocatedLease` verify claim-UID/Pod-UID
    binding and same-name recreation behavior.
  - `TestRecoverQuarantinesUnrecoverableClaimsAndRecoversHealthyClaims` verifies
    per-claim quarantine while a healthy claim still recovers.
  - `TestLegacyPublisherOutputUnchanged` and
    `TestMappedPublisherPublishesDeterministicIdentityAttributes` assert the
    expanded ResourceSlice attributes (type, device_id, node, card_id, plus
    mapped UUID/PCI/form/partition attributes).
- `pkg/admission`: `TestAdmissionPersistsAndReplaysClaimID` verifies
  claim-id persistence, status view, and replay mismatch rejection.
- `pkg/flow`: Flow v2 transcript is recorded in
  [full-flow-local.md](full-flow-local.md) (four cards/two nodes, NVLink rank
  effect, loopback SMTP, backfill baseline, stale replan, hold failure, panel
  consistency).
- Combined kind script: `test/e2e/dra/combined.sh` (workflow job
  `kind-dra-combined`); it builds admission, driver, workload,
  placement-controller, and reservation-controller local images in a
  single-node kind 1.35.8 cluster. It asserts exact selector/CDI/lease identity
  plus competing-claim failure and unprepare release for the one-shot path,
  and the reservation-controller path (hold creates lease/claim, start creates
  Pod, driver adopts the bound lease, pod deletion/unprepare releases it).
  GitHub Actions run 50479995937 (job 155759774855) passed the expanded script
  including both paths; the reservation section produced Pod
  `gpu-res-d825f01e4812-pod` with `DEVICE=gpu-0`/`MOUNT_OK`, exact selector
  for `gpu-0`/`card-0`, active lease `lease-2`
  (`claim=dra-driver/gpu-res-d825f01e4812`, bound Pod UID
  `557004b4-0c5c-41d4-8ad1-840720f11c5f`), and released it after Pod deletion.
  Final rerun 50481319134 (job 155763884026, commit `adf672a`) also passed;
  its downloaded transcript has SHA-256
  `eb21251ef6c84f2f501f98db8cd7129ea1a4db60d1afe85aca503c5616d2df82`,
  with bound Pod UID `b80319a8-ea07-41c9-b1ca-d410158a747f`.
  Rerun 50708508718 (job 156473439705, head commit `88c590b`) passed the
  reservation path with the new Pod security context and node-read RBAC;
  its downloaded transcript has SHA-256
  `3d5d81d75de5c4535d6cdf06fdbe1ea4877198b01cf8fa6c04cbb90e3389f7e8`
  and bound Pod UID `da258eff-dccc-41bc-aed7-c28a63339a44`.
  The earlier one-shot run 50467158988 passed its assertions:
  `lease-1` was pending after placement-controller, the Pod ran with
  `DEVICE=gpu-0`/`MOUNT_OK`, admission showed `lease-1` active with
  `claim=dra-driver/prealloc-claim-1`, the competing claim stayed unallocated,
  and deleting the Pod released the lease after unprepare
  (`e2e combined: passed`; artifact `kind-dra-combined-transcript`).

## Result

All local unit/loopback tests above pass (`go test ./pkg/admission
./pkg/flow`, `cd plugins/kube-scheduler && go test ./...`, `cd
plugins/dra-driver && go test ./...`). The CEL compiler confirms the selector
does not match any of the mutated non-target devices. In the synthetic kind
run, the selector was:
`device.driver == "dra.gpu-reconcile.io" && device.attributes["gpu-reconcile.io"]["type"] == "fake-gpu" && device.attributes["gpu-reconcile.io"]["node"] == "<node>" && device.attributes["gpu-reconcile.io"]["device_id"] == "gpu-0" && device.attributes["gpu-reconcile.io"]["card_id"] == "<node>/card-0"`.
Synthetic-kind evidence only; no real GPU/MIG or HA claim.

## Boundary

- Synthetic devices, loopback admission HTTP, fake Kubernetes claim/pod clients
  in unit tests, and a fake-clock/SMTP-loopback flow. The kind combined run uses
  synthetic stand-in device nodes inside a GitHub-hosted single-node kind
  cluster; no real GPU/MIG, NVLink/PCIe discovery, multi-host admission/etcd HA,
  or registry push.
- The combined kind workflow transcript artifact has GitHub's 14-day retention;
  the run/job IDs and assertions are recorded above, not a durable raw-log
  archive. Run 50708508718 (job 156473439705, head commit `88c590b`) is the
  latest recorded reservation-path run; it does not exercise active cancel,
  crash recovery, or real hardware.
- The placement-controller remains a one-shot local/Job binary; the Helm chart
  now optionally deploys the single-writer reservation-controller with a
  persistent volume, explicit input ConfigMap or state-volume opt-in,
  fsGroup/non-root security context, optional TLS, `/readyz`, node-get RBAC,
  `allowedPodImages`, NetworkPolicy metrics ingress, and conditional reservation
  alerts. The combined kind script runs synthetic devices on one node; it does
  not prove multi-host, real GPU/MIG, HA, or external email behavior.
- G-106 remains `in-progress`; no assessment-score change.

## Reproduce

```bash
go test ./pkg/admission ./pkg/flow
cd plugins/kube-scheduler && go test ./...
cd ../dra-driver && go test ./...
bash -n test/e2e/dra/combined.sh
# Synthetic kind run (requires docker/kind/kubectl/python3):
# bash test/e2e/dra/combined.sh
```
