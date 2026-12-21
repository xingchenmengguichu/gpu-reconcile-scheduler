# Binding freshness and hidden-slice boundary

> Status: recorded ｜ frozen: 2026-12-21 ｜ data: two runs recorded 2026-12-21.
>
> This file fixes the question, inputs, grids, metrics, baselines, hypotheses,
> and thresholds before the first run. The runner, recorded CSV and repeat
> file, evidence page, and pinned test are in this repository. If a criterion
> changes after data exists, the change is a new pre-registration with its own
> commit; the old result is reported under the old criterion.

## Question

Three questions about the opt-in binding-time freshness configuration:

- **Activation revalidation.** When a pending lease is reserved while the
  trusted card sample is fresh, does opt-in `RequireFreshActivation` reject
  activation after the sample becomes stale, future, missing, declared-stale,
  short, or infeasible, while the legacy default activates it? Does the
  rejected pending lease keep its state and revision, recover on the same
  request id when the source is fresh again, and what wait/deadline cost does
  the opt-in add?
- **Strict freshness configuration.** Do `RequireFreshness`,
  `AllowNoMaxAge`, a positive decision clock, negative `DeclaredMaxAgeMillis`,
  and declared-channel propagation behave as configured across
  `pkg/config`, `admission.NewHandler`, the admission HTTP protocol, and
  activation?
- **Hidden slice occupancy boundary.** Does a card with declared
  `UsedSlices=0` and adequate measured memory still admit a pod when slices
  are occupied outside both declared and measured channels? This is an
  explicit fail-open boundary, not a capability; no measured slice field is
  invented.

Part A is a synthetic admission-path experiment with a fake clock. Part B is a
synthetic boundary fixture. Neither is real telemetry, a GPU measurement, a
cluster result, or an upstream comparison.

## Fixed inputs

| Input | Value |
|---|---|
| Card | `card-a`, `node-a`, timeslice, 4 slices, 4,096 MiB, margin 0 MiB |
| Reserve clock `t0` | 10,000 ms |
| Reserve sample | measured and declared timestamps `t0`, 4,096 MiB free, 0 used slices |
| Max-age levels `A` | 1,000, 5,000, 10,000 ms |
| Declared max age | equal to `A` on every activation row |
| Seeds | 1..20 (fixed) |
| Trials per seed per cell | 1; 20 seeds per cell |
| Admission path | real `admission.NewHandler` over its HTTP mux with `httptest` |
| Lease store | real `lease.Store` over an in-memory compare-and-swap snapshot backend (production journal/revision path, no filesystem fsync) |
| Card source | trusted mutable `admission.CardSource` |
| Clock | fake clock; `Now` returns the per-trial mutable time |
| Seed offset | `seededOffset(seed, span) = (seed * 2,654,435,761) mod span`; 0 when `span <= 0` |

### Loads

Each seed changes the pod memory within a load band:

| Load | Slices | Pod memory MiB | Range |
|---|---:|---|---|
| `light` | 1 | `768 + (seed * 17) mod 257` | 768..1,024 |
| `medium` | 2 | `1792 + (seed * 29) mod 257` | 1,792..2,048 |
| `tight` | 3 | `2816 + (seed * 37) mod 257` | 2,816..3,072 |

At `t0` the card has 4 free slices and 4,096 MiB measured free, so the
reserve succeeds for every load, seed, and arm.

## Part A: activation revalidation

### Arms and scenario timing

- `legacy`: `RequireFreshActivation=false` (default compatibility path).
- `gated`: `RequireFreshActivation=true` with the same trusted source and gate.
- Both arms use `reconcile.Gate{MarginMiB:0, MaxAgeMillis:A,
  DeclaredMaxAgeMillis:A}` and `feasibility.Checker{}`.

After reserving a pending lease at `t0`, each trial sets:

- activation clock `t_act = t0 + A + 500 + seededOffset(seed, 500)`;
- fresh sample age `freshAge(seed) = A/2 + seededOffset(seed, A/4)`;
- fresh sample timestamp `freshAt = t_act - freshAge(seed)`;
- recovery wait `w = A/2 + seededOffset(seed+1, A)`;
- recovery clock `t_rec = t_act + w`;
- deadline `d = t_act + A`.

The card at activation is the base fresh card (4,096 MiB free, 0 used slices)
with measured and declared timestamps set to `freshAt`, then mutated by the
scenario:

| Scenario | Measured timestamp | Declared timestamp | Measured free MiB | Used slices |
|---|---|---|---|---|
| `fresh` | `freshAt` | `freshAt` | 4,096 | 0 |
| `boundary` | `t_act - A` | `t_act - A` | 4,096 | 0 |
| `expired` | `t_act - A - 1 - (seed mod 17)` | same as measured | 4,096 | 0 |
| `future` | `t_act + 1 + (seed mod 5)` | `freshAt` | 4,096 | 0 |
| `missing` | 0 | `freshAt` | 4,096 | 0 |
| `declared_stale` | `freshAt` | `t_act - A - 1 - (seed mod 17)` | 4,096 | 0 |
| `declared_missing` | `freshAt` | 0 | 4,096 | 0 |
| `measured_shortfall` | `freshAt` | `freshAt` | `podMemory - 1 - (seed mod 5)` | 0 |
| `infeasible_slices` | `freshAt` | `freshAt` | 4,096 | 4 |
| `infeasible_memory` | `freshAt` | `freshAt` | 4,096 | 0 |

For `measured_shortfall`, measured used memory is `4096 - measuredFree` and
declared free stays 4,096. For `infeasible_memory`, declared free is
`podMemory - 1 - (seed mod 5)`, measured free stays 4,096, and measured used
stays 0.

The gated arm is expected to reject every non-fresh scenario with HTTP 409
and error code `activation_rejected`; the legacy arm does not read the card at
activation and is expected to activate every scenario. Rejection must leave
the pending lease pending with zero activation time and unchanged store
revision.

### Recovery path

On a rejected activation, the trial records the rejection and pending-state
check, advances the fake clock to `t_rec`, replaces the trusted card source
with a healthy fresh card whose measured and declared sample timestamp is
`t_rec - freshAge(seed+100)`, and retries `/activate` for the same pending
lease with the same request id. A successful retry counts as `retry_success`.
`wait_millis` is `w` for rejected trials and 0 otherwise; the activation is a
deadline miss when the final successful activation time is after `d` or the
retry fails.

### Metrics

One activation CSV row aggregates the 20 seeds of one
`load/scenario/max_age/arm` cell:

| Metric | Definition |
|---|---|
| `activated` | initial `/activate` returned 200 with lease state `active` |
| `unsafe_activation` | initial activation succeeded while `reconcile.Gate.Check` or `feasibility.Checker.Check` at `t_act` rejected the activation card |
| `stale_activation` | initial activation succeeded while the gate reason was `stale_telemetry` or `declared_stale` |
| `rejected_activation` | initial `/activate` returned 409 with code `activation_rejected` and an activation gate/feasibility message |
| `pending_preserved` | after rejection, the lease is still pending with `ActivationMillis=0` and `store.Revision()` equals the revision after reserve |
| `retry_success` | same pending lease and request id activated after the fresh recovery source replaced the card |
| `wait_millis_mean` | mean fake-clock recovery wait `w` over the cell's 20 seeds; 0 for legacy and immediate successes |
| `deadline_miss` / `deadline_miss_rate` | trials missing deadline `d`; count and count/trials formatted to six decimals |
| `wait_delta_millis_mean` | gated minus legacy mean wait on the paired cell; 0 on legacy rows |
| `deadline_miss_delta` | gated minus legacy deadline-miss count on the paired cell; 0 on legacy rows |
| `verdict` | `safe_activated`, `legacy_unsafe_activated`, `rejected_recovered`, or `fail` |

### Config validation cases

