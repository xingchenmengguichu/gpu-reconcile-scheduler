# Duration-aware GPU-time service accounting

## Claim

Duration-aware GPU-time charging through the weighted `pkg/ledger.ServiceLedger`
**did not reduce** per-tick active GPU-time share deviation in the
pre-registered target cell (`tight`, `long-hetero`): **H1 is not supported**.
FIFO had the lowest mean active deviation (4.132 pp) in that cell. The
estimate-charge arm had 4.889 pp (paired 3 better / 0 ties / 17 worse against
FIFO) and the accrual arm had 6.832 pp (0/0/20 against FIFO). The estimate arm
did beat the memory-ledger arm in the same cell (4.889 vs 5.425 pp, a 0.535 pp
reduction; paired 16/0/4), but that gain did not reach the FIFO baseline.

H2 is **supported**: completion-window GPU-time deviation was not worse for
either duration-aware arm in `tight`/`long-hetero` (estimate 2.046 pp,
accrual 0.934 pp; FIFO 2.185 pp, memory ledger 2.774 pp). H3 is **supported**:
completion and deadline misses stayed within the pre-registered FIFO tolerance
in all six cells. H4 is **supported** as a negative-control scope check: in the
five non-target cells the duration-aware arms tied FIFO (the two `light` cells)
or were worse than FIFO (all contended cells); no hidden cross-cell gain
appeared. H5 is **supported**: both full passes and their checked-in repeat
files are byte-identical.

The overall result is negative for the duration-aware fairness hypothesis. The
target cell shows a trade-off rather than a win: duration-aware charging raises
completed pods and lowers deadline misses slightly (estimate 590.300 completed
/ 642.250 misses; accrual 591.100 / 645.500; FIFO 577.900 / 656.000) and
accrual improves the completion-window share (0.934 pp), but both duration
arms have higher per-tick active deviation and higher worst-tenant wait and
starvation than FIFO. These negative and mixed results are kept here, not
replaced by an exploratory metric.

## Setup

The experiment is pre-registered in
`experiments/duration-fairness/README.md`.
It is a deterministic simulator trace; no queue controller, cluster, or
production path is run.

- Grid: 3 loads × 2 duration profiles × 20 seeds × 4 arms = 480 runs.
- Loads: `light` 80 cards / 500 pods / 256 MiB hold; `medium` 40 cards /
  1,000 pods / 512 MiB hold; `tight` 20 cards / 1,000 pods / 512 MiB hold.
- Fixed inputs: 4,096 MiB cards, 8 slices, 8 cards per node, one slice per pod,
  256/512/1,024 MiB pod sizes, 50/30/20 tenant plan (`a`/`b`/`c`), ledger
  weights 5/3/2, half-life 10 ticks, 60 ticks (0..59), arrivals through tick
  19, hidden hold released at tick 10, gate margin 128 MiB, scoring weights
  1/1/0.5, deadline arrival + 30 ticks, sensitive every 10 pods, seeds 1..20.
- Duration profiles: `short-uniform` draws 2..10 ticks uniformly (same trace
  draw as `ledger-wiring`); `long-hetero` draws a 100-bucket discrete mixture:
  25% in 2..5, 30% in 6..10, 25% in 11..20, and 20% in 21..30 ticks (exact
  bucket formulas and mean 12.11 ticks are in the experiment README). The two
  profiles use the same seed, size-draw order, arrival, tenant, sensitivity,
  and deadline rules; every arm in a cell runs on the same pod slice and card
  set.
- Arms:
  - `fifo`: pending pods attempted in arrival order; no ledger.
  - `service_ledger_memory`: decay once per tick before ordering, order
    tenants by `ServiceLedger.Order`, and charge `Observe(tenant, memoryMiB)` on
    each admission. This reproduces the `ledger-wiring` memory-unit arm.
  - `service_ledger_estimate`: same ordering and decay, charging
    `memoryMiB * requested durationTicks` at admission.
  - `service_ledger_accrual`: same ordering and decay, no admission charge;
    at end of each tick after admissions, charge `Observe(tenant, activeMemory)`
    for each tenant in fixed order `a`, `b`, `c`. A pod admitted at tick `s`
    with duration `d` is charged for ticks `s..s+d-1` (truncated by the
    horizon). Decay runs at the start of each tick before ordering; end-of-tick
    accrual at tick `t` is first visible at tick `t+1`.
