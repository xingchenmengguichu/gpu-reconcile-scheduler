# Gate and scoring sensitivity

> Status: recorded ｜ frozen: 2026-12-21 ｜ data: two runs recorded 2026-12-21.
>
> This file fixes the question, inputs, grids, metrics, seeds, baselines,
> hypotheses, and thresholds before the first run. The runner, recorded CSV and
> repeat files, evidence page, and pinned test are in this repository. If a
> criterion changes after data exists, the change is a new pre-registration with
> its own commit; the old result is reported under the old criterion.

## Question

Two parameter ablations that the current evidence does not cover:

- **Staleness and declared freshness.** How do `MaxAgeMillis`, sample age, the
  declared-minus-measured gap, gate margin, and noise change the decision of
  `reconcile.Gate.Check`? The opt-in `DeclaredMaxAgeMillis` path is included as
  a separately labelled block.
- **Scoring weights.** How do interference, gap, and packing weights change
  the deterministic replay trace on starts, startup safety, completion,
  deadline misses, and peak occupancy?

Both parts are synthetic or local simulator measurements; neither is real
telemetry, a GPU measurement, or a cluster result.

## Part A: staleness and declared freshness

### Fixed inputs and formulas

| Input | Value |
|---|---|
| Card memory and slices | 4,096 MiB, 8 slices; one-slice pod |
| True free memory | Uniform integer in [0, 4096] MiB |
| Pod memory | Uniform integer in [256, 4096] MiB |
| Noise | Independent zero-mean Gaussian with σ in {0, 64} MiB; `measured = clamp(round(true_free + noise), 0, 4096)` |
| Gap levels | 0, 5, 10, 20 percent of card memory (`gap_mib = floor(percent * 4096 / 100)` = 0, 204, 409, 819) |
| Declared free memory | `min(4096, measured + gap_mib)` (nominal gap clipped at card memory) |
| Gate margins | 0, 64, 128, 256 MiB |
| Decision clock `t` | 100,000 ms |
| Seeds | 1..20 (fixed) |
| Trials per seed per cell | 500; 20 seeds × 500 = 10,000 trials per cell |
| Runner path | `reconcile.Gate.Check` directly; no predicate reimplementation |

The noise draw, true free draw, and request draw reuse the
[telemetry-noise](../telemetry-noise/README.md) definitions so the two
experiments use the same synthetic scale. All cells for a given noise level
and seed reuse the same 500 base draws; this pairs cells across margin, gap,
threshold, and age case.

### Measured gate block

`check_mode=measured` sets `MaxAgeMillis` in {0, 1000, 5000, 10000, 30000},
`DeclaredMaxAgeMillis=0` (default off), and `DeclaredSampledAtMillis=0`.
`MaxAgeMillis=0` is the documented operator override that disables the age
check; future samples and `Card.Stale=true` are still rejected.

For threshold `A = max_age_millis`, the measured sample timestamp and stale
flag are:

| Age case | Measured timestamp | Stale flag |
|---|---|---|
| `fresh` | `t - A/2` when `A>0`, else `t - 500` | false |
| `boundary` | `t - A` when `A>0`, else `t` | false |
| `expired` | `t - A - 1` when `A>0`, else `t - 30001` | false |
| `future` | `t + 1` | false |
| `stale_flag` | `t - fresh_age` (same fresh timestamp) | true |

The off expired case uses 30,001 ms, one millisecond older than the largest
enabled threshold, so the off baseline admits a sample every enabled threshold
would reject. For every enabled threshold, the boundary timestamp is exactly
the threshold age and is accepted; the expired timestamp is one millisecond
past it and is rejected.

### Opt-in declared freshness block

`check_mode=declared_opt_in` is clearly opt-in: it sets
`DeclaredMaxAgeMillis` in {1000, 5000, 10000, 30000} and supplies
`DeclaredSampledAtMillis`. The measured channel is held fresh with
`MaxAgeMillis=10000` and measured timestamp `t - 500`. Declared and measured
timestamps are independent; neither is synthesized from the other.