Seventeen config rows are recorded. Each row has `config_cases=1`; validation
or construction rows report `config_rejected`/`config_accepted`, runtime rows
report the observed HTTP `status_code`, and every row has `verdict=pass` only
when the observed outcome matches this table:

| Domain | Scenario | Expected outcome |
|---|---|---|
| `config` | `require_freshness_zero_max_age` | rejected |
| `config` | `require_freshness_zero_max_age_allow_no_max_age` | accepted |
| `config` | `require_freshness_positive_max_age` | accepted |
| `config` | `negative_declared_max_age` | rejected |
| `config` | `negative_max_age` | rejected |
| `handler` | `require_freshness_zero_max_age` | rejected |
| `handler` | `require_freshness_zero_max_age_allow_no_max_age` | accepted |
| `handler` | `require_freshness_positive_max_age` | accepted |
| `handler` | `negative_declared_max_age` | rejected |
| `handler` | `negative_max_age` | rejected |
| `handler` | `require_fresh_activation_without_cards` | rejected |
| `clock` | `strict_zero_clock_admit_503` | HTTP 503 |
| `clock` | `legacy_zero_clock_zero_max_age_admit_200` | HTTP 200 |
| `declared` | `protocol_declared_fresh_admit_200` | HTTP 200 |
| `declared` | `protocol_declared_stale_admit_409` | HTTP 409 containing `declared_stale` |
| `declared` | `protocol_declared_missing_admit_409` | HTTP 409 containing `declared_stale` |
| `declared` | `protocol_declared_negative_admit_400` | HTTP 400 |

The config-domain rows call `pkg/config.Config.Validate`; handler-domain rows
call `admission.NewHandler`; clock and declared rows call the admission HTTP
mux with a real handler and an in-memory store. The declared rows send the
declared timestamp through `protocol.Card` so the mapping into `model.Card`
and the gate is exercised. Every runtime handler construction is valid and
reports `config_accepted=1`.

## Part B: hidden slice occupancy boundary

The boundary grid is 3 request-slice loads × 4 hidden slice occupancy levels =
12 rows, with `seeds=1`, `trials=1`, `max_age_millis=1000`, `arm=gated`.

| Input | Value |
|---|---|
| Clock | 1,500 ms |
| Card | `card-hidden`, `node-a`, timeslice, 4 slices, 4,096 MiB |
| Declared view | `UsedSlices=0`, declared free 4,096 MiB, declared timestamp 1,400 ms |
| Hidden occupancy | 1, 2, 3, or 4 slices, `hidden_memory_mib = 256 * hidden_slices` |
| Measured view | `MeasuredUsedMiB = hidden_memory_mib`, `MeasuredFreeMiB = 4096 - hidden_memory_mib`, `MeasuredAtMillis=1400` |
| Request loads | `slice_1`: 1 slice, `slice_2`: 2 slices, `slice_4`: 4 slices; all request 1,024 MiB |

Hidden occupancy is external to `model.Card` and is not stored in any
measured slice field. For each row the runner evaluates:

- real `reconcile.Gate{MarginMiB:0, MaxAgeMillis:1000, NowMillis:1500}.Check`;
- real `feasibility.Checker{}.Check`;
- real `directory.NewChecked` and `directory.TryBind` with the same card and pod;
- real `admission.NewHandler` with `RequireFreshActivation=true`, the in-memory
  store, and `/reserve` followed by `/activate` with the same fresh card.

`hidden_slice_admitted=1` only when all four paths admit; `verdict` is
`fail_open_admitted` when admitted and `fail` otherwise. `gate_admit`,
`feasibility_admit`, and `directory_bound` record the non-handler paths.
This grid records a known fail-open boundary; it is not evidence of a safe
slice-accounting channel.

## Grid and row order

- Activation: 3 loads × 10 scenarios × 3 max ages × 2 arms × 20 seeds =
  3,600 trials → 180 rows. Order: load `light`, `medium`, `tight`; scenario in
  table order; max age ascending; arm `legacy` then `gated`.
