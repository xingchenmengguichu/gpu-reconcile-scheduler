# Strict hard-end isolation experiment

> Module: C5 strict refinement evidence ｜ Maintainer: repo owner ｜ Status: recorded ｜ Last updated: 2026-12-21.
>
> Pre-registration: `experiments/strict-hard-end/README.md` ｜ Frozen CSV: `experiments/strict-hard-end/data/strict-hard-end.csv` ｜ Sidecar: `experiments/strict-hard-end/data/strict-hard-end.csv.meta.json`.

## Claim

Across 12 deterministic production `placement.PlanWindows` runs, the legacy
hard-end projection schedules an incoming pod at the active lease's
`HardEndMillis` even without terminal evidence (3/3 negative-control seeds),
while opt-in `StrictHardEnd` rejects all 3 active-lease seeds with
`ErrNoWindow` and produces zero premature reuse. When the lease is actually
released, both arms schedule immediately at `now` with zero wait, showing that
the difference is isolated to projection without evidence.

## Setup

- Single card `node-a/card-0`, 4 slices, 8,192 MiB; incoming pod 1 slice,
  1,024 MiB, duration 500 ms, earliest start `now`, search horizon 10,000 ms.
- Active lease: full-card 4 slices/8,192 MiB, start 500 ms, hard end 2,000 ms;
  terminal case: released lease ending at 2,000 ms.
- Arms: `legacy_projection` (`StrictHardEnd=false`) and `strict_hard_end`
  (`StrictHardEnd=true`); seeds 1–3 vary the clock onset (1,000/1,200/1,400 ms).
- Independent oracle checks booking presence, start/wait, premature reuse, and
  verdict.

## Baseline

- Legacy projection uses the pre-ADR-0020 behavior: an active lease with an
  explicit hard end is treated as releasing at that hard end for planning.
  Terminal leases are ignored by both arms because their terminal state is
  already persisted.

## Result

- Frozen raw CSV SHA-256:
  `d05b0cedb7b2a87fbce481366914d929b456c76b7096e20825dadb531781f56a`
  (12 data rows + header); repeat bytes are identical.
- Legacy active rows: 3/3 book the incoming pod at `start_millis=2000` with
  `wait_millis` 1,000/800/600 and `premature_reuse=1`.
- Strict active rows: 3/3 have `booked=false`, `rejected=1`, zero premature
  reuse, and zero oracle violations.
- Terminal rows: 6/6 book at `now` with zero wait in both arms.
- Cost: strict hard end rejects all 3 active rows in this bounded grid; this
  is the recorded safety/wait trade-off, not a throughput claim.

## Boundary

- Single-card synthetic planner trace; no controller runtime, Pod lifecycle,
  kubelet, DRA, admission HTTP, cluster, GPU, or wall-clock measurement. The
  grid does not cover multi-card packing, gang scheduling, or expiration
  timing beyond the fixed horizon.

## Reproduce

```bash
go run ./experiments/strict-hard-end -out experiments/strict-hard-end/data/strict-hard-end.csv
go run ./experiments/strict-hard-end -out experiments/strict-hard-end/data/strict-hard-end-repeat.csv
sha256sum experiments/strict-hard-end/data/strict-hard-end.csv experiments/strict-hard-end/data/strict-hard-end-repeat.csv
go test -race -count=1 ./experiments/strict-hard-end
```
