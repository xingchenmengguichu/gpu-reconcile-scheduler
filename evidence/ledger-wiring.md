# Weighted service-ledger admission ordering

## Claim

Wiring the weighted `pkg/ledger.ServiceLedger` into pending-pod admission
ordering **did not reduce** cumulative admitted-memory share deviation in the
pre-registered trace: H1 is **not supported**. In the tight load the ledger and
FIFO arms have the same mean deviation (0.839 pp); completion is full in every
arm and load (H2 supported): 500/500 in `light` and 1,000/1,000 in `medium` and
`tight`. The two passes are byte-identical (H3 supported). Exploratory results
show small, mixed ordering effects: in `tight`, the ledger arm has marginally
fewer deadline misses (mean 64.50 vs 65.05) and lower JCT p50 (17.85 vs 18.15),
but a slightly higher JCT p95 (31.20 vs 31.15).

## Setup

The experiment is pre-registered in `experiments/ledger-wiring/README.md`. It
is a simulator trace of two admission orderings using the same shared
`replay.Decide("scored", ...)` card choice and `Executor.Bind`; only pending
order changes.

- Loads: `light` 80 cards / 500 pods / 256 MiB hold; `medium` 40 cards /
  1,000 pods / 512 MiB hold; `tight` 20 cards / 1,000 pods / 512 MiB hold.
- Fixed inputs: 4,096 MiB cards, 8 slices, 8 cards per node, 1-slice pods,
  256/512/1,024 MiB sizes, 50/30/20 tenant plan (`a`/`b`/`c`), ledger weights
  5/3/2, half-life 10 ticks, service units = admitted pod MiB, sensitive every
  10 pods, 60 ticks, arrival through tick 20, hidden hold 10 ticks, gate
  margin 128 MiB, deadline arrival + 30, seeds 1..20. The original
  pre-registration listed a 20-tick stale window, but the runner computes the
  endpoint cumulative share only and never reads a stale window; the unused
  input was removed from this page and the README without changing criteria or
  data.
- Arms: `fifo` (arrival order) and `service_ledger` (decay once per tick,
  `ServiceLedger.Order`, then `Observe(tenant, pod.MemoryMiB)` per admission).
- 3 loads × 20 seeds × 2 arms = 120 runs.

## Baseline

`fifo` is the arrival-order baseline. Both arms use the same trace, card set,
gate, feasibility, scoring, and bind path; the ledger arm only reorders
pending pods by tenant.

## Result

**H1 (fairness): not supported.** In `tight`, both arms have mean
`cum_share_dev_pp` 0.839 (paired 0/20/0; identical on every seed). The result is
the same in `medium` (0.839) and `light` (1.053). The ledger ordering therefore
did not meet the pre-registered 0.5 pp improvement threshold. This is a
negative result, kept in the result rather than replaced by an exploratory
metric.

**H2 (completion): supported.** Every arm starts and completes every offered
pod: 500/500 in `light`, 1,000/1,000 in `medium`, 1,000/1,000 in `tight`;
`completed` paired direction is 0 better / 20 ties / 0 worse in every load.

**H3 (determinism): supported.** Raw SHA-256:
`f60cdf801c133748dd7b91a7564a5371e314ed96c7849b38e1c56b250a05ccd1`;
summary SHA-256:
`1501b49bee6649780cdbcf73ceb7d1966fdaaea1abd8a222fa30a8c82f774b06`.
Both runs produced identical bytes.

**H4 (exploratory, no threshold).**

| Load | Arm | Started | Completed | Deadline misses | JCT p50 | JCT p95 | Cum dev pp |
|---|---|---:|---:|---:|---:|---:|---:|
| `light` | `fifo` | 500 | 500 | 0 | 6.00 | 10.00 | 1.053 |
| `light` | `service_ledger` | 500 | 500 | 0 | 6.00 | 10.00 | 1.053 |
| `medium` | `fifo` | 1,000 | 1,000 | 0 | 7.45 | 12.05 | 0.839 |
| `medium` | `service_ledger` | 1,000 | 1,000 | 0 | 7.40 | 12.20 | 0.839 |
| `tight` | `fifo` | 1,000 | 1,000 | 65.05 | 18.15 | 31.15 | 0.839 |
| `tight` | `service_ledger` | 1,000 | 1,000 | 64.50 | 17.85 | 31.20 | 0.839 |

Tight-load deadline-miss paired direction is 11 better / 1 tie / 8 worse; JCT
p50 is 6/14/0 and p95 is 2/15/3. The mixed directions are exploratory.

The full 120-row raw CSV and 36-row per-load/arm/metric summary with bootstrap
CIs are in `experiments/ledger-wiring/data/`.

## Boundary

- Synthetic policy-level trace; no queue controller, cluster, or production
  service consumes `ServiceLedger` from this change.
- Every offered pod completes within the horizon, so endpoint cumulative share
  is determined by the fixed tenant pod mix; ordering can change transient
  placement but not the final share in this trace. A different fairness metric
  would need a new pre-registration.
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
  -out /tmp/ledger-wiring-repeat.csv \
  -summary /tmp/ledger-wiring-summary-repeat.csv
sha256sum experiments/ledger-wiring/data/ledger-wiring.csv \
  /tmp/ledger-wiring-repeat.csv \
  experiments/ledger-wiring/data/ledger-wiring-summary.csv \
  /tmp/ledger-wiring-summary-repeat.csv
go test ./experiments/ledger-wiring -run TestFrozenCriteria -v
```

Expected: 120 raw data rows, 36 summary data rows, matching SHA-256 for both
files, and `TestFrozenCriteria` PASS. Run the two passes sequentially with no
other CPU-heavy work.
