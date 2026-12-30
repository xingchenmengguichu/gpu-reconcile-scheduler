# Thesis completeness and design interrogation (2026-12)

> Module: thesis completeness and design audit ｜ Maintainer: repo owner ｜ Status: working synthesis; local contract evidence recorded; production path not closed ｜ Last updated: 2026-12-30.
>
> Scope: compares the approved title and the restored concise-thesis plan (archive `gpu-sched-helper`, commit `6e7bbd63`) with the active `gpu-reconcile-scheduler` repository. It adds no measurement, edits no external thesis file, and does not merge archive numbers into active evidence.

- The concise thesis is a seven-chapter archive-era plan; the active repository implements a narrower binding-time contract and
  terminal-lease reference core, not the full archive program.
- Local progress is strong where the repository claims it: C1–C5 proof sketches, bounded models v1–v7, refinement traces v1–v4, the
  closure matrix, restart/reset-fault evidence, and 45 deterministic artifacts.
- Against the old plan, Chapters 3–5 are partial: full GVD, four-dimensional scoring/power-mean, multi-leg split, and governance are
  archive-only or absent; real-cluster/GPU/telemetry/HA work is owner-gated.
- The defensible thesis is a bounded contract-integration and local-evidence claim; the interrogation below lists the questions and
  answers that must appear in the defense.

## 1. What the concise thesis planned

The restored concise thesis and opening report follow the archived research plan. The approved title is 《共享 GPU 集群调度系统的设计与实验》; it is broad, so the abstract and keywords must name the narrowed contribution
([thesis-alignment-2026-12.md](thesis-alignment-2026-12.md) §4–5). The outline below records the plan's structure and goals only; it is **archive planning**, not active-repo evidence, and no archive result is copied here.

| Chapter | Planned structure | Goal in the plan |
|---|---|---|
| 1 引言 | Shared-GPU problem framing; five problem classes; declared-versus-measured reconciliation; contributions; structure. | Motivate reconciliation and terminal occupancy as the central problem. |
| 2 相关工作与对比 | Existing GPU sharing and scheduling approaches; comparison dimensions. | Position the system and define its comparison baseline. |
| 3 系统设计 | GVD two-level data model; topology/slicing; fragmentation; reconciliation; idle-occupancy reclaim; freshness. | Describe the full system design. |
| 4 关键算法 | Four-dimensional scoring; cross-card multi-leg split; gang atomic scheduling; joint deadlines; fairness; online thresholds; implementation optimizations. | Specify the algorithms behind the design. |
| 5 仿真实验设计与结果 | Controlled simulation design and results; archive target: 146 scenario classes × 3 load levels × 20 repeats. | Evaluate mechanism effects against baselines. |
| 6 当前进度与后续规划 | Current progress and remaining work. | Record status and next steps. |
| 7 结论 | Summary and conclusion. | Close the argument. |

This outline remains a useful narrative order, but it is not a delivery contract for the active repository. The claim matrix in
[thesis-alignment-2026-12.md](thesis-alignment-2026-12.md) §3 is the authority for what each chapter may assert.

## 2. What landed in the active repository

Status values: `landed`, `partial`, `archive-only`, `owner-gated`. "Landed" means active code, tests, and evidence exist for the
narrower claim; it does not mean the archive scope is present.

