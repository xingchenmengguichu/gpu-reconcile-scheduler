# Recovery comparison: pre-bind reconciliation and post-hoc reclaim

> Status: pre-registered ｜ frozen before the first recorded run.
>
> This file fixes the question, trace model, arms, metrics, hypotheses, and
> thresholds before the recorded CSV is generated. The runner, data files, and
> evidence page live in this repository. A later change is a new
> pre-registration with its own record; the old result stays under the old
> criteria.

## Question

On the same synthetic multi-tenant GPU trace and fixed seeds, how do four
occupancy-control paths compare on startup failures, transient unsafe
occupancy, recovery latency, capacity return, completion, deadline misses,
waiting, and lifecycle-contract violations?

- `declared_only` binds on the optimistic declared view and never recovers.
- `posthoc_reclaim` binds on the optimistic declared view, then a periodic
  reconciliation scan detects unsafe occupancy and evicts pods after a delay.
- `gate` rejects before bind with the measured reconciliation gate.
- `gate_contract` adds the terminal/lifecycle evidence contract: capacity is
  released and rebound only after Pod-gone and unprepare/device-release
  evidence, and missing evidence fails closed.

This is a local deterministic simulator comparison. It is not a same-workload
comparison against an upstream scheduler and not a measurement on a real GPU
or cluster.

## Caveat on `posthoc_reclaim`

`posthoc_reclaim` is **our simplified model** of a Ghost-Occupancy-style
post-hoc/multi-signal recovery approach. It is not the original authors'
implementation, and it is not a port of any recovered code. The source for
"Ghost Occupancy" is unresolved in
[related-work.md](../../docs/comparisons/related-work.md): no verifiable
citation was located on the recorded search date. This experiment therefore
makes no numerical claim about that work or its reported percentages.

## Fixed inputs

| Input | Value |
|---|---|
| Tick | One logical clock unit; the horizon is 60 ticks |
| Card memory | 4,096 MiB |
| Card slices | 8 |
| Pod slices | 1 |
| Pod sizes | 512, 1,024, 1,536, 2,048 MiB, drawn uniformly per pod |
| Pod duration | 4..10 ticks, drawn uniformly per pod |
| Arrival window | 20 ticks; pod arrivals are spread over the window and stay sorted |
| Deadline | arrival tick + 35 ticks |
| Tenant plan | 5:3:2 over ten entries by pod index |
| Sensitive pods | one in 10 pods |
| Telemetry refresh | Every 2 ticks; hidden-occupancy sample is at most 1 tick old |
| Measured sample age limit | 2 ticks (2,000 logical ms) |
| Gate margin | 512 MiB |
| Hidden occupancy window | 8 of every 16 ticks per card, phase staggered by card and seed |
| Reconcile scan period | 4 ticks (`posthoc_reclaim` only) |
| Recovery delay | 2 ticks after detection |
| Pod-gone evidence delay | 1 tick after termination |
| Unprepare/device-release evidence delay | 2 ticks after termination |
| Seeds | 1..20 (fixed) |

## Load and oversubscription levels

| Load | Cards | Pods | Hidden occupancy per card (MiB) |
|---|---:|---:|---:|
| `light` | 8 | 80 | 256 |
| `medium` | 6 | 140 | 384 |
| `heavy` | 4 | 200 | 512 |

Every load × seed × arm runs on the same generated trace: the same pod sizes,
durations, arrivals, deadlines, and per-card hidden-occupancy schedule. There
are 3 loads × 20 seeds × 4 arms = 240 runs. Seeds change the pod draws and the
hidden-phase schedule through a fixed deterministic PRNG keyed by load and
seed.

## Trace model

- **Declared view.** The scheduler's declared free memory and free slices
  follow its own committed allocation ledger. The declared view ignores hidden
  occupancy, so it is optimistic while another occupant is present.
- **Measured view.** Hidden occupancy is a periodic external occupant on each
  card. The measured channel refreshes the hidden sample every 2 ticks. The
  scheduler's own committed allocations are subtracted from the sample. A
  sample can therefore be one tick stale with respect to a hidden-pulse edge;
  the 512 MiB gate margin covers the maximum hidden pulse (at most 512 MiB).
