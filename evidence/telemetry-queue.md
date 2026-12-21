# Telemetry freshness, noise, and adaptation queue experiment

> Status: recorded ｜ pre-registered 2026-12-21 ｜ data recorded 2026-12-21.
>
> Pre-registration: [README.md](../experiments/telemetry-queue/README.md).
> Frozen CSV: [telemetry-queue.csv](../experiments/telemetry-queue/data/telemetry-queue.csv)
> (SHA-256 `d58990deca35f2b88eeb8c3562d2806ab8caa23de1071c91620ff494f973049e`).
> Repeat CSV: [telemetry-queue-repeat.csv](../experiments/telemetry-queue/data/telemetry-queue-repeat.csv)
> (same SHA-256 and bytes).

## Claim

Across 1,440 deterministic 60-tick queueing runs (3 loads × 20 seeds × 2 noise
sigmas × 12 configurations), age-on arms have zero stale accepts and zero
future accepts in all 1,200 age-on rows, and zero unsafe admits in all 840 rows
whose effective minimum margin covers the pre-registered 32/256 MiB worst-case
error bound. Disabling the age check with `MaxAgeMillis=0` retains 3,967 expired
accepts (5,935 stale including 1,968 missing; zero future or flagged) in the
120 `gate_off_age` runs, while `declared_only` records 3,016 unsafe, 6,746
stale, and 1,966 future accepts. At sigma 64, `adaptive_margin` removes unsafe
admits relative to static margin 128 (0 vs 100 in 180 paired runs) but pays
more margin-band and false rejects; `wait_fresh` adds 26,530 waiting pod-ticks
(94,886 vs 68,356) and 11 deadline misses versus 0 for matched margin 256.
H1, H2, H3, and H5 are supported; H4 is not supported because no axis has the
pre-registered strict start loss, although start and unsafe counts are
non-increasing with margin in every axis.

## Setup

The grid, trace, formulas, policies, hypotheses, and criteria were frozen
before the recorded run in
[experiments/telemetry-queue/README.md](../experiments/telemetry-queue/README.md).
This is a local deterministic simulator, not a fleet, GPU, or upstream
scheduler measurement.

- Loads: `light` 10 cards / 120 pods, `medium` 7 cards / 160 pods, `tight`
  5 cards / 200 pods; 4,096 MiB and 8 slices per card; one-slice pods from
  {256, 512, 1,024} MiB; duration 2..8 ticks; arrivals over 20 ticks; deadline
  arrival + 30 ticks; horizon 60 ticks of 1,000 ms.
- Seeds: fixed 1..20. Noise sigma: 0 and 64 MiB; bias `sigma/2` (0 or 32 MiB);
  clipped unit Gaussian times sigma plus bias, then rounded and clamped.
- Ambient external occupancy: 0/32 MiB steps every 4 ticks, phase staggered by
  card and seed. Worst-case measurement error bound: 32 MiB at sigma 0 and
  256 MiB at sigma 64.
- Telemetry profiles: `fast_2000` (refresh 2 ticks, MaxAge 2,000 ms),
  `slow_2000` (refresh 4, 2,000 ms), `slow_1000` (refresh 4, 1,000 ms), and
  `slow_off` (refresh 4, 0 ms). Every profile uses the deterministic fault
  schedule with future, missing, and flagged samples.
- Configurations (12): `declared_only`; `gate` margins 0/64/128/256 on
  `slow_2000`; `gate` margin 128 on `fast_2000` and `slow_1000`;
  `gate_off_age` margin 128 on `slow_off`; `adaptive_margin` on
  `slow_2000`/`fast_2000`/`slow_1000`; `wait_fresh` margin 256 with
  `MaxAgeMillis=1,000` on `slow_2000`. Total: 3 × 20 × 2 × 12 = 1,440 runs.
- Decision paths use production `reconcile.Gate.Check`,
  `feasibility.Checker`, and `lease.Manager`; `pkg/reconcile` was not modified.
  The independent oracle computes true free memory, ambient occupancy, sample
  age/timestamps, unsafe/stale/future/margin-band classifications, and queue
  metrics outside the tested policy.
