# Admission-pending queue ordering under gang and priority mixes

## Claim

On 1,200 deterministic local simulator runs, the pre-registered H1 and H4 are
**not supported**, while H2, H3, and H5 are supported. Protected-front bypass
does not reduce head-of-line blocked ticks in both tight gang cells (H1:
uniform 0.050 vs 0.000 FIFO, skewed 0.000 vs 0.050; only 11/1,200 runs have any
blocked tick, maximum 1). Aging lowers low-priority starvation against priority
in both tight skewed cells (H2: 489.650 vs 569.350 without gangs, 483.700 vs
561.600 with gangs; paired 20/0/0 each). EDF lowers deadline misses against
FIFO in all four tight cells (H3: 1.200, 0.300, 97.350, 98.200 vs 314.800,
315.700, 311.250, 311.100; paired 20/0/0 each), but pays higher JCT p95, wait,
and active tenant-share deviation. Protected front slightly lowers deadline
misses instead of leaving them non-lowered (H4: 310.950 vs 311.250 uniform,
310.050 vs 311.100 skewed). Startup failures and invariant violations are zero
in every row, and the base and repeat CSVs are byte-identical (H5, SHA-256
`4fb263ffde621b5ee0c9b878cae6abc544c720865439173fd0366c05a0796ad4`).

The five arms are local simplified queue models defined in this experiment; they
are not AdmiRL and not implementations of any upstream scheduler. This is a
synthetic trace result, not a production queue, cluster, or GPU measurement.

## Setup

The pre-registration, fixed inputs, trace generator, arm formulas, metric
definitions, hypotheses, and criteria are in
[experiments/deadline-queue/README.md](../experiments/deadline-queue/README.md).
A pre-data addendum (2026-12-21) added the exploratory
`active_tenant_share_dev_pp` column before the recorded CSVs were generated;
H1-H5 and the original metrics were unchanged.

- Loads: `light` 80 cards / 500 pods / 256 MiB hold; `medium` 40 cards /
  1,000 pods / 512 MiB hold; `tight` 20 cards / 1,000 pods / 512 MiB hold.
- Fixed inputs: 4,096 MiB cards, 8 slices, 8 cards per node, time-slice form,
  1-slice pods, sizes 256/512/1,024 MiB, durations 2..10 ticks, tenant plan
  five `a`, three `b`, two `c` per ten pods (50/30/20 targets), sensitive every
  10 pods, 60 ticks, arrivals through tick 19, hidden hold released at tick
  10, gate margin 128 MiB with no sample-age check, legacy feasibility checker,
  scoring weights 1/1/0.5, seeds 1..20.
- Gang mix: `none` uses single-pod requests; `gang25` puts the first five pod
  indices of each 20-pod block into one 5-pod gang request (25% of pods exactly;
  25/50 gangs and 400/800 requests for the 500/1,000-pod loads).
- Priority mix: `uniform` is priority 0; `skewed` draws 70% priority 0, 20%
  priority 1, 10% priority 2 per request.
- Deadlines: per pod draw, 50% are deadline-bearing at arrival plus 10..20
  ticks; request deadline is the minimum positive pod deadline and
  `latest_start = deadline - max_pod_duration`.
- Trace seeding: one seeded `math/rand` trace per
  `(load, gang_mix, priority_mix, seed)` from the FNV-1a hash of
  `deadline-queue/<load>/<gang_mix>/<priority_mix>/<seed>`; all five arms use
  the same trace for that cell and seed.
