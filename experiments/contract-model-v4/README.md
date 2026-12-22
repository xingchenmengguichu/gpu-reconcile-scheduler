# Contract model v4: bounded audit-gap refinement models

> Status: recorded; last updated: 2026-12-22.
>
> Frozen CSV: `experiments/contract-model-v4/data/contract-model-v4.csv` with
> repeat and clean `artifactmeta/v1` sidecars. Recorded SHA-256:
> `1a10f4a12592b3d9e8c090f4530c3e69a3c04678ac0eadca886adae64277f4e0`
> (62 data rows + header; repeat bytes identical).

This directory contains dependency-free bounded transition models for strict
reconciliation-contract rules identified as v2/v3 audit gaps. It is a
deterministic local finite-state check over synthetic abstractions. It is
**not** a machine-checked proof, **not** model checking of production code,
and **not** evidence about real GPUs, clusters, etcd deployments, hardware, or
production readiness. Frozen v2/v3 artifacts and production code are not
changed or re-used as model-checking targets.

## Question

Under the explicit finite bounds and fail-closed search caps below, does every
contract arm have zero invariant violations while every constructed mutant or
legacy negative-control arm reaches at least one violation of its designated
primary counter?

The second question is negative-control adequacy: if a rule is removed from
one arm, does the bounded exploration reach a state that the contract arm
forbids? A missed mutant fails the run rather than being reported as support.

## Grid

There are **16 models, 16 contract arms, 45 mutants, and 1 legacy
negative-control arm: 62 `(model, arm)` rows**. Every row starts from one
fixed initial state and performs deterministic breadth-first exploration.
There are no random seeds, sampled inputs, wall-clock inputs, or external
services.

