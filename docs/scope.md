# Project scope

> Status: active scope ｜ Last updated: 2026-12-30

This repository is a research prototype for one narrow question: on a shared
GPU card, can a binding-time decision use fresh measured memory instead of the
declared request alone, and can every occupancy end with a single, evidence-
backed terminal transition?

The thesis first target is a defensible single-node prototype. The repository
is not a production scheduler and does not claim multi-node, MIG isolation,
high availability, or a win over an upstream scheduler.

## Active contract

Two properties define the active scope.

1. **Measured gate before bind.** A card is rejected when the measured sample
   is missing, stale, or later than the decision clock, or when measured free
   memory minus the margin is below the pod request. Feasibility checks the
   declared hard constraints. A score never changes eligibility.
2. **Terminal occupancy.** Every bind or reservation has an immutable lease
   identity. An active lease ends only after the pod is gone and the device is
   released; capacity is returned exactly once and a terminal lease cannot be
   reused or resurrected.

On the active CLI path, `extender` rejects a disabled gate and a non-positive
max age; `serve` requires fresh telemetry, rejects request-supplied cards,
requires named callers with at least one non-observer creator and one
`evidence_observer`, requires a bound non-empty `pod_uid` for active admission
and activation, records the authenticated observer as `observed_by`, and
requires Pod-gone plus device-release evidence with matching identity before an
active lease terminalizes; active leases are not timer-reclaimed. The active
path rejects open/shared-token authentication; legacy `NewHandler`/`OpenStore`
compatibility paths retain reduced enforcement and are outside the active
claim. `recover` requires a positive max age and a fresh snapshot, an active
store open persists the strict terminal-evidence and active identity policies
when an existing journal holds active leases, and library compatibility entry
points with reduced enforcement are frozen historical material.

The supported deployment is a single node with one GPU. The single-node
integration uses a fresh telemetry snapshot, the standard kube-scheduler
extender filter path, and one admission authority for lease state. The
reference simulator remains a deterministic way to test the same core
packages.

An opt-in single-node closed-loop mode is defined in
[ADR 0027](adr/0027-active-single-node-closed-loop.md). A read-only named
caller may read `/status` and `/live-leases`; the active extender can overlay
live leases with `lease.EffectiveCard` and, with `-require-lease`, reject GPU
Pods that lack a matching lease or fail closed when the lease feed is
unavailable. The `plugins/kube-scheduler/cmd/lease-gate-controller` command
reserves, binds, and activates a lease before removing the
`gpu-reconcile/lease-bound` scheduling gate, optionally injecting that gate
through a mutating webhook. A dedicated observer role uses a separate
`evidence_observer` credential and both Pod-gone and independent
device-release observations. This mode remains one node, one GPU, non-DRA, and
does not change the default gate-only behavior or the native Linux claim-grade
boundary.

Required CI runs root `golangci-lint`, validates the active package list in
`hack/active-packages.txt` (every entry must exist and contain Go files, and a
new entry is picked up by `hack/verify-active.sh`), the active loopback smoke,
the single-node protocol tests, the single-node environment runner self-tests,
the result hashes with pinned manifests and raw-row cross-checks, renderer
tests, generated paper numbers, the observability and dashboard static tests,
the observability asset checks and Prometheus rule unit tests, provenance
status/navigation locks, the kube-scheduler plugin module (untagged and `k8s`
tag), DRA driver module, and etcd backend unit tests, shell syntax for all
tracked shell scripts, and lightweight naming, sensitive, link, and docs
checks. Historical experiment reproduction, real etcd integration, and the
broader historical asset checks run in a non-required historical job.

## Frozen areas

The following areas remain in the repository for history, but are outside the
active claim, default path, supported deployment, and required CI. They are
not deleted until a separate cleanup decision.

| Area | Examples | Reason |
|---|---|---|
| Policy experiments | fairness ledger, CUSUM and trust gates, topology scoring | Orthogonal policy questions; the ledger has a negative wiring result |
| Batch scheduling | gang placement, preemption planning, reservations and holds, notifications | A second product built above the active contract |
| Production control plane | operator console, MCP server, runtime configuration UI, HA etcd, audit backup | Not needed to validate the thesis claim on one node |
| Device integrations | DRA fixture driver, partition planner, provider profile, device ownership maps | Synthetic device paths do not test the active single-node claim |
| Optional scheduler adapter | `plugins/kube-scheduler` local/direct lease lifecycle, reservation controller | The legacy adapter/reservation paths remain outside the default single-node claim; the `lease-gate-controller` and observer role implement the opt-in ADR 0027 closed loop and are covered by the required module checks |
| Release operations | registry images, supply-chain hardening, multi-mode Helm and Kustomize parity | Deployment maturity after the core and evidence are settled |

