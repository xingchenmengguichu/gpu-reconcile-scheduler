# Telemetry freshness, noise, and adaptation in a queueing simulation

> Status: pre-registered ｜ frozen before the first recorded run.
>
> This file fixes the question, trace model, single-tick formulas, policies,
> grid, metrics, hypotheses, and thresholds before the recorded CSV is
> generated. The runner, recorded CSV and repeat files, pinned test, and
> evidence page are in this repository. A later change is a new pre-registration
> with its own record; the old result stays under the old criteria.

## Question

In a deterministic tick simulation with arrivals, durations, deadlines, and
capacity sharing, how do telemetry sample age, bounded Gaussian-plus-bias
noise, and injected stale/future/missing samples affect admission safety and
queue progress under:

- an optimistic declared-only policy;
- the fixed `reconcile.Gate` with age checks enabled and margins 0, 64, 128,
  and 256 MiB;
- `gate_off_age`, the fixed gate with `MaxAgeMillis=0` (the explicit age-check
  off risk case);
- an experiment-local `adaptive_margin` policy whose margin is a pre-registered
  function of sample age and a bounded noise estimate; and
- a `wait_fresh` policy that retries pending pods until a fresher sample,
  capacity, or the pod deadline arrives.

The experiment has an independent safety oracle: true free memory, ambient
external occupancy, sample timestamps, and sample age are tracked separately
from the tested policy and from the declared/measured views. The oracle decides
whether an admitted bind was unsafe, stale, future, margin-band, or safe; it
does not trust the policy's reason code or its view.

This is a local deterministic simulator. It is not a fleet, GPU, or upstream
scheduler measurement.

## Fixed inputs

| Input | Value |
|---|---|
| Logical tick | 1,000 ms; `NowMillis(t) = (t + 1) * 1000` |
| Horizon | 60 ticks |
| Card memory | 4,096 MiB |
| Card slices | 8 |
| Pod slices | 1 |
| Pod memory | Uniform choice from {256, 512, 1,024} MiB |
| Pod duration | Uniform integer in 2..8 ticks |
| Arrival window | 20 ticks; arrival tick of pod index `i` is `floor(i * 20 / podCount)` |
| Deadline | arrival tick + 30 ticks |
| Seeds | Fixed list 1..20 |
| Loads | `light` 10 cards / 120 pods; `medium` 7 cards / 160 pods; `tight` 5 cards / 200 pods |

Every load, seed, noise level, and telemetry profile shares the same pod trace,
ambient schedule, and noise draws across arms that exist for that profile.

## Trace and telemetry model

### Pod trace

For a fixed `(load, seed)`, the pod trace is generated once with
`math/rand.NewSource(hash64(load + "/" + seed))`. For each pod index from 0,
draw `sizeIndex = rng.Intn(3)` (mapping to 256, 512, 1,024 MiB) and then
`duration = 2 + rng.Intn(7)`. Pod fields are:

- `ID = pod-%04d`, `Slices = 1`, `MemoryMiB = size`;
- `DurationMillis = duration`, `SubmitMillis = arrivalTick`;
- `DeadlineMillis = arrivalTick + 30`;
- `Tenant = "tenant-a"`, `Sensitive = false`.

A pod is present from its arrival tick and is pending until admitted or
rejected at its deadline.

### Ambient external occupancy

Each card has an undeclared external occupant that the scheduler's declared
ledger does not see and telemetry observes only at sample time. With
`phase = (3 * cardIndex + seed) mod 4` (non-negative modulo):

```text
ambientMiB(cardIndex, tick) =
    32  if ((tick + phase) / 4) mod 2 == 0
    0   otherwise
```

`/` is integer division. Ambient changes at most once per 4 ticks, so within
any interval shorter than 4 ticks its change is at most 32 MiB.

### Noise process

