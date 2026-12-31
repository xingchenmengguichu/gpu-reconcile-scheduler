# Active single-node closed-loop functional experiment

> Status: deterministic synthetic functional experiment; last updated: 2026-12-31.
>
> This experiment drives the production `pkg/admission` active HTTP handler, the
> production `pkg/lease` store, the production `pkg/extender` standard
> filter/prioritize paths, and the production `pkg/leaseagent` planner with a
> fake clock, a synthetic scheduler-binding driver, and a synthetic observer
> with an injected device-release source. It is synthetic functional evidence
> for closed-loop wiring and accounting only. It is not a real kube-scheduler,
> kubelet, GPU, driver, or out-of-memory measurement, and it is not native Linux
> claim-grade evidence.

## Question

Under fixed parameters, does the active closed loop hold capacity until the
observer supplies complete Pod-gone and device-release evidence, while the
timer-only baseline releases and reuses capacity as soon as the idle timer
expires? The experiment also checks that failure paths fail closed instead of
guessing capacity.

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
- Admission card-source outage and live-lease feed outage fail closed, while
  create replay survives and recovers after the source returns.
- Standard extender overlays live leases, excludes the scheduled Pod's own
  lease from its own overlay, rejects a request that over-commits another live
  lease, and stays consistent under concurrent filter requests.
- Production leaseagent planning blocks terminal actions until an independent
  device-release observation exists, then produces matching evidence that
  admission accepts exactly once.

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
| Evidence maximum age | production default (`lease.DefaultEvidenceMaxAgeMillis`, 30,000 ms), aligned on both arms |
| Idle timer | `idle-after=3000 ms` |
| Callers | named `owner`, `observer` with `evidence_observer`, and `reader` with `read_only` using distinct synthetic tokens |
| Matched controls | both arms: `RequireFreshness=true` and `RequireFreshActivation=true`; timer arm only: `RequireTerminalEvidence=false` and active identity policy off; evidence-gated arm: terminal evidence required and active identity policy on |
| Journal | one file per trial in a temporary directory |
| Extender snapshot | one synthetic card snapshot with explicit declared and measured fields |
| Lease overlay sizes | 896 MiB per live lease; 1,536 MiB probe exceeds the remaining capacity |

The seed fixes Pod label suffixes and the concurrent launch permutation. The
concurrent race result is recorded as counts, not as a winning Pod label,
because goroutine scheduling is not deterministic. The idle timer is invoked
through the production `Store.Reclaim` path at an explicit logical tick instead
of a wall-clock goroutine.

The active arm uses `lease.OpenStore` with `admission.NewActiveHandler`. The
timer-only arm uses the production `admission.NewHandler` with
`RequireTerminalEvidence=false` and the idle timer enabled, sharing the
evidence-disabled timer semantics of the experiment-only timer baseline in
`experiments/single-node/timer-baseline`. The timer arm also enables
`RequireFreshness=true`, `RequireFreshActivation=true`, the same named callers,
and the same gate, card source, and evidence maximum age as the active arm, so
the comparison isolates evidence-gated release instead of mixing in activation
freshness. The active handler cannot disable evidence, so the timer arm cannot
use it without changing production behavior.

The remaining configuration difference is intentional: the active arm enables
the store's permanent active identity policy (persisted `active_policy`, a
bound Pod UID required for active creation and activation, and strict terminal
evidence identity) and the handler active flag, while the timer arm leaves both
off because they belong to the evidence rules. The summary records both arms
and the matched non-evidence controls on every run.

The extender scenarios start the production `extender.RunActive` standard
handler on loopback with an explicit fake clock and snapshot file. A togglable
admission proxy either forwards `GET /live-leases` to the production admission
mux, returns an outage status, or returns an invalid response. The leaseagent
scenario uses `leaseagent.New`, `Plan`, `Resolve`, and
`StaticDeviceReleaseSource`, then executes the planned action through the
production admission handler.

The synthetic evidence writer populates `observed_at_millis`,
`pod_gone_at_millis`, and `device_released_at_millis`. The synthetic card
source and extender snapshot also carry explicit declared provenance fields
(`DeclaredKnown`, `DeclaredSampledAtMillis`, `declared_free_mib`,
`declared_sampled_at_millis`); the extender snapshot's declared timestamp
matches its sample time. The experiment does not change validation behavior;
these fields keep the synthetic inputs compatible with the ADR 0028 writers
and strict declared provenance.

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
| `admission_outage_fail_closed` | `evidence_gated` | 5 | Reserve rejected during card outage 5/5; rejected reserve created no lease 5/5; activation rejected during outage 5/5; pending unchanged 5/5; revision unchanged 5/5; create replay accepted during outage 5/5; activation after outage accepted 5/5 |
| `lease_feed_outage_fail_closed` | `evidence_gated` | 5 | Filter fail closed on outage 5/5; prioritize returned 503 5/5; invalid feed fail closed 5/5; CPU Pod still admitted 5/5 |
| `lease_overlay_self_exclusion` | `evidence_gated` | 5 | Read-only live view reported two leases 5/5; own lease visible 5/5; self-exclusion admitted 5/5; other lease overlay rejected 5/5; concurrent filter admitted 40/40 |
| `leaseagent_terminal_evidence` | `evidence_gated` | 5 | Blocked without device release 5/5; owner deferred action absent 5/5; evidence ready after release 5/5; identity matched 5/5; complete accepted 5/5; no duplicate action 5/5; live leases after complete 0 |

