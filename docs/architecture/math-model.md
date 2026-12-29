# Mathematical model of the active core

> Status: formal model for the active repository ｜ last updated: 2026-12-22.
>
> This page defines the notation and the properties that the active code claims.
> It describes `pkg/reconcile`, `pkg/feasibility`, `pkg/scoring`, `pkg/lease`,
> `pkg/execute`, `pkg/ledger`, `pkg/gang`, the DRA generation rule, and the
> opt-in `pkg/topology` model. It does not import the archived repository's
> formulas as active behavior; where an archive method is relevant it is marked
> as a migration target.
>
> The full state transition model, contract properties C1–C5, proof sketches,
> assumptions, and code/evidence mapping are in [formal-contract.md](formal-contract.md).
> This page remains the concise predicate/derivation reference; if the two ever
> disagree, the mapping in formal-contract.md and the code/tests are authoritative.

## 1. Notation

| Symbol | Meaning | Code field |
|---|---|---|
| \(c \in C\) | A GPU card | `model.Card` |
| \(S_c\) | Slice capacity | `Card.SliceCount` |
| \(u_c\) | Used slices | `Card.UsedSlices` |
| \(M_c\) | Memory capacity (MiB) | `Card.MemoryMiB` |
| \(D_c\) | Declared free memory (MiB) | `Card.DeclaredFreeMiB` |
| \(R_c\) | Measured free memory (MiB) | `Card.MeasuredFreeMiB` |
| \(U_c\) | Measured used memory (MiB) | `Card.MeasuredUsedMiB` |
| \(U^s_c\) | Measured used memory by sensitive pods | `Card.SensitiveUsedMiB` |
| \(t_c\) | Measurement timestamp (ms) | `Card.MeasuredAtMillis` |
| \(t^D_c\) | Optional declared-view sample timestamp (ms) | `Card.DeclaredSampledAtMillis` |
| \(z_c\) | Stale flag | `Card.Stale` |
| \(p\) | A scheduling request | `model.Pod` |
| \(s_p\) | Requested slices | `Pod.Slices` |
| \(m_p\) | Requested memory (MiB) | `Pod.MemoryMiB` |
| \(\mu\) | Reconciliation margin (MiB) | `reconcile.Gate.MarginMiB` |
| \(A\) | Maximum sample age (ms) | `reconcile.Gate.MaxAgeMillis` |
| \(A_D\) | Optional maximum declared-view sample age (ms; 0 disables) | `reconcile.Gate.DeclaredMaxAgeMillis` |
| \(t\) | Decision clock (ms) | `reconcile.Gate.NowMillis` |
| \(L\) | A lease | `model.Lease` |
| \(\alpha_L\) | Lease activation timestamp (ms, optional) | lease activation timestamp |

Free slices are \(S_c - u_c\) (`Card.FreeSlices`); the declared-versus-measured
gap is \(D_c - R_c\) (`Card.GapMiB`).

## 2. Admission predicates

### 2.1 Reconciliation gate

With the gate enabled, a card is admitted only when

\[
G(p,c) \iff
\neg z_c \;\land\;
\neg(t > 0 \land t_c > t) \;\land\;
\bigl(A = 0 \lor (t > 0 \land t_c > 0 \land t - t_c \le A)\bigr)
\;\land\;
\bigl(A_D = 0 \lor (t > 0 \land t^D_c > 0 \land t^D_c \le t \land t - t^D_c \le A_D)\bigr)
\;\land\; R_c - \mu \ge m_p .
\]

The future-sample rejection is independent of \(A\): a positive clock \(t\)
with \(t_c > t\) is stale even when the age check is disabled (\(A=0\)). The
age disjunction only governs how old a non-future sample may be. The
implementation also rejects negative requests or margin, and treats a sample
timestamp in the future as stale (`pkg/reconcile/reconcile.go`). The
declared-view freshness check is **opt-in** (`A_D=0` by default, preserving all
legacy results); when enabled, a missing, zero, future, or older declared
timestamp is rejected as `declared_stale` (`DeclaredSampledAtMillis`,
`DeclaredMaxAgeMillis`). Declared and measured timestamps are independent and
neither is synthesized from the other. `Disabled` bypasses every check; it is
an explicit operator override, not the default path. Collector sample timestamps
come from an explicit option or a conservative collection timestamp rather than
a later parse clock, so slow conversion cannot make a sample appear fresher
than it is; a future timestamp is rejected by ingestion and gate policy. The
trust check fails closed on negative clock/configuration inputs rather than
treating them as disabled.

