# Declared-measured gap sweep

> Status: recorded ｜ last updated: 2026-12-21.

## Claim

On the deterministic 60-cell gap sweep with 20 fixed seeds, declared-only
admission produces 4,472-197,153 startup-failure attempts per cell as the
persistent hidden occupancy rises from 5% to 20% of card memory, while the
`gate` and `gate_scored` arms record zero startup failures, zero failed pods,
and zero unsafe starts in all 60 cells. Both gate arms avoid 100% of the
declared-only failed bind attempts in every one of the 48 cells with a positive
declared-failure denominator. The gate's cost is visible rather than hidden: at
`tight`/gap 20%/margin 256, the gate records 76,646 margin-band rejects against
148,067 true-shortfall rejects, starts 11,770 versus declared-only 12,000, and
completes 10,778 versus 11,519 (deadline misses 4,314 versus 3,441);
`gate_scored` completes 10,783 with 4,370 misses. H1-H4 and H7 are supported;
H5 and H6 are not supported and are retained as negative results.

## Setup

The grid, metrics, baselines, seeds, hypotheses, and thresholds were frozen
before the recorded run in
[experiments/gap-sweep/README.md](../experiments/gap-sweep/README.md). This is
a deterministic synthetic trace experiment, not a cluster, GPU, or upstream
scheduler measurement.

- Fixed inputs: 4,096 MiB card memory, 8 slices per card, 8 cards per node,
  one-slice pods, pod sizes 256/512/1,024 MiB, tenant plan 5:3:2, sensitive
  every 10 pods, 60 ticks, arrivals over 20 ticks, seeded pod duration 2..10
  ticks, deadline arrival + 30 ticks.
- Gap levels: 0, 5, 10, 20, 25% of card memory map to persistent hidden
  occupancy `hidden_mib = round(4096 * gap_pct / 100)` = 0, 205, 410, 819, 1,024
  MiB. For live bound memory \(B_c\), `DeclaredFree = 4096 - B_c`,
  `MeasuredFree = 4096 - hidden_mib - B_c`, and
  `GapMiB = declared - measured = hidden_mib`. The hidden hold is never released
  inside the horizon. The measured channel is treated as true free memory
  (noiseless; the hidden hold is the only undeclared occupancy), so a
  declared-only bind fails when a declared fit exists but no card passes the
  measured startup check.
- Loads: `light` 24 cards / 600 pods, `medium` 18 / 600, `tight` 12 / 600.
- Margins: 0, 64, 128, 256 MiB, passed to `reconcile.Gate{MarginMiB: margin}`
  with no age check; all cards are fresh.
- Arms: `declared_only`, `gate`, and `gate_scored` (scoring weights
  Interference 1, Gap 1, Packing 0), all through the existing
  `replay.Decide` policy and production gate/feasibility/scoring packages.
- Grid: 3 loads × 5 gaps × 4 margins = 60 cells; each cell runs 3 arms × 20
  seeds = 60 runs, for 3,600 trace runs total. The fixed seeds are 1..20.

Per-cell counts in the CSV are sums over the 20 seeds. Placement wait
percentiles are computed per seed with the `pkg/replay` floor-index quantile
`sorted[floor((n-1)q)]` and averaged over the 20 seeds; `*_wait_seeds` is 20 in
every cell. The runner and complete 47-column schema are in
[experiments/gap-sweep/README.md](../experiments/gap-sweep/README.md).

## Baseline

The baseline for safety and failed-bind comparisons is the declared-only path:
it accepts a pod only when its declared fit passes and the measured startup
check also passes; an attempt with a declared fit but no measured-safe card is
a startup-failure attempt and the pod stays pending for retry. The `gate` arm
applies the reconciliation gate (measured free minus margin >= request) and
feasibility before binding the first feasible card. `gate_scored` applies the
same gate and feasibility, then ranks cards with the interference/gap score
(packing weight 0). Every arm uses the same pods, cards, seed, and trace for a
given `(load, gap)`; margins affect only the gate arms.

## Result

Validity and repeatability passed:

- V0: 60 data rows (61 records including header), one per load × gap × margin
  cell in sorted order; every row has 47 columns, `seeds = 20`, and
  `*_wait_seeds = 20` for all three arms.
- V1: gap levels and `hidden_mib` match the mapping above; margins are
  0/64/128/256 MiB.
