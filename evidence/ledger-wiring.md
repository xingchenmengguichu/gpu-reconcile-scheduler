# Weighted service-ledger admission ordering

## Claim

Wiring the weighted `pkg/ledger.ServiceLedger` into pending-pod admission
ordering **did not reduce** active per-tick occupancy share deviation in the
2026-12-17 pre-registered rerun: H1' is **not supported**, and the ledger arm is
worse than FIFO in `tight` (mean 10.714 pp vs 5.681 pp; paired 0 better / 0
ties / 20 worse) and `medium` (9.061 vs 5.255 pp; 1/0/19), with identical
values in `light` (6.359 pp each; 0/20/0). The original endpoint metric
(`cum_share_dev_pp`) was structurally insensitive to ordering because every
offered pod completes within the horizon, so its original H1 result (0.839 pp
in both tight arms, not supported) is retired and retained as history.
Completion is full in every arm and load (H2 supported): 500/500 in `light` and
1,000/1,000 in `medium` and `tight`. Both passes and their checked-in repeat
files are byte-identical (H3 supported). Exploratory results show small, mixed
ordering effects: in `tight`, the ledger arm has marginally fewer deadline
misses (mean 64.50 vs 65.05) and lower JCT p50 (17.85 vs 18.15), but a slightly
higher JCT p95 (31.20 vs 31.15).

## Setup

The experiment is pre-registered in `experiments/ledger-wiring/README.md`,
including a post-data addendum dated 2026-12-17 that fixes the `Decay()`
call-site bug, replaces the fairness metric, and defines H1' before the rerun.
It is a simulator trace of two admission orderings using the same shared
`replay.Decide("scored", ...)` card choice and `Executor.Bind`; only pending
order changes.

- Loads: `light` 80 cards / 500 pods / 256 MiB hold; `medium` 40 cards /
  1,000 pods / 512 MiB hold; `tight` 20 cards / 1,000 pods / 512 MiB hold.
- Fixed inputs: 4,096 MiB cards, 8 slices, 8 cards per node, 1-slice pods,
  256/512/1,024 MiB sizes, 50/30/20 tenant plan (`a`/`b`/`c`), ledger weights
  5/3/2, half-life 10 ticks, service units = admitted pod MiB, sensitive every
  10 pods, 60 ticks, arrival through tick 20, hidden hold 10 ticks, gate
  margin 128 MiB, deadline arrival + 30, seeds 1..20. The original
  pre-registration listed a 20-tick stale window, but the runner never reads a
  stale window; the unused input was removed from this page and the README.
- Arms: `fifo` (arrival order) and `service_ledger` (decay once per tick even
  when no pods are pending, `ServiceLedger.Order`, then
  `Observe(tenant, pod.MemoryMiB)` per admission).
- New fairness metric (`active_share_dev_pp`): at the end of each tick after
  completions and admissions, compute active admitted-memory occupancy per
  tenant and the maximum absolute deviation in percentage points from the
  50/30/20 target; average that per-tick deviation over ticks with at least one
  active pod. The target is the tenant plan's arrival-count share (five `a`,
  three `b`, two `c` per ten pods), while the measured quantity is active
  memory occupancy in MiB.
- 3 loads × 20 seeds × 2 arms = 120 runs.

## Baseline

`fifo` is the arrival-order baseline. Both arms use the same trace, card set,
gate, feasibility, scoring, and bind path; the ledger arm only reorders
pending pods by tenant.

## Result

**Original H1 (endpoint `cum_share_dev_pp`, retired): not supported.** In
`tight`, both arms had mean `cum_share_dev_pp` 0.839 (paired 0/20/0; identical
on every seed), and the same in `medium` (0.839) and `light` (1.053). Because
every offered pod completes within the horizon, endpoint cumulative memory
share is fixed by the tenant plan and ordering cannot change it; the metric was
structurally unfalsifiable for this question. The result is retained here as
the original pre-registration outcome and is not replaced by an exploratory
metric.

