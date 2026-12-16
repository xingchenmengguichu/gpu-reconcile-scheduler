# Assessment: December 2026

> Status: current assessment of the active repository ｜ last updated: 2026-12-16.
>
> Scope: `gpu-reconcile-scheduler` only. The archived research repository has its own assessment; its scores and numbers are not reused here. This page is a communication device, not a certification: every score cites the strongest evidence and the largest gap, and no new measurement is introduced.

## 0. Verdict

The accurate positioning is a **research-prototype scheduling kernel plus pure-Go contracts, an HTTP extender, and a fixture DRA driver**. It is not a production scheduler. The core loop is deterministic and evidence-backed; the production path is deliberately unfinished.

| Sharp question | Short answer | Limit |
|---|---|---|
| Is the core correct? | The gate, lease, and ledger paths behave as documented in their tests. Recent correctness fixes closed the scoring and gang contract gaps, the e2e kubeconfig isolation, and the DRA generation split; the DRA generation now has one owner and prepare rollback; the tagged kube-scheduler adapter implements PreFilter validation/caching and Filter/Score/Reserve/PreBind/Bind over a static or snapshot CardSource; the lease journal has an ordered-handoff epoch guard plus a same-host advisory writer lock and revision guard. | The framework adapter is not validated on a real kube-scheduler cluster and does not choose or attach a device; there is no multi-host leader election or distributed fencing for the lease journal. |
| Is it useful? | It turns "declared fit" into "measured fit before bind" and gives every occupancy a terminal state. The demos and dense sweeps show the mechanism, including its negative results. | There is no real-cluster effect size, no multi-node GPU run, and no same-workload upstream comparison. |
| Is it differentiated? | The combination of reconciliation-first admission and a terminal occupancy contract is the contribution. | It is integration and contract clarity, not a new algorithm; no upstream win is claimed. |

**Overall: research prototype B / production D+.** The B reflects mechanism clarity, evidence discipline, and a working core. The D+ reflects the still-missing multi-replica HA and leader election, real-world validation and real kube-scheduler cluster conformance, and the registry release path, even after the contract and adapter-hook gaps closed. The score is not a benchmark.

## 1. Method and limits

The assessment uses thirteen dimensions. A score summarizes the evidence page and its boundary, not a measurement. The strongest evidence is linked; the largest gap is named in the same row so a high score cannot be read without its limit.

What the previous archive assessment missed, and this one adds:

- **Active-repo re-verification.** The archive's numbers are not evidence for this repository; every claim here points to a page, test, or command in this repository.
- **Adversarial source audit.** The assessment re-read the code instead of trusting status pages; it found the contract gaps in §2.
- **Security and supply chain truth.** A threat model and CI checks exist, but a full external scan has not completed and no registry image, digest-pinned deployment, or deployed SBOM exists. The v0.0.6 release assets include SBOMs and signatures; they are not a registry deployment.
- **Release truth.** `VERSION` and the chart agree, and v0.0.6 is published with SBOMs and signatures. There is no registry image or digest-pinned deployment, and new releases are paused. A registry-deployment claim would be false.
- **Gap ownership and closure criteria.** The [gap register](../operations/gap-register.md) gives every gap an ID, a priority, a gate, and an acceptance test.
- **Maintenance cadence.** The assessment is refreshed monthly and the register every batch; a stale page is a defect.
- **Real-world and upstream status.** These are explicitly `blocked (owner)`, not silently omitted.

## 2. Findings from this assessment

These are the findings that the existing evidence pages and status tables did not surface. "Source" means verified by reading the current code; "test" means an existing or new test reproduces it. None is fixed by this page.

| ID | Finding | Evidence | Status | Severity |
|---|---|---|---|---|
| F-01 | `Scorer.Score` documents that a card which cannot hold the request scores 0, but it checks slices only; a card with insufficient declared or measured memory can receive a positive score | `pkg/scoring/scoring.go:32-41` | **Fixed**: memory checks and `TestScoreRejectsInsufficientMemory` (G-17) | P0 |
| F-02 | Gang `Reserve` checks basic memory/slices but runs the gate, stale/margin check, and feasibility checker only when `gate != nil`; the unsafe path can reserve a stale card | `pkg/gang/gang.go:172-203`; `ReserveWithGate` is the safe path | **Fixed**: feasibility runs unconditionally; `TestReserveRejectsStaleWithoutGate` (G-18) | P0 |
| F-03 | The DRA allocator pool generation was fixed at 1 while the publisher kept and bumped a different generation; `capacityOf` returned the allocator value. A device-set change could make a pinned claim carry a stale generation | `plugins/dra-driver/internal/driver/publisher.go`; `server.go` | **Fixed**: the allocator owns the generation; the publisher adopts the stored value or bumps through `ReplacePool`; prepare rollback and unprepare ordering have tests (G-19) | P0 |
| F-04 | `test/e2e/kind/run.sh` does not isolate `KUBECONFIG`, unlike the capacity, collector, and DRA scripts. A local run can act on the operator's current context | `test/e2e/kind/run.sh:57-78`; compare `capacity.sh` and `collector.sh` | **Fixed**: isolated `KUBECONFIG`; local e2e passed (G-22) | P0 |
| F-05 | The Helm deployment hardcodes `-margin-mib=512` and `-max-age=10s`, so a `-config` file cannot change those values; the chart also has no writable volume for admin telemetry ingestion | `deploy/helm/gpu-reconcile-scheduler/templates/deployment.yaml`; `hack/verify-chart.sh` | **Fixed**: hardcoded flags removed; admin telemetryDir mounts an emptyDir and passes `-telemetry-dir`; collector securityContext is a value; render fixtures run in CI (G-21) | P1 |
| F-06 | The standard extender swallows inventory load errors and passes meta-victims through; a source audit also flags a catalog-cache stale-overwrite race and DRA pods without `nvidia.com/gpu` being admitted as non-GPU | `pkg/extender/standard.go`; `pkg/extender/standard_test.go` | **Fixed**: inventory errors increment `inventory_load_errors_total` and log; catalog reload is serialized; pods with `resourceClaims`/`resources.claims` are rejected; concurrent-reload race test (G-20) | P1 |
| F-07 | The declared telemetry view has no `sensitive_used_mib` even though the collector page says it is supported; the CLI `-push-url` does not append the required `node` query, while the admin endpoint rejects a missing node | `pkg/telemetry/declared.go`; `internal/cli/telemetry.go`; `pkg/extender/admin.go` | **Fixed**: `sensitive_used_mib` is validated and round-trips; the CLI appends or matches `node` and rejects a mismatch (G-23) | P1 |
| F-08 | The required CI gate excludes the nested DRA module, e2e, CodeQL, dependency review, and Scorecard; Dependabot does not watch `plugins/dra-driver` | [CI](../operations/ci.md); `.github/workflows/ci.yml`; `.github/dependabot.yml` | Partially fixed: the tagged plugin and nested DRA module are in `ci gate` and Dependabot covers DRA; e2e/CodeQL/dependency review/Scorecard remain optional and ruleset changes need the owner | P0 |
| F-09 | Observability rules and dashboards query telemetry metrics that only the reference exporter publishes; the chart does not deploy that exporter, and the job label drifts between rules and the chart | `deploy/prometheus/rules.yaml`; `deploy/dashboards/operations.json`; Helm templates; `test/dashboards/parity_test.go` | **Fixed**: AST-backed parity test checks shipped/documentation/dashboard contract; the chart renders `job="extender"` rules in extender mode and `job="admission"` rules in admission mode with matching ServiceMonitor labels, asserted by render fixtures (G-24, G-42) | P1 |
| F-10 | Several default manifests are demo-grade: the admin listener is plain HTTP, the collector defaults to HTTP and lacks a GPU resource/runtime contract, and the DRA fixture runs as root with hostPath mounts | [Threat model](../security/threat-model.md); Helm collector template; `deploy/dra/daemonset.yaml` | Partially fixed: collector securityContext is a value; admin/collector default to HTTP without TLS and the DRA fixture remains a root fixture; documented, not production | P1 |

