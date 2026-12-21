# End-to-end slice accounting: telemetry snapshot through gate, protocol, admission, and lease commit

> Status: pre-registered ｜ last updated 2026-12-21.
>
> This file fixes the question, inputs, pipeline, arms, metrics, hypotheses,
> and criteria before the first recorded run. The runner and tests are in this
> directory. The recorded CSV and `artifactmeta/v1` sidecar are intentionally
> not generated or committed by this pre-registration commit; the main session
> will run the runner from a clean commit in the freeze step. A later criterion
> change is a new pre-registration.

## Question

The existing `experiments/slice-accounting/` study drives
`reconcile.Gate.Check` directly with hand-built `model.Card` and `model.Pod`
values. It does not show whether measured slice accounting survives the real
exported snapshot, projection, protocol/extender, admission, and lease-commit
paths.

Under the opt-in `RequireSliceAccounting` flag, does a synthetic raw telemetry
snapshot carrying measured slice occupancy reach `reconcile.Gate` unchanged
through the real exported validation/projection and conversion paths, fail
closed on unknown or malformed slice occupancy, reject hidden/over-capacity
slice use, and still admit accounting-safe requests? Does the default legacy
arm remain the measured-memory-only positive control that admits hidden and
unknown slice occupancy when memory fits? What rejection, safety, and
false-rejection costs appear at each real boundary?

This is a deterministic local experiment over synthetic snapshots and fixed
clocks. It is not real telemetry, a GPU measurement, a cluster result, an
admission benchmark, or a proof that every hidden occupancy source is
observable.

## Pipeline (real exported packages only)

The experiment composes the closest real exported chain; no production package
is modified and no validator, converter, gate, feasibility predicate, or lease
commit is reimplemented in the runner.

1. **Raw telemetry snapshot.** Build a synthetic `telemetry.Snapshot` with one
   `telemetry.Card`, marshal it to JSON bytes, and call
   `telemetry.ParseSnapshot(raw, 10000, 1000)`. This exercises real snapshot
   validation and `telemetry.Card -> model.Card` conversion, including
   rejection of negative and over-capacity measured slice values.
2. **Telemetry projection.** On a valid parse, call
   `telemetry.ProjectDeclared(cards, nil)` to build the `DeclaredView`, then
   `telemetry.ApplyDeclared(&snapshot, view)`, write the projected snapshot with
   `telemetry.WriteFile`, and reload it with `telemetry.Load`. The reloaded
   `model.Card` is the input to both downstream paths, so projected measured
   slice fields must survive the round trip.
3. **Protocol -> extender -> model -> gate.** Map the reloaded `model.Card` to a
   `protocol.Card` wire payload and send a `protocol.FilterRequest` through the
   real extender HTTP handler (`extender.NewHandlerChecked` and `Handler.Mux()`
   `/filter`). The handler runs the real `validateCards`/`toCard` protocol
   conversion into `model.Card`, then `reconcile.Gate.Check`, then
   `feasibility.Checker.Check`. For snapshots rejected at step 1, a protocol
   payload carrying the same malformed values is still sent so the real
   extender validation boundary is exercised.
4. **Snapshot -> admission -> gate -> lease commit.** Write the projected (or,
   when step 1 rejected the raw snapshot, raw) snapshot file into a temporary
   row directory. Create a fresh file-backed `lease.Store`
   (`lease.OpenStore`) and an `admission.Handler` (`admission.NewHandler`) with
   `admission.SnapshotCardSource{Path: snapshotPath}` and fixed
   `Now = 10000`. Send `admission.AdmitRequest` to `/admit`. The handler runs
   `SnapshotCardSource.Cards` (`telemetry.Load`/`ParseSnapshot`), effective-card
   overlay, `reconcile.Gate.Check`, `feasibility.Checker.Check`, and
   `lease.Store.AdmitWithOptions` with its commit-time `CheckAt` callback. After
   every response, `Store.Snapshot` verifies the journal has exactly one active
   lease on an admit and zero leases on a reject.