**Input domain and overflow.** The predicates are stated over non-negative
memory and slice quantities. The gate rejects negative requests and margin
directly; telemetry, audit, and admission validation reject negative or
overflowing card fields before scheduling, using
`model.ValidMemorySplit(total, free, used)` so `free + used <= total` cannot
wrap int64. Within that domain the comparison is evaluated as
\(R_c - \mu \ge m_p\) on non-negative int64 values, so it avoids computing
\(m_p + \mu\), which could overflow for extreme values. A card outside the
domain is rejected upstream, not admitted by the gate.

**What the gate does not do.** It reads only the measured free memory. Declared
memory is checked by feasibility; an opt-in cross-channel consistency library
exists in `pkg/trust` (`evidence/trust-check.md`) but is not called by the
default gate or extender. The phrase "compare declared and measured before
bind" therefore means the conjunction of the gate and feasibility, not an
equality test between the two channels. C1 is explicitly a measured-memory
gate plus declared-slice feasibility by default: hidden slice occupancy is
outside the default predicate (an explicit A3 fail-open boundary). Cards may
optionally carry measured-slice fields; the opt-in `RequireSliceAccounting`
check fails closed on unknown, malformed, hidden/over-capacity slice
occupancy. The opt-in `RequireFreshActivation` revalidates the gate and
feasibility again at activation time; strict freshness configuration and the
C1/C5 refinements are recorded in [formal-contract.md](formal-contract.md),
[ADR 0020](../adr/0020-contract-enforcement-refinements-and-model-v2.md), and
[ADR 0021](../adr/0021-strict-enforcement-production-integration.md). ADR 0021
lands the production integration of durable sticky terminal evidence with a
lifetime lower bound, activation-window enforcement, the opt-in measured-slice
channel, and strict two-phase terminal evidence, with local deterministic
evidence in [lease-identity](../../evidence/lease-identity.md),
[slice-accounting](../../evidence/slice-accounting.md),
[strict-hard-end](../../evidence/strict-hard-end.md),
[controller-progress](../../evidence/controller-progress.md), and
[contract-model-v3](../../evidence/contract-model-v3.md); real telemetry and
provider boundaries remain owner-gated.

**Declared-channel fallback.** When no allocator-supplied declared view is
configured (`-declared-file`), the collector defaults the declared channel to
the measured one: \(D_c = R_c\) and \(u_c = 0\)
(`docs/operations/collector.md`). In that fallback the gap \(D_c - R_c\) is
structurally zero and the declared/lease checks below are vacuous; the declared
channel is independent evidence only when a declared view is actually supplied.
The API, journal schema, and gate semantics do not change under the fallback.

### 2.2 Feasibility

\[
F(p,c) \iff
\neg z_c \;\land\; s_p \le S_c - u_c \;\land\; m_p \le D_c .
\]

`pkg/feasibility` returns the first failing reason and does not check sample
age; the gate owns the age check. A placement is admitted by the core only
when \(G(p,c) \land F(p,c)\).

With opt-in `FormPolicy=strict`, \(F\) is conjoined with the card-form
predicate: `timeslice` keeps the inequality above; `whole` and `vgpu` require
a positive-capacity empty card with \(u_c=0\) and \(D_c=M_c\), and the pod must
reserve all card slices \(s_p=S_c\) with a positive memory request
\(0 < m_p \le M_c\), so a whole/vGPU card can host at most one full-card lease
while the request can still fit real usable capacity under the normal gate
margin, freshness, and measured-free check. Empty or unknown forms fail with
reason `form_policy`. The zero/`legacy` policy adds no constraint and preserves
the original predicate. The earlier strict equality \(m_p=M_c\), which
conflicted with the default margin, is replaced by this slice-reservation
rule (ADR 0010).

### 2.3 Monotonicity

For fixed \(p,c\) with fresh telemetry:

- if the gate admits at margin \(\mu_2\), it admits at every \(\mu_1 \le \mu_2\);
- if the gate admits at measured free \(R_2\), it admits at every \(R_1 \ge R_2\);
- if feasibility admits at free slices \(f_2\), it admits at every \(f_1 \ge f_2\).

These properties are pinned by tests; they are the formal form of "a score
never overrides a hard constraint".

### 2.4 Overlay and activation refinement (ADR 0023)

Let \(t_d\) be `DeclaredSampledAtMillis` (falling back to `MeasuredAtMillis`
for legacy cards) and \(t_m\) be `MeasuredAtMillis`. The declared occupancy and
free-memory overlay subtracts a live lease iff its activation/start is at or
after \(t_d\); the measured overlay uses \(t_m\) independently. Thus
\(t_d < a_l \le t_m\) leaves the lease added to the declared channel while the
newer measured sample may already reflect it. The commitment bound
\(M_c - \sum m_l\) still applies to both channels, so underused active requests
remain reserved.

Activation is guarded by a store-level check executed under the same writer
lock as the transition: current lease state, replay, clock, activation window,
trusted card/device inventory, gate, feasibility, and exact-device binding are
revalidated before `pending → active`. Durable strict evidence policy is
written on enable rather than deferred to a later mutation. These obligations
are enumerated in [proof-obligations.md](proof-obligations.md). The bounded
`activation_interleaving` model v5 checks concurrent snapshot and
device-generation changes between check and commit over finite generations; it
is an abstraction, not a production device-inventory proof.

## 3. Scoring

Let the weights be non-negative and \(W = w_I + w_G + w_P > 0\). For a feasible
request, define

\[
I(p,c) =
\begin{cases}
100\left(1 - \dfrac{\min(U_c + m_p, M_c)}{M_c}\right), & p \text{ sensitive},\\[1ex]
100\left(1 - \dfrac{U^s_c}{M_c}\right), & p \text{ not sensitive},
\end{cases}
\]

\[
\mathrm{Gap}(p,c) = 100\left(1 - \dfrac{D_c - R_c}{M_c}\right), \qquad
P(p,c) = 100\,\dfrac{u_c + s_p}{S_c},
\]

(the scoring gap term is written \(\mathrm{Gap}\) to avoid colliding with the
admission predicate \(G\)) and

\[
\mathrm{score}(p,c) = \operatorname{clamp}_{[0,100]}
\left(\frac{w_I I(p,c) + w_G \mathrm{Gap}(p,c) + w_P P(p,c)}{W}\right).
\]

All three terms are clamped to \([0,100]\). An infeasible card, a negative
weight, or a degenerate weight sum returns 0 (`pkg/scoring/scoring.go:32-75`).
The score is a weighted average of heuristic signals, not an estimated
probability and not a calibrated utility; the weights are policy inputs.

## 4. Lease lifecycle and capacity conservation

States: `pending`, `active`, `released`, `expired`, `failed`.

The contract-level properties (C1 binding safety, C2 allocation
non-reinterpretation, C3 terminal occupancy/conservation, C4 conditional
liveness, C5 reservation windows), proof sketches, assumptions, and failure
modes are collected in [formal-contract.md](formal-contract.md). Reservation
window semantics are implemented in `pkg/placement/window.go` and summarized in
C5; this section retains the predicate-level lifecycle invariants below.

Allowed transitions:

- `Reserve`: new `pending` lease; `Acquire`: new `active` lease.
- `Activate`: `pending → active`; `ActivateAll`: atomic group transition.
- `Release` / `Claim`: a live lease (`pending` or `active`) to a terminal state;
  the legacy path allows raw active completion/abort/eviction without
  evidence, while the opt-in strict path requires complete Pod-gone and
  device-release evidence for an active lease.
- `Reclaim`: a live lease idle for at least \(\Delta\) becomes `expired`;
  opt-in strict mode skips active leases in reclaim.
- No terminal state transitions again.

