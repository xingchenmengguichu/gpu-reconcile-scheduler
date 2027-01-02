# Project scope

> Status: active scope ｜ Last updated: 2026-12-31

This repository is a research prototype for one narrow question: on a shared
GPU card, can a binding-time decision use fresh measured memory instead of the
declared request alone, and can every occupancy end with a single, evidence-
backed terminal transition?

The thesis first target is a defensible single-node prototype. The repository
is not a production scheduler and does not claim multi-node, MIG isolation,
high availability, or a win over an upstream scheduler.

## Active contract

Two properties define the active scope.

1. **Measured gate before bind.** A card is rejected when the measured sample
   is missing, stale, or later than the decision clock, or when measured free
   memory minus the margin is below the pod request. Feasibility checks the
   declared hard constraints. A score never changes eligibility.
2. **Terminal occupancy.** Every bind or reservation has an immutable lease
   identity. An active lease ends only after the pod is gone and the device is
   released; capacity is returned exactly once and a terminal lease cannot be
   reused or resurrected.

On the active CLI path, `extender` rejects a disabled gate and a non-positive
max age. `serve` requires fresh telemetry and rejects request-supplied cards. It
requires named callers with at least one non-observer creator and one
`evidence_observer`, a bound non-empty `pod_uid` for active admission and
activation, and records the authenticated observer as `observed_by`.

An active lease terminalizes only after Pod-gone plus device-release evidence
with matching identity; active leases are not timer-reclaimed. Admission rejects
invalid scheduled windows before any lease state or journal revision changes.
An idempotent create replay that resolves to a terminal lease is reported
distinctly so a controller can choose a fresh request ID. Lease status views
preserve `pod_bound_millis` so bound-pending timeouts use the bind time.

The active path rejects open and shared-token authentication. Legacy
`NewHandler`/`OpenStore` compatibility paths retain reduced enforcement and are
outside the active claim. `recover` requires a positive max age and a fresh
snapshot. Opening an active store persists the strict terminal-evidence and
active identity policies when an existing journal holds active leases. Library
compatibility entry points with reduced enforcement are frozen historical
material.

The supported deployment is a single node with one GPU. The single-node
integration uses a fresh telemetry snapshot, the standard kube-scheduler
extender filter path, and one admission authority for lease state. The
reference simulator remains a deterministic way to test the same core
packages.

An opt-in single-node closed-loop mode is defined in
[ADR 0027](adr/0027-active-single-node-closed-loop.md). A read-only named
caller may read `/status` and `/live-leases`; the active extender can overlay
live leases with `lease.EffectiveCard` and, with `-require-lease`, reject GPU
Pods that lack a matching lease or fail closed when the lease feed is
unavailable. The `plugins/kube-scheduler/cmd/lease-gate-controller` command
reserves, binds, and activates a lease before removing the
`gpu-reconcile/lease-bound` scheduling gate, optionally injecting that gate
through a mutating webhook. A dedicated observer role uses a separate
`evidence_observer` credential and both Pod-gone and independent
device-release observations. This mode remains one node, one GPU, non-DRA, and
does not change the default gate-only behavior or the native Linux claim-grade
boundary.

[ADR 0029](adr/0029-deployable-active-loop.md) makes the active loop
deployable. Active engineering scope includes active-loop image build
(`extender`, `lease-controller`, `lease-gate-controller`, and `collector`),
Helm `activeLoop` packaging and deployment, and packaged build/Helm/kind
functional verification.

An opt-in, default-off multi-card path is defined in
[ADR 0031](adr/0031-multicard-dra-claim-and-lease.md) and the
[multi-card flow](architecture/multicard-flow.md). It covers one node with
multiple physical cards, one card per Pod, one live lease per card
(`max-live-leases-per-card=1`), exact DRA ResourceClaim binding, and arbitrary
Pod webhook/gate enrollment.

[ADR 0032](adr/0032-multinode-multizone-active-loop.md) and the
[multi-node flow](architecture/multinode-flow.md) extend that path, default
off, to one cluster with multiple nodes and availability zones: shared
directory telemetry, optional zone-constrained selection, node-independent
gate reconciliation, and per-node observer evidence. The synthetic
deterministic model, synthetic kind spikes, and two-node synthetic kind run are
active engineering checks only; they do not validate real multi-card or
multi-node hardware, NVIDIA DRA, or claim-grade behavior.

