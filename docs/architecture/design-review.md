# Design review

This page interrogates the design: what is new, what is borrowed, what the evidence supports, and what breaks at scale. Read it before repeating a claim outside the repository.

> Current scorecard: [assessment-2026-12](assessment-2026-12.md). Owned gaps: [gap register](../operations/gap-register.md). Requirements-to-code/test/evidence map and owner decisions: [requirements traceability](requirements-traceability.md).

## The contribution in one sentence

A pre-bind reconciliation gate plus a terminal-state occupancy contract, expressed as seven narrow interfaces, with deterministic scenarios that show the mechanism.

## Claim ladder

| Level | Claim | Evidence | Status |
|---|---|---|---|
| Mechanism | The gate rejects a declared fit when measured free memory minus the margin is below the request | `make demo`, unit tests | Proven |
| Effect | Reference demos show 4 startup failures → 0 (eventual placement 8/8 in both paths), 0/8 → 8/8 sensitive isolated, 8.33 → 1.67 pp deviation, and 1 → 0 idle leases | `make demo`, evidence pages | Deterministic on small inputs; not a production result |
| Product | The scheduler can replace or extend a production scheduler | None | Not claimed |

## What is new and what is borrowed

| Mechanism | Prior art | What this project adds | Novelty |
|---|---|---|---|
| Declared vs measured state | Kubernetes resource accounting, device plugins, HAMi device views | A scheduling-time gate with a margin and a stale-data rejection | Integration, not a new measurement |
| Occupancy record | Kubernetes binding and assumed pods, Volcano pod groups | A five-state lease with one terminal exit and capacity return on reclaim | Contract clarity |
| Fairness accounting | DRF, quotas, queue weights | A cumulative ledger (`pkg/ledger`) instead of an instantaneous share | Policy choice, not a new algorithm |
| Seven interfaces | Scheduler framework stages | A dependency-free core that runs without a cluster | Low; an architecture choice |

The seven-stage vocabulary is this project's structure. The HTTP decision
service serves a card-based protocol and the standard kube-scheduler extender
protocol under `/extender`; the tagged kube-scheduler framework adapter
implements PreFilter validation/caching, Filter/Score/Reserve/PreBind/Unreserve/Bind
over an injected CardSource with CI tests, but has no real cluster conformance
or device enforcement. The contribution is the gate and the occupancy contract.

## What the evidence supports

- The demo numbers are deterministic and checked by `make docs-check` against the simulator, both README files, and the evidence pages.
- A larger controlled matrix from an earlier archive is not reproduced in this repository. The evidence pages state only what the shipped commands print; do not cite the earlier numbers as results of this repository.
- There is no same-workload comparison against HAMi, Volcano, Kueue, or KAI. The project does not claim one. Local evidence is a policy-level comparison matrix (`evidence/comparison-matrix.md`) and a 10k-card single-process scale probe (`evidence/scale-10k.md`); both state their synthetic limits.
- There is no real-cluster validation and no real OOM measurement. The single-card anchor measures free-memory accounting only.
- Decision-level noise evidence exists (`evidence/telemetry-noise.md`): at σ=64 MiB and margin 128 MiB, false admits are 0.021% and false rejects 1.382%; stale samples are rejected. It uses synthetic independent noise, not real DCGM traces.
- Local closure waves (2026-12-19) remain synthetic/loopback/kind evidence: the optional single-writer reservation-controller and Helm component cover claim-at-hold/Pod-at-start binding, crash adoption/committed-window replay, Pod-aware lifecycle/active cancel, live-Pod terminal-lease fail-closed handling, user-created Pod claim binding, quarantine blocking, and chart inputs/TLS/readyz/RBAC/allowed-image/NetworkPolicy hardening; `pkg/deviceprovider` is an offline provider-neutral contract/parser, not NVML or NVIDIA DRA integration ([ADR 0017](../adr/0017-allocation-identity-runtime-controller-and-occupancy.md), [ADR 0018](../adr/0018-lifecycle-recovery-deploy-hardening-and-provider-prep.md)). Synthetic combined kind runs 50479995937 (final 50481319134) and 50708508718 passed the reservation path; they do not cover active cancel, crash recovery, real GPU/MIG, HA, external SMTP, or real-cluster conformance, so G-106 remains `in-progress`.

## Failure modes and scale limits

