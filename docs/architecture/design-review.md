# Design review


> **Historical record (2026-12-28):** current scope and status are defined by
> [Project scope](../scope.md). This page is retained for history and is not an active claim.

This page interrogates the design: what is new, what is borrowed, what the evidence supports, and what breaks at scale. Read it before repeating a claim outside the repository.

> Current scorecard: [assessment-2026-12](assessment-2026-12.md). Owned gaps: [gap register](../operations/gap-register.md). Requirements-to-code/test/evidence map and owner decisions: [requirements traceability](requirements-traceability.md).

## Current bottom line (2026-12-22)

- **Mechanism:** a small, deterministic binding-time gate plus an immutable
  allocation and terminal-occupancy lease contract; the demos reproduce, but
  this is not a production scheduler.
- **Evidence:** bounded/local/synthetic only — contract models v1–v7, concrete
  refinement traces v1–v4, the local closure matrix, and loopback/fake-client
  tests; no real cluster, real GPU/MIG, HA, or same-workload upstream run.
- **Synthesis:** see [design implementation and evidence](design-implementation-and-evidence.md)
  and [thesis completeness and interrogation](thesis-completeness-and-interrogation-2026-12.md)
  for the current full account; this page remains the concise design review.
- **Open boundaries:** G-04, G-05, G-06, G-07, G-16, and G-30 are blocked on
  the owner; G-26 and G-106 are in progress; G-100, G-101, and G-105 are open.
- **Next owner-gated steps:** real kube-scheduler conformance (G-30),
  owner-cluster etcd validation (G-26), a real device provider/NVIDIA DRA
  integration (G-05), and a same-workload comparison (G-06). G-67 is closed
  by the synthetic live-stack run in [evidence/observability-live.md](../../evidence/observability-live.md);
  G-97 is closed.

## The contribution in one sentence

A binding-time declared/measured consistency contract closed with an immutable
allocation and terminal-occupancy lease contract, formalized in
[formal-contract.md](formal-contract.md) with proof sketches, a bounded
executable model, and deterministic local evidence; the increment over nearest
work is contract formalization and reference-implementation closure, not first
problem identification.

## Claim ladder

| Level | Claim | Evidence | Status |
|---|---|---|---|
| Mechanism | The gate rejects a declared fit when measured free memory minus the margin is below the request | `make demo`, unit tests | Proven |
| Effect | Reference demos show 4 startup failures → 0 (eventual placement 8/8 in both paths), 0/8 → 8/8 sensitive isolated, 8.33 → 1.67 pp deviation, and 1 → 0 idle leases | `make demo`, evidence pages | Deterministic on small inputs; not a production result |
| Product | The scheduler can replace or extend a production scheduler | None | Not claimed |

## What is new and what is borrowed

| Mechanism | Prior art | What this project adds | Novelty |
|---|---|---|---|
| Declared vs measured state | Kubernetes resource accounting, device plugins, HAMi device views; nearest work already identifies quota-accounting and allocation-accounting gaps ([related work](../comparisons/related-work.md)) | A binding-time gate with margin/freshness/fail-closed rules, plus opt-in declared freshness; the default gate reads measured memory and feasibility reads declared memory | Mechanism integration and formal contract, not first identification or a new measurement |
| Occupancy record | Kubernetes binding/assumed pods, Volcano pod groups, DRA allocation identity; No Capacity Resurrection defines allocation non-reinterpretation | A five-state lease with immutable allocation/claim/Pod identity, one terminal exit, capacity return once, hard-end/window semantics, and unprepare-gated release/rebind | Contract formalization and closure, building on allocation-durability prior art |
| Fairness accounting | DRF, quotas, queue weights; duration-aware GPU-time accounting | An opt-in cumulative ledger (`pkg/ledger`); its wiring experiment is a negative result and it is not in the default path or duration-aware | Policy/maintenance experiment, not a new algorithm or claimed improvement |
| Seven interfaces | Scheduler framework stages | A dependency-free core that runs without a cluster | Low; architecture choice |
| Formal contract and executable checks | Prior work defines adjacent safety properties; none in this repo | C1–C5 model, assumptions, proof sketches, bounded executable model with negative-control mutants, and pre-registered local experiments | Formalization/model-check artifact, not a machine-checked proof |

