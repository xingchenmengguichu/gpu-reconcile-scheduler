# Declared-measured gap sweep

> Status: recorded ｜ frozen: 2026-12-21 ｜ data: two runs recorded 2026-12-21.
>
> This file fixes the question, inputs, grid, metrics, hypotheses, and
> thresholds before the first recorded run. The runner, recorded CSV/repeat
> files, evidence page, and pinned test are in this repository. If a criterion
> changes after data exists, the change is a new pre-registration with its own
> commit; the old result is reported under the old criterion.

## Question

How does a growing declared-measured gap change declared-only failed binds,
gate safety, avoided failed binds, gate margin-band rejection versus
true-shortfall rejection, completion, deadline misses, and placement wait across
load and margin levels?

The sweep answers the reviewer gap-sweep request recorded in
[ADR 0019](../../docs/adr/0019-formal-contract-positioning-and-evidence-scope.md)
under the formal contract in
[formal-contract.md](../../docs/architecture/formal-contract.md). It is a
deterministic synthetic trace comparison, not a cluster, GPU, or upstream
scheduler measurement.

## Fixed inputs

| Input | Value |
|---|---|
| Card memory | 4,096 MiB |
| Card slices | 8 |
| Cards per node | 8 |
| Pod slices | 1 |
| Pod sizes | 256, 512, 1,024 MiB |
| Tenant plan | five `a`, three `b`, two `c` per ten pods (not a fairness metric here) |
| Sensitive every | 10 pods |
| Ticks | 60 |
| Arrival ticks | 20 (pods arrive uniformly by index) |
| Pod duration | seeded uniform integer 2..10 ticks |
| Deadline | arrival tick + 30 ticks |
| Fields held for the full trace | fixed hidden memory per card; no release inside the horizon |
| Scoring weights | Interference 1, Gap 1, Packing 0 |
| Seeds | 1..20 (fixed) |
| Decision clock | integer tick; no wall-clock sampling |

The trace conventions follow `pkg/replay` and the comparison-matrix runner:
cards are ordered by ID, pods are attempted in arrival/pending order, completions
occur at the start of a tick, and a pod that cannot bind stays pending and is
retried next tick. The hidden memory is held for the whole horizon (equivalent
to setting `HiddenTicks` to `Ticks` in a `replay.Config`); no frozen profile or
`pkg/replay` code is modified.

### Loads

| Load | Cards | Pods |
|---|---:|---:|
| `light` | 24 | 600 |
| `medium` | 18 | 600 |
| `tight` | 12 | 600 |

### Gap definition

Let \(M = 4096\) MiB be card memory, \(g\) a gap percentage level, and
\(B_c\) the live bound pod memory on card \(c\). The undeclared/hidden occupancy
is

```text
hidden_mib = round(M * g / 100)
```

rounded to the nearest MiB (half away from zero), so the five levels are:

| `gap_pct` | `hidden_mib` | Actual percentage |
|---:|---:|---:|
| 0 | 0 | 0.000% |
| 5 | 205 | 5.005% |
| 10 | 410 | 10.010% |
| 20 | 819 | 19.995% |
| 25 | 1,024 | 25.000% |

The declared and measured views are initialized and maintained as:

```text
DeclaredFreeMiB = M - B_c
MeasuredFreeMiB = M - hidden_mib - B_c
MeasuredUsedMiB = hidden_mib + B_c
GapMiB          = DeclaredFreeMiB - MeasuredFreeMiB = hidden_mib
```

`MeasuredFreeMiB` is treated as true free memory (the measured channel is
noiseless; the only unaccounted occupancy is the persistent hidden hold). A
declared-only fit is `DeclaredFreeMiB >= m_p` and enough free slices; measured
truth requires `MeasuredFreeMiB >= m_p` and enough free slices. Declared-only
binds fail under measured truth when at least one card passes the declared fit
but no card passes the measured startup check; the failed attempt is counted as
a startup failure attempt and the pod remains pending. Because `hidden_mib` is
held for the full trace, the gap does not close during the horizon.

Margins are \(\mu \in \{0, 64, 128, 256\}\) MiB and enter through
`reconcile.Gate{MarginMiB: mu}`; the gate uses no age check (`MaxAgeMillis=0`,
`NowMillis=0`) and all cards have no stale flag, matching the existing replay
conventions.

## Grid and arms

The full factorial is 3 loads × 5 gaps × 4 margins = **60 cells**. Each cell
runs 3 arms × 20 seeds = 60 trace runs, for 3,600 trace runs total. CSV rows are
ordered by load (`light`, `medium`, `tight`), then gap ascending, then margin
ascending.

| Arm | Policy |
|---|---|
| `declared_only` | `replay.Decide("declared", ...)`: declared fit plus the measured startup check; binds the first measured-safe declared-fit card |
| `gate` | `replay.Decide("gate", ...)`: `reconcile.Gate` with the cell margin and `feasibility.Checker`, then first feasible card by ID |
| `gate_scored` | `replay.Decide("scored", ...)` with the same gate and feasibility, then `scoring.Scorer` weights (1, 1, 0) |

