# Integrated stress: gate, evidence contract, hold-safe planning, and queue ordering

> Status: pre-registered ｜ frozen: 2026-12-21.
>
> This file fixes the question, inputs, trace and telemetry formulas, arms,
> grid, oracle, metrics, hypotheses, criteria, validity checks, and reporting
> rules before the recorded CSV is generated. The runner, recorded CSV, repeat
> CSV, pinned test, and evidence page are generated from this pre-registration.
> A later criterion change is a new pre-registration with its own record; old
> results stay under the old rule.

## Question

On one deterministic local integration point that combines heterogeneous card
capacities, hidden memory and hidden slice occupancy, correlated bounded
telemetry noise, stale/future/missing/flagged/expired samples, reservation hold
windows with pre-start intervals, terminal Pod-gone/unprepare evidence delays,
and deadline-bearing pods, how do six policies compare on admission safety,
terminal lifecycle safety, pre-start hold conflicts, deadline misses,
completion, wait, utilization, idle gap, and held-capacity cost?

The experiment deliberately combines mechanisms that earlier experiments
exercised separately. It is a single synthetic integration point, not a fleet,
real GPU, cluster, upstream scheduler, or production controller measurement.
The oracle is independent of the tested policy: it reads true active memory
and slices, hidden memory and slices, sample age/faults, and terminal evidence
from the trace and runtime state rather than trusting a policy reason code.

## Fixed inputs

| Input | Value |
|---|---|
| Logical tick | 1,000 ms; `tick_millis(t) = (t + 1) * 1000` |
| Horizon | 60 ticks, indexed 0..59 |
| Card catalog | index mod 3: `small` 2,048 MiB / 4 slices; `medium` 4,096 MiB / 8 slices; `large` 6,144 MiB / 6 slices |
| Pod sizes | 256, 512, 1,024, 1,536 MiB, drawn uniformly per pod |
| Pod slices | 1 or 2, drawn uniformly per pod |
| Pod duration | 2..8 ticks, drawn uniformly per pod |
| Arrival window | 20 ticks; pod `i` arrives at `floor(i * 20 / pod_count)` |
| Reservations | every fourth pod (`i mod 4 == 0`) has requested lead 2..6 ticks; others earliest start is arrival |
| Deadlines | all pods deadline-bearing; deadline = arrival + offset; offset drawn 10..16, or replaced by 20..30 when a 50/50 draw selects the relaxed band |
| Tenant | five `a`, three `b`, two `c` per ten pods; sensitive every 10 pods |
| Seeds | fixed list 1..20 |
| Scoring weights | interference 1, gap 1, packing 0.5 |
| Feasibility | default legacy `feasibility.Checker{}` |
| Gate | `reconcile.Gate` with profile margin, profile `MaxAgeMillis`, `DeclaredMaxAgeMillis=0` (default path); `declared_only` uses `Disabled=true`, margin 0, max age 0 |
| Lease/executor | `pkg/lease.Manager` plus `pkg/execute.Executor`; contract arms opt into `RequireTerminalEvidence` on both |
| Planner | `reservation.Plan` (delegating to `placement.PlanWindows`); no topology or exact-device inventory |
| Decision clock | integer ticks; no wall-clock or network input |

### Loads

| Load | Cards | Pods |
|---|---:|---:|
| `light` | 9 | 90 |
| `medium` | 6 | 120 |
| `tight` | 4 | 160 |

Cards are ordered by index; `card-%02d` is on node `node-%d` with
`node = card_index / 4`. Card capacities are heterogeneous; the catalog cycles
`small`, `medium`, `large` by card index.

### Pod trace

The pod trace depends only on `(load, seed)`, so `moderate` and `harsh` use the
same offered workload for paired comparison. One `math/rand` generator is
seeded with FNV-1a-64 of `integrated-stress/pod/<load>/<seed>`. For pod index
`i = 0..pod_count-1`, the draws occur in this order:

1. `size = podSizes[Intn(4)]` over 256, 512, 1,024, 1,536 MiB.
2. `slices = 1 + Intn(2)`.
3. `duration = 2 + Intn(7)` (2..8 ticks).
4. `deadlineOffset = 10 + Intn(7)` (10..16 ticks).
5. `coin = Intn(2)`; if `coin == 0`, replace `deadlineOffset` with
   `20 + Intn(11)` (20..30 ticks).
6. If `i mod 4 == 0`, `lead = 2 + Intn(5)` (2..6 ticks); otherwise `lead = 0`
   and no draw is consumed.

