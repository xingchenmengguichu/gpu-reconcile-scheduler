# Admission-pending queue ordering under gang and priority mixes

> Status: pre-registered ｜ frozen: 2026-12-21.
>
> This file fixes the question, inputs, arms, grid, metrics, hypotheses,
> criteria, validity checks, and reporting rules before the first run. The
> runner, recorded CSV and repeat CSV, evidence page, and pinned test are
> generated from this pre-registration. A later criterion change is a new
> pre-registration with its own commit; old results stay under the old rule.

## Question

On deterministic synthetic traces with multi-pod gang requests and uniform or
skewed priority mixes, how do five admission-pending queue ordering policies
change head-of-line blocked ticks, low-priority starvation, deadline misses,
completion, JCT, waits, throughput, tenant share, and safety invariants?

The five arms are **local models defined here**, not AdmiRL and not
implementations from any upstream scheduler. The experiment compares ordering
and queue-scan semantics inside a local tick simulator; it is not an upstream
scheduler comparison, a production queue controller, or a cluster/GPU
measurement.

## Fixed inputs

| Input | Value |
|---|---|
| Card memory | 4,096 MiB |
| Card slices | 8 |
| Cards per node | 8 |
| Card form | time-slice |
| Pod slices | 1 |
| Pod sizes | 256, 512, 1,024 MiB, drawn per pod |
| Pod duration | 2..10 ticks, drawn per pod |
| Tenant plan | five `a`, three `b`, two `c` per ten pods (target 50/30/20%) |
| Sensitive pod | pod index divisible by 10 |
| Ticks | 60 (scheduler ticks 0..59) |
| Arrival ticks | 20 (requests arrive by tick 19) |
| Hidden hold ticks | 10 (undeclared hold released at tick 10) |
| Gate | `reconcile.Gate{MarginMiB: 128, MaxAgeMillis: 0, DeclaredMaxAgeMillis: 0}` |
| Feasibility | default legacy `feasibility.Checker{}` |
| Single-pod card choice | `replay.Decide("scored", ...)` with weights 1/1/0.5 |
| Gang card choice | `gang.PlanPlacements` then `gang.ReserveWithGate` then `gang.Activate` |
| Deadline-bearing pods | 50% expected per pod, offset 10..20 ticks after arrival |
| Seeds | 1..20 fixed |

Loads:

| Load | Cards | Pods | Hidden hold (MiB) |
|---|---:|---:|---:|
| `light` | 80 | 500 | 256 |
| `medium` | 40 | 1,000 | 512 |
| `tight` | 20 | 1,000 | 512 |

Every card starts with declared free memory 4,096 MiB and measured free memory
4,096 MiB minus the load's hidden hold, with measured used memory equal to the
hold. At tick 10 the hold is released on every card with
`Directory.SetTime(10)` and `Directory.SetMeasured(free + hold, used - hold)`,
mirroring the existing replay profile. The declared view always overstates the
measured view during ticks 0..9; the reconciliation gate uses the measured
view.

### Gang mix

| Mix | Rule |
|---|---|
| `none` | every pod is one single-pod request |
| `gang25` | in each 20-pod index block, indices `base..base+4` form one 5-pod gang request; indices `base+5..base+19` are 15 single-pod requests |

For both loads, 25% of pods belong to multi-pod gangs exactly: `light` has 25
gangs (125/500 pods) and 375 single requests (400 requests total); `medium` and
`tight` each have 50 gangs (250/1,000 pods) and 750 single requests (800
requests total). A gang request is admitted all five pods or none, using the
production `pkg/gang` planning and transaction path. Gang pods share the
request's arrival tick, priority, and queue position; their individual sizes,
durations, deadlines, tenants, and sensitive flags follow their pod indices.

### Priority mix

Priority is drawn per request and all pods in a request share it.

| Mix | Rule |
|---|---|
| `uniform` | priority 0 for every request; no random draw is consumed |
| `skewed` | draw `roll = rng.Intn(100)`: 0..69 priority 0, 70..89 priority 1, 90..99 priority 2 (70/20/10%) |

### Deadline mix

For each pod, draw `roll = rng.Intn(100)`. If `roll < 50`, the pod is
deadline-bearing with `offset = 10 + rng.Intn(11)` (10..20 ticks) and
`DeadlineMillis = arrival + offset`; otherwise `DeadlineMillis = 0`. For a
request, the queue deadline is the minimum positive pod deadline (0 when no
pod in the request has one), and `latest_start = request_deadline -
max_pod_duration` when the request has a deadline. For single-pod requests,
the pod deadline and the request deadline are the same.

### Deterministic traces

