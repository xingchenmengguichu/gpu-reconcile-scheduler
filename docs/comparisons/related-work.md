# Related work and contract comparison

> Status: verified-notes page; last updated: 2027-01-02 (academic citations
> verified 2026-12-21; systems/RBAC/alerting source refresh added 2027-01-02).
>
> Scope: nearest academic work that defines or addresses capacity-accounting
> gaps, allocation durability, GPU time accounting, or admission control. This
> page records what was actually retrieved and verified; it does not claim that
> this project identified the problem first or that any upstream system lacks
> internal checks.

## Source verification record

Searches were run on 2026-12-21 through OpenAlex, arXiv, Crossref, and DBLP.
Publicly available PDFs/metadata were saved in the local document library
outside this repository; no publisher PDFs are committed. Verification status:

| Short key | Verified citation | Access / evidence status |
|---|---|---|
| No Capacity Resurrection | Tsai, Hsiu-Chi. "No Capacity Resurrection: Stateful Testing and Durable Allocation Semantics for Kubernetes Dynamic Resource Allocation." arXiv:2612.26410v1, submitted 2026-08-04, 18 pages, preliminary technical report. A metadata record with the earlier title "No Capacity Resurrection: Committed-effect Continuity for Kubernetes Dynamic Resource Allocation" is at DOI:10.2139/ssrn.7448003. | Open PDF retrieved from arXiv (`2612.26410v1`, SHA-256 `36a8a4d0…`); abstract, definitions, and campaign counts verified from the PDF. |
| Duration-Aware GPU-Time Accounting | Hoang, Thanh Loi; Le, Huan; Bui, Duong Kham; 김영한. "Duration-Aware GPU-Time Accounting for Fractional GPU Middleware in Heterogeneous Cloud-Native Environments." IEEE ICTC 2026. DOI:10.1109/ictc71249.2026.11797425. | Metadata and abstract verified through OpenAlex (closed access; no open PDF). |
| AdmiRL | Mohanta, Abhigyan; Parida, Saswat Sankalp; Dash, Smruti Sikha; Parida, Rakesh Kumar; Sahu, Barnali. "AdmiRL: Learning-Augmented Admission Control for Gang and Elastic GPU Workloads in Kueue." 2026. DOI:10.1109/ic-sit69723.2026.11735810. | Metadata and abstract verified through OpenAlex (closed access; no open PDF). |
| Ghost Occupancy | Not located with a verifiable citation. OpenAlex title/abstract/fulltext, arXiv API, Crossref, and DBLP queries for "Ghost Occupancy", "ghost occupancy quota accounting", and "quota-accounting gap" returned no matching work on 2026-12-21. | **Unresolved.** The prompt's reported numbers (10.93% single-snapshot error, 0.00% after multi-signal recovery) are not cited as verified here. Provide a DOI/PDF/link if this work should be part of the formal comparison. |
| Adjacent — Ineffective Occupancy | Zhang, Tao; Liao, Bin. "Ineffective Occupancy in Heterogeneous GPU Clusters: Prediction, Contribution Analysis, and Readiness-Aware Scheduling." arXiv:2610.25066v1, submitted 2026-10-18. | Open PDF retrieved; abstract verified. |
| Adjacent — Queue admission | Kunkerkar, Sohan. "Queue-Theoretic Admission Control for Multi-Tenant GPU Clusters." arXiv:2607.28223v1, submitted 2026-07-30. | Open PDF retrieved; abstract verified. |

### Systems and operator source refresh (2027-01-02)

