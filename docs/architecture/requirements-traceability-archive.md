# Requirements and design traceability archive

> **Archived historical matrix (snapshot through 2026-12-22).** This page
> preserves the earlier traceability matrix unchanged, together with the
> historical README records moved out of the entry page on 2026-12-31. Current
> requirements and status are in [requirements traceability](requirements-traceability.md),
> [Project scope](../scope.md), and the [README](../../README.md).
>
> **Historical record (2026-12-28):** current scope and status are defined by
> [Project scope](../scope.md). This page is retained for history and is not an active claim.
>
> Status: historical traceability matrix ｜ last updated: 2026-12-21.
>
> Scope: the active repository `gpu-reconcile-scheduler` only. The [gap register](../operations/gap-register.md) is authoritative for gap status and acceptance; this page maps active goals and claims to code, tests, evidence, and the owner decision that gates the remaining work. It introduces no new measurements, changes no [assessment](assessment-2026-12.md) score, and does not promote archive or fixture results.

## Current snapshot (2026-12-22)

- **Matrix:** 34 traceability rows across 8 sections. State mix:
  `implemented` 7, `implemented (fixture)` 19, `opt-in` 5, `in-progress` 1,
  `archive-only` 1, `owner-gated` 1.
- **Owner gates:** G-04, G-05, G-06, G-07, G-16, and G-30 are
  `blocked (owner)`; G-26 and G-106 are `in-progress`; G-100, G-101, and
  G-105 are `open`.
- **Closed scope decisions:** G-11, G-31, G-32, G-33, G-97, G-98, and G-99 are
  `done` (G-33 is an owner-accepted limitation, not a complete scan).
- **How to read:** each row is a compact block — conclusion/claim and
  boundary, state, code, tests, evidence, and gap status/owner. State values
  are defined below. This page introduces no new measurements, changes no
  assessment score, and does not promote archive or fixture results; the
  [gap register](../operations/gap-register.md) is authoritative for status.

## State values

| State | Meaning |
|---|---|
| `implemented` | Default code path in this repository, covered by unit, contract, or tagged CI tests. |
| `implemented (fixture)` | Covered only on synthetic, kind, snapshot, or loopback fixtures; not validated on a real cluster, real GPU, or upstream deployment. |
| `opt-in` | Exists as an optional library, flag, or hook; the default service or path does not consume it. |
| `archive-only` | No active implementation or evidence; research or results live only in the archived repository. |
| `owner-gated` | Next step needs an owner decision, approval, or environment. In the gap register G-04–G-07, G-16, and G-30 are `blocked (owner)`; G-26 is `in-progress` with owner-cluster validation still open. |
| `open` | Tracked self or environment gap with no accepted closing evidence yet. |
| `in-progress` | Partially landed, with an owner decision or action still open (G-26). |

## Status groups and scope decisions

### Owner-gated set and accepted ADRs

- **Owner-gated set:** G-04, G-05, G-06, G-07, G-16, G-30.
- **G-26 `in-progress`:** etcd backend, Helm opt-in `admission.etcd` render
  mode, and adapter direct mode landed locally; owner-cluster validation
  remains blocked.
- **Done:** G-11, G-33, G-97 (G-33 is an owner-accepted limitation, not a
  complete scan); G-31/G-32 are `done` as owner scope decisions keeping the
  archive frozen.
- **ADR 0005 scope:** G-98 and G-99 are `done` by accepted
  [ADR 0005](../adr/0005-local-gap-scope.md) (opt-in mechanisms remain
  library/opt-in; partition stays planner-only and is excluded from release
  images); G-100, G-101, and G-105 remain open for their remaining boundaries.
- **[ADR 0006](../adr/0006-local-identity-policy-and-archive-boundaries.md)
  (Accepted):** records the local identity/topology-policy/console/archive
  decisions and added residual rows G-102–G-105.
- **[ADR 0007](../adr/0007-live-lease-form-and-dra-identity.md) (Accepted):**
  records the opt-in strict card form policy, cross-replica live lease
  visibility, and DRA card identity mapping/static ownership contract that
  close G-102–G-104; G-105 remained open for runtime-config durability/roles.
- **[ADR 0008](../adr/0008-console-roles-ownership-rate-limit-and-evidence.md)
  (Accepted):** records browser-verified console fixes/screenshots, optional
  static named admin roles, bilateral static ownership enforcement (G-102
  evidence), opt-in per-credential admission rate limiting (G-100 partial),
  dense repeats/metadata sidecars (G-101 partial), and the default-path opt-in
  guard (G-98 guard).
- **[ADR 0009](../adr/0009-local-evidence-eviction-config-etcd.md)
  (Accepted):** records the local k3s real-GPU smoke evidence, local Eviction
  harness, single-writer durable runtime config, optional mTLS/node-scoped
  ingest, local etcd fault evidence with RFC 0003, and accepts ADR 0005;
  G-100, G-101, and G-105 remain open for their remaining boundaries.
- **[ADR 0010](../adr/0010-local-correctness-and-integration-hardening.md)
  (Accepted):** records the local correctness and integration hardening wave:
  lease activation overlays, strict whole/vGPU slice-reservation memory fit,
  DRA-claim pass-through, full-cluster adapter topology inventory, collector
  sample timestamps, readiness alignment, runtime-config commit-uncertain
  semantics, and validation/state-machine hardening.
  - It adds no real-cluster, GPU, HA, registry, or security evidence and
    closes no owner-gated gap.
  - A closed self-gated row is not evidence for any owner-gated item.

### Wave status and Wave D hardening

- Wave status is tracked on the
  [completion roadmap](../operations/completion-roadmap.md).
- Local Wave D hardening (runtimeconfig same-host advisory lock plus persisted
  revision CAS, local real-etcd TLS-only listener evidence, admin-auth config
  atomic content reload, and kind Eviction/DRA transcript capture) closes no
  gap and adds no real-cluster, GPU, HA, registry, upstream, or
  security-certification evidence.
- GitHub-hosted kind CI runs 50430233947 and 50430233983 passed and uploaded
  transcript artifacts; [evidence/eviction-kind.md](../../evidence/eviction-kind.md)
  plus the 1.35 excerpt in
  [evidence/dra-conformance.md](../../evidence/dra-conformance.md) record
  verified excerpts/hashes.
- The local host had no Docker daemon/kind and the host-run environment remains
  unrun.

### ADR 0021 production integration

- Landed locally under opt-in flags: strict terminal-evidence policy is
  durable/sticky across reopen with lifetime bounds, activation-window
  rejection, reconciled unknown backend outcomes, opt-in measured-slice
  accounting, strict two-phase terminal evidence and file-backed snapshots,
  and strict flags/evidence paths across
  admission/extender/plugin/etcd/controllers/driver.
- New local evidence: [lease-identity](../../evidence/lease-identity.md),
  [slice-accounting](../../evidence/slice-accounting.md),
  [strict-hard-end](../../evidence/strict-hard-end.md),
  [controller-progress](../../evidence/controller-progress.md), and
  [contract-model-v3](../../evidence/contract-model-v3.md).
- Legacy defaults and owner-gated/real-environment boundaries remain
  unchanged.

### End-to-end closure audit (G-106)

- Recorded in [end-to-end-flow.md](end-to-end-flow.md) with
  [ADR 0012](../adr/0012-end-to-end-closure.md).
- Landed locally: exact device authority/DRA contracts (ADR 0013), the shared
  placement/reservation time kernel (ADR 0014), the local reservation
  controller/outbox/metrics/panel (ADR 0015), exact-selector preallocation +
  driver adoption + Flow v2 (ADR 0016), the optional Helm reservation-controller
  component and runtime identity binding (ADR 0017), and
  lifecycle/crash-recovery/deploy hardening plus offline device-provider
  preparation (ADR 0018).
- Still open: framework-runtime/custom-scheduler conformance, real device
  provider/NVIDIA DRA integration, and owner-gated real-environment items.
- The closure stages in that audit remain `in-progress`; none changes an
  assessment score or claims real-cluster, real-GPU/MIG, HA, external-email,
  registry, or security-certification evidence.

### Local closure waves (2026-12-19 to 2026-12-21)

**2026-12-19 local closure wave.** `pkg/leaseagent`, `cmd/lease-controller`,
bounded `pkg/telemetry.HTTPSource`, `pkg/placement`, optional DRA driver
admission lease coupling, `pkg/reservation`, `pkg/notify`, the console
Scheduling flow card, and `pkg/flow`/`flow` CLI landed with unit/loopback tests
and [evidence/full-flow-local.md](../../evidence/full-flow-local.md).

**First post-audit correctness wave (ADR 0013–ADR 0016).**

- [ADR 0013](../adr/0013-device-authority-ownership-and-dra-lease-contract.md)
  adds admission-enforced exact device/partition conflicts, caller owner
  capability, multi-partition card mapping, lease source scoping, retry-safe
  DRA lease attempts, recovery live-lease verification, and qualified
  lease-protector matching.
- [ADR 0014](../adr/0014-shared-placement-window-and-reservation-semantics.md)
  unifies immediate placement and reservation on `pkg/placement.PlanWindows`,
  carries scheduled lease windows, separates requested lead/scheduling
  wait/idle-gap metrics, deduplicates held bookings with live leases, and adds
  rejection/auto-replan/cancel-release handling.
- [ADR 0015](../adr/0015-reservation-controller-notification-hardening-and-panel.md)
  adds the single-host `reservation-controller` with loopback admission HTTP +
  loopback SMTP tests, writer locks, hardened outbox/SMTP secret loading,
  reservation/outbox metrics, alerts, Operations dashboard panels, runbook, and
  corrected auto-refreshing read-only flow panel with size caps/path
  redaction.
- [ADR 0016](../adr/0016-dra-exact-selector-preallocation-and-flow-v2.md) adds
  `claim_id` preallocated leases, exact-selector ResourceClaim/Pod building,
  one-shot placement-controller, driver adoption/activation, Flow v2
  (multi-node link rank, loopback SMTP, backfill baseline, stale/hold-failure
  replan, panel invariants), and the combined kind script, which passed
  GitHub-hosted synthetic kind run 50467158988 (job 155719872032).
- Local tests/evidence are synthetic/loopback or synthetic-kind; real
  framework-runtime/custom-scheduler conformance, cluster deployment of
  controllers, real telemetry/GPU/MIG, HA, and external SMTP/Alertmanager email
  remain open. No assessment score or owner-gated gap changes.

**Runtime identity and reservation path (ADR 0017).**

- [ADR 0017](../adr/0017-allocation-identity-runtime-controller-and-occupancy.md)
  closes the audited runtime disconnect:
  - immutable allocation/claim/Pod UID binding with an admission bind
    transition;
  - no idle reclaim of active exact-device leases;
  - reservation controller claim-at-hold/Pod-at-start execution with
    `-create-workloads` and authenticated submit/cancel endpoints;
  - per-claim driver recovery quarantine;
  - hold-window and active-lease occupancy fixes;
  - declared/measured gap preservation;
  - partition capacity checks;
  - path-based bounded topology ranking;
  - reminder-before-hold ordering/dead-letter requeue;
  - source-timestamped current-first panel;
  - Helm deployment/Dockerfile for reservation-controller;
  - the synthetic combined kind reservation scenario.
- The expanded synthetic-device combined kind run 50479995937 (job
  155759774855) and rerun 50481319134 passed the reservation-controller path
  (lease `lease-2`, exact claim, bound Pod UID, unprepare release) alongside the
  one-shot path.

**Lifecycle recovery and deployment hardening (ADR 0018).**

- [ADR 0018](../adr/0018-lifecycle-recovery-deploy-hardening-and-provider-prep.md)
  adds crash adoption/committed-window replay, Pod-aware lifecycle and active
  cancel, quarantine device blocking, chart inputs/TLS/readyz/RBAC hardening,
  allowed images, configurable selector attributes, and offline
  device-provider preparation.
- Synthetic kind run 50708508718 (job 156473439705, head `88c590b`) passed the
  reservation path with the new Pod security context/node RBAC.
- G-106 remains `in-progress` for owner-gated real-environment and
  framework-runtime items.

**Formal/contract positioning (ADR 0019).**

- 2026-12-21 positioning update:
  [ADR 0019](../adr/0019-formal-contract-positioning-and-evidence-scope.md)
  selects the formal/contract route and narrows the contribution to the
  binding-time declared/measured consistency contract closed with the immutable
  allocation/terminal-occupancy lease contract in a reference implementation.
- [formal-contract.md](formal-contract.md) records C1–C5 with proof sketches,
  assumptions, and limits; [related work](../comparisons/related-work.md)
  records verified nearest work (No Capacity Resurrection arXiv:2612.26410,
  Duration-Aware GPU-Time Accounting, AdmiRL, adjacent queue/occupancy papers;
  Ghost Occupancy remains unresolved/unverified).
- Offline contract-model and gap/recovery/sensitivity/reservation evidence are
  local deterministic checks, not machine-checked proofs or
  real-cluster/GPU/upstream results; no assessment score or owner-gated status
  changes.