- V2: for every fixed `(load, gap)`, all `declared_only_*` columns are
  identical across the four margins; all count columns are non-negative; for
  every gate arm row, `margin_band_rejects + true_shortfall_rejects +
  slice_rejects + other_rejects = attempts - started`; avoided-bind totals and
  percentages match the definitions.
- V3: at gap 0, declared-only startup failures are zero in all three loads; at
  gap 20, they are positive in all three loads.
- H7 (determinism): both sequential runs produced byte-identical CSV files with
  SHA-256 `b52f9026bd3235b138193d4f4cf786dc15984d099e3acd9906d18e5620d1f7ac`.
  The frozen CSV is `experiments/gap-sweep/data/gap-sweep.csv`; the checked-in
  repeat is `experiments/gap-sweep/data/gap-sweep-repeat.csv`. The strict
  `artifactmeta/v1` sidecar `experiments/gap-sweep/data/gap-sweep.csv.meta.json`
  records the artifact hash, command, runner, `go1.27.5`, `windows/amd64`, the
  host CPU, source commit `7f1ef877ef0c1fb41346c68879782a56ac5fd9d5`, and
  working tree state `dirty`. The deterministic CSV has no commit, date, or
  environment columns.

Frozen verdicts:

| Hypothesis | Criterion | Observed | Verdict |
|---|---|---|---|
| H1 | for each load, declared-only failures strictly increase over gaps 0, 5, 10, 20 and gap 20 > 0 | light 0/4,472/12,691/38,124; medium 0/16,790/40,056/88,291; tight 0/45,017/100,832/197,153; 3/3 loads ordered | **supported** |
| H2 | all 60 cells, both gate arms: zero startup failures, failed pods, unsafe admits, other rejects; reject categories partition attempts - started | 120/120 arm-cells pass; 60/60 cells pass | **supported** |
| H3 | every positive-denominator cell has avoided failed binds >= 95% for both gate arms | 48/48 cells at 100.000% for both arms | **supported** |
| H4a | for all 15 load-gap pairs, gate and gate_scored starts non-increasing over margins 0/64/128/256 | 30/30 arm-pairs non-increasing | met |
| H4b | each gate arm has at least one load-gap pair with fewer starts at margin 256 than 0 | gate tight/20 and tight/25: 12,000→11,770; gate_scored: 12,000→11,791 | met |
| H4 | H4a and H4b | both met | **supported** |
| H5 | all 60 cells: gate and gate_scored completion >= declared completion | gate 9/60 violations, gate_scored 11/60 violations | **not supported** |
| H6 | all 60 cells: gate and gate_scored deadline misses <= declared misses | gate 16/60 violations, gate_scored 20/60 violations | **not supported** |
| H7 | two full runs byte-identical | equal SHA-256 and equal bytes; 60 rows | **supported** |
| H8 | exploratory gate_scored versus gate contrast; no threshold | reported in the table and CSV as-is | exploratory |

Reading:

- **Gap exposure grows with hidden occupancy.** Positive-gap declared-only
  failures rise monotonically on the ordered 0/5/10/20 points in every load
  (H1). The 25% extension is reported but declared-only counts equal the 20%
  counts for all three loads (38,124; 88,291; 197,153) because the 256 MiB pod
  grid quantizes the declared fit; at 25% the measured residues differ and
  gate margin-band rejects can appear where 20% had none (for example,
  `light`/gap 25%/margin 128 has 17,842 margin-band rejects versus 0 at gap
  20%/margin 128).
- **Declared-only unsafe first choices exceed failed attempts.** The
  `declared_only_startup_failed_pods` column counts distinct pods with at least
  one failed attempt per seed (for example 3,218 at `light`/gap 5% and 10,683 at
  `tight`/gap 20%), while `declared_only_unsafe_admits` counts attempts where
  the first declared-fit card is measured-short (11,685 and 208,054 in the same
  cells). The gap is possible because the declared path can still bind on a
  later measured-safe card after skipping the unsafe first choice.
- **The gate stays safe and avoids failed binds.** All gate arm startup
  failures, failed pods, unsafe admits, and unexpected rejects are zero across
  all 120 arm-cells (H2); avoided failed binds equal the declared failure
  total with a 100.000% ratio in every positive-denominator cell (H3). The
  denominator is blank in the 12 gap-0 cells because declared-only failures are
  zero there, not because a ratio of zero was hidden.
