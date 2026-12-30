# Formal contract for reconciliation-first admission and terminal occupancy

> Status: active contract C1-C3; last updated 2026-12-30.
>
> Scope: `docs/scope.md` defines the active validation surface. C1-C3 on this
> page are the active measured-gate and evidence-gated-lease contract. C4, C5,
> reservation planning, exact-device/DRA binding, opt-in extensions, and the
> fairness boundary are retained below as frozen historical records; they are
> not current claims and required CI does not validate them.
>
> This document is a proof sketch and executable-model artifact, not a
> machine-checked proof and not a claim about real fleets, MIG, or production
> readiness.

## Reading guide

- **§1–§2** define the problem, the narrow contribution claim, and the system
  model (state, assumptions A1–A6, transition classes).
- **§3** gives the freshness, feasibility, score, identity, and lease/window
  predicates used below.
- **§4** states contract properties C1–C5 with informal proof sketches, limits,
  and the additive refinement waves (ADR 0020–0030).
- **§5** lists failure modes and explicit non-claims; **§6** maps properties to
  executable checks; **§7** states the related-work delta.
- **Bottom line:** C1 binding-time safety, C2 allocation non-reinterpretation,
  C3 terminal occupancy and conservation, C4 conditional liveness, and C5
  reservation/time-window semantics. None is a machine-checked proof.

## 1. Scope, problem statement, and claim

A GPU card \(c\) has fixed capacity \(C_c = (S_c, M_c)\): slice count \(S_c\)
and memory \(M_c\). Two views exist:

- **Declared view** \(D_c\): allocator-reported free memory and used slices
  \(u_c\). If no declared view is supplied, the collector sets \(D_c = R_c\)
  and \(u_c = 0\); the gap is then structurally zero and is not independent
  evidence (`pkg/telemetry/telemetry.go`, `docs/architecture/math-model.md`).
- **Measured view** \((R_c, t_c, z_c)\): measured free memory \(R_c\), sample
  timestamp \(t_c\), and stale indicator \(z_c\).

The **declared-measured gap** is \(D_c - R_c\). It is non-zero because of
undeclared holders, stale telemetry, quantization, or runtime drift. When the
measured sample is missing, older than the scheduling clock allows, or later
than the scheduling clock, the declared view does not become fresh by fallback.

**Problem.** A binding decision is sound only when the scheduler's authoritative
occupancy matches the device at bind time and the resulting occupancy has an
identity that later events cannot silently reinterpret. Two failure classes
motivate the contract:

- **Pre-bind gap or stale view:** the scheduler binds a request to a card whose
  measured free capacity cannot satisfy it, or whose sample is missing, stale,
  or in the future.
- **Occupancy without a terminal contract:** a placed workload is accounted for
  without an immutable allocation identity or terminal transition, so snapshot
  updates, restarts, or late cleanup can double-count, resurrect, or leak
  capacity.

**Active claim (narrow).** The active contribution is the conjunction of:

- a **binding-time measured gate** with freshness, margin, and fail-closed
  checks that no score can override, and
- an **evidence-gated terminal occupancy lease** with an immutable allocation
  identity whose active release requires Pod-gone and device-release evidence,
  returns capacity exactly once, and never timer-reclaims an active lease.

The active entry points make these rules mandatory: the `extender` path rejects
a disabled gate and a non-positive max age, and the `serve` path requires fresh
telemetry and Pod-gone plus device-release evidence for an active-lease terminal
transition. The single-node experiment and the deterministic core tests are the
active evidence boundary. Older compatibility constructors with reduced
enforcement, policy experiments, reservation planning, and exact-device/DRA
binding are frozen historical material, not part of the active contract.
GitHub release packaging, signing, and publication are active owner-gated
engineering work (ADR 0030); registry publication is a separate owner-gated
workflow and is not part of the active contract.

## 2. Active system model

An active system state is
\[
  \Sigma = (t,\; \mathcal{C},\; \text{snap},\; \mathcal{P},\; \mathcal{L})
\]
where:

- \(t \in \mathbb{Z}_{\ge 0}\) is the scheduler clock; the active gate requires a
  positive decision clock and a positive maximum sample age.
- \(\mathcal{C}\) maps card ID \(c\) to static identity and capacity
  \((S_c, M_c, \text{node}, \ldots)\); identity fields are immutable once
  published.
- `snap` holds, per card, the last measured sample \((R_c, t_c, z_c)\) and the
  declared view \((D_c, u_c)\).