- Arms: `fifo` (arrival/ID), `priority` (priority descending then arrival/ID),
  `aging` (`priority*10 + wait_ticks` descending, then arrival/ID), `edf`
  (deadline-bearing by deadline, latest start, arrival/ID, then no-deadline by
  priority/arrival/ID), and `protected_front_model` (FIFO ordering; a failed
  gang request stays anchored while later requests are attempted, while a
  failed single pod stops the tick's scan). The other four arms stop the tick's
  scan at the first failed request.
- Single pods choose cards through `replay.Decide("scored", ...)` and bind via
  `execute.Executor.Bind`; gangs plan with `gang.PlanPlacements`, reserve with
  `gang.ReserveWithGate` in an executor transaction, and activate with
  `gang.Activate`.
- Grid: 3 loads × 2 gang mixes × 2 priority mixes × 5 arms × 20 seeds = 1,200
  runs.

The original endpoint `tenant_share_dev_pp` (started-pod count share against
50/30/20) is 0.000 in every row and arm because every offered pod starts under
these loads; it is retained as pre-registered and is structurally insensitive
to ordering. The addendum `active_tenant_share_dev_pp` measures per-tick active
admitted-memory share deviation instead.

## Baseline

`fifo` is the baseline on the identical trace, card set, gate, feasibility,
scoring, gang planning, and executor path. Paired directions are counted per
seed (`better/ties/worse` against FIFO, or against `priority` for H2). There is
no declared-only baseline arm in this grid; startup failures are expected to be
0 because every admission uses the gate, feasibility, and executor checks.

## Result

Validity checks passed:

- V0: the raw CSV has 1,200 data rows and 1,200 unique
  `(load, gang_mix, priority_mix, arm, seed)` keys; every cell has 20 seeds.
- V1: each cell and seed generates one trace shared by all five arms; package
  tests check deterministic trace construction, 25% gang pods in `gang25`,
  request counts 500/1,000 and 400/800, tenant counts 50/30/20, and sorted
  arrivals.
- V2: gate, feasibility, `replay.Decide("scored", ...)`, executor bind/complete,
  and `pkg/gang` planning/reservation/activation are shared production paths.
- V3: `protected_front_model` equals `fifo` on every metric column for every
  `gang_mix=none` seed (0 mismatches); the bypass rule cannot trigger without
  a gang.
- V4: `startup_failures = 0` and `invariant_violations = 0` in all 1,200 rows.
- V5: base and repeat CSV have equal SHA-256 and are byte-identical; both
  `artifactmeta/v1` sidecars verify the adjacent hashes.

Frozen verdicts:

| Hypothesis | Criterion | Observed | Verdict |
|---|---|---|---|
| H1 | protected mean `hol_blocked_ticks` < FIFO mean in both tight / gang25 cells | uniform 0.050 vs 0.000 (paired 0/19/1); skewed 0.000 vs 0.050 (paired 1/19/0); 11/1,200 runs nonzero, max 1 | not supported |
| H2 | aging mean `low_priority_starvation_count` < priority mean in both tight / skewed cells | none 489.650 vs 569.350 (20/0/0); gang25 483.700 vs 561.600 (20/0/0) | supported |
| H3 | EDF mean `deadline_misses` < FIFO mean in all four tight cells | none/uniform 1.200 vs 314.800; none/skewed 0.300 vs 315.700; gang25/uniform 97.350 vs 311.250; gang25/skewed 98.200 vs 311.100; paired 20/0/0 each | supported |
| H4 | protected mean `deadline_misses` >= FIFO mean in both tight / gang25 cells | uniform 310.950 vs 311.250 (paired better/ties/worse 8/7/5); skewed 310.050 vs 311.100 (15/1/4) | not supported |
| H5 | all rows zero startup failures and invariant violations; repeat byte-identical | 0/1,200 startup, 0/1,200 invariant; equal SHA-256 | supported |

Kept negative and cost results:

- **H1 is a null-to-mixed result, not a protected-front win.** Under this
  capacity profile the strict scan is almost never blocked: 11 of 1,200 runs
  record a blocked tick and the maximum is 1. Protected front is 0.050 vs 0.000
  in tight / gang25 / uniform (one seed worse, 19 ties) and 0.000 vs 0.050 in
  tight / gang25 / skewed (one seed better, 19 ties). The pre-registered
  criterion required strict improvement in both cells, so H1 is not supported.
- **Aging helps starvation but still carries a small max-wait cost.** Against
  priority, aging cuts tight / skewed starvation counts by 79.700 (none) and
  77.900 (gang25) pods with 20/0/0 paired wins, but `low_priority_max_wait_ticks`
  is slightly higher for aging: 27.950 vs 27.900 in none (paired 2/15/3) and
  28.000 vs 27.900 in gang25 (paired 1/16/3). Priority itself raises starvation
  relative to FIFO (569.350 vs 289.500 in none; 561.600 vs 289.400 in gang25);
  aging only partially recovers it. In `light` and `medium` skewed cells both
  arms have 0 starvation and tie on max wait (0.000 or 4.800/5.350 ticks).
- **EDF sharply reduces deadline misses and pays in tail and fairness.** It
  lowers deadline misses against FIFO in all four tight cells (H3) and also
  against priority in those cells (1.200 vs 314.800; 0.300 vs 299.550; 97.350
  vs 311.250; 98.200 vs 295.100). Costs are visible: tight `jct_p95_ticks`
  rises from 32.500 to 34.950 (none/uniform), 32.600 to 37.850 (none/skewed),
  32.500 to 37.100 (gang25/uniform), and 32.950 to 39.350 (gang25/skewed),
  while `jct_p50_ticks` falls (19.150 to 14.450, 19.250 to 14.800, 18.950 to
  15.350, 19.150 to 15.500). Tight `max_wait_ticks` and `p95_wait_ticks` rise,
  `low_priority_max_wait_ticks` rises in skewed cells (30.600 vs 27.650;
  33.600 vs 28.000), and `active_tenant_share_dev_pp` is much higher in
  gang25 cells (12.796 vs 5.154 uniform; 12.149 vs 5.871 skewed). EDF also
  lowers misses to 0.000 in all four medium cells (FIFO 14.150-18.350) at
  higher wait and, in medium gang25, higher active tenant deviation (8.294 vs
  5.166; 8.247 vs 5.265).
- **H4 fails in the opposite direction.** Protected front slightly lowers
  deadline misses in both tight gang cells (310.950 vs 311.250 and 310.050 vs
  311.100), with mixed paired directions (8/7/5 and 15/1/4) and tiny
  differences (0.300 and 1.050 pods on average). It also slightly lowers JCT
  p95 (32.400 vs 32.500; 32.800 vs 32.950), max wait (27.250 vs 27.450; 27.800
  vs 28.050), and active tenant deviation (5.050 vs 5.154; 5.849 vs 5.871).
- **Completion and throughput are nearly flat.** Every run starts 500/1,000
  pods. Tight / gang25 / uniform has one seed with 999 completed pods under
  FIFO, priority, and aging (mean 999.950, throughput 16.666) and 1,000 under
  EDF and protected front (throughput 16.667); all other cells complete every
  started pod (500/500 or 1,000/1,000).
- **Started-share fairness is structurally zero.** `tenant_share_dev_pp` is
  0.000 throughout; the addendum active metric is reported in full below.

All 12 cells × 5 arms (cell means over 20 seeds, numbers copied from
`experiments/deadline-queue/data/deadline-queue.csv`; `tenant dev` is the
original endpoint metric, always 0.000; startup failures and invariant
violations are 0 in every row):

| Load | Gang | Priority | Arm | Started | Completed | Deadline misses | JCT p50 | JCT p95 | Max wait | p95 wait | HOL ticks | Low max wait | Low starved | Throughput | Tenant dev pp | Active tenant dev pp |
|---|---|---|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| `light` | `none` | `uniform` | `fifo` | 500.000 | 500.000 | 0.000 | 6.000 | 10.000 | 0.000 | 0.000 | 0.000 | 0.000 | 0.000 | 8.333 | 0.000 | 6.940 |
| `light` | `none` | `uniform` | `priority` | 500.000 | 500.000 | 0.000 | 6.000 | 10.000 | 0.000 | 0.000 | 0.000 | 0.000 | 0.000 | 8.333 | 0.000 | 6.940 |
| `light` | `none` | `uniform` | `aging` | 500.000 | 500.000 | 0.000 | 6.000 | 10.000 | 0.000 | 0.000 | 0.000 | 0.000 | 0.000 | 8.333 | 0.000 | 6.940 |
| `light` | `none` | `uniform` | `edf` | 500.000 | 500.000 | 0.000 | 6.000 | 10.000 | 0.000 | 0.000 | 0.000 | 0.000 | 0.000 | 8.333 | 0.000 | 6.940 |
| `light` | `none` | `uniform` | `protected_front_model` | 500.000 | 500.000 | 0.000 | 6.000 | 10.000 | 0.000 | 0.000 | 0.000 | 0.000 | 0.000 | 8.333 | 0.000 | 6.940 |
| `light` | `none` | `skewed` | `fifo` | 500.000 | 500.000 | 0.000 | 6.000 | 10.000 | 0.000 | 0.000 | 0.000 | 0.000 | 0.000 | 8.333 | 0.000 | 6.998 |
| `light` | `none` | `skewed` | `priority` | 500.000 | 500.000 | 0.000 | 6.000 | 10.000 | 0.000 | 0.000 | 0.000 | 0.000 | 0.000 | 8.333 | 0.000 | 6.998 |
| `light` | `none` | `skewed` | `aging` | 500.000 | 500.000 | 0.000 | 6.000 | 10.000 | 0.000 | 0.000 | 0.000 | 0.000 | 0.000 | 8.333 | 0.000 | 6.998 |
| `light` | `none` | `skewed` | `edf` | 500.000 | 500.000 | 0.000 | 6.000 | 10.000 | 0.000 | 0.000 | 0.000 | 0.000 | 0.000 | 8.333 | 0.000 | 6.998 |
| `light` | `none` | `skewed` | `protected_front_model` | 500.000 | 500.000 | 0.000 | 6.000 | 10.000 | 0.000 | 0.000 | 0.000 | 0.000 | 0.000 | 8.333 | 0.000 | 6.998 |
| `light` | `gang25` | `uniform` | `fifo` | 500.000 | 500.000 | 0.000 | 6.000 | 10.000 | 0.000 | 0.000 | 0.000 | 0.000 | 0.000 | 8.333 | 0.000 | 6.488 |
| `light` | `gang25` | `uniform` | `priority` | 500.000 | 500.000 | 0.000 | 6.000 | 10.000 | 0.000 | 0.000 | 0.000 | 0.000 | 0.000 | 8.333 | 0.000 | 6.488 |
| `light` | `gang25` | `uniform` | `aging` | 500.000 | 500.000 | 0.000 | 6.000 | 10.000 | 0.000 | 0.000 | 0.000 | 0.000 | 0.000 | 8.333 | 0.000 | 6.488 |
| `light` | `gang25` | `uniform` | `edf` | 500.000 | 500.000 | 0.000 | 6.000 | 10.000 | 0.000 | 0.000 | 0.000 | 0.000 | 0.000 | 8.333 | 0.000 | 6.488 |
| `light` | `gang25` | `uniform` | `protected_front_model` | 500.000 | 500.000 | 0.000 | 6.000 | 10.000 | 0.000 | 0.000 | 0.000 | 0.000 | 0.000 | 8.333 | 0.000 | 6.488 |
| `light` | `gang25` | `skewed` | `fifo` | 500.000 | 500.000 | 0.000 | 6.000 | 10.000 | 0.000 | 0.000 | 0.000 | 0.000 | 0.000 | 8.333 | 0.000 | 6.353 |
| `light` | `gang25` | `skewed` | `priority` | 500.000 | 500.000 | 0.000 | 6.000 | 10.000 | 0.000 | 0.000 | 0.000 | 0.000 | 0.000 | 8.333 | 0.000 | 6.353 |
| `light` | `gang25` | `skewed` | `aging` | 500.000 | 500.000 | 0.000 | 6.000 | 10.000 | 0.000 | 0.000 | 0.000 | 0.000 | 0.000 | 8.333 | 0.000 | 6.353 |
| `light` | `gang25` | `skewed` | `edf` | 500.000 | 500.000 | 0.000 | 6.000 | 10.000 | 0.000 | 0.000 | 0.000 | 0.000 | 0.000 | 8.333 | 0.000 | 6.353 |
| `light` | `gang25` | `skewed` | `protected_front_model` | 500.000 | 500.000 | 0.000 | 6.000 | 10.000 | 0.000 | 0.000 | 0.000 | 0.000 | 0.000 | 8.333 | 0.000 | 6.353 |
| `medium` | `none` | `uniform` | `fifo` | 1000.000 | 1000.000 | 14.150 | 7.700 | 12.200 | 4.100 | 3.500 | 0.000 | 4.100 | 0.000 | 16.667 | 0.000 | 5.328 |
| `medium` | `none` | `uniform` | `priority` | 1000.000 | 1000.000 | 14.150 | 7.700 | 12.200 | 4.100 | 3.500 | 0.000 | 4.100 | 0.000 | 16.667 | 0.000 | 5.328 |
| `medium` | `none` | `uniform` | `aging` | 1000.000 | 1000.000 | 14.150 | 7.700 | 12.200 | 4.100 | 3.500 | 0.000 | 4.100 | 0.000 | 16.667 | 0.000 | 5.328 |
| `medium` | `none` | `uniform` | `edf` | 1000.000 | 1000.000 | 0.000 | 7.700 | 13.850 | 6.400 | 5.650 | 0.000 | 6.400 | 0.000 | 16.667 | 0.000 | 5.394 |
| `medium` | `none` | `uniform` | `protected_front_model` | 1000.000 | 1000.000 | 14.150 | 7.700 | 12.200 | 4.100 | 3.500 | 0.000 | 4.100 | 0.000 | 16.667 | 0.000 | 5.328 |
| `medium` | `none` | `skewed` | `fifo` | 1000.000 | 1000.000 | 18.350 | 7.900 | 12.450 | 4.450 | 3.850 | 0.000 | 4.450 | 0.000 | 16.667 | 0.000 | 4.808 |
| `medium` | `none` | `skewed` | `priority` | 1000.000 | 1000.000 | 22.800 | 7.900 | 13.400 | 5.350 | 4.700 | 0.000 | 5.350 | 0.000 | 16.667 | 0.000 | 5.244 |
| `medium` | `none` | `skewed` | `aging` | 1000.000 | 1000.000 | 22.800 | 7.900 | 13.400 | 5.350 | 4.700 | 0.000 | 5.350 | 0.000 | 16.667 | 0.000 | 5.244 |
| `medium` | `none` | `skewed` | `edf` | 1000.000 | 1000.000 | 0.000 | 7.650 | 15.650 | 10.050 | 8.400 | 0.000 | 10.050 | 0.000 | 16.667 | 0.000 | 5.009 |
| `medium` | `none` | `skewed` | `protected_front_model` | 1000.000 | 1000.000 | 18.350 | 7.900 | 12.450 | 4.450 | 3.850 | 0.000 | 4.450 | 0.000 | 16.667 | 0.000 | 4.808 |
| `medium` | `gang25` | `uniform` | `fifo` | 1000.000 | 1000.000 | 15.900 | 7.600 | 12.300 | 4.150 | 3.600 | 0.000 | 4.150 | 0.000 | 16.667 | 0.000 | 5.166 |
| `medium` | `gang25` | `uniform` | `priority` | 1000.000 | 1000.000 | 15.900 | 7.600 | 12.300 | 4.150 | 3.600 | 0.000 | 4.150 | 0.000 | 16.667 | 0.000 | 5.166 |
| `medium` | `gang25` | `uniform` | `aging` | 1000.000 | 1000.000 | 15.900 | 7.600 | 12.300 | 4.150 | 3.600 | 0.000 | 4.150 | 0.000 | 16.667 | 0.000 | 5.166 |
| `medium` | `gang25` | `uniform` | `edf` | 1000.000 | 1000.000 | 0.000 | 7.300 | 14.750 | 8.800 | 7.650 | 0.000 | 8.800 | 0.000 | 16.667 | 0.000 | 8.294 |
| `medium` | `gang25` | `uniform` | `protected_front_model` | 1000.000 | 1000.000 | 15.600 | 7.550 | 12.250 | 4.000 | 3.600 | 0.000 | 4.000 | 0.000 | 16.667 | 0.000 | 5.155 |
| `medium` | `gang25` | `skewed` | `fifo` | 1000.000 | 1000.000 | 15.550 | 7.650 | 12.300 | 4.000 | 3.550 | 0.000 | 4.000 | 0.000 | 16.667 | 0.000 | 5.265 |
| `medium` | `gang25` | `skewed` | `priority` | 1000.000 | 1000.000 | 17.950 | 7.700 | 12.900 | 4.800 | 4.350 | 0.000 | 4.800 | 0.000 | 16.667 | 0.000 | 5.610 |
| `medium` | `gang25` | `skewed` | `aging` | 1000.000 | 1000.000 | 17.950 | 7.700 | 12.900 | 4.800 | 4.350 | 0.000 | 4.800 | 0.000 | 16.667 | 0.000 | 5.610 |
| `medium` | `gang25` | `skewed` | `edf` | 1000.000 | 1000.000 | 0.000 | 7.100 | 15.950 | 11.650 | 9.400 | 0.000 | 11.650 | 0.000 | 16.667 | 0.000 | 8.247 |
| `medium` | `gang25` | `skewed` | `protected_front_model` | 1000.000 | 1000.000 | 15.000 | 7.600 | 12.250 | 4.050 | 3.500 | 0.000 | 4.000 | 0.000 | 16.667 | 0.000 | 5.213 |
| `tight` | `none` | `uniform` | `fifo` | 1000.000 | 1000.000 | 314.800 | 19.150 | 32.500 | 27.400 | 25.650 | 0.050 | 27.400 | 414.200 | 16.667 | 0.000 | 5.425 |
| `tight` | `none` | `uniform` | `priority` | 1000.000 | 1000.000 | 314.800 | 19.150 | 32.500 | 27.400 | 25.650 | 0.050 | 27.400 | 414.200 | 16.667 | 0.000 | 5.425 |
| `tight` | `none` | `uniform` | `aging` | 1000.000 | 1000.000 | 314.800 | 19.150 | 32.500 | 27.400 | 25.650 | 0.050 | 27.400 | 414.200 | 16.667 | 0.000 | 5.425 |
| `tight` | `none` | `uniform` | `edf` | 1000.000 | 1000.000 | 1.200 | 14.450 | 34.950 | 27.600 | 26.700 | 0.000 | 27.600 | 444.350 | 16.667 | 0.000 | 6.222 |
| `tight` | `none` | `uniform` | `protected_front_model` | 1000.000 | 1000.000 | 314.800 | 19.150 | 32.500 | 27.400 | 25.650 | 0.050 | 27.400 | 414.200 | 16.667 | 0.000 | 5.425 |
| `tight` | `none` | `skewed` | `fifo` | 1000.000 | 1000.000 | 315.700 | 19.250 | 32.600 | 27.700 | 25.900 | 0.000 | 27.650 | 289.500 | 16.667 | 0.000 | 5.177 |
| `tight` | `none` | `skewed` | `priority` | 1000.000 | 1000.000 | 299.550 | 22.800 | 33.650 | 27.900 | 26.450 | 0.000 | 27.900 | 569.350 | 16.667 | 0.000 | 6.150 |
| `tight` | `none` | `skewed` | `aging` | 1000.000 | 1000.000 | 303.100 | 20.800 | 33.650 | 27.950 | 26.450 | 0.000 | 27.950 | 489.650 | 16.667 | 0.000 | 6.240 |
| `tight` | `none` | `skewed` | `edf` | 1000.000 | 1000.000 | 0.300 | 14.800 | 37.850 | 30.600 | 29.800 | 0.050 | 30.600 | 316.050 | 16.667 | 0.000 | 6.658 |
| `tight` | `none` | `skewed` | `protected_front_model` | 1000.000 | 1000.000 | 315.700 | 19.250 | 32.600 | 27.700 | 25.900 | 0.000 | 27.650 | 289.500 | 16.667 | 0.000 | 5.177 |
| `tight` | `gang25` | `uniform` | `fifo` | 1000.000 | 999.950 | 311.250 | 18.950 | 32.500 | 27.450 | 25.600 | 0.000 | 27.450 | 410.550 | 16.666 | 0.000 | 5.154 |
| `tight` | `gang25` | `uniform` | `priority` | 1000.000 | 999.950 | 311.250 | 18.950 | 32.500 | 27.450 | 25.600 | 0.000 | 27.450 | 410.550 | 16.666 | 0.000 | 5.154 |
| `tight` | `gang25` | `uniform` | `aging` | 1000.000 | 999.950 | 311.250 | 18.950 | 32.500 | 27.450 | 25.600 | 0.000 | 27.450 | 410.550 | 16.666 | 0.000 | 5.154 |
| `tight` | `gang25` | `uniform` | `edf` | 1000.000 | 1000.000 | 97.350 | 15.350 | 37.100 | 29.400 | 28.550 | 0.100 | 29.400 | 347.950 | 16.667 | 0.000 | 12.796 |
| `tight` | `gang25` | `uniform` | `protected_front_model` | 1000.000 | 1000.000 | 310.950 | 18.850 | 32.400 | 27.250 | 25.400 | 0.050 | 27.250 | 406.900 | 16.667 | 0.000 | 5.050 |
| `tight` | `gang25` | `skewed` | `fifo` | 1000.000 | 1000.000 | 311.100 | 19.150 | 32.950 | 28.050 | 26.050 | 0.050 | 28.000 | 289.400 | 16.667 | 0.000 | 5.871 |
| `tight` | `gang25` | `skewed` | `priority` | 1000.000 | 1000.000 | 295.100 | 22.850 | 33.800 | 27.900 | 26.600 | 0.000 | 27.900 | 561.600 | 16.667 | 0.000 | 6.754 |
| `tight` | `gang25` | `skewed` | `aging` | 1000.000 | 1000.000 | 298.850 | 20.750 | 33.900 | 28.000 | 26.550 | 0.000 | 28.000 | 483.700 | 16.667 | 0.000 | 6.804 |
| `tight` | `gang25` | `skewed` | `edf` | 1000.000 | 1000.000 | 98.200 | 15.500 | 39.350 | 33.600 | 32.200 | 0.100 | 33.600 | 246.300 | 16.667 | 0.000 | 12.149 |
| `tight` | `gang25` | `skewed` | `protected_front_model` | 1000.000 | 1000.000 | 310.050 | 19.150 | 32.800 | 27.800 | 25.800 | 0.000 | 27.800 | 287.600 | 16.667 | 0.000 | 5.849 |

The full 1,200-row raw CSV, byte-identical repeat CSV, and both
`artifactmeta/v1` sidecars are in `experiments/deadline-queue/data/`.

## Boundary

- Synthetic deterministic traces and a local tick simulator only; no real
  cluster, GPU, network, queue controller, or wall-clock measurement.
- The five arms are local simplified ordering/scan models.
  `protected_front_model` is explicitly not AdmiRL and no arm is an upstream
  scheduler implementation.
- The strict scan stops at the first failed request, and protected front only
  skips failed multi-pod gangs. Real schedulers may retry, backfill, or reorder
  differently.
- Single pods use the scored card choice while gangs use
  `gang.PlanPlacements` first-feasible card order and transactional
  reservation. This placement difference is constant across arms and is not
  isolated.
- The gate uses the measured channel with margin 128 MiB and no sample-age
  check; hidden holds are synthetic and released at tick 10.
- Priority is independent of tenant; tenant quotas, preemption, and runtime
  feedback are not modeled.
- Waits for pods still pending at the horizon use censored wait
  `60 - arrival`; deadline misses count unfinished deadline-bearing pods.
- The original started-pod `tenant_share_dev_pp` is structurally 0 because all
  offered pods start; the addendum active-memory metric measures transient
  occupancy share only.
- H1 and H4 are negative results kept as part of the record: the grid rarely
  creates a blocked front (11 runs, max 1 tick), and protected front slightly
  lowers deadline misses rather than leaving them unchanged or worse.

## Provenance note

- Recorded on 2026-12-21 from source commit
  `e6daa6743e1196e9d071bc7a8d7ddc3c2346c0ac` with the new experiment, data,
  and evidence files uncommitted (`working_tree_state: dirty` in the sidecars).
  The deterministic CSVs carry no commit/date/environment columns; the
  sidecars beside the base and repeat CSVs record the SHA-256, command, runner,
  Go 1.26.11, windows/amd64, and `Intel64 Family 6 Model 186 Stepping 2,
  GenuineIntel`, generated 2026-12-21T05:56:27Z and 2026-12-21T05:56:30Z.
- Frozen artifacts: `experiments/deadline-queue/data/deadline-queue.csv`,
  `deadline-queue-repeat.csv`, and their `.meta.json` sidecars. The package
  test pins the SHA-256, row count, exact key cells, H1-H4 verdicts, V3
  no-gang equality, repeat byte equality, and sidecar verification.

## Reproduce

```bash
go run ./experiments/deadline-queue \
  -out experiments/deadline-queue/data/deadline-queue.csv
go run ./experiments/deadline-queue \
  -out experiments/deadline-queue/data/deadline-queue-repeat.csv
sha256sum experiments/deadline-queue/data/deadline-queue.csv \
  experiments/deadline-queue/data/deadline-queue-repeat.csv
go test -race -count=1 ./experiments/deadline-queue
go test ./experiments/deadline-queue -run TestFrozenCriteria -v
go vet ./experiments/deadline-queue
```

Expected: 1,200 raw data rows, equal SHA-256 for the base and repeat CSVs
(`4fb263ffde621b5ee0c9b878cae6abc544c720865439173fd0366c05a0796ad4`),
`TestFrozenCriteria` PASS, and byte-identical repeat output. Run the two passes
sequentially with no other CPU-heavy work. Regenerate sidecars with the
`artifactmeta` command from the pre-registration README after a clean rerun.