| Chapter | Planned content | Active implementation and evidence | Status | Limitation |
|---|---|---|---|---|
| 1 引言 | Problem framing, five problem classes, contributions. | [Related work](../comparisons/related-work.md) verifies nearest work; [formal-contract.md](formal-contract.md) narrows the claim to contract integration; [thesis-alignment-2026-12.md](thesis-alignment-2026-12.md) fixes title and provenance rules. | `partial` | Thesis prose is external/owner-owned; no first-identification or new-algorithm claim; old broad scope is not supported. |
| 2 相关工作与对比 | Compare existing schedulers; position the work. | Verified nearest work and contract delta ([related-work.md](../comparisons/related-work.md)); [capability-matrix.md](../comparisons/capability-matrix.md); [upstream.md](../comparisons/upstream.md) keeps the same-workload table empty. | `partial` | No same-workload upstream run (G-06 owner-blocked); upstream rows are documentation snapshots, not audits; archive comparison stays archive-only. |
| 3 系统设计 | GVD two-level model; topology/slicing; fragmentation; reconciliation; idle reclaim; freshness. | Card-level declared/measured view (`pkg/directory`); fixed gate, margin, freshness (`pkg/reconcile`); feasibility/slices (`pkg/feasibility`); five-state lease and terminal evidence (`pkg/lease`, `pkg/execute`); opt-in CUSUM/trust; opt-in topology/slice accounting; single-host reservation controller; DRA exact-device path. | `partial` | No full GVD row/lease-level measured view; no real topology/fabric discovery; no real GPU/MIG/NVIDIA DRA/CDI; controller is single-host; two-phase is library/local adapter only. |
| 4 关键算法 | Four-dimensional scoring; multi-leg split; gang; joint deadlines; fairness; online thresholds; optimizations. | Three-signal scoring (`pkg/scoring`) plus opt-in topology/fragmentation policy; `pkg/gang` planner/library; C5 windows, hold-safe planning, strict hard-end; `pkg/ledger` library with negative wiring/fairness results; fixed gate plus opt-in CUSUM/trust; guards and scale probes. | `partial`; multi-leg and 4D power-mean `archive-only` | No multi-leg split (G-31 scope decision); no power-mean aggregation; gang/ledger/CUSUM/trust not wired into the default scheduler; heuristics have no optimality claim. |
| 5 仿真实验设计与结果 | 146-class matrix; simulation design and results. | Local deterministic evidence: models v1–v7, refinement v1–v4, closure matrix, controller-loop/restart-v2/reset-faults, two-phase local flow, dense/comparison/trace/scale matrices, negative/cost ledger, 45 byte-repro artifacts ([evidence/README.md](../../evidence/README.md)). | `landed` (local subset); `archive-only` (146 classes); `owner-gated` (real/upstream) | No archive numbers merged; timing/live-cluster runs excluded from byte repro; no real cluster/GPU/upstream comparison; durable raw logs open (G-101). |
| 6 当前进度与后续规划 | Progress and follow-up plan. | [Gap register](../operations/gap-register.md), [completion roadmap](../operations/completion-roadmap.md), [assessment](assessment-2026-12.md), and [contribution and closure](contribution-and-closure.md); G-26/G-106 in-progress; G-04/05/06/07/16/30 owner-blocked; G-100/101/105 open. | `partial`; `owner-gated` for real-environment items | Progress is local; strict behavior is opt-in; defaults are unchanged; production path is not closed. |
| 7 结论 | Summary of design and results. | Bounded conclusion: C1–C5 contract closure plus reference implementation and deterministic local checks; explicit non-claims in [formal-contract.md](formal-contract.md) §5 and [contribution-and-closure.md](contribution-and-closure.md) §1.4. | `partial`; old full-scope conclusion `archive-only` | Cannot claim the old full design, archive 146-class result, machine proof, real-cluster/GPU/HA result, or production/security certification. |

### Key active anchors

- **C1–C5 contract:** lands in Chapter 3 (design contract), Chapter 4 (algorithm boundaries), and Chapter 7 (bounded conclusion);
  [formal-contract.md](formal-contract.md), [proof-obligations.md](proof-obligations.md), and
  [contract-closure-matrix.md](../../evidence/contract-closure-matrix.md).
- **Lease and terminal evidence:** Chapters 3–5; `pkg/lease` and `pkg/execute`;
  [lifecycle-evidence.md](../../evidence/lifecycle-evidence.md), [lease-identity.md](../../evidence/lease-identity.md),
  [controller-reset-faults.md](../../evidence/controller-reset-faults.md).
- **DRA and alternatives:** Chapters 3 and 5; [dra-conformance.md](../../evidence/dra-conformance.md),
  [dra-preallocation-local.md](../../evidence/dra-preallocation-local.md),
  [provider-profile-cdi.md](../../evidence/provider-profile-cdi.md); node-level extender, partition planner, and offline provider profile
  are bounded alternatives; real GPU/MIG/CDI is absent.