- \(\mathcal{P}\) is the set of requests/pods \(p = (id, s_p, m_p)\).
- \(\mathcal{L}\) is the set of leases. A lease record carries:
  - immutable identity: `id`, `pod_id`, `pod_uid`, placement node and card,
    optional device/partition/allocation/claim identity;
  - capacity commitment: `slices`, `memory_mib`;
  - time fields: `start_millis`, `end_millis`, optional scheduled end;
  - state in \(\{pending, active, released, expired, failed\}\).

Reservation queues, hold commitments, and DRA binding state are frozen historical
extensions and are not part of the active model.

### 2.1 Assumptions

The active contract is conditional on these assumptions; violations are outside
the guarantee and called out in §5.

- **A1 Authority.** Admission's single-writer store is the lease authority for
  a card set. Same-host file writers use advisory locks and revision checks.
  Multi-host HA, fencing, and etcd replication are frozen historical work and
  not claimed.
- **A2 Clock.** Scheduler-observed timestamps are non-negative and monotonic per
  writer; future samples are rejected. The active entry points require a
  positive max age and a positive decision clock, so an unclocked or
  age-disabled configuration is outside the active contract.
- **A3 Measurement semantics.** \(R_c\) is the measured free memory at sample
  time \(t_c\). The gate bounds safety relative to that measurement; adversarial
  sensor forgery, collusion, or uncompromised-host assumptions are outside
  scope. Quantization and noise are analyzed in §5.
- **A4 Evidence observation.** An active-lease terminal transition requires
  honest Pod-gone and device-release observations with a valid non-future
  timestamp. The active contract requires named callers with at least one
  non-observer creator and at least one `evidence_observer`; only an observer
  may submit terminal evidence, only on `/complete` or `/abort` with complete
  evidence, and the server records the authenticated caller as `observed_by`
  (a mismatched client-supplied value is rejected). A lease owner cannot
  self-attest.
  Open/shared-token compatibility paths are outside the active claim and rely
  on the honest-observer assumption. Missing or invalid evidence leaves capacity
  held. No progress is assumed for safety properties.
- **A5 Identity.** Lease identity fields and any supplied device/partition
  mapping are honest and immutable. Cross-authority DRA and lease occupancy
  sharing is frozen historical work and is not claimed.
- **A6 External honesty.** Workloads or containers outside the tracked lease
  and telemetry path are visible only through measured telemetry; if they are
  hidden from both channels, the model cannot detect them.

### 2.2 Transition classes

- `SnapshotUpdate(c, sample, declared)`: replaces telemetry/declared values; it
  never mutates lease identity, terminal states, or committed allocations.
- `Admit(p, c, now)`: pure gate/feasibility/score decision; may produce no state
  change, or create a lease with immutable identity under the authority lock.
- `Reserve(p, c, window)`: creates a pending lease with immutable identity and
  capacity; conflicts and capacity are checked under the store writer lock.
- `Bind/Activate(p, c, pod)`: validates identities and committed window, writes
  immutable Pod UID, and moves the lease `pending → active`.
- `Complete/Abort/Reclaim`: pending leases may expire at timeout or be aborted.
  An active lease terminalizes only when both Pod-gone and device-release
  evidence are present and valid; capacity is returned once per terminal lease.
  An active lease is never expired by the idle timer.
- `Restart/Restore`: reconstructs stores from durable records under the active
  lease policy; active leases remain active until evidence arrives, terminal
  states are absorbing, and invalid records fail closed.
- `Hold/Reservation`, `Preempt/Evict`, and DRA bind/generation transitions are
  frozen historical extensions; see the historical section below.

## 3. Active predicates and code mapping

Let \(\mu \ge 0\) be `Gate.MarginMiB`, \(A > 0\) be `Gate.MaxAgeMillis`, and
\(t > 0\) the decision clock.

### 3.1 Freshness and gate

Measured freshness:
\[
  \mathrm{Fresh}_t(c) \iff
  \neg z_c \;\land\; t>0 \;\land\; t_c>0 \;\land\; t_c \le t
  \;\land\; t - t_c \le A.
\]

Gate:
\[
  G_t(p,c) \iff
  \mathrm{Fresh}_t(c) \;\land\; R_c - \mu \ge m_p.
\]

`Gate.Check` rejects negative requests or margin as `invalid_request`, missing,
stale, or future measured samples as `stale_telemetry`, and measured shortfall
as `measured_shortfall` (`pkg/reconcile/reconcile.go`). The active `extender`
path rejects `-reconcile-enabled=false` and `-max-age <= 0`; the `serve` path
requires a positive max age, forces freshness, and rejects
`-allow-request-cards`. The historical `Disabled` bypass and age-disabled
configurations are outside the active contract.