**Snapshot overlay and activation.** Pending leases always overlay a card
snapshot. An active lease overlays a sample when its activation timestamp
\(\alpha_L\) (when present) is at or after the sample timestamp \(t_c\);
direct-acquire active leases and legacy restored leases without an activation
timestamp fall back to `StartMillis`, and a same-millisecond timestamp is
treated conservatively as post-sample. A lease reserved before the sample but
activated after the sample through PreBind therefore remains in the capacity
overlay instead of disappearing when it changes from pending to active. This
shared predicate is used by admission effective-card accounting, restore
paths, and the adapter's local/remote effective-card view. Old journals
without the activation field remain readable and use the start fallback.

Invariants:

1. **Single terminal exit.** A lease has at most one transition into a terminal
   state; `Claim` is the single-owner primitive for capacity release. In the
   legacy compatibility path raw `Complete`/`Abort`/`Evict` callers can release
   active occupancy without evidence; the opt-in strict path
   (`RequireTerminalEvidence`, `*WithEvidence`, `preempt.TwoPhaseEviction`)
   requires Pod-gone plus device-release evidence with a valid non-future
   timestamp, rejects missing/invalid evidence, and leaves capacity committed.
2. **Capacity conservation.** For a card, the sum of slices and memory of live
   leases must not exceed its capacity when the directory and lease store are
   reconciled. The directory's `TryBind` is the atomic gate; `Executor.Reclaim`
   returns capacity for the leases it expires exactly once and, in strict
   mode, skips active leases. `Executor.Bind`,
   `Executor.Reserve`, and `Tx.Bind` validate create preconditions (pod ID,
   non-negative slices, memory, priority, and deadline) before `TryBind` and
   roll the directory reservation back if lease creation returns a zero lease;
   a failed bind records no admission counter or event.
3. **No resurrection.** `Restore` rejects duplicate IDs, negative resources,
   unknown states, missing cards, and terminal leases that end before they
   start. The journal's `Store.Admit` reloads before checking occupancy so a
   handoff writer cannot re-admit saved capacity (`docs/architecture/persistence-ha.md`).
4. **Commit uncertainty is not rollback.** If a journal atomic rename succeeds
   but the parent-directory fsync fails, the save returns `ErrCommitUncertain`.
   The new snapshot is on disk, and the store keeps the committed in-memory
   state and revision instead of rolling back; admission maps the error to HTTP
   500 with `ErrorResponse.Code = "commit_uncertain"`. Callers must reconcile or
   replay idempotently rather than treating the operation as uncommitted.
5. **Preemption revalidates before eviction.** `preempt.ExecuteWithHooks` holds
   the executor transaction mutex across preflight, eviction, bind, and
   rollback. Preflight validates every planned victim against the stored live
   lease (pod, card, slices, memory, priority), enforces priority eligibility
   with the `PrioritySet` legacy rule (an unspecified priority-0 preemptor
   keeps priority out of victim selection; explicit priority 0 or a positive
   preemptor priority may only displace a strictly lower-priority victim),
   recomputes post-eviction capacity and gate/feasibility from the authoritative
   card and actual leases, and restores the lease snapshot and directory
   capacity if an eviction or bind fails. Transaction counters and events are
   buffered and flushed only when the transaction succeeds.
   Optional victim `Never` protection is never selected; `BestEffort` victims
   sort after normal victims and are used only when normal victims cannot close
   the deficit; a positive `MinRuntimeMillis` requires a valid clock and skips
   victims with `NowMillis - StartMillis < MinRuntimeMillis`. Zero/unset fields
   preserve the legacy ordering and selection exactly (ADR 0006). With the
   opt-in `preempt.TwoPhaseEviction` coordinator, submitted victims remain
   draining and their capacity stays committed until both Pod-gone and
   device-release observations are recorded; rollback never resurrects a
   remotely evicted victim.

Same-host shared-journal writers serialize through the advisory lock and the
monotonic revision check: `Admit` reloads under the lock and writes only an
unchanged revision, while `Save` rejects a stale revision. The exported
`lease.Journal.Save` uses the same advisory lock and checks the revision this
`Journal` last loaded or saved (a fresh `Journal` adopts the lock-protected
on-disk revision), returning `ErrStaleRevision` rather than overwriting a newer
write. Separate hosts, leader election, and distributed fencing are outside
this model.

### 4.1 Opt-in planning, strict hard-end, and slice-accounting predicates (ADR 0020/0021/0024)

