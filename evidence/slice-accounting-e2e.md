# Measured slice accounting end-to-end chain

> Module: C1 measured-slice transport-to-commit evidence ｜ Maintainer: repo owner ｜ Status: recorded ｜ Last updated: 2026-12-21.
>
> Pre-registration: `experiments/slice-accounting-e2e/README.md` ｜ Frozen CSV: `experiments/slice-accounting-e2e/data/slice-accounting-e2e.csv` ｜ Sidecar: `experiments/slice-accounting-e2e/data/slice-accounting-e2e.csv.meta.json`.

## Claim

A synthetic telemetry snapshot carrying optional measured-slice fields crosses
the real telemetry/projection/protocol/extender/admission code paths into
`reconcile.Gate` and a file-backed lease commit. With
`RequireSliceAccounting=true`, all 18 accounted cells follow the pre-registered
oracle (0 safety/cost violation; 3 clean admits, 3 `measured_shortfall`
rejects, 6 `measured_slice_shortfall` rejects, 2 `measured_slice_unknown`
rejects, and 4 telemetry-invalid rejects), while the default/legacy arm admits
the two unsafe cells as a negative control. This is a synthetic single-card
chain, not real telemetry or a GPU/cluster result.

## Setup

- Card `card-0` / node `node-a`: 4 slices, 8,192 MiB, timeslice form; Pod
  requests 1,024 MiB and 1–2 slices; decision clock 10,000 ms; sample time
  9,500 ms; max age 1,000 ms; margin 0.
- Occupancy cases (9): `known_zero` (0/0), `within` (1/1), `exact_fit` (2/2),
  `over_by_one` (3/3), `full_over` (4/4), `hidden_measured` (declared 0,
  measured 3), `unknown` (legacy snapshot shape without measured field),
  `negative` (-1 measured), `malformed_above_capacity` (5 measured > 4).
- Grid: 2 arms (`legacy`, `accounted`) × 9 occupancy cases × 2 memory-fit
  levels = 36 rows.
- Chain: synthetic JSON `telemetry.Snapshot` →
  `telemetry.ParseSnapshot(10000, 1000)` → `ProjectDeclared` →
  `ApplyDeclared` → `WriteFile`/`Load` round-trip → `protocol.Card` →
  `extender.NewHandlerChecked` `/filter` → `reconcile.Gate.Check` +
  `feasibility.Checker`; and snapshot file → `admission.Handler` `/admit` →
  effective card → gate/feasibility → `lease.Store.AdmitWithOptions` with
  commit-time `CheckAt` and journal snapshot inspection.
- Legacy arm keeps `RequireSliceAccounting=false`; accounted arm enables it.

## Baseline

The existing `slice-accounting` experiment tested only `reconcile.Gate.Check`
with hand-constructed cards. This experiment checks the exported conversion
and admission commit paths and includes telemetry/protocol rejection stages
that reject malformed values before the gate.

## Result

- Frozen CSV SHA-256:
  `7d2ee1ad0eaf8159ada2a781d11c2600248b0e463c8828aa5230812641be91cb`
  (36 data rows + header); repeat bytes are identical.
- Accounted arm: 18/18 `pass`; reason counts: `ok` 3,
  `measured_shortfall` 3, `measured_slice_shortfall` 6,
  `measured_slice_unknown` 2, telemetry invalid measured slice count 4;
  `safety_violation=0`, `cost_reject=0`, committed leases only on clean admits.
- Legacy arm: 16 `negative_control_clean`, 2 `negative_control_detected`
  (`hidden_measured` and `unknown` with memory-fit true); each legacy
  negative-control row records `safety_violation=2` (extender + admission
  both admitted an unsafe cell), showing the opt-in check is load-bearing.
- `go test -race -count=1 ./experiments/slice-accounting-e2e` passed.

## Boundary

- Synthetic single-card/small-integer inputs; no real telemetry source, GPU,
  cluster, scheduler plugin, or DRA device.
- The extender and admission snapshot paths are reported separately and meet
  at the projected `model.Card`; the experiment does not claim a live lease
  overlay or production telemetry adapter.
- Negative/over-capacity values are rejected at telemetry/protocol validation
  before the gate; direct gate behavior remains covered by
  [slice-accounting.md](slice-accounting.md).
- Projection does not apply a live lease overlay; each row uses an independent
  file-backed lease store.

## Reproduce

```bash
go run ./experiments/slice-accounting-e2e -out experiments/slice-accounting-e2e/data/slice-accounting-e2e.csv
go test -race -count=1 ./experiments/slice-accounting-e2e
```