- **Margin-band rejection is a real, separated cost.** At margin 0, both gate
  arms have zero margin-band rejects in all 15 load-gap cells; their non-starts
  are true-shortfall or slice rejects. At positive margins the gate redistributes
  rejects into the intentional margin band: for example `light`/gap 0%/margin
  128 has 4,472 margin-band rejects and 7,638 true-shortfall rejects, and
  `tight`/gap 20%/margin 256 has 76,646 margin-band rejects and 148,067
  true-shortfall rejects (`gate_scored`: 76,372 and 148,630). Placement wait
  grows with both gap and margin: gate p95 is 1.650 ticks at `light`/gap 0%/
  margin 0 and 37.600 ticks at `tight`/gap 20%/margin 256
  (`gate_scored` 37.700); declared-only p95 peaks at 33.750 ticks at
  `tight`/gap 20%.
- **Completion and deadline costs are negative results for H5 and H6.** All
  light and medium cells complete 12,000 pods (per cell sum) within the horizon;
  `medium` has deadline misses only at gap 20%/25% with margin 256 (36 gate,
  39 scored). Completion and deadline violations concentrate in `tight` at
  higher gap/margin: at `tight`/gap 20%/margin 256, gate starts 11,770 versus
  12,000 declared and completes 10,778 versus 11,519, with 4,314 versus 3,441
  deadline misses (`gate_scored` starts 11,791 and completes 10,783 with 4,370
  misses). At `tight`/gap 5%/margin 64, gate starts 12,000 and completes 11,999
  versus 12,000 declared, with 1,330 misses versus 542. The gate's waiting and
  margin cost can therefore reduce completion and increase deadline misses even
  while avoiding every declared failed bind; these failures are reported under
  the frozen criteria.
- **Exploratory scoring contrast (H8).** `gate_scored` differs from `gate` in
  both directions and has no consistent winner: at `tight`/gap 20%/margin 256
  it starts 21 more pods, completes 5 more, records 274 fewer margin-band
  rejects, and 56 more deadline misses; at `light`/gap 0%/margin 0 it records
  6,945 true-shortfall rejects versus 7,096 and a 1.700-tick p95 wait versus
  1.650. No post-hoc threshold is assigned.

All 60 cells (selected columns; the full 47-column CSV also carries attempts,
startup failures, failed pods, `gate_scored` starts/rejects, wait p50/p95 for
all arms, and blank-percentage markers):

