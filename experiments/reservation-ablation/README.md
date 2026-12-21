# Reservation ablation: backfill, hold window, duration, and load

> Status: pre-registered ｜ frozen: 2026-12-21.
>
> This file fixes the question, inputs, grid, metrics, hypotheses, criteria,
> validity checks, and reporting rules before the first run. The runner,
> recorded CSVs, repeat CSVs, evidence page, and pinned tests are generated
> from this pre-registration. A later criterion change is a new
> pre-registration with its own commit; old results stay under the old rule.

## Question

Using the shared `placement.PlanWindows` kernel through `reservation.Plan`,
how do backfill (`DisableBackfill`), hold-before lead time
(`HoldBeforeMillis`), request duration, and request count change scheduled
wait, requested-lead separation, idle-gap backfill use, capacity utilization,
commitment coverage, deadline misses, rejections, and consistency invariants
on a fixed synthetic inventory with live lease overlays?

The experiment also checks a small `pkg/lease` reclaim grid: does idle reclaim
avoid prematurely expiring active exact-device and pending preallocated leases
while still reclaiming an idle legacy lease at the declared idle threshold?

This is a deterministic local planner study. It is not an optimality claim, an
upstream scheduler comparison, or a cluster/GPU measurement.

## Fixed inputs

| Input | Value |
|---|---|
| Clock `now` | 1,000,000 ms |
| Search horizon | 1,200,000 ms after `now` |
| Gate | `MarginMiB=256`, `MaxAgeMillis=10000`, `NowMillis=now` |
| Feasibility | default legacy checker |
| Policy | base scorer weights Interference 1, Gap 1, Packing 0.5 |
| Topology | four card endpoints; optional node constraint on some requests |
| Cards | 4 cards, each 4 slices, 8,192 MiB, measured fresh at `now` |
| Card nodes | `node-a/card-0`, `node-a/card-1`, `node-b/card-0`, `node-b/card-1` |
| Devices | one exact device per card, 4 slices / 8,192 MiB each |
| Scorer tie-break | start ascending, score descending, card ID ascending |

Inventory overlays:

| Overlay | Card | State | Occupancy |
|---|---|---|---|
| Active lease, no hard end | `node-a/card-0` | active, `HardEndMillis=0` | 4 slices / 8,192 MiB, device `node-a/gpu-0`; scheduled end `now+900000` is not enforceable |
| Pending reservation lease | `node-a/card-1` | pending, scheduled window `[now+120000, now+600000]` | 2 slices / 4,096 MiB, device `node-a/gpu-1`, source `reservation` |
| Input commitment | `node-b/card-0` | locked commitment `[now+120000, now+420000]` | 2 slices / 4,096 MiB, device `node-b/gpu-2` |
| Active lease, hard end | `node-b/card-1` | active, `HardEndMillis=now+180000` | 2 slices / 4,096 MiB until hard end, device `node-b/gpu-3` |

The active lease without a hard end has a non-zero scheduled end so a planner
that incorrectly frees active leases at a planned end would be caught by the
active-unbounded violation counter.

## Grid

Reservation grid:

| Factor | Levels | Count |
|---|---|---:|
| Backfill | `on` (`DisableBackfill=false`), `off` (`DisableBackfill=true`) | 2 |
| `HoldBeforeMillis` | 60,000; 300,000; 600,000 ms (1, 5, 10 min; 5%, 25%, 50% of horizon) | 3 |
| Request duration | 60,000; 300,000; 600,000 ms (1, 5, 10 min) | 3 |
| Load (requests) | 4, 8, 12 | 3 |
| Seeds | 1..20 fixed | 20 |

The full factorial has 2 × 3 × 3 × 3 = 54 cells and 54 × 20 = 1,080 runs. Run
order is backfill (`on`, then `off`), hold ascending, duration ascending, load
ascending, seed ascending.

### Deterministic request sets

For each seed `s` in 1..20, one generator seeded by the FNV-1a 64-bit hash of
`reservation-ablation/<s>` produces 12 requests in index order. Load `n` takes
the first `n` requests, so load cells are prefixes of the same request set.
Durations and the ablation factors do not change the generated request fields.

For request index `i` (0..11):

- `slices` = 1 or 2, uniformly drawn.
- `memory_mib` = 2,048, 4,096, or 6,144, uniformly drawn.
- If `i % 4 == 0`: `priority=10`, `earliest = now + 600000`,
  `deadline=0` (an anchor request with 10 min requested lead).
- Otherwise: `priority=0`; `earliest = now + lead` with lead drawn from
  `{0, 60000, 180000, 300000, 600000}`; if `i % 2 == 1` then
  `deadline = now + 900000`, otherwise 0.