| Condition | What happens | What the design does not do |
|---|---|---|
| Stale telemetry | The gate rejects the card | It does not refresh or repair the source |
| Wrong measured value | The gate can reject a good card or admit a bad one | It does not validate the sensor |
| Process restart | Leases survive with the opt-in journal; per-request metrics and directory state still reset; the optional admission audit log survives with bounded rotation (optional gzip segments) when enabled | `RestoreFromJournal`/`recover` rebuild occupancy and reclaim before serving (G-13); the journal has an ordered-handoff epoch guard, same-host advisory lock/revision guard and rollback rejection, compaction tombstones, staged restores with marker/rollback, crash-recoverable gzip rotation, bounded readiness/audit health (G-35, G-54, G-55, G-61, G-62), and a single-writer `serve` admission API with caller identity, tenant-scoped status, commit-time freshness, create/transition idempotency, bounded operation timeouts/HTTP 503 busy mapping, bounded audit rotation with optional gzip, offline backup/verify/restore, Go client/adapter lease delegation, and Helm/kustomize PVC plus named-caller/TLS overlays (G-37–G-65), but there is no multi-host leader election, distributed fencing, or HA deployment (G-02/G-26 boundaries) |
| Card removed from the cluster | Per-card gauges reset on each filter request | A concurrent request can overwrite the set; no cross-process TTL |
| Multiple replicas | Two schedulers on separate hosts can admit the same card | No leader election or distributed lock; same-host shared-journal writers serialize via the advisory lock/revision guard |
| Extender timeout | The caller decides whether to fall back | The extender has server timeouts and a request size limit, but no circuit breaker |
| Untrusted caller | The extender can serve TLS and check an optional shared bearer token, with an optional ingest-only admin token split; the admission service can check named callers, tenant allow-lists, per-lease caller ownership, and tenant-scoped status | The extender does not identify the scheduler; admission shared-token mode maps to `default`, TLS is optional, and a valid token does not prove pod identity |
| Large candidate set | Scoring is linear in cards; the ledger grows with tenants | A single-process 10k-card / 1k-tenant probe measures p99 1.51-2.00 ms on one Windows host (budgets 25/100 ms, `evidence/scale-10k.md`); it is not a fleet or production budget |
| Privileged forgery | A node root can forge both channels | The gate is not an authentication boundary |
| Multi-node fabric | The scheduler does not see collective communication | The active default path has no topology scoring; opt-in `pkg/topology` validates a caller-declared hierarchy/links, strict JSON, and aggregate fragmentation/headroom proxies, with opt-in `pkg/scheduling` weights via extender/adapter; no fabric discovery, bandwidth measurement, collective awareness, or default scoring change (ADR 0006) |

## Plugin readiness

| Hook | State | Missing work |
|---|---|---|
| Filter | `pkg/plugin` and the tagged adapter implement it via `CardSource` conversion | Real kube-scheduler cluster conformance; no card source fallback |
| Score | `pkg/plugin` and the tagged adapter implement it with 0..100 normalization | Tuning and real-cluster parity |
| PreFilter | Tagged adapter validates and caches the pod conversion in `CycleState`; rejects fractional requests before node filtering and passes DRA-claim pods through as unmanaged | Node pruning/`PreFilterExtensions` deliberately deferred in [prefilter-boundary.md](prefilter-boundary.md); informer/DCGM source (G-16) and real-cluster conformance remain |
| Reserve | `pkg/plugin` and the tagged adapter hold the chosen card with a pending lease and CycleState; within-cycle retries reuse that lease; the adapter can optionally delegate to the admission service through `AdmissionClient`, and local mode exposes in-memory completion/reclaim helpers | Real-cluster conformance and failure injection; the HTTP client path is covered by handler-backed tests, not a real cluster; local helpers persist nothing and watch no pods |
| PreBind | `pkg/plugin` and the tagged adapter activate the pending lease (locally or via `/activate`) | Real-cluster bind failure rollback |
| Bind | `pkg/plugin` calls an injected callback; the tagged adapter calls `BindFunc` or returns Skip and releases lease state on failure | The adapter does not ship a real API client or cluster bind test |
| Preempt | `pkg/preempt` plans victims with gate/freshness checks, optional Never/BestEffort protections and minimum-runtime windows; `ExecuteWithHooks` holds the executor transaction lock, preflights victims, re-verifies victim accounting against stored leases, recomputes post-eviction gate/feasibility, evicts, binds, and rolls back on failure; a local HTTP `policy/v1` Eviction client and `NewEvictionHook` bridge are `httptest`-tested; trust decision-flip and offline shadow-policy helpers are opt-in/library-local | The execution hook remains caller-injected; the local Eviction adapter loads no kubeconfig/service-account credentials and has no kind/cluster eviction test; legacy ordering is preserved when new protection/min-runtime fields are unset |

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

