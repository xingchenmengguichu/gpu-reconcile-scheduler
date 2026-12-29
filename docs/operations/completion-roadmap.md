# Completion roadmap and gates


> **Historical record (2026-12-28):** current scope and status are defined by
> [Project scope](../scope.md). This page is retained for history and is not an active claim.

> Status: historical status board (frozen 2026-12-28) ｜ last updated: 2026-12-21.
>
> This was the historical planning board for closing local gaps. It links the
> [roadmap](../../ROADMAP.md), the [gap register](gap-register.md), and
> [requirements traceability](../architecture/requirements-traceability.md).
> A status moved only when a test, reproducible evidence, or an owner-approved
> run existed. PR counts and fixture additions did not move a gate by
> themselves. The tables below are historical records, not current
> requirements.

## Status vocabulary

| Status | Meaning |
|---|---|
| `local-done` | Implemented and verified locally with tests/evidence; no real-cluster, GPU, HA, registry, or security-certification claim added |
| `local-next` | Locally actionable next; blocked only on implementation/tests, not an owner environment |
| `environment-gated` | Harness/code exists, but the recorded run needs an approved environment (Docker/kind/GPU/etc.) that was unavailable; no run is claimed |
| `owner-blocked` | Requires owner approval of an environment, credentials, or scope before execution |
| `deferred` | Intentionally waits on a research/paper scope decision or a preceding gate |

At the freeze date the historical assessment recorded **research prototype B /
production readiness D+**. Current scope is in [Project scope](../scope.md).

## Gates

| Gate | Scope | Exit condition | State |
|---|---|---|---|
| Gate 0/1 — local kernel and contracts | Pure core, stage interfaces, persistence/lock contracts, strict JSON, local regression | Existing root/nested suites, guards, and deterministic evidence stay green | Established baseline; regression-only |
| Gate 2 — local runtime closure | Lifecycle controller, live telemetry truth/declared view, device backend abstraction, local HA/security hardening | Each wave item has local tests/evidence and explicit non-claims | Active (local Wave D/E items `local-done`; F/G local items remain) |
| Gate 3 — owner-approved validation | G-04 read-only cluster, G-16 real telemetry, Tier A single-node, G-05/G-30 real GPU/DRA/MIG, G-26 two-replica etcd/TLS/ACL, G-06 upstream, G-07 registry/digest | Owner approves exact environment/scope; raw sanitized bundle retained; protocol claims bounded | `owner-blocked` |
| Gate 4 — production/release | Multi-host HA, security operations, registry/digest release | Gate 2 and Gate 3 evidence plus operational/security review | Not reached |

## Wave board

