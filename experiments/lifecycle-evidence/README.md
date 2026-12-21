# Lifecycle evidence gating: legacy, strict evidence, and two-phase eviction

> Status: pre-registered ｜ frozen before the first recorded run.
>
> This file fixes the question, synthetic model, arms, evidence injections,
> metrics, hypotheses, and thresholds before the recorded CSV is generated. The
> runner, data files, and evidence page live in this repository. A later change
> is a new pre-registration with its own record; the old result stays under the
> old criteria.

## Question

On the same deterministic synthetic lifecycle trace, how do three terminal
release policies compare on premature release and rebind violations, rejection
of missing or malformed evidence, capacity held while evidence is pending,
queue wait, completion, restart fail-closed behavior, and default-behavior
parity?

- `legacy` uses the default evidence-free `Complete`, `Abort`, and `Evict`
  paths. It is expected to release capacity and rebind before Pod-gone and
  device-release evidence is observed.
- `evidence_gated` enables strict terminal evidence on admission HTTP, the
  lease store/manager, and the executor. Missing, partial, future, and negative
  evidence is rejected; capacity stays held until valid evidence releases it.
- `two_phase_evict` adds the two-phase preemption coordinator on top of strict
  evidence: submission, draining, Pod-gone and device-release observations in
  order or out of order, release only after both facts, rollback refusal after
  submission, and snapshot fail-closed restore across a simulated restart.

This is a local deterministic experiment over production package code with a
fake clock and synthetic observations. It is not a real GPU, cluster, or
upstream scheduler measurement.

## Fixed inputs

| Input | Value |
|---|---|
| Cards per profile | 2 |
| Card capacity | 4,096 MiB, 4 slices, 1 slice per pod |
| Pod memory sizes | 512, 1,024, 1,536, 2,048 MiB, drawn uniformly per pod |
| Pod duration | 3..6 ticks, drawn uniformly per pod |
| Logical clock | one tick is 1,000 logical milliseconds; all transitions use supplied timestamps |
| Seeds | 1..20 (fixed), paired across arms on the same generated trace |
| Grid | 3 profiles × 20 seeds × 3 arms = 180 runs |

The three load and evidence-delay profiles:

| Profile | Pods | Arrival window ticks | Horizon ticks | Evidence delay ticks | Late extra ticks |
|---|---:|---:|---:|---:|---:|
| `prompt` | 10 | 8 | 20 | 1 | 2 |
| `delayed` | 12 | 8 | 22 | 2 | 2 |
| `lossy` | 14 | 10 | 24 | 4 | 2 |

Seeds change pod memory sizes and durations through a fixed deterministic PRNG
keyed by profile and seed. Arrival ticks are spread uniformly over the profile
arrival window in pod order. Every arm in a profile/seed cell receives the same
trace and the same injection schedule.

## Trace model

- **Workload admission and completion.** A pod arrives at its arrival tick and
  waits in deterministic order. First-fit chooses the lowest-index card with a
  free slice slot and enough free memory. Admission goes through the real
  admission HTTP handler and client: the handler is configured with its own
  file-backed `lease.Store`, `AllowRequestCards`, and an optional
  `RequireTerminalEvidence` setting; the card view is a full-capacity snapshot
  at the request timestamp. The handler and store subtract live leases from the
  supplied card view. On success the response lease is active and the slot and
  memory are committed. A pod completes logically at bind tick plus duration.
- **Workload evidence injections.** For every run the first four pods receive
  rotated injection roles by seed: pod `(seed mod 4)` is missing Pod-gone
  evidence, pod `((seed + 1) mod 4)` is missing device-release evidence, and pod
  `((seed + 2) mod 4)` has delayed evidence by the profile late extra ticks. The
  remaining early pod is normal. Missing evidence is modeled as an absent fact:
  the available fact alone is attempted at the normal evidence time and then no
  complete evidence ever arrives. All pods use the profile evidence delay;
  normal pods complete when complete evidence is observed, missing pods remain
  held through the profile horizon, and delayed pods complete after the extra
  delay. A partial attempt for a missing or delayed pod is attempted at the
  normal evidence time.
