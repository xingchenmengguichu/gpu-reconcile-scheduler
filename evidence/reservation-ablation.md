# Reservation ablation: backfill, hold window, duration, and load

## Claim

Using the shared `placement.PlanWindows` kernel through `reservation.Plan` on a
fixed synthetic inventory, backfill lowers scheduled wait or ties in all 27
paired cells (8 strict pairs; 149 better, 390 tie, and 1 worse seed pair out of
540) and is the only arm that uses idle-gap backfill (8 of 27 on cells; 0 of
540 off runs). A longer hold-before lead time costs wait and idle-gap use only
when backfill is enabled: over the nine duration/load pairs the 600,000 ms hold
cell has non-decreasing wait and non-increasing idle gap (4 strict pairs each),
while the no-backfill arm is identical across hold levels. All 1,080 runs and
54 cells have zero overlap, consistency, and active-unbounded violations, and
a separate 9-cell `pkg/lease` reclaim grid records zero premature reclaims of
active exact-device or pending preallocated leases with reclaim latency equal
to the idle window. These are deterministic local planner semantics, not an
optimality result, a real cluster/GPU measurement, or an HA claim.

## Setup

The pre-registered grid, formulas, criteria, and boundaries are in
[`experiments/reservation-ablation/README.md`](../experiments/reservation-ablation/README.md).
Fixed inputs: `now=1,000,000 ms`, 1,200,000 ms horizon, gate margin 256 MiB,
max sample age 10,000 ms, four 4-slice / 8,192 MiB cards across `node-a` and
`node-b`, one exact 4-slice / 8,192 MiB device per card, and base score weights
Interference 1, Gap 1, Packing 0.5.

Live overlays are fixed: an active lease without a hard end (4 slices /
8,192 MiB, device `node-a/gpu-0`, scheduled end `now+900000`), a pending
reservation lease on `node-a/card-1` scheduled through `now+600000` (2 slices /
4,096 MiB, device `node-a/gpu-1`), an input commitment on `node-b/card-0`
during `[now+120000, now+420000]` (2 slices / 4,096 MiB, device
`node-b/gpu-2`), and an active lease with hard end `now+180000` on
`node-b/card-1` (2 slices / 4,096 MiB, device `node-b/gpu-3`).

Grid: backfill `on`/`off` (`DisableBackfill` false/true) × hold before
60,000/300,000/600,000 ms × duration 60,000/300,000/600,000 ms × load
4/8/12 requests × 20 fixed seeds = 54 cells, 1,080 runs. Request sets are
deterministic per seed (load prefixes of 12 generated requests; anchors at
10-minute lead with priority 10; some node-`node-b` topology constraints and
deadline-bearing requests). Each metric is computed from the runner's formula
in README: scheduled wait and requested lead are separate means; idle gap is
the mean backfilled duration; utilization integrates live + input-commitment +
planned slice-time over the horizon; commitment coverage divides planned
slice-time by overlay-free slice-time; violations come from an independent
occupancy/device/accounting checker.

The reclaim grid uses an in-memory snapshot backend with three cards, one
legacy active lease, one active exact-device lease, and one pending
preallocated lease, over `idle_after_ms` 1,000/5,000/10,000 ×
`heartbeat_delay_ms` 0/1,000/3,000 (9 cells).

## Baseline

- Backfill baseline: `backfill=off` (`DisableBackfill=true`) on the same cell,
  seed, inventory, overlays, and request set. The paired direction column is
  `better/ties/worse` for the on arm's scheduled wait against this baseline.
- Hold-window baseline: for the H3 trade-off, hold 60,000 ms is compared with
  hold 600,000 ms at fixed duration, load, and `backfill=on`.
- Reclaim baseline: the legacy active lease is the reclaimable control; active
  exact-device and pending preallocated leases are the protected arms.

## Result

Validity checks passed:

- V0: summary CSV has 54 data rows and 1,080 run rows; every cell has 20 seeds
  with no duplicate or missing seed; every run has at least one placed booking
  (minimum placed = 3 in 10-minute-duration cells).