### 3.2 Feasibility, score, and admission

\[
  F(p,c) \iff
  \neg z_c \;\land\; s_p \le S_c - u_c \;\land\; m_p \le D_c.
\]

Freshness belongs to the gate; feasibility checks the declared hard constraints.
`Score(p,c)` is a bounded weighted heuristic over interference, declared-measured
gap, and packing (`pkg/scoring/scoring.go`). It is a policy ranking, not a
calibrated utility; infeasible cards score 0 and cannot override `G ∧ F` in
placement or admission (`pkg/extender`, `pkg/admission/handler.go`).

### 3.3 Lease and occupancy predicates

- A lease is **live** iff its state is pending or active; **terminal** iff its
  state is released, expired, or failed.
- `IdentityCompatible(l, bind)` requires matching allocation/claim/Pod UIDs and
  placement/device/partition fields when present; rebinding a different live
  lease to the same claim UID is rejected and an identical replay is idempotent.
- An **active** lease occupies its commitment from activation/start until a
  valid evidence-gated terminal transition. A planned end or hard end does not
  free an active lease, and the idle timer never reclaims an active lease.
- A **pending** lease occupies its commitment from start/hold through its
  scheduled end or timeout. A pending lease may expire at timeout. Unknown
  duration has no automatic release event.
- A **scheduled window** is half-open, `[scheduled_start_millis,
  scheduled_end_millis)`. Supplied bounds are non-negative; when an end is set
  it must be strictly after the start, and a new create cannot start in the
  past. An invalid or empty window is rejected before any lease state or
  journal revision changes; an idempotent replay resolves against the committed
  lease before the new-create time checks.
- An **idempotent create replay** that matches an existing lease returns that
  lease. If the matching lease is already terminal, the replay is reported
  distinctly as a terminal-lease replay error (`admission.TerminalLeaseError`)
  carrying the lease view so a controller can choose a fresh request ID; it is
  neither treated as an invalid response nor silently turned into a new lease.
- **Lease status views** (`/status` lease views and `/live-leases`) preserve
  `pod_bound_millis` when a Pod UID is bound, so a bound-pending timeout and
  release-evidence checks use the bind time rather than the reservation start.
- **Pod-gone** for a bound Pod requires either a terminal Pod phase
  (`Succeeded` or `Failed`) or direct API confirmation that the bound Pod UID
  is absent or replaced. A Pod that the API still returns with the bound UID
  and a deletion timestamp remains present and keeps capacity committed.
- An active terminal transition requires
  `TerminalEvidence{PodGone: true, DeviceReleased: true}` with a valid
  non-future timestamp. Incomplete or invalid evidence is rejected and capacity
  remains committed. Terminal states are absorbing and return capacity once.

Exact-device conflicts, DRA pool generations, reservation windows, backfill, and
hold-safe/strict-hard-end extensions are frozen historical predicates; see the
historical section below.

## 4. Active contract properties and proof sketches

The properties below are the active contract. Proof sketches are informal and
assume A1–A6; they are complemented by package tests, the loopback smoke, and
the preregistered single-node protocol.

### C1 — Binding-time safety

**Statement.** An admission or placement decision that passes satisfies
\(G_t(p,c) \land F(p,c)\). Under A3 and \(\mu \ge 0\), if admission is decided
at \(t\), then \(R_c \ge m_p\): the fresh measured free memory can satisfy the
request. A score never admits a card rejected by \(G\) or \(F\). The active
entry points cannot disable freshness or the gate.

**Proof sketch.** Admission evaluates `Gate.Check` and feasibility against the
authoritative snapshot before reserving capacity under the store lock; a
rejection returns a decision with no bind. On the admission service active
path, `/admit` atomically checks the gate, feasibility, effective capacity, and
lease creation under one store writer lock and requires a bound non-empty
`pod_uid`. The reserve flow instead checks gate and feasibility when creating a
pending lease through `/reserve` (a pending lease may be created without a Pod
UID), records the real Pod UID through `/bind`, and transitions to active
through `/activate`; active activation requires a bound non-empty `pod_uid` and
revalidates the gate and feasibility under the same store writer lock. Concurrent requests on the same
snapshot serialize there. The standard extender filter evaluates gate and
feasibility before scoring and excludes or scores 0 for failed cards, but it is
advisory and does not create leases. The optional scheduler plugin adapter has
a code-level reserve/pre-bind/bind handoff test but is not the deployed active
single-node path. From \(G_t(p,c)\), \(R_c-\mu \ge m_p\); with \(\mu \ge 0\),
\(R_c \ge m_p\). \(\mathrm{Fresh}_t\) excludes missing, stale, and future
samples, and the active CLI rejects configurations that would set \(A \le 0\),
disable the gate, or accept request-supplied cards. A score cannot override the
hard constraint.

