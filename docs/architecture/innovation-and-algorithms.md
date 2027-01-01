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
eight-way concurrent completion, multi-card/node/zone occupancy and catalog
projection, four DRA claim failure rollback arms, and role-group/ledger/
compensation interactions, and pins the CSV and summary by SHA-256. Its scope is
`claim_grade=false`.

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

Panel data views are GET-only and keep the admission bearer token on the
server; they serve role-filtered read models and redact bounded diagnostic
records. Local RBAC is a visibility boundary, not a multi-tenant identity
provider; confirmation requires RBAC by default, with explicit loopback-dev
and loopback-proxy modes and a per-actor POST rate limit. Alert templates and
QR confirmation handles keep notification content credential-free; the pure-Go
deterministic QR encoder emits byte-mode SVG/PNG with fixed geometry and
matrix/render pins.

The narrow authenticated `POST /alerts/confirm` endpoint
validates role, same-origin form, handle/actor/role-bound CSRF token, target
and template preview, and explicit confirmation, then consumes one handle into
an idempotent local outbox (dry-run by default) and appends an audit record.
Same-host CLI and panel processes coordinate through advisory file locks and
reload-before-mutate rules; `alerts dispatch` maps bounded events through
cooldown/silence policy into the dry-run outbox. All other panel routes remain
read-only, and real Feishu delivery remains behind an owner-approved activation
gate. The consolidated six-contribution evidence map is in
[contributions and evidence](contributions-and-evidence.md).

## Deterministic naive versus indexed model

`experiments/active-optimization` compares naive scans with indexed structures
using fixed seeds and counted work units, not wall-clock claims. At catalogue
size 512, pairwise duplicate identity detection performs 130,816 comparisons
versus 1,024 map-index work units while matching production conflict counts; at
120 operation records, full scans perform 2,040 checks versus 600 build plus 540
candidate steps with pages matching `operations.FilterRecords`; across 26 ledger
transactions, linear idempotency lookup performs 351 steps versus 26 build plus
26 lookup steps with replay and conflict results matching the ledger. Property
tests and optional local benchmarks accompany the fixed-hash CSV and summary;
`hack/verify-active-experiments.sh` checks runner, README pins, summary
accounting, columns, negative arms, and evidence classification.

## Reproducible evidence

Every active deterministic experiment writes fixed inputs, CSV, summary, and
SHA-256 pins; documentation numbers are reproduced by the experiment commands
or `make demo`. Model and algorithm claims are limited to the observed
deterministic tests and experiments, while real hardware, cluster, HA, and
inference-performance claims remain explicitly unrun or owner-gated in
[open boundaries](open-boundaries.md) and [Project scope](../scope.md).
