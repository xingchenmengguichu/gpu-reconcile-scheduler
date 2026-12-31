# 0031: Multi-card DRA exact claim binding and per-card leases

- Status: Accepted
- Date: 2026-12-31

## Context

The active closed loop targets one node, one GPU, and non-DRA Pods. ADR 0027
and ADR 0029 make the admission authority, the lease-gate controller, the
webhook, and the observer cooperate on one card, with `max-live-leases-per-card`
set to one. The standard kube-scheduler extender decides a node and a score; it
cannot choose or enforce a physical card. DRA is the credible path for a
card-level guarantee because the exact device is part of the Pod's
`resourceClaim` (see [device-enforcement.md](../architecture/device-enforcement.md)).

A multi-card node adds two problems that the single-card loop does not solve:

- An arbitrary Pod has to be enrolled before scheduling, without requiring the
  user to pre-create a ResourceClaim or a Pod template owned by a controller.
- Card selection, lease creation, exact claim creation, and gate removal must
  produce one consistent per-card occupancy; a second Pod must not be able to
  select the same card, and a failed or deleted Pod must not leak a claim or a
  lease.

`plugins/kube-scheduler/claim` already builds an exact-selector ResourceClaim
and preallocates a lease for the placement-controller path (ADR 0016). The
existing webhook skips Pods that already declare resource claims, and the
existing gate controller resolves one configured card. This decision defines
the opt-in multi-card path and the interface requirements for implementing it.
The synthetic kind spike in
[evidence/multicard-dra-spike.md](../../evidence/multicard-dra-spike.md) shows
that Kubernetes 1.35 accepts the enrollment shape and honors the exact
selector; it does not validate a real GPU, NVIDIA DRA, a lease authority, or
claim-grade behavior.

## Scope

The experimental capability is default off and covers:

- one node with multiple physical cards;
- one card per Pod;
- one live lease per card, with admission retaining
  `max-live-leases-per-card=1`;
- enrollment of an ordinary Pod through a mutating webhook that injects a
  scheduling gate, a configured scheduler name, and one deterministic
  ResourceClaim reference;
- atomic card selection and pending-lease reservation in the admission
  authority;
- a gate controller that creates the exact ResourceClaim, binds the claim and
  Pod identities, activates the lease, and then removes the gate;
- DRA allocation by the standard scheduler and kubelet binding through the
  existing DRA driver path;
- a per-card baseline and release-evidence contract for the observer;
- failure, restart, idempotency, and cleanup behavior for this path;
- the design gate and synthetic kind spike recorded in
  [evidence/multicard-dra-spike.md](../../evidence/multicard-dra-spike.md). The
  spike result is `claim_grade=false` and adds no version, tag, or image.

Non-goals for this decision:

- N cards per Pod and the future group API;
- multiple nodes, multi-node scheduling, or cross-node placement;
- multiple live leases per card, time slicing, or shared occupancy;
- high availability, leader election, or a second lease authority;
- real NVIDIA DRA, real GPU or MIG hardware, a real allocator probe, or real
  out-of-memory evidence;
- claim-grade evidence, a new release version, tag, or image;
- changing the default extender, webhook, active-loop behavior, or formal
  contract.

## Decision

### 1. Pod entry and deterministic claim reference

The webhook enrolls matching GPU Pods only when the experimental mode is
enabled. Pods that do not match, CPU-only Pods, and Pods that already carry
ResourceClaims pass through unchanged. A Pod that cannot be represented as
exactly one card is rejected rather than partially enrolled.

For a matching Pod, the webhook injects:

- the scheduling gate `gpu-reconcile/lease-bound`;
- the configured closed-loop scheduler name;
- one `spec.resourceClaims` entry with a deterministic claim name;
- a matching container `resources.claims` entry;
- the conversion that removes any competing extended-resource GPU request from
  the Pod, so the Pod is not scheduled by two device paths at once. The exact
  request conversion is an implementation detail, but a Pod must not carry both
  a GPU extended-resource request and the injected DRA claim for the same
  demand.

The claim name is deterministic from the Pod namespace and name (for example,
a configured prefix plus a hash), is a valid DNS label, and does not depend on
a field that is unavailable at admission time. A recreated Pod with the same
name therefore produces the same claim name. The gate controller must treat
that name as a reference, not as ownership: it verifies the Pod UID and the
lease/allocation identity before adopting or deleting any existing claim. A
same-name claim with another allocation or Pod identity fails closed; cleanup
uses the observed claim UID as a delete precondition.

The webhook does not create the ResourceClaim. The claim name in the Pod spec
may therefore reference an object that does not exist yet. The gate controller
creates that object before the Pod is allowed to schedule.