**Limit.** Safety is relative to the reported \(R_c\) under A3; a forged or
colluding sensor can pass the gate, and if no declared view is present the
declared-measured gap is structurally zero. The gate decides at \(t\) and does
not predict later telemetry evolution or future reservations (frozen historical
C5). Hidden slice occupancy is outside the active gate unless it is reflected
in measured free memory. The first single-node collect run found no actual
allocation failures on a WDDM host, so the gate's effect there is a negative
platform result, not proof of OOM prevention.

### C2 — Allocation non-reinterpretation

**Statement.** Once a lease is committed, its identity (allocation/claim/Pod
UIDs, device/partition, placement) cannot be changed to a different allocation
by a snapshot update or replay. A snapshot or inventory update cannot free
capacity committed to a live lease. A terminal lease cannot be resurrected by
restore or replay. Under the single-writer authority, at most one live lease
holds a given occupancy identity.

**Proof sketch.** `SnapshotUpdate` modifies only telemetry/declared values.
Effective-card accounting subtracts commitments and bounds free capacity by
committed live lease resources, so a newer sample cannot make committed capacity
appear free (`pkg/lease/cards.go`). Reserve and bind validate immutable fields;
binding different UIDs or leases to the same claim/Pod fails conflict; replay by
the same request/allocation is idempotent (`pkg/admission`,
`pkg/lease/journal.go`). The store reloads under its lock/revision guard before
mutation, preventing a stale writer from re-admitting saved capacity. Restore
rejects invalid or terminal-shape records; terminal states are absorbing and
capacity is returned at most once (`pkg/lease/lease.go`,
`pkg/lease/journal.go`, `pkg/execute/execute.go`).

**Limit.** External kubelet/DRA object state and malicious actors are outside
the model. C2 is an invariant of one lease authority under A1, not a global
identity invariant across unrelated authorities. Exact-device DRA generation
and ownership-overlap checks are frozen historical model work, not active
claims.

### C3 — Terminal occupancy and conservation

**Statement.** Each lease is in exactly one of five states. A live lease
transitions to at most one terminal state; terminal leases never transition again.
Capacity is returned exactly once per terminal release. A pending lease may
expire at timeout unless it accepted a bound Pod/device/claim identity; a bound
pending lease is never timer-reclaimed and requires release evidence before
terminalization. An active lease cannot become terminal unless
`TerminalEvidence{PodGone: true, DeviceReleased: true}` with a valid non-future
timestamp is supplied; missing or invalid evidence is rejected and capacity
remains committed. Pod-gone means the bound Pod reached a terminal phase
(`Succeeded` or `Failed`) or direct API confirmation showed its UID is absent
or replaced; a still-present Pod with a deletion timestamp is not Pod-gone.
Supplied evidence identity fields (`lease_id`, `pod_uid`,
`card_id`, `node`, `device_id`, `partition_id`, `claim_uid`) must match the
lease, and the observation timestamp must not precede activation or the Pod
bind clock. Active leases are never timer-reclaimed. Terminal evidence
is persisted and restored fail-closed on the active path. On the active path,
`/admit` and activation require a bound non-empty `pod_uid`; `/reserve` may
create a pending lease without one, and `/bind` records the Pod UID before
`/activate`. An active lease's Pod UID is immutable, and terminal evidence must
repeat a matching non-empty
`pod_uid` plus every identity field present on the lease. A restored active
lease without a bound Pod UID remains occupied and terminalization is rejected.
Active callers are named: only an `evidence_observer` may submit evidence on
`/complete` or `/abort`, the server writes `observed_by`, and owners cannot
self-attest. A named caller may instead be `read_only`, allowing only
`GET /status` and `GET /live-leases` and no lease mutation.

### 3.4 Closed-loop wiring (ADR 0027)