The following are opt-in extensions over the legacy defaults; the full
contract statements and failure boundaries remain in
[formal-contract.md](formal-contract.md) §3.3–§5, and these predicates do not
change any frozen legacy result.

- **Measured-slice accounting.** With `RequireSliceAccounting=true`, the gate
  rejects an unknown measured-slice channel (`measured_slice_unknown`), a
  negative or out-of-capacity measured slice value or unknown card with a
  nonzero measured value (`measured_slice_invalid`), and a request that does
  not fit in \(S_c - \text{MeasuredUsedSlices}\) (`measured_slice_shortfall`).
  The check uses subtraction after bounds validation so malformed extreme
  values cannot overflow (`pkg/reconcile/reconcile.go`). Without the flag or
  supplied measured fields, hidden slice occupancy remains outside the gate
  (the documented A3 fail-open boundary). Refinement v2 records both the
  contract and legacy-control slice traces.
- **Hold-safe planning.** With `RespectHoldIntervals=true`, a candidate
  booking must fit slices, memory, and any exact device/partition over the
  full interval `[max(now, start - holdBefore), start + duration)`, disjoint
  from live leases, commitments, and earlier bookings; the legacy default
  retains the documented pre-start hold-interval overlap boundary. The v5
  `hold_interval_planning` profile and refinement-v2 hold traces cover this
  rule and its legacy control; they are planning-rule profiles, not a
  multi-request scheduler or optimality claim.
- **Strict hard-end.** With `StrictHardEnd=true`, an active lease is not
  projected free at `hard_end_millis` without terminal evidence; activation
  at/after scheduled or hard end is rejected, and `hard_end_millis` is a
  requested bound rather than an observed release event. The v4
  `window_terminal` model, refinement-v2 strict-hard-end traces, and closure
  matrix strict-hard-end restart cover the contract and legacy control.
- **Bounded v5 interleaving/durability models.** `contract-model-v5` explores
  four finite abstractions: activation check/commit interleaving across
  snapshot/device generations, two-phase preemption crash and durable terminal
  capacity return, commit-uncertain retry over one durable request record, and
  hold-interval planning. Four contract arms report zero violations and ten
  negative-control arms are detected; search is deterministic BFS with
  fail-closed state/transition/depth caps. The models have no real clocks,
  seeds, GPU, DRA, etcd, or external services and are not machine-checked
  proofs; `commit_uncertain_retry` is not consensus/etcd, and the closure
  matrix excludes C4 long-run progress.

### 4.2 Opt-in trust conservation

`pkg/trust` is an opt-in consistency check over one card sample, its live
leases, and an optional self-report; it is not called by the default gate or
extender. In addition to the measured memory split, sensitive-used bound,
declared-used/lease-memory match, and self-report bound, it requires
\(S_c \ge 0\) and \(0 \le u_c \le S_c\), rejects live leases with negative or
card-exceeding resources, and requires the live-lease slice total
\(\sum_{L \text{ live on } c} L.\mathrm{Slices}\) to equal \(u_c\) within
`ToleranceSlices` (`slice_sum_mismatch`). Live-lease memory must likewise match
the declared used memory \(M_c - D_c\) within `ToleranceMiB`
(`declared_lease_mismatch`). When telemetry uses the declared=measured fallback
described in §2.1, the declared/lease memory equality and zero used slices are
structurally satisfied and carry no independent evidence.

## 5. Fairness ledger

For tenants \(i=1,\dots,T\) with target shares \(\pi_i\) (percent) and current
counts \(n_i\), let \(N = \sum_i n_i\). The cumulative deficit is

\[
\delta_i = \pi_i - \frac{100 n_i}{N}, \qquad
\delta_i = \pi_i \ \text{when } N = 0.
\]

`Ledger.Allocate` assigns each slot greedily to the tenant with the largest
deficit among tenants with remaining demand, in index order on ties
(`pkg/ledger/allocate.go`). The non-cumulative mode uses the previous round's
counts instead of cumulative counts; its deficits are fixed for the round, so
a deterministic max-heap serves each selected tenant's demand in one batch
instead of rescanning per slot.

