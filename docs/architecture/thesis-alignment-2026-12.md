# Thesis alignment: task book, proposal, and the active repository

> Status: audit record ｜ last updated: 2026-12-15.
>
> Scope: `gpu-reconcile-scheduler` (active) and the archived research repository
> `gpu-sched-helper` at `r84-partition-readability@6e7bbd63`. This page is the
> provenance map for the thesis materials. The owner approved and applied the
> minimal local-only edits recorded in §5.1 on 2026-12-15; task-book, opening-
> report, and thesis files remain outside this repository and are not committed.

## 1. Why this page exists

The task book and opening report describe the archived simulator's full research
program: GPU virtual directory, three generations of pre-bind reconciliation,
four-dimensional scoring, multi-leg splitting, gang placement, preemption,
governance, cross-channel trust checks, 146 scenario classes, and 20 repeats.
The active repository is a clean-room implementation of a smaller kernel. Both
are real work, but a claim from one is not evidence for the other.

The active assessment already says that archived numbers are not evidence for
this repository. This page extends that rule to the thesis materials and maps
each public claim to its actual source.

## 2. Evidence provenance policy

1. **Active claims** cite only code, tests, evidence pages, and commands in
   `gpu-reconcile-scheduler`.
2. **Archived claims** cite `gpu-sched-helper` with the pinned commit
   `6e7bbd63` on `r84-partition-readability` and the result document path.
   The archive's `main` is older; do not cite it.
3. A number is not moved between the two repositories. The real-gap offset is
   `1088 + H` in the historical archive and `1089 + H` in the fresh active
   remeasurement; they stay separate.
4. An archived result may motivate a migration, but a migrated mechanism gets a
   new implementation, new tests, and new evidence before it is claimed as
   active.
5. The active `paper/main.tex` is the English mechanism paper for this
   repository. The Chinese thesis is a separate document; its chapters must
   state which repository backs each chapter.

## 3. Claim matrix

Status values: `implemented` (active code and evidence exist), `partial`
(active subset only), `absent` (not in the active repository), `archive-only`
(the archive backs it and the active repository does not).

