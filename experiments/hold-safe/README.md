# Hold-safe reservation planning: opt-in hold intervals, replan carry, and cost

> Status: pre-registered ｜ frozen: 2026-12-21.
>
> This file fixes the question, inputs, grid, arm semantics, metrics,
> hypotheses, criteria, validity checks, and reporting rules before the first
> run. The runner, recorded CSV, repeat CSV, evidence page, and pinned tests are
> generated from this pre-registration. A later criterion change is a new
> pre-registration with its own commit; old results stay under the old rule.

## Question

Does the opt-in `placement.PlanWindows` / `reservation.Plan` hold-interval check
(`RespectHoldIntervals`, "hold-safe") remove the legacy pre-start hold-interval
conflicts where `[HoldStartMillis, StartMillis)` overlaps earlier execution
windows, prior commitments, or live leases, while preserving execution-window
safety and replan carry deduplication, and what wait, deadline, completion, and
idle-gap cost does it pay against the legacy planner?

The experiment also tests a deterministic replan cycle with three carry modes:
carrying held occupancy once as a live lease or held commitment, and a negative
control that omits those carries. The cycle is a local planner probe; it is not
a clock-driven controller simulation or a cluster measurement.

This is a deterministic local planner study. It is not an optimality claim, an
upstream scheduler comparison, or a real cluster/GPU measurement.

## Fixed inputs

| Input | Value |
|---|---|
| Clock `now` | 1,100,000 ms |
| Search horizon | 1,800,000 ms after `now` (`horizonEnd = 2,900,000 ms`) |
| Gate | `MarginMiB=256`, `MaxAgeMillis=10000`, `NowMillis=now` |
| Feasibility | default legacy checker |
| Policy | base scorer weights Interference 1, Gap 1, Packing 0.5 |
| Topology | four card endpoints on `zone-a` and `zone-b` |
| Cards | 4 cards, each 4 slices, 8,192 MiB, measured fresh at `now` |
| Card nodes | `zone-a/card-0`, `zone-a/card-1`, `zone-b/card-0`, `zone-b/card-1` |
| Devices | one exact healthy device per card, 4 slices / 8,192 MiB each: `zone-a/gpu-a0`, `zone-a/gpu-a1`, `zone-b/gpu-b0`, `zone-b/gpu-b1` |
| Scorer tie-break | start ascending, score descending, card ID ascending |
| Strict hard end | `StrictHardEnd=false` in every arm (isolates hold safety) |

Inventory overlays:

| Overlay | Card | State | Occupancy |
|---|---|---|---|
| Active lease, no hard end | `zone-a/card-0` | active, `HardEndMillis=0` | 4 slices / 8,192 MiB, device `zone-a/gpu-a0`; start/activation `now-70000`, scheduled end `now+840000` (not enforceable) |
| Pending reservation lease | `zone-a/card-1` | pending, scheduled window `[now+150000, now+570000]` | 2 slices / 4,096 MiB, device `zone-a/gpu-a1`, `StartMillis=now-15000`, `DurationMillis=420000`, source `reservation` |
| Input commitment | `zone-b/card-0` | locked commitment `[now+120000, now+420000]` | 2 slices / 4,096 MiB, device `zone-b/gpu-b0` |
| Active lease, hard end | `zone-b/card-1` | active, `HardEndMillis=now+210000` | 2 slices / 4,096 MiB until hard end, device `zone-b/gpu-b1`; start/activation `now-120000`, scheduled end `now+180000`, duration 300,000 ms |

The active lease without a hard end has a non-zero scheduled end so a planner
that incorrectly frees active leases at a planned end is caught by the
active-unbounded violation counter.

## Arms and replan semantics

Five arms run on the same inputs in this order:

| Arm | Hold-safe | Replan | Carry | Meaning |
|---|---|---|---|---|
| `current` | false | no | - | One `reservation.Plan` call, legacy hold projection |
| `hold_safe` | true | no | - | One `reservation.Plan` call, `RespectHoldIntervals=true` |
| `current_replan_carry` | false | yes | yes | Legacy initial plan, then a carry replan cycle |
| `hold_safe_replan_carry` | true | yes | yes | Hold-safe initial plan, then a carry replan cycle |
| `current_replan_nocarry` | false | yes | no | Legacy negative control: replan omits held-lease and held-commitment carries |

