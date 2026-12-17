# Scale 10k: decision latency and sustained admission

> Status: recorded ｜ frozen: 2026-12-15 ｜ data: recorded.
>
> This file fixes the question, inputs, grid, metrics, hypotheses, and
> thresholds before the first run. The runner, recorded CSV/repeat files,
> evidence page, and pinned test are in this repository. If a criterion changes
> after data exists, the change is a new pre-registration with its own commit;
> the old result is reported under the old criterion.

## Question

At 10,000 cards and 1,000 tenants, does one full scheduling decision over every
candidate fit an interactive budget, and does the measured gate preserve
admission on a sustained trace without startup failures?

This is not a throughput benchmark, an SLA, or a production result. It answers
the open scale question in the [design review](../../docs/architecture/design-review.md)
and gap G-03 in the [register](../../docs/operations/gap-register.md).

## Fixed inputs

| Input | Value | Source |
|---|---|---|
| Cards | 1,000 (control) and 10,000 (scale) | This file |
| Cards per node | 8 | `scenarios.DenseConfig` |
| Card memory | 4,096 MiB | `scenarios.DenseConfig` |
| Card slices | 8 | `scenarios.DenseConfig` |
| Pods in the trace | 1,000 | This file |
| Ticks | 60 | This file |
| Arrival ticks | 20 | This file |
| Hidden hold | 512 MiB | This file |
| Hidden ticks | 10 | This file |
| Stale window | 20 ticks | This file |
| Pod sizes | 256, 512, 1,024 MiB | `scenarios.DenseConfig` |
| Tenant plan | 1,000 tenants, round-robin | This file |
| Sensitive every | 10 pods | This file |
| Gate margin | 128 MiB | This file |
| Weights | interference 1, gap 1, packing 0.5 | `scenarios.DenseConfig(0.5)` |
| Paths | declared, gate, scored (packing 0.5) | This file |

The latency probe uses 10,000 cards, 1,000 tenants, 500 decisions per path, and
20 warm-up decisions that are discarded. Every decision must scan all 10,000
candidates. A counter records the scanned candidate count; a sample that scans
fewer than the configured card count invalidates the run rather than being
reported as a 10k decision.

## Grid

| Cell | Cards | Pods | Paths |
|---|---|---|---|
| C1 | 1,000 | 1,000 | declared, gate, scored |
| C2 | 10,000 | 1,000 | declared, gate, scored |

Cells run in ascending card order. The control cell exists to separate "10k is
slow" from "the trace is slow at any size". The latency probe runs once per
path at the fixed 10k/1k input, not per trace cell.

## Metrics

### Deterministic trace CSV

One row per cell, factors first:

```text
cards, pods, cards_per_node, ticks, arrival_ticks,
declared_started, declared_startup_failures,
gate_started, gate_startup_failures,
scored_started, scored_startup_failures,
scored_place_ticks_p50, scored_place_ticks_p95,
scored_slice_peak_pct, scored_mem_peak_pct,
scored_cards_peak, scored_pods_per_card,
scored_stale_pp, scored_cumulative_pp
```

These columns are deterministic for a fixed input and Go version. The
`scored_place_ticks_*` columns are placement wait in ticks, not wall-clock
latency.

### Latency and memory CSV

One row per run, path:

```text
run, cards, tenants, path, samples,
decision_p50_ns, decision_p99_ns,
heap_alloc_bytes, heap_sys_bytes,
go_version, goos, goarch, cpu
```

`decision_*` is wall-clock time around one full decision: snapshot acquisition,
candidate scan, gate and feasibility checks, and best-score selection. The
percentile is the rounded-index quantile `sorted[round((n-1)q)]` (0-based,
`math.Round` half away from zero). Memory is `runtime.MemStats` after a forced
GC at the end of the path. Timing values are environment-specific and are not
expected to be byte-identical across runs.

## Hypotheses and frozen criteria