- **Legacy release.** At the logical completion tick, `legacy` calls the
  default no-evidence completion endpoint through the client. The lease becomes
  terminal immediately, the slot and memory are freed, and the prior
  occupancy's evidence-complete tick remains in the future (or never arrives).
  A later bind into that slot before its evidence-complete tick is a duplicate
  rebind violation.
- **Strict release.** On normal and delayed completion, the strict arms call
  the evidence-bearing completion endpoint at the evidence-complete tick. A
  rejected partial attempt is verified to leave the lease active, the journal
  revision unchanged, and no terminal evidence stored. The slot and memory are
  freed only on a successful evidence-gated release.
- **Capacity and wait accounting.** Queue wait ticks are the sum, over the run's
  ticks, of arrived pods that are not yet bound in the workload plus one per
  tick that the preemption incoming pod waits before rebinding. Capacity held
  ticks are lease-ticks after a logical completion or preemption request where
  the lease remains active awaiting evidence; missing evidence holds until the
  horizon. Evidence delay ticks sum the ticks from logical completion or
  preemption request to the successful terminal release for occupancies that
  release. Completed counts workload pods whose occupancy reaches terminal
  release within the horizon. The preemption incoming pod is not counted in
  completed.
- **Preemption scenario.** Every run uses a dedicated card fixture with two
  active victims (2,048 MiB each) and an incoming 4,096 MiB pod. The same
  evidence schedule is shared across arms: victim-1 is missing Pod-gone for
  seeds `mod 4 = 2` and missing device-release for seeds `mod 4 = 3`; otherwise
  both victims receive both facts. First facts arrive at the profile evidence
  delay, second facts one tick later, and victim-2 is delayed by two additional
  ticks when the seed is odd. Even seeds observe Pod-gone then device-release;
  odd seeds observe device-release then Pod-gone. Seeds `mod 4` in `{0, 1}`
  complete both victims and permit a successful rebind; seeds `mod 4` in `{2,
  3}` keep victim-1 held through the horizon and deny rebind.

## Arms and production paths

| Arm | Admission HTTP | Lease store/manager | Executor | Preemption |
|---|---|---|---|---|
| `legacy` | default handler, no-evidence complete/abort | default store/manager, no-evidence complete/abort | default `Complete`/`Abort`/`Evict` | default no-evidence `Evict` then `Bind` |
| `evidence_gated` | strict handler, evidence complete/abort, rejection probes | strict store/manager, persistence/reopen checks | strict `RequireTerminalEvidence`, `*WithEvidence` completion/abort/eviction | strict `EvictWithEvidence` only after complete evidence |
| `two_phase_evict` | strict handler, evidence complete/abort, rejection probes | strict store/manager, persistence/reopen checks | strict `RequireTerminalEvidence`, `*WithEvidence` | `NewTwoPhaseEviction` start, draining, observations, rebind, rollback, snapshot restore |

All arms also run the same four pending-lease probes (manager, store, executor,
and admission HTTP pending reserve then abort/unreserve). Pending leases keep
their legacy no-evidence behavior in strict mode; these probes count as
`pending_unchanged`.

Every run executes these dedicated strict rejection probes in the two strict
arms (25 total before workload partial attempts):

- Store: 8 active-lease rejections (complete/abort with missing, partial,
  future, and negative evidence).
- Manager: 3 active-lease rejections (claim without evidence, release without
  evidence, claim with partial evidence).
- Executor: 8 active-lease rejections (legacy complete/abort/evict without
  evidence, transactional evict without evidence, and `*WithEvidence` partial,
  partial, future, and negative cases).
- Admission HTTP client: 6 active-lease rejections (complete/abort without
  evidence, partial, future, and negative evidence).

Each rejection checks the expected error and verifies that the lease remains
live, its terminal evidence is absent, the journal revision is unchanged, and
the directory capacity is unchanged. A rejected attempt that mutated state is
not counted as a valid rejection; the runner fails instead.