All arms call the real `reservation.Plan`, which delegates to
`placement.PlanWindows`; `RespectHoldIntervals` is false for `current*` and true
for `hold_safe*`. `DisableBackfill` is set by the grid factor. `StrictHardEnd`
stays false.

For a replan arm, the deterministic cycle is:

1. **Initial pass.** `reservation.Plan(allRequests, baseOptions)`.
2. **Held selection.** The held set `H` is the first
   `min(2, len(initialBookings))` bookings in the initial planner-return order
   (the planner's priority/deadline/earliest/ID order). If fewer than two
   bookings are placed, the held set is shorter.
3. **Held occupancy at the replan clock `now`.**
   - If `H` has at least one booking, `H[0]` acquires one pending reservation
     lease: ID `held-lease-<requestID>`, state pending, `StartMillis=now`,
     `ScheduledStartMillis=booking.StartMillis`,
     `ScheduledEndMillis=booking.EndMillis`, `DurationMillis=End-Start`,
     placement/device/partition/slices/memory from the booking, full device
     identity `pool/device` in `DeviceID`, source `reservation`, claim ID
     `default/claim-<requestID>`, claim UID `uid-claim-<requestID>`, allocation
     ID `requestID`, pod ID/UID from the booking.
   - If `H` has a second booking, `H[1]` is represented as one held commitment:
     ID `held:<requestID>`, card/device/partition from the booking, full device
     identity in `DeviceID`, `StartMillis=booking.HoldStartMillis` (falling back
     to `booking.StartMillis` if the hold start is non-positive or later than
     the start), `EndMillis=booking.EndMillis`, slices/memory from the booking.
4. **Replan options.**
   - Carry arms (`current_replan_carry`, `hold_safe_replan_carry`) pass the fixed
     input leases plus the `H[0]` live lease in `Options.Leases`, and the fixed
     input commitments plus the `H[1]` held commitment in
     `Options.Commitments`. Each held booking is represented exactly once: a
     live lease for `H[0]` has no duplicate held commitment, and a held
     commitment for `H[1]` has no duplicate live lease. This mirrors the
     production deduplication rule that a held booking with a live lease is not
     added again as a commitment.
   - The no-carry control passes only the fixed input leases and fixed input
     commitments; the held occupancy is omitted.
   - Pending requests are all requests whose ID is not in `H`. Replan runs
     `reservation.Plan(pendingRequests, replanOptions)` with the same arm
     hold-safe flag and grid factors.
5. **Final booking set.** Final bookings are the held bookings from the initial
   pass plus the replan bookings; final errors are the replan errors. A request
   rejected in the initial pass but not held is re-planned once. The held lease
   and held commitment are carry state, not extra physical bookings.

The cycle intentionally treats the first two initial bookings as held at `now`
even if their planned hold start is later; it is a deterministic planner test
fixture, not a claim about controller hold timing. The carry state is passed
directly to `reservation.Plan`; the experiment does not reimplement the
planner, `Queue.ReplanSafe`, or admission persistence.

## Grid

| Factor | Levels | Count |
|---|---|---:|
| Arm | `current`, `hold_safe`, `current_replan_carry`, `hold_safe_replan_carry`, `current_replan_nocarry` | 5 |
| Backfill | `on` (`DisableBackfill=false`), `off` (`DisableBackfill=true`) | 2 |
| `HoldBeforeMillis` | 60,000; 300,000; 600,000 ms (1, 5, 10 min) | 3 |
| Request duration | 60,000; 300,000; 600,000 ms (1, 5, 10 min) | 3 |
| Load (requests) | 4, 8, 12 | 3 |
| Seeds | 1..20 fixed | 20 |

The full factorial has 5 × 2 × 3 × 3 × 3 = 270 cells and 270 × 20 = 5,400
runs. Row order is arm (table order), backfill (`on`, then `off`), hold
ascending, duration ascending, load ascending, seed ascending.

### Deterministic request sets

For each seed `s` in 1..20, one generator seeded by the FNV-1a 64-bit hash of
`hold-safe/<s>` produces 12 requests in index order. Load `n` takes the first
`n` requests, so load cells are prefixes of the same request set. Durations and
the other grid factors do not change the generated request fields.

For request index `i` (0..11):

- `slices` = 1 or 2, uniformly drawn (`1 + Intn(2)`).
- `memory_mib` = 2,048, 4,096, or 6,144, uniformly drawn.
- If `i % 4 == 0`: `priority=10`, `earliest = now + 600000`, `deadline=0`
  (an anchor request with 10 min requested lead).
- Otherwise: `priority=0`; `earliest = now + lead` with lead drawn from
  `{0, 90000, 210000, 330000, 600000}`; if `i % 2 == 1` then
  `deadline = now + 1200000`, otherwise 0.
- If `i % 5 == 2`, the topology constraint is `{Node: "zone-b"}`.
- Request ID is `req00`..`req11`; pod ID is `ns/req00`..`ns/req11`; tenant is
  `tenant-a`; duration is the grid duration for every request in the run.

The request draws use `math/rand` with `NewSource(hash)`: slices, memory, then
the lead draw for non-anchor indices. Each seed produces the same request fields
for every arm, hold-before, duration, backfill, and load cell that contains the
index.

## Metrics and formulas

### Per-run metrics

One run is one `(arm, backfill, hold_before_ms, duration_ms, load_requests,
seed)` tuple.

- `placed`: number of final bookings (held bookings plus replan bookings; for
  single-pass arms, the plan bookings).
- `rejected`: `requests - placed`; consistency requires it to equal the number
  of final errors.
- `deadline_misses`: number of requests with `DeadlineMillis > 0` that have no
  final booking or whose final booking ends after the deadline.
- `completed`: number of final bookings whose `EndMillis <= horizonEnd` and
  that satisfy their deadline when one is set (`DeadlineMillis == 0 ||
  EndMillis <= DeadlineMillis`).
- `scheduled_wait_mean_ms`: arithmetic mean over final bookings of
  `ScheduledWaitMillis`; 0 when `placed = 0`.
- `requested_lead_mean_ms`: arithmetic mean over final bookings of
  `RequestedLeadMillis`; 0 when `placed = 0`.
- `idle_gap_mean_ms`: arithmetic mean over final bookings of `IdleGapMillis`;
  0 when `placed = 0`.
- `backfill_used_count`: number of final bookings with `IdleGapMillis > 0`.
- `utilization_pct`: `100 × occupied_slice_ms / capacity_slice_ms`, where
  `capacity_slice_ms = Σ_cards SliceCount × horizon` and `occupied_slice_ms`
  integrates, over `[now, horizonEnd]`, the slices held by fixed live lease
  occupancy, fixed input commitments, and final booking execution windows
  `[StartMillis, EndMillis)` on each card. Live lease occupancy uses active
  with hard end until `HardEndMillis`, active without hard end through the
  horizon, pending scheduled through `ScheduledEndMillis`, pending with a
  duration through start + duration, and the conservative horizon end when a
  live lease has no known future release. Overlapping intervals add their
  slices (the ratio measures committed slice-time, not capacity-clamped usage).
- `commitment_coverage_pct`: `100 × planned_slice_ms /
  overlay_free_slice_ms`, where `planned_slice_ms` is the final-booking part of
  the integral and `overlay_free_slice_ms` integrates
  `max(0, SliceCount - live_slice_occupancy - input_commitment_slices)` over the
  horizon. The value is 0 when the denominator is 0.
- `hold_conflict_count`: number of final bookings whose non-empty pre-start hold
  interval `[HoldStartMillis, StartMillis)` overlaps, in time, on the booking's
  card at least one of:
  - another final booking's execution window `[StartMillis, EndMillis)`
    (excluding the booking itself; only an earlier-starting execution window can
    overlap `[hold_start, start)`);
  - a prior commitment (fixed input commitments plus, for carry arms, the
    carried held commitment, excluding a carry entry owned by the same request);
  - a live lease (fixed input leases plus, for carry arms, the carried held
    lease, excluding a carry entry owned by the same request), using the live
    lease occupancy window defined above.

  An overlap is a conflict when the card is the same and either interval is
  card-level (empty device and partition), or the exact device identities match
  (full or tail device name), or the partition IDs match; additionally, at any
  point of the hold interval, the booking's slices plus overlapping occupancy
  slices exceeding the card's `SliceCount`, or memory plus overlapping
  occupancy memory exceeding `MemoryMiB - MarginMiB`, is a capacity conflict.
  Each violating booking is counted once.
- `acquisition_conflict_count`: number of final bookings whose pre-start hold
  interval conflicts with a prior commitment or live lease (the second and
  third bullet classes above, not another booking's execution window). This is
  the simulated hold-acquisition conflict counter; it is a subset of
  `hold_conflict_count`.
- `overlap_violations`: number of final bookings with at least one
  execution-window capacity/device violation: (a) at some time in
  `[StartMillis, EndMillis)`, fixed live lease + fixed input commitment + final
  booking execution occupancy exceeds `SliceCount` or `MemoryMiB -
  Gate.MarginMiB`; or (b) the booking overlaps in time a fixed live lease,
  fixed input commitment, or other final booking execution window on the same
  card with the same exact-device identity (or either side is card-level or
  shares a partition); or (c) the booking exceeds its assigned device's
  `CapacitySlices` / `CapacityMemoryMiB`. Each violating booking is counted
  once.
- `active_no_hard_end_violations`: number of final bookings that overlap an
  active lease with `HardEndMillis == 0` on the same card and conflict with
  that lease under the capacity/device rules above.
- `duplicate_replan_conflicts`: for replan arms, number of replan bookings
  whose request ID is in the held set, or whose execution window conflicts
  (same card/device/capacity rule) with a held booking's planned occupancy
  window `[HoldStartMillis, EndMillis)`. Each replan booking is counted once;
  0 for single-pass arms.
- `phantom_replan_conflicts`: number of held request IDs for which the replan
  inputs carry more than one held occupancy representation (for example a live
  lease and a held commitment for the same held request, or multiple entries of
  one kind) or include a held request in the pending replan request list. 0 for
  single-pass arms and the no-carry control.
- `replan_conflict_count`: `duplicate_replan_conflicts +
  phantom_replan_conflicts`.
- `replan_rejection_count`: number of errors returned by the replan
  `reservation.Plan` call for pending requests; 0 for single-pass arms.
- `consistency_violations`: number of failed consistency checks:
  - per planning phase (initial and replan for replan arms): placed + errors ==
    phase requests; `len(errs) == rejected`; every error wraps
    `reservation.ErrNoCapacity`; every booking request ID is unique and known
    in that phase; every rejected request has no booking;
  - per booking: pod ID/slices/memory/duration match the request; start is at
    least `max(now, earliest)`; `EndMillis = StartMillis + duration`; end is
    within the horizon and respects a non-zero deadline; `RequestedLeadMillis`
    equals `max(0, earliest - now)`; `ScheduledWaitMillis` equals
    `max(0, start - max(now, earliest))`; `WaitMillis` equals
    `ScheduledWaitMillis`; `HoldStartMillis` equals
    `max(now, start - HoldBeforeMillis)`; `IdleGapMillis` matches an independent
    recomputation using the phase commitments accumulated before this booking in
    planner order; the card exists and satisfies any topology constraint; a
    device is present and belongs to the card when devices are configured; the
    score is finite;
  - combined final booking set: unique request IDs, no held request ID appears
    in the replan bookings, every final booking ID is known, final
    `placed + rejected == requests`, and final rejected equals final errors.

The idle-gap recomputation uses the planner's deterministic order and the same
`idleGapUsed` rule: a booking uses an idle gap when it ends at or before the
start of a later existing commitment on the same card; the reported idle gap is
the full booking duration in that case, otherwise zero.

### Per-cell summary CSV

The single summary CSV has one row per cell (270 rows) with these columns:

```text
arm, backfill, hold_before_ms, duration_ms, load_requests, seeds,
placed_mean, rejected_mean, deadline_misses_mean, completed_mean,
scheduled_wait_mean_ms, requested_lead_mean_ms, idle_gap_mean_ms,
backfill_used_mean, utilization_pct, commitment_coverage_pct,
hold_conflict_count, hold_conflict_runs, acquisition_conflict_count,
overlap_violations, duplicate_replan_conflicts, phantom_replan_conflicts,
replan_conflict_count, replan_rejection_count, consistency_violations,
active_no_hard_end_violations, wait_paired_vs_current, wait_cost_ms,
deadline_miss_cost, completion_cost, idle_gap_cost_ms, cost_verdict,
hold_verdict, replan_verdict, invariant_verdict
```

Definitions:

- Continuous columns `placed_mean` through `commitment_coverage_pct` are the
  arithmetic mean of the 20 per-run values; `backfill_used_mean` is the mean of
  `backfill_used_count`. Count columns `hold_conflict_count` through
  `active_no_hard_end_violations` are sums over the 20 runs.
- `hold_conflict_runs` is the number of seeds in the cell with
  `hold_conflict_count > 0`.
- `wait_paired_vs_current`: over seeds 1..20, compares the arm's per-run
  `scheduled_wait_mean_ms` with the `current` arm on the same backfill, hold,
  duration, and load cell; reports `better/ties/worse` where better means the
  arm has lower wait (tie tolerance `1e-9`). The `current` row reports
  `0/20/0`.
- Cost columns compare the cell mean with the `current` cell on the same
  backfill, hold, duration, and load:
  - `wait_cost_ms = arm.scheduled_wait_mean_ms - current.scheduled_wait_mean_ms`
    (positive is worse);
  - `deadline_miss_cost = arm.deadline_misses_mean - current.deadline_misses_mean`
    (positive is worse);
  - `completion_cost = current.completed_mean - arm.completed_mean` (positive is
    worse: fewer completed);
  - `idle_gap_cost_ms = current.idle_gap_mean_ms - arm.idle_gap_mean_ms`
    (positive is worse: less idle-gap backfill).
- `cost_verdict` is `pass` for a non-current row when
  `wait_cost_ms <= hold_before_ms + 1e-9`,
  `deadline_miss_cost <= 1e-9`, `completion_cost <= 1e-9`, and
  `idle_gap_cost_ms <= hold_before_ms + 1e-9`; otherwise `fail`. The `current`
  row is `-`.
- `hold_verdict` is `pass` on a hold-safe arm row when the cell's
  `hold_conflict_count`, `acquisition_conflict_count`, and
  `overlap_violations` are all zero, otherwise `fail`; non-hold-safe rows are
  `-`.
- `replan_verdict` is `pass` on a replan row when the cell's
  `duplicate_replan_conflicts`, `phantom_replan_conflicts`, and
  `replan_conflict_count` are all zero, otherwise `fail`; non-replan rows are
  `-`.
- `invariant_verdict` is `pass` when the cell's `consistency_violations`,
  `overlap_violations`, and `active_no_hard_end_violations` are all zero,
  otherwise `fail`.
- Floats are formatted with three decimals; counts are integers.

## Hypotheses and frozen criteria

**H1 (legacy hold conflicts are positive).** Over all `current` cells and runs,
the summed `hold_conflict_count` is positive, and at least one `current` cell
has `hold_conflict_runs > 0`. Supported only if both hold. The number of
positive current cells and runs is reported.

**H2 (hold-safe safety).** In both hold-safe arms (`hold_safe` and
`hold_safe_replan_carry`), over all cells and all 2,160 runs,
`hold_conflict_count = 0`, `acquisition_conflict_count = 0`,
`overlap_violations = 0`, `consistency_violations = 0`,
`active_no_hard_end_violations = 0`, every `hold_verdict = pass`, and every
`invariant_verdict = pass`. Supported only if all hold.

**H3 (replan carry avoids duplicate/phantom conflicts; no-carry is positive).**
In both carry arms (`current_replan_carry` and
`hold_safe_replan_carry`), every cell has `duplicate_replan_conflicts = 0`,
`phantom_replan_conflicts = 0`, `replan_conflict_count = 0`, and
`replan_verdict = pass`. In the negative control
`current_replan_nocarry`, the summed `duplicate_replan_conflicts` is positive.
The no-carry `overlap_violations`, `replan_rejection_count`, and rejections
are also reported. Supported only if both hold. If no-carry shows conflicts but
not extra planner rejections, that is reported honestly; omitting occupancy can
only relax planner rejections.

**H4 (hold-safe cost within tolerance).** For both hold-safe arms
(`hold_safe` and `hold_safe_replan_carry`), every cell has
`cost_verdict = pass` under the frozen tolerances above. Supported only if all
hold; failures are reported as a negative cost result.

**H5 (determinism).** Two sequential runs produce byte-identical `hold-safe.csv`
and `hold-safe-repeat.csv` files with equal SHA-256, the checked-in repeat
matches the primary byte for byte, and the package tests pin the SHA-256, row
count, key cell values, and verdicts. Supported only if all hold.

## Validity checks

- **V0.** The summary CSV has 271 lines including the header (270 cells =
  5 × 2 × 3 × 3 × 3); the in-memory run grid has 5,400 runs; every cell has
  seeds 1..20 with no duplicate or missing seed; every run has at least one
  placed booking.
- **V1.** The runner calls `reservation.Plan` for every pass and does not
  reimplement the planner. Replan carry is passed through the production
  `Options.Leases` and `Options.Commitments` fields.
- **V2.** Conflict metrics come from an independent checker that rebuilds
  occupancy from inputs and returned bookings; it does not read planner
  internals. Package tests inject conflicting hold intervals, execution
  overlaps, missing carries, and duplicate carries to prove the checkers are
  not vacuous.
- **V3.** Consistency checks verify all reported timing, idle-gap, device,
  topology, and placement fields per phase and on the combined final set.
- **V4.** The two deterministic runs have equal SHA-256; the checked-in repeat
  file matches the primary file byte for byte. The checked-in `.meta.json`
  sidecars beside the primary and repeat CSVs record the frozen SHA-256,
  command, and clean source commit.

## Reporting rules

- Report every cell and every hypothesis verdict, including negative and flat
  results.
- Report the CSV artifact and its SHA-256 values.
- Do not describe the result as a cluster/GPU measurement, an optimal packing
  result, or an upstream scheduler win.
- Do not add `scenario=` lines; the evidence page uses tables.
- State the boundary: deterministic local planner semantics, greedy
  earliest-start ordering, fixed synthetic overlays and request sets, the
  synthetic replan probe, and no real cluster/GPU/HA/controller-persistence
  claim.

## Reproduce

```bash
go run ./experiments/hold-safe \
  -out experiments/hold-safe/data/hold-safe.csv
go run ./experiments/hold-safe \
  -out experiments/hold-safe/data/hold-safe-repeat.csv
sha256sum \
  experiments/hold-safe/data/hold-safe.csv \
  experiments/hold-safe/data/hold-safe-repeat.csv
go test -race -count=1 ./experiments/hold-safe
go vet ./experiments/hold-safe
```

Run the two passes sequentially with no other CPU-heavy work.

## Boundary

- Deterministic local planner semantics only. `reservation.Plan` delegates to
  `placement.PlanWindows`, a greedy earliest-start kernel; no optimality,
  makespan, or upstream scheduler claim is made.
- Synthetic cards, one exact device per card, fixed overlays, and deterministic
  request sets; no real cluster, GPU, MIG, HA, network, wall-clock, or
  controller-persistence claim.
- Gate and feasibility are checked against the current snapshot with the
  kernel's hypothetical empty-card precheck, then effective overlays and margin
  are enforced on the timeline; future telemetry evolution is not modeled.
- The replan cycle is a deterministic two-pass planner probe. Held selection is
  the first two initial planner-order bookings and the held lease is treated as
  acquired at `now`, not at the original `HoldStartMillis`. It does not test
  `reservation.Queue` file persistence, admission store locking, hold failure
  timing, or Kubernetes controller behavior.
- Hold-conflict and overlap metrics check the experiment's fixed topology
  (one device per card, exact identities, card-level fallback); they are not a
  proof for arbitrary partition layouts, multiple devices per card, or
  multi-writer leases.
- `StrictHardEnd` is disabled for every arm; legacy hard-end projection is part
  of the fixed overlay behavior and is not separately ablated here.
- Negative and flat results are first-class: positive legacy hold conflicts,
  zero conflicts in hold-safe arms, no-carry conflicts, any cost cells over
  tolerance, and flat arms/ties stay in the result tables under the frozen
  criteria above.