The academic source verification above is unchanged. On 2027-01-02 the
upstream release snapshot was rechecked (Kubernetes `v1.38.0`, Kueue
`v0.21.2`, Gateway API Inference Extension `v1.6.2`, llm-d `v1.1.0`, Dynamo
`v1.8.0`, HAMi `v2.11.1`, Volcano `v1.16.1`; tag commits and dates matched),
and official documentation for Kubernetes DRA, RBAC good practices, audit,
Alertmanager configuration, and the Feishu custom bot/message card was
reviewed. The Feishu guide documents interactive cards, a 20 KB body limit,
per-bot limits of 100 requests/minute and 5/second, and optional HMAC
signature/keyword/IP security; this repository keeps smaller bounds, implements
no Feishu signature validation, and keeps live delivery owner-gated. Sources
and adopt/build boundaries are recorded in
[upstream.md](upstream.md#operator-rbac-and-alerting-design-notes-2027-01-02).
This refresh adds no academic novelty or performance claim.

## What each nearest work actually establishes

- **No Capacity Resurrection (allocation non-reinterpretation).** In Kubernetes
  DRA, mutable inventory and committed allocations are separate. The paper
  defines *allocation non-reinterpretation* (an inventory update alone must not
  change the committed effect of an allocation) and *information-loss
  monotonicity*, and presents a stateful tester with an allocation-time ledger.
  In its adversarial 1,000-trace campaign the baseline reaches a counter
  over-commit in 999 traces; decision-preserving replay gives like-for-like
  evidence for 876, while 123 diverge before comparison. A footprint prototype
  prevents the tested counter violations by reading committed charges from
  allocation-time state rather than mutable inventory; the paper explicitly
  does not claim production DRA readiness, deployment prevalence, or a
  request-level availability estimate.
- **Duration-Aware GPU-Time Accounting.** For fractional GPU middleware, the
  paper replaces structural pre-launch cost estimates with a shared per-container
  GPU-time budget: predict kernel duration before launch, charge the estimate,
  measure selected launches asynchronously with CUDA events, reconcile errors,
  and adaptively sample to bound overhead. Evaluated on fixed-shape kernels with
  heterogeneous durations, it reports service more responsive to configured
  shares and low runtime overhead, with residual duration-dependent deviation
  under highly asymmetric durations.
- **AdmiRL.** In Kueue, FIFO queue ordering can leave an older blocked gang at
  the head of a ClusterQueue while younger sibling workloads borrow a scarce
  ResourceFlavor; elastic GPU jobs also face multiple feasible flavor choices.
  AdmiRL adds a protected-gang front-of-queue mechanism and a learning-augmented
  advisor for flavor choice. In its KWOK deployment it reports reduced
  head-of-line gang blocking (96.1%), average gang completion time (94.5%), and
  elastic/gang waits (35.4%/37.2%) against FIFO baselines with comparable
  throughput.
- **Adjacent works.** Ineffective Occupancy analyzes an Alibaba trace (52.70% of
  execution records never became ready) and predicts admission readiness from
  nine admission-time attributes (ROC-AUC 0.8187; ineffective-occupancy ratio
  43.64% → 27.15%). Queue-Theoretic Admission Control formalizes multi-tenant
  GPU admission as a queueing network, proves a quotable/unfeasible partition,
  gives O(1/(1−ρ)) wait scaling under stochastic domination, and proves optimal
  admission ordering NP-hard under multi-dimensional demands.

## Contract and timing comparison

| Work | Problem framed | When it acts | Formal object / guarantee | Evidence class | Relationship to this repository |
|---|---|---|---|---|---|
| No Capacity Resurrection | DRA allocator derives committed allocation effects from mutable inventory, so inventory changes can revive capacity | Allocator path / committed-allocation state | Allocation non-reinterpretation, information-loss monotonicity, per-resource conservation; adversarial stateful tester and footprint prototype | Adversarial 1,000-trace campaign + decision-preserving replay; preliminary report | Same underlying theme (accounting must be authoritative), different layer: we make the declared/measured consistency check a pre-bind admission condition and pair it with an immutable lease/claim/Pod identity contract. Our `pkg/dra` / admission contracts and tests are a reference implementation, not a replacement for their formal model or DRACheck. |
| Duration-Aware GPU-Time Accounting | Fractional GPU middleware over/under-charges short/long kernels when cost is estimated from launch shape | Per-kernel launch, before execution and on completion | Shared GPU-time budget, predicted duration charge, async CUDA-event measurement and reconciliation | Fixed-shape kernel evaluation, overhead measurement | Shows why our count/occupancy-based fairness ledger is not duration-aware. We do not claim duration-based service accounting or compete with this mechanism; our contract scope is admission-time capacity consistency and terminal occupancy. |
| AdmiRL | Kueue gang admission order, head-of-line blocking, elastic flavor choice | Queue admission ordering / flavor choice | Protected-gang frontier and learning-augmented ranking; evaluated policy | KWOK deployment with FIFO baselines | Orthogonal policy layer. Our contract does not replace quota/queue order; it composes at the device bind boundary. Neither side's local numbers are comparable. |
| Ghost Occupancy (unresolved citation) | Reported quota-accounting gap for workloads outside quota-aware accounting | Reported post-hoc / multi-signal recovery | Unverified | Not retrieved | Do not cite or compare numerically until a verified source is supplied. |
| This repository (formal/contract scope) | Declared capacity can diverge from measured capacity, and an occupancy without an immutable identity/terminal state can be double-counted or resurrected | **Pre-bind** admission gate plus immutable lease/claim/Pod contract, reservation windows, and recovery; allocator/admission commits stay authoritative | `formal-contract.md`: binding-time safety (C1), allocation non-reinterpretation (C2), terminal occupancy/conservation (C3), conditional liveness (C4), window semantics (C5); proof sketches + bounded executable model, not machine-checked proofs | Deterministic local experiments, unit/property tests, synthetic-kind protocol runs | Contribution is the **conjunction and engineering closure** of the binding-time gate with the allocation/lease terminal contract in one reference implementation; problem identification is shared with nearest work. |

## What this changes in our claims

- We no longer present "identified declared-vs-measured gap" or "pre-bind
  reconciliation" as an unprecedented problem. Related work already defines
  adjacent accounting-gap and allocation-reinterpretation problems.
- The defensible increment to validate is narrower: formalizing and testing a
  binding-time declared/measured consistency contract that is closed with an
  immutable allocation/lease terminal contract, reservation windows, and a
  reproducible reference implementation.
- Claims about duration-aware fairness, queue-ordering optimality, or upstream
  performance remain out of scope. `ledger-wiring` remains an active negative
  result for weighted ledger ordering versus FIFO on its registered metric.

## References checked

1. Hsiu-Chi Tsai, *No Capacity Resurrection: Stateful Testing and Durable
   Allocation Semantics for Kubernetes Dynamic Resource Allocation*,
   arXiv:2612.26410v1, 2026. <https://arxiv.org/abs/2612.26410>
2. Hsiu-Chi Tsai, *No Capacity Resurrection: Committed-effect Continuity for
   Kubernetes Dynamic Resource Allocation*, DOI:10.2139/ssrn.7448003.
3. Thanh Loi Hoang, Huan Le, Duong Kham Bui, 김영한, *Duration-Aware GPU-Time
   Accounting for Fractional GPU Middleware in Heterogeneous Cloud-Native
   Environments*, IEEE ICTC 2026, DOI:10.1109/ictc71249.2026.11797425.
4. Abhigyan Mohanta, Saswat Sankalp Parida, Smruti Sikha Dash, Rakesh Kumar
   Parida, Barnali Sahu, *AdmiRL: Learning-Augmented Admission Control for Gang
   and Elastic GPU Workloads in Kueue*, 2026,
   DOI:10.1109/ic-sit69723.2026.11735810.
5. Tao Zhang and Bin Liao, *Ineffective Occupancy in Heterogeneous GPU Clusters:
   Prediction, Contribution Analysis, and Readiness-Aware Scheduling*,
   arXiv:2610.25066v1, 2026. <https://arxiv.org/abs/2610.25066>
6. Sohan Kunkerkar, *Queue-Theoretic Admission Control for Multi-Tenant GPU
   Clusters*, arXiv:2607.28223v1, 2026. <https://arxiv.org/abs/2607.28223>