**Opt-in enforcement refinements (ADR 0020).**

- [ADR 0020](../adr/0020-contract-enforcement-refinements-and-model-v2.md) adds
  default-off enforcement refinements with legacy parity: terminal evidence in
  lease/execute/admission HTTP-client and two-phase preemption eviction;
  activation-time gate/freshness revalidation plus strict
  freshness/declared-freshness config/protocol/Helm wiring; hold-interval-aware
  planning and strict hard-end projection/activation; admission/client/Helm
  flags.
- New bounded/policy evidence records both strict zero-violation results and
  costs: [contract-model-v2](../../evidence/contract-model-v2.md),
  [deadline-queue](../../evidence/deadline-queue.md),
  [telemetry-queue](../../evidence/telemetry-queue.md),
  [duration-fairness](../../evidence/duration-fairness.md),
  [binding-freshness](../../evidence/binding-freshness.md),
  [lifecycle-evidence](../../evidence/lifecycle-evidence.md),
  [hold-safe](../../evidence/hold-safe.md), and
  [integrated-stress](../../evidence/integrated-stress.md).
- Hidden slice occupancy remains a fail-open boundary and legacy defaults
  remain unchanged; real-environment gates remain owner-gated.

## Pre-bind gate, feasibility, and score

### 01. Gate/feasibility safety and score cannot override

**Conclusion / claim & boundary.** Reject a declared fit when measured free minus margin is below the request, or the
sample is missing, stale, or later than the scheduling clock; a score never overrides
a hard constraint.

- **State:** `implemented`
- **Code:** `pkg/reconcile/reconcile.go`; `pkg/feasibility/feasibility.go`;
`pkg/scoring/scoring.go`; `pkg/directory/directory.go`; `pkg/config/config.go`

- **Tests:** `pkg/reconcile/reconcile_test.go`; `pkg/reconcile/monotonic_test.go`;
`pkg/feasibility/feasibility_test.go`; `pkg/scoring/scoring_test.go`;
`pkg/scenarios/scenarios_test.go`

- **Evidence:** `evidence/reconcile-gate.md`; `evidence/interference-placement.md`;
`evidence/comparison-matrix.md`; `make demo`

- **Gap status / owner:** G-17 (scorer memory contract), G-18 (gang feasibility) done, self

### 02. Gap, noise, margin, and dense evidence on anchors and synthetic traces

**Conclusion / claim & boundary.** The declared-versus-measured gap, noise/margin trade-off, and dense behavior are
measured on anchors and synthetic traces, not a fleet.

- **State:** `implemented (fixture)`
- **Code:** `experiments/real-gap-anchor/measure.py`;
`experiments/small-pod-anchor/measure_many.py`; `experiments/telemetry-noise/main.go`
; `pkg/telemetry/`

- **Tests:** `experiments/telemetry-noise/main_test.go`; `pkg/telemetry/*_test.go`;
`test/provenance/provenance_test.go`

- **Evidence:** `evidence/real-gap-anchor.md`; `evidence/real-gap-remeasurement.md`;
`evidence/small-pod-anchor.md`; `evidence/telemetry-noise.md`;
`evidence/dense-packing.md`; `evidence/dense-sensitivity.md`;
`evidence/dense-capacity.md`

- **Gap status / owner:** Synthetic/single-platform boundary; real cluster and telemetry owner-gated G-04, G-16
(blocked)

### 03. CUSUM, trust, and ledger are opt-in; ledger fairness is negative

**Conclusion / claim & boundary.** Sequential/baseline CUSUM gate, cross-channel trust check, and cumulative/weighted
ledger exist as libraries; the default gate and service paths do not use them and the
ledger-wiring fairness hypothesis was not supported.

- **State:** `opt-in`
- **Code:** `pkg/reconcile/cusum.go`; `pkg/trust/trust.go`; `pkg/ledger/ledger.go`;
`pkg/ledger/service.go`

- **Tests:** `pkg/reconcile/cusum_test.go`; `pkg/trust/trust_test.go`; `pkg/ledger/*_test.go`;
`experiments/ledger-wiring/main_test.go`

- **Evidence:** `evidence/trust-check.md`; `evidence/governance-ledger.md`;
`evidence/ledger-wiring.md`

- **Gap status / owner:** G-25, G-34 done; G-98 done (ADR 0005 accepted boundary keeps library/opt-in; default
service unchanged); no production service consumes the weighted ledger

### 04. Opt-in topology hierarchy and policy

**Conclusion / claim & boundary.** A standalone opt-in topology library validates a caller-declared Node -> Switch ->
Rack -> Domain hierarchy and explicit PCIe/NVLink links, filters by constraints, ranks
candidates with deterministic int64 locality/fault-domain/bandwidth scores, and
exposes strict JSON validation plus aggregate fragmentation/headroom helpers;
`pkg/scheduling` composes it with base scoring only when explicit weights are
configured, and default zero/missing weights preserve the legacy path. It is not wired
into the default gate/scorer/plugin/partition planner and does not discover fabric or
model collectives.

- **State:** `opt-in`
- **Code:** `pkg/topology/topology.go`; `pkg/topology/ranking.go`; `pkg/topology/adapter.go`;
`pkg/topology/json.go`; `pkg/topology/fragmentation.go`; `pkg/scheduling/policy.go`

- **Tests:** `pkg/topology/*_test.go`; `pkg/scheduling/*_test.go`; `pkg/extender/policy_test.go`
; `plugins/kube-scheduler/policy_test.go`; `internal/cli/topology_test.go`;
`internal/mcp/mcp_test.go`

- **Evidence:** `docs/architecture/math-model.md`; `docs/research/algorithm-catalog.md`;
[ADR 0006](../adr/0006-local-identity-policy-and-archive-boundaries.md)

- **Gap status / owner:** Caller-declared model and aggregate-capacity proxies only; synthetic/default-parity
tests; no fabric/bandwidth/collective or default scheduling change

### 05. Optional card identity, node mapping, and static ownership

**Conclusion / claim & boundary.** Optional card identity fields (UUID/PCIAddress) and strict `pkg/nodemap` node aliases
are additive and keep existing CardIDs/journals; UUID uniqueness is global and PCI
uniqueness is node-local; unsupported/ambiguous aliases or conflicting identities fail
closed. DRA devices can optionally map to canonical card identity through strict
`-device-map` and publish identity/form attributes; the static ownership manifest is
enforced on DRA startup and on admission/extender/adapter lease paths for new
creates/decisions, while shared atomic occupancy remains separate.

- **State:** `implemented (fixture)`
- **Code:** `pkg/model/types.go`; `pkg/model/identity.go`; `pkg/nodemap/nodemap.go`;
`pkg/cardownership/*`; `pkg/dra/{dra,mapping,ownership}.go`;
`pkg/admission/handler.go`; `pkg/extender/{server,standard}.go`;
`plugins/kube-scheduler/{plugin,direct}.go`;
`plugins/dra-driver/{cmd/dra-driver/main.go,internal/driver/publisher.go}`;
`api/protocol/types.go`; `pkg/telemetry/{parse,telemetry,dcgm,declared}.go`;
`pkg/admission/cards.go`; `plugins/kube-scheduler/cardsource.go`

- **Tests:** `pkg/model/identity_test.go`; `pkg/nodemap/nodemap_test.go`;
`pkg/cardownership/*_test.go`; `pkg/dra/{mapping,ownership}_test.go`;
`pkg/admission/ownership_test.go`; `pkg/extender/ownership_test.go`;
`plugins/kube-scheduler/ownership_test.go`;
`plugins/dra-driver/internal/driver/mapping_test.go`;
`plugins/dra-driver/cmd/dra-driver/startup_test.go`; `api/protocol/types_test.go`;
`pkg/telemetry/identity_test.go`; `pkg/admission/cards_identity_test.go`;
`pkg/extender/identity_test.go`; `plugins/kube-scheduler/cardsource_test.go`

- **Evidence:** [ADR 0006](../adr/0006-local-identity-policy-and-archive-boundaries.md);
[ADR 0007](../adr/0007-live-lease-form-and-dra-identity.md);
[ADR 0008](../adr/0008-console-roles-ownership-rate-limit-and-evidence.md);
`docs/architecture/overview.md`

- **Gap status / owner:** Legacy 4-column and protocol compatibility tested; no hardware probing or ID rewrite;
G-102 done for mapping/bilateral static mutual-exclusion contract; shared atomic
occupancy and real GPU/MIG remain out of scope (G-05/G-30 owner-gated)

### 06. Opt-in strict card form policy

**Conclusion / claim & boundary.** Opt-in `Card.Form` policy keeps legacy aggregate sharing by default; strict mode makes
`whole` / `vgpu` cards exclusive full-card leases (empty card, all card slices
reserved, `0 < pod memory <= card capacity` under the normal gate
margin/freshness/measured-free check), rejects empty/unknown forms with `form_policy`
, and is propagated through scheduling, admission, preemption, extender, MCP, adapter,
CLI/config/Helm.

- **State:** `opt-in`
- **Code:** `pkg/feasibility/feasibility.go`; `pkg/scoring/scoring.go`;
`pkg/scheduling/policy.go`; `pkg/gang/gang.go`; `pkg/admission/{handler,server}.go`
; `pkg/plugin/plugin.go`; `pkg/preempt/{preempt,transaction}.go`;
`pkg/extender/server.go`; `pkg/config/config.go`;
`plugins/kube-scheduler/{plugin,direct}.go`; `internal/cli/{extender,serve}.go`

- **Tests:** `pkg/feasibility/feasibility_test.go`; `pkg/scoring/scoring_test.go`;
`pkg/*/form_policy_test.go`; `internal/cli/form_policy_test.go`;
`internal/mcp/form_policy_test.go`; `plugins/kube-scheduler/form_policy_test.go`;
`hack/verify-chart.sh`

- **Evidence:** [ADR 0007](../adr/0007-live-lease-form-and-dra-identity.md);
[ADR 0010](../adr/0010-local-correctness-and-integration-hardening.md);
`docs/integrations/kube-scheduler-extender.md`

- **Gap status / owner:** G-104 done; legacy/default parity and telemetry missing-form default tested; no real
hardware claim

## Lease lifecycle and reclaim

### 07. Five-state lease with one terminal exit

**Conclusion / claim & boundary.** Every occupancy is a five-state lease with one terminal exit; completion, eviction,
and fixed-window reclaim return capacity in the same operation. Pending leases always
overlay snapshots and active leases use activation/start semantics so a post-sample
PreBind activation stays in capacity overlays.

- **State:** `implemented`
- **Code:** `pkg/lease/lease.go`; `pkg/lease/journal.go`; `pkg/execute/execute.go`;
`pkg/execute/restore.go`

- **Tests:** `pkg/lease/lease_test.go`; `pkg/lease/lifecycle_test.go`;
`pkg/execute/execute_test.go`; `pkg/execute/restore_test.go`;
`pkg/scenarios/scenarios_test.go`

- **Evidence:** `evidence/idle-reclaim.md`; `make demo`;
[ADR 0010](../adr/0010-local-correctness-and-integration-hardening.md)

- **Gap status / owner:** G-02, G-13, G-28, G-35, G-36, G-61, G-81, G-85, G-86 done, self

### 08. Background recover loop and restore-before-serving

**Conclusion / claim & boundary.** A background single-writer recover loop ( `recover -watch` ) and `RestoreFromJournal`
rebuild occupancy, reclaim before serving, persist each pass, and optionally compact
old terminal leases.

- **State:** `implemented`
- **Code:** `pkg/execute/restore.go`; `pkg/execute/service.go`; `pkg/execute/loop.go`;
`internal/cli/recover.go`; `pkg/lease/journal.go`

- **Tests:** `pkg/execute/restore_test.go`; `pkg/execute/service_test.go`;
`pkg/execute/loop_test.go`; `internal/cli/recover_test.go`

- **Evidence:** `evidence/idle-reclaim.md`; `docs/architecture/persistence-ha.md`
- **Gap status / owner:** G-13, G-27, G-28, G-36, G-61 done; foreground single-writer only; etcd local modes
exist but owner-cluster validation is blocked (G-26 in-progress)

### 09. Opt-in idle CUSUM detector

**Conclusion / claim & boundary.** Idle CUSUM with cleanup buffer is an opt-in detector over injected activity samples;
the fixed window remains default and there is no real slow-memory source or service
wiring.

- **State:** `opt-in`
- **Code:** `pkg/execute/idle.go`
- **Tests:** `pkg/execute/idle_test.go`; `pkg/execute/clock_idle_test.go`
- **Evidence:** `evidence/idle-reclaim.md`; [assessment](assessment-2026-12.md) §5
- **Gap status / owner:** G-25 done; real telemetry owner-gated G-16 (blocked); G-98 done (
[ADR 0005](../adr/0005-local-gap-scope.md) Accepted keeps opt-in)

### 10. Opt-in strict enforcement and two-phase paths

