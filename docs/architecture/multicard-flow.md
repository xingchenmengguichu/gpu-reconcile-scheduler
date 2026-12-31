# Multi-card DRA claim and lease flow

Status: proposed experimental flow defined by [ADR 0031](../adr/0031-multicard-dra-claim-and-lease.md).
The active single-card loop and default behavior are unchanged. This page
describes the target flow for one node with multiple cards, one card per Pod,
and one live lease per card. The synthetic kind spike covers only the API and
DRA binding shape; admission selection, lease activation, and real hardware
are implementation work.

## Components and boundaries

| Component | Responsibility in this flow | Relationship to existing code |
|---|---|---|
| Mutating webhook | Enrolls a matching GPU Pod: scheduling gate, configured scheduler name, deterministic ResourceClaim reference, container claim mapping. | Extends the gate-only Pod webhook; CPU Pods and Pods that already declare ResourceClaims pass through. |
| Admission selection | Atomically selects a feasible card using fresh trusted telemetry and live leases, then creates one pending lease with exact device identity and `max-live-leases-per-card=1`. | Reuses `pkg/placement.Planner`, `pkg/reconcile.Gate`, `pkg/feasibility.Checker`, and `pkg/lease.EffectiveCard`; does not create claims or Pods. |
| Gate controller | Creates the exact ResourceClaim, binds claim and Pod identities, activates the lease, and removes the gate only after all steps succeed. | Reuses `claim.BuildResourceClaim`, `claim.ExactSelector`, and the identity rules from `claim.Preallocator`; adds the arbitrary-Pod sequence. |
| `plugins/kube-scheduler/claim` | Builds a `resource.k8s.io/v1` exact request with one CEL selector and validates targets. | `ExactSelector` pins driver, type, node, device ID, card ID, and optional partition. `BuildResourceClaim` emits the claim object. `Preallocator` remains the controller-created Pod path. |
| `pkg/placement.Planner` | Deterministic placement over gate, feasibility, score, topology, and device availability. | Pure calculation; admission calls it inside its writer lock for the atomic selection path. |
| `pkg/lease.EffectiveCard` | Overlays pending and active lease requests on a card sample. | Admission selection and the extender use the same overlay, so a committed lease reduces selectable capacity before the next sample. |
| `plugins/dra-driver` (synthetic) | Publishes ResourceSlice attributes, prepares the allocated exact device, writes CDI, and removes prepared state on unprepare. | Default fixture publishes two synthetic `gpu-0`/`gpu-1` devices with `type`, `node`, `device_id`, and `card_id`; mapped devices add UUID, PCI address, form, and partition. |

## Sequence

```text
User / API                    Webhook              Gate controller              Admission              Scheduler / kubelet        DRA driver
     |                           |                       |                          |                         |                      |
     |-- create GPU Pod -------->|                       |                          |                         |                      |
     |                           |-- inject gate, ------>|                          |                         |                      |
     |                           |   schedulerName,      |                          |                         |                      |
     |                           |   claim reference,    |                          |                         |                      |
     |                           |   container claim     |                          |                         |                      |
     |<-- Pod stored as Pending, SchedulingGated -------+                          |                         |                      |
     |                           |                       |-- select + reserve ----->|                         |                      |
     |                           |                       |<-- pending lease --------|                         |                      |
     |                           |                       |   (card, device, claim)  |                         |                      |
     |                           |                       |-- create exact claim ----+-------------------------|--------------------->|
     |                           |                       |   (selector pins target) |                         |                      |
     |                           |                       |-- bind claim/Pod UIDs -->|                         |                      |
     |                           |                       |-- activate lease ------->|                         |                      |
     |                           |                       |-- annotate Pod --------->|                         |                      |
     |                           |                       |-- remove scheduling gate |                         |                      |
     |                           |                       |                          |                         |                      |
     |                           |                       |                          |-- schedule Pod -------->|                      |
     |                           |                       |                          |-- allocate exact claim->|                      |
     |                           |                       |                          |                         |-- NodePrepareResources -->|
     |                           |                       |                          |                         |<-- CDI spec + device -----|
     |                           |                       |                          |                         |-- start container ------>|
     |                           |                       |                          |                         |                      |
     |                           |                       |                          |<-- observer: Pod-gone + per-card release evidence --|
```

The claim is created while the Pod is still gated. The scheduler does not
schedule a gated Pod, so the claim remains unallocated until the controller
removes the gate. The controller therefore reserves the lease and creates the
claim first; scheduler allocation and kubelet prepare follow gate removal.

## State