- V1: reclaim CSV has 9 data rows.
- V2: the runner calls `reservation.Plan` and `lease.Store.Reclaim`; the
  package tests inject tampered timing, unbounded-active, commitment-conflict,
  and device-conflict cases to confirm the checkers are not vacuous.
- V3: run-level and cell-level timing, lead/wait separation, hold start,
  idle-gap, topology, device, and placement checks all pass.
- V4: independent occupancy/device checks report zero violations in all runs.
- V5: repeat artifacts are byte-identical; the three CSV SHA-256 values are
  `b2d8301ec63add7ca6ecef5c4b68e5e36b6b85d30c1bbf0184ffaf1d9c115286` (summary),
  `1307e1b89632544b32596053be3ab88cdf1d90c88138fb3458b282d41c7fe13f` (runs), and
  `ccfdba2ff0e1b28c5cebff9ecee4b977f11f9d716b70bade44cd156d97165c21` (reclaim);
  the checked-in repeat sidecars verify.

Frozen verdicts:

| Hypothesis | Criterion | Observed | Verdict |
|---|---|---|---|
| H1 | every paired cell non-worse in scheduled wait; at least one strict | 27/27 non-worse, 8/27 strict; seed pairs 149 better / 390 tie / 1 worse | supported |
| H2 | off arm uses no idle gaps; on arm uses one in at least one cell | 540/540 off runs zero; 8/27 on cells positive | supported |
| H3 | 600 s hold wait >= 60 s hold wait and idle gap <= over 9 pairs; strict each | 9/9 wait non-decreasing (4 strict); 9/9 gap non-increasing (4 strict) | supported |
| H4 | zero overlap, consistency, active-unbounded violations in all runs/cells | 0/1,080 runs and 0/54 cells; all invariant verdicts pass | supported |
| H5 | repeat CSVs byte-identical and sidecars verify | 3/3 pairs byte-identical (equal SHA-256); 3/3 sidecars verify | supported |
| R1 | zero protected premature reclaims; legacy reclaim at expected probe and latency | protected premature total 0; legacy 9/9 reclaimed; latency = `idle_after_ms` 9/9 | supported |

All 54 reservation cells (numbers copied from
`experiments/reservation-ablation/data/reservation-ablation.csv`; on rows show
paired direction vs the off baseline):