**What is not claimed.** This repository is not first to identify the
declared-measured/accounting gap, does not claim a new scheduling algorithm or
theorem-proved system, and has no real-cluster/GPU/MIG or same-workload
upstream comparison. "Ghost Occupancy" was not locatable as a verified source
on 2026-12-21 and is therefore not cited ([related work](../comparisons/related-work.md)).

The seven-stage vocabulary is this project's structure. The HTTP decision
service serves a card-based protocol and the standard kube-scheduler extender
protocol under `/extender`; the tagged kube-scheduler framework adapter
implements PreFilter validation/caching, Filter/Score/Reserve/PreBind/Unreserve/Bind
over an injected CardSource with CI tests, but has no real cluster conformance
or device enforcement. The contribution is the formal contract and reference
closure, not the loop vocabulary or a new algorithm.

## What the evidence supports

- The demo numbers are deterministic and checked by `make docs-check` against the simulator, both README files, and the evidence pages.
- The formal contract the repository claims is written down in [formal-contract.md](formal-contract.md): definitions, state model, C1–C5, assumptions, proof sketches, and explicit limits. Proof sketches are not machine-checked; the bounded executable model and production property tests are local checks, not a proof of production code.
- A larger controlled matrix from an earlier archive is not reproduced in this repository. The evidence pages state only what the shipped commands print; do not cite the earlier numbers as results of this repository.
- There is no same-workload comparison against HAMi, Volcano, Kueue, or KAI. The project does not claim one. Local evidence is a policy-level comparison matrix (`evidence/comparison-matrix.md`) and a 10k-card single-process scale probe (`evidence/scale-10k.md`); both state their synthetic limits.
- There is no real-cluster validation and no real OOM measurement. The single-card anchor measures free-memory accounting only.
- Decision-level noise evidence exists (`evidence/telemetry-noise.md`): at σ=64 MiB and margin 128 MiB, false admits are 0.021% and false rejects 1.382%; stale samples are rejected. It uses synthetic independent noise, not real DCGM traces.
- The cumulative ledger is an opt-in library, not a default-path mechanism. The `ledger-wiring` experiment did not support its fairness hypothesis (tight-load active-occupancy deviation was worse than FIFO, 10.714 pp vs 5.681 pp); do not cite the deterministic demo as a fairness win.

### Opt-in enforcement and evidence scope

- **ADR 0020 refinements:** strict paths sit behind opt-in flags while legacy
  defaults stay unchanged — terminal evidence/two-phase eviction, activation
  revalidation, strict freshness/declared freshness, hold-safe planning, and
  strict hard-end.
- **[ADR 0021](../adr/0021-strict-enforcement-production-integration.md) production integration:**
  durable sticky evidence policy and observation-time bounds, reconciled
  unknown backend outcomes, activation-window enforcement, strict two-phase
  terminal-evidence/snapshot checks, strict flags in etcd/Helm, evidence-aware
  DRA/lease-controller paths, optional render-only Helm lease/placement
  controller components, and opt-in measured-slice accounting.
- **Positive and unfavourable results are both recorded:**
  [contract-model-v2](../../evidence/contract-model-v2.md),
  [contract-model-v3](../../evidence/contract-model-v3.md),
  [lifecycle-evidence](../../evidence/lifecycle-evidence.md),
  [binding-freshness](../../evidence/binding-freshness.md),
  [hold-safe](../../evidence/hold-safe.md),
  [deadline-queue](../../evidence/deadline-queue.md),
  [telemetry-queue](../../evidence/telemetry-queue.md),
  [duration-fairness](../../evidence/duration-fairness.md),
  [integrated-stress](../../evidence/integrated-stress.md),
  [lease-identity](../../evidence/lease-identity.md),
  [slice-accounting](../../evidence/slice-accounting.md),
  [strict-hard-end](../../evidence/strict-hard-end.md), and
  [controller-progress](../../evidence/controller-progress.md).