The pod fields are:

```text
arrival   = floor(i * 20 / pod_count)
deadline  = arrival + deadlineOffset
earliest  = arrival + lead
Pod.ID    = pod-%04d
PodUID    = pod-uid-%04d
Slices    = slices
MemoryMiB = size
DurationMillis = duration * 1000
SubmitMillis   = tick_millis(arrival)
DeadlineMillis = tick_millis(deadline)
Priority  = 0
Tenant    = tenantPlan[i mod 10]
Sensitive = i mod 10 == 0
```

A pod is pending from its arrival tick until it is planned, rejected at its
deadline, or activated. `requeue` after a cancelled activation returns a pod
to the pending list for a later tick.

### Hidden memory and hidden slice occupancy

For each `(load, stress_profile, seed)`, one `math/rand` generator is seeded
with FNV-1a-64 of `integrated-stress/hidden/<load>/<profile>/<seed>`. Cards are
visited in ascending index. For each card:

- `maxMemoryUnits = hidden_memory_max_mib / hidden_memory_step_mib` (8 in both
  profiles).
- `memoryState0 = Intn(maxMemoryUnits + 1)` and
  `sliceState0 = Intn(hidden_slice_max + 1)`.
- At every tick `t >= 1`, draw two values, one step each:
  `memoryState = clamp(memoryState + Intn(3) - 1, 0, maxMemoryUnits)` and
  `sliceState = clamp(sliceState + Intn(3) - 1, 0, hidden_slice_max)`.
- `hiddenMemory[card][t] = memoryState * hidden_memory_step_mib` and
  `hiddenSlices[card][t] = sliceState`.

Hidden memory and hidden slices are absent from both the declared ledger and
measured telemetry. Hidden memory can change by at most
`hidden_memory_step_mib` per tick; hidden slices change by at most one slice
per tick. Neither the declared view nor the gate observes hidden slice
occupancy (there is no measured slice telemetry).

### Correlated bounded noise

One `math/rand` generator per `(load, stress_profile, seed)` is seeded with
FNV-1a-64 of `integrated-stress/noise/<load>/<profile>/<seed>`. At each refresh
tick (`t mod refresh_ticks == 0`), cards are visited in ascending index. Even
when the refresh is overwritten by a fault, one `NormFloat64` draw is consumed
per card. For each card:

```text
z        = clamp(NormFloat64(), -3, 3)
raw      = rho * previousRaw + (1 - rho) * noise_bias_mib
           + noise_sigma_mib * z
previousRaw = clamp(raw, -noise_bound_mib, +noise_bound_mib)
noise_mib   = clamp(round(previousRaw), -noise_bound_mib, +noise_bound_mib)
```

`round` is half away from zero; `previousRaw` starts at 0 for every card. The
worst-case absolute measurement error is bounded by `noise_bound_mib`.

### Telemetry samples and faults

At a refresh tick `t` with refresh index `r = t / refresh_ticks`, a card's
fault slot is `faultSlot = (3 * r + 5 * card_index) mod 17`:

| `faultSlot` | Fault | Effect |
|---:|---|---|
| 0 | `future` | new sample value; `sampleAtMillis = tick_millis(t) + 60000`; `sampleFlagged = false` |
| 4 | `missing` | keep previous `sampleFreeRaw` and `sampleActiveMemory`; `sampleAtMillis = 0`; `sampleFlagged = false` |
| 9 | `flagged` | new sample value; `sampleAtMillis = tick_millis(t)`; `sampleFlagged = true` |
| 13 | `expired` | new sample value; `sampleAtMillis = tick_millis(t) - max_age_millis - 1000`; `sampleFlagged = false` |
| other | fresh | new sample value; `sampleAtMillis = tick_millis(t)`; `sampleFlagged = false` |

A new sample value is computed at the start of tick `t`, before terminations
and admissions in that tick, from the card's physical active pod memory and
hidden memory at tick `t`:

```text
sampleActiveMemory = activePodMemoryMiB(card, t)
trueFreeSample     = cardMemoryMiB - sampleActiveMemory - hiddenMemory(card, t)
sampleFreeRaw      = clamp(trueFreeSample + noise_mib, 0, cardMemoryMiB)
```

`activePodMemoryMiB` counts only pods that are running at the start of the
tick. Pending reservation holds do not consume physical memory before they
start. Missing samples keep the previous raw sample and its previous
`sampleActiveMemory`; all other faults install the new raw sample.