**Conclusion / claim & boundary.** Opt-in strict enforcement adds terminal evidence and two-phase eviction for active
releases, durable sticky evidence policy and observation-time lower bounds, reconciled
backend unknown outcomes, commit-time activation clock revalidation (
`TransitionOptions.Now` / `ActivateWithCheckAt` ) for gate/freshness/device/window,
reset Pod/claim UID-or-annotation identity checks, activation-window rejection, strict
freshness/declared-freshness config and protocol validation, hold-interval-aware
planning, strict hard-end projection/activation, evidence-aware
DRA-driver/lease-controller paths, and opt-in measured-slice accounting (
`RequireSliceAccounting`, optional Card fields). Legacy defaults and frozen baselines
remain unchanged; without a measured-slice channel or with the flag off, hidden slice
occupancy remains fail-open.

- **State:** `opt-in`
- **Code:** `pkg/lease/{evidence,journal,lease,bind,cards}.go`; `pkg/execute/execute.go`;
`pkg/preempt/{two_phase,preempt,snapshot_store}.go`; `pkg/flow/{flow,eviction}.go`;
`pkg/admission/{handler,server}.go`; `pkg/admission/client/client.go`;
`pkg/leaseagent/agent.go`; `pkg/reconcile/reconcile.go`;
`pkg/model/{types,slice_accounting}.go`;
`pkg/telemetry/{telemetry,declared,project}.go`; `pkg/config/config.go`;
`pkg/extender/{server,admin,standard}.go`; `pkg/placement/window.go`;
`pkg/reservation/planner.go`;
`plugins/kube-scheduler/{plugin.go,cmd/lease-controller,cmd/reservation-controller}`;
`plugins/dra-driver/internal/driver/leases.go`; `internal/cli/{extender,serve}.go`;
`backends/etcd/cmd/serve-etcd/main.go`; `api/protocol/types.go`;
`deploy/helm/gpu-reconcile-scheduler/{values.yaml,templates/deployment.yaml,templates/lease-controller.yaml,templates/placement-controller.yaml}`

- **Tests:** `pkg/lease/{evidence,strict_refinement,activation_commit_clock}_test.go`;
`pkg/execute/evidence_test.go`;
`pkg/preempt/{two_phase,strict_two_phase,declared_freshness}_test.go`;
`pkg/admission/{fresh_activation,terminal_evidence,strict_enforcement,process_restart,activation_commit_clock}_test.go`
; `pkg/admission/client/{activation_error,terminal_evidence}_test.go`;
`pkg/leaseagent/agent_test.go`; `pkg/extender/{freshness,slice_accounting}_test.go`;
`pkg/config/{freshness,slice_accounting}_test.go`;
`pkg/reconcile/slice_accounting_test.go`;
`pkg/placement/{window_optin,window_gate_validation}_test.go`;
`pkg/reservation/window_optin_test.go`; `plugins/kube-scheduler/freshness_test.go`;
`plugins/kube-scheduler/fresh_activation_local_test.go`;
`plugins/kube-scheduler/cmd/lease-controller/{strict_evidence,hold_safe}_test.go`;
`plugins/kube-scheduler/cmd/reservation-controller/{hold_safe,reset_fault,reset_identity}_test.go`
; `pkg/flow/flow_test.go`;
`plugins/dra-driver/internal/driver/{leases_test,lease_http_test}.go`;
`internal/cli/freshness_test.go`; `backends/etcd/cmd/serve-etcd/main_test.go`;
`hack/verify-chart.sh`

- **Evidence:** [ADR 0020](../adr/0020-contract-enforcement-refinements-and-model-v2.md);
[ADR 0021](../adr/0021-strict-enforcement-production-integration.md);
[contract-model-v2](../../evidence/contract-model-v2.md);
[contract-model-v3](../../evidence/contract-model-v3.md);
[contract-refinement-v3](../../evidence/contract-refinement-v3.md);
[contract-model-v6](../../evidence/contract-model-v6.md);
[contract-refinement-v4](../../evidence/contract-refinement-v4.md);
[controller-admission-restart-v2](../../evidence/controller-admission-restart-v2.md);
[two-phase-local-flow](../../evidence/two-phase-local-flow.md);
[binding-freshness](../../evidence/binding-freshness.md);
[lifecycle-evidence](../../evidence/lifecycle-evidence.md);
[hold-safe](../../evidence/hold-safe.md);
[integrated-stress](../../evidence/integrated-stress.md);
[lease-identity](../../evidence/lease-identity.md);
[slice-accounting](../../evidence/slice-accounting.md);
[strict-hard-end](../../evidence/strict-hard-end.md);
[controller-progress](../../evidence/controller-progress.md);
[admission-restart](../../evidence/admission-restart.md)

- **Gap status / owner:** Opt-in legacy-parity tests; hidden-slice fail-open boundary retained without measured
channel/flag; no real-GPU/cluster/HA claim

### 11. Delete UID preconditions and reset fault paths

**Conclusion / claim & boundary.** Reservation-controller cleanup deletes bind the observed non-empty UID as
`DeleteOptions.Preconditions.UID`; empty/mismatched UID fails closed, a same-name
replacement survives, and reset fault paths preserve the request/lease and recover
(O3.6).

- **State:** `implemented (fixture)`
- **Code:** `plugins/kube-scheduler/cmd/reservation-controller/runtime.go`;
`plugins/kube-scheduler/claim/runtime.go`;
`plugins/kube-scheduler/cmd/reservation-controller/controller_reset_fault_matrix_test.go`

- **Tests:** `plugins/kube-scheduler/cmd/reservation-controller/reset_identity_test.go`;
`plugins/kube-scheduler/claim/claim_test.go`;
`plugins/kube-scheduler/cmd/reservation-controller/controller_reset_fault_matrix_test.go`
; `experiments/contract-model-v7/main_test.go`

- **Evidence:** [ADR 0026](../adr/0026-delete-uid-preconditions-and-reset-fault-matrix.md);
[contract-model-v7](../../evidence/contract-model-v7.md);
[controller-reset-faults](../../evidence/controller-reset-faults.md);
[proof-obligations.md](proof-obligations.md)

- **Gap status / owner:** Local fake-client/loopback only; assumes API server/fake-client atomic
UID-precondition enforcement; no real API server/kubelet/cluster/HA claim; G-100/G-30
remain open/blocked

### 12. Gang/preemption transaction and local Eviction adapter

**Conclusion / claim & boundary.** Gang placement and preemption provide planners plus a transactional executor with
rollback over injected hooks; `pkg/preempt` also provides a local standard-library
HTTP `policy/v1` Eviction client adapter and `NewEvictionHook` bridge with `httptest`
coverage and a synthetic-kind Eviction smoke ( `evidence/eviction-kind.md`, run
`50430233947` ), plus an opt-in two-phase local flow adapter/CLI (
`flow -two-phase-eviction` ) over the library/snapshot path with default flow
unchanged; no custom-scheduler runtime, deployed two-phase controller, or real-cluster
conformance.

- **State:** `implemented (fixture)`
- **Code:** `pkg/gang/gang.go`; `pkg/preempt/preempt.go`; `pkg/preempt/transaction.go`;
`pkg/preempt/eviction.go`; `pkg/flow/flow.go`; `pkg/flow/eviction.go`;
`internal/cli/flow.go`

- **Tests:** `pkg/gang/*_test.go`; `pkg/preempt/*_test.go`; `pkg/flow/flow_test.go`;
`test/contract/quota_boundary_test.go`; `test/e2e/kind/eviction.sh`

- **Evidence:** [overview](overview.md); [design review](design-review.md) plugin readiness;
[assessment](assessment-2026-12.md) §5;
[eviction kind evidence](../../evidence/eviction-kind.md);
[two-phase-local-flow](../../evidence/two-phase-local-flow.md)

- **Gap status / owner:** G-14, G-18, G-64, G-69, G-76, G-85, G-86 done; G-98 done, G-100 partially closed with
synthetic kind evidence; real cluster integration owner-gated G-30 (blocked)

## Persistence, journal, admission, audit, and backup

### 13. Single-writer journal and admission API

**Conclusion / claim & boundary.** A single-writer JSON journal and the `serve` HTTP admission API persist
trusted-snapshot leases with named callers/tenant allow-lists, per-lease ownership,
commit-time freshness, create/transition `request_id` idempotency, pending
lifecycle/heartbeat, reclaim/retention, bounded timeouts/readiness, and metrics;
readiness checks card-source freshness and lease-owned card availability; the Go
client and tagged adapter can delegate lease lifecycle (HTTP admission client or
direct store-backed mode with opt-in Helm render support) with hardened remote
validation/error classification. `GET /live-leases` provides a minimized
full-visibility pending/active view for explicit adapter hydration; optional
`-ownership-file` rejects new creates on non-lease cards while preserving replays, and
opt-in per-credential rate limiting returns 429/Retry-After with metrics.

- **State:** `implemented (fixture)`
- **Code:** `pkg/lease/journal.go`; `pkg/lease/lock.go`; `pkg/lease/tombstone.go`;
`pkg/admission/*.go`; `pkg/admission/client/client.go`; `pkg/cardownership/*`;
`internal/cli/serve.go`

- **Tests:** `pkg/lease/*_test.go`; `pkg/admission/*_test.go`;
`pkg/admission/process_restart_test.go`; `pkg/admission/client/*_test.go`;
`pkg/cardownership/*_test.go`; `plugins/kube-scheduler/livelease_test.go`;
`internal/cli/serve_test.go`; `experiments/admission-load/*_test.go`;
`experiments/admission-restart/*_test.go`; `test/e2e/local/run.sh`

- **Evidence:** `evidence/admission-load.md`; `evidence/admission-restart.md`;
`evidence/controller-admission-restart-v2.md`; `docs/architecture/persistence-ha.md`
; [ADR 0007](../adr/0007-live-lease-form-and-dra-identity.md);
[ADR 0008](../adr/0008-console-roles-ownership-rate-limit-and-evidence.md);
[ADR 0010](../adr/0010-local-correctness-and-integration-hardening.md)

- **Gap status / owner:** G-37–G-65 admission/ops rows and G-76, G-81, G-82–G-86 done; G-103 done for minimized
live visibility and opt-in hydration; G-100 partially improved with per-process rate
limiting, optional admin/admission mTLS client verification, per-node ingest scope,
and the local kind Eviction smoke harness (synthetic single-node kind run
`50430233947` passed; [evidence/eviction-kind.md](../../evidence/eviction-kind.md);
tamper-evident audit, distributed rate limits, full RBAC, and real-cluster conformance
remain open); single-host loopback/kind fixtures only; G-26 in-progress, no HA

### 14. Audit log rotation and offline backup/restore

**Conclusion / claim & boundary.** The optional audit log is fsynced, strictly sequenced, size-rotated with optional gzip
segments and crash recovery; offline backup create/verify/restore uses a SHA-256
manifest, journal/audit cross-checks, staged rollback, and a quiesced writer.

- **State:** `implemented`
- **Code:** `pkg/admission/audit.go`; `pkg/admission/backup.go`; `pkg/admission/restore.go`;
`internal/cli/serve.go`; `internal/cli/backup.go`; `internal/cli/paths.go`;
`deploy/helm/gpu-reconcile-scheduler/values.yaml`

- **Tests:** `pkg/admission/audit*_test.go`; `pkg/admission/backup*_test.go`;
`pkg/admission/restore*_test.go`; `internal/cli/backup_test.go`;
`internal/cli/serve_test.go`; `internal/cli/paths_test.go`

- **Evidence:** `docs/operations/audit-log.md`; `docs/operations/runbook.md`;
`evidence/admission-load.md`; `evidence/admission-restart.md`

- **Gap status / owner:** G-44, G-46, G-47, G-54, G-55, G-59, G-61, G-62, G-83 done; audit is optional;
single-host filesystem, no encryption, tamper-evidence, upload, or signatures

### 15. Multi-host etcd path without HA claim

**Conclusion / claim & boundary.** Multi-host leader election and distributed fencing have a local etcd path; no
owner-cluster two-replica validation exists and the file journal still carries only
same-host advisory-lock/revision/epoch guards.

- **State:** `in-progress`
- **Code:** `pkg/lease/lock.go`; `pkg/lease/journal.go` ( `SnapshotBackend`, `Store.Takeover`,
`ErrFenced`, `ErrStaleRevision` ); `backends/etcd/*`;
`plugins/kube-scheduler/{direct.go,plugin.go}`;
`deploy/helm/gpu-reconcile-scheduler/`

- **Tests:** `pkg/lease/lock*_test.go`; `pkg/lease/journal*_test.go`; `backends/etcd/*_test.go`;
`plugins/kube-scheduler/direct_test.go`; `hack/verify-chart.sh`

- **Evidence:** `docs/architecture/persistence-ha.md`;
[RFC 0001](../rfcs/0001-leader-election-fencing.md);
[etcd-ha.md](../../evidence/etcd-ha.md)

- **Gap status / owner:** G-26 in-progress (local real-etcd proxy-partition, concurrent takeover, auth/ACL, and
TLS-listener tests passed 2026-12-18/19 plus RFC 0003 boundary; owner-cluster
two-replica/TLS/ACL validation remains blocked/unrun); no HA claim

