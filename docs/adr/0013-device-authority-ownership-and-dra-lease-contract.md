# 0013: Device authority, ownership capability, partition identity, and DRA lease contracts

- Status: Accepted
- Date: 2026-12-19

## Context

The post-PR #254 audit found that the local closure still relied on advisory
checks and synthetic happy paths:

- Admission summed card capacity but never enforced exact `DeviceID` or
  `(CardID, PartitionID)` conflicts, so two pods could hold the same GPU or
  partition.
- DRA-originated leases were rejected by the admission ownership manifest
  because the driver's cards are owned by `dra` while admission always checked
  `lease`.
- Multiple DRA devices could not represent partitions of one canonical card
  because device-card identity validation required globally unique card IDs.
- The DRA driver's deterministic reserve request ID could replay a terminal
  lease after a rollback and wedge every kubelet retry; recovery trusted a
  persisted lease ID without checking that the lease was still live; the lease
  protector compared unqualified device IDs.
- The pod lifecycle controller could complete or abort a DRA lease on terminal
  pod state before kubelet called `NodeUnprepareResources`.

## Decision

1. **Admission is the exact-device authority.** `admission.Config` accepts a
   `DeviceSource` (and `serve` accepts `-device-map`). A create/reserve with
   `device_id` or `partition_id` is rejected unless the canonical
   `<pool>/<device>` exists in the published inventory, belongs to the resolved
   card, and matches the published partition. Under the store writer lock,
   admission rejects any live lease that overlaps the same `DeviceID` or the
   same `(CardID, PartitionID)`. Legacy card-level leases and exact-device
   leases cannot coexist on the same card. Legacy records without device fields
   remain readable.
2. **Ownership is caller-scoped.** `admission.Caller` accepts an optional
   `owner` (`lease` default, or `dra`). The static ownership manifest still
   applies, but a `dra`-scoped caller may create for cards assigned to `dra`;
   ordinary callers remain `lease`-only. This uses one manifest instead of
   contradictory per-component manifests.
3. **Card and partition identity are separate.** `pkg/dra` may publish multiple
   devices for one canonical card only when every device has a non-empty,
   distinct `partition_id` and the card's node/UUID/PCI identity agrees.
   Partition IDs are unique per card; UUIDs remain globally unique across card
   IDs and PCI addresses node-local.
4. **Lease source scopes terminal transitions.** `model.Lease` and create
   payloads carry optional `source` (`dra`, `reservation`, or empty legacy).
   The DRA driver owns terminal completion/abort at unprepare for `dra` leases;
   the generic pod lifecycle controller may heartbeat a running DRA lease but
   does not complete or abort it from pod terminal/deletion/missing state. Pod
   node mismatches are ignored rather than applied to a lease.
5. **DRA driver lease attempts are retry-safe.** A prepare attempt uses a fresh
   attempt-qualified reserve/activate request ID; a terminal replay rotates the
   attempt instead of reusing it. A non-fresh prepare reuses the live lease
   recorded in prepared state after verifying its state. Recovery verifies that
   every persisted `leaseId` is still pending/active before restoring prepared
   devices; terminal/missing leases fail closed and preserve state for operator
   resolution. The allocator's live-lease protector uses qualified identities
   and is refreshed before prepare.
6. **The follow-up runtime closure remains separate.** A placement/claim
   controller that preallocates leases and exact `ResourceClaim` device
   selectors, a runtime reservation/notification controller, combined kind
   evidence, and Flow v2 remain required before G-106 can be considered closed.

## Alternatives

- Rely on placement/reservation planners for exact-device exclusion: rejected
  because both are advisory and concurrent admission could double-book.
- Give DRA cards to owner `lease` so admission passes: rejected because it
  breaks the static mutual-exclusion contract and hides the owner mismatch.
- Represent each partition as a separate card ID: rejected because card-scoped
  capacity/lease semantics cannot relate partitions of one physical card.
- Let the generic pod controller terminate DRA leases: rejected because it can
  free admission capacity before the device is unprepared and CDI removed.

## Consequences

- Admission rejects exact-device/partition double-booking even when aggregate
  card capacity remains; legacy callers must pass canonical device IDs or use a
  configured device inventory for exact requests.
- DRA server tests, partition fixtures, and ownership callers must use the new
  owner/source/identity rules; existing journals without fields remain valid.
- The driver and controller have clearer lifecycle ownership. The remaining
  gaps are preallocation/claim control, runtime reservation service, metrics,
  panel correctness, Flow v2, and combined kind validation, tracked in
  [end-to-end-flow.md](../architecture/end-to-end-flow.md).