**H1 (gate correctness at scale).** In both C1 and C2, the gate path has zero
startup failures and admits at least 95% of the offered pods (at least 950 of
1,000). Supported only if both cells meet both conditions.

**H2 (decision latency).** At 10,000 cards and 1,000 tenants, the gate and
scored paths meet p50 ≤ 25 ms and p99 ≤ 100 ms in both runs. The declared path
is recorded but not part of H2. These are project budgets for an interactive
scheduling stage, not an upstream SLA. Supported only if every gate/scored row
in both runs meets both thresholds.

**H3 (determinism).** Two runs of the deterministic trace produce byte-identical
CSV files (equal SHA-256), and both runs satisfy H1. The latency CSV is not
subject to byte equality; both latency runs must satisfy H2.

**H4 (scale cost, exploratory).** The full trace grid finishes within 45 minutes
per run on the recorded machine. If a single cell (all three paths for one card
count, not each path separately) exceeds 15 minutes, the runner stops that run
and records "engine not viable at this size" rather than optimizing mid-run.
This is a negative result about the current per-decision snapshot cost,
reported in the same result section.

No memory threshold is set. Memory is recorded; a missing value invalidates the
run.

## Validity checks

- **V0 sample count.** Each path has exactly 500 measured samples; warm-ups are
  excluded.
- **V1 candidate scan.** The scanned-card counter equals the configured card
  count for every measured sample.
- **V2 repeatability.** The two deterministic CSVs have equal SHA-256; if they
  differ, the run is reported as non-deterministic and H3 is not supported.
- **V3 control.** C1 must meet H1. If the control fails, the C2 comparison is
  not interpretable and the result is reported as invalid, not as a scale
  regression.
- **V4 platform.** The latency CSV records `go version`, `GOOS`, `GOARCH`, and
  the CPU. On Windows, sub-millisecond percentiles are reported but not
  interpreted; the H2 thresholds are above that resolution.

## Reporting rules

- Report every cell, including contradictions and the exploratory H4 outcome.
- A negative H2 or H4 gets the same space and the same table as a supported
  hypothesis.
- Report the SHA-256 of both deterministic CSVs and the exact commands.
- Do not add `scenario=` lines; these results are not demo output.
- Do not describe the result as throughput, production capacity, or GPU
  performance. The trace is synthetic and the timing is single-process.
- The evidence page follows the Claim, Setup, Baseline, Result, Boundary,
  Reproduce structure and is linked from `evidence/README.md`.

## Runner plan

`experiments/scale-10k/main.go` is a `package main` with:

- `-out` (default `experiments/scale-10k/data/scale-10k.csv`) for the
  deterministic trace;
- `-latency-out` (default `experiments/scale-10k/data/scale-10k-latency.csv`)
  for the timing and memory rows;
- `-run` (1 or 2) recorded in the latency CSV.

The runner reuses `replay.RunPath` and the `pkg/replay` decision primitives. It
does not change `RunPath` semantics in the pre-registration commit. If the
engine cannot finish the grid within the H4 cap, that is the recorded result;
an engine optimization is a separate change with its own before/after evidence.

## Reproduce

The runner and recorded data files are in this repository.

```bash
go run ./experiments/scale-10k -run 1 \
  -out experiments/scale-10k/data/scale-10k.csv \
  -latency-out experiments/scale-10k/data/scale-10k-latency-run1.csv
go run ./experiments/scale-10k -run 2 \
  -out experiments/scale-10k/data/scale-10k-repeat.csv \
  -latency-out experiments/scale-10k/data/scale-10k-latency-run2.csv
sha256sum experiments/scale-10k/data/scale-10k.csv experiments/scale-10k/data/scale-10k-repeat.csv
go test ./experiments/scale-10k -run TestFrozenCriteria -v
```

Run the two traces sequentially, with no other CPU-heavy work, so the latency
probe is not measured under contention.