Noise sigma levels are `noise_sigma_mib ∈ {0, 64}`. Bias is
`noise_bias_mib = noise_sigma_mib / 2` using integer division (0 or 32 MiB).
For each `(load, seed, sigma, refreshTicks)` the noise PRNG is seeded with
`hash64(fmt.Sprintf("%s/%d/sigma=%d/refresh=%d", load, seed, sigma, refreshTicks))`.
At every refresh event, cards are visited in ascending card index; for each
card one `z = rng.NormFloat64()` is drawn (even for sigma 0), clipped to
`[-3, 3]`, and

```text
noiseMiB = round(sigma * clip(z, -3, 3)) + bias
```

using half-away-from-zero rounding. `noiseMiB` is bounded by
`noiseBoundMiB = 3 * sigma + bias` (0 or 224 MiB, worst case positive). The
pre-registered worst-case measurement error including ambient drift is

```text
worstCaseErrorBoundMiB = 3 * sigma + bias + 32
```

which is 32 MiB at sigma 0 and 256 MiB at sigma 64.

### Sample state and faults

Each card starts with `sampleFreeMiB = 4,096`, `sampleCommittedMiB = 0`,
`sampleAtMillis = 0`, and `sampleFlagged = false`. The initial value has no
provenance timestamp; it is optimistic.

At tick `t`, before completions and admissions, each card refreshes if
`t mod refreshTicks == 0`. Let `r = t / refreshTicks` (refresh-event index)
and `faultSlot = (3 * r + 5 * cardIndex) mod 17`:

| `faultSlot` | Fault | Effect |
|---:|---|---|
| 0 | future | New sample value; `sampleAtMillis = now + 60,000`; `sampleFlagged = false` |
| 5 | missing | Keep previous `sampleFreeMiB` and `sampleCommittedMiB`; set `sampleAtMillis = 0`; `sampleFlagged = false` |
| 10 | flagged | New sample value; `sampleAtMillis = now`; `sampleFlagged = true` |
| other | normal | New sample value; `sampleAtMillis = now`; `sampleFlagged = false` |

For a new sample value (normal, future, or flagged), after the noise draw:

```text
trueFreeSample = cardMemory - committedMemoryMiB - ambientMiB(card, t)
sampleFreeMiB = clamp(round(trueFreeSample + noiseMiB), 0, cardMemory)
sampleCommittedMiB = committedMemoryMiB
```

A missing event discards the new noise draw and keeps the previous sample value
and its committed snapshot; local binds and releases after that snapshot are
still applied by the measured-view delta below. All cards refresh on the same
ticks, and all arms for the same profile see the same refresh events, faults,
and noise draws.

### Declared and measured card views

At a decision tick `t` with `now = NowMillis(t)`:

- **Declared view:** `declaredFree = max(0, cardMemory - committedMemoryMiB)`,
  `usedSlices = committedSlices`, measured fields set to the declared values,
  `MeasuredAtMillis = now`, and `Stale = false`. The declared view ignores
  ambient occupancy and sample faults.
- **Measured view:** `delta = committedMemoryMiB - sampleCommittedMiB`,
  `measuredFree = clamp(sampleFreeMiB - delta, 0, cardMemory)`,
  `measuredUsed = cardMemory - measuredFree`,
  `MeasuredAtMillis = sampleAtMillis`, `Stale = sampleFlagged`, and the declared
  fields carry the declared view above.

`cardMemory = 4,096`, `committedMemoryMiB` and `committedSlices` are the active
pods' totals. Slices and memory are committed and released together.

## Policies and arms

All policies scan cards in ascending card index and select the first admitted
card. A bind succeeds only if the selected card passes the policy; the
simulator then commits memory/slices, records one active lease in
`pkg/lease.Manager`, and sets the pod's end tick to `bindTick + duration`.
Completion releases the lease and returns memory/slices exactly once. A pod
that is still pending when `tick >= deadlineTick` is rejected at the end of
that tick for every arm (`deadline_rejections`).

