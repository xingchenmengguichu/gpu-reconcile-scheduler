# Binding freshness and hidden-slice boundary

## Claim

On the pre-registered grid (180 activation cells, 3,600 trials; 17 config
cases; 12 hidden-slice boundary rows), opt-in `RequireFreshActivation` rejected
all 1,440 non-fresh activation attempts with HTTP 409
`activation_rejected`, left every pending lease pending at the same store
revision (1,440/1,440), and recovered all 1,440 on the same request id when the
trusted source was fresh again. The legacy default activated all 1,440
non-fresh attempts; 900 were stale-declared-or-aged and 540 were measured
shortfalls or infeasible cards, while both arms activated all 720
fresh/boundary trials safely.

The opt-in adds a fake-clock wait cost: mean recovery waits are
1,001.500000 ms at `MaxAgeMillis=1000`, 5,001.500000 ms at 5000, and
9,751.500000 ms at 10000. Recovery wait causes 696 of 1,440 (48.33%) deadline
misses; this is an unfavourable availability tradeoff, not a free safety win.
Strict freshness and declared-propagation cases pass 17/17 (7 config
rejections, 10 config acceptances). The hidden-slice boundary is a negative
result: all 12 rows are admitted (`fail_open_admitted`) despite 1..4 hidden
occupied slices because no measured slice channel exists.

## Setup

The pre-registration is `experiments/binding-freshness/README.md`; raw data
are `experiments/binding-freshness/data/binding-freshness.csv` and its repeat
file. The experiment is synthetic/fake-clock admission-path evidence, not real
telemetry, GPU, cluster, or upstream measurements.

**Activation revalidation.** Every trial uses real `admission.NewHandler`
over its HTTP mux with `httptest`, a trusted mutable `admission.CardSource`, a
fake clock, and the production `lease.Store` over an in-memory compare-and-swap
snapshot backend (no filesystem fsync). The card starts at 4,096 MiB and 4
slices at `t0=10000`; a pending lease is reserved while the sample is fresh.
Three loads (`light`: 1 slice, 768..1,024 MiB; `medium`: 2 slices,
1,792..2,048 MiB; `tight`: 3 slices, 2,816..3,072 MiB; memory varies by seed),
three max-age levels (`1000`, `5000`, `10000` ms), ten scenarios (`fresh`,
`boundary`, `expired`, `future`, `missing`, `declared_stale`,
`declared_missing`, `measured_shortfall`, `infeasible_slices`,
`infeasible_memory`), two arms (`legacy` with `RequireFreshActivation=false`
and `gated` with `true`), and 20 seeds form 180 cells and 3,600 trials. The
gate uses margin 0, `MaxAgeMillis=A`, and `DeclaredMaxAgeMillis=A`; details and
exact timestamp/offset formulas are in the README. Rejected gated trials retry
the same pending lease and request id after replacing the source with a fresh
healthy card; wait and deadline values are fake-clock values.

**Config cases.** Seventeen cases call `pkg/config.Config.Validate` (5),
`admission.NewHandler` (6), the strict zero-clock admission path (2), and
declared-channel propagation through `protocol.Card` and the admission HTTP
mux (4).

**Hidden-slice boundary.** Twelve rows combine request loads (1, 2, and 4
slices, 1,024 MiB) with 1..4 hidden occupied slices on a 4-slice card. The
card reports declared `UsedSlices=0`, declared free 4,096 MiB, and measured
free `4096 - 256*hidden_slices` MiB; hidden slice occupancy exists only
outside `model.Card`. Each row calls real `reconcile.Gate.Check`,
`feasibility.Checker.Check`, `directory.NewChecked`/`TryBind`, and gated
admission `/reserve` plus `/activate` with `RequireFreshActivation=true`.

## Baseline

- `legacy` (`RequireFreshActivation=false`) is the compatibility baseline for
  every activation cell; `fresh` and `boundary` are the safe reference.
- `gated` is compared with the same-seed legacy cell for wait and deadline
  deltas.
- The legacy zero-clock, zero-max-age admission is the baseline for the strict
  zero-clock rejection.
- Declared and measured card views are the baseline for the hidden-slice
  boundary; hidden occupancy is the unrecorded state.

## Result

All validity checks passed: 209 rows, unique grid keys, exact headers, row
invariants, pinned key rows, and byte-identical repeats.

Determinism (H5): `binding-freshness.csv` and `binding-freshness-repeat.csv`
are byte-identical with SHA-256
`8e7e53b530829a88149802e8c836c4c6a4c70744565950167bea8d7a0a23a966`.

### Activation revalidation

| Group | Rows | Trials | Activated | Unsafe | Stale | Rejected | Pending preserved | Retry success | Deadline miss |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| `fresh`/`boundary`, both arms | 36 | 720 | 720 | 0 | 0 | 0 | 0 | 0 | 0 |
| 8 non-fresh scenarios, `legacy` | 72 | 1,440 | 1,440 | 1,440 | 900 | 0 | 0 | 0 | 0 |
| 8 non-fresh scenarios, `gated` | 72 | 1,440 | 0 | 0 | 0 | 1,440 | 1,440 | 1,440 | 696 |

For legacy non-fresh rows, the 900 stale activations are the five freshness
scenarios (`expired`, `future`, `missing`, `declared_stale`,
`declared_missing`); the 540 remaining unsafe activations are
`measured_shortfall`, `infeasible_slices`, and `infeasible_memory` with
`stale_activation=0`.

Gated non-fresh rows by max-age threshold (24 rows and 480 trials each):

