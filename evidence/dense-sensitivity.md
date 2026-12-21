# Dense sensitivity

## Claim

Across a 27-cell sweep of card count, undeclared hold, and gate margin, the measured gate records zero startup failures in every cell and every path eventually starts 5,000/5,000 pods. The declared-only path fails only when capacity is tight: it records failures in 21 of 27 cells and zero in the six 120-card cells with a 256 or 512 MiB hold. The pre-registered H1a threshold of 24/27 is therefore not met. The Packing term moves peak slice fill by −0.625 to +0.312 pp (H2 met), and margin 64 versus 256 changes no start count (H3 met).

## Setup

The grid and the criteria were frozen before the run in `experiments/dense-sensitivity/README.md`. The fixed profile is the dense light-edge trace: 5,000 pods over 40 arrival ticks, 140 ticks, sizes 256/512/1024 MiB, eight slices per 4,096 MiB card, one in 20 pods sensitive, tenants 50/30/20, hold released at tick 30.

Three factors vary:

| Factor | Levels | Unit |
|---|---|---|
| Cards | 40, 80, 120 | cards |
| Undeclared hold | 256, 512, 1024 | MiB per card |
| Gate margin | 64, 128, 256 | MiB |

The run is the full 3 x 3 x 3 factorial in cards/hold/margin order. The replay is deterministic; two consecutive full runs produced byte-identical CSV files. After the frozen registration, the fairness columns were corrected from bind-tick accounting to per-tick active-memory occupancy (blank when the window is empty) and the full grid was rerun; hypotheses and criteria are unchanged.

## Baseline

The baseline for the Packing comparison is the gate plus score with Packing weight 0 (`scored_off`): first-fit over the cards the measured gate approves. The tested path is the same admission with Packing weight 0.5 (`scored_on`). The declared-only path is the second baseline for startup failures: it binds on declared capacity and then counts the failed measured startup. The center cell (80 cards, 512 MiB hold, 128 MiB margin) is the published dense profile; it must reproduce that page before any hypothesis is evaluated.

## Result

Validity checks passed:

- V0: the center cell reproduces the published dense row (declared failures 8,690; gate and scored failures zero; Packing off peak slice 90.9% and memory 93.3%; Packing on 91.1% and 93.5%).
- V1: the repeat run is byte-identical. Both CSV SHA-256: `4757aef7c35007c7d0aaca39bd4ca3ace296bd6b530c4837f2d74d4e1bfa9941`. The frozen 27-row CSV is `experiments/dense-sensitivity/data/dense-sensitivity.csv`; the checked-in second-run CSV is `experiments/dense-sensitivity/data/dense-sensitivity-repeat.csv`.

All 27 cells (every path starts 5,000; gate failures, Packing-off failures, and Packing-on failures are zero in every cell). The table rounds peaks to one decimal and deltas to three; the CSV keeps three decimals for every float field.

