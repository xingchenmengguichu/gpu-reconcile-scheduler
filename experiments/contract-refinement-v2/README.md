# Contract refinement v2: placement, eviction, DRA, slice and evidence traces

> Status: pre-registered runner; last updated: 2026-12-22.
>
> Deterministic local concrete-to-abstract matrix with explicit negative
> controls. Not a machine-checked refinement proof and not a cluster/GPU claim.

## Question

Can fixed exported-API traces for obligations added after ADR 0023 match their
contract labels, while deliberately unsafe legacy/opt-out paths are recorded as
`refinement_match=0`, `oracle_violation=1`, and `verdict=violation_detected`?

## Grid

Ten deterministic cases (6 contract, 4 negative controls), each using only
temporary files, in-memory DRA/preemption state, and exported Go APIs:

- `pkg/placement`: strict hard-end occupancy and hold-safe interval planning,
  each with a legacy negative control.
- `pkg/preempt`: `EvictionLifecycle` requires PodGone then DeviceReleased
  before rebind is allowed.
- `pkg/dra`: stale generation claim blocks reuse until explicit release.
- `pkg/reconcile`: strict measured-slice accounting fails closed for unknown
  slices, with a legacy control that admits them.
- `pkg/lease`: strict terminal evidence is required for active release, with a
  legacy control that releases without evidence.

A contract row passes only when expected equals observed (`refinement_match=1`,
`oracle_violation=0`, verdict `pass`). A negative-control row passes only when
the observed legacy behavior differs from the contract label (match 0,
violation 1, verdict `violation_detected`).

## Boundary

- Ten local traces only; no exhaustive refinement relation, no production code
  model checking, no real Kubernetes API, kubelet, DRI/CDI, or GPU.
- The v1 `contract-refinement` artifact remains frozen and unchanged.

## Reproduce

```bash
go run ./experiments/contract-refinement-v2 -out experiments/contract-refinement-v2/data/contract-refinement-v2.csv
go test -race -count=1 ./experiments/contract-refinement-v2
```
