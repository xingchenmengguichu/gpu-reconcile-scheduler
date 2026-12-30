# Design interrogation — 2026-12-18

> Module: active repository design audit ｜ Maintainer: repo owner ｜ Status: self-interrogation complete for the current boundary; owner-gated items remain open ｜ Last updated: 2026-12-21.

This is an adversarial self-interrogation of the active repository, not an
independent penetration test or external design audit. It re-reads code,
tests, evidence, and deployment assets to answer the questions a skeptical
reviewer would ask, and records where the answer is still a boundary rather
than a proof.

## Current bottom line (2026-12-22)

- **Self-audit scope:** every surface below was checked against code, tests,
  evidence, and deployment assets; this is not an independent audit or
  security certification.
- **Strongest claims:** the reference core gates stale/shortfall decisions,
  owns a five-state terminal lease, and keeps opt-in strict paths behind
  legacy-compatible defaults; all evidence is bounded/local/synthetic.
- **Unchanged boundaries:** no real-cluster/GPU/MIG validation or HA proof;
  G-04, G-05, G-06, G-07, G-16, and G-30 remain blocked on the owner; G-26 and
  G-106 remain in progress; G-100, G-101, and G-105 remain open.
- **New synthesis docs:** [design implementation and evidence](design-implementation-and-evidence.md)
  and [thesis completeness and interrogation](thesis-completeness-and-interrogation-2026-12.md)
  carry the current full account (paths are created by the parallel docs lane).
- **Evidence chain:** start with [design review](design-review.md),
  [assessment](assessment-2026-12.md), [requirements traceability](requirements-traceability.md),
  [gap register](../operations/gap-register.md), and RFC 0001/0002.

## Method

- Re-read implementation and tests instead of trusting status prose.
- For each design surface ask: what is claimed, what would falsify it, what
  evidence proves it, and what is still untested or owner-gated.
- Check that known gaps and limits have a tracking row or ADR; do not convert a
  local fixture into a real-cluster or HA claim.
- Primary records: [design review](design-review.md),
  [assessment](assessment-2026-12.md),
  [requirements traceability](requirements-traceability.md),
  [gap register](../operations/gap-register.md), and RFC 0001/0002.

## Interrogation by surface

### Core mechanism

**Hard question.** Does the gate reject a declared fit that measurement cannot
satisfy? Does every occupancy have one terminal exit?

**Current answer and evidence.** Yes in the reference core: reconcile
gate/feasibility/scoring tests, five-state lease, reclaim/restore tests,
`evidence/reconcile-gate.md`, `evidence/idle-reclaim.md`.

**Residual risk / exit criteria.** Reference core is not a production
scheduler; real-cluster effect sizes remain G-30.

### Telemetry and identity

**Hard question.** Can two nodes with the same GPU index collide or be
confused?

**Current answer and evidence.**

- Fixed: collector emits `<node>/card-<index>` and requires `-node`;
  node-qualified merge tests exist in telemetry/admission/extender/local e2e.
- `pkg/telemetry.DCGMAdapter` adds a local DCGM Prometheus fixture parser with
  node/missing/duplicate/timestamp tests.
- The collector records an explicit `-sampled-at` timestamp or a conservative
  collection timestamp rather than a later post-parse clock, so slow
  conversion cannot make an old sample look fresher.
- Optional UUID/PCI identity fields (global UUID, node-local PCI uniqueness)
  and strict `pkg/nodemap` aliases are additive and never rewrite IDs.
- DRA devices can optionally map to canonical card identity via strict
  `-device-map` and publish ResourceSlice attributes; the static ownership
  manifest is enforced at DRA startup and on admission new creates, extender
  decisions, and adapter local/remote/direct paths.

**Residual risk / exit criteria.** Live DCGM/Prometheus scraping, real
multi-node delivery, and real telemetry are G-16 (owner-gated); the fixture
adapter is not deployed; shared atomic DRA/lease occupancy remains out of scope
(G-102 closed for mapping/bilateral static contract).