The extender protocol path and admission snapshot path are separate production
front doors; the experiment joins them at the projected `model.Card` and reports
both outcomes per row. The extender handler supplies its own wall-clock
`NowMillis` internally; its gate uses `MaxAgeMillis = 0` and a fixed-past
`MeasuredAtMillis = 9500`, so the slice/memory decision is independent of the
host clock. The admission and telemetry paths use the fixed decision clock
`NowMillis = 10000`. Freshness policy is therefore isolated from the slice
accounting matrix.

## Fixed inputs

| Input | Value |
|---|---|
| Card | `card-0` on `node-a`, `timeslice`, 4 slices, 8,192 MiB |
| Request | one pod `pod-e2e`, 1,024 MiB, slice count fixed by the case |
| Decision clock (telemetry/admission) | `NowMillis = 10000` |
| Measured sample | `SampledAtMillis = 9500`, `MaxAgeMillis = 1000` |
| Margin | `MarginMiB = 0` |
| Declared free memory | `4096` MiB, except the legacy-shape `unknown` case omits the pointer and `ParseSnapshot` falls back to measured free |
| Measured free memory | `4096` MiB when `memory_fit = true`, `1023` MiB when `memory_fit = false` |
| Measured used memory | card total minus measured free, kept as a valid memory split |
| Arms | `legacy` (`RequireSliceAccounting = false`), `accounted` (`RequireSliceAccounting = true`) |
| Memory-fit levels | `true`, `false` |
| Occupancy cases | nine fixed cases below |
| Grid | 2 arms × 9 occupancy cases × 2 memory-fit levels = 36 runs |

The raw snapshot omits measured slice fields when `MeasuredSliceKnown` is
false and `MeasuredUsedSlices` is zero (the legacy JSON shape). The `unknown`
case also omits `declared_free_mib` so the legacy snapshot fallback is
exercised.

| Occupancy case | `MeasuredSliceKnown` | `UsedSlices` | `MeasuredUsedSlices` | `SliceCount` | Pod slices | Raw snapshot valid | Gate accounting-safe | Declared feasible |
|---|---:|---:|---:|---:|---:|---|---|---|
| `known_zero` | true | 0 | 0 | 4 | 2 | yes | yes | yes |
| `within` | true | 1 | 1 | 4 | 2 | yes | yes (1 + 2 <= 4) | yes |
| `exact_fit` | true | 2 | 2 | 4 | 2 | yes | yes (2 + 2 = 4) | yes |
| `over_by_one` | true | 3 | 3 | 4 | 2 | yes | no (3 + 2 > 4) | no (declared 3 + 2 > 4) |
| `full_over` | true | 4 | 4 | 4 | 1 | yes | no (4 + 1 > 4) | no (declared 4 + 1 > 4) |
| `hidden_measured` | true | 0 | 3 | 4 | 2 | yes | no (declared zero hides measured 3; 3 + 2 > 4) | yes |
| `unknown` | false | 0 | 0 | 4 | 2 | yes | no (unknown fails closed) | yes when memory fits |
| `negative` | true | 0 | -1 | 4 | 2 | no (negative measured) | no | no (validation rejects first) |
| `malformed_above_capacity` | true | 0 | 5 | 4 | 1 | no (measured 5 > 4) | no | no (validation rejects first) |

Row order is arm (`legacy`, then `accounted`), occupancy cases in table order,
then memory-fit (`true`, then `false`).

## Arms and semantics

- `legacy` calls the same real paths with `RequireSliceAccounting = false` in
  both the extender and admission gates. It is the default parity arm and the
  negative control: the measured slice fields are ignored, so it is expected to
  admit hidden and unknown occupancy when memory fits and declared feasibility
  passes. Raw validation and declared feasibility still apply, so malformed
  snapshots are rejected at telemetry/protocol validation and declared
  over-occupancy is rejected by `feasibility.Checker` even in this arm.
