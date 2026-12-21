# Duration-aware GPU-time service accounting

> Status: pre-registered ｜ frozen: 2026-12-21 ｜ data: two runs recorded 2026-12-21.
>
> This file fixes the question, inputs, duration profiles, tick order, arms,
> metrics, hypotheses, thresholds, validity checks, and reporting rules before
> the first recorded run. The runner, recorded raw/repeat CSV files, summary
> CSV files, evidence page, and pinned test are in this repository. If a
> criterion changes after data exists, the change is a new pre-registration
> with its own commit; the old result is reported under the old criterion.

## Question

On the same synthetic multi-tenant trace and fixed seeds, does duration-aware
GPU-time accounting through the weighted `pkg/ledger.ServiceLedger` reduce
per-tick active GPU-time share deviation compared with arrival-order FIFO and
memory-unit service-ledger admission charging, without worsening
completion-window GPU-time deviation, completion, or deadline misses?

This is an experiment-local admission-ordering and charging policy comparison.
It does not change production defaults, does not add a queue controller, and
does not claim production fairness. It is not Ghost Occupancy (the citation is
unresolved in [related work](../../docs/comparisons/related-work.md)) and it is
not an implementation of the related-work duration-aware kernel-budget
mechanism (which predicts kernel duration before launch and reconciles with
asynchronous event measurements). Here pod durations are known inputs to the
synthetic trace, and the measured quantity is requested-duration GPU-time in
MiB-ticks.

## Fixed inputs

| Input | Value |
|---|---|
| Card memory | 4,096 MiB |
| Card slices | 8 |
| Cards per node | 8 |
| Pod slices | 1 |
| Pod sizes | 256, 512, 1,024 MiB, drawn uniformly per pod |
| Tenant plan | five `a`, three `b`, two `c` per ten pods (50/30/20 target shares) |
| Ledger weights | `a=5`, `b=3`, `c=2` |
| Ledger half-life | 10 ticks |
| Service units | MiB or MiB-ticks depending on the arm |
| Sensitive every | 10 pods |
| Ticks | 60 (ticks 0..59) |
| Arrival ticks | 20; pod arrival tick is `index * 20 / pod count` |
| Hidden hold ticks | 10 (`light` 256 MiB per card, `medium` and `tight` 512 MiB) |
| Gate margin | 128 MiB |
| Scoring path | `replay.Decide("scored", ...)` with weights 1/1/0.5 |
| Deadline | arrival tick + 30 ticks for every pod |
| Seeds | 1..20 (fixed) |

Loads:

| Load | Cards | Pods | Hidden hold (MiB) |
|---|---:|---:|---:|
| `light` | 80 | 500 | 256 |
| `medium` | 40 | 1,000 | 512 |
| `tight` | 20 | 1,000 | 512 |

## Duration profiles

Each pod draws its size first, then its duration, from one fixed PRNG seeded by
the seed value:

```text
size = podSizes[rng.Intn(3)]
duration = profile draw from the next PRNG draw
arrival = index * 20 / podCount
tenant = tenantPlan[index % 10]
sensitive = (index % 10 == 0)
deadline = arrival + 30
```

`short-uniform` uses `duration = 2 + rng.Intn(9)`, so durations are uniform in
2..10 ticks, matching the existing `ledger-wiring` trace.

`long-hetero` draws `bucket = rng.Intn(100)` and maps it to a discrete
mixture with a long tail up to 30 ticks:

| Bucket range | Probability | Duration | Duration range |
|---|---:|---|---|
| 0..24 | 25% | `2 + (bucket % 4)` | 2..5 |
| 25..54 | 30% | `6 + ((bucket - 25) % 5)` | 6..10 |
| 55..79 | 25% | `11 + ((bucket - 55) % 10)` | 11..20 |
| 80..99 | 20% | `21 + ((bucket - 80) % 10)` | 21..30 |

The expected duration is 12.11 ticks (the exact mean of the 100-bucket
mapping; each bucket is equally likely). The two profiles are generated
independently with the same seed rules; the size, arrival, tenant, sensitivity,
and deadline rules are identical. Every arm in a load/profile/seed cell runs on
the same generated pod slice and card set.

## Grid and arms

The grid is 3 loads × 2 duration profiles × 20 seeds × 4 arms = 480 runs.

| Arm | Pending order and ledger charge |
|---|---|
| `fifo` | Attempt pending pods in arrival order; no ledger |
| `service_ledger_memory` | Decay once per tick, order tenants by `ServiceLedger.Order`, attempt pods per tenant in pending order, `Observe(tenant, memoryMiB)` on each admission |
| `service_ledger_estimate` | Same ordering and decay, `Observe(tenant, memoryMiB * requested durationTicks)` on each admission |
| `service_ledger_accrual` | Same ordering and decay, no admission charge; at end of each tick after admissions, for each tenant in fixed order `a`, `b`, `c`, `Observe(tenant, activeMemoryMiB at end of tick)` when positive |

