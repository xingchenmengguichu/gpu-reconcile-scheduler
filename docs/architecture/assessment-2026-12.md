# Assessment: December 2026


> **Historical record (2026-12-28):** current scope and status are defined by
> [Project scope](../scope.md). This page is retained for history and is not an active claim.

> Status: current assessment of the active repository ｜ last updated: 2026-12-21.
>
> Scope: `gpu-reconcile-scheduler` only. The archived research repository has its own assessment; its scores and numbers are not reused here. This page is a communication device, not a certification: every score cites the strongest evidence and the largest gap, and no new measurement is introduced.

## 0. Verdict

The accurate positioning is a **research-prototype scheduling kernel plus pure-Go contracts, an HTTP extender, and a fixture DRA driver**. It is not a production scheduler. The core loop is deterministic and evidence-backed; the production path is deliberately unfinished.

Academic positioning is the formal/contract route recorded in [ADR 0019](../adr/0019-formal-contract-positioning-and-evidence-scope.md): the contribution is a binding-time declared/measured consistency contract closed with an immutable allocation and terminal-occupancy lease contract in a reference implementation.

It is not first identification of an accounting gap and not a machine-checked proof (see [formal-contract.md](formal-contract.md), [related work](../comparisons/related-work.md)). No score below changed for this positioning work.

### Sharp questions

**Is the core correct?**

- The gate, lease, and ledger paths behave as documented in their tests.
- Recent correctness fixes closed the scoring and gang contract gaps, the e2e kubeconfig isolation, and the DRA generation split; the DRA generation now has one owner and prepare rollback.
- The tagged kube-scheduler adapter implements PreFilter validation/caching and Filter/Score/Reserve/PreBind/Bind over a static or snapshot CardSource, with local, HTTP, and direct etcd lease modes.
- The lease journal has an ordered-handoff epoch guard plus a same-host advisory writer lock and revision guard; the opt-in etcd backend adds election/fence transactions with local real-etcd evidence.
- Limit: The framework adapter is not validated on a real kube-scheduler cluster and does not choose or attach a device. The file path has no multi-host leader election or distributed fencing, and the etcd path has no owner-cluster two-replica validation or HA claim (G-26 in-progress).

**Is it useful?**

- It turns "declared fit" into "measured fit before bind" and gives every occupancy a terminal state.
- The demos and dense sweeps show the mechanism, including its negative results.
- Limit: There is no real-cluster effect size, no multi-node GPU run, and no same-workload upstream comparison.

**Is it differentiated?**

- The narrow contribution is the conjunction of a binding-time declared/measured gate with an immutable allocation/lease terminal contract, formalized with assumptions/proof sketches and local evidence.
- Nearest work already identifies adjacent accounting-gap and allocation-reinterpretation problems (No Capacity Resurrection; duration-aware accounting; learning-augmented Kueue admission).
- Limit: It is formalized mechanism integration and contract closure, not first problem identification, a new algorithm, a machine-checked theorem, or an upstream win. "Ghost Occupancy" was not locatable as a verified source on 2026-12-21 and is not cited; see [related work](../comparisons/related-work.md).

**Overall: research prototype B / production D+.** The B reflects mechanism clarity, evidence discipline, and a working core. The D+ reflects the still-missing owner-cluster multi-replica HA validation (local etcd election/fencing exists, without an HA claim), real-world validation and real kube-scheduler cluster conformance, and the registry release path, even after the contract and adapter-hook gaps closed. The score is not a benchmark.

### Update log (2026-12-21 to 2026-12-22, no score changes)

#### 2026-12-21 — Opt-in enforcement refinement (ADR 0020, no score change)

- Gap audit: legacy raw APIs and planning defaults were weaker than the formal text (evidence-free completion/abort/eviction, activation without freshness revalidation, zero-age fail-open config, unchecked pre-start hold intervals, hard-end projection without evidence).
- Fixes: default-off opt-ins with legacy parity tests: terminal evidence (`RequireTerminalEvidence`/`*WithEvidence`, two-phase eviction), activation revalidation (`RequireFreshActivation`), strict freshness/declared freshness and protocol/config propagation, hold-safe planning (`RespectHoldIntervals`) and strict hard-end (`StrictHardEnd`).
- Flags: admission/client/chart flags (`-require-terminal-evidence`, `-require-fresh-activation`, `-require-freshness`, `-declared-max-age-millis`, `-hold-safe-planning`, `-strict-hard-end`).
- Evidence (all synthetic/local, not real GPU/cluster):
  - [contract-model-v2](../../evidence/contract-model-v2.md): 6 contract arms/1,322 states/0 violations and 13 detected mutants.
  - [deadline-queue](../../evidence/deadline-queue.md): 1,200 runs; EDF/aging reduce tight misses at wait/JCT/fairness cost; protected-front H1/H4 negative.
  - [telemetry-queue](../../evidence/telemetry-queue.md): 1,440 runs; age-on 0 stale/future accepts, `MaxAgeMillis=0` risk retained; adaptive/wait costs; H4c negative.
  - [duration-fairness](../../evidence/duration-fairness.md): 480 runs; H1 not supported (FIFO 4.132 vs memory 5.425/estimate 4.889/accrual 6.832 pp tight long-hetero); completion-window improvement only.
  - [binding-freshness](../../evidence/binding-freshness.md): 3,600 trials; gated rejects 1,440/1,440 non-fresh attempts with pending preserved; 696/1,440 recovery deadline misses; hidden slice 12/12 fail-open.
  - [lifecycle-evidence](../../evidence/lifecycle-evidence.md): legacy 1,320 premature-release/457 duplicate-rebind violations vs strict/two-phase zero; completed 516 vs 720 and capacity-held 4,426 ticks.
  - [hold-safe](../../evidence/hold-safe.md): legacy 6,522 pre-start hold/3,918 acquisition conflicts vs hold-safe zero, but only 1/108 cost cells meets tolerance and completed/rejections/wait worsen.
  - [integrated-stress](../../evidence/integrated-stress.md): 720 runs; gate zero memory-unsafe/stale/future vs declared 1,769/2,099/938; contract zero premature/duplicate; hold-safe zero pre-start conflicts vs 27,484; hidden-slice remains positive; combined arm holds more capacity (34,782,464 vs 17,190,144 MiB-ticks) and completes fewer (10,021 vs 10,970).
- These results make the legacy/strict split explicit and retain all negative/cost findings; the scorecard, owner-gated statuses, and G-106 `in-progress` remain unchanged.

#### 2026-12-21 — Formal/contract evidence update (ADR 0019, no score change)

- [ADR 0019](../adr/0019-formal-contract-positioning-and-evidence-scope.md) narrows the claim and records five deterministic offline additions without changing any dimension score.
- [bounded contract model](../../evidence/contract-model.md): contract arm 0 violations across 18,792 states/254,352 transitions; constructed mutants detect 2,208 unsafe admits, 360 duplicate/resurrected-capacity, and 54,000 premature-release violations; production conformance tests are separate and not a machine proof.
- [gap sweep](../../evidence/gap-sweep.md): 60 cells; gate arms zero startup failures/unsafe admits and 100% avoided failed binds at 5-20% gaps; H5 completion and H6 deadline non-worse are not supported and retained.
- [recovery comparison](../../evidence/recovery-comparison.md): gate/gate_contract zero startup failures/unsafe card-ticks vs 32,785 declared failures; modeled post-hoc reclaim reduces unsafe occupancy modestly at completion/deadline cost; gate_contract zero lifecycle violations but lower heavy utilization.
- [gate sensitivity](../../evidence/gate-sensitivity.md): 1,440 staleness cells, zero stale accepts with age checks on, explicit `MaxAgeMillis=0` override risk retained; 540 weight runs with base best at tight-load deadline misses and packing/gap-heavy worse.
- [reservation ablation](../../evidence/reservation-ablation.md): 54 cells/1,080 runs, backfill non-worse in 27/27 cells, zero invariant violations, one worse seed pair and flat cells retained; reclaim grid zero protected premature reclaims.
- These are synthetic local checks with an unresolved Ghost-Occupancy citation and no real-cluster/GPU/upstream evidence; the scorecard and owner-gated statuses remain unchanged.

#### 2026-12-21 — Current-wave reassessment (no score change)

- This reassessment records only verified local state and what remains open; it does not change any score, close any gap, or claim new results before tests/evidence exist.
- Verified local corrections:
  - Local real-etcd tests now include the proxy-partition, concurrent-takeover, auth/ACL, and TLS-listener runs plus a separate direct-adapter real-etcd integration module.
  - The synthetic single-node kind Eviction smoke passed in GitHub-hosted run `50430233947` ([evidence/eviction-kind.md](../../evidence/eviction-kind.md)).
  - The DRA conformance page carries a verified 1.35 transcript excerpt/hashes from run `50430233983` while keeping the older 1.32 excerpt labeled historical.
  - Runtime config has optional single-writer file persistence with a same-host advisory lock and persisted revision CAS.
  - ADR 0020 adds opt-in strict enforcement (legacy defaults unchanged), with bounded/offline evidence pages and negative/cost results retained.
- ADR 0021 production integration landed locally under opt-in flags and tests/evidence: durable sticky terminal-evidence policy and observation-time lower bounds, reconciled `ErrOutcomeUnknown`, activation-window rejection, strict two-phase terminal evidence with file-backed snapshots.
- ADR 0021 also adds `serve-etcd` strict flags, evidence-aware DRA driver/lease-controller paths, reservation-controller rejection/replan handling, optional Helm lease/placement controller components, opt-in measured-slice accounting, and CI reproduction/real-etcd jobs.
- New local evidence:
  - [lease-identity](../../evidence/lease-identity.md): 42 rows; 18/18 conflict cells reject and preserve state; legacy records 6 unsafe active release/window outcomes, strict rejects them.
  - [slice-accounting](../../evidence/slice-accounting.md): 32 rows; accounted 0 safety/cost violations with 6 memory-fit fail-closed/occupancy rejects; legacy admits those 6 unsafe cells.
  - [strict-hard-end](../../evidence/strict-hard-end.md): 12 rows; strict rejects 3 active-lease premature reuse while legacy books at hard end; terminal parity at `now`.
  - [controller-progress](../../evidence/controller-progress.md): 36 rows; contract 12/12 progress, mutants record 12 stuck/deadlock cells.
  - [contract-model-v3](../../evidence/contract-model-v3.md): 8 rows; 4 contract arms zero violations, 4 mutants detected.
- Without the opt-in measured-slice channel/flag, hidden slice occupancy remains fail-open; without strict callers, legacy defaults remain unchanged.
- Open local/design statuses: G-100 (real-cluster Eviction conformance, tamper-evident audit, distributed rate limits, full RBAC), G-101 (durable DRA/observability raw-log storage; 14-day artifact retention is not durable), and G-105 (cross-replica consistency, rotation/SSO, full RBAC, tamper-evident audit) remain open.
- Open owner-cluster and in-progress statuses: G-26 (owner-cluster two-replica/TLS/ACL validation; local Helm HA render and multi-process drills remain local items) and G-106 (framework-runtime/custom-scheduler conformance, real provider/NVIDIA DRA integration, deployment/harness local work, owner-gated real-environment evidence) remain in-progress.
- Owner-gated G-04–G-07, G-16, and G-30 remain blocked. No assessment score changes without traceable evidence.

#### 2026-12-21 — Local closure update (ADR 0022, no score change)

- [ADR 0022](../adr/0022-local-ha-provider-profile-and-experiment-closure.md) records local completion of the two remaining roadmap `local-next` items and experiment upkeep.
- Multi-replica `admission.etcd` renders PDB/preferred anti-affinity/topology-spread fixtures; `TestEtcdHADrillAgainstRealEtcd` automates a real local etcd v3.7.5 two-process pause/resume takeover, stale-writer fencing, and snapshot save/restore drill (local Windows run passed; CI runs the same script) without adding a production backup CLI or shared audit sink.
- The offline `pkg/deviceprovider` profile model and synthetic whole-GPU/MIG CDI fixture validation are covered by [provider-profile-cdi](../../evidence/provider-profile-cdi.md) (10 rows: 5 positive, 5 negative).
- The top-level `experiments/README.md` classifies all experiment directories, the repro script covers the additional deterministic runners, and new deterministic evidence lands in [slice-accounting-e2e](../../evidence/slice-accounting-e2e.md) (36 rows: 18/18 accounted pass; legacy 2 unsafe negative-control rows) and [controller-loop](../../evidence/controller-loop.md) (27 rows: 15/15 contract terminal; 12 negative/legacy nonterminal; 0 safety violations).
- G-26/G-106 remain `in-progress` for owner-cluster and real-hardware validation; G-100/G-101/G-105 remain open (full RBAC, durable raw logs, multi-replica config/rotation); no real-cluster/GPU/HA/upstream/registry/security-certification claim and no score change.

#### 2026-12-22 — Contract refinement update (ADR 0023, no score change)

- [ADR 0023](../adr/0023-contract-refinement-and-atomic-enforcement.md) records source-audited fixes and new local evidence: independent declared/measured overlay clocks; restore live identity/device/partition conflict validation; atomic activation check under the store writer lock with device binding revalidation.
- ADR 0023 also records immediate persistence of strict terminal-evidence policy; replay evidence matching; structural pending exact-device reclaim; DRA stale-claim device blocking until release; rejection of disabled gates with strict options.
- New evidence: [contract-model-v4](../../evidence/contract-model-v4.md) (16 models/62 rows; 16 contract arms zero violations; 45 mutants + 1 legacy control detected) and [contract-refinement](../../evidence/contract-refinement.md) (10/10 concrete API traces match abstract labels).
- Also [controller-admission-restart](../../evidence/controller-admission-restart.md) (v1; 15 rows all completed with real loopback admission HTTP/file journal, strict activation replan, and strict evidence completion; its observation conclusion is superseded by the v2 snapshot-observed matrix in ADR 0025).
- [proof-obligations.md](proof-obligations.md) maps assumptions and C1–C5 obligations to code/tests/models/experiments.
- No TLA+/Alloy toolchain or machine-proof claim; frozen v2/v3 artifacts unchanged; G-26/G-106 remain `in-progress`; G-100/G-101/G-105 remain open; no score change.

#### 2026-12-22 — Contract closure v5 update (ADR 0024, no score change)

- [ADR 0024](../adr/0024-contract-closure-v5-and-full-chain-evidence.md) records local closure fixes and new evidence.
- Fixes: reservation-controller pre-activation reset now waits for Pod disappearance and refuses to delete an allocated claim (P0-1/P0-2; kubelet unprepare owns device release); `lease-controller -require-terminal-evidence` requires explicit `-device-release-observer=pod-only` and rejects unsupported observers; Helm rejects inconsistent admission/leaseController strict-evidence combinations and non-`pod-only` observers; admission handler comments match the opt-in measured-slice channel (P1-1).
- New deterministic local evidence: [contract-model-v5](../../evidence/contract-model-v5.md) (4 models/14 rows: 4 contract arms zero violations, 10 negative controls detected) and [contract-refinement-v2](../../evidence/contract-refinement-v2.md) (10 rows: 6 contract, 4 legacy negative controls).
- Also [contract-closure-matrix](../../evidence/contract-closure-matrix.md) (4 scenarios × 3 seeds = 66 stage rows all pass across `PlanWindows`/admission HTTP/file journal/DRA/preemption); the stable synthesis is [contribution-and-closure.md](contribution-and-closure.md).
- Strict evidence/activation/freshness/window/slice behavior remains opt-in and legacy defaults are unchanged; these are bounded/local/synthetic checks, not a machine proof or real-cluster/kubelet/GPU/MIG/etcd-HA/security-certification claim, and frozen v2/v3/v4 plus refinement v1 artifacts remain unchanged.
- G-26/G-106 remain `in-progress`; G-100/G-101/G-105 remain open for durable raw logs, full RBAC/tamper-evident audit, and multi-replica config/rotation; G-04/G-05/G-06/G-07/G-16/G-30 remain `blocked (owner)`; no score changes.

#### 2026-12-22 — Closure follow-up (no score change)

