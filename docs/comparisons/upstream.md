# Upstream comparison

This page compares mechanisms, not scores. It describes what each upstream project does in its public materials, what this repository adds as a scheduling stage, and what this repository does not claim.

No same-workload benchmark exists in this repository. A feature list is not a benchmark, and a mechanism difference is not a win. For verified nearest-work definitions and contract differences (including DRA allocation non-reinterpretation and queue-admission work), see [related-work.md](related-work.md).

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
