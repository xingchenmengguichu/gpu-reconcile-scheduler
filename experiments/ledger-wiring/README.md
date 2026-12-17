# Weighted service-ledger admission ordering

> Status: pre-registration ｜ frozen: 2026-12-15 ｜ data: none yet.
>
> This file fixes the question, inputs, arms, metrics, hypotheses, and
> thresholds before the first run. The runner, CSV, evidence page, and pinned
> test land in later commits. If a criterion changes after data exists, the
> change is a new pre-registration with its own commit; the old result is
> reported under the old criterion.
>
> Correction (2026-12-17): the original input table listed a 20-tick stale
> window, but the runner computes endpoint cumulative share only and never
> reads a stale window. The unused row was removed; criteria, runner, and data
> are unchanged.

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
  completed pods.
- `cum_share_dev_pp`: maximum absolute deviation in percentage points between
  each tenant's admitted-memory share and the 50/30/20 target.

Summary CSV columns, one row per load, arm, metric:

```text
load, arm, metric, mean, ci_low, ci_high, direction, paired_vs_fifo
```

`ci_low`/`ci_high` use a 95% percentile bootstrap over the 20 seeds (10,000
deterministic resamples). `paired_vs_fifo` is `better/ties/worse` against the
FIFO arm on the same seed for directional metrics and `-` otherwise.

## Hypotheses and frozen criteria

**H1 (fairness).** In the `tight` load, the `service_ledger` arm's mean
`cum_share_dev_pp` is at least 0.5 percentage points lower than the `fifo`
arm's mean. Supported only if the difference is at least 0.5 pp.

**H2 (completion).** In every load, the `service_ledger` arm's mean
`completed` count is at least the `fifo` arm's mean. Supported only if all
three loads meet the condition.

**H3 (determinism).** Two runs of the raw CSV and summary CSV are byte-identical
(equal SHA-256).

**H4 (exploratory, no threshold).** Report `started`, `deadline_misses`, JCT,
and `cum_share_dev_pp` for all loads and arms. A negative or flat result is
reported in the same result section; no additional threshold is pre-registered.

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

These commands are the contract for the later data commit. The runner does not
exist yet.

```bash
go run ./experiments/ledger-wiring \
  -out experiments/ledger-wiring/data/ledger-wiring.csv \
  -summary experiments/ledger-wiring/data/ledger-wiring-summary.csv
go run ./experiments/ledger-wiring \
  -out /tmp/ledger-wiring-repeat.csv \
  -summary /tmp/ledger-wiring-summary-repeat.csv
sha256sum experiments/ledger-wiring/data/ledger-wiring.csv \
  /tmp/ledger-wiring-repeat.csv \
  experiments/ledger-wiring/data/ledger-wiring-summary.csv \
  /tmp/ledger-wiring-summary-repeat.csv
go test ./experiments/ledger-wiring -run TestFrozenCriteria -v
```

Run the two passes sequentially with no other CPU-heavy work.

## Boundary

- Synthetic trace and simulator policies; no queue, scheduler, or cluster run.
- The ledger ordering runs only in this experiment; no production service
  consumes `ServiceLedger` yet.
- Tenant target shares are fixed 50/30/20; weights and half-life are policy
  inputs and were not tuned on the seeds.
- No real runtime service feedback or per-request latency is modeled.
