# Measured slice accounting gate: opt-in slice occupancy and fail-closed cost

> Status: pre-registered ｜ recorded 2026-12-21.
>
> This file fixes the question, inputs, grid, arms, metrics, hypotheses,
> criteria, and reporting rules. The recorded CSV, repeat, and clean sidecars
> are checked in under `data/`. A later criterion change is a new
> pre-registration.

## Question

When the production `reconcile.Gate` has `RequireSliceAccounting` enabled, does
it reject cards whose measured slice occupancy is unknown, negative,
malformed, over capacity, or hidden behind a zero declared `UsedSlices`, while
still admitting within-capacity requests and preserving the legacy
`RequireSliceAccounting=false` decision as a negative control? What rejection
count and false-rejection cost does the opt-in accounting check pay?

This is a deterministic local gate study. It is not a real telemetry sample, a
GPU measurement, a cluster result, or a proof that every hidden occupancy
source is observable.

## Fixed inputs

| Input | Value |
|---|---|
| Card | `node-a/card-0`, 4 slices, 8,192 MiB, timeslice |
| Request | one pod, 1,024 MiB, slice count fixed by the occupancy case |
| Decision clock | `NowMillis=10000` |
| Measured sample | `MeasuredAtMillis=9500`, `MaxAgeMillis=1000` |
| Margin | `MarginMiB=0` |
| Declared free memory | `4096` MiB in every cell |
| Measured free memory | `4096` MiB when `memory_fit=true`, `1023` MiB when `memory_fit=false` |
| Arms | `legacy` (`RequireSliceAccounting=false`), `accounted` (`RequireSliceAccounting=true`) |
| Memory-fit levels | `true`, `false` |
| Occupancy cases | eight fixed cases below |
| Grid | 2 arms × 8 occupancy cases × 2 memory-fit levels = 32 runs |

The card carries `MeasuredSliceKnown`, `MeasuredUsedSlices`, and the declared
`UsedSlices` from the case table. The measured free/used memory split stays
consistent with the card total.

| Occupancy case | `MeasuredSliceKnown` | `UsedSlices` | `MeasuredUsedSlices` | `SliceCount` | Pod slices | Accounting-safe admit |
|---|---:|---:|---:|---:|---:|---|
| `within` | true | 1 | 1 | 4 | 2 | yes (1 + 2 <= 4) |
| `exact_fit` | true | 2 | 2 | 4 | 2 | yes (2 + 2 = 4) |
| `over_by_one` | true | 3 | 3 | 4 | 2 | no (3 + 2 > 4) |
| `full_over` | true | 4 | 4 | 4 | 1 | no (4 + 1 > 4) |
| `hidden_measured` | true | 0 | 3 | 4 | 2 | no (declared zero hides measured 3; 3 + 2 > 4) |
| `unknown` | false | 0 | 0 | 4 | 2 | no (unknown fails closed) |
| `negative` | true | 0 | -1 | 4 | 2 | no (negative fails closed) |
| `malformed_above_capacity` | true | 0 | 5 | 4 | 1 | no (measured 5 > slice count 4) |

Row order is arm (`legacy`, then `accounted`), occupancy cases in table order,
then memory-fit (`true`, then `false`).

## Arms and semantics

- `legacy` calls `reconcile.Gate.Check` with `RequireSliceAccounting=false`.
  The new measured-slice fields are present on the card but ignored, matching
  the legacy memory-only gate. This arm is the negative control: it is expected
  to admit unsafe slice occupancy when memory fits.
- `accounted` calls the same production `reconcile.Gate.Check` with
  `RequireSliceAccounting=true`. The pre-registered contract is: an admit
  requires the legacy memory/freshness decision to pass **and** a known,
  non-negative measured slice count that fits within the card's slice count
  together with the request (`0 <= MeasuredUsedSlices` and
  `MeasuredUsedSlices + Pod.Slices <= SliceCount`). Unknown, negative,
  malformed-above-capacity, over-capacity, and hidden measured occupancy fail
  closed. The runner records the production decision and reason string; it
  does not reimplement the gate decision.

## Metrics

