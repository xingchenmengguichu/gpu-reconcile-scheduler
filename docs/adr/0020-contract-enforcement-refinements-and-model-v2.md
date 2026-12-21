# 0020: Opt-in enforcement refinements — terminal evidence, binding-time validity, hold-safe planning, and contract model v2

- Status: Accepted
- Date: 2026-12-21

## Context

A contract-to-code audit after ADR 0019 found that several formal claims were
stronger than the legacy default paths:

- Raw `Store.Complete`/`Abort`, admission `/complete` `/abort`, and the legacy
  `Executor`/`Tx` preemption path could release active occupancy without
  Pod-gone and device-release/unprepare evidence; `EvictionLifecycle` was only a
  pure state machine not connected to execution.
- "Binding-time" safety was checked at decision/hold time only; activation did
  not revalidate freshness/gate/feasibility. `MaxAgeMillis=0` or missing clocks
  silently disabled freshness at entrypoints other than the kube-scheduler
  plugin, and `DeclaredMaxAgeMillis`/`DeclaredSampledAtMillis` were not wired
  through config/protocol. There is no measured slice channel; hidden slice
  occupancy is outside the default gate.
- `PlanWindows` did not validate a booking's own pre-start hold interval
  `[hold_start,start)` against earlier execution windows/commitments. Active
  `hard_end_millis` was projected as free by the planner without an enforced
  terminal/prepare lifecycle boundary.
- The first bounded contract model was a hand-coded abstraction without clock
  aging, hard ends, holds, restore/adopt/replay, exact-device/generation
  identity, bounded progress, or channel error/trust structure.

The owner selected dual-track work (design enforcement + experiments, and
formal/model refinement) with opt-in production changes preserving all frozen
baselines and legacy defaults.

## Decision

1. **Opt-in terminal evidence and two-phase eviction.** `pkg/lease` defines
   `TerminalEvidence{PodGone, DeviceReleased, ObservedAtMillis}` with
   validation, optional persisted evidence, and default-off enforcement
   (`TransitionOptions.RequireEvidence`, `RequireTerminalEvidence` options and
   `*WithEvidence` methods). `pkg/execute` and `pkg/preempt.TwoPhaseEviction`
   provide an opt-in release/rebind path that keeps victim capacity committed
   until both facts are observed; rollback never resurrects a remotely evicted
   victim and snapshot restore fails closed. Admission HTTP/client expose the
   evidence payload and opt-in `RequireTerminalEvidence`; legacy complete/abort/
   evict/preemption behavior remains the compatibility path and is not claimed
   to satisfy C3 without the opt-in.
2. **Binding-time validity and fail-closed configuration.** Admission gains
   opt-in `RequireFreshActivation` revalidation against the trusted card source
   at activation time, plus strict `RequireFreshness`/`AllowNoMaxAge` semantics
   and negative `DeclaredMaxAgeMillis` validation across admission/extender/
   config/CLI/plugin/Helm. `DeclaredSampledAtMillis` is carried through
   `api/protocol.Card` and card mappings. C1 is narrowed to measured-memory
   safety plus declared-slice feasibility under A3; hidden slice occupancy is an
   explicit tested fail-open boundary, not a fabricated measurement channel.
3. **Hold-safe planning and strict hard-end.** Add default-off
   `placement.WindowOptions.RespectHoldIntervals` and
   `reservation.Options.RespectHoldIntervals`, plus reservation-controller
   `-hold-safe-planning`; validate the full hold+execution interval. Add
   default-off `StrictHardEnd` planning projection and controller
   `-strict-hard-end` (activation after window rejected; active hard-end stops
   the Pod and waits for terminal/unprepare evidence). The legacy default path
   is unchanged and its known hold-interval/hard-end limits remain documented.
4. **Bounded contract model v2.** Add `experiments/contract-model-v2` with
   separate bounded safety models (gate aging/declared/error, hold/hard-end,
   evidence, restore/replay, exact device/generation/ownership) and a bounded
   progress/timeout model, plus a constructed mutant per property and
   production conformance tests. This is a bounded executable model, not a
   machine-checked proof.
5. **Experiments and claim hygiene.** Add pre-registered offline experiments
   for hold-safe planning, lifecycle evidence, binding freshness, telemetry/
   queue policy, deadline/queue policy, duration-aware fairness, and integrated
   stress. Keep all negative/cost results. Update `formal-contract.md`,
   `math-model.md`, and paper/assessment wording to match these boundaries and
   remove stale metrics/prompt-origin wording; new provenance sidecars are
   generated from a clean code commit.

## Alternatives

- Making strict evidence/freshness/hold behavior the default was rejected:
  it would break legacy callers and frozen baselines without evidence that the
  operational cost is acceptable. Opt-in modes let new experiments compare.
- Inventing a measured slice source or adding unverified related-work citations
  was rejected; the hidden-slice and Ghost-Occupancy unresolved boundaries are
  documented as limitations instead.
- Claiming a machine-checked proof or real-cluster effect was rejected; the
  model remains bounded and synthetic, and owner-gated gates stay open.

## Consequences

- C1/C2/C3/C5 wording is explicitly split between legacy compatibility paths
  and opt-in strict paths; C2 is scoped to a single lease authority plus static
  disjoint ownership, and C4 is backed only by a bounded progress model.
- Strict terminal evidence requires callers (admission clients/driver flow) to
  supply both Pod-gone and device-release evidence; the DRA driver/legacy
  caller migration and real kubelet/DRA validation remain follow-up work.
- Frozen legacy experiments and default behavior remain unchanged; new
  opt-in experiments and clean sidecars provide comparable evidence, including
  negative results. G-106 remains `in-progress`; no assessment score,
  real-GPU/MIG, HA, external SMTP, registry, or security-certification claim.
