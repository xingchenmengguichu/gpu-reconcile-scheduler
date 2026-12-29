# Concrete API refinement matrix for ADR 0023 contract fixes

> Module: concrete-to-abstract refinement evidence ｜ Maintainer: repo owner ｜ Status: recorded ｜ Last updated: 2026-12-22.
>
> Pre-registration: `experiments/contract-refinement/README.md` ｜ Frozen CSV: `experiments/contract-refinement/data/contract-refinement.csv` ｜ Sidecar: `experiments/contract-refinement/data/contract-refinement.csv.meta.json`.

## Claim

Ten fixed exported-API traces produce the abstract outcomes predicted by the
ADR 0023 contract rules: separate declared/measured overlay clocks, duplicate
live restore rejection, durable strict-policy reopen without mutation,
replay-evidence mismatch rejection, structural pending exact-device reclaim,
DRA stale-generation device blocking, activation device revalidation,
disabled-gate strict configuration rejection, strict terminal evidence, and
activation-window lower/upper bounds. All 10 rows have
`refinement_match=1` and `oracle_violation=0`. This is a concrete trace matrix,
not exhaustive refinement checking or a proof.

## Setup

- Ten deterministic cases, each against a temporary file-backed lease store,
  in-memory DRA allocator, or loopback admission HTTP server; no external
  service, cluster, GPU, or credential.
- Each case projects the concrete observation to a fixed abstract label
  (`expected`) and compares it with the observed label; `refinement_match=1`
  only on equality.
- Full case list and reproduction commands are in
  [contract-refinement/README.md](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/dev/experiments/contract-refinement/README.md).
- Cases exercise merged ADR 0023 code paths: `pkg/lease`, `pkg/dra`,
  `pkg/admission` (real handler over loopback HTTP).

## Baseline

Unit/race tests cover each individual bug and the bounded model v4 covers the
abstract transitions, but before this matrix there was no single deterministic
table mapping concrete exported API traces to abstract contract labels.

## Result

- Frozen CSV SHA-256:
  `fbff540fce2b6e4a47b7b70ac7dbcbbaa64ccfbf5fd801f3ab9357dd22185580`
  (10 data rows + header); repeat bytes are identical.
- 10/10 `verdict=pass`, `refinement_match=1`, `oracle_violation=0`; components:
  `pkg/lease` 7, `pkg/admission` 2, `pkg/dra` 1.
- Hash pinned by `TestFrozenContractRefinementArtifact`;
  `go test -race -count=1 ./experiments/contract-refinement` passed.

## Boundary

- Ten local concrete traces only; no exhaustive state-space traversal, no
  code-level refinement proof, and no production model checking.
- Loopback HTTP and temporary file journals only; no Kubernetes API/kubelet,
  real DRA driver, GPU/MIG, cluster, or HA.
- Does not replace the bounded model-v4 mutants or the unit/race regression
  suite; failures in any one layer remain visible separately.

## Reproduce

```bash
go run ./experiments/contract-refinement -out experiments/contract-refinement/data/contract-refinement.csv
go test -race -count=1 ./experiments/contract-refinement
bash hack/verify-evidence-repro.sh
```