All arms use the same card snapshot, `replay.Decide("scored", ...)` gate and
scoring path, `Executor.Bind`, and completion processing. Only pending order
and ledger charging differ. The two baselines are `fifo` and
`service_ledger_memory`; `service_ledger_memory` reproduces the
`ledger-wiring` `service_ledger` arm on `short-uniform` cells.

## Tick order, decay, and observe

Every run uses the same tick sequence, ticks 0..59:

1. If the tick is 10, release the hidden hold on every card with `SetTime(10)`,
   adding the hold back to measured free memory and subtracting it from
   measured used memory.
2. Process completions with completion tick equal to or earlier than the
   current tick: call `Executor.Complete(leaseID, tick)`, count the completion
   and job completion time, update deadline and active accounting, and remove
   the active memory from its tenant.
3. Append pods whose arrival tick is equal to or earlier than the current tick
   to the pending list in trace order.
4. For the three `service_ledger_*` arms, call `ServiceLedger.Decay()` exactly
   once per tick, before ordering and admission, even when no pods are pending.
   The `fifo` arm has no ledger.
5. Attempt pending pods. `fifo` visits the pending list once in arrival order.
   Each `service_ledger_*` arm computes `ServiceLedger.Order(["a", "b", "c"])`
   once for the tick, then visits pending pods tenant by tenant in that order,
   preserving pending order within each tenant. Failed pods are appended to the
   next pending list in the traversal order. A pod admitted later within the
   same tick does not change that tick's tenant order.
6. On a successful admission, `Executor.Bind` opens the lease, completion is
   scheduled at `tick + duration`, and the arm-specific ledger charge is
   recorded (`memory` and `estimate` arms only; `accrual` has no admission
   charge).
7. For `service_ledger_accrual`, after all admissions for the tick, accrue
   active GPU-time for the tick: for tenants `a`, `b`, `c` in that fixed order,
   sum active memory of leases still active at the end of the tick and call
   `Observe(tenant, sum)` when the sum is positive. A pod admitted at tick `s`
   with duration `d` is active at the end of ticks `s..s+d-1` and is charged
   `d` times (or fewer if the 60-tick horizon truncates it). Decay at tick `t`
   acts on usage accrued through tick `t-1`; end-of-tick accrual at tick `t` is
   first visible to ordering at tick `t+1` after one decay step.
8. End-of-tick sample: compute active memory per tenant, active pod count,
   pending count and pending ages, active GPU-time share deviation, and
   completion-window GPU-time deviation.

Decay multiplies each tenant's usage by `2^(-1 / 10)` per tick (half-life 10
ticks). `Order` sorts ascending weighted share `usage / weight`, with tenant
name as the tie-break; zero usage therefore orders `a`, `b`, `c`.

## Tenant targets

Target shares are `a=50`, `b=30`, `c=20` percent, derived from the fixed tenant
plan counts (five, three, and two entries per ten pods). They are arrival-count
shares from the plan, not memory-demand shares and not GPU-time-demand shares.
The measured active and completed quantities are MiB-ticks (memory multiplied
by ticks), so a tenant with larger pods contributes more per active tick. The
ledger weights 5/3/2 normalize to the same 50/30/20 ratios but are fixed policy
inputs; no target is inferred from observed demand and no weight or half-life
is tuned on the seeds. This distinction is kept explicit in every result.

## Metrics

Raw CSV columns, one row per run:

```text
load, duration_profile, seed, arm, started, completed, deadline_misses,
throughput_pods_per_tick, jct_p50_ticks, jct_p95_ticks, avg_active_pods,
max_active_pods, worst_tenant_wait_ticks, worst_tenant_starvation_ticks,
waiting_pod_ticks, active_gpu_time_share_dev_pp,
completion_gpu_time_share_dev_pp, active_dev_sum_pp, active_ticks,
active_gpu_time_a_mib_ticks, active_gpu_time_b_mib_ticks,
active_gpu_time_c_mib_ticks, completed_gpu_time_a_mib_ticks,
completed_gpu_time_b_mib_ticks, completed_gpu_time_c_mib_ticks
```

- `started`: pods bound within the 60-tick window.
- `completed`: pods whose completion was processed within the 60-tick window.
- `deadline_misses`: deadline-bearing pods that finished after their deadline
  or never finished. Every pod carries a deadline.
- `throughput_pods_per_tick`: `completed / 60`.
- `jct_p50_ticks`, `jct_p95_ticks`: completion tick minus arrival tick for
  completed pods, using the rounded-index quantile
  `sorted[round((n-1)q)]` (0-based; 0 when there are no completions), matching
  `experiments/ledger-wiring` and the experiment methodology.