## Active documents

Only these files define current claims and status:

- `README.md` and `README.zh-CN.md`: entry point and shortest path to the claim.
- `docs/architecture/first-principles.md`: problem and failure model.
- `docs/architecture/formal-contract.md`: contract, assumptions, and limits.
- `experiments/README.md`, `experiments/active-loop/README.md`,
  `experiments/active-load/README.md`, `experiments/active-faults/README.md`,
  and `test/e2e/active-loop/README.md`: experiment inventory, loopback load
  boundary, failure-matrix boundary, and functional-wiring boundaries.
- `experiments/single-node/README.md` and `RESULTS.md`: preregistered
  single-node protocol, including the native closed-loop deployment phase, and
  the first collect run.
- `docs/adr/0027-active-single-node-closed-loop.md` and
  `docs/adr/0028-closed-loop-evidence-and-recovery.md`: opt-in closed-loop
  architecture, ordered evidence, recovery, and strict-path boundary.
- `paper/main.tex`: thesis argument and results.

Other architecture reviews, gap registers, roadmaps, ADRs, and evidence pages
are historical records. They must not be used as current status or as new
claims. One status page replaces the previous parallel status tables.

## Evidence boundary

Each evidence class has a distinct claim level. This matrix is the canonical
boundary; the experiment READMEs and paper point here.

| Evidence class | Command and artifacts | What it establishes | Claim grade and limits |
|---|---|---|---|
| Deterministic core and bounded model | `bash hack/verify-active.sh`, `go test ./experiments/active-contract-model`, `make demo` | C1-C3 rules, production conformance and refinement witnesses, fuzz/concurrency checks, loopback active path, reference simulation | Contract-level only. The bounded model is a finite abstract check plus refinement tests, not a proof; simulation is not empirical evidence |
| Deterministic synthetic active loop | `go test ./experiments/active-loop`; CSV and summary pinned beside the runner | Production admission, lease, and journal accounting with a fake clock, synthetic scheduler driver, and synthetic observer/device-release source | Functional wiring and accounting only. Not claim-grade out-of-memory evidence; no wall-clock, scheduler, kubelet, driver, or GPU claim |
| Deterministic active failure matrix | `go test ./experiments/active-faults`; CSV and summary pinned beside the runner | Production active lease and admission fail-closed behavior for read-only journal directory, truncated or corrupt journal tail, busy writer lock, clock rollback, backup/restore, compaction, and restart recovery | Local deterministic fault injection only. No GPU, real crash, power loss, filesystem failure, scheduler, kubelet, or claim-grade claim |
| Active loopback load and soak | `make load-active`, `make load-active-soak`, and `go test ./experiments/active-load` | Concurrent production active admission HTTP traffic over a real file journal with compaction, restart, lease ID bounds, and descriptive latency, throughput, journal, memory, and descriptor metrics | Timing and loopback only. Host-dependent, no absolute latency threshold, no GPU, scheduler, kubelet, driver, or claim-grade claim |
| Kind functional wiring | `bash test/e2e/active-loop/run.sh`; required `ci` job `kind active-loop chart` and scheduled `.github/workflows/active-loop-e2e.yml` | Packaged Helm `activeLoop` chart with admission persistent journal, strict extender, lease-gate controller webhook, observer, collector, and shared telemetry fixture on one kind node with synthetic telemetry and device-release snapshots | Functional wiring only. No GPU, no real device release, not claim-grade out-of-memory evidence, and not paper input |
| WSL2 platform-limited | `python3 experiments/single-node/harness.py lease --output-dir <platform-limited path>`; frozen `platform-limited/wsl2-20261229` with external pins | Lease reserve, bind-before-activate, evidence-gated release, and capacity accounting on WSL2; k3s smoke stage status in the frozen archive | `claim_grade=false`, `evidence_scope=platform-limited-wsl2`. Not active evidence, not in `results/` or `manifest_pins`, and no active paper numbers. The 2026-12-29 archive did not keep raw preflight or k3s smoke logs, so those stages are not independently auditable; future WSL/native runs archive sanitized transcripts |
| Native Linux owner-gated | `bash experiments/single-node/env/run_native_linux.sh` (collect, cluster) and `bash experiments/single-node/env/run_native_closed_loop.sh` (production closed-loop deployment) | Claim-grade measured-gate and evidence-gated lease protocol, and the pre-registered production closed-loop deployment phase, only on a native Linux single-GPU host | Requires fresh `SHA256SUMS` registration and external pin after a completed run. No native Linux run has completed: V1 and touch probes are negative platform results; collect, cluster, and closed-loop phases remain unrun. WSL2 and Windows outputs never qualify |

