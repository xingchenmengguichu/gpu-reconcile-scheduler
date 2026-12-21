# Experiment methodology

> Status: method for the active repository ｜ last updated: 2026-12-18.
>
> Adapted from the archived `gpu-sched-helper` methodology
> (`docs/design/benchmark-methodology.md`, `experiment-methodology.md`,
> `evaluation.md`, `comparison-fairness.md`, `capacity-audit.md`) and rewritten
> for this repository. The method is shared; the archived numbers are not.

## 1. Rules

1. **Pre-register before data.** The question, inputs, grid, metrics,
   hypotheses, thresholds, validity checks, and reporting rules are committed
   before the first run. A later change is a new pre-registration with its own
   commit; old results are reported under the old criteria.
2. **Two runs for deterministic artifacts.** A deterministic CSV or JSON is
   produced twice from the same commit and compared byte for byte (SHA-256).
   Wall-clock and memory measurements are reported separately; they are not
   expected to be byte-identical.
3. **One measurement chain at a time.** During a run, do not start other
   CPU-heavy work. If the machine is shared, record that fact and prefer a
   quiet window.
4. **Same seed / same input pairing.** A mechanism on/off pair runs on the
   same seed, trace, and input. Report the paired direction count, not only
   the mean.
5. **Negative results are first-class.** A failed hypothesis gets the same
   table, explanation, and boundary as a supported one. Do not tune a
   threshold after seeing the result and call it the same experiment.
6. **Every reported number has a command and a file.** The result must be
   reproducible from the repository; a stale page is a defect.

## 2. Evidence levels

| Level | Meaning | Example |
|---|---|---|
| Deterministic demo | A fixed small scenario printed by a command | `make demo` |
| Contract model check | A bounded exhaustive abstract transition model plus property tests on production predicates; not a machine-checked proof | `experiments/contract-model` |
| Controlled sweep | A fixed grid with pre-registered criteria | `experiments/dense-capacity` |
| Statistical matrix | Multiple seeds, paired baselines, uncertainty | `experiments/comparison-matrix` |
| Real hardware anchor | One physical platform, recorded environment | `experiments/real-gap-anchor` |
| Cluster/upstream | Real cluster or pinned upstream binary | owner-gated; not run here |

The active repository reaches the first five levels (with the contract-model
check bounded and synthetic); the last is blocked on hardware and owner
approval.

## 3. Statistical protocol for multi-seed runs

- **Seeds.** Use a fixed list of seeds (default 20) and record the list in the
  pre-registration. A seed is an input, not a repetition of the same trace.
- **Paired direction.** For each seed, compare the two arms on the primary
  metric and count `better / ties / worse`. Report the counts with the means.
- **Bootstrap CI.** For a continuous metric (completion, JCT, deviation), report
  the mean and a 95% percentile bootstrap interval (10,000 resamples, resample
  seeds, deterministic RNG). For proportions, use a clustered bootstrap over
  seeds rather than treating trials as independent.
- **MDE planning heuristic.** For a paired difference with standard deviation
  \(SD\) and \(n=20\) seeds, a rough minimum detectable effect is
  \(2.8 \cdot SD / \sqrt{20}\). This is a planning aid, not a significance
  test; do not claim significance from 20/20 direction counts alone.
- **Deterministic metrics.** Counts that are exact by construction (startup
  failures in a deterministic trace, capacity invariants) are reported as exact
  counts, not as estimates.

## 4. Metrics

| Metric | Definition |
|---|---|
| Started | Pods successfully bound in the trace |
| Startup failures | Pods that bind on the declared view but fail the measured startup check |
| Completed | Pods that finish before the horizon |
| Deadline misses | Pods that finish after their deadline or never finish |
| JCT | Completion time minus arrival time, reported as p50/p95 |
| Slice fill peak | Peak used slices divided by slice capacity |
| Memory fill peak | Peak used memory divided by memory capacity |
| Idle occupancy | Card-seconds held by a live lease with no active work |
| Fairness deviation | Maximum absolute share error of measured active tenant-memory occupancy against arrival-count target shares from the tenant plan (not a memory-demand target); aggregation is defined in each experiment |
| Decision latency | Wall-clock time for one full decision over the candidate set |