## 3. Scorecard

| Dimension | Score | Strongest evidence | Largest gap |
|---|---:|---|---|
| Mechanism correctness | 7.5 | `go test ./...`, contract tests, [reconcile gate](../../evidence/reconcile-gate.md), [DRA conformance](../../evidence/dra-conformance.md), tagged adapter lifecycle tests | F-01/F-02/F-03 fixed with regression tests; adapter hooks covered by tagged CI tests but no real-cluster run |
| Evidence discipline | 9.2 | 18 claim pages, `test/provenance`, pinned demo lines, pre-registered sweeps with frozen tests and negative results in [dense sensitivity](../../evidence/dense-sensitivity.md), [dense capacity](../../evidence/dense-capacity.md), [comparison matrix](../../evidence/comparison-matrix.md), [scale 10k](../../evidence/scale-10k.md), and [ledger-wiring](../../evidence/ledger-wiring.md); [negative-results.md](negative-results.md) indexes them | Some status surfaces can still drift; the register is living |
| Simulation fidelity | 6.5 | [Real-gap re-measurement](../../evidence/real-gap-remeasurement.md), [small-pod anchor](../../evidence/small-pod-anchor.md), [telemetry noise](../../evidence/telemetry-noise.md), kind DRA/collector | No real cluster or multi-node GPU; traces and noise are synthetic |
| Scale and performance | 7.5 | [Scale 10k](../../evidence/scale-10k.md): full 10k-card decision p99 1.51-2.00 ms on the recorded Windows host, trace grid 2.5 s, gate 1,000/1,000 at both cells; four microbenchmarks; [concurrent admission load](../../evidence/admission-load.md): 16 workers/128 pods, 0 errors, 128 released leases, p99 request latency 242-245 ms over 893-908 requests | Single-process synthetic probes; Windows clock resolution and host-dependent loopback latency; no multi-node/fleet, multi-minute soak, or production capacity evidence |
| Kubernetes integration | 6.0 | Standard extender, kind scheduler e2e, DRA single/two-node conformance, collector push e2e, tagged kube-scheduler adapter lifecycle tests | No real-cluster run; no device enforcement from the extender; DRA pods are rejected rather than resolved |
| Plugin completeness | 7.0 | `pkg/plugin` lifecycle core; tagged adapter implements PreFilter validation/caching, conversion, Filter/Score/Reserve/PreBind/Unreserve/Bind with static/snapshot `CardSource`, and tagged tests in CI | No DCGM/Prometheus/informer source (G-16) or real kube-scheduler cluster conformance/device enforcement (G-30); PreFilter node pruning deliberately deferred in [prefilter-boundary.md](prefilter-boundary.md) (G-29 closed decision) |
| Failure, persistence, HA | 6.0 | `pkg/lease` JSON journal with restart/double-admit tests, ordered-handoff epoch guard, same-host advisory writer lock and revision guard (G-35), persisted lifecycle transitions, atomic trusted-snapshot capacity checks, directory fsync, bounded ordinary operation timeouts plus bounded readiness writable probes, compaction with bounded create-request tombstones, audit health/latch tracking, and local adapter lifecycle helpers; `pkg/admission` + `serve` single-writer HTTP API with trusted snapshots, named callers/tenant allow-lists/per-lease ownership, tenant-scoped `/status`, commit-time freshness, create and transition `request_id` replay, pending lifecycle/heartbeat, reclaim/retention, bounded append-only audit log with optional gzip rotation, offline backup/rollback CLI with SHA-256 manifest, Go client and optional adapter lease delegation, Prometheus metrics, and Helm/kustomize ReadWriteOnce PVC + Recreate modes plus named-caller/TLS overlays (G-37–G-60); [persistence boundary](persistence-ha.md); `RestoreFromJournal`, `recover`, and `recover -watch`/`execute.RecoveryService` single-writer reclaim tests; [concurrent loopback load](../../evidence/admission-load.md) | No multi-host leader election or distributed fencing (G-26) and no HA deployment; cards remain telemetry-sourced and per-request metrics process-local; backup requires a quiesced writer and manifests are hashes, not signatures; operation timeouts bound same-host lock waits only; local adapter helpers are in-memory only |
| Security and supply chain | 5.5 | Threat model, TLS/bearer token, admission named callers with tenant allow-lists per-lease ownership, tenant-scoped `/status`, and commit-time freshness plus Helm/kustomize auth-config wiring, admission mode requiring auth or explicit unsafe opt-out, optional admin ingest-only token split, extender admin TLS and collector private-CA push with ServiceMonitor TLS config, distroless images, sensitive guard in required CI, optional CodeQL/dependency review, isolated e2e kubeconfigs; [scan limitations](../security/scan-limitations.md) records the incomplete external scan | Admin/collector and admission defaults remain plaintext/optional TLS; single-token admin default remains; no mTLS, per-node token scope, or cert hot-reload; full scan incomplete (G-33); no registry digest/deployed SBOM |
| Multi-tenancy and fairness | 6.5 | [Governance ledger](../../evidence/governance-ledger.md): 8.33 → 1.67 pp; [ledger-wiring](../../evidence/ledger-wiring.md) wires `ServiceLedger` into an experiment path and reports the negative endpoint-fairness result | No production service consumes the weighted ledger; quota/cohort composition is untested |
| Observability | 6.5 | Metrics contract, Prometheus registry, Alertmanager/Grafana assets, parity tests, mode-aware `job` labels, admission latency/readiness metrics, admission dashboard panels, admission and extender chart rules, audit-log and backup runbook | Reference exporter is still a scenario source, not a production controller; admission panels are static JSON without a live-stack evidence run; no SLO/error-budget evidence |
| Upstream comparison | 2.0 | Protocol and workload are recorded in `experiments/upstream-comparison/`; `manifest.schema.json` and tests pin manifest fields; the dependency-free validator and offline CLI reject unknown/invalid fields, unpinned digests, and workload digest mismatches while keeping the result table empty | Not run; no same-workload win claim |
| Release and distribution | 3.5 | `VERSION` 0.0.6, chart, values, citation, and kustomize agree; v0.0.6 assets include SBOMs and signatures; [registry readiness](../operations/registry-readiness.md) checklist prepared | No registry image or digest-pinned deployment; new releases paused; collector/DRA images not in the release path |
| Documentation and maintenance | 8.0 | Docs site, CI map, maintenance cadence, repository guards, monthly scorecard/register review, stale-surface sweep | CI optional-context/ruleset decisions remain owner-gated; branch hygiene needs a pass |

