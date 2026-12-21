# Hold-safe reservation planning: opt-in hold intervals, replan carry, and cost

## Claim

On the fixed synthetic grid, legacy `reservation.Plan`/`placement.PlanWindows`
planning (`RespectHoldIntervals=false`) produces positive pre-start hold-interval
conflicts in every `current` cell and every `current` run: 6,522 conflicting
booking instances across 54 cells and 1,080 runs, with 3,918 acquisition
conflicts against prior commitments or live leases. The opt-in hold-safe arms
(`RespectHoldIntervals=true`) have zero hold conflicts, zero acquisition
conflicts, zero execution-overlap violations, and zero consistency violations
across both hold-safe arms (108 cells, 2,160 runs). Replan carry arms avoid
duplicate and phantom replan conflicts: both carry arms have zero duplicate,
phantom, and unchecked conflicts, while the `current_replan_nocarry` control
has 2,322 duplicate replan conflicts, 3,846 execution-overlap violations, and
630 replan rejections (and its total rejection count is lower because omitting
occupancy lets the planner overbook). The safety result is paid for with a
negative cost result under the frozen tolerance: only 1 of 108 hold-safe cells
passes the cost criteria; hold-safe arms place fewer requests (239.000 vs
361.000 summed cell means), incur more rejections (193.000 vs 71.000) and
deadline misses (158.850 vs 71.000), and have higher mean scheduled wait
(417687.180/421927.921 ms vs 299693.210 ms). These are deterministic local
planner semantics, not an optimality result, a real cluster/GPU measurement, or
a controller-persistence claim.

## Setup

The pre-registered grid, formulas, criteria, and boundaries are in
`experiments/hold-safe/README.md`.

Fixed inputs: clock `now=1,100,000 ms`, 1,800,000 ms search horizon, gate margin
256 MiB, max sample age 10,000 ms, four 4-slice / 8,192 MiB cards across
`zone-a` and `zone-b`, one exact healthy 4-slice / 8,192 MiB device per card,
and base scorer weights Interference 1, Gap 1, Packing 0.5. `StrictHardEnd` is
false in every arm.

Fixed overlays: an active lease without a hard end on `zone-a/card-0` (4 slices
/ 8,192 MiB, device `zone-a/gpu-a0`, scheduled end `now+840000`), a pending
reservation lease on `zone-a/card-1` (2 slices / 4,096 MiB, device
`zone-a/gpu-a1`, scheduled through `now+570000`), an input commitment on
`zone-b/card-0` during `[now+120000, now+420000]` (2 slices / 4,096 MiB,
device `zone-b/gpu-b0`), and an active lease with hard end `now+210000` on
`zone-b/card-1` (2 slices / 4,096 MiB, device `zone-b/gpu-b1`).

Arms: `current` (single legacy pass), `hold_safe` (single pass with
`RespectHoldIntervals=true`), `current_replan_carry` (legacy initial pass, then
replan with held occupancy carried once as a live lease for `H[0]` and a held
commitment for `H[1]`), `hold_safe_replan_carry` (hold-safe initial and replan
with the same carry rule), and `current_replan_nocarry` (legacy initial pass,
replan omitting held carries). The held set `H` is the first two bookings in
initial planner-return order; pending requests exclude `H`; final bookings are
`H` plus replan bookings. The exact deterministic rule is fixed in the
pre-registration.

Grid: 5 arms × backfill `on`/`off` × `HoldBeforeMillis`
60,000/300,000/600,000 × duration 60,000/300,000/600,000 × load 4/8/12 × 20
fixed seeds = 270 cells and 5,400 runs. Request sets are deterministic per
seed (FNV-1a 64-bit hash of `hold-safe/<seed>`; 12 requests per seed, load
prefixes; anchors at 10-minute lead with priority 10; some node-`zone-b`
constraints and deadline-bearing requests). Metrics are defined in the
pre-registration; conflicts come from an independent checker that rebuilds
occupancy from inputs and returned bookings.

## Baseline

- Hold-conflict baseline: the `current` legacy arm on the same
  `(backfill, hold, duration, load, seed)` cell. `hold_safe` and
  `hold_safe_replan_carry` are compared to `current` for cost columns and
  paired wait directions.
- Replan baseline: the carry arms (`current_replan_carry`,
  `hold_safe_replan_carry`) are compared with the negative control
  `current_replan_nocarry` on duplicate/phantom replan conflicts and unchecked
  execution overlaps.