### Telemetry trust

**Hard question.** Can a forged measured or declared value produce an unsafe
bind?

**Current answer and evidence.** The gate rejects stale values and declared
shortfalls; `pkg/trust` cross-channel checking exists but is opt-in and not
wired into the default gate/extender, and rejects negative
clock/configuration inputs fail closed.

**Residual risk / exit criteria.** A privileged node root can forge both
channels; trusted multi-channel deployment remains a design/evidence gap.

### Persistence and HA

**Hard question.** Can a stale or paused old leader overwrite new state?

**Current answer and evidence.**

- File journal has same-host advisory lock, revision guard, epoch guard.
- Opt-in etcd backend has election-session ownership, persistent fence term,
  transaction CAS, local real-etcd stale-writer/takeover tests, Helm render
  mode, direct adapter fake+local real-etcd tests, and prefix authority
  binding (`serve` vs `adapter`).
- Local mode serializes same-process Reserve/gang and remote/direct commit
  checks remain authoritative; opt-in adapter hydration can overlay minimized
  pending/active summaries from `/live-leases` or the direct store snapshot
  with TTL caching and invalidation, while commit-time checks remain
  authoritative (G-103 closed).

**Residual risk / exit criteria.** Owner-cluster two-replica run, TLS/ACL
cluster test, real SIGSTOP/network-partition evidence, and shared audit are
open (G-26 in-progress); ADR 0004 records the audit/backup boundary.

### Etcd operations

**Hard question.** What happens to audit and backup in etcd mode?

**Current answer and evidence.** ADR 0004 records that etcd mode does not ship
a shared audit sink or etcd snapshot/backup/restore workflow; local per-pod
audit is rejected in Helm etcd mode and the file backup CLI remains file-only.

**Residual risk / exit criteria.** Deployments needing durable audit/backup
must supply external mechanisms; implementing a shared transactional
audit/backup design is a future RFC/ADR.

### Admission authorization and abuse

**Hard question.** Can a caller escalate or flood the service?

**Current answer and evidence.**

- Named callers, tenant allow-lists, per-lease ownership, scoped `/status`,
  minimized full-visibility `/live-leases`, replay/tombstone protections,
  body/timeout bounds, optional TLS/auth, admin ingest-token split, optional
  static named admin roles (`viewer`/`operator`/`ingest`/`admin`), and opt-in
  per-credential in-memory rate limiting with 429/Retry-After and metrics
  exist.
- Shared token is a documented superuser compatibility path; no mTLS, per-node
  token scope, tamper-evident audit, or distributed rate limit.

**Residual risk / exit criteria.** Treat as trusted-network/single-maintainer
deployment; rate limiting is per-process and does not defend unauthenticated
token guessing; full threat model and hardening are documented, external
security certification remains G-33/G-10 limitation.

### Extender and device enforcement

**Hard question.** Does choosing a node enforce the chosen GPU/MIG device?

**Current answer and evidence.** No: the standard extender is node-level; the
DRA driver is the device path and has kind conformance with synthetic devices;
CDI/recovery/generation tests exist.

**Residual risk / exit criteria.** Real GPU/MIG, device health, multi-node
pool collision, and kube-scheduler/Eviction conformance remain G-05/G-30;
partition planner is a planner prototype with no DRA/CDI implementation
(tracked below).

### Scheduler adapter deployability

**Hard question.** Is the kube-scheduler adapter a deployable scheduler
artifact?

**Current answer and evidence.**

- It is a tagged framework plugin with CardSource and local/HTTP/direct lease
  modes, plus local direct-etcd integration; it is not a standalone scheduler
  binary, `BindFunc` is injected, and there is no kind custom-scheduler e2e.