| Model | Bounded state | Contract invariant / rule | Arms and expected primary counter |
|---|---|---|---|
| `recovery_capacity` | One lease; live phase empty/pending/active/released/expired/failed; durable phase; crashed and returned flags | Capacity is returned only after the terminal state is durable; no reachable state has a live lease and returned capacity | `contract`; `mutant_return_without_durable_terminal`; `mutant_resurrect_terminal_on_restore` → `capacity_resurrection_violation` |
| `window_terminal` | One active lease on a one-unit card; clock 0..3; held span 1 tick; optional hard end and two evidence bits | An active nonterminal lease occupies capacity until it transitions to a terminal state, even at/after hard end and after both evidence bits | `contract`; `mutant_free_at_hard_end`; `mutant_free_with_evidence_before_terminal` → `preterminal_window_release_violation` |
| `activation_window` | Clock 0..4; Start=1; four profiles: scheduled-end only, hard end earlier/equal/later than scheduled end | Activation requires `now >= Start`, `now < scheduled_end`, and, when present, `now < hard_end` | `contract`; `mutant_ignore_activation_start`; `mutant_ignore_scheduled_end`; `mutant_ignore_hard_end` → `activation_window_violation` |
| `durable_policy` | Ever-enabled, runtime policy, reopened, done, terminal-evidence flags | Once strict policy is enabled it survives reopen without mutation; after reopen an evidence-free terminal transition is rejected | `contract`; `mutant_drop_policy_on_reopen`; `mutant_allow_evidence_free_terminal` → `durable_policy_violation` |
| `evidence_bounds` | Clock 0..5; raw PodGone/DeviceReleased records with timestamps 0..6; four independent Start/Activation profiles | Terminal acceptance requires both bits and valid in-lifetime timestamps: nonzero, at/after Start and Activation, and not in the future | `contract`; `mutant_accept_zero_evidence_timestamp`; `mutant_accept_prestart_evidence`; `mutant_accept_before_activation_evidence`; `mutant_accept_future_evidence`; `mutant_ignore_pod_gone_bit`; `mutant_ignore_device_released_bit` → `evidence_bounds_violation` |
| `slice_accounting` | Card capacity 4 slices; 10 request/measurement profiles; measured free memory 1024 or 2048 MiB; request memory 0, 1536 MiB | Strict accounting requires known measured slices, valid in-range measured occupancy, `measured_used + request_slices <= capacity`, and memory fit | `contract`; `mutant_ignore_slice_accounting`; `legacy_ignore_slice_accounting` → `slice_accounting_violation` |
| `dual_channel` | 10 profiles over pending/active/terminal phase, lease activation/start, declared sample timestamp (0 = fallback), measured sample timestamp | Declared and measured overlay decisions use their own sample times independently; pending always overlays; terminal never overlays | `contract`; `mutant_declared_uses_measured_time`; `mutant_measured_uses_declared_time`; `mutant_ignore_activation_timestamp`; `mutant_ignore_pending_overlay`; `mutant_missing_declared_fallback` → `dual_channel_violation` |
| `restore_conflict` | First live lease fixed; second restored record variants: clean, duplicate live allocation, claim, device, or partition | Restore rejects every duplicate live allocation/claim/device/partition conflict and accepts the clean record | `contract`; `mutant_ignore_allocation_conflict`; `mutant_ignore_claim_conflict`; `mutant_ignore_device_conflict`; `mutant_ignore_partition_conflict` → `restore_conflict_violation` |
| `activation_revalidation` | Pending lease with snapshot generation and device generation, baseline 1, changed 2 | Atomic activation revalidates both snapshot and device generation before activating | `contract`; `mutant_ignore_snapshot_change`; `mutant_ignore_device_change` → `activation_revalidation_violation` |
| `replacepool_stale` | Pool replacement flag, old exact-device claim live flag, new device claim flag | After a DRA pool replacement, a live stale old claim blocks a new device allocation until the old claim is released | `contract`; `mutant_ignore_stale_claim` → `replacepool_stale_violation` |
| `replay_evidence` | Terminal stored evidence `(PodGone, DeviceReleased, tick)=(true,true,2)`; five replay offers | Replay must match the stored terminal evidence exactly; mismatching or missing evidence is rejected | `contract`; `mutant_accept_bit_mismatch`; `mutant_accept_timestamp_mismatch`; `mutant_accept_missing_evidence` → `replay_evidence_violation` |
| `pending_reclaim` | Pending lease profile with DeviceID exact flag and Source empty/unknown/placement/DRA; idle and reclaimed flags | Pending exact-device leases are structurally protected from idle reclaim regardless of Source, including empty and unknown Source | `contract`; `mutant_source_only_guard`; `mutant_ignore_exact_device_pending` → `pending_reclaim_violation` |
| `strict_config` | Boolean config mask: Gate.Disabled and strict activation/freshness/slice flags; 16 combinations | Configs with `Disabled` plus any strict activation, freshness, or slice flag are rejected; disabled-only and strict-enabled configs stay valid | `contract`; `mutant_allow_disabled_strict_activation`; `mutant_allow_disabled_strict_freshness`; `mutant_allow_disabled_strict_slice` → `strict_config_violation` |
| `eviction_snapshot` | Live and durable phases active/evicting/terminal, returned flag, snapshot saved/phase/corrupt flags, crashed/closed/unsafe-restore flags | Capacity returns only after terminal is durable; stale, corrupt, or missing snapshots fail closed on restore; restore never resurrects terminal into live | `contract`; `mutant_return_before_terminal_persisted`; `mutant_accept_stale_snapshot`; `mutant_accept_corrupt_snapshot`; `mutant_resurrect_terminal_on_restore` → `eviction_snapshot_violation` |
| `etcd_fencing` | Current term 1..2, election session 1..2, ModRevision 1..3; failover action; writer attempts carry all three guards | A writer mutation must match current term, election session, and ModRevision; failover advances term/session and revision | `contract`; `mutant_ignore_term`; `mutant_ignore_session`; `mutant_ignore_revision` → `etcd_fencing_violation` |
| `fair_progress` | Two requests; phases queued/held/active/waiting/terminal; round-robin Turn; bounded Steps 0..8 | Under bounded round-robin fairness and timeout, every fair execution from every reachable nonterminal state reaches all-terminal within 8 steps | `contract`; `mutant_no_timeout`; `mutant_unfair_environment` → `fair_progress_violation` |

### Why the profile grids are shaped this way

- `activation_window` includes a hard end strictly before, equal to, and after
  the scheduled end. A mutant that ignores only the hard-end check leaks at the
  earlier hard-end profile; scheduled/equal/later boundary states are still
  checked against the remaining rules. Contract activation is rejected early,
  at/after scheduled end, and at/after an applicable hard end.
