# Integrated stress: gate, evidence contract, hold-safe planning, and queue ordering

## Claim

On 720 deterministic local simulator runs (3 loads × 2 stress profiles × 20
seeds × 6 arms), the pre-registered H1–H5 are **supported**. Gate arms have
zero `unsafe_memory_accepts`, `stale_accepts`, and `future_accepts` in all 600
gate-arm rows, while `declared_only` has 1,769 memory-unsafe accepts, 2,099
stale accepts, and 938 future-timestamp accepts. Contract arms have zero
`premature_release_violations` and zero `duplicate_rebind_violations` in all
240 contract-arm rows, while every non-contract arm has positive totals for
both (premature: 12,237 / 10,970 / 10,300 / 11,068; duplicate: 9,071 / 6,650 /
4,698 / 6,743). Hold-safe arms have zero `prestart_hold_conflicts` in all 240
hold-safe rows, while the four legacy arms pool 27,484 conflicts. EDF lowers
tight deadline misses from 1,502 to 1,484 (`moderate`) and from 1,661 to 1,644
(`harsh`) against `gate`, at a wait cost (pooled tight waiting 84,291 vs
82,733 pod-ticks; H4). The combined arm preserves every listed safety
guarantee at a cost: capacity held is 34,782,464 vs 17,190,144 MiB-ticks for
`gate`, and completions are 10,021 vs 10,970 (H5).

One pre-registered negative exposure is confirmed: hidden slice occupancy is
invisible to measured telemetry and to the gate, so gate arms still accept
slice-unsafe binds (`unsafe_slice_accepts`: `gate` 1,746; `gate_contract` 507;
`gate_hold_safe` 1,223; `gate_queue` 1,715; combined 660; `declared_only`
3,499). This is an explicit H1c boundary, not a gate safety claim. The base
and repeat CSVs are byte-identical (SHA-256
`781575105e47ce361a31be6128f14fedeace74ed63f479394f0b312061949e62`).

This is one synthetic integration point, not a fleet, real GPU, cluster, or
upstream scheduler measurement.

## Setup

The pre-registration, fixed inputs, trace and telemetry formulas, arm
switches, oracle definitions, metrics, hypotheses, and criteria are in
`experiments/integrated-stress/README.md`.

- Grid: 3 loads (`light` 9 cards / 90 pods; `medium` 6 cards / 120 pods;
  `tight` 4 cards / 160 pods) × 2 stress profiles (`moderate`, `harsh`) × 20
  fixed seeds × 6 arms = 720 runs.
- Cards are heterogeneous by index modulo 3: `small` 2,048 MiB / 4 slices,
  `medium` 4,096 MiB / 8 slices, `large` 6,144 MiB / 6 slices. Pods draw
  256/512/1,024/1,536 MiB, 1 or 2 slices, 2..8 tick durations, and
  deadline offsets 10..16 or 20..30 ticks; every pod is deadline-bearing.
  Every fourth pod has requested lead 2..6 ticks.
- `moderate`: refresh 2 ticks, max age 3,000 ms, margin 256 MiB, sigma 32,
  bias 16, rho 0.5, noise bound 112 MiB, hidden memory max/step 256/32 MiB,
  hidden slices max 1, hold-before 2 ticks, Pod-gone/unprepare evidence delays
  1/2 ticks. `harsh`: refresh 3 ticks, max age 3,000 ms, margin 512 MiB, sigma
  64, bias 32, rho 0.8, noise bound 224 MiB, hidden memory max/step 512/64 MiB,
  hidden slices max 2, hold-before 3 ticks, evidence delays 2/4 ticks.
- All arms share one pod trace per `(load, seed)`, one hidden memory/slice
  schedule per `(load, profile, seed)`, one correlated noise schedule, and one
  fault schedule per refresh tick/card. The gate bound is 3 hidden steps +
  noise bound = 208 MiB under margin 256 (`moderate`) and 416 MiB under margin
  512 (`harsh`).
- Arms: `declared_only` (declared ledger, gate disabled, FIFO, immediate
  release); `gate` (profile gate and legacy feasibility, FIFO, immediate
  release); `gate_contract` (gate plus evidence-gated release); `gate_hold_safe`
  (gate plus `RespectHoldIntervals=true`); `gate_queue` (gate plus EDF
  ordering); `gate_contract_hold_safe_queue` (gate, evidence-gated release,
  hold-interval-aware planning, `StrictHardEnd=true`, EDF).
