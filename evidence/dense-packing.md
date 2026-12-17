# Dense edge packing

## Claim

On a 5,000-pod light-edge trace — one slice per pod, 256/512/1024 MiB, over 80 small cards (4 GiB, eight slices, four cards per node) with a 512 MiB undeclared hold for the first 30 of 140 ticks — the declared-only path makes 8,690 failed startup attempts, while the pre-bind gate and the gate plus score make zero. All three paths eventually start 5,000/5,000. The gate turns failed starts into waiting; the score's Packing term changes peak density only marginally on this fully packed trace (90.9% → 91.1% slice fill).

## Setup

- Deterministic trace from `pkg/replay`; the `dense` scenario in `pkg/scenarios/dense.go` pins the profile: 5,000 pods arrive over 40 ticks, durations 2–10 ticks, tenants cycle 50/30/20, one in 20 pods sensitive, per-card slices 8 and memory 4,096 MiB, hidden hold 512 MiB released at tick 30, gate margin 128 MiB.
- Three admission paths: declared-only (first fit on declared capacity, then a measured startup check), gate (measured free minus margin plus slice feasibility), gate plus score (same, then best score).
- The score runs twice: Packing weight 0 (Baseline) and 0.5.

## Baseline

The baseline is the scored path with the Packing weight set to 0: first-fit over the gate-approved cards. Slice and memory density, cards occupied, and fairness are compared against the Packing=0.5 run on the identical arrival sequence. The declared-only path is the second baseline for startup failures.

## Result

`scenario=dense` (printed by `sim -scenario dense` and by `sim -scenario all`):

```text
scenario=dense pods=5000 cards=80 declared_started=5000 declared_startup_failures=8690 gate_started=5000 gate_startup_failures=0 scored_started=5000 scored_startup_failures=0
dense-fill packing=off slice_peak=90.9% mem_peak=93.3% cards_peak=80 pods_per_card=7.3
dense-fill packing=on slice_peak=91.1% mem_peak=93.5% cards_peak=80 pods_per_card=7.3
dense-fairness packing=off stale=n/a cumulative=0.05pp
dense-fairness packing=on stale=n/a cumulative=0.05pp
```

Reading:

- **Startup failures**: 8,690 on the declared-only path versus 0 on both gated paths. In this trace the hidden hold is what the measured check sees and the declared view does not, so the declared-only path repeatedly binds into an occupancy the measured channel cannot satisfy.
- **Density**: the fleet reaches 91% slice fill and 93% memory fill with all 80 cards occupied. The Packing term adds 0.2 pp of peak slice fill on this profile — the trace is already saturated, so the term's main effect here is placement order, not extra capacity. This is a weak positive, not a headline win.
- **Fairness**: the final ten-tick window has no active pods, so the stale-window share is undefined (`n/a`); cumulative active-memory occupancy stays within 0.05 pp of the 50/30/20 arrival-count target because the tenant mix is constant. This trace is not a fairness test; the earlier 0.00pp stale value was a bind-tick accounting artifact.

The `dense-fill` and `dense-fairness` lines are pinned by `pkg/scenarios/scenarios_test.go` (`TestDenseExactValues`); the `scenario=dense` line is also pinned in `hack/expected-demo.txt` and the two READMEs.

## Boundary

- Synthetic and deterministic. No cluster, no GPU, no wall-clock. The 8,690 failures are modeled admission failures, not real container crashes.
- One fixed profile. A different fleet size, pod-size mix, hold size, or tick budget can change the failure count and the packing delta; do not generalize the 0.2 pp density delta. The [dense-sensitivity](dense-sensitivity.md) sweep varies the card count, hold, and margin: the declared-only failure count reaches zero at 120 cards with a 256 or 512 MiB hold.
- The Packing term scores slices, not memory bytes; on this profile memory is the binding constraint for some cards, so slice-based packing is a coarse signal (see `docs/architecture` scoring notes).
- The trace starts from an empty fleet; no steady-state arrival mix, no preemption, no eviction.
- This is not a comparison against another scheduler and not a production workload.

## Reproduce

```bash
go run ./cmd/gpu-reconcile-scheduler sim -scenario dense
go run ./cmd/gpu-reconcile-scheduler sim -scenario all   # includes the dense line
go test ./pkg/scenarios -run TestDenseExactValues -v
```