### 2. Atomic card selection and reservation in admission

Admission gains an opt-in selection-and-reservation interface, separate from
the existing `/reserve` and `/admit` behavior. The interface requirements are:

- The caller supplies the Pod identity, the one-card request (slices, memory,
  tenant/sensitivity and any supported constraint), and an idempotent allocation
  identity. The caller does not choose the card, node, or device.
- Admission reads the trusted card and device inventory and its freshness; it
  never accepts request-supplied cards or telemetry for this path and never
  bypasses the measured gate.
- Selection uses `pkg/placement.Planner` with `pkg/reconcile.Gate`,
  `pkg/feasibility.Checker`, and `pkg/lease.EffectiveCard` over the live lease
  set. A score cannot override a hard rejection, and ties use the existing
  deterministic ordering.
- Selection and pending-lease creation happen in one critical section under
  the admission store writer lock. The response is a committed pending lease
  with node, card, device, optional partition, canonical card identity, claim
  identity, and allocation identity. If no card is feasible, no lease is
  created.
- `max-live-leases-per-card=1` is enforced in the same critical section. A
  second live lease on an occupied card is rejected with the existing
  card-occupied outcome; another free card remains selectable. Idempotent
  replays of the same allocation identity return the original lease and never
  select a second card.
- A retry of the same allocation identity cannot silently move to another card
  after a selection was committed. Releasing or replacing that decision requires
  the explicit terminal or cleanup path.
- The exact endpoint name and JSON field names are implementation choices. The
  semantics above are the contract that the gate controller and tests must
  share with admission.

Admission remains the only lease authority. It does not create a claim or a
Pod; the gate controller owns the Kubernetes object sequence.

### 3. Gate controller sequence

The gate controller reconciles enrolled Pods with the scheduling gate. For one
Pod it performs the following sequence, retrying from the last safe step after
a restart:

1. Verify the Pod is not terminating, has one injected claim reference, one
   gate, and a one-card request. Reject an unsupported shape without removing
   the gate.
2. If no lease is recorded for this Pod, call the admission selection and
   reservation interface with a deterministic allocation identity based on the
   namespace, Pod name, and Pod UID. If a lease exists, read and verify it
   instead of selecting again.
3. Verify the lease matches the Pod identity, request shape, node, and card
   identity. Build the claim with `claim.BuildResourceClaim` and
   `claim.ExactSelector` (or an equivalent shared helper) so the selector pins
   the driver, device class, node, device, canonical card, and optional
   partition/identity attributes published by the driver.
4. Create the ResourceClaim with the deterministic name and annotations that
   record the allocation and lease identity. If the object already exists, adopt
   it only when its selector, identity annotations, and ownership match the
   lease; otherwise fail closed.
5. Bind the claim UID and the real Pod UID to the lease through admission, then
   activate the lease. Activation revalidates freshness, card, device, and
   window under the commit clock. A binding or activation failure keeps the
   gate.
6. Annotate the Pod with the lease identity as a hint for the observer, then
   remove the scheduling gate with an atomic JSON Patch that tests the Pod UID
   and resource version and replaces only the gate list.

The controller never removes the gate while the claim is missing, unverified,
or belongs to another allocation, and never removes the gate on a failed
activation. A retry with the same deterministic names uses AlreadyExists and
identity comparison rather than creating duplicates.

A gated Pod is not scheduled. The scheduler therefore cannot allocate the
ResourceClaim until after the gate is removed; the claim stays unallocated
while the controller reserves the lease and creates the claim. The boundary is
intentional: admission and the exact selector guarantee the target, and the
gate prevents any scheduling before the lease and claim exist. The controller
must not require an `allocationResult` before removing the gate.

### 4. DRA allocation and kubelet binding

After gate removal, the standard kube-scheduler schedules the Pod and the DRA
plugin allocates the ResourceClaim. The exact selector is the binding rule: if
the selector matches no device, or the target card is already allocated, the
claim remains unallocated and the Pod stays Pending with a scheduling event.
The scheduler records the chosen device in the claim allocation result; the
driver validates the pinned device, pool generation, exclusivity, and identity
before writing CDI. The container receives the device node or environment that
the DRA driver prepares, one card per Pod.

The DRA driver's optional lease coupling verifies that a live preallocated
lease matches the claim identity, claim UID, Pod UID, node, card, device, and
partition, or fails prepare closed. The multi-card controller and driver must
use the same identity fields so a claim cannot activate a lease for another
card or another Pod. A missing claim, a wrong-device selector, or a lease/claim
name mismatch is a fail-closed condition, not a reason to allocate a different
device.