Completeness, listed separately: **7.0**. The reference loop is complete and evidenced; the production path is not.

## 4. Claim ladder

| Level | Claim | Evidence | Status |
|---|---|---|---|
| Mechanism | A declared fit is rejected when measured free memory minus the margin is below the request, or the sample is stale | [Reconcile gate](../../evidence/reconcile-gate.md), `pkg/reconcile` tests | Proven in the reference core |
| Mechanism | Every occupancy has a terminal state and reclaim returns capacity with it | [Idle reclaim](../../evidence/idle-reclaim.md), `pkg/lease` tests | Proven in the reference core |
| Mechanism | Cumulative accounting removes the instantaneous-share reset | [Governance ledger](../../evidence/governance-ledger.md) | Proven on the fixed 12-round trace |
| Mechanism | The DRA driver registers, publishes ResourceSlices, injects CDI devices, and recovers prepared claims | [DRA conformance](../../evidence/dra-conformance.md) | Proven on single/two-node kind with synthetic devices |
| Mechanism | The collector image can push a snapshot and drive the standard filter | [Collector push](../../evidence/collector-push.md) | Proven in the kind e2e |
| Contract | A score never overrides a hard constraint | — | **Fixed** in F-01; regression test |
| Contract | Gang reservation always re-checks the gate and feasibility | — | **Fixed** via unconditional feasibility; regression test |
| Contract | The DRA pool generation is a single source of truth | `TestPublisherBumpsGenerationOnDeviceChange`, `TestPublisherPublishesAndBumpsGeneration` | **Fixed** in F-03; regression tests |
| Contract | E2E scripts are isolated from the operator's kubeconfig | — | **Fixed for `run.sh`**; capacity, collector, and DRA already isolated |
| Contract | DRA claim pods are rejected by the standard extender instead of admitted as non-GPU | `TestExtenderPodRejectsResourceClaims` | **Fixed** in G-20; no device selection by the extender |
| Contract | Dashboards/rules only query metrics with a shipped publisher and the chart uses one job label | `test/dashboards/parity_test.go`, `hack/verify-chart.sh` | **Fixed** in G-24 |
| Contract | The kube-scheduler adapter converts pods/nodes through a CardSource and drives Filter/Score/Reserve/PreBind/Unreserve/Bind | `plugins/kube-scheduler/plugin_test.go` (tagged CI) | Implemented in G-01; no real-cluster conformance or device enforcement |
| Contract | Preemption rollback restores leases and capacity after partial eviction or bind failure | `pkg/preempt/transaction_test.go` | Library-tested in G-14; real Eviction API is an injected hook |
| Contract | Quota-denied workloads never enter the device gate | `test/contract/quota_boundary_test.go` | Boundary contract tested in G-08; no queue controller is implemented |
| Contract | Same-host writers sharing one lease journal serialize; a stale `Save` cannot overwrite newer state | `TestStoreConcurrentAdmitSerializesAcrossStores`, `TestStoreSaveRejectsStaleRevision`, `TestWriterLockBlocksAcrossProcesses` | Implemented in G-35; advisory-lock scope, not leader election or distributed fencing |
| Contract | The single-writer journal-backed admission API persists admit/complete/abort/reclaim and exposes status/metrics | `pkg/admission` tests, `internal/cli/serve_test.go`, `test/e2e/local/run.sh`, `hack/verify-chart.sh` | Implemented in G-37; single-writer only, no HA or device enforcement |
| Contract | Admission callers authenticate as named tokens or the legacy shared token, are tenant-scoped, own their leases, and replay creates by `request_id` | `TestAdmissionCallerIdentityTenantAndOwnership`, `TestStoreCallerOwnershipOnTransitions`, `TestStoreAdmitWithOptionsReplaysRequestID`, `TestStoreConcurrentIdempotentAdmit`, `pkg/admission/client` tests, tagged adapter remote tests | Implemented in G-43; single-writer only, no real-cluster conformance or device enforcement |
| Contract | Admission decisions, lifecycle outcomes, reclaim, and compaction are durably append-only with strict startup validation | `TestAuditLogAppendReopenAndContinue`, `TestAuditLogRejectsCorruptLogs`, `TestHandlerAuditEvents`, `TestServerMaintainRecordsReclaimAndCompactAudit`, local `serve -audit-log` smoke | Implemented in G-44; lease journal authoritative; cards remain telemetry-sourced and metrics process-local |
| Contract | Kustomize admission deployment matches the single-writer Helm boundaries | `bash hack/verify-kustomize.sh`, CI `Kustomize render fixtures`, link checks | Implemented in G-45; no HA, mandatory TLS, or production image claim |
| Contract | Audit logs rotate with bounded retained segments and sequence continuity; backups verify hashes, journal metadata, and audit segments before restore | `TestAuditLogRotatesAndPreservesSequence`, `TestAuditLogRotationRejectsCorruptBackup`, `TestCreateVerifyRestoreBackupRoundTrip`, `TestVerifyBackupDetectsTampering`, `TestAuditLogCompressedRotationPreservesSequence`, `TestAuditLogMixedPlainAndCompressedBackups`, local smoke backup/restore | Implemented in G-46/G-47/G-59; size-based rotation with optional gzip compression, no encryption/upload, backup requires a quiesced writer, hashes are not signatures |
| Contract | Lifecycle transitions replay the latest keyed retry without journal writes or clock regression; activation/terminal checks reject clocks behind activity | `TestTransitionRequestIDReplayCompleteAndReopen`, `TestTransitionReplayAcrossLifecycleAndClock`, `TestConcurrentDuplicateCompleteReplay`, `TestAdmissionTransitionRequestIDIdempotency` | Implemented in G-49; most recent transition key only |
| Contract | Helm and kustomize can deploy named-caller auth-config and TLS without falling back to the shared token/plain HTTP | `hack/verify-chart.sh` callers/TLS fixtures, `hack/verify-kustomize.sh` hardened overlay, `TestServeAdminTLS`, `TestTelemetryCollectPushCA` | Implemented in G-48/G-50; defaults stay shared-token/HTTP unless configured, no mTLS or certificate hot-reload |
| Contract | Admission `/status` is tenant-scoped, named callers cannot mutate unowned legacy leases, and snapshot freshness is re-checked at commit | `TestAdmissionStatusScopesLeasesToCallerTenants`, `TestAdmissionNamedCallerCannotMutateUnownedLease`, `TestAdmissionRechecksSnapshotFreshnessAtCommit`, `TestClientReportsOversizedResponse` | Implemented in G-51; shared-token admin compatibility remains broad by design |
| Contract | Both pod converters agree on sidecar/overhead aggregation, annotations cannot lower declared GPU requests, and the card stale gauge follows max-age | `TestFromKubePodSidecarOverheadAndAnnotationBounds`, `TestFromKubePodQuantityForms`, `TestExtenderPodSidecarAndOverheadMatchKubernetes`, `TestExtenderPodRejectsAnnotationsBelowRequested`, `TestFilterStaleGaugeUsesGateAge` | Implemented in G-52; tagged adapter tests only, no real cluster or device enforcement |
| Contract | Collector telemetry ingestion can use a separate token while config/audit remain admin-only; ServiceMonitor renders optional TLS CA configuration | `TestAdminIngestTokenCannotManageConfigOrAudit`, `hack/verify-chart.sh` ingest-token/ServiceMonitor fixtures | Implemented in G-53; defaults remain single-token and plaintext unless configured |
| Contract | Create `request_id` retries fail closed after terminal retention compaction via bounded persisted tombstones | `TestCompactTombstoneReplaysAsRequestCompacted`, `TestCompactTombstoneRetentionPrunesAfterWindow`, `TestTombstoneSurvivesSaveTakeoverAndBackupRestart`, `TestAdmissionCreateReplayAfterCompactionConflicts` | Implemented in G-54; tombstones expire after the retention window, create routes only |
| Contract | Readiness re-checks journal writability with a bounded lock wait and audit health; maintenance audit failures are counted; ordinary Store/HTTP operations are bounded by an operation timeout | `TestCheckWritableWithinTimesOutWhenWriterLockHeld`, `TestAuditHealthTracksBrokenAndTransientErrors`, `TestServerReadinessChecksJournalAndAuditHealth`, `TestServerMaintenanceAuditFailureIncrementsMetric`, `TestStoreOperationTimeoutBoundsWriterLockWait`, `TestAdmissionOperationTimeoutReturnsServiceUnavailable`, `TestReclaimLoopSkipsBusyWriter` | Implemented in G-55/G-56; same-host lock bounds only, `Store` default waits indefinitely until configured, no HA/fencing |
| Contract | Adapter within-cycle Reserve retries reuse the pending lease; local-mode helpers complete and reclaim in-memory leases and reject remote mode | `TestLocalReserveIsIdempotentWithinCycle`, `TestLocalLeaseCompletionAndReclaim`, `TestLocalLeaseHelpersRejectRemoteAdmission`, `TestAdapterRemoteReserveIsIdempotentWithinCycle` | Implemented in G-57; local helpers are in-memory only, no persistence, pod watcher, cluster conformance, or device enforcement |
| Contract | Upstream comparison manifest validation rejects unknown fields, invalid pins, malformed operator/config fields, and workload digest mismatches | `TestValidateManifestAcceptsValidJSON`, `TestValidateManifestRejectsInvalidManifests`, `TestManifestSchemaMatchesStructFields`, `TestManifestSchemaHasRequiredRunFields`, `TestUpstreamResultTableStaysEmpty` | Implemented in G-58; offline validator only, no cluster/upstream run or result claim |
| Contract | Optional gzip audit rotation preserves sequence across plain/gzip migrations, backup/restore preserves `.gz` names, and corrupt/duplicate segments fail closed | `TestAuditLogCompressedRotationPreservesSequence`, `TestAuditLogCompressedRotationRejectsCorruptGzipAndDuplicateForms`, `TestAuditLogMixedPlainAndCompressedBackups`, `TestBackupRestorePreservesCompressedAuditSegments` | Implemented in G-59; compression is not encryption, tamper-evidence, or upload |
| Contract | Concurrent loopback admission HTTP lifecycle completes with zero errors, exact replay counts, released-only reopened journal, and valid rotated audit chain | `evidence/admission-load.md`, `TestAdmissionLoadInvariants`, `TestOptionsValidate`, `TestEvidenceDataPinned` | Implemented in G-60; synthetic single-host loopback, no production soak, HA, GPU, or upstream claim |
| Effect | Dense light-edge traces show 8,690 declared-only failed starts → 0 gated | [Dense packing](../../evidence/dense-packing.md) | Conditional: synthetic trace |
| Effect | The gate's zero-failure property is not a universal start-rate win | [Dense sensitivity](../../evidence/dense-sensitivity.md), [dense capacity](../../evidence/dense-capacity.md) | Conditioned and partly negative |
| Effect | On the 3-load × 20-seed matrix the gate arms have 0 startup failures vs 2,570/15,454 declared failures in medium/tight; completion is equal; tight gate has more deadline misses (64.55-65.85 vs 21.35) | [Comparison matrix](../../evidence/comparison-matrix.md) | Synthetic, policy-level; negative deadline cost kept visible |
| Effect | At σ=64 MiB noise and margin 128 MiB the fixed gate has 0.021% false admits and 1.382% false rejects; stale samples are rejected | [Telemetry noise](../../evidence/telemetry-noise.md) | Decision-level synthetic noise |
| Effect | At 10k cards / 1k tenants, the gate and scored decisions have p99 1.51-2.00 ms on the recorded Windows host and the gate starts 1,000/1,000 with zero failures at 1k and 10k cards | [Scale 10k](../../evidence/scale-10k.md) | Single-process probe; not a fleet or production budget |
| Effect | The declared-versus-measured gap is `1088 + H` MiB on the measured card | [Real-gap anchor](../../evidence/real-gap-anchor.md), [re-measurement](../../evidence/real-gap-remeasurement.md) | Conditional: single-card platform |
| Product | The project is a production scheduler or beats an upstream scheduler | None | Not claimed |