- If `i % 5 == 2`, the topology constraint is `{Node: "node-b"}`.
- Request ID is `r00`..`r11`; pod ID is `ns/r00`..`ns/r11`.

The request draws use `math/rand` with `NewSource(hash)`. Each seed produces
the same requests for every hold-before, duration, backfill, and load cell that
contains the index.

## Metrics

### Per-run raw CSV

One raw CSV row per cell and seed:

```text
backfill, hold_before_ms, duration_ms, load_requests, seed,
requests, placed, rejected, deadline_misses,
scheduled_wait_mean_ms, requested_lead_mean_ms, idle_gap_mean_ms,
backfill_used_count, utilization_pct, commitment_coverage_pct,
overlap_violations, consistency_violations, active_no_hard_end_violations
```

Definitions for one run:

- `requests`: load level (4, 8, or 12).
- `placed`: number of bookings returned by `reservation.Plan`.
- `rejected`: `requests - placed`; separately checked against `len(errs)`.
- `deadline_misses`: number of requests with `DeadlineMillis > 0` that have
  no booking or whose booking ends after the deadline. The planner filters
  late starts, so a booked request is expected not to miss.
- `scheduled_wait_mean_ms`: arithmetic mean over placed bookings of
  `ScheduledWaitMillis`; 0 when `placed=0`.
- `requested_lead_mean_ms`: arithmetic mean over placed bookings of
  `RequestedLeadMillis`; 0 when `placed=0`.
- `idle_gap_mean_ms`: arithmetic mean over placed bookings of
  `IdleGapMillis`; 0 when `placed=0`.
- `backfill_used_count`: number of placed bookings with `IdleGapMillis > 0`.
- `utilization_pct`: `100 × occupied_slice_ms / capacity_slice_ms`, where
  `capacity_slice_ms = Σ_cards SliceCount × horizon` and
  `occupied_slice_ms` integrates, over `[now, now+horizon]`, the slices held
  by live lease occupancy, input commitments, and planned booking scheduled
  windows `[StartMillis, EndMillis)` on each card. Live lease occupancy uses
  active-with-hard-end until `HardEndMillis`, active-without-hard-end through
  the horizon, pending-scheduled through `ScheduledEndMillis`, and the
  conservative horizon end when a live lease has no known future release.
- `commitment_coverage_pct`: `100 × planned_slice_ms / overlay_free_slice_ms`,
  where `planned_slice_ms` is the planned-booking part of the integral above
  and `overlay_free_slice_ms` integrates
  `max(0, SliceCount - live_slice_occupancy - input_commitment_slices)` over
  the same horizon. The value is 0 when the denominator is 0. It measures how
  much of the non-overlaid slice-time capacity planned bookings commit.
- `overlap_violations`: number of placed bookings with at least one violation:
  (a) at some time in the booking's scheduled window,
  live + input-commitment + planned occupancy exceeds `SliceCount`, or memory
  exceeds `MemoryMiB - Gate.MarginMiB`; or (b) the booking overlaps in time a
  live lease, input commitment, or other booking on the same card with the
  same exact-device identity (or either side is card-level), or the booking
  exceeds its assigned device's `CapacitySlices` / `CapacityMemoryMiB`.
  Each violating booking is counted once.
- `active_no_hard_end_violations`: number of placed bookings that overlap an
  active lease with `HardEndMillis == 0` on the same card and conflict with
  that lease's occupancy under the capacity/device rules above. A non-zero
  count means the unbounded active lease was not kept blocking.
- `consistency_violations`: number of failed consistency checks:
  - run level: `placed + rejected == requests`; `len(errs) == rejected`;
    every error wraps `reservation.ErrNoCapacity`; every booking request ID is
    unique and known; every rejected request has no booking;
  - per booking: start is at least `max(now, earliest)`; duration matches the
    request and `EndMillis = StartMillis + duration`; end is within the
    horizon and respects a non-zero deadline; `RequestedLeadMillis` equals
    `max(0, earliest-now)`; `ScheduledWaitMillis` equals
    `max(0, start - max(now, earliest))`; `WaitMillis` equals
    `ScheduledWaitMillis`; `HoldStartMillis` equals
    `max(now, start - HoldBeforeMillis)`; `IdleGapMillis` matches an
    independent recomputation using the commitments accumulated before this
    booking in planner order; the card exists and satisfies any topology
    constraint; a device is present and belongs to the card when devices are
    configured; the score is finite.

The idle-gap recomputation uses the planner's deterministic request order and
the same `idleGapUsed` rule: a booking uses an idle gap when it ends at or
before the start of a later existing commitment on the same card; the reported
idle gap is the full booking duration in that case, otherwise zero.

### Per-cell summary CSV

One summary row per cell (54 rows):