### 5. Observer: per-card baseline and release evidence

Phase 1 keeps one live lease per card, so a card-wide baseline is meaningful.
For each bound lease the observer records:

- the lease, Pod and claim identities, node, card, device, and optional
  partition;
- the canonical card identity (card ID and, where the provider publishes them,
  UUID and PCI address);
- a baseline card sample observed for that card before activation or while no
  other live lease occupied it;
- after Pod-gone (terminal phase or direct API confirmation that the bound Pod
  UID is absent or replaced), a fresh release sample for the same card identity
  from the independent device-release source.

The observer submits terminal evidence only when the Pod-gone and release facts
match the same lease and card, the release sample follows Pod-gone, and the
card is no longer occupied by another live lease. A sample from another card,
a changed UUID or PCI address, a stale sample, or a partial/mismatched evidence
record leaves capacity committed. Active leases are never timer-reclaimed. The
evidence observer is a separate role and cannot create or activate leases; a
lease owner cannot self-attest.

For the synthetic driver, the release source may combine the card baseline with
the driver's prepared-state and CDI cleanup; for a real provider it requires an
allocator or device probe. The synthetic path is a fixture, not a real
device-release measurement.

### 6. Failure, rollback, restart, and cleanup

| Point | Required behavior |
|---|---|
| Webhook rejects or cannot inject | Pod is not created; no lease or claim exists. |
| Admission finds no card, or the card is occupied | Pod stays gated; the controller retries with bounded backoff; no claim is created. |
| Lease reserved, claim creation fails | Keep the gate; abort the pending lease if no bound claim/Pod identity exists; no Pod runs. |
| Claim exists, bind fails | Keep the gate; re-read admission and the claim. Delete an own unallocated claim only with its observed UID precondition, then abort the pending lease when no identity was bound. |
| Claim and Pod bound, activation fails | Keep the gate; never remove it; verify lease state, release an unallocated own claim with a UID precondition, and re-evaluate after a fresh selection only through a terminal/aborted lease path. |
| Gate removal patch fails | Retry with the same UID/resourceVersion test; if the Pod changed or disappeared, reconcile the new state rather than patching an old object. |
| Pod deleted while gated | Confirm Pod gone; delete the own unallocated claim with its UID precondition; abort a pending selection lease whose ClaimUID and PodUID are still empty. A pending lease with a bound ClaimUID or PodUID, or a claim already allocated or prepared, follows the evidence path instead of blind deletion. |
| Pod deleted while running | Kubelet unprepare removes the prepared device and CDI spec; the observer requires Pod-gone plus a matching per-card release sample before releasing an active lease. The claim is cleaned up with its UID precondition only after no Pod or device holds it. |
| Controller restart | Reconstruct from Pods, claims, and admission status. Same names and deterministic request IDs adopt matching objects; mismatched identity fails closed. Never create a second lease for one allocation. |
| Admission restart | The journal remains the authority; a restarted controller re-reads the lease. Single-writer, non-HA behavior is unchanged. |
| Scheduler binds a different or stale device | Exact selector and driver identity checks fail closed; the observer does not release capacity; an operator resolves the inconsistency. No automatic re-selection of another card under a live lease. |
| Claim/lease name or UID mismatch | Fail closed before activation or prepare; no partial claim deletion without a matching UID precondition. |

Every destructive cleanup uses a non-empty observed UID precondition. A pending
multi-card selection lease with no ClaimUID or PodUID is only a reservation:
the gate has not been removed and no claim is bound, so it may be aborted or
reclaimed without device-release evidence. Once ClaimUID or PodUID is bound, or
the lease is active, it follows the existing evidence-gated terminal path.
Duplicate names do not override identity.

### 7. Card identity

A canonical card identity is the node, card ID, and, when the provider
publishes them, the card UUID and PCI address. The exact selector pins the
driver, device class, node, device ID, card ID, and optional partition; mapped
providers also publish UUID, PCI address, form, and partition attributes. The
admission selection, lease, claim, driver prepare, and observer must agree on
the same identity. A UUID or PCI mismatch, a device that maps to a different
card, or a missing identity field where the provider requires one fails closed.

The default synthetic driver publishes `card_id` equal to the device name and
no UUID or PCI address. That is a fixture contract only. The multi-card design
must not treat the synthetic identity as a hardware claim; a real provider
integration remains owner-gated.

### 8. Relation to the single-card contract

- **Binding-time safety (C1).** The multi-card path uses the same measured
  gate, feasibility checks, and freshness rules before reservation and again
  at activation. A score or selector cannot rescue a card that fails the gate.
  The exact selector is an enforcement mechanism, not a replacement for the
  measured gate.