One CSV row per run:

```text
arm,occupancy_case,measured_slice_known,declared_used_slices,
measured_used_slices,slice_count,pod_slices,memory_fit,admitted,reason,
safety_violation,accounting_reject,fail_closed_reject,cost_reject,verdict
```

- `safety_violation`: 1 when the gate admits although either memory is short
  or the occupancy case is not accounting-safe; 0 otherwise.
- `accounting_reject`: 1 when the request is rejected while memory fits and
  the occupancy case is not accounting-safe (an over/hidden occupancy reject
  in the accounted arm).
- `fail_closed_reject`: 1 when the request is rejected while memory fits and
  the case is `unknown`, `negative`, or `malformed_above_capacity` (the
  explicit fail-closed reject count).
- `cost_reject`: 1 when the request is rejected although memory fits and the
  occupancy case is accounting-safe (false rejection).
- `verdict`: `pass` for an `accounted` row with zero safety violations and
  zero cost rejects; `contract_failed` otherwise; `negative_control_detected`
  for a `legacy` row with a safety violation; `mutant_missed` for a `legacy`
  row with no safety violation.

## Hypotheses and criteria

- **H1 (accounted safety).** Every `accounted` row admits exactly when memory
  fits and the occupancy case is accounting-safe. All unsafe cases are
  rejected; `safety_violation=0` and `cost_reject=0` in all 16 accounted rows.
- **H2 (fail-closed counts).** In the accounted arm, `fail_closed_reject=1` on
  the three `unknown`/`negative`/`malformed_above_capacity` memory-fit cells
  (memory-short cells are rejected by the memory check instead), and
  `accounting_reject=1` on the three
  `over_by_one`/`full_over`/`hidden_measured` memory-fit cells.
- **H3 (legacy negative control).** The `legacy` arm matches the memory-only
  decision and admits unsafe slice occupancy in at least the hidden, over, and
  unknown memory-fit cases (`safety_violation > 0`), demonstrating the check
  is not already implied by the legacy gate.
- **H4 (cost).** The accounted arm has zero false rejections on `within` and
  `exact_fit` memory-fit cells; its only rejects are the pre-registered
  accounting/unsafe or memory-short cells. No wall-clock or environment column
  is written.
- **H5 (determinism).** Two runs produce byte-identical CSV output; the
  runner writes only to its output flag and tests write only to a temporary
  directory.

A contract arm with a non-zero safety violation or cost reject fails the run.
A legacy arm with no safety violation fails the negative-control criterion.

## Boundaries

- The experiment exercises `reconcile.Gate.Check` only. It does not exercise
  `feasibility.Checker`, admission HTTP, the DRA driver, the scheduler plugin,
  or a real GPU.
- Slice counts are small synthetic integers; memory is fixed at 1,024 MiB per
  request. Hidden occupancy is represented only by a nonzero measured slice
  count under a zero declared `UsedSlices`; other hidden-occupancy mechanisms
  are out of scope.
- The production `RequireSliceAccounting` implementation and reason strings
  are owned by the production package. The runner records the reason string
  verbatim and checks only the admission contract above.
- The frozen CSV, repeat CSV, and their clean sidecars are checked in under
  `data/`; the columns are described above and pinned by the runner tests.

## Frozen result

Recorded CSV SHA-256: `2fa2193640b6d1442f8d8dc7cbf157a43b1d37bfabdbb4fa99a93a4f478e0176` (repeat identical). 32 rows; accounted arm has 0 safety/cost violations, 3 fail-closed rejects and 3 occupancy rejects in memory-fit cells; legacy admits the 6 unsafe cells as negative control.
Sidecars record source commit `693325b0552ba63558f0f9ac7308166837ba9905` with clean tree state.

## Reproduce

```bash
go run ./experiments/slice-accounting
go test ./experiments/slice-accounting -v
```

The runner accepts a single CSV output flag whose default is
`experiments/slice-accounting/data/slice-accounting.csv`. The recorded CSV and
its `artifactmeta/v1` sidecar are generated from a clean commit in the freeze
step, not by this pre-registration commit.
