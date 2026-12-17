# Telemetry noise: margin trade-off

## Claim

On the fixed reconciliation gate, independent Gaussian telemetry noise at
σ=64 MiB with margin 128 MiB stays below the pre-registered error bounds:
false-admit rate 0.021% (22 of 106,398 unsafe draws) and false-reject rate
1.382% (1,208 of 87,439 safe draws). The margin monotonically removes accepts;
stale samples are always rejected. The margin-band accept rate is the visible
cost (18.59% at σ=64, margin 128).

## Setup

The experiment is pre-registered in
`experiments/telemetry-noise/README.md`.
It is a decision-level synthetic experiment, not a fleet or GPU measurement.

- 4,096 MiB card, 8 slices; one-slice pod; true free memory uniform in
  [0, 4096] MiB; request uniform in [256, 4096] MiB.
- Independent zero-mean Gaussian noise with σ ∈ {0, 16, 32, 64, 128} MiB,
  added to true free memory and clamped to [0, 4096].
- Margin μ ∈ {0, 64, 128, 256, 512} MiB; age cases `fresh`, `expired` (age
  10,001 ms), `flagged`.
- 20 seeds × 10,000 trials per cell; 75 cells; 15,000,000 decisions total.
- Regions: unsafe `true < request`; margin band `request <= true < request+μ`;
  safe `true >= request+μ`. A stale/margin-band accept or unsafe admit is
  reported separately.

## Baseline

The baseline is the fixed gate at margin 0 with zero noise: it accepts exactly
the safe draws (0 false admits, 0 false rejects). At margin 0 and σ=64 MiB the
gate has 1.145% false admits and 1.286% false rejects; the margin trades false
admits for margin-band accepts.

## Result

H1 (zero-noise sanity): **supported** — zero false admits, false rejects, and
margin-violation accepts at every margin.

H2 (margin monotonicity): **supported** — 0 trial-by-trial violations across
the grid; the persisted `h2_violations` column is zero in every cell and in
total, and accepted counts are non-increasing with margin in every cell.

H3 (noise trade-off at fresh, σ=64, margin=128): **supported** — false-admit
22/106,398 = 0.021% (bound 1%); false-reject 1,208/87,439 = 1.382% (bound 5%).
Margin-band accepts are 1,146/6,163 = 18.59% and have no threshold.

H4 (stale rejection): **supported** — zero accepts in every expired/flagged
cell.

H5 (determinism): **supported** — both passes and the checked-in repeat file
produced the same SHA-256:
`3d95ce62071f526b7d746c46b4716900b22d80664e3e0b003d00a9409e8e98ca`.

Fresh samples, margin 128 MiB:

| σ (MiB) | False admits / unsafe | False rejects / safe | Margin-band accepts | Accepted |
|---:|---|---|---|---:|
| 0 | 0 / 106,134 | 0 / 93,866 | 0% | 93,866 |
| 16 | 0 / 106,112 | 318 / 87,664 (0.363%) | 307 / 6,224 (4.93%) | 87,653 |
| 32 | 0 / 106,411 | 582 / 87,486 (0.665%) | 664 / 6,103 (10.88%) | 87,568 |
| 64 | 22 / 106,398 (0.021%) | 1,208 / 87,439 (1.382%) | 1,146 / 6,163 (18.59%) | 87,399 |
| 128 | 479 / 106,231 (0.451%) | 2,359 / 87,583 (2.693%) | 1,961 / 6,186 (31.70%) | 87,664 |

At σ=64 MiB, moving the margin from 0 to 512 changes false-admit rate from
1.145% to 0% and false-reject rate from 1.286% to 1.603%; the full 75-cell
table is in `experiments/telemetry-noise/data/telemetry-noise.csv`.

## Boundary

- Decision-level synthetic experiment; no arrivals, completions, leases, or
  cluster; no real GPU or DCGM noise distribution.
- Noise is independent Gaussian and clipped; correlated/time-series noise and
  the archived CUSUM sequential gate are not tested here.
- Declared memory is held fixed to isolate the gate; cross-channel trust is a
  separate package and not part of this result.
- The test region definition treats the margin band as intentional rejection;
  a different definition changes the false-reject denominator.
- No production false-OOM rate or upstream comparison is claimed.

## Reproduce

```bash
go run ./experiments/telemetry-noise -run 1 -out experiments/telemetry-noise/data/telemetry-noise.csv
go run ./experiments/telemetry-noise -run 2 -out experiments/telemetry-noise/data/telemetry-noise-repeat.csv
sha256sum experiments/telemetry-noise/data/telemetry-noise.csv experiments/telemetry-noise/data/telemetry-noise-repeat.csv
go test ./experiments/telemetry-noise -run TestFrozenCriteria -v
```

Expected: 75 rows, `h2_violations=0`, matching SHA-256, and `TestFrozenCriteria`
PASS.