The first eight are deterministic for a fixed trace and implementation; the
last is a measured quantity and is reported with its platform.

### Percentile definitions

The exact percentile method differs by metric family and is pinned by tests
rather than unified silently:

- `pkg/replay` JCT and place-tick percentiles use the floor-index quantile
  `sorted[floor((n-1)q)]`.
- Experiment trace summaries that compute their own percentiles
  (`experiments/ledger-wiring`, `experiments/scale-10k`) use the rounded-index
  quantile `sorted[round((n-1)q)]` (0-based; `math.Round`, half away from zero).
- Request-latency percentiles in `experiments/admission-load` and
  `experiments/admission-restart` use nearest-rank
  `sorted[ceil(q*n)-1]`, clamped to `[0,n-1]`.
- The upstream comparison protocol uses nearest-rank for p95 decision latency.

Changing one of these definitions changes reported values and requires a rerun
and evidence update under the methodology rules.

## 5. Baselines

- `declared-first-fit`: ignore measured memory, bind on declared fit, report a
  startup failure when the measured card is short.
- `gate-first-fit`: apply the reconciliation gate and feasibility, then bind the
  first feasible card.
- `gate-scored`: apply the gate and feasibility, then choose the highest score.
- `gate-scored-packing`: same with a packing weight.
- A comparison matrix uses the same trace, pod set, card set, and seed for every
  arm. A baseline is never tuned on the test seeds.

A simulated baseline is a mechanism comparison, not an upstream measurement.
An upstream comparison must pin image digests, chart versions, workload, and
hardware, and must use the same metric definitions.

## 6. Reporting and boundaries

- Every evidence page has Claim, Setup, Baseline (if comparative), Result,
  Boundary, Reproduce.
- State the platform for measured quantities: `go version`, `GOOS`, `GOARCH`,
  CPU, and whether the run was quiet.
- Report all cells, including contradictions. Do not add `scenario=` lines for
  experiment CSV results; those lines are reserved for the demo pins.
- State what the result does not prove: synthetic traces are not a fleet;
  one card is not a cluster; a mechanism difference is not an upstream win.
- The archived 146-class audit and 20-seed results remain archive evidence.
  If they are cited, label them with the archive commit and path.

## 7. Evidence metadata, repeat artifacts, and raw logs

- Frozen artifacts are immutable: do not rewrite a committed CSV, pinned hash,
  or log excerpt to add metadata or update a version label. Record provenance in
  a dated note and perform any refresh as a genuine new run.
- Record the source commit and date with every result; record `go version`,
  `GOOS`, `GOARCH`, `CPU`, and quiet-window status for measured/wall-clock
  quantities. Among the checked-in experiment CSVs, admission-load,
  admission-restart, and scale-10k latency files already include
  `go_version`/`goos`/`goarch`/`cpu`; deterministic simulator CSVs do not carry
  environment columns, and no checked-in CSV carries commit/date columns. Their
  frozen bytes stay unchanged and metadata is noted out-of-band; future CSVs
  should include these fields or a sidecar.
- A deterministic experiment that claims a byte-identical repeat must check in
  the repeat artifact and pin it. If the repeat artifact is missing, the page
  says so instead of copying the current file. The dense capacity/sensitivity
  pages currently record this check-in gap (G-101, 2026-12-18).
- Raw-log excerpts name the fixture/version/date that produced them. If the page
  claim is newer than the excerpt, label the excerpt historical and mark the
  refresh pending. Summary pages link the raw artifact or workflow log and do
  not present a summary as a raw transcript. The observability workflow uploads
  `observability-smoke.log` as the `observability-live-logs` artifact; the page
  currently summarizes it (G-101).
- Accepted scope is in [ADR 0005](../adr/0005-local-gap-scope.md) (Accepted);
  G-101 remains open until the DRA 1.35 excerpt and durable raw-log capture are
  refreshed or provided by genuine runs (dense repeats and metadata sidecars
  landed in ADR 0008).