- **C1 boundary:** C1 remains measured-memory plus declared-slice feasibility
  by default; hidden slice occupancy is a tested fail-open boundary without the
  opt-in measured-slice channel, and evidence-gated lifecycle requires
  caller-supplied Pod-gone/device-release facts.

### Local closure waves (2026-12-19/21)

The waves remain synthetic/loopback/kind evidence:

- **Reservation controller and Helm:** the optional single-writer
  reservation-controller and Helm component cover claim-at-hold/Pod-at-start
  binding, crash adoption/committed-window replay, Pod-aware lifecycle/active
  cancel, live-Pod terminal-lease fail-closed handling, user-created Pod claim
  binding, quarantine blocking, and chart
  inputs/TLS/readyz/RBAC/allowed-image/NetworkPolicy hardening.
- **Device provider:** `pkg/deviceprovider` is an offline provider-neutral
  contract/parser, not NVML or NVIDIA DRA integration
  ([ADR 0017](../adr/0017-allocation-identity-runtime-controller-and-occupancy.md),
  [ADR 0018](../adr/0018-lifecycle-recovery-deploy-hardening-and-provider-prep.md)).
- **Kind scope:** synthetic combined kind runs 50479995937 (final 50481319134)
  and 50708508718 passed the reservation path; they do not cover active cancel,
  crash recovery, real GPU/MIG, HA, external SMTP, or real-cluster
  conformance, so G-106 remains `in-progress`.
- **Offline additions:** ADR 0019 and the formal contract page record the
  offline contract/evidence additions; they do not change the
  [assessment scorecard](assessment-2026-12.md).

## Failure modes and scale limits

| Condition | What happens | What the design does not do |
|---|---|---|
| Stale telemetry | The gate rejects the card | It does not refresh or repair the source |
| Wrong measured value | The gate can reject a good card or admit a bad one | It does not validate the sensor |
| Process restart | Leases survive with the opt-in journal; per-request metrics and directory state still reset; the optional admission audit log survives with bounded rotation (optional gzip segments) when enabled | No multi-host leader election, distributed fencing, or HA deployment (G-02/G-26 boundaries); see the restart coverage below |
| Card removed from the cluster | Per-card gauges reset on each filter request | A concurrent request can overwrite the set; no cross-process TTL |
| Multiple replicas | Two schedulers on separate hosts can admit the same card | No leader election or distributed lock; same-host shared-journal writers serialize via the advisory lock/revision guard |
| Extender timeout | The caller decides whether to fall back | The extender has server timeouts and a request size limit, but no circuit breaker |
| Untrusted caller | The extender can serve TLS and check an optional shared bearer token, with an optional ingest-only admin token split; the admission service can check named callers, tenant allow-lists, per-lease caller ownership, and tenant-scoped status | The extender does not identify the scheduler; admission shared-token mode maps to `default`, TLS is optional, and a valid token does not prove pod identity |
| Large candidate set | Scoring is linear in cards; the ledger grows with tenants | A single-process 10k-card / 1k-tenant probe measures p99 1.51-2.00 ms on one Windows host (budgets 25/100 ms, `evidence/scale-10k.md`); it is not a fleet or production budget |
| Privileged forgery | A node root can forge both channels | The gate is not an authentication boundary |
| Multi-node fabric | The scheduler does not see collective communication | The active default path has no topology scoring; opt-in `pkg/topology` validates a caller-declared hierarchy/links, strict JSON, and aggregate fragmentation/headroom proxies, with opt-in `pkg/scheduling` weights via extender/adapter; no fabric discovery, bandwidth measurement, collective awareness, or default scoring change (ADR 0006) |

**Process-restart coverage.**

- `RestoreFromJournal`/`recover` rebuild occupancy and reclaim before serving
  (G-13).
- Journal: ordered-handoff epoch guard, same-host advisory lock/revision guard
  and rollback rejection, compaction tombstones, staged restores with
  marker/rollback, crash-recoverable gzip rotation, bounded readiness/audit
  health (G-35, G-54, G-55, G-61, G-62).
