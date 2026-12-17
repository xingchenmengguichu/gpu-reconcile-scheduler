# Weighted service-ledger admission ordering

> Status: recorded ｜ frozen: 2026-12-15 ｜ data: two runs recorded 2026-12-17.
>
> This file fixes the question, inputs, arms, metrics, hypotheses, and
> thresholds before the first run. The runner, recorded CSV/repeat files,
> evidence page, and pinned test are in this repository. If a criterion changes
> after data exists, the change is a new pre-registration with its own commit;
> the old result is reported under the old criterion.
>
> Correction (2026-12-17): the original input table listed a 20-tick stale
> window, but the original runner never read a stale window; the unused row was
> removed. A post-data addendum below replaces the original endpoint-fairness
> metric and records the `Decay()` call-site fix before the rerun; the original
> H1 result is retained in the evidence page.

## Question

On the same multi-tenant trace and seeds, does ordering pending pods by the
weighted `pkg/ledger.ServiceLedger` (least weighted service per tenant first)
reduce cumulative admitted-memory share deviation compared with arrival-order
FIFO, without reducing completion?

This is a simulator experiment that wires the existing weighted service ledger
into one admission-ordering path. It is not a queue controller, a production
fairness claim, or an upstream comparison.

## Fixed inputs

| Input | Value |
|---|---|
| Card memory | 4,096 MiB |
| Card slices | 8 |
| Cards per node | 8 |
| Pod slices | 1 |
| Pod sizes | 256, 512, 1,024 MiB |
| Tenant plan | five `a`, three `b`, two `c` per ten pods (target 50/30/20%) |
| Ledger weights | `a=5`, `b=3`, `c=2` |
| Ledger half-life | 10 ticks |
| Service units | admitted pod memory in MiB |
| Sensitive every | 10 pods |
| Ticks | 60 |
| Arrival ticks | 20 |
| Hidden hold ticks | 10 |
| Gate margin | 128 MiB |
| Scoring path | `replay.Decide("scored", ...)` with weights 1/1/0.5 |
| Deadline | arrival tick + 30 ticks |
| Seeds | 1..20 (fixed) |

Loads:

| Load | Cards | Pods | Hidden hold (MiB) |
|---|---:|---:|---:|
| `light` | 80 | 500 | 256 |
| `medium` | 40 | 1,000 | 512 |
| `tight` | 20 | 1,000 | 512 |

Pods arrive uniformly over the first 20 ticks; a seeded PRNG varies pod size
and duration. Both arms use the same load, seed, pod set, and card set.

## Arms

| Arm | Policy |
|---|---|
| `fifo` | Attempt pending pods in arrival order each tick |
| `service_ledger` | Decay the ledger once per tick, order tenants with `ServiceLedger.Order`, attempt pods per tenant in arrival order, then `Observe(tenant, pod.MemoryMiB)` on each admission |

Both arms choose the card through the same shared `replay.Decide` policy and
bind through `Executor.Bind`; only the pending admission order changes.

## Metrics

This is the original 2026-12-15 metric section. The 2026-12-17 addendum below
replaces `cum_share_dev_pp` with `active_share_dev_pp`; the recorded CSV uses
the addendum schema.

Raw CSV columns, one row per run:

```text
load, seed, arm, started, completed, deadline_misses,
jct_p50_ticks, jct_p95_ticks, cum_share_dev_pp
```

- `started`: pods bound within the window.
- `completed`: pods that finished within the window.
- `deadline_misses`: deadline-bearing pods that finished after their deadline or
  never finished.
- `jct_p50_ticks` / `jct_p95_ticks`: completion time minus arrival for
  completed pods, using the rounded-index quantile `sorted[round((n-1)q)]`
  (0-based; see [experiment methodology](../../docs/architecture/experiment-methodology.md)).
- `cum_share_dev_pp`: maximum absolute deviation in percentage points between
  each tenant's admitted-memory share and the 50/30/20 target. Retired by the
  addendum: ordering cannot affect an endpoint share fixed by the tenant plan.

Summary CSV columns, one row per load, arm, metric:

```text
load, arm, metric, mean, ci_low, ci_high, direction, paired_vs_fifo
```

`ci_low`/`ci_high` use a 95% percentile bootstrap over the 20 seeds (10,000
deterministic resamples). `paired_vs_fifo` is `better/ties/worse` against the
FIFO arm on the same seed for directional metrics and `-` otherwise.

## Hypotheses and frozen criteria

**H1 (fairness, original metric, retired).** In the `tight` load, the
`service_ledger` arm's mean `cum_share_dev_pp` is at least 0.5 percentage
points lower than the `fifo` arm's mean. Supported only if the difference is
at least 0.5 pp. This is retained as the original pre-registration; the
endpoint metric is retired in the 2026-12-17 addendum, and the old result
(0.839 pp in both arms, not supported) remains reported.

