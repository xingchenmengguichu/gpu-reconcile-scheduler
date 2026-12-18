# Dense capacity sweep

This page fixes the capacity-shortfall experiment before any cell runs. The
criteria, the grid, and the runner were frozen together; the result page and
its CSV are recorded in this repository. Every cell is reported, including
cells that contradict a hypothesis.

## Question

The dense page saturates 40-120 cards and every path starts 5,000 pods. This
sweep pushes the same light-edge profile into a 10-30 card shortfall and asks:

- does the measured gate ever turn waiting into a failed startup?
- how many starts does the gate's safety margin cost against declared-only
  admission?
- does a 64 versus 256 MiB margin change started pods by at least 3%?

## Fixed inputs

| Input | Value |
|---|---|
| Pods | 5,000 |
| Arrival window | 40 ticks |
| Tick budget | 140 |
| Pod sizes | 256, 512, 1024 MiB, cycled |
| Slices per card | 8 |
| Card memory | 4,096 MiB |
| Cards per node | 4 |
| Hold duration | first 30 ticks |
| Stale fairness window | 10 ticks |
| Sensitive pods | one in 20 |
| Tenant plan | 50/30/20 by pod index |
| Admission paths | declared-only, gate, gate plus score |
| Score weights | Interference 1, Gap 1, Packing 0 or 0.5 |

## Factors

| Factor | Levels | Unit |
|---|---|---|
| Cards | 10, 20, 30 | cards |
| Undeclared hold | 256, 512, 1024 | MiB per card |
| Gate margin | 64, 128, 256 | MiB |

The grid is the full 3 x 3 x 3 factorial, 27 cells. The run order is cards
ascending, then hold ascending, then margin ascending.

## Metrics

Each cell records two admission baselines and two scored paths:

| Metric | Definition |
|---|---|
| `declared_started` | pods started on declared capacity alone |
| `declared_startup_failures` | failed startup attempts on the declared path |
| `gate_started` | pods started through the measured gate |
| `gate_startup_failures` | failed startup attempts through the gate |
| `scored_off_*` | gate plus score, Packing weight 0 |
| `scored_on_*` | gate plus score, Packing weight 0.5 |
| `packing_slice_delta_pp` | `scored_on_slice_peak_pct` minus `scored_off_slice_peak_pct` |

The `scored_off` path is the baseline for the Packing comparison. Deltas are
computed from unrounded values before formatting. The CSV also carries the
fairness values (per-tick active tenant-memory occupancy in MiB, compared with
arrival-count target shares from the tenant plan; a blank cell means the final
window had no active pods); they are descriptive, not part of a hypothesis.

## Hypotheses and frozen criteria

### H1: the gate never turns waiting into a failed startup

In every one of the 27 cells, `gate_startup_failures` is zero, including cells
where `gate_started` is below 4,750. A non-zero value means the gate admitted a
pod that could not start on the measured channel.

### H2: the gate keeps at least 95% of declared starts

In at least 24 of 27 cells, `gate_started` is at least 95% of
`declared_started`. This measures the start cost of the measured margin and the
gate's feasibility check under capacity pressure.

### H3: a larger margin binds under pressure

- H3a: in at least one of the nine `(cards, hold)` pairs,
  `scored_on_started` at margin 64 minus `scored_on_started` at margin 256 is
  at least 3% of the margin-64 value.
- H3b: in all nine `(cards, hold)` pairs, `scored_on_started` at margin 64 is
  at least `scored_on_started` at margin 256.

H3 is supported when both criteria hold. H3a is the existence claim; H3b is the
direction check. A failure of H3b is a defect, not a trade-off.

## Validity checks

- V0: at least 12 of 27 cells have `gate_started` below 4,750. If fewer, the
  grid never reaches a capacity shortfall and no hypothesis is evaluated.
- V1: two consecutive full runs produce byte-identical CSV files. The second
  run is a repeatability check, not a new experiment.
- The runner uses the same `scenarios.DenseConfig` profile pinned by
  `TestDenseExactValues`; the published 80-card control is covered by the
  dense-sensitivity page and is not rerun in this grid.

## Reporting rules

- Report all 27 cells. No cell is dropped.
- Report each hypothesis as supported or not supported. There is no composite
  score and no post-hoc threshold.
- A failed criterion is a result. It gets the same space as a supported
  criterion.
- Observations outside H1-H3 are labelled exploratory and do not change a
  verdict.
- The result page copies numbers from the CSV. The CSV is produced by the
  runner in this directory.
- If the runner changes after this registration, the result page names the
  change and the full grid is rerun.

## Reproduce

```bash
go run ./experiments/dense-capacity -out experiments/dense-capacity/data/dense-capacity.csv
go run ./experiments/dense-capacity -out experiments/dense-capacity/data/dense-capacity-repeat.csv
sha256sum experiments/dense-capacity/data/dense-capacity.csv experiments/dense-capacity/data/dense-capacity-repeat.csv
go test ./experiments/dense-capacity -run 'TestFrozenCriteria|TestRepeatArtifactMatchesFrozen' -v
```

The runner uses the deterministic replay and the dense profile from
`pkg/scenarios`; only the three factors vary. New artifacts can carry a strict
`artifactmeta/v1` sidecar written by `experiments/internal/artifactmeta`; the
checked-in repeat artifact has the sidecar
`data/dense-capacity-repeat.csv.meta.json`, while the frozen base CSV has no
sidecar and its bytes are not rewritten.