For each cell `(load, gang_mix, priority_mix)` and seed `s`, one trace is
generated from `math/rand.NewSource(int64(FNV-1a-64("deadline-queue/" + load +
"/" + gang_mix + "/" + priority_mix + "/" + strconv.FormatInt(s, 10))))`.
The same trace is used by all five arms in that cell and seed; each arm starts
with a fresh directory, executor, and lease store.

Requests are generated in increasing first-pod-index order, and pod indices
run from 0 to `pods - 1` in request order. For each request:

1. If `priority_mix == "skewed"`, draw the request priority once.
2. For each pod in the request, in pod-index order, draw the size index into
   `{256, 512, 1024}`, the duration `2 + rng.Intn(9)`, the deadline roll, and
   (only when deadline-bearing) the offset `10 + rng.Intn(11)`.
3. Pod index fixes tenant (`tenantPlan[index % 10]`), sensitive flag
   (`index % 10 == 0`), ID (`pod-%04d`), and arrival. A single pod's arrival is
   `floor(index * 20 / pods)`. A gang's five pods share the arrival of the
   gang's first pod index (`base * 20 / pods`).
4. Request IDs are `req-%04d` in generation order.

The same pod set, arrival order, sizes, durations, deadlines, priorities,
gangs, and tenant assignment feed every arm in that cell and seed.

## Arms

All arms share the same `replay.Decide("scored", ...)` single-pod choice, the
same `pkg/gang` atomic gang placement/reservation path, the same gate and
feasibility checks, and the same `execute.Executor` bind/complete lifecycle.
Only pending-request ordering and the queue-scan relaxation below differ.

At each tick, after completions and arrivals, pending requests are ordered by
the arm policy. The scan walks the ordered pending list from the front and
attempts each request against the current snapshot:

- **Strict scan** (`fifo`, `priority`, `aging`, `edf`): attempt in order; on
  the first failed request, stop scanning for this tick. Admitted requests are
  removed; failed and unattempted requests stay pending for the next tick.
- **Protected-front scan** (`protected_front_model`): ordering is the same as
  `fifo`. A failed multi-pod gang request does not stop the scan: it stays
  pending at its anchored position while later unrelated requests are
  attempted. A failed single-pod request stops the scan for the tick. This is
  a local simplified model of protecting a gang at the queue front, not
  AdmiRL.

| Arm | Ordering key |
|---|---|
| `fifo` | arrival ascending, then request ID ascending |
| `priority` | priority descending, then arrival ascending, then request ID ascending |
| `aging` | `score = priority * 10 + max(0, now - arrival)`, score descending, then arrival ascending, then request ID ascending |
| `edf` | deadline-bearing requests first by request deadline ascending, then `latest_start` ascending, then arrival ascending, then request ID ascending; thereafter no-deadline requests by priority descending, arrival ascending, request ID ascending |
| `protected_front_model` | `fifo` ordering with the protected-front scan |

No production default is changed.

## Grid

| Factor | Levels | Count |
|---|---|---:|
| Load | `light`, `medium`, `tight` | 3 |
| Gang mix | `none`, `gang25` | 2 |
| Priority mix | `uniform`, `skewed` | 2 |
| Arm | `fifo`, `priority`, `aging`, `edf`, `protected_front_model` | 5 |
| Seeds | 1..20 fixed | 20 |

The full grid is 3 × 2 × 2 × 5 × 20 = 1,200 runs. Row order is load
(`light`, `medium`, `tight`), gang mix (`none`, `gang25`), priority mix
(`uniform`, `skewed`), seed ascending, then arm in table order.

## Metrics

One raw CSV row per run with columns:

```text
load, gang_mix, priority_mix, arm, seed, requests, pods,
started, completed, startup_failures, deadline_misses,
jct_p50_ticks, jct_p95_ticks, max_wait_ticks, p95_wait_ticks,
hol_blocked_ticks, low_priority_pods, low_priority_max_wait_ticks,
low_priority_starvation_count, throughput_pods_per_tick,
tenant_share_dev_pp, active_tenant_share_dev_pp, invariant_violations
```

Definitions for one run:

- `requests`: number of scheduling requests in the trace (pods for `none`;
  400 or 800 for `gang25`).
- `pods`: offered pods (`500` for `light`, `1,000` otherwise).
- `started`: pods admitted (single bind or fully activated gang) within ticks
  0..59.
- `completed`: pods whose completion tick is processed within ticks 0..59. A
  pod admitted at tick `t` with duration `d` completes at tick `t + d`; a
  completion at tick 60 is outside the horizon and not counted.
- `startup_failures`: admitted requests whose execution failed to produce a
  valid active lease (single-pod `Executor.Bind` returned an empty lease, or
  gang reserve/activate failed after planning) plus admissions that left any
  card with negative measured free memory. The gate and executor must keep
  this 0.