- Single-writer `serve` admission API: caller identity, tenant-scoped status,
  commit-time freshness, create/transition idempotency, bounded operation
  timeouts/HTTP 503 busy mapping, bounded audit rotation with optional gzip,
  offline backup/verify/restore, Go client/adapter lease delegation, and
  Helm/kustomize PVC plus named-caller/TLS overlays (G-37–G-65).
- Still outside this mode: multi-host leader election, distributed fencing, and
  HA deployment (G-02/G-26). Per-request metrics and directory state still
  reset on restart; the audit log survives only when enabled and bounded.

## Plugin readiness

| Hook | State | Missing work |
|---|---|---|
| Filter | `pkg/plugin` and the tagged adapter implement it via `CardSource` conversion | Real kube-scheduler cluster conformance; no card source fallback |
| Score | `pkg/plugin` and the tagged adapter implement it with 0..100 normalization | Tuning and real-cluster parity |
| PreFilter | Tagged adapter validates and caches the pod conversion in `CycleState`; rejects fractional requests before node filtering and passes DRA-claim pods through as unmanaged | Node pruning/`PreFilterExtensions` deliberately deferred in [prefilter-boundary.md](prefilter-boundary.md); informer/DCGM source (G-16) and real-cluster conformance remain |
| Reserve | `pkg/plugin` and the tagged adapter hold the chosen card with a pending lease and CycleState; within-cycle retries reuse that lease; the adapter can optionally delegate to the admission service through `AdmissionClient`, and local mode exposes in-memory completion/reclaim helpers | Real-cluster conformance and failure injection; the HTTP client path is covered by handler-backed tests, not a real cluster; local helpers persist nothing and watch no pods |
| PreBind | `pkg/plugin` and the tagged adapter activate the pending lease (locally or via `/activate`) | Real-cluster bind failure rollback |
| Bind | `pkg/plugin` calls an injected callback; the tagged adapter calls `BindFunc` or returns Skip and releases lease state on failure | The adapter does not ship a real API client or cluster bind test |
| Preempt | `pkg/preempt` plans victims with gate/freshness checks, optional Never/BestEffort protections and minimum-runtime windows; `ExecuteWithHooks` holds the executor transaction lock, preflights victims, re-verifies victim accounting against stored leases, recomputes post-eviction gate/feasibility, evicts, binds, and rolls back on failure | Caller-injected hook; see the Preempt boundary note below |

**Preempt boundary note.**

- A local HTTP `policy/v1` Eviction client and `NewEvictionHook` bridge are
  `httptest`-tested.
- Trust decision-flip and offline shadow-policy helpers are
  opt-in/library-local.
- The execution hook remains caller-injected; the local Eviction adapter loads
  no kubeconfig/service-account credentials and has no kind/cluster eviction
  test; legacy ordering is preserved when new protection/min-runtime fields
  are unset.

The plugin module compiles behind a build tag; the default build stays dependency-free. Tagged CI compiles and tests the adapter's conversion, snapshot-backed card source, and lifecycle hooks with an injected `CardSource`; real kube-scheduler cluster conformance and device enforcement remain open. See G-01/G-30 in the [gap register](../operations/gap-register.md).

## Comparison with upstream

| Project | Same-workload comparison | What this project adds | What it does not claim |
|---|---|---|---|
| HAMi | None | Declared-vs-measured gate, stale rejection, terminal leases | Compatibility or a win |
| Volcano | None | Pre-bind reconciliation under a gang/queue layer | A better batch scheduler |
| Kueue | None | Device-level feasibility under a quota layer | A replacement for quota admission |
| KAI | None | Reconciliation-first admission and terminal occupancy | Better consolidation |

The gate is complementary to these systems. It could sit inside a scheduler, under a quota layer, or beside an extender. The repository does not prove that composition.

## Open questions