| Declared age case | Declared timestamp |
|---|---|
| `fresh` | `t - A_D/2` |
| `boundary` | `t - A_D` |
| `expired` | `t - A_D - 1` |
| `future` | `t + 1` |
| `missing` | 0 |

### Grid

The grid is:

- measured block: 2 σ × 5 `MaxAgeMillis` × 5 measured age cases × 4 gap levels
  × 4 margins = 800 cells;
- declared opt-in block: 2 σ × 4 `DeclaredMaxAgeMillis` × 5 declared age cases
  × 4 gap levels × 4 margins = 640 cells;
- total: 1,440 cells × 10,000 trials = 14,400,000 gate decisions.

The row order is noise ascending, measured block first, `MaxAgeMillis`
ascending, the age-case order in the tables above, gap ascending, then margin
ascending, followed by the declared opt-in block in `DeclaredMaxAgeMillis`
ascending order with the same age/gap/margin order.

### Regions and metrics

For a trial with request `m_p`, true free memory `R*`, margin `μ`, and
`admit = Gate.Check(...).Admit`:

- **unsafe:** `R* < m_p`
- **margin band:** `m_p <= R* < m_p + μ`
- **safe:** `R* >= m_p + μ`

The CSV has one row per cell with these columns:

```text
check_mode,noise_sigma_mib,max_age_millis,declared_max_age_millis,
age_case,gap_percent,gap_mib,margin_mib,seeds,trials,
unsafe,margin_band,safe,
false_admit,margin_band_reject,margin_band_accept,
true_shortfall_reject,false_reject,
stale_trials,stale_accept,old_sample_accept,
stale_telemetry_rejects,declared_stale_rejects,measured_shortfall_rejects,
accepted,
false_admit_rate,margin_band_reject_rate,margin_band_accept_rate,
true_shortfall_reject_rate,false_reject_rate,stale_accept_rate,accept_rate
```

Definitions and denominators:

| Metric | Definition | Denominator |
|---|---|---|
| `false_admit` | admits in `unsafe` | `unsafe` |
| `margin_band_reject` | rejects in `margin band` (intentional margin cost) | `margin_band` |
| `margin_band_accept` | accepts in `margin band` (margin-violation accept) | `margin_band` |
| `true_shortfall_reject` | rejects in `unsafe` | `unsafe` |
| `false_reject` | rejects in `safe`; freshness rejections count here on stale rows | `safe` |
| `stale_trials` | trials where freshness rejection is required by the gate contract | none |
| `stale_accept` | admits in `stale_trials`; must be 0 | `stale_trials` |
| `old_sample_accept` | admits in measured `MaxAgeMillis=0` `expired` cells | none |
| `accepted` | total admits | `trials` |

`stale_trials` equals all trials when the row requires freshness rejection:
measured `future` and `stale_flag` always, measured `expired` when
`MaxAgeMillis>0`, and declared `expired`, `future`, or `missing`. Measured
`expired` with `MaxAgeMillis=0` is not stale by gate semantics because the age
check is disabled; its accepts are reported in `old_sample_accept`. Rates are
counts divided by their denominators, formatted to six decimals, and blank when
the denominator is zero. `stale_telemetry_rejects`, `declared_stale_rejects`,
and `measured_shortfall_rejects` count the gate reason strings.

### Baselines

- The **fresh measured gate** at the same σ, gap, and margin is the memory-fit
  baseline for both boundary and stale cases. Zero noise with fresh or boundary
  samples must reproduce the memory predicate exactly.
- `MaxAgeMillis=0` with the `expired` sample is the **off baseline**: it reports
  the stale accepts that disabling the age check permits.
- The default gate (`DeclaredMaxAgeMillis=0`) is the baseline for the opt-in
  declared block.

### Hypotheses and frozen criteria

**H1 (zero-noise sanity).** In every row with σ=0 and `age_case` `fresh` or
`boundary` in either block (288 rows), `false_admit=0`, `false_reject=0`,
`margin_band_reject=margin_band`, `true_shortfall_reject=unsafe`, and
`accepted=safe`. Supported only if all 288 rows hold.