### Decision views

At decision tick `t`, let `committedMemoryMiB` and `committedSlices` be the
sum over live (active or pending) leases on the card, and let
`now = tick_millis(t)`.

- **Declared-only arm view:** `DeclaredFreeMiB = max(0, cardMemory -
  committedMemoryMiB)`, `MeasuredFreeMiB = DeclaredFreeMiB`,
  `MeasuredUsedMiB = cardMemory - MeasuredFreeMiB`,
  `UsedSlices = committedSlices`, `MeasuredAtMillis = now`, `Stale = false`.
  Its gate is `Disabled=true`, margin 0, max age 0.
- **Gate-arm declared cache:** `DeclaredFreeMiB = max(0, cardMemory -
  committedMemoryMiB)`, `UsedSlices = committedSlices`.
- **Gate-arm measured view:**

```text
delta        = committedMemoryMiB - sampleActiveMemory
capFree      = max(0, cardMemory - committedMemoryMiB)
measuredFree = clamp(sampleFreeRaw - delta, 0, capFree)
```

  with `MeasuredUsedMiB = cardMemory - measuredFree`,
  `MeasuredAtMillis = sampleAtMillis`, `Stale = sampleFlagged`, and
  `DeclaredSampledAtMillis = 0`. The gate applies `MarginMiB = margin_mib`
  and `MaxAgeMillis = max_age_millis`; the default declared-freshness check is
  disabled (`DeclaredMaxAgeMillis = 0`).

The declared view ignores hidden memory and hidden slices, and the measured
view ignores hidden slices.

### Stress profiles

| Profile | `refresh_ticks` | `max_age_millis` | `margin_mib` | `noise_sigma_mib` | `noise_bias_mib` | `noise_rho_permille` | `noise_bound_mib` | `hidden_memory_max_mib` | `hidden_memory_step_mib` | `hidden_slice_max` | `hold_before_ticks` | `pod_gone_evidence_delay_ticks` | `unprepare_evidence_delay_ticks` |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| `moderate` | 2 | 3,000 | 256 | 32 | 16 | 500 | 112 | 256 | 32 | 1 | 2 | 1 | 2 |
| `harsh` | 3 | 3,000 | 512 | 64 | 32 | 800 | 224 | 512 | 64 | 2 | 3 | 2 | 4 |

`noise_bound_mib = 3 * noise_sigma_mib + noise_bias_mib` in both profiles.
`noise_rho` equals `noise_rho_permille / 1000` (0.5 or 0.8). The pre-registered
worst-case memory gate bound is

```text
worstCaseError = 3 * hidden_memory_step_mib + noise_bound_mib
moderate       = 3 * 32 + 112 = 208 MiB <= margin 256 MiB
harsh          = 3 * 64 + 224 = 416 MiB <= margin 512 MiB
```

where the factor 3 is the maximum accepted measured sample age in ticks
(`max_age_millis / 1000`). A gate arm that accepts a fresh sample therefore
requires true free memory to cover the pod request under the stated noise and
hidden-drift bounds. Future telemetry evolution beyond the sample age bound is
not predicted; activation revalidates freshness.

## Arms

All arms use the same trace, telemetry samples, hidden occupancy, deadlines,
scoring weights, feasibility checker, and reservation planner kernel. They
differ only in the pre-registered switches below.

| Arm | Gate | Evidence-gated release | Hold-interval-aware planning | Strict hard end | Queue order |
|---|---|---|---|---|---|
| `declared_only` | disabled; declared ledger | no | no | no | FIFO |
| `gate` | profile gate | no | no | no | FIFO |
| `gate_contract` | profile gate | yes | no | no | FIFO |
| `gate_hold_safe` | profile gate | no | yes (`RespectHoldIntervals=true`) | no | FIFO |
| `gate_queue` | profile gate | no | no | no | EDF |
| `gate_contract_hold_safe_queue` | profile gate | yes | yes (`RespectHoldIntervals=true`) | yes (`StrictHardEnd=true`) | EDF |

- **FIFO order:** arrival tick ascending, then pod index ascending.
- **EDF order:** deadline tick ascending, then latest start
  (`deadline_tick - duration_ticks`) ascending, then arrival tick ascending,
  then pod index ascending.
- **Evidence-gated release (`contract`):** `execute.Executor.RequireTerminalEvidence`
  and `lease.Manager.SetRequireTerminalEvidence(true)` are enabled. An active
  lease is released only by `CompleteWithEvidence` after both `PodGone` and
  `DeviceReleased` evidence are observed. Missing evidence fails closed.