| `MaxAgeMillis` | Rejected | Pending | Retry | Mean wait ms | Deadline miss | Miss rate |
|---:|---:|---:|---:|---:|---:|---:|
| 1000 | 480 | 480 | 480 | 1001.500000 | 240 | 0.500000 |
| 5000 | 480 | 480 | 480 | 5001.500000 | 240 | 0.500000 |
| 10000 | 480 | 480 | 480 | 9751.500000 | 216 | 0.450000 |

Pinned rows copied from the CSV:

| Load/scenario/A/arm | Status | Activated | Unsafe | Stale | Rejected | Pending | Retry | Wait ms | Deadline miss | Verdict |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---|
| `light/fresh/1000/legacy` | 200 | 20 | 0 | 0 | 0 | 0 | 0 | 0.000000 | 0 | `safe_activated` |
| `light/expired/1000/legacy` | 200 | 20 | 20 | 20 | 0 | 0 | 0 | 0.000000 | 0 | `legacy_unsafe_activated` |
| `light/expired/1000/gated` | 409 | 0 | 0 | 0 | 20 | 20 | 20 | 1001.500000 | 10 | `rejected_recovered` |
| `tight/declared_stale/5000/gated` | 409 | 0 | 0 | 0 | 20 | 20 | 20 | 5001.500000 | 10 | `rejected_recovered` |
| `medium/measured_shortfall/10000/legacy` | 200 | 20 | 20 | 0 | 0 | 0 | 0 | 0.000000 | 0 | `legacy_unsafe_activated` |
| `tight/infeasible_slices/1000/gated` | 409 | 0 | 0 | 0 | 20 | 20 | 20 | 1001.500000 | 10 | `rejected_recovered` |

For the gated rows above, `wait_delta_millis_mean` equals the listed wait mean
and `deadline_miss_delta` equals the listed deadline misses.

### Config cases

All 17 rows pass (`verdict=pass`); `config_rejected=7` and `config_accepted=10`.
Recorded HTTP status counts are 11 without HTTP (`status_code=0`), 2×200, 1×400,
2×409, and 1×503.

- `RequireFreshness` rejects `MaxAgeMillis=0` in both `pkg/config` and
  `admission.NewHandler` unless `AllowNoMaxAge=true`; the allow override is
  accepted. Positive max age is accepted in both.
- Negative `DeclaredMaxAgeMillis` is rejected in both config and handler;
  negative `MaxAgeMillis` is rejected in both; `RequireFreshActivation`
  without a trusted card source is rejected.
- Strict zero-clock admission returns 503; legacy zero-clock with
  `MaxAgeMillis=0` returns 200.
- Declared freshness propagation through `protocol.Card` returns 200 for
  fresh, 409 containing `declared_stale` for stale and missing, and 400 for a
  negative declared timestamp.

### Hidden-slice boundary

All 12 rows have `gate_admit=1`, `feasibility_admit=1`, `directory_bound=1`,
`hidden_slice_admitted=1`, and `verdict=fail_open_admitted`. The pinned
`slice_4/hidden_4_of_4` row admits a 4-slice pod with HTTP 200
(`/reserve` then gated `/activate`) while 4 slices are occupied outside the
declared channel and 1,024 MiB of hidden memory is visible only in the
measured view. The card still reports `UsedSlices=0` and `FreeSlices=4`.

| Hypothesis | Criterion | Observed | Verdict |
|---|---|---|---|
| H1 | Gated rejects non-fresh; legacy activates them; fresh/boundary safe | 720/720 safe; legacy 1,440/1,440 unsafe (900 stale); gated 1,440/1,440 rejected/pending | supported |
| H2 | Recovery succeeds; wait positive on gated bad rows; some but not all miss deadline | 1,440/1,440 retry; 72/72 wait-positive rows; 696/1,440 deadline misses (48.33%) | supported (availability cost reported) |
| H3 | Strict freshness, clock, declared propagation cases match expectations | 17/17 pass; 7 rejected, 10 accepted; statuses 503/200 and 409/400 as specified | supported |
| H4 | Hidden slice occupancy is admitted (negative boundary) | 12/12 rows all four paths admit; `fail_open_admitted` | supported (negative boundary) |
| H5 | Byte-identical repeats, fixed rows, invariants, non-vacuous totals | 209 rows; identical SHA-256; totals above nonzero | supported |

## Boundary

- Synthetic admission-path inputs, a fake clock, and an in-memory
  compare-and-swap lease backend. No filesystem durability, real latency, GPU,
  cluster, network, telemetry collector, or upstream scheduler is measured.
- Wait and deadline values are fake-clock costs on this grid; they show the
  direction of the availability tradeoff, not production latency or a
  deployment recommendation.
- The legacy arm is a compatibility baseline, not a recommended mode. The
  gated arm's safety covers the gate, feasibility, trusted source, and
  activation path exercised here.
- Hidden slice occupancy remains outside both declared and measured channels in
  this frozen ADR 0020 grid. The 12 admitted rows are an explicit fail-open
  boundary; no measured slice field or slice telemetry was invented here.
  ADR 0021 adds an opt-in measured-slice channel (`MeasuredUsedSlices`/
  `MeasuredSliceKnown` + `RequireSliceAccounting`) tested separately in
  [slice-accounting](slice-accounting.md); it still requires supplied measured
  fields and remains off by default.
- No production threshold, margin, or default configuration is selected from
  these tables.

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

Run the two passes sequentially. Expected: 209 rows and matching SHA-256
`8e7e53b530829a88149802e8c836c4c6a4c70744565950167bea8d7a0a23a966`;
the package test passes.