**H2 (stale rejection).** In every row with `stale_trials>0`, all trials are
stale (`stale_trials=trials`), `stale_accept=0`, and `accepted=0`; the total
`stale_accept` over the grid is zero. Supported only if all rows hold.

**H3 (off age-check baseline).** In every measured `MaxAgeMillis=0`
`expired` cell (32 cells), `old_sample_accept=accepted>0` and `accepted` equals
the `fresh` cell at the same σ, gap, and margin. Supported only if all 32
cells hold; the result is reported as the risk of the explicit off override,
not as a gate defect.

**H4 (margin monotonicity).** For each of the 360 axes holding σ, mode,
thresholds, age case, and gap fixed, `accepted` is non-increasing over margins
0, 64, 128, 256. Supported only if there are zero violations.

**H5 (gap invariance).** For each of the 360 axes holding σ, mode, thresholds,
age case, and margin fixed, all 16 count columns are identical across gap
levels 0, 5, 10, and 20 percent. Supported only if there are zero mismatching
axes. This is the expected contract property that the measured gate does not
read the declared gap; the gap enters feasibility, scoring, and opt-in trust,
not `Gate.Check`.

**H6 (opt-in declared freshness).** In the 640 declared opt-in rows:

- the 256 `fresh`/`boundary` rows match the measured fresh row at
  `MaxAgeMillis=10000` on all 16 count columns, with
  `declared_stale_rejects=0` and `stale_accept=0`;
- the 384 `expired`/`future`/`missing` rows have `accepted=0`,
  `stale_trials=trials`, `stale_accept=0`, `declared_stale_rejects=trials`, and
  `measured_shortfall_rejects=0`.

Supported only if all 640 rows hold.

**H7 (determinism).** Two sequential runs produce byte-identical CSV files for
both parts, including the checked-in repeat files; the SHA-256 digests are
pinned in `main_test.go`.

### Validity checks

- **V0.** Each staleness CSV has 1,440 data rows and every cell has 20 seeds
  and 10,000 trials.
- **V1.** For every row: `unsafe + margin_band + safe = trials`;
  `false_admit + true_shortfall_reject = unsafe`;
  `margin_band_reject + margin_band_accept = margin_band`;
  `accepted = false_admit + margin_band_accept + safe - false_reject`;
  the three reason counts sum to `trials - accepted`.
- **V2.** `stale_trials` is 0 or `trials`; `stale_accept <= stale_trials`;
  rates match `formatRate(count, denominator)` exactly, including blank rates
  for zero denominators.
- **V3.** Every `boundary` cell matches its `fresh` counterpart on all count
  columns at every threshold, including equality at `age = A`.
- **V4.** The runner calls `reconcile.Gate.Check`; it does not reimplement the
  predicate, and it generates the declared timestamp independently of the
  measured timestamp.
- **V5.** The repeat CSV is byte-identical to the base CSV.

## Part B: scoring weight sensitivity

### Fixed trace workload

The replay uses the same three load definitions as
[comparison-matrix](../comparison-matrix/README.md):

| Load | Cards | Pods | Hidden hold (MiB) |
|---|---:|---:|---:|
| `light` | 80 | 500 | 256 |
| `medium` | 40 | 1,000 | 512 |
| `tight` | 20 | 1,000 | 512 |

Common fixed inputs: 8 cards per node, 4,096 MiB per card, 8 slices per card,
one-slice pods, pod sizes {256, 512, 1024} MiB, tenant plan 5:3:2
(`a,a,a,a,a,b,b,b,c,c`), sensitive every 10 pods, 60 ticks, arrivals in the
first 20 ticks, hidden hold for the first 10 ticks, stale window 20 ticks,
gate margin 128 MiB, deadline at arrival + 30 ticks, and seeds 1..20. Every run
calls `replay.RunPath("scored", config, weights)`; weights only rank cards that
pass the gate and feasibility.

### Weight grid