- `avg_active_pods`: mean end-of-tick active pod count over all 60 ticks;
  `max_active_pods`: maximum over ticks.
- `worst_tenant_wait_ticks`: for each tenant, the maximum pod wait, then the
  maximum across tenants. A started pod's wait is `bind tick - arrival tick`; a
  pod never started within the window is charged `60 - arrival tick`.
- `worst_tenant_starvation_ticks`: for each tenant, the maximum pending age
  `tick - arrival tick` observed at the end of a tick for pods still pending
  after that tick's admissions, then the maximum across tenants (0 when no pod
  is ever pending at a tick end).
- `waiting_pod_ticks`: sum over ticks of the pending pod count at the end of
  the tick.
- `active_gpu_time_share_dev_pp`: the per-tick active GPU-time share
  deviation. At the end of each tick after completions and admissions, compute
  each tenant's share of active memory MiB (equivalently MiB-ticks for that
  tick), take the maximum absolute difference from the 50/30/20 target in
  percentage points, and average over ticks with at least one active pod
  (0 when no tick has an active pod). This measures transient active occupancy
  balance, not an endpoint cumulative share.
- `completion_gpu_time_share_dev_pp`: the completion-window GPU-time share
  deviation. Each pod completed within the horizon contributes
  `memoryMiB * duration` MiB-ticks to its tenant; normalize the three tenant
  totals and take the maximum absolute difference from the 50/30/20 target in
  percentage points (0 when no pod completes). Unfinished pods are excluded.
- Raw recomputation fields: `active_dev_sum_pp` is the sum of per-tick maximum
  deviations and `active_ticks` is the number of ticks with an active pod, so
  `active_gpu_time_share_dev_pp = active_dev_sum_pp / active_ticks`;
  `active_gpu_time_*_mib_ticks` and `completed_gpu_time_*_mib_ticks` are the
  per-tenant active and completed MiB-tick totals from which the completion
  deviation and overall GPU-time shares can be recomputed. The retired
  endpoint-only `cum_share_dev_pp` metric from `ledger-wiring` is not used.

Summary CSV columns, one row per load, duration profile, arm, and metric:

```text
load, duration_profile, arm, metric, mean, ci_low, ci_high, direction,
paired_vs_fifo, paired_vs_memory
```

Summary metrics are `started`, `completed`, `deadline_misses`,
`throughput_pods_per_tick`, `jct_p50_ticks`, `jct_p95_ticks`,
`avg_active_pods`, `max_active_pods`, `worst_tenant_wait_ticks`,
`worst_tenant_starvation_ticks`, `waiting_pod_ticks`,
`active_gpu_time_share_dev_pp`, and `completion_gpu_time_share_dev_pp`.
`ci_low`/`ci_high` use a 95% percentile bootstrap over the 20 seeds (10,000
deterministic resamples seeded through FNV-1a of
`load/profile/arm/metric`). `paired_vs_fifo` and `paired_vs_memory` are
`better/ties/worse` counts against the FIFO and memory-ledger arms on the same
seed for directional metrics, and `-` otherwise.

## Hypotheses and frozen criteria

The duration-aware arms are `service_ledger_estimate` and
`service_ledger_accrual`. The baselines are `fifo` and
`service_ledger_memory`. Means are over seeds 1..20 in the named cell.

**H1 (duration-aware fairness in the target cell).** In `tight` with
`long-hetero`, each duration-aware arm's mean `active_gpu_time_share_dev_pp` is
at least 0.5 percentage points lower than each baseline's mean. Supported only
if all four arm-baseline comparisons meet the threshold. Paired direction
counts are reported alongside the means.

**H2 (completion-window GPU-time deviation not worse).** In `tight` with
`long-hetero`, each duration-aware arm's mean `completion_gpu_time_share_dev_pp`
is at most 0.5 percentage points higher than each baseline's mean. Supported
only if all four comparisons meet the tolerance.

**H3 (completion and deadline safety).** In all six load × profile cells, each
duration-aware arm has mean `completed` at least the FIFO mean minus the
per-load tolerance, and mean `deadline_misses` at most the FIFO mean plus the
per-load tolerance. The tolerance is `ceil(0.005 * offered pods)`: 3 pods for
`light` (500 offered) and 5 pods for `medium` and `tight` (1,000 offered).
Supported only if all 24 checks (6 cells × 2 arms × 2 measures) hold.