- Production paths: `reconcile.Gate`, `feasibility.Checker`, `pkg/lease`,
  `pkg/execute` (`Bind`, `Complete`, `CompleteWithEvidence`,
  `RequireTerminalEvidence`), and `reservation.Plan` (delegating to
  `placement.PlanWindows` with `RespectHoldIntervals` / `StrictHardEnd`).
  The simulator oracle tracks true active memory/slices, hidden memory/slices,
  sample age/faults, occupancy intervals, slice-slot evidence, and terminal
  evidence independently of policy reason codes.

## Baseline

`declared_only` is the optimistic baseline (declared ledger only, immediate
release, FIFO). `gate` is the primary gate-only baseline (measured gate,
feasibility, FIFO, legacy hold planning, immediate release). Each mechanism
arm differs from `gate` in one pre-registered switch; the combined arm turns
all three on. All arms in a `(load, stress_profile, seed)` cell use the same
card set, pod trace, hidden schedule, noise draws, and faults.

## Result

Validity checks passed:

- V0: the CSV has 720 data rows plus header, 720 unique
  `(load, stress_profile, seed, arm)` keys, and the exact declared row order.
- V1: every row's card/pod counts, profile parameters, and effective
  `declared_only` zero margin/max-age match the pre-registration.
- V2: all per-row arithmetic identities and bounds hold; there are zero
  `oracle_invariant_violations`, and all wait cells are present with
  `wait_p50_ticks <= wait_p95_ticks`.
- V3: gate arms have zero memory-unsafe/stale/future accepts in every row;
  contract arms have zero premature-release/duplicate-rebind violations;
  hold-safe arms have zero pre-start hold conflicts.
- V4: the oracle is non-vacuous: `declared_only` has positive memory-unsafe
  and stale/future accepts; every non-contract arm has positive premature
  releases and duplicate rebinds; non-hold-safe arms have positive pre-start
  conflicts; contract arms have positive evidence-held capacity; every gate
  arm has positive hidden-slice unsafe accepts; every arm has started pods and
  deadline misses; the grid has positive waiting.
- V5: production gate, feasibility, lease, executor, and reservation paths are
  used; no wall-clock value enters the CSV.
- V6: the two sequential runs produce byte-identical CSVs, and the checked-in
  base and repeat files are byte-identical with SHA-256
  `781575105e47ce361a31be6128f14fedeace74ed63f479394f0b312061949e62`.

Frozen verdicts:

| Hypothesis | Criterion | Observed | Verdict |
|---|---|---|---|
| H1 | gate arms zero memory-unsafe/stale/future accepts; declared_only positive on both; H1c hidden-slice exposure positive | 600 gate-arm rows all 0/0/0; declared_only 1,769 memory-unsafe, 2,099 stale, 938 future; H1c gate slice totals 1,746 / 507 / 1,223 / 1,715 / 660 vs declared_only 3,499 | supported (H1c negative exposure confirmed) |
| H2 | contract arms zero premature-release and duplicate-rebind violations; every non-contract positive premature and at least one positive duplicate | 240 contract-arm rows all 0/0; non-contract premature 12,237 / 10,970 / 10,300 / 11,068; duplicate 9,071 / 6,650 / 4,698 / 6,743 | supported |
| H3 | hold-safe arms zero pre-start conflicts; pooled legacy conflicts > 0 | 240 hold-safe rows all 0; legacy pooled 27,484 (`declared_only` 7,311; `gate` 7,220; `gate_contract` 5,670; `gate_queue` 7,283) | supported |
| H4 | tight deadline misses `gate_queue <= gate` in both profiles with strict improvement in at least one; pooled tight waiting `gate_queue >= gate` | deadline misses moderate 1,484 vs 1,502; harsh 1,644 vs 1,661; pooled tight waiting 84,291 vs 82,733; paired deadline 22/0/18, paired waiting 14/0/26 | supported (wait cost paid) |
| H5 | combined arm zero in all six safety columns; pooled capacity held > `gate` and pooled completed <= `gate` | 120 combined rows zero unsafe-memory/stale/future/premature/duplicate/conflict; capacity held 34,782,464 vs 17,190,144; completed 10,021 vs 10,970; paired capacity held 120/0/0, completed 3/23/94 | supported (capacity/completion trade-off paid) |