- Added `contract-refinement-v3` (contract labels matched and legacy negative controls detected, with row counts recorded in its evidence page) for durable recovery capacity, terminal-evidence timestamp bounds, two-phase eviction snapshot restart, live restore identity conflicts, and terminal placement capacity projection.
- Added an OS process kill/restart admission test (`pkg/admission/process_restart_test.go`), reservation pre-activation reset fault-injection tests with a persisted `resetting` crash marker, and updated proof-obligation/negative-results/evidence indexes.
- `hack/verify-evidence-repro.sh` covers the deterministic artifacts classified as `byte-repro` in `experiments/README.md`.
- G-26/G-106 remain `in-progress`; G-100/G-101/G-105 remain open; no score or owner-gated status change; local/synthetic only, not a machine proof or real-cluster/GPU/HA/security claim. Closure alignment details are recorded in [ADR 0025](../adr/0025-closure-alignment-activation-clock-reset-identity-and-two-phase-flow.md).

#### 2026-12-22 — Closure alignment (ADR 0025, no score change)

- [ADR 0025](../adr/0025-closure-alignment-activation-clock-reset-identity-and-two-phase-flow.md) records the final local closure alignment.
- Admission `/activate` samples one commit-time clock under the store writer lock (`TransitionOptions.Now`/`ActivateWithCheckAt`) for strict freshness/window/device revalidation and idempotent replay; reset `StopPod`/`DeleteClaim`/`CancelHold` validates Pod/claim UIDs or recorded allocation/lease annotations and fails closed on missing/mismatched identity or allocated claims.
- Evidence with clean sidecars: [contract-model-v6](../../evidence/contract-model-v6.md) (3 models/14 rows: 3 contract arms zero violations, 11 negative controls detected), [contract-refinement-v4](../../evidence/contract-refinement-v4.md) (9 rows: 5 contract, 4 negative controls), and [controller-admission-restart-v2](../../evidence/controller-admission-restart-v2.md) (15 snapshot-observed rows, 84 observations; supersedes v1 observation conclusion).
- [two-phase-local-flow](../../evidence/two-phase-local-flow.md) adds opt-in `flow -two-phase-eviction` library/local-adapter evidence with default flow unchanged.
- `hack/verify-evidence-repro.sh` now reproduces 45 deterministic artifacts; strict opt-in behavior, legacy defaults, and frozen artifacts are unchanged; these are local/synthetic checks, not a machine proof or real-cluster/GPU/HA/security-certification claim.
- G-26/G-106 remain `in-progress`; G-100/G-101/G-105 remain open; no score or owner-gated status change.

#### 2026-12-22 — Delete UID preconditions and reset fault matrix (ADR 0026, no score change)

- [ADR 0026](../adr/0026-delete-uid-preconditions-and-reset-fault-matrix.md) records the cleanup TOCTOU fix and its additive local evidence.
- Reservation-controller `StopPod`/`DeleteClaim`/`CancelHold` and `claim.Preallocator` cleanup pass the observed non-empty UID as `DeleteOptions.Preconditions.UID` (empty UID fails closed; a same-name replacement conflicts and survives; no delete-by-name fallback); O3.6 is added to [proof-obligations.md](proof-obligations.md).
- [contract-model-v7](../../evidence/contract-model-v7.md) lands 3 models / 21 rows (3 contract arms zero violations, 18/18 constructed mutants detected; CSV SHA-256 `e9642451010b3b672c09a3e5527881058f1fe38986eebb6b2cdfb51bc9318ce4`).
- [controller-reset-faults](../../evidence/controller-reset-faults.md) lands 6 scenarios × 3 seeds = 18 rows (all `expected == observed`, `verdict=pass`, request preserved/capacity conserved/fail-closed observed/recovered; CSV SHA-256 `2c572d1c3b4405e345c21d72561dbe76a420b36d1c472ca81f72c5d220eb0a50`).
- `hack/verify-evidence-repro.sh` now reproduces 45 deterministic artifacts (43 at ADR 0025 plus these two); these are bounded/local/fake-client checks, not a machine proof or real API server/kubelet/cluster/GPU/HA/security-certification claim.
- Two-phase eviction remains an opt-in library/local-flow-adapter path with no deployed controller (G-100/G-30 remain open); G-26/G-106 remain `in-progress`; G-100/G-101/G-105 remain open; no score or owner-gated status change.

## 1. Method and limits

The assessment uses thirteen dimensions. A score summarizes the evidence page and its boundary, not a measurement. The strongest evidence is linked; the largest gap is named in the same row so a high score cannot be read without its limit.

What the previous archive assessment missed, and this one adds:

- **Active-repo re-verification.** The archive's numbers are not evidence for this repository; every claim here points to a page, test, or command in this repository.
- **Adversarial source audit.** The assessment re-read the code instead of trusting status pages; it found the contract gaps in §2.
- **Security and supply chain truth.** A threat model and CI checks exist, but a full external scan has not completed and no registry image, digest-pinned deployment, or deployed SBOM exists. The v0.0.7 GitHub Release assets include SBOMs and signatures; they are not a registry deployment.
- **Release truth.** `VERSION` and the chart agree at 0.0.7; v0.0.7 was published as a GitHub Release without a registry push, with SBOMs and signatures. There is no registry image or digest-pinned deployment. A registry-deployment claim would be false.
- **Gap ownership and closure criteria.** The [gap register](../operations/gap-register.md) gives every gap an ID, a priority, a gate, and an acceptance test.
- **Maintenance cadence.** The assessment is refreshed monthly and the register every batch; a stale page is a defect.
- **Real-world and upstream status.** These are explicitly `blocked (owner)`, not silently omitted.

## 2. Findings from this assessment

These are the findings that the existing evidence pages and status tables did not surface. "Source" means verified by reading the current code; "test" means an existing or new test reproduces it. None is fixed by this page.

| ID | Status | Severity |
|---|---|---|
| F-01 | **Fixed** (G-17) | P0 |
| F-02 | **Fixed** (G-18) | P0 |
| F-03 | **Fixed** (G-19) | P0 |
| F-04 | **Fixed** (G-22) | P0 |
| F-05 | **Fixed** (G-21) | P1 |
| F-06 | **Fixed** (G-20) | P1 |
| F-07 | **Fixed** (G-23) | P1 |
| F-08 | **Fixed** (G-11) | P0 |
| F-09 | **Fixed** (G-24, G-42) | P1 |
| F-10 | **Partially fixed** | P1 |

### Finding details

- **F-01:** `Scorer.Score` documents that a card which cannot hold the request scores 0, but it checks slices only; a card with insufficient declared or measured memory can receive a positive score. Evidence: `pkg/scoring/scoring.go:32-41`. Status: **Fixed** with memory checks and `TestScoreRejectsInsufficientMemory` (G-17). Severity: P0.
- **F-02:** Gang `Reserve` checks basic memory/slices but runs the gate, stale/margin check, and feasibility checker only when `gate != nil`; the unsafe path can reserve a stale card. Evidence: `pkg/gang/gang.go:172-203`; `ReserveWithGate` is the safe path. Status: **Fixed** with feasibility running unconditionally and `TestReserveRejectsStaleWithoutGate` (G-18). Severity: P0.
- **F-03:** The DRA allocator pool generation was fixed at 1 while the publisher kept and bumped a different generation; `capacityOf` returned the allocator value. A device-set change could make a pinned claim carry a stale generation.
  - Evidence: `plugins/dra-driver/internal/driver/publisher.go`; `server.go`. Severity: P0.
  - Status: **Fixed**: the allocator owns the generation; the publisher adopts the stored value or bumps through `ReplacePool`; prepare rollback and unprepare ordering have tests (G-19).
- **F-04:** `test/e2e/kind/run.sh` does not isolate `KUBECONFIG`, unlike the capacity, collector, and DRA scripts. A local run can act on the operator's current context. Evidence: `test/e2e/kind/run.sh:57-78`; compare `capacity.sh` and `collector.sh`. Status: **Fixed**: isolated `KUBECONFIG`; local e2e passed (G-22). Severity: P0.
- **F-05:** The Helm deployment hardcodes `-margin-mib=512` and `-max-age=10s`, so a `-config` file cannot change those values; the chart also has no writable volume for admin telemetry ingestion. Evidence: `deploy/helm/gpu-reconcile-scheduler/templates/deployment.yaml`; `hack/verify-chart.sh`. Status: **Fixed**: hardcoded flags removed; admin telemetryDir mounts an emptyDir and passes `-telemetry-dir`; collector securityContext is a value; render fixtures run in CI (G-21). Severity: P1.
- **F-06:** The standard extender swallows inventory load errors and passes meta-victims through; a source audit also flags a catalog-cache stale-overwrite race and DRA pods without `nvidia.com/gpu` being admitted as non-GPU.
  - Evidence: `pkg/extender/standard.go`; `pkg/extender/standard_test.go`. Severity: P1.
  - Status: **Fixed**: inventory errors increment `inventory_load_errors_total` and log; catalog reload is serialized; pods with `resourceClaims`/`resources.claims` pass through as unmanaged; concurrent-reload race test (G-20); ADR 0010 keeps that pass-through for the lease path.
- **F-07:** The declared telemetry view has no `sensitive_used_mib` even though the collector page says it is supported; the CLI `-push-url` does not append the required `node` query, while the admin endpoint rejects a missing node. Evidence: `pkg/telemetry/declared.go`; `internal/cli/telemetry.go`; `pkg/extender/admin.go`. Status: **Fixed**: `sensitive_used_mib` is validated and round-trips; the CLI appends or matches `node` and rejects a mismatch (G-23). Severity: P1.
- **F-08:** The required CI gate excludes the nested DRA module, e2e, CodeQL, dependency review, and Scorecard; Dependabot does not watch `plugins/dra-driver`.
  - Evidence: [CI](../operations/ci.md); `.github/workflows/ci.yml`; `.github/dependabot.yml`. Severity: P0.
  - Status: **Fixed** (G-11): the tagged plugin and nested DRA module are in `ci gate`, Dependabot covers DRA, and `main`/`dev` rulesets require `ci gate`, `dependency review`, and aggregate `codeql gate`; path-filtered e2e/DRA e2e and `scorecard` remain optional, and branch hygiene remains a separate owner decision.
- **F-09:** Observability rules and dashboards query telemetry metrics that only the reference exporter publishes; the chart does not deploy that exporter, and the job label drifts between rules and the chart.
  - Evidence: `deploy/prometheus/rules.yaml`; `deploy/dashboards/operations.json`; Helm templates; `test/dashboards/parity_test.go`. Severity: P1.
  - Status: **Fixed**: AST-backed parity test checks shipped/documentation/dashboard contract; the chart renders `job="extender"` rules in extender mode and `job="admission"` rules in admission mode with matching ServiceMonitor labels, asserted by render fixtures (G-24, G-42).
- **F-10:** Several default manifests are demo-grade: the admin listener is plain HTTP, the collector defaults to HTTP and lacks a GPU resource/runtime contract, and the DRA fixture runs with hostPath mounts.
  - Evidence: [Threat model](../security/threat-model.md); Helm collector template; `deploy/dra/daemonset.yaml`. Severity: P1.
  - Status: **Partially fixed**: collector securityContext is a value; DRA DaemonSet and e2e scheduler run non-root with RuntimeDefault seccomp, read-only root filesystem, and drop ALL, and a narrow root initContainer with only CAP_CHOWN prepares the hostPath directories for UID 65532; admin/collector still default to HTTP without TLS; documented, not production.

## 3. Scorecard

| Dimension | Score |
|---|---:|
| Mechanism correctness | 7.5 |
| Evidence discipline | 9.3 |
| Simulation fidelity | 6.7 |
| Scale and performance | 7.5 |
| Kubernetes integration | 7.0 |
| Plugin completeness | 7.2 |
| Failure, persistence, HA | 6.3 |
| Security and supply chain | 5.8 |
| Multi-tenancy and fairness | 6.5 |
| Observability | 6.5 |
| Upstream comparison | 2.5 |
| Release and distribution | 3.6 |
| Documentation and maintenance | 8.1 |
| Completeness, listed separately | 7.2 |

Completeness, listed separately: **7.2**. The reference loop is complete and evidenced; the production path is not. The local 2026-12-18 wave raises local evidence/integration/security/persistence readings without closing owner-gated gaps; G-26 remains `in-progress`, while G-30, G-04–G-07, and G-16 remain blocked/unchanged.

### Scorecard detail

**Mechanism correctness — 7.5**

- Strongest evidence: `go test ./...`, contract tests (including commit-clock activation, reset identity, and restart-v2 observer), [reconcile gate](../../evidence/reconcile-gate.md), [DRA conformance](../../evidence/dra-conformance.md), tagged adapter lifecycle tests.
- Largest gap: F-01/F-02/F-03 fixed with regression tests; adapter hooks covered by tagged CI tests but no real-cluster run.

**Evidence discipline — 9.3**

- Strongest evidence (artifacts and sweeps): Evidence pages, `test/provenance`, 45 deterministic artifacts byte-reproduced, pinned demo lines, and pre-registered sweeps with frozen tests and negative results.
- Linked sweeps: [dense sensitivity](../../evidence/dense-sensitivity.md), [dense capacity](../../evidence/dense-capacity.md), [comparison matrix](../../evidence/comparison-matrix.md), [scale 10k](../../evidence/scale-10k.md), [ledger-wiring](../../evidence/ledger-wiring.md), and [admission restart cutover](../../evidence/admission-restart.md).
- Strongest evidence (fairness and smoke): Occupancy-based fairness correction with regenerated CSVs, pinned hashes/values, undefined empty windows, and sanitized `artifactmeta/v1` sidecars on the [k3s GPU smoke](../../evidence/k3s-gpu-smoke.md); [negative-results.md](negative-results.md) indexes them.
- Largest gap: Some status surfaces can still drift; the register is living; the k3s smoke is local single-node evidence only.

**Simulation fidelity — 6.7**

- Strongest evidence: [Real-gap re-measurement](../../evidence/real-gap-remeasurement.md), [small-pod anchor](../../evidence/small-pod-anchor.md), [telemetry noise](../../evidence/telemetry-noise.md), kind DRA/collector, and the [single-node k3s real-GPU smoke](../../evidence/k3s-gpu-smoke.md) (time-slicing, real CSV push, extender decisions, admission lifecycle).
- Largest gap: No real cluster or multi-node GPU; traces and noise are synthetic; time-slicing is soft sharing without isolation or OOM measurement.

**Scale and performance — 7.5**

- Strongest evidence (scale and probes): [Scale 10k](../../evidence/scale-10k.md): full 10k-card decision p99 1.51-2.00 ms on the recorded Windows host, trace grid 2.5 s, gate 1,000/1,000 at both cells; four microbenchmarks.
- Strongest evidence (load and restart): [concurrent admission load](../../evidence/admission-load.md): 16 workers/128 pods, 0 errors, 128 released leases, p99 request latency 242-245 ms over 893-908 requests; [restart cutover](../../evidence/admission-restart.md): 8 workers/64 pods/two restarts, 8 live leases preserved, 0 errors.
- Largest gap: Single-process synthetic probes; Windows clock resolution and host-dependent loopback latency; no multi-node/fleet, multi-minute soak, or production capacity evidence.

**Kubernetes integration — 7.0**

- Strongest evidence (matrix): Kubernetes 1.35 matrix aligned across both nested modules (`k8s.io/*` v0.35.12 with GA DRA APIs), chart `kubeVersion >=1.35.0-0`, and digest-pinned kind/kube-scheduler fixtures (G-66).
- Strongest evidence (runs): standard extender kind e2e, DRA single/two-node 1.35 conformance, collector push e2e, tagged kube-scheduler adapter lifecycle tests, the local single-node k3s real-GPU smoke (with recorded Aliyun scheduler-mirror digest deviation), and the synthetic single-node kind Eviction smoke (run `50430233947`, [evidence/eviction-kind.md](../../evidence/eviction-kind.md)).
- Largest gap: No real-cluster run (G-30); no device enforcement from the extender; DRA pods pass through as unmanaged rather than being resolved; the local k3s/Eviction evidence is single-node/fixture-level.

**Plugin completeness — 7.2**

