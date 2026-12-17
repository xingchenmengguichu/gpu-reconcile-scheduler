# 0005: Local gap scope: opt-in mechanisms, partition, adapter/eviction, and evidence upkeep

- Status: Proposed
- Date: 2026-12-18

## Context

The 2026-12-18 [design interrogation](../architecture/design-interrogation-2026-12.md)
left four self-gated questions where the code or evidence exists but the boundary
is a scope decision rather than a bug fix:

- G-98: `pkg/gang`, weighted `pkg/ledger.ServiceLedger`, `pkg/execute.IdleCUSUM`,
  and `pkg/trust` are implemented as libraries or experiments, not consumed by
  the default HTTP/adapter path.
- G-99: `plugins/partition` is a placement-plan prototype without DRA
  ResourceSlice, CDI, device-node, MIG, or kubelet integration, while release
  tooling can package a partition image and traceability has no row for it.
- G-100: the kube-scheduler adapter has no standalone scheduler binary; a local
  HTTP `policy/v1` Eviction client adapter and `ExecutionHooks` bridge exist in
  `pkg/preempt` with `httptest` coverage, but there is no kind
  custom-scheduler/Eviction harness or real-cluster conformance. Admission
  shared-token mode has documented hardening residuals (mTLS, per-client rate
  limit, per-node token scope, tamper-evident audit).
- G-101: evidence upkeep items remain: the DRA conformance page labels a 1.35
  claim with an older 1.32 excerpt, dense repeat artifacts are not checked in,
  deterministic CSV metadata lacks commit/date/environment fields, and the live
  observability page summarizes a workflow raw log.

This ADR proposes one scope boundary per item for owner confirmation. It is
**Proposed** on purpose: the owner has not confirmed these choices, and the
local follow-ups below are not complete. G-98 through G-101 therefore remain
`open` in the [gap register](../operations/gap-register.md). This record changes
no code, tests, frozen evidence bytes or hashes, release artifacts, or existing
accepted ADRs. Owner-gated items (G-04, G-05, G-06, G-07, G-16, G-30, and the
cluster acceptance portion of G-26) are unchanged.

## Decision

### G-98: keep the opt-in mechanisms as library/opt-in surfaces

**Proposed boundary.** Keep `pkg/gang`, weighted `pkg/ledger.ServiceLedger`,
`pkg/execute.IdleCUSUM`, and `pkg/trust` as explicit library/opt-in mechanisms
in the active repository scope; do not wire them into the default `serve`,
extender, or kube-scheduler adapter paths. "Implemented" for these packages means
library tests and experiments, not a default service capability. Any future
service integration needs a separate RFC with a concrete consumer contract,
tests, and evidence.

| Mechanism | Why the boundary is opt-in |
|---|---|
| `pkg/gang` | Plans all-or-none group placement and rolls back reservations; the HTTP service and adapter own per-pod requests and have no pod-group or queue lifecycle. |
| Weighted `ServiceLedger` | Exercised in the `ledger-wiring` simulator path, where the pre-registered H1' fairness hypothesis was not supported (the ledger arm was worse than FIFO under tight load); no queue controller consumes it. |
| `pkg/execute.IdleCUSUM` | An opt-in detector over injected activity samples; the fixed idle window remains the default and there is no real slow-memory/activity source in the service path (G-16 is owner-gated). |
| `pkg/trust` | A model-level cross-channel consistency check; the default gate admits on the measured channel alone. The collector's declared-channel fallback makes the declared/lease checks structurally vacuous, and a useful deployment needs a second independent channel and a forgery threat model. |

**Alternatives.**

- Wire every mechanism into the HTTP/adapter default path now: rejected for this
  scope because the required inputs and semantics are missing or unsupported by
  evidence, and it would expand the deployed surface without a default-use case.
- Remove the libraries: rejected because the reference demos, experiments, and
  tests use them and their boundaries are useful research artifacts.
- Let "implemented" imply default consumption: rejected; the traceability matrix
  and gap register must keep library capability separate from default behavior.