## Extender and kube-scheduler adapter

### 16. Standard HTTP extender and node-level behavior

**Conclusion / claim & boundary.** The standard HTTP extender serves the card API and node-level
`/extender/{filter,prioritize,preempt}`, reads telemetry snapshots, applies
Kubernetes sidecar/overhead conversion and annotation lower bounds, and does not bind
or choose a device. Readiness follows ownership-filtered and disabled-gate decision
behavior

- **State:** `implemented (fixture)`
- **Code:** `pkg/extender/server.go`; `pkg/extender/standard.go`; `pkg/extender/inventory.go`;
`pkg/extender/admin.go`; `internal/cli/extender.go`; `pkg/plugin/plugin.go`;
`pkg/extender/ui/*`

- **Tests:** `pkg/extender/*_test.go` (including `fuzz_test.go` ); `pkg/plugin/*_test.go`;
`test/e2e/kind/{run,capacity,collector}.sh`; `test/e2e/local/run.sh`

- **Evidence:** `evidence/collector-push.md`; `docs/integrations/kube-scheduler-extender.md`;
[ADR 0010](../adr/0010-local-correctness-and-integration-hardening.md); kind e2e in
CI

- **Gap status / owner:** G-20, G-52, G-53, G-72, G-75, G-78, G-89, G-90 done; live telemetry owner-gated G-16
(blocked); read-only/real cluster owner-gated G-04, G-30 (blocked)

### 17. Operator console and static admin roles

**Conclusion / claim & boundary.** The operator console exposes runtime settings with optional revision/If-Match
concurrency, bounded audit old/new values and explicit audit reasons, non-destructive
status refresh, a read-only `/admin/overview` status payload with optional
access/form-policy metadata, risky-change confirmation, read-only viewer mode,
browser-level Playwright checks and checked-in synthetic screenshots; optional static
named admin roles ( `viewer` / `operator` / `ingest` / `admin` ) provide
per-route/method authorization and named audit actors while legacy tokens remain
compatible. Optional single-writer file-backed persistence keeps local config across
restarts but provides no cross-process or multi-replica consistency.

- **State:** `implemented (fixture)`
- **Code:** `pkg/runtimeconfig/store.go`; `pkg/runtimeconfig/persist.go`;
`pkg/extender/{admin,admin_auth,server}.go`;
`pkg/extender/ui/{index.html,style.css,app.js}`; `internal/cli/extender.go`;
`deploy/helm/gpu-reconcile-scheduler/*`; `deploy/kustomize/overlay/dev-admin/*`;
`hack/capture-console.py`

- **Tests:** `pkg/runtimeconfig/{store,actor,persist}_test.go`;
`pkg/extender/{admin,admin_auth_config,admin_ui_behavior,ui}_test.go`;
`internal/cli/extender*_test.go`; `hack/verify-chart.sh`; `hack/verify-kustomize.sh`
; Playwright `hack/capture-console.py`

- **Evidence:** [ADR 0006](../adr/0006-local-identity-policy-and-archive-boundaries.md);
[ADR 0008](../adr/0008-console-roles-ownership-rate-limit-and-evidence.md);
[ADR 0009](../adr/0009-local-evidence-eviction-config-etcd.md);
[ADR 0010](../adr/0010-local-correctness-and-integration-hardening.md);
`docs/operations/control-panel.md`

- **Gap status / owner:** Optional single-writer file-backed runtime config (strict schema, atomic save,
revision/audit continuity, fail-closed load, pre-rename failures leave memory
unchanged, post-rename directory-sync failure reports commit-uncertain and retains
committed state; default in-memory), optional admin/admission client-CA mTLS
verification, optional per-node `nodes` scope on ingest identities, and static named
roles; legacy shared admin token remains superuser; no cross-process/multi-replica
consistency, rotation/SSO, tamper-evident audit, or full RBAC; G-105 remains open; no
security-certification claim; screenshots are synthetic/local evidence only

### 18. Tagged kube-scheduler framework adapter

**Conclusion / claim & boundary.** The tagged kube-scheduler framework adapter (maturity: alpha) implements PreFilter
validation/caching, Filter/Score/NormalizeScore, Reserve, PreBind, Unreserve, and Bind
over an injected static or snapshot CardSource, plus optional remote lease delegation
with hardened remote validation/error classification; optional opt-in hydration
overlays cross-replica/restart pending and active lease summaries, the optional form
policy is enforced in local, remote, and direct reserve paths, and optional ownership
policy limits node cards/Reserve to `lease` ownership; DRA-claim pods pass through as
unmanaged so the separate DRA path can handle them; the opt-in topology policy
requires full-cluster card inventory; PreFilter node pruning is deliberately deferred.

- **State:** `implemented (fixture)`
- **Code:** `plugins/kube-scheduler/plugin.go`; `plugins/kube-scheduler/convert.go`;
`plugins/kube-scheduler/cardsource.go`; `plugins/kube-scheduler/admission.go`;
`plugins/kube-scheduler/livelease.go`; `plugins/kube-scheduler/direct.go`;
`pkg/plugin/plugin.go`

- **Tests:** `plugins/kube-scheduler/{plugin,cardsource,admission,form_policy,livelease,ownership}_test.go`
; `pkg/plugin/*_test.go`; `.github/workflows/ci.yml` ( `plugin module` );
`.github/workflows/plugin.yml`; `test/provenance/k8s_matrix_test.go`

- **Evidence:** `docs/operations/ci.md`; `docs/architecture/prefilter-boundary.md`;
[ADR 0007](../adr/0007-live-lease-form-and-dra-identity.md);
[ADR 0008](../adr/0008-console-roles-ownership-rate-limit-and-evidence.md);
[ADR 0010](../adr/0010-local-correctness-and-integration-hardening.md);
[assessment](assessment-2026-12.md) §7; no real-cluster evidence page

- **Gap status / owner:** G-01, G-29, G-52, G-57, G-63, G-72, G-78, G-103, G-104 done; tagged CI fixtures only;
static ownership contract enforced in local/direct/remote paths; G-30 blocked owner
(real cluster conformance/device enforcement), G-16 blocked owner (live source); G-100
partially closed ( [ADR 0005](../adr/0005-local-gap-scope.md) Accepted keeps
framework/library-only boundary, no standalone scheduler binary; synthetic kind
Eviction smoke passed in run `50430233947`, real-cluster conformance remains open)

### 19. Partition planner prototype

**Conclusion / claim & boundary.** `plugins/partition` is a planner-only JSON-to-placement prototype over the shared
gang/feasibility libraries and a pure layout/repartition mode with explicit in-use
protection; it has no DRA ResourceSlice, CDI, device-node, MIG, kubelet, bind, or
persistence path and is not a deployable runtime component.

- **State:** `implemented (fixture)`
- **Code:** `plugins/partition/main.go`; `plugins/partition/README.md`; `pkg/partitionlayout/*`
- **Tests:** `plugins/partition/main_test.go`; `pkg/partitionlayout/*_test.go`
- **Evidence:** `README.md`; [overview](overview.md); [ADR 0005](../adr/0005-local-gap-scope.md);
[ADR 0006](../adr/0006-local-identity-policy-and-archive-boundaries.md)

- **Gap status / owner:** G-99 done: [ADR 0005](../adr/0005-local-gap-scope.md) accepted planner-only scope;
partition source/tests/docs remain and its image is excluded from
`hack/build-images.sh` and release lists

## DRA driver and allocation

### 20. DRA allocation core

**Conclusion / claim & boundary.** The DRA allocation core owns pools, devices, claims, generations, in-use protection,
ready delay, deterministic selection, replay/pool-relocation validation, and a fake
node lifecycle.

- **State:** `implemented (fixture)`
- **Code:** `pkg/dra/dra.go`
- **Tests:** `pkg/dra/dra_test.go`; `pkg/dra/replay_invariants_test.go`
- **Evidence:** `docs/architecture/dra-core.md`; [assessment](assessment-2026-12.md) §7
- **Gap status / owner:** G-19, G-64, G-70, G-73, G-80 done; synthetic core only, real GPU/MIG owner-gated G-05
(blocked)

### 21. DRA driver fixture and kind conformance

**Conclusion / claim & boundary.** The DRA driver fixture registers with kubelet, publishes ResourceSlices, writes CDI
specs, journals prepared claims, recovers or refuses generation changes across
restart, and passes single/two-node kind conformance with synthetic devices.

- **State:** `implemented (fixture)`
- **Code:** `plugins/dra-driver/cmd/dra-driver/main.go`;
`plugins/dra-driver/cmd/dra-driver/prepare.go`;
`plugins/dra-driver/internal/driver/*.go`; `deploy/dra/daemonset.yaml`;
`deploy/images/Dockerfile.dra-driver`

- **Tests:** `plugins/dra-driver/internal/driver/*_test.go`;
`plugins/dra-driver/cmd/dra-driver/*_test.go`; `test/e2e/dra/{run,run-multi}.sh`;
`.github/workflows/dra-e2e.yml`; `test/provenance/k8s_matrix_test.go`

- **Evidence:** `evidence/dra-conformance.md`; kind single/two-node e2e in CI
- **Gap status / owner:** G-19, G-64, G-70, G-73, G-80, G-90, G-91 done; synthetic kind fixture only; G-05
blocked owner (real GPU/MIG/pool collision), G-30 blocked owner (real cluster/device
enforcement); G-101 open for durable DRA/observability raw-log storage (a 1.35
transcript excerpt with artifact hashes is verified in the evidence page; the
historical 1.32 excerpt remains labeled; 14-day artifact retention is not durable
storage)

## Simulator and experiments

### 22. Reference simulator/demo and provenance

**Conclusion / claim & boundary.** The reference simulator/demo runs five deterministic scenarios plus a hardware-anchor
arithmetic replay; scenario, replay, and provenance tests pin outputs and commands,
and archived numbers are not active evidence.

- **State:** `implemented`
- **Code:** `pkg/scenarios/scenarios.go`; `pkg/scenarios/dense.go`; `pkg/replay/replay.go`;
`internal/cli/sim.go`; `cmd/gpu-reconcile-scheduler/main.go`; `hack/demo.sh`

- **Tests:** `pkg/scenarios/scenarios_test.go`; `pkg/replay/*_test.go`;
`test/provenance/{provenance,status}_test.go`; `hack/verify-docs.sh`

- **Evidence:** `evidence/README.md`; `evidence/reconcile-gate.md`; `evidence/idle-reclaim.md`;
`evidence/governance-ledger.md`; `evidence/interference-placement.md`;
`evidence/dense-packing.md`; `evidence/trace-replay.md`; `evidence/boundaries.md`

- **Gap status / owner:** G-03, G-87, G-92 done; archive migration G-31/G-32 closed as owner scope decisions
(archive frozen)

### 23. Pre-registered experiments and repeat artifacts

**Conclusion / claim & boundary.** Pre-registered experiments cover dense sweeps, comparison matrix, 10k-card probe,
telemetry noise, ledger wiring, concurrent admission load, restart cutover,
single-card anchors, and a deterministic offline shadow-policy diff harness; dense
capacity/sensitivity have checked-in byte-identical repeat CSVs and strict
`artifactmeta/v1` sidecars; results are synthetic/local or single-platform, and
negative results remain visible.

- **State:** `implemented (fixture)`
- **Code:** `experiments/{comparison-matrix,dense-capacity,dense-sensitivity,scale-10k,telemetry-noise,ledger-wiring,admission-load,admission-restart,real-gap-anchor,small-pod-anchor,shadow-policy}/`
; `experiments/internal/artifactmeta/*`

- **Tests:** `experiments/*/main_test.go`; `experiments/*/evidence_test.go`;
`experiments/{comparison-matrix,scale-10k,telemetry-noise,ledger-wiring,shadow-policy}/main_test.go`
; `experiments/dense-*/main_test.go`; `test/provenance/artifactmeta_test.go`

- **Evidence:** `evidence/admission-load.md`; `evidence/admission-restart.md`;
`evidence/scale-10k.md`; `evidence/comparison-matrix.md`;
`evidence/dense-capacity.md`; `evidence/dense-sensitivity.md`;
`evidence/ledger-wiring.md`; `evidence/telemetry-noise.md`;
`evidence/real-gap-remeasurement.md`; `evidence/small-pod-anchor.md`;
`experiments/shadow-policy/README.md`;
[ADR 0008](../adr/0008-console-roles-ownership-rate-limit-and-evidence.md)

- **Gap status / owner:** G-03, G-60, G-87, G-88, G-92 done; no production soak, fleet, or real-cluster claim;
real telemetry owner-gated G-16 (blocked); G-101 partially advanced with dense
repeats/metadata sidecars and a verified DRA 1.35 transcript excerpt from run
`50430233983` (old 1.32 excerpt labeled historical), while durable DRA/observability
raw-log storage (14-day artifact retention) remains open; shadow harness is
synthetic/local only

### 24. Upstream comparison harness; locked empty result table

**Conclusion / claim & boundary.** The upstream comparison has a protocol, schema, strict offline validator, raw-log
scorer, and locked empty result table; no comparison run or win claim exists.

