# Contribution and closure: narrow mechanism, evidence, and boundaries

> Status: stable synthesis; last updated: 2026-12-31.

The narrow contribution is the conjunction of a binding-time
declared-versus-measured gate and an evidence-gated terminal-occupancy lease
for the same GPU card. The repository integrates that mechanism in a reference
implementation, records deterministic checks, and states the boundaries. It is
not a new scheduling algorithm, not a machine-checked proof, and not a
same-workload win over an upstream scheduler.

## Contribution, non-claims, evidence, gaps, and falsification

| Area | Contribution | Not claimed | Evidence | Gap | Falsifiable condition |
|---|---|---|---|---|---|
| Measured gate before bind | A card is rejected when measured telemetry is missing, stale, or later than the decision clock, or when measured free memory minus the margin is below the request; declared hard constraints are checked separately and a score cannot change eligibility | Not a new placement or scheduling algorithm; not first identification of the problem; not an optimality, fairness, or makespan result; not a same-workload win over Volcano, Kueue, KAI, or HAMi | Contract C1 in [`formal-contract.md`](formal-contract.md); `pkg/reconcile.Gate`, `pkg/feasibility.Checker`, admission and extender tests; active-loop `telemetry_freshness` and `lease_feed_outage_fail_closed`; kind `webhook_gate_injection`, `strict_lease_rejection`, `admission_outage_fail_closed` | Native Linux single-GPU run is unrun; real DCGM or Prometheus telemetry is owner-gated; hidden slice occupancy is fail-open without the opt-in measured-slice channel; forged telemetry is outside the model | A fresh sample within max age whose measured free minus margin is below the request is admitted, a stale or future sample is admitted, or a score overrides a hard rejection |
| Evidence-gated terminal occupancy | Every active occupancy has an immutable lease identity; terminal transition requires Pod-gone plus independent device release, capacity returns exactly once, a terminal lease cannot be reused or resurrected, and restart preserves occupancy and terminal evidence | Not out-of-memory prevention proof; not production deployment or high availability; not a real kubelet or GPU device-release measurement; not a claim that a timer-only baseline is the production default | Contract C2 and C3 in [`formal-contract.md`](formal-contract.md); `pkg/lease`, `pkg/leaseagent`, observer and gate-controller tests; active-loop `pod_delete_without_device_release`, `evidence_validation`, `journal_restart`, `leaseagent_terminal_evidence`; active-faults matrix; kind `terminal_evidence_gate`, `capacity_reuse`, `observer_hydration_after_pod_gone`, `finalizer_stuck_pod_keeps_lease`; WSL2 platform-limited archive | Native Linux claim-grade run is unrun; single-writer file journal and no HA; multi-node, DRA, and MIG are frozen; the default-off read-only panel is an operator view without cluster owner validation; WDDM and WSL2 are negative platforms; active-loop and kind device release use synthetic or card-baseline evidence | An active lease terminalizes without both Pod-gone and device-release evidence, capacity is returned twice or reused while the device is held, stale telemetry activates a pending lease, a live lease leaks across restart, or a finalizer-stuck Pod releases capacity |
| Contract, reference implementation, and deterministic evidence | Contract C1 to C5, assumptions A1 to A7, bounded models, concrete refinement traces, a closure matrix, and hash-pinned active artifacts connect rules to production functions | Not a Coq, Lean, TLA+, or Alloy proof; not model checking of production code; not empirical native evidence; not a shipped scheduler or certified supply chain | [`formal-contract.md`](formal-contract.md), [`proof-obligations.md`](proof-obligations.md), bounded models v1 to v7, refinement v1 to v4, closure matrix, active-contract-model, active-loop, active-faults, kind functional wiring; canonical matrix in [`docs/scope.md`](../scope.md#evidence-boundary) | Bounded models enumerate finite abstractions; synthetic and kind results do not satisfy claim-grade; paper numbers require registered native Linux artifacts | A model or refinement check accepts a trace that violates a contract rule, a frozen artifact does not reproduce its pinned digest, or a documented number is not reproducible by its command |

## Explicit non-claims

- **Not a new scheduling algorithm.** Placement and scoring are deterministic
  heuristics. No optimality, makespan, or fairness improvement is claimed. The
  nearest work already identifies accounting-gap and
  allocation-reinterpretation problems; see
  [`related-work.md`](../comparisons/related-work.md).
- **Not an upstream win.** No same-workload comparison has run; the protocol
  exists and the result table is empty. See
  [`upstream.md`](../comparisons/upstream.md).
- **Not out-of-memory proven.** The Windows/WDDM collect run and both
  WDDM/WSL2 touch probes produced no actual allocation failure. The native
  Linux single-GPU claim-grade run is owner-gated and unrun; see
  [`experiments/single-node/RESULTS.md`](../../experiments/single-node/RESULTS.md)
  and [negative-results.md](negative-results.md).
- **Not a production system.** No multi-node, MIG, DRA, high-availability,
  registry-publication, supply-chain-certification, or active-loop console
  panel claim is made. The full boundary ledger is
  [open-boundaries.md](open-boundaries.md).

## Executable evidence classes

Each class keeps its own claim level. The canonical matrix is
[`docs/scope.md`](../scope.md#evidence-boundary); the hop mapping is
[closed-loop-trace.md](closed-loop-trace.md).

| Class | Artifacts and commands | What it establishes | Limit |
|---|---|---|---|
| Deterministic core and bounded model | `experiments/active-contract-model`; `bash hack/verify-active.sh`, `go test ./experiments/active-contract-model`, `make demo` | Contract rules, conformance and refinement witnesses, fuzz and concurrency checks, loopback active path, reference simulation | Finite abstract check plus refinement tests; not a proof and not empirical evidence |
| Deterministic synthetic active loop | `experiments/active-loop/active-loop.csv` and `summary.txt`; `go test ./experiments/active-loop`, `go run ./experiments/active-loop` | Production admission, lease, journal, extender, and leaseagent wiring with a fake clock, synthetic scheduler driver, and synthetic observer/device-release source; `rows=500`, `checks=500`, `failures=0`; matched freshness, fresh activation, and named callers across arms | Functional wiring and accounting only; not claim-grade out-of-memory evidence; no wall-clock, scheduler, kubelet, driver, or GPU claim |
| Deterministic active failure matrix | `experiments/active-faults`; `go test ./experiments/active-faults` | Production active lease and admission fail-closed behavior for read-only journal directory, corrupt journal tail, busy writer lock, clock rollback, backup and restore, compaction, and restart recovery; 7 scenarios, 84 checks, 0 failures | Local deterministic fault injection only; no GPU, real crash, power loss, filesystem failure, or claim-grade claim |
| Kind functional wiring | `test/e2e/active-loop/run.sh`; required CI job `kind active-loop chart` | Packaged Helm `activeLoop` chart with admission persistent journal, strict extender, gate controller webhook, observer, collector, and shared fixture on one kind node with synthetic telemetry and device-release snapshots; 20 scenarios | Functional wiring only; no GPU, no real device release, not claim-grade, and not paper input |
| WSL2 platform-limited | `experiments/single-node/platform-limited/wsl2-20261229`; `bash hack/verify-active-evidence.sh` | Lease reserve, bind-before-activate, evidence-gated release, and capacity accounting on WSL2; k3s smoke stage status in the frozen archive | `claim_grade=false`; not active evidence or paper input; raw preflight and k3s smoke logs were not kept |
| Native Linux claim-grade | Unrun; output exists only after an owner-gated run through `experiments/single-node/env/run_native_linux.sh` or `run_native_closed_loop.sh` | Would establish claim-grade measured-gate and evidence-gated lease behavior and the production closed-loop deployment phase on a native Linux single-GPU host | Requires recorded approval, separate reviewer handoff, clean tracked and untracked source, hashes, sanitized transcripts, exact criteria, and registered checksums; no run completed |

Synthetic active-loop, deterministic-fault, kind, and platform-limited results
do not upgrade to claim-grade. Any deterministic state-machine checks added
under `experiments/` remain deterministic contract evidence.

## Remaining gaps

The detailed boundary ledger is [open-boundaries.md](open-boundaries.md). The
short list is:

- **Native Linux claim-grade OOM and closed-loop:** unrun. Owner approval,
  separate reviewer handoff, clean source, preflight ordering, sanitized
  transcripts, real telemetry and device release, exact criteria, and external
  checksum pin are required.
- **Upstream comparison:** protocol and scorer exist, result table empty, no
  run.
- **High availability and etcd:** active loop is single-writer and non-HA;
  owner-cluster two-replica validation, shared audit, and backup and restore
  are unrun.
- **Multi-node, DRA, and MIG:** frozen by scope; DRA kind conformance uses
  synthetic devices.
- **Read-only panel and console:** the legacy console stays frozen; the
  default-off `panel` subcommand provides GET-only local and optional chart
  visibility, without owner-approved cluster validation, OIDC, or tenancy.
- **Real per-allocation device release:** card-baseline evidence only; an
  allocator source or per-allocation probe needs a separate design and run.
- **Registry publication and supply-chain certification:** owner-gated
  engineering work; no published digest or certification is claimed.

The systems-venue publication gate requires the claim-grade native Linux
single-GPU measured-gate and evidence-gated lease run, deployable active-loop
validation (packaged image build, Helm `activeLoop` install, and kind
functional verification), and real single-node closed-loop deployment with
production components. The native claim-grade run remains owner-gated and
unrun; deterministic synthetic, kind, and platform-limited results do not
satisfy it.

## References

- [`docs/scope.md`](../scope.md): canonical scope, frozen areas, and evidence
  matrix.
- [`docs/architecture/formal-contract.md`](formal-contract.md) and
  [`docs/architecture/proof-obligations.md`](proof-obligations.md): contract,
  assumptions, and proof boundaries.
- [`docs/adr/0027-active-single-node-closed-loop.md`](../adr/0027-active-single-node-closed-loop.md),
  [`docs/adr/0028-closed-loop-evidence-and-recovery.md`](../adr/0028-closed-loop-evidence-and-recovery.md),
  [`docs/adr/0029-deployable-active-loop.md`](../adr/0029-deployable-active-loop.md),
  and [`docs/adr/0030-release-assurance-and-active-loop-hardening.md`](../adr/0030-release-assurance-and-active-loop-hardening.md):
  active-loop, evidence, deployment, and release boundaries.
- [`experiments/active-loop/README.md`](../../experiments/active-loop/README.md),
  [`experiments/active-faults/README.md`](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/main/experiments/active-faults/README.md),
  and [`test/e2e/active-loop/README.md`](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/main/test/e2e/active-loop/README.md):
  active experiment and functional-wiring boundaries.
- [`docs/architecture/closed-loop-trace.md`](closed-loop-trace.md),
  [`docs/architecture/open-boundaries.md`](open-boundaries.md), and
  [`docs/architecture/negative-results.md`](negative-results.md): hop mapping,
  external boundaries, and negative results.
- [`paper/main.tex`](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/main/paper/main.tex): thesis argument and results.

## Reproduce

```bash
go test ./test/provenance
go test -count=1 ./experiments/active-loop
go test -count=1 ./experiments/active-faults
bash hack/verify-active-docs.sh
bash hack/verify-active-evidence.sh
```
