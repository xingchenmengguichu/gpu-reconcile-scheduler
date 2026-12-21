# Measured slice accounting gate experiment

> Module: C1 strict refinement evidence ｜ Maintainer: repo owner ｜ Status: recorded ｜ Last updated: 2026-12-21.
>
> Pre-registration: `experiments/slice-accounting/README.md` ｜ Frozen CSV: `experiments/slice-accounting/data/slice-accounting.csv` ｜ Sidecar: `experiments/slice-accounting/data/slice-accounting.csv.meta.json`.

## Claim

Across 32 deterministic production `reconcile.Gate.Check` runs, the opt-in
`RequireSliceAccounting` path admits only known, within-capacity measured slice
occupancy; unknown, negative, malformed-above-capacity, hidden-measured, and
pod-plus-used over-capacity cases fail closed with the dedicated result codes.
The legacy arm ignores the optional measured-slice fields and records the
expected unsafe acceptances as a negative control. No accounted arm falsely
rejected a safe request.

## Setup

- Card: `node-a/card-0`, 4 slices, 8,192 MiB, timeslice form; measured sample
  at `9500 ms`, decision clock `10000 ms`, max age `1000 ms`, margin `0`.
- Arms: `legacy` (`RequireSliceAccounting=false`) and `accounted`
  (`RequireSliceAccounting=true`).
- Grid: 2 arms × 8 occupancy cases (`within`, `exact_fit`, `over_by_one`,
  `full_over`, `hidden_measured`, `unknown`, `negative`,
  `malformed_above_capacity`) × 2 memory-fit levels = 32 runs.
- Independent oracle checks the production admit/reason result and classifies
  safety, fail-closed, accounting-reject, and cost counters.

## Baseline

- `legacy` is the pre-ADR-0020 default: measured-slice fields are ignored, so
  memory-fit cards with hidden or invalid slice occupancy are admitted. It is
  expected to show positive safety-violation cells, not to pass the accounted
  contract.

## Result

- Frozen raw CSV SHA-256:
  `2fa2193640b6d1442f8d8dc7cbf157a43b1d37bfabdbb4fa99a93a4f478e0176`
  (32 data rows + header); repeat bytes are identical.
- `accounted`: 16/16 cells pass the oracle with zero safety violations and zero
  cost rejects; 3 memory-fit cells are fail-closed rejects (`unknown`,
  `negative`, `malformed_above_capacity`) and 3 memory-fit cells are
  occupancy rejects (`over_by_one`, `full_over`, `hidden_measured`).
- `legacy`: 6/6 memory-fit unsafe cases (three over/hidden and three
  unknown/invalid cases) are admitted as `negative_control_detected`; safe
  cells remain admitted.
- The opt-in strict check creates no production default change: legacy results
  and all existing frozen experiment artifacts are unchanged.

## Boundary

- Synthetic gate inputs only; no telemetry collector, real GPU, cluster,
  controller, or proof that every hidden slice source is observable. The
  measured-slice channel is optional metadata; a deployment that does not
  populate `MeasuredSliceKnown` must leave the opt-in flag off or accept
  fail-closed rejections.

## Reproduce

```bash
go run ./experiments/slice-accounting -out experiments/slice-accounting/data/slice-accounting.csv
go run ./experiments/slice-accounting -out experiments/slice-accounting/data/slice-accounting-repeat.csv
sha256sum experiments/slice-accounting/data/slice-accounting.csv experiments/slice-accounting/data/slice-accounting-repeat.csv
go test -race -count=1 ./experiments/slice-accounting
```