| Weight set | Interference | Gap | Packing | Role |
|---|---:|---:|---:|---|
| `base` | 1 | 1 | 0 | Primary baseline; matches comparison-matrix `gate_scored` |
| `interference_only` | 1 | 0 | 0 | Single-signal control; gap removed at packing 0 |
| `gap_only` | 0 | 1 | 0 | Gap alone; all cards tie on the uniform-gap trace |
| `packing_only` | 0 | 0 | 1 | Packing alone |
| `balanced` | 1 | 1 | 0.5 | Matches comparison-matrix `gate_scored_packing` |
| `interference_heavy` | 2 | 1 | 0.5 | Heavier interference at packing 0.5 |
| `gap_zero` | 1 | 0 | 0.5 | Gap weight 0 at packing 0.5 |
| `gap_two` | 1 | 2 | 0.5 | Gap weight 2 at packing 0.5 |
| `packing_heavy` | 1 | 1 | 2 | Heavier packing |

Grid: 3 loads × 20 seeds × 9 weight sets = 540 runs.

### Metrics and formulas

Each row is one load, seed, and weight set:

```text
load,seed,weight_set,interference_weight,gap_weight,packing_weight,
started,startup_failures,completed,deadline_misses,
jct_p50_ticks,jct_p95_ticks,slice_fill_peak_pct,mem_fill_peak_pct,
cards_used_peak,pods_per_card_peak
```

The fields come from `replay.PathResult`:

- `started`: pods bound in the trace.
- `startup_failures`: declared-fit binds rejected by the measured startup
  check; the scored path has none because it gates before binding.
- `completed`: pods that finish within the horizon.
- `deadline_misses`: deadline-bearing pods that finish after their deadline or
  never finish.
- `jct_p50_ticks` / `jct_p95_ticks`: completion time minus arrival for
  completed pods using `pkg/replay` floor-index quantiles
  `sorted[floor((n-1)q)]`.
- `slice_fill_peak_pct` / `mem_fill_peak_pct`: peak fleet-wide used-slice and
  used-memory shares across end-of-tick samples.
- `cards_used_peak` / `pods_per_card_peak`: peak occupied cards and peak active
  pods per occupied card, reported as card-distribution proxies. `PathResult`
  does not expose per-card chosen counts or score spread, and this experiment
  does not claim them.

Means are computed over the 20 seeds for each load and weight set from the
six-decimal CSV values. Paired direction compares each weight set with `base`
on the same load and seed for `deadline_misses` (lower is better): `better` if
the arm has fewer misses, `ties` if equal, `worse` if more.

### Baselines

- `base` (1,1,0) is the primary baseline for all weight comparisons and is the
  same policy as comparison-matrix `gate_scored`.
- `balanced` (1,1,0.5) is the same policy as comparison-matrix
  `gate_scored_packing` and is the reference for the gap-weight triple
  `gap_zero`/`balanced`/`gap_two`.
- `interference_only` (1,0,0) is the zero-gap control at packing 0.
- The scored path applies the gate and feasibility before any score; a weight
  never overrides a hard constraint.

### Hypotheses and frozen criteria

**H8 (gate safety under weight changes).** Every row has
`startup_failures=0`. Supported only if all 540 rows are zero.

**H9 (full completion).** Every row has
`started = completed = pods` (500 for `light`, 1,000 for `medium` and
`tight`). Supported only if all 540 rows hold.

**H10 (weight observability).** At least one non-base weight set differs from
`base` on at least one load/seed in at least one of `deadline_misses`,
`jct_p50_ticks`, `jct_p95_ticks`, `slice_fill_peak_pct`, `mem_fill_peak_pct`,
`cards_used_peak`, or `pods_per_card_peak`. The exact changed-row count and
changed weight sets are reported; if no difference exists, weights are reported
as inert on this trace (negative result).

**H11 (gap-weight invariance on the replay trace).** The replay profile keeps
`declared_free - measured_free` uniform across cards at every tick: all cards
start with the same hidden hold, binds subtract both views equally, and the
hold release zeroes the gap on every card. The gap term therefore adds the
same constant to every card's score and cannot change the ranking. Criterion:
(a) `gap_zero`, `balanced`, and `gap_two` produce identical metric columns on
every load/seed; (b) `base` and `interference_only` produce identical metric
columns on every load/seed. Supported only if both have zero mismatches; a
mismatch is reported as a failed hypothesis.