```text
backfill, hold_before_ms, duration_ms, load_requests, seeds,
placed_mean, rejected_mean, deadline_misses_mean,
scheduled_wait_mean_ms, requested_lead_mean_ms, idle_gap_mean_ms,
backfill_used_mean, utilization_pct, commitment_coverage_pct,
overlap_violations, consistency_violations, active_no_hard_end_violations,
wait_paired_vs_no_backfill, h1_wait_verdict, invariant_verdict
```

- Continuous columns are the arithmetic mean of the 20 per-run values; the
  three violation columns are sums over the 20 runs.
- `wait_paired_vs_no_backfill` is present on `backfill=on` rows only (a `-` on
  `off` rows): over seeds 1..20 it compares `scheduled_wait_mean_ms(on)` with
  `scheduled_wait_mean_ms(off)` for the same hold/duration/load and reports
  `better/ties/worse` where better means the on arm has lower wait (tie
  tolerance `1e-9`).
- `h1_wait_verdict` is `pass` on an `on` row when the cell's
  `scheduled_wait_mean_ms` is less than or equal to the paired `off` cell's
  value plus `1e-9`, otherwise `fail`; it is `-` on `off` rows.
- `invariant_verdict` is `pass` when the cell's summed overlap, consistency,
  and active-unbounded violation counts are all zero, otherwise `fail`.
- Floats are formatted with three decimals; counts are integers.

## Hypotheses and frozen criteria

**H1 (backfill reduces scheduled wait).** For every paired cell
(hold_before × duration × load, 27 pairs), the `backfill=on` cell's
`scheduled_wait_mean_ms` is less than or equal to the paired `off` cell's
value, and at least one pair is strict. The paired direction counts are
reported. Supported only if both hold.

**H2 (idle-gap use).** Every `backfill=off` run has `backfill_used_count = 0`
(and every off cell has `backfill_used_mean = 0`), and at least one
`backfill=on` cell has `backfill_used_mean > 0`. Supported only if both hold.

**H3 (hold-before trade-off).** For `backfill=on`, over the nine
(duration, load) pairs, the 600,000 ms hold cell has
`scheduled_wait_mean_ms` at least the 60,000 ms hold cell's value, and the
600,000 ms hold cell has `idle_gap_mean_ms` at most the 60,000 ms hold cell's
value. At least one pair must be strict in wait and at least one pair strict
in idle gap. Supported only if all hold.

**H4 (safety and consistency invariants).** In all 1,080 runs and all 54
cells, `overlap_violations = 0`, `consistency_violations = 0`,
`active_no_hard_end_violations = 0`, and every `invariant_verdict` is `pass`.
Supported only if all hold.

**H5 (determinism).** Two runs produce byte-identical summary, raw, and
reclaim CSV files (equal SHA-256), including the checked-in repeat files. The
repeat artifacts' `artifactmeta/v1` sidecars verify their hashes. Supported
only if all hold.

**R1 (reclaim safety and latency).** In the separate reclaim grid below,
implemented active exact-device and pending preallocated leases have zero
premature reclaims in every cell, and the legacy active lease is reclaimed at
the expected probe with latency equal to `idle_after_ms`. Supported only if
both hold.

## Separate reclaim grid

A small `pkg/lease` grid uses `lease.Store.Reclaim` with an in-memory snapshot
backend. At `t0 = 1,000,000 ms`, three 4-slice / 8,192 MiB cards
(`card-legacy`, `card-exact`, `card-reserved`) each hold one lease:

- `card-legacy`: a legacy active lease (no device, no source, no claim
  binding);
- `card-exact`: an active exact-device lease (`DeviceID=node-a/gpu-0`, source
  `dra`, claim ID/UID and allocation ID bound);
- `card-reserved`: a pending preallocated lease (`DeviceID=node-a/gpu-1`,
  source `reservation`, claim ID/UID and allocation ID bound, scheduled window
  `[t0+60000, t0+120000]`).

Factors:

| Factor | Levels |
|---|---|
| `idle_after_ms` | 1,000; 5,000; 10,000 |
| `heartbeat_delay_ms` | 0; 1,000; 3,000 |

The grid has 3 × 3 = 9 cells. For each cell, a heartbeat (`MarkActive` on all
live leases) occurs at `t0 + heartbeat_delay_ms`. Reclaim probes occur at
`t0 + idle_after_ms` (first probe) and `t0 + heartbeat_delay_ms +
idle_after_ms` (second probe); identical probe times are deduplicated and a
heartbeat at a probe time is applied before the probe.

Reclaim CSV columns:

```text
idle_after_ms, heartbeat_delay_ms, legacy_reclaimed, legacy_reclaim_probe,
legacy_reclaim_elapsed_ms, legacy_reclaim_latency_ms,
exact_device_premature_reclaims, preallocated_premature_reclaims,
protected_premature_reclaims, verdict
```

