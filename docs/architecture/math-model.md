# Mathematical model of the active core

> Status: active model; last updated 2026-12-31.
>
> This page defines notation and the predicates that the active code claims:
> `pkg/reconcile`, `pkg/feasibility`, `pkg/scoring`, and a summary of the
> active lease lifecycle. The full state model, properties C1–C3, assumptions
> A1–A6, proof sketches, and code/evidence mapping are in
> [formal-contract.md](formal-contract.md). Historical models and policy
> extensions are preserved in [math-model-frozen.md](math-model-frozen.md);
> they are not current behavior or current claims.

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

For the active gate, the decision clock and maximum age are positive and the
margin is non-negative:

\[
  \mathrm{Fresh}_t(c) \iff
  \neg z_c \;\land\; t>0 \;\land\; t_c>0 \;\land\; t_c \le t
  \;\land\; t - t_c \le A ,
\]

\[
  G_t(p,c) \iff \mathrm{Fresh}_t(c) \;\land\; R_c - \mu \ge m_p .
\]

`Gate.Check` evaluates checks in fixed order and stops at the first rejection:
input validation (`invalid_request`), measured freshness (`stale_telemetry`),
declared provenance and freshness (`declared_stale`), opt-in measured slice
accounting (`measured_slice_unknown`, `measured_slice_invalid`,
`measured_slice_shortfall`), then measured memory headroom
(`measured_shortfall`).

A future measured sample is rejected whenever a positive decision clock is
supplied. Library compatibility modes exist: `MaxAgeMillis = 0` disables the
age limit, and `Disabled` accepts every request. Both are outside the active
path; active entry points require a positive max age and reject a disabled
gate.

When `DeclaredMaxAgeMillis > 0`, a card whose declared source is not
`static-capacity` must carry a positive `DeclaredSampledAtMillis` no later than
`NowMillis` and no older than `DeclaredMaxAgeMillis`; otherwise the gate returns
`declared_stale`. Static-capacity declarations skip this age check because
fixed capacity has no allocator sample. Declared provenance validation
(`model.ValidateCardDeclared`) always runs and fails closed as
`declared_stale`. Declared and measured timestamps are independent and neither
is synthesized from the other.

**Input domain and overflow.** The predicates are stated over non-negative
memory and slice quantities. The gate rejects negative requests and negative
gate configuration directly. Telemetry, audit, and admission validation reject
negative or overflowing card fields before scheduling with
`model.ValidMemorySplit`, so `free + used <= total` cannot wrap int64. Within
that domain the memory comparison uses `R_c - \mu \ge m_p` on non-negative
int64 values and avoids computing `m_p + \mu`, which could overflow. The
measured slice check validates bounds before subtracting measured used slices.
Cards outside the domain are rejected upstream.

**Gate scope.** The memory decision reads only measured free memory. Declared
memory and slices are checked by feasibility. An opt-in cross-channel
consistency library exists in `pkg/trust` but is not called by the default gate
or extender. The phrase "compare declared and measured before bind" means the
conjunction of the gate and feasibility, not an equality test between channels.

Hidden slice occupancy is outside the default predicate. The opt-in
`RequireSliceAccounting` check fails closed on unknown, malformed, hidden, or
over-capacity slice occupancy. The opt-in `RequireFreshActivation` revalidates
the gate and feasibility at activation time. Historical policy extensions and
evidence for these checks are in
[math-model-frozen.md](math-model-frozen.md).

**Declared-channel fallback.** When no allocator-supplied declared view is
configured (`-declared-file`), the collector defaults the declared channel to
the measured one: \(D_c = R_c\) and \(u_c = 0\)
(`docs/operations/collector.md`). In that fallback the gap \(D_c - R_c\) is
structurally zero and the declared/lease checks are vacuous; the declared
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
\(0 < m_p \le M_c\). A whole or vGPU card therefore hosts at most one
full-card lease while the request can still fit real usable capacity under the
normal gate margin, freshness, and measured-free check. Empty or unknown forms
fail with reason `form_policy`. The zero and `legacy` policies add no
constraint and preserve the original predicate.

### 2.3 Monotonicity

For fixed \(p,c\) with fresh telemetry:

- if the gate admits at margin \(\mu_2\), it admits at every \(\mu_1 \le \mu_2\);
- if the gate admits at measured free \(R_2\), it admits at every \(R_1 \ge R_2\);
- if feasibility admits at free slices \(f_2\), it admits at every \(f_1 \ge f_2\).

These properties are pinned by tests; they are the formal form of "a score
never overrides a hard constraint".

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

where \(\mathrm{Gap}\) avoids colliding with the admission predicate \(G\), and