The legacy arm exercises the default counterparts: no-evidence completion and
abort on the admission HTTP probe, default store completion and abort, default
manager claim, and default executor completion, abort, eviction, and rebind.
Those accepted releases are counted as premature release violations; the
executor and preemption rebinds while evidence is unobserved are counted as
duplicate rebind violations.

### Default parity checks

Every run, in every arm, executes four fresh default-mode parity checks:
manager claim without evidence, store complete without evidence, executor
complete without evidence, and admission HTTP complete without evidence. Each
passing check increments `default_parity`; the expected value is 4 in every
row.

### Restart and fail-closed checks

Every run executes lease journal persistence/reopen checks on a dedicated
store:

1. Reopen preserves a terminal lease and the expected evidence (present and
   equal in strict arms, absent in `legacy`).
2. Replaying the same completion request ID returns the existing terminal
   lease with unchanged revision.
3. A new transition on the terminal lease is rejected with unchanged revision.
4. Strict arms only: a copied journal with a negative stored evidence timestamp
   fails to open with invalid terminal evidence.
5. Strict arms only: a copied journal with evidence attached to an active lease
   fails to open with invalid terminal evidence.

The `two_phase_evict` arm adds four restart/fail-closed checks: rollback after
accepted submissions is refused without state or capacity change; a valid
mid-drain snapshot restores to draining with capacity still held and no rebind;
a tampered snapshot marking an active victim released is rejected; and a
tampered snapshot claiming the attempt released with unreleased victims is
rejected. Both rejected restores leave leases and capacity unchanged.

Expected `restart_fail_closed` counts are therefore 3 for `legacy`, 5 for
`evidence_gated`, and 9 for `two_phase_evict` in every row.

## Metrics

One CSV row per run:

```text
profile,seed,arm,premature_release_violations,duplicate_rebind_violations,
rejected_missing_evidence,pending_unchanged,capacity_held_ticks,
evidence_delay_ticks,wait_ticks,completed,restart_fail_closed,default_parity
```

- `premature_release_violations`: active leases terminalized or capacity
  released before complete Pod-gone and device-release evidence was observed.
  Zero in strict arms is the safety condition; positive in `legacy` is the
  negative control.
- `duplicate_rebind_violations`: accepted binds or rebinds into a card slot
  whose prior occupancy has not reached its evidence-complete tick, or an
  accepted rebind before both facts. Zero in strict arms is required; positive
  in `legacy` is the negative control.
- `rejected_missing_evidence`: expected rejections of missing, partial, future,
  or negative evidence where the lease and capacity stayed unchanged.
- `pending_unchanged`: pending-lease probes that preserved legacy no-evidence
  behavior under the arm's strictness setting.
- `capacity_held_ticks`: lease-ticks held after logical completion or
  preemption request while awaiting complete evidence, including missing
  evidence held through the horizon.
- `evidence_delay_ticks`: ticks from logical completion or preemption request
  to evidence-confirmed terminal release for occupancies that released.
- `wait_ticks`: workload pending pod-ticks plus preemption incoming wait ticks.
- `completed`: workload pods whose occupancy reached terminal release within
  the horizon.
- `restart_fail_closed`: number of expected persistence/reopen and two-phase
  fail-closed checks passed.
- `default_parity`: number of the four fresh default-mode parity checks passed.

All metrics are exact deterministic counts. The CSV is generated twice from
the same commit with no other CPU-heavy work; the primary and repeat files must
be byte-identical with equal SHA-256.

## Hypotheses and frozen criteria

**H1 (premature release and duplicate rebind).**

- H1a: `evidence_gated` and `two_phase_evict` have zero
  `premature_release_violations` and zero `duplicate_rebind_violations` in every
  row.
- H1b: summed over the grid, `legacy` has positive
  `premature_release_violations` and positive `duplicate_rebind_violations`.

H1 is supported only if H1a and H1b hold.

**H2 (evidence rejection and held capacity).**

- H2a: in every `evidence_gated` and `two_phase_evict` row,
  `rejected_missing_evidence >= 25` and `capacity_held_ticks > 0`.
