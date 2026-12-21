# 0017: Allocation identity, reconciling runtime controller, and conservative occupancy

- Status: Accepted
- Date: 2026-12-19

## Context

The Phase 1–4 components were individually tested, but an audit found that the
full path was not a runtime loop:

- reservation leases had no claim binding and were never adopted by the DRA
  driver;
- placement leases used a placeholder Pod UID and exact-device active leases
  could be idle-reclaimed while a Pod was still running;
- crashes between reserve/claim/Pod left no reconciliation owner, same-name
  claim recreation was blocked by terminal leases, and one bad driver state
  record prevented the whole driver from starting;
- immediate placement and reservations still differed on margin, active-lease
  release, hold-window commitments, partition capacity, and topology scoring;
- the operator panel showed oldest rows first and used request time as its
  freshness timestamp, while the controller was not deployable.

## Decision

1. **One immutable allocation identity.** A preallocation carries a stable
   `allocation_id`, namespaced `claim_id`, and exact `claim_uid`/`pod_uid`
   bound through an idempotent admission `/bind` transition after the
   Kubernetes objects exist. Driver adoption requires the claim's allocation
   annotation, exact claim UID, and the bound Pod UID. Name-only reuse and
   placeholder UIDs are rejected. Terminal leases from older claim UIDs are
   ignored; the same claim UID or allocation still fails closed.
2. **Conservative lease release.** Active exact-device leases are not
   idle-reclaimed. Pending preallocations are released by explicit
   cancel/GC or a bound controller transition. A lease occupies capacity until
   an explicit unprepare/complete/abort, or until a workload's executable hard
   end is reached while it is still active; the planner never assumes a
   planned end frees an active lease.
3. **A single runtime controller.** `reservation-controller` owns planning,
   hold, exact ResourceClaim creation and claim-UID binding, Pod creation and
   Pod-UID binding at start, activation, reminders, terminal sync, and
   cancel/submit control endpoints. ResourceClaim and Pod operations use the
   shared `claim.Preallocator` and are idempotent by allocation identity.
   `-create-workloads` enables the Kubernetes runtime with a least-privilege
   service account and a single-writer persistent volume.
4. **Driver recovery is per claim.** On startup the DRA driver moves only
   unverifiable claims (missing/terminal lease, unknown device, stale
   generation, duplicate device) into a persisted quarantine list and removes
   their CDI specs. Healthy claims are recovered; quarantine is never silent
   deletion.
5. **One capacity/time model.** Gate margin applies to measured free only,
   matching immediate placement; reservations preserve the declared/measured
   gap and project known occupancy events. Hold windows are part of
   commitments, active occupancy is conservative, partitions carry explicit
   capacity validated against optional card totals, and topology uses explicit
   weighted paths with a bounded normalized blend; self-peers are ignored.
6. **Feedback reflects state.** Reminders are flushed before holds in the same
   tick, missed reminders become failed/dead-letter entries instead of silent
   cancellations, panel rows are ordered current/future first and notifications
   newest first, and `updated_at` is derived from source timestamps. Submit and
   cancel are available through an authenticated control endpoint.

## Alternatives

- Creating a custom kube-scheduler plugin was rejected; DRA exact selectors
  keep the standard scheduler while the placement controller owns the exact
  device decision.
- Letting idle time free active leases was rejected because a timer cannot
  prove the device is unused.
- Binding leases by claim name alone was rejected because recreated claims are
  indistinguishable.
- A new CRD-backed multi-replica queue was not introduced; this remains a
  single-writer controller with a persistent volume.

## Consequences

- The reservation path now creates a claim at hold and a Pod at start using
  the same lease identity the driver adopts; the synthetic kind script covers
  this path alongside the one-shot placement path.
- A late or failed partial hold is reconciled through deterministic names and
  request IDs rather than reusing names.
- Multi-device gang scheduling, CPU/NUMA, real MIG/GPU validation, HA
  multi-replica queues, and external SMTP/Alertmanager delivery remain
  separate gaps. G-106 stays `in-progress`; synthetic/loopback evidence does
  not change assessment or security-certification claims.