The default-off local operations panel is an operator view over admission read
endpoints and does not change this contract or add a device enforcement claim.
It exposes read-only Operations data over API audit records and an optional
local CLI operation log, optional local Basic RBAC role visibility, and local
alert templates/outbox/QR confirmation. Per ADR 0041, `POST /alerts/confirm`
is the single narrow write route: after authentication, role and CSRF/origin
checks, target/template preview, and explicit confirmation it queues one alert
in the local outbox using the dry-run sender and appends an audit record; no
GPU, lease, admission, or configuration write route and no live Feishu
delivery is enabled.

The optional browser regression is a local loopback check recorded in the
[panel guide](operations/panel.md#browser-regression). See
[ADR 0039](adr/0039-read-only-operations-console-and-local-rbac.md),
[ADR 0040](adr/0040-alert-templates-outbox-and-qr-confirmation.md),
[ADR 0041](adr/0041-panel-alert-confirmation-endpoint.md), and the
[cluster go-live readiness](operations/cluster-readiness.md) matrix.

A deterministic capacity/quota ledger library in
[pkg/capacityledger](../pkg/capacityledger) and
[ADR 0033](adr/0033-capacity-quota-ledger-and-regional-reconciliation.md)
models append-only double-entry accounting, regional epoch and plan fencing,
quota borrowing and transfers, settlement, compensation, and reconciliation
differences. It is a tested core library with no controller, storage backend,
network transport, or deployed global planner. N cards per Pod, production
multi-cluster operation, regional deployment, HA, MIG, and real device
enforcement remain outside scope; phase 2 assumptions are recorded in ADR 0031
without implementation.

A deterministic prefill/decode role placement and lifecycle model lives in
[pkg/roleplacement](../pkg/roleplacement), [ADR 0034](adr/0034-role-group-placement-and-lifecycle.md),
and the [role placement flow](architecture/role-placement.md). It covers paired
all-or-none placement with KV topology/link constraints, group failure states,
member release evidence, and release/compensate policies. It does not run an
inference engine, route KV traffic, implement request scheduling, create
leases, or claim inference performance.

A deterministic regional plan delivery model in
[pkg/regionalplan](../pkg/regionalplan),
[ADR 0035](adr/0035-regional-plan-delivery-and-convergence.md), and the
[regional planning flow](architecture/regional-planning.md) connects the
capacity ledger to region-local lease authorities. It models fenced plan
delivery, duplicate/replay, partition, lost results, compensation, epoch sync,
and reconciliation convergence. It is an in-memory library only: no deployed
controller, network transport, durable storage, HA, or production
multi-cluster operation.

A deterministic virtual catalog reconciliation core in [pkg/catalog](../pkg/catalog),
[ADR 0036](adr/0036-virtual-catalog-reconciliation.md), the
[catalog reconciliation model](architecture/catalog-reconciliation.md), and the
read-only projection in [ADR 0037](adr/0037-read-only-catalog-projection.md)
merges declared and measured views by cluster, node, and card; handles
epoch/sequence order, staleness, identity/ownership/zone conflicts,
availability, gap, and live-lease differences. Admission exposes the result at
read-only `GET /catalog` and the panel renders `/catalog`; admission decisions,
telemetry reading, and deployment behavior are unchanged.

Helm `activeLoop` is the supported installer. It deploys named callers, a
persistent admission journal, the strict lease-aware extender, the lease-gate
controller and webhook with TLS, an independent observer with separate reader
and evidence-observer credentials, and a collector sharing one atomic telemetry
snapshot volume. Deployment accepts digest references
(`repository@sha256:...`), and the chart accepts digest-pinned component
references.

The release image matrix keeps a fifth frozen compatibility image, `dra-driver`,
alongside the four active-loop images (`extender`, `lease-controller`,
`lease-gate-controller`, and `collector`). It is built, packaged, tested, and
released for repository continuity but is not part of the active-loop support
or claim.

GitHub release packaging, signing, and publication are active owner-gated
engineering work governed by `RELEASE.md` and require per-release owner
approval. Registry publication is a separate owner-gated workflow. A published
registry image requires a recorded digest, signature, SBOM, and provenance; no
published digest is claimed until the owner-gated workflow runs and verifies
it. Release environment approval gates asset attachment and registry pushes.
Structural OpenSSF Scorecard limits (repository age, missing external reviewers,
absent external contributors) are recorded as limits rather than gamed.

Kustomize remains a legacy admission-only sample and is not a closed-loop
installation claim. Supply-chain certification remains outside scope; DRA/MIG
device integrations remain frozen except the default-off ADR 0031 and ADR 0032
synthetic multi-card and single-cluster multi-node paths, and HA and
multi-cluster remain frozen.

The prepared native closed-loop harness targets the same contracts with a
declared `static-capacity` source (allocator state requires explicit allocator
identity), a persistent journal path, one live lease per card, webhook scheduler
enrollment, and a collector-owned shared snapshot. It remains owner-gated and
unrun.

Required CI is the `ci` workflow; its `ci gate` job aggregates `build and
test`, `modules and provenance`, `repository guards`, `image matrix build and
smoke`, `dco sign-off` (pull requests only), and `kind active-loop chart`.

The build job validates the active package list in `hack/active-packages.txt`.
It runs package format, vet, build, and race tests, the short active load run,
root `golangci-lint`, the fuzz smoke, the demo check, the local loopback smoke,
and the single-node protocol and environment-runner tests. It also runs the
observability and dashboard static tests, the observability asset, rule, and
rule unit checks, and the active evidence check.

The modules job runs provenance status and navigation locks, the kube-scheduler
plugin module (untagged and `k8s` tag), the DRA driver module, the etcd backend
unit tests, and nested-module lint.

The guards job runs the pull-request source guard; naming, sensitive, link, and
active-docs checks; ruleset and layout guards; action, chart-version, and
image-reference pin guards with self-tests; and the workflow pip pin check. It
also runs actionlint, markdownlint, the documentation style check, and a strict
MkDocs build with pinned Python dependencies. Helm chart render fixtures
(`hack/verify-chart.sh`), the license check, and shell syntax checks run here.

The images job builds every active-loop image with BuildKit (no push). It checks
the non-root user, OCI labels, and entrypoint/version/help smoke paths, verifies
digest-pinned references, and runs release helper tests.

The active-loop job builds the image matrix and installs the packaged Helm
`activeLoop` chart in a single-node kind cluster with synthetic telemetry and
device-release fixtures. It then verifies the exact scenario manifest. Tool
versions and Python dependencies are pinned.

Historical experiment reproduction, real etcd integration, full-module vet/race,
release tooling, Helm lint/template, and kustomize checks run in the
non-required historical job. `.github/workflows/active-loop-e2e.yml` re-runs the
same packaged kind smoke on a weekly schedule and manual dispatch; the required
push and pull-request authority is the `ci` job `kind active-loop chart`.

## Frozen areas

The following areas remain in the repository for history, but are outside the
active claim, default path, supported deployment, and required CI. They are
not deleted until a separate cleanup decision.

| Area | Examples | Reason |
|---|---|---|
| Policy experiments | fairness ledger, CUSUM and trust gates, topology scoring | Orthogonal policy questions; the ledger has a negative wiring result |
| Batch scheduling | gang placement, preemption planning, reservations and holds, notifications | A second product built above the active contract |
| Production control plane | operator console, MCP server, runtime configuration UI, audit backup | Not needed to validate the thesis claim on one node |
| Device integrations | DRA fixture driver, partition planner, provider profile, device ownership maps, MIG | DRA and MIG device paths other than the default-off ADR 0031 synthetic multi-card and ADR 0032 synthetic multi-node experiments do not test the active single-node claim; real NVIDIA DRA/MIG remains owner-gated |
| Optional scheduler adapter | `plugins/kube-scheduler` local/direct lease lifecycle, reservation controller | The legacy adapter and reservation paths remain outside the default single-node claim; the `lease-gate-controller` and observer role implement the opt-in ADR 0027/0028/0029 closed loop and are covered by the required module checks |
| High availability and multi-cluster | HA etcd, leader election, failover, cross-cluster or regional placement, deployed global ledger | The deployable loop remains single-writer and non-HA; ADR 0032 stays within one cluster with one admission authority and no multi-cluster claim; the ADR 0033 ledger is a deterministic core library only |
| Kustomize closed-loop deployment | `deploy/kustomize` overlays | Legacy admission-only sample, not a closed-loop installation claim; Helm `activeLoop` is the supported installer |
| Supply-chain certification | security certifications, external audit attestations beyond recorded build provenance | No certification is claimed; release provenance, SBOMs, signatures, and registry verification remain engineering evidence, not certification |

## Active documents

Only these files define current claims and status:

- `README.md` and `README.zh-CN.md`: entry point and shortest path to the claim.
- `docs/architecture/first-principles.md`: problem and failure model.
- `docs/architecture/formal-contract.md`: contract, assumptions, and limits.
- `experiments/README.md`, `experiments/active-loop/README.md`,
  `experiments/active-load/README.md`, `experiments/active-faults/README.md`,
  `experiments/active-lifecycle/README.md`,
  `experiments/active-multicard/README.md`,
  `experiments/active-optimization/README.md`,
  `experiments/active-catalog/README.md`,
  `experiments/active-capacity-ledger/README.md`,
  `experiments/active-regional-plan/README.md`,
  `experiments/active-role-placement/README.md`, and
  `test/e2e/active-loop/README.md`: experiment inventory, loopback load
  boundary, failure-matrix boundary, multi-card model boundary, core-library
  model boundaries, and functional-wiring boundaries.
- `experiments/single-node/README.md` and `RESULTS.md`: preregistered
  single-node protocol, including the native closed-loop deployment phase, and
  the first collect run.
- `docs/architecture/closed-loop-trace.md` and
  `docs/architecture/open-boundaries.md`: hop-by-hop closed-loop
  implementation, test, kind, and native mapping, and the long-lived external
  validation boundaries.
- `docs/adr/0027-active-single-node-closed-loop.md`,
  `docs/adr/0028-closed-loop-evidence-and-recovery.md`,
  `docs/adr/0029-deployable-active-loop.md`,
  `docs/adr/0030-release-assurance-and-active-loop-hardening.md`,
  `docs/adr/0031-multicard-dra-claim-and-lease.md`,
  `docs/adr/0032-multinode-multizone-active-loop.md`,
  `docs/adr/0033-capacity-quota-ledger-and-regional-reconciliation.md`,
  `docs/adr/0034-role-group-placement-and-lifecycle.md`,
  `docs/adr/0035-regional-plan-delivery-and-convergence.md`,
  `docs/adr/0036-virtual-catalog-reconciliation.md`, and
  `docs/adr/0037-read-only-catalog-projection.md`,
  `docs/adr/0039-read-only-operations-console-and-local-rbac.md`,
  `docs/adr/0040-alert-templates-outbox-and-qr-confirmation.md`,
  `docs/adr/0041-panel-alert-confirmation-endpoint.md`, and
  `docs/adr/0042-feishu-rate-limits-alert-cooldown-and-panel-access-audit.md`:
  opt-in closed-loop
  architecture, ordered evidence, recovery, strict-path boundary, deployable
  active-loop packaging and verification scope, release assurance boundaries,
  the default-off multi-card DRA exact-claim experiment, the default-off
  single-cluster multi-node/multi-zone extension, the deterministic
  capacity/quota ledger core, the deterministic prefill/decode role model, the
  deterministic regional plan delivery model, the deterministic catalog
  reconciliation core, and its read-only admission and panel projection.
- `docs/architecture/multicard-flow.md`,
  `docs/architecture/multinode-flow.md`,
  `docs/architecture/capacity-ledger.md`,
  `docs/architecture/catalog-reconciliation.md`,
  `docs/architecture/role-placement.md`,
  `docs/architecture/regional-planning.md`,
  `docs/architecture/innovation-and-algorithms.md`,
  `docs/operations/local-testing.md`, `docs/operations/alerts.md`, and
  `docs/operations/cluster-readiness.md`: multi-card and multi-node hop and state
  flows, capacity/quota ledger, catalog reconciliation, role placement and
  lifecycle, regional plan delivery, and the local test-pack boundary that
  separates offline, Docker/kind, and owner-gated GPU checks.
- `paper/main.tex`: thesis argument and results.

Other architecture reviews, gap registers, roadmaps, ADRs, and evidence pages
are historical records. They must not be used as current status or as new
claims. One status page replaces the previous parallel status tables.

## Evidence boundary

Each evidence class has a distinct claim level. This matrix is the canonical
boundary; the experiment READMEs and paper point here.

| Evidence class | Artifact | Command | Digest | Owner | Claim class | What it establishes | Limits |
|---|---|---|---|---|---|---|---|
| Deterministic core and bounded model | `experiments/active-contract-model/data/active-contract-model.csv`; `experiments/active-contract-model/data/summary.txt` | `bash hack/verify-active.sh`; `go test ./experiments/active-contract-model`; `make demo` | `active-contract-model.csv=7524d44bf47a05fe3a4cd381c39f6d6c51fbf21f3198c0004e454222cd4a16f8` | required CI | contract-level | C1-C3 rules, production conformance and refinement witnesses, fuzz/concurrency checks, loopback active path, reference simulation | The bounded model is a finite abstract check plus refinement tests, not a proof; simulation is not empirical evidence |
| Deterministic synthetic active loop | `experiments/active-loop/active-loop.csv`; `experiments/active-loop/summary.txt` | `go test ./experiments/active-loop`; `go run ./experiments/active-loop` | `active-loop.csv=b7e63762c6e22879823f8e15ff258f43c6f78895b0d9cb60fc5e94500630a803`; `summary.txt=7838a45344a09cac20014d396a3d9a63de161aa4fb3e8f0dbcacd3f44cedac75` | required CI | synthetic-functional | Production admission, lease, and journal accounting with a fake clock, synthetic scheduler driver, and synthetic observer/device-release source; freshness, fresh activation, and named callers are matched across arms, and the summary records the remaining evidence-policy difference | Functional wiring and accounting only. Not claim-grade out-of-memory evidence; no wall-clock, scheduler, kubelet, driver, or GPU claim |
| Kind functional wiring | `test/e2e/active-loop/run.sh`; `.github/workflows/active-loop-e2e.yml`; required `ci` job `kind active-loop chart` | `bash test/e2e/active-loop/run.sh` | not pinned (runtime scenario manifest retains commit and image digests) | required CI workflow | functional-wiring | Packaged Helm `activeLoop` chart with admission persistent journal, strict extender, lease-gate controller webhook, observer, collector, and shared telemetry fixture on one kind node with synthetic telemetry and device-release snapshots | Functional wiring only. No GPU, no real device release, not claim-grade out-of-memory evidence, and not paper input |
| Deterministic active failure matrix | `experiments/active-faults/active-faults.csv`; `experiments/active-faults/summary.txt` | `go test ./experiments/active-faults` | `active-faults.csv=65b21c8f2e07be8cae7c748072c8cc7c616b1d0a0b23acd47a9d5aaf19dde77a`; `summary.txt=d784f89f38785d9d8995e3a81d7ea891d4d91ffe9511ad496bda785b72a775ed` | required CI | deterministic-fault | Production active lease and admission fail-closed behavior for read-only journal directory, truncated or corrupt journal tail, busy writer lock, clock rollback, backup/restore, compaction, and restart recovery | Local deterministic fault injection only. No GPU, real crash, power loss, filesystem failure, scheduler, kubelet, or claim-grade claim |
| Lease lifecycle deterministic model | `experiments/active-lifecycle/active-lifecycle.csv`; `experiments/active-lifecycle/summary.txt` | `go test ./experiments/active-lifecycle`; `go run ./experiments/active-lifecycle`; `bash hack/verify-active-experiments.sh` | `active-lifecycle.csv=617e9637ad1d29f24066c52d3058ff122b8f9a1afb4622537a69a2bc911b0707`; `summary.txt=64537a36eb9ad4187961e660c721e7f7191e062e1834d77e16dabb8c8631c214` | required CI | deterministic model (`claim_grade=false`) | Five-state transition matrix, terminal evidence gate, replay/restart/compaction, concurrent terminal transition, multi-card/node/zone occupancy, DRA claim failure rollback, role-group hold/compensate, and ledger settle/release/compensate conservation | Model and local JSON journal plus read-only catalog projection only; no GPU, cluster, DRA driver, HA store, transport, or claim-grade result |
| Deterministic optimized versus naive model | `experiments/active-optimization/active-optimization.csv`; `experiments/active-optimization/summary.txt` | `go test ./experiments/active-optimization`; `go run ./experiments/active-optimization`; `go test -run '^$' -bench '^Benchmark' -benchtime=100x ./experiments/active-optimization` | `active-optimization.csv=3b483ea7f75d623f90e2ee6a6d08f2b10ca0464ad376093c1dc646588a13471b`; `summary.txt=5f881b02c9d0288d7895fd5d1d9bf802bbb79f880f68235db20389ec0fa0e64e` | required CI | deterministic model (`claim_grade=false`) | Naive versus indexed duplicate identity detection, operation-filter buckets, and ledger idempotency lookup using fixed operation counts, production-result equivalence, property tests, and optional local benchmarks | Counted model work units only; no wall-clock, memory, production speedup, hardware, or claim-grade performance claim |
| Multi-card synthetic model and DRA spike | `experiments/active-multicard/active-multicard.csv`; `experiments/active-multicard/summary.txt`; `evidence/multicard-dra-spike.md` | `go test ./experiments/active-multicard`; `bash test/e2e/multicard-spike/run.sh` | `active-multicard.csv=0cbfa665eb7ab8d79a9a015cfe690ec2ecc9f4a02871e612e7ab61f76e73e281`; `summary.txt=6947d902465fb25d668190c0d9b812a0771858bff3528a5d566c2607570a5058` | required CI for the model test; owner-gated for cluster DRA | synthetic-functional model (`claim_grade=false`) | Deterministic single-node two-card selection, capacity, one-live-lease conflict, card risk, failure rollback, and cross-card isolation over production placement, gate, feasibility, and overlay packages, plus the synthetic kind DRA exact-selector spike | Deterministic model and synthetic devices only. No real GPU, NVIDIA DRA, admission service, gate controller, lease activation, N cards per Pod, multi-node, HA, or claim-grade result; the spike records `claim_grade=false` |
| Active loopback load and soak | runtime-generated CSV/summary under the output directory (not pinned) | `make load-active`; `make load-active-soak`; `go test ./experiments/active-load` | not pinned (timing and host metadata vary) | required CI smoke and nightly soak | timing-loopback | Concurrent production active admission HTTP traffic over a real file journal with compaction, restart, lease ID bounds, and descriptive latency, throughput, journal, memory, and descriptor metrics | Timing and loopback only. Host-dependent, no absolute latency threshold, no GPU, scheduler, kubelet, driver, or claim-grade claim |
| Capacity ledger deterministic model | `experiments/active-capacity-ledger/active-capacity-ledger.csv`; `experiments/active-capacity-ledger/summary.txt` | `go test ./experiments/active-capacity-ledger`; `go run ./experiments/active-capacity-ledger` | `active-capacity-ledger.csv=8a42b904747b00630dce1d02de1d067bab9245ee49632347d21701efd136402a`; `summary.txt=398f734557f4aa945a12dc68388b14e99b34092d14791feed59499c1373f2250` | required CI | deterministic model (`claim_grade=false`) | In-memory capacity/quota ledger conservation, idempotent replay, epoch/plan fencing, quota moves, reconciliation differences, and identifier isolation | Model only. No database, controller, transport, multi-cluster deployment, HA, or claim-grade result |
| Role placement deterministic model | `experiments/active-role-placement/active-role-placement.csv`; `experiments/active-role-placement/summary.txt` | `go test ./experiments/active-role-placement`; `go run ./experiments/active-role-placement` | `active-role-placement.csv=e61f88cfb05ee03c91afde6a717f1074935726a8f0a05d7c01208caf19569e2d`; `summary.txt=741fa6230d56aedc6bff241dfede30a27635a8599de354c0e0b32637759357aa` | required CI | deterministic model (`claim_grade=false`) | Paired prefill/decode placement, KV constraints, backtracking, distinct cards, and evidence-gated group lifecycle | Model only. No inference runtime, KV router, request scheduler, lease authority, or performance result |
| Regional plan deterministic model | `experiments/active-regional-plan/active-regional-plan.csv`; `experiments/active-regional-plan/summary.txt` | `go test ./experiments/active-regional-plan`; `go run ./experiments/active-regional-plan` | `active-regional-plan.csv=1488aa41e995091a200d06ba09fff01c38b4a9982782bd36ea8b561cb8aa7545`; `summary.txt=50fad8883b390294e7063487c01b3cda3e98b934aa7ef0d3821364c114f086e4` | required CI | deterministic model (`claim_grade=false`) | In-memory regional plan delivery, fencing compensation, lost-result replay, partitioned release convergence, identifier bounds, overflow, evidence copy, and report order | Model only. No deployed controller, transport, durable storage, multi-region deployment, HA, or claim-grade result |
| Catalog reconciliation deterministic model | `experiments/active-catalog/active-catalog.csv`; `experiments/active-catalog/summary.txt` | `go test ./experiments/active-catalog`; `go run ./experiments/active-catalog` | `active-catalog.csv=a559360a985b81e8db2dc7a7b26dd67a2ca5599c4d3dd61c0b1e28e58b1f62e3`; `summary.txt=45f5e90912104158606906b806bb2564b29abeca719fc2980364f54c1460e5d0` | required CI | deterministic model (`claim_grade=false`) | Declared/measured/lease merge, freshness, conflicts, canonical ordering, slice conservation, and validation | Model only. No telemetry reader, API, lease authority, storage, multi-cluster deployment, or claim-grade result |
| Active-loop packaging and deployment | `deploy/helm/gpu-reconcile-scheduler/values.yaml`; `hack/build-images.sh`; `hack/verify-chart.sh`; `.github/workflows/active-loop-e2e.yml` | `bash hack/build-images.sh --list`; `bash hack/verify-chart.sh`; `bash test/e2e/active-loop/run.sh` | not pinned (image digests and the packaged kind manifest are retained with commit and image digests) | required CI | active-engineering | Active-loop image build (`extender`, `lease-controller`, `lease-gate-controller`, `collector`), Helm `activeLoop` packaging, and packaged deployment verification are active engineering scope per ADR 0029; GitHub release packaging, signing, and publication are active owner-gated engineering work per ADR 0030, with a five-image release matrix (the four active-loop images plus frozen compatibility `dra-driver`) | Packaging and render/CI checks only; the kind run uses synthetic telemetry and device release, is not claim-grade evidence; registry publishing is a separate owner-gated workflow and supply-chain certification remains outside scope |
| WSL2 platform-limited | `experiments/single-node/platform-limited/wsl2-20261229/SHA256SUMS`; `experiments/single-node/platform-limited/wsl2-20261229/manifest.json` | `python3 experiments/single-node/harness.py lease --output-dir <platform-limited path>`; `bash hack/verify-active-evidence.sh` | `SHA256SUMS=e15577e82323d143552a4ff4ab8550ba3016e2a361f057f5fb9b2580ad0a48c2`; `manifest.json=ff582a27118bc1e859f0686d603b93edc5aa51a216733396e39a21395307eeb5` | owner-gated archive pin | platform-limited (`claim_grade=false`) | Lease reserve, bind-before-activate, evidence-gated release, and capacity accounting on WSL2; k3s smoke stage status in the frozen archive | `evidence_scope=platform-limited-wsl2`. Not active evidence, not in `results/` or `manifest_pins`, and no active paper numbers. The 2026-12-29 archive did not keep raw preflight or k3s smoke logs, so those stages are not independently auditable; future WSL/native runs archive sanitized transcripts |
| WSL2 real-GPU active-loop | `experiments/wsl2-gpu-2027-01-02/SHA256SUMS`; `experiments/wsl2-gpu-2027-01-02/summary.json` | `bash test/e2e/wsl2-gpu/run.sh` (inside WSL2) | `SHA256SUMS=76be620fd94f9f93847456f198502dff35fcde191477da19e35fcaa2ca512063`; `summary.json=50a40fbdd70e5ce0d478bdbae84668be3e0921c76ab49571a9303c3b51ec15a7` | owner-gated archive pin | platform-limited (`claim_grade=false`) | Packaged activeLoop on one kind node with WSL GPU mounts and the real `nvidia-smi` collector: baseline freshness, lease-gated 1 GiB CUDA Pod observed by real telemetry, observer device release, and measured-shortfall rejection | `evidence_scope=platform-limited-wsl2`. Not active evidence, not in `results/` or `manifest_pins`, and no paper numbers. Collector and CUDA Pod run privileged because a non-privileged Pod cannot open the hostPath device node in its device cgroup. No NVIDIA container toolkit or CDI; not claim-grade, native Linux, device enforcement, or real multi-card |
| Native Linux owner-gated | none in-tree (unrun; output root is created only by an owner-gated run) | `bash experiments/single-node/env/run_native_linux.sh`; `bash experiments/single-node/env/run_native_closed_loop.sh`; `python3 experiments/single-node/harness.py closed-loop --output-dir <dir>`; `python3 experiments/single-node/render_results.py --closed-loop-handoff <dir>` | none (unrun) | owner-gated | native-linux claim-grade (unrun) | Claim-grade measured-gate and evidence-gated lease protocol, and the pre-registered production closed-loop deployment phase, only on a native Linux single-GPU host | Requires recorded `approved_by`, `approval_reference`, `approval_scope`, separate reviewer handoff, clean tracked and untracked non-ignored source, commit/tree/archive hash, and fresh `SHA256SUMS` registration plus external pin after a completed run. No native Linux run has completed: V1 and touch probes are negative platform results; collect, cluster, and closed-loop phases remain unrun. WSL2 and Windows outputs never qualify |

The bounded active model is a finite abstract check, not a proof; its README
maps each modeled rule to production functions and to `active_conformance_test.go`
tests in `pkg/reconcile`, `pkg/lease`, and `pkg/admission`. The model is cited
only together with those refinement tests and the single-node evidence boundary.
A systems-venue publication gate requires the claim-grade native Linux
single-GPU measured-gate and evidence-gated lease run, deployable active-loop
validation (packaged image build, Helm `activeLoop` install, and kind
functional verification), plus real single-node closed-loop deployment
validation with production components. Native claim-grade runs remain
owner-gated and unrun, and packaged build/Helm/kind functional verification is
active engineering scope; deterministic synthetic, kind functional wiring, and
platform-limited results do not satisfy the claim-grade part of that gate.

Single-node result directories are checked by pinned `SHA256SUMS` digests and
an exact file-set rule; V1 decisions, cells, and summary are recomputed from
`raw_measurements.csv`. Frozen V1/V2 results predate commit/tree provenance and
are explicitly legacy/unrecorded; new native Linux runs must record provenance.
The renderer fails closed for invalid platforms, missing provenance, or failed
criteria. Future native and WSL runners archive sanitized stage transcripts
under `transcripts/`; the frozen `wsl2-20261229` archive remains non-auditable
because its raw preflight and k3s smoke logs were never kept. See
`experiments/single-node/RESULTS.md` for the evidence erratum and negative-result
metrics.

The active-loop, active-faults, active-lifecycle, active-multicard,
active-optimization, active-catalog, active-capacity-ledger,
active-regional-plan, and active-role-placement artifacts sit beside their
runners and are hash-pinned by their package tests and required guards rather
than `artifactmeta/v1` sidecars; `hack/verify-active-experiments.sh` checks
runner, README pins, summary accounting, CSV columns, negative arms, and
evidence classification. Any deterministic
state-machine checks added under `experiments/` remain deterministic contract
evidence; they do not upgrade synthetic or deterministic results into native
Linux claim-grade evidence. The native Linux claim-grade collect, cluster, and
closed-loop phases remain owner-gated and unrun.

The single-node harness also provides a lease-only command for platform-limited
WSL2 functional checks. It runs only the 10 paired lease trials, writes no gate
grid, and records `mode: "lease-only"`, `claim_grade: false`, and
`evidence_scope: "platform-limited-wsl2"` (or the matching non-native class).
Such output belongs under `experiments/single-node/platform-limited/`, is not
active evidence, must not be placed under `results/`, must not be added to
`manifest_pins`, and must not supply active paper numbers. A 2026-12-29 WSL2
run recorded functional k3s smoke and lease-only checks there with
`claim_grade: false`; its raw preflight and k3s smoke logs were not archived,
so only stage status is recorded. It does not change the claim-grade boundary.

The first collect run (2026-12-28, RTX 4060 Laptop, Windows/WDDM) found no
actual allocation failures. Declared-only admission admitted 12
measured-shortfall requests, and every grid allocation succeeded. The gate at a
512 MiB margin rejected 21 allocations that succeeded in that test. This is a
negative platform result and limits the claim; see
`experiments/single-node/RESULTS.md`.

A later touched-page probe on Windows/WDDM and WSL2 still overcommitted and
produced no actual failure. The touch amendment was registered on 2026-12-28
before those probes; the cluster startup-failure criteria were registered on
2026-12-29 before any cluster run. The claim-grade failure experiment therefore
requires a native Linux single-GPU host.

The cluster lease harness is prepared with named owner and observer callers and
a bind-before-activate Pod UID flow, but the cluster phase and native Linux run
remain unrun. The default HTTP extender applies the measured gate only and never
creates a lease.

The opt-in ADR 0027 closed-loop mode adds live-lease overlay, strict lease
matching, a scheduling-gate controller, and an independent observer. It is
tested through deterministic synthetic and component flows. The kind active-loop
smoke (`test/e2e/active-loop/run.sh`) also exercises the production scheduler,
gate controller, and observer with synthetic telemetry and device-release
snapshots; it is functional wiring evidence only.

The native Linux closed-loop deployment phase is pre-registered in
`experiments/single-node/README.md`, but it is owner-gated and unrun. It would
use production components and real node telemetry. The optional
`plugins/kube-scheduler` adapter also has a code-level Reserve/PreBind/Bind
handoff test (`TestActiveRemoteAdapterClosedLoopLifecycle`), but none of these
paths is the claim-grade native Linux deployment result.

Synthetic results show that the mechanism behaves as specified under the
model's assumptions. They do not establish fleet behavior, production
throughput, or improvement over another scheduler. Results from frozen
experiments are not active evidence unless they are regenerated by an active
command and linked from the results page.
