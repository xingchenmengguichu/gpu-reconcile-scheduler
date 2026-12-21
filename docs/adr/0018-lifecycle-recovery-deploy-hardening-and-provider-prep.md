# 0018: Lifecycle recovery, deployment hardening, and device-provider preparation

- Status: Accepted
- Date: 2026-12-19

## Context

The post-ADR-0017 audit found that the synthetic happy path was closed, but a
real deployment still had lifecycle, crash, security, and deployment gaps:
active bookings could not be cancelled, a Pod could be pending/failed while its
lease stayed active, a controller crash could orphan a lease/claim because the
queue was saved only after external calls, driver quarantine removed an
unverifiable device from the allocator without blocking reuse, and the Helm
chart lacked input provisioning, fsGroup, TLS/readiness, and least-authority
workload defaults.

## Decision

1. **Adopt and recover by allocation identity.** The controller scans live
   `source=reservation` leases by `allocation_id` before replanning, reconstructs
   a missing queue booking from the original request, adopts the lease, and
   finishes an interrupted claim-UID bind with the same deterministic request
   IDs. Admission allows an idempotent create replay to carry its originally
   committed past window; new creates with past windows remain rejected.
2. **Observe Pod lifecycle before activation and release.** At the scheduled
   start the controller creates/adopts the Pod, binds its real UID, waits for
   node scheduling, and activates the lease only after scheduling/readiness
   checks. Missing or unscheduled Pods time out, release the pending lease, and
   return the booking to planning. Active cancellation deletes the Pod and waits
   for kubelet unprepare to terminalize the lease before deleting the claim;
   terminal lease + live Pod fails closed rather than deleting the claim.
3. **Bound managed runs and quarantine safely.** Managed Pods carry
   `activeDeadlineSeconds` for the reserved duration; reservation leases carry
   the matching hard end. A driver quarantined claim/device blocks prepare until
   kubelet unprepare confirms the old workload is gone. The generic lease agent
   skips terminal actions for preallocated leases (`dra`, `placement`, and
   `reservation` once bound to a claim UID).
4. **Single-writer durability and deployment hardening.** Queue/outbox writes
   fsync the parent directory after atomic rename; `-requeue-failed` takes the
   same writer lock. The reservation-controller Helm component requires an
   explicit input ConfigMap or state-volume inputs, sets non-root/fsGroup,
   mounts optional TLS Secret, uses `/readyz` driven by last successful reconcile,
   conditionalizes reservation rules, exposes node-read RBAC, and accepts an
   allowed image list. Controller-created Pods disable automounting and use a
   non-root/read-only/no-capability security context. Exact-selector attribute
   domain/type are configurable for a future non-synthetic provider.
5. **Provider preparation without pretending hardware support.** A small
   `pkg/deviceprovider` contract and offline `nvidia-smi` CSV parser define
   provider-neutral GPU inventory records. They do not perform NVML discovery,
   real CDI, MIG creation, or replace a DRA driver and are not wired into the
   synthetic default path.

## Alternatives

- Keeping active cancellation synchronous or aborting active leases on Pod
  deletion was rejected because it can release a device before unprepare.
- Releasing quarantined devices on driver restart was rejected because an old
  container may still be running; only kubelet unprepare clears the block.
- Mounting arbitrary host files implicitly was rejected; the chart requires an
  explicit ConfigMap or state-volume opt-in.

## Consequences

- Controller crash recovery, active cancellation, live-Pod fail-closed behavior,
  quarantine blocking, and user-created Pods referencing a preallocated claim
  have unit/loopback coverage. Synthetic kind run 50708508718 (job 156473439705,
  head commit `88c590b`) passed the reservation path with the new Pod security
  context and node-read RBAC; that scenario still covers the normal lifecycle,
  not active cancel, crash recovery, or real hardware.
- Real GPU/MIG/CDI/DRA integration, multi-GPU/gang, node fencing/HA, external
  SMTP/Alertmanager, registry release artifacts, and real-cluster install/
  upgrade/rollback remain open. G-106 stays `in-progress`; no assessment-score
  or security-certification change.