- **Hold-interval-aware planning:** `reservation.Plan` receives
  `RespectHoldIntervals=true` so a candidate booking must fit across its full
  pre-start hold and execution interval `[max(now, start - holdBefore),
  start + duration)`.
- **Strict hard end:** combined arm passes `StrictHardEnd=true`; planning
  copies of active leases carry their scheduled hard end
  (`StartMillis + DurationMillis`) so legacy projection can free at the hard
  end while strict projection keeps an active lease blocking until terminal
  evidence.

### Planning pass

At each tick `t`, after telemetry refresh, directory rebuild, evidence releases
and natural terminations, and arrivals:

1. Pending pods are ordered by the arm's queue order.
2. `planningLeases` are copies of live leases; each active lease copy gets
   `HardEndMillis = StartMillis + DurationMillis`.
3. `plannerInventory` cards are built for `lease.EffectiveCard`: for gate arms,
   `UsedSlices = 0`, `DeclaredFreeMiB = cardMemoryMiB`, and
   `MeasuredFreeMiB = clamp(measuredEffective + overlays, 0, cardMemoryMiB)`,
   where `measuredEffective` is the gate-arm measured view above and
   `overlays` sums memory of live leases for which
   `lease.OverlaysCardSnapshot(lease, card.sampleAtMillis)` is true. For
   `declared_only`, `UsedSlices = 0`, `DeclaredFreeMiB = cardMemoryMiB`,
   `MeasuredFreeMiB = cardMemoryMiB`, `MeasuredAtMillis = now`, and
   `Stale = false`. The production `lease.EffectiveCard` therefore recovers the
   declared ledger free `cardMemory - committedMemory` and the measured free
   view for the timeline.
4. For each pending pod in queue order, the runner calls
   `reservation.Plan` with one request:
   - `EarliestStartMillis = tick_millis(earliest)`
   - `DurationMillis = duration_ticks * 1000`
   - `HoldBeforeMillis = hold_before_ticks * 1000`
   - `SearchHorizonMillis = max(0, 60 * 1000 - now)` (no call when non-positive)
   - `Gate` as in the arm table; `Checker = feasibility.Checker{}`
   - `Scorer = scoring.Scorer{Weights: {Interference: 1, Gap: 1, Packing: 0.5}}`
   - `Inventory`, `Leases`, and `Commitments` built from scheduled bookings
     in state `planned` as half-open `[tick_millis(holdStartTick),
     tick_millis(endTick))`
   - `RespectHoldIntervals` and `StrictHardEnd` as in the arm table.
5. A returned booking must align to ticks with `startTick >= t`,
   `holdStartTick >= t`, `holdStartTick <= startTick < endTick <= 59`, and a
   known card. Invalid returns are counted as oracle invariant violations and
   planning rejects. An accepted booking gets an occupancy interval
   `[holdStartTick, endTick)` and is added to commitments for later pods in
   the same tick. A failed `reservation.Plan` call leaves the pod pending.

### Activation and hold conflicts

At tick `t`, planned bookings with `startTick <= t` are considered in
`startTick`, then pod-index order. For gate arms, the runner rechecks
`reconcile.Gate` and `feasibility.Checker` against the current decision view
(live leases before this bind) using the same profile margin and max age. A
rejection increments `activation_gate_rejects`, cancels the booking, removes
its occupancy interval, and returns the pod to pending for a later tick.
Otherwise `execute.Executor.Bind` creates the active lease; a zero lease
increments `bind_failures` and cancels the booking. Success activates the pod,
records the oracle accept classification below, allocates first-free slice
slots, and updates true active memory and slices.

**Pre-start hold-conflict oracle.** Every accepted booking contributes an
occupancy interval `[holdStartTick, endTick)` on its card with the pod's
slices and memory. For each newly accepted booking, the oracle checks every
tick `u` in its pre-start interval `[holdStartTick, startTick)`: adding the
booking's slices/memory to all other active booking intervals covering `u` on
the same card must not exceed the card's declared `sliceCount` or
`memoryMiB`. One conflict is counted per booking if any pre-start tick
exceeds either capacity. Cancelled bookings remove their interval. Execution
intervals are outside this pre-start check; the planner itself enforces
execution-window capacity.

### Termination and terminal evidence

A pod that activates at tick `startTick` has `endTick = startTick + duration`
and completes naturally at the start of tick `endTick` if `endTick < 60`.
Completion increments `completed`; the pod becomes `completed` and leaves
active physical occupancy.

