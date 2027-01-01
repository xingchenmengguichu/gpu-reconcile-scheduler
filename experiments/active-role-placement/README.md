# Active role placement model experiment

> Status: deterministic model experiment; last updated: 2027-01-01.
>
> This experiment runs the production `pkg/roleplacement` planner and group
> lifecycle over deterministic cards and a declared topology. It is a model
> only: no inference engine, KV router, request scheduler, lease authority,
> GPU, or performance result is involved.

## Question

Do paired prefill/decode placement, KV distance/link constraints, deterministic
backtracking, distinct-card allocation, and evidence-gated group release hold
their all-or-none and terminal-release properties?

## Fixed parameters

| Parameter | Value |
|---|---|
| Seed | 20270101 |
| Trials per scenario | 3 |
| Cards | `card-1`..`card-4` on `node-1`..`node-3`, 4,096 MiB whole cards; timeslice variants use 4 slices |
| Topology | `domain-a` (cards 1–3), `domain-b` (card 4), PCIe(1-2), NVLink(1-3) |
| Gate | margin 0 MiB, maximum age 1,000 ms, logical time 1,500 ms |
| Evidence class | `deterministic_model` |
| Claim class | `claim_grade=false` |

## Scenarios

| Scenario | Arms | What is checked |
|---|---|---|
| `paired_placement` | `deterministic_pair`, `nvlink_filter`, `backtracking_pair`, `distinct_cards` | Deterministic pair cards, distance/link metrics, NVLink filter, backtracking to a complete two-pair plan, and four distinct cards for four members |
| `placement_rejections` | `constraint_rejects`, `lease_overlay_rejects`, `duplicate_inventory_identity`, `card_reuse_rejected`, `decode_member_named` | KV constraint and active-lease rejection with unchanged input cards, duplicate UUID/PCI inventory rejection, card reuse rejection, and structured decode-member error |
| `group_lifecycle` | `hold_for_operator`, `release_all_on_failure`, `half_group_held` | Partial evidence holds capacity; hold policy releases only after explicit `Compensate`; release policy releases automatically after whole-group evidence; terminal groups stay terminal |
| `lifecycle_rejections` | `duplicate_card`, `missing_request_id`, `evidence_incomplete`, `conflicting_replay`, `invalid_policy` | Duplicate member cards, missing request IDs, premature/incomplete/future evidence, conflicting replay, and unknown policy fail closed |

Every row records scenario, arm, trial, `evidence_class=deterministic_model`,
metric, observed value, expected value, and pass flag.

## Results

The checked-in matrix has 4 scenarios, 17 arms, 135 checks, and 0 failures.
The summary records `claim_grade=false`, `criteria=pass`, and
`repeat_matches=true`. Selected totals: `deterministic_pairs=3`,
`nvlink_pairs=3`, `distinct_card_members=3`, `hold_released=3`,
`auto_released=3`, and `half_groups_held=3`.

Artifacts are hash-pinned beside the runner without `artifactmeta/v1`
sidecars; the package test replays and verifies both files. This is
deterministic model evidence, not claim-grade and not a PD runtime or
performance result.

```text
runner=experiments/active-role-placement
csv_sha256=e61f88cfb05ee03c91afde6a717f1074935726a8f0a05d7c01208caf19569e2d
summary_sha256=741fa6230d56aedc6bff241dfede30a27635a8599de354c0e0b32637759357aa
```

## Reproduce

```bash
go test -count=1 ./experiments/active-role-placement
go run ./experiments/active-role-placement
```

## Boundaries

The model does not run inference, route KV traffic, implement request
scheduling, create leases, or measure throughput or latency. Runtime adapters
and real PD deployments require a separate owner-gated decision.