The negative results are first-class: the dense sensitivity `H1a` floor (24/27) was not met, the dense capacity `H2` and `H3` criteria were not met, the comparison matrix reports higher tight-load deadline misses for the gate arms than for declared (64.55-65.85 vs 21.35), and the ledger-wiring experiment did not support its fairness hypothesis (identical 0.839 pp tight deviation). Those pages keep the same space as the positive results, and [negative-results.md](negative-results.md) indexes them.

## 5. Full-loop assessment

| Stage | Code | Evidence | Gap |
|---|---|---|---|
| Observe | `pkg/telemetry`, `pkg/exporter`, snapshot files | Real-gap and small-pod anchors | No DCGM/Prometheus production adapter; declared view requires an allocator-supplied sensitive value |
| Reconcile | `pkg/reconcile` gate with margin and age; opt-in `Sequential` CUSUM/baseline gate | [Reconcile gate](../../evidence/reconcile-gate.md), [telemetry noise](../../evidence/telemetry-noise.md) | Noise experiment is synthetic decision-level; CUSUM gate is opt-in and not in the default service path |
| Feasibility | `pkg/feasibility` hard constraints | Unit tests and exact-value scenario tests | Split/MIG/whole-card forms are not validated on real hardware |
| Score | `pkg/scoring` two-way interference and gap | [Interference placement](../../evidence/interference-placement.md) | F-01 fixed; no topology model |
| Execute | `pkg/execute`, `pkg/lease`, `pkg/gang`, `pkg/admission` | Contract and state-machine tests; `pkg/admission` handler and `serve` loopback smoke | F-02 fixed; the single-writer `serve` API persists leases; no real API Bind/Eviction, HA, or device enforcement |
| Reclaim | Lease terminal transitions, fixed-window `Executor.Reclaim`, opt-in `IdleCUSUM` with cleanup buffer (`pkg/execute/idle.go`), restart reclaim (`pkg/execute/restore.go`), the `Reclaimer` loop primitive (`pkg/execute/loop.go`), and the `recover`/`recover -watch` CLI with `execute.RecoveryService` and optional terminal retention | [Idle reclaim](../../evidence/idle-reclaim.md), `pkg/execute/idle_test.go`, `pkg/execute/restore_test.go`, `pkg/execute/loop_test.go`, `pkg/execute/service_test.go`, `internal/cli/recover_test.go` | Fixed window remains the default; opt-in CUSUM has no real SM source or service wiring; `RestoreFromJournal`/`recover` are single-writer library/CLI paths and `recover -watch` is a foreground single-writer reclaim loop that serves no admissions and provides no leader election/fencing (G-13/G-27/G-36 closed) |
| Evaluate | `pkg/evaluate`, evidence pages, demo pins | `make demo`, `test/provenance`, [scale 10k](../../evidence/scale-10k.md), [comparison matrix](../../evidence/comparison-matrix.md) | No upstream comparison; scale probe is single-process synthetic |