The bounded active model is a finite abstract check, not a proof; its README
maps each modeled rule to production functions and to `active_conformance_test.go`
tests in `pkg/reconcile`, `pkg/lease`, and `pkg/admission`. The model is cited
only together with those refinement tests and the single-node evidence boundary.
A systems-venue publication gate requires the claim-grade native Linux
single-GPU measured-gate and evidence-gated lease run plus real single-node
closed-loop deployment validation with production components; deterministic
synthetic, kind functional wiring, and platform-limited results do not satisfy
that gate and remain owner-gated inputs.

Single-node result directories are checked by pinned `SHA256SUMS` digests and
an exact file-set rule; V1 decisions, cells, and summary are recomputed from
`raw_measurements.csv`. Frozen V1/V2 results predate commit/tree provenance and
are explicitly legacy/unrecorded; new native Linux runs must record provenance.
The renderer fails closed for invalid platforms, missing provenance, or failed
criteria. Future native and WSL runners archive sanitized stage transcripts
under `transcripts/`; the frozen `wsl2-20261229` archive remains non-auditable
because its raw preflight and k3s smoke logs were never kept. See
`experiments/single-node/RESULTS.md` for the evidence erratum and negative-result
metrics.

The single-node harness also provides a lease-only command for platform-limited
WSL2 functional checks. It runs only the 10 paired lease trials, writes no gate
grid, and records `mode: "lease-only"`, `claim_grade: false`, and
`evidence_scope: "platform-limited-wsl2"` (or the matching non-native class).
Such output belongs under `experiments/single-node/platform-limited/`, is not
active evidence, must not be placed under `results/`, must not be added to
`manifest_pins`, and must not supply active paper numbers. A 2026-12-29 WSL2
run recorded functional k3s smoke and lease-only checks there with
`claim_grade: false`; its raw preflight and k3s smoke logs were not archived,
so only stage status is recorded. It does not change the claim-grade boundary.

The first collect run (2026-12-28, RTX 4060 Laptop, Windows/WDDM) found no
actual allocation failures: declared-only admitted 12 measured-shortfall
requests and every grid allocation succeeded; the gate at a 512 MiB margin
rejected 21 allocations that succeeded in that test. This is a negative
platform result and limits the claim; see
`experiments/single-node/RESULTS.md`. A later touched-page probe on both
Windows/WDDM and WSL2 still overcommitted and produced no actual failure
(the touch amendment was registered on 2026-12-28 before those probes; the
cluster startup-failure criteria were registered on 2026-12-29 before any
cluster run), so the claim-grade failure experiment requires a native Linux
single-GPU host. The cluster lease harness is prepared with named owner/observer
callers and a bind-before-activate Pod UID flow, but the cluster phase and
native Linux run remain unrun. The default HTTP extender applies the measured
gate only and never creates a lease; the opt-in ADR 0027 closed-loop mode adds
live-lease overlay, strict lease matching, a scheduling-gate controller, and
an independent observer, tested through deterministic synthetic and component
flows. The kind active-loop smoke (`test/e2e/active-loop/run.sh`) also
exercises the production scheduler, gate controller, and observer with
synthetic telemetry and device-release snapshots; it is functional wiring
evidence only. The native Linux closed-loop deployment phase is pre-registered
in `experiments/single-node/README.md`, but it is owner-gated and unrun; it
would use production components and real node telemetry. The optional
`plugins/kube-scheduler` adapter also has a code-level Reserve/PreBind/Bind
handoff test (`TestActiveRemoteAdapterClosedLoopLifecycle`), but none of these
paths is the claim-grade native Linux deployment result.

Synthetic results show that the mechanism behaves as specified under the
model's assumptions. They do not establish fleet behavior, production
throughput, or improvement over another scheduler. Results from frozen
experiments are not active evidence unless they are regenerated by an active
command and linked from the results page.