- **Reservation controller:** Chapters 3–4; [reservation-controller-local.md](../../evidence/reservation-controller-local.md),
  [reservation-runtime-local.md](../../evidence/reservation-runtime-local.md),
  [controller-admission-restart-v2.md](../../evidence/controller-admission-restart-v2.md); single-host, no HA.
- **Two-phase flow:** Chapters 3 and 5; [two-phase-local-flow.md](../../evidence/two-phase-local-flow.md), `flow -two-phase-eviction`;
  opt-in library/local adapter, no deployed controller.
- **Experiments and models:** Chapter 5; [evidence/README.md](../../evidence/README.md), models v1–v7 and refinement v1–v4 (for example
  [contract-model.md](../../evidence/contract-model.md), [contract-model-v7.md](../../evidence/contract-model-v7.md),
  [contract-refinement.md](../../evidence/contract-refinement.md),
  [contract-refinement-v4.md](../../evidence/contract-refinement-v4.md)), plus 45 artifacts via
  [hack/verify-evidence-repro.sh](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/main/hack/verify-evidence-repro.sh).
- **Data structures and algorithms:** Chapter 4; `pkg/directory`, `pkg/lease`, `pkg/placement/window.go`, `pkg/scoring`, `pkg/gang`,
  `pkg/ledger`, `pkg/reconcile/cusum.go`, `pkg/topology`, and `pkg/scheduling`; active subset only, with guards and probes in
  [scale-10k.md](../../evidence/scale-10k.md).

## 3. Completeness verdict

Status applies to the active claim, not to the archive plan. The six dimensions answer "what is complete enough to defend now?"

| Dimension | Status | What is there | What is missing or not claimed |
|---|---|---|---|
| Contract and formalization (契约与形式化) | Local strong | C1–C5, assumptions A1–A7 and O3.6, proof sketches, bounded models v1–v7, refinement v1–v4, closure matrix. | Not machine-checked; finite abstractions and fixed traces; hidden slice occupancy fail-open without the opt-in channel; forged channels out of scope. |
| Data structures and algorithms (数据结构和算法) | Local strong (narrow scope) | Card-level dual directory, lease journal/restore/identity, placement window kernel, scoring, gang/preempt planners, CUSUM, ledger, guards, scale probes. | No full GVD row view, no 4D power-mean scoring, no multi-leg split; fairness/queue/gang/CUSUM/trust not wired by default; no optimality or makespan claim. |
| Framework and chain (框架与链路) | partial | Extender, tagged framework adapter, single-writer admission, reservation controller, DRA synthetic path, Flow v2, opt-in two-phase local flow. | No real kube-scheduler runtime/conformance, device enforcement, deployed two-phase controller, HA, or registry/digest default; G-106 in-progress. |
| Comparison and effect experiments (对照与效果实验) | partial | Reimplemented baseline arms, dense/comparison/trace/scale matrices, real-gap anchors, negative/cost ledger. | No upstream same-workload run; archive 146 classes archive-only; synthetic/single-host; external/fleet validity unproven; G-06 owner-blocked. |
| Reproduction and provenance (复现与溯源) | Local strong | Pre-registration, byte-identical repeats, SHA-256/frozen tests, clean sidecars, 45 deterministic artifacts, provenance guards. | Timing/live-cluster excluded; historical sidecars allowlisted; durable raw logs/metadata open (G-101); local reproducibility is not fleet reproducibility. |
| Production and real environment (生产与真实环境) | not done | Protocols and harnesses, local real-etcd tests, synthetic kind/k3s smoke, Helm render fixtures; v0.0.8 GitHub Release and five registry images published. | Real cluster/GPU/MIG/DRA/CDI/telemetry/TLS/ACL/HA/backup/audit/security certification and target-cluster digest-pinned deployment absent; G-04/05/06/07/16/30 blocked; G-26 in-progress; G-100/101/105 open. |

**Old-plan items that cannot be claimed as landed:**

- Full GVD with row/lease-level measured view; active has a card-level declared/measured view only.
- Four-dimensional scoring and power-mean aggregation; active has three signals plus opt-in topology/fragmentation policy.
- Multi-leg split; active `Placement` is one card and G-31 closed the scope decision.
- Governance, quota/queue, production fairness wiring, production idle detection, and production trust checks; active versions are
  libraries/opt-in paths.