The loop is complete **inside the simulator and the kind fixtures**. The four discontinuities are: real telemetry, real API bind/eviction, real multi-node GPU behavior, and durable state.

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

## 7. Plugins and Kubernetes

The standard extender is the most complete Kubernetes surface: `/extender/{filter,prioritize,preempt}`, a telemetry snapshot source, and a no-bind boundary. It is a node-level decision service; it does not choose or attach a device.

The framework adapter has converted pods, hook bodies, and tagged CI tests, but it has not been run against a real kube-scheduler cluster:

- `plugins/kube-scheduler/plugin.go` is behind `//go:build k8s`.
- It implements `Name`, `PreFilter`, `Filter`, `Score`, `ScoreExtensions`, `NormalizeScore`, `Reserve`, `PreBind`, `Unreserve`, and `Bind` over `pkg/plugin`, using `v1.Pod` conversion and an injected `CardSource`. `PreFilter` validates and caches the converted pod in `CycleState`; it does not prune nodes. `PreFilterExtensions` returns nil.
- `plugins/kube-scheduler/cardsource.go` adds `SnapshotCardSource` for one telemetry snapshot file or a `*.json` directory, refreshed per call through `pkg/telemetry.Load`; it rejects duplicate card IDs across files and leaves stale flags for `Filter`. This is file-backed telemetry, not a DCGM/Prometheus client or a Kubernetes informer.
- `Unreserve` and failed `Bind` release pending/active lease state directly, even when the card source is unavailable; bind failure also clears `CycleState`.
- `plugins/kube-scheduler/go.mod` pins `k8s.io/api` and `k8s.io/kube-scheduler` v0.35.12; `ci/plugin module` runs `go vet`, `go build`, and `go test` with `-tags k8s`. The tagged tests cover conversion, static/snapshot card sources, missing/stale sources, duplicate cards, DRA and fractional rejection, PreFilter validation, the reserve/bind/unreserve lifecycle, pending overlays, rollback, and bind failure.
- `PreFilter` deliberately does not prune nodes and returns nil `PreFilterExtensions`; [prefilter-boundary.md](prefilter-boundary.md) records the decision (preserve per-node `Unschedulable` reasons, avoid duplicate incremental lifecycle state, keep one admission boundary) and `TestPreFilterDoesNotPruneOrRequireCardSource` pins it.
- Remaining work: real kube-scheduler cluster conformance and device enforcement (G-30), a live DCGM/Prometheus/informer source (G-16; `PreFilterExtensions` node pruning is a documented deferral, G-29 closed), and a real Kubernetes Eviction API adapter (the preempt path has a transactional executor over injected eviction hooks, not a cluster client).

The DRA driver is a separate nested module and does not depend on the framework adapter. It has a real kubelet registration path, ResourceSlice publication, CDI generation, and a file-backed prepared-claim journal; its backend is still synthetic. F-03 is fixed: the allocator owns the pool generation, the publisher adopts or bumps it through `ReplacePool`, and a partial prepare rolls back its allocations, CDI spec, and state entries.

The extender's failure behavior is now explicit for the Kubernetes path: an inventory load error increments `inventory_load_errors_total` and logs while meta victims pass through unchanged; a DRA pod that uses `resourceClaims` or `resources.claims` is rejected with HTTP 400 instead of being admitted as non-GPU. That rejection is fail-closed for the extender, but it is still not a device-selection path: DRA placement belongs to the DRA driver.

## 8. Failure, persistence, and HA

`pkg/lease` now has a JSON journal with atomic replacement, directory fsync on Unix, sequence continuity, corrupt-journal rejection, reload-before-admit conflict checks, an advisory same-host writer lock plus monotonic revision guard, persisted `Complete`/`Abort`/`Reclaim`/`Reserve`/`Activate`/`Unreserve`/`MarkActive` transitions, and a consistent `Snapshot` read ([persistence boundary](persistence-ha.md)). A restarted process, a sequential standby, or concurrent writers sharing the journal on one lock-honoring filesystem cannot re-admit saved capacity or overwrite a newer revision. The remaining limits are explicit:

- The lease journal stores lease state, including optional create/transition `request_id`, `caller`, latest-transition metadata, and bounded create-request tombstones after retention compaction. Cards still come from telemetry snapshots; per-request metrics remain process-local, while lease-state gauges derive from a journal snapshot. The optional append-only audit log records decisions, create/transition replay, errors, lifecycle outcomes, reclaim, and compaction with strict per-line/segment sequence validation, size-based rotation (`-audit-max-bytes`/`-audit-backups`, Helm/kustomize defaults 100 MiB/5), optional gzip rotation (`-audit-compress`, `.N.gz` with mixed plain/gzip reading and corrupt/duplicate rejection), backup-segment recovery, partial-write repair/latch, and health tracking; a failed append is logged/metricked without rolling back the committed lease, and broken or last-failed audit appends fail readiness (G-44, G-46, G-54, G-55, G-59). Ordinary Store and HTTP operations are bounded by `-operation-timeout` (default 5s in serve and chart/kustomize renderings; `ErrWriterBusy` maps to 503) and the reclaim loop retries transient busy passes instead of exiting (G-56); a bare `Store` defaults to indefinite waiting until configured.
- `gpu-reconcile-scheduler backup create/verify/restore` provides an offline journal+audit backup with a SHA-256 manifest, journal epoch/revision and audit sequence cross-checks, automatic `.1..N` audit segment handling (plain or `.gz`), atomic `0600` restore, and non-blocking writer-lock probes. It requires a stopped writer (the probe detects concurrent writes, not an idle process); manifest hashes detect corruption/partial restore, not adversarial tampering (G-47, G-59).
- There is no multi-host leader election or distributed fencing (G-26); two writers on separate hosts can still overcommit. `Store.Takeover` records an epoch and a stale store returns `ErrFenced`; `Save` returns `ErrStaleRevision` when disk state advanced. The advisory lock covers one host or a lock-honoring shared filesystem, not a multi-replica deployment; the epoch guard is not a leader elector or distributed fencing token. The owner must select the deployment target and linearizable storage primitive; [RFC 0001](../rfcs/0001-leader-election-fencing.md) is the draft acceptance plan and is not implemented.
- The adapter releases lease state on a failed bind/Unreserve; it can delegate Reserve/PreBind/Unreserve lease ownership to the admission service through `AdmissionClient` (G-43), and local mode adds within-cycle Reserve reuse plus `LocalLeases`/`CompleteLocalLease`/`ReclaimLocalLeases` in-memory helpers while remote mode rejects those local-only helpers with `ErrRemoteAdmissionLeases` (G-57). A real Kubernetes bind/eviction API path is still not wired or cluster-tested, and local helpers persist nothing and watch no pods.
- `gpu-reconcile-scheduler serve` exposes the single-writer admission API (`/admit`, `/reserve`, `/complete`, `/abort`, `/activate`, `/unreserve`, `/heartbeat`, `/status`, `/metrics`) over this journal. It resolves cards from a trusted snapshot source, subtracts post-sample live leases atomically under the writer lock, applies gate/feasibility checks with commit-time freshness and re-checks snapshots/freshness under the lock, authenticates named callers with optional tenant allow-lists and per-lease ownership (tenant-scoped `/status`; named callers cannot mutate unowned legacy leases; shared-token `default` is the compatibility admin path), replays creates and the latest keyed transition by `request_id` (with bounded create tombstones surviving compaction), rejects clocks behind `LastActiveMillis`, supports pending lifecycle and persisted heartbeats (`-idle-after=0` disables fixed-window reclaim), writes the bounded optional audit log (optionally gzip-rotated), re-checks readiness via a bounded writability probe and audit health, bounds ordinary operations with `-operation-timeout`, runs an initial reclaim/retention loop, and stops cleanly. Optional TLS/bearer auth is supported; Helm admission mode enforces a ReadWriteOnce PVC, Recreate rollout, auth or explicit opt-out, named-caller Secret wiring, path/keep validation, default audit log and 24h lease compaction, and mode-aware alerts; an admission kustomize base/dev overlay plus hardened named-caller/TLS overlay provides render-tested parity (G-37–G-60). Extender admin TLS (`-admin-tls-cert/-key`, Helm `admin.tls`), optional admin ingest-token separation, and collector private-CA push (`-push-ca`) are configurable while defaults remain plaintext/single-token (G-50, G-53). It remains single-writer: no HA, leader election, distributed fencing, or device enforcement, and the adapter is not validated on a real cluster. The recorded [concurrent admission load](../../evidence/admission-load.md) is a single-host loopback probe, not a soak or SLA.
- `execute.RestoreFromJournal` and the `recover` CLI rebuild occupancy, reclaim idle leases before serving, and save the post-reclaim state (G-13). `recover -watch` (backed by `execute.RecoveryService`) runs a foreground single-writer reclaim loop, saves after each reclaiming pass, and stops cleanly on interrupt (G-27); it serves no admissions. `Store.Compact` removes old terminal leases while preserving `next_seq` and epoch and advancing revision on rewrite (G-28); `RecoveryService.TerminalRetentionMillis` and `recover -watch -retention` optionally compact terminal leases older than the retention window on each pass (G-36, zero disables).

This is why the `production D+` score is not a documentation issue: the operational contract is durable for one writer, not highly available.

## 9. Security and supply chain

The threat model is explicit and honest: the pod spec is untrusted, the telemetry adapter may be stale or wrong, the extender can serve TLS and an optional bearer token but does not identify the caller, and the default lease store is in memory (the journal is opt-in, single-writer, and stores no credentials). Required CI runs the sensitive guard and distroless images are built; CodeQL and dependency review run as separate optional workflows, and no gitleaks workflow exists.

The gaps are equally clear:

- A full external security scan has not completed (`scanner_enobufs` in this environment); the project must not claim a security certification.
- `run.sh` now isolates `KUBECONFIG` (F-04 fixed); capacity, collector, and DRA scripts already did. The admin listener and collector push default to plain HTTP; admin TLS (`-admin-tls-cert/-key`, Helm `admin.tls`) and collector `-push-ca` are now configurable, but TLS/mTLS are not default-on and certificates are not hot-reloaded. The DRA fixture runs as root with hostPath mounts. These remain deployment choices and demo-grade defaults, not a production security posture.
- No registry image is published, so there is no digest-pinned deployment. The v0.0.6 release archives include SBOMs and signatures; they are not a registry deployment.
- The extender's bearer token is a shared secret, not caller identity; a trusted in-cluster network is assumed. The admission service adds named callers, tenant allow-lists, per-lease ownership, tenant-scoped `/status`, and per-lease transition checks through `-auth-config`, while the shared-token mode maps to caller `default` and is the compatibility admin path. The extender admin listener offers an optional ingest-only token split (`-admin-ingest-token`/Helm `admin.ingestTokenKey`) so a collector does not need config/audit access, and ServiceMonitor can configure TLS CA settings; defaults remain a single admin token and plaintext HTTP. Audit logs contain pod/card/caller identifiers and are files on the journal PVC, not tamper-evident records.

## 10. Upstream comparison

The comparison protocol and workload are recorded and are not run. The dependency-free manifest validator and offline CLI (`experiments/upstream-comparison/cmd/validate`) reject unknown/invalid fields, tag-only or malformed digests, invalid durations/timestamps, empty metric definitions, and workload digest mismatches while the result table stays empty. The repository correctly refuses to claim a same-workload win over HAMi, Volcano, Kueue, or KAI. Until the protocol runs on the same hardware, workload, metric definitions, and run count, the only defensible statement is a mechanism difference from public materials, not a performance result.

## 11. Release and maintenance

`VERSION` 0.0.6, the chart, values, citation, and kustomize agree. v0.0.6 is published (2026-12-12) with binaries, checksums with a sigstore bundle, source and per-image SBOMs, signed OCI archives, and the Helm chart. The deployment path is still incomplete: no registry push, no digest-pinned chart default, and the collector/DRA images are not in the release path. New releases remain paused by owner decision.

Maintenance is defined in [maintenance.md](../operations/maintenance.md): weekly dependency updates, evidence re-runs on behavior change, monthly stale-issue sweeps. This assessment adds a monthly scorecard refresh and a per-batch gap-register update.

The maintenance audit found additional process gaps. The recent changes closed the big ones: the nested DRA module and tagged plugin are in `ci gate` and Dependabot covers `plugins/dra-driver`. Remaining: e2e, CodeQL, dependency review, and Scorecard are still optional contexts, branch ruleset changes need the owner, and branch hygiene still needs a pass. These are in the [gap register](../operations/gap-register.md), not silently accepted.

## 12. Gap register and parallel execution

The [gap register](../operations/gap-register.md) is the authoritative list. The execution model has four lanes:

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
| Required CI contexts/ruleset and branch hygiene | in-progress | owner decision | G-11; `ci-contexts-proposal.md` |
| Multi-replica leader election, distributed fencing, HA | open | owner decision + self/RFC | G-26; owner must choose target/storage first; same-host advisory lock + revision guard covers one shared journal (G-35); epoch guard covers ordered handoff only; draft [RFC 0001](../rfcs/0001-leader-election-fencing.md) |
| Real kube-scheduler cluster conformance and device enforcement | blocked | owner | G-30 |
| DRA/adapter Kubernetes version alignment | open | self/CI (version skew) | `plugins/kube-scheduler` pins v0.35.12 while `plugins/dra-driver` pins v0.32.0; no live-cluster run |
| Live-stack dashboard/alert evidence | open | self/environment | dashboards and rules are static-tested; no Prometheus/Grafana/Alertmanager live-stack run |
| Split/multi-leg migration scope | blocked | owner decision; archive-only currently | G-31 |
| Selected archive research notes/figures migration | blocked | owner decision; index-only currently | G-32 |
| External security scan completion/certification | blocked | owner/environment | G-33; G-10 records the limitation |
| Explicit opt-in mechanisms not in default service: CUSUM gate/idle, trust, weighted ServiceLedger, PreFilter node pruning | by design | documented boundary | assessment §5; evidence pages |