- **State:** `implemented (fixture)`
- **Code:** `experiments/upstream-comparison/README.md`;
`experiments/upstream-comparison/runbook.md`;
`experiments/upstream-comparison/validate.go`;
`experiments/upstream-comparison/score.go`;
`experiments/upstream-comparison/manifest.schema.json`;
`experiments/upstream-comparison/workload.csv`

- **Tests:** `experiments/upstream-comparison/validate_test.go`;
`experiments/upstream-comparison/score_test.go`;
`experiments/upstream-comparison/manifest_test.go`

- **Evidence:** `docs/comparisons/upstream.md`; `experiments/upstream-comparison/README.md`
- **Gap status / owner:** G-58, G-88 done offline only; same-workload run owner-gated G-06 (blocked); result
table stays empty

### 25. Bounded contract models v1–v7 and refinements v1–v4

**Conclusion / claim & boundary.** Bounded contract models v1–v7, concrete refinement v1–v4, and the local closure matrix
record C1–C5 obligations with explicit assumptions and negative controls; v5 covers
activation interleaving, two-phase crash durability, commit-uncertain retry, and
hold-interval planning; v6 adds commit-clock activation freshness/window, strict
measured-slice accounting, and reset identity safety; v7 adds Pod/ResourceClaim delete
UID-precondition TOCTOU and preallocated-claim cleanup models; refinement v2 adds
strict-hard-end/hold-safe placement, two-phase eviction, DRA stale release, slice
accounting, and strict-evidence traces; refinement v3 adds durable recovery capacity,
terminal-evidence timestamp bounds, eviction snapshot restart, live restore identity
conflicts, and terminal placement projection; refinement v4 adds commit-clock
freshness/window/replay, strict slice unknown/negative, and legacy controls; the
closure matrix records 4 scenarios × 3 seeds with all stage rows passing across
planning → admission HTTP → file journal → DRA/preemption.

- **State:** `implemented (fixture)`
- **Code:** `experiments/contract-model-v1–v7/`; `experiments/contract-refinement*/`;
`experiments/contract-closure-matrix/`; `pkg/{placement,preempt,dra,reconcile,lease}`

- **Tests:** frozen tests and matrix runners in each experiment;
`test/provenance/contract_closure_test.go`

- **Evidence:** [contract-model](../../evidence/contract-model.md);
[contract-model-v2](../../evidence/contract-model-v2.md);
[contract-model-v3](../../evidence/contract-model-v3.md);
[contract-model-v4](../../evidence/contract-model-v4.md);
[contract-model-v5](../../evidence/contract-model-v5.md);
[contract-model-v6](../../evidence/contract-model-v6.md);
[contract-model-v7](../../evidence/contract-model-v7.md);
[contract-refinement](../../evidence/contract-refinement.md);
[contract-refinement-v2](../../evidence/contract-refinement-v2.md);
[contract-refinement-v3](../../evidence/contract-refinement-v3.md);
[contract-refinement-v4](../../evidence/contract-refinement-v4.md);
[contract-closure-matrix](../../evidence/contract-closure-matrix.md);
[proof-obligations.md](proof-obligations.md);
[contribution-and-closure.md](contribution-and-closure.md)

- **Gap status / owner:** Local deterministic/bounded evidence only; not machine-proof, real-cluster/GPU/HA, or
security-certification evidence; earlier frozen artifacts remain unchanged; G-106
remains `in-progress`

### 26. Reset fault-injection matrix

**Conclusion / claim & boundary.** The reset fault-injection matrix freezes six reservation-controller reset/cleanup
fault points × three seeds = 18 rows over the real controller loop, loopback admission
HTTP, file journal, and fake claim/Pod runtime.

- **State:** `implemented (fixture)`
- **Code:** `experiments/controller-reset-faults/`;
`plugins/kube-scheduler/cmd/reservation-controller/controller_reset_fault_matrix_test.go`

- **Tests:** `plugins/kube-scheduler/cmd/reservation-controller/controller_reset_fault_matrix_test.go`
; `controller_reset_fault_matrix_frozen_test.go`

- **Evidence:** [controller-reset-faults](../../evidence/controller-reset-faults.md);
[ADR 0026](../adr/0026-delete-uid-preconditions-and-reset-fault-matrix.md)

- **Gap status / owner:** Single-process loopback/fake runtime only; no real Kubernetes API
server/kubelet/cluster/HA claim

### 27. Archive-only research and multi-leg placement

**Conclusion / claim & boundary.** Split/multi-leg placement, the 146-class archive matrix, governance, power-mean
aggregation, and selected archive research notes/figures are archive-only; the active
`Placement` is one card.

- **State:** `archive-only`
- **Code:** No active implementation ( `pkg/model/types.go` is one-card `Placement` ); index in
`docs/research/README.md`

- **Tests:** `test/provenance/status_test.go` pins the done G-31/G-32 scope decisions
- **Evidence:** [thesis alignment](thesis-alignment-2026-12.md) §3, §8, §9; `docs/research/README.md`
- **Gap status / owner:** G-31, G-32 done as owner scope decisions (archive frozen); no multi-leg or
archive-number claim

## Observability, Helm/kustomize, and collector

### 28. Metrics, rules, dashboards, and alerting contract

**Conclusion / claim & boundary.** The metrics contract, Prometheus rules/recording rules, Grafana dashboards,
Alertmanager assets, and admission latency/readiness metrics cover extender and
admission modes and are guarded by parity tests.

- **State:** `implemented (fixture)`
- **Code:** `pkg/metrics/metrics.go`; `pkg/exporter/exporter.go`; `pkg/admission/handler.go`;
`deploy/prometheus/{rules,rules-core,recording}.yaml`; `deploy/dashboards/*.json`;
`deploy/helm/gpu-reconcile-scheduler/templates/{prometheusrule,servicemonitor,service}.yaml`

- **Tests:** `test/dashboards/{dashboards,parity}_test.go`; `test/observability/stack_test.go`;
`hack/verify-observability.sh`; `pkg/metrics/metrics_test.go`;
`pkg/exporter/exporter_test.go`; `pkg/admission/metrics_test.go`

- **Evidence:** `docs/operations/metrics.md`; `docs/operations/alerting.md`;
`docs/operations/observability.md`; `docs/operations/runbook.md`;
[observability-live.md](../../evidence/observability-live.md)

- **Gap status / owner:** G-24, G-42, G-65, G-67, G-79 done; live smoke is a synthetic single-runner run, not
production/SLA evidence

### 29. Helm and kustomize deployment modes

**Conclusion / claim & boundary.** Helm and kustomize deploy extender or admission modes with
Recreate/PVC/auth/path/securityContext guards and named-caller/TLS overlays; Helm is
primary and kustomize is single-writer parity, and Helm has an opt-in render-only etcd
admission mode plus an optional single-writer `reservationController` component
(inputs ConfigMap or state-volume opt-in, fsGroup/non-root, optional TLS, `/readyz`,
node-get RBAC, `allowedPodImages`, NetworkPolicy metrics port, conditional
reservation alerts).

- **State:** `implemented (fixture)`
- **Code:** `deploy/helm/gpu-reconcile-scheduler/`;
`deploy/kustomize/{base,admission,overlay/*}/`; `deploy/dra/daemonset.yaml`;
`hack/check_security_context.py`

- **Tests:** `hack/verify-chart.sh`; `hack/verify-kustomize.sh`; `hack/verify-manifests.sh`;
`hack/verify-chart-version.sh`; `test/provenance/k8s_matrix_test.go`

- **Evidence:** `docs/getting-started/install.md`; `docs/operations/runbook.md`;
`deploy/kustomize/admission/README.md`; render fixtures in CI

- **Gap status / owner:** G-21, G-41, G-45, G-48, G-50, G-56, G-65, G-71, G-79, G-91 done; file modes
single-writer single-host, etcd mode render-tested only (G-26 in-progress);
reservation-controller synthetic/loopback and kind evidence only (run 50708508718),
not HA or real-cluster validated; no registry/digest-pinned chart default (G-07
blocked owner)

### 30. Telemetry collector push

**Conclusion / claim & boundary.** The telemetry collector ( `telemetry collect` and Helm DaemonSet) pushes file
telemetry with an optional ingest-only admin credential and private CA, accepts an
explicit `-sampled-at` timestamp, and otherwise uses a conservative collection
timestamp rather than a later parse clock; kind e2e covers the push and standard
filter path; the image is not published.

- **State:** `implemented (fixture)`
- **Code:** `internal/cli/telemetry.go`; `pkg/telemetry/*.go`;
`deploy/helm/gpu-reconcile-scheduler/templates/collector.yaml`;
`deploy/images/Dockerfile.collector`; `hack/collect-gpu-telemetry.sh`

- **Tests:** `pkg/telemetry/*_test.go`; `internal/cli/*telemetry*_test.go`;
`test/e2e/kind/collector.sh`

- **Evidence:** `evidence/collector-push.md`; `docs/operations/collector.md`;
[ADR 0010](../adr/0010-local-correctness-and-integration-hardening.md)

- **Gap status / owner:** G-21, G-23, G-50, G-53, G-75, G-90 done; real DCGM/Prometheus and multi-node delivery
owner-gated G-16 (blocked); release/registry owner-gated G-07 (blocked)

### 31. Local observability stack

**Conclusion / claim & boundary.** The local observability stack (compose admission service, synthetic snapshot/traffic,
smoke script) runs in the `observability-live` workflow and passes on GitHub-hosted
Docker.

- **State:** `implemented (fixture)`
- **Code:** `deploy/observability/`; `hack/observability-smoke.sh`;
`hack/verify-observability.sh`; `.github/workflows/observability-live.yml`

- **Tests:** `test/observability/stack_test.go`; `hack/verify-observability.sh`; run 50001436649
- **Evidence:** `docs/operations/observability.md`;
[observability-live.md](../../evidence/observability-live.md)

- **Gap status / owner:** G-67 done 2026-12-17; synthetic single-runner smoke, no production/SLA claim; G-101
open for durable raw-log provenance (workflow artifact reference added)

## CI, release, and security boundaries

### 32. CI gates and Kubernetes 1.35 matrix

**Conclusion / claim & boundary.** `ci gate` aggregates root build/guards, nested plugin/DRA/etcd modules, lint,
observability, and DCO; `dependency review` and the aggregate `codeql gate` job
(root/kube-scheduler/DRA/etcd-backend) are also required contexts. The Kubernetes 1.35
matrix is pinned; path-filtered e2e/DRA e2e and Scorecard remain optional.

- **State:** `implemented`
- **Code:** `.github/workflows/{ci,plugin,e2e,dra-e2e,codeql,dependency-review,scorecard,nightly,release}.yml`
; `.github/rulesets/*.json`; `.github/dependabot.yml`; `hack/verify-*.sh`

- **Tests:** `test/provenance/{provenance,status,k8s_matrix}_test.go`; `hack/verify-layout.sh`;
`hack/verify-naming.sh`; `hack/verify-sensitive.sh`; `hack/verify-ruleset.sh`

- **Evidence:** `docs/operations/ci.md`; `docs/operations/branch-protection.md`;
`docs/operations/ci-contexts-proposal.md`

- **Gap status / owner:** G-66 done; G-11 done (owner-approved, live rulesets verified 2026-12-17)

### 33. Release state v0.0.7

**Conclusion / claim & boundary.** Release state: `VERSION` 0.0.7; v0.0.7 was published on 2026-12-17 as a GitHub Release
without a registry push from main merge commit `658851c`; the release workflow
built/signed binaries, chart, multi-arch and amd64 OCI archives, source/per-image
SBOMs, manifest, and complete checksums (run 50057284912). v0.0.6 remains the
previously published release; there is no registry image or digest-pinned chart
default.

- **State:** `owner-gated`
- **Code:** `VERSION`; `CITATION.cff`; `RELEASE.md`; `.github/workflows/release.yml`;
`.github/workflows/release-dry-run.yml`;
`deploy/helm/gpu-reconcile-scheduler/Chart.yaml`; `deploy/images/Dockerfile.*`

- **Tests:** `hack/verify-chart-version.sh`; `test/provenance/k8s_matrix_test.go`; release
workflow checks; release run 50057284912

- **Evidence:** `docs/operations/registry-readiness.md`; `RELEASE.md`;
[assessment](assessment-2026-12.md) §11

- **Gap status / owner:** G-07 blocked owner for registry image/digest-pinned deployment; v0.0.7 GitHub Release
published without registry push; G-66 done; no registry or digest-pinned deployment
claim

### 34. Security controls and limitations

**Conclusion / claim & boundary.** Security controls include the threat model, optional TLS/bearer auth, named callers
with tenant allow-lists and ownership, disclosure minimization, optional ingest-only
admin token, sensitive guard, distroless images, required `codeql gate` /dependency
review, and isolated e2e kubeconfigs; the external scan is incomplete and no
certification exists.

