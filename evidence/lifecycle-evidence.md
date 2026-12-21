# Lifecycle evidence gating: legacy, strict evidence, and two-phase eviction

## Claim

On the fixed 3-profile × 20-seed grid (180 runs), the strict evidence arms
record zero premature release violations and zero duplicate rebind violations,
while the default `legacy` arm records 1,320 premature release violations and
457 duplicate rebind violations. The strict arms reject 1,740
(`evidence_gated`) and 1,680 (`two_phase_evict`) missing, partial, future, or
negative evidence attempts while keeping state and capacity unchanged, and keep
all pending-lease probes (240 per arm across the grid) on their legacy path.
Each strict arm holds
capacity and adds wait relative to `legacy`: 4,426 capacity-held ticks, 1,714
evidence-delay ticks, and 2,829 wait ticks versus 0, 0, and 257, with completed
workload pods falling from 720 to 516. The two-phase arm adds fail-closed
restart checks (9 per run versus 5 for `evidence_gated` and 3 for `legacy`) and
rebinds only after both release facts. All five pre-registered hypotheses are
supported; the safety and fail-closed behavior carries a measured throughput
and wait cost.

## Setup

The question, fixed inputs, trace model, arms, probe counts, metrics, and
criteria were pre-registered in
`experiments/lifecycle-evidence/README.md`.
The run is a local deterministic experiment over production package code with a
fake clock and synthetic observations; it does not invoke a real GPU, cluster,
or network service.

| Input | Value |
|---|---|
| Grid | 3 profiles × 20 seeds × 3 arms = 180 runs |
| Profiles | `prompt` (10 pods, 1-tick evidence delay), `delayed` (12 pods, 2-tick delay), `lossy` (14 pods, 4-tick delay) |
| Cards | 2 cards per profile, 4,096 MiB and 4 slices each, 1 slice per pod |
| Horizon / arrival window | 20 / 8, 22 / 8, 24 / 10 ticks by profile |
| Pod sizes | 512, 1,024, 1,536, 2,048 MiB; durations 3..6 ticks |
| Late evidence extra | 2 ticks; second preemption victim when the seed is odd |
| Seeds | 1..20 fixed, paired by profile and seed |
| Production paths | admission HTTP handler/client, file-backed `lease.Store` and `lease.Manager`, `execute.Executor`, `preempt.NewTwoPhaseEviction` |
| Metric types | exact deterministic integer counts; no wall-clock latency |

Arms:

- `legacy`: default admission/lease/executor behavior with no-evidence
  `Complete`, `Abort`, and `Evict`, and default no-evidence preemption eviction
  followed by an immediate bind.
- `evidence_gated`: strict `RequireTerminalEvidence` admission HTTP and
  executor, strict store/manager evidence checks, missing/partial/future/
  negative rejection probes, valid evidence completion/abort/eviction, and
  persistence/reopen checks.
- `two_phase_evict`: strict evidence gating plus the two-phase eviction
  coordinator: submission, draining, in-order and out-of-order Pod-gone and
  device-release observations, rebind only after both facts, rollback refusal
  after submission, mid-drain snapshot restore, and invalid snapshot rejection.

Every run rotates missing Pod-gone, missing device-release, and delayed
evidence roles over the first four workload pods, and every profile/seed has a
shared preemption schedule: victim-1 is missing Pod-gone for seeds `mod 4 = 2`
and missing device-release for seeds `mod 4 = 3`; even seeds observe facts
in order and odd seeds observe them out of order with delayed victim-2 facts.
In the strict and two-phase arms, complete-evidence seeds `mod 4` in `{0, 1}`
exercise successful rebind, while missing-evidence seeds `mod 4` in `{2, 3}`
keep capacity held through the horizon; `legacy` ignores the evidence schedule
and binds immediately in every seed.

## Baseline

`legacy` is the baseline: it binds through the same workload and preemption
card fixtures, but releases active capacity through the default evidence-free
methods. `evidence_gated` isolates strict admission, store/manager, and
executor evidence gating. `two_phase_evict` isolates the asynchronous
submission/draining/observation/rebind contract and snapshot fail-closed
restart behavior. The contract background is in
[formal-contract.md](../docs/architecture/formal-contract.md) (C3 terminal
occupancy and conservation).

## Result

Validity and determinism passed:

- V0: 180 data rows (3 profiles × 20 seeds × 3 arms), no duplicate cells.
- V1: two sequential runs produced byte-identical CSV files; the checked-in
  repeat file matches. Both SHA-256 values are
  `9fe4e7c21ef12600f300afdfa9fa4d175bd849971e5b4a1bb194aa43baf8b3a1`.