| Backfill | Hold ms | Duration ms | Load | Placed | Rejected | Deadline misses | Scheduled wait ms | Requested lead ms | Idle gap ms | Backfill used | Util % | Coverage % | Paired vs off | H1 | Invariant |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---|---|---|
| on | 60000 | 60000 | 4 | 4.000 | 0.000 | 0.000 | 16500.000 | 310500.000 | 16500.000 | 1.100 | 38.047 | 2.819 | 17/3/0 | pass | pass |
| on | 60000 | 60000 | 8 | 8.000 | 0.000 | 0.000 | 54750.000 | 305250.000 | 21375.000 | 2.850 | 39.891 | 5.711 | 20/0/0 | pass | pass |
| on | 60000 | 60000 | 12 | 12.000 | 0.000 | 0.000 | 87250.000 | 312250.000 | 36500.000 | 7.300 | 41.703 | 8.554 | 20/0/0 | pass | pass |
| on | 60000 | 300000 | 4 | 4.000 | 0.000 | 0.000 | 132000.000 | 310500.000 | 0.000 | 0.000 | 45.234 | 14.093 | 0/20/0 | pass | pass |
| on | 60000 | 300000 | 8 | 6.000 | 2.000 | 2.000 | 303500.000 | 289500.000 | 0.000 | 0.000 | 49.844 | 21.324 | 0/20/0 | pass | pass |
| on | 60000 | 300000 | 12 | 6.950 | 5.050 | 5.050 | 315214.286 | 351428.571 | 43214.286 | 1.000 | 51.875 | 24.510 | 19/0/1 | pass | pass |
| on | 60000 | 600000 | 4 | 3.000 | 1.000 | 1.000 | 116000.000 | 298000.000 | 0.000 | 0.000 | 49.531 | 20.833 | 0/20/0 | pass | pass |
| on | 60000 | 600000 | 8 | 3.000 | 5.000 | 3.000 | 52000.000 | 410000.000 | 0.000 | 0.000 | 49.531 | 20.833 | 0/20/0 | pass | pass |
| on | 60000 | 600000 | 12 | 3.000 | 9.000 | 6.000 | 0.000 | 600000.000 | 0.000 | 0.000 | 49.844 | 21.324 | 0/20/0 | pass | pass |
| on | 300000 | 60000 | 4 | 4.000 | 0.000 | 0.000 | 21000.000 | 310500.000 | 15000.000 | 1.000 | 38.047 | 2.819 | 17/3/0 | pass | pass |
| on | 300000 | 60000 | 8 | 8.000 | 0.000 | 0.000 | 91125.000 | 305250.000 | 12750.000 | 1.700 | 39.891 | 5.711 | 20/0/0 | pass | pass |
| on | 300000 | 60000 | 12 | 12.000 | 0.000 | 0.000 | 185250.000 | 312250.000 | 17750.000 | 3.550 | 41.703 | 8.554 | 20/0/0 | pass | pass |
| on | 300000 | 300000 | 4 | 4.000 | 0.000 | 0.000 | 132000.000 | 310500.000 | 0.000 | 0.000 | 45.234 | 14.093 | 0/20/0 | pass | pass |
| on | 300000 | 300000 | 8 | 6.000 | 2.000 | 2.000 | 303500.000 | 289500.000 | 0.000 | 0.000 | 49.844 | 21.324 | 0/20/0 | pass | pass |
| on | 300000 | 300000 | 12 | 6.000 | 6.000 | 6.000 | 345000.000 | 405000.000 | 0.000 | 0.000 | 49.766 | 21.201 | 0/20/0 | pass | pass |
| on | 300000 | 600000 | 4 | 3.000 | 1.000 | 1.000 | 116000.000 | 298000.000 | 0.000 | 0.000 | 49.531 | 20.833 | 0/20/0 | pass | pass |
| on | 300000 | 600000 | 8 | 3.000 | 5.000 | 3.000 | 52000.000 | 410000.000 | 0.000 | 0.000 | 49.531 | 20.833 | 0/20/0 | pass | pass |
| on | 300000 | 600000 | 12 | 3.000 | 9.000 | 6.000 | 0.000 | 600000.000 | 0.000 | 0.000 | 49.844 | 21.324 | 0/20/0 | pass | pass |
| on | 600000 | 60000 | 4 | 4.000 | 0.000 | 0.000 | 25500.000 | 310500.000 | 13500.000 | 0.900 | 38.047 | 2.819 | 16/4/0 | pass | pass |
| on | 600000 | 60000 | 8 | 8.000 | 0.000 | 0.000 | 153375.000 | 305250.000 | 0.000 | 0.000 | 39.891 | 5.711 | 0/20/0 | pass | pass |
| on | 600000 | 60000 | 12 | 12.000 | 0.000 | 0.000 | 377750.000 | 312250.000 | 0.000 | 0.000 | 41.703 | 8.554 | 0/20/0 | pass | pass |
| on | 600000 | 300000 | 4 | 4.000 | 0.000 | 0.000 | 132000.000 | 310500.000 | 0.000 | 0.000 | 45.234 | 14.093 | 0/20/0 | pass | pass |
| on | 600000 | 300000 | 8 | 6.000 | 2.000 | 2.000 | 303500.000 | 289500.000 | 0.000 | 0.000 | 49.844 | 21.324 | 0/20/0 | pass | pass |
| on | 600000 | 300000 | 12 | 6.000 | 6.000 | 6.000 | 345000.000 | 405000.000 | 0.000 | 0.000 | 49.766 | 21.201 | 0/20/0 | pass | pass |
| on | 600000 | 600000 | 4 | 3.000 | 1.000 | 1.000 | 116000.000 | 298000.000 | 0.000 | 0.000 | 49.531 | 20.833 | 0/20/0 | pass | pass |
| on | 600000 | 600000 | 8 | 3.000 | 5.000 | 3.000 | 52000.000 | 410000.000 | 0.000 | 0.000 | 49.531 | 20.833 | 0/20/0 | pass | pass |
| on | 600000 | 600000 | 12 | 3.000 | 9.000 | 6.000 | 0.000 | 600000.000 | 0.000 | 0.000 | 49.844 | 21.324 | 0/20/0 | pass | pass |
| off | 60000 | 60000 | 4 | 4.000 | 0.000 | 0.000 | 72750.000 | 310500.000 | 0.000 | 0.000 | 38.047 | 2.819 | - | - | pass |
| off | 60000 | 60000 | 8 | 8.000 | 0.000 | 0.000 | 153375.000 | 305250.000 | 0.000 | 0.000 | 39.891 | 5.711 | - | - | pass |
| off | 60000 | 60000 | 12 | 12.000 | 0.000 | 0.000 | 377750.000 | 312250.000 | 0.000 | 0.000 | 41.703 | 8.554 | - | - | pass |
| off | 60000 | 300000 | 4 | 4.000 | 0.000 | 0.000 | 132000.000 | 310500.000 | 0.000 | 0.000 | 45.234 | 14.093 | - | - | pass |
| off | 60000 | 300000 | 8 | 6.000 | 2.000 | 2.000 | 303500.000 | 289500.000 | 0.000 | 0.000 | 49.844 | 21.324 | - | - | pass |
| off | 60000 | 300000 | 12 | 6.000 | 6.000 | 6.000 | 345000.000 | 405000.000 | 0.000 | 0.000 | 49.766 | 21.201 | - | - | pass |
| off | 60000 | 600000 | 4 | 3.000 | 1.000 | 1.000 | 116000.000 | 298000.000 | 0.000 | 0.000 | 49.531 | 20.833 | - | - | pass |
| off | 60000 | 600000 | 8 | 3.000 | 5.000 | 3.000 | 52000.000 | 410000.000 | 0.000 | 0.000 | 49.531 | 20.833 | - | - | pass |
| off | 60000 | 600000 | 12 | 3.000 | 9.000 | 6.000 | 0.000 | 600000.000 | 0.000 | 0.000 | 49.844 | 21.324 | - | - | pass |
| off | 300000 | 60000 | 4 | 4.000 | 0.000 | 0.000 | 72750.000 | 310500.000 | 0.000 | 0.000 | 38.047 | 2.819 | - | - | pass |
| off | 300000 | 60000 | 8 | 8.000 | 0.000 | 0.000 | 153375.000 | 305250.000 | 0.000 | 0.000 | 39.891 | 5.711 | - | - | pass |
| off | 300000 | 60000 | 12 | 12.000 | 0.000 | 0.000 | 377750.000 | 312250.000 | 0.000 | 0.000 | 41.703 | 8.554 | - | - | pass |
| off | 300000 | 300000 | 4 | 4.000 | 0.000 | 0.000 | 132000.000 | 310500.000 | 0.000 | 0.000 | 45.234 | 14.093 | - | - | pass |
| off | 300000 | 300000 | 8 | 6.000 | 2.000 | 2.000 | 303500.000 | 289500.000 | 0.000 | 0.000 | 49.844 | 21.324 | - | - | pass |
| off | 300000 | 300000 | 12 | 6.000 | 6.000 | 6.000 | 345000.000 | 405000.000 | 0.000 | 0.000 | 49.766 | 21.201 | - | - | pass |
| off | 300000 | 600000 | 4 | 3.000 | 1.000 | 1.000 | 116000.000 | 298000.000 | 0.000 | 0.000 | 49.531 | 20.833 | - | - | pass |
| off | 300000 | 600000 | 8 | 3.000 | 5.000 | 3.000 | 52000.000 | 410000.000 | 0.000 | 0.000 | 49.531 | 20.833 | - | - | pass |
| off | 300000 | 600000 | 12 | 3.000 | 9.000 | 6.000 | 0.000 | 600000.000 | 0.000 | 0.000 | 49.844 | 21.324 | - | - | pass |
| off | 600000 | 60000 | 4 | 4.000 | 0.000 | 0.000 | 72750.000 | 310500.000 | 0.000 | 0.000 | 38.047 | 2.819 | - | - | pass |
| off | 600000 | 60000 | 8 | 8.000 | 0.000 | 0.000 | 153375.000 | 305250.000 | 0.000 | 0.000 | 39.891 | 5.711 | - | - | pass |
| off | 600000 | 60000 | 12 | 12.000 | 0.000 | 0.000 | 377750.000 | 312250.000 | 0.000 | 0.000 | 41.703 | 8.554 | - | - | pass |
| off | 600000 | 300000 | 4 | 4.000 | 0.000 | 0.000 | 132000.000 | 310500.000 | 0.000 | 0.000 | 45.234 | 14.093 | - | - | pass |
| off | 600000 | 300000 | 8 | 6.000 | 2.000 | 2.000 | 303500.000 | 289500.000 | 0.000 | 0.000 | 49.844 | 21.324 | - | - | pass |
| off | 600000 | 300000 | 12 | 6.000 | 6.000 | 6.000 | 345000.000 | 405000.000 | 0.000 | 0.000 | 49.766 | 21.201 | - | - | pass |
| off | 600000 | 600000 | 4 | 3.000 | 1.000 | 1.000 | 116000.000 | 298000.000 | 0.000 | 0.000 | 49.531 | 20.833 | - | - | pass |
| off | 600000 | 600000 | 8 | 3.000 | 5.000 | 3.000 | 52000.000 | 410000.000 | 0.000 | 0.000 | 49.531 | 20.833 | - | - | pass |
| off | 600000 | 600000 | 12 | 3.000 | 9.000 | 6.000 | 0.000 | 600000.000 | 0.000 | 0.000 | 49.844 | 21.324 | - | - | pass |