- **Pod startup.** A pod bound by any arm starts at its bind tick only if true
  free memory (card memory minus hidden occupancy minus running pods) and free
  slices can hold it. A failed startup records one `startup_failures` event and
  leaves the pod pending for a later tick. For the declared arms, the card
  selection prefers a card where both the declared ledger and true capacity
  fit; a startup failure is recorded only when some card fits the declared
  ledger but no card fits true capacity, matching the declared-startup check
  used by the other experiments.
- **Termination.** A running pod terminates at bind tick + duration. The
  termination tick is treated as the start of the terminal lifecycle: Pod-gone
  evidence arrives 1 tick later, and unprepare/device-release evidence arrives
  2 ticks later. The pod stops consuming active memory and slices at
  termination.
- **Unprepare and release.** The non-contract arms release scheduler capacity
  immediately at termination. The contract arm keeps the slot and committed
  capacity held until unprepare evidence arrives, and fails closed if evidence
  has not arrived. At the horizon, still-held capacity stays held and is not
  counted as returned.
- **Tick order.** Arrivals are added to the pending list; telemetry refreshes
  every 2 ticks; contract evidence releases due at the tick are applied;
  natural terminations are processed; post-hoc recovery evictions and detections
  run; pending pods are admitted in fixed order; end-of-tick samples update
  occupancy, utilization, and waiting counters.

## Arms

| Arm | Admission | Recovery | Lifecycle release |
|---|---|---|---|
| `declared_only` | First card where the declared ledger and true capacity fit; otherwise recorded startup failure when declared fits | None | Immediate at termination |
| `posthoc_reclaim` | Same optimistic declared admission as `declared_only` | Periodic scan detects cards with `running pod memory + hidden > card memory`; after 2 ticks, if still unsafe, evicts pods (largest memory, newest bind, then lowest pod index) until safe | Immediate at termination and eviction |
| `gate` | `reconcile.Gate` with 512 MiB margin, sample freshness, and `feasibility.Checker` | None | Immediate at termination |
| `gate_contract` | Same pre-bind gate and feasibility as `gate` | None | Holds slot and capacity until Pod-gone and unprepare evidence are both complete; fail-closed |

`gate` and `gate_contract` call the production `reconcile.Gate` and
`feasibility.Checker`. Every arm records leases through `pkg/lease`; the
simulator supplies the trace, hidden occupancy, evidence timing, and the
post-hoc detector.

## Metrics

One CSV row per run:

```text
load,seed,arm,started,startup_failures,unsafe_occupancy_card_ticks,
recovery_events,recovery_latency_ticks,capacity_returned_mib,
utilization_pct,completed,deadline_misses,waiting_pod_ticks,
duplicate_device_violations,premature_release_violations,
duplicate_device_or_premature_release_violations
```

- `started`: pods that bound and passed the true startup check.
- `startup_failures`: startup attempts rejected by the measured/true startup
  check while the declared view said a card fit. Failed attempts leave the pod
  pending and can retry.
- `unsafe_occupancy_card_ticks`: sum over ticks and cards of one when
  `running pod memory + hidden occupancy > card memory` at the end-of-tick
  sample. It counts card-ticks, not pods or MiB.
- `recovery_events`: pods evicted by `posthoc_reclaim`; zero for other arms.
- `recovery_latency_ticks`: sum over post-hoc evictions of
  `eviction tick - first unsafe tick of that card episode`. Mean latency is
  this value divided by `recovery_events`; zero when there are no events.
- `capacity_returned_mib`: total pod memory returned to free capacity during
  the run: at termination for non-contract arms, at eviction for post-hoc
  recovery, and at unprepare evidence completion for `gate_contract`.
- `utilization_pct`: mean over ticks of running pod memory divided by total
  card memory, in percent.
- `completed`: pods that reached natural completion within the horizon.
  Evicted pods do not count as completed.
- `deadline_misses`: pods that did not complete by their deadline, including
  evicted pods and pods that never completed.
- `waiting_pod_ticks`: sum over ticks of arrived, unbound pods at end of tick.
- `duplicate_device_violations`: binds assigned to a card slot whose previous
  allocation has not completed the Pod-gone and unprepare evidence sequence
  (`bind tick < slot evidence-complete tick`); a second live assignment on one
  device slot while the prior terminal lifecycle is incomplete.
- `premature_release_violations`: capacity-release events (termination or
  eviction) that return a pod's slot and memory to the scheduler ledger before
  both Pod-gone and unprepare/device-release evidence are complete.
- `duplicate_device_or_premature_release_violations`: the sum of the two
  violation columns. The contract arm (`gate_contract`) must have zero in every
  run; the other arms do not enforce the lifecycle evidence contract.