**Consequences and open work.** Default service behavior is unchanged and no
caller gains gang, CUSUM, trust, or weighted-ledger decisions by deploying
`serve`, the extender, or the adapter. Local follow-ups that could be done
without an owner cluster — but are **not** done in this branch — include import
or contract tests pinning that the default HTTP/adapter paths do not consume
these opt-in packages, and, only if the owner later approves wiring, explicit
service input/semantics tests plus pre-registered evidence.

### G-99: keep `plugins/partition` planner-only; align the release artifact

**Proposed boundary.** Keep `plugins/partition` as a JSON-in/JSON-out placement
planner prototype built over the shared `pkg/gang` and `pkg/feasibility` code.
It does not implement DRA ResourceSlice publication, CDI specs, device nodes,
MIG layout, kubelet calls, binding, or persistence, and it is not a device plugin
or deployable runtime component. For the release artifact, the recommended
choice is to remove `partition` from the container-image release list
(`hack/build-images.sh` and the release archive/signing path) in a separate
owner-approved change; until that lands, any partition image or OCI archive must
be treated as a planner-only prototype artifact and must not be described as a
runtime or device component. If the owner prefers keeping a distributable
artifact, it must be explicitly labeled a planner-only prototype everywhere it
is published and excluded from deployment claims.

**Alternatives.**

- Implement DRA ResourceSlice/CDI/device-node/MIG/kubelet integration in the
  partition plugin: rejected for this scope; it would duplicate the DRA driver
  path and needs node/GPU validation (G-05), which is owner-gated.
- Keep packaging the partition image without a boundary label: rejected because
  operators could deploy a plan-only command as a runtime image.
- Delete the planner source: rejected; it is a small pure-Go consumer of the
  shared gang/feasibility code and its tests remain useful.

**Consequences and open work.** Traceability must state planner-only status and
no artifact may imply device enforcement. The recommended release-list
follow-up is not performed here because it changes release tooling; G-99 stays
open until the owner confirms the scope and the artifact handling is reconciled.
If the owner keeps the artifact, the label and release notes must be updated
instead.

### G-100: adapter and Eviction stay library/framework boundaries; admission hardening limits

**Proposed boundary.** The kube-scheduler adapter remains a tagged framework
plugin/library, not a standalone scheduler binary: `BindFunc` stays injected.
`pkg/preempt` remains a planner plus transactional executor that also provides a
local standard-library HTTP `policy/v1` Eviction client adapter and
`NewEvictionHook` bridge with `httptest` coverage; it does not load
kubeconfig/service-account credentials and has no kind custom-scheduler/Eviction
harness or real-cluster conformance. A real kube-scheduler cluster conformance
run, a local kind harness, and device identity enforcement remain open (cluster
conformance and device enforcement are owner-gated G-30); no standalone
scheduler or device-enforcement claim is made. For admission security, keep the current
authorization model and document these accepted prototype limits: optional
TLS/bearer auth, named callers with tenant allow-lists/per-lease ownership,
tenant-scoped `/status`, disclosure minimization, the shared-token `default`
superuser compatibility path, 1 MiB body limit/timeouts, bounded operations and
readiness, and an optional append-only audit log. mTLS client-certificate
identity, per-client rate limiting, per-node token scope, and tamper-evident or
signed audit remain outside this prototype scope; deployments are expected to use
a trusted network or authenticating proxy, external network/rate controls, and an
external log pipeline. No external security certification is claimed (G-10/G-33
limitations).

**Alternatives.**

- Add a standalone custom-scheduler binary and real-cluster Eviction conformance
  now: rejected for this scope; it adds a new deployment/release artifact and
  needs a cluster run while device enforcement would still belong to the DRA
  path. The implemented local HTTP Eviction client stays a library hook rather
  than a deployment artifact.
- Move the Eviction HTTP adapter out of `pkg/preempt` into a separate adapter or
  integration module: considered, but the implemented adapter uses only the
  standard library, preserves `pkg/preempt`'s dependency-free contract, and is
  opt-in through `NewEvictionHook` without changing `Execute` defaults. A cluster
  conformance harness remains separate.
