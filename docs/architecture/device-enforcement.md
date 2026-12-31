# Device enforcement

The extender decides whether a node may receive a GPU pod. It does not decide
which physical device the container receives, and it keeps no reservation or
lease across decisions: concurrent or repeated decisions against one telemetry
snapshot can over-admit memory until the next sample. The tagged kube-scheduler
framework adapter can hold a chosen card in a pending/active lease, but it does
not enforce device identity and has no real-cluster conformance run. The
separate `plugins/dra-driver` fixture implements a device path (ResourceSlice,
CDI, and a synthetic device lifecycle); real GPU enforcement is still a design
note, not a validated feature.

## Why node-level is not enough

The standard kube-scheduler extender protocol has `filter`, `prioritize`, and
`preempt` verbs. It has no `Reserve`, `PreBind`, or `Bind` hook, and its response
is a node name or a node score. After the scheduler binds the pod, the kubelet
asks a device plugin or a DRA driver for a device. That component does not see
the extender's card choice, so it can place the container on a different card
from the one the gate scored.

The result is a correct node-level admission but no card-level guarantee. A
deployment that needs the measured card must add one of the mechanisms below.

## Options

| Path | Where the card is chosen | What it guarantees | Cost |
|---|---|---|---|
| Standard extender only | Nowhere; the device plugin chooses | Node has at least one card that passes the gate | Already implemented |
| Extender + pod annotation | A controller or webhook writes `gpu-reconcile/card`; nothing in the standard device plugin path reads it | No enforcement guarantee | Not a supported path; see the note below |
| kube-scheduler framework plugin | Inside the scheduler, in `Filter`/`Score`/`Reserve`/`PreBind` | Reserve can hold the card and PreBind can persist the choice | High; needs `k8s.io/kube-scheduler`/`k8s.io/kubernetes` dependencies and a scheduler build; still does not make the kubelet use the card |
| DRA | The scheduler's DRA plugin allocates a `ResourceClaim` whose device is the card | Device identity and allocation are part of the pod spec | High; needs a DRA driver, ResourceSlice publication, and Kubernetes 1.35 GA `resource.k8s.io/v1` |
| Standalone scheduler | Our own scheduling loop with an informer, queue, and bind | Full control | Very high; duplicates kube-scheduler |

The annotation row is not a supported enforcement path. The standard device
plugin API's `AllocateRequest` carries container device IDs, not pod metadata,
so a device plugin cannot read the pod annotation at allocation time. A
mutating webhook that sets a vendor runtime variable such as
`NVIDIA_VISIBLE_DEVICES` bypasses the device plugin; it is vendor-specific and
not portable. DRA is the only row that makes the device identity part of the
pod spec and therefore the only credible card-level guarantee in this table.

## Experimental multi-card DRA path

[ADR 0031](../adr/0031-multicard-dra-claim-and-lease.md) defines a default-off
single-node path for multiple cards with one card per Pod and one live lease
per card (`max-live-leases-per-card=1`). It requires Kubernetes 1.35 DRA
(`resource.k8s.io/v1`), a driver publishing ResourceSlice identity attributes,
and exact ResourceClaim selectors; a webhook injects a scheduling gate and
claim reference, and the gate controller reserves, creates the exact claim,
binds, activates, and only then removes the gate. The synthetic kind spike and
deterministic model experiment are `claim_grade=false`; no real multi-card GPU,
NVIDIA DRA, N cards per Pod, or claim-grade result is claimed. The default-off
read-only panel does not enforce devices.

## Recommended sequence

1. **Keep the standard extender as the node-level admission and score stage.**
   It is the supported upstream integration and it does not need Kubernetes
   dependencies.
2. **Use DRA where the cluster supports it.** A DRA driver can publish card
   capacity and device attributes; the scheduler allocates a claim. This is
   the shortest path to a card-level guarantee because the device identity is
   part of the pod spec. The old research archive's `scheduler/dra.go`
   projection and `partition/layout` planner are useful references for
   attributes, in-use protection, and deterministic placement, but they target
   an alpha API and are not ported.
3. **Use the tagged framework adapter for in-scheduler
   Filter/Score/Reserve/PreBind.** The adapter reuses `pkg/reconcile`,
   `pkg/feasibility`, `pkg/scoring`, and `pkg/plugin`; it validates/caches in
   `PreFilter`, holds pending/active leases in the injected lease manager (or
   delegates to HTTP admission / a direct etcd-backed store), supports optional
   TTL-cached live-lease hydration, strict card form policy, and static
   ownership filtering, and releases lease state on failed `Bind`/`Unreserve`.
   Tagged tests use an injected `CardSource` (including a file-snapshot
   source); real kube-scheduler cluster conformance and device enforcement are
   still open, and the kubelet still asks the device plugin or DRA driver for a
   device.