| Claim in the task book, proposal, or thesis | Archive evidence | Active artifact | Active status | Action |
|---|---|---|---|---|
| Declared and measured views recorded per card | `simulator/directory.go`; `docs/design/gpu-virtual-directory.md` | `pkg/directory`, `pkg/model` (`DeclaredFreeMiB`, `MeasuredFreeMiB`, `MeasuredAtMillis`) | `partial`: card-level dual view, no GVD row/lease-level measured view | Describe as a card-level dual view; do not call the active core a full GVD |
| Pre-bind gate rejects when measured free minus margin is below the request | `simulator/reconcile_gate.go`; archive reconcile-gate results | `pkg/reconcile` plus `pkg/feasibility` | `implemented` | Keep; state that the gate reads measured memory and the feasibility check reads declared memory |
| Three-generation gate: fixed threshold, sequential CUSUM, per-card baseline | `simulator/reconcile_gate.go`; `docs/design/idle-detection.md`; archive reconcile-gate results | `pkg/reconcile/cusum.go` (`Sequential` hysteresis and baseline modes), tests; fixed gate remains the default | `partial`: opt-in sequential gate with warmup/baseline; not wired into the default service or compared in the active matrix | Keep the fixed gate as default; claim only the opt-in library and its unit boundaries |
| Cross-channel telemetry trust check | `simulator/telemetry_trust.go`; archive trust results | `pkg/trust` opt-in consistency check; `evidence/trust-check.md`; tests | `partial`: opt-in library, not in the default gate or extender; collusion and in-tolerance false reports are not detected | Claim only the opt-in checks and their negative limits; do not claim general forgery defense |
| Four-dimensional scoring: fragmentation, topology, interference, reconciliation | `simulator/policy_l1.go`; `docs/design/scoring-model.md` | `pkg/scoring`: interference, gap, packing | `partial` | Formalize the active three-signal score; migrate missing dimensions only with new evidence |
| Power-mean aggregation and tie-band proof | `docs/design/scoring-model.md`; thesis ch04 | linear weighted average | `absent` | Keep the archive method as an archived comparison; do not describe it as active behavior |
| Terminal lease and idle reclaim | `simulator/directory.go`; `docs/design/idle-detection.md`; archive idle-detection results | `pkg/lease`, `pkg/execute` five-state lifecycle and fixed idle window; `pkg/execute/idle.go` opt-in CUSUM + cleanup buffer | `partial`: fixed window is the default; CUSUM/cleanup buffer exists as an opt-in library with injected activity samples, no real SM source or service wiring | State the fixed-window default and the opt-in scope; do not claim production idle detection |
| Fairness ledger over served work | `simulator/usage_ledger.go`; archive tenant-ledger results | `pkg/ledger` cumulative and weighted service ledgers; `experiments/ledger-wiring` reports a negative endpoint-fairness result; no production scheduling path consumes it | `partial` | Describe as a library with a demo and a negative wiring experiment; do not claim end-to-end fair scheduling |
| Multi-leg split across cards | `simulator/splitplan.go`; archive split results | none (`Placement` is one card) | `archive-only` in the current active scope | Do not claim multi-leg support; a future migration needs its own tests, pre-registration, and evidence |
| Gang atomic placement | `simulator/gang.go`; archive gang results | `pkg/gang` planner and reservation library; no scheduler wiring | `partial` | Say planner/library, not cluster gang scheduling |
| Preemption and deadline control | `simulator/preemption.go`; archive preemption results | `pkg/preempt` planner plus `ExecuteWithHooks` transactional executor with rollback over injected eviction/bind hooks; local HTTP `policy/v1` Eviction client and `NewEvictionHook` bridge with `httptest` tests | `partial` | Say victim planning, transactional execution, and a local HTTP Eviction adapter; no kubeconfig loading, kind harness, or cluster eviction test |
| Governance: quota, queue, admission, lifecycle | `docs/design/governance.md`; archive governance results | none | `absent` | Archive-only unless a later batch migrates it |
| 146 scenario classes × 3 load levels × 20 repeats | `benchmarks/results/archive capacity-audit result` | dense 27-cell sweeps, 20-seed comparison matrix, 1k/10k scale probe, 1k trace, small demos | `archive-only` for 146 classes; active has smaller controlled sweeps | Cite the archive for the 146-class result; cite the active local matrices separately and do not merge the numbers |
| Deployable pure-Go contract library and kube-scheduler extender demo | archive `scheduler/`, `k8splugin/` | `pkg/plugin`, `pkg/extender`, kind e2e; tagged adapter implements PreFilter validation/caching and hooks with an injected CardSource | `partial`: framework hooks have tagged tests, but no real kube-scheduler cluster run or device enforcement | Say tagged adapter with CardSource; do not claim cluster-level device placement |
| Reproducible experiments and automated checks | archive `scripts/checks/`, `benchmarks/results/` | `make demo`, dense/trace experiments, `test/provenance`, guards | `implemented` for the active subset | Keep; state that the active subset is smaller |

## 4. Title assessment

The title is **《共享 GPU 集群调度系统的设计与实验》**. It is consistent
across the task book, the opening report, the Chinese thesis, and the defense
script. The owner chose to keep it.

- It is broad: "调度系统" could describe any scheduler, and "设计与实验" does
  not name the contribution.
- It is not wrong. The thesis does design a scheduling system and does run
  controlled experiments.
- The fix is in the abstract, keywords, and contribution paragraph, not the
  title. Emphasize "声明-实测对账" and "终态租约" in the first three sentences
  and add them to the keywords.
- If the school later allows a title change, a mechanism-first title would be
  more precise. Do not change it in this round.

