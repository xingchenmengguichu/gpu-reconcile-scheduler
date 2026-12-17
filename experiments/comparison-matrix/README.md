# Comparison matrix: declared, gate, and scored paths

> Status: recorded ｜ frozen: 2026-12-15 ｜ data: two runs recorded 2026-12-17.
>
> This file fixes the question, load grid, arms, metrics, hypotheses, and
> thresholds before the first run. The runner, recorded CSV/repeat files,
> evidence page, and pinned test are in this repository. If a criterion changes
> after data exists, the change is a new pre-registration with its own commit;
> the old result is reported under the old criterion.

## Question

On the same multi-tenant trace and seeds, how do the declared-only path, the
gate path, the gate plus scoring path, and the gate plus scoring and packing
path compare on startup safety, completion, deadline misses, JCT, fill, and
fairness?

This is a simulator comparison of reimplemented policies. It is not a
same-workload comparison against HAMi, Volcano, Kueue, or KAI.

## Fixed inputs

| Input | Value |
|---|---|
| Card memory | 4,096 MiB |
| Card slices | 8 |
| Cards per node | 8 |
| Pod slices | 1 |
| Pod sizes | 256, 512, 1,024 MiB |
| Tenants | 5:3:2 plan over ten entries |
| Sensitive every | 10 pods |
| Ticks | 60 |
| Arrival ticks | 20 |
| Hidden hold ticks | 10 |
| Stale window ticks | 20 |
| Gate margin | 128 MiB |
| Deadline | arrival tick + 30 ticks |
| Seeds | 1..20 (fixed) |
| Seed 0 | The published default trace; not part of this matrix |

## Grid and arms

| Load | Cards | Pods | Hidden hold (MiB) |
|---|---:|---:|---:|
| `light` | 80 | 500 | 256 |
| `medium` | 40 | 1,000 | 512 |
| `tight` | 20 | 1,000 | 512 |

Arms:

| Arm | Policy |
|---|---|
| `declared` | Bind on declared fit; record a startup failure when the measured card is short |
| `gate` | Reconciliation gate and feasibility, then first feasible card |
| `gate_scored` | Gate, feasibility, and the interference/gap score with packing weight 0 |
| `gate_scored_packing` | Gate, feasibility, and the interference/gap/packing score (packing weight 0.5) |

Every arm runs on the same load, seed, pod set, and card set. Seeds 1..20 vary
pod sizes and durations with a fixed PRNG; arrivals stay sorted. There are
3 loads × 20 seeds × 4 arms = 240 runs.

## Metrics

Raw CSV columns, one row per run:

```text
load, seed, arm, started, startup_failures, completed, deadline_misses,
jct_p50_ticks, jct_p95_ticks, slice_fill_peak_pct, mem_fill_peak_pct,
stale_pp, cumulative_pp
```

- `started`: pods bound within the window.
- `startup_failures`: declared-fit binds rejected by the measured startup check.
- `completed`: pods that finished within the window.
- `deadline_misses`: deadline-bearing pods that finished after their deadline or
  never finished.
- `jct_p50_ticks` / `jct_p95_ticks`: completion time minus arrival for
  completed pods, using `pkg/replay`'s floor-index quantile
  `sorted[floor((n-1)q)]` (see [experiment methodology](../../docs/architecture/experiment-methodology.md)).
- `slice_fill_peak_pct` / `mem_fill_peak_pct`: peak fleet-wide occupancy.
- `stale_pp` / `cumulative_pp`: fairness deviation of the stale-window and
  cumulative views in percentage points, computed from per-tick active tenant
  memory occupancy (MiB). The target shares are the arrival-count shares of the
  fixed 5:3:2 tenant plan, not memory-demand shares. A blank `stale_pp` means
  the final window had no active pods and the share is undefined, not zero.

Summary CSV columns, one row per load, arm, metric:

```text
load, arm, metric, mean, ci_low, ci_high, direction, paired_vs_declared
```

`ci_low`/`ci_high` are a 95% percentile bootstrap over the 20 seeds (10,000
resamples, deterministic RNG). `paired_vs_declared` is `better/ties/worse`
against the declared arm on the same seed for directional metrics and `-`
otherwise. `direction` is `higher_is_better` for started/completed,
`lower_is_better` for startup_failures/deadline_misses, and `-` otherwise.

## Hypotheses and frozen criteria

**H1 (gate safety).** The `gate`, `gate_scored`, and `gate_scored_packing` arms
have zero startup failures in every load and seed. The declared arm has at least
one startup failure in `medium` and `tight`. Supported only if both hold.

**H2 (completion not worse).** For each load and each of the three gate arms,
the mean `completed` count is at least the declared arm's mean. Paired
`better/ties/worse` counts are reported. Supported only if all nine
load-arm comparisons meet the condition.

**H3 (determinism).** Two runs of the raw CSV and the summary CSV are
byte-identical (equal SHA-256), including the checked-in repeat files.

**H4 (exploratory, no threshold).** The difference between `gate_scored` and
`gate_scored_packing` is reported for all metrics. No directional threshold is
pre-registered; a negative or flat difference is reported as-is.

## Validity checks

- **V0.** Raw CSV has 240 data rows (3 loads × 20 seeds × 4 arms).
- **V1.** Every seed in a load-arm cell has one row; no duplicate or missing
  seed.
- **V2.** Seed 0 still reproduces the published default trace; the matrix uses
  seeds 1..20 and does not alter the demo pins.
- **V3.** The runner calls `replay.RunPath`; it does not reimplement the
  policies.
- **V4.** The two deterministic CSVs have equal SHA-256; the summary bootstrap
  uses a fixed per-cell RNG seed.

## Reporting rules

- Report every load, arm, and seed cell in the raw CSV; the summary table does
  not replace the raw file.
- Report all hypotheses, including H1/H2 failures and the exploratory H4.
- State that the result is synthetic and policy-level, not an upstream win or a
  production throughput claim.
- Do not add `scenario=` lines; the evidence page uses tables.
- The evidence page follows Claim, Setup, Baseline, Result, Boundary, Reproduce
  and is linked from `evidence/README.md` and `test/provenance`.

## Reproduce

The runner and recorded data files are in this repository.

```bash
go run ./experiments/comparison-matrix \
  -out experiments/comparison-matrix/data/comparison-matrix.csv \
  -summary experiments/comparison-matrix/data/comparison-matrix-summary.csv
go run ./experiments/comparison-matrix \
  -out experiments/comparison-matrix/data/comparison-matrix-repeat.csv \
  -summary experiments/comparison-matrix/data/comparison-matrix-summary-repeat.csv
sha256sum experiments/comparison-matrix/data/comparison-matrix.csv \
  experiments/comparison-matrix/data/comparison-matrix-repeat.csv \
  experiments/comparison-matrix/data/comparison-matrix-summary.csv \
  experiments/comparison-matrix/data/comparison-matrix-summary-repeat.csv
go test ./experiments/comparison-matrix -run TestFrozenCriteria -v
```

Run the two passes sequentially with no other CPU-heavy work.

## Boundary

- Synthetic trace and reimplemented baselines; no HAMi/Volcano/Kueue/KAI run.
- One node model with cards grouped by `cards_per_node`; no network fabric.
- The trace has no idle-lease injection; idle occupancy is not a metric here.
- Startup failures are the simulator's declared-fit startup check, not a real
  OOM measurement.