| Load | Gap % | Hidden MiB | Margin MiB | Decl failures | Decl failed pods | Decl unsafe | Gate started | Gate band rej | Gate shortfall rej | Gate completed | Gate misses | Scored completed | Scored misses | Gate wait p50 | Gate wait p95 | Scored wait p95 | Avoided % |
|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| light | 0 | 0 | 0 | 0 | 0 | 0 | 12000 | 0 | 7096 | 12000 | 0 | 12000 | 0 | 0.300 | 1.650 | 1.700 | — |
| light | 0 | 0 | 64 | 0 | 0 | 0 | 12000 | 4472 | 7638 | 12000 | 0 | 12000 | 0 | 0.900 | 2.650 | 2.650 | — |
| light | 0 | 0 | 128 | 0 | 0 | 0 | 12000 | 4472 | 7638 | 12000 | 0 | 12000 | 0 | 0.900 | 2.650 | 2.650 | — |
| light | 0 | 0 | 256 | 0 | 0 | 0 | 12000 | 4472 | 7638 | 12000 | 0 | 12000 | 0 | 0.900 | 2.650 | 2.650 | — |
| light | 5 | 205 | 0 | 4472 | 3218 | 11685 | 12000 | 0 | 12110 | 12000 | 0 | 12000 | 0 | 0.900 | 2.650 | 2.650 | 100.000 |
| light | 5 | 205 | 64 | 4472 | 3218 | 11685 | 12000 | 6768 | 12150 | 12000 | 0 | 12000 | 0 | 1.550 | 4.000 | 4.050 | 100.000 |
| light | 5 | 205 | 128 | 4472 | 3218 | 11685 | 12000 | 6768 | 12150 | 12000 | 0 | 12000 | 0 | 1.550 | 4.000 | 4.050 | 100.000 |
| light | 5 | 205 | 256 | 4472 | 3218 | 11685 | 12000 | 6768 | 12150 | 12000 | 0 | 12000 | 0 | 1.550 | 4.000 | 4.050 | 100.000 |
| light | 10 | 410 | 0 | 12691 | 6158 | 22649 | 12000 | 0 | 18918 | 12000 | 0 | 12000 | 0 | 1.550 | 4.000 | 4.050 | 100.000 |
| light | 10 | 410 | 64 | 12691 | 6158 | 22649 | 12000 | 0 | 18918 | 12000 | 0 | 12000 | 0 | 1.550 | 4.000 | 4.050 | 100.000 |
| light | 10 | 410 | 128 | 12691 | 6158 | 22649 | 12000 | 9767 | 17601 | 12000 | 0 | 12000 | 0 | 2.150 | 5.550 | 5.500 | 100.000 |
| light | 10 | 410 | 256 | 12691 | 6158 | 22649 | 12000 | 9767 | 17601 | 12000 | 0 | 12000 | 0 | 2.150 | 5.550 | 5.500 | 100.000 |
| light | 20 | 819 | 0 | 38124 | 8929 | 49457 | 12000 | 0 | 38124 | 12000 | 0 | 12000 | 0 | 2.900 | 7.400 | 7.450 | 100.000 |
| light | 20 | 819 | 64 | 38124 | 8929 | 49457 | 12000 | 0 | 38124 | 12000 | 0 | 12000 | 0 | 2.900 | 7.400 | 7.450 | 100.000 |
| light | 20 | 819 | 128 | 38124 | 8929 | 49457 | 12000 | 0 | 38124 | 12000 | 0 | 12000 | 0 | 2.900 | 7.400 | 7.450 | 100.000 |
| light | 20 | 819 | 256 | 38124 | 8929 | 49457 | 12000 | 17842 | 32747 | 12000 | 0 | 12000 | 0 | 3.850 | 9.800 | 9.750 | 100.000 |
| light | 25 | 1024 | 0 | 38124 | 8929 | 49457 | 12000 | 0 | 38124 | 12000 | 0 | 12000 | 0 | 2.900 | 7.400 | 7.450 | 100.000 |
| light | 25 | 1024 | 64 | 38124 | 8929 | 49457 | 12000 | 17842 | 32747 | 12000 | 0 | 12000 | 0 | 3.850 | 9.800 | 9.750 | 100.000 |
| light | 25 | 1024 | 128 | 38124 | 8929 | 49457 | 12000 | 17842 | 32747 | 12000 | 0 | 12000 | 0 | 3.850 | 9.800 | 9.750 | 100.000 |
| light | 25 | 1024 | 256 | 38124 | 8929 | 49457 | 12000 | 17842 | 32747 | 12000 | 0 | 12000 | 0 | 3.850 | 9.800 | 9.750 | 100.000 |
| medium | 0 | 0 | 0 | 0 | 0 | 0 | 12000 | 0 | 40080 | 12000 | 0 | 12000 | 0 | 3.100 | 7.650 | 7.600 | — |
| medium | 0 | 0 | 64 | 0 | 0 | 0 | 12000 | 16790 | 31754 | 12000 | 0 | 12000 | 0 | 3.850 | 9.000 | 9.100 | — |
| medium | 0 | 0 | 128 | 0 | 0 | 0 | 12000 | 16790 | 31754 | 12000 | 0 | 12000 | 0 | 3.850 | 9.000 | 9.100 | — |
| medium | 0 | 0 | 256 | 0 | 0 | 0 | 12000 | 16790 | 31754 | 12000 | 0 | 12000 | 0 | 3.850 | 9.000 | 9.100 | — |
| medium | 5 | 205 | 0 | 16790 | 4912 | 23872 | 12000 | 0 | 48544 | 12000 | 0 | 12000 | 0 | 3.850 | 9.000 | 9.100 | 100.000 |
| medium | 5 | 205 | 64 | 16790 | 4912 | 23872 | 12000 | 20408 | 39444 | 12000 | 0 | 12000 | 0 | 4.750 | 10.950 | 10.950 | 100.000 |
| medium | 5 | 205 | 128 | 16790 | 4912 | 23872 | 12000 | 20408 | 39444 | 12000 | 0 | 12000 | 0 | 4.750 | 10.950 | 10.950 | 100.000 |
| medium | 5 | 205 | 256 | 16790 | 4912 | 23872 | 12000 | 20408 | 39444 | 12000 | 0 | 12000 | 0 | 4.750 | 10.950 | 10.950 | 100.000 |
| medium | 10 | 410 | 0 | 40056 | 7638 | 49818 | 12000 | 0 | 59852 | 12000 | 0 | 12000 | 0 | 4.750 | 10.950 | 10.950 | 100.000 |
| medium | 10 | 410 | 64 | 40056 | 7638 | 49818 | 12000 | 0 | 59852 | 12000 | 0 | 12000 | 0 | 4.750 | 10.950 | 10.950 | 100.000 |
| medium | 10 | 410 | 128 | 40056 | 7638 | 49818 | 12000 | 25001 | 47276 | 12000 | 0 | 12000 | 0 | 5.800 | 13.200 | 13.200 | 100.000 |
| medium | 10 | 410 | 256 | 40056 | 7638 | 49818 | 12000 | 25001 | 47276 | 12000 | 0 | 12000 | 0 | 5.800 | 13.200 | 13.200 | 100.000 |
| medium | 20 | 819 | 0 | 88291 | 9912 | 99553 | 12000 | 0 | 88291 | 12000 | 0 | 12000 | 0 | 7.250 | 15.950 | 15.950 | 100.000 |
| medium | 20 | 819 | 64 | 88291 | 9912 | 99553 | 12000 | 0 | 88291 | 12000 | 0 | 12000 | 0 | 7.250 | 15.950 | 15.950 | 100.000 |
| medium | 20 | 819 | 128 | 88291 | 9912 | 99553 | 12000 | 0 | 88291 | 12000 | 0 | 12000 | 0 | 7.250 | 15.950 | 15.950 | 100.000 |
| medium | 20 | 819 | 256 | 88291 | 9912 | 99553 | 12000 | 36795 | 69917 | 12000 | 36 | 12000 | 39 | 8.550 | 19.150 | 19.050 | 100.000 |
| medium | 25 | 1024 | 0 | 88291 | 9912 | 99553 | 12000 | 0 | 88291 | 12000 | 0 | 12000 | 0 | 7.250 | 15.950 | 15.950 | 100.000 |
| medium | 25 | 1024 | 64 | 88291 | 9912 | 99553 | 12000 | 36795 | 69917 | 12000 | 36 | 12000 | 39 | 8.550 | 19.150 | 19.050 | 100.000 |
| medium | 25 | 1024 | 128 | 88291 | 9912 | 99553 | 12000 | 36795 | 69917 | 12000 | 36 | 12000 | 39 | 8.550 | 19.150 | 19.050 | 100.000 |
| medium | 25 | 1024 | 256 | 88291 | 9912 | 99553 | 12000 | 36795 | 69917 | 12000 | 36 | 12000 | 39 | 8.550 | 19.150 | 19.050 | 100.000 |
| tight | 0 | 0 | 0 | 0 | 0 | 0 | 12000 | 0 | 118347 | 12000 | 142 | 12000 | 146 | 9.700 | 20.750 | 20.750 | — |
| tight | 0 | 0 | 64 | 0 | 0 | 0 | 12000 | 45017 | 87703 | 12000 | 542 | 12000 | 553 | 10.800 | 23.100 | 23.200 | — |
| tight | 0 | 0 | 128 | 0 | 0 | 0 | 12000 | 45017 | 87703 | 12000 | 542 | 12000 | 553 | 10.800 | 23.100 | 23.200 | — |
| tight | 0 | 0 | 256 | 0 | 0 | 0 | 12000 | 45017 | 87703 | 12000 | 542 | 12000 | 553 | 10.800 | 23.100 | 23.200 | — |
| tight | 5 | 205 | 0 | 45017 | 6123 | 51630 | 12000 | 0 | 132720 | 12000 | 542 | 12000 | 553 | 10.800 | 23.100 | 23.200 | 100.000 |
| tight | 5 | 205 | 64 | 45017 | 6123 | 51630 | 12000 | 50942 | 99818 | 11999 | 1330 | 11998 | 1349 | 12.400 | 26.300 | 26.150 | 100.000 |
| tight | 5 | 205 | 128 | 45017 | 6123 | 51630 | 12000 | 50942 | 99818 | 11999 | 1330 | 11998 | 1349 | 12.400 | 26.300 | 26.150 | 100.000 |
| tight | 5 | 205 | 256 | 45017 | 6123 | 51630 | 12000 | 50942 | 99818 | 11999 | 1330 | 11998 | 1349 | 12.400 | 26.300 | 26.150 | 100.000 |
| tight | 10 | 410 | 0 | 100832 | 8909 | 110249 | 12000 | 0 | 150760 | 11999 | 1330 | 11998 | 1349 | 12.400 | 26.300 | 26.150 | 100.000 |
| tight | 10 | 410 | 64 | 100832 | 8909 | 110249 | 12000 | 0 | 150760 | 11999 | 1330 | 11998 | 1349 | 12.400 | 26.300 | 26.150 | 100.000 |
| tight | 10 | 410 | 128 | 100832 | 8909 | 110249 | 12000 | 58213 | 113681 | 11928 | 2396 | 11935 | 2344 | 14.100 | 29.600 | 29.650 | 100.000 |
| tight | 10 | 410 | 256 | 100832 | 8909 | 110249 | 12000 | 58213 | 113681 | 11928 | 2396 | 11935 | 2344 | 14.100 | 29.600 | 29.650 | 100.000 |
| tight | 20 | 819 | 0 | 197153 | 10683 | 208054 | 12000 | 0 | 197153 | 11519 | 3441 | 11538 | 3431 | 16.100 | 33.750 | 33.650 | 100.000 |
| tight | 20 | 819 | 64 | 197153 | 10683 | 208054 | 12000 | 0 | 197153 | 11519 | 3441 | 11538 | 3431 | 16.100 | 33.750 | 33.650 | 100.000 |
| tight | 20 | 819 | 128 | 197153 | 10683 | 208054 | 12000 | 0 | 197153 | 11519 | 3441 | 11538 | 3431 | 16.100 | 33.750 | 33.650 | 100.000 |
| tight | 20 | 819 | 256 | 197153 | 10683 | 208054 | 11770 | 76646 | 148067 | 10778 | 4314 | 10783 | 4370 | 18.000 | 37.600 | 37.700 | 100.000 |
| tight | 25 | 1024 | 0 | 197153 | 10683 | 208054 | 12000 | 0 | 197153 | 11519 | 3441 | 11538 | 3431 | 16.100 | 33.750 | 33.650 | 100.000 |
| tight | 25 | 1024 | 64 | 197153 | 10683 | 208054 | 11770 | 76646 | 148067 | 10778 | 4314 | 10783 | 4370 | 18.000 | 37.600 | 37.700 | 100.000 |
| tight | 25 | 1024 | 128 | 197153 | 10683 | 208054 | 11770 | 76646 | 148067 | 10778 | 4314 | 10783 | 4370 | 18.000 | 37.600 | 37.700 | 100.000 |
| tight | 25 | 1024 | 256 | 197153 | 10683 | 208054 | 11770 | 76646 | 148067 | 10778 | 4314 | 10783 | 4370 | 18.000 | 37.600 | 37.700 | 100.000 |