- Cost tolerance (pre-registered): `wait_cost_ms <= hold_before_ms`,
  `deadline_miss_cost <= 0`, `completion_cost <= 0`, and
  `idle_gap_cost_ms <= hold_before_ms`, where wait/idle-gap cost is arm minus
  current (positive worse), deadline cost is arm minus current, and completion
  cost is current minus arm.

## Result

Validity checks:

- V0: the CSV has 271 lines including header = 270 cells; the in-memory grid
  has 5,400 runs; every cell has 20 seeds (1..20) with no duplicate or missing
  seed; every run has at least one placed booking (minimum `placed=1`).
- V1: every pass calls `reservation.Plan`/`placement.PlanWindows`; replan carry
  uses `Options.Leases` and `Options.Commitments` directly.
- V2: independent checker tests inject an earlier-booking hold overlap, a
  prior-commitment overlap, a live-lease overlap, overlapping execution
  windows, an active-unbounded overlap, a missing-carry duplicate, a
  double-carried phantom, and a real-planner legacy-versus-hold-safe pair; all
  trigger the expected counters.
- V3: consistency violations are 0 in all 5,400 runs and all 270 cells;
  active-no-hard-end violations are 0 everywhere.
- V4: the two 5,400-run passes are byte-identical. Both CSV files have SHA-256
  `bbbbe530c40c4bc95b4347e56fe8c5af80d1b900141b3574f9d0167b9c7b5c7e`;
  package tests pin the hash, 271 lines, key cell rows, verdicts, repeat bytes,
  and non-vacuity cases. Checked-in `.meta.json` sidecars beside the primary
  and repeat CSVs record the SHA-256 and clean source commit.

Frozen verdicts:

| Hypothesis | Criterion | Observed | Verdict |
|---|---|---|---|
| H1 | current has positive hold conflicts; at least one positive cell | 6,522 hold conflicts; 54/54 positive cells, 1,080/1,080 positive runs | supported |
| H2 | both hold-safe arms zero hold/acquisition/overlap/consistency/active violations and passing verdicts | 0 conflicts in 2,160 runs / 108 cells; all hold/invariant verdicts pass | supported |
| H3 | both carry arms zero duplicate/phantom; no-carry duplicate positive | carry: 0/0 over 108 cells; no-carry: 2,322 duplicate conflicts, 3,846 overlap violations, 630 replan rejections | supported |
| H4 | both hold-safe arms within the pre-registered cost tolerance in every cell | 1/108 cells pass; hold_safe 1 pass / 53 fail; hold_safe_replan_carry 0 pass / 54 fail; wait exceed 18 + 19 cells, deadline exceed 36 + 36, completion exceed 42 + 42, idle-gap exceed 0 + 0 | not supported |
| H5 | two runs byte-identical and checked-in repeat matches | equal SHA-256, 2/2 files byte-identical, checks pinned by tests | supported |

Per-arm aggregates over the 54 cells and 1,080 runs per arm (continuous values
are sums of cell means or means of cell means as labeled; count columns are
sums over all runs; numbers copied from
`experiments/hold-safe/data/hold-safe.csv`):

| Arm | Cells | Placed (Σ cell means) | Rejected (Σ cell means) | Deadline misses (Σ cell means) | Completed (Σ cell means) | Mean wait of cell means ms | Mean idle gap of cell means ms | Hold conflicts | Acquisition conflicts | Overlap violations | Duplicate / phantom | Consistency | Cost pass / fail |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| current | 54 | 361.000 | 71.000 | 71.000 | 361.000 | 299693.210 | 2414.352 | 6522 | 3918 | 0 | 0 / 0 | 0 | 0 / 0 |
| hold_safe | 54 | 239.000 | 193.000 | 158.850 | 239.000 | 417687.180 | 2055.291 | 0 | 0 | 0 | 0 / 0 | 0 | 1 / 53 |
| current_replan_carry | 54 | 361.000 | 71.000 | 71.000 | 361.000 | 299693.210 | 2414.352 | 6522 | 5051 | 0 | 0 / 0 | 0 | 54 / 0 |
| hold_safe_replan_carry | 54 | 239.000 | 193.000 | 158.850 | 239.000 | 421927.921 | 1552.976 | 0 | 0 | 0 | 0 / 0 | 0 | 0 / 54 |
| current_replan_nocarry | 54 | 400.500 | 31.500 | 30.600 | 400.500 | 195111.336 | 1458.333 | 7652 | 5479 | 3846 | 2322 / 0 | 0 | 54 / 0 |