Kept negative, structural, and cost results:

- **H1c is a real limit, not a rounding artefact.** The gate checks the
  measured memory channel and declared slices; hidden slice occupancy is not
  in measured telemetry. Every gate arm has positive `unsafe_slice_accepts`
  and `unsafe_slice_card_ticks` (total slice-unsafe card-ticks: `gate` 3,450;
  `gate_contract` 1,242; `gate_hold_safe` 2,363; `gate_queue` 3,485; combined
  1,563; `declared_only` 6,363). H1's memory/freshness claim is supported, but
  the gate is not slice-safe under this hidden channel.
- **Completion equals started in every row.** All pods have deadlines at most
  tick 49 and the planner enforces end at or before each deadline within the
  60-tick horizon, so every started pod completes by its deadline and
  `deadline_misses` equals `deadline_rejections` in every row. The completion
  and deadline endpoints therefore measure admission/start capability, not
  late-running or post-horizon pods.
- **EDF pays a wait cost and mixed utilization.** `gate_queue` reduces tight
  deadline misses by 18 (`moderate`) and 17 (`harsh`) pods across 20 seeds,
  but its tight pooled `waiting_pod_ticks` is 1,558 higher than `gate`
  (84,291 vs 82,733; paired 14/0/26). Tight utilization is mixed (35.565% vs
  36.091% moderate; 31.695% vs 31.521% harsh), and tight capacity held is mixed
  (2,953,216 vs 2,884,608 moderate; 4,016,640 vs 4,026,880 harsh).
- **`gate_contract` is costly on its own.** Evidence-gated release raises
  total `capacity_held_mib_ticks` to 40,376,832 (21,092,864 evidence-held) and
  lowers completions to 9,251 (deadline misses 5,549, waiting 150,717
  pod-ticks, tight utilization 26.375%/18.909%). Contract safety is not free.
- **Hold-safe planning is conservative.** `gate_hold_safe` eliminates all
  pre-start conflicts but starts 10,300 pods vs `gate`'s 10,970, with 4,500
  deadline misses vs 3,830, waiting 133,105 vs 116,089, and lower capacity
  held (13,952,256 vs 17,190,144) because delayed/later holds are smaller.
- **The combined arm pays both costs.** It holds every guarantee but completes
  10,021 pods vs `gate`'s 10,970, has 4,779 deadline misses vs 3,830, waits
  161,509 pod-ticks vs 116,089, and has lower tight utilization (27.879% /
  18.167% vs 36.091% / 31.521%). Its paired comparison with `gate` is 120/0/0
  worse on capacity held and 3/23/94 worse on completed.
- **`declared_only` looks attractive only because it is unsafe.** It starts
  and completes 12,237 pods with 2,563 deadline misses, but records 1,769
  memory-unsafe accepts, 3,037 stale/future accepts, 3,611 memory-unsafe
  card-ticks, and 6,363 slice-unsafe card-ticks.

Arm totals over all 120 runs per arm (counts are exact sums; numbers copied
from `experiments/integrated-stress/data/integrated-stress.csv`):

| Arm | Started | Completed | Deadline misses | Unsafe memory | Unsafe slice | Stale | Future | Prestart conflicts | Premature release | Duplicate rebind | Capacity held MiB-ticks | Evidence held MiB-ticks | Activation rejects | Bind failures |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| `declared_only` | 12237 | 12237 | 2563 | 1769 | 3499 | 2099 | 938 | 7311 | 12237 | 9071 | 16082176 | 0 | 0 | 0 |
| `gate` | 10970 | 10970 | 3830 | 0 | 1746 | 0 | 0 | 7220 | 10970 | 6650 | 17190144 | 0 | 2280 | 0 |
| `gate_contract` | 9251 | 9251 | 5549 | 0 | 507 | 0 | 0 | 5670 | 0 | 0 | 40376832 | 21092864 | 5227 | 0 |
| `gate_hold_safe` | 10300 | 10300 | 4500 | 0 | 1223 | 0 | 0 | 0 | 10300 | 4698 | 13952256 | 0 | 1826 | 0 |
| `gate_queue` | 11068 | 11068 | 3732 | 0 | 1715 | 0 | 0 | 7283 | 11068 | 6743 | 17318912 | 0 | 2322 | 0 |
| `gate_contract_hold_safe_queue` | 10021 | 10021 | 4779 | 0 | 660 | 0 | 0 | 0 | 0 | 0 | 34782464 | 22582272 | 2029 | 0 |