- Tick order: release hidden hold at tick 10; process completions; append
  arrivals; decay once for service-ledger arms; attempt pending pods; accrue
  active memory at end of tick for the accrual arm; sample end-of-tick
  metrics. All arms use the same `replay.Decide("scored", ...)` card choice,
  `Executor.Bind`, and completion path.
- Target shares: 50/30/20 are the tenant plan's arrival-count shares (five `a`,
  three `b`, two `c` per ten pods), not memory-demand or GPU-time-demand
  shares. The measured active and completion quantities are MiB-ticks
  (memory multiplied by ticks), compared against those fixed count targets.
- Metrics: `active_gpu_time_share_dev_pp` is the mean over active ticks of the
  maximum absolute tenant share deviation of end-of-tick active memory;
  `completion_gpu_time_share_dev_pp` is the maximum absolute deviation of
  completed pods' `memoryMiB * duration` shares from the targets; raw fields
  include per-tenant active and completed MiB-tick totals, `active_dev_sum_pp`,
  and `active_ticks`. The retired endpoint-only `cum_share_dev_pp` metric from
  `ledger-wiring` is not used. Worst-tenant wait uses bind minus arrival for
  started pods and 60 minus arrival for never-started pods; worst-tenant
  starvation is the maximum end-of-tick pending age.

## Baseline

`fifo` (arrival order) is the primary baseline and `service_ledger_memory` is
the memory-unit ledger baseline. Both use the identical trace, card set, gate,
feasibility check, scoring path, and bind path; the ledger arms change only
pending order and the charging rule. On `short-uniform`, the `fifo` and
`service_ledger_memory` rows reproduce the recorded
[`ledger-wiring`](ledger-wiring.md) raw CSV exactly on all shared columns:
120 of 120 baseline rows matched (`started`, `completed`, `deadline_misses`,
`jct_p50_ticks`, `jct_p95_ticks`, and `active_share_dev_pp` mapped to
`active_gpu_time_share_dev_pp`). This pins the memory-ledger baseline against
the earlier experiment rather than a reimplementation.

## Result

### Hypothesis verdicts

| Hypothesis | Verdict | Criterion outcome |
|---|---|---|
| H1 duration-aware fairness in `tight`/`long-hetero` | **Not supported** | Estimate fails against FIFO (0.757 pp worse); accrual fails against FIFO (2.700 pp worse) and memory (1.407 pp worse); estimate beats memory by 0.535 pp but not FIFO |
| H2 completion-window deviation not worse | **Supported** | All four target-cell comparisons are within the +0.5 pp tolerance; duration arms are lower than both baselines |
| H3 completion/deadline safety | **Supported** | All 24 checks across six cells pass the per-load FIFO tolerance (3 pods light, 5 pods medium/tight) |
| H4 scope/negative control | **Supported** | No duration-aware arm improves on FIFO by at least 0.5 pp in the five non-target cells; light cells tie and contended cells are worse |
| H5 determinism | **Supported** | Primary and repeat raw/summary CSVs are byte-identical with matching SHA-256 |

### Target cell: `tight` / `long-hetero`