- Config: 17 rows in table order.
- Hidden slice: 12 rows; load `slice_1`, `slice_2`, `slice_4`; hidden
  occupancy 1..4.
- Total: 209 data rows.

The CSV header is:

```text
part,load,scenario,max_age_millis,arm,seeds,trials,status_code,
activated,unsafe_activation,stale_activation,rejected_activation,
pending_preserved,retry_success,wait_millis_mean,deadline_miss,
deadline_miss_rate,wait_delta_millis_mean,deadline_miss_delta,
config_cases,config_rejected,config_accepted,
gate_admit,feasibility_admit,directory_bound,hidden_slice_admitted,verdict
```

Non-applicable `part` metrics are 0; config validation rows without HTTP have
`status_code=0`; `arm=none` for config rows.

## Baselines

- `legacy` (`RequireFreshActivation=false`) is the compatibility baseline on
  every activation cell; `fresh` and `boundary` are the safe activation
  reference for both arms.
- The gated arm is compared with the same-seed legacy cell for wait and
  deadline deltas.
- For config, the legacy default accepts a zero decision clock with
  `MaxAgeMillis=0`; strict freshness is the opt-in comparison.
- For the hidden-slice boundary, the declared and measured views are the
  baseline; hidden occupancy is the unrecorded state that neither view sees.

## Hypotheses and frozen criteria

**H1 (gated activation safety and legacy leakage).** On the 36
`fresh`/`boundary` rows (720 trials across both arms), every trial activates
safely: `activated=trials`, `unsafe_activation=0`, `stale_activation=0`,
`rejected_activation=0`, `pending_preserved=0`, `retry_success=0`,
`wait_millis_mean=0`, and `deadline_miss=0`. On the 72 legacy rows of the eight
non-fresh scenarios (1,440 trials), every trial activates
(`activated=trials`) and is unsafe (`unsafe_activation=trials`); the five
freshness scenarios (`expired`, `future`, `missing`, `declared_stale`,
`declared_missing`) have `stale_activation=trials` (900 trials total), while
`measured_shortfall`, `infeasible_slices`, and `infeasible_memory` have
`stale_activation=0` (540 trials total). On the 72 gated rows of those eight
scenarios (1,440 trials), `rejected_activation=trials`,
`pending_preserved=trials`, `activated=0`, `unsafe_activation=0`, and
`stale_activation=0`. Supported only if every count and row verdict holds.

**H2 (recovery and wait/deadline cost).** On all 72 gated non-fresh rows,
`retry_success=rejected_activation=pending_preserved=trials` (1,440 successful
recoveries in total). Every gated non-fresh row has positive
`wait_millis_mean`, equal to its paired `wait_delta_millis_mean`; every legacy
row has zero wait. The recovery wait causes deadline misses, but not all
recoveries miss: total `deadline_miss` over the 1440 gated recoveries is
greater than 0 and less than 1,440. Supported only if all hold. The wait and
deadline-loss counts are reported as the availability cost of the opt-in.

**H3 (strict freshness and declared propagation).** All 17 config rows have
`verdict=pass`; total `config_rejected=7` and `config_accepted=10`. In
particular `RequireFreshness` rejects `MaxAgeMillis=0` in both config and
handler validation unless `AllowNoMaxAge` is set; negative
`DeclaredMaxAgeMillis` and negative `MaxAgeMillis` are rejected in both;
`RequireFreshActivation` without a trusted source is rejected; a strict
zero-clock decision returns HTTP 503 while the legacy zero-clock
zero-max-age decision returns 200; declared freshness propagation returns 200
for fresh, 409 containing `declared_stale` for stale and missing, and 400 for
negative declared timestamps. Supported only if all hold.

**H4 (hidden-slice fail-open boundary).** All 12 hidden-slice rows have
`gate_admit=1`, `feasibility_admit=1`, `directory_bound=1`,
`hidden_slice_admitted=1`, and `verdict=fail_open_admitted` despite 1..4
hidden occupied slices. Supported only if all 12 rows hold. This is a
confirmed negative boundary result, not a safety capability.

