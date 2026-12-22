# Contract model v7: Kubernetes deletion UID preconditions

> Status: pre-registered runner; last updated: 2026-12-22.
>
> Deterministic local bounded checks over synthetic abstractions. Not a
> machine-checked proof, not model checking of production code or a real API
> server, and not evidence about real clusters, GPUs, etcd deployments, or
> hardware.

## Question

Under explicit finite bounds and fail-closed search caps, do the three models
below keep the deletion UID-precondition contract at zero violations while each
constructed negative-control arm reaches at least one violation of its
designated primary counter?

## Grid

Three models, three contract arms, eighteen negative-control/mutant arms:
**21 rows** total. Every row starts from one fixed initial state and performs
deterministic breadth-first exploration with fail-closed limits (200,000 states,
4,000,000 transitions, depth 48). No clocks, seeds, or external services are
used. Each model has six constructed single-rule mutants.

| Model | Bounded state | Contract invariant | Arms and expected primary counter |
|---|---|---|---|
| `pod_delete_precondition` | Pod object with bound/observed old UID, annotation-derived identity, empty observed UID, same-name replacement before observation, and same-name replacement between observation and delete; delete request with UID precondition or by name | A destructive Pod delete must use DeleteOptions.Preconditions.UID with the observed non-empty UID; missing/mismatched UID fails closed without any delete; a matching Pod is deleted once; a same-name replacement conflicts and survives | `contract`; `mutant_delete_by_name`; `mutant_ignore_uid_precondition`; `mutant_empty_uid_deletes`; `mutant_trust_observed_uid`; `mutant_conflict_fail_open`; `mutant_skip_delete` → `pod_delete_precondition_violation` |
| `claim_delete_precondition` | ResourceClaim object with bound/observed old UID, annotation-derived identity, empty observed UID, same-name replacement before observation, and same-name replacement between observation and delete; delete request with UID precondition or by name | A destructive ResourceClaim delete must use DeleteOptions.Preconditions.UID with the observed non-empty UID; missing/mismatched UID fails closed without any delete; a matching claim is deleted once; a same-name replacement conflicts and survives | `contract`; same six mutants → `claim_delete_precondition_violation` |
| `claim_cleanup_precondition` | Preallocated ResourceClaim created with UID from Create response or empty UID, same-name claim replacement before cleanup Delete; cleanup delete request with UID precondition or by name | Cleanup must delete only the claim it created using the captured non-empty UID precondition; empty captured UID fails closed; a same-name replacement conflicts and survives | `contract`; same six mutants → `claim_cleanup_precondition_violation` |

## Criteria and boundaries

- Contract arms must have zero primary/total violations and `verdict=pass`.
- Negative controls must have a positive primary counter and
  `verdict=violation_detected`; a missed negative control fails the run without
  writing a CSV.
- This is a **library/local fake-client contract**, not validation of a real
  Kubernetes API server or cluster. The model assumes the fake client (and
  Kubernetes API server in production) enforces `DeleteOptions.Preconditions.UID`
  atomically at delete time; it does not model watch caches, admission webhooks,
  garbage collection, leases, or cluster scheduling.
- Negative controls are constructed single-rule arms, not a production mutation
  campaign. UIDs are discrete abstracts; the models abstract Pod/ResourceClaim
  name/UID delete semantics rather than running a controller or real objects.
- Frozen v2/v3/v4/v5/v6 artifacts are unchanged historical evidence.

## Reproduce

```bash
go run ./experiments/contract-model-v7 -out experiments/contract-model-v7/data/contract-model-v7.csv
go run ./experiments/contract-model-v7 -out experiments/contract-model-v7/data/contract-model-v7-repeat.csv
go test -race -count=1 ./experiments/contract-model-v7
```