For cumulative mode the implementation uses a deterministic tournament
priority queue over the current deficits (a max-heap equivalent): each node
stores the winning tenant at the current total count \(N\) and the next integer
\(N\) at which that winner could change. Updating the selected tenant repairs
one path in \(O(\log T)\), and crossing certificates refresh lazily only when
the total-count clock reaches them. The queue is used within a precision guard
on target magnitudes and total counts; equal finite targets use an exact
min-heap on running totals, while non-finite targets, extreme target magnitudes,
or extreme counts fall back to the original linear-scan allocation so its
rounding, `NaN`/`-Inf` eligibility, tie-break, and overflow behavior are
preserved exactly. The fast paths are deterministic and preserve the strict
`>` scan order and lower-index tie-break.

The reported deviation is

\[
\mathrm{dev} = \max_i \left|\frac{100 n_i}{N} - \pi_i\right|.
\]

The non-cumulative max-heap path is \(O(T + R \log T)\) time for \(R \le \min(T,K)\)
served tenants and \(O(T)\) memory. The cumulative tournament queue is
amortized \(O((K+T)\log T)\) for allowed targets/counts, with \(O(T)\) memory
and an exact \(O(KT)\) fallback on pathological inputs; equal targets use
\(O(K \log T)\) via the running-total min-heap. The rule is not an optimal
apportionment rule; the active demo pins its behavior.
`ledger.ValidateTargets` rejects empty, non-finite, negative, or non-100-summing
targets within a \(10^{-6}\) tolerance; `ledger.New` preserves its historical
no-error signature, so callers accepting untrusted targets must call the
validator first. The weighted `ServiceLedger` prunes decayed or negligible
tenant entries to keep long-lived state bounded while preserving ordering and
weights for active tenants and its disabled behavior. The ledger library is
not wired into the scheduling path.

In the replay fairness views (`stale_pp`, `cumulative_pp`, and the
`ledger-wiring` `active_share_dev_pp`), \(\pi_i\) is derived from the tenant
plan's entry counts, so it is a tenant's arrival-count share (for example five
`a`, three `b`, and two `c` entries per ten pods gives 50/30/20), not a
memory-demand share. The measured quantity is per-tick active admitted-memory
occupancy in MiB, not pod count; a tenant with larger pods therefore
contributes more memory per pod. These deviations compare memory occupancy
against arrival-count target shares and do not claim a memory-demand-weighted
fairness target.

## 6. Gang planning

A gang request is a set of pods \(P'\) and cards \(C'\). A feasible plan is an
assignment \(a: P' \to C'\) such that each card's cumulative slices and memory
stay within its capacity and every pod passes \(G \land F\). The problem is a
two-dimensional vector bin packing with eligibility constraints and is NP-hard
in general.

`pkg/gang.PlanPlacements` is a deterministic greedy heuristic:

1. Count eligible cards per pod by scanning cards in ID order, \(O(|P'||C'|)\).
2. Sort pods by eligible-card count ascending, then by input order,
   \(O(|P'| \log |P'|)\).
3. Place each pod on the first eligible card in ID order, updating a local
   capacity copy, \(O(|P'||C'|)\).

The heuristic is not an exact solver and carries no optimality guarantee. It
removes the common greedy false negative where a small pod consumes the only
card that could hold a large pod, but the ordering is still heuristic.

## 7. Noise model and false decisions

Let \(R_c^\star\) be the true free memory and let the telemetry error be
\(e_c = R_c - R_c^\star\). With the gate margin \(\mu\):

- **unsafe region:** \(R_c^\star < m_p\); admitting here is a false admit;
- **margin band:** \(m_p \le R_c^\star < m_p + \mu\); the margin intentionally
  rejects here, so an accept is a margin-violation accept;
- **safe region:** \(R_c^\star \ge m_p + \mu\); rejecting here is a false reject.

Under bounded noise \(|e_c| \le \varepsilon\):

- admission requires \(R_c^\star + e_c - \mu \ge m_p\);
- if \(R_c^\star \ge m_p + \mu + \varepsilon\), the gate admits for every allowed
  error (zero false reject under the bound);
- if \(R_c^\star < m_p - \varepsilon + \mu\), the gate rejects for every allowed
  error; when \(\mu \ge \varepsilon\), no unsafe card can be admitted.