```text
Pod:        gated (SchedulingGated)
              |
              | claim exists, lease bound + active, gate removed
              v
            scheduled --> Running --> Succeeded/Failed
              |              |
              | delete       | delete
              v              v
            gone          kubelet unprepare --> Pod-gone + release evidence
                                     |
                                     v
                               lease terminal

Lease:      (none) --select+reserve--> pending --bind claim/Pod--> pending (bound)
                                           |                              |
                                           | gate failure / Pod deleted   | activate
                                           | before scheduling            v
                                           +--> aborted/failed          active
                                                                          |
                                                                          | Pod-gone + matching
                                                                          | per-card release sample
                                                                          v
                                                                     released

Claim:      absent --controller create--> present, unallocated --scheduler allocate--> allocated
                                              |                                              |
                                              | Pod deleted before gate                      | Pod deleted / unprepare
                                              v                                              v
                                        delete with UID precondition                allocation cleared or
                                              |                                     cleanup after evidence
                                              v
                                        absent
```

## Failure paths

| Failure | Pod | Lease | Claim | Device / evidence |
|---|---|---|---|---|
| Webhook denies or does not enroll | Not created | None | None | No device touched. |
| No feasible card or card occupied | Stays gated; controller retries | None (occupied card keeps its live lease) | None | No allocation. |
| Select succeeds, claim create fails | Stays gated | Pending aborted when no bound identity | None | No prepare. |
| Claim created, bind fails | Stays gated | Pending; re-read admission, abort only if no identity bound | Own unallocated claim deleted with UID precondition | No prepare. |
| Activation fails | Stays gated | Pending; verify state before cleanup | Unallocated own claim deleted with UID precondition | No prepare. |
| Gate patch fails | Stays gated | Active/bound, verified before retry | Exact claim remains | No schedule until gate removal succeeds. |
| Pod deleted while gated | Gone | Pending aborted when never bound to a device | Own unallocated claim deleted with UID precondition | No prepare. |
| Pod deleted while running | Gone | Active until evidence | Allocation clears; controller deletes claim after no holder remains | Driver unprepare removes prepared state and CDI; observer requires per-card release sample. |
| Controller restart | Reconstructed | Re-read by allocation identity; no duplicate | Existing matching claim adopted; mismatch fails closed | No automatic release. |
| Scheduler allocation mismatch | Stays Pending or fails scheduling | Active/bound | Unallocated or wrong allocation; preserved for inspection | Driver/observer fail closed; capacity stays committed. |
| Claim/lease name or UID mismatch | Stays gated or fails prepare | Not activated; preserved | Not adopted or deleted without UID precondition | No CDI write. |

Single-card cleanup uses the same UID-preconditioned delete rules as ADR 0026.
A bound pending or active lease is never released by a timer. The opt-in
unscheduled timeout may delete a Pod that never schedules, after which the
normal Pod-gone and release-evidence path applies.

## Relationship to existing components

`plugins/kube-scheduler/claim` already expresses the exact-device contract.
`ExactSelector` emits a CEL expression matching the driver, type, node, device
ID, card ID, and optional partition; `BuildResourceClaim` wraps it in a
`resource.k8s.io/v1` `Exactly` request. The multi-card gate controller reuses
these builders and validation so the selector in the claim matches the
published ResourceSlice attributes. `Preallocator` remains the existing
controller-created Pod path; it is not called by the webhook because the user
Pod already exists.

`pkg/placement.Planner` remains the single decision kernel. The admission
selection interface calls it with the trusted card and device inventory and
the live lease overlay. It must not duplicate gate, feasibility, scoring, or
tie-break logic in the controller. The planner's device selection excludes
devices held by live leases and cards with a live card-level lease.

`pkg/lease.EffectiveCard` supplies the capacity overlay used by both the
admission selection and the lease-aware extender. With
`max-live-leases-per-card=1`, a card with a pending or active lease is not a
candidate for another Pod, even before the next telemetry sample. The overlay
is not a substitute for the exact selector: the lease blocks the card in the
decision path, and the selector blocks the wrong device in the DRA allocation
path.

`plugins/dra-driver` with the default synthetic fixture publishes two devices
per node with `type=fake-gpu`, `node=<node>`, `device_id=gpu-N`, and
`card_id=gpu-N`; mapped devices add UUID, PCI address, form, and partition
attributes. The driver validates the pinned allocation and writes CDI for the
exact prepared device. The spike proves that a claim with the exact selector
binds one target device and that wrong-card/wrong-device selectors and a second
claim for the held card stay unallocated. Real provider identity, real NVIDIA
DRA, and hardware device release remain owner-gated.