- V2: every strict evidence-arm row has zero premature release and zero
  duplicate rebind violations.
- V3: each profile/seed cell shares one generated trace and injection schedule
  across its three arms.
- V4: non-vacuity pins pass; `legacy` totals are positive and the runner
  reproduces the pinned cells from `TestRunnerReproducesPinnedCellsAndNegativeControl`.

Totals over the 180 rows (60 runs per arm):

| Metric | `legacy` | `evidence_gated` | `two_phase_evict` |
|---|---:|---:|---:|
| Premature release violations | 1,320 | 0 | 0 |
| Duplicate rebind violations | 457 | 0 | 0 |
| Rejected missing evidence | 0 | 1,740 | 1,680 |
| Pending unchanged | 240 | 240 | 240 |
| Capacity held ticks | 0 | 4,426 | 4,426 |
| Evidence delay ticks | 0 | 1,714 | 1,714 |
| Wait ticks | 257 | 2,829 | 2,829 |
| Completed | 720 | 516 | 516 |
| Restart fail-closed checks | 180 | 300 | 540 |
| Default parity checks | 240 | 240 | 240 |

Per-profile means over 20 seeds (safety, evidence rejection, and lifecycle):

| Profile | Arm | Premature | Duplicate | Rejected | Pending | Capacity held | Evidence delay | Wait | Completed | Restart | Parity |
|---|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| prompt | legacy | 20.00 | 6.00 | 0.00 | 4.00 | 0.00 | 0.00 | 1.95 | 10.00 | 3.00 | 4.00 |
| prompt | evidence_gated | 0.00 | 0.00 | 29.00 | 4.00 | 53.40 | 13.80 | 23.35 | 7.80 | 5.00 | 4.00 |
| prompt | two_phase_evict | 0.00 | 0.00 | 28.00 | 4.00 | 53.40 | 13.80 | 23.35 | 7.80 | 9.00 | 4.00 |
| delayed | legacy | 22.00 | 7.40 | 0.00 | 4.00 | 0.00 | 0.00 | 5.80 | 12.00 | 3.00 | 4.00 |
| delayed | evidence_gated | 0.00 | 0.00 | 29.00 | 4.00 | 69.90 | 25.60 | 44.00 | 9.05 | 5.00 | 4.00 |
| delayed | two_phase_evict | 0.00 | 0.00 | 28.00 | 4.00 | 69.90 | 25.60 | 44.00 | 9.05 | 9.00 | 4.00 |
| lossy | legacy | 24.00 | 9.45 | 0.00 | 4.00 | 0.00 | 0.00 | 5.10 | 14.00 | 3.00 | 4.00 |
| lossy | evidence_gated | 0.00 | 0.00 | 29.00 | 4.00 | 98.00 | 46.30 | 74.10 | 8.95 | 5.00 | 4.00 |
| lossy | two_phase_evict | 0.00 | 0.00 | 28.00 | 4.00 | 98.00 | 46.30 | 74.10 | 8.95 | 9.00 | 4.00 |

Frozen verdicts:

| Hypothesis | Criterion | Observed | Verdict |
|---|---|---|---|
| H1 | strict arms zero premature/duplicate; legacy positive totals | 0/0 in 120 strict rows; legacy 1,320 premature and 457 duplicate | **supported** |
| H2 | strict rejection at least 25 and held capacity positive; pending unchanged 4 every row; legacy rejection zero | 29 (`evidence_gated`) and 28 (`two_phase_evict`) rejections per row; held 43..116 per strict row; pending 4 in 180 rows; legacy rejection 0 | **supported** |
| H3 | two-phase zero violations, restart 9, positive held/delay/wait; restart 5 for evidence_gated and 3 for legacy | 0/0 violations; restart counts 9/5/3; two-phase held 43..116, delay 11..58, wait 3..113 | **supported** |
| H4 | per profile, both strict arms have greater summed held ticks, evidence delay, and wait, and lower completed than legacy | each strict arm: prompt 1,068/276/467 vs 0/0/39, completed 156 vs 200; delayed 1,398/512/880 vs 0/0/116, completed 181 vs 240; lossy 1,960/926/1,482 vs 0/0/102, completed 179 vs 280 | **supported** |
| H5 | default parity 4 every row; repeat bytes and hashes equal; 180 unique cells | 240 parity checks; identical SHA-256 `9fe4e7c2...`; 180 unique cells | **supported** |