The opt-in single-node loop connects the standard extender and the admission
authority without adding a second occupancy ledger. With
`-lease-admission-url`, `-lease-token-env`, and `-require-lease`, the active
extender reads live leases with a read-only caller, overlays them on card
snapshots through `lease.EffectiveCard`, and rejects a GPU Pod when no matching
live lease exists (`lease_missing`) or when the lease feed is unavailable
(`lease_unavailable`). CPU-only and unmanaged DRA Pods keep their existing
behavior. The `lease-gate-controller` reserves, binds the real Pod UID, and
activates a lease before removing the `gpu-reconcile/lease-bound` scheduling
gate; an optional mutating webhook injects that gate at Pod creation. A separate
observer identity submits complete terminal evidence only after observing both
Pod-gone and an independent device-release source; Pod state alone is not
evidence of device release. ADR 0028 adds ordered and fresh terminal evidence
v2 (`pod_gone_at_millis`, `device_released_at_millis`, and a positive evidence
maximum age), observer hydration from admission's read-only live-lease view,
uniform strict filter/prioritize/preemption paths (`lease_preempt_unsupported`),
gate-controller UID/resourceVersion preconditions with request revalidation,
and explicit declared provenance in strict mode. The default gate-only extender
behavior remains unchanged when the closed-loop flags are unset. ADR 0029 makes
the loop deployable: active-loop image build (`extender`, `lease-controller`,
`lease-gate-controller`, `collector`), Helm `activeLoop` packaging and
deployment, and packaged build/Helm/kind functional verification are active
engineering scope. Helm `activeLoop` is the supported installer; it uses named
callers, a persistent admission journal, the strict lease-aware extender, the
lease-gate controller with webhook TLS and scheduler enrollment, an independent
observer, and a collector sharing one atomic telemetry snapshot volume.
Deployment accepts digest references (`repository@sha256:...`). ADR 0029 also
adds an explicit declared source (`static-capacity` or `allocator`), one live
lease per card in `activeLoop`, and observer release evidence only after the
bound Pod UID is confirmed gone by a terminal phase or direct API
absence/replacement check (a still-present Pod with a deletion timestamp is not
gone). ADR 0030 hardens admission and deployment: invalid
scheduled windows are rejected before lease state or journal revision changes;
an idempotent create replay that resolves to a terminal lease is reported
distinctly so a controller chooses a fresh request ID; `/status` and
`/live-leases` preserve `pod_bound_millis`; and Helm `activeLoop` wires
namespace exemptions and the device-release declared source and requires an
explicit existing-claim path for a retained admission PVC. GitHub release
packaging, signing, and publication are active owner-gated engineering work;
registry publishing is a separate owner-gated workflow. The release matrix has
five images while `activeLoop` supports four; the chart accepts digest-pinned
references; structural OpenSSF Scorecard limits are recorded, not gamed;
supply-chain certification is not claimed. Kustomize remains a legacy
admission-only sample; DRA, MIG, multi-node, and HA remain frozen. The native
Linux claim-grade boundary is unchanged.

**Proof sketch.** State transitions in `pkg/lease` and `pkg/lease/journal.go`
check current state and terminal absorption under the store lock; `Claim` and
`Executor.Reclaim` act on each lease once and return capacity once. Evidence
validation rejects incomplete or invalid active transitions and identity
mismatches, and the journal persists the evidence, strict terminal-evidence
policy, and a separate active identity policy; `OpenActiveStore` writes both
policies before returning when an existing journal holds an active lease under
a legacy policy, so a crash before the first save cannot reopen a downgraded
journal. `RestoreFromJournal` opens the active store, keeps active leases
occupied, and expires only pending leases; `recover` requires a positive
`-max-age` and fresh snapshot timestamps, and `RestoreFromJournalActive` rejects
stale, missing, or future card timestamps and a non-positive clock. The
`pkg/admission` handler on the active path requires named callers with a
non-observer creator and an `evidence_observer`, requires a bound Pod UID and
terminal evidence for active complete/abort, restricts an observer to
`/complete` or `/abort` with complete evidence, and skips active leases during
reclaim. The opt-in ADR 0027 closed-loop path uses the lease-gate controller
and a separate observer role; the legacy `plugins/kube-scheduler` reservation
lifecycle remains frozen historical material outside this claim. Tests cover
rejected missing/partial evidence, wrong or
missing Pod UID, late Pod UID binding, observer overreach, server-owned
`observed_by`, replay and duplicate terminal transitions, unchanged revision,
restore fail-closed, and capacity returned once; `test/e2e/local/run.sh`
exercises the shipped active path with named owner and observer callers. The
single-node harness lease phase is prepared to use named callers and a
bind-before-activate flow, but the cluster phase remains unrun. The
deterministic `experiments/active-loop` synthetic experiment and the kind
active-loop smoke (`test/e2e/active-loop/run.sh`) validate closed-loop wiring
and accounting only; neither is claim-grade out-of-memory evidence. The native
closed-loop deployment phase in `experiments/single-node/README.md` is
pre-registered but owner-gated and unrun; it uses the production gate
controller, observer, lease-aware extender, admission service, and real node
telemetry/device-release observation. The harness also provides a lease-only
path for platform-limited WSL2 functional checks: it runs only the paired lease
trials, records `mode: "lease-only"`, `claim_grade: false`, and
`evidence_scope: "platform-limited-wsl2"`, and active renderers reject it. It
runs no gate grid and is not active evidence. The frozen `wsl2-20261229`
archive is verified by external pins outside the active result pins; its raw
preflight and k3s smoke logs were not archived, so only stage status is
recorded. Future WSL and native runners archive sanitized stage transcripts.