| Cards | Hold MiB | Margin MiB | Declared failures | Slice off % | Slice on % | Δslice pp | Δmem pp |
|---:|---:|---:|---:|---:|---:|---:|---:|
| 40 | 256 | 64 | 10,889 | 91.2 | 91.2 | 0.000 | 0.000 |
| 40 | 256 | 128 | 10,889 | 91.2 | 91.2 | 0.000 | 0.000 |
| 40 | 256 | 256 | 10,889 | 91.2 | 91.2 | 0.000 | 0.000 |
| 40 | 512 | 64 | 22,689 | 91.6 | 90.9 | -0.625 | +0.156 |
| 40 | 512 | 128 | 22,689 | 91.6 | 90.9 | -0.625 | +0.156 |
| 40 | 512 | 256 | 22,689 | 91.6 | 90.9 | -0.625 | +0.156 |
| 40 | 1024 | 64 | 37,369 | 91.6 | 91.2 | -0.312 | 0.000 |
| 40 | 1024 | 128 | 37,369 | 91.6 | 91.2 | -0.312 | 0.000 |
| 40 | 1024 | 256 | 37,369 | 91.6 | 91.2 | -0.312 | 0.000 |
| 80 | 256 | 64 | 3,545 | 91.1 | 90.8 | -0.312 | -0.234 |
| 80 | 256 | 128 | 3,545 | 91.1 | 90.8 | -0.312 | -0.234 |
| 80 | 256 | 256 | 3,545 | 91.1 | 90.8 | -0.312 | -0.234 |
| 80 | 512 | 64 | 8,690 | 90.9 | 91.1 | +0.156 | +0.234 |
| 80 | 512 | 128 | 8,690 | 90.9 | 91.1 | +0.156 | +0.234 |
| 80 | 512 | 256 | 8,690 | 90.9 | 91.1 | +0.156 | +0.234 |
| 80 | 1024 | 64 | 18,638 | 90.9 | 91.2 | +0.312 | +0.391 |
| 80 | 1024 | 128 | 18,638 | 90.9 | 91.2 | +0.312 | +0.391 |
| 80 | 1024 | 256 | 18,638 | 90.9 | 91.2 | +0.312 | +0.391 |
| 120 | 256 | 64 | 0 | 78.1 | 78.1 | 0.000 | 0.000 |
| 120 | 256 | 128 | 0 | 78.1 | 78.1 | 0.000 | 0.000 |
| 120 | 256 | 256 | 0 | 78.1 | 78.1 | 0.000 | 0.000 |
| 120 | 512 | 64 | 0 | 78.2 | 78.2 | 0.000 | 0.000 |
| 120 | 512 | 128 | 0 | 78.2 | 78.2 | 0.000 | 0.000 |
| 120 | 512 | 256 | 0 | 78.2 | 78.2 | 0.000 | 0.000 |
| 120 | 1024 | 64 | 2,666 | 90.8 | 90.9 | +0.104 | +0.104 |
| 120 | 1024 | 128 | 2,666 | 90.8 | 90.9 | +0.104 | +0.104 |
| 120 | 1024 | 256 | 2,666 | 90.8 | 90.9 | +0.104 | +0.104 |

Frozen verdicts:

| Hypothesis | Criterion | Observed | Verdict |
|---|---|---|---|
| H1a | at least 24/27 cells have declared failures > gate failures | 21/27 | not met |
| H1b | gate failures zero in every cell with at least 4,750 starts | 27/27 | met |
| H1 | both criteria | H1a not met | **not supported** |
| H2a | at least 24/27 slice deltas in `[-1.0, +1.0]` pp | 27/27 | met |
| H2b | no slice delta above +2.0 pp | maximum +0.312 | met |
| H2 | both criteria | both met | **supported** |
| H3a | six (cards, hold) pairs: margin 64 starts minus margin 256 starts at most 250 | maximum 0 | met |
| H3b | nine pairs: margin 64 starts at least margin 256 starts | 9/9 equal | met |
| H3 | both criteria | both met | **supported** |

Reading:

- **Declared-only failures are a capacity surface, not a constant.** At fixed hold, adding cards reduces the failure count until it reaches zero; at fixed cards, a larger hold increases it. The six zero cells are all 120-card cells with a 256 or 512 MiB hold, where fleet slice fill is about 78% and the declared path never oversubscribes. The dense page's 8,690 is one point on this surface. The gate is the only path with zero failures in every cell, but it is not the only zero-failure path in every configuration.
- **The gate converts failures into waiting, and the waiting clears.** Every path starts 5,000/5,000 in every cell, including 40 cards. The gate's advantage in this grid is zero failed startup attempts, not extra completed pods within the tick budget.
- **Packing stays marginal in magnitude, not in sign.** The peak slice delta ranges from −0.625 to +0.312 pp; the memory delta from −0.234 to +0.391 pp. The sign depends on the cell, so the center cell's +0.2 pp is illustrative, not universal. At 120 cards with a 256 or 512 MiB hold there is slack and Packing has no effect at all.
- **Margin does not bind in this grid.** Margins 64, 128, and 256 produce identical start counts, failures, and peaks in every cell. This supports H3, but it is a weak test because no cell reaches a capacity shortfall where the margin could reject a pod. Placement latency is not measured here.