Selected summary totals from `summary.txt`:

```text
rows=500
checks=500
failures=0
timer_arm_require_freshness=true
timer_arm_require_fresh_activation=true
timer_arm_named_callers=true
timer_arm_require_terminal_evidence=false
timer_arm_active_identity_policy=false
evidence_arm_require_freshness=true
evidence_arm_require_fresh_activation=true
evidence_arm_named_callers=true
evidence_arm_require_terminal_evidence=true
evidence_arm_active_identity_policy=true
matched_control_non_evidence_configuration=true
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
admission_outage_reserve_rejected=5
admission_outage_activation_rejected=5
admission_outage_replay_accepted=5
lease_feed_outage_filter_fail_closed=5
lease_feed_outage_prioritize_fail_closed=5
overlay_self_exclusion_admitted=5
overlay_other_lease_respected=5
overlay_concurrent_filter_admitted=40
leaseagent_blocked_without_release=5
leaseagent_complete_accepted=5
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
byte-identical CSV and summary bytes, checks the expected metric counts, the
matched-control flags, and a stale activation rejection on the timer arm, and
pins the frozen SHA-256 digests:

- `active-loop.csv`: `b7e63762c6e22879823f8e15ff258f43c6f78895b0d9cb60fc5e94500630a803`
- `summary.txt`: `7838a45344a09cac20014d396a3d9a63de161aa4fb3e8f0dbcacd3f44cedac75`

The aligned timer handler config does not change any metric row or count, so
the CSV digest is unchanged from the earlier frozen artifact; the summary
digest changes because it records the matched-control flags.

The files sit beside the runner and are hash-pinned by the package test and
`hack/verify-active-docs.sh`. They carry no `artifactmeta/v1` sidecar: this is
a pre-existing synthetic functional artifact, not a new claim-grade dataset,
and it is classified as runner-local hash-pinned output in
`experiments/README.md` and `test/provenance`. New deterministic experiment
directories still require clean `artifactmeta/v1` sidecars.

## Boundary

- This is synthetic functional evidence over production admission, lease,
  extender, and leaseagent code with a fake clock and loopback HTTP. It makes
  no wall-clock timing claim and does not measure scheduler, kubelet, driver,
  or GPU behavior.
- The scheduler binding and acknowledgement sequence is a synthetic driver.
  The observer and device-release source are injected fakes. No real
  kube-scheduler, lease-gate controller, webhook, or independent observer
  process is exercised.
- The timer-only arm is an experiment baseline with terminal evidence and the
  active identity policy disabled. Freshness, fresh activation, and named
  callers match the active arm; the evidence requirement and active identity
  policy are the intentional remaining differences. It is not the production
  `serve` default and does not describe an active deployment path.
- Observer hydration from admission after a restart with no remaining Pod
  annotation is not modeled in this deterministic experiment. The kind test
  covers it in the required `observer_hydration_after_pod_gone` scenario:
  after Pod deletion and observer restart, the observer hydrates the live
  lease from `GET /live-leases` (`pod_id`, `pod_bound_millis`) and
  terminalizes it after a fresh release observation.
- Results establish only that the deterministic closed-loop accounting rules
  behave as expected under the fixed parameters. They do not establish
  out-of-memory prevention, native Linux claim-grade behavior, heartbeat or
  timing margins under load, or fleet behavior.
- Numbers from this experiment belong only to this experiment table. They must
  not be used as paper claim-grade numbers or as a replacement for the
  single-node protocol and its raw artifacts.
- The canonical evidence-class matrix is in
  [`docs/scope.md`](../../docs/scope.md#evidence-boundary); this deterministic
  synthetic experiment and the kind smoke are functional wiring classes, not
  native Linux or claim-grade out-of-memory evidence.

## Integrations

The component-level synthetic experiment above is complemented by
`test/e2e/active-loop/run.sh`, the kind check documented in
`test/e2e/active-loop/README.md`, run by the required `ci` job
`kind active-loop chart` and by `.github/workflows/active-loop-e2e.yml`. It
installs the packaged Helm `activeLoop` chart with the active admission
service, strict lease-aware standard extender, lease-gate controller and
mutating admission webhook, observer, and collector, plus a kind-only second
kube-scheduler and synthetic telemetry/device-release fixtures. It validates
gated Pod bind, strict lease rejection, blocked terminal evidence while the
device is still occupied, observer completion, capacity reuse, webhook
schedulerName/gate injection and wrong-scheduler rejection, admission restart
lease preservation, unscheduled timeout, persistent journal, observer direct
Pod-gone confirmation, controller and observer restart while Pods exist,
admission outage fail-closed behavior, rejected terminal evidence inputs,
idempotent retry, collector fixture telemetry, and a Succeeded Pod that
reaches observer `/complete` on one kind node.

Both the deterministic experiment and the kind run are functional wiring
evidence. They are not claim-grade native Linux out-of-memory or GPU
measurements, and the native single-GPU protocol remains owner-gated.
