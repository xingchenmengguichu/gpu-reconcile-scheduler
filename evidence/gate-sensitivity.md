# Gate sensitivity: staleness, declared freshness, and scoring weights

## Claim

On the pre-registered synthetic gate grid (1,440 cells, 14,400,000 decisions),
every enabled max-age threshold (1,000-30,000 ms) rejects all expired, future,
flagged, and opted-in stale-declared samples: 0 stale accepts out of 8,320,000
stale trials. The explicit off override (`MaxAgeMillis=0`) admits expired
samples in all 32 off/expired cells (4,048-4,754 of 10,000 per cell), matching
the fresh cells; this is a reported risk, not a gate failure. Gate decisions
are invariant to the declared-minus-measured gap at 0/5/10/20 percent because
`Gate.Check` reads the measured channel only. Margin and noise trade false
admits for margin-band rejects: at σ=64 MiB, false admits fall from 72/5,387
(1.3366%) at margin 0 to 0 at margin 128 and 256.

On the local replay weight grid (540 runs; 3 loads, 20 seeds, 9 weight sets),
all arms have zero startup failures and complete all pods, and weights change
at least one metric on 401 of 480 non-base rows. The gap weight is inert on
this profile because the gap is uniform across cards (0 mismatches across
`gap_zero`/`balanced`/`gap_two` and `base`/`interference_only`). On the tight
load, base weights have the lowest mean deadline misses (64.55); every other
non-tied set is higher (65.05-66.75), which is an unfavourable result for
packing and gap-heavy weights on this trace.

## Setup

Both parts are pre-registered in
[`experiments/gate-sensitivity/README.md`](../experiments/gate-sensitivity/README.md).
They are synthetic or local simulator measurements, not real telemetry, GPU,
fleet, or upstream results.

**Part A (staleness and declared freshness).** A 4,096 MiB, 8-slice card with a
one-slice pod; true free memory uniform integer in [0, 4096] MiB; request
uniform integer in [256, 4096] MiB; independent zero-mean Gaussian noise with
σ ∈ {0, 64} MiB, clamped after rounding; gap 0/5/10/20 percent of card memory
(`gap_mib` 0/204/409/819), declared free `min(4096, measured + gap_mib)`;
margin ∈ {0, 64, 128, 256} MiB; decision clock 100,000 ms; seeds 1..20; 500
trials per seed per cell (10,000 trials per cell). The measured block varies
`MaxAgeMillis` ∈ {0, 1000, 5000, 10000, 30000} over `fresh`, `boundary`,
`expired`, `future`, and `stale_flag` age cases (800 rows). The clearly
labelled opt-in block sets `DeclaredMaxAgeMillis` ∈ {1000, 5000, 10000, 30000}
with `DeclaredSampledAtMillis` over `fresh`, `boundary`, `expired`, `future`,
and `missing` declared cases while holding the measured sample fresh at
`MaxAgeMillis=10000` (640 rows). The runner calls `reconcile.Gate.Check`
directly. Full data are in
`experiments/gate-sensitivity/data/gate-sensitivity.csv` and its repeat file.

**Part B (scoring weights).** Deterministic `pkg/replay` trace with the three
comparison-matrix loads (`light` 80 cards/500 pods/256 MiB hold, `medium` 40
cards/1,000 pods/512 MiB hold, `tight` 20 cards/1,000 pods/512 MiB hold),
4,096 MiB cards, 8 slices, 8 cards per node, pod sizes 256/512/1024 MiB, 5:3:2
tenant plan, sensitive every 10 pods, 60 ticks, arrivals in 20 ticks, hidden
hold for 10 ticks, stale window 20 ticks, margin 128 MiB, deadline arrival +
30 ticks, and seeds 1..20. Each run calls `replay.RunPath("scored", config,
weights)` for one of 9 weight sets: `base` (1,1,0), `interference_only`
(1,0,0), `gap_only` (0,1,0), `packing_only` (0,0,1), `balanced` (1,1,0.5),
`interference_heavy` (2,1,0.5), `gap_zero` (1,0,0.5), `gap_two` (1,2,0.5),
and `packing_heavy` (1,1,2). Full data are in
`experiments/gate-sensitivity/data/weight-sensitivity.csv` and its repeat file.

## Baseline

For Part A, the fresh measured gate at the same σ, gap, and margin is the
memory-fit baseline; zero noise with fresh or boundary samples must reproduce
the memory predicate exactly. `MaxAgeMillis=0` with an expired sample is the
explicit off baseline. The default `DeclaredMaxAgeMillis=0` gate is the
baseline for the opt-in declared block.

For Part B, `base` (1,1,0) is the primary baseline and matches
comparison-matrix `gate_scored`; `balanced` (1,1,0.5) matches
`gate_scored_packing`; `interference_only` (1,0,0) is the zero-gap control at
packing 0. The scored path applies the gate and feasibility before scoring, so
a weight never overrides a hard constraint. V1 passes: base and balanced
reproduce the comparison-matrix means within the 0.002 raw-rounding tolerance
(`tight` deadline misses 64.55 and 65.05; peak slice 83.23/82.77 on `medium`
and 85.91/86.38 on `tight`).

