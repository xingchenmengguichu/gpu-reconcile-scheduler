# Evidence

Every public claim in this repository has a page. A page separates what was measured, how it was set up, what it does not prove, and how to reproduce it.

## Pages

| Page | Mechanism | Reference result | Reproduce |
|---|---|---|---|
| [reconcile-gate.md](reconcile-gate.md) | Pre-bind reconciliation | Demo: 4 first-pass starts / 4 startup failures → 0 failures; 8/8 eventual | `go run ./cmd/gpu-reconcile-scheduler sim -scenario reconcile` |
| [real-gap-anchor.md](real-gap-anchor.md) | Dual-track directory | Seven historical rows: gap `1088 + H` MiB; Spearman 1.0 | `go run ./cmd/gpu-reconcile-scheduler sim -scenario real-gap` |
| [real-gap-remeasurement.md](real-gap-remeasurement.md) | Fresh single-card sweep | 280 rows: gap `1089 + H` MiB; max residual 0; raw CSV shipped | `python experiments/real-gap-anchor/measure.py`; `go run ./cmd/gpu-reconcile-scheduler sim -scenario real-gap` |
| [small-pod-anchor.md](small-pod-anchor.md) | Many small tenants | ~90 MiB per small process beyond its hold; 8×256 MiB measures 2,749 MiB vs 2,048 declared | `python experiments/small-pod-anchor/measure_many.py --groups 1:256,2:256,4:256,8:256,4:512` |
| [interference-placement.md](interference-placement.md) | Measured-load score | Demo 0/8 → 8/8 sensitive | `go run ./cmd/gpu-reconcile-scheduler sim -scenario interference` |
| [idle-reclaim.md](idle-reclaim.md) | Five-state lease and reclaim | Demo 1 → 0 leases, free 6144 → 8192 MiB | `go run ./cmd/gpu-reconcile-scheduler sim -scenario reclaim` |
| [governance-ledger.md](governance-ledger.md) | Cumulative fairness ledger | Demo 8.33 → 1.67 pp | `go run ./cmd/gpu-reconcile-scheduler sim -scenario ledger` |
| [trace-replay.md](trace-replay.md) | Deterministic 1,000-pod replay | Declared 1,150 failed startup attempts → 0; all paths 1,000/1,000; final stale window undefined (empty), cumulative occupancy deviation 3.20 pp | `go run ./cmd/gpu-reconcile-scheduler sim -scenario trace` |
| [dra-conformance.md](dra-conformance.md) | DRA driver on kind | Single/two-node: real kubelet registers the driver, the scheduler allocates claims, CDI injects stand-in devices; restart keeps claims bound | `bash test/e2e/dra/run.sh`; `bash test/e2e/dra/run-multi.sh` |
| [full-flow-local.md](full-flow-local.md) | Flow v2 local closure: multi-node link ranking → lease → exact device → lifecycle → reservation/backfill/stale/hold-fail → panel | Deterministic four-card/two-node flow: baseline `card-a` vs NVLink-ranked `card-c/gpu-2`; backfill wait 0 vs baseline 20000 ms, idle gap 900 ms; stale card-c rejected and hold failure replanned to card-a; loopback SMTP delivers 5 notifications; panel totals/invariants match | `go run ./cmd/gpu-reconcile-scheduler flow`; `go test ./pkg/flow` |
| [dra-preallocation-local.md](dra-preallocation-local.md) | DRA exact-selector preallocation and driver adoption | Claim builder CEL selector matches only target and supports configurable attribute domain/device type; preallocator reserves lease before claim and fails before claim on conflict; driver adopts/activates preallocated lease and releases on unprepare; GitHub-hosted synthetic kind runs 50467158988 (one-shot), 50479995937/final 50481319134, and 50708508718 (reservation path) passed selector/CDI/active-lease/competitor/unprepare checks | `go test ./pkg/admission ./pkg/flow`; `cd plugins/kube-scheduler && go test ./...`; `cd plugins/dra-driver && go test ./...`; `bash test/e2e/dra/combined.sh` |
| [reservation-controller-local.md](reservation-controller-local.md) | Reservation controller loop, hardened outbox/SMTP, flow panel correctness | Fake-clock controller pass with loopback admission HTTP and loopback SMTP: plan/reminder → hold → activate → complete; stale-card replan cancels old reminder and dedupes events; late reminders cancelled; outbox context cancellation does not consume retries; STARTTLS+AUTH loopback test; flow panel truncation/staleness/live-wait/redaction/read-only tests; optional single-writer Helm render fixtures (inputs/TLS/readyz/RBAC/NetworkPolicy/allowed images/conditional rules) in `hack/verify-chart.sh` | `cd plugins/kube-scheduler && go test ./cmd/reservation-controller`; `go test ./pkg/notify ./pkg/extender ./pkg/reservation ./test/dashboards` |
| [reservation-runtime-local.md](reservation-runtime-local.md) | Reservation hold → exact claim → start Pod identity binding, Pod-aware lifecycle, and driver quarantine | Real admission HTTP + fake Kubernetes clients: hold creates lease+claim and binds claim UID, start creates Pod/binds real UID, crash adoption/replay, unscheduled-Pod timeout resets hold, active cancel waits for unprepare, live-Pod terminal lease fails closed, user-created Pod claim binding, managed Pod non-root/read-only security context/`activeDeadlineSeconds`, per-claim quarantine blocks device reuse; synthetic kind run 50708508718 passed the reservation path | `go test ./pkg/lease`; `cd plugins/kube-scheduler && go test ./cmd/reservation-controller ./claim`; `cd plugins/dra-driver && go test ./internal/driver` |
| [eviction-kind.md](eviction-kind.md) | policy/v1 Eviction kind smoke | GitHub kind 1.35.8: PDB-protected pod rejected with 429 and stayed Running; allowed pod evicted; NewEvictionHook moved local victim lease failed/incoming active; transcript artifact uploaded | `bash test/e2e/kind/eviction.sh`; `go test ./experiments/eviction-smoke` |
| [collector-push.md](collector-push.md) | Collector image push | Collector image runs `telemetry collect` against a fixture and drives the standard filter: free admits, full rejects | `bash test/e2e/kind/collector.sh` |
| [observability-live.md](observability-live.md) | Live compose observability stack | GitHub-hosted run: targets up, 5 recording rules, 13 admission requests, Grafana dashboard, Alertmanager test alert delivered; synthetic single-runner smoke | `REQUIRE_DOCKER=1 bash hack/observability-smoke.sh`; `go test ./test/observability` |
| [etcd-ha.md](etcd-ha.md) | etcd transactional lease backend | Local real etcd v3.7.5: server-side lease revocation and an in-process TCP proxy partition fence the stale writer across every mutation; replica-b takeover term 2 preserves leases and replays `request_id`; replica-c term 3 sees both committed leases; local auth/ACL endpoint test passed | `ETCD_BIN=/path/to/etcd bash backends/etcd/run-local-etcd-tests.sh`; `cd backends/etcd && ETCD_ENDPOINT=http://127.0.0.1:2379 go test -race ./...`; two `serve-etcd` processes with one etcd |
| [k3s-gpu-smoke.md](k3s-gpu-smoke.md) | Real-GPU k3s single-node engineering smoke | One RTX 4060 Laptop GPU (8188 MiB), k3s v1.35.0+k3s1, time-slicing 4 replicas: 4 concurrent GPU pods share the physical GPU; real CSV `0, 8188, 2557, 5401` push yields `smoke-node/card-0`; extender 8 filter requests, 1 admit / 7 `measured_shortfall` rejects; `gpu-fit` runs, `gpu-too-big` stays Pending; admission `lease-1` active then released | `bash experiments/k3s-gpu-smoke/run.sh`; `go test ./test/provenance` |
| [dense-packing.md](dense-packing.md) | Dense light-edge packing | 5,000 small pods / 80 small cards: declared 8,690 failed starts → 0; 91% slice and 93% memory fill; pack 0→0.5 adds 0.2 pp | `go run ./cmd/gpu-reconcile-scheduler sim -scenario dense` |
| [dense-sensitivity.md](dense-sensitivity.md) | Dense sweep across cards, hold, and margin | 27 cells: gate 0 failures and 5,000 starts everywhere; declared-only fails in 21/27 (none at 120 cards with hold ≤512 MiB); Packing −0.625 to +0.312 pp; margin no start cost | `go run ./experiments/dense-sensitivity -out experiments/dense-sensitivity/data/dense-sensitivity.csv` |
| [dense-capacity.md](dense-capacity.md) | Dense capacity shortfall | 10-30 cards: gate 0 failures everywhere, starts 94.4-100% of declared; the 95% floor holds in 12/27; margin 64 vs 256 leaves starts identical | `go run ./experiments/dense-capacity -out experiments/dense-capacity/data/dense-capacity.csv` |
| [trust-check.md](trust-check.md) | Cross-channel trust | Opt-in `pkg/trust` consistency check; the default gate still admits on measured alone; collusion is not detected | `go test ./pkg/trust -v`; `go test ./pkg/reconcile -run TestGateDoesNotCompareChannels -v` |
| [telemetry-noise.md](telemetry-noise.md) | Noise and margin trade-off | σ=64 MiB, margin 128: false admits 0.021%, false rejects 1.382%; stale admits 0; h2_violations 0 persisted; two passes identical | `go run ./experiments/telemetry-noise -run 1 -out experiments/telemetry-noise/data/telemetry-noise.csv` |
| [comparison-matrix.md](comparison-matrix.md) | Declared, gate, scored comparison | 3 loads × 20 seeds × 4 arms: gate arms 0 startup failures, declared 2,570/15,454 in medium/tight; completion equal; tight gate has more deadline misses (64.55-65.85 vs 21.35); two passes identical | `go run ./experiments/comparison-matrix -out experiments/comparison-matrix/data/comparison-matrix.csv -summary experiments/comparison-matrix/data/comparison-matrix-summary.csv` |
| [scale-10k.md](scale-10k.md) | 10k-card decision latency and sustained admission | 10k cards / 1k tenants: gate/scored p99 1.51-2.00 ms; gate 1,000/1,000 pods, 0 startup failures at 1k and 10k cards; trace identical across two passes; grid ~2.5 s | `go run ./experiments/scale-10k -run 1 -out experiments/scale-10k/data/scale-10k.csv -latency-out experiments/scale-10k/data/scale-10k-latency-run1.csv` |
| [ledger-wiring.md](ledger-wiring.md) | Weighted service-ledger ordering | 3 loads × 20 seeds × 2 arms: new pre-registered active per-tick deviation H1' not supported (ledger 10.714 vs FIFO 5.681 pp tight, 0/0/20); retired endpoint metric 0.839 pp both (old H1 not supported); completion full and equal; deadline misses 64.50 vs 65.05 (exploratory); two passes identical | `go run ./experiments/ledger-wiring -out experiments/ledger-wiring/data/ledger-wiring.csv -summary experiments/ledger-wiring/data/ledger-wiring-summary.csv` |
| [admission-load.md](admission-load.md) | Concurrent admission HTTP lifecycle under one writer | 16 workers / 128 pods / 8 cards: 893-908 requests, 188-207 capacity conflicts retried, 256 replays, 0 errors; reopened journal 128 released / 0 live; audit 4 segments, 828-847 events; elapsed 2,145-2,191 ms, p99 242-245 ms | `go run ./experiments/admission-load -run 1 -out experiments/admission-load/data/admission-load-run1.csv` |
| [admission-restart.md](admission-restart.md) | Admission restart cutover and concurrent load | 8 workers / 64 pods / 8 cards / 2 restarts: 8 live leases survived restart 1, 324 requests, 129 replays, 0 errors, 128-138 transport retries; reopened journal 64 released / 0 live; audit 4 segments, 321 events; elapsed 1,024-1,044 ms, p99 129-148 ms | `go run ./experiments/admission-restart -run 1 -out experiments/admission-restart/data/admission-restart-run1.csv` |
| [contract-model.md](contract-model.md) | Bounded abstract contract model + production conformance tests | Contract arm 18,792 states / 254,352 transitions / 0 violations; mutants detect 2,208 unsafe admits, 360 duplicate-or-resurrected-capacity, 54,000 premature releases; production property tests pass; not a machine proof | `go run ./experiments/contract-model -out experiments/contract-model/data/contract-model.csv`; `go test ./experiments/contract-model` |
| [contract-model-v2.md](contract-model-v2.md) | Production-refined bounded safety/progress model | 6 contract arms 0 violations (1,322 states/24,168 transitions); 13 mutants all detected (age, hold, hard-end, evidence, restore/replay, exact device/generation, timeout, fail-closed); bounded, not a machine proof | `go run ./experiments/contract-model-v2 -out experiments/contract-model-v2/data/contract-model-v2.csv`; `go test ./experiments/contract-model-v2` |
| [contract-model-v3.md](contract-model-v3.md) | Strict-refinement bounded transition checks | 8 rows: 4 contract arms 0 violations; 4 mutants detected (policy reopen 3, pre-start evidence 1, slice accounting 12, activation window 2); bounded, not a machine proof | `go run ./experiments/contract-model-v3 -out experiments/contract-model-v3/data/contract-model-v3.csv`; `go test ./experiments/contract-model-v3` |
| [contract-model-v4.md](contract-model-v4.md) | Audit-gap refinement bounded models | 16 models / 62 rows: 16 contract arms 0 violations, 45 mutants + 1 legacy control detected; dual-clock, restore, activation, DRA, replay, reclaim, config, snapshot, etcd, fair progress; bounded, not a proof | `go run ./experiments/contract-model-v4 -out experiments/contract-model-v4/data/contract-model-v4.csv`; `go test ./experiments/contract-model-v4` |
| [contract-model-v5.md](contract-model-v5.md) | Interleaving, durability, and hold-window bounded models | 4 models / 14 rows: 4 contract arms 0 violations; 10 negative controls detected (activation interleaving, two-phase preemption crash, commit-uncertain retry, hold-interval planning); bounded, not a machine proof | `go run ./experiments/contract-model-v5 -out experiments/contract-model-v5/data/contract-model-v5.csv`; `go test ./experiments/contract-model-v5` |
| [contract-refinement.md](contract-refinement.md) | Concrete exported-API refinement traces | 10 rows: all concrete observations match abstract labels (`refinement_match=1`); temp journal/loopback HTTP/in-memory DRA, not exhaustive refinement proof | `go run ./experiments/contract-refinement -out experiments/contract-refinement/data/contract-refinement.csv`; `go test ./experiments/contract-refinement` |
| [contract-refinement-v2.md](contract-refinement-v2.md) | Concrete exported-API refinement traces with negative controls | 10 rows: 6 contract rows match (`refinement_match=1`, `oracle_violation=0`); 4 legacy/opt-out negative controls detected (`refinement_match=0`, `oracle_violation=1`); temp files/loopback/in-memory, not exhaustive refinement proof | `go run ./experiments/contract-refinement-v2 -out experiments/contract-refinement-v2/data/contract-refinement-v2.csv`; `go test ./experiments/contract-refinement-v2` |
| [contract-refinement-v3.md](contract-refinement-v3.md) | Concrete exported-API refinement traces for recovery capacity, evidence bounds, and eviction snapshots | 7 rows: 5 contract rows match (`refinement_match=1`, `oracle_violation=0`); 2 legacy negative controls detected (`refinement_match=0`, `oracle_violation=1`); temporary journal/snapshot files and in-memory state, not exhaustive refinement proof | `go run ./experiments/contract-refinement-v3 -out experiments/contract-refinement-v3/data/contract-refinement-v3.csv`; `go test ./experiments/contract-refinement-v3` |
| [contract-closure-matrix.md](contract-closure-matrix.md) | Local full-chain C1–C5 traces | 4 scenarios × 3 seeds = 66 rows: all `expected == observed`, `pass=1`, `verdict=pass`; loopback HTTP, temporary file journals, synthetic DRA/preemption state; not a real-cluster/GPU/HA claim | `go run ./experiments/contract-closure-matrix -out experiments/contract-closure-matrix/data/contract-closure-matrix.csv`; `go test ./experiments/contract-closure-matrix` |
| [deadline-queue.md](deadline-queue.md) | Queue ordering: FIFO/priority/aging/EDF/protected-front local model | 1,200 runs; H2 aging and H3 EDF reduce tight deadline misses; H1 protected-front and H4 HoL are negative/weak; all arms 0 unsafe invariants; JCT/tenant costs retained | `go run ./experiments/deadline-queue -out experiments/deadline-queue/data/deadline-queue.csv`; `go test ./experiments/deadline-queue` |
| [telemetry-queue.md](telemetry-queue.md) | Telemetry noise/freshness queueing | 1,440 runs: age-on 0 stale/future accepts; `declared_only`/`MaxAge=0` risks positive; adaptive margin/wait-fresh reduce unsafe at wait/reject cost; H4c negative (no started difference) | `go run ./experiments/telemetry-queue -out experiments/telemetry-queue/data/telemetry-queue.csv`; `go test ./experiments/telemetry-queue` |
| [binding-freshness.md](binding-freshness.md) | Activation freshness revalidation, strict config, hidden-slice boundary | 180 activation cells/3,600 trials: gated rejects 1,440/1,440 stale/shortfall/infeasible (409, pending preserved), recovers 1,440; wait/deadline cost 696/1,440 misses; hidden slice 12/12 fail-open admitted | `go run ./experiments/binding-freshness -out experiments/binding-freshness/data/binding-freshness.csv`; `go test ./experiments/binding-freshness` |
| [hold-safe.md](hold-safe.md) | Hold-interval-aware planning + carry/replan | 270 cells/5,400 runs: current 6,522 pre-start hold conflicts and 3,918 acquisition conflicts; hold-safe arms 0 conflicts/violations; carry arms 0 duplicates vs no-carry 2,322; hold-safe cost severe (only 1/108 cells meets cost criteria) | `go run ./experiments/hold-safe -out experiments/hold-safe/data/hold-safe.csv`; `go test ./experiments/hold-safe` |
| [lifecycle-evidence.md](lifecycle-evidence.md) | Evidence-gated completion/abort/eviction + two-phase eviction | 180 runs: legacy 1,320 premature-release + 457 duplicate-rebind violations; strict arms 0 violations, reject 1,740/1,680 missing/partial/invalid evidence, pending probes 240/240 preserved; cost: completed 516 vs 720, capacity held 4,426 ticks | `go run ./experiments/lifecycle-evidence -out experiments/lifecycle-evidence/data/lifecycle-evidence.csv`; `go test ./experiments/lifecycle-evidence` |
| [integrated-stress.md](integrated-stress.md) | Combined gap/slice/noise/stale/hold/evidence/queue stress | 720 runs: gate arms 0 unsafe-memory/stale/future accepts vs declared 1,769/2,099/938; contract 0 premature/duplicate vs non-contract positive; hold-safe 0 prestart conflicts vs 27,484; EDF deadline cost/tradeoff; hidden slice remains fail-open positive; combined capacity-held/completion cost | `go run ./experiments/integrated-stress -out experiments/integrated-stress/data/integrated-stress.csv`; `go test ./experiments/integrated-stress` |
| [duration-fairness.md](duration-fairness.md) | Duration-aware GPU-time fairness experiment | 480 runs: H1 not supported (tight long-hetero FIFO 4.132 vs memory 5.425/estimate 4.889/accrual 6.832 pp); estimate improves completion-window deviation 2.046 vs 2.185/2.774; completion/deadline within tolerance; negative/unfavourable cells retained | `go run ./experiments/duration-fairness -out experiments/duration-fairness/data/duration-fairness.csv -summary experiments/duration-fairness/data/duration-fairness-summary.csv`; `go test ./experiments/duration-fairness` |
| [gap-sweep.md](gap-sweep.md) | Declared-measured gap sweep 0/5/10/20/25% × margin × load | 60 cells × 20 seeds: declared-only 4,472-197,153 failure attempts; gate arms 0 failures/unsafe and 100% avoided failed binds; H5/H6 (completion/deadline non-worse) not supported and retained | `go run ./experiments/gap-sweep -out experiments/gap-sweep/data/gap-sweep.csv`; `go test ./experiments/gap-sweep` |
| [recovery-comparison.md](recovery-comparison.md) | Pre-bind gate vs modeled post-hoc reclaim vs gate+contract | 240 runs: gate/gate_contract 0 startup failures and 0 unsafe card-ticks; posthoc_reclaim reduces unsafe occupancy modestly but costs completion/deadlines; gate_contract 0 lifecycle violations vs 10,917-11,439 in other arms | `go run ./experiments/recovery-comparison -out experiments/recovery-comparison/data/recovery-comparison.csv`; `go test ./experiments/recovery-comparison` |
| [gate-sensitivity.md](gate-sensitivity.md) | Staleness/advertised freshness/margin and scoring weight sensitivity | 1,440 staleness cells (14.4M decisions): 0 stale accepts with age checks on; off/expired accepts reported; opt-in declared freshness 3.84M stale rejects; 540 weight runs: base best tight deadline misses (64.55), packing/gap-heavy worse | `go run ./experiments/gate-sensitivity -out experiments/gate-sensitivity/data/gate-sensitivity.csv -weight-out experiments/gate-sensitivity/data/weight-sensitivity.csv`; `go test ./experiments/gate-sensitivity` |
| [reservation-ablation.md](reservation-ablation.md) | Backfill/hold/duration/load ablation + reclaim grid | 54 cells/1,080 runs: backfill non-worse in 27/27 (8 strict), zero overlap/consistency/active-unbounded violations; 9 reclaim cells zero protected premature reclaims; one worse seed pair and flat/tied cells retained | `go run ./experiments/reservation-ablation -out experiments/reservation-ablation/data/reservation-ablation.csv -runs-out experiments/reservation-ablation/data/reservation-ablation-runs.csv -reclaim-out experiments/reservation-ablation/data/reservation-ablation-reclaim.csv`; `go test ./experiments/reservation-ablation` |
| [lease-identity.md](lease-identity.md) | Lease identity/restore/conflict and strict evidence/window | 42 rows: restore/replay and 18/18 conflict cells pass; legacy records 6 unsafe active release/window outcomes, strict rejects all 6 and preserves state | `go run ./experiments/lease-identity -out experiments/lease-identity/data/lease-identity.csv`; `go test ./experiments/lease-identity` |
| [slice-accounting.md](slice-accounting.md) | Opt-in measured slice accounting gate | 32 rows: accounted 0 safety/cost violations with 6 memory-fit fail-closed/occupancy rejects; legacy admits the 6 unsafe cells as negative control | `go run ./experiments/slice-accounting -out experiments/slice-accounting/data/slice-accounting.csv`; `go test ./experiments/slice-accounting` |
| [strict-hard-end.md](strict-hard-end.md) | Isolated strict hard-end projection | 12 rows: strict rejects 3/3 active-lease premature reuse; legacy books at hard end; terminal rows schedule at now in both arms | `go run ./experiments/strict-hard-end -out experiments/strict-hard-end/data/strict-hard-end.csv`; `go test ./experiments/strict-hard-end` |
| [controller-progress.md](controller-progress.md) | Bounded reservation queue progress and mutants | 36 rows: contract 12/12 terminal progress; no-replan mutant deadlocks 3 hold-failure cells, no-cancel mutant sticks 9 held cells | `go run ./experiments/controller-progress -out experiments/controller-progress/data/controller-progress.csv`; `go test ./experiments/controller-progress` |
| [controller-loop.md](controller-loop.md) | Real reservation-controller reconcile loop with fake clients | 27 rows: 15/15 contract terminal (12 completed, 3 cancelled), 12/12 negative/legacy nonterminal; 0 safety/premature violations | `cd plugins/kube-scheduler && CONTROLLER_LOOP_OUT=experiments/controller-loop/data/controller-loop.csv go test -run '^TestControllerLoopMatrix$' ./cmd/reservation-controller` |
| [controller-admission-restart.md](controller-admission-restart.md) | Real controller + real admission HTTP + file journal restart | 15 rows: all completed, 0 stuck/safety/oracle; admission/controller restarts preserve lease; strict activation rejection/replan and strict evidence completion pass | `cd plugins/kube-scheduler && CONTROLLER_RESTART_OUT=experiments/controller-admission-restart/data/controller-admission-restart.csv go test -run '^TestControllerAdmissionRestartMatrix$' ./cmd/reservation-controller` |
| [provider-profile-cdi.md](provider-profile-cdi.md) | Strict offline provider profile and CDI fixture chain | 10 rows: 5 positive whole-GPU/MIG selector+CDI identities; 5 negative controls rejected at resolve/profile/selector stages | `go run ./experiments/provider-profile-cdi -out experiments/provider-profile-cdi/data/provider-profile-cdi.csv`; `go test ./pkg/deviceprovider`; `cd plugins/dra-driver && go test ./internal/driver` |
| [slice-accounting-e2e.md](slice-accounting-e2e.md) | Measured slice accounting through telemetry/protocol/extender/admission | 36 rows: 18/18 accounted pass; legacy 16 clean + 2 negative-control rows (4 unsafe admissions); telemetry rejects 4 malformed values | `go run ./experiments/slice-accounting-e2e -out experiments/slice-accounting-e2e/data/slice-accounting-e2e.csv`; `go test ./experiments/slice-accounting-e2e` |
| [boundaries.md](boundaries.md) | Claim limits | None | `make demo` |