- Environment: `go1.24.0`, `windows/amd64`, Intel64 Family 6 Model 186 Stepping
  2, GenuineIntel; the deterministic CSV has no wall-clock or environment
  columns. The strict `artifactmeta/v1` sidecar
  [telemetry-queue.csv.meta.json](../experiments/telemetry-queue/data/telemetry-queue.csv.meta.json)
  records source commit `e6daa6743e1196e9d071bc7a8d7ddc3c2346c0ac`, working
  tree state `dirty` (uncommitted experiment), generation time
  `2026-12-21T05:53:14Z`, and command
  `go run ./experiments/telemetry-queue -out experiments/telemetry-queue/data/telemetry-queue.csv`.
  No quiet-window condition is needed for deterministic counts.

## Baseline

- `declared_only` is the optimistic baseline that trusts the declared ledger
  and ignores telemetry freshness, noise, and margins.
- `gate` margin 128 on `slow_2000` is the primary static-gate baseline.
- `gate` margin 256 on `slow_2000` is the conservative static baseline matched
  to `wait_fresh` and the worst-case error bound.
- `gate_off_age` margin 128 on `slow_off` is paired with `gate` margin 128 on
  `slow_2000` on identical refresh, fault, noise, and pod traces; only
  `MaxAgeMillis` differs (0 vs 2,000).
- Every arm for a given load, seed, sigma, and profile uses the same pod trace,
  ambient schedule, noise draws, and fault events. `adaptive_margin` and
  `wait_fresh` are experiment-local compositions of the production gate.

## Result

### Validity, repeatability, and platform

- V0: 1,440 data rows (1,441 records including header), 34 columns, unique
  `(load, seed, sigma, profile, arm, margin)` keys, exact configuration order,
  seeds 1..20, loads `light`/`medium`/`tight`.
- V1: every row has `started <= pods`, `completed <= started`,
  `deadline_misses <= pods`, `attempts >= started`, and
  `started + deadline_rejections = pods`; all rows have `started = pods` and
  `deadline_rejections = 0` on this 60-tick horizon.
- V2: reject partition holds in every row:
  `attempts - started = margin_band_rejects + true_shortfall_rejects +
  false_rejects + slice_rejects`.
- V3: stale partition holds in every row:
  `stale_accepts = expired_accepts + flagged_accepts + missing_accepts`;
  `future_accepts + stale_accepts <= started`.
- V4: effective margin bounds hold: static arms have min=max=`margin_mib`;
  `adaptive_margin` has min >= 32 (sigma 0) or 256 (sigma 64) and max <= 512;
  `wait_fresh` has min=max=256; `gate_off_age` has min=max=128.
- V5/V6: utilization in [0, 100], wait percentiles blank iff `started=0`,
  p50 <= p95, and `noise_bias_mib = noise_sigma_mib / 2`.
- H5 (determinism): both sequential runs produced byte-identical CSVs with
  SHA-256 `d58990deca35f2b88eeb8c3562d2806ab8caa23de1071c91620ff494f973049e`;
  the base and checked-in repeat files are byte-identical, and the pinned
  `TestFrozenCriteria`, `TestRepeatArtifactMatchesFrozen`, and
  `TestArtifactSidecarMatchesArtifact` pass.

### Frozen verdicts

| Hypothesis | Criterion | Observed | Verdict |
|---|---|---|---|
| H1a | every age-on row has zero stale and future accepts | 1,200/1,200 age-on rows: stale=0, future=0 | met |
| H1b | every age-on row with effective min margin >= worst-case error bound has zero unsafe admits | 840/840 covered rows: unsafe=0 | met |
| H1 | H1a and H1b | both met | **supported** |
| H2a | every age-on row has zero expired accepts | 1,200/1,200 age-on rows: expired=0 | met |
| H2b | `gate_off_age` each load has expired > 0; aggregate stale > 0; future=0; flagged=0 | expired 3,967 total (light 1,067 / medium 1,414 / tight 1,486); stale 5,935; future 0; flagged 0 | met |
| H2c | `declared_only` aggregate stale > 0 and future > 0 | stale 6,746; future 1,966 | met |
| H2 | H2a, H2b, H2c | all met | **supported** |
| H3a | sigma 64 paired adaptive vs gate margin 128: adaptive unsafe=0, gate unsafe>0 | 180 pairs: adaptive 0, gate128 100 (fast 35, slow_2000 42, slow_1000 23) | met |
| H3b | slow_2000 wait_fresh vs gate margin 256: waiting larger; completed not larger; deadline misses not smaller | waiting 94,886 vs 68,356; completed 19,200 vs 19,200; misses 11 vs 0 | met |
| H3 | H3a and H3b | both met | **supported** |
| H4a | slow_2000 static gate: `started` non-increasing over margins 0/64/128/256 | 120 axes, 0 violations | met |
| H4b | slow_2000 static gate: `unsafe_admits` non-increasing over margins | 120 axes, 0 violations | met |
| H4c | at least one axis has strictly fewer `started` at margin 256 than 0 | 0/120 axes; all runs start all pods | **not met** |
| H4 | H4a, H4b, H4c | H4a/H4b met; H4c failed | **not supported** |
| H5 | base/repeat byte-identical and equal SHA-256 | equal bytes and SHA-256 | **supported** |