- Declare mTLS/rate-limit/tamper-evidence done by documentation alone: rejected;
  accepted limits stay explicit, and implementing them needs a design/RFC,
  compatibility decisions, and tests.
- Remove the shared-token compatibility path immediately: rejected for this scope
  because it is a documented existing deployment path; prefer named callers,
  migrate deployments first, and revisit removal in a breaking-change RFC.

**Consequences and open work.** Users must embed the adapter in kube-scheduler
and supply bind/eviction/completion hooks; real eviction callers can use the
local HTTP adapter or their own hook, but remote evictions accepted by the API
server are not undone by local transaction rollback. The service remains a
trusted-network/single-maintainer prototype and must not be presented as
hardened production auth. Local follow-ups still **not** done include a kind
custom-scheduler/Eviction harness and cluster conformance (fixture evidence only,
not real-cluster/GPU conformance), an optional per-client rate limiter with
tests, and optional mTLS identity mapping tests. The local HTTP Eviction client
with `httptest` coverage is present in `pkg/preempt` as a library hook; it is
not a kind or real-cluster test. Tamper-evident audit has
format/rotation/key-management implications and needs its own design rather
than a narrow local patch. G-100 stays open until the owner confirms the
boundary and any chosen follow-up.

### G-101: evidence upkeep rules and current open items

**Proposed boundary.** Treat frozen historical evidence as immutable:

1. Do not rewrite committed CSVs, hashes, or log excerpts to add metadata or
   update labels. Record provenance in an explicit note, and perform any refresh
   as a genuine new run with its own record.
2. A raw excerpt must name the fixture/version/date that produced it. When a page
   claim is newer than its excerpt (for example DRA Kubernetes 1.35 claim versus
   the historical 1.32 log), label the excerpt historical and mark the refresh as
   pending.
3. A deterministic experiment that claims byte-identical repeats should check in
   the repeat artifact with a pinned hash. If it is not checked in, the page
   states that gap instead of copying the current file as a fake repeat.
4. Future experiment CSVs (or sidecar metadata) should record source commit,
   date, and relevant environment/platform; wall-clock/latency measurements
   should continue to include Go/OS/architecture/CPU fields. Existing frozen CSVs
   stay byte-identical.
5. Summary pages must point at the raw artifact or workflow log source and say
   when the text is only a summary/excerpt.

**Alternatives.**

- Rewrite old CSVs to add metadata columns, or copy a CSV as its repeat: rejected;
  it breaks frozen hashes/tests and fabricates provenance.
- Leave an unlabeled old excerpt under a new-version claim: rejected as
  misleading; labeling it historical plus a genuine refresh is required.
- Invent or transcribe 1.35 numbers without a real run: rejected; no evidence
  may be fabricated.

**Consequences and open work.** The current evidence pages can carry honest notes
without changing data, but G-101 cannot close until genuine artifacts exist.
Local follow-ups already applied in this branch are note-only: provenance notes
were added to `evidence/README.md`, `evidence/dense-capacity.md`,
`evidence/dense-sensitivity.md`, `evidence/dra-conformance.md`,
`evidence/observability-live.md`, and the methodology page; frozen CSV bytes and
hashes, log-excerpt numbers, tests, and code are unchanged. Still open: refresh
the DRA 1.35 raw-log excerpt from a reproducible single/two-node kind run; add
checked-in dense repeat CSV artifacts from a genuine rerun; add commit/date/
environment fields or sidecars for future CSV output; and retain a durable raw
observability log snapshot or artifact reference policy.

## Consequences

- G-98 through G-101 remain `open`; this ADR is a proposed scope record, not
  closure evidence. The owner must confirm the choices before they become
  accepted decisions, and any selected local follow-ups must land with their own
  tests/evidence.
- The default scheduling, admission, and release behavior is unchanged; the
  design records now say explicitly what is a library, what is planner-only, what
  is a framework adapter boundary, and what evidence is historical or pending.
- This ADR does not claim HA, real-cluster conformance, GPU/MIG behavior,
  registry deployment, upstream wins, or security certification, and it does not
  change the owner-gated gaps.