- `deadline_misses`: pods with `DeadlineMillis > 0` that were not completed
  within the horizon or completed after their deadline.
- `jct_p50_ticks` / `jct_p95_ticks`: completion tick minus arrival tick over
  completed pods, using the rounded-index quantile `sorted[round((n-1)q)]`
  (0-based, `math.Round`, half away from zero; 0 when there are no
  completions).
- Wait for each offered pod: `start_tick - arrival_tick` when started;
  `60 - arrival_tick` when still pending at the end of the horizon (censored
  wait to the end of tick 59). `max_wait_ticks` is the maximum over all offered
  pods; `p95_wait_ticks` is the rounded-index p95 over all offered pods.
- `hol_blocked_ticks`: number of ticks where, at the start of the admission
  scan, at least two requests were pending, the first pending request failed
  placement, and no request was admitted during that tick.
- `low_priority_pods`: offered pods with priority 0 (all pods in `uniform`).
  `low_priority_max_wait_ticks`: maximum wait over those pods (0 when none).
  `low_priority_starvation_count`: number of those pods whose wait is strictly
  greater than 15 ticks, including censored unstarted pods.
- `throughput_pods_per_tick`: `completed / 60`, rounded to three decimals.
- `tenant_share_dev_pp`: maximum absolute deviation in percentage points
  between each tenant's share of started pods and the 50/30/20 target from the
  tenant plan; 0 when no pod started. This endpoint started-pod share is
  retained from the original pre-registration.
- `active_tenant_share_dev_pp`: added by the 2026-12-21 addendum below. At the
  end of each tick after completions and admissions, compute active admitted
  pod memory per tenant in MiB, the total active memory, and the maximum
  absolute deviation in percentage points between each tenant's active-memory
  share and the 50/30/20 target; average over ticks with at least one active
  pod (0 when none).
- `invariant_violations`: total count of independent check failures:
  - I1 gate/feasibility: an admission decision must pass `Gate.Check` and
    `Checker.Check` on the pre-bind snapshot card.
  - I2 capacity: after every admission every card has non-negative free/used
    fields bounded by card memory, `MeasuredFree + MeasuredUsed == MemoryMiB`,
    `UsedSlices <= SliceCount`, and `SensitiveUsed <= MeasuredUsed`.
  - I3 gang atomicity: a successful gang admission has exactly one active
    lease per gang pod with matching placement and start tick; a failed gang
    reservation leaves live-lease count and card capacity unchanged.
  - I4 lease lifecycle: completion releases exactly one active lease; a lease
    is never completed twice; completion returns a released/terminal lease.
  - I5 request double-start: every request is admitted at most once.

Floating columns use three decimal places; counts and tick metrics are
integers.

## Hypotheses and frozen criteria

Means are arithmetic means over the 20 fixed seeds for a cell
`(load, gang_mix, priority_mix, arm)`.

- **H1 (protected front reduces head-of-line blocking vs FIFO).** In both
  `tight` / `gang25` cells (`uniform` and `skewed`), the mean
  `hol_blocked_ticks` of `protected_front_model` is strictly lower than the
  mean of `fifo`. Supported only if both cells are strictly lower.
- **H2 (aging reduces low-priority starvation vs priority).** In both `tight`
  / `skewed` cells (`none` and `gang25`), the mean
  `low_priority_starvation_count` of `aging` is strictly lower than the mean
  of `priority`. Supported only if both cells are strictly lower. Report
  `low_priority_max_wait_ticks` alongside as a secondary cost check.
- **H3 (EDF reduces deadline misses vs FIFO).** In all four `tight` load cells
  (`gang25`/`none` × `uniform`/`skewed`), the mean `deadline_misses` of `edf`
  is strictly lower than the mean of `fifo`. Supported only if all four cells
  are strictly lower. The comparison against `priority` is reported.
- **H4 (cost / negative possibility for protected front).** In both `tight` /
  `gang25` cells (`uniform` and `skewed`), the mean `deadline_misses` of
  `protected_front_model` is greater than or equal to the mean of `fifo`, i.e.
  bypassing an anchored gang does not reduce deadline misses. Supported only
  if both cells satisfy greater-than-or-equal.
- **H5 (safety and determinism).** All 1,200 runs have
  `startup_failures = 0` and `invariant_violations = 0`, and the two generated
  CSV files are byte-identical (equal SHA-256). Supported only if all hold.

All hypotheses, including negative, tied, or worse results, are reported in
the same result section. No threshold is tuned after seeing data.

## Pre-registration addendum (2026-12-21, before recorded data)

