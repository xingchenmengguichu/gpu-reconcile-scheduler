# Changelog

All notable changes to this project are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and the project uses
[Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- Helm opt-in `admission.etcd` mode (G-26 in progress): the chart can render `serve-etcd` with multiple replicas, etcd endpoints/prefix, optional etcd auth/TLS, no journal PVC or local audit log, and read-only follower readiness; `hack/verify-chart.sh` covers render fixtures and failure cases. Local render support only, not cluster-validated; no HA claim.
- kube-scheduler adapter direct etcd mode (G-26 in progress): `NewWithDirectConfig` / `DirectConfig` let the adapter own leases through a `LeadershipBackend` (for example `backends/etcd.Backend`) without importing etcd into the plugin module. Reserve checks gate/feasibility against the latest store leases under the store writer lock; PreBind/Unreserve/Bind use keyed transitions, active-lease verification before `BindFunc`, `Done`/`ErrFenced` sticky fail-closed latching, and ambiguous-outcome reconciliation by request ID. `CompleteDirectLease` and `ReclaimDirectLeases` are explicit embedding-controller hooks. Tested with a fake linearizable backend and a separate local real-etcd integration module; no owner-cluster validation or HA claim.
- etcd authority binding and operations boundary (G-26 in progress): `backends/etcd` requires an explicit `Authority` (`serve` or `adapter`), persists a `<prefix>/authority` marker on first leadership, and rejects mixed authority on one prefix with `ErrFenced`; `serve-etcd` binds `serve`, direct adapter deployments bind `adapter`. Added local real-etcd mixed-authority and direct-adapter failover tests plus ADR 0004 recording the current no-shared-audit-sink and no-etcd-backup-workflow boundaries.
- Local DCGM Prometheus fixture adapter (`pkg/telemetry.DCGMAdapter`, G-16 preparation): parses the three framebuffer metrics from Prometheus text fixtures with node-qualified card IDs, node/duplicate/timestamp validation, half-up byte-to-MiB conversion, and local fixture tests for the planned telemetry-adapter preconditions. It is not a live DCGM/Prometheus scraper or deployed adapter; G-16 remains owner-gated.
- Adversarial self-interrogation record `docs/architecture/design-interrogation-2026-12.md` covering core, telemetry identity/trust, persistence/HA, etcd operations, admission abuse, device enforcement, adapter deployability, opt-in policies, evidence validity, release/operations, and documentation governance; added explicit gap rows G-98–G-101 for opt-in mechanism scope, partition prototype/release alignment, local adapter/Eviction and admission hardening residuals, and evidence upkeep.
- Opt-in `pkg/topology` library: caller-declared Node/Switch/Rack/Domain hierarchy and explicit PCIe/NVLink links, bounded validation, deterministic constraint filtering, and int64 locality/fault-domain/bandwidth ranking with unit tests and benchmark; not wired into the default gate, scorer, plugin, or partition planner.
- Local Kubernetes Eviction API adapter (`pkg/preempt.NewEvictionClient` / `NewEvictionHook`): standard-library `policy/v1` HTTP client with strict DNS target validation, TLS CA support, bounded timeouts, redirect suppression, token redaction, status classification, and an `ExecutionHooks` bridge that releases local lease state only after the API accepts eviction; `httptest` coverage only, no kubeconfig/service-account loading or cluster conformance.
- Operator console and runtime-switch polish: card-based responsive light/dark UI, accessible switch and inline validation, non-optimistic partial PUTs with dirty tracking and timeout/401 handling, safe text-only audit rendering, strict static asset routing, and expanded CSP/security headers with UI and admin behavior tests.
- Proposed ADR 0005 recording local scope decisions for G-98–G-101 (opt-in libraries, planner-only partition, adapter/Eviction boundaries and admission hardening limits, evidence upkeep) plus provenance notes on DRA/dense/observability evidence and experiment methodology without changing frozen hashes or bytes.

### Fixed

- Multi-node telemetry snapshots no longer collide on the same GPU index: the collector now generates node-qualified card IDs (`<node>/card-<index>`), requires `-node`, rejects node names containing `/`, and documents the updated declared-view keys. Added parser, admission-directory, and extender-directory tests covering same-index cards from different nodes; the legacy `hack/collect-gpu-telemetry.sh` script now emits the same node-qualified IDs and rejects invalid node names.
- Refreshed stale status and release documentation (`assessment`, RFC 0001/RFC index, `SECURITY.md`, review guide, install guide, threat model, DRA core, design review, ROADMAP, READMEs, collector and observability evidence), added `docs/DOCS_INDEX.md` with full MkDocs navigation coverage, and strengthened `test/provenance/status_test.go` to guard version, required-context, and docs-index/nav consistency.
- Deterministic ledger allocation optimization: `pkg/ledger.Allocate` now uses heap/tournament paths with exact linear-scan fallbacks and differential reference tests; `Recorder.AddGap` saturates instead of wrapping, `Directory.TryBind` rejects negative/invalid counters and int64 overflow, `ServiceLedger` handles non-finite configuration and concurrent access, and `IdleCUSUM`/gang validate incomplete executors and negative priority/deadline fields.

## [0.0.7] - 2026-12-17

### Added

- etcd transactional lease backend (G-26 in progress): the owner selected etcd v3 transactions and dual serve/adapter modes; RFC 0001 D1–D6 record the decisions. `pkg/lease.SnapshotBackend` adds a linearizable CAS storage contract without root-module dependencies; `backends/etcd` implements election-session ownership, persistent fence terms, transaction-checked `ModRevision` snapshots, `ErrFenced`, and `ErrOutcomeUnknown`; `serve-etcd` runs the admission service with leader failover; local real-etcd tests cover the full stale-writer mutation matrix, takeover terms, idempotent replay, capacity checks, and two-process HTTP failover (`evidence/etcd-ha.md`). Owner-cluster two-replica validation, Helm/adapter etcd modes, and shared audit durability remain open; no HA claim.
- Required CI contexts (G-11, owner-approved and live): `main` and `dev` require `ci gate`, `dependency review`, and an aggregate `codeql gate` job over the root, kube-scheduler, DRA, and etcd-backend analyses; path-filtered e2e/DRA e2e stay optional, Scorecard stays outside PR contexts, and 0 approvals/CODEOWNERS routing remain while solo. `hack/verify-ruleset.sh` checks the exact three-context set and maps each context to its workflow.
- Supply-chain closure (G-97) and accepted security-scan limitation (G-33): both nested modules pin `golang.org/x/net` v0.64.0, with kube-scheduler also on otel v1.47.0 and cel-go v0.30.0; govulncheck v1.11.0 (DB 2026-12-16, Go 1.27.5) reports no vulnerabilities for root, kube-scheduler (untagged/tagged), and DRA, and nested scans are enabled without suppression. All 28 scanned external image references are manifest-list digest pinned (nine resolved from run 50042273860), `KNOWN_UNRESOLVED` is empty, and the `release` environment has the owner as required reviewer with admin bypass disabled. Owner accepted the Mimosa `scanner_enobufs` limitation with local scan evidence; no security certification claim.
- Kubernetes 1.35 matrix alignment (G-66): both nested Go modules pin `k8s.io/*` v0.35.12; the DRA driver migrates from deprecated v1beta1 APIs to GA `resource.k8s.io/v1` and `dra.v1`; chart `kubeVersion` is `>=1.35.0-0`; kind v0.33.0 with digest-pinned `kindest/node:v1.35.8`, kube-scheduler v1.35.8, and kubectl v1.35.8; `release.yml`, Makefile `verify-assets`/`verify-plugins`/`verify-all`, and the CodeQL matrix cover nested/tagged modules; `TestKubernetesVersionMatrix` guards the pins. DRA single/two-node kind and extender/capacity/collector e2e passed in CI; live-cluster conformance remains G-30.
- Admission restart cutover evidence: a pre-registered loopback harness (`experiments/admission-restart`) preserves live leases across an in-process restart from the same journal/audit log, replays/heartbeats/completes them, then runs concurrent lifecycle load with a second restart; two recorded runs (64 pods, 8 cards, 8 workers, 2 restarts) completed with 0 errors, preserved 8 live leases, reopened 64 released leases, and validated 4-segment/321-event audit chains (`evidence/admission-restart.md`).
- Offline upstream raw-log scorer: a strict event-CSV contract, stdlib scorer computing the six protocol metrics (including deadline-miss and nearest-rank p95 rules), fixture and invalid-log tests, and runbook/README documentation; the comparison result table stays empty.
- Local observability live smoke (G-67 closed): the compose stack adds an admission service with synthetic snapshot/traffic and a Prometheus scrape job; `hack/observability-smoke.sh` checks targets, recording rules, Grafana provisioning, and Alertmanager delivery at runtime. The GitHub-hosted `observability-live` workflow run 50001436649 on `dev` commit `d8cd064` passed, with the synthetic evidence page in `evidence/observability-live.md`; the smoke also covers the non-root admission volume init and Alertmanager webhook envelope. No production/SLA/HA claim.
- Core state-integrity hardening (G-93): Executor create validation rolls back directory capacity if lease creation returns zero and failed binds record no admitted/events; preemption revalidates victim priority/stored lease accounting; trust checks slice ranges and live-lease slice sums; `ErrCommitUncertain` has an explicit API error code/client/metric; `Journal.Save` uses the writer lock and revision CAS; fenced/stale-writer/commit-uncertain metrics and holder status are exposed; Recorder uses a drop-oldest ring buffer with benchmark; model/persistence docs corrected. G-26 remains open.
- Adapter transition idempotency and input hardening (G-94): remote Activate/Abort persist and reuse transition request IDs across lost responses/409, Unreserve replay uses a bounded background context, and the partition planner uses strict single-object JSON with explicit help/flag exits; docs clarify per-process pending visibility.
- Experiment/evidence honesty (G-95): ledger-wiring decays every tick and replaces its structurally unfalsifiable endpoint metric with a post-data pre-registered active-occupancy metric (H1' negative) rerun twice; telemetry-noise persists H2 violations; comparison-matrix adds summary-from-raw tests and repeat artifacts; scale-10k bounds the whole card cell; stale READMEs, provenance scanning, percentile definitions, and idle-reclaim wording are corrected.
- CI, release, packaging, and supply-chain hardening (G-96, G-97 open): `ci gate` rejects unexpected skips and guards main PR source; nested modules gain race/lint coverage; release verification checks tag/VERSION/annotated/main/dev and runs full local gates; complete manifests/checksums/signatures, single-source image builds, split permissions, release dry-run, Dependabot targeting `dev`, collector fail-fast, and synthetic live observability CI are in place. Round 7 pins all 79 external workflow `uses:` references to verified full commit SHAs with `hack/verify-action-pins.sh` (#202), records owner decision packets/dry-run evidence (#203), adds `hack/verify-image-pins.sh` and pins `golang:1.27-bookworm` and `gcr.io/distroless/static-debian12:nonroot` from resolved multi-platform build logs of run 50004734143 while tracking 14 remaining unresolved image occurrences (#204/#207), and moves the kube-scheduler module to `golang.org/x/net` v0.60.0 with Go 1.26 (#205), clearing the earlier GO-2026-6603/6611/6612/6617 findings. G-97 remains open for newer nested x/net/otel/cel and Go 1.26.12 stdlib advisories, remaining verified base-image digests, and release-environment approvals; no secure-supply-chain claim.
- Named-caller disclosure minimization and shared-token admin documentation: named callers receive the same 403 for unknown or foreign lease IDs, duplicate-pod conflicts omit the live lease ID, and shared-token admin compatibility (full `/status`, any tenant, any lease) plus tenant-scoped status visibility are documented and tested.
- Admission read-path scoping and commit-time validation (G-51): `/status` filters leases and counts by a named caller's tenant allow-list, named callers cannot transition or replay unowned legacy leases (shared-token admin remains the migration path), snapshot freshness and feasibility re-check under the writer lock with a commit-time clock, and the Go client reports oversized responses as `ErrResponseTooLarge`.
- Kubernetes pod conversion parity (G-52): both converters count restartable init sidecars and pod overhead, annotations may raise but never lower a declared GPU request, integer quantity parsing agrees across the dependency-free extender and kube-scheduler adapter, and the card API `directory_stale_cards` gauge follows the age-aware gate predicate.
- Admin ingest credential separation and monitoring TLS trust (G-53): optional `-admin-ingest-token`/`EXTENDER_ADMIN_INGEST_TOKEN` and Helm `admin.ingestTokenKey` let `/admin/telemetry` use an ingest-only token while `/admin/config` and `/admin/audit` remain admin-only; single-token behavior stays compatible, and Helm ServiceMonitor renders optional `tlsConfig` with probe CA-trust documentation.
- Compaction request-id tombstones (G-54): removed terminal leases keep bounded persisted create tombstones across save/takeover/backup restore; late `/admit` or `/reserve` retries return 409 (`compacted lease`) instead of creating a new lease until the tombstone is pruned after the retention window.
- Bounded readiness and audit health (G-55): `/readyz` rechecks journal writability with a bounded in-process/file writer-lock wait and checks audit-log health; transient audit write errors clear after a successful append while broken latches stay failed; maintenance reclaim/compaction audit failures increment `admission_audit_write_errors_total`, and `/healthz` remains liveness only.
- Bounded ordinary admission operations (G-56): `Store.SetOperationTimeout` bounds Snapshot/mutation/reclaim/compaction waits on the in-process mutex and advisory writer lock, mapping `ErrWriterBusy` to HTTP 503; `serve -operation-timeout` defaults to 5s (0 waits indefinitely), Helm/kustomize render 5s, and the reclaim loop logs and skips transient busy passes instead of exiting. Readiness keeps its separate 2s probe; no HA or distributed fencing claim.
- Restore/recovery correctness (G-61): snapshot-aware overlays never double-count active leases already reflected in telemetry (pending leases and same-millisecond/post-sample active leases still overlay), zero `idle-after` disables reclaim in restore/RecoveryService, running Stores reject older same-epoch revisions, and backup restore stages fsynced targets with rollback, stale audit-segment cleanup, and a restore-in-progress marker that OpenStore/Journal fail closed on.
- Crash-safe rotation and complete create replay (G-62): compressed audit rotation atomically renames current before gzip and heals identical plain/gzip crash pairs while rejecting differing/corrupt pairs; leases persist create kind/priority/deadline and compare them on new-lease replay with legacy-journal compatibility.
- Adapter lifecycle and quantity hardening (G-63): remote Reserve uses a bounded printable-ASCII key stored in CycleState before the call and reuses it on same-cycle transport retries; failed abort retains cycle lease state; remote pending leases overlay Filter/Score; converter reuses the extender arbitrary-precision exact integer parser.
- DRA, preempt, and gang validation (G-64): DRA recovery writes one complete multi-device CDI spec, unprepare removes state before releasing devices and propagates state errors, publisher retries create races; preempt validates victim accounting against stored leases and recomputes gate/feasibility; gang rejects malformed card counters and placement/card node mismatches.
- Helm/observability and experiment intake (G-65): Helm PrometheusRule renders the five shared recording rules in both modes; admin listener fails startup on bind/TLS errors, propagates runtime failures, and fixes audit actor to `admin`; admission-load enforces rotation/conflict reasons; upstream validator enforces 4 GPU/1 node/5 runs/six metrics unless a deviation is recorded.
- Adapter local lease lifecycle helpers (G-57): within-cycle `Reserve` retries reuse the pending lease recorded in `CycleState` for local and remote ownership; local mode adds `LocalLeases`, `CompleteLocalLease` (idempotent released state), and `ReclaimLocalLeases`, while remote admission rejects local-only helpers with `ErrRemoteAdmissionLeases`. In-memory only; no persistence, pod-completion watcher, or cluster/device enforcement.
- Strict upstream manifest validation (G-58): dependency-free validator and offline CLI under `experiments/upstream-comparison` reject unknown fields/trailing JSON, unsupported schedulers, unpinned/uppercase digests, missing hardware/chart/metrics/operator/raw-log fields, invalid durations/timestamps, empty metric definitions, and workload SHA-256 mismatches; schema/tests aligned and result table stays empty.
- Optional gzip audit rotation (G-59): `AuditLogOptions.Compress`, `serve -audit-compress`, and Helm `admission.auditCompress` gzip newly rotated segments as `.N.gz`; existing plain segments remain readable and shift without recompression; open/read validate gzip chains, reject corrupt gzip and duplicate plain/gzip indexes, and backup/verify/restore preserve `.gz` names and hashes. Requires audit log and positive rotation threshold; not encryption/upload/tamper-evidence.
- Concurrent admission load evidence (G-60): pre-registered loopback runner with 16 workers/128 pods/8 one-slot cards drives admit, admit replay, heartbeat, complete, and complete replay with status polling and audit rotation; two recorded runs completed 893/908 requests with 188/207 capacity conflicts retried, 256 replays, 0 errors, 128 released/0 live leases, 4 audit segments and 828/847 events in 2,145-2,191 ms (p99 242-245 ms) on the recorded Windows host; pinned tests and evidence page record the single-host synthetic boundary.
- Bounded audit log rotation (G-46): `serve -audit-max-bytes`/`-audit-backups` (Helm/kustomize defaults 100 MiB/5) rotate JSONL segments `.1..N`, validate contiguous sequences across segments, recover sequence from the newest backup when current is missing, repair/latch partial writes, and reject trailing/multi-value lines; audit-log/runbook docs and rotation fixtures.
- Offline backup and restore (G-47): `gpu-reconcile-scheduler backup create|verify|restore` validates journal and audit rotation segments, writes a SHA-256 manifest with epoch/revision/audit-sequence metadata, restores atomically with `-force` protection, and uses non-blocking writer-lock probes; package/CLI tests and local smoke cover the round trip.
- Helm/kustomize named-caller and TLS parity (G-48): `admission.authConfigSecret/key/mountPath` wires `-auth-config` with mutual-exclusion validation and read-only Secret mount; a hardened kustomize overlay mounts named callers and TLS, passes TLS flags, and switches probes/Prometheus scheme to HTTPS with render fixtures.
- Lifecycle transition idempotency (G-49): persisted latest `last_transition`/`last_transition_request_id`; transition `request_id` replays return the resulting lease without journal writes or timestamp changes, reject same-id different-kind/caller, clear on unkeyed transitions, and reject clocks behind `LastActiveMillis`; handler/client request-id APIs, `NewRequestID`, audit replay events, RFC/CLI/persistence docs.
- Extender admin TLS and collector private CA (G-50): optional `-admin-tls-cert/-admin-tls-key` and Helm `admin.tls`, `telemetry collect -push-ca` and `collector.pushCA` for HTTPS private roots, HTTPS collector default URL when admin TLS is enabled, tests/fixtures/docs; defaults remain plaintext.
- Admission caller identity, idempotency, and client integration (G-43): named bearer callers with tenant allow-lists and per-lease caller ownership (`serve -auth-config`), persisted `request_id` replay for `/admit` and `/reserve` with conflict/forbidden checks, a Go HTTP client (`pkg/admission/client`), optional remote lease delegation in the tagged kube-scheduler adapter, and RFC 0002. Public `pkg/lease` create options and `*As` transitions carry the `request_id`/`caller` metadata.
- Durable admission audit log and retention defaults (G-44): `serve -audit-log` appends fsynced JSONL events with strict sequence/format validation, fail-closed startup checks, and decision/replay/reject/lifecycle/reclaim/compaction records; `/status` reports `audit_sequence`; Helm admission mode enables `/var/lib/gpu-reconcile/events.jsonl` on the PVC and compacts terminal leases after 24h by default. Operations docs record what remains process-local (cards, per-request metrics, audit rotation).
- Kustomize admission deployment parity (G-45): an admission-only kustomize base and dev overlay with one replica, `Recreate`, ReadWriteOnce PVC, snapshot ConfigMap, bearer Secret, audit log, and 24h retention; `hack/verify-kustomize.sh` render fixtures run in CI and install docs describe the path and its manual-PVC single-writer limits.
- Admission dashboard panels and backup runbook: the Operations dashboard adds admission up/ready/request/error/latency/lease panels with metric-contract tests; runbook sections cover audit append failures and single-writer journal/audit backup and restore.
- Trusted admission card source and capacity guard: `serve` now requires a server-side `-telemetry-snapshot` or `-telemetry-dir` unless the explicit unsafe `-allow-request-cards` dev mode is set; `/admit` and `/reserve` resolve `card_id`/`node` from refreshed snapshots, reject duplicates/missing sources, subtract leases admitted after the card sample, and run gate/feasibility checks atomically under `Store.AdmitWithCheck`/`ReserveWithCheck` (G-38).
- Pending lease lifecycle and activity heartbeat: `Store` adds persisted `Reserve`/`Activate`/`Unreserve`/`MarkActive`; HTTP adds `/reserve`, `/activate`, `/unreserve`, and `/heartbeat`; heartbeat rejects clock regression, and `serve -idle-after=0` disables fixed-window reclaim (G-39).
- Admission durability and readiness: `Store.CheckWritable` startup probe, consistent `Store.Snapshot` status/metrics reads, `/readyz` 503 on store/readiness errors, graceful shutdown that waits for the reclaim loop, Unix directory fsync, clock/restore validation, and post-commit lock-release handling (G-40).
- Helm admission deployment hardening: `admission.enabled` renders `Recreate`, validates the journal path under the PVC mount, requires auth or explicit `allowUnauthenticated`, keeps chart-created PVCs on uninstall, passes trusted snapshot flags, and updates admission NOTES/install guides (G-41).
- Admission observability: latency histogram and readiness gauge; mode-aware chart PrometheusRule (`AdmissionDown`, `AdmissionNotReady`, `AdmissionErrorRateHigh` vs extender rules), admission recording rules, and updated metrics/alerting/runbook docs (G-42).
- Single-writer admission service: `pkg/lease.Store` adds persisted `Complete`, `Abort`, `Reclaim`, and `Revision`; `pkg/admission` serves `/admit`, `/complete`, `/abort`, `/status`, `/healthz`, `/readyz`, and `/metrics` with measured gate/feasibility validation, strict JSON, and optional bearer auth/TLS; `gpu-reconcile-scheduler serve` runs initial reclaim/compaction, a background reclaim loop with optional `-retention`, and graceful shutdown. Single-writer only; no multi-host HA, leader election, distributed fencing, or device enforcement (G-37).
- Admission observability and Helm mode: the `serve` handler publishes `admission_requests_total`, `admission_errors_total`, `admission_leases`, `admission_journal_epoch`, and `admission_journal_revision` to `/metrics`; Helm `admission.enabled` runs `serve` with a ReadWriteOnce journal PVC, auth/TLS wiring, probes, and render fixtures that reject extender-only options.
- Recovery retention wiring: `execute.RecoveryService` adds optional `TerminalRetentionMillis` and `recover -watch -retention` compacts terminal leases whose `EndMillis` is strictly before `now - retention` on each pass; zero disables compaction, invalid flag combinations are rejected, and the loop remains foreground single-writer. `TestRecoveryServiceReclaimOnceCompactsTerminalLeases` keeps the live lease and removes the old terminal lease (G-36).
- Same-host lease journal writer guard: `pkg/lease` adds an advisory sibling `.lock` file (Unix `flock`, Windows `LockFileEx`) and a monotonic journal `revision`; `Store.Admit` reloads under the lock, `Store.Save` returns `ErrStaleRevision` instead of overwriting newer state, and legacy v1 journals without `revision` still open. Tests cover concurrent same-host admission, stale-save rejection, and real cross-process lock contention. This is not multi-host leader election or distributed fencing (G-35; G-26 remains open).
- Leader-election/fencing RFC: `docs/rfcs/0001-leader-election-fencing.md` defines ownership versus fencing, the paused-leader failure model, linearizable-store options, and the acceptance tests required to close G-26. No implementation or HA claim.
- Formal model and experiment methodology: `docs/architecture/math-model.md` states the gate/feasibility predicates, score equation, lease conservation, ledger deviation, gang complexity, bounded-noise regions, and DRA generation invariant; `docs/architecture/experiment-methodology.md` records pre-registration, fixed seeds, paired directions, bootstrap CI, two-pass identity, and negative-result rules. Added invariant tests for gate monotonicity, ledger deviation, and the shared `replay.Decide` full-scan policy.
- Opt-in sequential gate and trust check: `pkg/reconcile/cusum.go` adds hysteresis and baseline CUSUM modes with warmup, soft/hard thresholds, and read-only `Check`; `pkg/trust` adds cross-channel consistency checks for source, timestamp, memory sum, sensitive used, declared leases, and self-report. The fixed gate remains the default; trust is not wired into the default gate, and collusion/in-tolerance false reports are explicitly undetected.
- Opt-in CUSUM idle reclaim with cleanup buffer: `pkg/execute/idle.go` adds `IdleCUSUM` (κ=(MuHigh+MuLow)/2, h=Samples·κ, normalized activity sample in 0..1, bounded statistic) and a cleanup-buffer window where a busy sample cancels expiry and buffer expiry calls the lease claim path to return capacity. The fixed-window `Executor.Reclaim` remains the default; no real SM source or service wiring is claimed.
- Restart reclaim path: `pkg/execute/restore.go` adds `RestoreFromJournal`, which opens and validates the lease journal, rebuilds directory occupancy, fails closed on a missing or short card, runs reclaim before serving, and persists the post-reclaim state. The fixed window default and single-writer boundary remain; the foreground reclaim loop is provided by `recover -watch`/`RecoveryService` (G-27).
- Journal recovery CLI: `gpu-reconcile-scheduler recover -journal <path> -snapshot <file> [-now-millis N] [-idle-after 5m] [-json]` wires `RestoreFromJournal` into a single-writer operator command that rejects missing/future-dated timestamps and invalid occupancy, reclaims idle leases, and saves the post-reclaim journal. It provides no leader election, fencing, or background controller.
- kube-scheduler adapter PreFilter: the tagged adapter validates and caches the `v1.Pod` conversion in `CycleState` before Filter/Score/Reserve, rejects DRA/fractional/invalid requests, and covers those paths in tagged CI tests. No real kube-scheduler cluster conformance, live telemetry CardSource wiring, or device enforcement is claimed.
- Local loopback smoke check: `test/e2e/local/run.sh` (`make smoke-local`) builds the binary, starts the extender and admin listener on loopback with temporary telemetry, and checks telemetry push, standard filter admit/reject, DRA rejection, prioritize, audit, config validation, and `recover`, cleaning up its process and temporary directory on exit. CI runs it in the build job without Docker or a cluster.
- Snapshot-backed card source: `plugins/kube-scheduler/cardsource.go` adds `SnapshotCardSource` for a single telemetry snapshot file or a directory of `*.json` files, refreshed on each call through `pkg/telemetry.Load`, with duplicate-card rejection and stale-card propagation. Tagged tests cover path/dir/refresh/staleness/duplicates/invalid config; `Unreserve` and failed `Bind` now release lease state even when the card source is unavailable.
- Journal handoff epoch guard: `pkg/lease/journal.go` adds an optional journal `epoch`, `Store.Epoch`, and `Store.Takeover`; a stale writer returns `ErrFenced` on `Admit`/`Save`/`Reload`/`Compact`. This is an ordered-handoff guard, not leader election or multi-host fencing; same-host shared-journal writers are covered by the writer lock/revision guard above. Tests cover takeover, stale-writer rejection, missing-journal start, and recovery epoch preservation.
- Journal compaction: `Store.Compact(beforeMillis)` removes terminal leases whose `EndMillis` is strictly before the cutoff while keeping live/newer leases, preserving the epoch, advancing the revision on rewrite, and persisting `next_seq` so later admissions cannot reuse removed lease IDs. Optional retention scheduling is wired into `recover -watch -retention` and `serve -retention` (G-36).
- Reclaim loop primitive: `pkg/execute/loop.go` adds `Reclaimer.Step`/`Run` around `Executor.Reclaim` with an injectable clock, `OnReclaim` hook, config validation, and context shutdown.
- Single-writer recovery watch loop: `pkg/execute/service.go` adds `RecoveryService` to reclaim on an interval, persist the journal after reclaiming, and invoke a callback; `recover -watch -interval` exposes the foreground loop with clean interrupt shutdown. It serves no admissions and provides no leader election or distributed fencing (G-27).
- PreFilter boundary decision: `docs/architecture/prefilter-boundary.md` records why node pruning and `PreFilterExtensions` are deliberately deferred (per-node failure reasons, duplicate incremental state, single admission boundary), and a tagged test pins nil result/extensions and per-node behavior without a card source (G-29).
- Ledger target validation: `pkg/ledger.ValidateTargets` rejects empty, non-finite, negative, or non-100-summing targets within 1e-6; `New` keeps its historical no-error signature and callers with untrusted targets validate first.
- Final docs honesty sweep: README/Chinese README, paper, architecture pages, trust/security/CI docs, package tables, and status guards now match the implemented adapter, snapshot card source, recovery CLI, and opt-in trust/reclaim mechanisms; remaining architecture, decision, external, and owner-gated items are listed explicitly in the assessment and gap register.
- Weighted service-ledger wiring experiment: `experiments/ledger-wiring` pre-registers and runs 3 loads × 20 seeds × 2 arms comparing FIFO with `pkg/ledger.ServiceLedger` tenant ordering; `evidence/ledger-wiring.md` reports that H1 (fairness improvement) was not supported (identical 0.839 pp tight deviation), completion is equal, determinism holds, and exploratory tight deadline/JCT differences are mixed. No production service consumes the weighted ledger.
- Telemetry-noise evidence: `experiments/telemetry-noise` is the pre-registered 75-cell sweep (σ 0-128 MiB, margin 0-512 MiB, fresh/expired/flagged, 20 seeds × 10,000 trials). At σ=64 MiB / margin 128 MiB, false admits 0.021% and false rejects 1.382%; stale accepts 0; two passes are byte-identical (`evidence/telemetry-noise.md`, CSV SHA-256 pinned by `TestFrozenCriteria`).
- Comparison-matrix evidence: `experiments/comparison-matrix` runs 3 loads × 20 seeds × 4 arms (declared, gate, gate_scored, gate_scored_packing). Gate arms have zero startup failures vs 2,570/15,454 declared in medium/tight; completion is equal; tight gate arms have more deadline misses (64.55-65.85 vs 21.35). Raw and summary CSVs are deterministic with pinned hashes and bootstrap CIs (`evidence/comparison-matrix.md`).
- Scale-10k evidence and runner: `experiments/scale-10k` implements the pre-registered 1k/10k trace and 10,000-card full-scan latency probe using `replay.Decide`. At 10k cards / 1k tenants, gate/scored p99 is 1.51-2.00 ms on the recorded Windows host; gate starts 1,000/1,000 with zero failures at both cells; trace passes are byte-identical (`evidence/scale-10k.md`, pinned by `TestFrozenCriteria`).
- Capacity audit CLI: `gpu-reconcile-scheduler audit -input <json>` reads a snake_case snapshot (cards, leases, optional `base_declared`), rejects unknown fields, runs the read-only `pkg/audit` A1-A4 checks, prints `audit: clean` or one line per violation, and exits 0/1/2. It does not mutate stores or wire the weighted service ledger.
- kube-scheduler framework adapter hooks: `plugins/kube-scheduler` converts `v1.Pod` resources/annotations and node state through an injected `CardSource`, implements Filter/Score/NormalizeScore and Reserve/PreBind/Unreserve/Bind over `pkg/plugin`, fails closed for GPU pods without a card source and rejects DRA claim pods, and adds k8s-tagged lifecycle tests. No real kube-scheduler cluster run or device enforcement is claimed.
- Quota/queue boundary: `docs/architecture/quota-boundary.md` separates quota admission from the device gate; `test/contract/quota_boundary_test.go` proves quota-denied workloads never reach the device gate and admitted workloads preserve device reasons. No queue controller, CRD, or webhook is implemented.
- Security limitation and CI-context decision packet: `docs/security/scan-limitations.md` records the incomplete external scan (`scanner_enobufs`) and no-certification boundary; `docs/operations/ci-contexts-proposal.md` lists optional contexts/ruleset choices for the owner without changing workflows or rulesets. `ROADMAP.md`, `design-review.md`, `branch-protection.md`, `maintenance.md`, and `threat-model.md` were refreshed for the stale-surface sweep.
- Transactional preemption: `pkg/preempt/transaction.go` adds `Execute`/`ExecuteWithHooks` with preflight validation, ordered eviction/bind hooks, rollback of restored leases and directory capacity on partial eviction or bind failure, and failure-injection tests. A real Kubernetes Eviction API adapter remains an injected caller hook.
- Research knowledge migration: `docs/research/README.md` maps the archive research corpus with the pinned commit and migration rules; `docs/research/algorithm-catalog.md` records active/opt-in/archive-only mechanism status; `docs/architecture/negative-results.md` indexes active negative results. Archive numbers are not copied into active evidence.
- Owner-gated readiness packets (G-05/G-06/G-07): `docs/operations/real-gpu-dra-mig.md` prepares the real-GPU DRA/MIG conformance protocol; `docs/operations/registry-readiness.md` prepares registry/release approval and verification steps; `experiments/upstream-comparison/manifest.schema.json` plus `manifest_test.go` pin the run-manifest fields and keep the upstream result table empty. No real GPU, upstream run, registry push, tag, or version change is performed.
- API stability policy (`docs/operations/api-stability.md`), DRA module and tagged plugin in the required `ci gate`, Dependabot coverage for `plugins/dra-driver`, fuzz smoke for the standard extender, and cached sorted card order in `pkg/directory`.
- Helm/admin observability and packaging: the chart drops hardcoded margin/max-age flags so `-config` and `extraArgs` work, mounts a writable `admin.telemetryDir` emptyDir with `-telemetry-dir`, exposes `collector.securityContext`, aligns the ServiceMonitor/PrometheusRule job label to `job="extender"`, and runs `hack/verify-chart.sh` render fixtures in CI.
- Lease persistence boundary: `pkg/lease/journal.go` adds a JSON journal with atomic replacement, sequence continuity, corrupt-journal rejection, and `Store.Admit`, which reloads the journal, checks the card's live occupancy, and saves before returning. A restarted or handoff writer cannot re-admit saved capacity; same-host shared-journal writers now serialize under the advisory lock/revision guard, while separate hosts, leader election, and distributed fencing remain unsupported and are documented in `docs/architecture/persistence-ha.md`.
- DRA generation ownership and prepare transaction: the allocation core is now the single owner of the pool generation. The publisher adopts the stored slice generation or calls `ReplacePool` at generation+1 when the device set changes, and a failed prepare releases its allocations and removes its partial CDI spec and state entries. Unprepare removes the CDI spec before releasing devices, so a failed removal keeps the claim retryable.
- Scale-10k pre-registration: `experiments/scale-10k/README.md` freezes the 1k/10k card grid, 500-sample full-scan latency probe, p50/p99 budgets, determinism checks, and the runtime cap before any data exists.
- Capacity-ledger and collector-image kind e2e: `test/e2e/kind/capacity.sh` drives the admin ingestion path to fill a 4 GiB card and reject the fifth pod with `measured_shortfall`; `test/e2e/kind/collector.sh` builds the collector image, pushes fixture snapshots, and asserts the standard filter admits then rejects.
- Dense light-edge evidence: the `dense-sensitivity` and `dense-capacity` pre-registered sweeps, raw CSV, evidence pages, and frozen-criteria tests; both report their negative results.
- DRA driver persistence and restart recovery: every prepare appends one entry to a JSON state file next to the plugin socket (`-state-file`), every unprepare removes the entries, and a restarted driver replays the entries through the allocation core's pinned path and rewrites the CDI spec files. Entries whose recorded generation no longer matches the published pool are pruned with a warning; a corrupt state file fails closed instead of being silently rewritten. Publishing a changed device set now bumps the pool generation during publish (unchanged sets keep it), so stale allocations always fail as DRA requires. The kind conformance restarts the driver pod and asserts both claims stay bound, the CDI specs are rewritten, and the generation is unchanged.
- `plugins/dra-driver`: a kubelet Dynamic Resource Allocation driver over `pkg/dra` as a nested Go module. It registers with kubelet on one socket (`pluginregistration.Registration` plus `dra.v1beta1.DRAPlugin`), publishes one `ResourceSlice` per node with a continuing pool generation, validates each scheduler `AllocationResult` against the allocation core's pinned path, and writes atomically replaced per-claim CDI spec files. `pkg/dra` gained scheduler-pinned allocation (`Claim{DeviceID, PoolID, Generation}`). Kind single-node conformance (`test/e2e/dra/run.sh`, feature-gated cluster config in `deploy/dra/`) proves the scheduler → driver → kubelet → CDI → runtime path with synthetic devices; the optional `.github/workflows/dra-e2e.yml` runs it in CI. The image is not published and the devices are fixtures, not GPUs.
- Two-node DRA conformance (`deploy/dra/kind-config-multi.yaml`, `test/e2e/dra/run-multi.sh`, and a `kind DRA multi-node` CI job): one driver replica and one node-named ResourceSlice per node (pools cannot collide), four devices across two pools, and a three-pod workload that spans both nodes.
- The standard kube-scheduler extender protocol under `/extender/filter`, `/extender/prioritize`, and `/extender/preempt`. A scheduler configuration sets `urlPrefix` to `/extender`; the card-based API is unchanged. The standard handlers read a telemetry snapshot keyed by node, map `nvidia.com/gpu`/`nvidia.com/gpumem` and the `gpu-reconcile/*` annotations to the internal model, and score in the upstream 0..10 range.
- `extender -telemetry-snapshot` and `-telemetry-dir`, plus Helm `telemetry.snapshotPath`, `telemetry.snapshotDir`, `extraArgs`, `extraVolumes`, and `extraVolumeMounts` for mounting the snapshot. The directory form merges one snapshot per node and rejects duplicate card IDs.
- `/readyz` reports whether a configured telemetry source can be read; the chart readiness probe uses it. The extender shuts down in-flight requests on SIGINT/SIGTERM, and the API bearer token comparison is constant-time.
- Standard requests publish the same per-node/card decision and gap metrics as the card API.
- `docs/integrations/kube-scheduler-extender.md` with the scheduler configuration, pod contract, failure semantics, and explicit limitations.
- `docs/architecture/repository-layout.md`, `pkg/README.md`, and `hack/verify-layout.sh`: the layout and the public package surface are documented and the single command entry is enforced.
- `test/provenance`: every evidence page with a result has a reproduce block, documented commands and test names exist, local-only paths are rejected, and scenario lines are pinned.
- `pkg/ledger.ServiceLedger`: weighted service accounting with an exponential half-life and deterministic ordering. It is a library with unit tests; no scheduling path consumes it yet.
- `pkg/audit`: read-only capacity invariants A1-A4 over directory and lease snapshots.
- `-pod-inventory`: an optional UID-to-card file used to evaluate meta victims in the standard preempt response; missing or stale entries pass through.
- `POST /admin/telemetry?node=<node>`: a token-protected ingestion endpoint that validates one node's snapshot and writes it atomically to `-telemetry-dir`, plus Helm `admin.enabled`/`admin.existingSecret`/`admin.port` and `telemetry.inventoryPath`.
- Lease restart validation: `Restore` rejects unknown states, negative resources, missing cards, and terminal leases that end before they start. A liveness test covers `MarkActive` extending the reclaim window.
- `extender -config` loads `pkg/config` at startup for margin, max age, gate switch, and weights; explicit flags win. Helm can mount an existing ConfigMap with `config.existingConfigMap`.
- `gang.ReserveWithGate` re-checks the gate and feasibility at reservation time, with rollback tests.
- A standard filter that returns `Error` with HTTP 200 increments `extender_errors_total`.
- The standard catalog is stat'ed per request and re-parsed only when a snapshot file's mtime or size changes.
- Optional Helm `networkPolicy.enabled`/`apiFrom`/`adminFrom` restricts the scheduling and admin ports on CNIs that enforce NetworkPolicy.
- Telemetry degradation tests for delay, missing samples, quantization, age stale, and recovery.
- `telemetry collect -push-url` and `-push-token-env`: write one node's snapshot and POST it to `POST /admin/telemetry?node=<node>` with a bearer token read from an environment variable.
- An optional Helm collector DaemonSet (`collector.enabled`) with a ConfigMap loop, node selector, tolerations, resources, and admin Secret wiring; it fails to render without the admin listener and token. `deploy/images/Dockerfile.collector` builds an image with `nvidia-smi` and the scheduler binary; the image is not published.
- `docs/operations/collector.md` documents the push path, the image prerequisite, the `used_slices: 0` and missing declared-channel limits, and the security boundary.
- `telemetry collect -declared-file`: an allocator-supplied JSON view merges `declared_free_mib` and `used_slices` into the snapshot before writing or pushing. Unknown cards and out-of-range values are rejected; omitted cards keep the nvidia-smi fallback. The Helm collector accepts `collector.declaredFile` plus `collector.extraVolumes`/`extraVolumeMounts`.
- `extender -require-telemetry`: `/readyz` returns 503 when no snapshot or directory is configured, so a scheduler integration cannot report ready while every GPU filter request fails.
- A fresh 280-pair real-GPU re-measurement (RTX 4060 Laptop 8 GiB) ships `measure.py` and `data/raw-real-gap.csv`: `gap = 1089 + H` MiB, maximum residual 0. The historical anchor records 1088; the 1 MiB difference is baseline/driver state and is reported in `evidence/real-gap-remeasurement.md`.
- `docs/architecture/device-enforcement.md` records the framework-plugin and DRA paths for card-level enforcement.
- `pkg/dra`: dependency-free DRA allocation core with pools, devices, claims, pool generations, in-use protection, ready delay, deterministic selection, validation, and a fake node prepare/unprepare driver. The core itself is not a kubelet DRA driver; `plugins/dra-driver` wraps it as one (see the DRA driver entries above).
- `test/provenance` now requires `## Result` and `## Reproduce` on every evidence page, a `## Baseline` section on comparison pages, and a verbatim match between printed scenario lines and `hack/expected-demo.txt`.
- `evidence/trust-check.md` carries a negative test (`TestGateDoesNotCompareChannels`) that pins the absence of a cross-channel check, and `evidence/real-gap-anchor.md` states that the historical 280-pair raw measurement is not shipped while linking the fresh re-measurement.
- `model.Card.SensitiveUsedMiB` and optional snapshot field `sensitive_used_mib`: the scorer keeps non-sensitive pods away from a card that already hosts sensitive work. A snapshot without the field preserves the one-way policy.
- The scorer's `Fragmentation` term becomes `Packing` (best-fit utilization after placement), and `Accounting` becomes `Gap`. The config keys change to `gap_weight` and `packing_weight`.
- `pkg/replay` and `sim -scenario trace`: a deterministic 1,000-pod, 32-card trace comparing declared-only, gate, and gate-plus-score admission, with stale-window versus cumulative fairness and a `BenchmarkDecision` probe. The trace reports a negative fairness result for cumulative accounting on this arrival pattern.
- `evidence/trace-replay.md` records the trace setup, the 1,150 → 0 failed startup attempts, the all-paths 1,000/1,000 placement, and the platform limit on wall-clock percentiles.

### Fixed

- Standard extender catalog cache now keys on snapshot file content digest instead of mtime/size, so a same-size rewrite that preserves mtime invalidates the cache; snapshot bytes are read and parsed once per request through exported `telemetry.ParseSnapshot`, with a regression test covering the same-size/same-mtime rewrite.
- Admission transition/duplicate-pod errors no longer disclose whether a lease ID exists or which live lease holds a duplicate pod to named callers; shared-token admin behavior remains compatible and is explicitly documented.
- Lease journal fail-closed save: `Journal.Save` now returns read/decode/version errors for an existing journal instead of silently resetting epoch, revision, and next_seq; corrupt or unknown-version files remain untouched. `TestJournalSaveRejectsCorruptExistingFile` covers invalid JSON and unknown version.
- Stale adapter and recovery prose: READMEs, FAQ, overview, design review, roadmap, repository layout, thesis alignment, and operations docs no longer describe the kube-scheduler adapter as a stub/scaffold or the preemption path as planning-only; `test/provenance/status_test.go` pins the corrected phrases.
- Standard extender contract: pod-inventory load failures are counted (`inventory_load_errors_total`) and logged instead of swallowed, catalog reloads are serialized so a stale load cannot overwrite a newer key, and pods using DRA `resourceClaims`/`resources.claims` are rejected with HTTP 400 instead of being admitted as non-GPU.
- Declared telemetry keeps `sensitive_used_mib` with range validation, and `telemetry collect -push-url` requires `-node`, appends `node=<node>` when absent, and rejects a mismatched node query without sending a request.
- Observability parity: `test/dashboards/parity_test.go` extracts shipped metric registrations and requires every dashboard/rule metric to resolve to a shipped publisher, recording rule, or `up`; chart ServiceMonitor and PrometheusRule use the same `job="extender"` label as the rules and operations dashboard.
- `Scorer.Score` returns 0 when the request exceeds declared or measured free memory, restoring the hard-constraint contract; `gang.Reserve` runs feasibility unconditionally so the ungated path rejects stale, slice, or declared-infeasible cards. Regression tests cover both.
- `test/e2e/kind/run.sh` isolates `KUBECONFIG`; the tagged kube-scheduler adapter compiles and passes interface conformance in required CI.
- The reconcile demo gives the stock and gated paths the same holder-release tick and retry budget. It reports `stock_startup_failures` and eventual starts instead of comparing a no-retry baseline with a retry path; both paths end at 8/8, and the gate avoids four failed starts.
- The extender republishes `config_revision` and `feature_enabled` after startup `-config` updates, and rejects a negative `-margin-mib` or `-max-age` instead of silently disabling the age check.
- Scoring and runtime weights reject NaN and infinite values, and the scorer returns 0 rather than NaN when the weight sum is not finite.
- Gang planning orders pods most-constrained-first, so a small pod cannot consume the only card that could hold a larger pod. `gang.Activate` now uses one atomic `Manager.ActivateAll` and cannot leave a partially activated group.
- The standard extender passes a node through when any victim's card placement is unknown; it handles init-container requests with Kubernetes semantics, validates empty node names in readiness, computes the stale gauge from the configured sample age, and records decisions for every candidate card.
- `preempt.Plan` honors `Gate.Disabled`, checks declared free memory and free slices after victim release, and rejects a future sample even when the age check is off.
- Preemption deduplicates victim lease IDs, requires the victim's card to match the target card, bounds a victim's release by the card capacity, and rejects a request larger than the card. The standard preempt path counts duplicate meta/full victim UIDs once and passes through an oversized victim. `PrioritySet` distinguishes an explicit priority 0 from the legacy unspecified default.
- `feasibility.Checker` rejects a negative slice or memory request instead of treating it as a fit.
- Telemetry snapshots are written through a hidden temporary name that the `*.json` catalog glob cannot parse, and the file is synced before the rename.
- Telemetry keeps an explicit `declared_free_mib: 0` instead of rewriting it to the measured value.
- The exporter rejects a non-positive interval and reports not-ready until its first successful load.

### Changed

- `docs/architecture/device-enforcement.md` no longer treats a pod annotation as an enforcement path: the standard device plugin API's `AllocateRequest` does not carry pod metadata. DRA is documented as the card-level path, and a framework plugin is described as an in-scheduler decision, not a guarantee.
- `docs/operations/ci.md` states that `ci gate` does not cover e2e, CodeQL, dependency review, or Scorecard, and that the kind e2e exits 0 with a notice when Docker is unavailable.
- The Helm chart no longer ships the unused `config.create` ConfigMap; the extender reads flags and the `/admin/config` store, and `config validate` is documented as a schema preflight.
- The scheduler configuration example manages both `nvidia.com/gpu` and `nvidia.com/gpumem`.
- Maintenance and publication docs align the pre-1.0 deprecation rule and record the 0.0.6 release.

### Removed

- The `cmd/sim` and `cmd/exporter` compatibility wrappers, the duplicate `plugins/extender` entry point, and the non-buildable `deploy/images/Dockerfile.plugin`. `cmd/gpu-reconcile-scheduler` is the only command entry; `hack/verify-layout.sh` enforces it.

### Known issues

- Multi-host leader election and distributed fencing, live DCGM/Prometheus/informer card sources, real kube-scheduler cluster conformance/device enforcement, upstream comparison, and registry/release remain open; see the gap register and assessment for the complete list with owners and gates.

## [0.0.6] - 2026-12-12

### Fixed

- `Directory.TryBind` checks and mutates capacity under one lock; `Executor.Bind`/`Reserve` return a zero lease on unknown or over-capacity requests, and callers no longer count refused binds as placements.
- `lease.Manager.Claim` makes a terminal transition single-owner, so concurrent `Evict`/`Complete`/`Unreserve` cannot return capacity twice. `Release` rejects non-terminal targets, and `MarkActive` rejects terminal leases.
- `Executor.Abort` returns capacity when a bind fails after PreBind; `Plugin.Bind` documents the recovery path.
- Telemetry rejects physically inconsistent samples and keeps the declared and measured channels separate; future samples are stale.
- The reconcile gate rejects future samples, missing scheduling clocks, negative margins, and negative pod requests.
- Extender and MCP requests validate negative values, duplicate cards, inconsistent memory, and victim resources; preemption checks priority, freshness, and the margin.
- Gang planning rejects duplicate pod/card IDs and negative requests; reserve checks measured capacity.
- Metric families are replaced atomically; metric types are immutable; `WritePrometheus` releases the registry lock before the network write.
- Audit events are bounded; telemetry snapshots are read with a size limit.

### Changed

- The release workflow verifies the release commit, packages the Helm chart, and attaches the chart archive with the other assets.
- Container builds use `.dockerignore`; unused Docker build args were removed.
- Kustomize disables service-account token automount and uses the current image tag.
- Documentation now matches the code for gang, feasibility, preemption, lease states, metrics, release versions, and security response targets.

## [0.0.5] - 2026-12-12

### Fixed

- The release workflow now builds an amd64 archive for the extender and the partition planner, generates one SBOM per single-platform archive, and attaches the image archives, SBOMs, and signatures together. The v0.0.4 release attached signatures without the archives.
- Container images use the Go 1.27 toolchain instead of Go 1.24.

## [0.0.4] - 2026-12-12

### Added

- A unified `gpu-reconcile-scheduler` binary with `sim`, `exporter`, `extender`, `mcp`, `telemetry`, `config`, `version`, and `alert-sink` commands. `cmd/sim` and `cmd/exporter` remain as compatibility wrappers.
- A read-only MCP server over stdio (`internal/mcp`) with scenario, gate, score, and configuration tools.
- A file telemetry adapter (`pkg/telemetry`), an `nvidia-smi` snapshot parser, and `hack/collect-gpu-telemetry.sh`.
- Runtime configuration with revisioned audit, a separate admin listener, and an operator console (`pkg/runtimeconfig`, `pkg/extender/ui`).
- A local observability stack: Prometheus, Alertmanager, Grafana provisioning, an alert sink, and an Operations dashboard with an alert list.
- A stable `ci gate` job, always-run plugin and observability jobs, a DCO check, actionlint, markdownlint, govulncheck, and a single required context.
- `dev` and tag rulesets; `main`, `dev`, and tags have deletion and force-update protection.
- `pkg/gang` all-or-none planning and `pkg/preempt` victim selection; the extender preempt response reports feasibility.
- A partition planner (`plugins/partition`) and a capability matrix against Volcano, Kueue, KAI, and HAMi.

### Changed

- The README and evidence pages now report only values printed by shipped commands. The earlier controlled matrix is not reproduced in this repository.
- The reconcile demo stamps `MeasuredAtMillis`, so its first pass fails on the measured shortfall rather than staleness.
- `Directory.Bind`/`Release` maintain `MeasuredUsedMiB`, so the interference score is no longer constant.
- `reconcile_decisions_total` and `feasibility_rejections_total` carry `node` and `card` labels; the dashboards filter them.
- The kube-scheduler adapter remains a scaffold; the supported adapter is the HTTP decision service.
- The extender protocol is documented as card-based, not the kube-scheduler extender API.
- The config surface no longer exposes the unimplemented `governance` and `fault` sections.

### Removed

- The cross-channel trust claim. The gate checks measured free memory and sample freshness; it does not compare two channels.

### Fixed

- The real-gap scenario reads its CSV and computes the slope and rank correlation instead of printing a literal.
- The dashboard test validates metric names and labels against the metric contract.

## [0.0.3] - 2026-12-12

### Added

- A scheduler-agnostic plugin lifecycle (`pkg/plugin`): Filter, Score, Reserve, PreBind, Unreserve, and a bind callback.
- Pending lease reservations with `Executor.Reserve`/`Activate`/`Unreserve` and pending-lease reclaim.
- `LeaseManager.Snapshot`/`Restore` for a persistence adapter.
- A single-platform image archive so the release can attach a real image SBOM alongside the multi-arch archive.
- A main-branch ruleset definition, an apply script, and a `main-guard` workflow that flags direct pushes.
- Per-card extender gauges reset on each filter request, so a card that leaves the request disappears from the metric set.
- A fixed same-workload comparison protocol for HAMi and Volcano; results remain unrun.
- A README scorecard with baseline, with-loop, and meaning columns, plus a separate controlled-results table.

### Changed

- The paper author line uses `shallowdream`.
- `LeaseManager.Release` rejects a lease that is already terminal; a late release returns `false` and leaves the terminal state unchanged.
- The e2e workflow triggers on `plugins/extender/**` instead of the old `cmd/extender/**`.
- The dashboard stat panels use value colors instead of full-panel backgrounds, and the line fill is lighter.

## [0.0.2] - 2026-12-12

### Added

- The extender can serve TLS with `-tls-cert` and `-tls-key`; the Helm chart switches probes and the scrape annotation to HTTPS when TLS is enabled.
- The extender accepts an optional bearer token (`-auth-token` or `EXTENDER_AUTH_TOKEN`) for the API paths.
- A reference core exporter (`cmd/exporter`) that publishes bind, completion, lease, and fairness metrics for the Governance dashboard.
- A `/metrics` endpoint on the extender with a dependency-free Prometheus text registry (`pkg/metrics`).
- A cumulative fairness allocator (`pkg/ledger`) with tests, used by the ledger demo.
- The release workflow signs the checksums file and attaches the SBOM and signature bundles to the release.
- Redesigned Grafana dashboards with shared navigation, node/card/tenant variables, thresholds, descriptions, and drill-down links.
- Metrics contract, dashboard guide, and a split between extender-backed and core-exporter alerts.
- A reclaim scenario: an idle lease expires and returns its capacity in one operation.
- `Executor.Reclaim`, which expires idle leases and releases their capacity to the directory.
- `make docs-check`, which ties the demo lines in the README and evidence pages to the simulator.
- Review guide, ADRs, RFC process, and maintenance policy.
- SVG diagrams for the loop, the card gap, and the lease lifecycle.
- Design review page with the claim ladder, failure modes, and open questions.

### Changed

- The gate enforces telemetry sample age through `MeasuredAtMillis` and `telemetry.max_age`; a card without a timestamp is stale when the check is on.
- The extender accepts `-max-age` and the wire `Card` carries `measured_at_millis`.
- Removed the unused `feature_gates` map and its three entries; a mechanism that is not implemented does not get a switch.
- Renamed `api/v1alpha1` to `api/protocol`.
- Renamed time fields from `...MS` to `...Millis` and the config schema version to `v1`.
- Scoring is normalized to 0..100 and clamped at both ends.
- Directory snapshots are sorted by card ID for deterministic scenarios.
- The reconcile demo prints `stock_placed` and `reconcile_placed` instead of the ambiguous `startup_failures` line.

## [0.0.1] - 2026-12-11

### Added

- Reference core with seven stage interfaces: directory, reconcile,
  feasibility, scoring, execute, lease, evaluate.
- Deterministic demos for reconciliation, interference placement, cumulative
  fairness, and the real single-GPU accounting anchor.
- HTTP extender with filter, prioritize, and preempt endpoints.
- kube-scheduler plugin scaffold, isolated behind a build tag.
- Evidence pages, skills, documentation site, and deployment skeletons.
