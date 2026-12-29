# Roadmap


> **Historical record (2026-12-28):** current scope and status are defined by
> [Project scope](docs/scope.md). This page is retained for history and is not an active claim.

This roadmap is directional, not a commitment. Items move when tests, evidence, and review exist.

## Where the project is

| Component | State | Note |
|---|---|---|
| Reference core and simulator | Stable | Deterministic; no cluster required |
| HTTP decision service | Beta | Card-based filter, prioritize, and preemption planning; no bind |
| Standard kube-scheduler extender | Beta | `/extender/{filter,prioritize,preempt}`; node-level; needs a telemetry snapshot; no device enforcement |
| CLI and MCP server | Beta | One binary; read-only MCP tools plus `recover` and the single-writer `serve` admission API |
| Admission service | Beta | `pkg/admission` HTTP API over the journal: trusted-snapshot gate/feasibility validation, named callers/tenant allow-lists, per-lease ownership, tenant-scoped `/status`, commit-time freshness, create/transition `request_id` idempotency and compaction tombstones, persisted lifecycle, reclaim/retention, bounded operation timeouts/503 busy mapping, crash-recoverable optional gzip audit rotation, bounded readiness/audit health, staged offline backup/verify/restore with rollback marker and stale-segment checks, Prometheus metrics, Go client and optional adapter lease delegation plus local completion/reclaim helpers, Helm/kustomize PVC plus named-caller/TLS overlays; no HA or device enforcement |
| Operator console | Beta | Separate admin listener, disabled by default; optional ingest-only telemetry token; embedded responsive static console with accessible switches, session-only token, partial non-optimistic PUTs, optional `If-Match`/409, audit old/new values/reason, read-only overview status, risky-change confirmation, and hardened asset headers; process-local config, no roles/durable store (G-105 open) |
| Telemetry collector | Beta | `telemetry collect` with admin push and optional ingest-only credential, Helm DaemonSet; local/CI kind e2e; image not published |
| kube-scheduler framework adapter | Alpha | Tagged adapter implements PreFilter validation/caching, Filter/Score/Reserve/PreBind/Unreserve/Bind over a static or snapshot CardSource; local Reserve serialized and gang reservation transactional; optional UUID/PCI identity/node aliases and opt-in topology policy; Kubernetes 1.35 dependency/kind matrix aligned; no real cluster conformance or device enforcement |
| Gang and preemption planning | Beta | All-or-none transactional planning, victim selection with optional Never/BestEffort protection and minimum runtime, and transactional preemption executor over injected hooks; local HTTP `policy/v1` Eviction client adapter with `httptest` tests; not wired to a cluster |
| Topology model | Prototype (opt-in) | Strict caller-declared Node/Switch/Rack/Domain hierarchy and PCIe/NVLink links with deterministic filtering/ranking, aggregate fragmentation/headroom proxies, and opt-in scheduling policy (zero-weight parity); not wired into default scoring and no fabric discovery |
| Real GPU validation | Single-card anchor | No production or multi-node claim |

Branch, release, and build state (2026-12-17): `VERSION` is 0.0.7; v0.0.7 was published as a GitHub Release from main merge `658851c` with annotated tag `v0.0.7`, without a registry push. CI tests with Go 1.27.5; the root module declares Go 1.24, while `plugins/kube-scheduler`, `plugins/dra-driver`, and `backends/etcd` declare Go 1.26 (`make verify-plugins` needs Go >= 1.26). The goal-to-code/test/evidence map and owner decision summary are in [requirements traceability](docs/architecture/requirements-traceability.md).

## Now

- Keep the seven interfaces narrow and the core dependency-free.
- Keep the demo deterministic and every evidence number reproducible.
- Keep [requirements traceability](docs/architecture/requirements-traceability.md) aligned with the gap register and owner decisions.
- Keep the pre-bind gate's margin, sample age, and reason codes covered by tests.
- Keep the lease lifecycle's terminal transitions and reclaim covered by tests.
- Keep the telemetry snapshot parser, identity validation, and the operator console audit covered by tests.
- Keep the 1,000-pod trace replay deterministic and separate from the unrun upstream comparison.
- Keep the layout guard and the evidence provenance test green.
- Keep [evidence/boundaries.md](evidence/boundaries.md) in sync with every claim.
- Keep the [assessment](docs/architecture/assessment-2026-12.md) and [gap register](docs/operations/gap-register.md) current; a stale page is a defect.
- Track local-runtime closure and owner gates on the [completion roadmap and gates](docs/operations/completion-roadmap.md); update a status only with tests/evidence, never fixture counts or unrun environment claims.
- Close the runtime gap recorded in [the end-to-end flow audit](docs/architecture/end-to-end-flow.md) and [ADR 0012](docs/adr/0012-end-to-end-closure.md): a single lease authority, exact DRA device binding, pod lifecycle completion, reservation estimates/holds with notifications, read-only flow feedback, and one integrated local/kind simulation.

## Next