- The 146-class × 3-load × 20-repeat result set; archive-only, with a smaller active matrix.
- Real-cluster/kube-scheduler/device/two-phase/HA/security results and target-cluster digest-pinned deployment; owner-gated or open, with G-106 in-progress.
- A machine-checked proof; active work is proof sketches plus bounded executable checks.

## 4. Interrogation: questions a reviewer will ask

1. **Is the contribution just stitching existing pieces?** It is integration by design, and the pages say so:
   [related-work.md](../comparisons/related-work.md) shows nearest work already defines accounting-gap and allocation-reinterpretation
   problems, and the repo claims neither first identification nor a new placement algorithm. The defensible increment is the conjunction
   of a binding-time gate (freshness, margin, fail-closed, no score override) with an immutable allocation and terminal-occupancy lease
   contract in one reference implementation ([formal-contract.md](formal-contract.md),
   [contribution-and-closure.md](contribution-and-closure.md) §1.3). The closure work (activation revalidation, terminal evidence, reset
   identity, deletion UID preconditions) is more than a list of borrowed ideas; the bounded models and traces test those joints.
2. **Why is this not a machine-checked proof?** No Coq, Lean, TLA+, or Alloy toolchain is present; C1–C5 are proof sketches conditional on
   A1–A7 ([formal-contract.md](formal-contract.md) §4–5, [proof-obligations.md](proof-obligations.md)). Executable coverage is bounded Go
   state machines (models v1–v7), fixed concrete traces (refinement v1–v4), and the closure matrix. These can find counterexamples and
   detect constructed mutants under their abstractions; they do not prove unbounded interleavings or production code.
3. **Is a reported zero a statistical estimate?** Not in the population sense. Zero violations in a bounded model, fixed trace, or frozen
   matrix is an exact count over the enumerated states or seeded rows; negative controls and mutants show the check can fail
   ([contract-closure-matrix.md](../../evidence/contract-closure-matrix.md),
   [controller-reset-faults.md](../../evidence/controller-reset-faults.md)). A zero startup-failure count in a deterministic simulator is
   likewise a count over one fixed synthetic grid, not a fleet error rate. Exact local counts and statistical/generalized claims stay
   separate.
4. **Without a real cluster, how can external validity be defended?** It cannot be fully defended; the docs bound it. Controlled sweeps
   use synthetic workloads and reimplemented baselines, kind/k3s runs use synthetic devices or one consumer-GPU single-node smoke, and the
   upstream comparison table is empty ([boundaries.md](../../evidence/boundaries.md), [upstream.md](../comparisons/upstream.md)). G-04
   (read-only cluster), G-05 (real GPU/MIG), G-06 (upstream), G-16 (live telemetry), and G-30 (real kube-scheduler/Eviction conformance)
   are `blocked (owner)`. The thesis can defend internal/construct validity and contract closure; external/fleet validity belongs in
   limitations and future work.
5. **How are duplicate capacity return and wrong deletion prevented?** The core uses a five-state lease with one terminal exit and
   single-owner capacity return. Strict mode requires truthful Pod-gone/device-release evidence and two-phase eviction avoids victim
   resurrection; recovery/reset paths validate Pod/claim UIDs or allocation annotations, and cleanup deletes pass the observed non-empty
   UID as `DeleteOptions.Preconditions.UID` with no delete-by-name fallback (O3.6). Evidence is in
   [lifecycle-evidence.md](../../evidence/lifecycle-evidence.md), [lease-identity.md](../../evidence/lease-identity.md),
   [contract-closure-matrix.md](../../evidence/contract-closure-matrix.md), and
   [controller-reset-faults.md](../../evidence/controller-reset-faults.md). Remaining boundaries are caller evidence honesty (A3) and
   atomic UID-precondition enforcement by a real API server/fake client, which is not validated against a real cluster.
6. **What does strict mode cost?** More than zero, and the evidence records it.
   [lifecycle-evidence.md](../../evidence/lifecycle-evidence.md) shows strict terminal evidence removes legacy premature-release and
   duplicate-rebind violations but completion drops (516 vs 720) and capacity stays held longer (4,426 ticks);
   [hold-safe.md](../../evidence/hold-safe.md) reports severe planning cost (only 1/108 cells met the cost tolerance), and
   [binding-freshness.md](../../evidence/binding-freshness.md) keeps wait/deadline costs. Strict behavior is opt-in and legacy defaults
   are unchanged. The thesis must present this as a safety-versus-cost trade-off, not a free improvement.
