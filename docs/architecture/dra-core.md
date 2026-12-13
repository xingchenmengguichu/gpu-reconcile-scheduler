# DRA allocation core

Status: **prototype core plus a fake node driver**. This is not a deployed
Kubernetes DRA driver. It does not register with kubelet, publish
`ResourceSlice` objects through the Kubernetes API, prepare CDI devices, or run
in a cluster. It is the allocation logic a driver can wrap.

The standard extender decides a node. DRA is the credible path to a card-level
guarantee because the device identity becomes part of the pod spec: the
scheduler allocates a claim whose device is the card. This page describes the
core that a driver and a scheduler integration would call.

## Model

| Type | Meaning |
|---|---|
| `Pool` | One ResourceSlice publication: pool ID, node, generation, devices |
| `Device` | One allocatable device or partition: identity, card capacity, health, ready time, claim owner |
| `Claim` | One request: claim UID, pod UID, node, slices, memory, selected device, pool generation, state |
| `Protector` | Optional external in-use view, such as a ledger binding |
| `Allocator` | Concurrency-safe allocation, release, pool replacement, validation |
| `Driver` | Fake node lifecycle: prepare allocates once, unprepare releases |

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

## Conformance tests

`pkg/dra/dra_test.go` covers:

- deterministic and exclusive allocation;
- idempotent prepare and changed-request rejection;
- release and device reuse;
- unhealthy, not-ready, and externally protected devices;
- pool generation replacement and stale claims;
- request larger than the device;
- duplicate device identity across pools;
- fake driver prepare/unprepare, including repeated unprepare.

## What remains

- Kubernetes DRA API types, `ResourceSlice`/`ResourceClaim` publication, and a
  real kubelet plugin registration.
- CDI device injection and the device plugin/DRA driver plumbing.
- Scheduler integration: claim creation, node selection, and claim status.
- Cluster conformance: prepare/unprepare retries, pod restart, node restart,
  and device health changes.
- MIG/partition layout and pool replacement during a live workload.
- A real multi-node GPU test. Until then, no card-level enforcement claim.

The standard extender remains the supported node-level integration. A DRA
driver can call this core, but the core alone does not make the kubelet use a
device.