- `evidence_bounds` separately models nonzero, pre-start, before-activation,
  future, and missing-bit leaks. Four Start/Activation profiles cover
  activation before Start, Start before activation, equality, and a later
  activation so the two lower bounds each have a distinguishing case. Raw
  observation records may be stored before validation; every transition to
  terminal validates both bits and both timestamps. A zero timestamp is a
  wildcard only in the zero-timestamp mutant; other timestamp bounds still
  apply to positive timestamps.
- `slice_accounting` has 10 profiles named: `unknown_zero`, `unknown_nonzero`,
  `negative_measured`, `out_of_range_measured`, `hidden_measured_occupancy`,
  `capacity_fit`, `slice_overflow`, `memory_shortfall_slices_fit`, `memory_fit`,
  and `full_card_zero_request`. The hidden occupancy profile has declared usage
  0 and measured usage 4. Strict accounting rejects it; the legacy and
  ignore-accounting arms still enforce the memory-fit predicate, so the
  memory-shortfall profile stays rejected in every arm and demonstrates that
  slice accounting is independent of memory fitness.
- `dual_channel` separates declared sample, lease activation (with Start
  fallback), and measured sample timestamps. Profiles include both ordering
  directions, equal boundaries, missing declared fallback, pending, terminal,
  and zero-activation fallback. Conflating a channel's sample time with the
  other channel's time is therefore observable.
- `etcd_fencing` enumerates writer attempts carrying all three guard values.
  The original old-writer triple `(term=1, session=1, revision=1)` is rejected
  after failover by the contract and by every single-guard mutant. Each
  single-guard mutant is instead detected by a credential triple differing
  only on the disabled guard (for example, stale term with current session and
  revision); the contract still rejects it.
- `pending_reclaim` explicitly includes exact-device profiles for empty and
  unknown Source, plus placement/DRA sources and a non-exact control. The
  source-only mutant leaks on empty/unknown Source; the contract's structural
  guard rejects all exact-device pending reclaim attempts.

## Counters, criteria, and verdicts

Each model has exactly one primary violation counter (the 16 column names in
the schema below). One CSV row per `(model, arm)` records the number of
distinct reachable states whose model-specific invariant is violated. The
model primary counter receives that count; the other 15 counters are zero.
`total_violations` is always the sum of all 16 counters. This differs from
v2's edge-counter style and is stated here to avoid mixing count semantics.

- A **contract arm** must have `violations = 0`, `total_violations = 0`, and
  `verdict = pass`.
- A **mutant or legacy negative-control arm** must have its primary counter
  `> 0`, `total_violations > 0`, and `verdict = violation_detected`.
- A non-zero contract arm yields `contract_failed`; a zero negative-control
  arm yields `mutant_missed`. `validateCriteria` rejects either condition and
  the command exits non-zero without writing a CSV.
- Expected grid totals are checked by tests: 16 contract arms and 46 expected-
  violation arms among 62 rows, with one contract arm per model.
- State, transition, and depth limits fail closed. Exceeding a limit returns an
  error before serialization, so no truncated CSV is produced. Criteria are
  validated before `writeCSV`.

`fair_progress` uses a stronger state-level check: its violation predicate is
true for a reachable state when the recursive universal check shows that not
every legal fair continuation reaches all-terminal within 8 steps. Thus a
contract arm must have zero such states, while the two mutant arms reach
non-guaranteed states.

## Fairness assumptions for `fair_progress`

The liveness check is deliberately narrow and conditional:

1. Exactly two requests exist; no arrivals, cancellations from outside, or
   unbounded work are modeled.
2. The environment serves nonterminal requests in round-robin order. This is a
   bounded round-robin implementation stronger than weak fairness in this
   finite model: a nonterminal request is not skipped more than one turn, so
   it gets bounded wait. A terminal request is skipped when another request is
   nonterminal.
3. A held request can move to active or waiting on its service turn. A waiting
   request can leave waiting only through a timeout transition on its next
   service turn; `mutant_no_timeout` replaces that with a bounded stuttering
   step.
4. Every transition increments the bounded step counter; a state at step 8
   that is not all-terminal is a liveness failure. No real-time clock, Pod
   readiness service level, scheduler fairness under contention, crash
   recovery, or HA guarantee is modeled.
