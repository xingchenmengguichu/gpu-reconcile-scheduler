# Gap register

> **Historical record (2026-12-28):** current scope and status are defined by
> [Project scope](../scope.md). This register retains the earlier gap closure
> record as history; it is not a current status board or a CI requirement.
>
> Status: historical register (frozen 2026-12-28) ｜ last updated: 2026-12-21.
>
> This was the gap register for the earlier planning rounds. A gap closed only when its acceptance evidence existed and was linked. The rows below are historical records, not current requirements.

## Current snapshot (2026-12-22)

- **Register:** 106 gaps — 95 `done`, 6 `blocked (owner)`, 3 `open`, 2 `in-progress`.
- **Open (3):** G-100 (P1), G-101 (P2), G-105 (P2).
- **In progress (2):** G-26 (P0, etcd/HA boundary), G-106 (P0, end-to-end flow).
- **Blocked on owner (6):** G-04 (P0), G-05 (P1), G-06 (P1), G-07 (P1), G-16 (P1), G-30 (P0).
- **Priority mix:** P0 16, P1 68, P2 22.
- **Reading rule:** the [Register](#register) table is the index; full evidence,
  next-action history, and acceptance criteria are in [Gap details](#gap-details),
  with active gaps first and done gaps after. A gap closes only when acceptance
  evidence exists and is linked; a row without an owner, gate, and test stays open.

## Status values

| Value | Meaning |
|---|---|
| `open` | Confirmed gap; no accepted evidence yet |
| `in-progress` | A branch or PR is actively closing it |
| `blocked (owner)` | Cannot proceed without an owner decision (real cluster, GPU, registry, release, security claim) |
| `done` | Acceptance evidence exists and is linked |

Priorities: **P0** correctness, security, or a blocker for the next milestone; **P1** important for a credible prototype; **P2** useful after the core gaps close.

## Register

| ID | Gap | Priority | Gate | Details | Status |
|---|---|---|---|---|---|
| G-01 | Framework adapter hooks and conversion are absent; the tagged adapter compiles and passes interface conformance | P0 | self | [details](#g-01-details) | `done` |
| G-02 | No persistence, leader election, or multi-replica consistency; restart loses leases | P0 | self | [details](#g-02-details) | `done` |
| G-03 | No 10k-card p99 or sustained-scale evidence | P1 | self | [details](#g-03-details) | `done` |
| G-04 | No real-cluster validation, even read-only | P0 | blocked (owner) | [details](#g-04-details) | `blocked (owner)` |
| G-05 | DRA driver uses synthetic devices; no real GPU, MIG, or pool-collision test | P1 | blocked (owner) | [details](#g-05-details) | `blocked (owner)` |
| G-06 | No same-workload comparison against HAMi, Volcano, Kueue, or KAI | P1 | blocked (owner) | [details](#g-06-details) | `blocked (owner)` |
| G-07 | No registry image, digest-pinned deployment, or collector release path; new releases are paused | P1 | blocked (owner) | [details](#g-07-details) | `blocked (owner)` |
| G-08 | Queue/quota admission above the device layer is absent; the Kueue boundary is prose | P2 | self | [details](#g-08-details) | `done` |
| G-09 | Capacity audit has no CLI consumer; weighted ledger is not wired | P2 | self | [details](#g-09-details) | `done` |
| G-10 | Full external security scan is incomplete | P0 | self | [details](#g-10-details) | `done` |
| G-11 | Required CI gate excludes nested DRA module, e2e, CodeQL, dependency review, Scorecard; Dependabot misses DRA; branch hygiene needs a pass | P1 | self | [details](#g-11-details) | `done` |
| G-12 | Status surfaces can go stale | P1 | self | [details](#g-12-details) | `done` |
| G-13 | Reclaim controller does not survive a restart | P1 | self | [details](#g-13-details) | `done` |
| G-14 | Preempt has a planner but no eviction API integration or transactional executor | P2 | self | [details](#g-14-details) | `done` |
| G-15 | No current assessment or living gap register | P0 | self | [details](#g-15-details) | `done` |
| G-16 | No production telemetry source (DCGM/Prometheus) or real multi-node delivery | P1 | blocked (owner) | [details](#g-16-details) | `blocked (owner)` |
| G-17 | `Scorer.Score` can return a positive score for a card with insufficient declared/measured memory, contradicting its contract | P0 | self | [details](#g-17-details) | `done` |
| G-18 | Gang `Reserve` runs gate/stale/margin/feasibility only when `gate != nil`; the unsafe path can reserve a stale card | P0 | self | [details](#g-18-details) | `done` |
| G-19 | DRA allocator generation is fixed at 1 while the publisher keeps/bumps another generation; partial prepare has no rollback | P0 | self | [details](#g-19-details) | `done` |
| G-20 | Standard extender swallows inventory errors; source audit flags a catalog-cache race and DRA pods admitted as non-GPU | P1 | self | [details](#g-20-details) | `done` |
| G-21 | Helm hardcodes margin/max-age, has no writable telemetry dir for admin ingestion, and collector defaults are demo-grade | P1 | self | [details](#g-21-details) | `done` |
| G-22 | `test/e2e/kind/run.sh` uses the default kubeconfig; a local run can act on the operator's context | P0 | self | [details](#g-22-details) | `done` |
| G-23 | Declared telemetry loses `sensitive_used_mib`; CLI `-push-url` does not append the required node query | P1 | self | [details](#g-23-details) | `done` |
| G-24 | Observability rules/dashboards query metrics only the reference exporter publishes; job label drifts from the chart | P1 | self | [details](#g-24-details) | `done` |
| G-25 | Idle reclaim used only a fixed time window; archived CUSUM idle detection and cleanup buffer were absent | P2 | self | [details](#g-25-details) | `done` |
| G-26 | Multi-replica leader election and distributed concurrent-writer fencing are absent; the journal lock, epoch, and revision guards cover one shared filesystem only | P0 | owner decision + self | [details](#g-26-details) | `in-progress` |
| G-27 | No background reclaim controller or shipped service consumes the journal/executor | P1 | self | [details](#g-27-details) | `done` |
| G-28 | Journal retains all terminal leases; no compaction/retention policy | P2 | self | [details](#g-28-details) | `done` |
| G-29 | PreFilter does not prune nodes or implement `PreFilterExtensions`; CardSource is file/static only (no DCGM/Prometheus/informer) | P2 | self | [details](#g-29-details) | `done` |
| G-30 | No real kube-scheduler cluster conformance or device enforcement | P0 | blocked (owner) | [details](#g-30-details) | `blocked (owner)` |
| G-31 | Split/multi-leg scope is archive-only in the active repository | P1 | owner decision | [details](#g-31-details) | `done` |
| G-32 | Selected archive research notes and figures are not migrated | P2 | owner decision | [details](#g-32-details) | `done` |
| G-33 | External security scan completion/certification is still open | P0 | owner sign-off | [details](#g-33-details) | `done` |
| G-34 | `pkg/ledger` target input validation is unimplemented (non-negative targets summing to 100) | P2 | self | [details](#g-34-details) | `done` |
| G-35 | Concurrent writers sharing one journal on the same host could admit from the same stale state and overwrite each other; `Store` had no cross-process lock or revision check | P0 | self | [details](#g-35-details) | `done` |
| G-36 | Automatic terminal-lease retention was not wired into the journal recovery loop | P2 | self | [details](#g-36-details) | `done` |
| G-37 | No shipped admission-serving service consumed the journal and no supported single-writer product deployment path existed | P1 | self | [details](#g-37-details) | `done` |
| G-38 | `/admit` trusted caller-supplied card capacity and measurements and could overcommit snapshot free values across sequential requests | P0 | self | [details](#g-38-details) | `done` |
| G-39 | The service had no pending reserve/activate/unreserve lifecycle or persisted activity heartbeat; active leases expired by admission age and `-idle-after=0` expired immediately | P0 | self | [details](#g-39-details) | `done` |
| G-40 | Readiness was always 200, startup did not verify journal writability, shutdown did not join the reclaim loop, journal rename lacked directory fsync, and clock rollback could persist invalid leases | P1 | self | [details](#g-40-details) | `done` |
| G-41 | Helm admission rollout could overlap two writer pods on one RWO journal PVC; journal path could escape the PVC mount; chart PVC was deleted on uninstall; auth defaulted open | P1 | self | [details](#g-41-details) | `done` |
| G-42 | Admission observability had no latency/readiness metrics, no admission alerts/runbook, and chart ServiceMonitor job label (`admission`) did not match hardcoded `job="extender"` rules | P1 | self | [details](#g-42-details) | `done` |
| G-43 | The admission service is a standalone HTTP API; the extender and kube-scheduler adapter do not call it and no client protocol/identity/bind mapping exists | P1 | self/RFC | [details](#g-43-details) | `done` |
| G-44 | The journal persists leases only; admission events, audit trail, cards, and metrics are not durable across restart | P2 | self | [details](#g-44-details) | `done` |
| G-45 | Kustomize base is extender-only and has no admission/PVC/TLS/auth parity | P2 | self | [details](#g-45-details) | `done` |
| G-46 | Audit log could grow until the shared journal PVC filled; no rotation/retention, strict per-line checks missed partial writes/trailing values, and a missing current segment could not recover sequence | P1 | self | [details](#g-46-details) | `done` |
| G-47 | Journal/audit backup and restore were manual runbook copies with no integrity manifest, automatic audit-segment handling, or overwrite/live-writer guard | P1 | self | [details](#g-47-details) | `done` |
| G-48 | Helm/kustomize could not configure named callers/tenant scoping (`-auth-config` was CLI-only) and kustomize had no TLS/probe parity | P1 | self | [details](#g-48-details) | `done` |
| G-49 | Lifecycle transitions had no `request_id` idempotency and activation/terminal clock checks did not cover `LastActiveMillis` | P1 | self | [details](#g-49-details) | `done` |
| G-50 | Extender admin listener was always plaintext HTTP and collector push had no private-CA support; TLS mode could not be configured for admin/collector | P1 | self | [details](#g-50-details) | `done` |
| G-51 | `/status` returned every tenant's leases to any authenticated caller, named callers could mutate/replay unowned legacy leases, snapshot freshness used the arrival clock after writer-lock waits, and the client truncated oversized responses into decode errors | P1 | self | [details](#g-51-details) | `done` |
| G-52 | Both Kubernetes pod converters treated restartable init sidecars as ordinary init maxima, ignored pod overhead, allowed low/zero annotations to lower a declared GPU request into the CPU-only path, disagreed on integer quantity syntax, and the card API stale gauge ignored max-age | P1 | self | [details](#g-52-details) | `done` |
| G-53 | The extender admin listener had one token for config, audit, and telemetry ingestion, so a collector credential could read audit and change configuration; Helm ServiceMonitor had no TLS CA configuration | P1 | self | [details](#g-53-details) | `done` |
| G-54 | Retention compaction deleted terminal lease `request_id` values, so a late `/admit` or `/reserve` retry created a new lease instead of replaying or conflicting | P1 | self | [details](#g-54-details) | `done` |
| G-55 | `/readyz` checked journal writability only at startup and could block on the writer lock; audit append health was invisible and maintenance audit failures were only logged | P1 | self | [details](#g-55-details) | `done` |
| G-56 | Ordinary Store operations and admission HTTP requests could wait indefinitely on a held writer lock even though `/readyz` was bounded; a busy reclaim pass could fail the service loop | P1 | self | [details](#g-56-details) | `done` |
| G-57 | Adapter local mode had no within-cycle Reserve idempotency and exposed no way to complete or reclaim local leases, while remote mode relied on request-id replay alone | P2 | self | [details](#g-57-details) | `done` |
| G-58 | The upstream comparison protocol had only a JSON schema and an empty result table; no executable validator checked manifest fields, pins, or the workload digest | P2 | self | [details](#g-58-details) | `done` |
| G-59 | Audit rotation retained plain JSONL only, with no optional compression for PVC growth control, and backup/restore could not preserve compressed segments | P2 | self | [details](#g-59-details) | `done` |
| G-60 | Concurrent mixed admission HTTP lifecycle under one writer had no reproducible load harness, invariant checks, or evidence page | P2 | self | [details](#g-60-details) | `done` |
| G-61 | Restore double-counted active leases already reflected in a fresh snapshot, `recover -idle-after=0` expired every live lease, a running Store accepted older same-epoch revisions, and backup restore was non-transactional with stale audit segments/marker gaps | P1 | self | [details](#g-61-details) | `done` |
| G-62 | Compressed audit rotation could leave an unrecoverable plain/gzip duplicate after a crash, and create idempotency ignored admit-vs-reserve operation and priority/deadline fields | P1 | self | [details](#g-62-details) | `done` |
| G-63 | Remote adapter Reserve was not retry-safe (timestamp/card string in request id), failed abort dropped the lease id, remote pending leases were invisible to Filter/Score, and quantity conversion could overflow before exactness checks | P1 | self | [details](#g-63-details) | `done` |
| G-64 | DRA recovery overwrote multi-device CDI specs per device, unprepare ignored state-removal failures, publisher treated AlreadyExists as success, preempt trusted caller victim accounting, and gang accepted malformed card counters/placement nodes | P1 | self | [details](#g-64-details) | `done` |
| G-65 | Helm PrometheusRule lacked the recording rules its dashboards query, admin bind/TLS failures were only logged and caller-supplied X-Operator was trusted, admission-load did not enforce all pre-registered criteria in the runner, and upstream validation accepted arbitrary protocol sizes/runs/metrics | P2 | self | [details](#g-65-details) | `done` |
| G-66 | Kubernetes dependency/version pins are incoherent across components (adapter k8s v0.35.12, DRA v0.32.0, kind nodes/scheduler pins, chart kubeVersion) with no tested compatibility matrix | P1 | self/CI (live conformance still owner G-30) | [details](#g-66-details) | `done` |
| G-67 | Static observability assets existed but no live-stack run or evidence page was recorded | P2 | self/environment | [details](#g-67-details) | `done` |
| G-68 | Input and persistence boundaries accepted overflowing or inconsistent memory splits and malformed JSON; extender admin accepted negative card timestamps; CLI telemetry validated push options after writing output and followed redirects | P1 | self | [details](#g-68-details) | `done` |
| G-69 | Preempt execution trusted caller-supplied `req.Card` and accepted duplicate or negative victim metadata; gang accepted inconsistent memory counters and nil executors; extender restore could overflow extreme victim sums | P1 | self | [details](#g-69-details) | `done` |
| G-70 | DRA state/CDI persistence lacked fsync and strict validation, changed claim entries were not updated, server lifecycle calls could race or panic on nil claim getter/claim, and publisher/slice comparison was map-order or count dependent | P1 | self | [details](#g-70-details) | `done` |
| G-71 | Admission readiness ignored configured CardSource failures, VerifyBackup ignored unexpected files, CreateBackup `-force` left stale managed artifacts or could touch unrelated files, and RestoreBackup could map colliding target/marker/lock/audit-segment paths | P1 | self | [details](#g-71-details) | `done` |
| G-72 | Adapter Unreserve returned early after a lost remote Reserve response (empty LeaseID) leaving a live pending lease; `.dockerignore` omitted secret/private paths; Helm collector lacked non-root/seccomp defaults; G-67 finding text was stale | P1 | self | [details](#g-72-details) | `done` |
| G-73 | DRA core allocator accepted idempotent replays with a changed PodUID or supplied generation, and ReplacePool allowed a pool to move to another node | P1 | self | [details](#g-73-details) | `done` |
| G-74 | Config/caller loaders accepted trailing non-EOF JSON, extender HTTP handlers accepted multiple JSON values, and MCP accepted age overflow and inconsistent card splits/forms | P1 | self | [details](#g-74-details) | `done` |
| G-75 | Telemetry CSV output accepted malformed forms/memory/slice counts and snapshot writes lacked directory sync; extender card validation could overflow, standard catalog froze future staleness, and admin ingest could overwrite newer samples | P1 | self | [details](#g-75-details) | `done` |
| G-76 | Capacity audit missed malformed cards/base and lease overflow/node mismatches; directory Release could leave out-of-range counters; gang Reserve accepted duplicate/empty pod IDs; nil recorders could panic; remainder retention timestamp/pruning, Takeover rollback, negative Reclaim window, backup manifest bounds and Windows/symlink restore paths had edge gaps | P1 | self | [details](#g-76-details) | `done` |
| G-77 | Admission client followed redirects/accepted unsafe base URLs and empty/unknown responses; HTTP write timeout could truncate allowed operation waits; unbounded identifiers could poison audit lines; create replay compared payload before caller ownership | P1 | self | [details](#g-77-details) | `done` |
| G-78 | Adapter effectiveCards ignored active leases started at/after the card sample and dropped remote active tracking after PreBind; sidecar init peak undercounted init containers after sidecars | P1 | self | [details](#g-78-details) | `done` |
| G-79 | Deployment/observability audit residuals: Helm collector with `telemetry.snapshotPath` plus default admin push renders a dead ingestion endpoint; extender Deployment uses default RollingUpdate; Helm/serve admission path checks do not clean paths or reject journal-lock/marker/audit-segment collisions; chart/version guards miss container securityContext fields and admission kustomize tag; DRA DaemonSet/e2e scheduler lack non-root/seccomp securityContext | P2 | self | [details](#g-79-details) | `done` |
| G-80 | DRA restart publishes a new generation before Recover, drops old-generation state/CDI entries, and can free a device still injected in a running pre-restart container; restart e2e only checks pre-existing host CDI specs | P1 | self | [details](#g-80-details) | `done` |
| G-81 | Transactional preemption rollback restores a whole lease snapshot without a shared executor transaction lock, so concurrent lifecycle work can be overwritten; journal save returns post-rename directory-fsync failure as an ordinary error while disk already contains the commit | P1 | self | [details](#g-81-details) | `done` |
| G-82 | Admission path validation allowed overlapping snapshot/journal/audit/auth/TLS paths and placement node mismatches across lease, executor, restore, and plugin paths | P1 | self | [details](#g-82-details) | `done` |
| G-83 | Compressed audit rotation removed the plain segment before syncing the renamed gzip directory entry; backup discovery and rotation ranges disagreed on case-folded names and sparse segments, and a `.gz` current audit path could be opened | P1 | self | [details](#g-83-details) | `done` |
| G-84 | Admission create replay required resolving the snapshot card source before reaching the store, so a transient snapshot outage hid an already-committed request; a named caller could use the reserved `default` identity and inherit shared-token admin leases | P1 | self | [details](#g-84-details) | `done` |
| G-85 | Executor and lease in-memory paths accepted negative/regressing clocks that restore rejected; IdleCUSUM Observe inverted the executor lock order and retained stale state after external termination; preemption rollback kept reclaimed/evict accounting | P1 | self | [details](#g-85-details) | `done` |
| G-86 | `trust.Check` accepted negative/duplicate/overflowing live leases and wrapped arithmetic; Store/Manager create accepted empty pod IDs, negative priority/deadlines, and missing placement cards that restore validation rejects | P1 | self | [details](#g-86-details) | `done` |
| G-87 | Replay stale-window fairness counted bind ticks so an empty final window reported 0.00pp; unclamped released holds created invalid memory splits and invalid configs could panic | P1 | self | [details](#g-87-details) | `done` |
| G-88 | Experiment/CLI input contracts drifted: upstream manifest validator did not bind `workload.csv` to the canonical/manifest path, admission-restart had a `loadErr` race, telemetry-noise ignored `-run`, measure.py hardcoded 256 MiB chunks and did not validate reserve, subcommand `-h` exited 2, help advertised `telemetry parse`, and ledger-wiring listed an unused stale window | P1 | self | [details](#g-88-details) | `done` |
| G-89 | Positive sub-millisecond `-max-age`/`-idle-after` values silently truncated to zero and disabled gates/reclaim; telemetry snapshots and extender inventories ignored unknown fields and trailing JSON | P1 | self | [details](#g-89-details) | `done` |
| G-90 | DRA DaemonSet could not write stock root-owned hostPath dirs as UID 65532; multi-node e2e counted driver pods and a sentinel pod hid the missing control-plane toleration; collector free assertion matched rejection shapes; DRA prepared-claim cache bypassed allocator replay checks | P1 | self | [details](#g-90-details) | `done` |
| G-91 | Release SBOM step skipped the DRA archive, dra-e2e path filters omitted build inputs, Helm authConfigMountPath could collide with persistence/TLS mounts and rendered an uncleaned mount path, adapter/cache docs were stale, and provenance only checked `cmd/` commands | P2 | self | [details](#g-91-details) | `done` |
| G-92 | Evidence pages could drift silently because dense CSV SHA-256 values were unpinned and admission-load/restart exact result values were only partially asserted | P2 | self | [details](#g-92-details) | `done` |
| G-93 | Core state-machine gaps: Executor Bind/Reserve/Tx deducted directory capacity before lease creation could fail on invalid Pods; preemption execution did not revalidate victim priority; trust omitted slice conservation; `ErrCommitUncertain` was a generic 500; exported `Journal.Save` bypassed writer lock/revision CAS; G-26 lacked fenced/stale/commit-uncertain observability | P1 | self | [details](#g-93-details) | `done` |
| G-94 | Remote adapter Activate/Abort reused no transition `request_id` and could mis-abort a committed active lease after a lost response/409; Unreserve replay used the cancellable caller context; partition accepted unknown/trailing JSON | P1 | self | [details](#g-94-details) | `done` |
| G-95 | Experiment/evidence defects: ledger-wiring decay ran only when pending pods existed and its endpoint metric was structurally unfalsifiable; experiment READMEs kept stale placeholders; provenance did not scan experiment docs; telemetry-noise H2 violations were not persisted; repeat artifacts, summary recomputation, scale-10k cell timeout, percentile definitions, and fairness target semantics had gaps | P1 | self | [details](#g-95-details) | `done` |
| G-96 | CI/release/packaging gaps: `ci gate` accepted any skipped job; main PR source was unchecked; release did not verify tag/VERSION/main/dev or run full gates; checksums omitted chart/OCI/SBOM; SBOM/signature checks failed open; image list was duplicated; release permissions were broad; no release dry-run; Dependabot targeted main; collector chart defaults could render an unusable image; observability smoke had no CI workflow and its compose/alert-sink path was broken | P1 | self | [details](#g-96-details) | `done` |
| G-97 | Supply-chain follow-ups: nested advisories, tag-pinned actions/base images, release-environment approvals outside repo, and slow multi-arch dry-runs | P1 | security follow-up | [details](#g-97-details) | `done` |
| G-98 | Opt-in mechanisms (`pkg/gang`, weighted `ServiceLedger`, `IdleCUSUM`, `pkg/trust`) are implemented as libraries/experiments but not consumed by the default HTTP/adapter path; “implemented” can be misread as default capability | P1 | self | [details](#g-98-details) | `done` |
| G-99 | `plugins/partition` is a placement-plan prototype without DRA ResourceSlice, CDI, device-node, MIG, or kubelet integration, while release tooling can package a partition image; the gap has no traceability row | P1 | self | [details](#g-99-details) | `done` |
| G-100 | Local deployability and admission hardening residual: kube-scheduler adapter has no standalone scheduler binary; a local HTTP `policy/v1` Eviction client/hook and a synthetic single-node kind Eviction smoke (run `50430233947`, [evidence/eviction-kind.md](../../evidence/eviction-kind.md)) exist, but no real-cluster Eviction conformance is claimed. Admission shared-token remains a superuser compatibility path | P1 | self | [details](#g-100-details) | `open` |
| G-101 | Evidence upkeep: DRA conformance page mixes a 1.35 claim with an older 1.32 log excerpt; dense repeat evidence lacks separate repeat artifact files; CSV metadata lacks commit/date/environment fields; observability live raw logs are summarized | P2 | self | [details](#g-101-details) | `open` |
| G-102 | DRA device identity and occupancy authority remain separate from telemetry/admission: `gpu-N` fake devices do not map to `<node>/card-<index>` plus optional UUID/PCI identity, and DRA claims do not consult admission/lease occupancy (or vice versa); using both paths can double-book a device | P1 | self | [details](#g-102-details) | `done` |
| G-103 | Remote/direct kube-scheduler adapter pending leases are tracked only in process memory; after restart or on another replica Filter/Score does not see pending leases from `/status`, although commit-time admission/store checks remain authoritative | P1 | self | [details](#g-103-details) | `done` |
| G-104 | `model.Card.Form` (`timeslice`/`vgpu`/`whole`) is carried but not enforced as a hard constraint by feasibility, scoring, gang, or DRA; whole-card/vGPU exclusivity can be shared through aggregate counters | P1 | self | [details](#g-104-details) | `done` |
| G-105 | Runtime configuration defaults to process-local memory and resets on restart; an optional single-writer file-backed store exists with same-host locking/revision CAS, but there is no durable multi-replica/multi-host backend, cross-process consistency, credential rotation/SSO, full per-user RBAC, or tamper-evident audit; ETag revision guards only one process | P2 | self | [details](#g-105-details) | `open` |
| G-106 | No single end-to-end path connects topology, reconciliation, lease authority, Kubernetes/DRA device binding, pod lifecycle completion, reservations, notifications, and operator feedback; the standard extender owns no leases, the framework adapter is not a deployable scheduler, and the DRA driver ignores leases | P0 | self | [details](#g-106-details) | `in-progress` |

## Gap details

Full evidence, next-action history, and acceptance text for each gap. Active
gaps appear first; done-gap details follow in ID order.

### Open, in-progress, and owner-blocked gaps

<a id="g-100-details"></a>

#### G-100 details

- **Evidence:** `test/e2e/kind/eviction.sh`; `experiments/eviction-smoke/*`;
`pkg/preempt/{transaction,eviction}.go`;
`pkg/extender/{server,admin,admin_auth,tls}.go`;
`pkg/admission/{handler,server,tls}.go`; `internal/cli/{extender,serve}.go`; Helm
chart; `docs/security/threat-model.md`; [ADR 0005](../adr/0005-local-gap-scope.md);
[ADR 0008](../adr/0008-console-roles-ownership-rate-limit-and-evidence.md);
[ADR 0009](../adr/0009-local-evidence-eviction-config-etcd.md);
[ADR 0010](../adr/0010-local-correctness-and-integration-hardening.md)

- **Next action:** 2026-12-18: added opt-in per-credential in-memory admission rate
limiting and optional static named admin roles. Local kind Eviction harness/probe reuses
`NewEvictionClient` / `NewEvictionHook` against a PDB (skips without Docker/kind; no
real kind run was claimed in this environment), optional admin `-admin-client-ca` and
admission `-client-ca` mTLS client verification, and per-node `nodes` scope for `ingest`
identities with strict validation/Helm fixtures. 2026-12-19: `e2e.yml` now tees the full
Eviction transcript plus commit/run/cluster metadata and uploads the
`kind-eviction-transcript` artifact on success or failure. GitHub-hosted kind CI run
50430233947 passed the Eviction step and uploaded the artifact (4-minute job including
cluster setup); [evidence/eviction-kind.md](../../evidence/eviction-kind.md) records the
verified result and hashes. The local host had no running Docker daemon and no `kind`,
so local repeats were skipped. Remaining: real-cluster Eviction conformance,
tamper-evident audit, cross-replica/distributed rate limits, and full RBAC; no external
security-certification claim. 2026-12-22 ADR 0024 adds strict-evidence CLI/Helm
fail-fast guards and pre-activation cleanup tests; ADR 0025 records the final
commit-time activation clock, reset Pod/claim identity safety, restart-v2 snapshot
observation, and opt-in library/local-flow-adapter two-phase boundary (no deployed
controller). These local additions do not close real-cluster Eviction conformance,
tamper-evident audit, cross-replica/distributed rate limits, or full RBAC boundaries, so
G-100 stays `open` . 2026-12-22 ADR 0026 adds delete UID-precondition and
reset-fault-matrix local evidence (fake clients/loopback only; no deployed controller or
real API server/cluster), which does not close these boundaries, so G-100 stays `open` .

- **Acceptance:** Tests/ADR for each chosen boundary

<a id="g-101-details"></a>

#### G-101 details

- **Evidence:** `evidence/dra-conformance.md`; `evidence/dense-*`;
`experiments/*/data/*`; `experiments/internal/artifactmeta/*`;
`evidence/observability-live.md`; `docs/architecture/experiment-methodology.md`;
[ADR 0005](../adr/0005-local-gap-scope.md)

- **Next action:** 2026-12-18: dense capacity and dense sensitivity runners were rerun
and genuine byte-identical repeat CSVs with pinned equality tests are checked in beside
unchanged frozen baselines; new strict `artifactmeta/v1` sidecar schema/helper and
provenance tests record SHA-256, source commit/dirty state, command/runner, and
environment for new artifacts; the k3s single-node smoke evidence page now uses
sanitized sidecar-pinned samples. 2026-12-19: DRA single/two-node workflows now capture
full transcripts plus commit/run/cluster metadata and upload artifacts (including
failure logs). GitHub-hosted kind CI run 50430233983 passed both jobs and uploaded the
artifacts, and [evidence/dra-conformance.md](../../evidence/dra-conformance.md) now
includes a verified 1.35 transcript excerpt with artifact hashes; the old 1.32 excerpt
remains labeled historical. Artifacts have 14-day retention, so durable
DRA/observability raw-log storage and retroactive metadata remain open. 2026-12-21 ADR
0021 adds clean sidecars for all refinement-wave CSV artifacts plus a
temporary-directory byte-reproduction script and CI job; ADR 0022 adds the top-level
experiment inventory/provenance classification and expands byte-reproduction to the
other deterministic runners, new `provider-profile-cdi` / `slice-accounting-e2e` /
`controller-loop` artifacts, and clean sidecars for them. Durable DRA/observability
raw-log storage and retroactive metadata remain open. 2026-12-22 ADR 0024 adds frozen
`contract-model-v5`, `contract-refinement-v2`, and `contract-closure-matrix` CSVs with
repeat bytes and clean sidecars ( `hack/verify-evidence-repro.sh` covers the
`byte-repro` artifacts in `experiments/README.md`, including `contract-refinement-v3`
); durable raw-log storage and retroactive metadata remain open. 2026-12-22 ADR 0025
adds frozen `contract-model-v6`, `contract-refinement-v4`, and
`controller-admission-restart-v2` CSVs with repeat bytes and clean sidecars. 2026-12-22
ADR 0026 adds frozen `contract-model-v7` (3 models/21 rows) and
`controller-reset-faults` (6 scenarios × 3 seeds = 18 rows) CSVs with repeat bytes and
clean sidecars; `hack/verify-evidence-repro.sh` reproduces the final 45 deterministic
artifacts. Durable raw-log storage and retroactive metadata remain open, so G-101 stays
`open` .

- **Acceptance:** Refreshed evidence files with hashes/provenance tests passing

<a id="g-105-details"></a>

#### G-105 details

- **Evidence:** `pkg/runtimeconfig/store.go`; `pkg/runtimeconfig/persist.go`;
`pkg/extender/{admin,admin_auth,server,tls}.go`; `pkg/admission/{server,tls}.go`;
`internal/cli/{extender,serve}.go`; `deploy/helm/gpu-reconcile-scheduler/*`;
`pkg/extender/ui/*`;
[ADR 0006](../adr/0006-local-identity-policy-and-archive-boundaries.md);
[ADR 0008](../adr/0008-console-roles-ownership-rate-limit-and-evidence.md);
[ADR 0009](../adr/0009-local-evidence-eviction-config-etcd.md);
[ADR 0010](../adr/0010-local-correctness-and-integration-hardening.md)

- **Next action:** 2026-12-18: console work added `/admin/overview`, optional
`If-Match` /409, audit old/new values/reason, browser-level checks/screenshots, and
read-only UI support; optional static named admin identities and named audit actors were
added with legacy token compatibility. Added optional single-writer file-backed runtime
config ( `-runtime-config-file`, Helm `admin.runtimeConfigFile` /optional PVC; strict
schema, atomic write/fsync, revision/audit continuity, fail-closed corrupt/startup
handling, file-backed overview marker; default remains in-memory), optional admin
`-admin-client-ca` and admission `-client-ca` mTLS client verification, and optional
per-node `nodes` scope for `ingest` identities. 2026-12-19: runtimeconfig file
operations now use a same-host advisory lock ( `pkg/filelock` ) and persisted revision
CAS (stale in-memory stores get `ErrRevisionConflict`; same-revision divergence/corrupt
disk fail closed; commit-uncertain and audit continuity retained); admin auth config
reloads atomically on content change and keeps previous identities on
corrupt/missing/duplicate-union reload. Remaining: multi-host/multi-replica consistency,
credential rotation/SSO, full per-user RBAC, and tamper-evident audit; no
security-certification claim. 2026-12-22 ADR 0024 adds no multi-replica config,
rotation/SSO, RBAC, or tamper-evident audit change; ADR 0025 adds no
multi-host/multi-replica consistency, credential rotation/SSO, full per-user RBAC, or
tamper-evident audit change; ADR 0026 adds no multi-host/multi-replica config,
rotation/SSO, full-per-user RBAC, or tamper-evident audit change, so G-105 stays `open`
.

- **Acceptance:** Durable/coordinated config and identity design if required; otherwise
retain documented single-writer boundary

<a id="g-26-details"></a>

#### G-26 details

- **Evidence:** `pkg/lease/journal.go`; `backends/etcd/*`;
`deploy/helm/gpu-reconcile-scheduler/templates/deployment.yaml`; `hack/verify-chart.sh`
; `plugins/kube-scheduler/{direct.go,direct_test.go,plugin.go}`;
`docs/architecture/persistence-ha.md`; `docs/rfcs/0001-leader-election-fencing.md`;
[etcd local evidence](../../evidence/etcd-ha.md); assessment §8

- **Next action:** In progress 2026-12-17: owner selected etcd v3 transactions and dual
serve/adapter deployment modes; RFC 0001 D1–D6 recorded. The root `SnapshotBackend`
contract, `backends/etcd` transactional backend with election-key/persistent-term
fencing, and `serve-etcd` command are implemented; local real-etcd tests cover lease
revocation/fencing across the full mutation matrix, takeover terms 2/3, idempotent
replay, capacity checks, and two-process HTTP failover. The Helm chart now has an opt-in
`admission.etcd` render mode (multiple replicas, no journal PVC/local audit, etcd
TLS/auth, read-only follower behavior) covered by render fixtures. The kube-scheduler
adapter direct etcd mode ( `NewWithDirectConfig` / `DirectConfig` ) is implemented with
commit-time Store capacity checks, request-ID replay, ambiguous-outcome reconciliation,
`Done` / `ErrFenced` fail-closed latching, and explicit direct completion/reclaim hooks;
fake-backend unit tests and a separate local real-etcd integration module (
`test/integration/etcd-adapter` ) cover the lifecycle, authority loss, failover, and
mixed-authority rejection. `backends/etcd` binds a prefix to one authority ( `serve` or
`adapter` ) and rejects mixed use with `ErrFenced` . 2026-12-21 ADR 0022: multi-replica
`admission.etcd` now renders PDB, preferred anti-affinity, and topology-spread fixtures,
and `TestEtcdHADrillAgainstRealEtcd` automates pause/resume leader takeover,
stale-writer fencing, and snapshot save/restore against a real local etcd v3.7.5 (local
Windows run passed; CI job runs the same script); no production backup CLI or shared
audit sink is added. Still open: owner-cluster two-replica run, TLS/ACL cluster
validation, operator etcd backup/restore workflow, and audit persistence with a shared
sink (ADR 0004 records the current boundary; RFC 0003 proposes the shared audit/snapshot
boundary). 2026-12-18 local additions: real-etcd TCP-proxy partition and concurrent
stale-writer/takeover tests, an optional local auth/ACL endpoint test, a repeatable
local harness, and a refreshed evidence page. 2026-12-19: the local harness now also
starts a TLS-only listener with ephemeral CA/server/client certificates and
`--client-cert-auth=true`, runs `TestBackendTLSConfigAgainstRealEtcd` to PASS, and
confirms a plaintext connection is rejected; `backends/etcd.New` setup is bounded by
context. Still not run: owner-cluster two-replica/TLS/ACL validation or managed-etcd
checks. The owner reported on 2026-12-17 that no writable/read-only cluster or GPU is
available and declined a validation namespace; cluster validation is blocked by owner
environment. No HA claim until RFC 0001 acceptance is complete. 2026-12-22 ADR 0024:
`contract-model-v5` commit-uncertain retry is a single-record abstraction and the
closure matrix has no etcd; owner-cluster two-replica/TLS/ACL, shared audit, and backup
boundaries are unchanged. 2026-12-22 ADR 0025 adds no etcd/HA evidence; owner-cluster
two-replica run, TLS/ACL cluster validation, operator etcd backup/restore, and shared
audit persistence remain open, so G-26 remains `in-progress` . 2026-12-22 ADR 0026 adds
no etcd/HA evidence (its delete UID-precondition model and reset fault matrix are local
fake-client/loopback checks); the owner-cluster two-replica/TLS/ACL, backup/restore, and
shared audit boundaries remain open, so G-26 remains `in-progress` .

- **Acceptance:** Owner-selected target plus tests proving a paused old leader cannot
overwrite a new leader under a real linearizable storage primitive; no HA claim until
then

<a id="g-106-details"></a>

#### G-106 details

- **Evidence:** `docs/architecture/end-to-end-flow.md`;
[ADR 0012](../adr/0012-end-to-end-closure.md); `pkg/admission`;
`plugins/kube-scheduler`; `plugins/dra-driver`; `pkg/topology`; `pkg/extender`;
`pkg/{leaseagent,placement,reservation,notify,flow}`

- **Next action:** 2026-12-19 local wave: added lease metadata + leaseagent/controller,
bounded telemetry HTTP/declared projection, placement planner, optional DRA driver
exact-device lease coupling + partition IDs + protector, reservation queue/notify
outbox/console flow card, and deterministic `flow` simulation/evidence. 2026-12-19
follow-up: ADR 0013/0014/0015 add exact device authority/DRA lease contracts, a shared
placement/reservation time-window kernel, and the single-host reservation-controller
with outbox hardening, loopback SMTP/STARTTLS tests, reservation/outbox metrics, alerts,
Operations dashboard, runbook, and a corrected auto-refreshing read-only flow panel.
2026-12-19 Phase 4: ADR 0016 adds claim_id lease binding, exact-selector
ResourceClaim/Pod builder and one-shot placement-controller, publisher
node/device/card/partition attributes, driver adoption/activation of preallocated
leases, Flow v2 multi-node/link/backfill/stale/hold-failure/loopback-SMTP evidence, and
a combined kind workflow job that passed GitHub-hosted synthetic run 50467158988 (job
155719872032: exact selector, CDI gpu-0, adopted active lease, competing claim
unallocated, unprepare release). Remaining: framework-runtime/custom-scheduler
conformance, controller chart deployment, real GPU/MIG/cluster/HA/etcd evidence, and all
owner-gated real-environment evidence. 2026-12-19 Phase 5–8 follow-up (ADR 0017):
allocation/claim/Pod UID bind transition and activation window; active exact-device
leases excluded from idle reclaim; reservation runtime creates exact ResourceClaim at
hold (claim UID bound) and Pod at start (real Pod UID bound), with authenticated
submit/cancel control endpoints and Helm/Dockerfile; driver requires
allocation/claim/Pod identity and quarantines bad prepared claims per claim; hold
windows included in commitments, active occupancy not projected away, margin parity,
decline/measure gap preservation, partition capacity checks, path-bottleneck topology
with normalized blending; reminders flush before holds, expired reminders become failed,
requeue flag, panel current-first/newest-first and source timestamps; combined kind
script extended with reservation-controller scenario and passed GitHub-hosted synthetic
run 50479995937 (job 155759774855) and final rerun 50481319134 (job 155763884026: active
`lease-2` on `gpu-0`, bound Pod UID, unprepare release). 2026-12-19 ADR 0018 adds crash
adoption by allocation ID, committed-window replay after start, Pod
observation/scheduling gate, pod-start timeout reset, active cancel through Pod deletion
and unprepare wait, live-Pod terminal-lease fail-closed, managed
activeDeadlineSeconds/non-root Pod security context, user-created Pod claim binding,
quarantine device blocking until unprepare, directory fsync, writer-locked requeue,
readiness/TLS/input/fsGroup/node-RBAC chart hardening, allowed images, configurable
selector attributes, and an offline `pkg/deviceprovider` nvidia-smi contract parser.
2026-12-21: GitHub-hosted synthetic kind run 50708508718 (job 156473439705, head commit
`88c590b` ) passed the reservation path with the new Pod security context/node RBAC;
`hack/verify-chart.sh` locks the controller inputs/TLS/readiness/RBAC/NetworkPolicy/rule
fixtures. 2026-12-21 formal/contract positioning (ADR 0019): formal-contract C1–C5 proof
sketches, verified related-work comparison, bounded executable contract model, gap
sweep, recovery comparison, gate sensitivity, and reservation ablation landed as
deterministic local checks; no real-GPU/cluster/HA/upstream evidence and no status
change. 2026-12-21 ADR 0020 opt-in refinement: terminal evidence/two-phase eviction,
activation revalidation and strict freshness/declared-channel propagation, hold-safe
planning and strict hard-end, admission/client/Helm flags, production-refined
contract-model-v2, and
binding-freshness/lifecycle-evidence/hold-safe/deadline-queue/telemetry-queue/duration-fairness/integrated-stress
evidence landed with negative/cost findings retained; legacy defaults and G-106 status
unchanged. 2026-12-21 ADR 0021 strict-enforcement integration: durable sticky terminal
evidence + lifetime bounds, activation-window and two-phase terminal-evidence
validation/snapshot persistence, reconciled unknown backend outcomes, measured-slice
opt-in channel, strict flags in etcd/Helm, evidence-aware DRA/lease-controller paths,
optional Helm lease/placement controller components, clean sidecars/repro CI + pinned
local-etcd job, and
lease-identity/slice-accounting/strict-hard-end/controller-progress/contract-model-v3
evidence landed locally; no real-provider/cluster/GPU/HA evidence and G-106 remains
in-progress. No readiness claim yet. 2026-12-21 ADR 0022: added strict offline provider
profile model (model/MIG geometry, attribute domain, CDI vendor/class mapping,
synthetic-only marker), synthetic whole-GPU/MIG CDI fixture parsing/validation, and
deterministic `provider-profile-cdi` / `slice-accounting-e2e` / `controller-loop`
evidence; real provider/NVML/NVIDIA DRA/GPU validation and framework-runtime conformance
remain owner-gated/open, and G-106 stays `in-progress` . 2026-12-22 ADR 0024: local
closure-audit P0/P1 fixes landed—reservation-controller pre-activation reset waits for
Pod deletion and refuses to delete an allocated claim (P0-1/P0-2),
`lease-controller -require-terminal-evidence` requires explicit
`-device-release-observer=pod-only`, Helm rejects inconsistent
admission/leaseController strict-evidence combinations and non- `pod-only` observers,
and admission handler comments match the opt-in measured-slice channel (P1-1). New local
deterministic evidence: `contract-model-v5` (4 models/14 rows: 4 contract arms zero
violations, 10 negative controls detected), `contract-refinement-v2` (10 rows: 6
contract, 4 legacy controls), `contract-closure-matrix` (4 scenarios × 3 seeds = 66
stage rows all pass), and `docs/architecture/contribution-and-closure.md`; all
bounded/local/synthetic, not machine-proof or real-cluster/GPU/HA/security-certification
evidence. G-106 remains `in-progress` pending framework-runtime/custom-scheduler
conformance, real device-provider/NVIDIA DRA integration, and owner-gated
real-environment evidence. 2026-12-22 ADR 0025 adds the commit-time activation clock,
reset Pod/claim UID-or-annotation identity safety, snapshot-observed
controller-admission-restart-v2, and opt-in two-phase local flow adapter (library/local
adapter only, no deployed controller); these add no framework-runtime/custom-scheduler
conformance, real device-provider/NVIDIA DRA integration, or owner-gated environment
evidence, so G-106 remains `in-progress` . 2026-12-22 ADR 0026 adds delete UID
preconditions, `contract-model-v7` (3 models/21 rows), and `controller-reset-faults` (6
scenarios × 3 seeds = 18 rows) as local fake-client/loopback evidence; these add no
framework-runtime/custom-scheduler conformance, real device-provider/NVIDIA DRA
integration, or owner-gated environment evidence, so G-106 remains `in-progress` .

- **Acceptance:** Tests/evidence for every stage plus the integrated flow; no real
cluster/GPU/HA/email external send claim

<a id="g-04-details"></a>

#### G-04 details

- **Evidence:** [Design review](../architecture/design-review.md);
[read-only validation plan](read-only-cluster-validation.md);
`deploy/rbac/read-only.yaml`

- **Next action:** Read-only procedure and RBAC template prepared; owner must approve
cluster/context/window and perform the run; no cluster writes

- **Acceptance:** Owner-approved read-only run with recorded configuration and empty
write log

<a id="g-05-details"></a>

#### G-05 details

- **Evidence:** [DRA conformance](../../evidence/dra-conformance.md); `pkg/dra` fake
lifecycle; [real-GPU DRA/MIG protocol](real-gpu-dra-mig.md)

- **Next action:** Protocol and approval checklist prepared in `real-gpu-dra-mig.md`;
real GPU backend identity is a prerequisite; owner must approve and run

- **Acceptance:** Real GPU single/multi-node conformance; MIG isolation with recorded
bundle

<a id="g-06-details"></a>

#### G-06 details

- **Evidence:** `experiments/upstream-comparison/`; `manifest.schema.json`;
`manifest_test.go`; [comparisons](../comparisons/upstream.md) empty result table

- **Next action:** Protocol pinned; manifest schema and tests keep the result table
empty until a manifest and raw bundle exist; owner must approve and run the comparison

- **Acceptance:** Result table filled with pinned versions, digests, five runs, raw
logs, manifest passing schema

<a id="g-07-details"></a>

#### G-07 details

- **Evidence:** `VERSION` 0.0.7; v0.0.7 GitHub Release published without registry push;
v0.0.6 assets include SBOMs/signatures; release workflow has no registry push;
[registry readiness](registry-readiness.md)

- **Next action:** 2026-12-17: owner approved and the repository published v0.0.7 as a
GitHub Release from annotated tag `v0.0.7` (main merge `658851c`, release workflow run
50057284912), without any registry push. The workflow builds
extender/partition/DRA-driver archives with per-image SBOMs and signs them; the
collector image remains outside the release path; digest-pinned chart support is a
future approved change. Registry image/deployment and further releases remain blocked
owner

- **Acceptance:** Owner-approved registry image and digest-pinned chart deployment;
existing and future release SBOMs/signatures verified

<a id="g-16-details"></a>

#### G-16 details

- **Evidence:** `pkg/telemetry`; collector fixture e2e;
[telemetry adapter plan](telemetry-adapter-plan.md)

- **Next action:** Adapter field mapping, validation requirements, and multi-node plan
are prepared in `telemetry-adapter-plan.md`; owner must approve and run real telemetry
collection

- **Acceptance:** Owner-approved real telemetry run; evidence page

<a id="g-30-details"></a>

#### G-30 details

- **Evidence:** `plugins/kube-scheduler/`; `plugins/dra-driver/`; design review
- **Next action:** Tagged adapter tests, kind DRA fixtures, and the local single-node
k3s real-GPU smoke pass (the smoke is local engineering evidence only); a real scheduler
cluster run, real-cluster Eviction integration (the local HTTP Eviction adapter and
synthetic kind Eviction smoke run `50430233947` are recorded under G-100), and device
identity enforcement need an approved cluster

- **Acceptance:** Owner-approved real-cluster conformance run with recorded bundle and
device assertion

### Done gaps

<a id="g-01-details"></a>

#### G-01 details

- **Evidence:** `plugins/kube-scheduler/plugin.go`; `convert.go`; `cardsource.go`;
`plugin_test.go`; `README.md`; `.github/workflows/ci.yml` `plugin module`

- **Next action:** Done: `v1.Pod` / `NodeInfo` conversion through an injected static or
snapshot `CardSource`, PreFilter validation/caching, Filter/Score/NormalizeScore,
Reserve/PreBind/Unreserve/Bind over `pkg/plugin`, rollback on failed Bind/Unreserve,
fail-closed on missing source/DRA claims. No real kube-scheduler cluster run or device
enforcement (G-30); PreFilter node pruning and live informer/DCGM source remain open
(G-29)

- **Acceptance:** k8s-tagged CI green; `plugin_test.go` / `cardsource_test.go` cover
conversion, PreFilter validation/cache, snapshot refresh/duplicates,
stale/no-source/DRA, lifecycle, pending overlay, rollback, bind failure, normalize

<a id="g-02-details"></a>

#### G-02 details

- **Evidence:** `pkg/lease/journal.go`; `pkg/lease/lock.go`;
[persistence and HA](../architecture/persistence-ha.md);
[assessment](../architecture/assessment-2026-12.md) §8

- **Next action:** Done: single-writer JSON journal with atomic replace, sequence
continuity, reload-before-admit conflict check, corrupt-journal rejection, an
ordered-handoff epoch guard ( `Store.Takeover` / `ErrFenced` ), same-host shared-journal
serialization via an advisory lock plus revision guard (G-35), and persisted lifecycle
transitions; the single-writer `serve` HTTP API and Helm admission mode consume it
(G-37); multi-host leader election and distributed fencing remain open (G-26)

- **Acceptance:** Restart preserves leases ( `TestJournalRoundTripAndSequence` ); a
second store cannot re-admit saved capacity ( `TestStoreRejectsDoubleAdmitAfterRestart`
); `TestStoreTakeoverFencesOldWriter` rejects a stale writer;
`TestStoreConcurrentAdmitSerializesAcrossStores` and `TestStoreSaveRejectsStaleRevision`
cover same-host writers; `pkg/admission` tests and local smoke cover `serve`; separate
hosts remain unsupported

<a id="g-03-details"></a>

#### G-03 details

- **Evidence:** Four microbenchmarks; dense 5,000/80;
[design review](../architecture/design-review.md) open question 4; pre-registration in
`experiments/scale-10k/README.md`; [scale-10k evidence](../../evidence/scale-10k.md);
`experiments/scale-10k/main_test.go`

- **Next action:** Done 2026-12-15: two sequential runs recorded, 1k/10k trace cells,
500-sample full-scan latency probe, trace CSVs byte-identical, H1-H4 reported (p99
1.51-2.00 ms on the recorded Windows host; trace grid 2.5 s)

- **Acceptance:** `TestFrozenCriteria` pins both trace CSVs, gate 1,000/1,000 with zero
failures at both cells, 500 samples and H2 bounds for gate/scored; latency files record
Go/OS/CPU

<a id="g-08-details"></a>

#### G-08 details

- **Evidence:** [quota boundary](../architecture/quota-boundary.md);
`test/contract/quota_boundary_test.go`

- **Next action:** Done: design record defines queue/quota vs device-layer ownership and
one-way flow; contract test verifies quota-denied workloads never call the device gate
and admitted workloads preserve device rejection reasons. No queue
controller/CRD/webhook is implemented

- **Acceptance:** `TestQuotaDeniedDoesNotReachDeviceGate`,
`TestQuotaAdmittedReachesDeviceGate`

<a id="g-09-details"></a>

#### G-09 details

- **Evidence:** `internal/cli/audit.go`; `pkg/audit`; `pkg/ledger/service.go`;
[ledger-wiring evidence](../../evidence/ledger-wiring.md)

- **Next action:** Done: read-only `audit` CLI runs A1-A4 over a JSON snapshot;
`ServiceLedger` is wired into the pre-registered `experiments/ledger-wiring`
admission-order path. No production service consumes ServiceLedger yet; H1 fairness
improvement was not supported (endpoint deviation was identical to FIFO)

- **Acceptance:** `TestAuditCommandClean` / `ReportsViolations`; `TestFrozenCriteria`
pins 120 rows, hashes, H1 negative result, equal completion, and tight deadline 1301 vs
1290

<a id="g-10-details"></a>

#### G-10 details

- **Evidence:** `scanner_enobufs` in this environment;
[scan limitations](../security/scan-limitations.md);
[threat model](../security/threat-model.md)

- **Next action:** Limitation page records the incomplete external scan, what is/is not
known, and re-run conditions; no scan report exists and no certification is claimed.
External scan completion/certification is tracked in G-33

- **Acceptance:** Explicit limitation page exists; re-run conditions documented; no
certification claim

<a id="g-11-details"></a>

#### G-11 details

- **Evidence:** [CI](../operations/ci.md);
`.github/workflows/{ci,codeql,dependency-review}.yml`; `.github/rulesets/*.json`;
`.github/dependabot.yml`; [CI contexts decision](ci-contexts-proposal.md)

- **Next action:** Done 2026-12-17: DRA module and tagged plugin are in `ci gate`;
Dependabot covers `plugins/dra-driver`; owner approved `ci gate`, `dependency review`
, and aggregate `codeql gate` as required contexts with 0 approvals solo, optional
path-filtered e2e/DRA e2e, and Scorecard outside PR contexts; workflow/ruleset files and
`hack/verify-ruleset.sh` updated; live `main` and `dev` rulesets applied via API and
verified to contain the three contexts, 0 approvals, and no bypass actors. Branch
hygiene changes remain a separate owner decision

- **Acceptance:** Nested modules green in `ci gate`; Dependabot covers all modules;
owner approves required contexts; live rulesets match repository files (verified
2026-12-17)

<a id="g-12-details"></a>

#### G-12 details

- **Evidence:** README/ROADMAP/design-review/collector rows;
`test/provenance/status_test.go`; [maintenance](maintenance.md)

- **Next action:** Docs-freshness sweep applied: ROADMAP audit/ledger/quota rows,
design-review restart/G-13 lines, branch-protection DRA module, threat-model
trust/reclaim rows; monthly scorecard/gap-register review added to maintenance

- **Acceptance:** `verify-docs`, link check, `TestStatusClaimsAreConsistent` pass;
stale-surface items corrected or explicitly deferred

<a id="g-13-details"></a>

#### G-13 details

- **Evidence:** `pkg/lease/journal.go`; `pkg/execute/restore.go`;
`internal/cli/recover.go`; [persistence and HA](../architecture/persistence-ha.md)

- **Next action:** Done: `execute.RestoreFromJournal` opens/validates the journal,
rebuilds directory occupancy, fails closed on missing/over-capacity cards, runs reclaim
before serving, and saves the post-reclaim state; `gpu-reconcile-scheduler recover`
exposes the same single-writer sequence as a CLI with text/JSON output

- **Acceptance:** `TestRestoreFromJournalReclaimsIdleAndKeepsLiveCapacity` returns idle
capacity and preserves live occupancy across two opens;
`TestRestoreFromJournalFailsClosedOnBadOccupancy` covers missing/short cards;
`TestRecoverCommandReclaimsIdlePendingAndKeepsActive` covers the CLI path. No leader election or
distributed fencing; the foreground single-writer reclaim loop is covered by G-27 and
the admission-serving API is G-37.

<a id="g-14-details"></a>

#### G-14 details

- **Evidence:** `pkg/preempt/transaction.go`; `pkg/preempt/transaction_test.go`;
[design review](../architecture/design-review.md)

- **Next action:** Done: `Execute` / `ExecuteWithHooks` preflights victims (membership,
card, active lease), evicts in plan order, binds, and restores leases/directory capacity
on partial eviction or bind failure. G-14 closed with an injected `Eviction` hook; a
local HTTP `policy/v1` Eviction client adapter was added later under G-100 with
`httptest` coverage only

- **Acceptance:** `TestExecutePreemptionSuccess`, `...PreflightRejectsInvalid`,
`...PartialEvictionRollsBack`, `...BindFailureRollsBack`

<a id="g-15-details"></a>

#### G-15 details

- **Evidence:** This page and [assessment](../architecture/assessment-2026-12.md)
- **Next action:** Publish and refresh after every batch; monthly scorecard refresh
- **Acceptance:** Both pages exist, are linked, and a refresh is scheduled

<a id="g-17-details"></a>

#### G-17 details

- **Evidence:** `pkg/scoring/scoring.go:32-41`; assessment F-01
- **Next action:** Fixed: memory checks and `TestScoreRejectsInsufficientMemory`
- **Acceptance:** Insufficient-memory card scores 0; exact-fit boundary scores above 0

<a id="g-18-details"></a>

#### G-18 details

- **Evidence:** `pkg/gang/gang.go:172-203`; assessment F-02
- **Next action:** Fixed: feasibility runs unconditionally;
`TestReserveRejectsStaleWithoutGate`

- **Acceptance:** `Reserve` rejects a stale card; `ReserveWithGate` behavior unchanged

<a id="g-19-details"></a>

#### G-19 details

- **Evidence:** `plugins/dra-driver/internal/driver/publisher.go`; `server.go`;
assessment F-03

- **Next action:** Done: allocator owns generation; publisher adopts or bumps through
`ReplacePool`; prepare rolls back allocations, CDI, and state; unprepare removes CDI
before releasing

- **Acceptance:** `TestPublisherBumpsGenerationOnDeviceChange` checks the allocator and
slice agree; `TestPrepareRollsBack*` leave no claim or spec;
`TestUnprepareKeepsClaimWhenCDIRemovalFails` proves ordering

<a id="g-20-details"></a>

#### G-20 details

- **Evidence:** `pkg/extender/standard.go`; assessment F-06
- **Next action:** Done: inventory load failures are counted (
`inventory_load_errors_total` ) and logged while meta victims still pass through;
catalog load/reload is serialized; DRA `resourceClaims` / `resources.claims` pods pass
through as unmanaged (same behavior in the standard extender and tagged adapter; ADR 0010)

- **Acceptance:** `TestStandardPreemptCountsInventoryErrors`,
`TestStandardCatalogConcurrentReloads` (race),
`TestExtenderPodPassesThroughResourceClaims`

<a id="g-21-details"></a>

#### G-21 details

- **Evidence:** `deploy/helm/gpu-reconcile-scheduler/templates/deployment.yaml`;
collector template; `hack/verify-chart.sh`; assessment F-05/F-10

- **Next action:** Done: hardcoded flags removed (config/extraArgs honor margin and
age); admin telemetryDir mounts an emptyDir and passes `-telemetry-dir`; collector
securityContext is a value; render fixtures run in CI

- **Acceptance:** `hack/verify-chart.sh` passes
default/config/extraArgs/admin/snapshotDir/snapshotPath/collector/ServiceMonitor
fixtures; `helm lint` passes

<a id="g-22-details"></a>

#### G-22 details

- **Evidence:** `test/e2e/kind/run.sh:57-78`; assessment F-04
- **Next action:** Fixed: isolated `KUBECONFIG`; existing-cluster export; temp cleanup
- **Acceptance:** Local run passed with a unique cluster; no default-context access

<a id="g-23-details"></a>

#### G-23 details

- **Evidence:** `pkg/telemetry/declared.go`; `internal/cli/telemetry.go`;
`pkg/extender/admin.go`; assessment F-07

- **Next action:** Done: `sensitive_used_mib` is accepted, validated against `used_mib`
, and round-trips; CLI appends `node=<node>` when absent, rejects a mismatch, and
requires `-node` on push

- **Acceptance:** `TestApplyDeclared`, `TestTelemetryCollectDeclaredSensitiveRoundTrip`
, `TestTelemetryCollectRejectsMismatchedPushNode`,
`TestTelemetryCollectAcceptsMatchingPushNode`

<a id="g-24-details"></a>

#### G-24 details

- **Evidence:** `deploy/prometheus/rules.yaml`; `deploy/dashboards/operations.json`;
Helm templates; `test/dashboards/parity_test.go`; assessment F-09

- **Next action:** Done: AST-backed parity test requires every shipped/referenced metric
to match `docs/operations/metrics.md` and the registry publishers; charts emit
`job="extender"` via `jobLabel` and render fixtures assert it

- **Acceptance:** `TestShippedMetricsMatchDocs`,
`TestRulesAndDashboardsReferenceShippedMetrics`, `hack/verify-chart.sh`

<a id="g-25-details"></a>

#### G-25 details

- **Evidence:** `pkg/execute/idle.go`; `pkg/execute/idle_test.go`; thesis alignment
- **Next action:** Done: opt-in `execute.IdleCUSUM` implements the CUSUM statistic
(κ=(MuHigh+MuLow)/2, h=Samples·κ, sample in 0..1), cleanup-buffer busy cancellation and
expiry, and expires through the lease claim with capacity return; fixed
`Executor.Reclaim` remains the default; no real SM source or service wiring

- **Acceptance:** `TestIdleCUSUMConstantIdleAlarmsAtSevenSamples`,
`...BusySampleDecaysWithoutImmediateReset`,
`...LowSampleAboveFixedThresholdAccumulates`, `...CleanupBufferCancelsAndExpires`,
`...RejectsInvalidInput`

<a id="g-27-details"></a>

#### G-27 details

- **Evidence:** `pkg/execute/loop.go`; `pkg/execute/service.go`;
`internal/cli/recover.go`; `internal/cli/recover_test.go`;
`pkg/execute/service_test.go`; ROADMAP

- **Next action:** Done: `execute.RecoveryService` restores a journal-backed
executor/store, reclaims on interval, persists after each reclaiming pass, invokes a
hook, and stops on context cancel; `recover -watch -interval` exposes a foreground
single-writer loop with clean interrupt shutdown. It serves no admissions and gives no
leader election/fencing

- **Acceptance:** `TestRecoveryServiceReclaimOncePersistsAndCallsHook`,
`TestRecoveryServiceReclaimOnceReportsSaveFailure`,
`TestRecoveryServiceValidationAndCancel`, `TestRecoverCommandWatchFlagValidation`; no
daemon/HA claim

<a id="g-28-details"></a>

#### G-28 details

- **Evidence:** `pkg/lease/journal.go`; `docs/architecture/persistence-ha.md`;
`pkg/lease/journal_test.go`

- **Next action:** Done: `Store.Compact(beforeMillis)` removes terminal leases whose
`EndMillis` is strictly before the cutoff, keeps live/newer leases, preserves the epoch
and `next_seq` to prevent ID reuse, and advances the revision when it rewrites the
journal; automatic retention scheduling is wired through G-36

- **Acceptance:** `TestStoreCompactRemovesOldTerminalLeasesAndPreservesSequence` covers
removal, boundary, reopen sequence, epoch preservation, and negative cutoff

<a id="g-29-details"></a>

#### G-29 details

- **Evidence:** `docs/architecture/prefilter-boundary.md`;
`plugins/kube-scheduler/plugin_test.go`; `plugins/kube-scheduler/cardsource.go`;
plugin README

- **Next action:** Done: documented deferral explains preserving per-node
`Unschedulable` reasons, avoiding duplicate incremental lifecycle state, and keeping one
admission boundary; tagged test pins nil PreFilterResult/extensions and per-node
behavior without a card source. Live DCGM/Prometheus/informer source remains owner-gated
under G-16, and real cluster conformance under G-30

- **Acceptance:** `docs/architecture/prefilter-boundary.md` decision recorded;
`TestPreFilterDoesNotPruneOrRequireCardSource` pins the boundary; live source explicitly
cross-referenced to G-16

<a id="g-31-details"></a>

#### G-31 details

- **Evidence:** `docs/architecture/assessment-2026-12.md`;
`docs/architecture/thesis-alignment-2026-12.md` §9

- **Next action:** Done 2026-12-17: owner confirmed the archive `gpu` remains frozen and
no split/multi-leg migration will be performed; active `Placement` stays one card and no
multi-leg implementation/evidence is claimed

- **Acceptance:** Owner decision recorded in thesis-alignment §9; active repo remains
archive-only with no migration approved

<a id="g-32-details"></a>

#### G-32 details

- **Evidence:** `docs/research/README.md`;
`docs/architecture/thesis-alignment-2026-12.md` §8/§9

- **Next action:** Done 2026-12-17: owner confirmed the archive remains frozen and no
per-note/figure migration will be performed; archive numbers are not promoted into
active evidence; revisit only with a new owner-approved migration and source re-check

- **Acceptance:** Owner decision recorded in thesis-alignment §9; no migration approved

<a id="g-33-details"></a>

#### G-33 details

- **Evidence:** `docs/security/scan-limitations.md`; Mimosa `scanner_enobufs`; local
govulncheck/sensitive-guard runs

- **Next action:** Done 2026-12-17: owner accepted the documented Mimosa
`scanner_enobufs` limitation and authorized local reproducible scans; govulncheck
v1.11.0 (DB 2026-12-16, Go 1.27.5) reported no vulnerabilities for root, kube-scheduler
untagged/tagged, and DRA modules, and the sensitive guard is clean. No complete external
scan or security certification is claimed

- **Acceptance:** Explicit owner-accepted limitation recorded in
`docs/security/scan-limitations.md` with local scan results and boundary

<a id="g-34-details"></a>

#### G-34 details

- **Evidence:** `pkg/ledger/ledger.go`; `pkg/ledger/ledger_test.go`;
`docs/architecture/math-model.md` §5

- **Next action:** Done: `ValidateTargets` rejects empty, non-finite, negative, or
non-100-summing targets within 1e-6; `New` keeps its historical no-error signature, and
math-model documents that untrusted callers validate first

- **Acceptance:** `TestValidateTargetsAcceptsWellFormedShares`,
`TestValidateTargetsRejectsInvalidShares`

<a id="g-35-details"></a>

#### G-35 details

- **Evidence:** `pkg/lease/journal.go`; `pkg/lease/lock.go`; `pkg/lease/lock_unix.go`
; `pkg/lease/lock_windows.go`; `pkg/lease/lock_test.go`;
`pkg/lease/lock_process_test.go`

- **Next action:** Done: `Store` operations take an advisory sibling lock and every
journal rewrite advances a `revision`; `Admit` reloads under the lock and saves only
when disk state is unchanged, while `Save` rejects stale revisions. Same-host
shared-filesystem writers serialize and cannot overwrite newer state; this is not leader
election or distributed fencing across hosts (G-26)

- **Acceptance:** `TestStoreConcurrentAdmitSerializesAcrossStores` (one winner, no
overcommit), `TestStoreSaveRejectsStaleRevision` (no stale overwrite),
`TestWriterLockBlocksAcrossProcesses` (real cross-process contention),
`TestOpenStoreAcceptsLegacyJournalWithoutRevision`

<a id="g-36-details"></a>

#### G-36 details

- **Evidence:** `pkg/execute/service.go`; `internal/cli/recover.go`;
`pkg/execute/service_test.go`; `internal/cli/recover_test.go`

- **Next action:** Done: `RecoveryService.TerminalRetentionMillis` compacts terminal
leases whose `EndMillis` is strictly before `now - retention` on each pass;
`recover -watch -retention` exposes it (default `0` disables, requires `-watch`,
rejects negative and sub-millisecond values). The loop remains foreground single-writer
and separate from the `serve` admission API (G-37), with no multi-host coordination

- **Acceptance:** `TestRecoveryServiceReclaimOnceCompactsTerminalLeases` removes an old
terminal lease and keeps the live lease; `TestRecoveryServiceValidationAndCancel`
rejects negative retention; `TestRecoverCommandWatchFlagValidation` rejects invalid flag
combinations

<a id="g-37-details"></a>

#### G-37 details

- **Evidence:** `pkg/lease/journal.go`; `pkg/admission/handler.go`;
`pkg/admission/server.go`; `internal/cli/serve.go`;
`deploy/helm/gpu-reconcile-scheduler`; `docs/architecture/persistence-ha.md`

- **Next action:** Done: `Store` adds persisted `Complete`, `Abort`, `Reclaim`, and
`Revision`; `pkg/admission` serves the admission API with gate/feasibility validation,
strict JSON, optional bearer auth/TLS; `serve` runs initial reclaim/compaction, a
background reclaim/retention loop, and graceful shutdown; Helm `admission.enabled` runs
it with a ReadWriteOnce PVC. Single-writer only; no multi-host leader
election/distributed fencing (G-26), integration with extender/plugin (G-43), durable
events (G-44), real cluster validation, or device enforcement

- **Acceptance:** `TestStoreCompleteAbortAndRevision`,
`TestStoreReclaimPersistsExpiredLeases`, `pkg/admission` lifecycle/auth/metrics tests,
`TestRunCancelsCleanly`, `TestServeRejectsInvalidFlags` /
`TestServeRejectsCorruptJournal`, `test/e2e/local/run.sh` serve path,
`hack/verify-chart.sh` admission fixtures

<a id="g-38-details"></a>

#### G-38 details

- **Evidence:** `pkg/admission/cards.go`; `pkg/admission/handler.go`;
`pkg/lease/journal.go`; `internal/cli/serve.go`; `deploy/helm/gpu-reconcile-scheduler`

- **Next action:** Done: `serve` requires `-telemetry-snapshot` or `-telemetry-dir` by
default ( `-allow-request-cards` is explicit unsafe dev-only); `/admit` and `/reserve`
resolve `card_id` / `node` from refreshed snapshots, reject duplicate/missing sources,
subtract live leases admitted after the card sample, and run gate/feasibility under
`Store.AdmitWithCheck` / `ReserveWithCheck` inside the writer lock; Helm requires a
snapshot source

- **Acceptance:** `TestSnapshotCardSourceLoadsFileAndDirectory`,
`TestAdmissionTrustedSnapshotAndSequentialCapacity`,
`TestAdmissionConcurrentCapacityUsesAtomicCheck`; local smoke uses a snapshot

<a id="g-39-details"></a>

#### G-39 details

- **Evidence:** `pkg/lease/journal.go`; `pkg/admission/handler.go`;
`internal/cli/serve.go`

- **Next action:** Done: Store adds persisted `Reserve`, `Activate`, `Unreserve`,
`MarkActive`; HTTP adds `/reserve`, `/activate`, `/unreserve`, `/heartbeat`;
heartbeat rejects clock regression; `serve -idle-after=0` disables fixed-window reclaim;
long-running clients must heartbeat

- **Acceptance:** `TestStoreReserveActivateUnreserveAndHeartbeat`,
`TestAdmissionReserveLifecycleAndHeartbeat`,
`TestServerMaintainZeroIdleDisablesReclaim`

<a id="g-40-details"></a>

#### G-40 details

- **Evidence:** `pkg/admission/server.go`; `pkg/lease/journal.go`;
`pkg/lease/sync_unix.go`; `pkg/lease/sync_other.go`; `pkg/lease/lease.go`

- **Next action:** Done: `Store.CheckWritable` startup probe; consistent/fenced-aware
`Store.Snapshot`; `/readyz` returns 503 on readiness/store errors; `Run` waits for
reclaim loop and closes on shutdown timeout; directory fsync on Unix;
non-negative/ordering clock checks and restore validation; post-commit lock release no
longer reports failure

- **Acceptance:** `TestStoreCheckWritableAndSnapshotFencing`,
`TestAdmissionReadyAndFencedStatus`, `TestRunCancelsCleanly`,
`TestRunRejectsStoreWithoutJournalPath`,
`TestStoreReserveActivateUnreserveAndHeartbeat`

<a id="g-41-details"></a>

#### G-41 details

- **Evidence:** `deploy/helm/gpu-reconcile-scheduler`;
`deploy/images/Dockerfile.extender`; `docs/getting-started/install.md`

- **Next action:** Done: admission mode sets `strategy.type: Recreate`, validates
`journalPath` under `mountPath`, requires `auth.existingSecret` or explicit
`allowUnauthenticated`, keeps chart-created PVC on uninstall, passes the trusted
snapshot source, adds admission NOTES/install instructions and fixes distroless
verification commands

- **Acceptance:** `hack/verify-chart.sh` admission fixtures (Recreate, PVC keep,
path/auth failures, snapshot path/dir, existingClaim, monitoring)

<a id="g-42-details"></a>

#### G-42 details

- **Evidence:** `pkg/admission/handler.go`;
`deploy/helm/gpu-reconcile-scheduler/templates/prometheusrule.yaml`;
`deploy/prometheus/recording.yaml`; `docs/operations/{metrics,alerting,runbook}.md`

- **Next action:** Done: `admission_request_duration_seconds` histogram and
`admission_ready` gauge; mode-aware PrometheusRule ( `AdmissionDown`,
`AdmissionNotReady`, `AdmissionErrorRateHigh` vs extender rules); admission recording
rules; metrics/alerting/runbook updated; ServiceMonitor job labels align by component

- **Acceptance:** `TestAdmissionMetrics`, `test/dashboards` parity,
`hack/verify-chart.sh` admission monitoring fixture

<a id="g-43-details"></a>

#### G-43 details

- **Evidence:** `pkg/admission/callers.go`; `pkg/admission/client`;
`pkg/lease/journal.go`; `plugins/kube-scheduler/admission.go`;
`docs/rfcs/0002-admission-service-integration.md`

- **Next action:** Done: named bearer callers with tenant allow-lists and per-lease
caller ownership; persisted `request_id` idempotent admit/reserve replay with
conflict/forbidden checks; Go admission HTTP client; optional kube-scheduler adapter
remote lease delegation ( `Reserve` → `/reserve`, `PreBind` → `/activate`, `Unreserve`
/failed bind→ `/abort`, completion by the workload client); `serve -auth-config`; RFC 0002. Single-writer only; device enforcement remains G-30

- **Acceptance:** `TestStoreAdmitWithOptionsReplaysRequestID`,
`TestStoreCallerOwnershipOnTransitions`, `TestStoreConcurrentIdempotentAdmit`,
`TestAdmissionCallerIdentityTenantAndOwnership`, `TestAdmissionRequestIDIdempotency`,
`TestLoadCallersFile`, `pkg/admission/client` tests,
`TestAdapterUsesRemoteAdmissionLifecycle`, `TestAdapterRemoteBindFailureAbortsLease`,
`TestAdapterRemoteUnreserveAbortsLease`,
`TestAdapterRemoteReserveIsIdempotentWithinCycle`, local `serve` replay smoke

<a id="g-44-details"></a>

#### G-44 details

- **Evidence:** `pkg/admission/audit.go`; `internal/cli/serve.go`;
`deploy/helm/gpu-reconcile-scheduler/values.yaml`; `docs/operations/audit-log.md`

- **Next action:** Done: optional append-only fsynced JSONL audit log (
`serve -audit-log`, Helm default `/var/lib/gpu-reconcile/events.jsonl` on the PVC)
records admit/reserve/replay/reject/lifecycle/reclaim/compact events with strict
sequence/format validation and fail-closed startup; `/status` reports `audit_sequence`;
Helm compacts terminal leases after 24h by default. Lease journal remains authoritative;
cards remain telemetry-sourced, metrics remain process-local (journal-derived lease
gauges), append failures are logged/metricked; automatic rotation was added later by
G-46/G-59

- **Acceptance:** `TestAuditLogAppendReopenAndContinue`,
`TestAuditLogRejectsCorruptLogs`, `TestAuditLogConcurrentAppend`,
`TestHandlerAuditEvents`, `TestServerMaintainRecordsReclaimAndCompactAudit`,
`TestServeRejectsCorruptAuditLog`, local `serve -audit-log` smoke,
`hack/verify-chart.sh` audit/retention fixtures

<a id="g-45-details"></a>

#### G-45 details

- **Evidence:** `deploy/kustomize/admission`; `deploy/kustomize/overlay/dev-admission`
; `hack/verify-kustomize.sh`; `docs/getting-started/install.md`

- **Next action:** Done: admission-only kustomize base and dev overlay with one replica,
`Recreate`, ReadWriteOnce PVC, snapshot ConfigMap mount, bearer Secret, audit log, and
24h retention; render fixture script wired into CI; install docs describe the path and
its single-writer/manual-PVC boundary. Helm remains the primary deployment mode; no HA
or production image claim

- **Acceptance:** `bash hack/verify-kustomize.sh` admission/overlay assertions; CI
`Kustomize render fixtures`; link checks

<a id="g-46-details"></a>

#### G-46 details

- **Evidence:** `pkg/admission/audit.go`; `pkg/admission/sync_unix.go`;
`pkg/admission/sync_other.go`; `internal/cli/serve.go`;
`deploy/helm/gpu-reconcile-scheduler/values.yaml`;
`deploy/kustomize/admission/deployment.yaml`

- **Next action:** Done: size-based JSONL rotation ( `-audit-max-bytes`,
`-audit-backups`, Helm/kustomize defaults 100 MiB/5 backups), retained `.1..N` segments
with contiguous-sequence validation across segments, recovery from newest backup when
current is missing/empty, partial-write repair/latch, stricter per-line JSON/EOF checks,
and audit-log/runbook docs. Lease journal remains authoritative; G-46 added no
compression/upload (optional gzip was added later in G-59) and backup rotation is
size-based only

- **Acceptance:** `TestAuditLogRotatesAndPreservesSequence`,
`TestAuditLogPrunesOldBackups`, `TestAuditLogRotationRecoversSequenceFromBackup`,
`TestAuditLogRotationRejectsCorruptBackup`,
`TestAuditLogConcurrentAppendDuringRotation`, `TestServeRejectsInvalidFlags`,
`hack/verify-chart.sh` / `hack/verify-kustomize.sh` rotation fixtures, local smoke
rotation

<a id="g-47-details"></a>

#### G-47 details

- **Evidence:** `pkg/admission/backup.go`; `internal/cli/backup.go`;
`internal/cli/cli.go`; `pkg/lease/lock.go`; `pkg/lease/lock_unix.go`;
`pkg/lease/lock_windows.go`; `docs/operations/runbook.md`

- **Next action:** Done: `backup create/verify/restore` CLI and library with SHA-256
manifest, journal epoch/revision and audit last-sequence cross-checks, automatic audit
`.1..N` segment discovery/continuity, atomic `0600` writes, non-empty
output/existing-target protection with `-force`, and non-blocking writer-lock probes.
Requires the writer to be stopped (probe detects concurrent transactions, not an idle
`serve` ); hashes detect corruption, not adversarial tampering

- **Acceptance:** `TestCreateVerifyRestoreBackupRoundTrip`,
`TestCreateBackupRefusesBusyWriterAndNonEmptyOutput`,
`TestVerifyBackupDetectsTampering`,
`TestRestoreBackupRefusesExistingTargetsAndBusyWriter`,
`TestCreateBackupRejectsCorruptJournalAndMissingAudit`,
`TestTryLockWriterDetectsBusyAndReleases`, CLI backup tests, local smoke backup/restore

<a id="g-48-details"></a>

#### G-48 details

- **Evidence:**
`deploy/helm/gpu-reconcile-scheduler/{values.yaml,templates/deployment.yaml,templates/NOTES.txt}`
; `deploy/kustomize/overlay/dev-admission-hardened`; `hack/verify-chart.sh`;
`hack/verify-kustomize.sh`

- **Next action:** Done: Helm `admission.authConfigSecret/key/mountPath` with mutual
exclusion against `auth.existingSecret`, extender-mode rejection, read-only Secret
mount and `-auth-config`; hardened kustomize overlay wiring named callers, TLS Secret
mounts, TLS flags and HTTPS probes/Prometheus scheme; install/kustomize docs and
fixtures. Defaults remain shared-token/HTTP unless configured; no HA

- **Acceptance:** Helm named-caller/mutual-exclusion/empty-key fixtures in
`hack/verify-chart.sh`; hardened overlay assertions in `hack/verify-kustomize.sh`;
link checks

<a id="g-49-details"></a>

#### G-49 details

- **Evidence:** `pkg/model/types.go`; `pkg/lease/journal.go`; `pkg/lease/lease.go`;
`pkg/admission/handler.go`; `pkg/admission/client/client.go`;
`docs/rfcs/0002-admission-service-integration.md`

- **Next action:** Done: persisted latest `last_transition` /
`last_transition_request_id`; `*WithOptions` / `*As` transitions replay identical
latest retry without journal write or timestamp change, reject same id for another kind
or caller, clear metadata on unkeyed transitions; activation/terminal checks reject
clocks behind `LastActiveMillis`; handler/client expose request-id transition APIs and
`NewRequestID`; audit `replay` and docs updated. Scope is the most recent keyed
transition per lease only

- **Acceptance:** `TestTransitionRequestIDReplayCompleteAndReopen`,
`TestTransitionReplayAcrossLifecycleAndClock`, `TestConcurrentDuplicateCompleteReplay`
, `TestRestoreRejectsMalformedTransitionMetadata`,
`TestAdmissionTransitionRequestIDIdempotency`,
`TestAdmissionReserveActivateReplayAndAudit`, client transition tests, local smoke
complete replay

<a id="g-50-details"></a>

#### G-50 details

- **Evidence:** `internal/cli/extender.go`; `pkg/extender/server.go`;
`internal/cli/telemetry.go`;
`deploy/helm/gpu-reconcile-scheduler/{values.yaml,templates/deployment.yaml,templates/collector.yaml}`
; `docs/operations/{control-panel,collector}.md`

- **Next action:** Done: optional `-admin-tls-cert/-admin-tls-key` (paired, require
`-admin-addr` ) and Helm `admin.tls.enabled/secretName` mount; admin TLS serves HTTPS,
default remains HTTP; collector `-push-ca <pem>` (HTTPS only) loads a private root
bundle and Helm `collector.pushCA` passes it; chart collector default URL switches to
HTTPS when admin TLS is enabled; tests/fixtures/docs. No mTLS, certificate hot-reload,
or default-on TLS claim

- **Acceptance:** `TestServeAdminTLS`, `TestRunRejectsAdminTLSFlagErrors`,
`TestExtenderRejectsInvalidAdminTLSFlags`, `TestTelemetryCollectPushCA`, chart
admin-TLS/collector-CA fixtures, link checks

<a id="g-51-details"></a>

#### G-51 details

- **Evidence:** `pkg/admission/handler.go`; `pkg/admission/client/client.go`;
`pkg/lease/journal.go`; `docs/rfcs/0002-admission-service-integration.md`

- **Next action:** Done: `/status` filters lease views and counts by named caller tenant
allow-list (shared token, empty tenant list, and unauthenticated mode keep the full
view); named callers cannot transition or replay leases with an empty legacy caller
while the shared-token admin compatibility path can; gate freshness and feasibility
re-check under the writer lock using a commit-time clock; client returns explicit
`ErrResponseTooLarge` for responses above 4 MiB. Legacy leases stay on disk without
automatic reassignment; admin compatibility path remains broad by design

- **Acceptance:** `TestAdmissionStatusScopesLeasesToCallerTenants`,
`TestAdmissionNamedCallerCannotMutateUnownedLease`,
`TestAdmissionRechecksSnapshotFreshnessAtCommit`, `TestClientReportsOversizedResponse`
, `TestStoreCallerOwnershipOnTransitions`

<a id="g-52-details"></a>

#### G-52 details

- **Evidence:** `plugins/kube-scheduler/convert.go`; `pkg/extender/standard.go`;
`pkg/extender/server.go`; `pkg/extender/{standard,server}_test.go`;
`plugins/kube-scheduler/plugin_test.go`

- **Next action:** Done: app containers plus `restartPolicy: Always` init sidecars add
to the base, regular init containers use the max rule, and `spec.overhead` is added;
GPU/gpumem annotations may raise but never lower the declared request; integer quantity
parsing agrees on common Kubernetes forms ( `1`, `1000m`, `1.0`, `1k`, binary
suffixes) in the dependency-free extender; card API `directory_stale_cards` uses the
age-aware gate predicate. Tagged plugin tests run in CI; no real cluster run or device
enforcement is claimed

- **Acceptance:** `TestFromKubePodSidecarOverheadAndAnnotationBounds`,
`TestFromKubePodQuantityForms`, `TestExtenderPodSidecarAndOverheadMatchKubernetes`,
`TestExtenderPodRejectsAnnotationsBelowRequested`,
`TestExtenderPodQuantityFormsMatchKubernetes`, `TestFilterStaleGaugeUsesGateAge`

<a id="g-53-details"></a>

#### G-53 details

- **Evidence:** `pkg/extender/admin.go`; `pkg/extender/server.go`;
`internal/cli/extender.go`;
`deploy/helm/gpu-reconcile-scheduler/{values.yaml,templates/deployment.yaml,templates/collector.yaml,templates/servicemonitor.yaml}`
; `hack/verify-chart.sh`

- **Next action:** Done: optional `-admin-ingest-token` / `EXTENDER_ADMIN_INGEST_TOKEN`
(requires `-admin-addr` ) and Helm `admin.ingestTokenKey`; `/admin/config` and
`/admin/audit` require the admin token, `/admin/telemetry` accepts the ingest token or
admin token; empty ingest token keeps single-token compatibility; collector defaults to
the ingest key when configured; ServiceMonitor renders optional `tlsConfig`; kubelet
probe trust limitation documented. No mTLS, per-node token scope, or default-on TLS
claim

- **Acceptance:** `TestAdminIngestTokenCannotManageConfigOrAudit`,
`TestExtenderRejectsInvalidAdminTLSFlags`, `hack/verify-chart.sh`
ingest-token/ServiceMonitor CA fixtures

<a id="g-54-details"></a>

#### G-54 details

- **Evidence:** `pkg/lease/journal.go`; `pkg/lease/tombstone.go`;
`pkg/admission/server.go`; `pkg/admission/handler.go`; `pkg/admission/backup_test.go`

- **Next action:** Done: removed terminal leases become bounded persisted request
tombstones (request/caller/lease/state/timestamps), validated on load and preserved
across save/takeover/backup restore; retries return `ErrRequestCompacted` /HTTP 409 (
`compacted lease` ) without creating a lease and check caller ownership;
`CompactWithOptions` prunes tombstones after an additional retention window and the
serve loop passes its clock/retention; old journals without tombstones open unchanged.
After pruning, an old id is no longer protected; tombstones cover create routes only

- **Acceptance:** `TestCompactTombstoneReplaysAsRequestCompacted`,
`TestCompactTombstoneRetentionPrunesAfterWindow`,
`TestTombstoneSurvivesSaveTakeoverAndBackupRestart`,
`TestOpenStoreRejectsInvalidTombstones`,
`TestAdmissionCreateReplayAfterCompactionConflicts`,
`TestBackupRestorePreservesCompactedRequestTombstone`

<a id="g-55-details"></a>

#### G-55 details

- **Evidence:** `pkg/lease/journal.go`; `pkg/lease/lock.go`; `pkg/admission/audit.go`
; `pkg/admission/server.go`; `pkg/admission/health_test.go`

- **Next action:** Done: `Store.CheckWritableWithin` bounds both the in-process mutex
and advisory writer lock using the existing non-blocking platform primitives and returns
`ErrWriterBusy`; `/readyz` uses it with a configurable `ReadyTimeout` (default 2s) and
checks audit health; audit log tracks last append error and broken latch, cleared by a
successful append; maintenance reclaim/compaction audit failures increment
`admission_audit_write_errors_total` through the shared registry; `/healthz` stays
liveness only. Ordinary Store operations were still unbounded when G-55 closed; G-56
adds bounded operation timeouts

- **Acceptance:** `TestCheckWritableWithinTimesOutWhenWriterLockHeld`,
`TestCheckWritableWithinTimesOutOnStoreMutex`,
`TestCheckWritableWithinDetectsCorruptJournal`,
`TestAuditHealthTracksBrokenAndTransientErrors`,
`TestServerReadinessChecksJournalAndAuditHealth`,
`TestServerReadinessTimesOutWhenWriterLockHeld`,
`TestServerMaintenanceAuditFailureIncrementsMetric`,
`TestAdmissionReadyEndpointReturns503WhenJournalCorrupt`

<a id="g-56-details"></a>

#### G-56 details

- **Evidence:** `pkg/lease/journal.go`; `pkg/admission/{handler,server}.go`;
`internal/cli/serve.go`;
`deploy/helm/gpu-reconcile-scheduler/{values.yaml,templates/deployment.yaml}`;
`deploy/kustomize/admission/deployment.yaml`

- **Next action:** Done: `Store.SetOperationTimeout` bounds in-process mutex and
advisory writer-lock waits across Snapshot, mutations, reclaim, and compaction via
existing non-blocking primitives; `ErrWriterBusy` maps to HTTP 503;
`serve -operation-timeout` defaults to 5s (0 restores indefinite waiting),
Helm/kustomize render 5s; reclaim/compaction logs and skips transient writer-busy
passes; tests cover file-lock and store-mutex timeouts, handler 503, reclaim-loop retry,
CLI/chart/kustomize flags. Store default timeout remains 0; readiness has its separate
2s probe; no HA or distributed fencing claim

- **Acceptance:** `TestStoreOperationTimeoutBoundsWriterLockWait`,
`TestStoreOperationTimeoutBoundsStoreMutexWait`,
`TestStoreOperationTimeoutRejectsNegative`,
`TestAdmissionOperationTimeoutReturnsServiceUnavailable`,
`TestServerRejectsNegativeOperationTimeout`, `TestReclaimLoopSkipsBusyWriter`,
`TestServeRejectsInvalidFlags`, chart/kustomize fixtures

<a id="g-57-details"></a>

#### G-57 details

- **Evidence:** `plugins/kube-scheduler/plugin.go`;
`plugins/kube-scheduler/{plugin,admission}_test.go`; `plugins/kube-scheduler/README.md`
; `docs/rfcs/0002-admission-service-integration.md`

- **Next action:** Done: a repeated Reserve within the same scheduling cycle reuses the
pending lease recorded in CycleState for local and remote ownership; `LocalLeases`,
`CompleteLocalLease` (idempotent released state), and `ReclaimLocalLeases` expose
in-memory local completion/reclaim; remote mode returns `ErrRemoteAdmissionLeases` for
local-only helpers; tagged tests cover local retry idempotency, completion/reclaim
validation, and remote rejection. In-memory only: no persistence, pod-completion
watcher, or real-cluster/device enforcement

- **Acceptance:** `TestLocalReserveIsIdempotentWithinCycle`,
`TestLocalLeaseCompletionAndReclaim`, `TestLocalLeaseHelpersRejectRemoteAdmission`,
`TestAdapterRemoteReserveIsIdempotentWithinCycle`,
`TestAdapterUsesRemoteAdmissionLifecycle`

<a id="g-58-details"></a>

#### G-58 details

- **Evidence:** `experiments/upstream-comparison/validate.go`;
`experiments/upstream-comparison/cmd/validate/main.go`;
`experiments/upstream-comparison/validate_test.go`;
`experiments/upstream-comparison/manifest.schema.json`;
`experiments/upstream-comparison/{README,runbook}.md`

- **Next action:** Done: dependency-free strict JSON manifest validator and offline CLI
reject unknown fields/trailing JSON, unsupported schedulers, tag-only/uppercase digests,
missing chart/hardware/workload/config/metrics/operator/rawLogs fields, negative/invalid
durations and timestamps, empty metric definitions, and a workload SHA-256 mismatch
against the supplied workload file; schema aligned for nested strictness and metric
value typing; tests cover valid/invalid manifests and schema drift; runbook uses pinned
JSON and validation command. Offline only: no cluster run, registry action, or result
claim

- **Acceptance:** `TestValidateManifestAcceptsValidJSON`,
`TestValidateManifestRejectsInvalidManifests`,
`TestValidateManifestRejectsBadEnvelopes`, `TestValidateManifestFile`,
`TestManifestSchemaMatchesStructFields`, `TestManifestSchemaHasRequiredRunFields`,
`TestUpstreamResultTableStaysEmpty`

<a id="g-59-details"></a>

#### G-59 details

- **Evidence:** `pkg/admission/audit.go`; `pkg/admission/backup.go`;
`internal/cli/serve.go`;
`deploy/helm/gpu-reconcile-scheduler/{values.yaml,templates/deployment.yaml}`;
`pkg/admission/audit_compress_test.go`; `docs/operations/audit-log.md`

- **Next action:** Done: `AuditLogOptions.Compress` and `serve -audit-compress` / Helm
`admission.auditCompress` gzip newly rotated segments as `.N.gz` while reading/shifting
existing plain segments; open/read validate gzip integrity and sequence continuity,
reject corrupt gzip and duplicate plain/gzip indexes, recover sequence from the newest
backup, and latch rotation failures; backup create/verify/restore preserve `.gz` names
and hashes; flag requires audit log and positive rotation threshold; tests cover
compressed rotation/reopen, corrupt/duplicate rejection, mixed migration, and backup
tamper; chart fixtures. Compression is not encryption, tamper-evidence, or upload

- **Acceptance:** `TestAuditLogCompressedRotationPreservesSequence`,
`TestAuditLogCompressedRotationRejectsCorruptGzipAndDuplicateForms`,
`TestAuditLogMixedPlainAndCompressedBackups`,
`TestBackupRestorePreservesCompressedAuditSegments`, `TestServeRejectsInvalidFlags`,
`hack/verify-chart.sh` compression fixtures

<a id="g-60-details"></a>

#### G-60 details

- **Evidence:**
`experiments/admission-load/{main.go,main_test.go,evidence_test.go,README.md}`;
`experiments/admission-load/data/admission-load-run1.csv`;
`experiments/admission-load/data/admission-load-run2.csv`; `evidence/admission-load.md`

- **Next action:** Done: pre-registered loopback runner drives 16 concurrent workers /
128 pods / 8 one-slot cards through admit, same-id admit replay, heartbeat, complete,
same-id complete replay with status polling and 16 KiB/4-backup audit rotation;
invariant checks enforce zero errors, two replays per pod, released-only reopened
journal, valid audit chain, and exact request accounting; two recorded runs completed
893/908 requests with 188/207 capacity conflicts retried, 256 replays, 0 errors, 128
released/0 live leases, 4 audit segments and 828/847 events in 2,145-2,191 ms (p99
242-245 ms) on the recorded Windows host; evidence page has H1-H4, boundaries, and
pinned-data tests. Synthetic single-host loopback only: no production soak, HA, GPU, or
upstream claim

- **Acceptance:** `TestAdmissionLoadInvariants`, `TestOptionsValidate`,
`TestEvidenceDataPinned`, `evidence/admission-load.md` reproduce commands

<a id="g-61-details"></a>

#### G-61 details

- **Evidence:** `pkg/execute/{restore,service}.go`; `pkg/lease/{lease,journal}.go`;
`pkg/admission/{cards,backup,restore}.go`; tests/docs

- **Next action:** Done: shared overlay predicate keeps pending leases always overlaid
and active leases overlaid only when started at/after the sample (same-ms conservatively
post-sample), avoiding double count while validating card existence/fit; zero idle-after
disables fixed-window reclaim in restore/RecoveryService; running Store rejects older
same-epoch revision while fresh OpenStore accepts restored state; backup restore
stages/fsyncs targets, refuses/removes stale audit segments only with `-force`, rolls
back runtime failures, and writes `<journal>.restore-in-progress` which
OpenStore/Journal fail closed on. Single-writer only; no HA

- **Acceptance:** `TestRestoreFromJournalDoesNotDoubleCountSnapshotActiveLease`,
`TestRestoreFromJournalAlwaysOverlaysPendingLeases`,
`TestRestoreFromJournalZeroIdleDisablesReclaim`,
`TestStoreRejectsOlderRevisionSameEpoch`, `TestOpenStoreRejectsIncompleteRestoreMarker`
, `TestEffectiveCardIncludesSameMillisecondAndPendingOverlays`,
`TestRestoreBackupRejectsStaleAuditSegmentsUnlessForced`,
`TestRestoreBackupRejectsExistingMarker`, `TestRestoreBackupRollsBackOnInstallFailure`

<a id="g-62-details"></a>

#### G-62 details

- **Evidence:** `pkg/admission/audit.go`; `pkg/admission/backup.go`;
`pkg/model/types.go`; `pkg/lease/{lease,journal}.go`; tests/docs

- **Next action:** Done: rotation atomically renames current to `.1` before optional
gzip compression; open/backup discovery heals identical plain+gzip crash pairs after
byte verification and rejects differing/corrupt pairs; leases persist create kind,
priority, and deadline and replay compares them for new leases while legacy journals
keep historical semantics; same-ms boundary fixed with overlay helper. Compression is
not encryption/tamper-evidence

- **Acceptance:** `TestAuditLogRecoversCrashDuplicatePlainAndGzip`,
`TestAuditLogRecoversCrashPlainBackupWithoutCompression`,
`TestAuditLogRejectsDifferingDuplicateAuditForms`,
`TestCreateReplayChecksOperationAndPodMetadata`, `TestLegacyJournalReplayStillWorks`,
`TestOpenStoreRejectsUnknownCreateKind`,
`TestAdmissionCreateReplayChecksOperationAndMetadata`

<a id="g-63-details"></a>

#### G-63 details

- **Evidence:** `plugins/kube-scheduler/{admission,plugin,convert}.go`;
`pkg/extender/standard.go`; tagged tests/docs

- **Next action:** Done: bounded printable-ASCII hash key written to CycleState before
ReservePod and reused on same-cycle transport retries; failed abort retains cycle lease
state for retry; this adapter's remote pending leases overlay Filter/Score until
activation/abort while cross-replica pending visibility remains the service atomic
conflict check; converter reuses extender arbitrary-precision integer parser to reject
fractional/negative/overflow identically. Tagged tests only; no real cluster or device
enforcement claim

- **Acceptance:** `TestAdapterRemoteReserveRetriesTransportFailureWithSameKey`,
`TestAdapterFailedAbortRetainsCycleStateAndRetries`,
`TestAdapterBindFailureRetainsStateUntilAbortSucceeds`,
`TestAdapterRemotePendingLeaseOverlaysFilter`,
`TestRequestIDForIsBoundedPrintableAndAttemptSpecific`,
`TestFromKubePodQuantityOverflowAndFractionRejected`,
`TestLocalUnreserveRetainsStateWhenLeaseCannotBeAborted`

<a id="g-64-details"></a>

#### G-64 details

- **Evidence:** `plugins/dra-driver/internal/driver/{server,publisher}.go`;
`pkg/preempt/transaction.go`; `pkg/gang/gang.go`; tests

- **Next action:** Done: DRA recovery groups entries per claim and writes one complete
multi-device CDI spec (removing stale specs when none remain); unprepare removes CDI
then state before releasing devices and returns a per-claim error on state failure so
retry can finish; `ClientSink.Ensure` retries create races and compares/updates the
stored slice; preempt preflight compares victim PodID/Slices/MemoryMiB/CardID with
stored leases and recomputes post-eviction gate/feasibility from actual leases; gang
rejects negative/over-limit card counters and placement/card node mismatch. Synthetic
DRA fixture only; no real-cluster/device enforcement claim

- **Acceptance:** `TestRecoverPreservesMultiDeviceCDISpec`,
`TestUnprepareStateFailureKeepsAllocationAndRetries`,
`TestClientSinkEnsureRetriesCreateRace`,
`TestExecutePreemptionRejectsVictimAccountingMismatch`,
`TestExecutePreemptionRejectsPlanInsufficientForActualLeases`,
`TestPlanPlacementsRejectsMalformedCardInventory`,
`TestReserveRejectsPlacementNodeMismatch`

<a id="g-65-details"></a>

#### G-65 details

- **Evidence:** `deploy/helm/gpu-reconcile-scheduler/templates/prometheusrule.yaml`;
`hack/verify-chart.sh`; `pkg/extender/{server,admin}.go`;
`experiments/admission-load/main.go`;
`experiments/upstream-comparison/{validate.go,manifest.schema.json}`; tests/docs

- **Next action:** Done: both Helm modes render the five scheduler recording rules and
chart/dashboard tests keep them aligned; admin listens synchronously, fails startup on
bind/TLS errors, propagates runtime listener failures, and records fixed actor `admin`
while ignoring X-Operator; admission-load enforces at least one rotated audit segment
and retries only `gate: measured_shortfall` capacity conflicts; upstream validator
enforces 4 GPUs/1 node/5 runs/six metrics unless an explicit `deviation` is recorded.
Chart-only install still needs an external Prometheus/Grafana stack; no live-stack
evidence or security certification claim

- **Acceptance:** `TestHelmPrometheusRuleIncludesRecordingRules`,
`TestAdminUpdateIgnoresOperatorHeaderForAuditActor`, `TestRunRejectsBusyAdminListener`
, `TestRunRejectsMissingAdminTLSFiles`,
`TestCapacityConflictMessageRequiresMeasuredShortfall`,
`TestRunLoadEnforcesRotationCriterion`,
`TestValidateManifestProtocolConstraintsAndDeviation`, `hack/verify-chart.sh`
recording-rule fixtures

<a id="g-66-details"></a>

#### G-66 details

- **Evidence:** `plugins/kube-scheduler/go.mod`; `plugins/dra-driver/go.mod`;
`test/e2e/{kind,dra}`; `deploy/helm/gpu-reconcile-scheduler/Chart.yaml`;
`docs/operations/ci.md`

- **Next action:** Done: both nested modules pin `k8s.io/*` v0.35.12 and DRA uses the GA
`resource.k8s.io/v1` / `dra.v1` APIs; chart `kubeVersion: ">=1.35.0-0"`; kind v0.33.0
with digest-pinned `kindest/node:v1.35.8`, kube-scheduler v1.35.8, kubectl v1.35.8;
`release.yml` runs nested/tagged module checks, Makefile adds `verify-assets` /
`verify-plugins` / `verify-all`, CodeQL analyzes root/kube-scheduler/dra-driver, and
`TestKubernetesVersionMatrix` guards the pins; kind DRA single/two-node conformance and
extender/capacity/collector e2e passed in CI on #157. Real-cluster conformance remains
G-30; no real-cluster/GPU claim

- **Acceptance:** `TestKubernetesVersionMatrix`; `ci/plugin module`, `ci/dra module`,
`dra-e2e` (single + multi-node) and `e2e` green on #157; documented matrix in
`docs/operations/ci.md`

<a id="g-67-details"></a>

#### G-67 details

- **Evidence:** `deploy/observability/docker-compose.yaml`;
`deploy/observability/admission/snapshot.json`; `hack/observability-smoke.sh`;
`hack/verify-observability.sh`; `test/observability/`; `deploy/dashboards/`;
`evidence/observability-live.md`; `.github/workflows/observability-live.yml`

- **Next action:** Done 2026-12-17: GitHub-hosted `ubuntu-latest` run
[50001436649](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/actions/runs/50001436649)
on `dev` commit `d8cd064` passed the live compose smoke: admission/exporter/extender
targets up, five recording rules loaded, 13 synthetic admission requests observed,
Grafana datasources/operations dashboard provisioned, and Alertmanager delivered a test
alert to the local alert sink. The run also includes the non-root admission volume init
and Alertmanager webhook-envelope fixes. Synthetic single-runner smoke only; no
production/SLA/HA claim

- **Acceptance:** Live-stack workflow green +
[evidence page](../../evidence/observability-live.md); static guards remain

<a id="g-68-details"></a>

#### G-68 details

- **Evidence:** `pkg/model/types.go`; `pkg/telemetry/{telemetry,declared}.go`;
`pkg/extender/admin.go`; `pkg/admission/{handler,cards}.go`; `pkg/lease/journal.go`;
`internal/cli/telemetry.go`; tests

- **Next action:** Done: shared non-overflowing memory-split predicate rejects
inconsistent card/lease snapshots; effective-card and lease admission accounting
saturates overflow-prone sums; extender admin requires one JSON object with unknown
fields rejected and rejects whitespace-padded card IDs or negative card timestamps;
declared telemetry rejects trailing JSON; CLI telemetry validates
URL/node/token/CA/timeout before reading input or writing output and disables redirects.
Local boundary tests only; no production claim

- **Acceptance:** `TestParseSnapshotRejectsOverflowingMemorySplit`,
`TestLoadDeclaredRejectsTrailingJSON`, `TestAdminUpdateRejectsMalformedJSON`,
`TestAdminTelemetryRejectsMalformedOrOverflowingSnapshots`,
`TestAdmissionRejectsOverflowingRequestCard`, `TestEffectiveCardSaturatesExtremeLeases`
, `TestStoreAdmitRejectsCapacityOverflow`,
`TestTelemetryCollectValidatesPushBeforeWritingOutput`

<a id="g-69-details"></a>

#### G-69 details

- **Evidence:** `pkg/preempt/{preempt,transaction}.go`; `pkg/gang/gang.go`;
`pkg/extender/standard.go`; tests

- **Next action:** Done: preempt resolves the authoritative directory card, rejects
missing/mismatched/invalid card capacity, duplicate request victims, negative
victim/lease resources, and recomputes post-release capacity with saturating arithmetic;
gang validates memory splits and rejects incomplete executors in
reserve/activate/unreserve; restore accounts victim releases with saturation. Synthetic
fixtures only

- **Acceptance:** `TestExecuteRejectsForgedCardBeforeEviction`,
`TestExecuteRejectsDuplicateRequestVictims`, `TestPlanRejectsOverflowingCardInventory`
, `TestPlanPlacementsRejectsInconsistentMemorySplit`,
`TestReserveAndHelpersRejectIncompleteExecutor`,
`TestRestoreCardSaturatesExtremeVictims`

<a id="g-70-details"></a>

#### G-70 details

- **Evidence:**
`plugins/dra-driver/internal/driver/{state,fsync,cdi,server,publisher}.go`; driver
tests

- **Next action:** Done: StateStore writes are chmod 0600 + file/dir fsynced, decode
strictly rejects unknown/trailing/duplicate/negative entries, and re-adding a
claim/device with changed metadata updates it; Server serializes
prepare/unprepare/recover, guards nil request/getter/claim and duplicate allocation
results; CDI writes/removals are synced and validate device names; publisher compares
canonical sorted device JSON including attributes and capacities, and `sliceEqual`
compares full contents. Synthetic DRA fixture only; no real-cluster/device enforcement
claim

- **Acceptance:** `TestStateStoreStrictValidationAndUpdate`,
`TestCDIRejectsInvalidDevices`, `TestServerConcurrentPrepareAndUnprepare`,
`TestPrepareWithoutClaimGetterOrNilClaim`,
`TestPrepareRejectsDuplicateAllocationResults`,
`TestPublisherDetectsAttributeAndOrderChanges`, `TestSliceEqualComparesDeviceContents`

<a id="g-71-details"></a>

#### G-71 details

- **Evidence:** `pkg/admission/{server,backup,restore}.go`; admission tests
- **Next action:** Done: `/readyz` probes a configured CardSource and requires at least
one card; VerifyBackup rejects unexpected entries and non-regular files; CreateBackup
`-force` removes only stale managed backup artifacts and refuses unrelated directory
entries; RestoreBackup rejects duplicate targets, journal/audit-segment namespace
collisions, marker and writer-lock collisions, and stale-segment collisions before
installation. Single-writer filesystem scope only; no HA claim

- **Acceptance:** `TestReadinessValidatesConfiguredCardSource`,
`TestVerifyBackupRejectsExtraEntries`,
`TestCreateBackupForceCleansStaleArtifactsAndRefusesUnrelatedFiles`,
`TestRestoreBackupRejectsCollidingTargets`

<a id="g-72-details"></a>

#### G-72 details

- **Evidence:** `plugins/kube-scheduler/{plugin.go,admission_test.go}`; `.dockerignore`
; `deploy/helm/gpu-reconcile-scheduler/{values.yaml,templates/collector.yaml}`;
`hack/verify-chart.sh`; `docs/operations/gap-register.md`

- **Next action:** Done: Unreserve replays the recorded CycleState `request_id` to
recover the lease and abort it when LeaseID is empty, retaining state when replay fails
and deleting after abort; `.dockerignore` excludes the local-only thesis directory,
`.env*`, key/PEM files, `.claude/`, `.zcode/`; collector DaemonSet defaults to
non-root UID 65532 with RuntimeDefault seccomp and chart render guards assert it; G-67
finding cell refreshed. Tagged adapter tests only; no real-cluster claim

- **Acceptance:** `TestAdapterUnreserveReplaysLostResponseReserveAndAborts`;
`hack/verify-chart.sh`; `ci/plugin module`

<a id="g-73-details"></a>

#### G-73 details

- **Evidence:** `pkg/dra/dra.go`; `pkg/dra/replay_invariants_test.go`
- **Next action:** Done: Allocate compares PodUID and any supplied Generation on replay;
ReplacePool rejects a node change and leaves the old pool/claims unchanged. Synthetic
fixture only; no real-cluster/device claim

- **Acceptance:** `TestAllocateReplayRejectsChangedPodAndGeneration`,
`TestReplacePoolRejectsNodeChange`

<a id="g-74-details"></a>

#### G-74 details

- **Evidence:** `pkg/config/config.go`; `pkg/admission/callers.go`;
`pkg/extender/{server,standard}.go`; `internal/mcp/mcp.go`; tests

- **Next action:** Done: Load and LoadCallersFile require one JSON value and reject
trailing bytes/errors; card and standard extender endpoints decode exactly one object
while preserving unknown-field compatibility; MCP explain_reconcile rejects age overflow
and score_cards validates memory split/form

- **Acceptance:** `TestLoadRejectsTrailingData`, `TestLoadCallersFile`,
`TestExtenderRejectsTrailingJSON`, `TestMCPRejectsOverflowAndMalformedCards`,
`TestScoreCardsValid`

<a id="g-75-details"></a>

#### G-75 details

- **Evidence:** `pkg/telemetry/{parse,telemetry,fsync}.go`; `internal/cli/telemetry.go`
; `pkg/extender/{server,standard,admin}.go`; tests

- **Next action:** Done: ParseAt validates form, positive slices/timestamp, memory
bounds and split; CLI rejects non-positive slice-count; WriteFile sets 0600 + directory
fsync; extender uses ValidMemorySplit; standard catalog parses without freezing
clock-relative staleness; admin telemetry serializes writes and rejects non-newer
samples. Synthetic telemetry only

- **Acceptance:** `TestParseAtValidatesMemoryAndOptions`,
`TestTelemetryCollectValidatesPushBeforeWritingOutput`,
`TestValidateCardRejectsOverflowingMemorySplit`,
`TestAdminTelemetryRejectsStaleSnapshot`,
`TestStandardCatalogDoesNotFreezeFutureStaleness`

<a id="g-76-details"></a>

#### G-76 details

- **Evidence:** `pkg/audit/audit.go`; `pkg/directory/directory.go`;
`pkg/execute/{execute,service}.go`; `pkg/gang/gang.go`;
`pkg/preempt/{preempt,transaction}.go`; `pkg/lease/{journal,lease}.go`;
`pkg/admission/{backup,restore}.go`; tests

- **Next action:** Done: audit rejects malformed cards/base, overflow and node mismatch;
directory Release saturates; gang reserve validates unique non-empty pod IDs;
executor/preempt recorder calls are nil-safe; Preempt Plan rejects stale cards even with
disabled gate; RecoveryService passes clock/tombstone retention; Takeover rolls back
manager/revision/epoch on save failure; negative Manager.Reclaim is a no-op; manifest
size/count bounded; restore paths resolve symlinks and fold Windows case. Local
synthetic tests only

- **Acceptance:** `TestCheckRejectsMalformedCardAndBase`,
`TestCheckDetectsLeaseOverflowAndNodeMismatch`, `TestReleaseSaturatesCapacityCounters`
, `TestRecoveryServiceRetentionUsesClockAndPrunesTombstones`,
`TestTakeoverRestoresStateOnSaveFailure`, `TestReserveRejectsDuplicateOrEmptyPodIDs`,
`TestExecutePreemptionWithoutRecorder`,
`TestVerifyBackupRejectsOversizedAuditCountBeforeAllocation`

<a id="g-77-details"></a>

#### G-77 details

- **Evidence:** `pkg/admission/client/client.go`;
`pkg/admission/{server,handler,audit}.go`; `pkg/lease/journal.go`; tests

- **Next action:** Done: client rejects userinfo/query/fragment, disables redirects and
requires one known JSON response; server write timeout covers OperationTimeout+grace;
identifiers/forms/lengths bounded, audit fields sanitized and events above 1 MiB
rejected before write; create replay checks foreign caller ownership before payload
comparison

- **Acceptance:** `TestClientRejectsInvalidConfig`, `TestClientRejectsRedirects`,
`TestClientRejectsEmptyOrUnknownJSONResponses`,
`TestWriteTimeoutCoversOperationTimeout`, `TestAuditLogRejectsOversizedEvent`,
`TestAdmissionRejectsOversizedIdentifiers`, TestStoreAdmitWithOptionsReplaysRequestID

<a id="g-78-details"></a>

#### G-78 details

- **Evidence:** `plugins/kube-scheduler/{plugin,convert}.go`;
`pkg/extender/standard.go`; tests

- **Next action:** Done: effectiveCards overlays live pending/active leases through
lease.OverlaysCardSnapshot, tracks remote active leases and prunes after newer samples;
peak mirrors max(app+all sidecars, init_i+sidecars_before_i) in both converters.
Tagged/standard tests only

- **Acceptance:** `TestAdapterRemotePendingLeaseOverlaysFilter`,
`TestFromKubePodSidecarOverheadAndAnnotationBounds`,
`TestExtenderPodSidecarAndOverheadMatchKubernetes`

<a id="g-79-details"></a>

#### G-79 details

- **Evidence:**
`deploy/helm/gpu-reconcile-scheduler/templates/{deployment,collector}.yaml`;
`internal/cli/{serve,paths}.go`;
`hack/verify-{chart,chart-version,kustomize,manifests}.sh`;
`hack/check_security_context.py`;
`deploy/kustomize/{base,overlay/dev,admission}/deployment.yaml`;
`deploy/dra/daemonset.yaml`; `deploy/images/Dockerfile.dra-driver`;
`test/e2e/kind/scheduler.yaml`; `test/e2e/dra/{run,run-multi}.sh`;
`.github/workflows/ci.yml`

- **Next action:** Done: Helm rejects collector.enabled with telemetry.snapshotPath and
the default admin pushURL; Helm and kustomize extender Deployments render Recreate;
admission paths are cleaned and Helm/serve reject
journal/audit/lock/marker/rotated-segment collisions; PyYAML-based securityContext
assertions cover Helm/kustomize/static manifests; DRA DaemonSet and e2e scheduler run
non-root UID 65532 with RuntimeDefault seccomp, read-only root filesystem, and drop ALL,
and kind DRA scripts prepare host plugin/CDI directories (later moved to a narrow init
container in G-90); version guard covers the admission kustomize tag. No
live-cluster/stack claim

- **Acceptance:** `TestServeRejectsAdmissionPathCollisions`,
`TestValidateAdmissionPaths`, `hack/verify-chart.sh`, `hack/verify-kustomize.sh`,
`hack/verify-manifests.sh`, `hack/check_security_context.py`,
`hack/verify-chart-version.sh`

<a id="g-80-details"></a>

#### G-80 details

- **Evidence:** `plugins/dra-driver/cmd/dra-driver/main.go`;
`plugins/dra-driver/internal/driver/{publisher,server}.go`; `test/e2e/dra/run.sh`;
`deploy/dra/daemonset.yaml`

- **Next action:** Done: Publisher refuses device-set changes and generation bumps while
state entries exist, and rebuilds a missing slice (for example after kubelet wipes
slices for a deregistered plugin) only at the common recorded generation when every
recorded device remains desired; mixed/zero generations or missing devices fail closed;
Refresh refuses while claims are recorded; Recover validates every entry before
allocating and fails closed on unknown device/stale generation/duplicate device while
preserving state and CDI specs; kind e2e removes host CDI specs before restart to prove
reconstruction from persisted state and patches device-count to assert fail-closed
refusal preserving state/CDI/running pods before restoring and rebuilding the slice.
Synthetic kind only

- **Acceptance:** `TestRecoverRejectsUnrecoverableEntriesAndPreservesState`,
`TestRecoverRejectsActiveGenerationMismatch`,
`TestPublisherRefusesChangesWithPreparedClaims`,
`TestPublisherPreparedStateFailClosedCases`, `test/e2e/dra/run.sh`

<a id="g-81-details"></a>

#### G-81 details

- **Evidence:** `pkg/preempt/transaction.go`; `pkg/execute/{execute,idle}.go`;
`pkg/lease/journal.go`

- **Next action:** Done: Executor mutations serialize on a transaction mutex; preemption
preflight/evict/bind/rollback runs under `WithTransaction` with Tx hooks and IdleCUSUM
expiry shares the lock; journal post-rename directory-fsync failure returns
`ErrCommitUncertain` and Store operations keep committed memory/revision and return the
observable error across
admit/transition/activate/activity/reclaim/save/compact/takeover. Capacity e2e
timestamps stay strictly monotonic

- **Acceptance:** `TestExecutePreemptionSerializesConcurrentLifecycle`,
`TestAdmitCommitUncertainKeepsCommittedLease`,
`TestTransitionAndReclaimCommitUncertainKeepState`,
`TestSaveAndCompactCommitUncertainAdvanceState`,
`TestTakeoverCommitUncertainAdoptsEpoch`

<a id="g-82-details"></a>

#### G-82 details

- **Evidence:** `internal/cli/paths.go`;
`deploy/helm/gpu-reconcile-scheduler/templates/deployment.yaml`; `pkg/lease/journal.go`
; `pkg/execute/{execute,restore}.go`; `pkg/plugin/plugin.go`; tests

- **Next action:** Done: path canonicalization rejects duplicate roles, journal
lock/restore-marker and audit-segment collisions, and snapshot-directory JSON collisions
in CLI and Helm; placement node must match the authoritative card node across admission,
bind/reserve, restore, and plugin reserve. Local/static validation only

- **Acceptance:** `TestValidateAdmissionPaths`,
`TestServeRejectsAdmissionPathCollisions`, `TestAdmitRejectsPlacementNodeMismatch`,
`TestExecutorRejectsPlacementNodeMismatch`,
`TestRestoreFromJournalRejectsPlacementNodeMismatch`,
`TestPluginReserveRejectsPlacementNodeMismatch`, `hack/verify-chart.sh`

<a id="g-83-details"></a>

#### G-83 details

- **Evidence:** `pkg/admission/{audit,backup,restore}.go`; `internal/cli/serve.go`;
tests

- **Next action:** Done: rotation and compression order directory fsyncs around
install/removal/new-current steps; OpenAuditLogWithOptions loads all discovered
contiguous segments and removes out-of-window segments; gzip-suffixed current audit
paths are rejected by CLI and package validation; crash/failure tests keep recoverable
duplicates. Local filesystem scope only

- **Acceptance:** `TestAuditCompressedRotationSyncsInstalledSegmentBeforeRemovingPlain`
, `TestAuditCompressedRotationSyncFailureLeavesRecoverableDuplicate`,
`TestAuditRotationPrunesSegmentsBeyondConfiguredBackups`,
`TestAuditOpenRejectsSparseBackupSegmentsAndGzipCurrentPath`,
`TestServeRejectsInvalidFlags`

<a id="g-84-details"></a>

#### G-84 details

- **Evidence:** `pkg/admission/{handler,callers}.go`; `pkg/lease/journal.go`; tests
- **Next action:** Done: `Store.LookupCreate` and the shared replay matcher validate
replay/caller/payload/tombstone before card resolution; handler replays committed
creates during snapshot outages; ValidateCallers rejects `default`; replay keeps
caller-before-payload ordering. Local HTTP/loopback only

- **Acceptance:** `TestAdmissionCreateReplaySurvivesSnapshotOutage`,
`TestAdmissionRequestIDIdempotency`, `TestNewHandlerRejectsInvalidCallerConfig`

<a id="g-85-details"></a>

#### G-85 details

- **Evidence:** `pkg/lease/lease.go`; `pkg/execute/{execute,idle}.go`;
`pkg/preempt/transaction_test.go`; tests

- **Next action:** Done: live mutations require non-negative non-regressing timestamps;
Observe takes the executor lock before detector state and validates clocks,
clears/prunes stale state; Tx counters/events flush only after a successful transaction
so rollbacks leave no reclaimed/evict artifacts. Synthetic fixtures only

- **Acceptance:** `TestManagerRejectsNegativeAndRegressingClocks`,
`TestExecutorRejectsNegativeAndRegressingClocks`,
`TestIdleCUSUMObserveDoesNotDeadlockWithTransactionHook`,
`TestIdleCUSUMRejectsRegressingAndNegativeClocks`,
`TestIdleCUSUMClearsStaleScoreAndBufferAfterExternalTerminal`,
`TestIdleCUSUMPrunesTerminatedLeaseStateOnSweep`, `TestExecutePreemptionSuccess`,
`TestExecutePreemptionPartialEvictionRollsBack`

<a id="g-86-details"></a>

#### G-86 details

- **Evidence:** `pkg/trust/trust.go`; `pkg/lease/{journal,lease}.go`; tests
- **Next action:** Done: trust rejects invalid/duplicate leases and uses checked
sum/abs/tolerance arithmetic; Store and Manager reject create inputs that fail restore
invariants before mutating state or opening a corrupt journal. Opt-in check and local
journal scope

- **Acceptance:** `TestNegativeAndDuplicateLeasesRejected`,
`TestCardAndLeaseArithmeticDoNotOverflow`,
`TestStoreRejectsPodsThatWouldCorruptRestore`,
`TestManagerRejectsPodsThatWouldCorruptRestore`

<a id="g-87-details"></a>

#### G-87 details

- **Evidence:** `pkg/replay/replay.go`; `pkg/scenarios`;
`experiments/{comparison-matrix,dense-capacity,dense-sensitivity,scale-10k}` data/tests;
evidence docs

- **Next action:** Done: Config.Validate and defensive normalization; releaseHold clamps
the same hold as initial cards; per-tick active tenant memory drives occupancy fairness,
empty windows return NaN and render n/a/blank; full affected grids and trace rerun,
hashes/pins and evidence pages updated without changing hypotheses; stale-window 0.00pp
claim removed. Synthetic simulation only

- **Acceptance:** `TestConfigValidateRejectsInvalidInputs`,
`TestRunConfigNormalizesInvalidInputsWithoutPanic`, `TestReleaseHoldClampsToCardMemory`
, `TestFairnessUsesActiveOccupancyNotBindTicks`,
`TestFairnessTreatsEmptyWindowAsUndefined`, `TestRunExactValues`,
`TestDenseExactValues`, `TestFrozenCriteria`

<a id="g-88-details"></a>

#### G-88 details

- **Evidence:** `experiments/upstream-comparison/validate.go`;
`experiments/admission-restart/main.go`; `experiments/telemetry-noise/main.go`;
`experiments/real-gap-anchor/measure.py`; `internal/cli/*.go`; docs/tests

- **Next action:** Done: validator requires canonical workload unless deviation recorded
and binds supplied file to manifest path; restart error reads are mutex-guarded; `-run`
must be 1 or 2; measure.py validates args and allocates exact-size chunks; flag.ErrHelp
maps to exit 0 and telemetry usage says collect; ledger docs drop the unused
stale-window claim. Offline validation only

- **Acceptance:** `TestValidateManifestFile`,
`TestValidateManifestProtocolConstraintsAndDeviation`, `TestCommandHelpExitsZero`,
`TestUsageListsTelemetryCollectNotParse`, `TestValidateRun`,
`TestAdmissionRestartInvariants`

<a id="g-89-details"></a>

#### G-89 details

- **Evidence:** `internal/cli/{serve,recover,extender,exporter}.go`;
`pkg/config/config.go`; `pkg/extender/{server,standard,inventory}.go`;
`pkg/telemetry/telemetry.go`; tests

- **Next action:** Done: CLI/config/server reject positive sub-millisecond and invalid
durations; snapshot and inventory decoders reject unknown fields and multiple JSON
values while preserving single-object strictness. Local input validation only

- **Acceptance:** `TestCLIRejectsSubMillisecondDurationBoundaries`,
`TestValidateRejectsSubMillisecondMaxAge`, `TestRunRejectsSubMillisecondMaxAge`,
`TestParseSnapshotRejectsUnknownFieldsAndTrailingValues`,
`TestLoadInventoryRejectsUnknownFieldsAndTrailingValues`

<a id="g-90-details"></a>

#### G-90 details

- **Evidence:** `plugins/dra-driver/cmd/dra-driver/{main,prepare}.go`;
`deploy/dra/{daemonset,workload}.yaml`; `pkg/dra/dra.go`;
`test/e2e/{dra/run-multi.sh,kind/collector.sh}`; tests/docs

- **Next action:** Done: prepare-host-dirs initContainer runs as narrow root with
CAP_CHOWN before non-root driver; multi-node e2e selects only labelled workload pods,
requires all three Running and per-pod device/mount logs, tolerates the control-plane
taint so allocation spans both nodes; collector requires exact success NodeNames and
rejects measured_shortfall, tolerates transient Service propagation; DRA
NodePrepareResources replays through the allocator. Synthetic kind DRA/collector
fixtures only; real GPU/DRA remains G-05/G-30

- **Acceptance:** `TestDriverPrepareReplayValidatesRequestAndGeneration`,
`TestPrepareHostDirs`, kind DRA single/two-node and collector e2e in CI

<a id="g-91-details"></a>

#### G-91 details

- **Evidence:** `.github/workflows/{release,dra-e2e}.yml`;
`deploy/helm/gpu-reconcile-scheduler/templates/deployment.yaml`; `hack/verify-chart.sh`
; docs; `test/provenance`

- **Next action:** Done: release builds and SBOMs the DRA archive with fail-closed
per-image verification; DRA workflow paths include workload Dockerfile, pkg/model,
go.mod/sum and label claim removed; Helm validates mount collisions and renders cleaned
paths with fixtures; adapter overlay, content-digest cache, and release-path docs match
code with status/provenance guards including experiment commands. No new release or
registry claim

- **Acceptance:** `TestStatusClaimsAreConsistent`, `TestDocumentCommandsExist`,
`hack/verify-chart.sh`, `TestPrepareHostDirs`

<a id="g-92-details"></a>

#### G-92 details

- **Evidence:** `experiments/{dense-capacity,dense-sensitivity}/main_test.go`;
`experiments/{admission-load,admission-restart}/evidence_test.go`;
`pkg/scenarios/scenarios_test.go`

- **Next action:** Done: dense CSV hashes are pinned; admission-load/restart exact table
values (requests, conflicts, replays, audit, latency, throughput) are asserted; dense
fairness lines pinned as n/a/0.05pp. Static committed-data pins only

- **Acceptance:** `TestFrozenCriteria`, `TestEvidenceDataPinned`,
`TestDenseExactValues`

<a id="g-93-details"></a>

#### G-93 details

- **Evidence:** `pkg/execute/execute.go`; `pkg/preempt/transaction.go`;
`pkg/trust/trust.go`; `pkg/admission/{handler,client}`; `pkg/lease/journal.go`;
`pkg/evaluate/evaluate.go`; tests; `docs/architecture/{math-model,persistence-ha}.md`;
`docs/operations/metrics.md`; `docs/rfcs/0001-leader-election-fencing.md`;
`evidence/trust-check.md`

- **Next action:** Done: create preconditions validated before `TryBind` with rollback
on zero lease; failed binds record no admitted/events; preemption revalidates victim
priority and stored-lease accounting with legacy `PrioritySet` semantics; trust checks
card slice ranges, lease capacity, and live-lease slice sum; `commit_uncertain` error
code/client/metrics; `Journal.Save` writer lock + revision CAS;
fenced/stale-writer/commit-uncertain counters and holder status; Recorder drop-oldest
ring buffer with benchmark; model docs corrected. G-26 and HA remain open

- **Acceptance:** `TestBindRejectsInvalidPodWithoutLeakingCapacity`,
`TestReserveRejectsInvalidPodWithoutLeakingCapacity`,
`TestTxBindRejectsInvalidPodWithoutLeakingCapacity`,
`TestExecuteRejectsForgedPlanWithEqualOrHigherPriorityVictim`,
`TestLeaseSliceSumMismatch`, `TestCommitUncertainErrorCodeAndMetric`,
`TestJournalSaveSerializesWithConcurrentStoreWrites`,
`TestRecorderRingPreservesChronologicalDropOldest`; `go test -race` on touched packages

<a id="g-94-details"></a>

#### G-94 details

- **Evidence:** `plugins/kube-scheduler/{admission,plugin}.go`;
`pkg/admission/client/client.go`; `plugins/partition/main.go`; tests;
`docs/rfcs/0002-admission-service-integration.md`; adapter/integration docs

- **Next action:** Done: transition request IDs are stored in `CycleData` before calls
and reused on retries (lost response/409), with bounded background contexts for
Unreserve replay/abort; partition uses strict single-object JSON decoding and explicit
help/flag exits; docs state ambiguous retries must reuse the key and remote pending
visibility is per process. No real-cluster conformance claim

- **Acceptance:** `TestAdapterPreBindRetriesSameTransitionKeyAfterLostResponseOr409`,
`TestAdapterUnreserveRetriesSameAbortKeyAfterLostResponseOr409`,
`TestAdapterRemoteUnreserveReplayUsesBoundedBackgroundTimeout`,
`TestRunRejectsUnknownAndTrailingJSON`, tagged plugin tests

<a id="g-95-details"></a>

#### G-95 details

- **Evidence:**
`experiments/{ledger-wiring,telemetry-noise,comparison-matrix,scale-10k}`;
`experiments/*/README.md`; `evidence/*.md`; `test/provenance/experiments_test.go`;
`docs/architecture/{experiment-methodology,negative-results}.md`

- **Next action:** Done: Decay runs every tick; retired endpoint metric replaced by a
post-data pre-registered active-occupancy deviation metric (H1' negative), rerun twice
with repeat files and updated hashes/evidence; stale READMEs fixed; provenance scans
experiment docs/commands; telemetry-noise persists and asserts `h2_violations=0`;
summary-from-raw recomputation tests added; scale-10k bounds the whole card cell;
percentile definitions documented/tested; fairness target vs occupancy wording aligned.
Negative result retained; no threshold silently changed

- **Acceptance:** `TestFrozenCriteria`, `TestRepeatArtifactsMatch`,
`TestSummaryRecomputedFromRaw`, `TestCellTimeoutBoundsWholeCell`,
`TestExperimentReadmesAreCurrent`, `TestExperimentCommandsAndOutputPathsExist`,
`TestPercentilesUseRoundedIndex`

<a id="g-96-details"></a>

#### G-96 details

- **Evidence:** `.github/workflows/*`; `.github/dependabot.yml`;
`.github/goreleaser.yaml`; `hack/build-images.sh`; `hack/verify-release*.sh`;
`test/release/run.sh`; `deploy/observability/docker-compose.yaml`;
`deploy/observability/prometheus/prometheus.yml`; `internal/cli/alertsink.go`;
chart/docs

- **Next action:** Done: only expected DCO non-PR skip passes; main PR source guard;
nested race/lint coverage; release tag/version/annotated/main/dev verification and full
local gate; `build-images.sh` single image source with fail-closed expected archives;
complete manifest/checksums and signature verification; split build/sign/upload
permissions + `persist-credentials: false`; release-dry-run workflow; Dependabot
targets dev; collector explicit-image fail-fast; observability-live workflow green (run
50001436649); alert-sink webhook envelope and non-root volume fixes. Action
SHA/base-image digest pinning and nested x/net advisories remain G-97; actual release
remains owner-gated G-07

- **Acceptance:** `ci gate`, `test/release/run.sh`, `TestDecodeAlertPayloadFormats`,
`TestStatusClaimsAreConsistent`,
[observability-live evidence](../../evidence/observability-live.md)

<a id="g-97-details"></a>

#### G-97 details

- **Evidence:** `.github/workflows/*`; `hack/verify-action-pins.sh`;
`hack/verify-image-pins.sh`; `deploy/images/*`; `plugins/*/go.mod`;
`docs/operations/{ci,registry-readiness}.md`; `docs/security/scan-limitations.md`

- **Next action:** Done 2026-12-17: all 79 workflow actions pinned to verified SHAs
(#202); both nested modules move to `golang.org/x/net` v0.64.0 and kube-scheduler to
otel v1.47.0/cel-go v0.30.0, with govulncheck v1.11.0 (DB 2026-12-16, Go 1.27.5) clean
for root, kube-scheduler untagged/tagged, and DRA without suppression; nested scans
enabled in `ci/lint` . All 28 scanned external image references are manifest-list digest
pinned (existing pins from run 50004734143; nine remaining from run 50042273860),
`KNOWN_UNRESOLVED` is empty, and the guard passes. `release` environment now has owner
required reviewer, self-review allowed, wait 0, admin bypass disabled. Dry-run remains
single-platform; no secure-supply-chain certification or registry push claim

- **Acceptance:** Nested govulncheck clean without suppression; verified base-image
digests; release environment approval recorded

<a id="g-98-details"></a>

#### G-98 details

- **Evidence:** `pkg/gang/*`; `pkg/ledger/*`; `pkg/execute/idle.go`; `pkg/trust/*`;
`test/contract/optin_boundary_test.go`;
`docs/architecture/{overview,requirements-traceability,math-model}.md`;
[ADR 0005](../adr/0005-local-gap-scope.md)

- **Next action:** Done 2026-12-18: ADR 0005 accepted; all four remain library/opt-in
surfaces and default service behavior is unchanged. The boundary review and contract
guard ( `TestDefaultServicePathsExcludeOptInMechanisms` ) pin that default
admission/extender/plugin/adapter/CLI paths do not import or construct `pkg/gang`,
`pkg/ledger`, `pkg/trust`, `IdleCUSUM`, or `ServiceLedger`; this is not a wiring
feature and makes no cluster/HA claim

- **Acceptance:** ADR 0005 accepted plus traceability/test links

<a id="g-99-details"></a>

#### G-99 details

- **Evidence:** `plugins/partition/README.md`; `hack/build-images.sh`;
`test/release/run.sh`; `README.md`; `docs/architecture/overview.md`;
[ADR 0005](../adr/0005-local-gap-scope.md)

- **Next action:** Done 2026-12-18: ADR 0005 accepted with planner-only scope; source,
tests, and docs remain, while the partition image was removed from
`hack/build-images.sh` and release lists/checks (partition excluded from manifests,
SBOM/signing path, and archive expectations); no runtime or device-enforcement claim

- **Acceptance:** ADR 0005 accepted plus release-list/check and README boundary tests

<a id="g-102-details"></a>

#### G-102 details

- **Evidence:** `pkg/cardownership/*`; `pkg/dra/{mapping,ownership,strict_json}.go`;
`pkg/dra/dra.go`; `pkg/admission/handler.go`; `pkg/extender/{server,standard}.go`;
`plugins/kube-scheduler/{plugin,direct}.go`;
`plugins/dra-driver/{cmd/dra-driver/main.go,internal/driver/publisher.go,README.md}`;
[ADR 0007](../adr/0007-live-lease-form-and-dra-identity.md);
[ADR 0008](../adr/0008-console-roles-ownership-rate-limit-and-evidence.md)

- **Next action:** Done 2026-12-18: optional strict `-device-map` maps DRA
`(pool, device)` to canonical card ID/UUID/PCI/form/capacity with shared identity
validation and ResourceSlice attributes; mapped changes bump generation and mapped
missing-slice rebuilds with prepared claims fail closed. Ownership manifest enforcement
is now bilateral for the static contract: DRA startup requires its cards assigned `dra`
; admission new creates reject unlisted/DRA/conflicting cards with `card_ownership`
while preserving replays; extender and adapter local/remote/direct paths restrict to
`lease` ownership; optional `-ownership-file` CLI/Helm wiring. Shared atomic occupancy
authority and real GPU/MIG remain out of scope (G-05/G-30 owner-gated)

- **Acceptance:** Mapping/ownership validation, ResourceSlice attribute/generation,
prepared-claim fail-closed, admission/extender/adapter ownership tests and legacy
no-policy parity

<a id="g-103-details"></a>

#### G-103 details

- **Evidence:** `pkg/admission/{handler.go,client/client.go}`;
`plugins/kube-scheduler/{plugin.go,direct.go,livelease.go}`;
[ADR 0007](../adr/0007-live-lease-form-and-dra-identity.md)

- **Next action:** Done 2026-12-18: `GET /live-leases` returns only pending/active
summaries to full-visibility credentials (tenant-scoped callers get 403; `/status`
unchanged); strict client `LiveLeases(ctx,node)` and opt-in adapter `HydrateLeases` /
`LeaseRefresh` merge hydrated leases through `effectiveCards` with per-node TTL cache,
lease-ID dedupe, unknown-card filtering, local-transition invalidation, direct-mode
store snapshot, and fail-closed refresh while commit-time store checks remain
authoritative; no HA or cluster claim

- **Acceptance:** Route/auth/minimization tests, client strict decode, remote/direct
cross-replica and restart hydration, activation/terminal removal, TTL failure, dedupe
and cache concurrency tests

<a id="g-104-details"></a>

#### G-104 details

- **Evidence:** `pkg/feasibility/feasibility.go`; `pkg/scoring/scoring.go`;
`pkg/scheduling/policy.go`; `pkg/gang/gang.go`; `pkg/admission/{handler,server}.go`;
`pkg/plugin/plugin.go`; `pkg/preempt/{preempt,transaction}.go`;
`pkg/extender/server.go`; `pkg/config/config.go`;
`internal/cli/{extender,serve,form_policy_test}.go`;
`plugins/kube-scheduler/{plugin,direct}.go`;
[ADR 0007](../adr/0007-live-lease-form-and-dra-identity.md)

- **Next action:** Done 2026-12-18: zero-value-compatible `FormPolicy` ( `legacy`
default, `strict` opt-in) enforces `whole` / `vgpu` as exclusive full-card leases and
rejects empty/unknown forms with reason `form_policy`; `timeslice` keeps aggregate
sharing; wired through feasibility, scoring, scheduling, gang, admission, plugin,
preempt, extender, MCP, adapter local/remote/direct Reserve, and CLI/config/Helm (
`-form-policy`, `form_policy`, `extender.formPolicy`, `admission.formPolicy` ).
Legacy/default behavior and telemetry missing-form default remain unchanged; no real
hardware claim

- **Acceptance:** `form_policy` parity/exclusivity/rollback/admission/direct/remote
tests; CLI/config/Helm validation; root/tagged plugin/DRA/etcd verification

## Change log

Each entry preserves the change set, date, PRs, closed gaps, and notes.

### Initial assessment and register

- **Date:** 2026-12-14
- **PRs:** assessment + register
- **Closed gaps:** G-15
- **Notes:** First current assessment; correctness findings added after the source audit

### Correctness fixes

- **Date:** 2026-12-14
- **PRs:** #65, #66, #67
- **Closed gaps:** G-17, G-18, G-22
- **Notes:** Scoring/gang fixes, isolated e2e kubeconfig, tagged adapter compile/test.
G-01 remains in-progress for hooks.

### Docs maintenance

- **Date:** 2026-12-14
- **PRs:** docs refresh
- **Closed gaps:** G-12 (in progress)
- **Notes:** Assessment/register status sync and docs-freshness sweep

### Persistence and DRA

- **Date:** 2026-12-15
- **PRs:** #69–#76
- **Closed gaps:** G-02, G-19
- **Notes:** Single-writer lease journal with restart/double-admit tests and RFC; DRA
allocator generation ownership, prepare rollback, unprepare ordering; CUSUM gate and
trust check opt-in; formal model/methodology; telemetry-noise evidence

### Contracts and evidence

- **Date:** 2026-12-15
- **PRs:** #77–#87
- **Closed gaps:** G-03, G-13, G-20, G-21, G-23, G-24, G-25
- **Notes:** Comparison-matrix and scale-10k evidence with frozen tests; extender
inventory/catalog/ResourceClaims fix; telemetry declared sensitive and push node; Helm
admin telemetry volume and render fixtures; metric parity guard; docs refresh and gang
boundary tests; opt-in CUSUM idle-reclaim with cleanup buffer; `RestoreFromJournal`
reclaim-before-serving. Split/multi-leg remains archive-only.

### Contracts, research, owner packets

- **Date:** 2026-12-15
- **PRs:** #90–#98
- **Closed gaps:** G-01, G-08, G-09, G-10, G-12, G-14
- **Notes:** Framework adapter hooks with tagged CI tests; ledger-wiring
pre-registration/negative result; quota boundary contract; transactional preemption with
rollback; security scan limitation and CI-context proposal; stale-surface sweep;
research corpus and negative-results index; owner-gated
read-only/telemetry/real-GPU/upstream/registry preparation packets.
G-04/G-05/G-06/G-07/G-16 remain blocked (owner); G-11 remains in-progress for owner
ruleset/context decision.

### Local smoke, PreFilter, recovery CLI

- **Date:** 2026-12-15
- **PRs:** #99–#102
- **Closed gaps:** —
- **Notes:** Cluster-free loopback smoke check in `test/e2e/local/run.sh`; adapter
PreFilter validation/cache with tagged tests; single-writer `recover` CLI wiring
`RestoreFromJournal`; remaining stale adapter/recovery prose corrected in READMEs, FAQ,
overview, roadmap, thesis alignment, and operations docs. G-04/G-05/G-06/G-07/G-16 stay
blocked (owner); G-11 stays in-progress.

### Final closeout: snapshot source, epoch guard, honesty sweep

- **Date:** 2026-12-15
- **PRs:** #103–#105
- **Closed gaps:** —
- **Notes:** Snapshot-backed adapter CardSource + rollback hardening; journal
ordered-handoff epoch guard; full docs/status sweep and explicit residual gap rows
(G-26–G-34); local-only task-book/opening-report/论文 minimal edits completed with backups
and verification. Owner-gated and external items remain explicitly open/blocked; no
security or production claim.

### Closeout follow-ups: retention, reclaim loop, ledger validation

- **Date:** 2026-12-15
- **PRs:** #106–#109
- **Closed gaps:** G-28, G-34
- **Notes:** Journal compaction with `next_seq` preservation;
deterministic/context-aware `execute.Reclaimer` loop primitive (service wiring remains
open under G-27); `ledger.ValidateTargets` helper/tests. Corrections: #107 merge
contained the reclaim loop (title/body updated) and #108 was closed as a duplicate; #109
carries the ledger validation. Local thesis full-PDF cover subtitle removed per owner
request.

### PreFilter boundary and recovery watch

- **Date:** 2026-12-15
- **PRs:** #111–#113
- **Closed gaps:** G-27, G-29
- **Notes:** PreFilter design decision + tagged test (node pruning deferred; live source
under G-16); `execute.RecoveryService` + `recover -watch` foreground single-writer
reclaim loop with persistence and clean shutdown. Compiled thesis PDFs were aligned
locally to the 53-page midterm report and later restored to the prior concise artifact
on owner request; old versions archived.

### Same-host journal writer guard

- **Date:** 2026-12-15
- **PRs:** #114
- **Closed gaps:** G-35
- **Notes:** Advisory sibling lock (Unix `flock`, Windows `LockFileEx` ) around `Store`
operations plus a monotonic journal `revision`; concurrent same-host `Admit`
serializes, stale `Save` fails closed, and legacy v1 files open unchanged. G-26 remains
open for multi-replica leader election/distributed fencing.

### Leader-election/fencing RFC

- **Date:** 2026-12-15
- **PRs:** —
- **Closed gaps:** —
- **Notes:** Draft RFC 0001 defines ownership versus fencing, the paused-leader failure
model, storage options, and the G-26 acceptance tests; no implementation or HA claim.

### Journal save fail-closed

- **Date:** 2026-12-15
- **PRs:** #116
- **Closed gaps:** —
- **Notes:** `Journal.Save` propagates existing-journal read/decode/version errors and
leaves corrupt or unknown-version files untouched;
`TestJournalSaveRejectsCorruptExistingFile` covers invalid JSON and unknown version.

### Recovery retention wiring

- **Date:** 2026-12-15
- **PRs:** —
- **Closed gaps:** G-36
- **Notes:** `RecoveryService.TerminalRetentionMillis` and `recover -watch -retention`
optionally compact old terminal leases on each pass; zero disables compaction and the
loop stays foreground single-writer.

### Single-writer admission service

- **Date:** 2026-12-15
- **PRs:** #118–#122
- **Closed gaps:** G-37
- **Notes:** Store lifecycle transitions, `pkg/admission` HTTP handler, `serve` CLI with
reclaim/retention and graceful shutdown, Prometheus metrics, and optional Helm admission
mode with ReadWriteOnce PVC; local loopback smoke and chart render fixtures cover the
path. Single-writer only; G-26 remains open.

### Admission productization hardening

- **Date:** 2026-12-16
- **PRs:** #123–#127
- **Closed gaps:** G-38, G-39, G-40, G-41, G-42
- **Notes:** Trusted snapshot card source and atomic post-snapshot capacity checks;
pending lifecycle plus heartbeat/activity and zero-idle semantics; startup writable
probe, consistent snapshots, readiness/shutdown, clock/fsync fixes; Helm Recreate/PVC
keep/path/auth validation; admission latency/ready metrics and mode-aware
alerts/runbook. Open residual gaps G-43–G-45 remain.

### Admission integration, audit, kustomize, dashboard

- **Date:** 2026-12-16
- **PRs:** #128–#131
- **Closed gaps:** G-43, G-44, G-45
- **Notes:** Named callers, tenant allow-lists, per-lease ownership, persisted
`request_id` idempotency, Go client and tagged adapter remote lease delegation (G-43);
fsynced append-only audit log with strict replay validation, CLI/Helm wiring and 24h
lease compaction default (G-44); admission kustomize base/dev overlay and CI render
fixtures (G-45); Operations dashboard admission panels and journal/audit backup runbook.
G-26 remains open for owner-selected multi-host leader election/fencing.

### Admission/ops hardening: rotation, backup, auth/TLS parity, transition replay, admin TLS

- **Date:** 2026-12-16
- **PRs:** #133–#137
- **Closed gaps:** G-46, G-47, G-48, G-49, G-50
- **Notes:** Bounded audit rotation and segment recovery (G-46); offline backup
create/verify/restore with SHA-256 manifest and writer-lock probes (G-47); Helm
named-caller auth-config and hardened kustomize TLS overlay (G-48); persisted transition
`request_id` replay and clock checks (G-49); extender admin TLS and collector private-CA
support (G-50). G-26 remains open; owner-gated items unchanged.

### Admission serving, conversion, compaction integrity, readiness

- **Date:** 2026-12-16
- **PRs:** #139–#143
- **Closed gaps:** G-51, G-52, G-53, G-54, G-55
- **Notes:** Tenant-scoped `/status`, named-caller ownership of unowned legacy leases,
commit-time snapshot freshness and explicit client response-size errors (G-51);
Kubernetes sidecar/overhead pod conversion, annotation lower-bound, quantity parity and
age-aware stale gauge (G-52); ingest-only admin credential split, Helm Secret wiring and
ServiceMonitor `tlsConfig` (G-53); bounded create-request tombstones across retention
compaction (G-54); bounded readiness writer-lock/writability probe, audit health/latch
and maintenance audit error metric (G-55). G-26 and owner-gated items remain unchanged.

### Admission lock bounds, adapter local lifecycle, manifest validator, audit compression, concurrency load

- **Date:** 2026-12-16
- **PRs:** #145–#149
- **Closed gaps:** G-56, G-57, G-58, G-59, G-60
- **Notes:** Bounded Store operation timeouts and HTTP 503 busy mapping with
reclaim-loop retry (G-56); adapter within-cycle Reserve reuse and local
completion/reclaim helpers (G-57); strict offline upstream manifest validator and CLI
(G-58); optional gzip audit rotation with mixed plain/gzip validation and backup/restore
preservation (G-59); pre-registered concurrent admission loopback load harness with two
recorded runs and pinned evidence (G-60). G-26 and owner-gated
G-04–G-07/G-11/G-16/G-30–G-33 remain unchanged.

### Audit/restore correctness, adapter lifecycle hardening, DRA/preempt/gang and observability intake

- **Date:** 2026-12-16
- **PRs:** #151–#155
- **Closed gaps:** G-61, G-62, G-63, G-64, G-65
- **Notes:** Restore overlay semantics, zero-idle disable, revision rollback guard,
staged restore rollback/marker and stale segment handling (G-61); crash-safe gzip
rotation healing and full create replay metadata (G-62); adapter bounded attempt keys,
abort-state retention, remote pending overlay and shared exact quantity parsing (G-63);
DRA multi-device recovery/unprepare/publisher race, preempt actual-lease validation and
gang inventory checks (G-64); Helm recording rules, admin bind/actor hardening,
admission-load runner criteria and upstream protocol/deviation validation (G-65).
Remaining tracked self-gated items are G-66 (Kubernetes version matrix alignment) and
G-67 (live-stack observability evidence); G-26 and owner-gated
G-04–G-07/G-11/G-16/G-30–G-33 remain unchanged.

### Kubernetes 1.35 version matrix and nested-module verification

- **Date:** 2026-12-16
- **PRs:** #157
- **Closed gaps:** G-66
- **Notes:** Both nested modules pin `k8s.io/*` v0.35.12; DRA migrated to GA
`resource.k8s.io/v1` and `dra.v1`; chart `kubeVersion >=1.35.0-0`; kind v0.33.0 with
digest-pinned `kindest/node:v1.35.8`, kube-scheduler v1.35.8, kubectl v1.35.8;
`release.yml`, Makefile `verify-plugins` / `verify-all`, and CodeQL matrix cover
nested/tagged modules; `TestKubernetesVersionMatrix` guards pins; kind DRA
single/two-node and extender/capacity/collector e2e passed in CI on #157. Live-cluster
conformance remains G-30.

### Live-stack intake, log scorer, restart cutover evidence, admission disclosure and catalog cache

- **Date:** 2026-12-16
- **PRs:** #158–#161
- **Closed gaps:** — (G-67 open)
- **Notes:** Admission service + synthetic snapshot/traffic + runtime smoke script and
static tests for the local observability stack (#158; G-67 still open pending a live run
and evidence page); strict upstream raw-log contract/scorer with fixture tests (#159);
named-caller disclosure minimization (same 403 for unknown/foreign leases, no lease ID
in duplicate-pod conflicts), documented shared-token admin semantics, and content-digest
extender catalog cache (#160); pre-registered admission restart-cutover loopback harness
plus two recorded runs/evidence page (#161). G-26, G-67, and owner-gated
G-04–G-07/G-11/G-16/G-30–G-33 remain open/unchanged.

### Audit hardening round 2: input/telemetry, core integrity, admission bounds, DRA core and adapter capacity

- **Date:** 2026-12-17
- **PRs:** #169–#174
- **Closed gaps:** G-73, G-74, G-75, G-76, G-77, G-78
- **Notes:** DRA core replay identity and pool relocation guard (G-73); strict
config/caller/extender/MCP JSON and MCP boundaries (G-74); telemetry CSV validation,
snapshot durability, extender card/catalog/admin ingress fixes (G-75);
audit/directory/gang/recorder/preempt retention/Takeover/backup path-manifest edge fixes
(G-76); admission client redirect/JSON strictness, write timeout, audit bounds, replay
ownership ordering (G-77); adapter post-sample active overlay and sidecar peak
conversion (G-74/G-75/G-78). New explicitly open self-gated residuals: G-79
deployment/asset hardening, G-80 DRA generation-change recovery/e2e proof, G-81
preemption rollback concurrency/journal post-rename fsync semantics. G-26, G-67, and
owner-gated G-04–G-07/G-11/G-16/G-30–G-33 remain open/unchanged.

### Audit hardening round 3: deployment assets, DRA generation safety, preemption/journal consistency

- **Date:** 2026-12-17
- **PRs:** #176–#180
- **Closed gaps:** G-79, G-80, G-81
- **Notes:** Serialized executor/preemption transactions, `ErrCommitUncertain`
post-rename journal fsync semantics, and monotonic capacity e2e timestamps (#176, G-81);
DRA Publisher/Recover fail-closed prepared-claim generation/device validation,
kubelet-wiped slice rebuild at the recorded generation (#177), and kind e2e
CDI-reconstruction/device-set-refusal assertions (#180) (G-80); Helm
collector/snapshotPath rejection, Recreate rollouts, cleaned admission path collision
checks, PyYAML securityContext guards, version guard admission kustomize tag, and
non-root/seccomp DRA/scheduler manifests (#178–#179, G-79). G-26, G-67, and owner-gated
G-04–G-07/G-11/G-16/G-30–G-33 remain open/unchanged.

### Audit hardening rounds 4-5: admission/lease integrity, fairness correction, input/CLI contracts, DRA/e2e/Helm/release guards

- **Date:** 2026-12-17
- **PRs:** #182–#194
- **Closed gaps:** G-82, G-83, G-84, G-85, G-86, G-87, G-88, G-89, G-90, G-91, G-92
- **Notes:** Path/placement validation (#182–#183), compressed audit durability (#184),
replay-before-card-source and reserved caller (#185), executor clocks/IdleCUSUM/preempt
accounting (#186), occupancy-based replay fairness and rerun evidence (#187), trust
arithmetic (#188), lease create validation (#189), experiment/CLI contracts (#190), DRA
hostPath prep + multi-node/collector e2e + release SBOM/Helm/docs guards (#191),
duration/strict JSON (#192), DRA prepare replay validation (#193), and evidence pins
(#194). Fairness claims in trace/dense/scale evidence corrected to undefined empty
windows and regenerated occupancy values; G-26, G-67, and owner-gated
G-04–G-07/G-11/G-16/G-30–G-33 remain open/unchanged.

### Audit round 6: core integrity, adapter retries, evidence honesty, CI/release packaging and live observability

- **Date:** 2026-12-17
- **PRs:** #196–#200
- **Closed gaps:** G-67, G-93, G-94, G-95, G-96
- **Notes:** Capacity-leak/preempt/trust/commit-uncertain/journal-save/Recorder/G-26
observability fixes (G-93); adapter transition request-id and partition strict JSON
(G-94); ledger-wiring decay/metric pre-registration, stale
README/provenance/H2/repeat/summary/timeout/percentile fixes (G-95); ci-gate skip
policy, release tag/version/main checks, complete manifest/checksums/signatures,
build-images single source, release dry-run, Dependabot dev target, collector fail-fast,
observability-live CI smoke with green dev run 50001436649 and evidence page,
alert-sink/compose fixes (G-96); G-67 closed by recorded synthetic live-stack evidence.
G-97 remains open for nested x/net advisories, action SHA/base-image digest pinning, and
release-environment approvals; G-26 and owner-gated G-04–G-07/G-11/G-16/G-30–G-33 remain
open/unchanged.

### Supply-chain round 7: action SHA pins, owner decision packets, image pin guard, x/net v0.60.0, verified base digests

- **Date:** 2026-12-17
- **PRs:** #202–#205, #207
- **Closed gaps:** — (G-97 advanced, open)
- **Notes:** All 79 external workflow action references pinned to verified commit SHAs
with `hack/verify-action-pins.sh` (#202); CI context/approval recommendation and G-26
decision checklist D1–D6 recorded, release dry-run run 50004734143 cited as
single-platform packaging evidence (#203); `hack/verify-image-pins.sh` added;
`golang:1.27-bookworm` and `gcr.io/distroless/static-debian12:nonroot` pinned from
resolved multi-platform build logs of run 50004734143, 14 remaining occurrences tracked
as known unresolved (#204/#207); `plugins/kube-scheduler` upgraded to `golang.org/x/net`
v0.60.0 and Go 1.26.0 clearing GO-2026-6603/6611/6612/6617 (#205); nested govulncheck
remains disabled (newer x/net/otel/cel and Go 1.26.12 findings). G-97 stays open for
residual advisories, remaining image digests, and release environment approvals;
G-26/G-11 and owner-gated G-04–G-07/G-16/G-30–G-33 unchanged.

### Round 8: required CI contexts, supply-chain closure, etcd backend, archive scope and v0.0.7

- **Date:** 2026-12-17
- **PRs:** #208, #210–#214
- **Closed gaps:** G-11, G-31, G-32, G-33, G-97; G-26 in-progress
- **Notes:** Owner-approved required contexts `ci gate`, `dependency review`, and
aggregate `codeql gate` implemented and live-applied to main/dev (#208, G-11); nested
dependencies moved to x/net v0.64.0/otel v1.47.0/cel-go v0.30.0 with clean unsuppressed
govulncheck, all 28 external images digest-pinned, release environment reviewer
configured, and owner-accepted Mimosa limitation recorded with local scans (#210,
G-97/G-33); etcd v3 transactional backend, `serve-etcd`, local real-etcd
fencing/takeover evidence, and RFC 0001 D1–D6 decisions landed (#211, G-26 in progress
with owner-cluster/Helm/adapter work open); v0.0.7 version sync and dev→main release
with annotated tag `v0.0.7` without registry push (#212–#214); owner confirmed archive
remains frozen, closing G-31/G-32 as scope decisions. G-04–G-07/G-16/G-30 remain blocked
(owner); no HA, real-cluster, GPU, upstream, registry, or security-certification claim.

### Design closure review: ADR 0005 scope, local UI/topology/ledger/Eviction work, and evidence provenance notes

- **Date:** 2026-12-18
- **PRs:** #229–#233
- **Closed gaps:** — (G-98–G-101 remain open)
- **Notes:** Added Proposed [ADR 0005](../adr/0005-local-gap-scope.md) recording
library/opt-in boundaries for gang/ledger/CUSUM/trust, planner-only partition scope with
recommended release-image removal as an open follow-up, framework/library adapter and
local Eviction-client boundaries with admission hardening limits, and evidence-upkeep
rules; synced ADR index/DOCS_INDEX/MkDocs nav, design interrogation,
traceability/overview boundaries, and added provenance notes to DRA/dense/observability
evidence and methodology without changing frozen CSVs or hashes. Local implementation
included opt-in topology model/ranking, operator-console and switch polish,
deterministic ledger allocation with exact fallback and subtraction/overflow hardening,
and a local HTTP Eviction client/hook adapter with `httptest` coverage. G-98–G-101
remain open; G-26 and owner-gated G-04–G-07/G-16/G-30 remain unchanged; no
HA/cluster/GPU/registry/security-certification claim.

### Local correctness, identity/topology policy, console, and archive supplement wave

- **Date:** 2026-12-18
- **PRs:** #234–#239
- **Closed gaps:** — (G-98–G-105 remain open)
- **Notes:** Accepted
[ADR 0006](../adr/0006-local-identity-policy-and-archive-boundaries.md) : local Reserve
critical-section serialization and transactional gang reservation (#234), optional
UUID/PCI identity plus strict `pkg/nodemap` alias resolution (#236), strict topology
loader and opt-in `pkg/scheduling` fragmentation/headroom policy with default parity
(#237), `/admin/overview`, optional `If-Match` /409, audit changes/reason, risky-change
confirmation, Helm/kustomize parity (#235), planner-only partition layout/repartition
planner, opt-in preemption protections/minimum runtime, trust decision-flip helper, and
offline shadow-policy diff experiment (#238). Extended readiness freshness matches the
configured gate; new open gaps G-102–G-105 document DRA identity/occupancy, remote
pending lease visibility, Card.Form enforcement, and runtime-config durability/roles.
G-98–G-101, G-26, and owner-gated G-04–G-07/G-16/G-30 remain unchanged; no
HA/cluster/GPU/registry/security-certification claim.

### Form policy, live lease visibility, and DRA card identity wave

- **Date:** 2026-12-18
- **PRs:** #240–#243
- **Closed gaps:** G-102, G-103, G-104
- **Notes:** Accepted [ADR 0007](../adr/0007-live-lease-form-and-dra-identity.md) :
opt-in strict `Card.Form` policy with legacy default and propagation across
scheduling/admission/plugin/extender/preempt/MCP/adapter/CLI/config/Helm (#240);
read-only full-visibility `/live-leases` plus opt-in remote/direct adapter hydration
with TTL cache, dedupe, invalidation, and fail-closed refresh (#241); optional DRA
canonical card mapping, ResourceSlice identity attributes/generation bump, mapped
missing-slice refusal with prepared claims, and strict static ownership-manifest startup
check (#242). Shared atomic occupancy authority, admission-side ownership-manifest
enforcement, real GPU/MIG, and HA remain out of scope; G-98–G-101, G-105, G-26, and
owner-gated G-04–G-07/G-16/G-30 remain open/unchanged; no
HA/cluster/GPU/registry/security-certification claim.

### Console, admin roles, bilateral ownership, rate limiting, and evidence upkeep wave

- **Date:** 2026-12-18
- **PRs:** #244–#249
- **Closed gaps:** — (G-98, G-100, G-101, G-105 remain open; G-102 evidence strengthened)
- **Notes:** Accepted
[ADR 0008](../adr/0008-console-roles-ownership-rate-limit-and-evidence.md) :
browser-tested console fixes plus synthetic light/dark/mobile/read-only screenshots
(#245); optional static named `viewer` / `operator` / `ingest` / `admin` roles, named
audit actors, overview access/form-policy metadata and Helm secret mount (#246); shared
`pkg/cardownership` bilateral static manifest enforcement across admission new creates,
extender, and adapter local/remote/direct paths with replay preservation (#247); opt-in
per-credential in-memory admission rate limiting with 429/Retry-After, metrics, CLI/Helm
wiring (#248); genuine dense repeat CSVs, strict artifact metadata sidecars/provenance
tests, and G-98 default-path contract guard (#244). Shared atomic DRA/lease occupancy,
durable/cross-replica config, distributed rate limits, DRA 1.35 Docker/kind logs,
durable observability raw logs, G-99 release-artifact decisions, G-26, and owner-gated
items remain open; no HA/cluster/GPU/registry/security-certification claim.

### Local score-uplift wave: k3s smoke, Eviction harness, durable config, etcd fault evidence, and ADR 0009

- **Date:** 2026-12-18
- **PRs:** #250
- **Closed gaps:** G-98, G-99; G-100/G-101/G-105 partial
- **Notes:** Accepted [ADR 0009](../adr/0009-local-evidence-eviction-config-etcd.md) :
sanitized single-node k3s real-GPU smoke evidence and `-runtime-config-file` /admin
mTLS/client-CA/node-scoped ingest/mTLS admission controls; local Eviction probe/kind
harness; single-writer file-backed runtime config; local real-etcd
proxy-partition/auth-ACL tests and RFC 0003; ADR 0005 accepted (opt-ins stay
library/opt-in, partition planner-only with release image removed). G-100/G-101/G-105,
G-26, and owner-gated G-04–G-07/G-16/G-30 remain open/unchanged; no
HA/cluster/GPU/registry/security-certification claim.

### Local correctness and integration hardening wave

- **Date:** 2026-12-18
- **PRs:** —
- **Closed gaps:** — (no gap status changes; owner-gated gaps remain open)
- **Notes:** Accepted
[ADR 0010](../adr/0010-local-correctness-and-integration-hardening.md) : local lease
activation/start overlay semantics, strict `whole` / `vgpu` slice-reservation memory
fit, admission/adapter remote validation/error classification and DRA-claim
pass-through, adapter full-cluster topology inventory, collector explicit/conservative
sample timestamp, extender/admission readiness alignment, runtime-config
commit-uncertain persistence and strict validation, and
CUSUM/partition/JSON-key/preemption/trust/ledger/replay/DRA hardening. Corrected drift
in DRA core/ADR 0007 ownership, repository layout replay, control-panel persistence, and
traceability/overview/interrogation references; no new
real-cluster/GPU/HA/registry/security evidence or assessment-score increase.
G-04–G-07/G-16/G-30 remain blocked (owner), G-26 in-progress, G-100/G-101/G-105 open.

### Pre-live local closure and Tier A validation preparation

- **Date:** 2026-12-19
- **PRs:** —
- **Closed gaps:** — (no gap status changes; owner-gated gaps remain open)
- **Notes:** [ADR 0011](../adr/0011-pre-live-correctness-and-single-node-validation.md)
records fail-closed full-topology inventory coverage, commit-time lease creation, remote
lease resource validation, admission/extender strict JSON and preemption clock
hardening, checked extender constructor/directory use, and the owner-gated Tier A
single-node node-level validation protocol. No
real-cluster/GPU/MIG/HA/registry/upstream/security-certification evidence is created;
G-04–G-07, G-16, G-26, G-30, G-100, G-101, and G-105 remain unchanged.

### Completion roadmap and Wave D local hardening

- **Date:** 2026-12-19
- **PRs:** —
- **Closed gaps:** — (G-26 in-progress; G-100/G-101/G-105 open)
- **Notes:** Added the [completion roadmap](completion-roadmap.md) with gates, status
vocabulary, and per-wave rules; runtimeconfig same-host advisory lock + persisted
revision CAS with stale-store rejection and audit continuity; local real-etcd TLS-only
listener evidence with plaintext rejection and setup-context bounding; admin auth config
atomic content-change reload retaining previous identities on failure; kind Eviction/DRA
workflow transcript/metadata/artifact capture. Local environment had no Docker
daemon/kind, so no kind Eviction/DRA run or raw-log refresh is claimed; no
assessment-score or owner-gated gap change.

### End-to-end flow audit and closure decision

- **Date:** 2026-12-19
- **PRs:** —
- **Closed gaps:** — (G-106 added in-progress)
- **Notes:** Added [end-to-end-flow.md](../architecture/end-to-end-flow.md) and accepted
[ADR 0012](../adr/0012-end-to-end-closure.md) : DRA-first exact device binding,
admission as the lease authority, additive lease identity/timing fields, reservation
estimate-then-hold semantics, application-level notifications off by default, and a
local/kind-only evidence boundary. The audit records that the standard extender owns no
leases, the adapter is a framework library, the DRA driver ignores leases, the console
is config-only, and no unified flow exists. No capability or assessment-score claim is
added.

### Local full-flow closure wave

- **Date:** 2026-12-19
- **PRs:** —
- **Closed gaps:** — (G-106 still in-progress; owner-gated items unchanged)
- **Notes:** Added optional `pod_uid` / `duration_millis` / `device_id` / `partition_id`
lease metadata across model/admission/journal/client/live leases; `pkg/leaseagent` and
`cmd/lease-controller` with informer, heartbeat/complete/abort, missing grace, retries,
metrics; bounded `telemetry.HTTPSource` and `ProjectDeclared`; `pkg/placement`;
optional DRA driver admission lease coupling with fail-closed prepare/unprepare and
`partition_id` attributes; `pkg/dra.LeaseProtector`; adapter Pod UID propagation and
lease-agent test; `pkg/reservation` ETA/hold/backfill queue; `pkg/notify`
outbox/SMTP/templates; extender console Scheduling flow view; `pkg/flow` + `flow` CLI
transcript and [evidence/full-flow-local.md](../../evidence/full-flow-local.md) . Still
open: kind DRA+admission run, real framework-runtime/custom scheduler conformance,
reservation/notification metrics/rules, live controller wiring, and all owner-gated
real-cluster/GPU/HA/external-email evidence; no assessment-score change.

### Strict-enforcement production integration and closure wave

- **Date:** 2026-12-21
- **PRs:** PR #255 branch
- **Closed gaps:** — (G-106 stays in-progress; G-101 local provenance improved; G-100/G-101/G-105 owner/local residuals remain)
- **Notes:** Accepted
[ADR 0021](../adr/0021-strict-enforcement-production-integration.md) : fixed admission
reclaim strict-policy bypass and DRA/lease-controller/reservation-controller evidence
paths; persisted sticky terminal-evidence policy with observation-time bounds;
reconciled unknown backend outcomes; activation-window enforcement; two-phase
terminal-evidence validation and file-backed snapshots; measured-slice opt-in channel;
extender/plugin/preemption strictness fixes; strict flags in etcd/Helm and optional
lease/placement controller render components; clean sidecars for refinement artifacts,
byte-reproduction script and CI jobs including pinned local etcd; new lease-identity,
slice-accounting, strict-hard-end, controller-progress, and contract-model-v3 evidence
with negative results retained. Legacy defaults/frozen baselines and all owner-gated
statuses unchanged; no real-cluster/GPU/HA/registry/security-certification claim.

### Local HA rendering/drills, provider profile/CDI fixtures, and experiment provenance closure

- **Date:** 2026-12-21
- **PRs:** PR #255 branch
- **Closed gaps:** — (G-26/G-106 stay in-progress; G-100/G-101/G-105 remain open)
- **Notes:** Accepted
[ADR 0022](../adr/0022-local-ha-provider-profile-and-experiment-closure.md) :
multi-replica etcd PDB/preferred anti-affinity/topology-spread render fixtures;
automated real-etcd two-process leader pause/kill takeover and snapshot save/restore
drill with stale-writer fencing; strict offline provider profile model plus synthetic
whole-GPU/MIG CDI fixture validation; top-level experiment inventory and expanded
byte-reproduction/historical-sidecar classification; new deterministic
provider-profile-cdi, slice-accounting-e2e, and controller-loop experiments with clean
sidecars. G-26/G-106 remain in-progress for owner-cluster/real-hardware validation;
G-100/G-101/G-105 remain open; no HA/cluster/GPU/registry/security-certification claim.

### Contract refinement, atomic activation, and concrete-model closure

- **Date:** 2026-12-22
- **PRs:** local branch
- **Closed gaps:** — (G-26/G-106 stay in-progress; G-100/G-101/G-105 remain open)
- **Notes:** Accepted
[ADR 0023](../adr/0023-contract-refinement-and-atomic-enforcement.md) : independent
declared/measured overlay clocks; restore live allocation/claim/device/partition
conflict validation; atomic activation check under store writer lock with device
revalidation; persistent strict policy on enable; replay evidence matching; structural
pending exact-device reclaim; DRA stale-generation device blocking until release;
disabled-gate strict config rejection; proof-obligation ledger, contract-model-v4 (16
models/62 rows), contract-refinement (10 API traces), and controller-admission-restart
(15 rows). Frozen v2/v3 artifacts unchanged; no
TLA+/machine-proof/HA/real-cluster/GPU/security-certification claim.

### Closure alignment and ADR 0025

- **Date:** 2026-12-22
- **PRs:** local branch
- **Closed gaps:** — (G-26/G-106 stay in-progress; G-100/G-101/G-105 remain open; G-04–G-07/G-16/G-30 blocked owner)
- **Notes:** Accepted
[ADR 0025](../adr/0025-closure-alignment-activation-clock-reset-identity-and-two-phase-flow.md)
: commit-time activation clock ( `TransitionOptions.Now` / `ActivateWithCheckAt` ),
reset Pod/claim UID-or-annotation identity safety, snapshot-observed
`controller-admission-restart-v2` (15 rows, 84 observations; v1 observation superseded),
opt-in two-phase local flow adapter ( `flow -two-phase-eviction`, no deployed
controller), `contract-model-v6` (3 models/14 rows) and `contract-refinement-v4` (9
rows); `hack/verify-evidence-repro.sh` reproduces the 43 deterministic artifacts at that
round; strict opt-in/defaults unchanged; no score or gap-status change.

### Delete UID preconditions and reset fault matrix (ADR 0026)

- **Date:** 2026-12-22
- **PRs:** local branch
- **Closed gaps:** — (G-26/G-106 stay in-progress; G-100/G-101/G-105 remain open; G-04–G-07/G-16/G-30 blocked owner)
- **Notes:** Accepted
[ADR 0026](../adr/0026-delete-uid-preconditions-and-reset-fault-matrix.md) : `StopPod` /
`DeleteClaim` / `CancelHold` and `claim.Preallocator` cleanup deletes use observed
non-empty UID `DeleteOptions.Preconditions.UID` (empty UID fail-closed; same-name
replacement conflicts and survives), O3.6 formal obligation, `contract-model-v7` (3
models/21 rows: 3 contract arms zero violations, 18 mutants detected),
`controller-reset-faults` (6 scenarios × 3 seeds = 18 rows all pass), clean sidecars;
`hack/verify-evidence-repro.sh` reproduces the final 45 deterministic artifacts;
local/fake-client only, no real API server/kubelet/cluster/GPU/HA/security-certification
claim; strict opt-in/defaults unchanged; two-phase boundary unchanged; no score or
gap-status change.

## How a gap closed (historical rule)

1. The next action produced a test, evidence page, or owner-approved run.
2. The acceptance column was satisfied and linked from this row.
3. The status became `done`; the batch log recorded the change.
4. A closed gap that later went stale reopened with a note; it was not deleted.