### All 12 configurations, summed over 120 runs each (3 loads × 20 seeds × 2 sigmas)

Safety and freshness counts:

| Arm | Profile | Margin MiB | Started | Unsafe | Stale | Future | Expired | Flagged | Missing | Band accepts | Band rejects |
|---|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| declared_only | slow_2000 | 0 | 19,200 | 3,016 | 6,746 | 1,966 | 3,674 | 1,384 | 1,688 | 0 | 0 |
| gate | slow_2000 | 0 | 19,200 | 1,160 | 0 | 0 | 0 | 0 | 0 | 0 | 0 |
| gate | slow_2000 | 64 | 19,200 | 223 | 0 | 0 | 0 | 0 | 0 | 307 | 8,455 |
| gate | slow_2000 | 128 | 19,200 | 42 | 0 | 0 | 0 | 0 | 0 | 74 | 8,639 |
| gate | slow_2000 | 256 | 19,200 | 0 | 0 | 0 | 0 | 0 | 0 | 980 | 11,607 |
| adaptive_margin | slow_2000 | 0 | 19,200 | 0 | 0 | 0 | 0 | 0 | 0 | 553 | 13,056 |
| wait_fresh | slow_2000 | 256 | 19,200 | 0 | 0 | 0 | 0 | 0 | 0 | 580 | 9,127 |
| gate | fast_2000 | 128 | 19,200 | 35 | 0 | 0 | 0 | 0 | 0 | 108 | 7,862 |
| adaptive_margin | fast_2000 | 0 | 19,200 | 0 | 0 | 0 | 0 | 0 | 0 | 452 | 10,824 |
| gate | slow_1000 | 128 | 19,200 | 23 | 0 | 0 | 0 | 0 | 0 | 58 | 6,435 |
| adaptive_margin | slow_1000 | 0 | 19,200 | 0 | 0 | 0 | 0 | 0 | 0 | 483 | 9,600 |
| gate_off_age | slow_off | 128 | 19,200 | 55 | 5,935 | 0 | 3,967 | 0 | 1,968 | 73 | 9,063 |

Progress and reject costs:

| Arm | Profile | Margin MiB | Attempts | Completed | Deadline misses | Deadline rejections | True-shortfall rejects | False rejects | Slice rejects | Waiting pod-ticks |
|---|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| declared_only | slow_2000 | 0 | 48,400 | 19,200 | 0 | 0 | 28,738 | 0 | 462 | 29,200 |
| gate | slow_2000 | 0 | 77,667 | 19,200 | 0 | 0 | 25,621 | 32,817 | 29 | 58,467 |
| gate | slow_2000 | 64 | 83,128 | 19,200 | 0 | 0 | 22,302 | 33,135 | 36 | 63,928 |
| gate | slow_2000 | 128 | 83,808 | 19,200 | 0 | 0 | 22,121 | 33,848 | 0 | 64,608 |
| gate | slow_2000 | 256 | 87,556 | 19,200 | 0 | 0 | 18,110 | 38,639 | 0 | 68,356 |
| adaptive_margin | slow_2000 | 0 | 87,767 | 19,200 | 0 | 0 | 18,300 | 37,211 | 0 | 68,567 |
| wait_fresh | slow_2000 | 256 | 114,086 | 19,200 | 11 | 0 | 15,016 | 70,743 | 0 | 94,886 |
| gate | fast_2000 | 128 | 62,734 | 19,200 | 0 | 0 | 17,936 | 17,736 | 0 | 43,534 |
| adaptive_margin | fast_2000 | 0 | 64,738 | 19,200 | 0 | 0 | 15,507 | 19,156 | 51 | 45,538 |
| gate | slow_1000 | 128 | 108,440 | 19,200 | 0 | 0 | 18,370 | 64,435 | 0 | 89,240 |
| adaptive_margin | slow_1000 | 0 | 113,278 | 19,200 | 11 | 0 | 15,408 | 69,016 | 54 | 94,078 |
| gate_off_age | slow_off | 128 | 63,505 | 19,200 | 0 | 0 | 22,846 | 12,328 | 68 | 44,305 |