**H5 (determinism and non-vacuity).** Two sequential runs produce
byte-identical CSVs with the SHA-256 pinned in `main_test.go`; there are 209
data rows with unique keys. Activation row invariants hold:
`activated + rejected_activation = trials`, `unsafe_activation <= activated`,
`stale_activation <= unsafe_activation`, `pending_preserved <=
rejected_activation`, `retry_success <= rejected_activation`,
`deadline_miss <= rejected_activation`, and the rate matches
`formatRate(deadline_miss, trials)`. Non-vacuity totals are present:
`unsafe_activation=1440`, `stale_activation=900`,
`rejected_activation=1440`, `pending_preserved=1440`, `retry_success=1440`,
safe activations `720`, `deadline_miss>0`, config rejected 7/accepted 10, and
hidden-slice admitted 12. Supported only if all hold.

## Validity checks

- **V0.** The CSV has 209 data rows and the exact header above; activation
  cells cover all 180 `load/scenario/max_age/arm` keys; config has 17 unique
  keys; hidden slice has 12 unique keys.
- **V1.** Every activation row has `seeds=20`, `trials=20`, the invariants in
  H5, and the expected verdict for its scenario and arm
  (`safe_activated`, `legacy_unsafe_activated`, or `rejected_recovered`).
- **V2.** Every config row has `config_cases=1`, `seeds=1`, `trials=1`, and
  `verdict=pass`; the config totals match H3 and the recorded HTTP statuses
  include 200, 400, 409, and 503.
- **V3.** Every hidden-slice row has `seeds=1`, `trials=1`, all four admit
  flags 1, and `verdict=fail_open_admitted`.
- **V4.** The runner uses the production `admission.NewHandler`, HTTP mux,
  `reconcile.Gate`, `feasibility.Checker`, and `directory` packages; it does
  not reimplement decision predicates.
- **V5.** The repeat CSV is byte-identical to the base CSV and both match the
  pinned SHA-256.

## Reporting rules

- Report all 209 rows in the CSVs; the evidence page shows summary tables and
  pinned rows but does not replace the raw files.
- Report every hypothesis as supported or not supported. Negative and
  tradeoff results are first-class: the legacy stale activations, the gated
  wait/deadline misses, and the hidden-slice fail-open boundary get the same
  space as the safety result.
- Do not add `scenario=` lines; the evidence page uses tables.
- State that the experiment is synthetic/fake-clock and not real telemetry,
  GPU, cluster, or upstream evidence.
- The evidence page has Claim, Setup, Baseline, Result, Boundary, and
  Reproduce sections and does not edit shared indexes.

## Reproduce

```bash
go run ./experiments/binding-freshness \
  -out experiments/binding-freshness/data/binding-freshness.csv
go run ./experiments/binding-freshness \
  -out experiments/binding-freshness/data/binding-freshness-repeat.csv
sha256sum experiments/binding-freshness/data/binding-freshness.csv \
  experiments/binding-freshness/data/binding-freshness-repeat.csv
go test -race -count=1 ./experiments/binding-freshness
```

Run the two passes sequentially with no other CPU-heavy work. Expected: 209
rows, matching SHA-256
`8e7e53b530829a88149802e8c836c4c6a4c70744565950167bea8d7a0a23a966`,
and the test passes.

## Boundary

- Synthetic admission-path inputs with a fake clock and an in-memory
  compare-and-swap lease backend; no filesystem fsync, real latency, GPU,
  cluster, network, telemetry collector, or upstream scheduler is measured.
- Wait and deadline values are fake-clock costs on this fixed grid, not
  production latency or availability predictions.
- The legacy arm is reported as a compatibility risk, not a recommendation.
  The gated arm's safety is limited to the gate, feasibility, and trusted
  source exercised here; hidden slice occupancy remains outside both declared
  and measured channels.
- No measured slice field or fabricated slice telemetry is introduced.
- The opt-in config defaults remain unchanged; no production threshold or
  margin is selected from these tables.