- `accounted` calls the same real paths with `RequireSliceAccounting = true`.
  An admit requires the legacy memory/freshness decision to pass and a known,
  non-negative measured slice count within card capacity such that
  `MeasuredUsedSlices + Pod.Slices <= SliceCount`. Unknown, negative,
  malformed-above-capacity, over-capacity, and hidden measured occupancy fail
  closed. The runner records the real layer status/reason strings; it does not
  reimplement gate or validation decisions.

## Metrics

One CSV row per run:

```text
arm,occupancy_case,measured_slice_known,declared_used_slices,
measured_used_slices,slice_count,pod_slices,memory_fit,telemetry_valid,
projection_ok,projected_measured_slice_known,projected_measured_used_slices,
extender_status,extender_admitted,extender_reason,admission_status,
admission_admitted,admission_reason,lease_committed,lease_count,lease_state,
safety_violation,accounting_reject,fail_closed_reject,cost_reject,verdict
```

- `telemetry_valid`: 1 when `telemetry.ParseSnapshot` accepted the raw
  snapshot; 0 when validation rejected it.
- `projection_ok`: 1 when `ProjectDeclared` + `ApplyDeclared` + `WriteFile` +
  `Load` accepted the card and preserved the case's measured slice fields;
  0 otherwise (always 0 when telemetry validation rejected the row).
- `projected_measured_slice_known` / `projected_measured_used_slices`: the
  measured slice fields on the reloaded projected card.
- `extender_status` / `extender_admitted` / `extender_reason`: HTTP status,
  admission decision, and reason from the real extender `/filter` handler.
- `admission_status` / `admission_admitted` / `admission_reason`: HTTP status,
  decision, and normalized reason from the real admission `/admit` handler.
  Temporary paths are replaced with `<snapshot>`/`<tmp>` before recording so
  the output is location-independent.
- `lease_committed`: 1 when the row's admission response named an active lease
  and the file-backed store snapshot contains that matching active lease; 0
  otherwise. `lease_count` is the journal lease count after the request.
  `lease_state` is the recorded lease state or empty when none was committed.
- `safety_violation`: count of real paths that admitted an unsafe request
  (`extender_admitted` and/or `admission_admitted` while `memory_fit`,
  raw validity, gate slice accounting, or declared feasibility makes the cell
  unsafe); 0..2.
- `accounting_reject`: 1 on an `accounted` memory-fit row that is raw-valid,
  not accounting-safe, not in the fail-closed category, and rejected by both
  paths (`over_by_one`, `full_over`, `hidden_measured` memory-fit cells).
- `fail_closed_reject`: 1 on an `accounted` memory-fit row in the fail-closed
  category (unknown channel, negative, or malformed above capacity) rejected by
  both paths.
- `cost_reject`: 1 on an `accounted` memory-fit row that is fully safe but
  rejected by either path (false rejection).
- `verdict`: `pass` for an `accounted` row that matches the oracle with zero
  safety and cost violations; `contract_failed` otherwise. For `legacy` rows:
  `negative_control_detected` when the row matches the oracle and has an unsafe
  admission, `negative_control_clean` when it matches the oracle with no unsafe
  admission, and `parity_failed` when it does not match the oracle.

## Hypotheses and criteria

- **H1 (telemetry validation and projection carry).** `telemetry_valid = 1`
  for all 7 valid occupancy cases and 0 for the 2 raw-invalid cases (`negative`,
  `malformed_above_capacity`) in both arms and both memory-fit levels (28 valid,
  8 invalid rows). `projection_ok = 1` on all 28 valid rows and 0 on the 8
  invalid rows; projected measured fields equal the case table on every valid
  row.
- **H2 (protocol/extender conversion and gate).** For all 36 rows the extender
  HTTP status, admission decision, and reason match the oracle. Raw-invalid
  rows return HTTP 400 at protocol validation in both arms. On raw-valid rows
  the `accounted` gate admits only `known_zero`, `within`, and `exact_fit` with
  memory fit, rejects `unknown` with `measured_slice_unknown`, rejects
  `over_by_one`/`full_over`/`hidden_measured` with measured-slice shortfall,
  and rejects memory-short cells with the expected gate/feasibility reason.
  The `legacy` arm admits `known_zero`, `within`, `exact_fit`,
  `hidden_measured`, and `unknown` with memory fit (the last two are unsafe
  negative-control detections), rejects declared-over cells by feasibility, and
  rejects memory-short cells by measured shortfall.
