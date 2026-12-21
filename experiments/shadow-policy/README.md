# Shadow policy diff

**Question.** If a baseline gate/scoring policy and a candidate gate/scoring
policy are replayed offline over the same deterministic JSONL requests, which
requests change their chosen card, gate reason, or score?

This is an offline what-if runner over the existing `pkg/reconcile`,
`pkg/scoring`, and `pkg/preempt` libraries. It never binds, reserves, evicts,
or mutates a lease, device, directory, or cluster. It is not a production
scheduler, an admission gate, or a producer of recorded evidence numbers.

## Input

One JSON object per line (`-in` reads a file; an empty `-in` reads standard
input). Unknown fields, trailing JSON values, malformed lines, duplicate
request/card/victim IDs, negative fields, and cards over capacity are rejected.
Records are evaluated in input order; cards inside a request are evaluated in
ascending card ID order.

```json
{"request_id":"req-1","now_millis":1000,"pod":{"id":"pod-1","slices":1,"memory_mib":4096},"cards":[{"id":"card-0","node":"node-0","slice_count":4,"memory_mib":8192,"declared_free_mib":8192,"measured_free_mib":8192,"measured_used_mib":0,"measured_at_millis":1000}],"victims":[]}
```

`pod` and `cards` use the `api/protocol` field names. `victims` is optional;
when present, each victim has `lease_id`, `pod_id`, `card_id`, `priority`,
`restart_cost`, `memory_mib`, and `slices`.

## Policies

Baseline and candidate each have a reconciliation gate margin and max sample
age plus scoring interference, gap, and packing weights. Defaults are equal
for both sides: margin 128 MiB, max age 0 (disabled), interference 1, gap 1,
packing 0.5.

| Flag | Meaning |
|---|---|
| `-baseline-margin-mib`, `-candidate-margin-mib` | Gate margin MiB |
| `-baseline-max-age-millis`, `-candidate-max-age-millis` | Gate sample max age (0 disables) |
| `-baseline-interference-weight`, `-candidate-interference-weight` | Scoring interference weight |
| `-baseline-gap-weight`, `-candidate-gap-weight` | Scoring gap weight |
| `-baseline-packing-weight`, `-candidate-packing-weight` | Scoring packing weight |

For each card, the runner calls `reconcile.Gate.Check` and
`scoring.Scorer.Score`. If the gate rejects the card, it also calls
`preempt.Plan` with the request's victims to report whether preemption could
make that card feasible. A gate-admitted card with the highest score wins
(ties by card ID). If no card is admitted, a preemption-feasible card with the
highest score wins (ties by fewer victims, then card ID); otherwise
`chosen_card` is empty and the reason is `no_eligible_card`.

## Output

One JSON object per input record, one line each, in input order with sorted
cards and fixed struct field order so identical runs are byte-identical:

- `request_id`
- `baseline` and `candidate`: `chosen_card`, `gate_reason`, `score`, and
  per-card `card_id`, `gate_admit`, `gate_reason`, `score`, plus `preempt`
  (`feasible`, `reason`, `order`) when the gate rejected that card.
- `diff`: `changed`, `chosen_card_changed`, `gate_reason_changed`,
  `score_delta` (candidate minus baseline chosen score), `preempt_changed`,
  and `cards_changed`.

Identical baseline and candidate policies produce `changed=false` and
`score_delta=0`.

## Reproduce

```bash
go run ./experiments/shadow-policy -in input.jsonl
go run ./experiments/shadow-policy -in input.jsonl \
  -candidate-margin-mib 5000 -candidate-packing-weight 2
go test ./experiments/shadow-policy
```

## Boundary

- Pure offline replay: no bind, reserve, evict, lease mutation, device call, or
  cluster call. `pkg/preempt.Plan` is a planner only.
- The gate reads the measured channel; weight changes alter ranking only and
  never override a hard feasibility or gate check.
- Input validation and search are bounded; malformed input fails closed with a
  non-zero exit. The command decodes and validates all lines before writing
  output, so malformed input writes no records.