**H2 (completion).** In every load, the `service_ledger` arm's mean
`completed` count is at least the `fifo` arm's mean. Supported only if all
three loads meet the condition.

**H3 (determinism).** Two runs of the raw CSV and summary CSV are byte-identical
(equal SHA-256).

**H4 (exploratory, no threshold).** Report `started`, `deadline_misses`, JCT,
and the active-occupancy deviation for all loads and arms. A negative or flat
result is reported in the same result section; no additional threshold is
pre-registered.

## Pre-registration addendum (2026-12-17, post-data)

After the first dataset was recorded, an audit found two defects and fixed
them before rerunning:

1. **Decay every tick.** The first runner called `ServiceLedger.Decay()` only
   when pending pods existed. The arm contract says once per tick. The runner
   now calls `Decay()` once per tick for the `service_ledger` arm, before any
   pending check.
2. **Replace the endpoint metric.** `cum_share_dev_pp` measured endpoint
   cumulative admitted-memory shares. Because every offered pod completes
   within the 60-tick horizon, endpoint shares are fixed by the tenant plan and
   admission ordering cannot change them; it is structurally unfalsifiable for
   this question and retired.

New pre-registered metric before the rerun:

- `active_share_dev_pp`: at the end of each tick after completions and
  admissions, compute active admitted-memory occupancy per tenant and the
  maximum absolute deviation in percentage points from the 50/30/20 target;
  `active_share_dev_pp` is the mean of that per-tick deviation over ticks with
  at least one active pod (0 when none). The target is the arrival-count share
  of the fixed tenant plan (five `a`, three `b`, two `c` per ten pods), while
  the measured quantity is active memory occupancy in MiB.

New criterion:

- **H1' (fairness replacement).** In the `tight` load, the `service_ledger`
  arm's mean `active_share_dev_pp` is at least 0.5 percentage points lower than
  the `fifo` arm's mean. Supported only if the difference is at least 0.5 pp
  (`lower_is_better`). H2, H3, and H4 remain unchanged; H3 now also checks the
  checked-in repeat CSV files.

Recorded raw CSV columns after the rerun:

```text
load, seed, arm, started, completed, deadline_misses,
jct_p50_ticks, jct_p95_ticks, active_share_dev_pp
```

## Validity checks

- **V0.** Raw CSV has 120 data rows (3 loads × 20 seeds × 2 arms); every cell
  has exactly one row per seed.
- **V1.** Both arms use the same `replay.Decide("scored", ...)` policy and the
  same trace for a given load and seed.
- **V2.** The two deterministic raw/summary CSVs have equal SHA-256; the
  bootstrap uses a fixed per-cell RNG seed.
- **V3.** `service_ledger` ordering comes from `pkg/ledger.ServiceLedger`, not
  a reimplementation.

## Reporting rules

- Report every load, arm, and seed cell in the raw CSV; the summary does not
  replace the raw file.
- Report all hypotheses, including H1/H2 failures and exploratory H4.
- State that this is a synthetic policy-level trace, not a queue controller,
  production fairness, or an upstream win.
- Do not add `scenario=` lines; the evidence page uses tables.
- The evidence page follows Claim, Setup, Baseline, Result, Boundary, Reproduce
  and is linked from `evidence/README.md` and `test/provenance`.

## Reproduce

The runner and recorded data files are in this repository.

```bash
go run ./experiments/ledger-wiring \
  -out experiments/ledger-wiring/data/ledger-wiring.csv \
  -summary experiments/ledger-wiring/data/ledger-wiring-summary.csv
go run ./experiments/ledger-wiring \
  -out experiments/ledger-wiring/data/ledger-wiring-repeat.csv \
  -summary experiments/ledger-wiring/data/ledger-wiring-summary-repeat.csv
sha256sum experiments/ledger-wiring/data/ledger-wiring.csv \
  experiments/ledger-wiring/data/ledger-wiring-repeat.csv \
  experiments/ledger-wiring/data/ledger-wiring-summary.csv \
  experiments/ledger-wiring/data/ledger-wiring-summary-repeat.csv
go test ./experiments/ledger-wiring -run TestFrozenCriteria -v
```

Run the two passes sequentially with no other CPU-heavy work.

## Boundary

- Synthetic trace and simulator policies; no queue, scheduler, or cluster run.
- The ledger ordering runs only in this experiment; no production service
  consumes `ServiceLedger` yet.
- Tenant target shares are fixed 50/30/20 arrival-count shares from the tenant
  plan, not memory-demand shares; weights and half-life are policy inputs and
  were not tuned on the seeds.
- The endpoint metric was retired as structurally insensitive to ordering; the
  active per-tick metric measures transient occupancy balance, not endpoint
  allocation. All offered pods complete within the horizon.
- No real runtime service feedback or per-request latency is modeled.
