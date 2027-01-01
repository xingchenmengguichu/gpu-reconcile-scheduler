# Contributions, invariants, and evidence map

Status: active engineering evidence map; last updated: 2027-01-02.
This page consolidates six repository contributions into one
principle-invariant-implementation-test-boundary view. It is not a claim of
first discovery, machine-checked proof, production deployment, or same-workload
performance advantage. The defensible contribution is the combination of
mechanisms, deterministic verification discipline, auditable security
boundaries, and explicit failure honesty.

## Six contributions at a glance

| Contribution | Design principle | Core code | Deterministic evidence | Boundary |
|---|---|---|---|---|
| Reconcile-first virtual catalog | Declared, measured, and lease views stay separate; a fresh feasible card is required before bind | `pkg/catalog`, `pkg/reconcile`, `pkg/admission/readonly.go`, `internal/panel` | `experiments/active-catalog` (5 scenarios, 153 checks, CSV SHA-256 `a559360a985b81e8db2dc7a7b26dd67a2ca5599c4d3dd61c0b1e28e58b1f62e3`); `experiments/active-optimization` duplicate-index arm | Deterministic model and local read-only projection only; no live telemetry adapter or production catalog service |
| Evidence-gated five-state lifecycle | Identity is immutable; terminal states absorb; Pod-gone and device-release evidence precedes active terminalization; capacity returns once | `pkg/lease`, `pkg/execute`, `pkg/admission`, `pkg/leaseagent` | `experiments/active-lifecycle` (7 scenarios, 270 checks, CSV SHA-256 `617e9637ad1d29f24066c52d3058ff122b8f9a1afb4622537a69a2bc911b0707`); `experiments/active-multicard` (6 scenarios, 545 checks, CSV SHA-256 `0cbfa665eb7ab8d79a9a015cfe690ec2ecc9f4a02871e612e7ab61f76e73e281`); `experiments/active-faults` (7 scenarios, 84 checks) | Synthetic/loopback/kind wiring only; no real OOM, native Linux claim-grade, real DRA/MIG, or hardware device release |
| Capacity/quota ledger and fencing | Double-entry balance is conserved; idempotency replays safely; epoch and plan versions fence stale mutations | `pkg/capacityledger`, `pkg/regionalplan` | `experiments/active-capacity-ledger` (6 scenarios, 288 checks, CSV SHA-256 `8a42b904747b00630dce1d02de1d067bab9245ee49632347d21701efd136402a`); `experiments/active-regional-plan` (5 scenarios, 174 checks, CSV SHA-256 `1488aa41e995091a200d06ba09fff01c38b4a9982782bd36ea8b561cb8aa7545`) | In-memory libraries only; ADR 0038 storage/controller contract remains Proposed; no database, transport, or multi-cluster deployment |
| PD role-group pairing and lifecycle | Paired roles use distinct cards; partial failure keeps group capacity held; terminal release needs whole-group evidence | `pkg/roleplacement` | `experiments/active-role-placement` (4 scenarios, 135 checks, CSV SHA-256 `e61f88cfb05ee03c91afde6a717f1074935726a8f0a05d7c01208caf19569e2d`); `experiments/active-lifecycle` role-group arm | Deterministic placement/lifecycle model only; no inference runtime, KV router, or PD performance claim |
| Regional plan delivery and convergence | Region-local authority owns leases; plans carry epoch fencing; duplicate/lost results compensate and converge | `pkg/regionalplan`, `pkg/capacityledger` | `experiments/active-regional-plan` (5 scenarios, 174 checks, fixed hash above) | In-memory model only; no deployed controller, network protocol, or multi-region claim |
| Auditable security and notification boundary | Data views are read-only; one narrow authenticated confirmation write; deterministic QR carries only an opaque handle; audit and policy fail closed | `pkg/qr`, `pkg/notify`, `internal/panel`, `internal/cli/alerts.go`, `internal/operations`, `pkg/filelock` | `pkg/qr` golden matrix/SVG/PNG hashes; `pkg/notify` and `internal/panel` race tests; `internal/cli` audit/QR/dispatch tests; `hack/verify-qr-decode.py`; `hack/verify-cross-process-locks.py`; dashboards/browser check | Local single-host RBAC, advisory locks, dry-run/fake delivery; real Feishu send skipped without owner secret; no OIDC, multi-tenant gateway, or distributed state |

## Control loop and state machine

```text
 declared view ---+
 measured view ---+--> catalog reconcile --> measured gate (fresh/margin) --> placement/lease
 lease overlay ---+           |                        |                              |
                              v                        v                              v
                     conflicts/gaps/       reject stale/future/short      immutable identity + 5 states
                     differences                     |                     pending -> active -> terminal
                                                                          terminal requires Pod-gone +
                                                                          device-release evidence
```

| State | Allowed next states | Key invariant |
|---|---|---|
| `pending` | `active`, `released`, `expired`, `failed` | Bound pending lease is not timer-reclaimed; identity cannot change |
| `active` | `released`, `failed` | Occupies capacity until Pod-gone and device-release evidence; no timer reclaim |
| `released` | none | Terminal; capacity returned exactly once |
| `expired` | none | Terminal; no later bind activation |
| `failed` | none | Terminal; capacity conserved and audit preserved |