- Local Reserve is serialized and gang reservation is transactional;
  `pkg/preempt` adds a local standard-library HTTP `policy/v1` Eviction client
  adapter and `NewEvictionHook` bridge with `httptest` coverage, plus opt-in
  Never/BestEffort/min-runtime policy fields.
- Optional hydration, strict card form policy, and static ownership enforcement
  are wired across local/remote/direct modes; DRA-claim pods pass through as
  unmanaged, remote validation/error classification is hardened, and the
  opt-in topology policy requires full-cluster card inventory.

**Residual risk / exit criteria.** Add a local kind custom-scheduler/Eviction
harness or explicitly keep it library-only; real conformance remains G-30,
remote eviction acceptance cannot be rolled back locally; hydration is
advisory and commit-time store checks remain authoritative.

### Topology and placement

**Hard question.** Does the scheduler model PCIe/NVLink locality or collective
topology?

**Current answer and evidence.** Not in the default path: `pkg/topology`
validates a caller-declared Node -> Switch -> Rack -> Domain hierarchy and
explicit links, with deterministic integer locality/fault-domain/bandwidth
ranking, strict JSON loading, aggregate fragmentation/headroom proxies, and an
explicit opt-in `pkg/scheduling` policy wired into extender/adapter only with
weights configured; zero/default weights preserve legacy scoring exactly.

**Residual risk / exit criteria.** It does not discover fabrics, measure
bandwidth, model collectives, or infer peers; wiring is opt-in policy and real
fabric evidence remains separate.

### Identity, node mapping and form

**Hard question.** Are cards/leases bound to a stable device and node identity?

**Current answer and evidence.**

- Optional UUID/PCI fields and strict node aliases are additive; IDs/journals
  are unchanged, UUID uniqueness is global and PCI uniqueness node-local, and
  duplicate/conflict validation is shared across loaders.
- DRA devices can map to canonical card IDs/UUID/PCI/form via `-device-map` and
  publish attributes; the static ownership manifest is enforced at DRA startup
  and across admission/extender/adapter lease paths for new creates/decisions.
- Opt-in strict `Card.Form` policy makes `whole`/`vgpu` exclusive full-card
  leases by requiring an empty card, all card slices reserved, and a positive
  memory request no larger than card capacity under the normal gate
  margin/freshness/measured-free check while legacy remains the default
  (G-104 closed; ADR 0010).

**Residual risk / exit criteria.** Real device identities, shared atomic
DRA/lease occupancy, and hardware validation remain open; static manifest
staleness can still allow double-booking; no hardware/validation claim.

### Data structures and arithmetic

**Hard question.** Can large counts or subtraction overflow silently, or can
the allocation algorithm be a hotspot?

**Current answer and evidence.** `Ledger.Allocate` uses deterministic
heap/tournament paths with an exact linear-scan fallback and differential
reference tests; `Recorder.AddGap` saturates; `Directory.TryBind` rejects
negative/invalid counters and int64 overflow; `ServiceLedger` rejects/falls
back on non-finite configuration and guards concurrent access; `IdleCUSUM`
rejects incomplete executors. Extreme-value tests cover these boundaries.

**Residual risk / exit criteria.** Library complexity and synthetic benchmarks
are not fleet behavior; remaining full-rewrite journal and DRA allocation costs
stay documented rather than overclaimed.

### Operator console and switches

**Hard question.** Can an operator inspect and change runtime settings safely
without surprise writes?

**Current answer and evidence.**

- The embedded console has light/dark responsive cards, accessible
  switch/error states, session-memory token handling, non-optimistic partial
  PUTs, dirty tracking, timeout/401 handling, stale-response guards, text-only
  DOM rendering, strict static routes, and expanded CSP/security headers with
  asset/behavior tests.
- It shows read-only `/admin/overview` status including optional
  access/form-policy fields, sends explicit bounded audit reasons and renders
  them, supports non-destructive status refresh, confirms
  dirty/destructive actions, exposes a read-only mode for viewer identities,
  and has optional Playwright assertions plus checked-in synthetic screenshots.