Every pinned `scenario=` line is listed in `hack/expected-demo.txt` and checked by `make docs-check` against the simulator, both README files, and the page above. Trace lines use the `trace-` prefix and are pinned by the `pkg/replay` tests; the DRA page is pinned by the e2e scripts and their assertions, not by the demo.

## Page structure

Each page has the same sections:

| Section | Content |
|---|---|
| Claim | One sentence with the result and the direction |
| Setup | The controlled inputs, the baseline, and the tested path |
| Result | A table or a line with the reference result and the demo result |
| Boundary | What the setup does not cover |
| Reproduce | The exact command and the expected output |

A page that cannot fill Reproduce is not evidence. Move the claim to [boundaries.md](boundaries.md) or remove it.

## Reference demo

The reference demo runs in this repository. It is deterministic, small, and
printed by `make demo` or a named scenario. It shows the mechanism, not a full
experiment. A larger controlled matrix from an earlier research archive is not
reproduced here; do not cite it as a result of this repository.

Do not present a demo value as a production or fleet value.

## Adding a page

1. Pick one claim. If the sentence has two independent results, write two pages.
2. Run the scenario and copy the exact output.
3. Describe the baseline and the tested path without private infrastructure details.
4. State the platform and the conditions. If the result comes from one card, say so.
5. Write the boundary before the result feels persuasive.
6. Add the page to the table above and link it from the relevant document.
7. Run `make demo` from a clean checkout and confirm the output matches.
8. Run `make verify` before opening the pull request.