Every arm uses the same pods, cards, seed, and trace for a given
`(load, gap, seed)`; margin changes only the gate arms. Packing is not an arm in
this sweep; `Packing` weight is 0.

## Metrics

One CSV row is one `(load, gap, margin)` cell aggregated over the 20 seeds.
Count columns are **sums over the 20 seeds** unless noted. A pod-tick attempt is
one pending pod evaluated at one tick; a retried pod creates a new attempt.
Percentiles are computed per seed and averaged over seeds for the cell; the CSV
also reports the number of seeds with at least one started pod
(`*_wait_seeds`). Blank cells in ratio columns mean a zero denominator, not
zero.

### Started, startup failures, and unsafe declared-only admits

| Column | Definition |
|---|---|
| `*_attempts` | All pod-tick attempts in the arm, summed over seeds |
| `*_started` | Successful binds in the arm, summed over seeds |
| `declared_only_startup_failure_attempts` | Attempts with a declared fit but no measured-safe card (the replay declared policy reports `DeclaredFit && !Admitted`); summed over seeds |
| `declared_only_startup_failed_pods` | For each seed, the number of distinct pod IDs with at least one declared startup-failure attempt; summed over seeds |
| `gate_startup_failure_attempts`, `gate_scored_startup_failure_attempts` | Attempts whose bind would fail the measured startup check; zero in this noiseless harness by construction |
| `gate_startup_failed_pods`, `gate_scored_startup_failed_pods` | Distinct pods with a measured-startup failure; zero in this harness |
| `declared_only_unsafe_admits` | Attempts where the first card in ID order satisfying the declared fit has `MeasuredFreeMiB < m_p`: the unsafe first-fit choice that the measured startup check blocks. It can exceed startup-failure attempts when a later card is measured-safe. |
| `gate_unsafe_admits`, `gate_scored_unsafe_admits` | Started pods bound to a card with `MeasuredFreeMiB < m_p`; expected zero |

### Gate rejection categories

Only gate/gate_scored attempts that do not start are classified. At the attempt
snapshot, let \(C_{\mathrm{slice}}\) be the cards with
`FreeSlices() >= pod.Slices`.

- `gate_slice_rejects` (and `gate_scored_slice_rejects`): \(C_{\mathrm{slice}}\)
  is empty.
- Otherwise let \(R_{\max} = \max_{c \in C_{\mathrm{slice}}} \mathrm{MeasuredFreeMiB}(c)\). Then:
  - `gate_true_shortfall_rejects`: \(R_{\max} < m_p\) (shortfall even with
    zero margin).
  - `gate_margin_band_rejects`: \(m_p \le R_{\max} < m_p + \mu\), equivalently
    \(R_{\max} - \mu < m_p\). This is an intentional margin-band rejection, not
    an undefined "false reject"; the naming follows the telemetry-noise region
    definitions.
  - `gate_other_rejects`: \(R_{\max} \ge m_p + \mu\) but the attempt did not
    start, or a bind failed unexpectedly; expected zero in this deterministic
    single-thread harness.

Each non-started gate attempt is counted in exactly one of those four columns.
The declared-only arms have no margin check and do not use these columns.

### Completion, deadline misses, and wait

| Column | Definition |
|---|---|
| `*_completed` | Pods whose completion tick is within the 60-tick horizon (completion tick = start tick + duration); summed over seeds |
| `*_deadline_misses` | Per seed: number of pods with a deadline minus pods completed at or before their deadline. All pods have deadline arrival + 30 ticks; never-started or never-completed pods count as misses. Summed over seeds. |
| `*_wait_p50_ticks`, `*_wait_p95_ticks` | Per seed: placement wait `start_tick - arrival_tick` for started pods, floor-index quantile `sorted[floor((n-1)*q)]` at q = 0.5 and 0.95 (the `pkg/replay` percentile rule). Cell value is the arithmetic mean over seeds with at least one start. |
| `*_wait_seeds` | Number of seeds contributing to the wait mean (20 in every cell of this grid) |

Wait is placement wait, not completion time or JCT.

### Avoided failed binds

- `gate_avoided_failed_binds = declared_only_startup_failure_attempts - gate_startup_failure_attempts`
- `gate_avoided_failed_binds_pct = 100 * gate_avoided_failed_binds / declared_only_startup_failure_attempts`
- The same two columns exist with the `gate_scored` prefix.

The denominator is explicitly `declared_only_startup_failure_attempts` (cell
sum over 20 seeds). The denominator is zero in gap-0 cells, so the percentage is
blank there; the numerator is zero and is reported as `0`, not blank. Negative
avoided counts are reported if a gate arm ever has more startup failures than
declared-only.

## Hypotheses and frozen criteria

**H1 (gap exposure).** For each load in `{light, medium, tight}`, the cell
totals `declared_only_startup_failure_attempts` are strictly increasing over gap
levels 0, 5, 10, 20: `f(0) < f(5) < f(10) < f(20)`, and `f(20) > 0`. The 25%
level is included in the grid and in all other criteria; it is excluded from
the strict ordering because 20% and 25% round to 819 and 1,024 MiB and can
collapse for 256 MiB-pod declared-fit quantization. Supported only if all three
loads meet the ordering.