- **Non-contract arms:** the runner releases the lease immediately with
  `execute.Executor.Complete(leaseID, now)`. Slice slots become free with
  `evidenceCompleteTick = terminationTick + max(podGoneDelay,
  unprepareDelay)`. Because every termination occurs before the evidence
  completion tick when delays are positive, each termination increments
  `premature_release_violations`.
- **Contract arms:** the lease remains active and capacity stays held. Pod-gone
  evidence is due at `terminationTick + pod_gone_evidence_delay_ticks` and
  device-release/unprepare evidence at
  `terminationTick + unprepare_evidence_delay_ticks`. When both are observed at
  the later due tick, the runner calls
  `execute.Executor.CompleteWithEvidence` with
  `TerminalEvidence{PodGone: true, DeviceReleased: true, ObservedAtMillis:
  tick_millis(t)}`. Slots remain occupied until that release; capacity held
  after termination is counted as `evidence_held_mib_ticks`. A release due
  beyond tick 59 remains held at the horizon.
- **Duplicate-rebind oracle:** each card has `sliceCount` slice slots. Each
  activation takes the first `pod.Slices` free slots. A chosen slot whose
  `evidenceCompleteTick > activationTick` was freed before its terminal
  evidence was complete; one `duplicate_rebind_violations` is counted for that
  activation if any chosen slot has that property. Contract arms keep freed
  slots occupied until evidence, so they cannot reuse them early.

### Deadline rejection

After activation in tick `t`, any planned booking or pending pod whose
deadline tick is `<= t` is removed: a planned booking is cancelled and its
interval removed; the pod becomes `rejected` and increments
`deadline_rejections`. Running pods are not killed at the deadline; a late
completion is a deadline miss.

## Grid and row order

The grid is 3 loads × 2 stress profiles × 20 seeds × 6 arms = **720 runs**.
Row order is load (`light`, `medium`, `tight`), stress profile (`moderate`,
`harsh`), seed ascending 1..20, then arm in the arm-table order. Each run
produces one CSV row.

## Independent oracle and metrics

One CSV row is one run. Counts are exact integers for the deterministic run;
percentages and wait percentiles are formatted to three decimals; blank wait
cells occur only if `started = 0`.

### Admission-safety oracle

At an accepted activation, before adding the pod's true occupancy:

```text
trueFreeMemory = cardMemoryMiB - activePodMemoryMiB - hiddenMemory(card, t)
trueFreeSlices = sliceCount - activePodSlices - hiddenSlices(card, t)
```

- `unsafe_memory_accepts`: activations with
  `trueFreeMemory < pod.MemoryMiB`.
- `unsafe_slice_accepts`: activations with
  `trueFreeSlices < pod.Slices`.
- `margin_band_accepts`: gate-arm activations with
  `pod.MemoryMiB <= trueFreeMemory < pod.MemoryMiB + margin_mib`
  (not counted for `declared_only`, whose effective margin is 0).
- Sample classification at decision time:
  `future` if `sampleAtMillis > now`; else `missing` if
  `sampleAtMillis <= 0`; else `flagged` if `sampleFlagged`; else `expired`
  if `now - sampleAtMillis > max_age_millis`; else `fresh`.
  - `future_accepts` counts activations on a `future` card.
  - `stale_accepts` counts activations on `missing`, `flagged`, or `expired`
    cards; it equals `missing_accepts + flagged_accepts + expired_accepts`.
- `unsafe_memory_card_ticks` and `unsafe_slice_card_ticks`: end-of-tick count
  over cards where active pod memory + hidden memory exceeds card memory, or
  active pod slices + hidden slices exceeds card slice count, respectively.

### Lifecycle and hold oracle

- `prestart_hold_conflicts` as defined above; independent of the planner's
  reason codes.
- `premature_release_violations`: one per non-contract termination released
  before
  `terminationTick + max(pod_gone_evidence_delay_ticks,
  unprepare_evidence_delay_ticks)`; zero for contract arms by construction of
  the evidence-gated path.
- `duplicate_rebind_violations` as defined above.
- `oracle_invariant_violations`: unexpected planner/lease/executor state
  errors, including invalid booking times, non-planned activation surprises,
  lease transition failures, or insufficient free oracle slots. Expected zero
  in every row.

### Completion, deadline, wait, and cost metrics

- `attempts`: calls to `reservation.Plan`, one per pending pod considered at a
  tick. `attempts = planned_bookings + planning_rejects`.
