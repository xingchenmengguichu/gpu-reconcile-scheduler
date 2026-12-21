# Contract model v3: bounded strict-refinement transition checks

> Status: pre-registered ｜ frozen: not yet (Phase 1 source and tests only).

This directory contains bounded finite-state models for the strict refinement
rules added after `contract-model-v2`: durable strict policy across reopen,
terminal evidence observation bounds, measured slice accounting, and activation
window expiry. It is a deterministic local model check over explicit finite
bounds, not a machine-checked proof and not model checking of production code.

Each row is one `(model, arm)` breadth-first search from one fixed initial
state. Every contract arm must have zero violation states. Every constructed
mutant changes one rule and must reach a positive violation count. Global
search limits fail closed (`200,000` states, depth `64`).

## Models and mutants

| Model | State | Contract rule | Mutant |
|---|---|---|---|
| `durable_policy` | policy enabled/restored, reopen flag, active/done flags | Once terminal evidence policy is enabled it survives reopen and blocks evidence-free completion | `mutant_drop_policy_on_reopen` clears the policy on reopen and detects the downgrade |
| `evidence_bounds` | evidence absent/pre-start/valid, active/released | Active release requires valid in-lifetime evidence; pre-start evidence cannot release | `mutant_accept_prestart_evidence` accepts pre-start evidence and reaches an unsafe released state |
| `slice_accounting` | measured slice knowledge, measured used slices 0..2, pod slices 0..2, admitted | Strict measured-slice accounting admits only known, within-capacity requests | `mutant_ignore_slice_accounting` admits unknown or over-capacity occupancy |
| `activation_window` | clock 0..2, scheduled end 1, activated | Activation at or after the scheduled end is rejected | `mutant_ignore_activation_window` accepts activation at/after the deadline |

## Reproduce (after Phase 2 freeze)

```bash
go run ./experiments/contract-model-v3 -out experiments/contract-model-v3/data/contract-model-v3.csv
go run ./experiments/contract-model-v3 -out experiments/contract-model-v3/data/contract-model-v3-repeat.csv
sha256sum experiments/contract-model-v3/data/contract-model-v3.csv experiments/contract-model-v3/data/contract-model-v3-repeat.csv
go test -race -count=1 ./experiments/contract-model-v3
go vet ./experiments/contract-model-v3
```
