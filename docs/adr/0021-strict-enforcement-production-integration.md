# 0021 — Strict-enforcement production integration, durable policy, measured slice accounting, and deployment/provenance closure

- Status: Accepted
- Date: 2026-12-21

## Context

[ADR 0020](0020-contract-enforcement-refinements-and-model-v2.md) introduced
opt-in enforcement mechanisms and bounded models without changing legacy
defaults. Follow-up audits found that several strict mechanisms could still be
bypassed or were not wired into production callers: the admission reclaim loop
did not apply terminal-evidence policy to the store, strict evidence policy was
process-local across restart, DRA driver and lease-controller completions did
not carry evidence, two-phase release accepted evidence-free terminal leases,
evidence could precede lease start, activation did not reject elapsed windows,
the extender's admin path could disable strict freshness, the plugin direct/local
path did not revalidate activation, preemption fast paths missed declared
freshness, and measured slice occupancy had no opt-in measurement field. The
evidence and deployment surface also had provenance gaps, stale documentation
claims, missing CI reproduction/real-etcd coverage, and no optional Helm
components for the placement and lease controllers.

## Decision

1. **Durable, fail-closed strict policy.** Persist
   `RequireTerminalEvidence` in the lease journal (omitted for legacy journals),
   restore it on open/reopen, and make strict activation explicit before the
   admission maintenance loop. Evidence timestamps must be nonzero, at or after
   lease activation/start, and no later than the transition/terminal lifetime.
   Backend `ErrOutcomeUnknown` is reconciled/retried through reload instead of
   silently rolling back a possibly committed local state.
2. **Activation-window and two-phase terminal integrity.** Add opt-in
   `TransitionOptions.EnforceActivationWindow` and `ErrAfterWindow`; reject
   activation at or after scheduled/hard end when enabled in admission and
   plugin local/direct modes. Two-phase eviction requires persisted complete
   evidence for already-terminal victims, revalidates victims under the executor
   transaction immediately before submission, and ships an atomic file-backed
   snapshot store for caller-owned restart persistence. Preemption planning
   checks declared freshness on the fast path and rejects negative declared ages.
3. **Measured slice accounting as an opt-in channel.** Add optional
   `MeasuredUsedSlices`/`MeasuredSliceKnown` card fields through model,
   telemetry, protocol, extender, and config, plus
   `reconcile.Gate.RequireSliceAccounting`. When enabled, unknown, negative,
   out-of-range, or hidden-over-capacity slice accounting fails closed with
   dedicated reasons; the legacy default ignores the fields and preserves output
   parity.
4. **Caller integration and surface hardening.** DRA driver unprepare and
   lease-controller/leaseagent can supply structured evidence in strict mode;
   device-bound leases cannot fabricate device release without an explicit
   observer. Reservation controller handles strict activation rejections as a
   preserved pending/replan path and refuses `-strict-hard-end` without a runtime.
   `serve-etcd` parses and wires the same strict flags as `serve` (the non-etcd
   binary). Extender strict freshness cannot be disabled via admin or persisted
   runtime state. Helm/Kustomize values/fixtures propagate the new opt-in flags,
   including etcd mode, and optionally render the lease and placement controllers
   with security contexts and RBAC; new controller images have pinned base
   image references.
5. **Evidence/provenance/CI closure.** New deterministic experiments cover
   mature lease identity/restore/conflict/evidence behavior, C4 bounded queue
   progress, C5 strict-hard-end isolation, C1 slice accounting, and bounded
   strict-refinement model v3. Every refinement-wave CSV must have a clean
   `artifactmeta/v1` sidecar; a repro script regenerates frozen artifacts byte
   for byte without writing the repository. CI runs the repro script and a
   pinned local-etcd integration job, with missing workflow path filters filled.
6. **Documentation and limits.** Formal contract, math model, traceability,
   assessment, gap register, roadmap, READMEs, evidence rules, and paper are
   synchronized; legacy/opt-in boundaries, negative results, and owner-gated
   gaps are stated explicitly. No claim of machine-checked proofs, real
   clusters/GPUs/MIG, upstream comparison, registry publication, durable log
   storage, full RBAC/tamper-evident audit, or security certification is made.

## Alternatives considered

- **Make strict enforcement default-on.** Rejected: it would break frozen legacy
  behavior, old journals, and existing evidence without an owner-approved
  migration. Sticky policy protects journals once strict mode is enabled.
- **Invent a measured slice source in core.** Rejected: no real telemetry source
  is available in the local environment; the opt-in field/check makes the
  boundary explicit and testable while real provider wiring stays owner-gated.
- **Claim real-cluster/GPU validation from synthetic tests.** Rejected: only
  local deterministic, loopback, and synthetic evidence is recorded; owner-gated
  gaps remain open.

## Consequences

- Default paths remain backward compatible; every new behavior is opt-in and
  covered by parity/negative-control tests.
- Strict deployments must propagate the same flags/evidence callers; missing
  evidence fails closed and may hold capacity rather than releasing it.
- Existing frozen experiment CSVs/hashes are unchanged; new evidence is
  generated from a clean commit with explicit provenance.
- G-04/05/06/07/16/30 and owner-cluster G-26/G-106 portions remain blocked or
  in-progress; G-101/G-105 local limitations remain tracked; G-106 stays
  `in-progress`.
