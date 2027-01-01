# Active catalog reconciliation model experiment

> Status: deterministic model experiment; last updated: 2027-01-01.
>
> This experiment runs the production `pkg/catalog` reconciliation core over
> deterministic declared, measured, and live-lease samples. It is a pure model
> only: no telemetry reader, admission write, lease authority, storage,
> multi-cluster deployment, or claim-grade result is involved.

## Question

Does the virtual catalog reconcile declared and measured card views with
freshness, conflicts, deterministic ordering, availability, slice
conservation, and live-lease differences without input-order dependence?

## Fixed parameters

| Parameter | Value |
|---|---|
| Seed | 20270101 |
| Trials per scenario | 3 |
| Cluster/node/card | `cluster-a`/`node-a`/`card-a`, time-slice form, 4 slices, 8,192 MiB |
| Declared view | 3 free slices, 6,144 MiB free, epoch 1/sequence 1, sampled at 1,500 ms |
| Measured view | 2 free and 2 used slices known, 4,096 MiB free and used, sampled at 1,600 ms |
| Freshness | now 2,000 ms, measured maximum age 1,000 ms, declared maximum age 1,500 ms |
| Evidence class | `deterministic_model` |
| Claim class | `claim_grade=false` |

## Scenarios

| Scenario | Arms | What is checked |
|---|---|---|
| `fresh_merge` | `declared_and_measured`, `static_declared`, `slice_minimum` | Fresh merged entry, gap/availability/slice minimum, lease match, and static declaration without timestamp |
| `staleness_and_missing` | `stale_measured`, `future_measured`, `stale_declared`, `missing_declared`, `missing_measured` | Stale/future/missing views report deterministic status, zero availability, and difference kinds |
| `conflicts_and_order` | `identity_mismatch`, `duplicate_across_views`, `equal_rank_delimiter_collision`, `epoch_supersedes` | UUID/PCI/owner/zone conflicts, duplicate identities across views, delimiter-safe equal-rank conflict, epoch supersession, and input-order invariance |
| `lease_reconciliation` | `matched_lease`, `measured_exceeds_lease`, `lease_exceeds_measured`, `orphan_memory_only`, `orphan_slices_only` | Lease totals and differences against measured usage; orphan memory and slice differences reported per resource |
| `validation` | `invalid_config`, `invalid_declared`, `invalid_measured`, `invalid_lease`, `duplicate_lease` | Invalid config, static timestamp, non-conserved slices, zero lease resources, and duplicate lease IDs fail closed |

Every row records scenario, arm, trial, `evidence_class=deterministic_model`,
metric, observed value, expected value, and pass flag.

## Results

The checked-in matrix has 5 scenarios, 22 arms, 153 checks, and 0 failures.
The summary records `claim_grade=false`, `criteria=pass`, and
`repeat_matches=true`. Selected totals: `fresh_ok=3`, `static_ok=3`,
`conflicts_detected=3`, `delimiter_order_invariant=3`, and
`orphan_resources_reported=6`.

Artifacts are hash-pinned beside the runner without `artifactmeta/v1`
sidecars; the package test replays and verifies both files. This is
deterministic model evidence, not claim-grade and not a deployed global
catalog.

```text
runner=experiments/active-catalog
csv_sha256=a559360a985b81e8db2dc7a7b26dd67a2ca5599c4d3dd61c0b1e28e58b1f62e3
summary_sha256=45f5e90912104158606906b806bb2564b29abeca719fc2980364f54c1460e5d0
```

## Reproduce

```bash
go test -count=1 ./experiments/active-catalog
go run ./experiments/active-catalog
```

## Boundaries

The experiment uses one in-memory reconciliation call per arm. It does not
prove telemetry collection, multi-cluster discovery, persistence, conflict
repair, admission decisions, or security.