4. **Do not build a standalone scheduler until a DRA or shared-state device
   plugin path exists.** A standalone scheduler inherits queueing, HA, leader
   election, CRDs, and upgrade work that the standard extender avoids.

## Allocation core and driver module

`pkg/dra` implements the allocation logic the driver module wraps: pools,
devices, claims, pool generations, in-use protection (the union of the device
claim and an external protector), ready delay, deterministic selection, and a
scheduler-pinned allocation path. `plugins/dra-driver` is a real kubelet DRA
driver module — plugin registration, ResourceSlice publication, CDI spec
files, the `dra.v1.DRAPlugin` gRPC surface (`resource.k8s.io/v1`), and a
prepared-claim journal replayed on restart — and it passes single- and two-node
kind conformance with synthetic devices (see
[the conformance evidence](../../evidence/dra-conformance.md)). The devices
are fixtures; GPU hardware enforcement and real multi-node GPU operation
remain. Optional `-device-map` maps DRA devices to canonical card IDs/UUID/PCI/
form/partition and publishes ResourceSlice identity attributes; optional
`-ownership-file` enforces the static `dra`/`lease` ownership contract, and the
same shared `pkg/cardownership` manifest is optionally enforced by admission
new creates, extender decisions, and adapter reserve paths. With optional
`-admission-url`, the driver adopts/activates a preallocated lease when claim/Pod
UIDs, node, card, device, and partition match, or creates/activates an
exact-device lease under its lifecycle lock before CDI, and fails prepare
closed on a lease conflict, identity mismatch, or terminal preallocated lease;
the lease is completed or aborted on unprepare. Recovery quarantines an invalid
prepared claim/device and blocks that device until kubelet unprepare confirms
the old workload is gone. The optional single-host `reservation-controller`
(ADR 0017/0018) creates the exact claim at hold and the Pod at start for managed
reservations and has an optional Helm component; synthetic kind run 50708508718
passed the reservation path with synthetic devices. That is local loopback and
synthetic-kind evidence and does not change the fact that the standard extender
and adapter still cannot choose a device or bind a ResourceClaim. This bilateral
static contract plus optional driver lease coupling is not a shared atomic
occupancy authority and does not change node-level device attachment.
`pkg/deviceprovider` is only an offline provider-neutral inventory contract and
nvidia-smi listing/CSV parser for future provider integration; it performs no
NVML discovery, MIG creation, or NVIDIA DRA integration. See [DRA allocation
core](dra-core.md).

## What a framework plugin must solve

| Problem | Requirement |
|---|---|
| Card inventory | A node-to-card view with declared and measured values, refreshed from telemetry |
| Card choice | `Reserve`/`PreBind` must persist the chosen card; a pod annotation or a DRA claim |
| Device enforcement | A DRA driver (or a documented shared-state device plugin design) must honor the persisted choice; the standard device plugin API cannot read pod metadata |
| Failure recovery | `Unreserve` on a failed bind; a terminal lease transition on eviction |
| Conformance | A real kube-scheduler test that asserts the container sees the chosen card |
| HA | A shared lease store or a single-writer design; the extender is stateless, the tagged adapter keeps in-process leases by default and can delegate reserve/prebind/unreserve to the single-writer admission service via `Config.Admission`, and the journal/recover path is single-writer with an ordered-handoff epoch guard |

## Old-repo ideas worth keeping

The old archive's partition manager has four ideas that survive a rewrite:

- **Device identity plus pool generation**, so a stale view cannot allocate a
  recreated device.
- **In-use protection as a union**: a ledger binding or any claim allocation,
  covering the window between allocation and the pod reaching the node.
- **Ready delay** for newly created or repartitioned devices.
- **Deterministic tie-breaks** for placement and destruction.

The old partition driver used the Kubernetes 1.31 alpha DRA API, a fake backend,
and a kind-only test. It is a design reference, not a dependency to add.

## Boundary

This repository implements a DRA driver fixture (`plugins/dra-driver`) that
proves the claim path on kind with synthetic devices, and a tagged
kube-scheduler framework adapter that has not been run on a real cluster. It
does not implement a production device plugin or MIG, and the fixtures make no
claim about GPU hardware. The ADR 0031 multi-card path is experimental, default
off, and validated only by the deterministic model and synthetic spike. The
extender can reject a node whose measured card cannot hold the request; it
cannot make the kubelet use that card. Any claim about card-level placement on
real GPUs requires the work above.