- `planned_bookings`: accepted bookings (including later cancelled bookings).
- `planning_rejects`: failed or invalid `reservation.Plan` calls.
- `started`: activations that bound an active lease.
- `completed`: pods whose natural termination tick is processed in ticks 0..59.
- `deadline_misses`: pods not completed at a completion tick `<= deadlineTick`
  within the horizon; rejected, never-started, still-active, and late-completing
  pods count as misses.
- `deadline_rejections`: pending or planned pods removed when
  `tick >= deadlineTick`.
- `activation_gate_rejects`: activation-time gate/feasibility rejections.
- `bind_failures`: `execute.Executor.Bind` returned a zero lease at activation.
- `waiting_pod_ticks`: sum over ticks of arrived pods whose status is pending
  or planned at end of tick (not yet active and not terminal).
- `wait_p50_ticks`, `wait_p95_ticks`: floor-index quantiles
  `sorted[floor((n - 1) * q)]` at `q = 0.5` and `q = 0.95` over
  `activationTick - arrivalTick` for started pods; blank when `started = 0`.
- `utilization_pct`: mean over the 60 ticks of total active pod memory divided
  by total card memory, in percent.
- `prestart_hold_mib_ticks`: end-of-tick sum over planned bookings with
  `holdStartTick <= tick < startTick` of the pod's memory times one tick.
- `evidence_held_mib_ticks`: end-of-tick sum over pending contract releases of
  pod memory times one tick.
- `capacity_held_mib_ticks = prestart_hold_mib_ticks +
  evidence_held_mib_ticks`.
- `idle_gap_mib_ticks`: end-of-tick sum over cards of
  `max(0, cardMemory - activePodMemory - hiddenMemory - prestartHeldMemory -
  evidenceHeldMemory)`.

### CSV schema

```text
load,stress_profile,seed,arm,cards,pods,ticks,
noise_sigma_mib,noise_bias_mib,noise_rho_permille,noise_bound_mib,
margin_mib,max_age_millis,refresh_ticks,hold_before_ticks,
pod_gone_evidence_delay_ticks,unprepare_evidence_delay_ticks,
hidden_memory_max_mib,hidden_memory_step_mib,hidden_slice_max,
attempts,planned_bookings,planning_rejects,started,completed,
deadline_misses,deadline_rejections,unsafe_memory_accepts,
unsafe_slice_accepts,stale_accepts,future_accepts,missing_accepts,
flagged_accepts,expired_accepts,margin_band_accepts,
prestart_hold_conflicts,premature_release_violations,
duplicate_rebind_violations,activation_gate_rejects,bind_failures,
unsafe_memory_card_ticks,unsafe_slice_card_ticks,waiting_pod_ticks,
wait_p50_ticks,wait_p95_ticks,utilization_pct,idle_gap_mib_ticks,
prestart_hold_mib_ticks,evidence_held_mib_ticks,
capacity_held_mib_ticks,oracle_invariant_violations
```

`margin_mib` and `max_age_millis` are 0 for `declared_only` (gate disabled)
and equal the profile values for the five gate arms. All other profile columns
equal the table values for every arm.

## Baseline

- `declared_only` is the optimistic baseline: it trusts the declared ledger,
  ignores measured telemetry and hidden occupancy, releases capacity
  immediately, and uses FIFO ordering.
- `gate` is the primary gate-only baseline: measured reconciliation gate,
  feasibility, FIFO ordering, legacy hold planning, and immediate release.
- `gate_contract` adds only the evidence-gated terminal lifecycle.
- `gate_hold_safe` adds only hold-interval-aware planning.
- `gate_queue` adds only EDF queue ordering.
- `gate_contract_hold_safe_queue` is the combined arm with all three opt-in
  mechanisms; it is compared with `gate` for the combined-safety and cost
  trade-off.

Every arm in a `(load, stress_profile, seed)` cell uses the same card set,
pod trace, hidden occupancy schedule, noise schedule, fault schedule, and
deadline assignment.

## Hypotheses and frozen criteria

**H1 (pre-bind gate safety versus the declared-only contrast).**

- **H1a:** In every run of every gate arm (`gate`, `gate_contract`,
  `gate_hold_safe`, `gate_queue`, `gate_contract_hold_safe_queue`),
  `unsafe_memory_accepts = 0`, `stale_accepts = 0`, and `future_accepts = 0`.
