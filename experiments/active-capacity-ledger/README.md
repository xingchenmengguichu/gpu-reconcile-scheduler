# Active capacity ledger model experiment

> Status: deterministic model experiment; last updated: 2027-01-01.
>
> This experiment runs the production `pkg/capacityledger` package over a
> fixed logical clock. It is deterministic model evidence only: no database,
> durable storage, controller, transport, multi-cluster deployment, or
> claim-grade result is involved.

## Question

Does the append-only capacity and quota ledger hold double-entry
conservation, idempotent replay, regional epoch/plan fencing, quota moves,
reconciliation differences, and identifier isolation without double spend or
balance drift?

## Fixed parameters

| Parameter | Value |
|---|---|
| Seed | 20270101 |
| Trials per scenario | 3 |
| Regions | `region-a` 4 cards / 8,192 MiB; `region-b` 2 cards / 4,096 MiB |
| Tenants | `tenant-a` 3 cards / 6,144 MiB; `tenant-b` 3 cards / 6,144 MiB |
| Logical clock | fixed timestamps 1,000–1,400 ms per arm |
| Evidence class | `deterministic_model` |
| Claim class | `claim_grade=false` |

## Scenarios

| Scenario | Arms | What is checked |
|---|---|---|
| `double_entry_conservation` | `open_region_quota`, `reserve_settle_release`, `compensate` | Opening supplies, free/reserved/in-use and quota balances, compensation, and `Ledger.Verify` |
| `idempotent_replay` | `reserve_replay`, `settle_replay`, `release_replay`, `borrow_replay`, `reserve_after_settle`, `reserve_after_compensate` | Repeated identical operations replay without revision or balance change; changed payloads fail closed; settled/compensated reservations remain terminal |
| `region_fencing` | `stale_epoch`, `stale_plan`, `replay_before_fencing`, `current_epoch_plan` | Stale epoch and plan reject before mutation; idempotent replay is checked before fencing; the current epoch/plan is accepted |
| `quota_moves` | `borrow`, `repay`, `transfer`, `region_isolation` | Quota tokens move between tenants, region capacity stays isolated, and over-quota reservation fails closed |
| `reconciliation_differences` | `clean`, `missing_local_lease`, `unexpected_local_lease`, `pending_only_tenant`, `resource_mismatch`, `stale_epoch_report` | Deterministic reconciliation reports missing/unexpected leases, resource mismatches, stale epochs, and reservation-only tenants |
| `identifier_isolation` | `slash_region`, `slash_tenant`, `slash_reservation`, `quota_region_supply`, `colon_composite_keys` | Slash identifiers are rejected, the `quota` region cannot collide with quota supply, and colon-bearing region/reservation pairs use distinct keys |

Every row records scenario, arm, trial, `evidence_class=deterministic_model`,
metric, observed value, expected value, and pass flag. No performance number
is claimed.

## Results

The checked-in matrix has 6 scenarios, 28 arms, 288 checks, and 0 failures.
The summary records `claim_grade=false`, `criteria=pass`, and
`repeat_matches=true`. Selected totals: `ledger_verify_ok=3`,
`replay_reported=12`, `fenced_rejected=3`,
`pending_tenant_gap_reported=6`, and `quota_region_isolated=3`.

Artifacts are hash-pinned beside the runner without `artifactmeta/v1`
sidecars; the package test replays and verifies both files. This experiment
is deterministic model evidence, not claim-grade, not a deployed ledger or
multi-cluster result.

```text
runner=experiments/active-capacity-ledger
csv_sha256=8a42b904747b00630dce1d02de1d067bab9245ee49632347d21701efd136402a
summary_sha256=398f734557f4aa945a12dc68388b14e99b34092d14791feed59499c1373f2250
```

## Reproduce

```bash
go test -count=1 ./experiments/active-capacity-ledger
go run ./experiments/active-capacity-ledger
```

## Boundaries

The experiment uses an in-memory ledger with one process and fixed clocks. It
does not prove persistence, crash recovery, transport authentication,
multi-region deployment, cross-cluster double-spend prevention, or security.