The exact false-admit/false-reject curve for a noise distribution is measured by
`experiments/telemetry-noise` (pre-registered before data). The fixed gate has
no learned parameters; the margin is a policy input.

The opt-in sequential gate (`reconcile.Sequential`) implements the archived
CUSUM form with hysteresis or baseline mode, warmup, soft/hard thresholds, and
a threshold cap; the fixed gate remains the default service path:

\[
S_k = \max(0, S_{k-1} + g_k - \kappa), \qquad \text{alarm when } S_k \ge h,
\]

where \(g_k\) is the observed gap sample, \(\kappa\) a reference level, and
\(h\) the alarm threshold. Its configuration is validated: unknown modes,
negative or non-finite thresholds/reference values, and invalid warmup values
fail closed. Gaps at or below `SoftMiB` take the fixed-gate pass outcome in
both hysteresis and baseline modes rather than raising a CUSUM alarm. Its
archived negative boundaries (no single threshold wins every noise profile;
long gaps can still false-positive) must be carried with any use; the active
library is tested in `pkg/reconcile/cusum_test.go` but is not wired into the
default gate or the comparison matrix.

## 8. DRA generation rule

A pool has a generation \(g\). A claim pins the generation it was allocated
against. Replacing the device set raises the pool generation and marks claims
against the old generation stale. The allocator owns the pool generation; the
publisher mirrors it and changes it only through `ReplacePool`
(`plugins/dra-driver/internal/driver/publisher.go`). A claim is valid only when
its device, pool, and generation all match the current pool. Pool refresh and
replacement paths revalidate prepared claims and their recorded generations
and fail closed on stale, mixed, or unknown generations; a stale claim stays
non-allocatable and blocks its exact device ID in free and pinned allocations
until `Release`/unprepare, rather than being revived by a refresh or letting a
new claim reuse the device.

## 9. Complexity

| Operation | Current | Planned |
|---|---|---|
| `Directory.Snapshot` | \(O(C)\) copy with cached ID order (done) | — |
| `replay.try` | snapshot per attempt without a redundant candidate sort (done) | avoid snapshot per attempt if profiling requires it |
| `Ledger.Allocate` | non-cumulative max-heap batching \(O(T + R\log T)\); cumulative tournament priority queue amortized \(O((K+T)\log T)\) with exact \(O(KT)\) fallback outside the precision guard; equal-target min-heap \(O(K\log T)\) | further batching of consecutive cumulative wins only if profiling requires it |
| `gang.PlanPlacements` | \(O(n_p n_c + n_p\log n_p)\) for \(n_p\) pods and \(n_c\) cards | indexing only if a workload requires it |
| `execute.IdleCUSUM` | amortized \(O(1 + (L+S)/256)\) per observe (a full `pruneLocked` scans \(L\) leases and \(S\) tracked states every 256 observations); bounded score | no service wiring or SM source yet |
| `evaluate.Recorder.Record` | \(O(1)\) ring write after the 1024-event buffer fills; `Events` copies up to 1024 events in chronological order | — |
| `lease.Journal.Save` | \(O(L)\) full JSON rewrite per admission | append/compaction if the lease count grows |
| `dra.Allocator.Allocate` | \(O(V \log V)\) candidate build/sort | index only if profiling requires it |
| `topology.Rank` (opt-in) | \(O(C \log C + CP)\) for \(C\) candidates and \(P\) peers, bounded by \(CP \le 10^7\) | no index unless a caller requires it |
| `scheduling.Policy.Score` (opt-in) | base parity path when weights are zero; analysis \(O(C + \text{cards})\) plus policy sort \(O(C \log C)\) when enabled | no index unless a caller requires it |
| `partitionlayout.PlanRepartition` (planner-only) | bounded subset search over eligible candidates, ≤ `MaxRepartitionCandidates=20` and `MaxSearchSteps=1<<20`; fail-closed beyond limits | exact search only for small layouts; no runtime device integration |

The planned column is not a claim about current performance; it is the target
of the optimization batch, which must preserve deterministic outputs and be
measured with benchmarks.

## 10. Opt-in topology model