- H2b: every row has `pending_unchanged == 4`; every `legacy` row has
  `rejected_missing_evidence == 0`.

H2 is supported only if H2a and H2b hold.

**H3 (two-phase ordering and fail-closed restart).**

- H3a: every `two_phase_evict` row has zero premature and duplicate violations,
  `restart_fail_closed == 9`, positive `capacity_held_ticks`, positive
  `evidence_delay_ticks`, and positive `wait_ticks`.
- H3b: every `evidence_gated` row has `restart_fail_closed == 5`, and every
  `legacy` row has `restart_fail_closed == 3`.

H3 is supported only if H3a and H3b hold. The runner additionally asserts that
successful two-phase rebinds happen only after all victims are released and
that successful evidence-arm rebinds occur in the complete-evidence seeds.

**H4 (cost of evidence gating).**

For every profile, compared with `legacy` over its 20 seeds:

- H4a: `evidence_gated` and `two_phase_evict` have greater summed
  `capacity_held_ticks` and greater summed `evidence_delay_ticks`.
- H4b: `evidence_gated` and `two_phase_evict` have greater summed `wait_ticks`
  and lower summed `completed`.

H4 is supported only if H4a and H4b hold. A negative or partial outcome is
reported as a negative or mixed result, including the measured trade-off.

**H5 (determinism and default parity).**

- H5a: every row has `default_parity == 4`.
- H5b: the two sequential runs produce byte-identical CSV files with equal
  SHA-256, the checked-in repeat artifact matches, and the grid has all 180
  unique profile/seed/arm cells.

H5 is supported only if H5a holds and the repeat/hash/row checks pass.

## Validity checks

- **V0.** The CSV has 180 data rows, one for every profile × seed × arm cell.
- **V1.** Two sequential full runs produce byte-identical CSV files with equal
  SHA-256, including the checked-in repeat file.
- **V2.** No strict evidence-arm row has a premature release or duplicate
  rebind violation; the test fails if any appears.
- **V3.** Every arm in a profile/seed cell uses the same generated trace and
  injection schedule; only admission strictness, release path, or preemption
  coordinator changes.
- **V4.** Non-vacuity: negative-control sums are positive for `legacy`, strict
  rejection counts are at least 25, and the fixed cells in the test are
  reproduced by the runner.

## Reporting rules

- Report all 180 rows, every profile, every seed, and every arm.
- Report each hypothesis as supported or not supported, including negative and
  cost outcomes.
- Report per-profile means and summed totals; pair by profile and seed.
- Do not describe this local synthetic experiment as a real GPU, cluster,
  production, or upstream scheduler result.
- Every number on the evidence page is copied from the CSV or derived from it
  by the recorded commands.

## Reproduce

```bash
go run ./experiments/lifecycle-evidence -out experiments/lifecycle-evidence/data/lifecycle-evidence.csv
go run ./experiments/lifecycle-evidence -out experiments/lifecycle-evidence/data/lifecycle-evidence-repeat.csv
sha256sum experiments/lifecycle-evidence/data/lifecycle-evidence.csv experiments/lifecycle-evidence/data/lifecycle-evidence-repeat.csv
go test -race -count=1 ./experiments/lifecycle-evidence
```

Run the two experiment passes sequentially with no other CPU-heavy work.

## Boundary

- Synthetic and deterministic only: no real GPU, no cluster, no network
  service, no wall-clock measurement.
- The production code exercised is local: admission HTTP handler and client,
  file-backed lease store and manager, executor, and two-phase eviction
  coordinator. External Kubernetes controllers, kubelet, DRA, and drivers are
  not invoked.
- Evidence is represented by synthetic observations at logical ticks. Missing
  and delayed evidence are modeled as absent or late facts, not real pod or
  device failures.
- The admission card view is a synthetic snapshot with ample headroom per
  profile card; capacity pressure comes from the workload ledger and live
  leases. The experiment does not test GPU scheduling quality or gate margin
  sensitivity.
- The profile parameters, seeds, probe counts, and thresholds are fixed here.
  Changing them is a new pre-registration.
