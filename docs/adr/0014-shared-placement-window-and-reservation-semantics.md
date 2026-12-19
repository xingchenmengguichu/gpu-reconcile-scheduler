# 0014: Shared placement window kernel and reservation time semantics

- Status: Accepted
- Date: 2026-12-19

## Context

The local closure wave left two decision paths that could disagree:

- `pkg/placement.Planner.Decide` and `pkg/reservation/planner.go` each
  implemented gate margin, feasibility, scoring, topology constraints/link
  ranking, device selection, and lease overlays. The reservation path did not
  use link ranking and computed capacity differently.
- Hold creation did not carry the planned start/end, so admission recorded a
  pending lease starting at hold time. Replan could count both the held booking
  and its live lease, shifting later bookings twice. Requested lead time was
  reported as wait time and overwritten on hold.
- Failed holds left no automatic replan, failed plans could silently drop
  requests without events, and cancelling a held booking did not unreserve its
  pending lease.

## Decision

1. **One time-window decision kernel.** `pkg/placement.PlanWindows` reuses
   `Planner` validation, gate, feasibility, scheduling policy, topology
   filter/link ranking, device/partition timelines, and live lease overlays.
   `pkg/reservation.Plan` converts requests/commitments to the window kernel;
   it contains no independent scoring, margin, topology, or device rules.
2. **Explicit scheduled windows.** Reservation holds send
   `scheduled_start_millis` and `scheduled_end_millis` with
   `source=reservation`. A live lease with a scheduled end occupies capacity
   through `scheduled_end_millis`; legacy leases fall back to
   activation/start plus duration. Unknown-duration leases have no release
   event and remain conservatively occupied. Holds hold capacity from creation
   through the scheduled end, so backfill only uses gaps before the hold.
3. **Separated timing and idle metrics.** Bookings expose
   `RequestedLeadMillis` (user-requested start after now),
   `ScheduledWaitMillis`/`WaitMillis` (earliest feasible start minus the
   requested earliest), `HoldStartMillis`, and `IdleGapMillis` (duration placed
   in a gap before an existing commitment). A `DisableBackfill` option provides
   a deterministic no-backfill baseline for wait/idle comparison tests; it is a
   measurement baseline, not a recommended policy.
4. **Queue lifecycle is explicit.** `Replan` skips a held booking's commitment
   when its live lease is already present, emits `reservation_rejected` for
   failed plans instead of silently dropping them (requests stay queued),
   `HoldDueAndReplan` replans immediately after a hold failure, and
   `CancelAndRelease` unreserves a held pending lease before cancelling and
   emits a cancellation event. Persistence errors are returned by the `*Safe`
   APIs and the combined hold/replan path.
5. **Feedback reports the separated fields.** Notification messages and the
   read-only console show requested lead, scheduling wait, and backfilled gap;
   event IDs for hold failures are stable across controller ticks (AtMillis is
   not part of the ID).

## Alternatives

- Keep the reservation planner as a separate implementation and mirror every
  rule: rejected because the duplicate paths already diverged and would drift
  again.
- Let admission infer a hold's scheduled end from hold time plus duration:
  rejected because a hold created before the requested start shifts the window
  and under/over-books backfill gaps.
- Treat held bookings as commitments even when their lease is present: rejected
  because the same capacity is deducted twice across card/slice timelines.
- Drop unschedulable requests from the queue: rejected because capacity or
  telemetry may recover on a later replan and operators need a rejection event.

## Consequences

- Immediate placement and reservation share one deterministic decision path and
  tests assert card/device/topology agreement.
- Leases and persisted bookings gain scheduled window fields while legacy
  records remain readable through fallback timing.
- The queue remains single-host state; a runtime reservation controller that
  drives replan/hold/activation/reminders, SMTP outbox hardening, metrics/Alerts,
  panel correctness, exact ResourceClaim preallocation, kind evidence, and
  Flow v2 remain required and tracked in
  [end-to-end-flow.md](../architecture/end-to-end-flow.md).