**Limit.** "Exactly once" assumes single-writer/journal semantics (A1) and
truthful external observations (A4); evidence identity binding is structural,
and authorization does not make observations truthful: a compromised
`evidence_observer` token can fabricate release evidence. The active path
requires named callers and rejects open/shared-token authentication; legacy
`NewHandler` and `OpenStore` compatibility paths retain reduced enforcement and
are outside the active claim. A restored active lease with no bound Pod UID
fails closed and cannot terminalize. Crash timing between external actions is
handled by idempotent allocation IDs but is not proven for arbitrary storage
failures. The single-node harness lease phase uses the admission HTTP service as the
authority with the harness as driver and observer; the separate pre-registered
native closed-loop deployment phase instead uses the production gate
controller, observer, lease-aware extender, and admission service with real
node telemetry and device-release observation, and remains unrun. Neither
claims DRA-driver integration. The active single-node evidence boundary is one
node, one card, one driver state, time-slicing; the cluster phase remains unrun. The default
HTTP extender applies the gate only and never creates a lease; the opt-in
ADR 0027 closed-loop mode adds lease-aware filtering, the `lease-gate-controller`,
and an independent observer, covered by deterministic synthetic and component
tests. The optional `plugins/kube-scheduler` adapter's Reserve/PreBind/Bind
handoff also has `TestActiveRemoteAdapterClosedLoopLifecycle`, but neither
path is the claim-grade native Linux deployment result.

## 5. Failure modes and explicit non-claims

- **Bounded noise:** if \(|R_c - R_c^\star| \le \varepsilon\), the gate is safe
  for cards with \(R_c^\star \ge m_p + \mu + \varepsilon\) only under the
  assumed bound; margin \(\mu\) trades false rejects for false admits. The
  historical noise experiment quantifies this on one synthetic distribution and
  is not active evidence.
- **Forged or colluding channels:** a privileged node or colluding sources can
  pass `Gate`; cross-channel trust checks are frozen historical extensions.
- **Declared fallback:** without an allocator-supplied declared view,
  \(D_c = R_c\) and \(u_c = 0\); gap and feasibility are then vacuous.
- **Future telemetry:** current freshness does not predict telemetry at a later
  start; reservation planning and its time-window semantics are frozen history.
- **External systems:** no claim about real kubelet/DRA device isolation, MIG,
  NVIDIA CDI, real GPU failure/OOM, multi-node networking, HA leader election,
  or upstream scheduling performance.
- **Platform validity:** the first single-node collect run on Windows WDDM
  observed no actual allocation failures; the gate rejected 21 allocations that
  succeeded in that test. Page-touch probes on Windows WDDM and WSL2 also
  overcommitted without an actual failure. A WSL2 lease-only path is
  platform-limited functional validation (`claim_grade=false`), not OOM
  evidence; a 2026-12-29 WSL2 run of the k3s smoke and lease-only checks is
  archived under `experiments/single-node/platform-limited/` as non-active
  functional evidence, and its raw preflight/k3s smoke logs were not archived,
  so only stage status is recorded. The kind active-loop smoke and packaged
  build/Helm active-loop verification are functional wiring only and not
  claim-grade evidence. The claim-grade cluster phase and the native
  closed-loop deployment phase are unrun. This limits the claim to enforcing the
  measured-memory rule on these hosts; see
  [`experiments/single-node/RESULTS.md`](../../experiments/single-node/RESULTS.md).
- **Formal verification:** the properties above are proof sketches plus
  deterministic tests and evidence; no Coq, Lean, or TLA+ machine-checked proof
  is claimed.
