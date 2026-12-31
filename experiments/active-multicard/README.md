# Active multi-card deterministic model experiment

> Status: deterministic model and functional experiment; last updated: 2026-12-31.
>
> This experiment models the single-node two-card path from
> [ADR 0031](../../docs/adr/0031-multicard-dra-claim-and-lease.md) over the
> production `pkg/placement.Planner`, `pkg/reconcile.Gate`,
> `pkg/feasibility.Checker`, and `pkg/lease.EffectiveCard`, with a deterministic
> admission selection wrapper for `max-live-leases-per-card=1` and a controller
> sequence model. It is deterministic model/functional evidence only. It is not
> a DRA API server, admission service, gate controller, kubelet, driver, real
> GPU, or real multi-card result, and it is not claim-grade evidence.

## Question

On one node with two cards, does the shared placement kernel plus a per-card
one-live-lease rule hold the ADR 0031 selection and isolation properties:
pick a feasible card and exact device, reject over-capacity and occupied-card
requests, avoid a risky card, roll back a failed enrollment step without
leaking a live lease, and keep one card's lease from changing another card?

The synthetic DRA API spike in
[evidence/multicard-dra-spike.md](../../evidence/multicard-dra-spike.md) covers
the Kubernetes API shape and exact-selector allocation shape with synthetic
devices. This experiment covers the deterministic decision and accounting
model; neither is real hardware or claim-grade evidence.

## Fixed parameters

| Parameter | Value |
|---|---|
| Seed | 20261231 |
| Trials per scenario | 5 |
| Logical clock | starts at 1,000,000 ms; tick is 1,000 ms |
| Node | `node-a` |
| Cards | `node-a/card-0` and `node-a/card-1`, time-slice form, 2 slices, 4,096 MiB each, fresh measured free 4,096 MiB |
| Devices | `node-a/gpu-0` on card 0 and `node-a/gpu-1` on card 1; healthy, 2 slices, 4,096 MiB |
| Primary pod request | 1 slice, 3,072 MiB |
| Small pod request | 1 slice, 1,024 MiB |
| Gate margin | 256 MiB |
| Telemetry maximum age | 1,000 ms |
| Scoring | interference weight 1, packing weight 1 |
| Admission rule model | `max-live-leases-per-card=1`: remove occupied cards before `Planner.Decide`; the planner still applies the gate, feasibility, lease overlay, scoring, and exact device selection |

The model checks one node and two cards only. Phase 2 (N cards per Pod,
all-or-nothing groups, multi-node, HA) is out of scope and remains an
assumption in ADR 0031. The controller sequence model follows `reserve` →
create exact claim → `bind` → `activate` → remove gate; it does not deploy the
production components and does not call a DRA driver.

## Scenarios

| Scenario | Arms | What is checked |
|---|---|---|
| `two_card_selection` | `balanced_cards` | Two healthy cards; deterministic tie-break picks card 0, `node-a/gpu-0`, and `node-a`; the exact claim identity matches the planned device and card |
| `capacity_limit` | `oversized_request`, `boundary_request` | A 3,841 MiB request is rejected by the measured gate on both cards and creates no lease; a 3,840 MiB request (4,096 − 256 margin) fits exactly and selects card 0 |
| `same_card_one_live_lease` | `one_live_lease_per_card` | Capacity-only planning would place a second small pod on occupied card 0; exact device availability rejects that card; the one-live-lease rule moves the second pod to card 1, and a third pod is rejected with both cards occupied |
| `card_risk_difference` | `stale_card`, `measured_shortfall_card`, `noisy_card` | A stale card and a measured-shortfall card are rejected by the gate and the healthy card is selected; when both pass, a card with sensitive occupancy scores below the quiet card and the quiet card is selected |
| `failure_rollback` | `success`, `claim_create_failure`, `bind_failure`, `activation_failure`, `gate_patch_failure` | The success sequence preserves the gate-removal order; failures retain the gate, abort the unbound pending lease, delete an own unallocated claim only with its observed UID (wrong UID is rejected), leave no live lease and make card 0 selectable again; a gate-patch failure keeps the active lease and retry reuses the same lease without a duplicate |
| `cross_card_isolation` | `active_lease_on_card_zero` | The card 0 lease overlay reduces only card 0's effective free memory; card 1 stays unchanged and receives the second pod; wrong-card release evidence is rejected; correct evidence releases card 0 only, card 1 remains active and occupied, and card 0 becomes selectable with `node-a/gpu-0` again |