Reclaim grid (numbers copied from
`experiments/reservation-ablation/data/reservation-ablation-reclaim.csv`):

| Idle after ms | Heartbeat delay ms | Legacy reclaimed | Probe | Elapsed ms | Latency ms | Exact premature | Preallocated premature | Protected premature | Verdict |
|---:|---:|---:|---|---:|---:|---:|---:|---:|---|
| 1000 | 0 | 1 | first | 1000 | 1000 | 0 | 0 | 0 | pass |
| 1000 | 1000 | 1 | second | 2000 | 1000 | 0 | 0 | 0 | pass |
| 1000 | 3000 | 1 | first | 1000 | 1000 | 0 | 0 | 0 | pass |
| 5000 | 0 | 1 | first | 5000 | 5000 | 0 | 0 | 0 | pass |
| 5000 | 1000 | 1 | second | 6000 | 5000 | 0 | 0 | 0 | pass |
| 5000 | 3000 | 1 | second | 8000 | 5000 | 0 | 0 | 0 | pass |
| 10000 | 0 | 1 | first | 10000 | 10000 | 0 | 0 | 0 | pass |
| 10000 | 1000 | 1 | second | 11000 | 10000 | 0 | 0 | 0 | pass |
| 10000 | 3000 | 1 | second | 13000 | 10000 | 0 | 0 | 0 | pass |