- Runtime settings are process-local by default, optionally persisted to a
  single-writer file with pre-rename failures leaving memory unchanged and
  post-rename directory-sync failures reported as commit-uncertain while
  retaining the committed state/revision.

**Residual risk / exit criteria.** Runtime config has no cross-process lock or
coordinated/multi-replica store (G-105); optional static named admin roles
exist but no rotation/SSO/mTLS/full RBAC, durable audit, or multi-replica
consistency; UI is English-only and screenshots are synthetic/local.

### Fairness, queue, gang, opt-in policy

**Hard question.** Are ledger, CUSUM, trust, gang, and quota integrated by
default?

**Current answer and evidence.** They are libraries/planners or opt-in paths;
weighted ledger is exercised only in the ledger-wiring experiment (negative
result), gang is not consumed by HTTP/adapter, quota boundary is
prose/contract only, CUSUM has no real slow-memory source.

**Residual risk / exit criteria.** Record explicit scope decisions for each
(wire into a service or keep permanent library/opt-in) rather than letting
“implemented” imply default capability; add tracking rows where missing.

### Evidence external validity

**Hard question.** Do the experiments prove real-world performance?

**Current answer and evidence.** No: deterministic simulator, synthetic noise,
single-host loopback, in-process restart cutover, single-card anchor; upstream
comparison table is empty; raw logs for DRA 1.35 claim still need refresh from
old 1.32 excerpts. Dense capacity/sensitivity repeats are now checked in
byte-identically with metadata sidecars; default-path opt-in guards are tested.

**Residual risk / exit criteria.** External validity is explicitly bounded;
DRA 1.35 Docker/kind raw-log refresh and durable observability raw-log storage
remain open; real GPU/cluster/upstream runs are owner-gated.

### Release and operations

**Hard question.** Does a green release mean production-deployable or HA?

**Current answer and evidence.** No: v0.0.8 is a GitHub Release with five
signed, attested images promoted to `ghcr.io` (published 2026-12-30, run
`52720575620`); the chart still defaults to tag references, and no
digest-pinned deployment in a target cluster is verified. There is still no
scheduled backup, SLO/error budget, HA Alertmanager/long-term storage, or
upgrade/schema migration story.

**Residual risk / exit criteria.** Digest-pinned deployment verification is
G-07; operations gaps are explicit and require owner decisions; no
production/HA claim.

### Documentation and governance

**Hard question.** Can stale status prose slip through again?

**Current answer and evidence.** `docs/DOCS_INDEX.md` now lists every
docs/evidence/experiments Markdown file; MkDocs nav covers docs/evidence;
`test/provenance/status_test.go` guards versions, required contexts, stale
phrases, and index/nav coverage; RFC 0001 and ADR 0004 record current
decisions.

**Residual risk / exit criteria.** Keep the status test and guarantee updates
in the same PR as status changes; RFC 0001 remains Draft/decision record rather
than a cluster-accepted HA proof.

## Questions we refuse to overclaim

- No claim that the repository is “complete with no gaps” while owner-gated
  cluster/GPU/registry/telemetry/upstream/security work is blocked.
- No claim that etcd mode is HA or has shared audit/backup; only local real-etcd
  tests and render fixtures exist.
- No claim that the standard extender or adapter enforces device identity, or
  that the DRA kind fixture proves real GPU/MIG behavior.
- No claim that synthetic experiments generalize to a fleet, or that the
  upstream comparison ran.
- No security certification or independent red-team conclusion.

## Follow-up tracking added by this interrogation

The gap register tracks the remaining local-scope items explicitly:

- **G-98:** opt-in/gang/ledger/CUSUM/trust consumption and scope decision.
- **G-99:** partition planner DRA/CDI implementation or formal scope decision
  and release-artifact alignment.
