# Contract refinement v4: commit-clock activation, strict slices, and replay traces

> Module: concrete-to-abstract refinement evidence ｜ Maintainer: repo owner ｜ Status: recorded ｜ Last updated: 2026-12-22.
>
> Pre-registration: `experiments/contract-refinement-v4/README.md` ｜ Frozen CSV: `experiments/contract-refinement-v4/data/contract-refinement-v4.csv` ｜ Sidecar: `experiments/contract-refinement-v4/data/contract-refinement-v4.csv.meta.json`.

## Claim

Nine fixed exported-API traces—five contract rows and four negative-control
rows—cover commit-time activation freshness, commit-time scheduled/hard
activation windows, strict measured-slice unknown/negative accounting, and
activation replay idempotency. Contract rows report `refinement_match=1`,
`oracle_violation=0`, and `verdict=pass`; each legacy/entry-clock/negative
control is detected with `refinement_match=0`, `oracle_violation=1`, and
`verdict=violation_detected`. All nine rows have `verdict=pass` under the
matrix criteria. Frozen v1 [contract-refinement](contract-refinement.md), v2
[contract-refinement-v2](contract-refinement-v2.md), and v3
[contract-refinement-v3](contract-refinement-v3.md) remain unchanged. This is a
fixed trace matrix, not exhaustive refinement checking or a proof.

## Setup

- Nine deterministic cases: five `contract` and four `negative_control`, using
  only temporary files, in-process HTTP recorder calls (no listener/network),
  and exported `pkg/admission`, `pkg/lease`, and `pkg/reconcile` APIs.
- Components covered: `pkg/admission` (2 rows: commit freshness contract and
  legacy control), `pkg/lease` (5 rows: scheduled/hard commit window contracts,
  entry-clock window control, replay contract/control), and `pkg/reconcile`
  (2 rows: strict unknown/negative slice contract and legacy control).
- Required coverage:
  - `activation_commit_freshness`: card sample 1000, entry clock 1500, commit
    clock 3000, `MaxAgeMillis=1000`; HTTP `/activate` returns 409
    `activation_rejected` with `stale_telemetry`, leaves the lease pending and
    revision/journal unchanged, and the card source observes commit clock 3000.
    The legacy control (`RequireFreshActivation=false`) activates at commit
    3000 (`legacy_active;activation=3000`).
  - `activation_commit_scheduled_window` / `activation_commit_hard_window`:
    entry clock 1500 with commit clock at scheduled end 2000 or hard end 2500
    returns `ErrAfterWindow` and leaves pending state and journal bytes
    unchanged. The entry-clock legacy control without `Now` activates at 1500.
  - `strict_slice_unknown_negative`: `Gate.Check` with
    `RequireSliceAccounting=true` rejects unknown measured slices with
    `measured_slice_unknown` and negative measured used slices with
    `measured_slice_invalid`, while admitting a valid known card. The legacy
    control (`RequireSliceAccounting=false`) admits both.
  - `activation_replay_idempotency`: keyed activation at 1500 replayed at
    advanced clock 5000 with window enforcement returns the original active
    lease (`ActivationMillis=1500`) without sampling `Now`, running the check,
    or changing revision. The retry-without-RequestID control is rejected with
    `ErrInvalidTransition`.
- Negative-control semantics are deliberate: a control row encodes a
  legacy/entry-clock/opt-out probe whose observed behavior differs from the
  contract label. Detection means `refinement_match=0`, `oracle_violation=1`,
  and `verdict=violation_detected`; a match (`1/0/pass`) on a negative-control
  row would mean the control was missed and fails the run.
- Full case list and CSV schema are in
  [contract-refinement-v4/README.md](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/dev/experiments/contract-refinement-v4/README.md).

## Baseline

The v1–v3 matrices cover earlier release paths, strict hard-end/hold-safe
planning, two-phase eviction, DRA stale generations, slice accounting,
recovery capacity, evidence bounds, and restore identities. This v4 matrix adds
the concrete exported-API rows for commit-clock activation freshness/window,
strict measured-slice unknown/negative fail-closed behavior, and idempotent
activation replay after clock advance. It uses only APIs already present on this
branch; it does not call or depend on unmerged reservation-controller changes.
No external service, cluster, GPU, or credential is used.

## Result

- Frozen CSV SHA-256:
  `9a9889970def75c6aac34860409d351f2ce5c0030290b641b3f1aafa9eb6b776`
  (9 data rows + header); repeat bytes are identical.
- 5/5 contract rows: `refinement_match=1`, `oracle_violation=0`,
  `verdict=pass` (`activation_commit_freshness`,
  `activation_commit_scheduled_window`, `activation_commit_hard_window`,
  `strict_slice_unknown_negative`, `activation_replay_idempotency`).
- 4/4 negative-control rows: `refinement_match=0`, `oracle_violation=1`,
  `verdict=violation_detected` (`activation_commit_freshness_legacy_control`,
  `activation_commit_window_legacy_control`,
  `strict_slice_unknown_negative_legacy_control`,
  `activation_replay_legacy_control`).
- `go test -race -count=1 ./experiments/contract-refinement-v4` passed; hash
  pinned by `TestFrozenContractRefinementV4Artifact`.
- Both frozen CSVs and clean `artifactmeta/v1` sidecars were generated from
  source at commit `25cd49818dac3df748d6f21897e20072884c008e`
  (`working_tree_state=clean`, command/runner/go version/OS/CPU recorded in
  each sidecar).

## Boundary

- Nine fixed local traces only; no exhaustive refinement relation, no
  state-space traversal, no code-level refinement proof, and no production
  model checking.
- Temporary file journals and in-memory lease/handler state plus in-process
  HTTP response recorders only; no TCP listener or network, no real Kubernetes
  API server, kubelet, kube-scheduler, DRI/CDI, GPU/MIG, cluster, etcd, or HA
  behavior is exercised.
- Does not invoke unmerged controller/reset fixes; only `pkg/lease`,
  `pkg/admission`, and `pkg/reconcile` exported APIs on this branch are used.
  It does not replace bounded model v6 or the unit/race suite; failures in any
  layer remain visible separately.

## Reproduce

```bash
go run ./experiments/contract-refinement-v4 -out experiments/contract-refinement-v4/data/contract-refinement-v4.csv
go run ./experiments/contract-refinement-v4 -out experiments/contract-refinement-v4/data/contract-refinement-v4-repeat.csv
sha256sum experiments/contract-refinement-v4/data/contract-refinement-v4.csv experiments/contract-refinement-v4/data/contract-refinement-v4-repeat.csv
go test -race -count=1 ./experiments/contract-refinement-v4
bash hack/verify-evidence-repro.sh
```