Recent changes closed:

1. Published this assessment and the register.
2. Fixed F-01 (scoring memory contract) and F-02 (gang ungated reserve) with regression tests.
3. Isolated `run.sh` with its own `KUBECONFIG` (F-04).
4. Implemented and tagged-tested the kube-scheduler adapter conversion and Filter/Score/Reserve/PreBind/Unreserve/Bind hooks over an injected CardSource (G-01).
5. Made the allocator the single owner of the DRA pool generation, added prepare rollback and unprepare ordering, and added the single-writer lease journal with restart/double-admit tests (G-02, G-19).
6. Added the formal model, experiment methodology, opt-in CUSUM sequential gate and cross-channel trust check, performance optimizations, API policy, and telemetry-noise evidence.
7. Closed F-05/F-06/F-07/F-09 and G-03/G-20/G-21/G-23/G-24 with extender/telemetry/Helm fixes, chart render fixtures, metric-parity test, comparison-matrix evidence, and scale-10k evidence.
8. Closed G-01/G-08/G-09/G-10/G-12/G-13/G-14/G-25 with tagged adapter hooks, quota-boundary contract, ledger-wiring negative result, audit/restart/transactional preempt libraries, docs sweep, and scan-limitation record; prepared owner-gated protocols for G-04/G-05/G-06/G-07/G-16 and a CI-context decision packet for G-11.
9. Added the cluster-free local loopback smoke check, adapter PreFilter validation/caching, the single-writer `recover` CLI, and corrected remaining stale adapter/recovery prose across the READMEs, FAQ, overview, roadmap, thesis alignment, and operations docs.
10. Added `SnapshotCardSource` and adapter rollback hardening, the journal ordered-handoff epoch guard, explicit residual gap rows G-26–G-34, and the final stale-surface/CI/trust-doc sweep (#103–#105). Task book, opening report, and Chinese thesis received owner-approved minimal local edits with backups outside this repository.
11. Closed G-28 (journal compaction preserving `next_seq` and epoch), added the `execute.Reclaimer` Step/Run loop primitive, and closed G-34 (`ledger.ValidateTargets` helper/tests) (#106–#109).
12. Closed G-27 with `execute.RecoveryService` and `recover -watch` (foreground single-writer reclaim loop with journal persistence and clean interrupt shutdown) and G-29 with the documented [PreFilter boundary](prefilter-boundary.md) plus tagged test (#111–#112). Compiled thesis PDFs were temporarily aligned locally to the 53-page midterm report and then restored to the prior concise artifact on owner request; no repository artifact was changed.
13. Closed G-35 with the same-host advisory writer lock (Unix `flock`, Windows `LockFileEx`), monotonic journal `revision`, stale-save rejection, and concurrent/cross-process tests. G-26 remains open for multi-host leader election and distributed fencing.
14. Published draft [RFC 0001](../rfcs/0001-leader-election-fencing.md): ownership versus fencing, the paused-leader failure model, linearizable-store options, and the acceptance tests required to close G-26. No implementation or HA claim.
15. Fixed direct `Journal.Save` to propagate existing-journal read/decode/version errors and leave corrupt or unknown-version files untouched instead of resetting metadata (#116).
16. Closed G-36 with optional terminal retention in `execute.RecoveryService` and `recover -watch -retention`; zero disables compaction and the loop remains foreground single-writer.
17. Closed G-37 with the single-writer journal-backed admission service: persisted Store lifecycle transitions, `pkg/admission` HTTP API, `serve` CLI with background reclaim/retention and graceful shutdown, Prometheus metrics, and optional Helm admission mode with a ReadWriteOnce PVC. It remains single-writer; G-26 stays open for multi-host leader election and distributed fencing.
18. Closed G-38 with a trusted snapshot card source for `serve` (`-telemetry-snapshot`/`-telemetry-dir`; explicit unsafe `-allow-request-cards` opt-in), snapshot-refresh/duplicate validation, and atomic post-snapshot capacity checks under `Store.AdmitWithCheck`/`ReserveWithCheck`.
19. Closed G-39 with persisted pending lifecycle (`Reserve`/`Activate`/`Unreserve`), HTTP `/reserve`/`/activate`/`/unreserve`, persisted `/heartbeat` activity updates, clock-regression rejection, and `serve -idle-after=0` as disabled fixed-window reclaim.
20. Closed G-40 with `Store.CheckWritable`, consistent `Store.Snapshot` status/metrics reads, `/readyz` failure semantics, reclaim-loop join and shutdown timeout handling, Unix directory fsync, clock/restore validation, and post-commit lock-release semantics.
21. Closed G-41 with Helm admission-mode `Recreate`, journal-path/PVC-mount validation, auth requirement or explicit opt-out, PVC keep-on-uninstall, trusted snapshot flags, admission NOTES/install docs, and render fixtures.
22. Closed G-42 with admission request-latency/readiness metrics, mode-aware chart PrometheusRule (`AdmissionDown`/`AdmissionNotReady`/`AdmissionErrorRateHigh` vs extender rules), admission recording rules, and updated metrics/alerting/runbook documentation.
23. Closed G-43 with named bearer callers, tenant allow-lists, per-lease caller ownership, persisted `request_id` idempotent create/replay, a Go admission client, optional kube-scheduler adapter remote lease delegation, and RFC 0002.
24. Closed G-44 with an optional fsynced append-only audit log, strict sequence/format validation, decision/replay/reject/lifecycle/reclaim/compaction events, CLI/Helm wiring (audit log and 24h lease compaction defaults), and documented durability boundaries.
25. Closed G-45 with an admission-only kustomize base/dev overlay and render verification fixtures wired into CI.
26. Added Operations dashboard admission panels and runbook sections for audit append failures and single-writer journal/audit backup and restore.
27. Closed G-46 with size-based audit rotation/backup retention, cross-segment sequence validation/recovery, partial-write repair/latch, stricter per-line JSON checks, CLI/Helm/kustomize defaults and fixtures, and local smoke rotation.
28. Closed G-47 with offline `backup create/verify/restore`, SHA-256 manifest and journal/audit metadata cross-checks, automatic audit segment discovery, atomic restore, overwrite protection, non-blocking writer-lock probes, and tests/local smoke.
29. Closed G-48 with Helm `admission.authConfigSecret` wiring and validation plus a hardened kustomize overlay for named callers, TLS mounts, HTTPS probes/annotations, and render fixtures.
30. Closed G-49 with persisted latest-transition `request_id` replay/conflict semantics, clock checks against `LastActiveMillis`, handler/client request-id helpers and `NewRequestID`, audit replay events, and RFC/CLI/persistence docs.
31. Closed G-50 with optional extender admin TLS flags/Helm values, collector private-CA push (`-push-ca`, `collector.pushCA`), HTTPS default collector URL with admin TLS, tests/fixtures, and docs; defaults remain plaintext.
32. Closed G-51 with tenant-scoped `/status`, named-caller ownership of unowned legacy leases, commit-time snapshot/freshness re-checks under the writer lock, and explicit admission client oversize errors.
33. Closed G-52 with Kubernetes sidecar/overhead pod conversion in both converters, annotation lower bounds, integer quantity parity, and age-aware card stale gauges.
34. Closed G-53 with optional admin ingest-only tokens, Helm `admin.ingestTokenKey` and collector credential defaults, and ServiceMonitor `tlsConfig` with kubelet probe trust documentation.
35. Closed G-54 with bounded persisted create-request tombstones across retention compaction, save/takeover/backup restore, and 409 conflict mapping; old journals stay compatible.
36. Closed G-55 with bounded readiness writer-lock/writability probes, audit health/latch tracking, maintenance audit error metrics, and explicit `/healthz` liveness semantics.
37. Closed G-56 with bounded ordinary Store/HTTP operation timeouts (`SetOperationTimeout`, `serve -operation-timeout`, 503 busy mapping), reclaim-loop busy retry, and Helm/kustomize rendering/tests.
38. Closed G-57 with adapter within-cycle Reserve idempotency for local and remote ownership plus local-only lease completion/reclaim helpers and remote-mode rejection tests.
39. Closed G-58 with a dependency-free strict upstream manifest validator/offline CLI, schema alignment, and drift/rejection tests while keeping the comparison result table empty.
40. Closed G-59 with optional gzip audit rotation (`-audit-compress`, Helm `admission.auditCompress`), mixed plain/gzip chain validation, corrupt/duplicate rejection, and backup/restore preservation of `.gz` segments.
41. Closed G-60 with a pre-registered concurrent admission loopback load harness, two recorded runs with pinned invariant/data tests, and an evidence page with explicit single-host synthetic boundaries.

Next: the complete residual list is the table above and the gap register. `G-26` needs an owner decision on target/deployment storage before self-gated implementation; remaining self-gated boundaries are DRA/adapter Kubernetes version alignment and live-stack dashboard/alert evidence (plus broader multi-minute soak/failure-injection evidence beyond the G-60 loopback probe). Real-cluster/GPU/upstream/registry/telemetry/ruleset and split/archive-migration decisions remain owner-gated (G-04–G-07, G-11, G-16, G-30–G-33).

## 13. Do not claim

- Production-ready, production-scheduler, or "safe on a real cluster".
- Real-cluster or multi-node GPU gains.
- A same-workload win over HAMi, Volcano, Kueue, or KAI.
- A 10k-card p99 or production latency claim beyond the recorded single-process Windows evidence page; that probe is not an SLA or fleet measurement.
- Security certification while the full scan is incomplete.
- A published, digest-pinned image or SBOM before the release is approved.
- That the extender chooses or attaches a device; the DRA driver is the device path.
- That the framework adapter is validated on a real kube-scheduler cluster or enforces a device; the tagged tests prove conversion/lifecycle behavior with a CardSource, not cluster deployment or device identity.
- That the scorer or gang path is hard-constraint-safe beyond the covered regression tests, or that the adapter hooks are validated beyond their tagged tests. The adapter validates and caches pods in PreFilter, uses static/snapshot card sources, and implements Filter/Score/Reserve/PreBind/Bind, but it has no real kube-scheduler cluster conformance, no DCGM/Prometheus/informer source, no PreFilterExtensions, and no device enforcement.
- That transactional preemption is a Kubernetes Eviction API client, or that the quota-boundary contract is a queue controller/CRD/webhook.
- That `serve`, `recover`, `recover -watch`, `execute.RecoveryService`, or the journal guards provide multi-host leader election, distributed fencing, or high availability; `serve` is a single-writer admission API, `recover -watch` is a foreground reclaim loop, and the same-host advisory lock covers one shared journal only. Separate hosts still require one writer or an external election and linearizable storage.
- That `serve` attaches a device, enforces GPU isolation, or has been validated on a real cluster; the optional adapter `AdmissionClient` delegates lease lifecycle requests only and proves the HTTP contract, not device enforcement or kube-scheduler cluster conformance.
- That audit logs, cards, or metrics are automatically durable or tamper-evident: leases are durable in the journal; audit events are durable only when `-audit-log` is configured and appends succeed, bounded rotation retains only `auditBackups` segments and optional gzip compression is not encryption, tamper-evidence, or upload; cards come from telemetry snapshots; per-request metrics are process-local and lease gauges are derived from the journal.
- That backup manifests are signatures or that backup/restore is safe with a live writer: hashes detect corruption/partial restore, and the writer must be quiesced (the lock probe sees only concurrent transactions).
- That lifecycle `request_id` replay covers arbitrary history: only the most recent keyed transition per lease is retained; older or superseded retries return normal conflicts/invalid transitions.
- That extender admin or collector TLS is on by default, mutually authenticated, or hot-reloaded: TLS and private-CA options are opt-in, default listeners remain plaintext, and certificates are read at startup.
- That `/status` tenant filtering, named-caller ownership, or the admin ingest-token split is a full RBAC/mTLS model: shared-token mode remains an admin compatibility path, tenant filtering uses the configured allow-list, and the collector ingest token is not per-node scoped.
- That create-request tombstones are permanent: they cover create routes and are pruned after an additional retention window, after which an old `request_id` is no longer protected; transition replay remains latest-keyed per lease only.
- That bounded operation timeouts provide HA/fencing or that Store waits are bounded by default: `serve -operation-timeout` (default 5s in serve/Helm/kustomize) maps a same-host busy lock to 503 and bounds ordinary HTTP/Store calls, but a bare `Store` defaults to indefinite waiting and multi-host coordination remains absent (G-26).
- That pod conversion parity validates real cluster admission or device enforcement: the tagged tests prove conversion and hook behavior with CardSource fixtures only.
- That adapter local lease helpers persist leases, watch pod completion, or enforce devices: `LocalLeases`/`CompleteLocalLease`/`ReclaimLocalLeases` update in-memory manager records only, remote mode rejects them with `ErrRemoteAdmissionLeases`, and real cluster conformance remains G-30.
- That the upstream manifest validator is a comparison run or result proof: it validates offline JSON pin fields and the workload digest only; the comparison table stays empty while G-06 is blocked.
- That gzip audit rotation is encryption, tamper-evidence, archival upload, or signature verification: it only compresses rotated segments and validates chain/backup hashes (G-59).
- That the admission load evidence is a production soak, HA test, or latency SLO: it is a single-host synthetic loopback run with fixed 128 pods and immediate completion (G-60).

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
go test ./internal/cli -run TestRecoverCommandReclaimsIdleAndKeepsLive -v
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
go test ./test/dashboards
bash hack/verify-chart.sh
```

The e2e scripts need Docker and kind. The assessment itself introduces no numbers; every score points to the evidence or test named in its row. The F-01 to F-10 findings are source-level and become test-backed when the corresponding gap closes.
