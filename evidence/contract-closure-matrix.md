# Contract closure matrix: local full-chain C1–C5 traces

> Module: C1–C5 cross-layer closure evidence ｜ Maintainer: repo owner ｜ Status: recorded ｜ Last updated: 2026-12-22.
>
> Pre-registration: `experiments/contract-closure-matrix/README.md` ｜ Frozen CSV: `experiments/contract-closure-matrix/data/contract-closure-matrix.csv` ｜ Sidecar: `experiments/contract-closure-matrix/data/contract-closure-matrix.csv.meta.json`.

## Claim

Four fixed local scenarios across three seeds each produce 66 stage rows (22
distinct scenario/stage pairs) that match their expected contract labels. Every
row reports `pass=1` and `verdict=pass`, exercising the exported components
together across placement planning, admission HTTP, file-journal recovery,
synthetic DRA generation replacement, and two-phase eviction evidence. This is
a local loopback/file-journal matrix; it makes no claim about a real cluster,
kubelet, GPU/MIG, etcd cluster, or HA.

## Setup

- Four scenarios × three seeds (`1`, `2`, `3`) = 66 rows.
- Execution substrate: loopback HTTP admission handlers, temporary file-backed
  lease journals, and synthetic in-memory DRA/preemption state only.
- Scenarios and stages:
  - `strict_clean_reopen` (5 stages): `plan_window`, `admission_reserve`,
    `admission_activate`, `strict_evidence`, `restart_reopen`.
  - `stale_activation_replan` (6 stages): `plan_window`,
    `admission_reserve`, `stale_activation_rejected`, `unreserve_pending`,
    `restart_reopen`, `replan_window`.
  - `strict_hard_end_restart` (6 stages): `reserve_active`,
    `strict_hard_end_window`, `strict_evidence_gate`,
    `strict_evidence_complete`, `restart_reopen`, `terminal_replan_window`.
  - `dra_stale_generation` (5 stages): `dra_allocate_gen1`,
    `dra_replace_pool`, `dra_stale_blocked`, `dra_release_realloc`,
    `eviction_evidence_order`.
- Every row compares `expected` with `observed`; a mismatch fails the run
  without writing a CSV. Full scenario details and CSV schema are in
  [contract-closure-matrix/README.md](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/dev/experiments/contract-closure-matrix/README.md).
- Related evidence: bounded models [contract-model-v5](contract-model-v5.md)
  and concrete traces [contract-refinement-v2](contract-refinement-v2.md).

## Baseline

The individual layers are covered by unit/race tests, the bounded models, and
the refinement matrices; this matrix records a single deterministic table of
the cross-layer chain including reopen/recovery and stale-generation paths.
The durable controller/reservation runtime is covered separately by
`controller-admission-restart` and `controller-loop`.

## Result

- Frozen CSV SHA-256:
  `f05f3b5e504a05072d524ef70b4b4bdf8d40498549c92abf503f2fede3e11634`
  (66 data rows + header); repeat bytes are identical.
- 66/66 rows: `expected == observed`, `pass=1`, `verdict=pass`.
- Scenario row counts: `strict_clean_reopen` 15, `stale_activation_replan`
  18, `strict_hard_end_restart` 18, `dra_stale_generation` 15.
- `go test -race -count=1 ./experiments/contract-closure-matrix` passed; hash
  pinned by `TestFrozenContractClosureMatrixArtifact`.
- Both frozen CSVs and sidecars were generated from source at commit
  `21ae56c56bb2e462a002d302319637c96a601fd7`; sidecars explicitly record
  `working_tree_state=clean` because the runner source matches that clean
  commit while parallel documentation edits existed in the working tree.

## Boundary

- Loopback HTTP and temporary file journals only; not a real Kubernetes API
  server, kubelet, kube-scheduler, etcd cluster, identity/auth stack, or
  network failure model.
- Synthetic DRA devices and in-memory preemption lifecycle only; no real
  GPU/MIG, DRI/CDI, or NVIDIA DRA driver behavior, and no HA/failover.
- Seeds choose deterministic local case parameters; they are not probabilistic
  load tests and do not measure latency, throughput, or scale.
- Controller/reservation runtime paths, C4 long-run progress, and real-cluster
  operations are outside this matrix.

## Reproduce

```bash
go run ./experiments/contract-closure-matrix -out experiments/contract-closure-matrix/data/contract-closure-matrix.csv
go run ./experiments/contract-closure-matrix -out experiments/contract-closure-matrix/data/contract-closure-matrix-repeat.csv
sha256sum experiments/contract-closure-matrix/data/contract-closure-matrix.csv experiments/contract-closure-matrix/data/contract-closure-matrix-repeat.csv
go test -race -count=1 ./experiments/contract-closure-matrix
bash hack/verify-evidence-repro.sh
```
