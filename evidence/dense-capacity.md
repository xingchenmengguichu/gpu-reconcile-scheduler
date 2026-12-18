# Dense capacity

## Claim

On a 10-30 card shortfall of the dense light-edge profile, the measured gate records zero startup failures in all 27 cells while declared-only records 12,917-52,779 failed attempts. The gate starts 94.4-100% of declared-only, so the pre-registered 95% floor holds in 12 of 27 cells and H2 is not supported: under pressure the gate's measured admission costs up to 5.6% of starts. The 64 versus 256 MiB margin leaves scored starts identical in all nine pairs, so H3's 3% existence criterion is not met; the direction check holds.

## Setup

The grid and the criteria were frozen before the run in `experiments/dense-capacity/README.md`. The profile is the dense light-edge trace: 5,000 pods over 40 arrival ticks, 140 ticks, sizes 256/512/1024 MiB, eight slices per 4,096 MiB card, one in 20 pods sensitive, tenants 50/30/20, hold released at tick 30.

Three factors vary:

| Factor | Levels | Unit |
|---|---|---|
| Cards | 10, 20, 30 | cards |
| Undeclared hold | 256, 512, 1024 | MiB per card |
| Gate margin | 64, 128, 256 | MiB |

The run is the full 3 x 3 x 3 factorial in cards/hold/margin order. The replay is deterministic; two consecutive full runs produced byte-identical CSV files. After the frozen registration, the fairness columns were corrected from bind-tick accounting to per-tick active-memory occupancy (an empty window is blank, not 0.00pp) and the full grid was rerun; hypotheses and criteria are unchanged.

## Baseline

The baseline for the gate comparison is the declared-only path: it binds on declared capacity and then counts the failed measured startup. The tested path is the measured gate with the same margin. The baseline for the margin comparison is the gate plus score with Packing weight 0 at margin 64; the tested path is the same admission at margin 256. The published 80-card cell is not rerun here; the runner uses the same `scenarios.DenseConfig` profile pinned by `TestDenseExactValues`.

## Result

Validity and repeatability passed:

- V0: 18 of 27 cells have `gate_started` below 4,750, so the grid reaches a capacity shortfall (the criterion was at least 12).
- V1: the repeat run is byte-identical. Both CSV SHA-256: `df9cd530727f7339469e965071ed5847384e670d479a4f4bc913d0c00a2d8ce0`. The frozen 27-row CSV is `experiments/dense-capacity/data/dense-capacity.csv`; the checked-in second-run CSV is `experiments/dense-capacity/data/dense-capacity-repeat.csv`.

All 27 cells. Gate failures are zero in every cell; the ratio is `gate_started / declared_started`.

| Cards | Hold MiB | Margin MiB | Declared started | Declared failures | Gate started | Gate failures | Gate/declared % | Scored on started |
|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| 10 | 256 | 64 | 1,793 | 17,167 | 1,704 | 0 | 95.0 | 1,699 |
| 10 | 256 | 128 | 1,793 | 17,167 | 1,704 | 0 | 95.0 | 1,699 |
| 10 | 256 | 256 | 1,793 | 17,167 | 1,704 | 0 | 95.0 | 1,699 |
| 10 | 512 | 64 | 1,774 | 34,573 | 1,675 | 0 | 94.4 | 1,674 |
| 10 | 512 | 128 | 1,774 | 34,573 | 1,675 | 0 | 94.4 | 1,674 |
| 10 | 512 | 256 | 1,774 | 34,573 | 1,675 | 0 | 94.4 | 1,674 |
| 10 | 1024 | 64 | 1,723 | 52,779 | 1,629 | 0 | 94.5 | 1,628 |
| 10 | 1024 | 128 | 1,723 | 52,779 | 1,629 | 0 | 94.5 | 1,628 |
| 10 | 1024 | 256 | 1,723 | 52,779 | 1,629 | 0 | 94.5 | 1,628 |
| 20 | 256 | 64 | 3,583 | 15,002 | 3,400 | 0 | 94.9 | 3,393 |
| 20 | 256 | 128 | 3,583 | 15,002 | 3,400 | 0 | 94.9 | 3,393 |
| 20 | 256 | 256 | 3,583 | 15,002 | 3,400 | 0 | 94.9 | 3,393 |
| 20 | 512 | 64 | 3,541 | 30,472 | 3,349 | 0 | 94.6 | 3,345 |
| 20 | 512 | 128 | 3,541 | 30,472 | 3,349 | 0 | 94.6 | 3,345 |
| 20 | 512 | 256 | 3,541 | 30,472 | 3,349 | 0 | 94.6 | 3,345 |
| 20 | 1024 | 64 | 3,434 | 47,387 | 3,255 | 0 | 94.8 | 3,250 |
| 20 | 1024 | 128 | 3,434 | 47,387 | 3,255 | 0 | 94.8 | 3,250 |
| 20 | 1024 | 256 | 3,434 | 47,387 | 3,255 | 0 | 94.8 | 3,250 |
| 30 | 256 | 64 | 5,000 | 12,917 | 5,000 | 0 | 100.0 | 5,000 |
| 30 | 256 | 128 | 5,000 | 12,917 | 5,000 | 0 | 100.0 | 5,000 |
| 30 | 256 | 256 | 5,000 | 12,917 | 5,000 | 0 | 100.0 | 5,000 |
| 30 | 512 | 64 | 5,000 | 26,570 | 5,000 | 0 | 100.0 | 5,000 |
| 30 | 512 | 128 | 5,000 | 26,570 | 5,000 | 0 | 100.0 | 5,000 |
| 30 | 512 | 256 | 5,000 | 26,570 | 5,000 | 0 | 100.0 | 5,000 |
| 30 | 1024 | 64 | 5,000 | 42,338 | 4,863 | 0 | 97.3 | 4,872 |
| 30 | 1024 | 128 | 5,000 | 42,338 | 4,863 | 0 | 97.3 | 4,872 |
| 30 | 1024 | 256 | 5,000 | 42,338 | 4,863 | 0 | 97.3 | 4,872 |

