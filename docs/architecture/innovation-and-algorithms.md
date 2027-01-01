# Design contributions, models, and data structures

Status: active engineering explanation; last updated: 2027-01-01.
This page states the repository's supported technical contributions and points
to reproducible evidence. It is not a claim of peer-reviewed novelty or a
same-workload performance win.

## Reconcile-first control loop

The central design choice is to make reconciliation a gate before binding
rather than a report after scheduling. A declared card view, a measured card
view, and live lease occupancy are kept separate; the gate rejects missing,
stale, future, or shortfall samples, and only a fresh feasible card proceeds to
placement. Occupancy is an explicit lease with immutable identity, ordered
transition history, and evidence-gated terminalization. This turns two common
failure modes into explicit states: a failed bind is not counted as occupancy,
and an active lease cannot return capacity on a timer without both Pod-gone and
device-release evidence.

## Deterministic virtual catalog

`pkg/catalog` merges the declared and measured views with live lease samples.
The key is `(cluster, node, card id)`. Each view selects samples by
`(epoch, sequence, sampled_at, canonical tie-break)`, and the canonical
tie-break quotes fields so delimiter-bearing identifiers cannot collide.
Validation checks memory and slice conservation, cross-view identity
duplicates, and stale/future/missing timestamps before producing entries,
conflicts, available capacity, and deterministic difference rows.

The algorithm is bounded by sample count: identity and duplicate indexes are
hash maps over the merged keys, order is deterministic, and the output is
sorted. The admission projection stays read-only and does not create a second
occupancy authority. The CLI and panel filter/paginate that projection without
recomputing ownership or lease state.

## Lease state machine and capacity conservation

The lease model has five states and an explicit accepted operation table. The
state machine records creation, activation, and one terminal transition in
bounded history; terminal states are absorbing. Evidence validation checks
identity, ordering, freshness, and completeness, while capacity overlay uses
the same live/terminal split so a terminal lease stops consuming overlay
capacity once. Concurrent terminal attempts are serialized by the journal
store and only one caller can consume the terminal transition.

`experiments/active-lifecycle` fixes a deterministic clock and inputs, exercises
the full transition matrix, evidence negatives, replay/restart/compaction,
eight-way concurrent completion, and role-group/ledger interactions, and pins
the CSV and summary by SHA-256. Its scope is `claim_grade=false`.

## Capacity ledger and regional fencing

`pkg/capacityledger` is an append-only double-entry book for cards and memory
where each transaction balances per resource, idempotency keys replay safely,
and epoch/plan versions fence stale region mutations. Reservations, settlement,
compensation, release, and quota moves are explicit transitions; reconciliation
reports differences rather than silently repairing them. `pkg/regionalplan`
separates the global planner's ledger authority from local lease authority and
replays duplicate or lost-result deliveries without double spending.

## Role groups and regional plans

`pkg/roleplacement` pairs prefill and decode roles on distinct cards under
declared KV topology constraints, keeps all member capacity held on partial
failure, and requires terminal evidence for the whole group before release or
compensation. `pkg/regionalplan` fences plans by epoch and plan version and
converges partitioned or lost reports through explicit retry or compensation.

## Operator read models and notifications

The panel is a GET-only operator view. It keeps the admission bearer token on
the server, serves role-filtered read models, and redacts bounded diagnostic
records. Local RBAC is a visibility boundary, not a multi-tenant identity
provider. Alert templates and QR confirmation handles keep notification content
credential-free; real Feishu delivery and panel write routes remain behind an
owner-approved activation gate.

## Reproducible evidence

Every active deterministic experiment writes fixed inputs, CSV, summary, and
SHA-256 pins; documentation numbers are reproduced by the experiment commands
or `make demo`. Model and algorithm claims are limited to the observed
deterministic tests and experiments, while real hardware, cluster, HA, and
inference-performance claims remain explicitly unrun or owner-gated in
[open boundaries](open-boundaries.md) and [Project scope](../scope.md).