5. `mutant_unfair_environment` always serves request 0 (even after request 0
   is terminal) and can starve request 1. It shows why the fairness assumption
   is needed; it is not a model of an allowed environment.
6. The contract model's liveness claim is only: every reachable nonterminal
   state, under these assumptions and bounded steps, reaches all-terminal under
   every legal fair continuation. Conditional progress remains conditional on
   timeout/telemetry availability in the real system.

## Fail-closed bounds

Global search limits per arm:

- reachable states: `200,000`;
- explored transitions: `4,000,000`;
- shortest-path search depth: `48`.

The exploration is breadth-first with a visited set. If an expansion would
exceed a state, transition, or depth limit, the run errors and writes nothing.
Per-model state spaces are intentionally small; the largest bounded clock and
timestamp domains are clock `0..5` and evidence timestamps `0..6` in
`evidence_bounds` (plus a setup state). No randomized or environment-derived
input exists.

## CSV schema

One header row plus 62 rows in grid order. Columns, in order (23 columns):

```text
model,arm,reachable_states,transitions,max_depth,
capacity_resurrection_violation,preterminal_window_release_violation,
activation_window_violation,durable_policy_violation,evidence_bounds_violation,
slice_accounting_violation,dual_channel_violation,restore_conflict_violation,
activation_revalidation_violation,replacepool_stale_violation,
replay_evidence_violation,pending_reclaim_violation,strict_config_violation,
eviction_snapshot_violation,etcd_fencing_violation,fair_progress_violation,
total_violations,verdict
```

`reachable_states` is the visited-state count, `transitions` counts applied
edges including edges to already visited states, and `max_depth` is the
maximum shortest-path depth among discovered states.

## Tests

- `main_test.go`: 16-model/62-row grid and one-contract-per-model checks;
  every non-contract primary counter positive and verdict detected; contract
  zeros; exact 23-column header and 62-row CSV; byte-identical repeat runs and
  temp-file writes; fail-closed state/transition/depth caps; rejection of
  injected contract failures, missed mutants, and truncated row sets.
- `models_test.go`: recovery return/restore resurrection sequence, window
  hard-end and evidence occupancy, activation start/scheduled/hard boundary
  truth table, durable reopen evidence-free terminal, evidence timestamp/bit
  validation and valid in-lifetime completion, slice profile grid including
  hidden occupancy and memory shortfall, and dual-channel conflation checks.
- `rules_test.go`: restore conflict variants, atomic activation revalidation,
  ReplacePool stale-claim blocking, replay evidence offers, pending reclaim
  Source structural protection, strict config mask matrix, eviction snapshot
  return/persistence and stale/corrupt/missing fail-closed and resurrection,
  etcd failover/stale-writer checks, and fair-progress fairness assumptions and
  terminal path.

## Reproduce

```bash
go run ./experiments/contract-model-v4 -out experiments/contract-model-v4/data/contract-model-v4.csv
go run ./experiments/contract-model-v4 -out experiments/contract-model-v4/data/contract-model-v4-repeat.csv
sha256sum experiments/contract-model-v4/data/contract-model-v4.csv experiments/contract-model-v4/data/contract-model-v4-repeat.csv
go test -race -count=1 ./experiments/contract-model-v4
go vet ./experiments/contract-model-v4
bash hack/verify-evidence-repro.sh
```

The frozen CSV/repeat/sidecars were generated from clean commit
`ed53248100a5f737f95b2dcd668210b793db8ec7`; `frozen_test.go` pins the SHA-256.

## Limits and negative-result rules

- This is synthetic, bounded, local model exploration. It does not prove
  production correctness, asynchronous refinement, C/Go implementation
  equivalence, security, real-time liveness, HA, or hardware behavior.
- Mutants are hand-constructed one-rule negative controls, not an exhaustive
  mutation campaign. A detected mutant supports only that constructed rule
  switch under the modeled bounds.
- `fair_progress` is conditional on its explicit round-robin, timeout, finite-
  request, finite-step assumptions and does not claim general fairness or
  starvation freedom outside them.
- If a contract arm violates or a mutant is missed, report that hypothesis as
  failed and fix the model or arm; do not edit counters or bounds after seeing
  data to hide the result.
- The frozen v2/v3 artifacts are unchanged; these v4 models add corrected
  abstractions rather than retroactively rewriting historical results.
