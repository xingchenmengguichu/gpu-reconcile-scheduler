# Research corpus map (archive-only)

> Status: curated archive index ｜ last updated: 2026-12-15.
>
> The source material for this map is the archived research repository
> `gpu-sched-helper` at commit `6e7bbd63` on `r84-partition-readability`. Those
> files are not part of this repository and their numbers are not active
> evidence here. This page is an index of what exists and what may be migrated;
> it does not copy results, scores, or private material.

## Why this map exists

The archived repository contains a larger literature review and design record
than the active repository. The active repository keeps a smaller kernel and a
separate evidence chain. This map lets a thesis or paper author find archive
material without mixing archive numbers into active claims.

## Archive categories

All paths below are relative to the archived repository at `6e7bbd63`, not to
this repository.

| Category | Archive location | What it contains | Active status |
|---|---|---|---|
| Pain-point library | `docs/research/10_painpoints/` | Issue-backed pain points, lifecycle/governance cases | Archive-only; selected notes need link/date re-verification |
| Technology landscape | `docs/research/20_tech_landscape/` | Sharing forms, MIG, vGPU ecosystem, pooling | Archive-only; no active hardware claim |
| Scheduler comparisons | `docs/research/30_schedulers/` | Source-level notes on HAMi, Volcano, Kueue, KAI, kube-scheduler, DRA and others | Archive-only; active repo compares mechanisms, not upstream runs |
| Paper map and notes | `docs/research/40_papers/50_paper_map.md`; `40_papers/notes/` | Paper map and reading notes | Archive-only; citations need re-checking |
| Trends 2024-2026 | `docs/research/50_trends_2024_2026/` | Landscape and novelty scans | Archive-only |
| Cluster tuning notes | `docs/research/90_cluster_tuning/` | Interference, topology, NCCL and vGPU tuning notes | Archive-only; no real-cluster validation |
| Algorithm catalog | `docs/design/algorithm-catalog.md` | Mechanism catalogue | Indexed in [algorithm-catalog.md](algorithm-catalog.md); active status re-evaluated |
| Method and falsification | `docs/design/benchmark-methodology.md`, `experiment-methodology.md`, `falsification.md`, `comparison-fairness.md` | Pre-registration, paired comparisons, falsification rules | Method migrated to [experiment-methodology.md](../architecture/experiment-methodology.md); archive numbers remain archive-only |
| Formal model | `docs/design/system-model.md` | Predicates, invariants, composition | Migrated in form to [math-model.md](../architecture/math-model.md); active code and tests are the authority |
| Negative/weakness ledgers | `docs/design/competitive-weakness-ledger.md`, `evidence-ledger.md`, `benchmarks/results/figures/negative-map.svg` | Archived negative findings and map | Indexed as lessons only; active negative results are in [negative-results.md](../architecture/negative-results.md) |
| Upstream harness | `examples/upstream-bench/` | Archived calibration scripts/sequences/results | Harness not migrated; active protocol is in `experiments/upstream-comparison/` and runs only with owner approval |
| Figures | `benchmarks/results/figures/`; `docs/figures/architecture.svg` | SVG figures, state machines, negative map | Not migrated; redraw from active code or label the archive source |

## Migration rule

A migrated note must:

1. state the archive commit and original path;
2. re-check dates, links, and factual claims before presenting them as current;
3. not move numeric results, scores, or thresholds into active evidence pages;
4. link active code/tests/evidence when it describes active behavior; and
5. keep private infrastructure, hostnames, and credentials out of the repository.

`docs/architecture/thesis-alignment-2026-12.md` tracks the claim-level mapping
and the remaining archive-only items.