| Arm | Active dev pp (95% CI) | Completion dev pp (95% CI) | Completed | Deadline misses | JCT p50 | JCT p95 | Throughput | Avg active | Max active | Worst wait | Worst starvation | Waiting pod ticks |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| `fifo` | 4.132 (3.818-4.462) | 2.185 (1.789-2.608) | 577.900 | 656.000 | 26.800 | 46.500 | 9.632 | 125.578 | 136.450 | 46.850 | 45.850 | 26661.250 |
| `service_ledger_memory` | 5.425 (5.109-5.759) | 2.774 (2.290-3.264) | 588.600 | 645.850 | 26.600 | 46.350 | 9.810 | 128.274 | 139.800 | 47.750 | 46.750 | 26191.500 |
| `service_ledger_estimate` | 4.889 (4.721-5.060) | 2.046 (1.751-2.315) | 590.300 | 642.250 | 26.450 | 46.300 | 9.838 | 128.828 | 139.800 | 48.250 | 47.250 | 26074.400 |
| `service_ledger_accrual` | 6.832 (6.421-7.228) | 0.934 (0.755-1.126) | 591.100 | 645.500 | 26.550 | 46.250 | 9.852 | 128.639 | 139.400 | 48.450 | 47.450 | 26117.200 |

Active-deviation paired directions (better / ties / worse against the named
baseline on the same seed): `service_ledger_memory` vs FIFO 1/0/19;
`service_ledger_estimate` vs FIFO 3/0/17 and vs memory 16/0/4;
`service_ledger_accrual` vs FIFO 0/0/20 and vs memory 4/0/16.

**H1: not supported.** The threshold is a 0.5 pp mean reduction against both
baselines. The estimate arm reduced active deviation by 0.535 pp against the
memory ledger (4.889 vs 5.425 pp; paired 16/0/4) but increased it by 0.757 pp
against FIFO (paired 3/0/17). The accrual arm was 2.700 pp worse than FIFO
and 1.407 pp worse than the memory ledger. Both duration-aware arms therefore
fail H1.

**H2: supported.** Completion-window GPU-time deviation is lower than both
baselines for both duration-aware arms: estimate 2.046 pp (10/0/10 paired vs
FIFO, 14/0/6 vs memory), accrual 0.934 pp (18/0/2 vs FIFO, 19/0/1 vs memory).
The accrual arm's completed-work balance is the clearest positive in the
target cell, but it does not rescue the per-tick active-deviation verdict.

**H3: supported.** Across all six cells, completed and deadline means stay
within the fixed FIFO tolerance. Light cells complete all 500 pods with zero
misses in every arm. Medium/short completes all 1,000 with zero misses.
In medium/long, FIFO completes 968.200 with 185.100 misses; estimate completes
969.650 with 180.950 misses; accrual completes 969.250 with 180.300 misses. In
tight/short, all arms complete 1,000; misses are 65.050 (FIFO), 64.500
(estimate), and 65.350 (accrual), all within the 5-pod tolerance. In
tight/long, completion and miss means for both duration arms improve on FIFO
(see the target table). The largest adverse H3 deviation is accrual's +0.300
misses in tight/short, inside the tolerance.

**H4: supported as a negative-control scope check.** Non-target active
deviation means (pp):

| Cell | `fifo` | `service_ledger_memory` | `service_ledger_estimate` | `service_ledger_accrual` |
|---|---:|---:|---:|---:|
| `light` / `short-uniform` | 6.359 | 6.359 | 6.359 | 6.359 |
| `light` / `long-hetero` | 8.195 | 8.195 | 8.195 | 8.195 |
| `medium` / `short-uniform` | 5.255 | 9.061 | 9.280 | 10.266 |
| `medium` / `long-hetero` | 3.908 | 5.595 | 5.647 | 6.408 |
| `tight` / `short-uniform` | 5.681 | 10.714 | 10.801 | 14.562 |

The two `light` cells tie exactly because capacity is ample and every pod is
admitted immediately, so pending order cannot matter. In every contended
non-target cell both duration-aware arms are worse than FIFO; there is no
cell where a duration-aware arm improves on FIFO by 0.5 pp. This is a negative
result for duration-aware accounting outside the target cell, and it is the
expected H4 scope outcome.

### Exploratory observations