### Margin sweep on slow_2000 static gate

| Sigma MiB | Margin MiB | Started | Unsafe | Band accepts | Band rejects | True-shortfall rejects | False rejects | Waiting pod-ticks |
|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| 0 | 0 | 9,600 | 461 | 0 | 0 | 13,435 | 15,703 | 29,138 |
| 0 | 64 | 9,600 | 0 | 0 | 4,388 | 11,188 | 16,888 | 32,464 |
| 0 | 128 | 9,600 | 0 | 0 | 4,388 | 11,188 | 16,888 | 32,464 |
| 0 | 256 | 9,600 | 0 | 281 | 5,891 | 9,737 | 18,511 | 34,139 |
| 64 | 0 | 9,600 | 699 | 0 | 0 | 12,186 | 17,114 | 29,329 |
| 64 | 64 | 9,600 | 223 | 307 | 4,067 | 11,114 | 16,247 | 31,464 |
| 64 | 128 | 9,600 | 42 | 74 | 4,251 | 10,933 | 16,960 | 32,144 |
| 64 | 256 | 9,600 | 0 | 699 | 5,716 | 8,373 | 20,128 | 34,217 |

### Selected per-run cells with wait percentiles and utilization

| Cell | Attempts | Started | Unsafe | Stale | Band rejects | False rejects | Wait p50 | Wait p95 | Waiting pod-ticks | Utilization % |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| tight/1 gate slow_2000 sigma64 margin 0 | 1,579 | 200 | 28 | 0 | 0 | 786 | 7.000 | 14.000 | 1,379 | 50.458 |
| tight/1 gate slow_2000 sigma64 margin 128 | 1,707 | 200 | 3 | 0 | 231 | 741 | 8.000 | 17.000 | 1,507 | 50.458 |
| tight/1 gate slow_2000 sigma64 margin 256 | 1,845 | 200 | 0 | 0 | 338 | 954 | 9.000 | 18.000 | 1,645 | 50.458 |
| tight/20 gate_off_age slow_off sigma64 margin 128 | 1,339 | 200 | 2 | 43 | 271 | 320 | 6.000 | 11.000 | 1,139 | 48.917 |
| tight/20 wait_fresh slow_2000 sigma64 margin 256 | 2,226 | 200 | 0 | 0 | 219 | 1,432 | 11.000 | 20.000 | 2,026 | 48.917 |
| tight/13 adaptive slow_1000 sigma64 | 2,432 | 200 | 0 | 0 | 283 | 1,658 | 12.000 | 21.000 | 2,232 | 49.667 |
| medium/7 adaptive fast_2000 sigma64 | 224 | 160 | 0 | 0 | 10 | 48 | 0.000 | 2.000 | 64 | 26.577 |

### Reading

- **Age-on freshness and covered safety hold.** Every `gate` (all margins and
  profiles), `adaptive_margin`, and `wait_fresh` run has zero stale and zero
  future accepts (H1a). In the 840 runs whose effective minimum margin is at
  least the pre-registered error bound (32 MiB at sigma 0, 256 MiB at sigma 64),
  unsafe admits are zero (H1b); the 360 uncovered age-on rows are static gate
  margins 0, 64, and 128 at sigma 64 (plus margin 0 at sigma 0), where unsafe
  admits are the visible margin trade-off rather than a freshness-contract
  failure.
- **Disabling the age check is not free, while the production gate still
  rejects future and flagged samples.** `gate_off_age` has 3,967 expired and
  1,968 missing accepts (5,935 stale) across both sigmas, with positive expired
  counts in every load and every row (minimum 21 in one row); future and
  flagged accepts remain zero because `reconcile.Gate.Check` checks those even
  when `MaxAgeMillis=0`. It also records 55 unsafe admits at sigma 64 (0 at
  sigma 0) and 73 margin-band accepts; this is the explicit risk baseline, not
  a gate defect.
- **Declared-only exposes every oracle failure class.** `declared_only` has
  3,016 unsafe, 6,746 stale (3,674 expired, 1,384 flagged, 1,688 missing), and
  1,966 future accepts; its counts are identical at sigma 0 and sigma 64
  because it ignores the measured channel. It also has the lowest attempts
  (48,400) and waiting pod-ticks (29,200) because it never rejects on
  telemetry, at the cost of the safety and freshness failures above.
