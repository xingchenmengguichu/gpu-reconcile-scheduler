# Lease identity, restore, and strict terminal evidence experiment

> Module: strict contract production evidence ｜ Maintainer: repo owner ｜ Status: recorded ｜ Last updated: 2026-12-21.
>
> Pre-registration: `experiments/lease-identity/README.md` ｜ Frozen CSV: `experiments/lease-identity/data/lease-identity.csv` ｜ Sidecar: `experiments/lease-identity/data/lease-identity.csv.meta.json`.

## Claim

Across 42 deterministic production-`pkg/lease` runs (7 scenarios × 2 arms × 3
seeds), restore and idempotent bind preserve lease identity; conflicting claim
UID, Pod UID, and exact-device bindings return `ErrConflict` while retaining
live state; the strict arm rejects evidence-free active completion and
activation after the scheduled window, whereas the legacy arm records both as
unsafe outcomes. Every row agrees with the independent expected-outcome oracle.

## Setup

- Card: `node-a/card-a`, 4 slices, 4,096 MiB; temporary single-host journal per
  trial; seeds 1–3 set fixed clock offsets and Pod names.
- Arms: `legacy` (default evidence/window behavior) and `strict`
  (`RequireTerminalEvidence` / `EnforceActivationWindow` enabled only for the
  two relevant scenarios).
- Scenarios: `restore_active`, `replay_bind`, `conflicting_claim_uid`,
  `pod_uid_mismatch`, `exact_device_conflict`,
  `terminal_release_without_evidence`, `activation_after_window`.
- Independent oracle checks rejection status, bounded error class, preserved
  live state, replay flag, and unsafe outcome. The runner does not implement
  production lease logic.

## Baseline

- Legacy behavior is the pre-ADR-0020 default: active completion without
  evidence succeeds, and activation after the scheduled end succeeds.
- Strict behavior enables the production opt-in flags only for the terminal
  evidence and activation-window scenarios; all other scenarios exercise the
  common identity and conflict checks.

## Result

- Frozen raw CSV SHA-256:
  `994c0f58b719d38d780baf087ea4959065df1399b366524882114c6e79459bad`
  (42 data rows + header); repeat bytes are identical.
- `restore_active` and `replay_bind`: 12/12 oracle-pass cells preserve claim,
  allocation, and Pod identity; repeated identical bind returns `replayed=true`.
- Conflict scenarios: all 18 cells (claim UID, Pod UID mismatch, exact device)
  reject with `conflict` and preserve existing live bindings.
- Legacy negative control: 3/3 active evidence-free completions and 3/3
  post-window activations succeed as unsafe outcomes; strict arm rejects all
  6 with `terminal_evidence_required` and `after_window` respectively and keeps
  the lease state unchanged.
- No oracle violations or `contract_failed` rows; deterministic runner
  reproduction is checked by the package tests.

## Boundary

- Local single-process temporary journal, synthetic identities, one card; no
  etcd, HA, real Kubernetes objects, GPU, device, credentials, or external
  network. The sidecar records the clean source commit used to reproduce the
  artifacts; no real-cluster or security-certification claim is made.

## Reproduce

```bash
go run ./experiments/lease-identity -out experiments/lease-identity/data/lease-identity.csv
go run ./experiments/lease-identity -out experiments/lease-identity/data/lease-identity-repeat.csv
sha256sum experiments/lease-identity/data/lease-identity.csv experiments/lease-identity/data/lease-identity-repeat.csv
go test -race -count=1 ./experiments/lease-identity
```