1. **Can the gate run inside kube-scheduler's PreFilter and Reserve without a separate extender?** Partially answered: the tagged adapter implements PreFilter validation/caching and Reserve with pending leases; real framework conformance and PreFilter node pruning remain open.
2. **What is the false-reject rate under noisy or delayed telemetry?** Partially answered by the synthetic decision-level sweep: at σ=64 MiB and margin 128 MiB, false admits 0.021%, false rejects 1.382%, stale accepts 0 (`evidence/telemetry-noise.md`); real DCGM noise and delayed/correlated traces remain open.
3. **How should leases persist and recover after a restart?** Partially answered:
   - Journal: ordered-handoff epoch guard, same-host writer lock/revision guard and rollback rejection, persisted lifecycle transitions, compaction tombstones, staged restores with markers/rollback and crash-recoverable gzip rotation, bounded readiness/audit health, and bounded operation timeouts plus restart tests (G-02, G-35, G-54, G-55, G-56, G-61, G-62).
   - Recovery: `RestoreFromJournal`/`recover` rebuild occupancy and run reclaim before serving (G-13).
   - Service: the single-writer `serve` API plus Helm/kustomize PVC modes consume the journal (G-37–G-65).
   - Caller/operations: named callers, tenant-scoped status, commit-time freshness, `request_id` idempotency, Go client/adapter lease delegation, local adapter completion/reclaim helpers, and an optional durable audit log with crash-recoverable gzip rotation are covered by tests (G-43, G-44, G-51, G-54, G-55, G-57, G-59, G-62). [Restart cutover evidence](../../evidence/admission-restart.md) preserves live leases across two in-process restarts under concurrent loopback load with a released reopened journal and valid audit chain.
   - Still open: multi-host leader election, distributed fencing, and HA deployment (G-26).
4. **What is the p99 decision latency at 10,000 cards and 1,000 tenants?** Partially answered on one Windows host: full-scan gate/scored p99 1.51-2.00 ms, 500 samples per path (`evidence/scale-10k.md`); a separate synthetic 16-worker loopback admission load records p99 242-245 ms over 893-908 mixed lifecycle requests with zero errors (`evidence/admission-load.md`), and a restart-cutover loopback run records p99 129-148 ms across 64 pods and two restarts (`evidence/admission-restart.md`); none covers other hardware, real API binds, or production concurrency.
5. **Does the cumulative ledger compose with quota borrowing?** The queue/quota boundary is documented in [quota-boundary.md](quota-boundary.md) with a contract test; a real quota/ledger composition and controller integration remain open.
6. **What margin policy fits each GPU model and driver version?** Open.

## How to falsify the claims

- Run `make demo`; a drifted line fails `make docs-check`.
- Re-run the reference scenarios; if you add a controlled matrix, keep its harness and raw output in the repository with a command.
- Add a same-workload HAMi or Volcano comparison; the project currently has none.
- Inject telemetry noise and measure false rejects: the synthetic gate sweep is `experiments/telemetry-noise` (`evidence/telemetry-noise.md`); real telemetry noise remains an owner-gated run.
- Run the plugin against a kind cluster and check Reserve/PreBind rollback.

## Bottom line

The repository contains a small, honest mechanism with reproducible demos. It is
not a production scheduler.

**What exists (local/offline or synthetic unless noted):**

- Tagged adapter lifecycle hardening, shared-journal recovery path with
  snapshot-aware restore and revision rollback guard, admission
  caller/idempotency/client integration, and durable audit log with
  crash-recoverable optional gzip rotation.
- Strict offline upstream manifest validator and raw-log scorer, concurrent and
  restart-cutover loopback evidence, Kubernetes 1.35 dependency/kind/chart
  matrix, synthetic DRA recovery/preempt/gang validation, and
  Helm/kustomize single-writer deployment paths with shared recording rules.
- Local etcd backend/`serve-etcd`/Helm render/direct adapter modes with local
  tests.

**What remains open:**

- Real-etcd adapter integration, shared audit durability, and owner-cluster
  two-replica validation (G-26).
- Real kube-scheduler cluster conformance (G-30), owner-cluster etcd validation
  (G-26), a real device provider/NVIDIA DRA integration (G-05), and a
  same-workload comparison (G-06).
- G-67 is closed by the synthetic live-stack run recorded in
  [evidence/observability-live.md](../../evidence/observability-live.md); G-97 is
  closed (supply-chain pins/scans and release-environment reviewer).
- The current scorecard and P0 findings are in
  [assessment-2026-12](assessment-2026-12.md); the owned gaps are in the
  [gap register](../operations/gap-register.md).
