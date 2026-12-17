# Comparison matrix: declared, gate, and scored paths

## Claim

On the fixed three-load, 20-seed simulator matrix, the gate, gate+scored, and
gate+scored+packing arms have zero startup failures in all 60 load-seed cells,
while the declared-only arm records 2,570 startup failures in `medium` and
15,454 in `tight`. Completion is identical across arms (500/500 in `light`,
1,000/1,000 in `medium` and `tight`); the tight load shows a cost: the gate
arms average more deadline misses than declared (64.55-65.85 versus 21.35).
This is a policy-level simulation comparison, not a same-workload comparison
against an upstream scheduler.

## Setup

The experiment is pre-registered in
`experiments/comparison-matrix/README.md`. It is a simulator run of the active
reference loop; it is not a fleet, GPU, or upstream measurement.

- Loads: `light` (80 cards, 500 pods, 256 MiB hidden hold), `medium` (40 cards,
  1,000 pods, 512 MiB hold), `tight` (20 cards, 1,000 pods, 512 MiB hold).
- Fixed inputs: 4,096 MiB cards, 8 slices, 8 cards per node, one-slice pods,
  256/512/1,024 MiB pod sizes, 5:3:2 tenant plan, sensitive every 10 pods,
  60 ticks, arrival ticks 20, hidden hold 10 ticks, stale window 20 ticks,
  gate margin 128 MiB, deadline arrival + 30 ticks, seeds 1..20.
- Arms: `declared`, `gate`, `gate_scored` (packing weight 0),
  `gate_scored_packing` (packing weight 0.5).
- 3 loads × 20 seeds × 4 arms = 240 runs. The published seed-0 trace is not
  part of the matrix.

## Baseline

`declared` binds on declared fit and records a startup failure when the
measured card is short for that pod. The other three arms require the
reconciliation gate and feasibility check and differ only in card scoring.

## Result

**H1 (gate safety): supported.** Every gate arm has zero startup failures in
every load and seed. `declared` has zero failures in `light`, 2,570 total
failures in `medium` (mean 128.5 per seed, 95% bootstrap CI 117.2-140.05), and
15,454 in `tight` (mean 772.7, CI 749.05-795.95).

**H2 (completion not worse): supported.** All nine load-arm comparisons have
mean completion equal to declared: 500 in `light`, 1,000 in `medium`, 1,000 in
`tight`. The paired `completed` direction is 0 better / 20 ties / 0 worse for
every gate arm and load.

**H3 (determinism): supported.** The two sequential runs produced identical
raw and summary CSVs, matching the checked-in repeat files:

- raw SHA-256:
  `5e97115958004c2ee4436919460c7cc3df9ac37f78507df80bd984c6534ada9a`
- summary SHA-256:
  `95f2dce3b362f2a08dd2f0e8a9185984b44096245ad1752a162738ab9b32dcfa`

The fairness columns use per-tick active-memory occupancy (MiB); after the
frozen registration this was corrected from bind-tick accounting and both full
passes were rerun. The target shares are arrival-count shares from the fixed
5:3:2 tenant plan, not memory-demand shares. `light` and `medium` end with an
empty stale window, so their `stale_pp` cells are blank (undefined) rather than
0.00pp; `tight` has active pods in the window (mean stale deviation 2.86-3.20
pp across arms). Hypotheses and criteria are unchanged.

**H4 (exploratory, no threshold): reported as-is.** The packing weight changes
the path by a small amount and not in one direction:

| Load | Metric | `gate_scored` | `gate_scored_packing` |
|---|---|---:|---:|
| `light` | mean slice fill peak % | 24.63 | 24.63 |
| `medium` | mean slice fill peak % | 83.23 | 82.77 |
| `medium` | mean JCT p50 ticks | 7.40 | 7.35 |
| `tight` | mean slice fill peak % | 85.91 | 86.38 |
| `tight` | mean deadline misses | 64.55 | 65.05 |
| `tight` | mean JCT p50 ticks | 18.00 | 18.15 |

Mean startup failures are zero for all gate arms; mean completion is full for
all arms. The tight-load deadline-miss difference is a negative result for the
gate relative to declared in this trace:

| Load | Arm | Mean startup failures | Mean completed | Mean deadline misses |
|---|---|---:|---:|---:|
| `light` | `declared` / gate arms | 0 | 500 | 0 |
| `medium` | `declared` | 128.5 | 1,000 | 0 |
| `medium` | gate arms | 0 | 1,000 | 0 |
| `tight` | `declared` | 772.7 | 1,000 | 21.35 |
| `tight` | gate arms | 0 | 1,000 | 64.55-65.85 |

The full 240-row raw CSV and the per-load/arm/metric summary with bootstrap
CIs and paired directions are in `experiments/comparison-matrix/data/`.

## Boundary

- Synthetic traces and reimplemented policies; no HAMi, Volcano, Kueue, or
  KAI run and no same-workload win claim.
- The model has one node view of cards grouped by `cards_per_node`; there is no
  network fabric or topology.
- There is no idle-lease injection; idle occupancy is not a metric here.
- Startup failures are the simulator's declared-fit startup check, not a real
  OOM measurement.
- Completion is full in every arm because the horizon and capacity finish all
  pods; the gate's cost appears in deadline misses on the tight load, not in an
  advantage over declared completion.
- The results do not set a production margin or packing weight.

## Reproduce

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

Expected: 240 raw data rows, 120 summary data rows, matching SHA-256 for both
files, and `TestFrozenCriteria` PASS. Run the two passes sequentially with no
other CPU-heavy work.