| Wave | Item | Status | Evidence / acceptance | Related gap |
|---|---|---|---|---|
| D1 | Runtime config same-host advisory lock + persisted revision CAS | `local-done` | `pkg/filelock`; `pkg/runtimeconfig` locked read/check/write, stale-store `ErrRevisionConflict`, disk-divergence/corrupt fail-closed, `ErrCommitUncertain` and audit continuity retained; unit/race/process-contention tests | G-105 partial; identity/SSO/RBAC/tamper-evident audit remain open |
| D2 | Local real-etcd TLS endpoint test | `local-done` | `backends/etcd/run-local-etcd-tests.sh` starts plaintext plus TLS-only listener with ephemeral CA/server/client certs, `--client-cert-auth=true`, asserts TLS test PASS and plaintext rejection; `New` setup bounded by context; local run recorded in [evidence/etcd-ha.md](../../evidence/etcd-ha.md) | G-26 remains in-progress; owner-cluster etcd/TLS/ACL/HA not run |
| D3 | Admin auth config atomic hot reload | `local-done` | `-admin-auth-config` content polling swaps immutable credential snapshots; valid change takes effect atomically; corrupt/missing/duplicate-union reloads keep previous identities; tests cover swap, rejection, polling, concurrency | G-105 partial; no rotation/SSO/full RBAC/multi-replica claim |
| D4 | Kind Eviction/DRA transcript + artifact capture and run | `local-done` | `e2e.yml` and `dra-e2e.yml` tee full transcripts plus commit/run/cluster metadata and upload artifacts on success/failure. GitHub-hosted kind CI runs 50430233947 (Eviction) and 50430233983 (DRA single/multi) passed and uploaded artifacts; [evidence/eviction-kind.md](../../evidence/eviction-kind.md) and the 1.35 excerpt in [evidence/dra-conformance.md](../../evidence/dra-conformance.md) record the verified excerpts/hashes. The local host had no running Docker daemon and no `kind`, so local repeats were skipped; 14-day artifact retention is not durable raw-log storage | G-100/G-101 remain open for remaining boundaries (real-cluster conformance, durable logs, audit/RBAC) |
| E | Lease lifecycle controller + live telemetry adapter/declared-view projection | `local-done` | Pure controller tests plus `plugins/kube-scheduler/cmd/lease-controller` fake/httptest lifecycle tests and opt-in strict terminal-evidence mode; bounded live Prometheus/DCGM HTTP source and declared-view projection from authoritative snapshot+leases; optional Helm `leaseController` Deployment with Pod-watch RBAC, read-only security context, probes and Dockerfile added (render-only, disabled by default); cluster deployment/real telemetry remains G-16 owner-gated | G-105 lifecycle integration partial; G-16 owner-gated |
| F | Device enforcement decision and local backend abstraction | `local-done` | DRA-first binding recorded in [ADR 0012](../adr/0012-end-to-end-closure.md), with exact-selector claim/Pod preallocation and driver adoption in [ADR 0016](../adr/0016-dra-exact-selector-preallocation-and-flow-v2.md); [ADR 0018](../adr/0018-lifecycle-recovery-deploy-hardening-and-provider-prep.md) adds the provider-neutral `pkg/deviceprovider` inventory contract and offline nvidia-smi listing/CSV parser (not NVML, MIG creation, or NVIDIA DRA integration) plus configurable selector attribute domain/type. ADR 0021 adds optional render-only Helm `placementController` Job and `leaseController` Deployment templates, strict evidence wiring for DRA unprepare, and a measured-slice opt-in channel. ADR 0022 adds the strict offline provider profile model (model/MIG geometry, attribute domain, CDI vendor/class mapping, synthetic-only marker), synthetic whole-GPU/MIG CDI fixtures/schema validation, and the deterministic `provider-profile-cdi` experiment; [evidence/provider-profile-cdi.md](../../evidence/provider-profile-cdi.md). Remaining: real provider/NVIDIA DRA wiring, real CDI/runtime conformance, framework-runtime/custom-scheduler conformance, and real GPU/MIG/DRA hardware under G-05/G-30 | G-05/G-30 owner-gated for real hardware/cluster; G-106 remains in-progress |
| G | HA, operations, and security local hardening | `local-done` | Admission strict freshness/activation/evidence/slice flags render in file and etcd modes (including relocation of former etcd rejections); existing etcd TLS mounts/readiness/replica rendering retained. ADR 0022 adds multi-replica etcd PDB/preferred anti-affinity/topology-spread render fixtures and an automated real-etcd two-process pause/resume takeover, stale-writer fencing, snapshot save/restore drill (`TestEtcdHADrillAgainstRealEtcd`); [evidence/etcd-ha.md](../../evidence/etcd-ha.md) records the local run and says explicitly it is not owner-cluster HA. Tamper-evident audit only after external anchor/key/trust model; full RBAC/shared configuration remain open (G-100/G-105) | G-26/G-100/G-101/G-105 owner/design residuals remain; production Gate 4 open |
| H | Research/paper scope depth | `deferred` | Wait for paper scope decision; ADR 0005 keeps opt-in mechanisms default-off (GVD/queue/EDF/fairness/MIG depth) unless new evidence and scope justify wiring | G-98 boundary retained |
| L | Owner-approved real validation | `owner-blocked` | Execute only after per-step owner approval: G-04 read-only → G-16 live telemetry → Tier A single-node node-level smoke → G-05/G-30 real GPU/MIG/DRA/kube-scheduler → G-26 two-replica etcd/TLS/ACL → G-06 same-workload upstream → G-07 registry/digest | G-04–G-07, G-16, G-30, G-26 (owner portion) |

## End-to-end closure stream (ADR 0012)