- Completion-window deviation in the non-target cells: light cells are tied
  across arms (1.655 pp in light/short, 2.338 pp in light/long);
  medium/short is 1.279 pp in every arm; medium/long is 1.570 (FIFO), 1.703
  (memory), 1.314 (estimate), 1.214 (accrual); tight/short is 1.279 pp in
  every arm.
- In tight/long, worst-tenant wait and starvation are worse for both duration
  arms than FIFO (48.250/47.250 estimate; 48.450/47.450 accrual; FIFO
  46.850/45.850), while total `waiting_pod_ticks` is slightly lower (26,074.4
  estimate, 26,117.2 accrual vs 26,661.25 FIFO) and average/max active pods
  rise modestly. Ordering pending pods by tenant and the duration charges shift
  which pods wait longest, not only whether capacity is used. This is
  exploratory (no threshold pre-registered for waiting), and these are negative
  side effects, not claimed improvements.
- JCT p50/p95 in tight/long improve slightly for duration arms versus FIFO
  (26.45/46.30 estimate, 26.55/46.25 accrual vs 26.80/46.50), and throughput
  rises from 9.632 to 9.838/9.852 completed pods per tick.

### Determinism and provenance

Raw CSV SHA-256:
`3bbbc46b08aed4f2c53002b9315b5a812e26708c1cc58c9040b898fc5f3f061d`.
Summary CSV SHA-256:
`6350f52166140f0cbb3dee61e503a497ff7437f10331bd573c958387e5019cc1`.
Both repeat files are byte-identical to their primary files. The raw CSV has
480 data rows (481 including header); the summary has 312 data rows (313
including header). The `artifactmeta/v1` sidecar for the raw CSV records the
same SHA-256, source commit `6dc9f130fb88c247dcc36a44c82ad9b8c1aa8df5` with a
clean working tree at generation, `go1.27.5`, `windows`, `amd64`, and CPU
`Intel64 Family 6 Model 186 Stepping 2, GenuineIntel`. The summary CSV has no
separate sidecar.

## Boundary

- Synthetic policy-level trace and simulator; no queue controller, cluster,
  real GPU, wall-clock latency, or production throughput/fairness claim. Ticks
  are logical units and startup failures/OOM are not modeled.
- The duration-aware arms are experiment-local, opt-in code. No production
  default path or existing experiment changes; `pkg/ledger.ServiceLedger`
  remains an opt-in library with no production consumer.
- This is **not Ghost Occupancy**: the citation remains unresolved in
  [`docs/comparisons/related-work.md`](../docs/comparisons/related-work.md),
  and no numerical claim about that reported approach is made here.
- This is **not** the related-work duration-aware kernel-budget implementation:
  there is no launch-shape kernel-duration prediction, CUDA-event measurement,
  error reconciliation, or adaptive sampling. Pod durations are known synthetic
  trace inputs; the experiment only compares admission ordering and charging
  variants over requested duration.
- Target shares are arrival-count shares from the fixed tenant plan (five `a`,
  three `b`, two `c` per ten pods), not memory-demand or GPU-time-demand
  shares. Active and completion metrics are MiB-ticks compared to those count
  targets; a tenant with larger pods contributes more per active tick. Ledger
  weights 5/3/2 and half-life 10 are fixed policy inputs, not tuned on seeds.
- `completion_gpu_time_share_dev_pp` covers only pods completed inside the
  60-tick horizon; accrued GPU-time of unfinished pods is excluded from that
  metric and remains visible in the raw active MiB-tick columns.
- All reported floats are rounded to three decimals; recomputation from raw
  columns uses a 0.002 tolerance for last-digit rounding.

## Reproduce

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

Expected: 480 raw data rows, 312 summary data rows, the raw SHA-256
`3bbbc46b08aed4f2c53002b9315b5a812e26708c1cc58c9040b898fc5f3f061d`, the summary
SHA-256 `6350f52166140f0cbb3dee61e503a497ff7437f10331bd573c958387e5019cc1`,
matching repeat files, and `TestFrozenCriteria` PASS. Run the two passes
sequentially with no other CPU-heavy work.
