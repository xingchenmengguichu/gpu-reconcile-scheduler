# DRA exact-selector preallocation local evidence

## Claim

The DRA-first preallocation path is covered locally: admission persists and
replays `claim_id`, the DRA publisher exposes exact node/device/card/partition
attributes, the claim builder produces a v1 `ResourceClaim` selector that the
Kubernetes DRA CEL compiler evaluates to true only for the target device, the
placement preallocator reserves a pending placement lease before creating the
claim/Pod and fails before claim creation on admission conflict, and the DRA
driver adopts/activates the preallocated lease during prepare and releases it
on unprepare. A combined kind script is included for manual execution and has
**not** been run in this environment.

## Setup

- `plugins/kube-scheduler/claim` tests:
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
- `plugins/dra-driver/internal/driver` tests:
  - `TestPrepareAdoptsPreallocatedPlacementLease` prepares a claim with a
    preallocated pending `source=placement` lease and verifies the same lease
    ID is activated and persisted in prepared state, then released by
    `NodeUnprepareResources`.
  - `TestPrepareRejectsMismatchedPreallocatedLease` verifies a preallocated
    lease naming another device fails closed without changing the lease or
    leaving a live allocator allocation.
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
- Combined kind script: `test/e2e/dra/combined.sh` (manual-only workflow job
  `kind-dra-combined`); it builds admission, driver, workload, and
  placement-controller local images and asserts exact selector/CDI/lease
  identity plus competing-claim failure and unprepare release.

## Result

All local unit/loopback tests above pass (`go test ./pkg/admission
./pkg/flow`, `cd plugins/kube-scheduler && go test ./...`, `cd
plugins/dra-driver && go test ./...`). The CEL compiler confirms the selector
does not match any of the mutated non-target devices. The combined kind script
passes `bash -n` syntax validation only; no kind transcript is claimed here.

## Boundary

- Synthetic devices, loopback admission HTTP, fake Kubernetes claim/pod clients,
  and a local fake-clock/SMTP-loopback flow. No real GPU/MIG, NVLink discovery,
  cluster, HA, or registry.
- The combined kind script requires Docker/kind/kubectl/python3 and has not
  been executed on a cluster in this environment; its workflow job is gated to
  `workflow_dispatch`. Do not cite it as passing kind evidence until a
  transcript/artifact is recorded.
- The placement-controller is a one-shot local/Job binary; the Helm chart does
  not deploy it or a controller ServiceMonitor.
- G-106 remains `in-progress`; no assessment-score change.

## Reproduce

```bash
go test ./pkg/admission ./pkg/flow
cd plugins/kube-scheduler && go test ./...
cd ../dra-driver && go test ./...
bash -n test/e2e/dra/combined.sh
# Manual kind run (requires docker/kind/kubectl/python3):
# bash test/e2e/dra/combined.sh
```