All 12 cells × 6 arms — safety and lifecycle, counts are sums over the 20
seeds:

| Load | Profile | Arm | Started | Completed | Deadline misses | Unsafe memory | Unsafe slice | Stale | Future | Prestart conflicts | Premature release | Duplicate rebind | Capacity held MiB-ticks | Evidence held MiB-ticks |
|---|---|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| `light` | `moderate` | `declared_only` | 1784 | 1784 | 16 | 149 | 359 | 319 | 132 | 199 | 1784 | 959 | 727040 | 0 |
| `light` | `moderate` | `gate` | 1781 | 1781 | 19 | 0 | 219 | 0 | 0 | 191 | 1781 | 825 | 746240 | 0 |
| `light` | `moderate` | `gate_contract` | 1768 | 1768 | 32 | 0 | 118 | 0 | 0 | 357 | 0 | 0 | 4271360 | 2899456 |
| `light` | `moderate` | `gate_hold_safe` | 1782 | 1782 | 18 | 0 | 226 | 0 | 0 | 0 | 1782 | 752 | 825856 | 0 |
| `light` | `moderate` | `gate_queue` | 1777 | 1777 | 23 | 0 | 234 | 0 | 0 | 180 | 1777 | 811 | 760064 | 0 |
| `light` | `moderate` | `gate_contract_hold_safe_queue` | 1779 | 1779 | 21 | 0 | 101 | 0 | 0 | 0 | 0 | 0 | 4119552 | 2925568 |
| `light` | `harsh` | `declared_only` | 1784 | 1784 | 16 | 185 | 533 | 324 | 146 | 254 | 1784 | 1138 | 1007360 | 0 |
| `light` | `harsh` | `gate` | 1779 | 1779 | 21 | 0 | 341 | 0 | 0 | 378 | 1779 | 1044 | 1309696 | 0 |
| `light` | `harsh` | `gate_contract` | 1668 | 1668 | 132 | 0 | 126 | 0 | 0 | 669 | 0 | 0 | 8911872 | 5358592 |
| `light` | `harsh` | `gate_hold_safe` | 1772 | 1772 | 28 | 0 | 304 | 0 | 0 | 0 | 1772 | 1009 | 1838080 | 0 |
| `light` | `harsh` | `gate_queue` | 1783 | 1783 | 17 | 0 | 366 | 0 | 0 | 369 | 1783 | 1050 | 1303040 | 0 |
| `light` | `harsh` | `gate_contract_hold_safe_queue` | 1739 | 1739 | 61 | 0 | 128 | 0 | 0 | 0 | 0 | 0 | 7952384 | 5686272 |
| `medium` | `moderate` | `declared_only` | 2305 | 2305 | 95 | 293 | 549 | 407 | 173 | 1654 | 2305 | 1727 | 2883840 | 0 |
| `medium` | `moderate` | `gate` | 2133 | 2133 | 267 | 0 | 276 | 0 | 0 | 1810 | 2133 | 1272 | 3336192 | 0 |
| `medium` | `moderate` | `gate_contract` | 1816 | 1816 | 584 | 0 | 56 | 0 | 0 | 1389 | 0 | 0 | 6393600 | 2923520 |
| `medium` | `moderate` | `gate_hold_safe` | 1980 | 1980 | 420 | 0 | 152 | 0 | 0 | 0 | 1980 | 634 | 2757888 | 0 |
| `medium` | `moderate` | `gate_queue` | 2154 | 2154 | 246 | 0 | 258 | 0 | 0 | 1796 | 2154 | 1277 | 3380224 | 0 |
| `medium` | `moderate` | `gate_contract_hold_safe_queue` | 2048 | 2048 | 352 | 0 | 107 | 0 | 0 | 0 | 0 | 0 | 5508096 | 3278336 |
| `medium` | `harsh` | `declared_only` | 2298 | 2298 | 102 | 398 | 807 | 373 | 171 | 1716 | 2298 | 1820 | 4091392 | 0 |
| `medium` | `harsh` | `gate` | 2040 | 2040 | 360 | 0 | 399 | 0 | 0 | 1795 | 2040 | 1406 | 4886528 | 0 |
| `medium` | `harsh` | `gate_contract` | 1548 | 1548 | 852 | 0 | 88 | 0 | 0 | 1056 | 0 | 0 | 9341952 | 4756480 |
| `medium` | `harsh` | `gate_hold_safe` | 1803 | 1803 | 597 | 0 | 212 | 0 | 0 | 0 | 1803 | 1002 | 3703040 | 0 |
| `medium` | `harsh` | `gate_queue` | 2082 | 2082 | 318 | 0 | 372 | 0 | 0 | 1798 | 2082 | 1468 | 4905728 | 0 |
| `medium` | `harsh` | `gate_contract_hold_safe_queue` | 1682 | 1682 | 718 | 0 | 121 | 0 | 0 | 0 | 0 | 0 | 7729408 | 5074944 |
| `tight` | `moderate` | `declared_only` | 2035 | 2035 | 1165 | 299 | 483 | 366 | 140 | 1736 | 2035 | 1683 | 2965248 | 0 |
| `tight` | `moderate` | `gate` | 1698 | 1698 | 1502 | 0 | 214 | 0 | 0 | 1598 | 1698 | 1032 | 2884608 | 0 |
| `tight` | `moderate` | `gate_contract` | 1388 | 1388 | 1812 | 0 | 57 | 0 | 0 | 1218 | 0 | 0 | 4884480 | 2106368 |
| `tight` | `moderate` | `gate_hold_safe` | 1570 | 1570 | 1630 | 0 | 139 | 0 | 0 | 0 | 1570 | 498 | 2210304 | 0 |
| `tight` | `moderate` | `gate_queue` | 1716 | 1716 | 1484 | 0 | 197 | 0 | 0 | 1639 | 1716 | 1033 | 2953216 | 0 |
| `tight` | `moderate` | `gate_contract_hold_safe_queue` | 1578 | 1578 | 1622 | 0 | 97 | 0 | 0 | 0 | 0 | 0 | 4243200 | 2361856 |
| `tight` | `harsh` | `declared_only` | 2031 | 2031 | 1169 | 445 | 768 | 310 | 176 | 1752 | 2031 | 1744 | 4407296 | 0 |
| `tight` | `harsh` | `gate` | 1539 | 1539 | 1661 | 0 | 297 | 0 | 0 | 1448 | 1539 | 1071 | 4026880 | 0 |
| `tight` | `harsh` | `gate_contract` | 1063 | 1063 | 2137 | 0 | 62 | 0 | 0 | 981 | 0 | 0 | 6573568 | 3048448 |
| `tight` | `harsh` | `gate_hold_safe` | 1393 | 1393 | 1807 | 0 | 190 | 0 | 0 | 0 | 1393 | 803 | 2617088 | 0 |
| `tight` | `harsh` | `gate_queue` | 1556 | 1556 | 1644 | 0 | 288 | 0 | 0 | 1501 | 1556 | 1104 | 4016640 | 0 |
| `tight` | `harsh` | `gate_contract_hold_safe_queue` | 1195 | 1195 | 2005 | 0 | 106 | 0 | 0 | 0 | 0 | 0 | 5229824 | 3255296 |