| Stage | Status | Acceptance |
|---|---|---|
| Contract and audit | `local-done` | [End-to-end flow audit](../architecture/end-to-end-flow.md) and [ADR 0012](../adr/0012-end-to-end-closure.md) record the real code paths, missing links, authority rules, and non-claims; docs/link/provenance guards pass |
| Runtime truth | `local-done` | Additive pod UID/duration/device/partition lease fields, `pkg/leaseagent`, `plugins/kube-scheduler/cmd/lease-controller`, `pkg/telemetry.HTTPSource` with timeout/redirect/size/TLS bounds, and `ProjectDeclared`; fake-Pod/real-admission HTTP/lease tests. Real DCGM/Prometheus telemetry remains G-16 owner-gated |
| DRA-first placement and binding | `local-next` | Landed locally: `pkg/placement` with shared time-window kernel, `claim` package building exact-selector v1 ResourceClaims/Pods and preallocating pending `claim_id` leases, one-shot `placement-controller` + image Dockerfile, publisher node/device/card/partition attributes, DRA driver adoption/activation and fail-closed mismatch handling for preallocated leases, `pkg/dra.LeaseProtector`, adapter Pod UID propagation, and Flow v2 multi-node/link/stale/backfill/SMTP evidence ([ADR 0016](../adr/0016-dra-exact-selector-preallocation-and-flow-v2.md)). GitHub-hosted synthetic kind run 50467158988 (`kind DRA combined admission/controller`) passed exact-selector/CDI/lease/unprepare checks. ADR 0017 adds immutable allocation/claim/Pod UID binding, reservation-controller claim-at-hold/Pod-at-start runtime with chart/Dockerfile, per-claim driver quarantine, and an extended combined kind reservation scenario. The expanded combined kind run 50479995937 (job 155759774855) and final rerun 50481319134 passed the reservation-controller hold→claim→Pod→driver→unprepare path. ADR 0018 adds crash adoption/replay, Pod-aware lifecycle and active cancellation, quarantine device blocking, chart/security hardening, configurable selector attributes, and an offline device-provider contract. GitHub-hosted synthetic kind run 50708508718 (job 156473439705, head commit `88c590b`) passed the reservation path with the new Pod security context/node RBAC; `hack/verify-chart.sh` now locks the controller input/TLS/readiness/RBAC/NetworkPolicy fixtures. ADR 0022 adds the strict offline provider profile and synthetic whole-GPU/MIG CDI fixture validation plus the `provider-profile-cdi` experiment. Remaining: real device provider/NVIDIA DRA integration, framework-runtime/custom-scheduler conformance and owner-approved real GPU/MIG/cluster evidence (G-05/G-30, G-106) |
| Reservations and feedback | `local-done` | [ADR 0014](../adr/0014-shared-placement-window-and-reservation-semantics.md) unified the placement/reservation time kernel; [ADR 0015](../adr/0015-reservation-controller-notification-hardening-and-panel.md) adds the single-host `reservation-controller` (replan/hold/activation/reminders/terminal sync with loopback admission HTTP + loopback SMTP tests), writer locks, outbox cancel/prune/context-safe retries, secret-file SMTP loading, reservation/outbox metrics, Prometheus/chart alerts, Operations dashboard panels, runbook, and the corrected auto-refreshing read-only flow panel with size caps/path redaction/truncation flags. [ADR 0017](../adr/0017-allocation-identity-runtime-controller-and-occupancy.md) adds exact claim/Pod identity binding, claim-at-hold/Pod-at-start runtime, authenticated submit/cancel endpoints, chart deployment, reminder-before-hold/dead-letter requeue, current/newest-first source-timestamped panel, and reservation-kind CI coverage. [ADR 0018](../adr/0018-lifecycle-recovery-deploy-hardening-and-provider-prep.md) adds controller crash adoption and committed-window replay, Pod-aware lifecycle/active cancel, quarantine device blocking, chart readiness/TLS/inputs/security hardening, allowed images, configurable selector attributes, and offline device-provider preparation. Remaining: real device/NVIDIA DRA integration, real external SMTP deployment and owner-gated real-environment boundaries; no HA/CRD queue |
| Integrated simulation | `local-done` | Flow v2 (`pkg/flow` / `gpu-reconcile-scheduler flow`) runs four cards across two nodes with an NVLink ranking effect versus baseline, loopback admission, exact DRA core allocation, reservation hold/reminder, loopback SMTP delivery, no-backfill vs backfill wait/idle numbers, stale-card rejection and hold-failure replan, lifecycle heartbeat/completion, and cross-source panel invariants; [evidence/full-flow-local.md](../../evidence/full-flow-local.md) and [evidence/dra-preallocation-local.md](../../evidence/dra-preallocation-local.md) record transcripts/boundaries; the combined synthetic-device kind workflow run 50467158988 passed real kubelet driver/CDI/lease checks |
| Opt-in enforcement and integrated evidence | `local-done` | [ADR 0020](../adr/0020-contract-enforcement-refinements-and-model-v2.md) adds default-off terminal evidence + two-phase eviction, activation freshness/gate revalidation, strict freshness/declared-channel propagation, hold-safe planning + strict hard-end, admission/client/chart flags, contract-model-v2 (6 contract arms/13 detected mutants), and binding-freshness/lifecycle-evidence/hold-safe/deadline-queue/telemetry-queue/duration-fairness/integrated-stress experiments with negative/cost results retained. [ADR 0021](../adr/0021-strict-enforcement-production-integration.md) adds durable sticky terminal-evidence policy/lifetime bounds, reconciled unknown backend outcomes, activation-window enforcement, measured-slice opt-in accounting, strict two-phase snapshot/evidence semantics, strict flags in etcd/Helm (including optional lease/placement controller components), provenance/CI reproduction and real-etcd jobs, plus lease-identity/slice-accounting/strict-hard-end/controller-progress/contract-model-v3 evidence. [ADR 0022](../adr/0022-local-ha-provider-profile-and-experiment-closure.md) adds the top-level experiment inventory, expanded byte-reproduction coverage, explicit historical provenance classification, `provider-profile-cdi`/`slice-accounting-e2e`/`controller-loop` deterministic evidence, etcd HA render/drill, and offline provider-profile/CDI fixtures; default behavior/frozen baselines unchanged; no real-cluster/GPU/HA/upstream claim |

## Historical per-wave rules

These rules governed the historical planning board and are not current
requirements:

- One bottleneck per PR set, normally 1–2 PRs from `dev`, at most three open PRs.
- Every change included tests or evidence, documentation synchronization, and
  an explicit statement of what it did **not** prove.
- Work stopped and reported on real-cluster access, credentials, owner
  hardware, registry pushes, or any unapproved environment; logs and dates were
  never fabricated or backfilled into frozen evidence.
- Environment-gated runs retained sanitized raw transcripts/artifacts with
  commit, workflow, cluster alias, and command; unavailable environments were
  recorded as skips, not results.
- No assessment-score change without new traceable evidence; owner-gated gaps
  stayed open/in-progress until their acceptance conditions were met.