Frozen verdicts:

| Hypothesis | Criterion | Observed | Verdict |
|---|---|---|---|
| H1 | gate failures zero in all 27 cells, including shortfall cells | 27/27 | **supported** |
| H2 | at least 24/27 cells have gate starts at least 95% of declared | 12/27 | **not supported** |
| H3a | at least one of nine pairs loses 3% of starts from margin 64 to 256 | 0/9 | not met |
| H3b | every pair starts at least as many at margin 64 as at 256 | 9/9 equal | met |
| H3 | both H3a and H3b | H3a not met | **not supported** |

Reading:

- **The gate never turns waiting into a failed startup.** In all 27 cells, including the 18 shortfall cells, `gate_startup_failures` is zero. The declared path records 12,917-52,779 failed attempts, all of which are retries of pending pods. The gate's failure mode is waiting, not a bad bind.
- **The gate's measured admission costs up to 5.6% of starts under pressure.** The gate/declared ratio is 94.4-100%. The 10/256 and all 30-card cells meet the 95% floor; the 20/256 cells miss it by 0.1 pp (94.9%), and the 10/512, 10/1024, 20/512, and 20/1024 cells sit at 94.4-94.8%. The frozen 95% floor therefore holds in 12/27 cells, below the required 24/27. The trade is explicit: roughly 5% fewer starts for zero failed startup attempts.
- **The margin does not change started counts at all in this grid.** For every `(cards, hold)` pair, margin 64 and margin 256 produce identical scored starts (H3a 0/9, H3b 9/9). The gate-started counts are also identical across margins. The 192 MiB per-card difference does not change how many pods fit over the run; it may change placement timing or latency, which this CSV does not record. This is the second grid to find no margin effect on starts, now under a real shortfall.
- **The shortfall is a 10-30 card transition.** The 10- and 20-card cells start 1,629-3,400 pods; the 30-card cells start 4,863-5,000. The gate and declared paths converge at 30 cards with a 256 or 512 MiB hold.

## Provenance notes

- The frozen base CSV was last updated in commit `386b5bb` (2026-12-17) and is pinned by `TestFrozenCriteria` (SHA-256 `df9cd530727f7339469e965071ed5847384e670d479a4f4bc913d0c00a2d8ce0`). This deterministic simulator CSV has no wall-clock or host-measurement fields.
- A separate second-run repeat CSV was generated on 2026-12-18 (07:51:04Z-07:51:42Z) with `go run ./experiments/dense-capacity -out experiments/dense-capacity/data/dense-capacity-repeat.csv` on go1.27.5, windows/amd64, Intel64 Family 6 Model 186 Stepping 2, GenuineIntel. It is byte-identical to the frozen base (SHA-256 `df9cd530727f7339469e965071ed5847384e670d479a4f4bc913d0c00a2d8ce0`) and is checked in at `experiments/dense-capacity/data/dense-capacity-repeat.csv` with sidecar `experiments/dense-capacity/data/dense-capacity-repeat.csv.meta.json`. The sidecar (`artifactmeta/v1`, generated 2026-12-18T07:55:16Z) records the artifact hash, command/runner, Go/OS/architecture/CPU, source commit `24aefa128c1cd19f823bce6e499d89ffc6b53cfd`, and `working_tree_state: dirty` because the repeat artifact and accompanying local changes were uncommitted when the sidecar was captured. The frozen base file and its pinned hash were not changed. The CSV has no commit/date/environment columns.
- Validity check V1 is now covered by the checked-in repeat artifact and `TestRepeatArtifactMatchesFrozen`, in addition to the existing frozen criteria test. The DRA 1.35 raw-log refresh and durable observability raw-log storage remain open under G-101 (see [ADR 0005](../docs/adr/0005-local-gap-scope.md), Proposed).

## Boundary

- Synthetic and deterministic. No cluster, no GPU, no wall-clock. Declared failures are modeled admission failures, not container crashes.
- Only three factors vary. The tick budget, pod sizes, durations, tenant mix, and hold window are fixed; a longer tick budget would let more pending pods start and could narrow the gate/declared gap.
- The margin comparison measures started counts, not placement latency or completion time. Identical starts do not imply identical schedules.
- The declared-only failure count counts failed attempts, not pods; a pod stays pending and retries each tick.
- The 30-card cells do not reach a shortfall with a 256 or 512 MiB hold; the capacity boundary is between 20 and 30 cards for those holds.
- This is not a comparison against another scheduler and not a production workload.

## Reproduce

```bash
go run ./experiments/dense-capacity -out experiments/dense-capacity/data/dense-capacity.csv
go run ./experiments/dense-capacity -out experiments/dense-capacity/data/dense-capacity-repeat.csv
sha256sum experiments/dense-capacity/data/dense-capacity.csv experiments/dense-capacity/data/dense-capacity-repeat.csv
go test ./experiments/dense-capacity -run 'TestFrozenCriteria|TestRepeatArtifactMatchesFrozen' -v
```

The first two commands produce the frozen and repeat 27-row CSVs; the hashes and bytes must match. `TestFrozenCriteria` checks the frozen criteria, the shortfall count, and the verdict counts against the committed base file; `TestRepeatArtifactMatchesFrozen` pins the repeat hash and byte equality without rewriting the base file.
