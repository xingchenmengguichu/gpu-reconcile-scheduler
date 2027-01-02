# Experiment inventory

This directory contains the pre-registered, deterministic local studies,
reference scenarios, and environment-gated harnesses used by the repository.
It is an inventory, not a second results page: each entry links its own README
and the matching page under `evidence/`.

> **Active scope (2027-01-01):** the evidence classes and claim levels are
> defined by the matrix in [`docs/scope.md`](../docs/scope.md#evidence-boundary).
> `single-node/` is the only real-GPU protocol; `active-contract-model` and
> `active-loop` are deterministic active checks; `active-faults` is a
> deterministic active failure matrix; `active-lifecycle` is the deterministic
> five-state lease lifecycle state-machine model with `claim_grade=false`;
> `active-multicard` is a deterministic
> two-card model and functional experiment with `claim_grade=false`;
> `active-catalog`, `active-capacity-ledger`, `active-regional-plan`,
> `active-role-placement`, and `active-optimization` are deterministic
> core-library model experiments with `claim_grade=false`; `active-load` is
> loopback timing and soak only; the kind
> active-loop smoke under `test/e2e/active-loop/` is functional wiring; WSL2
> platform-limited output is `claim_grade=false`; and native Linux outputs
> remain owner-gated. All other experiment directories are frozen historical
> records. Required CI runs the active package tests (including the short
> active load run) and single-node harness tests plus the provenance
> status/navigation locks; frozen experiment byte-reproduction runs in the
> non-required historical job.
>
> Closed-loop hop mapping is in
> [closed-loop-trace](../docs/architecture/closed-loop-trace.md); long-lived
> external validation boundaries are in
> [open-boundaries](../docs/architecture/open-boundaries.md).

## Reproduction classes

| Class | Meaning | Byte reproduction |
|---|---|---|
| `byte-repro` | Pure local deterministic runner with frozen checked-in CSV output(s). | Required by `hack/verify-evidence-repro.sh`. |
| `timing` | Loopback concurrency or latency measurements; timings and host metadata vary. | Shape/criteria tests only; excluded from byte comparison. |
| `live-cluster` | Runs against a local kind/k3s cluster and optionally a real GPU. | CI transcript/evidence only; excluded. |
| `host-measurement` | Records host `nvidia-smi` samples on a real card. | Evidence/hash only; excluded. |
| `input-cli` | Offline what-if tool driven by caller-supplied JSONL/CSV input. | Excluded; no frozen experiment grid. |
| `reference-scenario` | Small simulator demo tied to `make demo`; not a matrix. | Pinned demo output, not a dataset. |
| `owner-gated` | Harness/protocol exists but execution needs an approved environment. | Not run in this repository. |
| `active` | The single-node thesis protocol and harness. | Required CI runs the harness unit tests; raw outputs are recorded after a workstation run. |
| `active-functional` | Deterministic synthetic closed-loop experiment over production admission, lease, journal, extender, and leaseagent code. | Required CI runs the package test; the test replays and verifies the checked-in CSV and summary. |
| `active-fault` | Deterministic production lease and admission failure matrix with pinned CSV and summary beside the runner. | Required CI runs the package test; the test replays and verifies the checked-in hash pins. |
| `active-model` | Deterministic model/functional experiment over active production packages, including placement, gate, feasibility, lease overlay, and the four active core libraries, with pinned CSV and summary beside the runner. | Required CI runs the package test; the test replays and verifies the checked-in hash pins. |
| `functional-wiring` | Synthetic kind or gated component smoke of the closed loop, for example `test/e2e/active-loop/run.sh`. | For the active-loop smoke, required CI runs the packaged `kind active-loop chart` job and verifies its scenario manifest; the scheduled/manual `active-loop-e2e` workflow is optional. No GPU, not claim-grade, and not paper input. |

New deterministic experiment directories must contain frozen CSV output(s),
byte-identical repeat output(s), and clean `artifactmeta/v1` sidecars. Older
frozen artifacts are not retroactively annotated; their missing or historical
sidecars are classified explicitly by `test/provenance`.

`active-loop/` is a synthetic functional experiment and `active-faults/` is a
deterministic failure matrix whose CSV and summary outputs sit beside their
runners and are hash-pinned by their package tests and required guards; neither
is a claim-grade dataset and neither carries an `artifactmeta/v1` sidecar. The
`active-loop` artifacts are pinned in `experiments/active-loop/main_test.go`
and `experiments/active-loop/README.md` (`active-loop.csv` SHA-256
`b7e63762c6e22879823f8e15ff258f43c6f78895b0d9cb60fc5e94500630a803`,
`summary.txt` SHA-256
`7838a45344a09cac20014d396a3d9a63de161aa4fb3e8f0dbcacd3f44cedac75`);
`hack/verify-active-docs.sh` checks the CSV digest and row count against the
summary. The `active-faults` artifacts and failure-matrix boundary are in
[`active-faults/README.md`](active-faults/README.md); that experiment is local
deterministic fault injection only, not GPU, real crash, or claim-grade
evidence. The `active-multicard` artifacts are pinned in
[`active-multicard/README.md`](active-multicard/README.md) (`active-multicard.csv`
SHA-256 `0cbfa665eb7ab8d79a9a015cfe690ec2ecc9f4a02871e612e7ab61f76e73e281`,
`summary.txt` SHA-256
`6947d902465fb25d668190c0d9b812a0771858bff3528a5d566c2607570a5058`);
that experiment is a deterministic single-node two-card model only, not DRA,
real multi-card, GPU, or claim-grade evidence. `active-load/` records loopback
timing and host metadata per run,
verifies structural invariants in its package test, and is excluded from byte
reproduction.

`active-lifecycle/` pins the five-state lease transition matrix, evidence gate,
replay/restart/compaction, concurrent terminal transition, multi-card/node/zone
occupancy, DRA claim failure rollback, and role-group/ledger/compensation
interactions in its package test and README: `active-lifecycle.csv` SHA-256
`617e9637ad1d29f24066c52d3058ff122b8f9a1afb4622537a69a2bc911b0707`,
`summary.txt` SHA-256
`64537a36eb9ad4187961e660c721e7f7191e062e1834d77e16dabb8c8631c214`.

`active-optimization/` compares naive scans with indexed lookups over
catalogue duplicate identities, operation-record filters, and ledger
idempotency keys using deterministic work-unit counts, property tests, and
optional local benchmarks. Its `active-optimization.csv` SHA-256 is
`3b483ea7f75d623f90e2ee6a6d08f2b10ca0464ad376093c1dc646588a13471b`
and `summary.txt` SHA-256 is
`5f881b02c9d0288d7895fd5d1d9bf802bbb79f880f68235db20389ec0fa0e64e`.
It is deterministic model evidence only; wall-clock measurements are not
pinned or claimed.

The four core-library model experiments are hash-pinned in their package tests,
READMEs, and the provenance lock:

| Experiment | CSV SHA-256 | Summary SHA-256 |
|---|---|---|
| [`active-catalog`](active-catalog/README.md) | `a559360a985b81e8db2dc7a7b26dd67a2ca5599c4d3dd61c0b1e28e58b1f62e3` | `45f5e90912104158606906b806bb2564b29abeca719fc2980364f54c1460e5d0` |
| [`active-capacity-ledger`](active-capacity-ledger/README.md) | `8a42b904747b00630dce1d02de1d067bab9245ee49632347d21701efd136402a` | `398f734557f4aa945a12dc68388b14e99b34092d14791feed59499c1373f2250` |
| [`active-regional-plan`](active-regional-plan/README.md) | `1488aa41e995091a200d06ba09fff01c38b4a9982782bd36ea8b561cb8aa7545` | `50fad8883b390294e7063487c01b3cda3e98b934aa7ef0d3821364c114f086e4` |
| [`active-role-placement`](active-role-placement/README.md) | `e61f88cfb05ee03c91afde6a717f1074935726a8f0a05d7c01208caf19569e2d` | `741fa6230d56aedc6bff241dfede30a27635a8599de354c0e0b32637759357aa` |

These are deterministic in-memory models only; they do not prove persistence,
deployment, transport, runtime, or claim-grade behavior.

## Inventory

| Experiment | Runner / command | Frozen outputs | Reproduce script | Evidence | Class |
|---|---|---|---|---|---|
| [active-catalog](active-catalog/README.md) | `go run ./experiments/active-catalog` | CSV + summary | `go test ./experiments/active-catalog` | [README](active-catalog/README.md) | active-model |
| [active-capacity-ledger](active-capacity-ledger/README.md) | `go run ./experiments/active-capacity-ledger` | CSV + summary | `go test ./experiments/active-capacity-ledger` | [README](active-capacity-ledger/README.md) | active-model |
| [active-contract-model](active-contract-model/README.md) | `go run ./experiments/active-contract-model --output <dir>` | CSV + repeat | pre-registered active check | [README](active-contract-model/README.md) | active |
| [active-faults](active-faults/README.md) | `go run ./experiments/active-faults` | CSV + summary | `go test ./experiments/active-faults` | [README](active-faults/README.md) | active-fault |
| [active-lifecycle](active-lifecycle/README.md) | `go run ./experiments/active-lifecycle` | CSV + summary | `go test ./experiments/active-lifecycle` | [README](active-lifecycle/README.md) | active-model |
| [active-load](active-load/README.md) | `go run ./experiments/active-load` | CSV + summary per run | `go test ./experiments/active-load` | [README](active-load/README.md) | timing |
| [active-loop](active-loop/README.md) | `go run ./experiments/active-loop` | CSV + summary | `go test ./experiments/active-loop` | [README](active-loop/README.md) | active-functional |
| [active-multicard](active-multicard/README.md) | `go run ./experiments/active-multicard` | CSV + summary | `go test ./experiments/active-multicard` | [README](active-multicard/README.md) | active-model |
| [active-optimization](active-optimization/README.md) | `go run ./experiments/active-optimization` | CSV + summary | `go test ./experiments/active-optimization` | [README](active-optimization/README.md) | active-model |
| [active-regional-plan](active-regional-plan/README.md) | `go run ./experiments/active-regional-plan` | CSV + summary | `go test ./experiments/active-regional-plan` | [README](active-regional-plan/README.md) | active-model |
| [active-role-placement](active-role-placement/README.md) | `go run ./experiments/active-role-placement` | CSV + summary | `go test ./experiments/active-role-placement` | [README](active-role-placement/README.md) | active-model |
| [admission-load](admission-load/README.md) | `go run ./experiments/admission-load` | two timing runs | excluded | [admission-load.md](../evidence/admission-load.md) | timing |
| [admission-restart](admission-restart/README.md) | `go run ./experiments/admission-restart` | two timing runs | excluded | [admission-restart.md](../evidence/admission-restart.md) | timing |
| [binding-freshness](binding-freshness/README.md) | `go run ./experiments/binding-freshness` | CSV + repeat | yes | [binding-freshness.md](../evidence/binding-freshness.md) | byte-repro |
| [comparison-matrix](comparison-matrix/README.md) | `go run ./experiments/comparison-matrix` | raw + summary | yes | [comparison-matrix.md](../evidence/comparison-matrix.md) | byte-repro |
| [contract-closure-matrix](contract-closure-matrix/README.md) | `go run ./experiments/contract-closure-matrix` | CSV + repeat | yes | [contract-closure-matrix.md](../evidence/contract-closure-matrix.md) | byte-repro |
| [contract-model](contract-model/README.md) | `go run ./experiments/contract-model` | CSV | yes | [contract-model.md](../evidence/contract-model.md) | byte-repro |
| [contract-model-v2](contract-model-v2/README.md) | `go run ./experiments/contract-model-v2` | CSV + repeat | yes | [contract-model-v2.md](../evidence/contract-model-v2.md) | byte-repro |
| [contract-model-v3](contract-model-v3/README.md) | `go run ./experiments/contract-model-v3` | CSV + repeat | yes | [contract-model-v3.md](../evidence/contract-model-v3.md) | byte-repro |
| [contract-model-v4](contract-model-v4/README.md) | `go run ./experiments/contract-model-v4` | CSV + repeat | yes | [contract-model-v4.md](../evidence/contract-model-v4.md) | byte-repro |
| [contract-model-v5](contract-model-v5/README.md) | `go run ./experiments/contract-model-v5` | CSV + repeat | yes | [contract-model-v5.md](../evidence/contract-model-v5.md) | byte-repro |
| [contract-model-v6](contract-model-v6/README.md) | `go run ./experiments/contract-model-v6` | CSV + repeat | yes | [contract-model-v6.md](../evidence/contract-model-v6.md) | byte-repro |
| [contract-model-v7](contract-model-v7/README.md) | `go run ./experiments/contract-model-v7` | CSV + repeat | yes | [contract-model-v7.md](../evidence/contract-model-v7.md) | byte-repro |
| [contract-refinement](contract-refinement/README.md) | `go run ./experiments/contract-refinement` | CSV + repeat | yes | [contract-refinement.md](../evidence/contract-refinement.md) | byte-repro |
| [contract-refinement-v2](contract-refinement-v2/README.md) | `go run ./experiments/contract-refinement-v2` | CSV + repeat | yes | [contract-refinement-v2.md](../evidence/contract-refinement-v2.md) | byte-repro |
| [contract-refinement-v3](contract-refinement-v3/README.md) | `go run ./experiments/contract-refinement-v3` | CSV + repeat | yes | [contract-refinement-v3.md](../evidence/contract-refinement-v3.md) | byte-repro |
| [contract-refinement-v4](contract-refinement-v4/README.md) | `go run ./experiments/contract-refinement-v4` | CSV + repeat | yes | [contract-refinement-v4.md](../evidence/contract-refinement-v4.md) | byte-repro |
| [controller-admission-restart](controller-admission-restart/README.md) | `cd plugins/kube-scheduler && CONTROLLER_RESTART_OUT=experiments/controller-admission-restart/data/controller-admission-restart.csv go test -run '^TestControllerAdmissionRestartMatrix$' ./cmd/reservation-controller` | CSV + repeat | yes | [controller-admission-restart.md](../evidence/controller-admission-restart.md) (v1; observation conclusion superseded by v2) | byte-repro |
| [controller-admission-restart-v2](controller-admission-restart-v2/README.md) | `cd plugins/kube-scheduler && CONTROLLER_RESTART_V2_OUT=experiments/controller-admission-restart-v2/data/controller-admission-restart-v2.csv go test -tags k8s -count=1 -run '^TestControllerAdmissionRestartV2Matrix$' ./cmd/reservation-controller` | CSV + repeat | yes | [controller-admission-restart-v2.md](../evidence/controller-admission-restart-v2.md) | byte-repro |
| [controller-loop](controller-loop/README.md) | `cd plugins/kube-scheduler && CONTROLLER_LOOP_OUT=experiments/controller-loop/data/controller-loop.csv go test -run '^TestControllerLoopMatrix$' ./cmd/reservation-controller` | CSV + repeat | yes | [controller-loop.md](../evidence/controller-loop.md) | byte-repro |
| [controller-progress](controller-progress/README.md) | `go run ./experiments/controller-progress` | CSV + repeat | yes | [controller-progress.md](../evidence/controller-progress.md) | byte-repro |
| [controller-reset-faults](controller-reset-faults/README.md) | `cd plugins/kube-scheduler && CONTROLLER_RESET_FAULT_OUT=experiments/controller-reset-faults/data/controller-reset-faults.csv go test -tags k8s -count=1 -run '^TestControllerResetFaultMatrix$' ./cmd/reservation-controller` | CSV + repeat | yes | [controller-reset-faults.md](../evidence/controller-reset-faults.md) | byte-repro |
| [deadline-queue](deadline-queue/README.md) | `go run ./experiments/deadline-queue` | CSV + repeat | yes | [deadline-queue.md](../evidence/deadline-queue.md) | byte-repro |
| [dense-capacity](dense-capacity/README.md) | `go run ./experiments/dense-capacity` | CSV + repeat | yes | [dense-capacity.md](../evidence/dense-capacity.md) | byte-repro |
| [dense-sensitivity](dense-sensitivity/README.md) | `go run ./experiments/dense-sensitivity` | CSV + repeat | yes | [dense-sensitivity.md](../evidence/dense-sensitivity.md) | byte-repro |
| [duration-fairness](duration-fairness/README.md) | `go run ./experiments/duration-fairness` | raw + summary | yes | [duration-fairness.md](../evidence/duration-fairness.md) | byte-repro |
| [eviction-smoke](eviction-smoke/README.md) | `bash test/e2e/kind/eviction.sh` | none | CI kind run | [eviction-kind.md](../evidence/eviction-kind.md) | live-cluster |
| [gap-sweep](gap-sweep/README.md) | `go run ./experiments/gap-sweep` | CSV + repeat | yes | [gap-sweep.md](../evidence/gap-sweep.md) | byte-repro |
| [gate-sensitivity](gate-sensitivity/README.md) | `go run ./experiments/gate-sensitivity` | staleness + weights | yes | [gate-sensitivity.md](../evidence/gate-sensitivity.md) | byte-repro |
| [governance-ledger](governance-ledger/README.md) | `go run ./cmd/gpu-reconcile-scheduler sim -scenario ledger` | none | demo pin | [governance-ledger.md](../evidence/governance-ledger.md) | reference-scenario |
| [hold-safe](hold-safe/README.md) | `go run ./experiments/hold-safe` | CSV + repeat | yes | [hold-safe.md](../evidence/hold-safe.md) | byte-repro |
| [integrated-stress](integrated-stress/README.md) | `go run ./experiments/integrated-stress` | CSV + repeat | yes | [integrated-stress.md](../evidence/integrated-stress.md) | byte-repro |
| [interference-placement](interference-placement/README.md) | `go run ./cmd/gpu-reconcile-scheduler sim -scenario interference` | none | demo pin | [interference-placement.md](../evidence/interference-placement.md) | reference-scenario |
| [k3s-gpu-smoke](k3s-gpu-smoke/README.md) | `bash experiments/k3s-gpu-smoke/run.sh` | host CSV | evidence hash | [k3s-gpu-smoke.md](../evidence/k3s-gpu-smoke.md) | host-measurement |
| [lease-identity](lease-identity/README.md) | `go run ./experiments/lease-identity` | CSV + repeat | yes | [lease-identity.md](../evidence/lease-identity.md) | byte-repro |
| [lease-reclaim](lease-reclaim/README.md) | `go run ./cmd/gpu-reconcile-scheduler sim -scenario reclaim` | none | demo pin | [idle-reclaim.md](../evidence/idle-reclaim.md) | reference-scenario |
| [ledger-wiring](ledger-wiring/README.md) | `go run ./experiments/ledger-wiring` | raw + summary | yes | [ledger-wiring.md](../evidence/ledger-wiring.md) | byte-repro |
| [lifecycle-evidence](lifecycle-evidence/README.md) | `go run ./experiments/lifecycle-evidence` | CSV + repeat | yes | [lifecycle-evidence.md](../evidence/lifecycle-evidence.md) | byte-repro |
| [provider-profile-cdi](provider-profile-cdi/README.md) | `go run ./experiments/provider-profile-cdi` | CSV + repeat | yes | [provider-profile-cdi.md](../evidence/provider-profile-cdi.md) | byte-repro |
| [real-gap-anchor](real-gap-anchor/README.md) | `python experiments/real-gap-anchor/measure.py` | host CSVs | evidence hash | [real-gap-anchor.md](../evidence/real-gap-anchor.md), [remeasurement](../evidence/real-gap-remeasurement.md) | host-measurement |
| [reconcile-gate](reconcile-gate/README.md) | `go run ./cmd/gpu-reconcile-scheduler sim -scenario reconcile` | none | demo pin | [reconcile-gate.md](../evidence/reconcile-gate.md) | reference-scenario |
| [recovery-comparison](recovery-comparison/README.md) | `go run ./experiments/recovery-comparison` | CSV + repeat | yes | [recovery-comparison.md](../evidence/recovery-comparison.md) | byte-repro |
| [reservation-ablation](reservation-ablation/README.md) | `go run ./experiments/reservation-ablation` | summary + runs + reclaim | yes | [reservation-ablation.md](../evidence/reservation-ablation.md) | byte-repro |
| [scale-10k](scale-10k/README.md) | `go run ./experiments/scale-10k -run 1` | trace + timing latency | trace only | [scale-10k.md](../evidence/scale-10k.md) | byte-repro + timing |
| [shadow-policy](shadow-policy/README.md) | `go run ./experiments/shadow-policy` | none | excluded | — | input-cli |
| [single-node](single-node/README.md) | see README protocol and harness; native closed-loop phase is owner-gated and unrun | raw outputs after a workstation run | harness test | [protocol](single-node/README.md) | active + owner-gated |
| [slice-accounting](slice-accounting/README.md) | `go run ./experiments/slice-accounting` | CSV + repeat | yes | [slice-accounting.md](../evidence/slice-accounting.md) | byte-repro |
| [slice-accounting-e2e](slice-accounting-e2e/README.md) | `go run ./experiments/slice-accounting-e2e` | CSV + repeat | yes | [slice-accounting-e2e.md](../evidence/slice-accounting-e2e.md) | byte-repro |
| [small-pod-anchor](small-pod-anchor/README.md) | `python experiments/small-pod-anchor/measure_many.py` | host CSV | evidence hash | [small-pod-anchor.md](../evidence/small-pod-anchor.md) | host-measurement |
| [strict-hard-end](strict-hard-end/README.md) | `go run ./experiments/strict-hard-end` | CSV + repeat | yes | [strict-hard-end.md](../evidence/strict-hard-end.md) | byte-repro |
| [telemetry-noise](telemetry-noise/README.md) | `go run ./experiments/telemetry-noise -run 1` | CSV + repeat | yes | [telemetry-noise.md](../evidence/telemetry-noise.md) | byte-repro |
| [telemetry-queue](telemetry-queue/README.md) | `go run ./experiments/telemetry-queue` | CSV + repeat | yes | [telemetry-queue.md](../evidence/telemetry-queue.md) | byte-repro |
| [upstream-comparison](upstream-comparison/README.md) | manifest protocol / runbook | none | not run | — | owner-gated |
| [wsl2-gpu-2027-01-02](wsl2-gpu-2027-01-02/README.md) | `bash test/e2e/wsl2-gpu/run.sh` inside WSL2 | sanitized transcript + summary + environment | archived transcript and `SHA256SUMS` | [README](wsl2-gpu-2027-01-02/README.md) | platform-limited |

`experiments/internal` contains shared provenance/schema helpers, not an
experiment.

## Provenance rules

- `artifactmeta/v1` sidecars record the source commit, command, environment,
  artifact SHA-256, and working-tree state. New deterministic artifacts must be
  generated from a clean commit and carry `working_tree_state: clean`.
- Historical frozen artifacts keep their original bytes; older missing or
  dirty/sidecar records are preserved as history and covered by the explicit
  allowlist test in `test/provenance`, not rewritten.
- `hack/verify-evidence-repro.sh` writes only to a temporary directory and
  compares every byte-repro artifact with the checked-in frozen file. It is a
  historical check in the non-required job and `make verify-historical`, not in
  the required active `ci gate`.
- Timing, live-cluster, host-measurement, input-driven, and owner-gated rows
  are excluded from byte comparison and must state their actual run evidence
  and boundary in the matching evidence page.
- Frozen experiment artifacts and historical provenance/navigation locks are
  not deleted; they remain in the repository as history. The active scope keeps
  only the single-node harness tests in required CI.