- **State:** `implemented`
- **Code:** `pkg/admission/{callers,handler,server}.go`; `pkg/extender/{admin,server}.go`;
`internal/cli/{serve,extender,telemetry}.go`; `.dockerignore`;
`deploy/images/Dockerfile.*`; `hack/verify-sensitive.sh`;
`hack/check_security_context.py`

- **Tests:** `pkg/admission/identity_test.go`; `pkg/admission/disclosure_test.go`;
`pkg/admission/handler_test.go`; `pkg/extender/admin_test.go`;
`pkg/extender/admin_tls_test.go`; `test/e2e/kind/*.sh` (isolated kubeconfigs)

- **Evidence:** `docs/security/threat-model.md`; `docs/security/scan-limitations.md`; `SECURITY.md`
; `docs/operations/publication-checklist.md`

- **Gap status / owner:** G-10 done as a documented limitation; G-33 done as owner-accepted limitation with
local scans; G-11 done; G-100 open ( [ADR 0005](../adr/0005-local-gap-scope.md)
Accepted documents admission hardening limits; optional admin/admission client-CA mTLS
and per-node ingest scope are local controls, not defaults or certification); no
security certification claim

## Owner decision summary

This is the short owner-facing index. Detailed procedures, checklists, and acceptance criteria stay in the linked pages and the gap register; no cluster, GPU, registry, or release action is authorized by this page.

### G-04

- **Gate:** `blocked (owner)`
- **Decision or ask:** Approve the cluster, context, namespace, and window for a read-only validation run;
the operator applies read-only RBAC and records configuration, inputs, decisions, and
an empty write log. No cluster writes or agent installs.

- **Detail:** [read-only-cluster-validation.md](../operations/read-only-cluster-validation.md);
`deploy/rbac/read-only.yaml`

### G-05

- **Gate:** `blocked (owner)`
- **Decision or ask:** Approve a real-GPU single/two-node DRA and MIG conformance run; approve
GPU/driver/runtime versions and window; a real device backend mapping GPU/MIG IDs to
DRA device IDs is a prerequisite.

- **Detail:** [real-gpu-dra-mig.md](../operations/real-gpu-dra-mig.md);
[DRA conformance](../../evidence/dra-conformance.md)

### G-06

- **Gate:** `blocked (owner)`
- **Decision or ask:** Approve the same-workload comparison against HAMi/Volcano/Kueue/KAI with pinned
versions/digests, five runs, and raw logs; the result table stays empty until then.

- **Detail:** [`experiments/upstream-comparison/README.md`](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/dev/experiments/upstream-comparison/README.md)
; [upstream comparison](../comparisons/upstream.md)

### G-07

- **Gate:** `blocked (owner)`
- **Decision or ask:** v0.0.7 was published as a GitHub Release without a registry push on 2026-12-17.
The chart now accepts digest-pinned image references and ADR 0030 defines the
separate owner-gated registry promotion path for v0.0.8. Registry/repository/
visibility/retention, the v0.0.8 release approval, signed image promotion, and a
digest-pinned deployment verification target still need explicit owner approval
and execution; no registry image is claimed before that. G-97 is done; G-33 is
an owner-accepted limitation.

- **Detail:** [registry-readiness.md](../operations/registry-readiness.md); `RELEASE.md`

### G-16

- **Gate:** `blocked (owner)`
- **Decision or ask:** Approve a real DCGM/Prometheus telemetry run and multi-node delivery: cluster, nodes,
GPU/driver/telemetry source, read-only collection, and any node-side install
separately; record adapter version/commit, scrape interval, units, and raw snapshots.

- **Detail:** [telemetry-adapter-plan.md](../operations/telemetry-adapter-plan.md)

### G-26

- **Gate:** `in-progress`
- **Decision or ask:** Owner selected etcd v3 transactions and dual serve/adapter deployment modes; RFC 0001
D1–D6 record the decisions. `pkg/lease.SnapshotBackend`, `backends/etcd` (election
session, persistent fence term, transaction-checked ModRevision CAS), and `serve-etcd`
are implemented and locally tested against real etcd v3.7.5 including stale-writer
mutation matrix, takeover terms 2/3, idempotent replay, and two-process failover. The
Helm chart adds an opt-in render-only `admission.etcd` mode, and the adapter adds
direct store-backed ownership ( `NewWithDirectConfig` ) with commit-time Store checks,
request-ID replay, ambiguous-outcome reconciliation, `Done` / `ErrFenced` fail-closed
latching, fake-backend unit tests, and a separate local real-etcd integration module (
`test/integration/etcd-adapter` ). etcd prefixes are bound to one authority ( `serve`
or `adapter` ) and mixed use is rejected with `ErrFenced` . Still open: owner-cluster
two-replica validation, TLS/ACL cluster run, etcd backup/restore workflow, and shared
audit sink; local 2026-12-18 additions include real-etcd proxy partition, concurrent
stale-writer/takeover, and optional auth/ACL tests plus RFC 0003 proposed boundaries;
no HA claim.

- **Detail:** [RFC 0001](../rfcs/0001-leader-election-fencing.md);
[RFC 0003](../rfcs/0003-etcd-audit-and-snapshot-boundary.md);
[persistence-ha.md](persistence-ha.md); [etcd-ha.md](../../evidence/etcd-ha.md)

### G-30

- **Gate:** `blocked (owner)`
- **Decision or ask:** Approve a real kube-scheduler cluster conformance run with a recorded bundle and
device assertion; cluster Eviction integration and device identity enforcement remain
open (the local HTTP Eviction client is fixture-tested only).

- **Detail:** [gap register](../operations/gap-register.md); [design review](design-review.md)

### G-31

- **Gate:** `done` (owner scope decision)
- **Decision or ask:** Owner confirmed on 2026-12-17 that the archive remains frozen and no split/multi-leg
migration will be performed; active `Placement` remains one card with no multi-leg
claim.

- **Detail:** [thesis alignment](thesis-alignment-2026-12.md) §9;
[assessment](assessment-2026-12.md)

### G-32

- **Gate:** `done` (owner scope decision)
- **Decision or ask:** Owner confirmed on 2026-12-17 that no archive research notes or figures will be
migrated; archive numbers are not promoted into active evidence.

- **Detail:** [thesis alignment](thesis-alignment-2026-12.md) §8/§9;
[research map](../research/README.md)

### G-33

- **Gate:** `done` (owner-accepted limitation)
- **Decision or ask:** Owner accepted the Mimosa `scanner_enobufs` limitation on 2026-12-17 and authorized
local scans; govulncheck is clean for root, plugin untagged/tagged, and DRA, and the
sensitive guard is clean. No complete external scan or security certification is
claimed; revisit if a healthy scanner is available.

- **Detail:** [scan-limitations.md](../security/scan-limitations.md)

### G-11

- **Gate:** `done`
- **Decision or ask:** Owner approved three required contexts: `ci gate`, `dependency review`, and
`codeql gate` (one aggregate job over the root/kube-scheduler/DRA analyses).
Workflow/ruleset files and `hack/verify-ruleset.sh` were merged to `dev`; live `main`
and `dev` rulesets were updated and verified with required contexts `ci gate`,
`dependency review`, `codeql gate`, 0 approvals, and no bypass actors. Path-filtered
e2e/DRA e2e stay optional; `scorecard` stays outside PR contexts; CODEOWNERS remains
routing-only; branch hygiene remains a separate owner decision.

- **Detail:** [ci-contexts-proposal.md](../operations/ci-contexts-proposal.md);
[branch-protection.md](../operations/branch-protection.md);
[ci.md](../operations/ci.md)

### G-67

- **Gate:** `done`
- **Decision or ask:** Closed by GitHub-hosted `ubuntu-latest` run 50001436649 on `dev` commit `d8cd064` :
compose stack ready, targets up, five recording rules loaded, admission traffic
observed, Grafana dashboard provisioned, Alertmanager test alert delivered. Synthetic
single-runner smoke only.

- **Detail:** [observability.md](../operations/observability.md);
[observability-live.md](../../evidence/observability-live.md);
`hack/observability-smoke.sh`; `test/observability/stack_test.go`

### G-97

