# Upstream comparison

This page compares mechanisms, not scores. It describes what each upstream project does in its public materials, what this repository adds as a scheduling stage, and what this repository does not claim.

No same-workload benchmark exists in this repository. A feature list is not a benchmark, and a mechanism difference is not a win. For verified nearest-work definitions and contract differences (including DRA allocation non-reinterpretation and queue-admission work), see [related-work.md](related-work.md).

## Build-vs-adopt snapshot (2027-01-01)

The versions, commits, and dates below were read from the public GitHub
releases and tag commits on 2027-01-01. They are reference boundaries, not
installed dependencies: adopting any of them requires an RFC that pins the
version, upgrade policy, compatibility matrix, and fallback boundary.

| Project | Release | Commit | Date (UTC) |
|---|---|---|---|
| Kubernetes (DRA and kube-scheduler) | [`v1.38.0`](https://github.com/kubernetes/kubernetes/releases/tag/v1.38.0) | `bc998a1c03da86cbfa27d4904077a94ac827033f` | 2026-12-16 |
| Kueue | [`v0.21.2`](https://github.com/kubernetes-sigs/kueue/releases/tag/v0.21.2) | `5e537d62592922a20ca487605f271a0020957c5f` | 2026-12-17 |
| Gateway API Inference Extension | [`v1.6.2`](https://github.com/kubernetes-sigs/gateway-api-inference-extension/releases/tag/v1.6.2) | `50872e0605d89e73a50d0dd6d4137d80440f623d` | 2026-09-15 |
| llm-d | [`v1.1.0`](https://github.com/llm-d/llm-d/releases/tag/v1.1.0) | `733f17d8e3c8ebaa25ef7cc4fbda199afe420000` | 2026-12-06 |
| Dynamo | [`v1.8.0`](https://github.com/ai-dynamo/dynamo/releases/tag/v1.8.0) | `96860ccd59476b3531cde661bd4e381aab0fd16f` | 2026-12-18 |
| HAMi | [`v2.11.1`](https://github.com/Project-HAMi/HAMi/releases/tag/v2.11.1) | `1204f6fcfcc76bd6c4a5940035ab3f78877b1877` | 2026-12-01 |
| Volcano | [`v1.16.1`](https://github.com/volcano-sh/volcano/releases/tag/v1.16.1) | `a2543678633b4e30fda413f8ad386fc34e10f8ae` | 2026-11-23 |

| Boundary | Adopt upstream | Build in this repository only | Do not rebuild or claim |
|---|---|---|---|
| Kubernetes DRA and kube-scheduler | `resource.k8s.io/v1` ResourceClaim, ResourceSlice, DeviceClass, DynamicResources scheduling, kubelet prepare/unprepare, and the standard scheduler | Exact-selector claim construction, gate/webhook sequencing, admission selection, and lease evidence binding | A replacement scheduler, DRA driver, kubelet, or generic device plugin |
| Kueue | Queue admission, ClusterQueue/Cohort quota, borrowing, preemption/fair-sharing, and MultiKueue | Capacity/quota ledger accounting, regional fencing, settlement/compensation, and reconciliation differences below or beside the quota layer | A replacement queue or generic fairness algorithm |
| Gateway API Inference Extension | EPP, InferencePool, inference-aware routing, and conformance surface | PD role-group placement constraints and lifecycle boundary only | Gateway/EPP runtime, request routing, or inference performance claims |
| llm-d and Dynamo | Inference runtime, PD disaggregation sidecars/coordinators, KV-aware routing, planning, and operator | Paired prefill/decode placement and group failure/release policy modeling | An inference engine, KV router, request scheduler, or throughput/latency claim |
| HAMi | GPU virtualization, sharing, device plugin, and scheduler extender | Whole-card multi-GPU reconciliation and occupancy contracts first | Fractional/vGPU virtualization, MIG, or HAMi compatibility |
| Volcano | Batch scheduler, gang scheduling, queues, preemption, and DRA-claim-aware gang behavior | PD paired placement/lifecycle model and reconciliation/lease contract | A batch scheduler, queue replacement, or same-workload win |

## Operator, RBAC, and alerting design notes (2027-01-01)

Local operator design borrows conventions without claiming compatibility:
Kubernetes RBAC and audit records separate authenticated identity from object
access; this repository implements a local file-backed `viewer`/`operator`/
`admin` visibility matrix and read-only audit/operation views, while leaving
OIDC, multi-tenancy, and Kubernetes object authorization to an owner-approved
external integration. Alertmanager-style webhook ingestion and outbox retries
inform the local notification contract; the Feishu adapter uses a versioned
message-card template, explicit allowed-host validation, dry-run/fake
transports, and no real send by default. The QR flow follows a capability-link
pattern: the code contains only a short-lived single-use action handle; an
authenticated confirmation view and explicit confirmation remain required
before any future write endpoint can enqueue delivery. These are local
engineering contracts, not claims of parity with Kubernetes, Alertmanager, or
Feishu production deployments.

## Same-workload status

Not run. The fixed workload, configurations, metrics, and procedure are in [the comparison protocol](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/main/experiments/upstream-comparison/README.md). The result table stays empty until the runs exist; do not cite a win over HAMi or Volcano before then.

| Project | What it does | What we add | What we do not claim |
|---|---|---|---|
| Volcano | Batch scheduling, gang scheduling, queues, heterogeneous resources, vGPU memory ratio | Pre-bind declared-versus-measured reconciliation, measured interference in the score, terminal lease reclaim | A same-workload win, a replacement, or a claim that Volcano has no measurement hooks |
| Kueue | Quota admission, queueing, cohort borrowing, integration with kube-scheduler | Device-level feasibility and reconciliation below the quota layer, with terminal occupancy | A replacement, a better quota model, or a claim about Kueue's internal checks |
| KAI | GPU-aware queueing, fractional sharing, fair-share policy, consolidation | Reconciliation-first admission, explicit occupancy contracts, evidence pages with reproduce commands | A consolidation win, compatibility, or a claim about private internals |
| HAMi | Device virtualization and sharing, scheduler extender, per-pod GPU memory and slice allocation | Declared-versus-measured gap handling, stale telemetry rejection, lease lifecycle | Compatibility, a same-workload win, or a claim that HAMi lacks these checks internally |

## Volcano

**What it does.** Volcano is a batch scheduler for Kubernetes. Public materials describe gang scheduling, queues, fair-share policies, heterogeneous resource scheduling, and a vGPU memory-ratio mode.

**What we add.** This repository inserts a reconciliation gate before feasibility. The gate reads the measured free memory, rejects stale telemetry, and requires a margin. It also treats occupancy as a lease with a terminal state, so a completed or idle placement returns capacity through a defined transition.

**What we do not say.** We do not claim a same-workload win over Volcano. We do not replace Volcano's queue or gang model. Public materials reviewed for this page do not describe a pre-bind declared-versus-measured gate as a first-class stage; that is a mechanism difference, not a claim about what Volcano does internally.

## Kueue

**What it does.** Kueue manages workload admission and quota. Public materials describe queues, resource quotas, cohort borrowing, and integration with kube-scheduler. It decides whether a workload may run under a quota; it does not own device placement.

**What we add.** This repository works below the quota layer. It checks whether a specific card can satisfy the request under the measured state, scores the remaining cards, and opens a lease for the placement. The quota decision and the device decision are separate concerns.

Public materials reviewed for this page describe quota admission and borrowing, not a per-device declared-versus-measured gate.

**What we do not say.** We do not replace Kueue or claim a better quota model. We do not claim that Kueue cannot express device constraints through its integrations. A combined deployment would need an integration design that this repository does not ship.

## KAI

**What it does.** KAI is a GPU-aware scheduler. Public materials describe queueing, fair-share policy, fractional GPU allocation, and consolidation.

**What we add.** This repository starts from a different question: is the declared view true for this card now? The answer gates admission before placement. The lease layer then gives every occupancy a terminal state, and the evidence pages state what was and was not measured.

Public materials reviewed for this page describe GPU-aware queueing, sharing, and consolidation, not a pre-bind reconciliation stage.

**What we do not say.** We do not claim a consolidation win or a throughput win over KAI. We do not claim compatibility. The reference core is a single-process simulator; KAI is a scheduler with a different deployment model.

## HAMi

**What it does.** HAMi provides GPU virtualization and sharing for Kubernetes. Public materials describe a scheduler extender, per-pod GPU memory and slice requests, and support for heterogeneous devices.

**What we add.** This repository treats the gap between the declared allocation and the measured card as the central input. It rejects stale telemetry, requires a margin, and records every occupancy as a lease that ends in a terminal state. The evidence pages state the reference-demo boundary.

Public materials reviewed for this page describe device sharing and allocation, not a declared-versus-measured admission gate.

**What we do not say.** We do not claim HAMi compatibility or a same-workload win. We do not claim that HAMi lacks measurement or health checks internally. A deployment that combines the two would need its own integration and test plan.

## Reading a comparison

- "Public materials describe" means the project's documentation or repository describes the mechanism at a high level. It is not a source-code audit.
- "We add" means the mechanism is a stage in this repository's loop. It does not mean the mechanism is absent elsewhere.
- "We do not claim" is a boundary, not a concession. It keeps the comparison honest.
- Absence from public materials is not proof of absence in a project.

## Sources

- Volcano: <https://volcano.sh/> and <https://github.com/volcano-sh/volcano>
- Kueue: <https://kueue.sigs.k8s.io/> and <https://github.com/kubernetes-sigs/kueue>
- KAI: <https://github.com/NVIDIA/KAI-Scheduler>
- HAMi: <https://github.com/Project-HAMi/HAMi>

Review these sources before editing a row. If a project changes its public description, update the row and the date in the pull request, not the claim boundary.