| Arm | Decision rule |
|---|---|
| `declared_only` | First card where production `feasibility.Checker.Check(pod, declaredView)` admits. Ignores measured telemetry, margins, and age. |
| `gate` | First card where production `reconcile.Gate{MarginMiB: margin, MaxAgeMillis: profile.MaxAgeMillis, NowMillis: now}.Check(pod, measuredView)` and `feasibility.Checker.Check(pod, measuredView)` both admit. All `gate` rows use `MaxAgeMillis > 0`. |
| `gate_off_age` | Same as `gate` with `MaxAgeMillis = 0` and margin 128 MiB. The production gate still rejects `Stale=true` and future timestamps; it does not reject expired or missing timestamps. |
| `adaptive_margin` | Per card, compute `mu = adaptiveMarginMiB(sigma, now, sampleAtMillis, profile.MaxAgeMillis)`, then call production `reconcile.Gate{MarginMiB: mu, MaxAgeMillis: profile.MaxAgeMillis, NowMillis: now}` and `feasibility.Checker`. |
| `wait_fresh` | Same as `gate` with `MarginMiB = 256` and `MaxAgeMillis = 1,000` (one tick); it retries each tick until a card passes the fresh-sample gate and feasibility, or the pod reaches its deadline. |

No production default or `pkg/reconcile` code is modified. `adaptive_margin`
and `wait_fresh` are experiment-local compositions of the production predicate.

### Pre-registered adaptive margin formula

For age-on adaptive rows, let

```text
bound = 3 * sigma + sigma / 2 + 32
age = clamp(nowMillis - sampleAtMillis, 0, maxAgeMillis)
extra = ceil(bound * age / maxAgeMillis)
      = (bound * age + maxAgeMillis - 1) / maxAgeMillis   (integer division)
mu = min(512, bound + extra)
```

`mu` is computed per card and decision. `sampleAtMillis <= 0` (missing) or a
future timestamp still goes through the production gate, which rejects those
samples under an enabled age check; the margin formula only affects the
surviving age-valid samples. `effective_margin_min_mib` and
`effective_margin_max_mib` record the minimum and maximum margin evaluated in
the run.

## Telemetry profiles and grid

| Profile | Refresh ticks | `MaxAgeMillis` | Faults | Used by |
|---|---:|---:|---|---|
| `fast_2000` | 2 | 2,000 | Yes | `gate` margin 128, `adaptive_margin` |
| `slow_2000` | 4 | 2,000 | Yes | `declared_only`, `gate` margins 0/64/128/256, `adaptive_margin`, `wait_fresh` |
| `slow_1000` | 4 | 1,000 | Yes | `gate` margin 128, `adaptive_margin` |
| `slow_off` | 4 | 0 | Yes | `gate_off_age` margin 128 |

The grid is 3 loads × 20 seeds × 2 noise sigmas × 12 configurations = 1,440
runs. The 12 configurations are:

| # | Profile | Arm | `margin_mib` | Other inputs |
|---:|---|---|---:|---|
| 1 | `slow_2000` | `declared_only` | 0 | ignores telemetry |
| 2 | `slow_2000` | `gate` | 0 | age on |
| 3 | `slow_2000` | `gate` | 64 | age on |
| 4 | `slow_2000` | `gate` | 128 | age on |
| 5 | `slow_2000` | `gate` | 256 | age on |
| 6 | `slow_2000` | `adaptive_margin` | 0 (dynamic) | formula above |
| 7 | `slow_2000` | `wait_fresh` | 256 | `MaxAgeMillis=1,000` |
| 8 | `fast_2000` | `gate` | 128 | age on |
| 9 | `fast_2000` | `adaptive_margin` | 0 (dynamic) | formula above |
| 10 | `slow_1000` | `gate` | 128 | age on |
| 11 | `slow_1000` | `adaptive_margin` | 0 (dynamic) | formula above |
| 12 | `slow_off` | `gate_off_age` | 128 | `MaxAgeMillis=0` |

`slow_2000`, `slow_1000`, and `slow_off` share refresh period 4, the same noise
key (load, seed, sigma, 4), the same fault schedule, and the same ambient/pod
trace; their differences isolate `MaxAgeMillis` and the policy. `fast_2000`
uses refresh period 2 and its own noise key. The row order is load in the order
`light`, `medium`, `tight`; then seed ascending; then sigma ascending (0, 64);
then configurations 1..12 in the table above.

