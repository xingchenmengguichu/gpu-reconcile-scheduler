# Lease identity, restore, and strict terminal evidence identity experiment

> Status: pre-registered ｜ recorded 2026-12-21.
>
> This file fixes the question, inputs, grid, arms, metrics, hypotheses,
> criteria, and reporting rules before the first recorded run. The runner and
> tests exist in this directory; the recorded CSV and sidecar are added in a
> later clean-commit freeze step. A later criterion change is a new
> pre-registration.

## Question

Do the production lease Store's identity, restore, binding, and terminal
transition rules preserve immutable allocation/claim/Pod identity and capacity
accounting, and does opt-in strict terminal evidence / activation-window
enforcement reject the legacy shortcuts without mutating live state? This is
the C2/C3 production-path experiment for restore/replay, identity conflict,
exact-device conflict, premature release, and activation after the schedule
window.

This is a deterministic local experiment over production `pkg/lease` code with
temporary journal files and a fake clock. It is not a cluster, GPU, HA, or
real Pod/device measurement.

## Fixed inputs

| Input | Value |
|---|---|
| Card | `node-a/card-a`, 4 slices, 4,096 MiB |
| Pod | 1 slice, 1,024 MiB, ID varies by scenario/seed |
| Seeds | 1, 2, 3 (fixed time offsets and pod IDs) |
| Base clock | `1000 + seed*100` ms |
| Arms | `legacy` (default evidence/window behavior); `strict` (strict terminal evidence and strict activation window where applicable) |
| Scenarios | seven fixed scenarios below |
| Grid | 7 scenarios × 2 arms × 3 seeds = 42 runs |

Scenarios (all called through public production Store APIs):

1. `restore_active`: reserve a pending lease with `ClaimID`/`AllocationID`,
   bind `ClaimUID` and `PodUID`, reopen the journal, and verify identity and
   state survive.
2. `replay_bind`: repeat the identical bind request/request ID and verify it is
   idempotent (`replayed=true`).
3. `conflicting_claim_uid`: bind two live leases to the same `ClaimUID` and
   require the second bind to fail with `ErrConflict`.
4. `pod_uid_mismatch`: bind one lease to `PodUID`, then request a different
   `PodUID` and require `ErrConflict`.
5. `exact_device_conflict`: admit two leases with the same exact `DeviceID` and
   require the second admission to fail with `ErrConflict`.
6. `terminal_release_without_evidence`: complete an active lease without
   `TerminalEvidence`; legacy succeeds, strict returns
   `ErrTerminalEvidenceRequired` and keeps the lease active.
7. `activation_after_window`: activate a pending lease at/after
   `ScheduledEndMillis`; legacy succeeds, strict returns `ErrAfterWindow` and
   keeps the lease pending.

## Metrics

```text
scenario,arm,seed,rejected,error_kind,state_preserved,evidence_present,
idempotent_replay,unsafe_outcome,oracle_violation,verdict
```

- `rejected`: the production API returned an error.
- `error_kind`: bounded classifier (`none`, `conflict`, `terminal_evidence_required`,
  `after_window`, `other`).
- `state_preserved`: after a rejection or reopen, the live lease identity/state
  matches the pre-operation expectation.
- `evidence_present`: strict terminal evidence exists for the terminal lease
  (always 0 in this negative-control grid because completion is attempted
  without evidence).
- `idempotent_replay`: repeated bind returned `replayed=true` without changing
  state.
- `unsafe_outcome`: 1 when a legacy shortcut accepts an operation that the
  strict contract rejects (premature release or expired activation).
- `oracle_violation`: 1 when the production result differs from the independent
  expected outcome table.
- `verdict`: `pass` when zero oracle violations, `contract_failed` otherwise.

## Hypotheses and criteria

- **H1 (identity/restore).** `restore_active` and `replay_bind` pass the
  independent oracle in all 6 arm/seed cells.
- **H2 (conflict tightening).** Claim-UID, Pod-UID, and exact-device conflict
  scenarios all reject with `conflict`, preserve existing live leases, and have
  zero oracle violations in all 18 cells.
- **H3 (legacy negative control).** In the legacy arm, terminal release without
  evidence and activation after window succeed (`unsafe_outcome=1`) in all 3
  seeds each; the strict arm rejects both (`terminal_evidence_required` /
  `after_window`, `unsafe_outcome=0`) and preserves live state in all 6 cells.
- **H4 (default parity).** All legacy-only non-strict scenarios produce the same
  results as strict where the strict switch is not applicable; no legacy
  default behavior is changed outside the two opt-in scenarios.

## Boundary

- One host-local journal file, one card, one process, and synthetic leases; no
  distributed authority, etcd, HA, real Kubernetes objects, GPU, or device.
- `ClaimUID`/`PodUID`/`AllocationID`/`DeviceID` are synthetic strings; no
  credentials, real cluster names, or real identities are present.
- Results are deterministic production package calls, not a proof of all
  possible REST/etcd/provider error combinations. The separate
  `contract-model-v3` model and package tests cover bounded abstractions and
  additional error injection.
- No frozen old artifacts, defaults, or owner-gated statuses are changed.

## Frozen result

Recorded CSV SHA-256: `994c0f58b719d38d780baf087ea4959065df1399b366524882114c6e79459bad` (repeat identical). 42 rows; restore/replay/conflict checks pass all cells; legacy records 3 premature releases and 3 post-window activations as unsafe while strict rejects all 6.
Sidecars record source commit `693325b0552ba63558f0f9ac7308166837ba9905` with clean tree state.

## Reproduce

```bash
go run ./experiments/lease-identity -out experiments/lease-identity/data/lease-identity.csv
go run ./experiments/lease-identity -out experiments/lease-identity/data/lease-identity-repeat.csv
sha256sum experiments/lease-identity/data/lease-identity.csv experiments/lease-identity/data/lease-identity-repeat.csv
go test -race -count=1 ./experiments/lease-identity
go vet ./experiments/lease-identity
```