Paired seed directions on scheduled wait versus `current` (sum over 54 cells ×
20 seeds = 1,080 comparisons per non-current arm): `hold_safe` 312 better / 10
tie / 758 worse; `hold_safe_replan_carry` 312/10/758;
`current_replan_carry` 0/1080/0; `current_replan_nocarry` 992/70/18.

Selected cells (all values copied from the CSV; `-` means not applicable):

| Arm | Backfill | Hold ms | Duration ms | Load | Placed | Rejected | Deadline misses | Completed | Scheduled wait ms | Idle gap ms | Hold conflicts | Acquisition | Overlap | Duplicate | Replan rejections | Paired vs current | Wait cost ms | Deadline cost | Completion cost | Idle-gap cost ms | Cost | Hold verdict | Replan verdict | Invariant |
|---|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---|---:|---:|---:|---:|---|---|---|---|
| current | on | 60000 | 60000 | 4 | 4.000 | 0.000 | 0.000 | 4.000 | 44250.000 | 11250.000 | 51 | 37 | 0 | 0 | 0 | 0/20/0 | 0.000 | 0.000 | 0.000 | 0.000 | - | - | - | pass |
| hold_safe | on | 60000 | 60000 | 4 | 4.000 | 0.000 | 0.000 | 4.000 | 85875.000 | 14250.000 | 0 | 0 | 0 | 0 | 0 | 0/2/18 | 41625.000 | 0.000 | 0.000 | -3000.000 | pass | pass | - | pass |
| hold_safe | on | 300000 | 60000 | 4 | 4.000 | 0.000 | 0.000 | 4.000 | 351375.000 | 9000.000 | 0 | 0 | 0 | 0 | 0 | 0/0/20 | 302625.000 | 0.000 | 0.000 | 750.000 | fail | pass | - | pass |
| hold_safe | on | 600000 | 600000 | 12 | 3.000 | 9.000 | 6.000 | 3.000 | 400000.000 | 0.000 | 0 | 0 | 0 | 0 | 0 | 17/0/3 | -97250.000 | 0.000 | 3.000 | 0.000 | fail | pass | - | pass |
| hold_safe_replan_carry | on | 60000 | 60000 | 4 | 4.000 | 0.000 | 0.000 | 4.000 | 105750.000 | 9750.000 | 0 | 0 | 0 | 0 | 0 | 0/2/18 | 61500.000 | 0.000 | 0.000 | 1500.000 | fail | pass | pass | pass |
| hold_safe_replan_carry | off | 300000 | 300000 | 8 | 5.000 | 3.000 | 3.000 | 5.000 | 601500.000 | 0.000 | 0 | 0 | 0 | 0 | 60 | 0/0/20 | 212062.500 | 3.000 | 3.000 | 0.000 | fail | pass | pass | pass |
| current_replan_carry | on | 60000 | 60000 | 4 | 4.000 | 0.000 | 0.000 | 4.000 | 44250.000 | 11250.000 | 51 | 44 | 0 | 0 | 0 | 0/20/0 | 0.000 | 0.000 | 0.000 | 0.000 | pass | - | pass | pass |
| current_replan_nocarry | on | 60000 | 60000 | 12 | 12.000 | 0.000 | 0.000 | 12.000 | 89875.000 | 12000.000 | 171 | 78 | 76 | 38 | 0 | 19/1/0 | -8875.000 | 0.000 | 0.000 | 24250.000 | pass | - | fail | fail |

Reading and kept negative/flat results:

- **Legacy hold conflicts are systematic.** `current` has positive hold
  conflicts in all 54 cells and all 1,080 runs (6,522 booking instances), with
  3,918 acquisition conflicts against fixed overlays even before back-to-back
  booking interactions. Its execution-overlap violations are 0, so the legacy
  defect is specifically the pre-start hold interval.
- **Hold-safe safety holds in both single-pass and carry replan.**
  `hold_safe` and `hold_safe_replan_carry` have zero hold, acquisition,
  execution-overlap, consistency, and active-unbounded violations across 2,160
  runs. The real-planner test separately shows a legacy booking at a hard end
  with a hold interval overlapping the active lease and the hold-safe booking
  starting after the hard end plus hold.