- **G-100:** local deployable scheduler/Eviction path (the HTTP Eviction client
  and hook adapter exist; kind/cluster harness remains open) and admission
  hardening residuals (per-process rate limiting and optional static named
  admin roles added 2026-12-18; mTLS, per-node token scope, tamper-evident
  audit, and distributed rate limits remain open).
- **G-101:** dense repeat CSVs and artifact metadata sidecars are now checked
  in; refreshed DRA 1.35 raw-log evidence and durable observability raw-log
  storage remain open.
- **G-102–G-105 (ADR 0006):** DRA identity/occupancy separation, remote pending
  lease visibility, `Card.Form` enforcement, and runtime-config
  durability/roles.
  - [ADR 0007](../adr/0007-live-lease-form-and-dra-identity.md) closes
    G-102–G-104 locally through canonical mapping/static ownership, minimized
    live-lease hydration, and opt-in strict form enforcement.
  - [ADR 0008](../adr/0008-console-roles-ownership-rate-limit-and-evidence.md)
    extends G-102 to bilateral static ownership enforcement, adds static named
    admin roles (G-105 partial) and per-process rate limiting (G-100 partial),
    and leaves durable/cross-replica configuration, shared atomic occupancy,
    and real hardware validation open.

Owner-gated items remain G-04, G-05, G-06, G-07, G-16, G-30, and the cluster
acceptance portion of G-26.

## Historical waves (condensed)

### Closure review 2026-12-18

- [ADR 0005](../adr/0005-local-gap-scope.md) (later Accepted; see the local
  score-uplift wave below) records the recommended scope decisions for G-98 to
  G-101:
  - opt-in mechanisms stay library/opt-in surfaces;
  - `plugins/partition` stays planner-only with release-image removal
    recommended as a follow-up;
  - the kube-scheduler adapter and local HTTP Eviction client stay
    library/framework boundaries with documented admission hardening limits;
  - evidence-upkeep rules plus provenance notes cover the DRA 1.32 excerpt,
    dense repeat artifacts, CSV metadata, and observability summary.
- When that review was written the ADR was Proposed and the owner had not yet
  confirmed the decisions; the kind custom-scheduler/Eviction harness, DRA 1.35
  raw-log refresh, dense repeat artifacts, CSV metadata, durable raw-log
  capture, and release-artifact alignment were not landed, and G-98–G-101
  remained `open` in the gap register.

### Local wave follow-up (2026-12-18)

- [ADR 0006](../adr/0006-local-identity-policy-and-archive-boundaries.md)
  (Accepted) records local reservation/gang correctness fixes, additive
  UUID/PCI identity and strict node aliases, opt-in
  topology/fragmentation scoring with default parity, process-local console
  concurrency/overview/audit controls, planner-only partition
  layout/repartition, opt-in preemption protections/minimum runtime, pure
  decision-flip trust helper, and offline shadow-policy diff.
- G-102–G-105 were the new residuals.
- [ADR 0007](../adr/0007-live-lease-form-and-dra-identity.md) (Accepted) closes
  G-102–G-104 with opt-in strict card form policy, minimized full-visibility
  live lease hydration, and DRA canonical card mapping plus the static
  ownership contract.
- [ADR 0008](../adr/0008-console-roles-ownership-rate-limit-and-evidence.md)
  (Accepted) records browser-verified console fixes/screenshots, bilateral
  static ownership enforcement, optional static named admin roles, per-process
  per-credential rate limiting, dense repeat artifacts/sidecars, and the
  default-path opt-in guard.
- G-105, G-98–G-101, and owner-gated items remained open as documented; no HA,
  cluster, GPU, registry, or security-certification claim was added.

### Local score-uplift wave (2026-12-18)

- [ADR 0009](../adr/0009-local-evidence-eviction-config-etcd.md)
  (Accepted) records:
  - sanitized single-node k3s real-GPU smoke evidence;
  - local Eviction probe/kind harness;
  - optional single-writer file-backed runtime config;
  - optional admin/admission client-CA mTLS;
  - per-node ingest scope;
  - local real-etcd fault evidence with RFC 0003.