## 5. Suggested edits to the task book and opening report

Do not edit the DOCX files without the owner's approval. These are the proposed
replacements.

| Document and current text | Suggested text | Reason |
|---|---|---|
| Opening report: "在万卡集群中，多个租户共用一台 GPU 服务器的情况很常见" | "在共享 GPU 集群中，多租户共用 GPU 卡或 GPU 服务器的情况很常见" | "万卡集群" and "一台服务器" are different scales; the active 10k-card evidence is a single-process synthetic probe, not a 10k-cluster validation |
| Task book/opening report: "三类最常见的问题" followed by five problems | "五类问题：账实不符、邻居干扰、碎片、空占、超额占用；前两类与空占是主线" | The text lists five and the thesis abstract says five; make the count explicit |
| Task book: "对账算法按固定阈值、序贯检测、基线差分三代演进，逐步降低健康卡被误拒的比例" | "固定阈值、序贯检测、基线差分分别覆盖不同盲区；旧仓证据显示不存在单一阈值全能点（σ≤5 时固定阈值更优，基线差分也有 σ=0 代价），新仓默认门为固定阈值，序贯门已作为 opt-in 库实现但未接入默认服务" | The archive evidence is non-monotone; "逐步降低" is not supported |
| Task book/opening report: "146 类典型场景逐类和现有做法对比，负载分低、中、高三档，关键结果重复 20 次" | "前期旧仓仿真档案已完成 146 类、三档负载、20 次重复的对比（archived commit `6e7bbd63`）；本阶段在新仓复现核心子集（dense 27 格、1k trace、20-seed 对比矩阵），其余结果按 archive 证据引用" | 146 classes are archive evidence, not active-repo evidence |
| Task book/opening report: "记录被人篡改或虚报时，用统计检查发现并绕开" | "新仓提供 opt-in 的跨通道一致性校验库（`pkg/trust`），覆盖时间戳、来源、内存守恒、租约与自报越界；共谋与容差内虚报不检测，默认门与 extender 尚未接入" | The active implementation is opt-in and has explicit negative limits (`evidence/trust-check.md`) |
| Task book/opening report: "和现有做法对比" | "与重实现的基线族对比（declared-first-fit、gate-first-fit、gate+scored、packing 等）；上游 HAMi/Volcano 同负载对比仅在真实 GPU 与固定版本条件满足后运行，不先写胜负" | The archive comparison is simulator baselines, not upstream binaries; no upstream run exists |
| Task book schedule: stages 3–5 start 2026-12-15 | Keep the official dates, add an internal note: "前期旧仓完成预研与仿真档案；阶段 3–5 在新仓完成重构、迁移、对比矩阵与 10k 规模；阶段 6 论文定稿" | The thesis draft and archive already exist; the original schedule reads as if work starts from zero |
| Submission checklist (task-book materials): `任务书-草稿.docx`, `开题报告-草稿-修订-v2.docx` | `任务书-钱文俊.docx`, `开题报告-钱文俊.docx` | The listed files do not exist; the actual submission copies are the new names |
| Thesis `main.tex`: 学院/专业/学号/指导教师/完成日期 placeholders | Fill from the school template before submission | The current PDF still has placeholder comments |
| Thesis front matter: no English abstract page before the TOC | Add an English abstract page if the school template requires it | The submission checklist claims one; the current source has only the Chinese abstract |
| Abstract and keywords | Add "声明-实测对账；终态租约；Kubernetes 调度扩展" to the keywords; make the first sentence state the declared-versus-measured problem | Keeps the approved title while naming the contribution |

### 5.1 Closeout application (2026-12-15)

The owner approved minimal fact-alignment edits; they were applied locally only, with pre-edit backups kept in the local archive directory (the submission documents and full thesis PDF remain untracked and excluded from this repository):