## Result

All validity checks passed: 1,440 staleness rows and 540 weight rows, fixed
seeds and trials, region and identity sums, exact rate recomputation, unique
keys, V1 comparison-matrix parity, and byte-identical repeats.

Determinism (H7): both pairs are byte-identical and match the pinned digests:

- staleness `gate-sensitivity.csv` / `gate-sensitivity-repeat.csv`:
  `d1d64629bf6a921f72fa017519bc2590de8da164b139ccb668e23826f8efcdde`
- weights `weight-sensitivity.csv` / `weight-sensitivity-repeat.csv`:
  `fda7bd2b284c57c900fe0480936433e2792d25dfb8ae521155b32c6dd756126b`

### Part A: staleness and declared freshness

Representative measured rows: fresh sample, `MaxAgeMillis=10000`, gap 10
percent (all gap levels produce identical gate counts under H5):

| σ MiB | Margin MiB | Unsafe | Margin band | Safe | False admits (rate) | Margin-band rejects (rate) | False rejects | Accepted |
|---:|---:|---:|---:|---:|---|---|---:|---:|
| 0 | 0 | 5,246 | 0 | 4,754 | 0 | 0 | 0 | 4,754 |
| 0 | 64 | 5,246 | 152 | 4,602 | 0 | 152 (100.00%) | 0 | 4,602 |
| 0 | 128 | 5,246 | 314 | 4,440 | 0 | 314 (100.00%) | 0 | 4,440 |
| 0 | 256 | 5,246 | 599 | 4,155 | 0 | 599 (100.00%) | 0 | 4,155 |
| 64 | 0 | 5,387 | 0 | 4,613 | 72 (1.3366%) | 0 | 47 | 4,638 |
| 64 | 64 | 5,387 | 124 | 4,489 | 10 (0.1856%) | 79 (63.7097%) | 71 | 4,473 |
| 64 | 128 | 5,387 | 285 | 4,328 | 0 (0.0000%) | 227 (79.6491%) | 63 | 4,323 |
| 64 | 256 | 5,387 | 567 | 4,046 | 0 (0.0000%) | 518 (91.3580%) | 47 | 4,048 |

At σ=64, margin 128, gap 10 percent, `MaxAgeMillis=10000`: fresh accepts 4,323
of 10,000 (43.2300%); the boundary sample (age exactly 10,000 ms) has identical
counts; expired (age 10,001 ms) has 10,000 `stale_telemetry` rejects and 0
accepts; future and flagged each also have 10,000 rejects and 0 accepts.

| Hypothesis | Criterion | Observed | Verdict |
|---|---|---|---|
| H1 | Zero-noise fresh/boundary rows match memory predicate | 288/288 rows, 0 violations | supported |
| H2 | Stale-required rows never admit | 832 rows, 8,320,000 stale trials, 0 stale accepts, 0 accepted | supported |
| H3 | Off `MaxAgeMillis=0` expired cells admit like fresh | 32/32 cells; `old_sample_accept` 4,048-4,754 equals `accepted` and fresh | supported (explicit off risk) |
| H4 | Accepted non-increasing over margins | 360 axes, 0 violations | supported |
| H5 | Gate counts identical across gap levels | 360 axes, 0 mismatches | supported (measured-only invariance) |
| H6 | Opt-in declared freshness cases | 256 fresh/boundary rows match measured fresh; 384 expired/future/missing rows reject `declared_stale` 10,000 each, 0 accepted | supported |
| H7 | Byte-identical repeats | both pairs equal; digests above | supported |

The opt-in declared block has 0 declared-stale accepts; the 3,840,000 stale
declared trials are all rejected with `declared_stale`. The measured stale
trials total 4,480,000 (expired with `MaxAgeMillis>0`, future, and flagged),
all rejected with `stale_telemetry`. Off expired accepts are 141,732 summed
over the 32 off/expired cells and are reported as the cost of the documented
override, not hidden.

### Part B: scoring weights

All 540 runs start and complete every pod (500 on `light`, 1,000 on `medium`
and `tight`) with 0 startup failures (H8, H9 supported). Tight-load means:

| Weight set | Mean deadline misses | Mean JCT p50 | Mean JCT p95 | Mean slice peak % | Mean memory peak % |
|---|---:|---:|---:|---:|---:|
| `base` | 64.55 | 18.00 | 31.15 | 85.90625 | 93.75000 |
| `interference_only` | 64.55 | 18.00 | 31.15 | 85.90625 | 93.75000 |
| `gap_only` | 65.85 | 18.05 | 31.20 | 85.65625 | 93.75000 |
| `packing_only` | 66.75 | 18.15 | 31.30 | 85.75000 | 93.75000 |
| `balanced` | 65.05 | 18.15 | 31.15 | 86.37500 | 93.75000 |
| `interference_heavy` | 65.40 | 18.10 | 31.30 | 86.06250 | 93.75000 |
| `gap_zero` | 65.05 | 18.15 | 31.15 | 86.37500 | 93.75000 |
| `gap_two` | 65.05 | 18.15 | 31.15 | 86.37500 | 93.75000 |
| `packing_heavy` | 66.10 | 18.15 | 31.25 | 85.84375 | 93.75000 |

