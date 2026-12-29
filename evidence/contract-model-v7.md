# Contract model v7: Kubernetes deletion UID preconditions

> Module: C3 bounded deletion-precondition evidence ｜ Maintainer: repo owner ｜ Status: recorded ｜ Last updated: 2026-12-22.
>
> Pre-registration: `experiments/contract-model-v7/README.md` ｜ Frozen CSV: `experiments/contract-model-v7/data/contract-model-v7.csv` ｜ Sidecar: `experiments/contract-model-v7/data/contract-model-v7.csv.meta.json`.

## Claim

Three dependency-free finite-state models cover the Kubernetes deletion
UID-precondition TOCTOU contract for Pod deletion, ResourceClaim deletion, and
preallocated-claim cleanup: observed old UID, empty/missing UID, same-name
replacement with a new UID, DeleteOptions UID-precondition versus delete-by-name,
conflict fail-closed, and required deletion of the matching old object. All three
contract arms report zero invariant violations and all eighteen constructed
negative-control arms are detected across 21 `(model, arm)` rows. Frozen
v2/v3/v4/v5/v6 artifacts remain unchanged historical evidence. This is a bounded
local fake-client contract model, not a machine proof and not validation of a
real Kubernetes API server or cluster.

## Setup

- Three models, three contract arms, eighteen negative-control arms (six per
  model); total 21 rows. Each row starts from one fixed initial state and runs
  deterministic breadth-first exploration with fail-closed limits (200,000
  states, 4,000,000 transitions, depth 48). No clocks, seeds, or external
  services are used.
- Models and arms:
  - `pod_delete_precondition` (13 states / 12 transitions / depth 3):
    bound old Pod UID, annotation-derived identity without a booking UID,
    existing object with empty observed UID, same-name replacement before
    observation, and same-name replacement between observation and delete;
    invariant requires a destructive Pod delete to carry the observed non-empty
    UID as `DeleteOptions.Preconditions.UID`, fail closed on empty/mismatched
    UID, delete the matching old Pod, and conflict without deleting a same-name
    replacement. `contract`; `mutant_delete_by_name`,
    `mutant_ignore_uid_precondition`, `mutant_empty_uid_deletes`,
    `mutant_trust_observed_uid`, `mutant_conflict_fail_open`,
    `mutant_skip_delete` → `pod_delete_precondition_violation`.
  - `claim_delete_precondition` (13 states / 12 transitions / depth 3): the same
    bounded deletion-precondition grid for a ResourceClaim (bound/observed old
    UID, annotation-derived identity, empty observed UID, replacement before
    observation, replacement after observation). Invariant requires the same
    non-empty observed UID precondition, fail-closed missing/mismatch handling,
    correct old-claim deletion, and replacement survival. `contract`; the same
    six mutants → `claim_delete_precondition_violation`.
  - `claim_cleanup_precondition` (7 states / 6 transitions / depth 3): a
    preallocated ResourceClaim created with a UID from the Create response or
    with an empty UID, and a same-name claim replacement before cleanup Delete.
    Invariant requires cleanup to delete only the claim it created using the
    captured non-empty UID precondition, fail closed on an empty captured UID,
    and conflict without deleting a same-name replacement. `contract`; the same
    six mutants → `claim_cleanup_precondition_violation`.
- Full model descriptions, state grids, and CSV schema are in
  [contract-model-v7/README.md](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/dev/experiments/contract-model-v7/README.md).
- The frozen [contract-model-v6](contract-model-v6.md) artifact is unchanged.

## Baseline

The contract arms require zero primary and total violations; each
negative-control arm must record a positive primary counter and
`verdict=violation_detected`. The runner validates every row before writing a
CSV, so a missed negative control fails closed. Before this artifact, model v6
`reservation_reset_identity` abstracted reset identity across Pod creation and
same-name reuse but did not model destructive Kubernetes `Delete` calls,
`DeleteOptions.Preconditions.UID`, empty observed/captured UID fail-closed
behavior, or preallocated-claim cleanup deletion.

## Result

- Frozen CSV SHA-256:
  `e9642451010b3b672c09a3e5527881058f1fe38986eebb6b2cdfb51bc9318ce4`
  (21 data rows + header); repeat bytes are identical.
- 3/3 contract arms: `total_violations=0`, `verdict=pass`.
- 18/18 negative-control arms: expected primary counter positive,
  `verdict=violation_detected`:
  - `pod_delete_precondition`: delete by name 6, ignore UID precondition 4,
    empty UID deletes 1, trust observed UID 1, conflict fail-open 2, skip
    delete 4 violations.
  - `claim_delete_precondition`: delete by name 6, ignore UID precondition 4,
    empty UID deletes 1, trust observed UID 1, conflict fail-open 2, skip
    delete 4 violations.
  - `claim_cleanup_precondition`: delete by name 3, ignore UID precondition 2,
    empty UID deletes 1, trust observed UID 1, conflict fail-open 1, skip
    delete 2 violations.
- `go test -race -count=1 ./experiments/contract-model-v7` passed; hash pinned
  by `TestFrozenContractModelV7Artifact`.
- Both frozen CSVs and clean `artifactmeta/v1` sidecars were generated from
  source at commit `e9c8db0a4566ff209f4cf043fb17e47c9e5df017`
  (`working_tree_state=clean`, command/runner/go version/OS/CPU recorded in
  each sidecar).

## O3.6 mapping

- `pod_delete_precondition` maps to destructive Pod deletion in the
  reservation-controller runtime (`StopPod`): use the non-empty observed/booking
  UID as `DeleteOptions.Preconditions.UID`; fail closed on an empty or mismatched
  UID; delete the matching Pod; conflict and leave a same-name replacement Pod
  alive. No delete-by-name fallback.
- `claim_delete_precondition` maps to destructive ResourceClaim deletion
  (`DeleteClaim`/`CancelHold`): the same UID-precondition and fail-closed rules
  for a bound or annotation-matched claim.
- `claim_cleanup_precondition` maps to `claim.Preallocator` cleanup after a
  failed bind: delete only the claim created by this operation using the
  non-empty UID captured from the Create response; fail closed on an empty UID
  and conflict without deleting a same-name replacement.
- These models are a **library/local fake-client contract**: they assume the
  Kubernetes API server (in production) or the local fake client (in tests)
  enforces `DeleteOptions.Preconditions.UID` atomically at delete time. They do
  not claim validation against a real API server or cluster.

## Boundary

- Bounded synthetic state machines only; not TLA+/Alloy/Coq, not a
  machine-checked proof, and not model checking of production Go code.
- Negative controls are constructed single-rule arms, not an exhaustive
  mutation campaign.
- DeleteOptions UID precondition enforcement belongs to the Kubernetes API
  server or local fake client; the model assumes that atomic check and does not
  model watch caches, admission webhooks, garbage collection, resource
  versions, kubelet behavior, or real API server/cluster responses.
- No real time, GPU/MIG/NVIDIA DRA, kubelet/kube-scheduler runtime, etcd
  membership/failover, owner-cluster HA, or production operational behavior is
  modeled. No real API server or cluster validation is claimed.

## Reproduce

```bash
go run ./experiments/contract-model-v7 -out experiments/contract-model-v7/data/contract-model-v7.csv
go run ./experiments/contract-model-v7 -out experiments/contract-model-v7/data/contract-model-v7-repeat.csv
sha256sum experiments/contract-model-v7/data/contract-model-v7.csv experiments/contract-model-v7/data/contract-model-v7-repeat.csv
go test -race -count=1 ./experiments/contract-model-v7
bash hack/verify-evidence-repro.sh
```
