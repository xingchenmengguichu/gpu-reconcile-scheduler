# Dense sensitivity sweep

This page fixes the dense sensitivity experiment before any cell runs. The
criteria, the grid, and the runner were frozen together; the result page and
its CSV are recorded in this repository. Every cell is reported, including
cells that contradict a hypothesis.

## Question

The dense page reports one profile: 5,000 pods, 80 cards, a 512 MiB undeclared
hold, and a 128 MiB gate margin. Its boundary says the result can change with
fleet size, hold size, or margin. This sweep measures that sensitivity for two
claims:

- the pre-bind gate removes declared-only startup failures;
- the Packing term changes peak slice fill only marginally.

A third question is exploratory: what does a larger gate margin cost in
started pods when capacity is tight?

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
| Cards | 40, 80, 120 | cards |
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
| `packing_mem_delta_pp` | the same difference for memory peak |

The `scored_off` path is the baseline for the Packing comparison. Deltas are
computed from unrounded values before formatting. The CSV also carries the
fairness values (per-tick active tenant-memory occupancy in MiB, compared with
arrival-count target shares from the tenant plan; a blank cell means the final
window had no active pods); they are descriptive, not part of a hypothesis.

## Hypotheses and frozen criteria

### H1: the gate removes declared-only startup failures

- H1a: in at least 24 of 27 cells, `declared_startup_failures` is strictly
  greater than `gate_startup_failures`.
- H1b: in every cell with `gate_started` at least 4,750 (95% of 5,000),
  `gate_startup_failures` is zero.

H1 is supported when both criteria hold.

### H2: Packing is a marginal effect on this trace

- H2a: in at least 24 of 27 cells, `packing_slice_delta_pp` lies in
  `[-1.0, +1.0]`.
- H2b: no cell has `packing_slice_delta_pp` greater than `+2.0`.

H2 is supported when both criteria hold.

### H3: a larger margin does not cost many starts

- H3a: for each of the six `(cards, hold)` pairs with 80 or 120 cards,
  `scored_on_started` at margin 64 minus `scored_on_started` at margin 256 is
  at most 250 pods (5% of 5,000).
- H3b: for each of the nine `(cards, hold)` pairs, `scored_on_started` at
  margin 64 is at least `scored_on_started` at margin 256.

H3 is supported when both criteria hold.

## Validity checks

- V0: the center cell `(80, 512, 128)` reproduces the published dense row:
  declared failures 8,690; gate and scored failures zero; Packing off peak
  slice 90.9% and memory 93.3%; Packing on peak slice 91.1% and memory 93.5%.
  If the center cell differs, the sweep is invalid and no hypothesis is
  evaluated.
- V1: two consecutive full runs produce byte-identical CSV files. The second
  run is a repeatability check, not a new experiment.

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
go run ./experiments/dense-sensitivity -out experiments/dense-sensitivity/data/dense-sensitivity.csv
go run ./experiments/dense-sensitivity -out experiments/dense-sensitivity/data/dense-sensitivity-repeat.csv
sha256sum experiments/dense-sensitivity/data/dense-sensitivity.csv experiments/dense-sensitivity/data/dense-sensitivity-repeat.csv
go test ./experiments/dense-sensitivity -run 'TestFrozenCriteria|TestRepeatArtifactMatchesFrozen' -v
```

The runner uses the deterministic replay and the dense profile from
`pkg/scenarios`; only the three factors vary. New artifacts can carry a strict
`artifactmeta/v1` sidecar written by `experiments/internal/artifactmeta`; the
checked-in repeat artifact has the sidecar
`data/dense-sensitivity-repeat.csv.meta.json`, while the frozen base CSV has no
sidecar and its bytes are not rewritten.