- **H1b:** Across the grid, `declared_only` has
  `sum(unsafe_memory_accepts) > 0` and
  `sum(stale_accepts + future_accepts) > 0`.
- **H1c (pre-registered negative exposure, reporting/validity):** the gate
  cannot observe hidden slice occupancy (no measured slice telemetry), so
  every gate arm is expected to have positive aggregate
  `unsafe_slice_accepts`; hidden-slice unsafe accepts are reported separately
  and are not claimed as gate safety. H1 is supported only if H1a and H1b
  hold; H1c must be observed as positive to show the hidden-slice factor was
  active.

**H2 (terminal evidence contract).**

- **H2a:** In every run of both contract arms (`gate_contract`,
  `gate_contract_hold_safe_queue`),
  `premature_release_violations = 0` and
  `duplicate_rebind_violations = 0`.
- **H2b:** Each non-contract arm (`declared_only`, `gate`, `gate_hold_safe`,
  `gate_queue`) has positive summed `premature_release_violations` across the
  grid, and at least one non-contract arm has positive summed
  `duplicate_rebind_violations`.

H2 is supported only if H2a and H2b hold.

**H3 (hold-interval-aware planning).**

- **H3a:** In every run of both hold-safe arms (`gate_hold_safe`,
  `gate_contract_hold_safe_queue`), `prestart_hold_conflicts = 0`.
- **H3b:** Pooled across the non-hold-safe arms (`declared_only`, `gate`,
  `gate_contract`, `gate_queue`), summed `prestart_hold_conflicts > 0`.

H3 is supported only if H3a and H3b hold. A zero legacy conflict count is
reported as a negative result rather than hidden.

**H4 (EDF queue ordering: deadline benefit and wait cost).**

- **H4a:** In each stress profile at load `tight`, summed over the 20 seeds,
  `gate_queue` has `deadline_misses <= gate`, and at least one of the two
  profiles has strictly fewer deadline misses.
- **H4b (pre-registered cost):** pooled over both `tight` profiles and the 20
  seeds, `gate_queue` has `waiting_pod_ticks >= gate` (the queue may trade
  wait for deadline priority). All other cost metrics and paired directions
  are reported without a directional threshold.

H4 is supported only if H4a and H4b hold. A lower deadline count with lower
wait, or no deadline benefit, is reported as a negative or mixed result under
the frozen criteria.

**H5 (combined arm preserves all guarantees at a capacity-held cost).**

- **H5a:** In every run of `gate_contract_hold_safe_queue`,
  `unsafe_memory_accepts = 0`, `stale_accepts = 0`, `future_accepts = 0`,
  `premature_release_violations = 0`, `duplicate_rebind_violations = 0`, and
  `prestart_hold_conflicts = 0`.
- **H5b (pre-registered trade-off):** pooled over the grid,
  `gate_contract_hold_safe_queue` has strictly greater
  `capacity_held_mib_ticks` than `gate`, and its pooled `completed` is at most
  `gate`'s pooled `completed`.

H5 is supported only if H5a and H5b hold. All cost metrics (completion,
deadline misses, wait, utilization, idle gap, held capacity) are reported for
all arms regardless of verdict.

## Validity checks

- **V0.** The CSV has 720 data rows plus the header, one row for every
  `(load, stress_profile, seed, arm)` key in the declared order; all 720 keys
  are unique; every one of the 3 × 2 × 6 cells has 20 seeds.
- **V1.** Header equals the schema above; parameters equal the fixed-input
  tables for every row (`declared_only` margin/max age 0; gate arms profile
  values; card and pod counts match the load table).
- **V2.** Per-row arithmetic identities: `attempts = planned_bookings +
  planning_rejects`; `capacity_held_mib_ticks = prestart_hold_mib_ticks +
  evidence_held_mib_ticks`; `stale_accepts = missing_accepts +
  flagged_accepts + expired_accepts`; `started <= planned_bookings`;
  `completed <= started`; `deadline_misses <= pods`;
  `deadline_rejections <= pods`; `unsafe_memory_accepts <= started`;
  `unsafe_slice_accepts <= started`; `stale_accepts + future_accepts <=
  started`; `premature_release_violations <= completed`;
  `duplicate_rebind_violations <= started`; `prestart_hold_conflicts <=
  planned_bookings`; `oracle_invariant_violations = 0`; wait percentiles are
  blank iff `started = 0`, otherwise `wait_p50_ticks <= wait_p95_ticks`.