- **Gate:** `done` (supply-chain follow-up)
- **Decision or ask:** All 79 workflow actions pinned to verified SHAs (#202). Both nested modules pin
`golang.org/x/net` v0.64.0; kube-scheduler also pins otel v1.47.0 and cel-go v0.30.0;
govulncheck v1.11.0 (DB 2026-12-16, Go 1.27.5) is clean for root, plugin
untagged/tagged, and DRA without suppression, and nested scans are enabled in
`ci/lint` . All 28 scanned external image references are manifest-list digest pinned
(runs 50004734143 and 50042273860), `KNOWN_UNRESOLVED` is empty. `release` environment
has the owner as required reviewer, self-review allowed, wait 0, admin bypass
disabled. Dry-run remains single-platform; release-dry-run run 50004734143 is
packaging evidence only; digest-pinned chart image references are supported and
the actual registry promotion remains the separate G-07 owner decision. No
secure-supply-chain certification claim.

- **Detail:** [gap register](../operations/gap-register.md) G-97; [ci.md](../operations/ci.md);
[registry-readiness.md](../operations/registry-readiness.md); `RELEASE.md`

## Design closure review 2026-12-18

- [ADR 0005](../adr/0005-local-gap-scope.md) is Accepted; the owner accepted
  the scope boundaries:
  - G-98 stays library/opt-in.
  - G-99 stays planner-only with the partition image excluded from release
    lists.
  - G-100, G-101, and G-105 retain their remaining local/owner-gated
    boundaries (see ADR 0009 and the gap register).
- Provenance notes were added to the DRA, dense-capacity, dense-sensitivity,
  observability-live, and methodology pages without changing frozen CSV
  bytes/hashes or log-excerpt numbers; the partition planner now has a
  traceability row.
- [ADR 0006](../adr/0006-local-identity-policy-and-archive-boundaries.md)
  (Accepted) records the 2026-12-18 local correctness, identity/nodemap,
  opt-in topology/fragmentation, console/Helm parity, and archive-supplement
  decisions. New self-gated residuals were G-102–G-105.
- [ADR 0007](../adr/0007-live-lease-form-and-dra-identity.md) (Accepted)
  records the opt-in strict `Card.Form` policy, minimized full-visibility
  `/live-leases` plus adapter hydration, and optional DRA canonical card
  mapping/static ownership contract.
  - G-102, G-103, and G-104 are closed for those boundaries.
  - G-105 runtime-config durability/roles remains open.
  - [ADR 0008](../adr/0008-console-roles-ownership-rate-limit-and-evidence.md)
    added bilateral admission/extender/adapter enforcement of the static
    ownership manifest; shared atomic occupancy, real-cluster/GPU/MIG
    conformance, and HA remain open/out of scope.
- [ADR 0008](../adr/0008-console-roles-ownership-rate-limit-and-evidence.md)
  (Accepted) records browser-verified console fixes/screenshots, optional
  static named admin roles and audit actors, bilateral static ownership
  enforcement across admission/extender/adapter, opt-in per-credential
  admission rate limiting, dense repeat artifacts/metadata sidecars, and the
  default-path opt-in guard.
  - It advances G-102 (static evidence), G-100 (rate limiting), G-101
    (repeats/sidecars), G-98 (guard), and G-105 (static roles).
  - None of these additions creates durable/cross-replica config, shared
    atomic occupancy, real-cluster/GPU evidence, or an HA claim.
- [ADR 0009](../adr/0009-local-evidence-eviction-config-etcd.md) (Accepted)
  records the sanitized single-node k3s real-GPU smoke evidence, local
  Eviction probe/kind harness, single-writer file-backed runtime config,
  optional mTLS/node-scoped ingest, local real-etcd fault evidence with
  RFC 0003, and acceptance of ADR 0005.
  - It advances local G-100/G-101/G-105 evidence and closes G-98/G-99.
  - Owner-gated G-04–G-07/G-16/G-30/G-26 status is unchanged.
- [ADR 0010](../adr/0010-local-correctness-and-integration-hardening.md)
  (Accepted) records the local correctness and integration hardening wave
  (lease activation overlay, strict whole/vGPU slice-reservation memory fit,
  DRA-claim pass-through, full-cluster adapter topology inventory, collector
  timestamp option/default, readiness alignment, runtime-config
  commit-uncertain semantics, and validation/work-bound fixes).
  - It changes no assessment score, adds no real-cluster/GPU/HA/security
    evidence, and leaves owner-gated gaps unchanged.
- [ADR 0011](../adr/0011-pre-live-correctness-and-single-node-validation.md)
  (Accepted) records the pre-live local closure (full topology inventory
  fail-closed coverage, commit-time lease creation, remote resource
  validation, request/auth JSON and preemption clock hardening, checked
  constructors) and the owner-gated Tier A single-node node-level validation
  protocol.
  - It adds no cluster/GPU/MIG/HA/registry/upstream/security evidence and
    changes no assessment score.

## Status drift reconciled on 2026-12-17

- **Adapter maturity:** README, README.zh-CN, ROADMAP, and overview all use `alpha`/`Alpha` for the kube-scheduler framework adapter. The tagged tests in CI are not a real kube-scheduler cluster run and do not enforce a device (G-30 blocked).
- **Go toolchain:** CI and release verification run Go `1.27.5` in every workflow (`ci.yml`, `codeql.yml`, `plugin.yml`, `nightly.yml`, `fuzz-nightly.yml`, `release.yml`, and `release-dry-run.yml`). Minimum module versions: root `go.mod` declares `go 1.24`, while `plugins/kube-scheduler`, `plugins/dra-driver`, and `backends/etcd` declare `go 1.26.0` (x/net v0.64.0 requires it). The README `go 1.24+` badge describes the root module only; `make verify-plugins` needs Go >= 1.26, as `docs/operations/ci.md` and the `Makefile` note.
- **Branch and release state:** `main` was updated to the v0.0.7 release merge (2026-12-17, `658851c`) from `dev`, and tag `v0.0.7` was created as an annotated tag; v0.0.7 is published as a GitHub Release without registry push. `VERSION` is 0.0.7; no registry image or digest-pinned deployment exists.
- **Boundaries:** the reconciliation itself did not change numeric assessment scores or evidence results; round 6 closed G-67 and G-93–G-96, round 7 advanced G-97, and the 2026-12-17 closeout closed G-11, G-33 (owner-accepted limitation), G-97, G-31/G-32 (archive-frozen scope decisions), and landed the G-26 etcd backend (in progress, no HA claim). The gap register remains authoritative for closure.

## Local closure update 2026-12-21 (ADR 0022)

- [ADR 0022](../adr/0022-local-ha-provider-profile-and-experiment-closure.md)
  records the remaining local roadmap items:
  - multi-replica etcd PDB/preferred anti-affinity/topology-spread rendering
    with fixtures;
  - automated real-etcd two-process failover and snapshot save/restore drill
    (`TestEtcdHADrillAgainstRealEtcd`);
  - strict offline provider profile plus synthetic whole-GPU/MIG CDI fixture
    validation;
  - top-level experiment inventory/expanded byte-reproduction/historical
    provenance classification;
  - deterministic [provider-profile-cdi](../../evidence/provider-profile-cdi.md),
    [slice-accounting-e2e](../../evidence/slice-accounting-e2e.md), and
    [controller-loop](../../evidence/controller-loop.md) experiments.
- G-26/G-106 remain `in-progress` for owner-cluster/real-hardware validation;
  G-100/G-101/G-105 remain open for full RBAC, durable raw-log storage, and
  multi-replica config/rotation; no assessment score or owner-gated status
  changes.

## Contract refinement update 2026-12-22 (ADR 0023)

- [ADR 0023](../adr/0023-contract-refinement-and-atomic-enforcement.md)
  records the audit-driven fixes:
  - independent declared/measured overlay clocks;
  - restore live identity/device/partition conflict validation;
  - atomic activation check under the store writer lock with device
    revalidation;
  - persistent strict policy on set;
  - replay evidence matching;
  - structural pending exact-device reclaim;
  - DRA stale-claim device blocking until release;
  - rejection of `Gate.Disabled` with strict options.
- The [proof-obligation ledger](proof-obligations.md),
  [contract-model-v4](../../evidence/contract-model-v4.md),
  [contract-refinement](../../evidence/contract-refinement.md), and
  [controller-admission-restart](../../evidence/controller-admission-restart.md)
  (v1; observation conclusion superseded by v2 in ADR 0025) map assumptions,
  bounded models, concrete API traces, and local integration.
- Frozen v2/v3 artifacts are unchanged; G-26/G-106 remain `in-progress`,
  G-100/G-101/G-105 remain open, and no machine-proof/real-environment/security
  certification claim is added.

## Contract closure update 2026-12-22 (ADR 0024)

- [ADR 0024](../adr/0024-contract-closure-v5-and-full-chain-evidence.md) records the closure-audit P0/P1 fixes: reservation-controller pre-activation reset waits for Pod disappearance and refuses to delete an allocated claim (P0-1/P0-2); `lease-controller -require-terminal-evidence` requires explicit `-device-release-observer=pod-only` and rejects unsupported observers; Helm rejects inconsistent admission/leaseController strict-evidence combinations and non-`pod-only` observers; admission handler comments match the opt-in measured-slice channel (P1-1).
- New local deterministic evidence: [contract-model-v5](../../evidence/contract-model-v5.md) (4 models/14 rows: 4 contract arms zero violations; 10 negative controls detected), [contract-refinement-v2](../../evidence/contract-refinement-v2.md) (10 rows: 6 contract, 4 legacy controls), and [contract-closure-matrix](../../evidence/contract-closure-matrix.md) (4 scenarios × 3 seeds = 66 stage rows all pass). The stable synthesis is [contribution-and-closure.md](contribution-and-closure.md); [proof-obligations.md](proof-obligations.md) maps O1–O5 and A1–A7 to code/tests/models/experiments/traces.
- Frozen v1–v4 models and refinement v1 artifacts are unchanged. All new evidence is bounded/local/synthetic; no machine-proof, real-cluster/kubelet/GPU/MIG/etcd-HA, or security-certification claim is added. G-26/G-106 remain `in-progress`; G-100/G-101/G-105 remain open; G-04/G-05/G-06/G-07/G-16/G-30 remain `blocked (owner)`; no traceability or assessment status changes.

## Closure alignment update 2026-12-22 (ADR 0025)

- [ADR 0025](../adr/0025-closure-alignment-activation-clock-reset-identity-and-two-phase-flow.md)
  records the final local closure alignment:
  - admission `/activate` samples one commit-time clock under the store writer
    lock (`TransitionOptions.Now`/`ActivateWithCheckAt`) for strict
    freshness/window/device revalidation and idempotent replay;
  - reset `StopPod`/`DeleteClaim`/`CancelHold` validates Pod/claim UIDs or
    recorded allocation/lease annotations and fails closed on missing/mismatched
    identity or allocated claims;
  - restart-v2 observes safety/restart from real lease-store/queue snapshots.
- New local evidence:
  - [contract-model-v6](../../evidence/contract-model-v6.md) (3 models/14 rows:
    3 contract arms zero violations; 11 negative controls detected);
  - [contract-refinement-v4](../../evidence/contract-refinement-v4.md) (9 rows:
    5 contract, 4 negative controls);
  - [controller-admission-restart-v2](../../evidence/controller-admission-restart-v2.md)
    (15 snapshot-observed rows, 84 observations; supersedes v1 observation
    conclusion);
  - [two-phase-local-flow](../../evidence/two-phase-local-flow.md) (opt-in
    `flow -two-phase-eviction` library/local adapter; default flow unchanged).
- `hack/verify-evidence-repro.sh` reproduces the 43 deterministic artifacts
  byte-for-byte at that round (now 45 after ADR 0026).
- Strict opt-in behavior and legacy defaults remain unchanged; all evidence is
  bounded/local/synthetic, not a machine proof or
  real-cluster/GPU/HA/security-certification claim.
  - G-26/G-106 remain `in-progress`; G-100/G-101/G-105 remain `open`;
    G-04/G-05/G-06/G-07/G-16/G-30 remain `blocked (owner)`; no assessment score
    or gap-status change.

## Delete UID preconditions and reset fault matrix update 2026-12-22 (ADR 0026)

- [ADR 0026](../adr/0026-delete-uid-preconditions-and-reset-fault-matrix.md) records `StopPod`/`DeleteClaim`/`CancelHold` and `claim.Preallocator` cleanup deletes using `DeleteOptions.Preconditions.UID` with the observed non-empty UID; empty UID fails closed and a same-name replacement conflicts and survives. O3.6 adds the cleanup safety obligation to [proof-obligations.md](proof-obligations.md).
- New local deterministic evidence: [contract-model-v7](../../evidence/contract-model-v7.md) (3 models/21 rows: 3 contract arms zero violations; 18/18 mutants detected; CSV SHA-256 `e9642451010b3b672c09a3e5527881058f1fe38986eebb6b2cdfb51bc9318ce4`) and [controller-reset-faults](../../evidence/controller-reset-faults.md) (6 scenarios × 3 seeds = 18 rows all pass; CSV SHA-256 `2c572d1c3b4405e345c21d72561dbe76a420b36d1c472ca81f72c5d220eb0a50`). `hack/verify-evidence-repro.sh` reproduces the final 45 deterministic artifacts byte-for-byte (43 at ADR 0025 plus these two).
- These changes are bounded/local/fake-client checks, not a machine proof or real API server/kubelet/cluster/GPU/HA/security-certification claim; two-phase remains an opt-in library/local-flow-adapter path with no deployed controller. G-26/G-106 remain `in-progress`; G-100/G-101/G-105 remain `open`; G-04/G-05/G-06/G-07/G-16/G-30 remain `blocked (owner)`; no assessment score or gap-status change.

## What this matrix does not claim

- No high availability (HA), production-scheduler, or production-readiness
  claim:
  - the file `serve`, `recover -watch`, and journal guards are single-writer or
    same-host only;
  - the etcd backend has local real-etcd evidence (including local TLS listener
    and adapter integration); the Helm etcd mode has render fixtures only;
  - the adapter direct mode has fake-backend unit tests plus a separate local
    real-etcd integration module (`test/integration/etcd-adapter`);
  - no owner-cluster two-replica validation or HA claim is made (G-26 in
    progress).
- No real-cluster validation or kube-scheduler conformance, and no real
  multi-node GPU result:
  - kind, snapshot, and loopback fixtures are synthetic (G-04, G-30 blocked;
    G-05 for real GPU/MIG);
  - commit-clock activation, reset identity/fault-injection, delete UID
    preconditions, the reset fault matrix, OS process kill/restart, and
    restart-v2 observer evidence remain local single-host
    subprocess/same-process/fake-client checks, not power-loss filesystem
    consistency, controller failover, or HA;
  - O3.6 assumes the API server or local fake client enforces
    `DeleteOptions.Preconditions.UID` atomically at delete time.
- No device enforcement from the extender or adapter, and no real GPU/DRA/MIG
  or 10k-cluster validation: the DRA backend is synthetic, and the 10k-card
  probe is single-process synthetic evidence (G-05, G-30).
- No same-workload win over HAMi, Volcano, Kueue, or KAI: the comparison has
  not been run and its result table is empty (G-06 blocked).
- No registry image or digest-pinned deployment claim: v0.0.7 was published as
  a GitHub Release without a registry push and the chart default remains a
  tag; G-07 remains blocked for registry deployment. The multi-arch archives in
  the release path are signed/archived, not pushed.
- No security certification or completed external scan: G-10 records the
  limitation; G-33 is an owner-accepted limitation with local
  govulncheck/sensitive-guard evidence, not a complete external scan.
- No production live-stack observability claim: G-67 is closed by the synthetic
  single-runner run 50001436649 recorded in
  [observability-live.md](../../evidence/observability-live.md), not by static
  assets and not as an SLA/production result.
- No promotion of opt-in libraries (CUSUM/baseline gate, trust check, weighted
  ledger, CUSUM idle detection, PreFilter node pruning) into default service
  behavior, and no promotion of archive-only results or numbers into active
  evidence (G-31, G-32);
  [ADR 0005](../adr/0005-local-gap-scope.md) (Accepted) keeps
  gang/ledger/CUSUM/trust library/opt-in for this scope (G-98 done).
- No plugin/device integration claim for the partition planner: it is
  planner-only and its release image is excluded (G-99 done, ADR 0005
  Accepted).
- No standalone kube-scheduler binary, deployed two-phase eviction controller,
  real-cluster Eviction conformance, mTLS-by-default, per-node scope by
  default, or tamper-evident audit claim:
  - G-100 remains open;
  - the opt-in two-phase flow adapter is library/local-adapter evidence only;
  - the synthetic single-node kind Eviction smoke (run `50430233947`,
    [evidence/eviction-kind.md](../../evidence/eviction-kind.md)) passed on
    GitHub-hosted kind while local repeats were skipped without Docker/kind;
  - optional admin/admission mTLS client verification and ingest node scope are
    local controls, and the shared-token path remains a superuser compatibility
    mode.
- No real-device UUID/PCI validity, shared atomic DRA/lease occupancy,
  multi-replica runtime config, partition/DRA runtime, or collusion-resistant
  trust claim:
  - ADR 0006/0007/0008/0009/0010 record optional local identity/nodemap,
    planner-only layout, preemption/protection libraries, decision-flip helper,
    shadow diff, process-local or single-writer file-backed config boundaries,
    opt-in strict form policy, DRA static ownership contract with bilateral
    static enforcement, advisory live-lease hydration, static named admin
    roles, per-process rate limiting, local k3s/etcd fault evidence, and local
    correctness/integration hardening;
  - G-100/G-101/G-105 remain open as documented and G-05/G-16/G-30 stay
    owner-gated.

## Reproduce

```bash
make demo
bash hack/verify-links.sh
bash hack/verify-docs.sh
go test ./test/provenance
```

## Historical README records moved on 2026-12-31

The entry README kept these historical records inline until 2026-12-31. They
are preserved here as a historical snapshot; the links are adjusted to this
archive's location. The Chinese README carried the same records in Chinese.

### Frozen historical integrations (README snapshot)

The local `flow` command, reservation controller, DRA driver, and
observability records below are retained as pre-v0.0.8 history. They are
outside the active scope and are not required CI claims.

The operator console (`docs/operations/control-panel.md`) is likewise frozen
legacy `extender`-mode tooling. Helm `activeLoop` rejects `admin.enabled`, so
active-loop deployments use Prometheus/Grafana, `/readyz`, `/metrics`, and CLI
read-only diagnostics instead of this console.

The local `flow` command demonstrates one closure scenario over real packages:
topology-constrained placement, the admission HTTP service, exact-device leases
and DRA allocation, reservation estimates/holds/reminders, lifecycle
heartbeat/completion, local notifications, and the console overview. It uses
synthetic devices, loopback HTTP, a fake clock, and a capture sender; at that
time the deployable runtime still lacked real-cluster/GPU/MIG/HA and
external-email validation. The [end-to-end flow audit](end-to-end-flow.md)
and [ADR 0012](../adr/0012-end-to-end-closure.md) record each link and
remaining boundary; the transcript is in
[evidence/full-flow-local.md](../../evidence/full-flow-local.md).

The optional single-writer `reservation-controller` (nested module
`plugins/kube-scheduler/cmd/reservation-controller`) extends that local closure
with claim-at-hold/Pod-at-start binding, crash adoption and committed-window
replay, Pod-aware lifecycle and active cancel, live-Pod terminal-lease
fail-closed handling, UID-preconditioned cleanup deletes for Pods/claims (empty
UID fails closed; same-name replacement survives), reset fault-injection
evidence, quarantined device blocking, and the optional Helm
`reservationController` component (explicit input ConfigMap or state-volume
opt-in, fsGroup/non-root, optional TLS, `/readyz`, node-get RBAC,
`allowedPodImages`, NetworkPolicy metrics port, conditional reservation alerts).
`pkg/deviceprovider` is an offline provider-neutral inventory contract/parser
with a strict synthetic profile model (model/MIG geometry, attribute domain,
CDI vendor/class mapping) and synthetic whole-GPU/MIG CDI fixture validation in
the DRA driver tests; it is not NVML, NVIDIA DRA, or a real CDI runtime.
Synthetic/loopback and synthetic single-node kind runs (`50479995937`, final
`50481319134`, and `50708508718`) passed the reservation path; see
[ADR 0017](../adr/0017-allocation-identity-runtime-controller-and-occupancy.md),
[ADR 0018](../adr/0018-lifecycle-recovery-deploy-hardening-and-provider-prep.md),
[ADR 0022](../adr/0022-local-ha-provider-profile-and-experiment-closure.md),
[ADR 0023](../adr/0023-contract-refinement-and-atomic-enforcement.md),
[ADR 0024](../adr/0024-contract-closure-v5-and-full-chain-evidence.md),
[ADR 0025](../adr/0025-closure-alignment-activation-clock-reset-identity-and-two-phase-flow.md),
[ADR 0026](../adr/0026-delete-uid-preconditions-and-reset-fault-matrix.md),
[reservation-controller-local.md](../../evidence/reservation-controller-local.md), and
[reservation-runtime-local.md](../../evidence/reservation-runtime-local.md). At the
time of that historical wave, G-106 remained `in-progress` and real GPU/MIG,
owner-cluster etcd/HA, external SMTP, registry, and security-certification
evidence remained open. v0.0.8 later published the GitHub Release and registry
images recorded in the [v0.0.8 release record](../operations/releases/v0.0.8.md);
those frozen integrations, target-cluster deployment, and security
certification remain outside active claims.

### Historical inventory (2026-12-21)

Historical inventory (2026-12-21): the table records the repository inventory
at that date. Rows outside the active gate and lease scope are frozen historical
records, not current requirements; see [Project scope](../scope.md).

| Component | State | Notes |
|---|---|---|
| Reference core and simulator | stable | deterministic; no cluster required |
| Core exporter (reference) | beta | scenario and snapshot sources; production adapters replace it |
| Plugin core | beta | Filter, Score, Reserve, PreBind, Unreserve, Bind hooks |
| HTTP decision service | beta | card-based filter, prioritize, and preemption planning; no bind |
| Admission service | beta | single-writer journal-backed HTTP API (`serve`) with trusted snapshot checks, named callers/tenant allow-lists, per-lease ownership, tenant-scoped `/status`, commit-time freshness, create/transition `request_id` idempotency and compaction tombstones, lifecycle/reclaim/retention, bounded operation timeouts/HTTP 503 busy mapping, bounded rotatable audit log, backup/verify/restore, Prometheus metrics, and Go client/adapter lease delegation. The active path requires positive max age/freshness and Pod-gone plus device-release evidence before an active lease terminalizes, returns capacity once, and never timer-reclaims active leases. Declared-freshness, activation revalidation/window, measured-slice accounting, and etcd mode are frozen historical extensions; no HA |
| Reservation controller | beta | nested-module single-writer `reservation-controller`: replan/hold/activate, exact claim/Pod creation at hold/start, crash adoption/committed-window replay, Pod-aware lifecycle and active cancel through Pod deletion plus unprepare wait, live-Pod terminal-lease fail-closed handling, quarantine device blocking, user-created Pod claim binding, managed Pod security context/`activeDeadlineSeconds`, reminders/outbox SMTP, metrics/`/readyz`, optional authenticated submit/cancel endpoints; optional Helm `reservationController` component with inputs ConfigMap or state-volume opt-in, fsGroup/non-root, optional TLS, node-get RBAC, `allowedPodImages`, NetworkPolicy metrics port, conditional reservation alerts, and opt-in `holdSafePlanning`/`strictHardEnd` controller flags; optional render-only Helm `leaseController` and one-shot `placementController` components expose the controller Dockerfiles with RBAC/read-only security contexts and are disabled by default; synthetic/loopback and synthetic kind evidence only (run `50708508718`), no HA or real-cluster/GPU claim |
| Standard kube-scheduler extender | beta | `/extender/{filter,prioritize,preempt}`; node-level, needs a telemetry snapshot; Kubernetes sidecar/overhead pod conversion and annotation lower bounds; no device enforcement |
| Gang and preemption planning | beta | all-or-none transactional placement, victim selection with optional Never/BestEffort protections and minimum runtime, and a transactional executor over injected hooks; a local HTTP `policy/v1` Eviction client adapter with `httptest` tests and a synthetic single-node kind smoke (run `50430233947`; [evidence/eviction-kind.md](../../evidence/eviction-kind.md)); not wired to a real cluster |
| Topology model | prototype (opt-in) | strict JSON validation of caller-declared hierarchy and explicit PCIe/NVLink links, deterministic filtering/integer ranking, and opt-in fragmentation/headroom policy with zero-weight legacy parity; not wired into default scoring and no fabric discovery/collective model |
| DRA driver (fixture) | prototype | `plugins/dra-driver`: Kubernetes 1.35 GA `resource.k8s.io/v1`/`dra.v1`, ResourceSlice, CDI, kubelet registration; single/two-node kind conformance; synthetic devices |
| Partition planner | prototype | placement plans plus planner-only layout/repartition planning with explicit in-use protection; DRA and CDI are not implemented; not a release image |
| CLI and MCP server | beta | one binary, read-only MCP tools, capacity audit, plus `recover` and the single-writer `serve` admission API |
| Observability stack | beta | Prometheus, Alertmanager, Grafana, file telemetry, runbook |
| Operator console | frozen legacy | admin listener off by default; legacy extender mode only, not part of Helm `activeLoop` (which rejects `admin.enabled`); optional named roles and file config; no multi-replica consistency or full RBAC |
| Telemetry collector | beta | nvidia-smi CSV and Prometheus/DCGM pull; local/CI evidence only; v0.0.8 image published on ghcr.io |
| kube-scheduler adapter | alpha | tagged adapter and local tests; no real-cluster run |
| Real GPU cluster | not yet | single-card anchor only; no production claim |

### Historical gap ledger (2026-12-21)

Historical gap ledger (2026-12-21): the [gap register](../operations/gap-register.md) and [assessment](assessment-2026-12.md) are retained as history; they are not current status or CI requirements. The earlier P0 findings F-01, F-02, F-03, and F-04 have regression tests (G-17, G-18, G-19, G-22); G-43–G-66 cover admission caller identity/create and transition idempotency, client/adapter lease delegation and local lifecycle helpers, the restorable/crash-recoverable rotatable audit log and backup CLI, Helm/kustomize named-caller/TLS parity, optional admin/collector TLS, tenant-scoped status, commit-time freshness and named-caller disclosure minimization, compaction request-id tombstones, bounded readiness/audit health and ordinary operation timeouts, pod conversion parity, admin ingest-token separation, strict offline upstream protocol validation and raw-log scoring, concurrent and restart-cutover loopback admission evidence, snapshot-aware recovery/revision fencing, adapter retry/pending hardening, DRA multi-device recovery, preempt/gang validation, shared Helm recording rules, and a Kubernetes 1.35 matrix across modules, chart, and kind fixtures. G-97 is closed by action/base-image pins, clean unsuppressed nested govulncheck scans, and the recorded release-environment reviewer; G-33 is an owner-accepted external-scan limitation (not a security certification). G-26 is in-progress: the etcd v3 backend, `serve-etcd`, local real-etcd tests (including proxy partition, concurrent takeover, auth/ACL, and a local TLS listener), Helm opt-in `admission.etcd` render mode, and direct adapter etcd mode with fake-backend plus a separate local real-etcd integration module exist, while shared etcd audit durability, etcd backup/restore, owner-cluster TLS/ACL validation, and owner-cluster two-replica validation remain open and blocked by owner environment. G-98 and G-99 are closed by accepted ADR 0005 (opt-in mechanisms remain library/opt-in; partition stays planner-only with its image removed from release lists); G-100, G-101, and G-105 remain open for their remaining boundaries. ADR 0006 records the local 2026-12-18 correctness/identity/topology-policy/console/archive wave and added residual rows G-102–G-105; ADR 0007 records the opt-in strict card form policy, minimized full-visibility live lease hydration, and DRA canonical identity/static ownership contract that close G-102–G-104; ADR 0008 records browser-tested console fixes/screenshots, static named admin roles, bilateral static ownership enforcement, per-process rate limiting, dense repeats/metadata sidecars, and the default-path opt-in guard, leaving G-100, G-101, and G-105 open for their remaining boundaries (shared atomic occupancy, durable/cross-replica config, real cluster/GPU evidence); ADR 0009 records the local k3s real-GPU smoke evidence, local Eviction harness, single-writer file-backed runtime config, optional mTLS/node-scoped ingest, and local real-etcd fault evidence with RFC 0003; it does not close owner-gated items. The largest remaining gaps are real telemetry and cluster validation (G-04, G-16), real GPU DRA/MIG (G-05), the unrun upstream comparison (G-06), the registry/release path (G-07), and owner-cluster etcd validation for HA (G-26). G-67 is closed by the synthetic live-stack run recorded in [evidence/observability-live.md](../../evidence/observability-live.md); G-93–G-96 close the round-6 core, adapter, evidence, and CI/release hardening. ADR 0010–0018 record the subsequent local correctness/integration hardening, pre-live closure, end-to-end flow audit and closure waves (exact device authority, shared placement/reservation windows, the optional reservation-controller runtime/Helm component, exact-selector preallocation/driver adoption, lifecycle/crash-recovery/quarantine hardening, chart deployment guards, and offline `pkg/deviceprovider` preparation). ADR 0019 records formal-contract positioning and offline evidence scope; ADR 0020 records opt-in enforcement refinements and bounded model v2 (terminal evidence/two-phase eviction, activation revalidation, strict freshness/declared freshness, hold-safe planning, strict hard-end; historical pre-active defaults). ADR 0022 adds multi-replica etcd PDB/anti-affinity/topology-spread render fixtures, an automated real-etcd failover and snapshot restore drill, offline provider profile/CDI fixtures, experiment inventory/byte-reproduction closure, and the provider-profile-cdi/slice-accounting-e2e/controller-loop experiments; local evidence only. G-106 is `in-progress` pending framework-runtime/custom-scheduler conformance, real device-provider/NVIDIA DRA integration, and owner-gated real-environment evidence, with no assessment-score change.

### Historical branch, release, and build state (2026-12-17)

Historical branch, release, and build state (2026-12-17): `VERSION` is 0.0.7 and v0.0.7 was published as a GitHub Release from main merge `658851c` with annotated tag `v0.0.7`, without a registry push. v0.0.6 remains the previously published release. CI files pin Go 1.27.5. The required `ci gate` runs `build and test`, `repository guards`, and `dco sign-off`; the nested plugin, DRA, and etcd module checks that need Go 1.26 (`golang.org/x/net` v0.64.0) run in the non-required `historical checks` job and in `make verify-plugins`, and the `go 1.24+` badge covers the root module (Go 1.24). The goal-to-code/test/evidence map and owner decisions are historical records in [requirements traceability](requirements-traceability.md).