- **Frozen historical extensions:** C4, C5, reservation planning windows, DRA,
  and policy experiments are not current contract, not active evidence, and not
  required CI scope. Release packaging, signing, and publication are active
  owner-gated engineering work; registry publication is a separate owner-gated
  workflow; neither is claim-grade evidence.

## 6. Active executable checks and mapping

The active package list is `hack/active-packages.txt` (including the bounded
model, the deterministic `experiments/active-loop` experiment, and the
single-node experiment baseline tool under
`experiments/single-node/timer-baseline`); `hack/verify-active.sh` runs
formatting, vet, build, and race tests for those packages. A new package entry
is validated by the contract tests (it must exist and contain Go files) and is
automatically included in the required CI check. Required CI also runs root
`golangci-lint`, `hack/demo.sh`, `test/e2e/local/run.sh`,
`experiments/single-node/test_single_node.py`, the single-node environment
runner self-tests (`experiments/single-node/env/test_preflight.sh`,
`test_run_native_linux.sh`, `test_run_wsl_platform_limited.sh`, and
`test_run_native_closed_loop.sh`),
`hack/verify-active-evidence.sh` (result hashes and generated paper numbers),
the static observability and dashboard tests
(`go test ./test/observability ./test/dashboards`), the observability asset and
Prometheus rule unit tests (`hack/verify-observability.sh`), provenance
status/navigation locks (`go test -race ./test/provenance`), and the
kube-scheduler plugin (untagged and `k8s` tag), DRA driver, and etcd backend
unit checks. Required CI also checks image-reference pinning
(`hack/verify-image-pins.sh`) and release version synchronization
(`hack/verify-chart-version.sh`). `hack/verify-active-evidence.sh` also verifies
the frozen platform-limited WSL2 archive against separate external pins without
treating it as active evidence. The guards job checks shell syntax for every
tracked `*.sh` file.

| Property | Active implementation surface | Active checks and evidence |
|---|---|---|
| C1 gate and feasibility safety | `pkg/reconcile`, `pkg/feasibility`, `pkg/extender`, `pkg/admission`, `internal/cli` | `pkg/reconcile/active_conformance_test.go`, `pkg/reconcile/*_test.go`, `pkg/feasibility/feasibility_test.go`, `pkg/extender/*_test.go`, `pkg/admission/*_test.go`, `internal/cli/freshness_test.go`; single-node gate harness and `RESULTS.md` |
| C2 non-reinterpretation | `pkg/lease`, `pkg/execute`, `pkg/admission`, `pkg/directory` | `pkg/lease/active_conformance_test.go`; lease restore/idempotency/conflict tests, admission commit/idempotency tests, lease journal revision checks |
| C3 terminal occupancy and conservation | `pkg/lease`, `pkg/execute`, `pkg/admission`, `internal/cli` | `pkg/lease/active_conformance_test.go`, `pkg/admission/active_conformance_test.go`, `pkg/admission/observer_test.go`, `pkg/lease/evidence_test.go`, `pkg/execute/evidence_test.go`, `pkg/admission/terminal_evidence_test.go`, `internal/cli/serve_test.go`; `test/e2e/local/run.sh`; single-node lease harness (prepared, cluster unrun) |
| Active single-node closed loop (ADR 0027, ADR 0028, and ADR 0029) | `pkg/extender`, `pkg/admission`, `internal/cli`, `pkg/leaseagent`, `plugins/kube-scheduler/cmd/lease-gate-controller`, `plugins/kube-scheduler/cmd/lease-controller` | read-only caller and live-lease overlay/strict tests, ordered-evidence and observer-recovery contract tests, gate-controller and webhook tests, observer and device-release evidence tests, deterministic `experiments/active-loop` synthetic functional experiment, kind functional smoke `test/e2e/active-loop/run.sh`, active-loop package build and Helm `activeLoop` render checks, and the pre-registered owner-gated native closed-loop deployment handoff check (not claim-grade out-of-memory evidence) |
| Active reference simulation | `pkg/scenarios`, `internal/cli` | `hack/demo.sh`, `hack/verify-docs.sh` |
| Active C1-C3 bounded model | `experiments/active-contract-model` | `go test -count=1 ./experiments/active-contract-model`; four models (`gate_admission`, `identity_recovery`, `evidence_binding`, `closed_loop`) with 4 contract arms and 27 mutants; CSV/repeat/SHA pins; rule-to-code/test mapping in its README and production conformance tests (bounded abstract check plus refinement tests, not a proof) |
| Single-node protocol and harness | `experiments/single-node` | `experiments/single-node/test_single_node.py`, `test_render_results.py`, `experiments/single-node/env/test_*.sh`, `harness.py plan`, `harness.py closed-loop --owner-approved`, `render_results.py --closed-loop-handoff`, `RESULTS.md`; pinned `SHA256SUMS` digests, exact file-set checks, V1 raw-row recomputation, and separate external pins for the non-active platform-limited archive |