- **Carry deduplication works, and the no-carry control fails visibly.**
  `current_replan_carry` reproduces the `current` final placements, wait, idle
  gap, and rejections cell for cell (placed cell-mean sum 361.000, wait-average
  299693.210 ms) while adding carry occupancy only as acquisition context
  (5,051 acquisition conflicts vs 3,918, still 0 duplicate/phantom replan
  conflicts). `hold_safe_replan_carry` keeps zero duplicate/phantom conflicts
  and zero overlaps; relative to `hold_safe` it has higher mean wait
  (421927.921 vs 417687.180 ms) and lower idle gap (1552.976 vs 2055.291 ms)
  from the simulated live-lease/commitment carry. `current_replan_nocarry`
  shows 2,322 duplicate replan conflicts, 3,846 execution-overlap violations,
  and 630 replan rejections across the 1,080 runs while its total rejected cell
  mean is lower (31.500 vs `current` 71.000): missing carry lets the planner
  overbook optimistically, so its failure is caught by conflict counters, not
  by more planner rejections.
- **Cost is a negative result, not tuned away.** The frozen tolerance rejects
  107 of 108 hold-safe cells. `hold_safe` loses 122.000 placed cell-mean
  requests versus `current` (239.000 vs 361.000), 122.000 more rejections
  (193.000 vs 71.000), and 87.850 more deadline-miss cell-mean sum (158.850 vs
  71.000); completion cost exceeds zero in 42 `hold_safe` cells and 42
  `hold_safe_replan_carry` cells, deadline cost in 36 and 36, wait cost in 18
  and 19, and idle-gap cost in 0 and 0. The one passing cell is
  `hold_safe/on/60000/60000/4` (wait cost 41625.000 <= 60000 ms, idle-gap cost
  -3000.000, completion and deadline cost 0); `hold_safe/on/300000/60000/4`
  fails because wait cost 302625.000 exceeds the 300000 ms tolerance.
- **Mean wait can look better when fewer requests are placed.** In
  `hold_safe/on/600000/600000/12`, wait cost is -97250.000 ms but completion
  cost is 3.000 and deadline misses are 6.000 cell-mean; the paired direction is
  17 better / 0 tie / 3 worse. The aggregate paired counts (312 better / 10 tie
  / 758 worse) are reported as-is and do not override the negative completion
  and deadline costs.
- **Flat results are kept.** `current_replan_carry` ties `current` on every
  paired seed wait comparison (0/1080/0) and has identical cell means for
  placements, rejections, deadlines, completion, wait, lead, idle gap,
  utilization, and coverage in every one of the 54 cells; acquisition conflicts
  and replan rejection counts remain separate columns. Idle-gap cost never
  exceeded tolerance in either hold-safe arm. Exact flat cells remain in the
  full CSV rather than being summarized away.
- **H2/H3/H4 boundaries are explicit.** H4 is unsupported under the frozen
  tolerance; safety and carry hypotheses are supported. No threshold was
  altered after the run.

## Boundary

- Deterministic local planner semantics only: `reservation.Plan` delegates to
  `placement.PlanWindows`, a greedy earliest-start kernel with
  priority/deadline/earliest/ID ordering; no optimality, makespan, or upstream
  scheduler claim.
- Synthetic fixed inventory, fixed overlays, one exact device per card, and
  deterministic request sets over 20 fixed seeds; no real cluster, GPU, MIG,
  kind, HA, network, or wall-clock claim.
- The replan cycle is a deterministic two-pass probe: held selection is the
  first two initial planner-order bookings, the held lease is treated as
  acquired at `now`, and carry is passed through `Options.Leases`/
  `Options.Commitments`. It does not test `reservation.Queue` persistence,
  admission locking, hold-failure timing, or Kubernetes controller behavior.
- Conflict and overlap counters validate the experiment's fixed topology and
  device identities; they are not a proof for arbitrary partition layouts,
  multiple devices per card, or multi-writer leases.
- `StrictHardEnd` is disabled in every arm; hard-end projection is part of the
  fixed overlay behavior and is not separately ablated.
- Negative and flat results are first-class: the positive legacy hold
  conflicts, zero hold-safe conflicts, no-carry conflicts, H4 cost failure, and
  all ties/flat cells remain in the recorded table under the pre-registered
  criteria.
- The checked-in `artifactmeta/v1` sidecars beside the primary and repeat CSVs
  record source commit `3d155e860e4fc1a501b71b7a314136954368dcda` with a clean
  working tree, generated 2026-12-21T06:59:02Z and 2026-12-21T06:59:03Z,
  Go 1.27.5, windows/amd64, and `Intel64 Family 6 Model 186 Stepping 2,
  GenuineIntel`. Deterministic CSVs contain no environment or date columns.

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

The two passes are sequential with no other CPU-heavy work. The checked-in CSV
artifacts are `experiments/hold-safe/data/hold-safe.csv` and
`experiments/hold-safe/data/hold-safe-repeat.csv`.
