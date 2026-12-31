# Frozen historical contract extensions

> Status: frozen historical record. This page preserves material moved out of
> [formal-contract.md](formal-contract.md) before the active scope cut. It is
> not current contract, not active evidence, and not validated by required CI.
> Active properties are C1–C3 in [formal-contract.md](formal-contract.md).

## C4 conditional liveness and progress

Under honest fresh telemetry and sustained capacity, a planned reservation is
expected to activate or be rejected within a bounded timeout; this depends on
the reservation controller and is not an active claim. Historical evidence:
[controller-progress](../../evidence/controller-progress.md),
[controller-loop](../../evidence/controller-loop.md).

## C5 reservation and time-window semantics

Half-open reservation windows, hold intervals, backfill, and strict hard-end
projection are planner behavior recorded in
[reservation-ablation](../../evidence/reservation-ablation.md),
[hold-safe](../../evidence/hold-safe.md),
[strict-hard-end](../../evidence/strict-hard-end.md), and
[slice-accounting-e2e](../../evidence/slice-accounting-e2e.md). The active
contract makes no reservation-window or optimality claim.

## Strict-enforcement and local closure extensions

Declared freshness, activation revalidation/window, measured-slice accounting,
exact-device/DRA binding, quarantine, and provider profiles are recorded in
[ADR 0020](../adr/0020-contract-enforcement-refinements-and-model-v2.md),
[ADR 0021](../adr/0021-strict-enforcement-production-integration.md),
[ADR 0022](../adr/0022-local-ha-provider-profile-and-experiment-closure.md),
[lease-identity](../../evidence/lease-identity.md),
[slice-accounting](../../evidence/slice-accounting.md), and
[provider-profile-cdi](../../evidence/provider-profile-cdi.md).

## Bounded executable models

The historical state explorations and mutants are recorded in
[contract-model](../../evidence/contract-model.md),
[contract-model-v2](../../evidence/contract-model-v2.md), and
[contract-model-v3](../../evidence/contract-model-v3.md). They are bounded
local checks, not machine-checked proofs.

## Fairness boundary

`pkg/ledger` cumulative fairness is an opt-in historical mechanism, not wired
into the active path; the `ledger-wiring` experiment did not support its
fairness hypothesis (tight-load active-occupancy deviation was worse than FIFO:
10.714 pp vs 5.681 pp). The active contract makes no duration-aware GPU-time
accounting or fairness improvement claim.

## Other historical evidence

[gap-sweep](../../evidence/gap-sweep.md),
[recovery-comparison](../../evidence/recovery-comparison.md),
[gate-sensitivity](../../evidence/gate-sensitivity.md),
[binding-freshness](../../evidence/binding-freshness.md),
[lifecycle-evidence](../../evidence/lifecycle-evidence.md),
[deadline-queue](../../evidence/deadline-queue.md),
[telemetry-queue](../../evidence/telemetry-queue.md),
[duration-fairness](../../evidence/duration-fairness.md),
[integrated-stress](../../evidence/integrated-stress.md).

## Frozen model extensions removed from the active model

Reservation queues, hold commitments, and DRA binding state are frozen
historical extensions and are not part of the active model.

`Hold/Reservation`, `Preempt/Evict`, and DRA bind/generation transitions are
frozen historical extensions.

Exact-device conflicts, DRA pool generations, reservation windows, backfill, and
hold-safe/strict-hard-end extensions are frozen historical predicates.

The older status wording also listed C4 conditional liveness, C5 reservation
and time-window semantics, and the fairness boundary as frozen historical
records; they remain outside the active contract, active evidence, and required
CI.