- ADR 0005 is accepted: G-98 stays library/opt-in and G-99 stays planner-only
  with the partition image removed from release lists.
- G-100, G-101, and G-105 retain their remaining boundaries (kind run /
  real-cluster Eviction, DRA 1.35 raw logs / durable observability logs,
  cross-process/multi-replica config and full RBAC).
- G-26, G-30, G-04–G-07, and G-16 remain owner-gated/in-progress.
- The local k3s smoke is single-node soft-sharing evidence, not isolation, OOM,
  multi-node, HA, or real-cluster proof; no security certification or
  production claim is added.

### Local correctness and integration hardening wave (2026-12-18)

- [ADR 0010](../adr/0010-local-correctness-and-integration-hardening.md)
  (Accepted) records:
  - lease activation/start overlay semantics for post-sample PreBind
    activations;
  - strict `whole`/`vgpu` slice-reservation memory fit;
  - DRA-claim pass-through and full-cluster adapter topology inventory;
  - collector explicit/conservative sample timestamps;
  - extender/admission readiness alignment;
  - runtime-config commit-uncertain semantics;
  - validation/state-machine hardening (CUSUM soft-gap/validation, partition
    work bounds, duplicate JSON keys, duplicate preemption victims, trust
    negative clocks, ledger pruning, replay policy names, DRA stale/pool
    refresh).
- Owner-gated G-04–G-07/G-16/G-30 remain blocked, G-26 remains in-progress, and
  G-100/G-101/G-105 retain their remaining open boundaries; no HA,
  real-cluster, GPU/MIG, upstream, registry, production, or
  security-certification claim or assessment-score increase is added.

### Local closure and hardening follow-up (2026-12-19 to 2026-12-21)

- [ADR 0011](../adr/0011-pre-live-correctness-and-single-node-validation.md)
  records the pre-live local closure and Tier A validation preparation;
  [ADR 0012](../adr/0012-end-to-end-closure.md) records the end-to-end flow
  audit.
- [ADR 0013](../adr/0013-device-authority-ownership-and-dra-lease-contract.md)–[ADR 0016](../adr/0016-dra-exact-selector-preallocation-and-flow-v2.md)
  add exact device authority, the shared placement/reservation window kernel,
  the reservation controller/outbox/SMTP loopback loop and flow panel,
  exact-selector claim preallocation, driver adoption/activation, and Flow v2.
- [ADR 0017](../adr/0017-allocation-identity-runtime-controller-and-occupancy.md)
  adds allocation/claim/Pod UID binding and the optional single-writer Helm
  reservation-controller component.
- [ADR 0018](../adr/0018-lifecycle-recovery-deploy-hardening-and-provider-prep.md)
  adds:
  - crash adoption/committed-window replay;
  - Pod-aware lifecycle and active cancel through Pod deletion plus unprepare
    wait;
  - live-Pod terminal-lease fail-closed handling;
  - managed Pod security context/`activeDeadlineSeconds`;
  - user-created Pod claim binding;
  - quarantine device blocking;
  - chart inputs/TLS/readyz/node-get-RBAC/`allowedPodImages`/NetworkPolicy/
    conditional-alert hardening;
  - configurable exact-selector attributes;
  - an offline provider-neutral `pkg/deviceprovider` contract/parser (not NVML,
    MIG creation, or NVIDIA DRA integration).
- Synthetic combined kind runs 50479995937 (final 50481319134) and 50708508718
  passed the reservation path with synthetic devices only; the kind scenario
  does not exercise active cancel or crash recovery, and real GPU/MIG,
  owner-cluster etcd/HA, external SMTP, registry, or security-certification
  evidence remains owner-gated.
- G-106 remains `in-progress`; no assessment-score change is added.