`pkg/topology` is a standalone, dependency-free library. The active gate,
feasibility check, scorer, plugin, extender, and partition planner do not call
it, so it changes no default placement or score result.

A caller declares endpoints with bounded `Node`, `Switch`, `Rack`, and `Domain`
labels plus explicit undirected `pcie` or `nvlink` links. `New` validates
non-empty bounded labels, tree consistency (one node maps to one
switch/rack/domain; one switch to one rack/domain; one rack to one domain),
unique endpoint IDs, known link endpoints, no self-links, and at most one link
per pair. Empty or invalid specs and oversized inputs fail closed; the zero
value has no topology and every query fails closed.

For endpoints \(a,b\), hierarchy distance \(d(a,b) \in \{0,1,2,3,4\}\) is the
first differing boundary: same node (0), same switch (1), same rack (2), same
domain (3), different domain (4). For a non-empty peer set \(Q\), each peer
\(q\) contributes:

- locality \(L_q = 1000(4-d(a,q))/4\);
- fault-domain spread \(F_q = 1000\) when `Domain(a) != Domain(q)`, else 0;
- bandwidth tier \(B_q = 1000\) for an explicit NVLink link, \(500\) for PCIe,
  and \(0\) when no direct link is declared (no hardware tier is assumed).

With integer weights \(w_L,w_F,w_B \in [0,10^6]\), not all zero, and integer
floor averages \(\bar L,\bar F,\bar B\), `Rank` returns

\[
\mathrm{score}(a) = \left\lfloor
\frac{w_L \bar L + w_F \bar F + w_B \bar B}{w_L+w_F+w_B}
\right\rfloor \in [0,1000].
\]

All arithmetic is int64; no floating-point value is used. Candidates must exist
in the topology and satisfy the exact-match/wildcard `Constraint`; missing
candidates are excluded, while an unknown peer, invalid constraint, invalid
weights, duplicate IDs, or limit overflow returns an error. Results are ordered
by score descending then card ID ascending; with no peers every candidate
scores 0 and the card-ID tie-break decides. The input bounds are 10,000
endpoints, candidates, and peers; 100,000 links; 128-byte labels; and at most
\(10^7\) candidate-peer pairs per rank. This is a local logical model, not
fabric discovery, bandwidth measurement, collective-communication awareness,
or real-cluster validation.

`pkg/topology` also exposes deterministic aggregate-capacity proxies over a
card inventory and the declared hierarchy (`AnalyzePlacement(s)`): post-placement
residual slice/memory ratios on the card and node/switch/rack/domain, plus a
stranded-memory proxy for residual blocks too small to fit the same pod shape.
These are coarse capacity proxies, not allocation-hole maps or hardware
measurements. `pkg/scheduling.Policy` blends the legacy base score \(B \in
[0,100]\) with normalized fragmentation \(F\) and topology headroom \(T\) only
when explicit weights \(w_F,w_T\) are positive:

\[
\mathrm{score} = \operatorname{clamp}_{0,100}\left(
\frac{w_b B + w_F F + w_T T}{w_b + w_F + w_T}\right)\quad (w_b>0),
\qquad
\frac{w_F F + w_T T}{w_F + w_T}\quad (w_b=0),
\]

where \(w_b\) is the base scoring weight total. When both opt-in weights are
zero or absent, the legacy scorer path is used unchanged (exact scores and
card-ID tie-break) and topology is not consulted; invalid weights or missing
topology mappings fail closed. Topology JSON loading is strict (unknown,
duplicate, or trailing input rejected), and no implicit peer/group or hardware
inference is performed.

## 11. Reproduce

```bash
go test ./pkg/reconcile ./pkg/feasibility ./pkg/scoring ./pkg/lease ./pkg/execute ./pkg/ledger ./pkg/gang ./pkg/topology
go test -race -count=1 ./experiments/contract-model-v5 ./experiments/contract-refinement-v2 ./experiments/contract-closure-matrix
go test ./pkg/reconcile -run TestGateMonotoneInMarginAndMeasuredFree -v
go test ./pkg/ledger -run TestDeviationMatchesDefinition -v
go test ./pkg/topology -run TestRankExactScoresSinglePeer -v
go test ./pkg/topology -bench BenchmarkRank -run '^$'
```
