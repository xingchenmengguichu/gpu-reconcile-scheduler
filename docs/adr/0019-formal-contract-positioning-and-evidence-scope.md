# 0019: Formal-contract positioning, verified related work, and offline evidence scope

- Status: Accepted
- Date: 2026-12-21

## Context

An external review of the repository's academic positioning found the work to
be a useful mechanism-integration reference implementation rather than a
ready paper. The two main weaknesses were the missing prior-art framing (DRA
allocation non-reinterpretation, quota-accounting gaps, duration-aware GPU
accounting, and queue admission control) and the absence of systematic gap,
recovery-comparison, and parameter-sensitivity evidence. The repository's own
assessment and the 2026-12-19/21 local closure waves agree that no real-GPU,
real-cluster, HA, or same-workload upstream evidence exists.

The owner selected the formal/contract route, with claim rewriting plus local
offline experiments and ablations; real GPU/cluster access remains untouched.
The named "Ghost Occupancy" prompt could not be located through OpenAlex,
arXiv, Crossref, or DBLP; No Capacity Resurrection (arXiv:2612.26410v1, plus
SSRN DOI:10.2139/ssrn.7448003) was verified with an open PDF, while
Duration-Aware GPU-Time Accounting and AdmiRL were verified through closed
IEEE metadata/abstracts. No unverified number is cited.

## Decision

1. Reframe the contribution as: (a) a binding-time declared/measured
   consistency contract with explicit freshness/non-fallback semantics, closed
   with (b) an immutable allocation and terminal-occupancy lease contract,
   reservation windows, and recovery in (c) one reproducible reference
   implementation. Related work already recognizes adjacent accounting-gap and
   allocation-reinterpretation problems; the repository does not claim first
   identification or a new scheduling algorithm.
2. Add `docs/architecture/formal-contract.md` as the formal system model and
   contract (C1–C5) with proof sketches, assumptions, failure modes, and code
   mapping; keep `math-model.md` synchronized (declared timestamp/freshness and
   scoring-symbol collision).
3. Add deterministic local evidence: a bounded executable contract model with
   constructed negative-control mutants, a 5/10/20% gap sweep, a modeled
   pre-bind vs post-hoc recovery comparison, gate/staleness/weight sensitivity,
   and reservation backfill/hold ablations. New experiments are pre-registered,
   pinned, and keep negative results; existing frozen artifacts are untouched.
4. Record verified related work in `docs/comparisons/related-work.md`; local
   PDFs/metadata stay outside the repository. Unresolved citations are marked
   unresolved rather than cited.
5. Mirror the repositioning in `paper/main.tex`, READMEs, design review,
   assessment, and traceability without changing assessment scores or
   owner-gated statuses.

## Alternatives

- Keeping a novelty-first "first to identify the gap" claim was rejected: it
  is contradicted by adjacent published work and would fail review.
- Claiming a formal theorem or machine-checked proof was rejected: the
  repository has proof sketches, bounded executable checks, and property tests,
  not a machine-checked proof.
- Pursuing the real-cluster systems-paper route first was deferred because the
  required kind/kube-scheduler pipeline comparison, real GPU/MIG, and
  same-workload upstream runs are owner-gated and not available locally.
- Citing the Ghost Occupancy numbers from the prompt without a source was
  rejected under the evidence discipline.

## Consequences

- Contribution, related-work, and limitation wording in live docs must state
  the narrow contract increment and name adjacent work; paper claims are
  bounded to local synthetic/loopback evidence and explicit proof sketches.
- G-106 remains `in-progress`; G-04–G-07, G-16, G-26, and G-30 remain
  owner-gated/blocked; no assessment score increases.
- Submission readiness still requires at least a real kube-scheduler/kind
  pipeline comparison and, for stronger venue claims, approved real GPU and
  same-workload upstream evidence; this ADR does not change those gates.