\[
\mathrm{score}(p,c) = \operatorname{clamp}_{[0,100]}
\left(\frac{w_I I(p,c) + w_G \mathrm{Gap}(p,c) + w_P P(p,c)}{W}\right).
\]

All three terms are clamped to \([0,100]\). An infeasible card, an invalid
card, a malformed request, a negative weight, a non-finite or non-positive
weight sum, or a non-finite weighted result returns 0
(`pkg/scoring/scoring.go`). `SensitiveUsedUnknown` treats a zero
`SensitiveUsedMiB` on a non-sensitive pod as unknown and uses
`MeasuredUsedMiB` as the upper bound; a reported value is used as reported.

The score is a weighted average of heuristic signals, not an estimated
probability and not a calibrated utility; the weights are policy inputs.

## 4. Lease lifecycle summary

States: `pending`, `active`, `released`, `expired`, `failed`.

Allowed transitions:

- `Reserve` creates a pending lease; `Acquire` creates an active lease.
- `Activate` moves `pending → active`; `ActivateAll` is the atomic group
  transition.
- A live lease (`pending` or `active`) moves to a terminal state through
  release, completion, abort, or expiration. An active lease requires complete
  Pod-gone and device-release evidence with a valid non-future timestamp;
  missing or invalid evidence leaves capacity committed.
- `Reclaim` expires an idle pending lease; the active path skips active leases.
  A bound pending lease requires release evidence before terminalization.
- No terminal state transitions again.

Every state change is recorded as a `LeaseTransition` in the lease's ordered,
append-only `TransitionHistory`; a replayed transition returns the recorded
result instead of appending another entry. The detailed transition table and
history contract are on the [lease state machine page](lease-state-machine.md);
this section keeps only the summary.

**Snapshot overlay and activation.** Pending leases always overlay a card
snapshot. An active lease overlays a sample when its activation timestamp
\(\alpha_L\) (when present) is at or after the sample timestamp \(t_c\);
direct-acquire active leases and legacy restored leases without an activation
timestamp fall back to `StartMillis`, and a same-millisecond timestamp is
treated conservatively as post-sample. A lease reserved before the sample but
activated after the sample through PreBind therefore remains in the capacity
overlay. This shared predicate is used by admission effective-card accounting,
restore paths, and the adapter's local and remote effective-card view. Old
journals without the activation field remain readable and use the start
fallback.

Invariants:

1. **Single terminal exit.** A lease has at most one transition into a terminal
   state; `Claim` is the single-owner primitive for capacity release. The
   active path requires evidence for active release and rejects missing or
   invalid evidence.
2. **Capacity conservation.** For a card, live lease slices and memory must not
   exceed its capacity when the directory and lease store are reconciled.
   `Directory.TryBind` is the atomic gate. `Executor.Reclaim` returns capacity
   for the leases it expires exactly once and skips active leases.
   `Executor.Bind`, `Executor.Reserve`, and `Tx.Bind` validate create
   preconditions before `TryBind` and roll back the directory reservation if
   lease creation returns a zero lease; a failed bind records no admission
   counter or event.
3. **No resurrection.** `Restore` rejects duplicate IDs, negative resources,
   unknown states, missing cards, and terminal leases that end before they
   start. The journal's `Store.Admit` reloads before checking occupancy so a
   handoff writer cannot re-admit saved capacity
   (`docs/architecture/persistence-ha.md`).
4. **Commit uncertainty is not rollback.** If a journal atomic rename succeeds
   but the parent-directory fsync fails, the save returns `ErrCommitUncertain`.
   The new snapshot is on disk, and the store keeps the committed in-memory
   state and revision instead of rolling back; admission maps the error to HTTP
   500 with `ErrorResponse.Code = "commit_uncertain"`. Callers reconcile or
   replay idempotently rather than treating the operation as uncommitted.

Same-host shared-journal writers serialize through the advisory lock and the
monotonic revision check: `Admit` reloads under the lock and writes only an
unchanged revision, while `Save` rejects a stale revision. The exported
`lease.Journal.Save` uses the same advisory lock and checks the revision this
`Journal` last loaded or saved, returning `ErrStaleRevision` rather than
overwriting a newer write. Separate hosts, leader election, distributed
fencing, preemption details, opt-in planning, strict hard-end, and trust
conservation are frozen historical material; see
[math-model-frozen.md](math-model-frozen.md).

## 5. Reproduce

```bash
go test ./pkg/reconcile ./pkg/feasibility ./pkg/scoring ./pkg/lease
go test ./pkg/reconcile -run TestGateMonotoneInMarginAndMeasuredFree -v
go test ./pkg/reconcile -run TestGateReasonPrecedence -v
go test ./pkg/scoring -run TestScoreDegenerateWeights -v
```

Frozen experiment and policy commands are in
[math-model-frozen.md](math-model-frozen.md).