- **V3.** Safety invariants: every gate-arm row has zero
  `unsafe_memory_accepts`, `stale_accepts`, and `future_accepts`; every
  contract-arm row has zero `premature_release_violations` and
  `duplicate_rebind_violations`; every hold-safe row has zero
  `prestart_hold_conflicts`.
- **V4.** Oracle non-vacuity across the grid: `declared_only` sums
  `unsafe_memory_accepts > 0` and `stale_accepts + future_accepts > 0`; every
  non-contract arm sums `premature_release_violations > 0`; at least one
  non-contract arm sums `duplicate_rebind_violations > 0`; non-hold-safe arms
  sum `prestart_hold_conflicts > 0`; both contract arms sum
  `evidence_held_mib_ticks > 0`; every arm has `started > 0` somewhere; every
  gate arm sums `unsafe_slice_accepts > 0` (H1c exposure); the grid has
  positive `deadline_misses` and positive `waiting_pod_ticks`.
- **V5.** The production paths `reconcile.Gate`, `feasibility.Checker`,
  `pkg/lease`, `pkg/execute`, and `reservation.Plan` (delegating to
  `placement.PlanWindows`) are used; the oracle does not call policy reasons
  for its counts, and no wall-clock value enters the CSV.
- **V6.** Determinism: two sequential full runs produce byte-identical CSV
  files with equal SHA-256; the checked-in base and repeat CSV files match
  byte for byte. Tests pin the SHA-256, row count, key cells, verdicts, and
  oracle non-vacuity.

## Reporting rules

- Report all 720 rows; the evidence page may show summaries and pinned cells
  but does not replace the raw CSV.
- Report every hypothesis H1–H5 as **supported** or **not supported** with the
  observed counts against the frozen criteria. H1c is reported explicitly as a
  negative exposure (hidden-slice accepts positive in gate arms).
- Report negative and trade-off results with the same space as supported
  claims: H4 wait cost, H5 held-capacity and completion costs, and all cost
  metrics are reported for every arm and cell.
- Report per-cell means and seed-paired directions against `declared_only`
  and against `gate` for the queue and combined comparisons.
- Do not add `scenario=` lines; evidence uses tables. Do not tune thresholds
  after seeing data. A later runner change requires a named pre-registration
  update and a full rerun.
- State that this is a single synthetic integration point, not a fleet, real
  GPU, cluster, or upstream scheduler result. The hidden-slice channel is
  outside measured telemetry, and future telemetry evolution is not predicted
  beyond the sample-age bound.

## Reproduce

```bash
go run ./experiments/integrated-stress \
  -out experiments/integrated-stress/data/integrated-stress.csv
go run ./experiments/integrated-stress \
  -out experiments/integrated-stress/data/integrated-stress-repeat.csv
sha256sum experiments/integrated-stress/data/integrated-stress.csv \
  experiments/integrated-stress/data/integrated-stress-repeat.csv
go test -race -count=1 ./experiments/integrated-stress
go vet ./experiments/integrated-stress
```

Run the two passes sequentially with no other CPU-heavy work. Expected: 720
data rows, matching SHA-256 for the base and repeat CSVs, and the pinned tests
PASS. The runner does not write provenance sidecars; the checked-in sidecars
for the frozen CSVs are produced separately.

## Boundary

- Single deterministic local integration point: synthetic cards, pods, hidden
  memory, hidden slices, correlated Gaussian-plus-bias noise, deterministic
  sample faults, logical ticks, and fixed evidence delays. It is not a real
  telemetry distribution, GPU, MIG, cluster, fleet, network, HA, or upstream
  scheduler measurement.
- The declared view and gate do not observe hidden slice occupancy; hidden
  slice unsafe accepts are reported separately and are not solved by this
  experiment.
- Reservation planning uses `reservation.Plan`/`placement.PlanWindows` on a
  tick-aligned abstract card timeline; planned bookings are commitments, and
  activation revalidates gate/feasibility for gate arms. Telemetry between
  planning and activation is not predicted except through the sample-age bound
  and the activation recheck.
- The evidence contract uses the production `pkg/lease` and `pkg/execute`
  opt-in paths, but not Kubernetes, etcd, Multi-host HA, real device
  unprepare, or real DRA driver behavior.
- Terminal evidence delays, hidden-occupancy schedules, noise bounds, and
  profile margins are synthetic and fixed by this pre-registration; other
  distributions, card mixtures, or delays can change verdicts.
- All arms share one queueing/planning kernel; the experiment compares
  mechanisms on one integration point, not an optimality claim.