Every row records the scenario, arm, trial,
`evidence_class=deterministic_model`, metric, observed and expected counts,
and pass flag. The full matrix is in `active-multicard.csv`; aggregate counts
are in `summary.txt`.

## Results

The checked-in matrix has 6 scenarios, 545 checks, and 0 failures. Selected
summary totals:

```text
rows=545
checks=545
failures=0
selected_card_zero_total=5
capacity_oversized_rejected_total=5
capacity_boundary_admitted_total=5
same_card_raw_capacity_picks_occupied_total=5
same_card_second_avoids_occupied_total=5
same_card_third_rejected_total=5
risk_stale_card_gate_rejected_total=5
risk_shortfall_card_gate_rejected_total=5
risk_noisy_card_avoided_total=5
rollback_gate_retained_total=20
rollback_live_leases_after_total=0
rollback_card_reselectable_total=15
gate_patch_retry_reused_lease_total=5
cross_card_overlay_isolated_total=5
cross_card_wrong_evidence_rejected_total=5
cross_card_release_isolated_total=5
criteria=pass
```

The cross-card invariant is checked through `lease.EffectiveCard`: the active
lease on card 0 subtracts its request from card 0's declared and measured
channels, while card 1's effective card keeps its full free memory and zero
used slices. The one-live-lease model is an explicit admission wrapper around
the production planner; it is not a new admission API.

## Pinned outputs

`active-multicard.csv` and `summary.txt` sit beside the runner, are generated
twice in process and required to be byte-identical, and are hash-pinned by the
package test, provenance locks, and this README:

- `active-multicard.csv`: `0cbfa665eb7ab8d79a9a015cfe690ec2ecc9f4a02871e612e7ab61f76e73e281`
- `summary.txt`: `6947d902465fb25d668190c0d9b812a0771858bff3528a5d566c2607570a5058`

These files are runner-local hash-pinned output and carry no `artifactmeta/v1`
sidecar: this is a new deterministic model artifact verified by its package
test and provenance locks, not a claim-grade dataset. They are not
native Linux claim-grade evidence, and `claim_grade=false` is recorded in
`summary.txt`.

## Reproduce

```bash
go test -count=1 ./experiments/active-multicard
go run ./experiments/active-multicard
go run ./experiments/active-multicard \
  -out experiments/active-multicard/active-multicard.csv \
  -summary experiments/active-multicard/summary.txt
```

`go run ./experiments/active-multicard` writes `active-multicard.csv` and
`summary.txt` in this directory by default. To avoid writing the repository,
use a temporary output directory:

```bash
tmp="$(mktemp -d)"
go run ./experiments/active-multicard \
  -out="$tmp/active-multicard.csv" \
  -summary="$tmp/summary.txt"
rm -rf "$tmp"
```

The test runs the experiment twice, requires identical bytes, checks the
pinned digests and checked-in files, validates the scenario/arm metric totals,
and fails on any failed check.

## Boundary

- This is a deterministic model of one node with two cards and a synthetic
  controller sequence, not a real multi-card or DRA run. No Kubernetes API
  server, admission service, gate controller, webhook, kubelet, DRA driver,
  CDI, CPU/GPU execution, or GPU memory measurement is exercised.
- Card and device identities are synthetic fixture values. `node-a/gpu-0` and
  `node-a/gpu-1` are not real PCI/UUID identities, and the experiment makes
  no NVIDIA DRA, MIG, vGPU, or hardware claim.
- The one-live-lease admission wrapper and the controller sequence/claim
  cleanup logic are deterministic models of the ADR 0031 contract, not new
  production APIs. The production selection, claim builder, gate controller,
  and observer belong to the implementation slices.
- The synthetic kind spike is a separate API-level result with synthetic
  devices and `claim_grade=false`; it does not validate real GPU identity,
  lease activation, admission selection, or claim-grade behavior. Read-only
  panel work is separate deployment/UI work and is not evidence here.
- No phase 2 N-card group result, multi-node placement, HA, or MIG result is
  claimed. The canonical evidence matrix is
  [`docs/scope.md`](../../docs/scope.md#evidence-boundary).