An exploratory smoke run after the initial pre-registration showed that the
original endpoint `tenant_share_dev_pp` is structurally 0 in every cell and arm
because every offered pod starts under these loads; the metric therefore
cannot distinguish ordering policies. The original metric and all H1-H5
criteria are unchanged and remain reported. One exploratory metric column,
`active_tenant_share_dev_pp`, is added to the raw CSV before the recorded
CSVs are generated, using the per-tick active admitted-memory occupancy
deviation defined under Metrics. It has no hypothesis threshold; it is
reported for every cell and arm. No arm, trace, grid, or hypothesis criterion
changes.

## Validity checks

- **V0.** The raw CSV has 1,200 data rows; every
  `(load, gang_mix, priority_mix, arm, seed)` key is unique and every one of
  the 12 cells × 5 arms × 20 seeds is present.
- **V1.** Within a cell and seed, all five arms use the same generated trace;
  only pending-request ordering and the protected-front scan differ.
- **V2.** Gate, feasibility, scoring, executor bind/complete, and
  `pkg/gang` atomic placement/reservation are shared production code paths.
- **V3.** On all `gang_mix=none` cells, `protected_front_model` has identical
  metric values to `fifo` for every seed, since the bypass rule never triggers
  without a gang.
- **V4.** `startup_failures` and `invariant_violations` are 0 in every row.
- **V5.** The recorded CSV and repeat CSV are byte-identical, and their
  `artifactmeta/v1` sidecars verify the adjacent file hashes.

## Reporting rules

- Report every load, gang mix, priority mix, arm, and seed in the raw CSV;
  tables in the evidence page use cell means and seed-paired directions.
- Report all hypotheses, including H1-H5 failures, ties, and costs.
- State that the arms are local simplified models, not AdmiRL, not an upstream
  scheduler implementation, and not a production queue controller.
- Do not add `scenario=` lines; the evidence page uses tables.
- The evidence page follows Claim, Setup, Baseline, Result, Boundary, Reproduce.
  Shared indexes and the negative-results ledger are updated by the
  maintainer, not by the experiment runner.

## Reproduce

```bash
go run ./experiments/deadline-queue \
  -out experiments/deadline-queue/data/deadline-queue.csv
go run ./experiments/deadline-queue \
  -out experiments/deadline-queue/data/deadline-queue-repeat.csv
sha256sum experiments/deadline-queue/data/deadline-queue.csv \
  experiments/deadline-queue/data/deadline-queue-repeat.csv
go test -race -count=1 ./experiments/deadline-queue
go test ./experiments/deadline-queue -run TestFrozenCriteria -v
go vet ./experiments/deadline-queue
```

Run the two passes sequentially with no other CPU-heavy work. Provenance
sidecars are written with:

```bash
go run ./experiments/internal/artifactmeta/cmd/artifactmeta -root . \
  -artifact experiments/deadline-queue/data/deadline-queue.csv \
  -runner experiments/deadline-queue \
  -command "go run ./experiments/deadline-queue -out=experiments/deadline-queue/data/deadline-queue.csv"
go run ./experiments/internal/artifactmeta/cmd/artifactmeta -root . \
  -artifact experiments/deadline-queue/data/deadline-queue-repeat.csv \
  -runner experiments/deadline-queue \
  -command "go run ./experiments/deadline-queue -out=experiments/deadline-queue/data/deadline-queue-repeat.csv"
```

## Boundary

- Synthetic deterministic trace and local tick simulator only; no cluster,
  GPU, network, real queue controller, or wall-clock measurement.
- The arms are local simplified ordering/scan models; `protected_front_model`
  is not AdmiRL and none of the arms is an upstream implementation.
- The strict scan stops at the first failed request; real schedulers may retry
  or reorder differently. The protected-front scan is a targeted relaxation
  for failed multi-pod gangs, not a general backfill algorithm.
- Single pods use the scored card choice while gangs use `gang.PlanPlacements`
  first-feasible card order and transactional reservation; this placement
  difference is constant across arms and is not isolated.
- The original tenant share metric measures endpoint started-pod count shares
  against the arrival-plan 50/30/20 targets; it is 0 in every cell because
  every offered pod starts, so it is structurally insensitive to ordering.
  The addendum metric measures transient active admitted-memory occupancy
  shares; neither metric measures service time or tenant quota enforcement.
- Priority is independent of tenant; the experiment does not model tenant
  quotas, preemption, or runtime feedback.
- Only measured-channel freshness/margin is exercised; sample age limits and
  declared freshness are disabled in the gate.
- The gate margin and hidden hold release are synthetic; no real telemetry
  noise or device failure is modeled.
- Startup failures are expected to be structurally 0 under the gate and
  executor; the grid has no declared-first-fit baseline arm.