1. Can the gate run inside kube-scheduler's PreFilter and Reserve without a separate extender? Partially answered: the tagged adapter implements PreFilter validation/caching and Reserve with pending leases; real framework conformance and PreFilter node pruning remain open.
2. What is the false-reject rate under noisy or delayed telemetry? Partially answered by the synthetic decision-level sweep: at σ=64 MiB and margin 128 MiB, false admits 0.021%, false rejects 1.382%, stale accepts 0 (`evidence/telemetry-noise.md`); real DCGM noise and delayed/correlated traces remain open.
3. How should leases persist and recover after a restart? Partially answered: a journal with an ordered-handoff epoch guard, same-host writer lock/revision guard and rollback rejection, persisted lifecycle transitions, compaction tombstones, staged restores with markers/rollback and crash-recoverable gzip rotation, bounded readiness/audit health, and bounded operation timeouts plus restart tests exists (G-02, G-35, G-54, G-55, G-56, G-61, G-62), `RestoreFromJournal`/`recover` rebuild occupancy and run reclaim before serving (G-13), and the single-writer `serve` API plus Helm/kustomize PVC modes consume the journal (G-37–G-65). Named callers, tenant-scoped status, commit-time freshness, `request_id` idempotency, the Go client/adapter lease delegation, local adapter completion/reclaim helpers, and an optional durable audit log with crash-recoverable gzip rotation are covered by tests (G-43, G-44, G-51, G-54, G-55, G-57, G-59, G-62), and [restart cutover evidence](../../evidence/admission-restart.md) preserves live leases across two in-process restarts under concurrent loopback load with a released reopened journal and valid audit chain; multi-host leader election, distributed fencing, and HA deployment remain (G-26).
4. What is the p99 decision latency at 10,000 cards and 1,000 tenants? Partially answered on one Windows host: full-scan gate/scored p99 1.51-2.00 ms, 500 samples per path (`evidence/scale-10k.md`); a separate synthetic 16-worker loopback admission load records p99 242-245 ms over 893-908 mixed lifecycle requests with zero errors (`evidence/admission-load.md`), and a restart-cutover loopback run records p99 129-148 ms across 64 pods and two restarts (`evidence/admission-restart.md`); none covers other hardware, real API binds, or production concurrency.
5. Does the cumulative ledger compose with quota borrowing? The queue/quota boundary is documented in [quota-boundary.md](quota-boundary.md) with a contract test; a real quota/ledger composition and controller integration remain open.
6. What margin policy fits each GPU model and driver version?

## How to falsify the claims

- Run `make demo`; a drifted line fails `make docs-check`.
- Re-run the reference scenarios; if you add a controlled matrix, keep its harness and raw output in the repository with a command.
- Add a same-workload HAMi or Volcano comparison; the project currently has none.
- Inject telemetry noise and measure false rejects: the synthetic gate sweep is `experiments/telemetry-noise` (`evidence/telemetry-noise.md`); real telemetry noise remains an owner-gated run.
- Run the plugin against a kind cluster and check Reserve/PreBind rollback.

## Bottom line

The repository contains a small, honest mechanism with reproducible demos. It is not a production scheduler. The tagged adapter lifecycle hardening, shared-journal recovery path with snapshot-aware restore and revision rollback guard, admission caller/idempotency/client integration, durable audit log with crash-recoverable optional gzip rotation, strict offline upstream manifest validator and raw-log scorer, concurrent and restart-cutover loopback evidence, Kubernetes 1.35 dependency/kind/chart matrix, synthetic DRA recovery/preempt/gang validation, and Helm/kustomize single-writer deployment paths with shared recording rules exist; local etcd backend/`serve-etcd`/Helm render/direct adapter modes exist with local tests, while real-etcd adapter integration, shared audit durability, and owner-cluster two-replica validation remain open (G-26). The next milestone is real kube-scheduler cluster conformance (G-30), owner-cluster etcd validation (G-26), a real device provider/NVIDIA DRA integration (G-05), and a same-workload comparison (G-06); G-67 is closed by the synthetic live-stack run recorded in [evidence/observability-live.md](../../evidence/observability-live.md), and G-97 is closed (supply-chain pins/scans and release-environment reviewer). The current scorecard and P0 findings are in [assessment-2026-12](assessment-2026-12.md); the owned gaps are in the [gap register](../operations/gap-register.md).