All 12 cells × 6 arms — cost metrics, wait percentiles and utilization are
means over the 20 seeds; counts and capacity integrals are sums over the 20
seeds:

| Load | Profile | Arm | Wait p50 | Wait p95 | Waiting pod-ticks | Utilization % | Idle gap MiB-ticks | Prestart hold MiB-ticks | Capacity held MiB-ticks | Activation gate rejects |
|---|---|---|---:|---:|---:|---:|---:|---:|---:|---:|
| `light` | `moderate` | `declared_only` | 0.000 | 5.200 | 1926 | 16.476 | 34962976 | 727040 | 727040 | 0 |
| `light` | `moderate` | `gate` | 0.000 | 5.300 | 2069 | 16.440 | 34869536 | 746240 | 746240 | 108 |
| `light` | `moderate` | `gate_contract` | 0.150 | 5.700 | 3199 | 16.216 | 31619616 | 1371904 | 4271360 | 469 |
| `light` | `moderate` | `gate_hold_safe` | 0.000 | 5.350 | 2206 | 16.447 | 34758560 | 825856 | 825856 | 125 |
| `light` | `moderate` | `gate_queue` | 0.000 | 5.400 | 2134 | 16.385 | 34882720 | 760064 | 760064 | 137 |
| `light` | `moderate` | `gate_contract_hold_safe_queue` | 0.000 | 9.300 | 4489 | 16.409 | 31547712 | 1193984 | 4119552 | 188 |
| `light` | `harsh` | `declared_only` | 0.000 | 5.200 | 1926 | 16.476 | 33437568 | 1007360 | 1007360 | 0 |
| `light` | `harsh` | `gate` | 0.000 | 5.450 | 2374 | 16.389 | 33051712 | 1309696 | 1309696 | 174 |
| `light` | `harsh` | `gate_contract` | 3.400 | 10.000 | 7755 | 14.688 | 26826048 | 3553280 | 8911872 | 951 |
| `light` | `harsh` | `gate_hold_safe` | 0.000 | 5.900 | 3335 | 16.239 | 32465920 | 1838080 | 1838080 | 202 |
| `light` | `harsh` | `gate_queue` | 0.000 | 5.500 | 2336 | 16.473 | 33003008 | 1303040 | 1303040 | 172 |
| `light` | `harsh` | `gate_contract_hold_safe_queue` | 2.200 | 15.900 | 9495 | 15.818 | 26653184 | 2266112 | 7952384 | 329 |
| `medium` | `moderate` | `declared_only` | 3.350 | 5.650 | 7719 | 31.352 | 17920096 | 2883840 | 2883840 | 0 |
| `medium` | `moderate` | `gate` | 4.800 | 10.800 | 13143 | 28.620 | 17629312 | 3336192 | 3336192 | 512 |
| `medium` | `moderate` | `gate_contract` | 6.400 | 16.300 | 20281 | 23.003 | 16138848 | 3470080 | 6393600 | 1002 |
| `medium` | `moderate` | `gate_hold_safe` | 6.250 | 14.150 | 17665 | 25.411 | 18345472 | 2757888 | 2757888 | 428 |
| `medium` | `moderate` | `gate_queue` | 4.950 | 11.600 | 13755 | 28.681 | 17561952 | 3380224 | 3380224 | 517 |
| `medium` | `moderate` | `gate_contract_hold_safe_queue` | 6.650 | 20.450 | 21948 | 25.871 | 15749920 | 2229760 | 5508096 | 293 |
| `medium` | `harsh` | `declared_only` | 3.400 | 5.800 | 7873 | 31.289 | 16877312 | 4091392 | 4091392 | 0 |
| `medium` | `harsh` | `gate` | 5.700 | 12.900 | 15770 | 26.833 | 16185856 | 4886528 | 4886528 | 590 |
| `medium` | `harsh` | `gate_contract` | 8.350 | 19.650 | 25714 | 18.198 | 13878272 | 4585472 | 9341952 | 1101 |
| `medium` | `harsh` | `gate_hold_safe` | 7.700 | 16.500 | 21500 | 22.531 | 17323456 | 3703040 | 3703040 | 432 |
| `medium` | `harsh` | `gate_queue` | 5.700 | 13.500 | 15855 | 27.464 | 15998464 | 4905728 | 4905728 | 557 |
| `medium` | `harsh` | `gate_contract_hold_safe_queue` | 7.300 | 22.350 | 28040 | 19.075 | 14574016 | 2654464 | 7729408 | 479 |
| `tight` | `moderate` | `declared_only` | 9.850 | 15.150 | 33286 | 45.710 | 7494336 | 2965248 | 2965248 | 0 |
| `tight` | `moderate` | `gate` | 11.000 | 18.900 | 40123 | 36.091 | 8171904 | 2884608 | 2884608 | 427 |
| `tight` | `moderate` | `gate_contract` | 11.450 | 21.200 | 44867 | 26.375 | 7794048 | 2778112 | 4884480 | 854 |
| `tight` | `moderate` | `gate_hold_safe` | 11.800 | 20.450 | 42966 | 30.905 | 9047872 | 2210304 | 2210304 | 335 |
| `tight` | `moderate` | `gate_queue` | 11.300 | 19.550 | 40907 | 35.565 | 8208704 | 2953216 | 2953216 | 472 |
| `tight` | `moderate` | `gate_contract_hold_safe_queue` | 11.600 | 23.850 | 47054 | 27.879 | 7903168 | 1881344 | 4243200 | 296 |
| `tight` | `harsh` | `declared_only` | 9.800 | 15.050 | 33356 | 45.612 | 6865408 | 4407296 | 4407296 | 0 |
| `tight` | `harsh` | `gate` | 12.150 | 20.050 | 42610 | 31.521 | 7430848 | 4026880 | 4026880 | 469 |
| `tight` | `harsh` | `gate_contract` | 12.500 | 22.600 | 48901 | 18.909 | 6846848 | 3525120 | 6573568 | 850 |
| `tight` | `harsh` | `gate_hold_safe` | 12.100 | 21.850 | 45433 | 25.321 | 8972800 | 2617088 | 2617088 | 304 |
| `tight` | `harsh` | `gate_queue` | 11.750 | 20.150 | 43384 | 31.695 | 7417600 | 4016640 | 4016640 | 467 |
| `tight` | `harsh` | `gate_contract_hold_safe_queue` | 10.750 | 23.800 | 50483 | 18.167 | 7817472 | 1974528 | 5229824 | 444 |

