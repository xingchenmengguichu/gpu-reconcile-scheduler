# 0012: End-to-end closure: DRA-first binding, lease authority, and reservation holds

- Status: Accepted
- Date: 2026-12-19

## Context

The active repository has strong local components, but no single runtime path
connects topology, reconciliation, a lease, Kubernetes binding, device
attachment, completion, reservation feedback, and operator visibility. The
standard HTTP extender is node-level and owns no leases. The kube-scheduler
framework adapter is a library with no executable, registration, or production
bind callback. The DRA driver is a real kubelet path for synthetic whole
devices, but it neither consults leases nor applies reconciliation. DRA-claim
pods pass through the extender and adapter unmanaged. The topology model is
caller-declared, its explicit link ranking has no non-test caller, and its
default scheduling policy only uses aggregate headroom. Leases carry anonymous
slice counts and no pod UID, device, or partition identity. There is no pod
lifecycle controller, queue, estimated start time, reminder, email transport,
or scheduling feedback in the operator console.

Adding more isolated fixtures does not close these gaps. A runtime path must
choose one binding architecture, one lease authority, and one reservation
semantics before the components can be connected without double-bookings.

## Decision

1. **DRA-first device binding with a placement controller.** The deployable
   device-correct path is DRA: placement computes a node, card, partition or
   device, and slice count; a generated `ResourceClaim` selects that device; the
   default kube-scheduler DRA plugin allocates it; the DRA driver prepares the
   exact device, writes CDI, and records the lease. The standard extender
   remains node-level and never claims device ownership. The tagged
   kube-scheduler adapter remains a framework/library path for non-DRA pods and
   gains real framework-runtime and lifecycle tests; this ADR does not add a
   custom kube-scheduler image or claim that the adapter is a deployable
   scheduler. Revisit a custom scheduler image only if the DRA path cannot cover
   a required non-DRA case.
2. **Admission is the single lease authority.** The admission service (or the
   direct store mode using the same lease core) owns occupancy. The DRA driver
   may optionally receive an admission client; during `NodePrepareResources`,
   under the allocator lifecycle lock and before writing CDI, it creates and
   activates a lease for the exact allocated device. A lease conflict fails
   prepare closed: no CDI spec is left behind and the pod does not start.
   `NodeUnprepareResources` completes or aborts the lease; restart recovery
   reconciles persisted prepared claims by request ID. Without admission
   configuration the driver stays in its existing synthetic fixture mode and
   makes no lease-coupling claim.
3. **Additive lease identity and timing fields.** Lease and create/transition
   payloads gain optional `pod_uid`, `duration_millis`, `device_id`, and
   `partition_id` fields. Empty fields preserve legacy behavior and old
   journals remain readable. Callers use pod UID (not the pod name) to separate
   a recreated pod from its predecessor. Exact device fields are recorded for
   DRA/partition allocations; time-slicing remains a counted share, not a
   claim of isolated time slots.
4. **Reservations are estimates followed by a short hold.** A reservation first
   returns queue position, earliest feasible start/end, and expected wait from
   the current leases and calendar. It locks capacity only inside a configured
   hold window before the planned start by creating a pending lease. If the hold
   fails, the reservation is replanned and a notification event is emitted.
   Before the hold window, idle gaps may be backfilled while respecting already
   locked holds. A local reservation journal may use the same-host advisory lock
   and atomic-write pattern, but it is single-host state and not part of the
   multi-replica HA claim; the admission service remains authoritative for the
   resulting lease.
5. **Notifications are application-level and off by default.** Reservation
   changes, pre-start reminders, hold outcomes, lease activation/completion/
   expiration, and rejection reasons flow through a bounded outbox with
   idempotent dedupe and retry. SMTP settings come from environment variables or
   mounted secrets, never committed files or logs. The default is disabled or
   dry-run; tests use a loopback SMTP sink. A real external send requires the
   owner's explicit configuration and approval, and the existing Alertmanager
   webhook path remains the operations-alert channel rather than a scheduler
   reminder service.
6. **All verification stays local/kind fixture evidence.** Synthetic devices,
   fake clocks, loopback HTTP, and CI kind runs may prove interfaces and
   invariants. Real GPU/MIG, real cluster, real SMTP delivery, registry, and HA
   validation remain owner-gated and are not implied by this decision.

## Alternatives

- **Build a custom kube-scheduler image first.** Rejected for this stage: it
  adds a large Kubernetes dependency and still does not make the kubelet use a
  card unless a DRA or device path supplies the device. The adapter stays a
  tested framework library until a concrete non-DRA need justifies the build.
- **Make the HTTP extender own leases and device choice.** Rejected: the
  extender protocol has no Reserve/PreBind/Bind hook and is stateless across
  concurrent decisions. Adding a side lease would race with the scheduler's
  node bind and would not enforce a device.
- **Lock a future reservation at acceptance.** Rejected for the first
  implementation: it needs calendar-aware capacity accounting across all
  admission paths and reduces the idle-gap reuse that the reservation feature
  is meant to improve. Estimate plus a short pre-start hold preserves existing
  pending-lease semantics and gives a clear guarantee point.
- **Use Alertmanager as the reservation notifier.** Rejected: Alertmanager
  handles infrastructure alert rules, not per-reservation schedule changes and
  user reminders; mixing them would couple rule evaluation to lease timing.
- **Keep lease binding optional for DRA.** Rejected: without a fail-closed
  device-to-lease check, a non-DRA lease and a DRA allocation can double-book
  the same card, which is the central correctness gap.

## Consequences

- DRA devices, leases, CDI, and the operator view can be checked against one
  identity; legacy card-level leases continue to work with empty optional
  fields.
- The DRA driver and lifecycle controller gain optional admission wiring and
  configuration that must be documented and tested; missing configuration
  stays explicit fixture mode rather than silently unsafe.
- Reservation planning, notification delivery, and console feedback become
  separate testable components instead of being implied by lease fields.
- The repository still cannot claim production readiness, real-cluster/GPU
  conformance, HA, external email delivery, or security certification. The
  end-to-end audit matrix in [end-to-end-flow.md](../architecture/end-to-end-flow.md)
  records each remaining boundary.
