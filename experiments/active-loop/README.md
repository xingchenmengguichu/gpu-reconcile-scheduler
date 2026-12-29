# Active single-node closed-loop functional experiment

> Status: deterministic synthetic functional experiment; last updated: 2026-12-29.
>
> This experiment drives the production `pkg/admission` active HTTP handler, the
> production `pkg/lease` store, and a file-backed lease journal with a fake
> clock, a synthetic scheduler-binding driver, and a synthetic observer with an
> injected device-release source. It is synthetic functional evidence for
> closed-loop wiring and accounting only. It is not a real kube-scheduler,
> kubelet, GPU, driver, or out-of-memory measurement, and it is not native Linux
> claim-grade evidence.

## Question

Under fixed parameters, does the active closed loop hold capacity until the
observer supplies complete Pod-gone and device-release evidence, while the
timer-only baseline releases and reuses capacity as soon as the idle timer
expires?

The experiment checks these behaviors with exact deterministic counts:

- Timer-only versus evidence-gated release when a Pod is deleted while device
  release is still absent.
- Concurrent `admit` and `reserve` requests racing for one card with capacity
  for one request.
- Missing, partial, wrong-identity, unauthenticated, and unauthorized terminal
  evidence, observer completion, unique capacity return, and replay
  idempotency.
- Stale and future telemetry rejection at create and activation.
- Journal restart recovery: an active lease stays occupied, is not timer
  reclaimed, and requires observer evidence before capacity returns.

## Fixed parameters

| Parameter | Value |
|---|---|
| Seed | 20261231 |
| Trials per scenario | 5 |
| Concurrent pods per trial | 8 |
| Logical clock | starts at 1,000,000 ms; tick is 1,000 ms |
| Card | one time-slice card `card-a` on `node-a`, 2 slices, 2,048 MiB total, 2,048 MiB measured free |
| Pod request | 1 slice, 1,536 MiB |
| Gate margin | 128 MiB |
| Telemetry maximum age | 1,000 ms |
| Idle timer | `idle-after=3000 ms` |
| Callers | named `owner` and `observer` with distinct synthetic tokens; observer has `evidence_observer` |
| Journal | one file per trial in a temporary directory |

The seed fixes Pod label suffixes and the concurrent launch permutation. The
concurrent race result is recorded as counts, not as a winning Pod label,
because goroutine scheduling is not deterministic. The idle timer is invoked
through the production `Store.Reclaim` path at an explicit logical tick instead
of a wall-clock goroutine.

The active arm uses `lease.OpenStore` with `admission.NewActiveHandler`. The
timer-only arm uses the production `admission.NewHandler` with
`RequireTerminalEvidence=false` and the idle timer enabled, matching the
experiment-only timer baseline in `experiments/single-node/timer-baseline`.
The active handler cannot disable evidence, so the timer arm cannot use it
without changing production behavior.

## Synthetic closed loop

The synthetic scheduler-binding driver performs `POST /reserve`, `POST /bind`
with a synthetic Pod UID, and `POST /activate`. It is a deterministic stand-in
for the kube-scheduler and lease-gate controller, not a real scheduler binding
or kubelet observation.

The synthetic observer tracks a separate Pod-gone state and device-release
state. It emits terminal evidence only after both observations exist. The
experiment also sends deliberately invalid evidence to verify rejection paths.

Every row in `active-loop.csv` records the scenario, arm, trial,
`evidence_class=synthetic_functional`, metric, observed count, expected count,
and pass flag. The full per-check results are in `active-loop.csv`; aggregate
counts are in `summary.txt`.

## Results

| Scenario | Arm | Trials | Observed result |
|---|---|---:|---|
| `pod_delete_without_device_release` | `timer_only` | 5 | Idle timer reclaimed active lease 5/5; premature release 5/5; premature reuse 5/5 |
| `pod_delete_without_device_release` | `evidence_gated` | 5 | Premature release 0/5; premature reuse 0/5; reuse rejected while device held 5/5; partial evidence rejected 5/5; release after device observation 5/5; capacity reusable after release 5/5 |
| `concurrent_capacity_admit` | `evidence_gated` | 5 | Winner count 1 per trial (5/5); conflicts 7 per trial (35 total); unique capacity 5/5; committed 1,536 MiB |
| `concurrent_capacity_reserve` | `evidence_gated` | 5 | Pending winner count 1 per trial (5/5); conflicts 7 per trial (35 total); unique capacity 5/5; committed 1,536 MiB |
| `evidence_validation` | `evidence_gated` | 5 | Missing evidence rejected 5/5; partial evidence rejected 10/10; wrong identity rejected 20/20; unauthorized evidence or observer create rejected 15/15; replay idempotent 5/5; duplicate rejected 5/5; capacity returned once 5/5 |
| `telemetry_freshness` | `evidence_gated` | 5 | Stale and future reserve rejected 10/10; stale and future activation rejected 10/10; rejected reserve created no lease 5/5; fresh activation accepted 5/5 |
| `journal_restart` | `evidence_gated` | 5 | Policy recovered 5/5; active lease recovered 5/5; capacity occupied after restart 5/5; timer reclaim count 0; release requires evidence 5/5; observer release accepted 5/5; released state persisted 5/5 |