The full 720-row raw CSV and byte-identical repeat CSV are in
`experiments/integrated-stress/data/`.

## Boundary

- One deterministic synthetic integration point with logical ticks; no wall
  clock, network, cluster, real GPU, MIG, fleet, or upstream scheduler
  measurement.
- Hidden slice occupancy is invisible to the declared ledger, measured
  telemetry, and the gate. The positive `unsafe_slice_accepts` and
  `unsafe_slice_card_ticks` in gate arms are a real limit of the tested
  contract, not a defect of the oracle.
- Hidden memory and hidden slice schedules are bounded correlated random walks;
  noise is a bounded clipped AR(1) draw; sample faults and evidence delays are
  fixed deterministic schedules. Other distributions, card mixtures, delays,
  or margins can change verdicts.
- Reservation planning is the production `reservation.Plan` /
  `placement.PlanWindows` kernel on tick-aligned inventory, live lease
  projections, and planned commitments. Activation revalidates gate and
  feasibility for gate arms; future telemetry evolution is not predicted
  beyond the sample-age bound. Strict hard end applies to active lease
  projections in the combined arm.
- The evidence contract uses the production `pkg/lease` and `pkg/execute`
  opt-in paths, not Kubernetes, etcd, multi-host HA, real device unprepare, or
  DRA driver lifecycle.
- All arms share one queueing and planning kernel; the result is a mechanism
  comparison on one integration point, not an optimality or production
  readiness claim.
- The runner does not write sidecars; the checked-in `artifactmeta/v1`
  sidecars beside the frozen CSVs record source commit
  `3d155e860e4fc1a501b71b7a314136954368dcda` with a clean working tree,
  generated 2026-12-21T06:59:07Z and 2026-12-21T06:59:08Z.

## Reproduce

```bash
go run ./experiments/integrated-stress \
  -out experiments/integrated-stress/data/integrated-stress.csv
go run ./experiments/integrated-stress \
  -out experiments/integrated-stress/data/integrated-stress-repeat.csv
sha256sum experiments/integrated-stress/data/integrated-stress.csv \
  experiments/integrated-stress/data/integrated-stress-repeat.csv
go test -race -count=1 ./experiments/integrated-stress
go vet ./experiments/integrated-stress
```

Run the two passes sequentially with no other CPU-heavy work. Expected: 720
data rows, both CSVs SHA-256
`781575105e47ce361a31be6128f14fedeace74ed63f479394f0b312061949e62`, and
the pinned tests PASS.
