# 0024 — Contract closure v5, full-chain evidence, and strict-evidence guards

- Status: Accepted
- Date: 2026-12-22

## Context

ADR 0023 closed the audit gaps found in the concrete contract and added bounded
model v4 plus refinement v1. A follow-up closure audit found remaining
counterexample and configuration risks:

- the reservation controller's pre-activation reset could delete a claim while
  its Pod was still deleting, and `DeleteClaim` could delete an already
  allocated claim instead of leaving device release to kubelet unprepare;
- `lease-controller -require-terminal-evidence` could be enabled without an
  explicit statement of which device-release evidence is observable, leaving
  device-bound leases silently blocked with no operator-visible scope;
- Helm could render `admission.requireTerminalEvidence=true` together with an
  enabled `leaseController` whose own strict-evidence mode was disabled, and
  did not reject unsupported `deviceReleaseObserver` values;
- the admission handler comment still said measured-slice telemetry did not
  exist;
- the frozen bounded models and concrete refinement matrix did not cover
  activation interleaving, two-phase preemption crash durability, uncertain
  commit retry, hold-interval planning, or the added placement/preemption/DRA/
  slice/evidence concrete paths;
- there was no single local matrix that exercised planning, admission HTTP,
  file-journal reopen, DRA generation replacement, and two-phase eviction
  together.

Frozen v2/v3/v4 model artifacts and frozen refinement v1 remain historical
evidence and must not be rewritten.

## Decision

1. **P0-1 — pre-activation reset waits for Pod deletion.** In
   `plugins/kube-scheduler/cmd/reservation-controller/lifecycle.go`,
   `resetPreActivationHold` stops a bound Pod, re-observes it, and returns
   without deleting the claim, unreserving the pending lease, or resetting the
   booking while the Pod still exists. A UID mismatch fails closed. Kubelet
   unprepare still owns any device allocation attached to that Pod.
2. **P0-2 — allocated claims are not deleted.** `ClaimRuntime.DeleteClaim`
   rejects a claim whose `Status.Allocation` is present and requires Pod
   removal and device unprepare first. The pending hold, claim, and booking are
   kept intact until the claim is unallocated.
3. **P1-1 — strict terminal-evidence scope is explicit.** `lease-controller`
   requires `-device-release-observer=pod-only` whenever
   `-require-terminal-evidence` is set and rejects unsupported observer values.
   Device-bound leases remain owned by DRA driver unprepare and are never
   completed by this controller. Helm passes `deviceReleaseObserver` (default
   `pod-only`) only in strict mode, rejects any value other than `pod-only`,
   and rejects `admission.requireTerminalEvidence=true` with an enabled
   `leaseController` whose `requireTerminalEvidence` is false. The admission
   handler comments now describe the opt-in measured-slice channel accurately.
4. **Bounded model v5.** Add `experiments/contract-model-v5` with four
   dependency-free finite-state models and 14 rows: 4 contract arms with zero
   violations and 10 negative-control arms detected (nine constructed mutants
   plus one legacy hold-interval control). Models cover
   `activation_interleaving`, `preempt_two_phase_crash`,
   `commit_uncertain_retry`, and `hold_interval_planning`, with fail-closed
   search caps. They are bounded synthetic abstractions, not production model
   checking.
5. **Concrete refinement v2.** Add `experiments/contract-refinement-v2` with 10
   fixed exported-API traces: 6 contract rows matching their abstract labels and
   4 legacy negative controls detected. It covers strict hard end, hold-safe
   planning, two-phase eviction ordering, DRA stale-generation blocking and
   release, measured-slice fail-closed accounting, and strict terminal-evidence
   completion. Frozen v1 traces remain unchanged.
6. **Local closure matrix.** Add `experiments/contract-closure-matrix` covering
   four scenarios × three seeds = 66 stage rows across placement planning,
   loopback admission HTTP, file-journal reopen, strict hard end, stale
   activation rejection/replan, DRA generation replacement, and two-phase
   eviction evidence. Every row must match expected and observed before a CSV is
   written; all 66 rows pass locally.
7. **Documentation and traceability.** Add the stable
   [contribution and closure](../architecture/contribution-and-closure.md) page
   and synchronize [proof-obligations.md](../architecture/proof-obligations.md),
   [formal-contract.md](../architecture/formal-contract.md),
   [math-model.md](../architecture/math-model.md),
   [end-to-end-flow.md](../architecture/end-to-end-flow.md),
   [assessment-2026-12.md](../architecture/assessment-2026-12.md),
   [requirements-traceability.md](../architecture/requirements-traceability.md),
   [negative-results.md](../architecture/negative-results.md), the
   [gap register](../operations/gap-register.md), and the
   [completion roadmap](../operations/completion-roadmap.md). New artifacts
   carry byte-identical repeats and clean `artifactmeta/v1` sidecars; frozen
   v1/v2/v3/v4/v1-refinement bytes, hashes, and sidecars are unchanged.

## Alternatives considered

- **Delete claims immediately during pre-activation cleanup.** Rejected: an
  allocated claim may still be attached to a deleting Pod, and deleting it
  while kubelet unprepare is pending can lose the release observation.
- **Default the lease-controller observer to `pod-only` without an explicit
  flag.** Rejected: strict terminal evidence depends on caller truthfulness, so
  the operator must state the observable scope explicitly and the Helm
  combination must fail fast.
- **Fold new models into frozen v2/v3/v4 files.** Rejected: that would rewrite
  frozen artifacts and break reproducibility; v5 is additive historical
  evidence.
- **Add a TLA+/Alloy/Coq toolchain now.** Rejected for the same tooling and CI
  boundary reason as ADR 0023; bounded Go models plus fixed traces and the
  closure matrix remain bounded local checks.

## Consequences

- Pre-activation cleanup no longer releases a hold while its Pod or allocated
  claim is still active; operators may see a hold remain pending longer while
  kubelet unprepare completes.
- Strict terminal-evidence deployments fail fast on missing or unsupported
  observer configuration instead of silently completing device-bound leases.
- Strict-evidence behavior remains opt-in; legacy defaults and the legacy raw
  completion/abort escape hatch are unchanged.
- All new evidence is deterministic, local, and synthetic. There is no
  machine-checked proof, no real-cluster/kubelet/kube-scheduler result, no real
  GPU/MIG/NVIDIA DRA/CDI validation, no owner-cluster etcd HA validation, and no
  security-certification claim.
- G-26 and G-106 remain `in-progress`; G-100, G-101, and G-105 remain `open`;
  G-04/G-05/G-06/G-07/G-16/G-30 remain `blocked (owner)`; no assessment score
  changes.