- **Allocation non-reinterpretation (C2).** One live lease per card is enforced
  atomically under the admission writer lock. The lease, claim, and Pod
  identities, including the exact device and canonical card identity, are
  immutable after binding; retries adopt the same allocation and mismatches
  fail closed. The claim's exact selector prevents the scheduler from
  reinterpreting the card choice.
- **Terminal occupancy and conservation (C3).** Active occupancy still ends
  only after Pod-gone and independent device-release evidence, with per-card
  baseline matching. Capacity returns once. The pending unallocated cleanup is
  explicit and UID-checked; it does not bypass the active evidence rule.
  Unscheduled Pods follow the existing opt-in unscheduled-timeout path and
  still require release evidence before capacity is reused.

The experiment extends these properties to multiple cards and DRA claims; it
does not change the formal contract, the default active loop, or the
claim-grade boundary.

### 9. Phase 1 and phase 2 boundaries

Phase 1 keeps `max-live-leases-per-card=1`. Multiple leases on the same card
are not allowed, and there is no card sharing or partial occupancy. One Pod
with one card maps to one lease and one exact claim.

Phase 2 (N cards per Pod) is recorded here as constraints only; this decision
does not add a group API or change the schema:

- same node, N distinct physical cards, one lease per card;
- all-or-nothing selection, reservation, activation, and gate removal; a
  failure of one card leaves the whole group ungated only after rollback;
- a future group/allocation identity that groups the per-card leases and
  claims, with deterministic naming and UID checks;
- the claim mapping is open work: N separate exact claims have independent
  scheduler allocation, while one multi-request claim changes the atomicity
  boundary. Phase 2 must choose and test that mapping before implementation;
- the observer requires per-card Pod-gone and release evidence for every card
  in the group; partial release keeps the remaining occupancy committed.

### 10. No-go conditions and alternatives

The design must stop and return to an RFC if any of the following fails:

- the API server rejects a gated Pod whose `resourceClaimName` does not yet
  exist, or the Pod does not remain blocked when the gate is removed without a
  claim;
- an exact selector cannot be made to match only the target card/device among
  multiple devices on one node, or wrong-card/wrong-device selectors allocate;
- the scheduler or kubelet cannot bind the exact target device and inject it
  into the container on kind with the synthetic driver;
- admission cannot make selection, one-live-lease-per-card enforcement, and
  reservation atomic under one writer lock;
- a failed or restarted controller can create a duplicate lease/claim or
  release a claim without a UID precondition;
- per-card baseline and release evidence cannot be tied to the same card
  identity and lease, or a card identity change is not detected;
- the target cluster does not provide DRA with the required API and driver.

Alternatives considered:

- **Preallocating controller creates the Pod.** The existing
  `claim.Preallocator` and placement-controller already create a claim and an
  optional Pod from a request. Rejected as the primary path because the goal
  is an ordinary Pod submitted by the user; the existing path remains useful
  for managed workloads and as a comparison.
- **Claim pool.** Pre-created ResourceClaims in a pool avoid claim creation on
  the hot path, but they still need exact selectors, per-Pod references, and
  lease binding, and they make ownership, cleanup, and same-name reuse harder.
  Rejected for the first implementation.
- **Custom scheduler or framework plugin.** A custom scheduler could reserve
  and bind atomically, but adds a scheduler build and deployment outside the
  standard extender and still does not replace the DRA device binding. Deferred;
  DRA exact selectors keep the standard scheduler.
- **Device plugin plus Pod annotation.** The device plugin API cannot read a
  Pod annotation at allocation time, so it cannot enforce a card chosen by the
  scheduler. Rejected.
- **Multiple leases per card.** Rejected while phase 1 needs a card baseline;
  per-allocation release evidence would be required first.
- **Pre-created claims by the user.** Rejected because arbitrary Pods should
  not have to manage exact claims; user-supplied claims pass through as
  unmanaged DRA Pods and are not part of this loop.

## Consequences

- A new opt-in admission interface and gate-controller reconciliation path are
  required; existing `/reserve`, `/admit`, the default webhook, the active
  single-card loop, and the formal contract stay unchanged.
- The claim package's selector and claim builder become the shared exact
binding contract for the multi-card path; the synthetic spike proves the
published attribute match and the Kubernetes 1.35 API shape.
- The design gate result is go for implementation slices on the synthetic
  fixture, with lease activation, admission selection atomicity, observer
  per-card evidence, and real provider identity still to be implemented and
  tested. The result is not claim-grade and does not claim real multi-card,
  NVIDIA DRA, or GPU validation.
- Phase 2 remains open work with no schema or group API in this decision.
