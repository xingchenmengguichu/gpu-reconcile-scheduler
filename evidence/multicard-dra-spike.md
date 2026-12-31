# Multi-card DRA exact-binding spike

> Scope: design-gate spike for [ADR 0031](../docs/adr/0031-multicard-dra-claim-and-lease.md)
> and [the multi-card flow](../docs/architecture/multicard-flow.md).
> Status: recorded ｜ Last updated: 2026-12-31 ｜ claim_grade=false.

## Claim

On a single-node kind cluster running Kubernetes v1.35.8 with the repository's
synthetic DRA driver and two synthetic devices, Kubernetes accepts a gated Pod
whose `resourceClaimName` does not exist yet, and the Pod stays
Pending/SchedulingGated. An exact ResourceClaim selector naming one published
device is allocated to that device and injected into the container after the
gate is removed. A selector naming the wrong card/device combination, and a
second claim for the already-held card, stay unallocated with the Pod Pending.
Deleting a gated Pod leaves an unallocated claim that must be cleaned up
explicitly; deleting a running Pod invokes kubelet unprepare and removes the
driver prepared-state entry and CDI spec. This is a synthetic single-node
fixture; it is not a real GPU, NVIDIA DRA, admission/lease, or claim-grade
result.

## Setup

- Repository on the `0.0.8` baseline, with the spike script
  (`test/e2e/multicard-spike/run.sh`) and the claim package test
  `TestExactSelectorSelectsOnlyTargetAmongPublishedDevices`.
- Docker Desktop and kind v0.25.0 on a Windows Git Bash shell with
  `MSYS_NO_PATHCONV=1`; kind was supplied through `KIND_BIN` because it was not
  on the default `PATH`. A temporary kubeconfig isolated every `kubectl` call.
- Pinned node image `kindest/node:v1.35.8` with digest
  `sha256:07b2536e30b803ed61d1677a79df6115f798ce64c80f9e22f6ed45afd09323c0`
  and `deploy/dra/kind-config.yaml` (containerd CDI dirs enabled; Kubernetes
  1.35 DRA has no per-component feature-gate patch).
- Images rebuilt locally from `deploy/images/Dockerfile.dra-driver` and
  `deploy/images/Dockerfile.dra-workload`, then loaded with the `docker save |
  docker exec ... ctr import` fallback because `kind load docker-image` fails
  on this Docker Desktop containerd store.
- `deploy/dra/rbac.yaml`, `deploy/dra/deviceclass.yaml`, and
  `deploy/dra/daemonset.yaml` were applied unchanged. The driver published two
  synthetic devices (`gpu-0`, `gpu-1`) at pool generation 1; the default legacy
  publisher sets `card_id` equal to the device name and publishes `type`, `node`,
  `device_id`, and `card_id`.
- The cluster name default includes the shell PID and the script always deletes
  the cluster on exit. No shared cluster, `SKIP_CLUSTER_CREATE`, or
  `KEEP_CLUSTER` option is used. No Python is used.

## Result

`KIND_BIN=<kind> bash test/e2e/multicard-spike/run.sh` exited 0 and ended with:

```text
== multicard DRA spike passed (synthetic fixtures; claim_grade=false) ==
```

The run's ResourceSlice excerpt:

```text
spec:
  devices:
  - attributes:
      gpu-reconcile.io/card_id:
        string: gpu-0
      gpu-reconcile.io/device_id:
        string: gpu-0
      gpu-reconcile.io/node:
        string: gpu-reconcile-multicard-spike-404034-control-plane
      gpu-reconcile.io/type:
        string: fake-gpu
    name: gpu-0
  - attributes:
      gpu-reconcile.io/card_id:
        string: gpu-1
      gpu-reconcile.io/device_id:
        string: gpu-1
      gpu-reconcile.io/node:
        string: gpu-reconcile-multicard-spike-404034-control-plane
      gpu-reconcile.io/type:
        string: fake-gpu
    name: gpu-1
  driver: dra.gpu-reconcile.io
  nodeName: gpu-reconcile-multicard-spike-404034-control-plane
  pool:
    generation: 1
    name: gpu-reconcile-multicard-spike-404034-control-plane
    resourceSliceCount: 1
```

Key transcript excerpt:

```text
pod accepted: phase=Pending reason=SchedulingGated gate=gpu-reconcile/lease-bound
PASS: API server accepted gated Pod with missing claim; Pod stayed Pending (phase=Pending)
after gate removed without claim: phase=Pending reason=SchedulingGated
PASS: gate removal without a claim does not run the Pod (phase=Pending, reason=SchedulingGated)
claim spike-claim-exact-gpu0 does not exist yet (as expected before controller creation)
while gated: claim allocation='' pod phase=Pending reason=SchedulingGated
pod node=gpu-reconcile-multicard-spike-404034-control-plane allocation={"devices":{"results":[{"device":"gpu-0","driver":"dra.gpu-reconcile.io","pool":"gpu-reconcile-multicard-spike-404034-control-plane","request":"gpu"}]},"nodeSelector":{"nodeSelectorTerms":[{"matchFields":[{"key":"metadata.name","operator":"In","values":["gpu-reconcile-multicard-spike-404034-control-plane"]}]}]}} logs=DEVICE=gpu-0 CLAIM=3aa4e98b-9f84-47e6-ad8b-3d20faee7352 MOUNT_OK 
gpu1 allocation={"devices":{"results":[{"device":"gpu-1","driver":"dra.gpu-reconcile.io","pool":"gpu-reconcile-multicard-spike-404034-control-plane","request":"gpu"}]},"nodeSelector":{"nodeSelectorTerms":[{"matchFields":[{"key":"metadata.name","operator":"In","values":["gpu-reconcile-multicard-spike-404034-control-plane"]}]}]}} logs=DEVICE=gpu-1 CLAIM=95098c29-8887-472a-916b-d62fa2a34a9b MOUNT_OK 
spike-wrong-combo phase=Pending
spike-second-gpu0 phase=Pending
spike-claim-wrong-combo allocation=''
spike-claim-second-gpu0 allocation=''
FailedScheduling   pod/spike-wrong-combo   0/1 nodes are available: 1 cannot allocate all claims. still not schedulable, preemption: 0/1 nodes are available: 1 Preemption is not helpful for scheduling.
FailedScheduling   pod/spike-second-gpu0  0/1 nodes are available: 1 cannot allocate all claims. still not schedulable, preemption: 0/1 nodes are available: 1 Preemption is not helpful for scheduling.
claim spike-early-claim remains after Pod deletion: allocation=''
before: cdi=2; after Pod delete: claim allocation='' cdi=1
after deleting both running Pods: cdi=0 state={"entries":[],"mapping_digest":"2e882f9b4379d06db4312fbcf77cd783f13dfc026aec353cb6ce0ede513e71dc"}
NOTE: lease activation and claim/lease name mismatch fail-closed are not exercised by this API-level spike (deploy/dra runs without -admission-url); see plugins/kube-scheduler/claim and plugins/dra-driver unit tests.
```

Both negative Pods reported the same `cannot allocate all claims` reason.

### Step results

| Requirement | Result | Observed |
|---|---|---|
| Reuse `deploy/dra` on kind v1.35.8 with two synthetic devices | pass | Driver became ready and published one ResourceSlice with `gpu-0` and `gpu-1`. |
| Gated Pod referencing a non-existent ResourceClaim | pass | API server accepted the Pod; phase `Pending`, condition `PodScheduled=False` reason `SchedulingGated`, gate present; claim absent. |
| Exact claim sequence and device injection | pass | Claim created while gated remained unallocated (`allocation=''`); after gate removal the allocation result named `gpu-0` on the node pool and container logs printed `DEVICE=gpu-0 ... MOUNT_OK`. The second exact claim bound `gpu-1` with different logs and allocation. |
| Negative exact selectors | pass | Wrong card/device (`device_id=gpu-0`, `card_id=gpu-1`) and duplicate held card (`gpu-0`) stayed `Pending`, unallocated, with `FailedScheduling: cannot allocate all claims`. |
| Pod deleted before gate removal | pass | Deleting the gated Pod left the exact claim present and unallocated; explicit claim deletion was required and succeeded. |
| Gate removed before claim exists | pass | Pod remained `Pending` with the old `SchedulingGated` condition; it did not become Running and no claim appeared. |
| Running Pod deletion and driver cleanup | pass | Deleting the running `gpu-0` Pod cleared its claim allocation, removed its prepared-state entry and CDI spec (`cdi 2 -> 1`); after both Pods were deleted, CDI count was 0 and state entries were empty. |
| Lease/claim identity mismatch | not exercised on cluster | The spike uses `deploy/dra/daemonset.yaml` without `-admission-url`, so there is no admission service and no lease activation. Existing unit tests cover fail-closed identity rules: `TestAdmissionPersistsAndReplaysClaimID`, `TestPreallocateTargetCleanupRefusesToDeleteReplacedClaim`, and `TestPrepareRejectsMismatchedPreallocatedLease` / `...AgainstAdmissionHTTP` (claim UID and Pod UID mismatch). |
| No partial or duplicate allocation | pass within scope | Each allocated claim named one device; both running Pods held distinct devices; no duplicate allocation was observed. The final cleanup left no CDI spec and an empty prepared-state entry list. |

### Unit test