- **Task book (`任务书-钱文俊.docx`)**: header college unified to `计算机与信息工程学院`; problem framing made explicit as five classes; trust sentence describes the opt-in cross-channel consistency check and its non-detection boundary; the 146-class program is scoped to the earlier simulation archive while the current implementation's core subset is stated separately; the deliverable description names the HTTP extender and tagged framework adapter with no real-cluster/device-enforcement claim. Template structure, progress dates, 16 references, signature fields, and student fields were preserved.
- **Opening report (`开题报告-钱文俊.docx`)**: "万卡集群" wording replaced by shared-GPU-cluster wording; problem framing aligned to five classes; trust-check sentence aligned to the opt-in boundary; validation paragraph distinguishes the archive 146-class result from the current reconstructed subset and rebuilt baseline family; Kubernetes integration sentence names the HTTP extender plus tagged adapter and states real-cluster validation remains future work. Structure, dates, references, and signature/fields were preserved.
- **Chinese thesis LaTeX (`main.tex`, `ch01.tex`, `ch06.tex`, `ch07.tex`)**: added archive/active-repo provenance statements, qualified the 146-class capacity audit as archive evidence, added `终态租约` to keywords, corrected the abstract's system/adaptation status, and removed the cover subtitle line `设计、实现与可证伪实验验证` per owner request; cover placeholders and English abstract were intentionally not added in this pass per owner decision. `check_thesis.py` passed all nine checks and the full PDF was rebuilt with tectonic.
- **Later same-day alignment and final rollback**: the owner first judged the 210-page full thesis compiled PDF poorly aligned and requested the midterm report; the compiled PDFs were rebuilt from that source (53 pages, English abstract, existing cover without subtitle). The owner then judged that result still unacceptable and asked to restore the earlier concise version. Final local state: `论文-编译版.pdf` and `论文-编译版-全本.pdf` are byte-identical copies of `论文-编译版-精简版.pdf`; the 53-page aligned PDF and 210-page full PDF remain archived locally. No active repository benchmark or document was overwritten.
- **Not changed**: title, reference lists, progress dates, signature/approval fields, and personal submisson fields beyond the college-name unification.

## 6. Schedule reality map

| Official stage | Actual work in this plan |
|---|---|
| 2026-11-19—12-05 选题与预研 | Archive research corpus, pain points, scheduler comparisons |
| 12-06—12-14 开题与总体设计 | Task book and opening report submitted; active core already exists |
| 12-15—2027-01-31 事实层与评分层 | Truth audit, formal model, comparison foundation, CUSUM gate/trust opt-in migration (done 12-15); telemetry-noise, comparison-matrix and scale-10k evidence |
| 02-01—03-15 机制增强与实验矩阵 | CUSUM idle/reclaim and split/multi-leg scope decisions, framework hooks, knowledge migration from the archive |
| 03-16—04-30 评估与收尾 | Evidence pages, pinned tests, negative results, midterm |
| 05-01—06-10 论文与答辩 | Thesis/task-book suggestions applied by the owner, defense, open-source preparation |

## 7. What this page does not do

- It does not edit the DOCX task book or opening report.
- It does not merge archive scores or numbers into the active assessment.
- It does not claim that the active repository has the archive's full feature
  set, or that the archive's results were produced by the active code.

## 8. Archive knowledge migration inventory

The archive at `r84-partition-readability@6e7bbd63` contains research material
that can inform the active repository but is not active evidence. Status:

| Archive asset | Archive path | Active status | Migration rule |
|---|---|---|---|
| Pain-point and scheduler research corpus | `docs/research/10_painpoints`, `20_tech_landscape`, `30_schedulers`, `40_papers`, `50_trends_2024_2026` | archive-only; curated index added | Index is [docs/research/README.md](../research/README.md); if a note is migrated, re-check links/dates and cite the archive commit |
| Algorithm catalog | `docs/design/algorithm-catalog.md`, `mechanism-catalog.md` | indexed as active/archive status only | [docs/research/algorithm-catalog.md](../research/algorithm-catalog.md) records active vs opt-in vs archive-only, not archive numbers |
| Experiment methodology and fairness rules | `docs/research/benchmark-methodology.md`, `experiment-methodology.md`, `comparison-fairness.md` | migrated as method | Active method is `docs/architecture/experiment-methodology.md`; no archived numbers move with it |
| Formal system model and predicates | `docs/design/system-model.md` | migrated | Active model is `docs/architecture/math-model.md`; archive gaps and archived results stay archive-only |
| Reconcile gate generations | `simulator/reconcile_gate.go`; `docs/design/idle-detection.md` | partial | Fixed gate is default; opt-in `pkg/reconcile/cusum.go` covers sequential/baseline modes; archived comparisons are not active evidence |
| Idle detection CUSUM and cleanup buffer | `simulator/directory.go`; `docs/design/idle-detection.md` | partial | Opt-in `pkg/execute/idle.go` exists with injected samples; fixed window remains default; no real SM source or service wiring |
| Cross-channel trust check | `simulator/telemetry_trust.go` | partial | Opt-in `pkg/trust` exists; default gate/extender do not call it; collusion and in-tolerance false reports are not detected |
| Multi-leg split, gang exact/EDF, defrag, preemption, governance | `simulator/splitplan.go`, `gang.go`, `preemption.go`; `docs/design/governance.md` | archive-only or planner-only | No active multi-leg support; active gang/preempt are planners/libraries; governance remains archive-only |
| Upstream calibration harness | `examples/upstream-bench/` | not migrated | Active protocol is `experiments/upstream-comparison/runbook.md`; running it needs owner approval and pinned upstream versions |
| Figures and negative-result ledger | archive results and thesis figures | negative ledger migrated as index; figures not migrated | Active negative results are indexed in [negative-results.md](negative-results.md); redraw thesis figures from active evidence or label the archive source |

Active negative results are deliberately kept next to positive results; moving
an archive number into an active evidence page would violate the provenance
policy in §2.

## 9. Owner scope decision (2026-12-17)

The owner confirmed that the archive `gpu` remains frozen as a research
archive. No split/multi-leg migration and no archive research-note or figure
migration will be performed in the active repository. G-31 and G-32 are closed
as scope decisions: the active repository continues to claim no multi-leg
support and promotes no archive numbers into active evidence. If either
decision is revisited, it requires a new owner-approved migration with a
source re-check and, for split/multi-leg, a pre-registered implementation with
tests and evidence.

## 9.1 Formal-contract positioning update (2026-12-21)

The owner selected the formal/contract route and offline experiments/ablations
(ADR 0019). The active repository's contribution statement is narrowed to a
binding-time declared/measured consistency contract (freshness, margin,
fail-closed, no score override) closed with an immutable allocation and
terminal-occupancy lease contract in one reference implementation. Nearest
work with verified sources is recorded in
[docs/comparisons/related-work.md](../comparisons/related-work.md): No Capacity
Resurrection (arXiv:2612.26410), Duration-Aware GPU-Time Accounting, AdmiRL, and
adjacent queue/ineffective-occupancy papers; the "Ghost Occupancy" prompt could
not be verified and is not cited. The formal model, proof sketches, assumptions,
and bounds are in [formal-contract.md](formal-contract.md); proof sketches are
not machine-checked and no real-cluster/GPU/upstream win is claimed. The
suggestions in §5 to name "声明-实测对账" and "终态租约" remain aligned; no
external DOCX or thesis title is changed here, and no assessment score changes.

Current completeness and interrogation: [thesis-completeness-and-interrogation-2026-12.md](thesis-completeness-and-interrogation-2026-12.md).

## 10. Reproduce

```bash
go test ./test/provenance -run TestStatusClaimsAreConsistent -v
bash hack/verify-links.sh
```

The claim matrix is a reading aid, not a measurement. The linked code, tests,
and evidence pages are the authority.
