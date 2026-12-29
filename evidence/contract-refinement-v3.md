# Contract refinement v3: recovery capacity, evidence bounds, and eviction snapshot traces

> Module: concrete-to-abstract refinement evidence ｜ Maintainer: repo owner ｜ Status: recorded ｜ Last updated: 2026-12-22.
>
> Pre-registration: `experiments/contract-refinement-v3/README.md` ｜ Frozen CSV: `experiments/contract-refinement-v3/data/contract-refinement-v3.csv` ｜ Sidecar: `experiments/contract-refinement-v3/data/contract-refinement-v3.csv.meta.json`.

## Claim

Seven fixed exported-API traces—five contract rows and two negative-control
rows—cover the API refinement gaps left after v1/v2: evidence-gated recovery
capacity across file-journal reopen, strict terminal-evidence timestamp
bounds, two-phase eviction snapshot restart and fail-closed loading, restore
live-identity conflicts, and terminal placement capacity projection. Contract
rows report `refinement_match=1`, `oracle_violation=0`, and `verdict=pass`;
each legacy negative control is detected with `refinement_match=0`,
`oracle_violation=1`, and `verdict=violation_detected`. All seven rows have
`verdict=pass` under the matrix criteria. Frozen v1
[contract-refinement](contract-refinement.md) and v2
[contract-refinement-v2](contract-refinement-v2.md) remain unchanged. This is a
fixed trace matrix, not exhaustive refinement checking or a proof.

## Setup

- Seven deterministic cases: five `contract` and two `negative_control`, each
  using only temporary files, in-memory state, and exported Go APIs.
- Components covered: `pkg/lease` (5 rows: durable recovery capacity, evidence
  bounds, restore identity conflicts), `pkg/preempt` (1 row: two-phase snapshot
  restart), and `pkg/placement` (1 row: terminal capacity projection).
- Required case coverage includes `recovery_capacity_terminal_durable`,
  `evidence_bounds_zero_or_future`, and `eviction_snapshot_restart`.
- Negative-control semantics are deliberate: a control row encodes a
  legacy/opt-out probe whose observed behavior differs from the contract
  label. Detection means `refinement_match=0`, `oracle_violation=1`, and
  `verdict=violation_detected`; a match (`1/0/pass`) on a negative-control row
  would mean the control was missed and fails the run.
- Full case list and CSV schema are in
  [contract-refinement-v3/README.md](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/dev/experiments/contract-refinement-v3/README.md).

## Baseline

The v1 matrix covers ADR 0023 release paths and v2 adds placement strict hard
end/hold-safe planning, two-phase eviction ordering, DRA stale-generation
release/reuse, slice-accounting fail-closed, and strict evidence completion.
This v3 matrix adds the concrete API rows for recovery-capacity durability
and reopen, zero/pre-lifetime/future terminal-evidence timestamp bounds,
two-phase snapshot restart/corruption/missing fail-closed behavior, other live
identity restore conflicts (claim, claim UID, allocation, partition), and
terminal placement capacity projection. No external service, cluster, GPU, or
credential is used.

## Result

- Frozen CSV SHA-256:
  `59a97f91158f33668b15cfee8c278f0b23d6b663462848705ee97cf646bf0c98`
  (7 data rows + header); repeat bytes are identical.
- 5/5 contract rows: `refinement_match=1`, `oracle_violation=0`,
  `verdict=pass` (`recovery_capacity_terminal_durable`,
  `evidence_bounds_zero_or_future`, `eviction_snapshot_restart`,
  `restore_conflict_live_identity`, `placement_terminal_capacity_projection`).
- 2/2 negative-control rows: `refinement_match=0`, `oracle_violation=1`,
  `verdict=violation_detected` (`recovery_capacity_legacy_control`,
  `evidence_bounds_legacy_control`).
- `go test -race -count=1 ./experiments/contract-refinement-v3` passed; hash
  pinned by `TestFrozenContractRefinementV3Artifact`.
- Clean `artifactmeta/v1` sidecars are generated from the committed source in
  the clean-commit freeze step; the runner does not fabricate commit or
  working-tree provenance.

## Boundary

- Seven fixed local traces only; no exhaustive refinement relation, no
  state-space traversal, no code-level refinement proof, and no production
  model checking.
- Temporary file journals and snapshots plus in-memory directory, lease, and
  preemption state only; no real Kubernetes API server, kubelet,
  kube-scheduler, DRI/CDI, GPU/MIG, cluster, etcd, or HA behavior is exercised.
- Does not replace the bounded model v4/v5 artifacts or the unit/race
  regression suite; failures in any one layer remain visible separately.

## Reproduce

```bash
go run ./experiments/contract-refinement-v3 -out experiments/contract-refinement-v3/data/contract-refinement-v3.csv
go run ./experiments/contract-refinement-v3 -out experiments/contract-refinement-v3/data/contract-refinement-v3-repeat.csv
sha256sum experiments/contract-refinement-v3/data/contract-refinement-v3.csv experiments/contract-refinement-v3/data/contract-refinement-v3-repeat.csv
go test -race -count=1 ./experiments/contract-refinement-v3
bash hack/verify-evidence-repro.sh
```