The new test `TestExactSelectorSelectsOnlyTargetAmongPublishedDevices` in
`plugins/kube-scheduler/claim` builds selectors from the published attribute
contract and runs them through the DRA CEL compiler. It matches the target
`(node-a, gpu-0, node-a/card-0)` device among two same-node devices and one
other-node device; selectors for the wrong card and wrong device match no
device.

```text
=== RUN   TestExactSelectorSelectsOnlyTargetAmongPublishedDevices
--- PASS: TestExactSelectorSelectsOnlyTargetAmongPublishedDevices (0.00s)
PASS
ok      github.com/xingchenmengguichu/gpu-reconcile-scheduler/plugins/kube-scheduler/claim    0.289s
```

`go test ./claim -count=1` passed in the scheduler module and `go test ./...
-count=1` passed in the DRA driver module. The focused identity-mismatch checks
also passed:

```text
=== RUN   TestPrepareRejectsMismatchedPreallocatedLease
--- PASS: TestPrepareRejectsMismatchedPreallocatedLease (0.00s)
=== RUN   TestPrepareRejectsMismatchedPreallocatedLeaseAgainstAdmissionHTTP
    --- PASS: TestPrepareRejectsMismatchedPreallocatedLeaseAgainstAdmissionHTTP/claim_UID_mismatch (0.03s)
    --- PASS: TestPrepareRejectsMismatchedPreallocatedLeaseAgainstAdmissionHTTP/pod_UID_mismatch (0.02s)
ok      github.com/xingchenmengguichu/gpu-reconcile-scheduler/plugins/dra-driver/internal/driver    0.334s
```

## Gate ordering finding

A gated Pod is not scheduled, so the scheduler cannot allocate its
ResourceClaim before the gate is removed. In this run the claim created for the
gated Pod stayed unallocated while the gate existed and was allocated only
after the gate was removed. The controller sequence is therefore: reserve the
pending lease, create the exact claim, bind the claim and Pod identities,
activate the lease, then remove the gate. Scheduler allocation and kubelet
prepare follow gate removal. A controller must not wait for an
`allocationResult` before removing the gate.

Removing the gate without a claim did not run the Pod. The Pod remained
Pending with the previous `SchedulingGated` condition and no allocation; the
API did not synthesize a claim. The condition text is stale relative to the
modified spec, so the controller must never rely on it as proof that a claim
exists.

## Boundaries and remaining risks

- Synthetic devices only: no GPU, CUDA, NVML, NVIDIA DRA, MIG, or real memory
  accounting. The injected device nodes are stand-in character devices and the
  environment variable is a fixture label.
- Local kind v0.25.0 was used for this run; CI's DRA workflow uses kind v0.33.0
  with the same pinned node image. The Kubernetes API and scheduler behavior
  above are from v1.35.8.
- No admission service, gate controller binary, lease activation, observer, or
  webhook was deployed. The script created and removed the exact claim and
  gated Pod sequence manually to exercise the API and DRA binding.
- Admission atomic selection, `max-live-leases-per-card=1`, per-card baseline
  and release evidence, lease/claim mismatch fail-closed at activation, and
  controller restart recovery are design requirements only in this change.
- Default synthetic devices publish `card_id` equal to `device_id` and no UUID
  or PCI address. Mapped provider identity and UUID/PCI fail-closed checks were
  not exercised on a cluster; the unit test covers the published attribute
  shape only.
- A pending exact claim can be scheduled later when its target card becomes
  free. The script deletes pending negative Pods and claims before releasing
  running Pods; the design relies on admission's one-live-lease-per-card
  enforcement and explicit cleanup to keep a stale claim from taking the card.
- No real multi-card concurrency, OOM, GPU hardware, multi-node, or HA result
  is claimed. `claim_grade=false`.

## Conclusion

Go for the next implementation slices on the synthetic path. The two blocking
questions named in the design gate did not fail: Kubernetes accepted a gated
Pod referencing a non-existent claim, and the exact selector bound only the
target device while wrong-card/wrong-device and duplicate-card selectors stayed
unallocated. The gate ordering is reliable when the gate is present; removing
it before the claim exists blocks the Pod rather than running it.

No-go for claiming real multi-card, NVIDIA DRA, hardware device release, or
claim-grade behavior. The next slices must deploy admission selection,
lease/claim identity activation, the webhook/controller sequence, and the
per-card observer, and then repeat this kind scenario against those real
components before removing the experimental default-off boundary.

## Reproduce

```bash
bash -n test/e2e/multicard-spike/run.sh
KIND_BIN=kind bash test/e2e/multicard-spike/run.sh
(cd plugins/kube-scheduler && go test ./claim -count=1)
(cd plugins/dra-driver && go test ./... -count=1)
```

`KIND_BIN` is only needed when the kind executable is not on `PATH`. The script
creates its own uniquely named cluster and deletes it on exit.