## Tick order

For each tick `t = 0..59`:

1. Compute `now = NowMillis(t)`.
2. Refresh telemetry if `t mod refreshTicks == 0` (all cards, fault schedule
   above).
3. Complete pods with `endTick <= t`, in pod index order; release leases and
   return memory/slices.
4. Append pods with `arrivalTick <= t` to the pending queue in pod index
   order.
5. Attempt each pending pod in queue order. For an accepted attempt, record the
   oracle classifications, start the pod, append its completion at
   `t + duration`, and remove it from pending. For a rejected attempt, count one
   attempt and classify the reject with the independent oracle; keep it
   pending.
6. Remove and count pending pods with `t >= deadlineTick` as
   `deadline_rejections`.
7. Accumulate end-of-tick active memory for utilization and add
   `len(pending)` to `waiting_pod_ticks`.

After the 60 ticks, compute wait percentiles over started pods and deadline
misses over all pods.

## Independent oracle and metrics

At an accepted bind, before committing the new pod:

```text
trueFreeBefore = cardMemory - activeMemoryMiB - ambientMiB(card, t)
request = pod.MemoryMiB
unsafe = trueFreeBefore < request
```

The sample classification at decision time uses the card's sample state,
independent of the policy:

```text
staleThresholdMillis = max_age_millis if max_age_millis > 0 else 2000
future  = sampleAtMillis > nowMillis
missing = sampleAtMillis <= 0
flagged = sampleFlagged
expired = !future && !missing &&
          nowMillis - sampleAtMillis > staleThresholdMillis
stale   = !future && (missing || flagged || expired)
```

For accepted binds, counts are mutually exclusive by sample state where
noted: `future_accepts` counts accepts whose chosen card has a future sample
(`future=true`); otherwise `stale_accepts` counts accepts with
`missing || flagged || expired`. The detail columns `expired_accepts`,
`flagged_accepts`, and `missing_accepts` partition `stale_accepts`:
`stale_accepts = expired_accepts + flagged_accepts + missing_accepts`.
`expired_accepts` uses the 2,000 ms baseline whenever `max_age_millis=0`.

For an accepted bind, let `muChosen` be the effective margin of the chosen
card's policy (0 for `declared_only`, the configured margin for static `gate`
and `gate_off_age`, 256 for `wait_fresh`, and the adaptive formula for
`adaptive_margin`):

- `unsafe_admits`: `trueFreeBefore < request`;
- `margin_band_accepts`: `request <= trueFreeBefore < request + muChosen`;
- other accepts are safe accepts and are counted in `started`.

For a rejected attempt at a tick, let `sliceFeasible` be cards with
`activeSlices + pod.Slices <= card.SliceCount`, and let `trueFree` be computed
for each slice-feasible card:

- if `sliceFeasible` is empty: `slice_rejects`;
- otherwise if every slice-feasible card has `trueFree < request`:
  `true_shortfall_rejects`;
- otherwise if any slice-feasible card has `trueFree >= request + mu(card)`:
  `false_rejects`;
- otherwise: `margin_band_rejects`.

The reject classes partition rejected attempts:
`attempts - started = margin_band_rejects + true_shortfall_rejects +
false_rejects + slice_rejects`.

Other metrics:

- `started`: pods admitted and bound.
- `completed`: pods whose completion tick is within the 60-tick horizon.
- `deadline_misses`: pods with deadline that did not complete at a tick
  `<= deadlineTick`, including late completions, pods rejected at deadline, and
  pods still running at the horizon.
- `wait_p50_ticks`, `wait_p95_ticks`: floor-index percentiles
  `sorted[floor((n-1)q)]` of `bindTick - arrivalTick` over started pods;
  formatted to three decimal places; blank when `started=0`.
- `waiting_pod_ticks`: sum over ticks of pending pods at the end of each tick.
- `utilization_pct`: mean over ticks of total active pod memory divided by
  total card memory, in percent, formatted to three decimal places.
- `attempts`: total pending-pod evaluations, accepted and rejected.

## CSV schema

One row per run, 34 columns:

```text
load,seed,arm,profile,noise_sigma_mib,noise_bias_mib,refresh_ticks,max_age_millis,margin_mib,
cards,pods,ticks,
attempts,started,completed,deadline_misses,deadline_rejections,
unsafe_admits,stale_accepts,future_accepts,expired_accepts,flagged_accepts,missing_accepts,
margin_band_accepts,margin_band_rejects,true_shortfall_rejects,false_rejects,slice_rejects,
wait_p50_ticks,wait_p95_ticks,waiting_pod_ticks,utilization_pct,
effective_margin_min_mib,effective_margin_max_mib
```

`max_age_millis` is the effective policy age limit: the profile threshold
(1,000 or 2,000) for `gate` and `adaptive_margin`, 1,000 for `wait_fresh`, and
0 for `declared_only` and `gate_off_age`. When `max_age_millis=0`, the
independent oracle uses the 2,000 ms baseline for its `expired` classification.

Counts are exact integers for the deterministic run. `margin_mib` is the
configured static margin; it is 0 for `declared_only` and `adaptive_margin`,
with the effective adaptive values in `effective_margin_min_mib` and
`effective_margin_max_mib`. For static gate arms and `wait_fresh`, the
effective min and max equal the configured margin; for `declared_only` they are
0. The CSV carries no wall-clock, commit, date, or environment columns; the
frozen artifact sidecar records provenance.

## Baseline

- `declared_only` is the optimistic baseline: it trusts the declared ledger and
  ignores telemetry freshness/noise, so it can admit an unsafe pod or accept a
  stale/future/missing sample.
- `gate` margin 128 with `slow_2000` is the primary static-gate baseline.
- `gate` margin 256 with `slow_2000` is the conservative static baseline matched
  to `wait_fresh` and the worst-case error bound.
- `gate_off_age` with `slow_off` is paired against `gate` margin 128 with
  `slow_2000` on identical refresh, fault, noise, and pod traces to isolate
  disabling the age check.

## Hypotheses and frozen criteria

Age-on arms are `gate` (all profiles), `adaptive_margin`, and `wait_fresh`.
`declared_only` and `gate_off_age` are not age-on. Let
`worstCaseErrorBound = 3*sigma + sigma/2 + 32` (32 at sigma 0, 256 at sigma 64).

**H1 (age-on freshness and covered safety).** Supported only if both hold:

- **H1a:** every age-on row has `stale_accepts=0` and `future_accepts=0`.
- **H1b:** every age-on row with
  `effective_margin_min_mib >= worstCaseErrorBound` has `unsafe_admits=0`.

**H2 (off-age and declared-only risk retained).** Supported only if all hold:

- **H2a:** every age-on row has `expired_accepts=0`.
- **H2b:** in `gate_off_age`, each load has total `expired_accepts > 0`,
  aggregate `stale_accepts > 0`, and aggregate `future_accepts = 0` and
  `flagged_accepts = 0`.
- **H2c:** in `declared_only`, aggregate `stale_accepts > 0` and aggregate
  `future_accepts > 0`.

**H3 (adaptive and wait-fresh effects).** Supported only if both hold:

- **H3a (adaptive safety effect):** across paired rows on the three profiles
  where both arms exist (`fast_2000`, `slow_2000`, `slow_1000`) at sigma 64,
  pooled `unsafe_admits` for `adaptive_margin` is 0 and pooled `unsafe_admits`
  for `gate` margin 128 is greater than 0.
- **H3b (wait-fresh cost):** across the 120 paired rows on `slow_2000`
  (`wait_fresh` versus `gate` margin 256 at the same load/seed/sigma), pooled
  `waiting_pod_ticks` is strictly larger for `wait_fresh`, pooled `completed`
  is not larger for `wait_fresh`, and pooled `deadline_misses` is not smaller
  for `wait_fresh`.

If H3a or H3b fails, it is reported as a negative result with the same table
and explanation. No direction or threshold is changed after data.

**H4 (static gate margin monotonicity).** On `slow_2000`, for each of the 120
fixed `(load, seed, sigma)` axes over margins 0, 64, 128, 256:

- **H4a:** `started` is non-increasing as margin increases (zero violations);
- **H4b:** `unsafe_admits` is non-increasing as margin increases (zero
  violations);
- **H4c:** at least one axis has strictly fewer `started` at margin 256 than at
  margin 0.

Supported only if H4a, H4b, and H4c hold.

**H5 (determinism).** Two sequential runs produce byte-identical CSV files
with equal SHA-256, and the checked-in base and repeat files match byte for
byte. Supported only if both match and the pinned test passes.

## Validity checks

- **V0.** 1,440 data rows, 34 columns, unique
  `(load, seed, sigma, profile, arm)` keys, exact configuration table, seeds
  1..20, loads `light`/`medium`/`tight`.
- **V1.** For every row: `started <= pods`, `completed <= started`,
  `deadline_misses <= pods`, `attempts >= started`, and
  `started + deadline_rejections = pods`.
- **V2.** Reject partition: `attempts - started = margin_band_rejects +
  true_shortfall_rejects + false_rejects + slice_rejects`.
- **V3.** Oracle partition: `stale_accepts = expired_accepts +
  flagged_accepts + missing_accepts`; `future_accepts + stale_accepts <=
  started`.
- **V4.** For every row `effective_margin_min_mib <=
  effective_margin_max_mib`; static arms have min=max=`margin_mib`;
  `adaptive_margin` rows have min >= `worstCaseErrorBound`; `wait_fresh` has
  min=max=256; `gate_off_age` has min=max=128.
- **V5.** `utilization_pct` is in [0, 100]; wait percentiles are blank iff
  `started=0`, otherwise both are present and p50 <= p95.
- **V6.** `noise_bias_mib = noise_sigma_mib / 2` in every row.

## Reporting rules

- Report all 1,440 runs; the evidence page may show summary tables and pinned
  cells but does not replace the raw CSV.
- Report every hypothesis as supported or not supported. Negative results and
  costs are first-class: H2 risk accepts, H3 costs, H4 violations, and
  H1/H3/H4 failures are reported with the same space as supported results.
- Report unfavourable cells explicitly, including declared-only unsafe/stale/
  future accepts, `gate_off_age` expired/missing accepts, margin-band rejects,
  and deadline/waiting costs.
- Do not add `scenario=` lines; the evidence page uses tables.
- State that this is a synthetic deterministic simulator, not real telemetry, a
  GPU, a fleet, or an upstream comparison.
- Do not select a production margin, freshness threshold, or adaptive formula
  from these tables.
- The evidence page has Claim, Setup, Baseline, Result, Boundary, Reproduce and
  is not added to shared indexes here.

## Reproduce

```bash
go run ./experiments/telemetry-queue -out experiments/telemetry-queue/data/telemetry-queue.csv
go run ./experiments/telemetry-queue -out experiments/telemetry-queue/data/telemetry-queue-repeat.csv
sha256sum experiments/telemetry-queue/data/telemetry-queue.csv experiments/telemetry-queue/data/telemetry-queue-repeat.csv
go test -race -count=1 ./experiments/telemetry-queue
go vet ./experiments/telemetry-queue
```

Run the two passes sequentially. Expected: 1,440 data rows, matching SHA-256
for the base and repeat files, and the pinned tests PASS.

## Boundary

- Synthetic cards, pods, ambient external occupancy, independent clipped
  Gaussian plus fixed positive bias, and deterministic faults; no real DCGM,
  Prometheus, kernel, or GPU noise distribution.
- The ambient occupancy and noise bounds are known to the experiment-local
  adaptive formula; a real deployment would have to estimate them. No claim is
  made that this formula is optimal or deployable as-is.
- The simulator models one scheduler queue and card-level capacity sharing; it
  does not model placement scores, preemption, lease evidence delays, or
  multi-node failure.
- `gate_off_age` illustrates the documented risk of `MaxAgeMillis=0`; it is not
  a production recommendation.
- No upstream scheduler comparison, real-cluster validation, or real-OOM rate is
  claimed.
