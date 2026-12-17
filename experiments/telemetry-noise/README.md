# Telemetry noise: false admits and false rejects

> Status: recorded ｜ frozen: 2026-12-15 ｜ data: two runs recorded 2026-12-17.
>
> This file fixes the question, inputs, grid, metrics, hypotheses, and
> thresholds before the first run. The runner, recorded CSV/repeat files,
> evidence page, and pinned test are in this repository. If a criterion changes
> after data exists, the change is a new pre-registration with its own commit;
> the old result is reported under the old criterion.

## Question

Under noisy or stale telemetry, how often does the fixed reconciliation gate
admit a card that is truly unsafe, reject a card that is truly safe, or accept
a card inside the margin band? The experiment measures the gate's decision
boundary; it does not measure a fleet failure rate or a real GPU.

This answers the false-reject/false-admit question in the
[design review](../../docs/architecture/design-review.md) open question 2 and
the model in [math-model.md](../../docs/architecture/math-model.md).

## Fixed inputs

| Input | Value |
|---|---|
| Card memory | 4,096 MiB |
| Card slices | 8 |
| Pod slices | 1 |
| True free memory \(R^\star\) | Uniform integer in [0, 4096] MiB |
| Pod memory \(m_p\) | Uniform integer in [256, 4096] MiB |
| Declared free memory | Fixed at 4,096 MiB (isolates the gate) |
| Sample age limit \(A\) | 10,000 ms |
| Decision clock \(t\) | 100,000 ms |
| Fresh sample timestamp | 99,500 ms (age 500 ms) |
| Expired sample timestamp | 89,999 ms (age 10,001 ms) |
| Flagged sample | Fresh timestamp with `Card.Stale = true` |
| Noise | Independent zero-mean Gaussian, clipped to [0, 4096] after adding to \(R^\star\) |
| Trials per seed | 10,000 |
| Seeds | 20 fixed seeds: 1..20 |
| Gate | `reconcile.Gate` with `Disabled=false` |

Measured free memory is \(\operatorname{clamp}_{[0,4096]}(\mathrm{round}(R^\star + e))\).

## Grid

- Noise standard deviation \(\sigma \in \{0, 16, 32, 64, 128\}\) MiB.
- Margin \(\mu \in \{0, 64, 128, 256, 512\}\) MiB.
- Age case: `fresh`, `expired`, `flagged`.
- 5 × 5 × 3 = 75 cells; 20 seeds × 10,000 trials per cell.

## Regions and metrics

For each trial with pod request \(m_p\), true free \(R^\star\), and margin
\(\mu\):

- **unsafe:** \(R^\star < m_p\). An admit is a **false admit**.
- **margin band:** \(m_p \le R^\star < m_p + \mu\). The margin intentionally
  rejects here; an admit is a **margin-violation accept**.
- **safe:** \(R^\star \ge m_p + \mu\). A reject is a **false reject**.

The CSV has one row per cell:

```text
sigma_mib, margin_mib, age_case, seeds, trials,
unsafe, margin_band, safe,
false_admit, false_reject, margin_violation_accept,
accepted, h2_violations, accept_rate
```

Counts are summed over all seeds and trials in the cell; the rate columns are
counts divided by the corresponding region size (empty when the region size is
zero). `h2_violations` is the per-cell count of trial-by-trial margin
monotonicity violations; H2 requires zero in every cell and in total. The
deterministic CSV and its repeat file are the artifacts; there is no wall-clock
metric in this experiment.

## Hypotheses and frozen criteria

**H1 (zero-noise sanity).** For `fresh` with \(\sigma = 0\), the gate has zero
false admits, zero false rejects, and zero margin-violation accepts in every
margin cell, in both runs.

**H2 (margin monotonicity).** For a fixed seed, age case, and noise sample, if
the gate admits at margin \(\mu_2\), it admits at every \(\mu_1 \le \mu_2\).
Check every trial in the grid; a single violation fails H2.

**H3 (noise trade-off).** For `fresh`, \(\sigma = 64\) MiB, and
\(\mu = 128\) MiB, the pooled false-admit rate is at most 1% and the pooled
false-reject rate is at most 5% in both runs. The margin-violation rate is
reported but has no threshold in this experiment. If either bound fails, H3 is
not supported and the curve is reported as a negative result.

**H4 (stale rejection).** For `expired` and `flagged`, the admit count is zero
in every cell and both runs (100% rejection).

**H5 (determinism).** Two runs produce byte-identical CSV files (equal
SHA-256), including the checked-in repeat file.

## Validity checks

- **V0.** Every cell has 20 seeds × 10,000 trials = 200,000 trials.
- **V1.** The three region counts sum to 200,000 for every cell.
- **V2.** The noise draw is independent of the request draw; the seed list is
  fixed before the run.
- **V3.** The runner calls `reconcile.Gate.Check`; it does not reimplement the
  predicate.
- **V4.** H2 is checked trial by trial, not only on cell aggregates.

## Reporting rules

- Report every cell, including cells where a bound fails.
- Report the two SHA-256 hashes of the deterministic CSV.
- Do not describe the result as a production false-OS rate or a real-GPU
  measurement. The experiment uses synthetic cards and independent noise.
- Do not treat the margin as a tuned optimum; it is a policy input.
- A negative H3 or H4 result is reported in the same result section.
- The evidence page uses Claim, Setup, Baseline, Result, Boundary, Reproduce and
  is added to `evidence/README.md` and `test/provenance`.

## Runner plan

`experiments/telemetry-noise/main.go` is a `package main` with:

- `-out` defaulting to `experiments/telemetry-noise/data/telemetry-noise.csv`;
- `-run` (1 or 2) for the repeat file;
- deterministic RNG seeded per cell/seed; no wall-clock sampling.

Run the two passes sequentially with no other CPU-heavy work.

## Reproduce

The runner and recorded data files are in this repository.

```bash
go run ./experiments/telemetry-noise -run 1 \
  -out experiments/telemetry-noise/data/telemetry-noise.csv
go run ./experiments/telemetry-noise -run 2 \
  -out experiments/telemetry-noise/data/telemetry-noise-repeat.csv
sha256sum experiments/telemetry-noise/data/telemetry-noise.csv \
  experiments/telemetry-noise/data/telemetry-noise-repeat.csv
go test ./experiments/telemetry-noise -run TestFrozenCriteria -v
```

Run the two passes sequentially with no other CPU-heavy work.

## Boundary

- Independent Gaussian noise only; correlated/time-series noise and a sequential
  CUSUM gate are separate work (the archive's sequential gate is a migration
  target).
- Decision-level experiment, not a trace with arrivals and completions.
- The declared channel is held fixed to isolate the gate; cross-channel trust
  is a separate mechanism.
- Synthetic cards, no real GPU, no cluster.