- Strongest evidence: `pkg/plugin` lifecycle core; tagged adapter implements PreFilter validation/caching, conversion, Filter/Score/Reserve/PreBind/Unreserve/Bind with static/snapshot `CardSource`, and tagged tests in CI; local `experiments/eviction-smoke` probe + kind `policy/v1` Eviction harness reuse `NewEvictionClient`/`NewEvictionHook` against a PDB, and the synthetic single-node kind Eviction smoke passed in GitHub-hosted run `50430233947`.
- Largest gap: No DCGM/Prometheus/informer source (G-16) or real kube-scheduler cluster conformance/device enforcement (G-30); real-cluster Eviction conformance and kubeconfig/service-account loading remain absent; PreFilter node pruning deliberately deferred in [prefilter-boundary.md](prefilter-boundary.md) (G-29 closed decision).

**Failure, persistence, HA — 6.3**

- Strongest evidence (journal and store): `pkg/lease` JSON journal with restart/double-admit tests, ordered-handoff epoch guard, same-host advisory writer lock, revision guard and rollback rejection (G-35, G-61), persisted lifecycle transitions and create metadata, atomic trusted-snapshot capacity checks, directory fsync.
- Strongest evidence (journal resilience): bounded ordinary operation timeouts plus bounded readiness writable probes, compaction with bounded create-request tombstones, crash-recoverable gzip rotation, staged restores with markers/rollback, audit health/latch tracking, and local adapter lifecycle helpers.
- Strongest evidence (admission API): `pkg/admission` + `serve` single-writer HTTP API with trusted snapshots, named callers/tenant allow-lists/per-lease ownership, tenant-scoped `/status`, commit-time freshness, create and transition `request_id` replay, pending lifecycle/heartbeat, reclaim/retention.
- Strongest evidence (admission durability and deployment): bounded append-only audit log with optional gzip rotation, offline backup/rollback CLI with SHA-256 manifest, Go client and optional adapter lease delegation, Prometheus metrics, and Helm/kustomize ReadWriteOnce PVC + Recreate modes plus named-caller/TLS overlays (G-37–G-65).
- Strongest evidence (etcd and config): `pkg/lease.SnapshotBackend` + `backends/etcd` + `serve-etcd` add etcd v3 election/fence transactions (G-26 in progress, [local real-etcd evidence](../../evidence/etcd-ha.md)); optional `pkg/runtimeconfig` file persistence with strict schema, atomic writes, same-host advisory lock plus persisted revision CAS, revision/audit continuity, and fail-closed loading.
- Strongest evidence (tests and boundaries): local real-etcd TCP-proxy partition, concurrent stale-writer/takeover, auth/ACL, and TLS-listener tests with RFC 0003 boundary; [persistence boundary](persistence-ha.md); `RestoreFromJournal`, `recover`, and `recover -watch`/`execute.RecoveryService` single-writer reclaim tests; [concurrent loopback load](../../evidence/admission-load.md); [restart cutover](../../evidence/admission-restart.md) across live leases and concurrent load.
- Largest gap (deployment and HA): No owner-cluster etcd deployment/adapter validation, owner-cluster two-replica validation, shared etcd audit sink, or HA claim yet (G-26); runtime-config persistence is same-host advisory-locked and revision-checked only, with no multi-host or multi-replica consistency.
- Largest gap (etcd modes and data scope): The Helm opt-in `admission.etcd` render mode has local render fixtures only, while direct adapter etcd mode has fake-backend unit tests plus a separate local real-etcd integration module (`test/integration/etcd-adapter`); cards remain telemetry-sourced and per-request metrics process-local.
- Largest gap (backup, timeouts, and restart): backup requires a quiesced writer and manifests are hashes, not signatures; operation timeouts bound same-host lock waits only; local adapter helpers are in-memory only; commit-clock activation and reset-identity checks are local tests with fake/local clients.
- Largest gap (restart evidence): restart evidence includes in-process service restarts, a local OS process kill/restart admission test, and the snapshot-observed controller-admission-restart-v2 matrix on one host's file journal, not power-loss filesystem consistency, multi-host failover, or HA.

**Security and supply chain — 5.8**

- Strongest evidence (auth and isolation): Threat model, TLS/bearer token, admission named callers with tenant allow-lists per-lease ownership, tenant-scoped `/status`, commit-time freshness, named-caller disclosure minimization and documented shared-token admin compatibility mode plus Helm/kustomize auth-config wiring.
- Strongest evidence (controls and scanning): admission mode requiring auth or explicit unsafe opt-out, optional admin ingest-only token split, optional admin `-admin-client-ca` and admission `-client-ca` mTLS client verification, optional per-node `nodes` scope on ingest identities, extender admin TLS and collector private-CA push with ServiceMonitor TLS config, distroless images.
- Strongest evidence (CI and supply chain): sensitive guard in required CI, required `codeql gate` and dependency review contexts, isolated e2e kubeconfigs; G-97 supply-chain pins/scans closed and [scan limitations](../security/scan-limitations.md) records the owner-accepted external-scan limitation (G-33).
- Largest gap: Admin/collector and admission defaults remain plaintext/optional TLS; single-token admin default remains; mTLS is optional and not default-on; no tamper-evident audit, credential rotation, or full RBAC; shared-token mode is a superuser compatibility path; external scan remains incomplete with owner-accepted limitation (G-33); no registry digest/deployed SBOM.

**Multi-tenancy and fairness — 6.5**

