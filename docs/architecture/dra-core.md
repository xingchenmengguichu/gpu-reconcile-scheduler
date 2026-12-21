# DRA allocation core

Status: **allocation core plus a real DRA driver module**. The core (`pkg/dra`)
is dependency-free allocation logic. The driver module
(`plugins/dra-driver`, a nested Go module) wraps it with the Kubernetes
integration: kubelet plugin registration, `ResourceSlice` publication, CDI
spec files, the `dra.v1.DRAPlugin` gRPC surface, and a prepared-claim
journal replayed on restart. It runs against a real kubelet, scheduler, and
container runtime in the single- and two-node kind conformance
([evidence/dra-conformance.md](../../evidence/dra-conformance.md), pinned to
Kubernetes 1.35.8 and the GA `resource.k8s.io/v1` API).
The devices it publishes are synthetic, so this is not GPU enforcement on
hardware. An offline provider-neutral inventory contract and nvidia-smi
listing/CSV parser live in `pkg/deviceprovider` for future provider
integration; they are not wired into the DRA driver, NVML, MIG creation, or
NVIDIA DRA integration.

The standard extender decides a node. DRA is the credible path to a card-level
guarantee because the device identity becomes part of the pod spec: the
scheduler allocates a claim whose device is the card. This page describes the
core that the driver module calls.

## Model

| Type | Meaning |
|---|---|
| `Pool` | One ResourceSlice publication: pool ID, node, generation, devices |
| `Device` | One allocatable device or partition: identity, card capacity, health, ready time, claim owner |
| `Claim` | One request: claim UID, pod UID, node, slices, memory, selected device, pool generation, state |
| `Protector` | Optional external in-use view, such as a ledger binding |
| `Allocator` | Concurrency-safe allocation, release, pool replacement, validation |
| `Driver` | Fake node lifecycle: prepare allocates once, unprepare releases |

The core serves two allocation paths. Without a pinned device it runs
deterministic selection (smallest device ID, then pool ID). With a pinned
device — `Claim{DeviceID, PoolID, Generation}`, the shape the driver builds
from the scheduler's `AllocationResult` — it validates that exact device:
identity, health, readiness, exclusivity, external protection, capacity, and
pool generation must all match before the claim binds.

The implementation is in `pkg/dra`. It imports only `pkg/model` and the Go
standard library.

## Lifecycle

1. A driver publishes a `Pool` with its generation and devices.
2. The scheduler selects a node and creates a claim for it.
3. `NodePrepareResources` calls `Allocator.Allocate`:
   - reject a claim without a node, a negative request, or a claim UID that is
     already released or stale;
   - skip an unhealthy device, a device that is not ready, a device with a
     claim owner, and a device the external protector reports in use;
   - check the device's card capacity against the request;
   - choose the smallest device ID (then pool ID) for determinism;
   - record the device, pool, and generation on the claim.
4. `NodeUnprepareResources` calls `Allocator.Release`. A second release returns
   false; an unknown unprepare is a no-op.
5. A new pool generation marks every claim on the old generation stale and
   returns them so the driver can unprepare them. A stale claim cannot be
   reallocated under its old UID.

## Invariants

- One device has at most one allocated claim.
- A claim's device, pool, and generation match the published pool.
- A device identity is `(pool, generation, device ID)`; a recreated device with
  the same ID is a different device after a generation change.
- A device that is not ready at the scheduling clock is not allocatable.
- In-use is the union of the device claim owner and the external protector.
- Allocation is idempotent for an identical claim; a changed request is an
  error.
- Selection is deterministic for the same published state.
- `Validate` reports broken state after a restore or pool replacement.

## Canonical card identity and ownership

The DRA core can optionally carry a canonical card identity separate from the
DRA device name: `Device.Card` holds `ID`, node, optional UUID/PCI address,
form, and capacity. Strict helpers in `pkg/dra` can parse a `-device-map` file
and validate mappings with the shared `pkg/model` identity rules: card IDs and
UUIDs are globally unique, PCI addresses are node-local, pool and card node
must agree, and capacity/form values are valid. Without a mapping the legacy
synthetic `gpu-N` behavior and default `pool/device` card IDs are unchanged.

Mapped publishers preserve the card identity through pool replacement and
publish universal `gpu-reconcile.io/type`, `device_id`, `node`, and `card_id`
attributes plus optional `card_uuid`, `card_pci_address`, `form`, and
`partition_id` attributes on ResourceSlice devices (Kubernetes requires
attribute local names to be C identifiers). Attribute,
identity, form, or capacity changes use the existing device-set comparison to
bump the pool generation; enabling or changing a mapping requires
unprepare/drain. A mapped publisher refuses to rebuild a missing ResourceSlice
while prepared claims remain recorded because persisted state does not record
mapped card identity.

A strict ownership manifest (`-ownership-file`) assigns canonical cards to
`dra` or `lease` and rejects duplicate, conflicting, or overlapping entries.
The DRA driver requires every published card to be assigned to `dra` with
matching identity at startup. The manifest is enforced bilaterally through the
shared `pkg/cardownership` package: admission rejects new creates on non-lease
cards while preserving replays, the extender filters standard snapshot cards to
`lease` ownership and rejects caller-supplied non-lease cards, and the tagged
kube-scheduler adapter enforces `lease` ownership on local, remote, and direct
paths (ADR 0008). All processes must share one manifest. This static
deployment mutual-exclusion contract is not a shared atomic occupancy
authority; shared atomic occupancy is not implemented, and operators must keep
the two paths on disjoint card sets.

## Conformance tests

`pkg/dra/dra_test.go` covers:

- deterministic and exclusive allocation;
- idempotent prepare and changed-request rejection;
- release and device reuse;
- unhealthy, not-ready, and externally protected devices;
- pool generation replacement and stale claims;
- request larger than the device;
- duplicate device identity across pools;
- fake driver prepare/unprepare, including repeated unprepare;
- pinned allocations: valid pins bind, changed pins are rejected, a pin on a
  taken device or a stale generation fails.

`plugins/dra-driver/internal/driver` adds a wire-level conformance test: the
real gRPC server over a unix socket answers `GetInfo` (service name
`v1.DRAPlugin`), `NodePrepareResources`, and `NodeUnprepareResources`.

## What remains

- Cluster-scale hardening: a changed device set replaces the allocator pool at
  a newer generation, stale claims fail until kubelet re-prepares, and a
  failed prepare rolls back its allocations, CDI spec, and state entries. The
  kind DRA e2e exercises a synthetic-device node restart with CDI reconstruction
  and fail-closed checks; real device-health changes, MIG/partition changes,
  and real-GPU node restarts are not exercised. The driver keeps a file-backed
  journal of prepared claims and replays it on restart.
- MIG/partition layout and per-partition capacity.
- A real multi-node GPU test. Until then, no card-level enforcement claim on
  hardware.

The kind conformance proves the scheduler → driver → kubelet → CDI → runtime
path with synthetic devices. The standard extender remains the supported
node-level integration.