Paired direction versus `base` on tight-load deadline misses (lower is better)
and mean differences:

| Weight set | Better/ties/worse | Mean Δ deadline misses | Mean Δ slice peak pp |
|---|---|---:|---:|
| `interference_only` | 0/20/0 | 0.00 | 0.00000 |
| `gap_only` | 7/3/10 | +1.30 | -0.25000 |
| `packing_only` | 2/4/14 | +2.20 | -0.15625 |
| `balanced` | 7/4/9 | +0.50 | +0.46875 |
| `interference_heavy` | 6/4/10 | +0.85 | +0.15625 |
| `gap_zero` | 7/4/9 | +0.50 | +0.46875 |
| `gap_two` | 7/4/9 | +0.50 | +0.46875 |
| `packing_heavy` | 7/2/11 | +1.55 | -0.06250 |

Light load has 0 deadline misses and identical peak slice (24.625%) and memory
(29.4296875%) fill for every weight set, although card-distribution proxies
move: mean `cards_used_peak` is 41.45 for base, 36.90 for balanced/gap_zero/gap_two,
27.05 for gap_only, 26.95 for packing_only, 26.75 for packing_heavy, and 40.85
for interference_heavy. Medium load has 0 deadline misses for every set; slice
peak ranges from 82.6875 (`interference_heavy`) to 83.234375 (`base`), memory
peak 93.7265625-93.75, and JCT p50 7.35-7.55. No non-base weight set lowers
mean tight deadline misses below base; packing-only and packing-heavy cost
+2.20 and +1.55 misses, and gap-only costs +1.30.

| Hypothesis | Criterion | Observed | Verdict |
|---|---|---|---|
| H8 | Zero startup failures under all weights | 540/540 rows; total 0 | supported |
| H9 | Full starts and completions | 540/540 rows; 500 or 1,000 | supported |
| H10 | At least one non-base weight changes a metric | 401/480 non-base rows changed; 7/8 non-base sets; `interference_only` equals base | supported |
| H11 | Gap-weight invariance on uniform-gap replay | 0 mismatches: `gap_zero`=`balanced`=`gap_two`, `base`=`interference_only` | supported (negative invariance) |
| H7 | Byte-identical repeats | both pairs equal; digests above | supported |

### Provenance notes

The deterministic CSVs were recorded on 2026-12-21 from base commit
`7f1ef877ef0c1fb41346c68879782a56ac5fd9d5` with uncommitted experiment files
(working tree dirty). Both CSVs have no wall-clock or environment columns;
their adjacent `artifactmeta/v1` sidecars
(`data/gate-sensitivity.csv.meta.json`,
`data/gate-sensitivity-repeat.csv.meta.json`,
`data/weight-sensitivity.csv.meta.json`,
`data/weight-sensitivity-repeat.csv.meta.json`) record the artifact hashes,
commands, runner, source commit, working-tree state, generation time, and
Go/OS/architecture/CPU environment.

## Boundary

- Synthetic decision-level gate samples and a local replay trace; no real
  telemetry distribution, DCGM/Prometheus source, GPU, cluster, network
  fabric, or upstream scheduler.
- `Gate.Check` does not read the declared gap, so the gap sweep shows
  invariance by construction; it does not show that the gap is irrelevant to
  feasibility, scoring, opt-in trust, or real deployments.
- `MaxAgeMillis=0` is an explicit override; its expired accepts are a reported
  risk, not a recommendation. The sweep uses age cases relative to each
  threshold; correlated noise, clock regression, and the opt-in sequential
  gate are not tested.
- Opt-in declared freshness is not the default path; the opt-in `pkg/trust`
  cross-channel library is not exercised.
- The replay exposes aggregate metrics, not per-card chosen counts or score
  spread. Gap weight is inert because replay keeps the gap uniform across
  cards; a heterogeneous-gap workload could rank differently. Packing and
  gap-heavy weights increase tight-load deadline misses here; no weight set is
  presented as a tuned optimum.
- Light-load peak slice and memory fill are flat across weights, while card
  distribution proxies differ; full-fill peak metrics alone do not capture
  placement differences.
- No production margin, threshold, weight, or performance claim follows from
  these synthetic/local tables.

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

Expected: 1,440 staleness rows and 540 weight rows; matching SHA-256 pairs
`d1d64629bf6a921f72fa017519bc2590de8da164b139ccb668e23826f8efcdde` and
`fda7bd2b284c57c900fe0480936433e2792d25dfb8ae521155b32c6dd756126b`;
`TestFrozenCriteria` and `TestRepeatArtifactsMatch` PASS. Run the two passes
sequentially with no other CPU-heavy work.