- **Adaptive margin buys safety at a margin-band cost.** At sigma 64 the
  adaptive formula evaluates margins of 256..512 MiB, and paired against static
  gate margin 128 it reduces unsafe admits from 100 to 0 in 180 pairs (H3a).
  The cost is visible: on `slow_2000` at sigma 64, adaptive records 8,668
  margin-band rejects and 20,323 false rejects versus 4,251 and 16,960 for
  margin 128, and 36,103 versus 32,144 waiting pod-ticks. At sigma 0 its
  32..64 MiB margins match the static margin-128 `slow_2000` result exactly on
  these counts because the 32 MiB error bound is already covered. No adaptive
  optimum is claimed.
- **`wait_fresh` adds waiting and a small deadline cost.** Pairing
  `wait_fresh` (MaxAge 1,000 ms, margin 256) with `gate` margin 256 on
  `slow_2000` (MaxAge 2,000 ms) over 120 pairs raises waiting pod-ticks from
  68,356 to 94,886 (+26,530), raises deadline misses from 0 to 11, and keeps
  completed pods equal at 19,200 (H3b). It also raises false rejects from
  38,639 to 70,743 because samples aged 2,000 ms are still fresh under the
  profile threshold but not under the stricter wait threshold. Stricter
  freshness is paid for in waiting and false rejects, not in this horizon's
  completion count.
- **Margin monotonicity holds, but the strict start-loss test does not.** Over
  all 120 axes on `slow_2000`, `started` and `unsafe_admits` are non-increasing
  with margin (zero violations; H4a and H4b). Every axis reduces unsafe admits
  from margin 0 to 256 (120/120 strict unsafe reductions), but no axis has
  fewer starts at margin 256 (0/120 strict start losses) because the 60-tick
  horizon is long enough for all 120/160/200 pods per run to start under every
  margin. H4c therefore fails and H4 is a negative result: margin shifts
  waiting, rejects, and wait percentiles (for example tight/1 sigma64 p95
  14.000 to 18.000, waiting 1,379 to 1,645) without reducing starts on this
  horizon.
- **Utilization is not a discriminating metric here.** In the selected cells
  where all pods eventually start, utilization is identical across margins
  (for example tight/1 sigma64 gate margins 0/128/256 all 50.458%); the
  experiment reports it, but does not claim an occupancy improvement.

## Boundary

- Synthetic deterministic simulator: synthetic cards, pods, ambient occupancy,
  clipped Gaussian plus fixed positive bias, and a deterministic fault schedule;
  no real DCGM/Prometheus/GPU noise distribution, no cluster, no upstream
  scheduler comparison. The counts are exact for this model and carry no
  confidence intervals or production failure-rate claim.
- The adaptive margin formula is given the pre-registered noise and ambient
  drift bounds; a real deployment would have to estimate them. The formula is
  experiment-local and is not a recommendation or an optimal policy.
- The ambient occupancy is a 0/32 MiB step pattern and noise is bounded by
  ±3σ plus the fixed bias; correlated, heavy-tailed, or adversarial telemetry
  is outside scope. The fault schedule is a fixed synthetic pattern, not a
  stochastic fault model.
- One scheduler queue and card-level capacity sharing are modeled; scoring,
  preemption, lease evidence delays, gang placement, multi-node failure, and
  upstream scheduler behavior are outside scope. All configurations start all
  pods on this horizon, so no throughput or strict start-loss claim is made.
- The CSV has no wall-clock, commit, date, or environment columns; provenance is
  in the sidecar. The sidecar was captured with a dirty working tree because the
  experiment files were uncommitted; the parent may regenerate it from a clean
  tree without changing the frozen CSV bytes or hash.
- No production margin, freshness threshold, or adaptive formula is selected
  from these tables.

## Reproduce

```bash
go run ./experiments/telemetry-queue -out experiments/telemetry-queue/data/telemetry-queue.csv
go run ./experiments/telemetry-queue -out experiments/telemetry-queue/data/telemetry-queue-repeat.csv
sha256sum experiments/telemetry-queue/data/telemetry-queue.csv experiments/telemetry-queue/data/telemetry-queue-repeat.csv
go test -race -count=1 ./experiments/telemetry-queue
go vet ./experiments/telemetry-queue
```

Run the two passes sequentially. Expected: 1,440 data rows, identical SHA-256
`d58990deca35f2b88eeb8c3562d2806ab8caa23de1071c91620ff494f973049e` for both
files, and all pinned tests PASS.