## Hypotheses and frozen criteria

**H1 (pre-bind startup safety).**

- H1a: `gate` and `gate_contract` have zero `startup_failures` in every load
  and seed.
- H1b: `declared_only` and `posthoc_reclaim` each have at least one
  `startup_failures` event in the `heavy` load (sum over seeds > 0).

H1 is supported only if H1a and H1b hold.

**H2 (unsafe occupancy).**

- H2a: `gate` and `gate_contract` have zero `unsafe_occupancy_card_ticks` in
  every load and seed.
- H2b: mean `unsafe_occupancy_card_ticks` of `posthoc_reclaim` is at most that
  of `declared_only` in every load, and strictly less in `heavy`.

H2 is supported only if H2a and H2b hold. A higher post-hoc transient count is
reported as a negative or mixed result, not dropped.

**H3 (post-hoc recovery activity).**

- H3a: in `heavy`, summed over seeds, `posthoc_reclaim` has
  `recovery_events > 0` and `recovery_latency_ticks > 0`.
- H3b: `gate` and `gate_contract` have zero `recovery_events` in every run.

H3 is supported only if H3a and H3b hold.

**H4 (lifecycle contract).**

- H4a: `gate_contract` has zero
  `duplicate_device_or_premature_release_violations` in every load and seed.
- H4b: each of `declared_only`, `posthoc_reclaim`, and `gate` has a positive
  summed combined-violation count across all loads.

H4 is supported only if H4a and H4b hold. H4b records that the pre-bind gate
alone is not the terminal/lifecycle contract.

**H5 (safety trade-off).**

- H5a: in `heavy`, mean `waiting_pod_ticks` of both `gate` and
  `gate_contract` is greater than that of `posthoc_reclaim`.
- H5b: in `heavy`, mean `utilization_pct` of `gate_contract` is less than that
  of `declared_only`.

H5 is supported only if H5a and H5b hold. These are trade-off criteria: a
failure means the expected cost did not appear in this trace and is reported as
a negative result.

## Validity checks

- **V0.** The CSV has 240 data rows: one for every load × seed × arm cell.
- **V1.** Two sequential full runs produce byte-identical CSV files with equal
  SHA-256, including the checked-in repeat file.
- **V2.** Every `gate_contract` row has zero combined lifecycle violations; the
  test fails if any non-zero contract violation appears.
- **V3.** All arms in a load/seed cell use the same generated trace; only the
  admission, recovery, and release policy changes.

## Reporting rules

- Report all 240 rows, every load, every seed, and every arm.
- Report each hypothesis as supported or not supported, including negative
  and trade-off outcomes.
- Report per-load means and paired direction counts for the primary metrics;
  a paired direction is `better / ties / worse` against `declared_only` on the
  same seed.
- Do not describe `posthoc_reclaim` as the original Ghost Occupancy
  implementation or cite its unverified percentages.
- Do not describe this local synthetic trace as a fleet, real-GPU, or
  production result.
- Every number on the evidence page is copied from the CSV or derived from it
  by the recorded command.

## Reproduce

```bash
go run ./experiments/recovery-comparison -out experiments/recovery-comparison/data/recovery-comparison.csv
go run ./experiments/recovery-comparison -out experiments/recovery-comparison/data/recovery-comparison-repeat.csv
sha256sum experiments/recovery-comparison/data/recovery-comparison.csv experiments/recovery-comparison/data/recovery-comparison-repeat.csv
go test -race ./experiments/recovery-comparison -run 'TestFrozenCriteria|TestRepeatArtifactMatchesFrozen' -v
```

Run the two simulator passes sequentially with no other CPU-heavy work.

## Boundary

- Synthetic and deterministic: no real GPU, no cluster, no wall-clock metric.
- `posthoc_reclaim` is our simplified model of a post-hoc/multi-signal
  recovery approach, not an upstream implementation; the Ghost Occupancy
  citation remains unresolved in `docs/comparisons/related-work.md`.
- Hidden occupancy is a synthetic periodic memory occupant; it does not model
  real device failure, MIG, network, or Kubernetes scheduling.
- The simulator uses logical ticks and simplified capacity accounting; it does
  not claim production accuracy or real OOM behavior.
- The trace is fixed to the parameters above; other durations, sizes, margins,
  refresh periods, or evidence delays can change the verdicts.