- Device enforcement: the dependency-free DRA allocation core (`pkg/dra`) covers pools, devices, claims, generations, in-use protection, ready delay, and a fake node lifecycle. `plugins/dra-driver` wraps it as a real kubelet DRA driver — plugin registration, ResourceSlice publication, CDI devices, a file-backed prepared-claim journal replayed on restart, and a ResourceSlice generation bump when the device set changes; the allocator owns the pool generation and the publisher mirrors it (G-19 fixed). Single- and two-node kind conformance pass with synthetic devices (see [the DRA evidence page](evidence/dra-conformance.md)). The remaining work is a real multi-node GPU test, larger-cluster pool collision, and MIG/partition layout. See [DRA allocation core](docs/architecture/dra-core.md). A framework plugin alone does not make the kubelet use the chosen card; the standard device plugin API cannot read pod metadata.
- Multi-node telemetry delivery: the extender merges a directory, the Helm collector DaemonSet template is shipped, and a local/CI kind e2e covers the collector image's push and filter path. The collector image is not published. The declared view can be injected with `-declared-file`.
- Weighted service ledger: `ServiceLedger` is wired into the pre-registered `experiments/ledger-wiring` policy path and reported a negative endpoint-fairness result ([evidence](evidence/ledger-wiring.md)); no production queue/scorer consumes it yet.
- Capacity audit: `pkg/audit` provides read-only A1–A4 checks and `gpu-reconcile-scheduler audit -input <json>` is the CLI consumer; a durable event stream and live ingestion remain open.
- Queue and quota admission above the device layer: the boundary is documented in [quota-boundary.md](docs/architecture/quota-boundary.md) with a contract test; no queue controller/CRD/webhook is implemented.
- Persistence and leader election for a multi-replica deployment: a JSON lease journal with an ordered-handoff epoch guard, same-host advisory writer lock, revision guard and rollback rejection, snapshot-aware restore overlays, staged restores with rollback marker and stale-segment cleanup, crash-recoverable gzip audit rotation, persisted lifecycle transitions, compaction with bounded create-request tombstones, `RestoreFromJournal`, `recover`, the foreground `recover -watch` reclaim loop with optional terminal retention, and the single-writer `serve` admission API with trusted snapshots, named callers, tenant-scoped status, commit-time freshness, create/transition `request_id` idempotency, bounded operation timeouts and readiness/audit health, Go client/adapter lease delegation with local completion/reclaim helpers, bounded rotatable audit log with optional gzip segments, offline backup/verify/restore, Prometheus metrics, and Helm/kustomize PVC plus named-caller/TLS overlays exist (G-37–G-65); concurrent loopback admission load is recorded in [evidence/admission-load.md](evidence/admission-load.md), restart cutover evidence across two restarts is recorded in [evidence/admission-restart.md](evidence/admission-restart.md), and the upstream manifest validator/scorer are offline-only. The owner selected etcd v3 transactions (RFC 0001 D1–D6); `pkg/lease.SnapshotBackend`, `backends/etcd`, `serve-etcd`, local real-etcd tests, Helm opt-in `admission.etcd` render mode, and direct adapter etcd mode with local fake-backend tests exist. Owner-cluster two-replica validation, real-etcd adapter integration, shared etcd audit sink, etcd backup/restore, and TLS/ACL cluster validation remain open (G-26 in-progress; [RFC 0001](docs/rfcs/0001-leader-election-fencing.md)), while HA admission serving remains a later step.
- Kubernetes version alignment (G-66 closed) and live-stack observability evidence (G-67 closed): both nested modules, chart `kubeVersion`, and digest-pinned kind/kube-scheduler/kubectl fixtures share a documented Kubernetes 1.35 matrix, with nested-module release/Makefile/CodeQL coverage and passing kind DRA/extender CI. The local stack includes an admission service, synthetic snapshot/traffic, a Prometheus scrape target, and `hack/observability-smoke.sh`; the GitHub-hosted run 50001436649 on `dev` commit `d8cd064` passed and is recorded in [evidence/observability-live.md](evidence/observability-live.md) (synthetic single-runner smoke). The DRA device backend remains synthetic and real-cluster conformance stays G-30.

## Later

- Multi-node real-GPU experiments with recorded configurations and failure injections.
- A reclaim controller integrated with the lease-owning scheduler/admission path and a multi-replica deployment that survive process restart without losing capacity.
- A same-workload harness against HAMi and Volcano, following [the comparison protocol](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/main/experiments/upstream-comparison/README.md). Until it runs, no win claim.
- Production hardening: upgrade safety, HA Alertmanager, and long-term storage.

## Research questions

- How much declared-versus-measured gap appears across GPU models and sharing forms?
- Which interference signals predict completion, and which only correlate with memory use?
- When does a cumulative ledger beat an instantaneous share on the same arrivals?
- Which cross-channel checks catch forged telemetry without rejecting honest nodes?
- How should a lease expire when the workload runtime stops reporting?

## Out of scope

- Replacing kube-scheduler.
- A raw throughput leaderboard.
- Claims about production clusters, real OOM rates, or a same-workload win over Volcano, Kueue, KAI, or HAMi.
- Proprietary hardware or a closed telemetry format.

## How items enter the roadmap

Open an issue with the `roadmap` label. A large item needs an RFC that states the problem, the failure mode, the experiment, and the evidence it will produce. Accepted items update this page and the issue. Rejected items stay closed with a reason.