7. **Where did the archive's 146 classes, multi-leg split, and other mechanisms go?** They remain archive-only under the frozen
   `gpu-sched-helper@6e7bbd63` (`r84-partition-readability`) plan. G-31 and G-32 are closed scope decisions: no split/multi-leg migration
   and no archive note/figure promotion; the 146-class matrix, four-dimensional scoring with power-mean, full GVD, and governance are not
   active evidence ([thesis-alignment-2026-12.md](thesis-alignment-2026-12.md) §8–9). The active repo has a smaller local matrix; a future
   migration needs a new implementation, tests, pre-registration, and evidence, and archive numbers are never merged with active numbers.
8. **Why these five contract properties C1–C5?** They cover the failure modes the active repository actually attacks: unsafe binding under
   stale or shortfall telemetry (C1), capacity resurrection or reinterpretation (C2), duplicate or lost terminal capacity (C3), stuck
   reservation progress (C4), and time-window/hard-end semantics (C5). Each property maps to predicates, code paths, tests, bounded
   models, and explicit assumptions in [proof-obligations.md](proof-obligations.md); fairness and queue order are intentionally outside
   the contract ([formal-contract.md](formal-contract.md) §4, §6). They define a narrow contract boundary, not full scheduler correctness.
9. **Are the data structures and algorithms really implemented?** Yes, for the active subset. The repo has a card-level declared/measured
   directory, a lease store/journal/restore with identity and evidence checks, a shared placement window kernel, deterministic scoring,
   gang and preemption planners, sequential CUSUM, a ledger with heap/tournament allocation and a linear fallback, overflow/negative
   guards, and bounded scale probes ([overview.md](overview.md), [design-interrogation-2026-12.md](design-interrogation-2026-12.md),
   [scale-10k.md](../../evidence/scale-10k.md)). Several are libraries or opt-in paths with no service consumer (gang, ledger, CUSUM,
   trust); the full archive GVD, four-dimensional power-mean score, and multi-leg split are absent or archive-only. The algorithms are
   deterministic heuristics without an optimality or makespan claim.
10. **Is two-phase eviction production-ready?** No. It is a library plus opt-in local flow adapter/CLI (`pkg/preempt/two_phase.go`,
    `pkg/flow`, `flow -two-phase-eviction`); default flow output is unchanged
    ([two-phase-local-flow.md](../../evidence/two-phase-local-flow.md)). There is no deployed two-phase controller or real-cluster Eviction
    conformance; the kind Eviction smoke is synthetic single-node and G-100/G-30 remain open
    ([eviction-kind.md](../../evidence/eviction-kind.md)). It is local contract evidence for ordering, snapshots, and fail-closed behavior,
    not a deployment recommendation.
11. **What are the failure, recovery, concurrency, clock, and identity boundaries?** Local closure covers a single-writer file journal on
    one host with advisory lock/revision/epoch guards, process kill/restart tests, commit-time activation under the store writer lock,
    reset identity checks, and deletion UID preconditions; etcd has local real-etcd fencing/takeover/TLS tests
    ([admission-restart.md](../../evidence/admission-restart.md), [etcd-ha.md](../../evidence/etcd-ha.md)). Not closed: multi-host/HA
    failover, owner-cluster two-replica/TLS/ACL validation, shared audit/backup, power-loss storage proof, real kubelet/API-server
    behavior, globally regressed clocks, forged channels, and one atomic DRA/lease authority across independent systems. A1–A7 name these
    assumptions; G-26 stays in-progress and no HA or security-certification claim is made.
