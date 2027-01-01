# Requirements and design traceability

> Status: active requirements matrix ｜ last updated: 2027-01-01.
>
> Scope: this page maps the current active requirements to code, tests, evidence, and owner gates. [Project scope](../scope.md) defines the active validation surface. The earlier 34-row matrix and its owner-decision records are preserved in the [requirements traceability archive](requirements-traceability-archive.md).

This page introduces no new measurements, changes no assessment score, and does not promote frozen results. The current state is defined by [Project scope](../scope.md), the [formal contract](formal-contract.md) C1-C3, and the [v0.0.8 release record](../operations/releases/v0.0.8.md).

## State values

| State | Meaning |
|---|---|
| `active` | Current default or supported path, covered by required CI tests or active evidence checks. |
| `active engineering` | Active build, packaging, or documentation engineering work with required CI coverage; not a claim-grade result. |
| `owner-gated` | Work requires per-release or per-run owner approval; no current result is claimed. |
| `unrun` | Pre-registered or prepared, but no qualifying run exists. |
| `frozen history` | Retained for history and link stability; outside the active claim, default path, and required CI. |

## Current requirements matrix

### Contract C1-C3

| Requirement | State | Code and checks | Evidence and boundary |
|---|---|---|---|
| C1 binding-time safety: reject a card when the measured sample is missing, stale, future, or below request plus margin; a score cannot override the hard constraint | `active` | `pkg/reconcile`, `pkg/feasibility`, `pkg/extender`, `pkg/admission`, `internal/cli`; `pkg/reconcile/active_conformance_test.go`, `pkg/extender/*_test.go`, `pkg/admission/*_test.go`, `internal/cli/freshness_test.go` | Active `extender` rejects a disabled gate and non-positive max age; required CI runs the active package suite. Deterministic and model checks are in the [evidence matrix](../scope.md#evidence-boundary). |
| C2 allocation non-reinterpretation: every bind or reservation has an immutable lease identity; terminal states are absorbing; late events cannot resurrect or reinterpret an allocation | `active` | `pkg/lease`, `pkg/execute`, `pkg/admission`, `pkg/directory`; `pkg/lease/active_conformance_test.go`, lease restore and idempotency tests, admission commit tests | The single-writer `serve` path enforces terminal state and identity; tests include journal revision and conflict checks. |
| C3 terminal occupancy and conservation: an active lease ends only after Pod-gone plus device-release evidence; capacity returns exactly once; active leases are not timer-reclaimed | `active` | `pkg/lease`, `pkg/execute`, `pkg/admission`, `internal/cli`; `pkg/admission/active_conformance_test.go`, `pkg/admission/observer_test.go`, `pkg/lease/evidence_test.go`, `internal/cli/serve_test.go`, `test/e2e/local/run.sh` | Active `serve` requires fresh telemetry, named callers with creator and `evidence_observer` roles, and matching evidence before an active lease terminalizes. `recover` requires a positive max age and a fresh snapshot. |

The formal statement, assumptions, and limits are in the [formal contract](formal-contract.md). C4, C5, reservation windows, exact-device DRA, opt-in extensions, and the fairness boundary are frozen history there.

### Active engineering scope

| Requirement | State | Code and checks | Evidence and boundary |
|---|---|---|---|
| Active single-node closed loop (ADR 0027 and ADR 0028): read-only `/status` and `/live-leases`, live-lease overlay with `-require-lease`, lease-gate controller with optional webhook, independent observer role | `active engineering` | `pkg/extender`, `pkg/admission`, `pkg/leaseagent`, `internal/cli`, `plugins/kube-scheduler/cmd/lease-gate-controller`, `plugins/kube-scheduler/cmd/lease-controller`; contract and component tests; deterministic `experiments/active-loop`; kind smoke `test/e2e/active-loop`; Helm `activeLoop` render checks | One node, one GPU, non-DRA, non-HA. Synthetic and kind runs validate wiring only, not OOM or claim-grade behavior. |
| Multi-card DRA experiment (ADR 0031): default-off single-node multi-card path, one card per Pod, one live lease per card, exact ResourceClaim binding, arbitrary Pod webhook/gate enrollment | `active engineering` | `experiments/active-multicard`, `test/e2e/multicard-spike/run.sh`, `test/e2e/multicard/run.sh`, `docs/architecture/multicard-flow.md`, `evidence/multicard-dra-spike.md` | Deterministic model and synthetic kind runs only (`claim_grade=false`). No real NVIDIA DRA, real GPU, N cards per Pod, multi-node, HA, or claim-grade result. |
| Multi-node and multi-zone extension (ADR 0032): default-off single-cluster multi-card path over directory telemetry, zone-filtered admission selection, node-independent gate reconciliation, and directory-backed observer release evidence | `active engineering` | `pkg/telemetry`, `pkg/admission`, `internal/cli/serve.go`, `plugins/kube-scheduler/cmd/lease-gate-controller`, `plugins/kube-scheduler/cmd/lease-controller`, `deploy/helm/gpu-reconcile-scheduler`, `test/e2e/multinode/run.sh`, `docs/architecture/multinode-flow.md` | Synthetic tests and a two-node synthetic kind run only (`claim_grade=false`). One admission authority, single-writer journal, no HA, no multi-cluster, no real multi-node GPU or NVIDIA DRA claim. |
| Capacity and quota ledger core (ADR 0033): append-only double-entry accounting, idempotency, non-negative balances, region epoch and plan fencing, quota borrow/repay/transfer, settlement, compensation, and regional reconciliation differences | `active engineering` | `pkg/capacityledger`, `experiments/active-capacity-ledger`, `hack/active-packages.txt`, `docs/architecture/capacity-ledger.md` | Deterministic in-memory library and fixed-hash model experiment only, including race and conservation checks. No database, controller, storage backend, network transport, deployed global planner, multi-cluster deployment, HA, or claim-grade result. |
| Prefill/decode role placement and lifecycle (ADR 0034): bounded deterministic paired gang planning with KV distance/link constraints, immutable member identity, failure states, evidence-gated group release, and hold/compensate policy | `active engineering` | `pkg/roleplacement`, `experiments/active-role-placement`, `hack/active-packages.txt`, `docs/architecture/role-placement.md` | Deterministic library and fixed-hash model experiment only. No inference runtime, KV router, request scheduler, real PD integration, GPU performance measurement, or production claim. |
| Regional plan delivery core (ADR 0035): fenced plan delivery to a region-local authority, duplicate/lost-result replay, ledger reserve/settle/compensate, evidence-gated local release, epoch sync, and reconciliation convergence; proposed storage/controller contract in ADR 0038 | `active engineering` | `pkg/regionalplan`, `experiments/active-regional-plan`, `hack/active-packages.txt`, `docs/architecture/regional-planning.md`, `docs/adr/0038-capacity-ledger-storage-and-controller-contract.md` | Deterministic in-memory model and fixed-hash experiment only; ADR 0038 is proposed and adopts no database, service, CRD, or controller. No deployed controller, network transport, durable storage, HA, multi-region deployment, or claim-grade result. |
| Catalog reconciliation core and read-only projection (ADR 0036, ADR 0037): deterministic declared/measured merge with epoch/sequence order, staleness, identity/ownership/zone conflicts, available capacity, gap, live-lease differences, static declarations, read-only admission/panel projection, and read-only CLI query/filter/pagination | `active engineering` | `pkg/catalog`, `experiments/active-catalog`, `pkg/admission/readonly.go`, `internal/panel`, `internal/cli/catalog.go`, `hack/active-packages.txt`, `docs/architecture/catalog-reconciliation.md` | Deterministic model, fixed-hash experiment, read-only CLI/API/panel projection tests, and local browser regression only; no telemetry reader, lease authority, write route, admission decision change, storage, or deployed behavior change. |
| Lease lifecycle deterministic experiment (ADR 0030/0039 context): five-state transition matrix, evidence gate, replay/restart/compaction, concurrent terminal transition, multi-card/node/zone occupancy, DRA claim failure rollback, role-group hold/compensate, and ledger settle/release/compensate | `active engineering` | `experiments/active-lifecycle`, `pkg/lease`, `pkg/roleplacement`, `pkg/capacityledger`, `pkg/catalog`, `hack/active-packages.txt`, `hack/verify-active-experiments.sh` | Fixed-hash deterministic model experiment (`claim_grade=false`) and race tests only; no real GPU, DRA driver, cluster, HA store, network transport, or claim-grade result. |
| Read-only operations panel (ADR 0039, ADR 0042): default-off `panel` subcommand and chart component over GET admission endpoints, catalog/operations views, local CLI operation log, optional local Basic RBAC role visibility, and optional separate access audit log | `active engineering` | `internal/panel`, `internal/panel/audit_access.go`, `internal/operations`, `internal/cli/{panel,catalog,operations}.go`, `pkg/admission/readonly.go`, `deploy/helm/gpu-reconcile-scheduler/templates/active-loop-panel.yaml`, `hack/local-ui-demo.sh`, `hack/panel-browser-check.py`, `docs/operations/panel.md` | Local loopback checks, optional browser regression for desktop/mobile, accessibility, states, token/CSP, stale responses, role visibility, access-audit role/denied records, and chart render tests only; all routes except the narrow alert-confirmation endpoint are read-only, with no OIDC or multi-tenancy, no live alert delivery, no owner-approved cluster deployment; legacy console stays frozen. |
| Alert templates, outbox integration, QR confirmation, narrow panel confirmation endpoint, sender rate limits, and cooldown/suppression (ADR 0040, ADR 0041, ADR 0042) | `active engineering` | `pkg/notify`, `pkg/notify/rate_limit.go`, `pkg/notify/alert_policy.go`, `internal/panel/alert_confirm.go`, `internal/panel/alert_confirm_test.go`, `internal/panel/static/app.js`, `hack/panel-browser-check.py`, `docs/operations/alerts.md`, `docs/operations/panel.md`, `docs/adr/0040-alert-templates-outbox-and-qr-confirmation.md`, `docs/adr/0041-panel-alert-confirmation-endpoint.md`, `docs/adr/0042-feishu-rate-limits-alert-cooldown-and-panel-access-audit.md` | Deterministic template rendering, local dry-run/fake sender, SSRF/host validation, configurable elapsed-window and concurrency rate limits, alert cooldown/escalation/resolved/silence rules with bounded persisted state, outbox idempotency, single-use expiry/role/QR handle tests, authenticated role/CSRF/origin checks, explicit confirmation, access/operation audit records, and browser scan-preview-confirm-replay-expire regression; real Feishu network send, distributed rate limits, and cluster deployment remain owner-gated/unrun. |
| Deterministic naive versus optimized model experiment | `active engineering` | `experiments/active-optimization`, `pkg/catalog`, `internal/operations`, `pkg/capacityledger`, `hack/active-packages.txt`, `hack/verify-active-experiments.sh` | Fixed-seed counted-work-unit comparison with production-result equivalence, property tests, and optional local benchmarks only (`claim_grade=false`); no wall-clock, memory, hardware, or claim-grade speedup claim. |
| Packaged active loop (ADR 0029): four active-loop images (`extender`, `lease-controller`, `lease-gate-controller`, `collector`), Helm `activeLoop` installer, packaged build/Helm/kind verification | `active engineering` | `hack/build-images.sh --list`, `hack/verify-chart.sh`, `hack/verify-chart-version.sh`, `hack/verify-image-pins.sh`, `test/e2e/active-loop/run.sh`, CI job `image matrix build and smoke`, CI job `kind active-loop chart` | The release matrix also builds frozen compatibility image `dra-driver`; the active-loop chart does not deploy it. Registry publication stays owner-gated. |
| Release packaging, signing, and publication (ADR 0030) | `owner-gated` | `.github/workflows/release.yml`, `release-dry-run.yml`, `.github/workflows/publish-images.yml`, `hack/verify-release-assets.sh`, `hack/sign-release-images.sh`, `hack/verify-image-digests.sh` | v0.0.8 published the GitHub Release and five GHCR images on 2026-12-30; see the [v0.0.8 release record](../operations/releases/v0.0.8.md). Later releases require the same owner approval gate. |
| Single-node claim-grade experiment and native closed-loop deployment phase | `unrun` | `experiments/single-node/harness.py`, environment runners, `experiments/single-node/env/run_native_linux.sh`, `run_native_closed_loop.sh`, `experiments/single-node/RESULTS.md` | The first collect run on Windows/WDDM and page-touch probes on Windows/WDDM and WSL2 were negative platform results. A WSL2 lease-only run passed with `claim_grade=false`; raw preflight and k3s smoke logs were not archived, so those stages are not independently auditable. Native Linux phases require owner approval and a recorded handoff. |
| Current evidence classes and pins | `active` | `hack/verify-active-evidence.sh`, `hack/verify-active-experiments.sh`, `experiments/active-catalog`, `experiments/active-capacity-ledger`, `experiments/active-contract-model`, `experiments/active-faults`, `experiments/active-lifecycle`, `experiments/active-load`, `experiments/active-loop`, `experiments/active-multicard`, `experiments/active-optimization`, `experiments/active-regional-plan`, `experiments/active-role-placement`, `experiments/single-node`, `test/e2e/active-loop` | The canonical class matrix is [Project scope](../scope.md#evidence-boundary). Deterministic model, synthetic, multi-card, kind functional wiring, and platform-limited results are not claim-grade OOM evidence; the active-experiments guard checks runner/README pins, summary accounting, CSV columns, negative arms, and evidence classification. |
| Documentation and repository guards | `active engineering` | `hack/verify-naming.sh`, `hack/verify-sensitive.sh`, `hack/verify-links.sh`, `hack/verify-active-docs.sh`, `hack/verify-active-experiments.sh`, `hack/verify-doc-style.py`, `hack/verify-layout.sh`, `hack/verify-chart.sh`; CI job `repository guards` | `hack/verify-doc-style.py` guards paragraph length, stale current claims, and README `VERSION` consistency for its active manifest. Other current-document lanes enable the pending list after their cleanup merges. |

### Required CI and toolchain

| Surface | Current requirement |
|---|---|
| Required CI jobs | `build and test`, `modules and provenance`, `repository guards`, `image matrix build and smoke`, `dco sign-off` (pull requests), and `kind active-loop chart` aggregate into `ci gate` |
| Required branch contexts | `ci gate`, `dependency review`, and `codeql gate` |
| Active package coverage | `hack/active-packages.txt` lists root packages checked by `hack/verify-active.sh` with format, vet, build, and race tests |
| Toolchain | Root `go.mod` declares Go 1.24; `plugins/kube-scheduler`, `plugins/dra-driver`, and `backends/etcd` declare Go 1.26; required CI and container images pin Go 1.27.5 |
| Non-required historical checks | Frozen experiment byte reproduction, broader historical asset checks, real etcd integration, and the full nested-module release matrix checks run outside the required gate |

## Owner-gated and unrun boundaries

| Boundary | Current state | What is required before a claim |
|---|---|---|
| Claim-grade native Linux measured-gate and lease run | `unrun`; owner-gated | A native Linux single-GPU host, recorded owner approval, provenance, fresh `SHA256SUMS`, and a completed registered protocol and closed-loop handoff |
| Native Linux closed-loop deployment phase | `unrun`; owner-gated | Production components on real node telemetry with the pre-registered protocol and approval record |
| Upstream comparison against HAMi, Volcano, Kueue, or KAI | `unrun`; owner-gated (G-06) | A same-workload harness run; the result table is currently empty |
| Real GPU DRA/MIG conformance and multi-node or HA validation | `frozen history` / owner-gated (G-04, G-05, G-16, G-30) | Separate scope decision and real environment evidence; not part of the single-node claim |
| Registry publication after v0.0.8 | `owner-gated` (G-07 remains open for registry deployment scope) | Per-release owner approval, recorded digest, signature, SBOM, and provenance verification |
| Security certification or complete external scan | Not claimed | An independent external scan report and any remediation; the [scan limitations page](../security/scan-limitations.md) records the accepted boundary |

The gap register stays authoritative for historical gap status; G-33 is an owner-accepted limitation, not a completed scan. [Gap register](../operations/gap-register.md) and [assessment](assessment-2026-12.md) are historical records, not current status.

## Frozen historical scope

The following areas remain in the repository as history and are outside the active claim, default path, and required CI: policy experiments (fairness ledger, CUSUM and trust gates, topology scoring), batch scheduling (gang, preemption, reservations, notifications), the production control plane (operator console, MCP server, runtime configuration UI, audit backup), DRA/MIG device integrations, the optional scheduler adapter, multi-node and HA work, Kustomize closed-loop deployment, and supply-chain certification.

The frozen areas and their reasons are listed in [Project scope](../scope.md#frozen-areas). The older row-by-row matrix, owner decision summary, and design closure review are preserved in the [requirements traceability archive](requirements-traceability-archive.md).

## What this matrix does not claim

- No high availability, production-scheduler, or production-readiness claim.
- No real-cluster, multi-node, or real-GPU/MIG conformance claim; kind, snapshot, and loopback fixtures are synthetic.
- No claim-grade out-of-memory prevention claim; the native Linux single-GPU run is unrun.
- No same-workload win over HAMi, Volcano, Kueue, or KAI, and no duration-aware fairness claim.
- No security certification, complete external scan, or penetration-test result.
- No claim beyond the recorded v0.0.8 assets and images for later releases; registry publication remains owner-gated.

## Reproduce

```bash
make verify
bash hack/verify-active-evidence.sh
python hack/verify-doc-style.py
go test ./test/provenance
```