H4 totals in the verdict table are summed over 20 seeds per profile for each
strict arm; both strict arms have the same summed cost counters, and the legacy
sums are identical for both comparisons. Paired
direction counts against `legacy` are uniform in every profile: both strict
arms are better in 20/20 seeds on premature release and duplicate rebind, worse
in 20/20 seeds on capacity-held ticks, evidence-delay ticks, and wait ticks,
and worse in 20/20 seeds on completed. These are exact deterministic counts,
not statistical estimates.

Reading and trade-offs:

- **Strict gating eliminates the observed premature and duplicate classes.**
  All 120 strict rows are zero on both violation counters, while `legacy`
  releases active leases without evidence and rebinds into slots before their
  evidence-complete ticks.
- **Missing and malformed evidence is rejected without mutation.** The strict
  arms reject missing, partial, future, and negative evidence across store,
  manager, executor, HTTP, and workload paths; state, revision, capacity, and
  evidence absence are asserted after each rejection. Pending leases keep
  their legacy no-evidence behavior in all 240 probes.
- **Two-phase eviction is fail-closed and ordered.** The coordinator keeps both
  victims active and capacity committed while draining, rejects early or
  partial rebinds, refuses rollback after accepted submissions, restores a
  valid mid-drain snapshot without returning capacity, and rejects tampered
  snapshots that claim release before both facts. Complete-evidence seeds
  rebind once after both victims release; missing-evidence seeds remain
  draining with capacity held to the horizon.
- **The safety cost is visible in wait and throughput.** Evidence delay and
  missing evidence hold capacity longer, so both strict arms have higher
  wait ticks and lower completed counts than `legacy` in every profile and seed.
  `evidence_gated` and `two_phase_evict` have identical cost counters in this
  trace because both wait for the second fact at the same tick; the two-phase
  arm records one fewer strict rejection probe and four additional fail-closed
  restart checks per run.

## Provenance notes

- The CSV is deterministic and has no wall-clock or environment columns. The
  checked-in primary and repeat files are byte-identical with SHA-256
  `9fe4e7c21ef12600f300afdfa9fa4d175bd849971e5b4a1bb194aa43baf8b3a1`.
- The checked-in `artifactmeta/v1` sidecars beside the primary and repeat CSVs
  record source commit `3d155e860e4fc1a501b71b7a314136954368dcda` with a clean
  working tree, generated 2026-12-21T06:59:03Z and 2026-12-21T06:59:04Z,
  Go 1.27.5, windows/amd64, and `Intel64 Family 6 Model 186 Stepping 2,
  GenuineIntel`.

## Boundary

- Local synthetic deterministic experiment only: no real GPU, cluster,
  network, Kubernetes controller, kubelet, DRA driver, or physical device
  failure.
- The production code paths are local package calls with a fake clock and
  synthetic evidence observations; missing and delayed evidence are modeled as
  absent or late facts, not real pod or device behavior.
- The workload admission card view is a synthetic full-capacity snapshot per
  profile card; capacity pressure comes from the workload ledger and live
  leases. The experiment does not test gate margin sensitivity, GPU scheduling
  quality, or real OOM/MIG behavior.
- Pending leases intentionally keep their legacy no-evidence path; the result
  does not claim strict evidence for pending reservation cancellation.
- Strictness flags on the store/manager and executor are in-process
  configuration in these paths; reopening a journal does not persist the
  strict flag, so an integration must reapply it after restart. The persistence
  checks exercise stored evidence validation and fail-closed open behavior, not
  deployment configuration.
- The two-phase coordinator's snapshot is caller-persisted; this experiment
  serializes it in memory/file-neutral JSON and rebuilds the executor from
  leases. It does not claim a production persistence or remote API integration.
- The fixed profile parameters, seeds, probe counts, and thresholds are
  pre-registered; changing them is a new experiment.

## Reproduce

```bash
go run ./experiments/lifecycle-evidence -out experiments/lifecycle-evidence/data/lifecycle-evidence.csv
go run ./experiments/lifecycle-evidence -out experiments/lifecycle-evidence/data/lifecycle-evidence-repeat.csv
sha256sum experiments/lifecycle-evidence/data/lifecycle-evidence.csv experiments/lifecycle-evidence/data/lifecycle-evidence-repeat.csv
go test -race -count=1 ./experiments/lifecycle-evidence
go vet ./experiments/lifecycle-evidence
```

Expected: 180 data rows, identical SHA-256
`9fe4e7c21ef12600f300afdfa9fa4d175bd849971e5b4a1bb194aa43baf8b3a1` for both
CSV files, all tests pass, and no vet findings.