Reading and kept negative/flat results:

- **Backfill helps only where a fitting gap exists.** Backfill lowers
  scheduled wait in 1-minute-duration cells for every hold/load (for example
  16,500 ms vs 72,750 ms at 60 s hold/4 requests, and 87,250 ms vs 377,750 ms
  at 60 s hold/12 requests), and in the 5-minute/12-request cell at 60 s hold
  (315,214.286 ms vs 345,000.000 ms, idle gap mean 43,214.286 ms vs 0). It ties
  the off arm in the other 19 paired cells; all 10-minute-duration pairs are
  flat across both arms.
- **The one worse seed pair is kept.** In seed 12 of the 60 s hold / 5-minute
  duration / 12-request cell, backfill on places 7 requests versus 6 off and
  has a higher placed-request mean wait (154,285.714 ms vs 150,000 ms). This
  produces the single `worse` entry in the 149/390/1 seed-pair total; the cell
  mean still favors backfill, so H1 remains supported under its pre-registered
  cell-mean criterion.
- **Hold-before cost appears only with backfill and only under pressure.** With
  `backfill=off`, all three hold levels are identical for each duration/load
  because the baseline shifts past live lease and commitment end times. With
  backfill on, 1-minute wait rises from 16,500 to 25,500 ms (load 4), 54,750 to
  153,375 ms (load 8), and 87,250 to 377,750 ms (load 12) as hold moves from
  60 s to 600 s; 5-minute wait changes only at load 12 (315,214.286 to
  345,000 ms), and 10-minute duration is flat at every hold level.
