# Contract refinement v4: commit-clock activation, strict slices, and replay traces

> Status: pre-registered runner; last updated: 2026-12-22.
>
> Deterministic local concrete-to-abstract matrix with explicit negative
> controls over exported Go APIs and temporary files. Not a machine-checked
> refinement proof, not a production model check, and not a cluster/GPU claim.

## Question

Do fixed exported-API traces for commit-time activation freshness and window,
strict measured-slice fail-closed accounting, and activation replay
idempotency match their contract labels, while deliberately legacy/unsafe
controls are recorded as `refinement_match=0`, `oracle_violation=1`, and
`verdict=violation_detected`?

## Grid

Nine deterministic cases (5 contract, 4 negative controls), each using only
temporary files, loopback-free in-process HTTP recording, and exported Go APIs:

- `pkg/admission`
  - `activation_commit_freshness`: a file-backed store reserves a pending lease
    at 1500; an in-process HTTP `/activate` request uses an entry clock of 1500
    and a commit clock of 3000 supplied through `TransitionOptions.Now`; the
    trusted card sample at 1000 exceeds `MaxAgeMillis=1000` at commit time, so
    activation returns 409 `activation_rejected` with `stale_telemetry`, leaves
    the lease pending, keeps the revision and journal unchanged, and the card
    source observes the commit clock 3000.
  - `activation_commit_freshness_legacy_control`: the same request with
    `RequireFreshActivation=false` (legacy default) activates at the commit
    clock despite the stale sample (negative control).
- `pkg/lease`
  - `activation_commit_scheduled_window`: pending lease scheduled end 2000,
    entry clock 1500, commit clock 2000; `EnforceActivationWindow` rejects with
    `ErrAfterWindow`, keeps the lease pending, and does not rewrite the journal.
  - `activation_commit_hard_window`: pending lease hard end 2500, entry clock
    1500, commit clock 2500; rejects with `ErrAfterWindow` and leaves pending
    state/journal unchanged.
  - `activation_commit_window_legacy_control`: the same scheduled-end lease is
    activated with entry-clock-only `ActivateWithOptions` without `Now`, so the
    commit window is not enforced (negative control).
  - `activation_replay_idempotency`: a keyed activation at 1500 is replayed
    with the same `RequestID` at advanced clock 5000 and an activation-window
    enforcement flag; replay returns the original active lease
    (`ActivationMillis=1500`), does not sample `Now`, does not run the
    activation check, and does not change revision.
  - `activation_replay_legacy_control`: a second activation attempt without a
    `RequestID` is rejected as `ErrInvalidTransition` rather than idempotently
    replayed (negative control).
- `pkg/reconcile`
  - `strict_slice_unknown_negative`: `Gate.Check` with
    `RequireSliceAccounting=true` rejects unknown measured slice occupancy with
    `measured_slice_unknown`, rejects negative measured used slices with
    `measured_slice_invalid`, and admits a valid known card.
  - `strict_slice_unknown_negative_legacy_control`: with
    `RequireSliceAccounting=false`, the legacy gate admits the unknown and
    negative cards (negative control).

A contract row passes only when expected equals observed (`refinement_match=1`,
`oracle_violation=0`, `verdict=pass`). A negative-control row passes only when
the legacy/unsafe behavior differs from the contract label (match 0, violation
1, verdict `violation_detected`).

## Criteria

- Nine rows; five contract rows (`1/0/pass`) and four negative controls
  (`0/1/violation_detected`); every row has `verdict=pass`.
- At least three components are covered: `pkg/admission`, `pkg/lease`, and
  `pkg/reconcile`.
- Two runs in one test process must produce byte-identical CSV; the frozen base
  and repeat CSVs must share the SHA-256 pinned by `TestFrozenContractRefinementV4Artifact`.

## Boundary

- Nine fixed local traces only; no exhaustive refinement relation, no
  state-space traversal, no code-level refinement proof, and no production
  model checking.
- Temporary files, in-memory handler/mux request recording, and in-memory lease
  state only; no TCP listener, real Kubernetes API server, kubelet,
  kube-scheduler, DRI/CDI, GPU/MIG, cluster, etcd, or HA behavior is exercised.
- Does not invoke or depend on unmerged reservation-controller changes; only
  the merged `pkg/lease`, `pkg/admission`, and `pkg/reconcile` APIs in this
  branch are used.
- Frozen v1/v2/v3 refinement artifacts remain unchanged.

## Reproduce

```bash
go run ./experiments/contract-refinement-v4 -out experiments/contract-refinement-v4/data/contract-refinement-v4.csv
go run ./experiments/contract-refinement-v4 -out experiments/contract-refinement-v4/data/contract-refinement-v4-repeat.csv
go test -race -count=1 ./experiments/contract-refinement-v4
```