## Invariants and proof obligations

| Obligation | Invariant | Executable evidence | Proof status |
|---|---|---|---|
| C1 binding-time safety | Admitted bind requires fresh measured sample and `free - margin >= request`; feasibility and gate both hold; score cannot override | `pkg/reconcile`, `pkg/extender`, `pkg/admission` conformance tests; `active-catalog` | Assumption-conditional proof sketch in [formal-contract](formal-contract.md); not machine-checked |
| C2 allocation non-reinterpretation | Snapshot/replay cannot rewrite allocation identity or free committed capacity; terminal states cannot resurrect | `pkg/lease`, `pkg/admission` restore/replay/idempotency tests; `active-lifecycle` transition matrix | Proof sketch plus exhaustive finite matrices; not machine-checked |
| C3 terminal occupancy and conservation | Terminal state absorbing; one terminal transition; capacity returned once; active terminalization requires complete evidence | `pkg/lease`, `pkg/execute`, `pkg/admission` evidence/identity tests; `active-lifecycle` evidence gate, concurrent terminal, multicard, DRA rollback | Proof sketch plus bounded model and concurrency tests; no real hardware evidence |
| Ledger conservation and fencing | Each transaction balances; replay is idempotent; stale epoch/plan rejected; quota and card balances reconcile | `pkg/capacityledger` property/race tests; `active-capacity-ledger`; `active-regional-plan` | Deterministic model only; no durable-store proof |
| Group hold/compensate | Group members occupy distinct cards; partial failure holds capacity; group release requires evidence or approved compensation | `pkg/roleplacement`; `active-role-placement`; `active-lifecycle` role-group arm | Deterministic model only |
| Operator containment | Minute: only `POST /alerts/confirm` writes; requires RBAC by default; CSRF/origin/role/rate limit; audit; fail-closed locks; QR contains opaque handle only | `internal/panel` tests, browser regression, `hack/verify-cross-process-locks.py`, `hack/verify-qr-decode.py` | Local engineering tests only; proxy/TLS and multi-host state remain deployment/owner tasks |

## Failure mode matrix

| Failure mode | Expected behavior | Evidence | Remaining risk |
|---|---|---|---|
| Missing/stale/future telemetry | Reject gate; no bind or lease activation | Gate/refresh tests; `active-faults` | Real clock skew and telemetry source quality need target-host validation |
| Duplicate or conflicting catalog identity | Report conflict/difference; never silently pick one view as authoritative | `pkg/catalog` tests; `active-catalog`; optimization equivalence | Live input volume and retention are unmeasured |
| Crash or replay during lease transition | Restore journal fail-closed; replay idempotent; terminal stays terminal | `active-lifecycle` replay/restart/compaction; admission restart tests | Real storage/PVC failure and HA are unrun |
| Partial DRA claim or activation failure | Compensate/clean up; no partial occupancy or leaked capacity | `active-lifecycle` DRA rollback arms; `active-multicard`; synthetic kind spike | Real NVIDIA DRA/MIG and multi-card hardware remain owner-gated |
| Concurrent terminal completion | Exactly one transition consumes capacity; others observe terminal state | `active-lifecycle` concurrent terminal; race tests | Real observer attribution and device-release baselines need hardware validation |
| Concurrent CLI/panel file writes | Advisory lock serializes; reload-before-mutate; atomic `0600`; corrupt/lock failure fails closed | `pkg/notify` concurrency tests; operations concurrency tests; cross-process script | Not safe across hosts or broken network filesystems |
| QR generation/decoding error | Deterministic matrix/render hashes; oversize/invalid path rejected; local decode passes versions 6, 12, 14 | `pkg/qr` tests; CLI tests; `hack/verify-qr-decode.py` | QR rendering was not tested on physical scanners or camera conditions |
| Confirmation replay/expiry/role/CSRF/rate limit | Reject with documented status; audit; no state change on denial | Panel tests; browser regression; CLI tests | Real identity provider and internet-facing TLS deployment remain unvalidated |
| Alert storm / duplicate event / suppression | Policy suppresses within cooldown unless escalated; resolved clears; explicit confirmation bypasses automatic policy | `alert_policy` tests; CLI dispatch tests; cross-process script | Distributed suppression/rate limits are not implemented |
| Real delivery failure or misconfiguration | `FeishuSender` validates URL/allowlist/public IP, no redirects, redacted errors, local rate limits; live test skips without owner secret | Sender tests; real test skipped explicitly | One controlled real Feishu send remains pending owner secret injection |

## Evidence discipline and how to reproduce

All experiment numbers above come from fixed-seed runners with CSV and summary
files pinned by SHA-256 in package tests and README files. Run
`bash hack/verify-active.sh` for active formatting, vet, race tests, and
experiment guards; `bash hack/verify-active-evidence.sh` for evidence-class
guardrails; `python hack/verify-qr-decode.py` and
`python hack/verify-cross-process-locks.py` for local QR decode and
cross-process lock checks; and `make demo` for the deterministic simulator
reference output. Hardware, cluster, and Feishu results remain separate
owner-gated classes; see [open boundaries](open-boundaries.md),
[local testing](../operations/local-testing.md), and
[local GPU and Feishu validation](../operations/local-gpu-and-feishu-validation.md).
