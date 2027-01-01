# Active regional plan model experiment

> Status: deterministic model experiment; last updated: 2027-01-01.
>
> This experiment runs the production `pkg/regionalplan` controller and
> region-local authority over the deterministic capacity ledger. It is an
> in-memory model only: no deployed controller, transport, durable storage,
> multi-region deployment, or claim-grade result is involved.

## Question

Does the regional plan path preserve local lease ownership while delivering
fenced plans, compensating known local rejections at the current ledger
fencing, replaying lost results, converging partitioned releases, rejecting
out-of-bounds identifiers and capacity overflow, copying release evidence, and
reporting leases deterministically?

## Fixed parameters

| Parameter | Value |
|---|---|
| Seed | 20270101 |
| Trials per scenario | 3 |
| Region | `region-a` with 2 cards / 4,096 MiB in the ledger and local authority unless varied |
| Tenant | `tenant-a` with 2 cards / 4,096 MiB quota |
| Logical clock | fixed timestamps 1,000–1,500 ms |
| Evidence class | `deterministic_model` |
| Claim class | `claim_grade=false` |

## Scenarios

| Scenario | Arms | What is checked |
|---|---|---|
| `prepare_deliver_settle` | `happy_path` | Plan ID, ledger reserve/deliver/settle, local lease creation, idempotent delivery replay, and clean reconciliation |
| `rejection_compensation` | `stale_epoch_before_sync`, `stale_epoch_after_sync`, `stale_plan`, `insufficient_local_capacity` | Known local rejection compensates the reservation; epoch-synced compensation uses current fencing and preserves reconciliation; stale plan and local capacity failures restore capacity/quota without a lease |
| `lost_result_and_partition` | `lost_result_replay`, `partitioned_release` | Local-applied plan before settlement is reported by reconciliation and converges on retry; local release during partition converges on `Terminate` retry |
| `identifier_and_overflow_bounds` | `plan_id_oversized`, `lease_id_oversized`, `apply_oversized_lease_id`, `capacity_overflow` | Oversized derived IDs reject before ledger/local mutation; maximum card counts reject instead of overflowing and preserve the next plan version |
| `evidence_copy_and_report_order` | `release_evidence_copy`, `report_deterministic_order` | Caller mutation of returned evidence does not change internal state; reports list active leases in sorted order with repeat equality |

Every row records scenario, arm, trial, `evidence_class=deterministic_model`,
metric, observed value, expected value, and pass flag.

## Results

The checked-in matrix has 5 scenarios, 13 arms, 174 checks, and 0 failures.
The summary records `claim_grade=false`, `criteria=pass`, and
`repeat_matches=true`. Selected totals: `happy_deliveries=3`,
`epoch_sync_compensations=3`, `lost_result_converged=3`,
`partitioned_release_converged=3`, and `overflow_rejected=3`.

Artifacts are hash-pinned beside the runner without `artifactmeta/v1`
sidecars; the package test replays and verifies both files. This is
deterministic model evidence, not claim-grade and not a deployed multi-cluster
controller.

```text
runner=experiments/active-regional-plan
csv_sha256=1488aa41e995091a200d06ba09fff01c38b4a9982782bd36ea8b561cb8aa7545
summary_sha256=50fad8883b390294e7063487c01b3cda3e98b934aa7ef0d3821364c114f086e4
```

## Reproduce

```bash
go test -count=1 ./experiments/active-regional-plan
go run ./experiments/active-regional-plan
```

## Boundaries

The experiment has one process, fixed clocks, and in-memory state. It does not
prove persistence, crash recovery, network transport, leader election,
multi-region deployment, cross-cluster double-spend prevention, HA, or
security.
