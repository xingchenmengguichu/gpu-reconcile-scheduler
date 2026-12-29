# Contract model v5: interleaving, durability, and hold-window models

> Module: C1–C5 bounded refinement evidence ｜ Maintainer: repo owner ｜ Status: recorded ｜ Last updated: 2026-12-22.
>
> Pre-registration: `experiments/contract-model-v5/README.md` ｜ Frozen CSV: `experiments/contract-model-v5/data/contract-model-v5.csv` ｜ Sidecar: `experiments/contract-model-v5/data/contract-model-v5.csv.meta.json`.

## Claim

Four dependency-free finite-state models cover interleaving and durability
rules added for contract closure: activation revalidation under concurrent
device/snapshot changes, two-phase preemption crash recovery, uncertain commit
retry with a durable record, and hold-safe interval planning. All four
contract arms report zero invariant violations and all ten constructed
negative-control arms are detected across 14 `(model, arm)` rows. Frozen
v2/v3/v4 models remain unchanged historical evidence. This is a bounded local
model check, not a machine proof.

## Setup

- Four models, four contract arms, ten negative-control arms; total 14 rows.
- Each row starts from one fixed initial state and runs deterministic
  breadth-first exploration with fail-closed limits (200,000 states,
  4,000,000 transitions, depth 48). No clocks, seeds, or external services are
  used.
- Models and arms:
  - `activation_interleaving`: `contract`; `mutant_commit_after_change`,
    `mutant_ignore_device_change`, `mutant_ignore_snapshot_change` →
    `activation_interleaving_violation`.
  - `preempt_two_phase_crash`: `contract`; `mutant_free_on_pod_gone_only`,
    `mutant_free_before_terminal_durable`,
    `mutant_resurrect_terminal_on_restore` →
    `preempt_two_phase_crash_violation`.
  - `commit_uncertain_retry`: `contract`; `mutant_duplicate_on_retry`,
    `mutant_drop_durable_on_uncertain` → `commit_uncertain_retry_violation`.
  - `hold_interval_planning`: `contract`; `mutant_ignore_hold_interval`,
    `legacy_ignore_hold_interval` → `hold_interval_planning_violation`.
- Full model descriptions, state grids, and CSV schema are in
  [contract-model-v5/README.md](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/dev/experiments/contract-model-v5/README.md).
- The frozen [contract-model-v4](contract-model-v4.md) artifact is unchanged;
  v5 covers separate interleaving/durability transitions and a planning-rule
  profile rather than re-running the v4 audit-gap models.

## Baseline

The contract arms require zero primary and total violations; each
negative-control arm must record a positive primary counter and
`verdict=violation_detected`. The runner validates every row before writing a
CSV, so a missed negative control fails closed. Before this artifact there was
no frozen bounded model for activation interleaving, two-phase preemption
crashes, uncertain commit retries, or hold-interval planning.

## Result

- Frozen CSV SHA-256:
  `6bf9d070dd1c4c2bdb8219a859abdb7f488f238a0ebdb27768dc71e3a9520867`
  (14 data rows + header); repeat bytes are identical.
- 4/4 contract arms: `total_violations=0`, `verdict=pass`.
- 10/10 negative-control arms: expected primary counter positive,
  `verdict=violation_detected` (nine constructed mutants plus one legacy
  hold-interval control).
- `go test -race -count=1 ./experiments/contract-model-v5` passed; hash pinned
  by `TestFrozenContractModelV5Artifact`.
- Both frozen CSVs and sidecars were generated from source at commit
  `21ae56c56bb2e462a002d302319637c96a601fd7`; sidecars explicitly record
  `working_tree_state=clean` because the runner source matches that clean
  commit while parallel documentation edits existed in the working tree.

## Boundary

- Bounded synthetic state machines only; not TLA+/Alloy/Coq, not a
  machine-checked proof, and not model checking of production Go code.
- Negative controls are constructed single-rule arms, not an exhaustive
  mutation campaign.
- `hold_interval_planning` is a planning-rule profile model, not a
  multi-request scheduler; `commit_uncertain_retry` abstracts a single durable
  request record, not a real consensus/etcd client.
- Models do not cover real GPU/MIG/NVIDIA DRA/kubelet behavior, real etcd
  membership/failover, real-time clocks, owner-cluster HA, or production
  operational behavior.

## Reproduce

```bash
go run ./experiments/contract-model-v5 -out experiments/contract-model-v5/data/contract-model-v5.csv
go run ./experiments/contract-model-v5 -out experiments/contract-model-v5/data/contract-model-v5-repeat.csv
sha256sum experiments/contract-model-v5/data/contract-model-v5.csv experiments/contract-model-v5/data/contract-model-v5-repeat.csv
go test -race -count=1 ./experiments/contract-model-v5
bash hack/verify-evidence-repro.sh
```
