# Deterministic trace replay

## Claim

On a deterministic 1,000-pod, 32-card, 60-tick trace with an undeclared hold
for the first 18 ticks, the declared-only path attempts 1,150 startup-failed
binds; the gate and gate-plus-score paths attempt zero. All three paths
eventually start all 1,000 pods. This is a simulation, not a cluster or
upstream benchmark.

## Setup

| Item | Value |
|---|---|
| Pods | 1,000, arriving over the first 20 ticks |
| Cards | 32 (four nodes, eight cards each), 16,384 MiB and eight slots per card |
| Hidden hold | 1,024 MiB per card for the first 18 ticks |
| Pod sizes | 1, 2, 4, and 8 GiB; one sharing slot each |
| Tenants | Three, target shares 50 / 30 / 20 |
| Sensitive pods | Every tenth pod |
| Duration | 60 ticks; each pod holds a card for 2 to 10 ticks |

## Baseline

The declared-only path binds when declared free memory and free slots fit,
then performs the measured startup check. A pod that fails the check stays
pending and is retried. The gated path checks measured free memory minus a
512 MiB margin before the bind. The scored path applies the same gate and then
picks the highest score among the passing cards. All three paths use the same
arrivals, release tick, and completion schedule.

## Result

```text
trace-replay pods=1000 cards=32 declared_started=1000 declared_startup_failures=1150 gate_started=1000 gate_startup_failures=0 scored_started=1000 scored_startup_failures=0
trace-fairness window_ticks=5 stale=n/a cumulative=3.20pp
```

`declared_startup_failures` counts failed startup attempts, not unique pods;
the declared path retries and eventually starts every pod. The gate's effect
on this trace is avoided failed attempts, not more eventual placements.

Fairness is measured over per-tick active tenant memory (MiB). The target
shares are arrival-count shares from the fixed tenant plan (50/30/20), not
memory-demand shares. The final five-tick window contains no active pods, so
its share is undefined (`n/a`) rather than 0.00 pp; cumulative occupancy across
the run deviates from the target by 3.20 pp. The earlier ledger demo uses a
different fixed arrival pattern and reports the opposite direction. This page
does not claim that the cumulative ledger always wins. A later correction
changed the stale-window accounting from bind-tick totals to per-tick active
occupancy and reran the trace; the claim above and the startup-failure pins are
unchanged.

## Boundary

- The trace is synthetic and deterministic; it is not a production workload or a fleet.
- All pods eventually start on this run, so the page does not show a placement-rate difference between the three paths.
- The 32-card/1,000-pod shape is a simulation, not a cluster benchmark.
- The fairness result depends on the fixed 50/30/20 arrival-count targets and the five-tick window; a different trace can reverse it, and an empty window is reported as `n/a`, not as zero deviation.
- Wall-clock p50/p99 is not reported. The local Windows clock ticks in milliseconds, so short decision probes measure zero. The benchmark is available with `go test ./pkg/replay -bench BenchmarkDecision -benchtime=100000x`; treat its ns/op as a local cost, not an SLA.
- No upstream comparison follows from this page. The same-workload harness in `experiments/upstream-comparison` remains unrun.

## Reproduce

```bash
go run ./cmd/gpu-reconcile-scheduler sim -scenario trace
go test ./pkg/replay -bench BenchmarkDecision -benchtime=100000x
```

The replay is in `pkg/replay`; the scenario is wired in `pkg/scenarios`. The
trace sizes, arrivals, hidden hold, and fairness targets are constants in
`pkg/replay`.