**H4 (scope and negative control).** Outside `tight` with `long-hetero`
(`light`/short-uniform, `light`/long-hetero, `medium`/short-uniform,
`medium`/long-hetero, and `tight`/short-uniform), duration-aware accounting is
not expected to produce an H1-sized gain. Supported only if no duration-aware
arm has a mean `active_gpu_time_share_dev_pp` at least 0.5 percentage points
lower than the FIFO mean in any of those five cells. Ties and negative results
in these cells are allowed and reported; an unexpected improvement is reported
as an H4 failure rather than hidden.

**H5 (determinism).** Two sequential full runs produce byte-identical raw CSV
and summary CSV files with equal SHA-256, including the checked-in repeat
files; the summary bootstrap uses a fixed per-cell RNG seed. Supported only if
both raw and summary repeat files match their primary files byte for byte.

No threshold is changed after seeing data. The 0.5 pp fairness threshold follows
the `ledger-wiring` convention; the 0.5% offered-pod safety tolerance was fixed
before the first recorded run.

## Validity checks

- **V0.** Raw CSV has 480 data rows (481 including header): one row for every
  load × duration profile × seed × arm cell, with no duplicate or missing key.
- **V1.** Every arm in a load/profile/seed cell uses the same pod slice and
  card set; only pending order and ledger charging differ.
- **V2.** On `short-uniform`, the `fifo` and `service_ledger_memory` rows
  reproduce the recorded `ledger-wiring` raw CSV cells for the shared columns
  (`started`, `completed`, `deadline_misses`, `jct_p50_ticks`, `jct_p95_ticks`,
  and `active_share_dev_pp` mapped to `active_gpu_time_share_dev_pp`).
- **V3.** The three `service_ledger_*` arms use `pkg/ledger.ServiceLedger` for
  decay, ordering, and observation; there is no reimplementation and no
  production default change.
- **V4.** The two deterministic raw and summary CSVs are byte-identical to
  their repeat files; bootstrap output is deterministic for a fixed cell key.
- **V5.** Summary means, bootstrap intervals, directions, and paired direction
  counts recompute from the raw CSV; raw recomputation columns rederive the
  deviation metrics within three-decimal recording tolerance.
- **V6.** If an `artifactmeta/v1` sidecar is present, its recorded SHA-256
  matches the adjacent raw CSV.

## Reporting rules

- Report every load, duration profile, arm, and seed cell in the raw CSV; the
  summary does not replace the raw file.
- Report all hypotheses, including H1/H2/H3/H4 failures and any light or short
  cell ties or negative results. Flat or negative results stay in the result.
- State that this is a synthetic policy-level trace, not a queue controller,
  production fairness, an upstream comparison, Ghost Occupancy, or the
  related-work kernel-budget implementation.
- Keep the tenant target definition explicit: arrival-count shares from the
  plan, not memory-demand or GPU-time-demand shares.
- Do not add `scenario=` lines; the evidence page uses tables.
- The evidence page follows Claim, Setup, Baseline, Result, Boundary, Reproduce
  and is linked from shared indexes by the repository owner.

## Reproduce

The runner and recorded data files are in this repository.

```bash
go run ./experiments/duration-fairness \
  -out experiments/duration-fairness/data/duration-fairness.csv \
  -summary experiments/duration-fairness/data/duration-fairness-summary.csv
go run ./experiments/duration-fairness \
  -out experiments/duration-fairness/data/duration-fairness-repeat.csv \
  -summary experiments/duration-fairness/data/duration-fairness-summary-repeat.csv
sha256sum experiments/duration-fairness/data/duration-fairness.csv \
  experiments/duration-fairness/data/duration-fairness-repeat.csv \
  experiments/duration-fairness/data/duration-fairness-summary.csv \
  experiments/duration-fairness/data/duration-fairness-summary-repeat.csv
go test -race -count=1 ./experiments/duration-fairness
go vet ./experiments/duration-fairness
```

Run the two passes sequentially with no other CPU-heavy work.

## Boundary

- Synthetic trace and experiment-local policies; no queue, scheduler, cluster,
  real GPU, or wall-clock measurement.
- The duration-aware arms are opt-in experiment code; `pkg/ledger.ServiceLedger`
  production defaults and all existing experiments are unchanged. No production
  service consumes the ledger.
- Not Ghost Occupancy (unresolved citation) and not the related-work
  duration-aware kernel-budget implementation. Durations are known synthetic
  inputs; there is no launch-shape duration prediction, CUDA-event measurement,
  error reconciliation, or adaptive sampling.
- Targets are arrival-count shares from the fixed tenant plan, not demand
  shares; active and completion metrics measure memory-ticks against those
  count shares. Weights and half-life are fixed policy inputs, not tuned on the
  seeds.
- `completion_gpu_time_share_dev_pp` covers only pods completed inside the
  horizon; unfinished pods' accrued GPU-time is excluded from that metric.
- All reported raw floats are rounded to three decimal places; recomputation
  from raw columns therefore uses a small three-decimal tolerance.