**H1' (active per-tick occupancy deviation, pre-registered in the addendum):
not supported.** In `tight`, `fifo` has mean 5.681 pp (95% bootstrap CI
5.296-6.077) and `service_ledger` 10.714 pp (10.196-11.270), paired 0 better /
0 ties / 20 worse; the ledger arm is 5.033 pp worse, far from the required
0.5 pp improvement. `medium` shows the same direction (fifo 5.255 vs ledger
9.061; 1/0/19). In `light`, both arms are 6.359 pp (0/20/0). This is a negative
result, kept in the result rather than replaced by an exploratory metric.

**H2 (completion): supported.** Every arm starts and completes every offered
pod: 500/500 in `light`, 1,000/1,000 in `medium`, 1,000/1,000 in `tight`;
`completed` paired direction is 0 better / 20 ties / 0 worse in every load.

**H3 (determinism): supported.** Raw and summary SHA-256:
`98a9245aa1ae44d71688dc6ee168fb921bd917a4c23c2f3ac1f29a7b4ca548cb` and
`d385dfc76ab9ced7656b281a57b93717d49db9d48ad13c5d5b4f49dfcb028d64`.
Both runs and their checked-in repeat files produced identical bytes.

**H4 (exploratory, no threshold).**

| Load | Arm | Started | Completed | Deadline misses | JCT p50 | JCT p95 | Active dev pp |
|---|---|---:|---:|---:|---:|---:|---:|
| `light` | `fifo` | 500 | 500 | 0 | 6.00 | 10.00 | 6.359 |
| `light` | `service_ledger` | 500 | 500 | 0 | 6.00 | 10.00 | 6.359 |
| `medium` | `fifo` | 1,000 | 1,000 | 0 | 7.45 | 12.05 | 5.255 |
| `medium` | `service_ledger` | 1,000 | 1,000 | 0 | 7.40 | 12.20 | 9.061 |
| `tight` | `fifo` | 1,000 | 1,000 | 65.05 | 18.15 | 31.15 | 5.681 |
| `tight` | `service_ledger` | 1,000 | 1,000 | 64.50 | 17.85 | 31.20 | 10.714 |

Tight-load deadline-miss paired direction is 11 better / 1 tie / 8 worse; JCT
p50 is 6/14/0 and p95 is 2/15/3. The mixed directions are exploratory.

The full 120-row raw CSV and 36-row per-load/arm/metric summary with bootstrap
CIs are in `experiments/ledger-wiring/data/`, together with the byte-identical
repeat files.

## Boundary

- Synthetic policy-level trace; no queue controller, cluster, or production
  service consumes `ServiceLedger` from this change.
- Every offered pod completes within the horizon, so endpoint cumulative share
  is fixed by the tenant plan; the endpoint metric was retired and the
  active-per-tick metric measures transient occupancy balance instead.
- The target shares are arrival-count shares from the tenant plan, not
  memory-demand shares; the measured active occupancy is in MiB.
- Tenant weights/half-life and service units are fixed policy inputs, not tuned
  on the seeds.
- The experiment does not measure wall-clock overhead or real runtime service
  feedback, and it is not an upstream comparison.

## Reproduce

```bash
go run ./experiments/ledger-wiring \
  -out experiments/ledger-wiring/data/ledger-wiring.csv \
  -summary experiments/ledger-wiring/data/ledger-wiring-summary.csv
go run ./experiments/ledger-wiring \
  -out experiments/ledger-wiring/data/ledger-wiring-repeat.csv \
  -summary experiments/ledger-wiring/data/ledger-wiring-summary-repeat.csv
sha256sum experiments/ledger-wiring/data/ledger-wiring.csv \
  experiments/ledger-wiring/data/ledger-wiring-repeat.csv \
  experiments/ledger-wiring/data/ledger-wiring-summary.csv \
  experiments/ledger-wiring/data/ledger-wiring-summary-repeat.csv
go test ./experiments/ledger-wiring -run TestFrozenCriteria -v
```

Expected: 120 raw data rows, 36 summary data rows, matching SHA-256 for both
files and their repeat files, and `TestFrozenCriteria` PASS. Run the two passes
sequentially with no other CPU-heavy work.
