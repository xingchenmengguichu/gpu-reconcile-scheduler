# Contract model v3: bounded strict-refinement checks

> Module: formal refinement evidence ｜ Maintainer: repo owner ｜ Status: recorded ｜ Last updated: 2026-12-21.
>
> Pre-registration: `experiments/contract-model-v3/README.md` ｜ Frozen CSV: `experiments/contract-model-v3/data/contract-model-v3.csv` ｜ Sidecar: `experiments/contract-model-v3/data/contract-model-v3.csv.meta.json`.

## Claim

Four small bounded transition models cover the strict rules added after model
v2: durable policy across reopen, terminal evidence observation bounds,
measured slice accounting, and activation-window expiry. Every contract arm has
zero violation states and every constructed mutant reaches a positive violation
count (18 total across 8 rows). This is a bounded executable abstraction, not a
machine-checked proof or model checking of production code.

## Setup

- Models: `durable_policy`, `evidence_bounds`, `slice_accounting`,
  `activation_window`, each with contract and one mutant arm.
- Search: deterministic breadth-first search from one initial state per arm;
  fail-closed bounds 200,000 states and depth 64.
- The CSV reports reachable states, transitions, maximum depth, violations,
  and verdict per model/arm; no random seeds or wall-clock inputs.

## Baseline

- Each contract arm disallows the unsafe rule change. Mutants change one rule
  only (drop policy on reopen, accept pre-start evidence, ignore slice
  accounting, ignore activation deadline) and expect a positive violation
  count to demonstrate non-vacuity.

## Result

- Frozen raw CSV SHA-256:
  `82903d1a47a93a362bb977591498fcb0fe62612de70127812c853217c2d156e9`
  (8 data rows + header); repeat bytes are identical.
- Contract arms: 0 violations in all 4 models (12/4/24/6 reachable states,
  depths 4/2/6/3).
- Mutants: violations detected in all 4 models (3 policy-downgrade, 1 pre-start
  evidence, 12 slice-accounting, 2 activation-window states); no mutant missed.
- Production package tests and the ADR 0020 conformance test separately
  exercise the strict APIs on small enumerated inputs; those results are not
  included in this CSV.

## Boundary

- Finite abstract models with small bounds; they do not execute production
  Go code, do not model arbitrary faults/timeouts, and do not prove all
  concrete executions. The hidden-slice/real-provider boundary remains as
  documented in the formal contract.
- Audit found this frozen v3 abstraction treated evidence bounds categorically,
  omitted the activation lower bound and separate scheduled/hard ends, and did
  not model the durable-policy write before reopen. These are preserved as
  historical v3 results and superseded for active semantics by
  [contract-model-v4](contract-model-v4.md); no v3 CSV/hash/sidecar bytes were
  changed.

## Reproduce

```bash
go run ./experiments/contract-model-v3 -out experiments/contract-model-v3/data/contract-model-v3.csv
go run ./experiments/contract-model-v3 -out experiments/contract-model-v3/data/contract-model-v3-repeat.csv
sha256sum experiments/contract-model-v3/data/contract-model-v3.csv experiments/contract-model-v3/data/contract-model-v3-repeat.csv
go test -race -count=1 ./experiments/contract-model-v3
```