## Provenance notes

- The frozen base CSV was last updated in commit `386b5bb` (2026-12-17) and is pinned by `TestFrozenCriteria` (SHA-256 `4757aef7c35007c7d0aaca39bd4ca3ace296bd6b530c4837f2d74d4e1bfa9941`). This deterministic simulator CSV has no wall-clock or host-measurement fields.
- A separate second-run repeat CSV was generated on 2026-12-18 (07:51:48Z-07:52:09Z) with `go run ./experiments/dense-sensitivity -out experiments/dense-sensitivity/data/dense-sensitivity-repeat.csv` on go1.27.5, windows/amd64, Intel64 Family 6 Model 186 Stepping 2, GenuineIntel. It is byte-identical to the frozen base (SHA-256 `4757aef7c35007c7d0aaca39bd4ca3ace296bd6b530c4837f2d74d4e1bfa9941`) and is checked in at `experiments/dense-sensitivity/data/dense-sensitivity-repeat.csv` with sidecar `experiments/dense-sensitivity/data/dense-sensitivity-repeat.csv.meta.json`. The sidecar (`artifactmeta/v1`, generated 2026-12-18T07:55:17Z) records the artifact hash, command/runner, Go/OS/architecture/CPU, source commit `24aefa128c1cd19f823bce6e499d89ffc6b53cfd`, and `working_tree_state: dirty` because the repeat artifact and accompanying local changes were uncommitted when the sidecar was captured. The frozen base file and its pinned hash were not changed. The CSV has no commit/date/environment columns.
- Validity check V1 is now covered by the checked-in repeat artifact and `TestRepeatArtifactMatchesFrozen`, in addition to the existing frozen criteria test. The DRA 1.35 raw-log refresh and durable observability raw-log storage remain open under G-101 (see [ADR 0005](../docs/adr/0005-local-gap-scope.md), Accepted).

## Boundary

- Synthetic and deterministic. No cluster, no GPU, no wall-clock. Declared failures are modeled admission failures, not container crashes.
- Three factors vary; pods, arrival window, tick budget, pod sizes, duration, tenants, and sensitive share are fixed. A shorter tick budget or a different pod mix can create a capacity shortfall that this grid does not reach.
- Every cell starts 5,000 pods, so H3 is a no-cost result inside a feasible region, not evidence that a larger margin is free under pressure.
- The CSV records starts, failures, peak slice and memory fill, occupied cards, pods per card, and fairness. It does not record placement latency, completion time, or preemption; margin or Packing may change timing without changing these peaks.
- The declared-only failure count counts failed attempts, not pods; a pod stays pending and retries each tick.
- This is not a comparison against another scheduler and not a production workload.
- The [dense-capacity](dense-capacity.md) page runs the same profile at 10-30 cards: the gate keeps zero failures but starts 94.4-100% of declared-only, and margin 64 versus 256 leaves starts identical.

## Reproduce

```bash
go run ./experiments/dense-sensitivity -out experiments/dense-sensitivity/data/dense-sensitivity.csv
go run ./experiments/dense-sensitivity -out experiments/dense-sensitivity/data/dense-sensitivity-repeat.csv
sha256sum experiments/dense-sensitivity/data/dense-sensitivity.csv experiments/dense-sensitivity/data/dense-sensitivity-repeat.csv
go test ./experiments/dense-sensitivity -run 'TestFrozenCriteria|TestRepeatArtifactMatchesFrozen' -v
```

The first two commands produce the frozen and repeat 27-row CSVs; the hashes and bytes must match. `TestFrozenCriteria` checks the frozen criteria, the center cell, and the verdict counts against the committed base file; `TestRepeatArtifactMatchesFrozen` pins the repeat hash and byte equality without rewriting the base file.