The historical experiment byte-reproduction suite, real etcd integration, and
the broader DRA/observability/chart/kustomize/release checks run in the
non-required historical CI job; provenance locks and the low-cost nested-module
unit checks are part of the required gate. Frozen V1/V2 single-node results
predate provenance and are accepted only as legacy/unrecorded artifacts; new
native Linux results must record commit, tracked-tree state, and script hashes
and fail closed on an invalid platform or failed criteria.

## 7. Frozen historical contract extensions

The material below was recorded before the active scope cut. It is retained for
history and link stability. It is not current contract, not active evidence, and
not validated by required CI.

- **C4 conditional liveness / progress.** Under honest fresh telemetry and
  sustained capacity, a planned reservation is expected to activate or be
  rejected within a bounded timeout; this depends on the reservation controller
  and is not an active claim. Historical evidence:
  [controller-progress](../../evidence/controller-progress.md),
  [controller-loop](../../evidence/controller-loop.md).
- **C5 reservation and time-window semantics.** Half-open reservation windows,
  hold intervals, backfill, and strict hard-end projection are planner behavior
  recorded in [reservation-ablation](../../evidence/reservation-ablation.md),
  [hold-safe](../../evidence/hold-safe.md),
  [strict-hard-end](../../evidence/strict-hard-end.md), and
  [slice-accounting-e2e](../../evidence/slice-accounting-e2e.md). The active
  contract makes no reservation-window or optimality claim.
- **Strict-enforcement and local closure extensions.** Declared freshness,
  activation revalidation/window, measured-slice accounting, exact-device/DRA
  binding, quarantine, and provider profiles are recorded in
  [ADR 0020](../adr/0020-contract-enforcement-refinements-and-model-v2.md),
  [ADR 0021](../adr/0021-strict-enforcement-production-integration.md),
  [ADR 0022](../adr/0022-local-ha-provider-profile-and-experiment-closure.md),
  [lease-identity](../../evidence/lease-identity.md),
  [slice-accounting](../../evidence/slice-accounting.md), and
  [provider-profile-cdi](../../evidence/provider-profile-cdi.md).
- **Bounded executable models.** The historical state explorations and mutants
  are recorded in [contract-model](../../evidence/contract-model.md),
  [contract-model-v2](../../evidence/contract-model-v2.md), and
  [contract-model-v3](../../evidence/contract-model-v3.md). They are bounded
  local checks, not machine-checked proofs.
- **Fairness boundary.** `pkg/ledger` cumulative fairness is an opt-in
  historical mechanism, not wired into the active path; the `ledger-wiring`
  experiment did not support its fairness hypothesis (tight-load active-occupancy
  deviation was worse than FIFO: 10.714 pp vs 5.681 pp). The active contract
  makes no duration-aware GPU-time accounting or fairness improvement claim.
- **Other historical evidence:** [gap-sweep](../../evidence/gap-sweep.md),
  [recovery-comparison](../../evidence/recovery-comparison.md),
  [gate-sensitivity](../../evidence/gate-sensitivity.md),
  [binding-freshness](../../evidence/binding-freshness.md),
  [lifecycle-evidence](../../evidence/lifecycle-evidence.md),
  [deadline-queue](../../evidence/deadline-queue.md),
  [telemetry-queue](../../evidence/telemetry-queue.md),
  [duration-fairness](../../evidence/duration-fairness.md),
  [integrated-stress](../../evidence/integrated-stress.md).

## 8. Related-work delta

See [related-work.md](../comparisons/related-work.md). The problem of
declared/measured or committed/mutable accounting gaps is already recognized
(No Capacity Resurrection defines allocation non-reinterpretation and
information-loss monotonicity; adjacent work addresses duration-aware GPU-time
accounting and Kueue admission ordering). The active claim here is the explicit
conjunction of the binding-time measured gate and the evidence-gated terminal
lease with local deterministic evidence and explicit proof-sketch limits. It
does not claim to be first to identify the gap, does not claim reservation,
DRA, or fairness results, and does not claim to outperform upstream schedulers.
