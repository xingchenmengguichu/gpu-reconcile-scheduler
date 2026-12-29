# Contract model v6: commit clock, strict slice accounting, and reset identity

> Module: C1–C5 bounded refinement evidence ｜ Maintainer: repo owner ｜ Status: recorded ｜ Last updated: 2026-12-22.
>
> Pre-registration: `experiments/contract-model-v6/README.md` ｜ Frozen CSV: `experiments/contract-model-v6/data/contract-model-v6.csv` ｜ Sidecar: `experiments/contract-model-v6/data/contract-model-v6.csv.meta.json`.

## Claim

Three dependency-free finite-state models cover commit-clock activation
freshness/window, strict measured-slice fail-closed accounting, and
reservation-reset identity safety. All three contract arms report zero invariant
violations and all eleven constructed negative-control arms are detected across
14 `(model, arm)` rows. Frozen v2/v3/v4/v5 models and refinement v1/v2/v3
artifacts remain unchanged historical evidence. This is a bounded local model
check, not a machine proof.

## Setup

- Three models, three contract arms, eleven negative-control arms; total 14
  rows. Each row starts from one fixed initial state and runs deterministic
  breadth-first exploration with fail-closed limits (200,000 states, 4,000,000
  transitions, depth 48). No clocks, seeds, or external services are used.
- Models and arms:
  - `activation_commit_clock` (71 states / 70 transitions / depth 3):
    entry/commit clock grid 1..5 over two schedule scenarios; invariant requires
    an accepted activation to be fresh and inside the scheduled/hard window at
    the commit clock. `contract`; `mutant_entry_clock_freshness`,
    `mutant_entry_clock_window`, `mutant_skip_freshness`, `mutant_skip_window`
    → `activation_commit_clock_violation`.
  - `activation_slice_accounting` (15 states / 14 transitions / depth 2):
    strict measured-slice card variants (known 0/1/2 used, unknown, negative
    used). Invariant requires strict activation to accept only known,
    non-negative, fitting occupancy and reject unknown/negative/shortfall.
    `contract`; `mutant_accept_unknown`, `mutant_accept_negative`,
    `mutant_ignore_shortfall`, `legacy_ignore_slice_accounting` →
    `activation_slice_accounting_violation`.
  - `reservation_reset_identity` (21 states / 25 transitions / depth 6):
    request/booking present, Pod created before UID persistence, same-name Pod
    reused with a new UID, allocated claim. Invariant requires reset never to
    delete a Pod with absent/mismatched persisted UID, never delete an allocated
    claim, and never drop the request/booking. `contract`;
    `mutant_delete_pod_by_name`, `mutant_delete_allocated_claim`,
    `mutant_drop_request_on_reset` → `reservation_reset_identity_violation`.
- Full model descriptions, state grids, and CSV schema are in
  [contract-model-v6/README.md](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/dev/experiments/contract-model-v6/README.md).
- The frozen [contract-model-v5](contract-model-v5.md) artifact is unchanged.

## Baseline

The contract arms require zero primary and total violations; each
negative-control arm must record a positive primary counter and
`verdict=violation_detected`. The runner validates every row before writing a
CSV, so a missed negative control fails closed. Before this artifact there was
no frozen bounded model for entry-vs-commit activation clocks, strict
measured-slice unknown/negative fail-closed behavior, or reset identity across
Pod-creation/UID-persistence crash and same-name Pod reuse.

## Result

- Frozen CSV SHA-256:
  `6d22f268a667b9eb01ec84725217a967b898b0c856d97fa3b100ff1809bf34af`
  (14 data rows + header); repeat bytes are identical.
- 3/3 contract arms: `total_violations=0`, `verdict=pass`.
- 11/11 negative-control arms: expected primary counter positive,
  `verdict=violation_detected` (10 constructed mutants plus 1 legacy
  measured-slice control):
  - `activation_commit_clock`: entry-clock freshness 4, entry-clock window 6,
    skip freshness 7, skip window 12 violations.
  - `activation_slice_accounting`: accept unknown 3, accept negative 1, ignore
    shortfall 1, legacy ignore slice fields 5 violations.
  - `reservation_reset_identity`: delete Pod by name 6, delete allocated claim
    4, drop request 8 violations.
- `go test -race -count=1 ./experiments/contract-model-v6` passed; hash pinned
  by `TestFrozenContractModelV6Artifact`.
- Both frozen CSVs and clean `artifactmeta/v1` sidecars were generated from
  source at commit `25cd49818dac3df748d6f21897e20072884c008e`
  (`working_tree_state=clean`, command/runner/go version/OS/CPU recorded in
  each sidecar).

## Boundary

- Bounded synthetic state machines only; not TLA+/Alloy/Coq, not a
  machine-checked proof, and not model checking of production Go code.
- Negative controls are constructed single-rule arms, not an exhaustive
  mutation campaign.
- `activation_commit_clock` uses discrete abstract clock values rather than
  wall time; `activation_slice_accounting` models the strict admission decision
  over supplied card fields rather than telemetry parsing or a real sensor;
  `reservation_reset_identity` abstracts Pod/UID/claim lifecycle rather than
  running a real Kubernetes controller.
- No real time, GPU/MIG/NVIDIA DRA, kubelet/kube-scheduler runtime, etcd
  membership/failover, owner-cluster HA, or production operational behavior is
  modeled.

## Reproduce

```bash
go run ./experiments/contract-model-v6 -out experiments/contract-model-v6/data/contract-model-v6.csv
go run ./experiments/contract-model-v6 -out experiments/contract-model-v6/data/contract-model-v6-repeat.csv
sha256sum experiments/contract-model-v6/data/contract-model-v6.csv experiments/contract-model-v6/data/contract-model-v6-repeat.csv
go test -race -count=1 ./experiments/contract-model-v6
bash hack/verify-evidence-repro.sh
```
