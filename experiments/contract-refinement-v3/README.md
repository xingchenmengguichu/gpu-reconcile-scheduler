# Contract refinement v3: recovery capacity, evidence bounds, and eviction snapshot traces

> Status: pre-registered runner; last updated: 2026-12-22.
>
> Deterministic local concrete-to-abstract matrix with explicit negative
> controls over exported Go APIs and temporary files. Not a machine-checked
> refinement proof, not a production model check, and not a cluster/GPU claim.

## Question

Do fixed exported-API traces for the remaining API refinement gaps after
v1/v2—durable recovery capacity, strict terminal-evidence timestamp bounds,
two-phase eviction snapshot restart, restore live-identity conflicts, and
terminal placement projection—match their contract labels while deliberately
unsafe legacy paths are recorded as `refinement_match=0`,
`oracle_violation=1`, and `verdict=violation_detected`?

## Grid

Seven deterministic cases (5 contract, 2 negative controls), each using only
temporary files, in-memory state, and exported Go APIs:

- `pkg/lease`
  - `recovery_capacity_terminal_durable`: a real file-backed `Store` admits an
    active lease, rejects evidence-free `Complete`, survives reopen without
    returning capacity or losing the strict policy, then releases only through
    `CompleteWithEvidence`; reopening after the release keeps the terminal
    record and evidence, never resurrects a live lease, and rejects a second
    completion.
  - `recovery_capacity_legacy_control`: the same file `Store` with strict
    evidence disabled completes an active lease without evidence and reopen
    persists that terminal release (negative control).
  - `evidence_bounds_zero_or_future`: a strict store reserves at 500 ms,
    activates at 1500 ms, and rejects zero, pre-start (400), pre-activation
    (1400), and future (2600) observation timestamps with
    `ErrInvalidTerminalEvidence`; valid 1500 ms evidence releases and persists
    across reopen.
  - `evidence_bounds_legacy_control`: legacy `Manager.Release` on an active
    lease without evidence releases it (negative control).
  - `restore_conflict_live_identity`: `Manager.Restore` rejects duplicate live
    claim, claim UID, allocation, and same-card partition identities, while
    repeated identities across terminal history remain accepted.
- `pkg/preempt`
  - `eviction_snapshot_restart`: real `TwoPhaseEviction` starts a draining
    attempt, records Pod-gone evidence, saves and loads a `TwoPhaseSnapshot`
    file, restarts the executor from live leases, adopts the snapshot without
    early capacity return or resurrection, replays a duplicate observation as
    a no-op, releases each victim exactly once with evidence, rebinds the
    incoming pod, and rejects missing/corrupt snapshot files plus a restored
    snapshot claiming an evidence-free released victim.
- `pkg/placement`
  - `placement_terminal_capacity_projection`: `PlanWindows` refuses to book an
    otherwise free card while the lease is active, then books the same request
    after that lease is terminal (`Released`).

A contract row passes only when `expected == observed`
(`refinement_match=1`, `oracle_violation=0`, `verdict=pass`). A negative-control
row passes only when the legacy behavior differs from the contract label
(`refinement_match=0`, `oracle_violation=1`,
`verdict=violation_detected`).

## Criteria

- Seven rows; five contract rows (`1/0/pass`) and two negative controls
  (`0/1/violation_detected`); every row has `verdict=pass`.
- At least three components are covered: `pkg/lease`, `pkg/preempt`, and
  `pkg/placement`.
- Two runs in one test process must produce byte-identical CSV; the frozen base
  and repeat CSVs must share the SHA-256 pinned by `TestFrozenContractRefinementV3Artifact`.

## Boundary

- Seven fixed local traces only; no exhaustive refinement relation, no
  state-space traversal, no code-level refinement proof, and no production
  model checking.
- Temporary files and in-memory directory/lease/preemption state only; no real
  Kubernetes API server, kubelet, kube-scheduler, DRI/CDI, GPU/MIG, cluster,
  etcd, or HA behavior is exercised.
- Frozen v1 [contract-refinement](../contract-refinement/README.md) and v2
  [contract-refinement-v2](../contract-refinement-v2/README.md) artifacts remain
  unchanged and are not modified by this directory.
- The clean `artifactmeta/v1` sidecars are generated from a clean source commit
  after this source is committed; the runner does not fabricate commit or
  working-tree provenance.

## Reproduce

```bash
go run ./experiments/contract-refinement-v3 -out experiments/contract-refinement-v3/data/contract-refinement-v3.csv
go run ./experiments/contract-refinement-v3 -out experiments/contract-refinement-v3/data/contract-refinement-v3-repeat.csv
go test -race -count=1 ./experiments/contract-refinement-v3
```
