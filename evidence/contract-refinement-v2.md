# Contract refinement v2: placement, eviction, DRA, slice, and evidence traces

> Module: concrete-to-abstract refinement evidence ｜ Maintainer: repo owner ｜ Status: recorded ｜ Last updated: 2026-12-22.
>
> Pre-registration: `experiments/contract-refinement-v2/README.md` ｜ Frozen CSV: `experiments/contract-refinement-v2/data/contract-refinement-v2.csv` ｜ Sidecar: `experiments/contract-refinement-v2/data/contract-refinement-v2.csv.meta.json`.

## Claim

Ten fixed exported-API traces—six contract rows and four negative-control
rows—match their contract labels across placement, preemption lifecycle, DRA,
reconciliation slice accounting, and lease terminal evidence. Contract rows
report `refinement_match=1`, `oracle_violation=0`, and `verdict=pass`; each
negative control is detected with `refinement_match=0`, `oracle_violation=1`,
and `verdict=violation_detected`. All ten rows have `verdict=pass` under the
matrix criteria. Frozen v1 [contract-refinement](contract-refinement.md)
remains unchanged. This is a fixed trace matrix, not exhaustive refinement
checking or a proof.

## Setup

- Ten deterministic cases: six `contract` and four `negative_control`, each
  using only temporary files, in-memory DRA/preemption state, and exported Go
  APIs.
- Components covered: `pkg/placement` (strict hard end, hold-safe interval
  planning), `pkg/preempt` (`EvictionLifecycle` two-phase ordering), `pkg/dra`
  (stale-generation block and explicit release), `pkg/reconcile` (strict
  measured-slice accounting), and `pkg/lease` (strict terminal evidence).
- Negative-control semantics are deliberate: a control row encodes a
  legacy/opt-out probe whose observed behavior differs from the contract
  label. Detection means `refinement_match=0`, `oracle_violation=1`, and
  `verdict=violation_detected`; a match (`1/0/pass`) on a negative-control row
  would mean the control was missed and fails the run.
- Full case list and CSV schema are in
  [contract-refinement-v2/README.md](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/dev/experiments/contract-refinement-v2/README.md).

## Baseline

The v1 refinement matrix covers ADR 0023 release paths. This v2 matrix adds
placement strict hard end and hold-interval planning, two-phase eviction
ordering, DRA stale-generation release/reuse, slice-accounting fail-closed,
and terminal-evidence completion, each paired with its own legacy control
where applicable. No external service, cluster, GPU, or credential is used.

## Result

- Frozen CSV SHA-256:
  `b5833cc0dcad2a9da006fac2b79eac8d928a8671d89bab5179eccf1b05939cfb`
  (10 data rows + header); repeat bytes are identical.
- 6/6 contract rows: `refinement_match=1`, `oracle_violation=0`,
  `verdict=pass`.
- 4/4 negative-control rows: `refinement_match=0`, `oracle_violation=1`,
  `verdict=violation_detected` (`strict_hard_end_legacy_control`,
  `hold_interval_legacy_control`, `slice_accounting_legacy_control`,
  `strict_evidence_legacy_control`).
- `go test -race -count=1 ./experiments/contract-refinement-v2` passed; hash
  pinned by `TestFrozenContractRefinementV2Artifact`.
- Both frozen CSVs and sidecars were generated from source at commit
  `21ae56c56bb2e462a002d302319637c96a601fd7`; sidecars explicitly record
  `working_tree_state=clean` because the runner source matches that clean
  commit while parallel documentation edits existed in the working tree.

## Boundary

- Ten fixed local traces only; no exhaustive refinement relation, no state-space
  traversal, no code-level refinement proof, and no production model checking.
- No real Kubernetes API server, kubelet, kube-scheduler, DRI/CDI, GPU/MIG,
  cluster, or HA behavior is exercised.
- Does not replace the bounded model v4/v5 artifacts or the unit/race
  regression suite; failures in any one layer remain visible separately.

## Reproduce

```bash
go run ./experiments/contract-refinement-v2 -out experiments/contract-refinement-v2/data/contract-refinement-v2.csv
go run ./experiments/contract-refinement-v2 -out experiments/contract-refinement-v2/data/contract-refinement-v2-repeat.csv
sha256sum experiments/contract-refinement-v2/data/contract-refinement-v2.csv experiments/contract-refinement-v2/data/contract-refinement-v2-repeat.csv
go test -race -count=1 ./experiments/contract-refinement-v2
bash hack/verify-evidence-repro.sh
```