**H2 (gate safety).** In every one of the 60 cells, for both `gate` and
`gate_scored`: `startup_failure_attempts = 0`, `startup_failed_pods = 0`,
`unsafe_admits = 0`, `other_rejects = 0`, and
`margin_band_rejects + true_shortfall_rejects + slice_rejects + other_rejects = attempts - started`.
Supported only if all hold.

**H3 (avoided failed binds).** In every cell where
`declared_only_startup_failure_attempts > 0` (at least one such cell must
exist), both gate arms have `avoided_failed_binds >= 0` and
`avoided_failed_binds_pct >= 95` with the denominator above. Cells with a zero
denominator are excluded from the percentage check and reported as blank.
Supported only if every positive-denominator cell meets the bound.

**H4 (margin monotonicity and start cost).**

- H4a: For every one of the 15 `(load, gap)` pairs, `gate_started` and
  `gate_scored_started` are non-increasing across margin levels
  `0, 64, 128, 256`.
- H4b: For each of `gate` and `gate_scored`, at least one `(load, gap)` pair
  has strictly fewer starts at margin 256 than at margin 0.

H4 is supported only if both H4a and H4b hold.

**H5 (completion not worse).** In every one of the 60 cells,
`gate_completed >= declared_only_completed` and
`gate_scored_completed >= declared_only_completed`. Supported only if all hold;
any failing cell is a negative result reported with the same space as a
supported claim.

**H6 (deadline misses not worse).** In every one of the 60 cells,
`gate_deadline_misses <= declared_only_deadline_misses` and
`gate_scored_deadline_misses <= declared_only_deadline_misses`. Supported only
if all hold; failing cells are reported as a negative result.

**H7 (determinism).** Two consecutive full runs produce byte-identical CSVs
(equal SHA-256), including the checked-in repeat artifact.

**H8 (exploratory scoring contrast, no threshold).** `gate_scored` versus
`gate` differences for all metrics are reported for all cells as-is. No
directional threshold is pre-registered; a flat, mixed, or negative difference
is reported without changing H1-H7.

## Validity checks

- **V0.** The CSV has exactly 60 data rows (plus header), one per
  `(load, gap, margin)` cell in the declared sort order; `seeds = 20` and
  `*_wait_seeds = 20` for every arm.
- **V1.** `gap_pct` levels are `{0, 5, 10, 20, 25}`, `hidden_mib` equals
  `round(4096 * gap_pct / 100)`, and margins are `{0, 64, 128, 256}`.
- **V2.** For fixed `(load, gap)`, `declared_only_*` columns are identical across
  margin rows (declared-only is margin-independent); all count columns are
  non-negative; the gate reject partition identity and avoided-bind formulas
  hold for every row.
- **V3.** At gap 0, `declared_only_startup_failure_attempts = 0` in every load;
  at gap 20, it is positive in every load.
- **V4.** The runner uses the production `replay.Decide`, `reconcile.Gate`,
  `feasibility.Checker`, and `scoring` paths; it does not reimplement the gate
  or scorer. The RNG is seeded per seed and no wall-clock value enters the CSV.
- **V5.** The base and repeat CSV files are byte-identical and pinned by
  `TestFrozenCriteria` / `TestRepeatArtifactMatchesFrozen`; any checked-in
  `artifactmeta/v1` sidecar verifies the adjacent artifact hash.

## Reporting rules

- Report all 60 cells. No cell is dropped, including cells that contradict a
  hypothesis or have zero declared failures.
- Report every hypothesis H1-H7 as **supported** or **not supported** with the
  observed counts against its frozen criterion. H8 is labelled exploratory and
  has no verdict threshold.
- Negative results get the same table and explanation as supported claims.
- The evidence page copies numbers from the generated CSV; all three gate
  reject columns, wait denominators, and blank-percentage rules are explained
  there.
- Do not describe the output as a production, real-GPU, fleet, or upstream
  scheduler result. The measured channel is noiseless; hidden occupancy is a
  fixed synthetic hold.
- Do not add `scenario=` lines; evidence uses tables. Do not change thresholds
  after seeing data. A later runner change requires a named pre-registration
  update and a full rerun.

## Reproduce

```bash
go run ./experiments/gap-sweep -out experiments/gap-sweep/data/gap-sweep.csv
go run ./experiments/gap-sweep -out experiments/gap-sweep/data/gap-sweep-repeat.csv
sha256sum experiments/gap-sweep/data/gap-sweep.csv experiments/gap-sweep/data/gap-sweep-repeat.csv
go test ./experiments/gap-sweep -run 'TestFrozenCriteria|TestRepeatArtifactMatchesFrozen' -v
```

The two runs are sequential; the CSV bytes must match. The frozen base is
`experiments/gap-sweep/data/gap-sweep.csv`; the checked-in repeat is
`experiments/gap-sweep/data/gap-sweep-repeat.csv`.
