# Active negative results ledger

> Status: index of negative findings ｜ last updated: 2026-12-21.
>
> This page collects results that did not meet their pre-registered criteria or
> expose a careful boundary. They remain part of the active evidence and get the
> same space as positive claims. Each entry links the full page and the test
> that keeps the result from drifting.

| Area | Negative or bounded result | Full page | Pinned by |
|---|---|---|---|
| Dense sensitivity | The pre-registered H1a floor (24/27) was not met; packing differences are small and directionally mixed | [dense-sensitivity](../../evidence/dense-sensitivity.md) | `TestFrozenCriteria` in the experiment |
| Dense capacity | Shortfall criteria H2 and H3 were not met; margin 64 vs 256 leaves starts identical | [dense-capacity](../../evidence/dense-capacity.md) | `TestFrozenCriteria` in the experiment |
| Comparison matrix | Tight-load gate arms have more deadline misses than declared (64.55-65.85 vs 21.35); completion is equal | [comparison-matrix](../../evidence/comparison-matrix.md) | `TestFrozenCriteria` in the experiment |
| Telemetry noise | Margin-band accepts (18.59% at σ=64, margin 128) are a cost of the margin; synthetic independent noise only | [telemetry-noise](../../evidence/telemetry-noise.md) | `TestFrozenCriteria` in the experiment |
| Trust check | Collusion and in-tolerance false reports are not detected; check is opt-in | [trust-check](../../evidence/trust-check.md) | `TestGateDoesNotCompareChannels` |
| Ledger wiring | H1 fairness improvement was not supported: the retired endpoint metric was identical (0.839 pp tight), and the new pre-registered per-tick active-occupancy metric is worse for the ledger (10.714 vs 5.681 pp tight; H1' not supported) | [ledger-wiring](../../evidence/ledger-wiring.md) | `TestFrozenCriteria` in the experiment |
| Trace replay | Final stale window has no active pods (undefined n/a); cumulative occupancy fairness deviates 3.20 pp on the fixed trace | [trace-replay](../../evidence/trace-replay.md) | replay tests |
| Real-gap anchors | Single-card platform only; no fleet/production false-OOM claim | [real-gap-anchor](../../evidence/real-gap-anchor.md), [re-measurement](../../evidence/real-gap-remeasurement.md) | anchor tests |
| Scale 10k | Single-process Windows probe; ample-capacity trace; not a production SLA or fleet result | [scale-10k](../../evidence/scale-10k.md) | `TestFrozenCriteria` in the experiment |
| Security scan | External scan incomplete (`scanner_enobufs`); no certification claim | [scan-limitations](../security/scan-limitations.md) | status guard / document check |
| Upstream comparison | No same-workload upstream run; result table remains empty | [upstream](../comparisons/upstream.md) | provenance/CI policy |
| Contract model | Bounded abstract check only; mutants are constructed negative controls, not candidate designs or incident rates; the planner's pre-start hold-interval disjointness is not asserted by its conformance test | [contract-model](../../evidence/contract-model.md) | `TestFrozenCriteria` in the experiment |
| Gap sweep | H5 completion non-worse and H6 deadline-miss non-worse not supported (gate 9/60 and gate_scored 11/60 completion violations; tight/gap20/margin256 gate completes 10,778 vs declared 11,519 with 4,314 vs 3,441 misses); margin-band rejects are a real cost | [gap-sweep](../../evidence/gap-sweep.md) | `TestFrozenCriteria` in the experiment |
| Risk & weight sensitivity | `MaxAgeMillis=0` admits expired samples in all 32 off/expired cells (141,732 total); tight-load base weights have the lowest mean deadline misses (64.55), while packing/gap-heavy sets are 65.05-66.75; gap weight is inert on the uniform-gap profile | [gate-sensitivity](../../evidence/gate-sensitivity.md) | `TestFrozenCriteria` in the experiment |
| Recovery comparison | Modeled post-hoc reclaim cuts unsafe card-ticks only modestly (heavy 15.25 vs 15.85) at completion/deadline cost; gate and gate_contract wait longer and complete fewer heavy pods; gate_contract utilization falls to 64.703% vs 94.055% declared; posthoc is not the original Ghost-Occupancy implementation | [recovery-comparison](../../evidence/recovery-comparison.md) | `TestFrozenCriteria` in the experiment |
| Reservation ablation | One worse seed pair, 19/27 tied backfill cells, and flat 10-minute-duration cells remain; planner's own pre-start hold interval may overlap an earlier booking window and is not asserted conflict-free | [reservation-ablation](../../evidence/reservation-ablation.md) | `TestFrozenCriteria` in the experiment |
| Contract model v2 | Bounded abstract models only (1,322 contract states); mutants are constructed negative controls; progress model assumes honest progress; not a machine proof or release check | [contract-model-v2](../../evidence/contract-model-v2.md) | `TestFrozenCriteria` in the experiment |
| Deadline/queue policy | H1 protected-front did not reduce head-of-line ticks/deadlines (only 11/1,200 rows had HoL, max 1 tick); H4 negative; aging/EDF reduce deadline misses but increase wait/JCT and gang tenant deviation | [deadline-queue](../../evidence/deadline-queue.md) | `TestFrozenCriteria` in the experiment |
| Telemetry queue | H4c not supported (all pods start within 60 ticks; no margin start difference); `MaxAgeMillis=0` accepts expired samples; adaptive margin and wait-fresh trade safety for wait/margin-band rejects | [telemetry-queue](../../evidence/telemetry-queue.md) | `TestFrozenCriteria` in the experiment |
| Duration fairness | H1 not supported: tight/long-hetero FIFO 4.132 vs memory 5.425, estimate 4.889, accrual 6.832 pp; H2 completion-window improvement for estimate/accrual is retained but worst-tenant wait rises; non-target cells tie or worsen | [duration-fairness](../../evidence/duration-fairness.md) | `TestFrozenCriteria` in the experiment |
| Hold-safe planning | Current has 6,522 pre-start conflicts and 3,918 acquisition conflicts; hold-safe removes them but costs heavily: only 1/108 cost cells meets the frozen tolerance, fewer placed (239 vs 361 summed means), more rejections (193 vs 71), deadline misses (158.85 vs 71), and wait; no-carry control shows 2,322 duplicate replan conflicts | [hold-safe](../../evidence/hold-safe.md) | `TestFrozenCriteria` in the experiment |
| Lifecycle evidence | Strict evidence removes 1,320 premature-release and 457 duplicate-rebind legacy violations but holds capacity/adds wait: completed 516 vs 720, capacity-held 4,426 ticks; pending probes stay legacy (240/240); strict depends on truthful caller evidence | [lifecycle-evidence](../../evidence/lifecycle-evidence.md) | `TestFrozenCriteria` in the experiment |
| Binding freshness | `RequireFreshActivation` rejects 1,440/1,440 stale/shortfall/infeasible attempts but causes wait/deadline cost (696/1,440 misses under retry); hidden slice 12/12 fail-open admitted; no measured slice channel | [binding-freshness](../../evidence/binding-freshness.md) | `TestFrozenCriteria` in the experiment |
| Integrated stress | Single synthetic integration point: hidden slice remains fail-open (gate arms positive slice-unsafe accepts); contract arm holds more capacity and completes fewer pods (10,021 vs 10,970); EDF raises tight waiting despite lower misses; not a fleet/real-GPU result | [integrated-stress](../../evidence/integrated-stress.md) | `TestFrozenCriteria` in the experiment |

## Why this page exists

A supported mechanism can fail a criterion or carry a visible cost. The active
repository reports both without turning an exploratory difference into a win.
New negative results should be added here when an evidence page records one.
Archive-only weakness ledgers at `docs/design/competitive-weakness-ledger.md` in
`gpu-sched-helper@6e7bbd63` are a reading reference only, not active evidence.