12. **Is the reproduction story credible?** Yes for the deterministic local subset, with stated exclusions. New artifacts are
    pre-registered, repeated byte-identically, SHA-256 pinned, and carry clean `artifactmeta/v1` sidecars;
    [hack/verify-evidence-repro.sh](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/main/hack/verify-evidence-repro.sh) reproduces 45 deterministic artifacts, and provenance tests guard
    status and index claims ([experiments/README.md](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/main/experiments/README.md), [experiment-methodology.md](experiment-methodology.md)).
    Timing, live-cluster, and host-measurement runs are excluded from byte comparison; historical missing sidecars are allowlisted, and
    durable DRA/observability raw logs remain open under G-101. Reproducing a local synthetic artifact is not reproducing a fleet result.
13. **What is still not landed?** Missing or unclosed items include the full archive scope (GVD row-level view, four-dimensional
    scoring/power-mean, multi-leg, governance/quota/queue), real kube-scheduler runtime and custom-scheduler conformance, real device
    enforcement and GPU/MIG/NVIDIA DRA/CDI, live DCGM/Prometheus telemetry, owner-cluster etcd HA/TLS/ACL with backup and shared audit, a
    deployed two-phase/Eviction controller, target-cluster digest-pinned deployment, full RBAC and tamper-evident audit, and machine-checked proof. G-26
    and G-106 are in-progress; G-100, G-101, and G-105 are open; G-04/05/06/07/16/30 are owner-blocked. These are tracked in the
    [gap register](../operations/gap-register.md), not hidden behind "implemented" wording.
14. **What do the active comparison experiments actually support?** They support mechanism behavior and trade-offs, not an upstream win. On
    the 3-load × 20-seed comparison matrix, gate arms have zero startup failures while declared-only arms record many failures; completion
    is equal, and tight-load gate arms have more deadline misses ([comparison-matrix.md](../../evidence/comparison-matrix.md)). Dense and
    capacity sweeps show similar directionality with mixed packing effects, and all baselines are reimplemented arms, not upstream
    binaries. No same-workload run against HAMi, Volcano, Kueue, or KAI exists (G-06 owner-blocked).
15. **What about fairness, queue order, and deadline results?** They are mostly negative or bounded and should be reported as such.
    [ledger-wiring.md](../../evidence/ledger-wiring.md) did not support the active per-tick fairness hypothesis;
    [duration-fairness.md](../../evidence/duration-fairness.md) did not support its H1 on tight long-heterogeneous loads;
    [deadline-queue.md](../../evidence/deadline-queue.md) finds aging/EDF reduce tight deadline misses at wait/JCT/fairness cost, while
    protected-front is negative or weak. There is no production queue or fairness-consuming scheduling path, and fairness is outside C1–C5.
    Keeping these results visible is part of the evidence discipline.
16. **Should the thesis still follow the seven-chapter concise structure?** Use it as the readable narrative spine, but label the
    provenance of every chapter. Chapters 1–2 can be written from verified related work and the narrowed problem framing; Chapters 3–4
    should present the contract and reference core while marking archive-only items; Chapter 5 should lead with local deterministic
    evidence and its boundaries, then treat the archive plan as background; Chapters 6–7 should use the gap register and bounded
    conclusion. Do not import archive numbers or imply the broad archive scope landed; keep the approved title and name declared–measured
    reconciliation and terminal lease early in the abstract ([thesis-alignment-2026-12.md](thesis-alignment-2026-12.md) §4–5).

## 5. Next priority order

Ordered to maximize defensible thesis content under the current environment. Real-environment work starts only after the owner approves
the specific scope and environment.

### 5.1 Local-only, no owner environment

1. **Freeze the claim map and chapter skeleton.** For every chapter claim, record its active artifact, status, and boundary using the
   claim matrix and this page. Draft Chapters 1, 2, and 7 first because they depend on verified related work and non-claims, not on new
   runs.
2. **Make Chapters 3–4 match the active core.** Present C1–C5, lease/terminal evidence, the reservation controller, the DRA synthetic
   path, and opt-in two-phase flow with exact evidence links. Mark full GVD, four-dimensional scoring, multi-leg, and governance as
   archive-only or not landed; do not migrate them unless the owner reopens G-31/G-32.
3. **Write Chapter 5 from the evidence ladder.** Lead with C1–C5 models/traces, the closure matrix, restart/reset-fault evidence, and
   45-artifact byte reproduction. Report negative and cost results; state that timing/live-cluster runs are not byte-reproduced and that
   the upstream comparison is empty. Keep archive 146-class results clearly labelled archive-only or outside the active conclusions.