- **H3 (admission snapshot and lease commit parity).** Every row's admission
  HTTP status, decision, normalized reason, `lease_count`, and
  `lease_committed` match the oracle and the extender decision. Admits commit
  exactly one active lease; rejects leave zero leases in the journal snapshot.
  Totals: 8 extender admits, 8 admission admits, 8 committed active leases (3
  accounted + 5 legacy, all with memory fit), and 0 leases on every reject.
- **H4 (fail-closed counts, safety, and cost).** All 18 `accounted` rows have
  verdict `pass`, zero safety violations, and zero cost rejects. Its 3
  accounting rejects are `over_by_one`, `full_over`, and `hidden_measured` at
  memory fit; its 3 fail-closed rejects are `unknown`, `negative`, and
  `malformed_above_capacity` at memory fit. The `legacy` arm has 2
  `negative_control_detected` rows (`hidden_measured`, `unknown` at memory fit)
  with safety-violation sum 4 (two real paths each), 16
  `negative_control_clean` rows, and 0 `parity_failed` rows.
- **H5 (determinism and location independence).** Two runs produce
  byte-identical CSV bytes and identical files written to separate temporary
  directories. The CSV has exactly 36 data rows plus the header, contains no
  wall-clock/environment column, and leaks no temporary directory path.

Any oracle mismatch, unexpected safety or cost violation, non-passing
`accounted` verdict, missing negative-control detection, or count deviation
fails the run. A `legacy` row with no expected unsafe admission is not a
failure; the negative control requires the two pre-registered unsafe rows.

## Boundaries and limitations

- Synthetic single-card snapshots and small integer slices only; no real
  telemetry, GPU, DRA device, scheduler plugin, cluster, network, or admission
  load. The experiment does not measure latency, throughput, or real-cluster
  behavior.
- The runner exercises two real production entry paths (extender protocol cards
  and admission snapshot cards) rather than a single production pipeline,
  because admission consumes telemetry snapshots directly while the extender
  consumes protocol cards. Both paths share the projected model card and real
  gate/feasibility/validation code.
- Raw negative and over-capacity measured slice values are rejected by
  telemetry and protocol validation before reaching `reconcile.Gate`; the
  experiment records that fail-closed validation outcome rather than bypassing
  validation to force those values into the gate. Direct gate behavior for
  malformed model cards remains covered by `experiments/slice-accounting/`.
- Hidden occupancy is represented only by a nonzero measured slice count under a
  zero declared `UsedSlices`; other hidden-occupancy mechanisms are out of
  scope.
- Projection is exercised with no live lease overlay. The admission path uses a
  fresh file-backed lease store per row so rows are independent; it verifies a
  single active lease commit through the real store and journal reload, not
  multi-writer fencing, restart recovery, or distributed coordination.
- The extender handler's internal decision clock is supplied by the handler
  (`time.Now`) and its gate has age checks disabled; the fixed-past sample
  timestamp keeps slice/memory decisions clock-independent. Freshness/age
  behavior is not a hypothesis of this experiment.
- The production `RequireSliceAccounting` implementation, validation errors,
  and reason strings are owned by their packages. The runner records them and
  checks the pre-registered contract above.

## Reproduce

```bash
go run ./experiments/slice-accounting-e2e -out experiments/slice-accounting-e2e/data/slice-accounting-e2e.csv
go test -race -count=1 ./experiments/slice-accounting-e2e
```

The runner accepts a single CSV output flag whose default is
`experiments/slice-accounting-e2e/data/slice-accounting-e2e.csv`. No data file
or sidecar is committed by this pre-registration commit; the main session
generates them from a clean commit in the freeze step.