- **Utilization and coverage measure occupancy, not timing.** For a fixed
  duration/load, on/off and hold rows share the same utilization and coverage
  when they place the same workloads (for example 60 s/load 4 is 38.047% /
  2.819% in every arm). They are reported in full but do not distinguish
  schedule timing.
- **Deadline misses track deadline-bearing rejections.** Placed bookings never
  miss a deadline in this grid; misses occur only when a deadline-bearing
  request has no window (for example 6 misses with 9 rejections at 10-minute
  duration, load 12). The remaining rejections are requests without a deadline.
- **Safety invariants are zero everywhere.** The full-card active lease without
  a hard end on `node-a/card-0` continues to block after its scheduled end at
  `now+900000`; no booking is placed there in any run, and the package test
  separately checks that adding `HardEndMillis=now+180000` opens a window at
  exactly that time. The reclaim grid confirms the same protection for active
  exact-device and pending preallocated leases even when heartbeat delay
  exceeds the idle window (1,000 ms idle / 3,000 ms delay: legacy reclaimed at
  the first probe, protected premature reclaims 0).

## Provenance note

- Recorded on 2026-12-21 from source commit
  `7f1ef877ef0c1fb41346c68879782a56ac5fd9d5` with the new experiment and
  evidence files uncommitted (`working_tree_state: dirty` in the sidecars).
  The deterministic CSVs contain no commit/date/environment columns; the
  `artifactmeta/v1` sidecars beside the three repeat files record the SHA-256,
  command, runner, Go 1.27.5, windows/amd64, and
  `Intel64 Family 6 Model 186 Stepping 2, GenuineIntel`, generated
  2026-12-21T03:29:45Z-03:29:46Z. No wall-clock metric is reported.
- Frozen CSV artifacts: `experiments/reservation-ablation/data/reservation-ablation.csv`,
  `reservation-ablation-runs.csv`, `reservation-ablation-reclaim.csv`, plus
  the checked-in `*-repeat.csv` files and their `.meta.json` sidecars. The
  package tests pin the three SHA-256 values, row counts, representative cell
  values/verdicts, hypothesis totals, reclaim rows, sidecar verification, and
  byte-identical repeat behavior.

## Boundary

- Deterministic local planner semantics only: `reservation.Plan` delegates to
  `placement.PlanWindows`, a greedy earliest-start kernel with
  priority/deadline/arrival/ID ordering. It is not an optimal solver; no
  optimality, makespan, or upstream scheduler claim is made.
- Synthetic fixed inventory and overlays, one exact device per card,
  deterministic request sets, and 20 seeds. No real cluster, GPU, MIG, kind,
  HA, network, or wall-clock claim.
- Gate and feasibility are checked against the current snapshot with the
  kernel's hypothetical empty-card precheck, then effective overlays and margin
  are enforced on the timeline; future telemetry evolution is not modeled.
- Overlap checks validate scheduled booking windows `[start, end)` against live
  leases, input commitments, and other bookings. The planner's internal
  pre-start hold interval can overlap an earlier booking window; this
  experiment does not claim an additional disjointness property for pre-start
  hold intervals beyond what the planner enforces.
- Utilization and commitment coverage are slice-time ratios; they include
  overlays and planned windows and do not model memory utilization separately
  or wall-clock latency.
- Reclaim evidence covers in-memory `pkg/lease` behavior on three synthetic
  cards with one snapshot backend; it does not cover multiple writers, etcd,
  DRA driver quarantine/recovery, or real device release.
- Negative and flat results stay in the table: the single worse seed pair, the
  19/27 tied backfill pairs, the flat 10-minute-duration cells, and the
  no-backfill hold invariance are part of the result.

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

The repeat sidecars were written with
`go run ./experiments/internal/artifactmeta/cmd/artifactmeta -root . -artifact <repeat-csv> -runner experiments/reservation-ablation -command "<repeat command>"`.