4. **Close only claim-preserving local gaps.** Verify links, provenance, and the 45-artifact repro; keep G-100/G-101/G-105 current.
   Candidate local polish (durable raw-log/metadata notes, audit design notes) is worth doing only if it supports a thesis claim or
   answers a defense question; none changes defaults.
5. **Prepare the defense answer sheet.** Use the 16 questions in §4 with one-line evidence links and explicit boundaries. Rehearse the
   four hard answers: local zero is not fleet zero; strict mode has costs; two-phase is library/local-adapter only; archive numbers are
   not active evidence.

### 5.2 Owner approval or real environment

Follow the completion roadmap Gate L order:

1. G-04 read-only cluster validation (RBAC template prepared; no writes).
2. G-16 live telemetry run after the owner approves the environment.
3. Tier A single-node node-level smoke.
4. G-05/G-30 real GPU/MIG/DRA/kube-scheduler conformance, including real Eviction.
5. G-26 owner-cluster two-replica etcd/TLS/ACL, backup, and shared audit.
6. G-06 same-workload upstream comparison with fixed versions, digests, and raw bundles.
7. G-07 digest-pinned target-cluster deployment (v0.0.8 images are published).

Until then, keep these items as limitations and do not label a local or kind run as real-cluster evidence. The owner has reported no
available cluster/GPU environment, so planning should not assume these runs will land before the defense.

### 5.3 Order relative to thesis writing and defense

1. Chapters 1, 2, and 7 first: freeze terms, claims, and non-claims.
2. Chapters 3–4 next: use the formal contract and ADRs, not archive prose.
3. Chapter 5 after local checks pass: add real-environment evidence only if approved and in time.
4. Chapter 6, slides, and defense Q&A last: reflect the actual gap statuses.
5. Before submission: run the repro and provenance/link checks; align abstract and keywords while keeping the approved title per owner
   decision.

## 6. Sources

- **Active repository entry:** [README](../../README.md), [architecture overview](overview.md),
  [contribution and closure](contribution-and-closure.md).
- **Thesis and claim provenance:** [thesis-alignment-2026-12.md](thesis-alignment-2026-12.md), [formal-contract.md](formal-contract.md),
  [proof-obligations.md](proof-obligations.md), [related-work.md](../comparisons/related-work.md),
  [capability-matrix.md](../comparisons/capability-matrix.md), [upstream.md](../comparisons/upstream.md),
  [algorithm catalog](../research/algorithm-catalog.md).
- **Status and gaps:** [gap-register.md](../operations/gap-register.md), [completion-roadmap.md](../operations/completion-roadmap.md),
  [assessment-2026-12.md](assessment-2026-12.md), [negative-results.md](negative-results.md).
- **Evidence entry:** [evidence/README.md](../../evidence/README.md), [boundaries.md](../../evidence/boundaries.md); key pages:
  [contract-closure-matrix.md](../../evidence/contract-closure-matrix.md),
  [controller-admission-restart-v2.md](../../evidence/controller-admission-restart-v2.md),
  [controller-reset-faults.md](../../evidence/controller-reset-faults.md),
  [two-phase-local-flow.md](../../evidence/two-phase-local-flow.md), [lifecycle-evidence.md](../../evidence/lifecycle-evidence.md),
  [comparison-matrix.md](../../evidence/comparison-matrix.md), [scale-10k.md](../../evidence/scale-10k.md).
- **45-artifact reproduction:** [experiments/README.md](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/main/experiments/README.md),
  [hack/verify-evidence-repro.sh](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/main/hack/verify-evidence-repro.sh), [experiment-methodology.md](experiment-methodology.md).
- **Archive plan reference:** `gpu-sched-helper` at `r84-partition-readability@6e7bbd63`; see
  [thesis-alignment-2026-12.md](thesis-alignment-2026-12.md) §1–2 and §8–9. No archive result is active evidence.

Checks for this repository:

```bash
bash hack/verify-links.sh
bash hack/verify-evidence-repro.sh
go test ./test/provenance
```

The claim matrix and this page are reading aids; the linked code, tests, and evidence pages are the authority.