## Rules

- Every number has a unit and a source.
- A result from a controlled scenario is not a production result.
- A result from one card is not a fleet result.
- A mechanism difference is not a win over another scheduler.
- A missing measurement is stated, not filled with an estimate.
- A stale page is a defect. Re-run the command when the code changes.

## Provenance and upkeep notes

Frozen evidence bytes are not edited to add metadata or rewrite history. Where
an excerpt is historical or a raw log lives outside the repository, the page
states that explicitly and links the tracking gap. The dense capacity and
dense sensitivity repeat passes are now checked in beside their frozen base
CSVs with strict `artifactmeta/v1` sidecars (`<artifact>.meta.json`); the
frozen base bytes, pinned hashes, and log-excerpt numbers are unchanged.
Future or new experiment artifacts can use the strict JSON schema and
write/validate helpers under `experiments/internal/artifactmeta`
(`schema.json` in that package) and the `artifactmeta` command; historical
CSVs are not retroactively annotated. ADR 0022 adds
`experiments/README.md` with the full
reproduction-class inventory and expands `hack/verify-evidence-repro.sh` to
the other deterministic runners; historical missing/dirty sidecars remain
explicitly allowlisted and unchanged. ADR 0024 adds the frozen
`contract-model-v5` (14 rows), `contract-refinement-v2` (10 rows), and
`contract-closure-matrix` (66 rows) evidence with clean sidecars, bringing
`hack/verify-evidence-repro.sh` to 39 deterministic artifacts, and records the
P0 pre-activation cleanup and strict-evidence CLI/Helm guards; these remain
bounded/local checks, not a machine proof or real-environment claim. The DRA
1.35 raw-log refresh and durable observability raw-log storage remain open
under G-101. Current G-101 notes are on
[dense-capacity.md](dense-capacity.md), [dense-sensitivity.md](dense-sensitivity.md),
[dra-conformance.md](dra-conformance.md), and
[observability-live.md](observability-live.md); general rules are in
[experiment methodology](../docs/architecture/experiment-methodology.md) and
accepted scope is in [ADR 0005](../docs/adr/0005-local-gap-scope.md) (Accepted).

## Boundaries

Read [boundaries.md](boundaries.md) before repeating a claim outside this repository. The page lists the claims this project does not make: raw throughput, production readiness, real-cluster validation, real OOM measurement on the single-card platform, and a same-workload win over Volcano, Kueue, KAI, or HAMi.