Selected summary totals from `summary.txt`:

```text
rows=380
checks=380
failures=0
premature_release_timer_only=5
premature_reuse_timer_only=5
premature_release_evidence_gated=0
premature_reuse_evidence_gated=0
concurrent_winner_total=10
concurrent_conflict_total=70
concurrent_unique_capacity_trials=10
evidence_missing_rejected=5
evidence_partial_rejected=10
evidence_wrong_identity_rejected=20
evidence_unauthorized_rejected=10
observer_create_route_rejected=5
evidence_replay_idempotent=5
capacity_returned_once=5
telemetry_rejections=20
journal_restart_recovered=5
journal_restart_timer_reclaim_total=0
journal_restart_release_after_evidence=5
criteria=pass
```

## Reproduce

```bash
go run ./experiments/active-loop
go run ./experiments/active-loop \
  -out experiments/active-loop/active-loop.csv \
  -summary experiments/active-loop/summary.txt
go test -count=1 ./experiments/active-loop
```

`go run ./experiments/active-loop` writes `active-loop.csv` and `summary.txt`
in this directory by default. The test runs the experiment twice, requires
byte-identical CSV and summary bytes, checks the expected metric counts, and
pins the frozen SHA-256 digests:

- `active-loop.csv`: `6d7e64ea35d7060ad41fdbc0ebf25b509e731802f27f76923f1cfa40f8964cca`
- `summary.txt`: `13b42582608e110f9f34bdc0dc12d49fc856ac63c1e1ebf6bf63a1b4b50b4f2a`

## Boundary

- This is synthetic functional evidence over production admission, lease, and
  journal code with a fake clock. It makes no wall-clock timing claim and does
  not measure scheduler, kubelet, driver, or GPU behavior.
- The scheduler binding and acknowledgement sequence is a synthetic driver.
  The observer and device-release source are injected fakes. No real
  kube-scheduler extender, lease-gate controller, or independent observer
  process is exercised.
- The timer-only arm is an experiment baseline with terminal evidence disabled.
  It is not the production `serve` default and does not describe an active
  deployment path.
- Results establish only that the deterministic closed-loop accounting rules
  behave as expected under the fixed parameters. They do not establish
  out-of-memory prevention, native Linux claim-grade behavior, heartbeat or
  timing margins under load, or fleet behavior.
- Numbers from this experiment belong only to this experiment table. They must
  not be used as paper claim-grade numbers or as a replacement for the
  single-node protocol and its raw artifacts.

## Integration e2e follow-up

This branch does not add a kind test that depends on scheduler, controller, or
observer commands owned by other active-loop work. The integration side can add
`test/e2e/active-loop/run.sh` after those commands land, with one disposable
kind node and the real path:

- Deploy admission with `-require-terminal-evidence`, named owner/observer
  callers, and separate scheduler creator, observer, and read-only extender
  tokens.
- Deploy the lease-aware standard extender and lease-gate controller, then
  verify a gated GPU Pod receives a pending lease, real Pod UID bind, active
  lease, and gate removal before binding.
- Delete the Pod while keeping the device allocated and verify the active lease
  and capacity remain held through timer ticks.
- Submit partial and owner-attempted terminal evidence and verify rejection;
  submit observer evidence only after Pod-gone and device-release observations
  and verify capacity returns once, replay is idempotent, and duplicate
  completion is rejected.
- Restart the admission process and verify the active lease recovers from the
  journal, stays occupied, and still requires observer evidence.

That kind scenario should be labelled functional wiring evidence. The native
Linux single-GPU protocol remains the claim-grade out-of-memory experiment.