- `legacy_reclaimed` is 1 when the legacy active lease reaches `expired` by a
  probe, else 0.
- `legacy_reclaim_probe` is `first` or `second`, or `never`.
- `legacy_reclaim_elapsed_ms` is the reclaim probe time minus `t0`;
  `legacy_reclaim_latency_ms` is the reclaim probe time minus the most recent
  heartbeat observed before reclaim (0 if never reclaimed).
- Each premature column counts the probes that expired the protected lease;
  `protected_premature_reclaims` is their sum.
- `verdict` is `pass` when `protected_premature_reclaims = 0`, otherwise
  `fail`.

R1 expects `legacy_reclaim_probe = first` when `heartbeat_delay_ms = 0` or
`heartbeat_delay_ms > idle_after_ms`, and `second` when
`0 < heartbeat_delay_ms <= idle_after_ms`; latency is `idle_after_ms` in every
cell.

## Validity checks

- **V0.** Summary CSV has 54 data rows (2 × 3 × 3 × 3); raw CSV has 1,080 data
  rows (54 × 20); every cell has 20 seeds and no duplicate or missing seed.
- **V1.** Reclaim CSV has 9 data rows (3 × 3).
- **V2.** The runner calls `reservation.Plan` (which delegates to
  `placement.PlanWindows`) and `lease.Store.Reclaim`; it does not reimplement
  the planner or reclaim predicate.
- **V3.** Every run has at least one placed anchor booking, so placed means are
  defined; consistency checks verify all reported timing and idle-gap fields.
- **V4.** Invariant counters are independent of the planner: occupancy and
  device conflict checks rebuild live-lease, commitment, and planned windows
  from the inputs and returned bookings.
- **V5.** The two deterministic runs have equal SHA-256 for all three CSVs;
  the checked-in repeat files match the recorded primary files byte for byte.

## Reporting rules

- Report every cell and every hypothesis verdict, including negative results.
- Report raw and summary artifacts plus their SHA-256 values.
- Do not describe the result as a cluster/GPU measurement, an optimal packing
  result, or an upstream scheduler win.
- Do not add `scenario=` lines; the evidence page uses tables.
- State the boundary: deterministic local planner semantics, greedy
  earliest-start ordering, fixed synthetic overlays, and no real cluster/GPU/HA
  claim.

## Reproduce

```bash
go run ./experiments/reservation-ablation \
  -out experiments/reservation-ablation/data/reservation-ablation.csv \
  -runs-out experiments/reservation-ablation/data/reservation-ablation-runs.csv \
  -reclaim-out experiments/reservation-ablation/data/reservation-ablation-reclaim.csv
go run ./experiments/reservation-ablation \
  -out experiments/reservation-ablation/data/reservation-ablation-repeat.csv \
  -runs-out experiments/reservation-ablation/data/reservation-ablation-runs-repeat.csv \
  -reclaim-out experiments/reservation-ablation/data/reservation-ablation-reclaim-repeat.csv
sha256sum \
  experiments/reservation-ablation/data/reservation-ablation.csv \
  experiments/reservation-ablation/data/reservation-ablation-repeat.csv \
  experiments/reservation-ablation/data/reservation-ablation-runs.csv \
  experiments/reservation-ablation/data/reservation-ablation-runs-repeat.csv \
  experiments/reservation-ablation/data/reservation-ablation-reclaim.csv \
  experiments/reservation-ablation/data/reservation-ablation-reclaim-repeat.csv
go test -race ./experiments/reservation-ablation
go vet ./experiments/reservation-ablation
```

Run the two passes sequentially with no other CPU-heavy work.

## Boundary

- Local deterministic planner semantics only. The kernel is greedy
  earliest-start with priority/deadline/arrival/ID ordering; it is not an
  optimal solver and the experiment makes no optimality or makespan claim.
- Synthetic cards, one exact device per card, fixed overlays, and deterministic
  request sets; no real cluster, GPU, MIG, HA, wall-clock, or network claim.
- The planner checks gate and feasibility against the current snapshot and
  hypothetical empty-card capacity, then enforces effective overlays and
  margin on the timeline; telemetry evolution after `now` is not modeled.
- The overlap checks validate scheduled booking windows `[start, end)` against
  live leases, input commitments, and other planned windows. The hold interval
  before a start is used by the planner as an internal commitment; the
  experiment does not assert that a later booking's pre-start hold interval is
  disjoint from an earlier booking's scheduled window beyond what the planner
  enforces.
- Reclaim evidence covers only in-memory `pkg/lease` semantics on three
  synthetic cards; it does not cover Kubernetes/kind, multiple writers, etcd,
  DRA driver quarantine, or real device release.
- Negative results are first-class: a failed hypothesis stays in the result
  table and evidence page under the frozen criteria above.