H7 (determinism) applies to both parts.

### Validity checks

- **V0.** The weight CSV has 540 data rows (3 loads × 20 seeds × 9 weight sets),
  each with the exact weights in the table above and one row per load/seed/weight.
- **V1.** `base` and `balanced` reproduce comparison-matrix `gate_scored` and
  `gate_scored_packing` means for `medium` and `tight` within the 0.002 raw-CSV
  rounding tolerance (deadline misses 64.55 and 65.05 on `tight`; peak slice
  83.23/82.77 on `medium` and 85.91/86.38 on `tight`).
- **V2.** The runner calls `replay.RunPath("scored", ...)`; it does not
  reimplement the replay loop or scoring.
- **V3.** All means and paired directions in the evidence page are recomputed
  from the CSV; no summary CSV replaces the raw rows.
- **V4.** The repeat weight CSV is byte-identical to the base weight CSV.

## Reporting rules

- Report all 1,440 staleness cells and all 540 weight rows in the CSVs; the
  evidence page may show summary tables and pinned cells but does not replace
  the raw files.
- Report every hypothesis as supported or not supported. **Negative results are
  first-class:** a failed criterion gets the same space, explanation, and
  boundary as a supported one. Do not tune a threshold after seeing data and
  call it the same experiment; a changed criterion is a new pre-registration.
- Report unfavourable or inconvenient cells explicitly (for example, off
  expired accepts, margin-band rejections, gap invariance, flat weight cells).
- Do not add `scenario=` lines; the evidence page uses tables.
- State that both parts are synthetic or local simulator experiments, not real
  telemetry, GPU, fleet, or upstream measurements.
- The evidence page has Claim, Setup, Baseline, Result, Boundary, Reproduce and
  is not added to shared indexes here.

## Reproduce

```bash
go run ./experiments/gate-sensitivity \
  -out experiments/gate-sensitivity/data/gate-sensitivity.csv \
  -weight-out experiments/gate-sensitivity/data/weight-sensitivity.csv
go run ./experiments/gate-sensitivity \
  -out experiments/gate-sensitivity/data/gate-sensitivity-repeat.csv \
  -weight-out experiments/gate-sensitivity/data/weight-sensitivity-repeat.csv
sha256sum experiments/gate-sensitivity/data/gate-sensitivity.csv \
  experiments/gate-sensitivity/data/gate-sensitivity-repeat.csv \
  experiments/gate-sensitivity/data/weight-sensitivity.csv \
  experiments/gate-sensitivity/data/weight-sensitivity-repeat.csv
go test ./experiments/gate-sensitivity -run 'TestFrozenCriteria|TestRepeatArtifactsMatch' -v
```

Run the two passes sequentially with no other CPU-heavy work. Expected: 1,440
staleness rows, 540 weight rows, matching SHA-256 pairs, and both tests PASS.

## Boundary

- Synthetic decision-level gate samples; no real telemetry noise distribution,
  DCGM/Prometheus source, GPU, or cluster. The gap factor changes the declared
  value but not `Gate.Check`; gap effects live in feasibility, scoring, and
  opt-in trust and are not measured as admission outcomes here.
- The staleness sweep uses relative age cases around each threshold; it does
  not sweep correlated/time-series noise or the opt-in sequential gate.
- `MaxAgeMillis=0` is the explicit off override. Its expired accepts are
  reported as a baseline risk, not treated as a gate failure.
- Opt-in declared freshness is an additional check, not the default path; the
  opt-in `pkg/trust` cross-channel library is not exercised.
- The weight sweep uses a local deterministic replay, not a fleet or an
  upstream scheduler. The replay exposes aggregate metrics, not per-card chosen
  distributions or score spread. Gap weight is invariant on this profile
  because the gap is uniform across cards; a workload with per-card gaps could
  behave differently.
- No production margin, weight, or threshold is selected from these tables.