- Strongest evidence: [Governance ledger](../../evidence/governance-ledger.md): count-only fixed-trace demo 8.33 → 1.67 pp; [ledger-wiring](../../evidence/ledger-wiring.md) wires `ServiceLedger` into an experiment path and reports the negative active-occupancy result (10.714 vs 5.681 pp tight; H1' not supported).
- Largest gap: No production service consumes the weighted ledger; quota/cohort composition is untested; not duration-aware GPU-time accounting.

**Observability — 6.5**

- Strongest evidence: Metrics contract, Prometheus registry, Alertmanager/Grafana assets, parity tests, mode-aware `job` labels, admission latency/readiness metrics, admission dashboard panels, admission/extender chart rules with shared recording rules, audit-log and backup runbook; local compose admission service, synthetic traffic, runtime smoke script and static tests; [live observability evidence](../../evidence/observability-live.md) records GitHub-hosted run 50001436649 (G-67 closed).
- Largest gap: Synthetic single-runner live smoke only; reference exporter is still a scenario source, not a production controller; no SLO/error-budget evidence; G-97 is closed with no broader secure-supply-chain certification.

**Upstream comparison — 2.5**

- Strongest evidence: Protocol and workload are recorded in `experiments/upstream-comparison/`; `manifest.schema.json` and tests pin manifest fields; the dependency-free validator/CLI reject unknown/invalid fields, pins, digest mismatches, and protocol deviations without a recorded deviation; the offline raw-log scorer with fixture/invalid-log tests computes the six protocol metrics while keeping the result table empty.
- Largest gap: Not run; no same-workload win claim.

**Release and distribution — 3.6**

- Strongest evidence: `VERSION` 0.0.7, chart, values, citation, and kustomize agree; v0.0.7 was published 2026-12-17 as a GitHub Release without a registry push (tag `v0.0.7`, main `658851c`, workflow run 50057284912), with binaries, chart, multi-arch/amd64 OCI archives, source/per-image SBOMs, manifest, checksums, and signatures; the planner-only partition image is excluded from the release image list/manifest checks; [registry readiness](../operations/registry-readiness.md) checklist prepared.
- Largest gap: No registry image or digest-pinned deployment; collector image not in the release path; registry/release actions beyond v0.0.7 remain owner-gated G-07.

**Documentation and maintenance — 8.1**

- Strongest evidence: Docs site, CI map, maintenance cadence, repository guards, monthly scorecard/register review, stale-surface sweep, ADR 0009 and RFC 0003 boundary records, and k3s smoke evidence linked from the evidence index.
- Largest gap: CI optional-context/ruleset decisions remain owner-gated; branch hygiene needs a pass.

**Completeness, listed separately — 7.2**

- Strongest evidence: Reference loop plus local k3s smoke, synthetic kind Eviction smoke, single-writer durable runtime config, local etcd fault evidence, and accepted ADR 0005 scope (G-98/G-99 closed); owner-gated real-world path remains incomplete.
- Largest gap: Real cluster, GPU/MIG/DRA enforcement, upstream comparison, registry release, shared audit sink, and HA remain open or owner-gated.

## 4. Claim ladder

### Mechanism claims

- **A declared fit is rejected when measured free memory minus the margin is below the request, or the sample is stale.** Evidence: [Reconcile gate](../../evidence/reconcile-gate.md), `pkg/reconcile` tests. Status: Proven in the reference core.
- **Every occupancy has a terminal state and reclaim returns capacity with it.** Evidence: [Idle reclaim](../../evidence/idle-reclaim.md), `pkg/lease` tests. Status: Proven in the reference core.
- **Cumulative accounting removes the instantaneous-share reset.** Evidence: [Governance ledger](../../evidence/governance-ledger.md). Status: Proven on the fixed 12-round trace.
- **The DRA driver registers, publishes ResourceSlices, injects CDI devices, and recovers prepared claims.** Evidence: [DRA conformance](../../evidence/dra-conformance.md). Status: Proven on single/two-node kind with synthetic devices.
- **The collector image can push a snapshot and drive the standard filter.** Evidence: [Collector push](../../evidence/collector-push.md). Status: Proven in the kind e2e.

### Contract claims

- **A score never overrides a hard constraint.** Status: **Fixed** in F-01 with a regression test.
- **Gang reservation always re-checks the gate and feasibility.** Status: **Fixed** via unconditional feasibility with a regression test.
- **The DRA pool generation is a single source of truth.** Evidence: `TestPublisherBumpsGenerationOnDeviceChange`, `TestPublisherPublishesAndBumpsGeneration`. Status: **Fixed** in F-03 with regression tests.
- **E2E scripts are isolated from the operator's kubeconfig.** Status: **Fixed for `run.sh`**; capacity, collector, and DRA already isolated.
- **DRA claim pods are passed through as unmanaged by the standard extender instead of admitted as non-GPU.** Evidence: `TestExtenderPodPassesThroughResourceClaims`. Status: **Fixed** in G-20 and extended by ADR 0010; no device selection by the extender.
- **Dashboards/rules only query metrics with a shipped publisher and the chart uses one job label.** Evidence: `test/dashboards/parity_test.go`, `hack/verify-chart.sh`. Status: **Fixed** in G-24.
- **The kube-scheduler adapter converts pods/nodes through a CardSource and drives Filter/Score/Reserve/PreBind/Unreserve/Bind.** Evidence: `plugins/kube-scheduler/plugin_test.go` (tagged CI). Status: Implemented in G-01; no real-cluster conformance or device enforcement.
- **Preemption rollback restores leases and capacity after partial eviction or bind failure.** Evidence: `pkg/preempt/transaction_test.go`, `pkg/preempt/eviction_test.go`. Status: Library-tested in G-14; local HTTP Eviction client/hook added with `httptest` tests and a synthetic single-node kind smoke (run `50430233947`), no kubeconfig loading or real-cluster conformance.
- **Quota-denied workloads never enter the device gate.** Evidence: `test/contract/quota_boundary_test.go`. Status: Boundary contract tested in G-08; no queue controller is implemented.
- **Same-host writers sharing one lease journal serialize; a stale `Save` cannot overwrite newer state.** Evidence: `TestStoreConcurrentAdmitSerializesAcrossStores`, `TestStoreSaveRejectsStaleRevision`, `TestWriterLockBlocksAcrossProcesses`. Status: Implemented in G-35; advisory-lock scope, not leader election or distributed fencing.
- **The single-writer journal-backed admission API persists admit/complete/abort/reclaim and exposes status/metrics.** Evidence: `pkg/admission` tests, `internal/cli/serve_test.go`, `test/e2e/local/run.sh`, `hack/verify-chart.sh`. Status: Implemented in G-37; single-writer only, no HA or device enforcement.
- **Admission callers authenticate as named tokens or the legacy shared token, are tenant-scoped, own their leases, and replay creates by `request_id`.** Evidence: `TestAdmissionCallerIdentityTenantAndOwnership`, `TestStoreCallerOwnershipOnTransitions`, `TestStoreAdmitWithOptionsReplaysRequestID`, `TestStoreConcurrentIdempotentAdmit`, `pkg/admission/client` tests, tagged adapter remote tests. Status: Implemented in G-43; single-writer only, no real-cluster conformance or device enforcement.
- **Admission decisions, lifecycle outcomes, reclaim, and compaction are durably append-only with strict startup validation.** Evidence: `TestAuditLogAppendReopenAndContinue`, `TestAuditLogRejectsCorruptLogs`, `TestHandlerAuditEvents`, `TestServerMaintainRecordsReclaimAndCompactAudit`, local `serve -audit-log` smoke. Status: Implemented in G-44; lease journal authoritative; cards remain telemetry-sourced and metrics process-local.
- **Kustomize admission deployment matches the single-writer Helm boundaries.** Evidence: `bash hack/verify-kustomize.sh`, CI `Kustomize render fixtures`, link checks. Status: Implemented in G-45; no HA, mandatory TLS, or production image claim.
- **Audit logs rotate with bounded retained segments and sequence continuity; backups verify hashes, journal metadata, and audit segments before restore.** Status: Implemented in G-46/G-47/G-59; size-based rotation with optional gzip compression, no encryption/upload, backup requires a quiesced writer, hashes are not signatures.
  - Evidence: `TestAuditLogRotatesAndPreservesSequence`, `TestAuditLogRotationRejectsCorruptBackup`, `TestCreateVerifyRestoreBackupRoundTrip`, `TestVerifyBackupDetectsTampering`, `TestAuditLogCompressedRotationPreservesSequence`, `TestAuditLogMixedPlainAndCompressedBackups`, local smoke backup/restore.
- **Lifecycle transitions replay the latest keyed retry without journal writes or clock regression; activation/terminal checks reject clocks behind activity.** Evidence: `TestTransitionRequestIDReplayCompleteAndReopen`, `TestTransitionReplayAcrossLifecycleAndClock`, `TestConcurrentDuplicateCompleteReplay`, `TestAdmissionTransitionRequestIDIdempotency`. Status: Implemented in G-49; most recent transition key only.
- **Helm and kustomize can deploy named-caller auth-config and TLS without falling back to the shared token/plain HTTP.** Evidence: `hack/verify-chart.sh` callers/TLS fixtures, `hack/verify-kustomize.sh` hardened overlay, `TestServeAdminTLS`, `TestTelemetryCollectPushCA`. Status: Implemented in G-48/G-50; defaults stay shared-token/HTTP unless configured, no mTLS or certificate hot-reload.
- **Admission `/status` is tenant-scoped, named callers cannot mutate unowned legacy leases, and snapshot freshness is re-checked at commit.** Evidence: `TestAdmissionStatusScopesLeasesToCallerTenants`, `TestAdmissionNamedCallerCannotMutateUnownedLease`, `TestAdmissionRechecksSnapshotFreshnessAtCommit`, `TestClientReportsOversizedResponse`. Status: Implemented in G-51; shared-token admin compatibility remains broad by design.
- **Both pod converters agree on sidecar/overhead aggregation, annotations cannot lower declared GPU requests, and the card stale gauge follows max-age.** Evidence: `TestFromKubePodSidecarOverheadAndAnnotationBounds`, `TestFromKubePodQuantityForms`, `TestExtenderPodSidecarAndOverheadMatchKubernetes`, `TestExtenderPodRejectsAnnotationsBelowRequested`, `TestFilterStaleGaugeUsesGateAge`. Status: Implemented in G-52; tagged adapter tests only, no real cluster or device enforcement.
- **Collector telemetry ingestion can use a separate token while config/audit remain admin-only; ServiceMonitor renders optional TLS CA configuration.** Evidence: `TestAdminIngestTokenCannotManageConfigOrAudit`, `hack/verify-chart.sh` ingest-token/ServiceMonitor fixtures. Status: Implemented in G-53; defaults remain single-token and plaintext unless configured.
- **Create `request_id` retries fail closed after terminal retention compaction via bounded persisted tombstones.** Evidence: `TestCompactTombstoneReplaysAsRequestCompacted`, `TestCompactTombstoneRetentionPrunesAfterWindow`, `TestTombstoneSurvivesSaveTakeoverAndBackupRestart`, `TestAdmissionCreateReplayAfterCompactionConflicts`. Status: Implemented in G-54; tombstones expire after the retention window, create routes only.
- **Readiness re-checks journal writability with a bounded lock wait and audit health; maintenance audit failures are counted; ordinary Store/HTTP operations are bounded by an operation timeout.** Status: Implemented in G-55/G-56; same-host lock bounds only, `Store` default waits indefinitely until configured, no HA/fencing.
  - Evidence: `TestCheckWritableWithinTimesOutWhenWriterLockHeld`, `TestAuditHealthTracksBrokenAndTransientErrors`, `TestServerReadinessChecksJournalAndAuditHealth`, `TestServerMaintenanceAuditFailureIncrementsMetric`, `TestStoreOperationTimeoutBoundsWriterLockWait`, `TestAdmissionOperationTimeoutReturnsServiceUnavailable`, `TestReclaimLoopSkipsBusyWriter`.
- **Adapter within-cycle Reserve retries reuse the pending lease; local-mode helpers complete and reclaim in-memory leases and reject remote mode.** Evidence: `TestLocalReserveIsIdempotentWithinCycle`, `TestLocalLeaseCompletionAndReclaim`, `TestLocalLeaseHelpersRejectRemoteAdmission`, `TestAdapterRemoteReserveIsIdempotentWithinCycle`. Status: Implemented in G-57; local helpers are in-memory only, no persistence, pod watcher, cluster conformance, or device enforcement.
- **Upstream comparison manifest validation rejects unknown fields, invalid pins, malformed operator/config fields, and workload digest mismatches.** Evidence: `TestValidateManifestAcceptsValidJSON`, `TestValidateManifestRejectsInvalidManifests`, `TestManifestSchemaMatchesStructFields`, `TestManifestSchemaHasRequiredRunFields`, `TestUpstreamResultTableStaysEmpty`. Status: Implemented in G-58; offline validator only, no cluster/upstream run or result claim.
- **Optional gzip audit rotation preserves sequence across plain/gzip migrations, backup/restore preserves `.gz` names, and corrupt/duplicate segments fail closed.** Evidence: `TestAuditLogCompressedRotationPreservesSequence`, `TestAuditLogCompressedRotationRejectsCorruptGzipAndDuplicateForms`, `TestAuditLogMixedPlainAndCompressedBackups`, `TestBackupRestorePreservesCompressedAuditSegments`. Status: Implemented in G-59; compression is not encryption, tamper-evidence, or upload.
- **Concurrent loopback admission HTTP lifecycle completes with zero errors, exact replay counts, released-only reopened journal, and valid rotated audit chain.** Evidence: `evidence/admission-load.md`, `TestAdmissionLoadInvariants`, `TestOptionsValidate`, `TestEvidenceDataPinned`. Status: Implemented in G-60; synthetic single-host loopback, no production soak, HA, GPU, or upstream claim.
- **Restore overlays pending/post-sample leases without double-counting snapshot-reflected active leases; zero idle disables reclaim; running Store rejects older revision; staged restore rolls back and fails closed on a marker.** Status: Implemented in G-61; single-writer filesystem staging, not multi-host atomicity.
  - Evidence: `TestRestoreFromJournalDoesNotDoubleCountSnapshotActiveLease`, `TestRestoreFromJournalAlwaysOverlaysPendingLeases`, `TestRestoreFromJournalZeroIdleDisablesReclaim`, `TestStoreRejectsOlderRevisionSameEpoch`, `TestOpenStoreRejectsIncompleteRestoreMarker`, `TestRestoreBackupRollsBackOnInstallFailure`.
- **Compressed audit rotation recovers identical plain/gzip crash pairs, rejects differing/corrupt pairs, and create replay checks operation kind/priority/deadline for new leases.** Status: Implemented in G-62; legacy journals keep historical replay comparison; compression is not encryption/tamper-evidence.
  - Evidence: `TestAuditLogRecoversCrashDuplicatePlainAndGzip`, `TestAuditLogRecoversCrashPlainBackupWithoutCompression`, `TestAuditLogRejectsDifferingDuplicateAuditForms`, `TestCreateReplayChecksOperationAndPodMetadata`, `TestAdmissionCreateReplayChecksOperationAndMetadata`.
- **Adapter remote Reserve retries reuse a bounded CycleState key, failed abort retains lease state, remote pending leases overlay Filter/Score, and quantities match the extender parser.** Status: Implemented in G-63; tagged adapter tests only, remote pending visibility is per adapter process, no cluster/device claim.
  - Evidence: `TestAdapterRemoteReserveRetriesTransportFailureWithSameKey`, `TestAdapterFailedAbortRetainsCycleStateAndRetries`, `TestAdapterRemotePendingLeaseOverlaysFilter`, `TestFromKubePodQuantityOverflowAndFractionRejected`.
- **DRA recovery preserves multi-device CDI specs, unprepare propagates state-removal failure before release, publisher retries create races; preempt/gang validate actual lease accounting and inventories.** Status: Implemented in G-64; synthetic DRA devices and injected preemption hooks only.
  - Evidence: `TestRecoverPreservesMultiDeviceCDISpec`, `TestUnprepareStateFailureKeepsAllocationAndRetries`, `TestClientSinkEnsureRetriesCreateRace`, `TestExecutePreemptionRejectsVictimAccountingMismatch`, `TestPlanPlacementsRejectsMalformedCardInventory`.
- **Helm chart renders shared recording rules in both modes, admin listener fails startup on bind/TLS errors and fixes audit actor, admission-load enforces rotation/conflict reason, upstream validator enforces protocol constants/deviation.** Status: Implemented in G-65; no live observability stack run or real upstream execution.
  - Evidence: `TestHelmPrometheusRuleIncludesRecordingRules`, `TestAdminUpdateIgnoresOperatorHeaderForAuditActor`, `TestRunRejectsBusyAdminListener`, `TestRunLoadEnforcesRotationCriterion`, `TestValidateManifestProtocolConstraintsAndDeviation`.
- **Kubernetes 1.35 dependencies, chart `kubeVersion`, digest-pinned kind/kube-scheduler/kubectl pins, and nested-module CI/release/CodeQL coverage stay aligned.** Evidence: `TestKubernetesVersionMatrix`; CI `plugin module`/`dra module`, `dra-e2e` single+two-node, `e2e` smoke, `release.yml` checks. Status: Implemented in G-66; kind fixtures passed in CI, live real-cluster conformance remains G-30.
- **Admission restart cutover preserves live leases across restart, completes concurrent lifecycle load with released reopened leases, and reopens a valid rotated audit chain.** Status: Implemented after G-60; synthetic single-host loopback with in-process restarts plus a separate local OS process kill/restart admission test (`TestAdmissionProcessRestart`); not power-loss filesystem consistency, soak, or HA.
  - Evidence: `TestAdmissionRestartInvariants`, `TestEvidenceDataPinned`, [restart cutover](../../evidence/admission-restart.md).
- **Strict activation uses one commit-time clock under the store writer lock for freshness/window/device revalidation; keyed replay skips clock resampling and checks; strict slice accounting stays opt-in.** Status: Implemented in ADR 0025; local deterministic lock-wait/temp-file tests, strict opt-in only.
  - Evidence: `TestActivateWithCheckAtUsesSingleCommitClock`, `TestActivateFreshnessRejectsStaleCommitClockAfterLockWait`, `TestActivateReplaySurvivesAdvancedClockWithoutResampling`, [contract-model-v6](../../evidence/contract-model-v6.md), [contract-refinement-v4](../../evidence/contract-refinement-v4.md).
- **Reset identity validates Pod/claim UIDs or allocation/lease annotations, rejects allocated claims, and preserves booking/lease until Pod disappearance; restart-v2 observes safety/restart from real snapshots with negative controls.** Status: Implemented in ADR 0025; fake/local clients and same-process snapshot observer only, not real kubelet/HA.
  - Evidence: `TestClaimRuntimeStopPodRefusesSameNameDifferentUID`, `TestClaimRuntimeStopPodFailsClosedWithoutIdentity`, `TestResetPreActivationHoldRecoversCrashBeforePodUIDPersisted`, `TestControllerAdmissionRestartV2Matrix`, `TestRestartV2SafetyObserverNegativeControls`.
- **Two-phase eviction local flow adapter exercises snapshot/evidence-gated release and late rebind only under explicit opt-in; default flow output is unchanged.** Evidence: `TestRunWithOptionsTwoPhaseEvictionOptIn`, `TestRunDeterministicClosure`, [two-phase-local-flow](../../evidence/two-phase-local-flow.md). Status: Implemented in ADR 0025; library/local flow adapter/CLI only, no deployed controller or real Eviction.
- **Cleanup deletes of Pods/claims carry the observed non-empty UID as `DeleteOptions.Preconditions.UID`; empty/mismatched UID fails closed and a same-name replacement survives; reset fault paths preserve the request/lease and recover.** Status: Implemented in ADR 0026 (O3.6); local fake clients/local loopback only, assumes API server/fake-client atomic UID-precondition enforcement.
  - Evidence: `TestClaimRuntimeStopPodDeleteUsesUIDPrecondition`, `TestPreallocateTargetCleanupDeletesOwnClaimWithUIDPrecondition`, `TestPreallocateTargetCleanupRefusesToDeleteReplacedClaim`, `TestControllerResetFaultMatrix`, [contract-model-v7](../../evidence/contract-model-v7.md), [controller-reset-faults](../../evidence/controller-reset-faults.md).
- **Upstream raw event CSV validates lifecycle ordering and computes the six protocol metrics offline.** Evidence: `TestScoreLogFixture`, `TestScoreLogRejectsInvalidLogs`, `TestScoreLogP95NearestRank`. Status: Offline scorer/fixture only; no upstream run or result claim.
- **Named callers cannot enumerate lease IDs or read duplicate-pod lease IDs; shared-token admin semantics are documented; standard catalog cache detects same-size same-mtime rewrites.** Evidence: `TestAdmissionNamedCallerDisclosureMinimized`, `TestSharedTokenIsAdminCompatibilityMode`, `TestStandardCatalogCacheInvalidatesSameSizeSameMtimeRewrite`. Status: Single-writer API and extender content cache; no RBAC/mTLS/HA claim.

### Effect claims

- **Dense light-edge traces show 8,690 declared-only failed starts → 0 gated.** Evidence: [Dense packing](../../evidence/dense-packing.md). Status: Conditional: synthetic trace.
- **The gate's zero-failure property is not a universal start-rate win.** Evidence: [Dense sensitivity](../../evidence/dense-sensitivity.md), [dense capacity](../../evidence/dense-capacity.md). Status: Conditioned and partly negative.
- **On the 3-load × 20-seed matrix the gate arms have 0 startup failures vs 2,570/15,454 declared failures in medium/tight; completion is equal; tight gate has more deadline misses (64.55-65.85 vs 21.35).** Evidence: [Comparison matrix](../../evidence/comparison-matrix.md). Status: Synthetic, policy-level; negative deadline cost kept visible.
- **At σ=64 MiB noise and margin 128 MiB the fixed gate has 0.021% false admits and 1.382% false rejects; stale samples are rejected.** Evidence: [Telemetry noise](../../evidence/telemetry-noise.md). Status: Decision-level synthetic noise.
- **At 10k cards / 1k tenants, the gate and scored decisions have p99 1.51-2.00 ms on the recorded Windows host and the gate starts 1,000/1,000 with zero failures at 1k and 10k cards.** Evidence: [Scale 10k](../../evidence/scale-10k.md). Status: Single-process probe; not a fleet or production budget.
- **The declared-versus-measured gap is `1088 + H` MiB on the measured card.** Evidence: [Real-gap anchor](../../evidence/real-gap-anchor.md), [re-measurement](../../evidence/real-gap-remeasurement.md). Status: Conditional: single-card platform.

### Product claim

- **The project is a production scheduler or beats an upstream scheduler.** Evidence: None. Status: Not claimed.

The negative results are first-class: the dense sensitivity `H1a` floor (24/27) was not met, the dense capacity `H2` and `H3` criteria were not met, the comparison matrix reports higher tight-load deadline misses for the gate arms than for declared (64.55-65.85 vs 21.35), and the ledger-wiring experiment did not support its fairness hypothesis.

The ledger-wiring detail: tight-load active-occupancy deviation 10.714 pp for the ledger vs 5.681 pp for FIFO; the retired endpoint metric was structurally insensitive at 0.839 pp. Those pages keep the same space as the positive results, and [negative-results.md](negative-results.md) indexes them.

## 5. Full-loop assessment

**Observe.**

- Code: `pkg/telemetry`, `pkg/exporter`, snapshot files.
- Evidence: Real-gap and small-pod anchors.
- Gap: No DCGM/Prometheus production adapter; declared view requires an allocator-supplied sensitive value.

**Reconcile.**

- Code: `pkg/reconcile` gate with margin and age; opt-in `Sequential` CUSUM/baseline gate.
- Evidence: [Reconcile gate](../../evidence/reconcile-gate.md), [telemetry noise](../../evidence/telemetry-noise.md).
- Gap: Noise experiment is synthetic decision-level; CUSUM gate is opt-in and not in the default service path.

**Feasibility.**

- Code: `pkg/feasibility` hard constraints.
- Evidence: Unit tests and exact-value scenario tests.
- Gap: Split/MIG/whole-card forms are not validated on real hardware.

**Score.**

- Code: `pkg/scoring` two-way interference and gap; opt-in `pkg/topology` + `pkg/scheduling` fragmentation/headroom policy.
- Evidence: [Interference placement](../../evidence/interference-placement.md).
- Gap: F-01 fixed; topology/fragmentation remains explicit opt-in with zero-weight legacy parity and is not default scoring.

**Execute.**

- Code: `pkg/execute`, `pkg/lease`, `pkg/gang`, `pkg/admission`.
- Evidence: Contract and state-machine tests; `pkg/admission` handler and `serve` loopback smoke.
- Gap: F-02 fixed; the single-writer `serve` API persists leases; local adapter Reserve is serialized and gang reservation is transactional; a local HTTP Eviction client adapter is `httptest`-tested with a synthetic single-node kind smoke (run `50430233947`); no real API Bind or real-cluster-validated Eviction, HA, or device enforcement.

**Reclaim.**

- Code: Lease terminal transitions, fixed-window `Executor.Reclaim`, opt-in `IdleCUSUM` with cleanup buffer (`pkg/execute/idle.go`), restart reclaim (`pkg/execute/restore.go`), the `Reclaimer` loop primitive (`pkg/execute/loop.go`), and the `recover`/`recover -watch` CLI with `execute.RecoveryService` and optional terminal retention.
- Evidence: [Idle reclaim](../../evidence/idle-reclaim.md), `pkg/execute/idle_test.go`, `pkg/execute/restore_test.go`, `pkg/execute/loop_test.go`, `pkg/execute/service_test.go`, `internal/cli/recover_test.go`.
- Gap: Fixed window remains the default; opt-in CUSUM has no real SM source or service wiring; `RestoreFromJournal`/`recover` are single-writer library/CLI paths and `recover -watch` is a foreground single-writer reclaim loop that serves no admissions and provides no leader election/fencing (G-13/G-27/G-36 closed).

**Evaluate.**

- Code: `pkg/evaluate`, evidence pages, demo pins.
- Evidence: `make demo`, `test/provenance`, [scale 10k](../../evidence/scale-10k.md), [comparison matrix](../../evidence/comparison-matrix.md).
- Gap: No upstream comparison; scale probe is single-process synthetic.

The loop is complete **inside the simulator and the kind fixtures**. The four discontinuities are: real telemetry, real API bind and cluster-validated eviction, real multi-node GPU behavior, and durable state.

## 6. What the evidence actually shows

- **Small deterministic demos.** Four startup failures become zero; sensitive isolation goes 0/8 → 8/8; idle reclaim returns 2 GiB; the ledger deviation falls 8.33 → 1.67 pp. Eventual placement is 8/8 in both paths: the gain is fewer failed starts, not more eventual placement.
- **Dense light-edge sweeps.** On 5,000 pods and 80 small cards, declared-only records 8,690 failed starts and the gate records zero. The sensitivity sweep shows the declared-only path is safe when capacity is loose (six 120-card cells with zero failures), so the dense headline is a capacity-surface point, not a constant.
- **Capacity shortfall.** At 10-30 cards the gate keeps zero startup failures, but it starts 94.4-100% of declared-only; the 95% floor holds in 12/27 cells. Margin 64 versus 256 leaves started counts identical. These are negative results against the pre-registered criteria, reported as such.
- **Real anchors.** The single-card re-measurement has 280 rows with a stable `1089 + H` MiB gap; the small-pod anchor measures 2,749 MiB for eight 256 MiB holds against 2,048 MiB declared. Both are single-platform observations, not fleet results.
- **DRA and collector.** The DRA driver passes single/two-node kind conformance with synthetic devices and recovers prepared claims after a restart. The collector image pushes a fixture snapshot through the admin endpoint and drives the standard filter's admit/reject path.
- **Telemetry noise.** At σ=64 MiB additive Gaussian noise and margin 128 MiB, the fixed gate has 22/106,398 false admits (0.021%) and 1,208/87,439 false rejects (1.382%); stale/flagged samples are never accepted; two passes are byte-identical. Margin-band accepts (18.59%) are the reported cost of the margin.
- **Comparison matrix.** Across 3 loads × 20 seeds × 4 arms, gate arms have zero startup failures while declared records 2,570 (medium) and 15,454 (tight); completion is identical; the tight load has a negative cost (gate arms average 64.55-65.85 deadline misses vs 21.35 declared). Packing weight differences are small and directionally mixed.
- **Scale 10k.** At 10,000 cards and 1,000 tenants, the full-scan gate/scored decisions measure p99 1.51-2.00 ms on the recorded Windows host (budgets 25/100 ms), the deterministic trace is byte-identical across two passes, and the gate starts 1,000/1,000 with zero failures at both 1k and 10k cards. The trace is ample-capacity and the probe single-process.
- **What the tests did not catch.** F-01 and F-02 were contract-level: the tests exercised the gate and the exported helper paths, not the scorer's memory contract or the ungated `Reserve` path. The assessment added the regression tests; a green suite before them was not a correctness proof for those paths. F-06/F-07/F-09 were source-audit findings closed by the recent contract and evidence changes with focused tests and render fixtures.
- **Local closure wave (2026-12-18).** Fixed local adapter concurrent-reserve oversubscription, made gang reservation transactional, and aligned `/readyz` with telemetry freshness. Added optional UUID/PCI identity plus strict node alias resolution, strict topology JSON loading and an opt-in fragmentation/headroom scoring policy (default zero weights unchanged).
- The wave also added console `/admin/overview` plus optional `If-Match`/409/audit changes/process-local messaging, Helm/kustomize parity, planner-only partition layout/repartition, opt-in preemption protections/minimum runtime, pure trust decision-flip, and offline shadow-policy diff.
- **Local closure follow-up (2026-12-18).** These are local fixture/library changes; ADR 0006 records them, and its residual G-102–G-105 were followed by ADR 0007: opt-in strict `Card.Form` policy, minimized full-visibility live lease hydration, and DRA canonical mapping/static ownership contract close G-102–G-104; runtime-config durability/roles remains G-105.
- ADR 0008 adds browser-tested console fixes/screenshots, optional static named admin roles, bilateral static ownership enforcement, per-process rate limiting, dense repeat artifacts/metadata sidecars, and a default-path opt-in guard; shared atomic occupancy, durable/cross-replica config, and real-cluster/GPU evidence remain open.
- **Local score-uplift wave (2026-12-18).** ADR 0009 records the sanitized single-node k3s real-GPU smoke (RTX 4060 Laptop, time-slicing 4, collector push, extender admit/reject, standalone admission lifecycle; Aliyun scheduler-mirror digest deviation).
- The same wave records the synthetic single-node kind Eviction smoke (later GitHub-hosted run `50430233947`, [evidence/eviction-kind.md](../../evidence/eviction-kind.md)), optional single-writer file-backed runtime config, optional admin/admission client-CA mTLS, per-node ingest scope, and local real-etcd proxy-partition/auth-ACL fault evidence with RFC 0003.
- **Scope decisions (2026-12-18).** ADR 0005 is accepted: G-98 stays library/opt-in and G-99 stays planner-only with the partition release image removed. G-100, G-101, and G-105 remain open; G-26 remains in-progress; G-04–G-07, G-16, and G-30 remain owner-gated. No real-cluster, GPU/MIG isolation, OOM, upstream, registry, HA, or security-certification claim is added.
- **Local closure and hardening waves (2026-12-19 to 2026-12-21).** [ADR 0011](../adr/0011-pre-live-correctness-and-single-node-validation.md) records the pre-live local closure and Tier A validation preparation; [ADR 0012](../adr/0012-end-to-end-closure.md) adds the end-to-end flow audit.
- [ADR 0013](../adr/0013-device-authority-ownership-and-dra-lease-contract.md)–[ADR 0016](../adr/0016-dra-exact-selector-preallocation-and-flow-v2.md) add exact device authority, the shared placement/reservation window kernel, the single-host reservation controller/outbox/SMTP loopback/panel, exact-selector claim preallocation, driver adoption/activation, and Flow v2.
- **Runtime controller wave (2026-12-19).** [ADR 0017](../adr/0017-allocation-identity-runtime-controller-and-occupancy.md) adds immutable allocation/claim/Pod UID binding, claim-at-hold/Pod-at-start runtime, and the optional Helm reservation-controller component.
- [ADR 0018](../adr/0018-lifecycle-recovery-deploy-hardening-and-provider-prep.md) adds crash adoption/committed-window replay, Pod-aware lifecycle and active cancel through Pod deletion plus unprepare wait, live-Pod terminal-lease fail-closed handling, managed Pod security context/`activeDeadlineSeconds`, user-created Pod claim binding, quarantine device blocking, writer-locked/fsynced JSON stores.
- ADR 0018 also adds chart inputs/TLS/readyz/node-get-RBAC/`allowedPodImages`/NetworkPolicy/conditional-alert hardening, configurable exact-selector attributes, and an offline provider-neutral `pkg/deviceprovider` contract/parser (not NVML, MIG creation, or NVIDIA DRA integration).
- **Synthetic kind evidence (2026-12-19).** Synthetic kind runs 50479995937 (final rerun 50481319134) and 50708508718 passed the reservation path with synthetic devices; these additions change no numeric score, do not claim real GPU/MIG, HA, external SMTP, registry, or security certification, and leave G-106 `in-progress` for framework-runtime/custom-scheduler conformance, real device-provider/NVIDIA DRA integration, and owner-gated real-environment evidence.

## 7. Plugins and Kubernetes

The standard extender is the most complete Kubernetes surface: `/extender/{filter,prioritize,preempt}`, a telemetry snapshot source, and a no-bind boundary. It is a node-level decision service; it does not choose or attach a device.

The framework adapter has converted pods, hook bodies, and tagged CI tests, but it has not been run against a real kube-scheduler cluster:

- `plugins/kube-scheduler/plugin.go` is behind `//go:build k8s`.
- It implements `Name`, `PreFilter`, `Filter`, `Score`, `ScoreExtensions`, `NormalizeScore`, `Reserve`, `PreBind`, `Unreserve`, and `Bind` over `pkg/plugin`, using `v1.Pod` conversion and an injected `CardSource`. `PreFilter` validates and caches the converted pod in `CycleState`; it does not prune nodes. `PreFilterExtensions` returns nil.
- `plugins/kube-scheduler/cardsource.go` adds `SnapshotCardSource` for one telemetry snapshot file or a `*.json` directory, refreshed per call through `pkg/telemetry.Load`; it rejects duplicate card IDs across files and leaves stale flags for `Filter`. This is file-backed telemetry, not a DCGM/Prometheus client or a Kubernetes informer.
- `Unreserve` and failed `Bind` release pending/active lease state directly, even when the card source is unavailable; bind failure also clears `CycleState`.
- `plugins/kube-scheduler/go.mod` pins `k8s.io/api` and `k8s.io/kube-scheduler` v0.35.12; `ci/plugin module` runs `go vet`, `go build`, and `go test` with `-tags k8s`. The tagged tests cover conversion, static/snapshot card sources, missing/stale sources, duplicate cards, DRA-claim pass-through and fractional rejection, PreFilter validation, the reserve/bind/unreserve lifecycle, pending overlays, rollback, and bind failure.
- `PreFilter` deliberately does not prune nodes and returns nil `PreFilterExtensions`; [prefilter-boundary.md](prefilter-boundary.md) records the decision (preserve per-node `Unschedulable` reasons, avoid duplicate incremental lifecycle state, keep one admission boundary) and `TestPreFilterDoesNotPruneOrRequireCardSource` pins it.
- Remaining work: real kube-scheduler cluster conformance and device enforcement (G-30), a live DCGM/Prometheus/informer source (G-16; `PreFilterExtensions` node pruning is a documented deferral, G-29 closed), and real-cluster Eviction conformance (the preempt path has a transactional executor over injected hooks plus a local HTTP `policy/v1` Eviction client adapter with `httptest` tests and a synthetic single-node kind smoke, run `50430233947`, not a real cluster client).
- [ADR 0007](../adr/0007-live-lease-form-and-dra-identity.md) closes the local G-103 visibility and G-102 mapping/static-ownership gaps with advisory hydration and a documented mutual-exclusion contract.
- [ADR 0008](../adr/0008-console-roles-ownership-rate-limit-and-evidence.md) adds bilateral static ownership enforcement, optional named admin roles, per-process admission rate limiting, and browser/evidence upkeep without creating a shared atomic occupancy authority; real-device validation and shared occupancy remain owner-gated/out of scope (G-05/G-30).

The DRA driver is a separate nested module and does not depend on the framework adapter. It has a real kubelet registration path, ResourceSlice publication, CDI generation, and a file-backed prepared-claim journal; its backend is still synthetic. F-03 is fixed: the allocator owns the pool generation, the publisher adopts or bumps it through `ReplacePool`, and a partial prepare rolls back its allocations, CDI spec, and state entries.

The extender's failure behavior is now explicit for the Kubernetes path: an inventory load error increments `inventory_load_errors_total` and logs while meta victims pass through unchanged; a DRA pod that uses `resourceClaims` or `resources.claims` is passed through as unmanaged instead of being admitted as non-GPU. That pass-through leaves placement to the DRA path; it is still not a device-selection path: DRA placement belongs to the DRA driver.

## 8. Failure, persistence, and HA

`pkg/lease` now has a JSON journal with atomic replacement, directory fsync on Unix, sequence continuity, corrupt-journal rejection, reload-before-admit conflict checks, an advisory same-host writer lock plus monotonic revision guard, persisted `Complete`/`Abort`/`Reclaim`/`Reserve`/`Activate`/`Unreserve`/`MarkActive` transitions, and a consistent `Snapshot` read ([persistence boundary](persistence-ha.md)).

A restarted process, a sequential standby, or concurrent writers sharing the journal on one lock-honoring filesystem cannot re-admit saved capacity or overwrite a newer revision. The remaining limits are explicit:

- **Journal contents.** The lease journal stores lease state, including optional create/transition `request_id`, `caller`, create kind/priority/deadline (G-62), latest-transition metadata, and bounded create-request tombstones after retention compaction. Cards still come from telemetry snapshots; per-request metrics remain process-local, while lease-state gauges derive from a journal snapshot.
- **Audit log.** The optional append-only audit log records decisions, create/transition replay, errors, lifecycle outcomes, reclaim, and compaction with strict per-line/segment sequence validation, size-based rotation (`-audit-max-bytes`/`-audit-backups`, Helm/kustomize defaults 100 MiB/5), and optional gzip rotation (`-audit-compress`, `.N.gz` with mixed plain/gzip reading, corrupt/duplicate rejection, and crash-safe duplicate healing).
- Audit log recovery and health: backup-segment recovery, partial-write repair/latch, and health tracking.
- **Audit failure semantics.** A failed append is logged/metricked without rolling back the committed lease, and broken or last-failed audit appends fail readiness (G-44, G-46, G-54, G-55, G-59).
- **Operation timeouts.** Ordinary Store and HTTP operations are bounded by `-operation-timeout` (default 5s in serve and chart/kustomize renderings; `ErrWriterBusy` maps to 503) and the reclaim loop retries transient busy passes instead of exiting (G-56); a bare `Store` defaults to indefinite waiting until configured.
- **Backup and restore.** `gpu-reconcile-scheduler backup create/verify/restore` provides an offline journal+audit backup with a SHA-256 manifest, journal epoch/revision and audit sequence cross-checks, automatic `.1..N` audit segment handling (plain or `.gz`), staged/fsynced `0600` restore with rollback, stale-segment cleanup, a `<journal>.restore-in-progress` marker that fails startup closed, and non-blocking writer-lock probes.
- **Backup limits.** It requires a stopped writer (the probe detects concurrent writes, not an idle process); manifest hashes verify backup contents and detect corruption, not adversarial tampering (G-47, G-59, G-61).
- **Single-writer file mode.** The file-backed journal remains single-writer with same-host advisory lock, revision guard, and ordered-handoff epoch guard; it is not leader election or distributed fencing.
- **etcd mode.** The owner selected etcd v3 transactions on 2026-12-17 (RFC 0001 D1–D6): `pkg/lease.SnapshotBackend` + `backends/etcd` implement election-session ownership, persistent fence terms, and CAS transactions, and `serve-etcd`/the adapter direct mode consume it locally with real-etcd/fake-backend tests.
- **etcd deployment state.** The Helm opt-in `admission.etcd` mode is render-tested only; direct adapter mode has fake-backend unit tests plus a separate local real-etcd integration module, and prefixes are bound to one authority mode (`serve`/`adapter`) with mixed use rejected.
- **etcd open items.** Shared audit sink, etcd backup/restore, TLS/ACL cluster validation, and the owner-cluster two-replica run remain open. G-26 stays in-progress because the owner reported no available cluster/GPU on 2026-12-17; [RFC 0001](../rfcs/0001-leader-election-fencing.md) is the decision/acceptance record.
- **Adapter lease behavior.** The adapter releases lease state on a failed bind/Unreserve; it can delegate Reserve/PreBind/Unreserve lease ownership to the admission service through `AdmissionClient` (G-43), and local mode adds within-cycle Reserve reuse plus `LocalLeases`/`CompleteLocalLease`/`ReclaimLocalLeases` in-memory helpers while remote mode rejects those local-only helpers with `ErrRemoteAdmissionLeases` (G-57).
- **Adapter remote behavior.** Remote reserves write a bounded attempt key into CycleState before the call for lost-response retry, failed abort retains the lease id for retry, this adapter overlays its own remote pending leases in Filter/Score, and quantities use the shared exact parser (G-63).
- **Adapter gaps.** A cluster-validated Bind/Eviction path is still not wired or tested; the local HTTP Eviction adapter is `httptest`-tested and exercised by a synthetic single-node kind smoke (run `50430233947`; [evidence/eviction-kind.md](../../evidence/eviction-kind.md)) without a cluster client or kubeconfig, and local helpers persist nothing and watch no pods.
- **`serve` API.** `gpu-reconcile-scheduler serve` exposes the single-writer admission API (`/admit`, `/reserve`, `/complete`, `/abort`, `/activate`, `/unreserve`, `/heartbeat`, `/status`, `/metrics`) over this journal.
- **`serve` resolution and auth.** It resolves cards from a trusted snapshot source, subtracts post-sample live leases atomically under the writer lock, applies gate/feasibility checks with commit-time freshness and re-checks snapshots/freshness under the lock, and authenticates named callers with optional tenant allow-lists and per-lease ownership (tenant-scoped `/status`; named callers cannot mutate unowned legacy leases; shared-token `default` is the compatibility admin path).
- **`serve` idempotency and runtime.** It replays creates and the latest keyed transition by `request_id` (with bounded create tombstones surviving compaction), rejects clocks behind `LastActiveMillis`, supports pending lifecycle and persisted heartbeats (`-idle-after=0` disables fixed-window reclaim), and writes the bounded optional audit log (optionally gzip-rotated).
- `serve` also re-checks readiness via a bounded writability probe and audit health, bounds ordinary operations with `-operation-timeout`, runs an initial reclaim/retention loop, and stops cleanly.
- **`serve` deployment.** Optional TLS/bearer auth is supported; Helm admission mode enforces a ReadWriteOnce PVC, Recreate rollout, auth or explicit opt-out, named-caller Secret wiring, path/keep validation, default audit log and 24h lease compaction, and mode-aware alerts; an admission kustomize base/dev overlay plus hardened named-caller/TLS overlay provides render-tested parity (G-37–G-65).
- **Admin and collector TLS.** Extender admin TLS (`-admin-tls-cert/-key`, Helm `admin.tls`), optional admin ingest-token separation, and collector private-CA push (`-push-ca`) are configurable while defaults remain plaintext/single-token (G-50, G-53).
- **`serve` limits.** The file-journal `serve` path remains single-writer: no HA or distributed fencing (the opt-in etcd mode has local election/fencing and real-etcd tests but no owner-cluster validation), and no device enforcement; the adapter is not validated on a real cluster. The recorded [concurrent admission load](../../evidence/admission-load.md) is a single-host loopback probe, not a soak or SLA.
- **Recovery CLI.** `execute.RestoreFromJournal` and the `recover` CLI rebuild occupancy, reclaim idle leases before serving, and save the post-reclaim state (G-13). `recover -watch` (backed by `execute.RecoveryService`) runs a foreground single-writer reclaim loop, saves after each reclaiming pass, and stops cleanly on interrupt (G-27); it serves no admissions.
- **Compaction and retention.** `Store.Compact` removes old terminal leases while preserving `next_seq` and epoch and advancing revision on rewrite (G-28); `RecoveryService.TerminalRetentionMillis` and `recover -watch -retention` optionally compact terminal leases older than the retention window on each pass (G-36, zero disables).

This is why the `production D+` score is not a documentation issue: the operational contract is durable for one writer, not highly available.

## 9. Security and supply chain

The threat model is explicit and honest: the pod spec is untrusted, the telemetry adapter may be stale or wrong, the extender can serve TLS and an optional bearer token but does not identify the caller, the library lease manager defaults to in-memory storage, and the shipped `serve`/`recover` paths use a single-writer file journal that stores no credentials; the audit log is an optional append-only file.

Required CI runs the sensitive guard; there is no gitleaks workflow in this repository (see `docs/security/scan-limitations.md`), and external Mimosa scanning is incomplete (`scanner_enobufs`). Distroless images are built; CodeQL, dependency review, and aggregate `codeql gate` are required contexts, while path-filtered e2e/DRA e2e remain optional.

The gaps are equally clear:

- A full external security scan has not completed (`scanner_enobufs` in this environment); the project must not claim a security certification.
- `run.sh` now isolates `KUBECONFIG` (F-04 fixed); capacity, collector, and DRA scripts already did. The admin listener and collector push default to plain HTTP; admin TLS (`-admin-tls-cert/-key`, Helm `admin.tls`) and collector `-push-ca` are now configurable, but TLS/mTLS are not default-on and certificates are not hot-reloaded.
- The DRA DaemonSet and e2e scheduler run non-root with `RuntimeDefault` seccomp and a read-only root filesystem; the DRA fixture still uses hostPath mounts, with a narrow root initContainer (CAP_CHOWN only) preparing the two node directories for the non-root driver. These remain deployment choices and demo-grade defaults, not a production security posture.
- No registry image is published, so there is no digest-pinned deployment. The v0.0.7 GitHub Release archives include SBOMs and signatures; they are not a registry deployment.
- The extender's bearer token is a shared secret, not caller identity; a trusted in-cluster network is assumed. The admission service adds named callers, tenant allow-lists, per-lease ownership, tenant-scoped `/status`, and per-lease transition checks through `-auth-config`, while the shared-token mode maps to caller `default` and is the compatibility admin path.
- The extender admin listener offers an optional ingest-only token split (`-admin-ingest-token`/Helm `admin.ingestTokenKey`) so a collector does not need config/audit access, and ServiceMonitor can configure TLS CA settings; defaults remain a single admin token and plaintext HTTP. Audit logs contain pod/card/caller identifiers and are files on the journal PVC, not tamper-evident records.

## 10. Upstream comparison

The comparison protocol and workload are recorded and are not run. The dependency-free manifest validator and offline CLI (`experiments/upstream-comparison/cmd/validate`) reject unknown/invalid fields, tag-only or malformed digests, invalid durations/timestamps, empty metric definitions, and workload digest mismatches while the result table stays empty.

The repository correctly refuses to claim a same-workload win over HAMi, Volcano, Kueue, or KAI. Until the protocol runs on the same hardware, workload, metric definitions, and run count, the only defensible statement is a mechanism difference from public materials, not a performance result.

## 11. Release and maintenance

`VERSION` 0.0.7, the chart, values, citation, and kustomize agree. v0.0.7 was published as a GitHub Release on 2026-12-17 (tag `v0.0.7`, main merge `658851c`, release workflow run 50057284912) without a registry push; the release carries binaries, checksums with a sigstore bundle, source/per-image SBOMs, signed OCI archives, and the Helm chart.

The deployment path is still incomplete: no registry push, no digest-pinned chart default, and the collector image is not in the release path. `main` points at the v0.0.7 release merge; post-release local etcd/Helm/adapter work landed on `dev`, and further releases require owner approval through the release flow rather than direct edits to `main` or the existing tag.

Maintenance is defined in [maintenance.md](../operations/maintenance.md): weekly dependency updates, evidence re-runs on behavior change, monthly stale-issue sweeps. This assessment adds a monthly scorecard refresh and a per-batch gap-register update.

The maintenance audit found additional process gaps. Most are closed: the nested DRA module and tagged plugin are in `ci gate`, Dependabot covers all nested modules, and `main`/`dev` require `ci gate`, `dependency review`, and aggregate `codeql gate` (G-11 live). Path-filtered e2e/DRA e2e and Scorecard remain optional, and branch/Dependabot hygiene remains a maintenance task recorded in the [gap register](../operations/gap-register.md) rather than silently accepted.

## 12. Gap register and parallel execution

The [gap register](../operations/gap-register.md) is the authoritative list; the [requirements traceability matrix](requirements-traceability.md) maps active goals and claims to code, tests, evidence, and the owner decisions summarized below. The execution model has four lanes:

| Lane | Scope | Gate |
|---|---|---|
| Evidence | Pre-registered scale, failure-injection, and ledger experiments | Self; pre-registration and two runs |
| Engineering | Correctness fixes, framework adapter, persistence/HA, reclaim restart, audit CLI, ledger wiring | Self; tests and CI |
| Maintenance | CI gate, coverage/race/fuzz, dependencies, docs freshness, security scan, kubeconfig isolation | Self; ruleset changes need owner |
| Real-world | Real cluster read-only telemetry, real GPU multi-node/DRA/MIG, upstream, registry/release | Owner approval, item by item |

Per batch: at most three open PRs, branches from `dev`, one measurement chain at a time, merge serially after `make verify` and `ci gate`, then update the register.

### Remaining boundaries and open items

The gap register is authoritative; this table makes the complete residual boundary visible in one place so closed rows cannot hide open work.

| Item | Status | Owner/gate | Where tracked |
|---|---|---|---|
| Real-cluster read-only validation | blocked | owner | G-04; `read-only-cluster-validation.md` |
| Real GPU/DRA/MIG conformance | blocked | owner | G-05; `real-gpu-dra-mig.md` |
| Same-workload upstream comparison | blocked | owner | G-06; empty result table |
| Registry image/digest-pinned release | blocked | owner | G-07; `registry-readiness.md` |
| Real DCGM/Prometheus telemetry and multi-node delivery | blocked | owner | G-16; `telemetry-adapter-plan.md` |
| Required CI contexts/ruleset and branch hygiene | done for required contexts; hygiene ongoing | self/owner | G-11 |
| Multi-replica leader election, distributed fencing, HA | in-progress | owner cluster unavailable; local self | G-26; [RFC 0001](../rfcs/0001-leader-election-fencing.md) |
| Real kube-scheduler cluster conformance and device enforcement | blocked | owner | G-30 |
| Live-stack dashboard/alert evidence | done | self/environment | G-67; [observability-live evidence](../../evidence/observability-live.md) |
| Split/multi-leg migration scope | done | owner scope decision (archive remains frozen) | G-31 |
| Selected archive research notes/figures migration | done | owner scope decision (no archive notes/figures migrated) | G-32 |
| External security scan completion/certification | owner-accepted limitation | owner/environment | G-33; G-10 records the limitation |
| Explicit opt-in mechanisms not in default service: CUSUM gate/idle, trust, weighted ServiceLedger, PreFilter node pruning, topology/fragmentation policy, Eviction client, partition layout planner, preemption protections, decision-flip helper, shadow diff | by design | documented boundary | assessment §5; ADR 0006; evidence pages |
| Open local residuals after ADR 0009: DRA/telemetry shared atomic occupancy (G-102 static contract bilateral), durable DRA/observability raw-log storage (G-101), real-cluster Eviction conformance (G-100), runtime-config durability/roles (G-105); G-98/G-99 closed by accepted ADR 0005 | self-gated / open gap rows | self | [gap register](../operations/gap-register.md) |
| Local-actionable residuals after ADR 0019/0020 (ADR 0021–0026 local work; remaining owner-cluster, framework, provider, hidden-slice boundaries) | tracked, not closed | self-gated | ADR 0021–0026; [gap register](../operations/gap-register.md) |

#### Boundary detail

- **G-11:** `ci gate`, `dependency review`, and aggregate `codeql gate` are live; path-filtered e2e/DRA e2e and Scorecard remain optional; branch/Dependabot hygiene remains a maintenance task.
- **G-26:** etcd v3 backend, `serve-etcd`, local real-etcd tests (including local TLS listener), Helm render-only `admission.etcd`, direct adapter fake-backend and local real-etcd integration tests, and prefix authority binding exist; owner-cluster two-replica validation, shared audit sink, etcd backup/restore, and owner-cluster TLS/ACL validation remain open; no HA claim; [RFC 0001](../rfcs/0001-leader-election-fencing.md).
- **G-67:** GitHub-hosted run 50001436649 on `dev` commit `d8cd064`: targets up, recording rules, admission traffic, Grafana provisioning, and Alertmanager test delivery. Synthetic single-runner smoke; no production/SLA claim.
- **G-31/G-32:** archive remains frozen; no archive numbers are promoted, and no archive notes/figures were migrated.
- **G-33:** done with owner sign-off on 2026-12-17 and local govulncheck/sensitive-guard results; no complete external scan or certification claim; G-10 records the limitation.
- **G-101 (durable raw logs):** DRA/observability raw-log storage; dense repeats/sidecars, k3s smoke, and a verified DRA 1.35 transcript excerpt were added; 14-day artifact retention is not durable storage.
- **G-100 (real-cluster Eviction):** synthetic single-node kind Eviction smoke run `50430233947` and optional mTLS/node-scoped ingest added; real-cluster Eviction conformance remains open.
- **G-105 (runtime-config durability/roles):** same-host locked/revision-checked file config, static roles, and admin-auth reload added; cross-replica consistency, rotation/SSO, full RBAC, and tamper-evident audit remain open.
- **G-102 (shared atomic occupancy):** DRA/telemetry static contract is now bilateral; shared atomic occupancy remains out of scope. G-98/G-99 closed by accepted ADR 0005 (opt-in scope and partition release-image removal).
- **ADR 0019–0026 local evidence:** ADR 0021 strict production integration is locally landed with tests and [lease-identity](../../evidence/lease-identity.md), [slice-accounting](../../evidence/slice-accounting.md), [strict-hard-end](../../evidence/strict-hard-end.md), [controller-progress](../../evidence/controller-progress.md), and [contract-model-v3](../../evidence/contract-model-v3.md).
- ADR 0022 added local G-26 Helm HA render/multi-process drills and offline provider-profile/CDI fixtures. ADR 0023–0026 added contract-model-v4–v7, the closure matrix, commit-clock activation, reset identity safety, delete UID preconditions (O3.6), the reset fault matrix, restart-v2 observation, and the opt-in two-phase local flow adapter.
- Remaining ADR-era items: owner-cluster etcd validation (G-26), framework-runtime/custom-scheduler conformance and real provider/NVIDIA DRA integration (G-106), and the explicit hidden-slice/unmeasured-provider boundary unless opt-in measured-slice fields are supplied.
- Related ADRs: [ADR 0021](../adr/0021-strict-enforcement-production-integration.md), [ADR 0022](../adr/0022-local-ha-provider-profile-and-experiment-closure.md), [ADR 0025](../adr/0025-closure-alignment-activation-clock-reset-identity-and-two-phase-flow.md), [ADR 0026](../adr/0026-delete-uid-preconditions-and-reset-fault-matrix.md); [gap register](../operations/gap-register.md).

### Recent changes closed (grouped)

#### Initial assessment and first closures

- Published the assessment and gap register; fixed F-01 (scoring memory contract) and F-02 (gang ungated reserve) with regression tests; isolated `run.sh` with its own `KUBECONFIG` (F-04).
- Implemented and tagged-tested the kube-scheduler adapter conversion and Filter/Score/Reserve/PreBind/Unreserve/Bind hooks over an injected CardSource (G-01); made the allocator the single owner of the DRA pool generation, added prepare rollback/unprepare ordering, and added the single-writer lease journal with restart/double-admit tests (G-02, G-19).
- Added the formal model, experiment methodology, opt-in CUSUM sequential gate and cross-channel trust check, performance optimizations, API policy, and telemetry-noise evidence. Closed F-05/F-06/F-07/F-09 and G-03/G-20/G-21/G-23/G-24 with extender/telemetry/Helm fixes, chart render fixtures, metric-parity test, comparison-matrix evidence, and scale-10k evidence.
- Closed G-01/G-08/G-09/G-10/G-12/G-13/G-14/G-25 with tagged adapter hooks, quota-boundary contract, ledger-wiring negative result, audit/restart/transactional preempt libraries, docs sweep, and scan-limitation record; prepared owner-gated protocols for G-04/G-05/G-06/G-07/G-16 and a CI-context decision packet for G-11.
- Added the cluster-free local loopback smoke check, adapter PreFilter validation/caching, the single-writer `recover` CLI, and corrected stale adapter/recovery prose across READMEs, FAQ, overview, roadmap, thesis alignment, and operations docs.
- Added `SnapshotCardSource` and adapter rollback hardening, the journal ordered-handoff epoch guard, explicit residual gap rows G-26–G-34, and the final stale-surface/CI/trust-doc sweep (#103–#105). Task book, opening report, and Chinese thesis received owner-approved minimal local edits with backups outside this repository.

#### Journal, recovery, and admission service

- G-28 (journal compaction preserving `next_seq` and epoch), the `execute.Reclaimer` Step/Run loop primitive, and G-34 (`ledger.ValidateTargets` helper/tests) closed (#106–#109); G-27 closed with `execute.RecoveryService` and `recover -watch` (foreground single-writer reclaim loop with journal persistence and clean interrupt shutdown); G-29 closed with the documented [PreFilter boundary](prefilter-boundary.md) plus tagged test (#111–#112).
- Compiled thesis PDFs were temporarily aligned locally to the 53-page midterm report and then restored to the prior concise artifact on owner request; no repository artifact changed.
- G-35 added the same-host advisory writer lock (Unix `flock`, Windows `LockFileEx`), monotonic journal `revision`, stale-save rejection, and concurrent/cross-process tests; draft [RFC 0001](../rfcs/0001-leader-election-fencing.md) records ownership versus fencing, the paused-leader failure model, linearizable-store options, and acceptance tests without an implementation or HA claim.
- Fixed direct `Journal.Save` to propagate existing-journal read/decode/version errors and leave corrupt or unknown-version files untouched instead of resetting metadata (#116).
- G-36 added optional terminal retention in `execute.RecoveryService` and `recover -watch -retention`; G-37 added the single-writer journal-backed admission `serve` with persisted Store lifecycle transitions, HTTP API, background reclaim/retention, graceful shutdown, Prometheus metrics, and optional Helm admission mode with a ReadWriteOnce PVC.
- G-38 added a trusted snapshot card source for `serve` (`-telemetry-snapshot`/`-telemetry-dir`; explicit unsafe `-allow-request-cards` opt-in), snapshot-refresh/duplicate validation, and atomic post-snapshot capacity checks under `Store.AdmitWithCheck`/`ReserveWithCheck`; G-39 added persisted pending lifecycle (`Reserve`/`Activate`/`Unreserve`), HTTP endpoints, persisted `/heartbeat` activity, clock-regression rejection, and `serve -idle-after=0`.
- G-40 added `Store.CheckWritable`, consistent `Store.Snapshot` status/metrics reads, `/readyz` failure semantics, reclaim-loop join/shutdown timeout, Unix directory fsync, clock/restore validation, and post-commit lock-release semantics; G-41 added Helm admission-mode `Recreate`, journal-path/PVC-mount validation, auth requirement or opt-out, PVC keep-on-uninstall, trusted snapshot flags, NOTES/install docs, and render fixtures.
- G-42 added admission request-latency/readiness metrics, mode-aware chart PrometheusRule (`AdmissionDown`/`AdmissionNotReady`/`AdmissionErrorRateHigh` vs extender rules), admission recording rules, and updated metrics/alerting/runbook docs.

#### Admission identity, audit, backup, and hardening

- G-43 added named bearer callers, tenant allow-lists, per-lease caller ownership, persisted `request_id` idempotent create/replay, a Go admission client, optional kube-scheduler adapter remote lease delegation, and RFC 0002.
- G-44 added an optional fsynced append-only audit log with strict sequence/format validation, decision/replay/reject/lifecycle/reclaim/compaction events, CLI/Helm wiring (audit log and 24h lease compaction defaults), and durability boundaries; G-45 added an admission-only kustomize base/dev overlay and render fixtures in CI.
- Added Operations dashboard admission panels and runbook sections for audit append failures and single-writer journal/audit backup/restore; G-46 added size-based audit rotation/backup retention, cross-segment sequence validation/recovery, partial-write repair/latch, stricter per-line JSON checks, CLI/Helm/kustomize defaults/fixtures, and local smoke rotation.
- G-47 added offline `backup create/verify/restore`, SHA-256 manifest and journal/audit metadata cross-checks, automatic audit segment discovery, atomic restore, overwrite protection, non-blocking writer-lock probes, and tests/local smoke; G-48 added Helm `admission.authConfigSecret` wiring/validation plus a hardened kustomize overlay for named callers, TLS mounts, HTTPS probes/annotations, and render fixtures.
- G-49 added persisted latest-transition `request_id` replay/conflict semantics, clock checks against `LastActiveMillis`, handler/client request-id helpers and `NewRequestID`, audit replay events, and RFC/CLI/persistence docs; G-50 added optional extender admin TLS flags/Helm values, collector private-CA push (`-push-ca`, `collector.pushCA`), HTTPS default collector URL with admin TLS, tests/fixtures/docs, with defaults remaining plaintext.
- G-51 added tenant-scoped `/status`, named-caller ownership of unowned legacy leases, commit-time snapshot/freshness re-checks under the writer lock, and explicit admission client oversize errors; G-52 added Kubernetes sidecar/overhead pod conversion in both converters, annotation lower bounds, integer quantity parity, and age-aware card stale gauges.
- G-53 added optional admin ingest-only tokens, Helm `admin.ingestTokenKey` and collector credential defaults, and ServiceMonitor `tlsConfig` with kubelet probe trust documentation.
- G-54 added bounded persisted create-request tombstones across retention compaction, save/takeover/backup restore, and 409 conflict mapping with old journals compatible; G-55 added bounded readiness writer-lock/writability probes, audit health/latch tracking, maintenance audit error metrics, and explicit `/healthz` liveness.
- G-56 added bounded ordinary Store/HTTP operation timeouts (`SetOperationTimeout`, `serve -operation-timeout`, 503 busy mapping), reclaim-loop busy retry, and Helm/kustomize rendering/tests.
- G-57 added adapter within-cycle Reserve idempotency for local and remote ownership plus local-only lease completion/reclaim helpers and remote-mode rejection tests; G-58 added a dependency-free strict upstream manifest validator/offline CLI, schema alignment, and drift/rejection tests while keeping the comparison result table empty.
- G-59 added optional gzip audit rotation (`-audit-compress`, Helm `admission.auditCompress`), mixed plain/gzip chain validation, corrupt/duplicate rejection, and backup/restore preservation of `.gz` segments.
- G-60 added a pre-registered concurrent admission loopback load harness, two recorded runs with pinned invariant/data tests, and an evidence page with explicit single-host synthetic boundaries; G-61 added snapshot-aware restore overlays, zero-idle disable semantics, running-Store revision rollback rejection, and staged restores with rollback, stale-segment cleanup, and an incomplete-restore marker.
- G-62 added crash-safe gzip rotation, identical plain/gzip crash recovery, and persisted create operation/priority/deadline replay checks with legacy journal compatibility; G-63 added bounded CycleState request keys for remote retries, failed-abort lease retention, remote pending overlay in Filter/Score, and shared exact integer quantity parsing.
- G-64 added DRA multi-device recovery, unprepare state ordering/error propagation, publisher create-race retry, preempt actual-lease accounting/feasibility checks, and gang inventory/placement validation.
- G-65 added Helm shared recording rules, synchronous admin bind/TLS startup and fixed admin audit actor, admission-load runner criteria, and upstream protocol/deviation validation; G-66 added a single Kubernetes 1.35 dependency/fixture matrix across both nested modules, chart, kind node/scheduler/kubectl pins, DRA GA APIs, nested-module release/Makefile/CodeQL coverage, and CI kind DRA/extender e2e passes.
- Added the local observability admission service, synthetic snapshot/traffic, Prometheus scrape target, runtime smoke script, and static/compose tests (G-67 later closed by the live-stack run); added the offline upstream raw-log scorer and fixture tests (comparison result table remains empty); added the pre-registered admission restart cutover harness (two in-process restarts per run, live-lease survival, released journal, valid audit chain) and evidence page, single-host loopback only.
- Minimized named-caller lease disclosure (same 403 for unknown/foreign leases, no lease ID in duplicate-pod conflicts), documented shared-token admin semantics, and switched the standard extender catalog cache to a snapshot content digest with a same-size same-mtime rewrite test.

#### Round 4–7 hardening and release

- G-68 non-overflowing memory-split validation and saturating accounting across telemetry/extender/admission/lease, strict extender admin/declared JSON, CLI telemetry push validation before output with redirects disabled; G-69 directory-authoritative preemption card validation, duplicate/negative victim checks, saturating restore accounting, and gang memory-split/incomplete-executor guards.
- G-70 durable strict DRA StateStore writes and entry updates, serialized prepare/unprepare/recover with nil guards, synced CDI writes, and deterministic full-device publisher/slice comparison.
- G-71 CardSource-aware readiness, strict backup directory verification, managed-artifact-only force cleanup, restore target/namespace/marker/lock collision checks; G-72 lost-response Unreserve replay/abort, secret/private directory exclusions in `.dockerignore`, Helm collector non-root/seccomp defaults with render guards, and refreshed G-67 finding cell.
- G-73 DRA allocator replay PodUID/generation validation and rejection of pool node relocation; G-74 strict trailing-JSON handling in config, caller files, and extender HTTP, plus MCP age-overflow and card-split/form validation.
- G-75 telemetry CSV validation, synced snapshot writes, extender overflow-safe card validation, clock-relative catalog staleness, and serialized newer-only admin telemetry ingestion; G-76 audit overflow/malformed-card checks, saturated directory release, gang pod-ID validation, nil-safe recorders, consistent preempt stale planning, recovery tombstone pruning, Takeover rollback, backup manifest bounds, and symlink/Windows path canonicalization.
- G-77 admission client redirect/URL/JSON strictness, write-timeout coverage, bounded identifiers/audit events, and caller-ownership-first create replay; G-78 adapter post-sample active lease overlay, remote active tracking/pruning, and Kubernetes sidecar peak conversion (open self-gated residuals G-79–G-81 remained tracked).
- G-79 Helm collector/snapshotPath rejection, extender Recreate rollout, cleaned admission path collision checks, YAML-parsed securityContext assertions, non-root/seccomp DRA DaemonSet and e2e scheduler contexts, and version-guard coverage for admission kustomize.
- G-80 fail-closed DRA Publisher/Recover validation of prepared-claim generations and device sets, rebuilding a kubelet-wiped ResourceSlice only at the common recorded generation, plus kind e2e reconstruction and device-set-refusal assertions; G-81 serialized executor/preemption transactions and `ErrCommitUncertain` post-rename journal fsync handling with capacity e2e timestamps strictly monotonic.
- G-82 cleaned/collision-checked admission paths in CLI and Helm plus placement-node consistency across lease, executor, restore, and plugin paths; G-83 crash-safe compressed audit rotation directory syncing, aligned segment discovery/cleanup, sparse-segment rejection, and gzip current-path rejection.
- G-84 admission create replay resolved before snapshot card loading and rejection of the reserved `default` caller name; G-85 executor/lease clock validation, IdleCUSUM lock ordering and stale-state cleanup, and preemption transaction accounting deferred until commit.
- G-86 overflow-safe trust arithmetic, invalid/duplicate lease rejection, and Store/Manager create validation matching restore invariants; G-87 replay config validation, hold clamping, per-tick active-occupancy fairness, undefined empty windows rendered n/a/blank, and regenerated dense/matrix/scale evidence data/pins.
- G-88 upstream workload path binding/canonical checks, CLI help exit-0/usage fixes, admission-restart race fix, telemetry-noise/measure validation, and removal of the ledger-wiring unused stale-window claim.
- G-89 positive sub-millisecond duration rejection and strict telemetry-snapshot/extender-inventory decoding; G-90 DRA prepared-claim allocator replay validation, narrow CAP_CHOWN hostPath prepare initContainer, multi-node workload toleration/assertions and per-pod injection logs, and collector free-snapshot/Service readiness assertions.
- G-91 DRA per-image release SBOM fail-closed verification, missing dra-e2e path filters, Helm authConfigMountPath collision/cleanup checks, corrected adapter/cache/release docs, and provenance experiment-command checks; G-92 dense CSV SHA-256 pins and exact admission-load/restart evidence value assertions.
- G-67 and G-93–G-96 closed with round-6 hardening: capacity/preempt/trust/commit-uncertain/Journal.Save/Recorder/model fixes (G-93), adapter transition request ids and strict partition input (G-94), experiment/evidence provenance corrections and rerun ledger-wiring metric (G-95).
- Round 6 also added CI gate skip/source guards, release tag/version/main checks, complete manifest/checksums/signatures, single-source image builds, release dry-run, Dependabot dev target, collector fail-fast, and the green observability-live run 50001436649 with [evidence](../../evidence/observability-live.md) (G-96).
- G-97 and G-33 closed on 2026-12-17: all 79 workflow action references pinned to verified SHAs; both nested modules moved to `golang.org/x/net` v0.64.0 (kube-scheduler also otel v1.47.0/cel-go v0.30.0) with unsuppressed govulncheck clean for root, plugin untagged/tagged, and DRA, and nested scans enabled in CI.
- All 28 scanned external images manifest-list digest pinned (nine resolved from run 50042273860), with `KNOWN_UNRESOLVED` empty; the `release` environment has the owner as required reviewer with admin bypass disabled; the owner accepted the Mimosa `scanner_enobufs` limitation with local scan results recorded in [scan-limitations](../security/scan-limitations.md). No security certification or broader secure-supply-chain claim.

Next: the complete residual list is the table above and the gap register.

- G-26 selected etcd v3 transactions; the transactional backend and `serve-etcd` are implemented and locally tested against real etcd (including proxy partition, concurrent takeover, auth/ACL, and a local TLS listener), and the Helm opt-in `admission.etcd` render mode (render fixtures only) plus the adapter direct etcd mode (`NewWithDirectConfig`) with fake-backend and local real-etcd integration tests are implemented.
- Owner-cluster two-replica validation, owner-cluster TLS/ACL validation, and shared audit durability remain open, and the owner reported on 2026-12-17 that no cluster/GPU is available.
- Broader multi-minute soak/failure-injection evidence beyond the loopback probes and real-cluster/GPU/upstream/registry/telemetry work remain owner-gated (G-04–G-07, G-16, G-30); G-31/G-32 are closed as owner scope decisions keeping the archive frozen.

## 13. Do not claim

### Production and real-environment claims

- Do not claim production-ready, production-scheduler, or "safe on a real cluster".
- Do not claim real-cluster or multi-node GPU gains.
- Do not claim a same-workload win over HAMi, Volcano, Kueue, or KAI.
- Do not claim a 10k-card p99 or production latency beyond the recorded single-process Windows evidence page; that probe is not an SLA or fleet measurement.
- Do not claim security certification while the full scan is incomplete.
- Do not claim a published, digest-pinned image or SBOM before the release is approved.

### Mechanism and adapter claims

- Do not claim the extender chooses or attaches a device; the DRA driver is the device path.
- Do not claim the framework adapter is validated on a real kube-scheduler cluster or enforces a device; the tagged tests prove conversion/lifecycle behavior with a CardSource, not cluster deployment or device identity.
- Do not claim the scorer or gang path is hard-constraint-safe beyond the covered regression tests, or that the adapter hooks are validated beyond their tagged tests. The adapter validates and caches pods in PreFilter, uses static/snapshot card sources, and implements Filter/Score/Reserve/PreBind/Bind, but it has no real kube-scheduler cluster conformance, no DCGM/Prometheus/informer source, no PreFilterExtensions, and no device enforcement.
- Do not claim transactional preemption is cluster-tested or that the synthetic single-node kind Eviction smoke/local HTTP Eviction adapter is a real-cluster conformance result, or that the quota-boundary contract is a queue controller/CRD/webhook.
- Do not claim pod conversion parity validates real cluster admission or device enforcement: the tagged tests prove conversion and hook behavior with CardSource fixtures only.
- Do not claim DRA/preempt/gang hardening enforces real devices or a cluster-tested Eviction API: the DRA devices are synthetic, the local Eviction adapter is `httptest`-tested with only a synthetic single-node kind smoke (run `50430233947`), preemption protections/minimum runtime are library opt-ins, and hooks remain injected (G-64; ADR 0006).
- Do not claim the offline raw-log scorer or manifest validator is an upstream comparison run or result: both are offline and the result table stays empty; the manifest validator only validates offline JSON pin fields and the workload digest while G-06 is blocked.
- Do not claim the Kubernetes 1.35 matrix or kind fixture passes are real-cluster conformance or device enforcement: the DRA backend remains synthetic and real kube-scheduler/GPU validation stays owner-gated (G-30).

### Persistence, audit, backup, and HA claims

- Do not claim `serve`, `recover`, `recover -watch`, `execute.RecoveryService`, or the journal guards provide multi-host leader election, distributed fencing, or high availability. `serve` is a single-writer admission API, `recover -watch` is a foreground reclaim loop, and the same-host advisory lock covers one shared journal only. Separate hosts still require one writer or an external election and linearizable storage.
- Do not claim `serve` attaches a device, enforces GPU isolation, or has been validated on a real cluster; the optional adapter `AdmissionClient` delegates lease lifecycle requests only and proves the HTTP contract, not device enforcement or kube-scheduler cluster conformance.
- Do not claim audit logs, cards, or metrics are automatically durable or tamper-evident: leases are durable in the journal; audit events are durable only when `-audit-log` is configured and appends succeed; bounded rotation retains only `auditBackups` segments and optional gzip compression is not encryption, tamper-evidence, or upload. Cards come from telemetry snapshots; per-request metrics are process-local and lease gauges are derived from the journal.
- Do not claim backup manifests are signatures or that backup/restore is safe with a live writer: hashes verify backup contents and detect corruption, the writer must be quiesced, staged restore rollback is best-effort on one filesystem, and an incomplete marker must be resolved manually (G-61).
- Backup verification rejects unexpected entries, force cleanup removes only managed backup artifacts, and restore rejects colliding target/marker/lock/audit-segment paths (G-71); none of this is a multi-host transaction.
- Do not claim bounded operation timeouts provide HA/fencing or that Store waits are bounded by default: `serve -operation-timeout` (default 5s in serve/Helm/kustomize) maps a same-host busy lock to 503 and bounds ordinary HTTP/Store calls, but a bare `Store` defaults to indefinite waiting and multi-host coordination remains absent (G-26).
- Do not claim restore staging is a cross-host/distributed transaction or that an in-progress marker self-heals: it is single-filesystem temp install/rollback with fail-closed marker detection (G-61).
- Do not claim lifecycle `request_id` replay covers arbitrary history: only the most recent keyed transition per lease is retained; older or superseded retries return normal conflicts/invalid transitions.
- Do not claim create-request tombstones are permanent: they cover create routes and are pruned after an additional retention window, after which an old `request_id` is no longer protected; transition replay remains latest-keyed per lease only.
- Do not claim legacy journal create retries validate new priority/deadline/create-kind fields or that rotation healing accepts differing duplicate segments: legacy leases keep historical replay comparison, and differing/corrupt plain/gzip pairs fail closed (G-62).
- Do not claim that the restart evidence is a power-loss filesystem-consistency, multi-minute soak, or HA test: the cutover run uses in-process HTTP server restarts over one local filesystem, and the separate `TestAdmissionProcessRestart` uses a local OS process kill/restart on one temporary journal; neither is power-loss or multi-host validation.
- Do not claim deletion UID preconditions or the reset fault matrix validate a real Kubernetes API server, kubelet, or cluster: `contract-model-v7` is a bounded synthetic fake-client contract that assumes atomic `DeleteOptions.Preconditions.UID` enforcement, and `controller-reset-faults` uses loopback HTTP, a local file journal, and a fake claim/Pod runtime; neither is production model checking, machine proof, or real-cluster/HA evidence (O3.6).
- Do not claim that the optional reservation-controller Helm component, lifecycle/crash-recovery hardening, or offline `pkg/deviceprovider` parser proves high availability, real GPU/MIG enforcement, external SMTP delivery, or production safety: the controller is single-host single-writer with render fixtures.
- Synthetic kind runs 50479995937 (final 50481319134) and 50708508718 cover only the reservation path, and the provider package is an offline provider-neutral contract/parser (not NVML, MIG creation, or NVIDIA DRA integration); G-106 remains `in-progress`.
- Do not claim two-phase eviction has a deployed controller or real-cluster Eviction conformance: the local flow adapter/CLI is opt-in library evidence and the kind smoke is synthetic single-node; external Eviction API/TOCTOU remains caller-owned (G-100/G-30).
- Do not claim that the DRA hostPath initContainer is a production privilege model: it is a narrow fixture-only root init step limited to CAP_CHOWN for the two kind host directories before the non-root driver starts; real-cluster DRA/GPU/MIG validation remains owner-gated (G-05, G-30).

### Security, access, and release claims

- Do not claim extender admin or collector TLS is on by default, mutually authenticated, or hot-reloaded: TLS and private-CA options are opt-in, default listeners remain plaintext, and certificates are read at startup.
- Do not claim `/status` tenant filtering, named-caller ownership, or the admin ingest-token split is a full RBAC/mTLS model: shared-token mode remains an admin compatibility path, tenant filtering uses the configured allow-list, and the collector ingest token is not per-node scoped.
- Do not claim the admission load evidence is a production soak, HA test, or latency SLO: it is a single-host synthetic loopback run with fixed 128 pods and immediate completion (G-60).
- Do not claim that compressed audit rotation is encryption, tamper-evidence, archival upload, or signature verification: it only compresses rotated segments and validates chain/backup hashes (G-59).
- Do not claim that Helm recording rules or static tests constitute a live observability stack run, or that fixed admin audit attribution provides per-user identity (G-65); G-67 is closed only by the synthetic single-runner [observability-live evidence](../../evidence/observability-live.md) (run 50001436649), not by static assets, and that run is not a production/SLA claim.
- Do not claim that the shared-token admission mode is per-tenant or least-privilege authorization: it is a documented admin compatibility/superuser path; named-caller transition/duplicate errors are minimized, but `/status` remains tenant-scoped rather than caller-scoped.
- Do not claim G-97 or round 6/7 closes every security or supply-chain gap: G-97 is closed by action/image pins, clean unsuppressed govulncheck scans, and the recorded release-environment reviewer, while G-33 is an owner-accepted limitation (not a complete external scan or security certification); the synthetic observability-live run is not production evidence and the registry/release path remains owner-gated G-07.

### Contract, closure, and evidence claims

- Do not claim that the third hardening round proves real-cluster, live-stack, or production safety: G-79–G-81 close local deployment-asset validation, synthetic DRA restart/generation-change refusal, executor transaction serialization, and journal post-rename durability signaling.
- The DRA e2e remains kind with synthetic devices, the later G-67 run is a synthetic single-runner smoke recorded in [observability-live.md](../../evidence/observability-live.md), and real-cluster/GPU/HA claims remain out of scope.
- Do not claim that local input-boundary, DRA-state, or adapter lost-response hardening proves real-cluster safety: tests cover local parser/store/controller fixtures, synthetic DRA devices, and tagged adapter fixtures only (G-68–G-70, G-72); no real cluster, device enforcement, or HA claim is added.
- Do not claim that adapter local lease helpers persist leases, watch pod completion, or enforce devices: `LocalLeases`/`CompleteLocalLease`/`ReclaimLocalLeases` update in-memory manager records only, remote mode rejects them with `ErrRemoteAdmissionLeases`, and real cluster conformance remains G-30.
- Do not claim that adapter remote pending overlays are cluster-wide or that tagged tests prove real-cluster behavior: they cover only this adapter process and tagged fixtures (G-63).
- Do not claim that rounds 4–5 hardening proves production safety: they add local input/lease/executor/trust/error-path guards, corrected synthetic simulation evidence, and kind DRA/collector/release/Helm fixture checks (G-82–G-92); real-cluster, GPU, HA, upstream, registry, and security-certification claims remain out of scope.
- Do not claim that an empty stale fairness window means 0.00pp deviation: it is undefined and rendered as `n/a`/blank; only the regenerated occupancy-based values in the evidence pages and CSVs are reported (G-87).
- Do not claim this repository is first to identify declared/measured accounting gaps or that its reconciliation idea has no prior art: adjacent published work is recorded in [related work](../comparisons/related-work.md) (verified: No Capacity Resurrection, Duration-Aware GPU-Time Accounting, AdmiRL, and adjacent queue/occupancy papers); the "Ghost Occupancy" citation remains unresolved and its reported numbers are not cited.
- Do not claim the formal contract is machine-checked or proves production code: [formal-contract.md](formal-contract.md) contains proof sketches, assumptions, and failure modes; the bounded executable model and production property tests are local deterministic checks, not a Coq/Lean/TLA+ proof or a proof over real kubelet/DRA state.
- Do not claim the cumulative/weighted fairness ledger is duration-aware or provides a demonstrated fairness improvement: it is opt-in and its wiring experiment remains a negative/mixed result; the deterministic fairness demo is not a duration-based or default-path result.

## Reproduce

```bash
make demo
go test ./...
bash hack/verify-layout.sh
bash hack/verify-naming.sh
bash hack/verify-sensitive.sh
bash hack/verify-links.sh
bash hack/verify-docs.sh
bash test/e2e/local/run.sh
go test ./internal/cli -run TestRecoverCommandReclaimsIdlePendingAndKeepsActive -v
go test ./pkg/lease -run 'TestStoreTakeoverFencesOldWriter|TestStoreConcurrentAdmitSerializesAcrossStores|TestStoreSaveRejectsStaleRevision|TestWriterLockBlocksAcrossProcesses|TestStoreCompleteAbortAndRevision|TestStoreReclaimPersistsExpiredLeases' -v
go test ./pkg/admission ./internal/cli
go test ./pkg/admission/client
go test ./pkg/lease -run 'TestStoreReserveActivateUnreserveAndHeartbeat|TestStoreCheckWritableAndSnapshotFencing|TestStoreAdmitWithOptionsReplaysRequestID|TestStoreCallerOwnershipOnTransitions|TestStoreConcurrentIdempotentAdmit' -v
go test ./pkg/admission -run 'TestAdmissionTrustedSnapshotAndSequentialCapacity|TestAdmissionConcurrentCapacityUsesAtomicCheck|TestRunCancelsCleanly|TestAdmissionCallerIdentityTenantAndOwnership|TestAdmissionRequestIDIdempotency|TestAuditLogAppendReopenAndContinue|TestHandlerAuditEvents|TestServerMaintainRecordsReclaimAndCompactAudit' -v
go test ./pkg/admission -run 'TestAuditLogRotatesAndPreservesSequence|TestAuditLogPrunesOldBackups|TestAuditLogRotationRecoversSequenceFromBackup|TestAuditLogRotationRejectsCorruptBackup|TestAuditLogConcurrentAppendDuringRotation|TestCreateVerifyRestoreBackupRoundTrip|TestVerifyBackupDetectsTampering|TestAdmissionTransitionRequestIDIdempotency' -v
go test ./pkg/lease -run 'TestTransitionRequestIDReplayCompleteAndReopen|TestTransitionReplayAcrossLifecycleAndClock|TestConcurrentDuplicateCompleteReplay|TestTryLockWriterDetectsBusyAndReleases' -v
go test ./pkg/lease -run 'TestCompactTombstoneReplaysAsRequestCompacted|TestCompactTombstoneRetentionPrunesAfterWindow|TestTombstoneSurvivesSaveTakeoverAndBackupRestart|TestOpenStoreRejectsInvalidTombstones|TestCheckWritableWithinTimesOutWhenWriterLockHeld|TestCheckWritableWithinTimesOutOnStoreMutex|TestCheckWritableWithinDetectsCorruptJournal|TestStoreOperationTimeoutBoundsWriterLockWait|TestStoreOperationTimeoutBoundsStoreMutexWait|TestStoreOperationTimeoutRejectsNegative' -v
go test ./pkg/admission -run 'TestAdmissionStatusScopesLeasesToCallerTenants|TestAdmissionNamedCallerCannotMutateUnownedLease|TestAdmissionRechecksSnapshotFreshnessAtCommit|TestAdmissionCreateReplayAfterCompactionConflicts|TestAuditHealthTracksBrokenAndTransientErrors|TestServerReadinessChecksJournalAndAuditHealth|TestServerReadinessTimesOutWhenWriterLockHeld|TestServerMaintenanceAuditFailureIncrementsMetric|TestAdmissionReadyEndpointReturns503WhenJournalCorrupt|TestAdmissionOperationTimeoutReturnsServiceUnavailable|TestServerRejectsNegativeOperationTimeout|TestReclaimLoopSkipsBusyWriter|TestAuditLogCompressedRotationPreservesSequence|TestAuditLogCompressedRotationRejectsCorruptGzipAndDuplicateForms|TestAuditLogMixedPlainAndCompressedBackups|TestBackupRestorePreservesCompressedAuditSegments' -v
go test ./experiments/upstream-comparison/... -v
go test ./pkg/execute -run 'TestRestoreFromJournalDoesNotDoubleCountSnapshotActiveLease|TestRestoreFromJournalAlwaysOverlaysPendingLeases|TestRestoreFromJournalZeroIdleDisablesReclaim' -v
go test ./pkg/lease -run 'TestStoreRejectsOlderRevisionSameEpoch|TestOpenStoreRejectsIncompleteRestoreMarker|TestCreateReplayChecksOperationAndPodMetadata|TestLegacyJournalReplayStillWorks|TestOpenStoreRejectsUnknownCreateKind' -v
go test ./pkg/admission -run 'TestEffectiveCardIncludesSameMillisecondAndPendingOverlays|TestRestoreBackupRejectsStaleAuditSegmentsUnlessForced|TestRestoreBackupRejectsExistingMarker|TestRestoreBackupRollsBackOnInstallFailure|TestAuditLogRecoversCrashDuplicatePlainAndGzip|TestAuditLogRecoversCrashPlainBackupWithoutCompression|TestAuditLogRejectsDifferingDuplicateAuditForms|TestAdmissionCreateReplayChecksOperationAndMetadata' -v
go test ./pkg/preempt -run 'TestExecutePreemptionRejectsVictimAccountingMismatch|TestExecutePreemptionRejectsPlanInsufficientForActualLeases' -v
go test ./pkg/gang -run 'TestPlanPlacementsRejectsMalformedCardInventory|TestReserveRejectsPlacementNodeMismatch' -v
go test ./pkg/extender -run 'TestAdminUpdateIgnoresOperatorHeaderForAuditActor|TestRunRejectsBusyAdminListener|TestRunRejectsMissingAdminTLSFiles' -v
go test ./experiments/upstream-comparison -run 'TestValidateManifestProtocolConstraintsAndDeviation|TestManifestSchemaMatchesStructFields' -v
go test ./experiments/admission-load -run 'TestCapacityConflictMessageRequiresMeasuredShortfall|TestRunLoadEnforcesRotationCriterion' -v
go test ./test/dashboards -run 'TestHelmPrometheusRuleIncludesRecordingRules' -v
go test ./experiments/admission-load -run 'TestAdmissionLoadInvariants|TestOptionsValidate|TestEvidenceDataPinned' -v
go test ./pkg/extender -run 'TestExtenderPodSidecarAndOverheadMatchKubernetes|TestExtenderPodRejectsAnnotationsBelowRequested|TestExtenderPodQuantityFormsMatchKubernetes|TestFilterStaleGaugeUsesGateAge|TestAdminIngestTokenCannotManageConfigOrAudit' -v
go test ./pkg/admission/client -run 'TestClientReportsOversizedResponse' -v
go test ./pkg/extender -run 'TestServeAdminTLS|TestRunRejectsAdminTLSFlagErrors' -v
go test ./internal/cli -run 'TestBackupCLIEndToEnd|TestBackupCLIUsageErrors|TestExtenderRejectsInvalidAdminTLSFlags|TestTelemetryCollectPushCA' -v
bash hack/verify-kustomize.sh
bash test/e2e/kind/run.sh
bash test/e2e/kind/capacity.sh
bash test/e2e/kind/collector.sh
bash test/e2e/dra/run.sh
bash test/e2e/dra/run-multi.sh
(cd plugins/dra-driver && go test ./...)
(cd plugins/kube-scheduler && go test -tags k8s ./...)
go test ./experiments/comparison-matrix ./experiments/scale-10k ./experiments/telemetry-noise ./experiments/ledger-wiring -run TestFrozenCriteria
go test ./test/contract ./experiments/upstream-comparison
go run ./experiments/admission-load -run 1 -out experiments/admission-load/data/admission-load-run1.csv
go test ./experiments/admission-restart -run 'TestAdmissionRestartInvariants|TestOptionsValidate|TestEvidenceDataPinned' -v
go test ./experiments/upstream-comparison -run 'TestScoreLogFixture|TestScoreLogRejectsInvalidLogs|TestScoreLogP95NearestRank' -v
go test ./pkg/admission -run 'TestAdmissionNamedCallerDisclosureMinimized|TestSharedTokenIsAdminCompatibilityMode' -v
go test ./pkg/extender -run 'TestStandardCatalogCacheInvalidatesSameSizeSameMtimeRewrite' -v
go test ./test/provenance -run 'TestKubernetesVersionMatrix|TestStatusClaimsAreConsistent' -v
go test -race -count=1 ./experiments/contract-model-v7
(cd plugins/kube-scheduler && go test -tags k8s -count=1 -run '^TestControllerResetFaultMatrix$' ./cmd/reservation-controller)
go test ./test/observability
go test ./test/dashboards
bash hack/verify-chart.sh
```

The e2e scripts need Docker and kind. The assessment itself introduces no numbers; every score points to the evidence or test named in its row. The F-01 to F-10 findings are source-level and become test-backed when the corresponding gap closes.
