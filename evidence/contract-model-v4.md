# Contract model v4: bounded audit-gap refinement models

> Module: C1–C5 bounded refinement evidence ｜ Maintainer: repo owner ｜ Status: recorded ｜ Last updated: 2026-12-22.
>
> Pre-registration: `experiments/contract-model-v4/README.md` ｜ Frozen CSV: `experiments/contract-model-v4/data/contract-model-v4.csv` ｜ Sidecar: `experiments/contract-model-v4/data/contract-model-v4.csv.meta.json`.

## Claim

Sixteen dependency-free finite-state models cover the contract rules audited
after ADR 0022: recovery capacity resurrection, preterminal hard-end release,
activation-window bounds, durable strict policy, evidence timestamps/bits,
slice accounting, dual-channel overlay clocks, restore conflicts, atomic
activation revalidation, DRA stale-generation blocking, replay evidence,
structural pending reclaim, strict config, two-phase snapshot safety, etcd
term/session/revision fencing, and fair bounded progress. All 16 contract arms
have zero invariant violations across 62 `(model, arm)` rows, and all 45
constructed mutants plus one legacy negative-control arm are detected. Frozen
v2/v3 models remain unchanged historical evidence. This is a bounded local
model check, not a machine proof.

## Setup

- 16 models; each model has one contract arm and its listed mutants/legacy
  negative-control arm; total 62 rows (16 contract, 46 expected-violation).
- Each row starts from one fixed initial state and runs deterministic
  breadth-first exploration with fail-closed limits (200,000 states,
  4,000,000 transitions, depth 48).
- Each model writes one primary violation counter; `total_violations` is the
  sum of all 16 counters. Contract arms must be zero; negative-control arms
  must record a positive primary counter. No random seeds, clocks, or external
  services are used.
- Full model descriptions, profile grids, fairness assumptions, and CSV
  schema are in [contract-model-v4/README.md](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/dev/experiments/contract-model-v4/README.md).
- Audit-gap models include corrected semantics for v2 `safety_recovery` and
  `safety_window`, real timestamp/evidence checks, activation start/hard-end
  bounds, and a bounded 2-request fair-progress assumption; v2/v3 artifacts are
  not modified.

## Baseline

The frozen `contract-model-v2` and `contract-model-v3` evidence predates the
ADR 0023 audit fixes. Their rows and hashes remain valid historical artifacts
but do not cover the newer rules or corrected abstractions; see
[contract-model-v2.md](contract-model-v2.md) and
[contract-model-v3.md](contract-model-v3.md).

## Result

- Frozen CSV SHA-256:
  `1a10f4a12592b3d9e8c090f4530c3e69a3c04678ac0eadca886adae64277f4e0`
  (62 data rows + header); repeat bytes are identical.
- 16/16 contract arms: `total_violations=0`, `verdict=pass`.
- 46/46 negative-control arms: expected primary counter positive,
  `verdict=violation_detected` (45 mutants + 1 legacy slice-control arm).
- `go test -race -count=1 ./experiments/contract-model-v4` and
  `go vet ./experiments/contract-model-v4` passed; hash pinned by
  `TestFrozenContractModelV4Artifact`.

## Boundary

- Bounded synthetic state machines only; not TLA+/Alloy/Coq, not a
  machine-checked proof, and not model checking of production Go code.
- Fair progress is conditional on exactly two requests, bounded round-robin
  service, timeout in the next turn, and at most eight steps; it does not claim
  general fairness, starvation-freedom, real-time latency, or cluster
  concurrency.
- Models do not cover real GPU/MIG/NVIDIA DRA/kubelet behavior, real etcd
  membership/failover, owner-cluster HA, or production operational behavior.
- Mutants are deliberate single-rule negative controls, not an exhaustive
  mutation campaign.

## Reproduce

```bash
go run ./experiments/contract-model-v4 -out experiments/contract-model-v4/data/contract-model-v4.csv
go test -race -count=1 ./experiments/contract-model-v4
bash hack/verify-evidence-repro.sh
```