## Boundary

- Synthetic, deterministic, fixed-clock local simulation. There is no cluster,
  no GPU, no real telemetry, and no upstream scheduler run; no production,
  fleet, or real-OOM claim is made.
- The measured channel is noiseless and treated as true free memory; the gap
  is a synthetic persistent hidden occupancy on every card. Telemetry noise,
  stale samples, correlated gaps, and gap release/recovery are outside this
  experiment (noise is covered separately by `telemetry-noise.md`).
- Declared-only startup failures are modeled admission attempts blocked by the
  simulator's measured startup check, not container crashes or real OOM kills.
  Unique failed pods are counted per seed and summed over seeds.
- Per-cell counts are sums over 20 fixed seeds; wait p50/p95 are means of
  per-seed placement waits, not completion time or JCT, and each cell has 20
  contributing seeds. `gate_scored` has no packing weight here; packing is not
  an arm in this sweep.
- The 25% gap point is included as an extension; its declared-only counts
  coincide with 20% because of the 256 MiB pod grid, while margin-band rejects
  can differ. No cell is dropped, and H5/H6 negative results and all cost cells
  remain in the table.
- The experiment does not set a production margin, does not compare upstream
  schedulers, and does not prove real-hardware behavior. Thresholds were frozen
  in the pre-registration before the recorded run and were not changed after
  seeing data.

## Reproduce

```bash
go run ./experiments/gap-sweep -out experiments/gap-sweep/data/gap-sweep.csv
go run ./experiments/gap-sweep -out experiments/gap-sweep/data/gap-sweep-repeat.csv
sha256sum experiments/gap-sweep/data/gap-sweep.csv experiments/gap-sweep/data/gap-sweep-repeat.csv
go test ./experiments/gap-sweep -run 'TestFrozenCriteria|TestRepeatArtifactMatchesFrozen' -v
```

Expected: 60 data rows, matching SHA-256
`b52f9026bd3235b138193d4f4cf786dc15984d099e3acd9906d18e5620d1f7ac` for both
runs, and both pinned tests PASS.
