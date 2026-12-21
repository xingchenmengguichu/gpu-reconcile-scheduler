# Claim boundaries

## Claim

This project is a research prototype. The evidence supports mechanism-level results under controlled conditions. It does not support a production, throughput, fleet, or head-to-head claim.

## Setup

The reference demonstrations come from deterministic scenarios in this
repository, run with `make demo` or a named
`go run ./cmd/gpu-reconcile-scheduler sim -scenario ...` command. Hardware,
protocol, and loopback claims each have their own bounded page in
[the evidence index](README.md).

A larger controlled matrix from an earlier research archive is not reproduced
in this repository and is not used as evidence here. The only hardware evidence
is a single-card anchor.

## Result

The project does not claim:

| Not claimed | Why |
|---|---|
| Raw throughput advantage | No same-workload throughput benchmark exists in this repository |
| Production readiness | In-memory library default; opt-in lease journal with same-host writer lock/revision guard, bounded operation timeouts, `recover`, `recover -watch`, and the single-writer `serve` admission API with caller identity, idempotency, bounded audit log with optional gzip rotation, local adapter completion/reclaim helpers, client/adapter lease delegation, offline backup/restore, Helm/kustomize PVC modes, and dashboard panels; opt-in etcd backend/`serve-etcd`/Helm render/direct adapter modes have local tests only; optional single-writer reservation-controller with render-tested Helm component and synthetic kind reservation-path evidence (run 50708508718); synthetic live-stack observability evidence exists; no owner-cluster etcd two-replica validation, validated HA, upgrade story, real-cluster conformance, or device enforcement |
| Validation on a real multi-node GPU cluster | Single-card anchor and two-node kind DRA fixture; no real multi-node GPU |
| Real OOM prevention measured on hardware | Real OOM cannot be measured on the single-card platform |
| A same-workload win over Volcano, Kueue, KAI, or HAMi | No head-to-head run; [upstream.md](../docs/comparisons/upstream.md) compares mechanisms only |
| Generalization across GPU models, drivers, or sharing forms | One platform in the anchor |
| General fairness for arbitrary workloads | Fixed targets and arrivals in the ledger demo |
| Security certification | No attack suite or security audit is shipped |
| Compatibility with another scheduler or device plugin | No integration test or support statement |

What the project does claim:

| Claimed | Evidence |
|---|---|
| A pre-bind gate rejects a declared-fit placement the measurement cannot satisfy | [reconcile-gate.md](reconcile-gate.md) |
| Declared free memory overstates measured free memory by `1088 + H` MiB on the anchor | [real-gap-anchor.md](real-gap-anchor.md) |
| Measured load in the score changes sensitive-pod placement in the reference demo | [interference-placement.md](interference-placement.md) |
| A five-state lease with reclaim ends an idle occupancy in the reference demo | [idle-reclaim.md](idle-reclaim.md) |
| A cumulative ledger reduces share deviation in the reference demo | [governance-ledger.md](governance-ledger.md) |
| The DRA driver registers with kubelet, publishes ResourceSlices, writes CDI specs, and recovers prepared claims on single/two-node kind with synthetic devices | [dra-conformance.md](dra-conformance.md) |
| The optional single-writer reservation-controller creates exact claims/Pods for reservations, adopts/replays after a crash, cancels active work through Pod deletion plus unprepare wait, and blocks quarantined device reuse; chart render fixtures cover its deployment guards | [reservation-runtime-local.md](reservation-runtime-local.md), [reservation-controller-local.md](reservation-controller-local.md), [dra-preallocation-local.md](dra-preallocation-local.md); synthetic kind run 50708508718 |
| Dense light-edge sweeps report declared-only vs gated admission and their sensitivity/capacity negative results | [dense-packing.md](dense-packing.md), [dense-sensitivity.md](dense-sensitivity.md), [dense-capacity.md](dense-capacity.md) |
| A 1,000-pod deterministic replay is pinned; the declared path records failed startup attempts | [trace-replay.md](trace-replay.md) |
| The single-card re-measurement has a stable `1089 + H` gap; eight 256 MiB holds measure 2,749 MiB | [real-gap-remeasurement.md](real-gap-remeasurement.md), [small-pod-anchor.md](small-pod-anchor.md) |
| A cross-channel check rejects forged telemetry | **Not claimed**; the opt-in `pkg/trust` library exists, but it is not in the default gate/extender and collusion or in-tolerance false reports are not detected |
| A 16-worker loopback admission load completes the mixed lifecycle with zero errors, released journal leases, and a valid rotated audit chain | [admission-load.md](admission-load.md); single-host synthetic probe, not a production soak or latency SLO |
| An in-process admission restart preserves 8 live leases across restart 1, completes 64 pods with zero errors across two restarts, and reopens released leases plus a valid audit chain | [admission-restart.md](admission-restart.md); synthetic single-host loopback with in-process restarts, not an OS crash, power-loss, soak, or HA test |
| A local single-node k3s smoke on one real GPU exercises time-slicing (4 replicas), collector push, extender admit/reject, and the optional admission lifecycle | [k3s-gpu-smoke.md](k3s-gpu-smoke.md); WSL2 local engineering smoke, not a real-cluster, MIG, real-OOM, multi-node, or HA result |

## Boundary

Absence of a claim is not proof that another system lacks the mechanism. Absence of a failure in the demo is not proof that the failure cannot happen. A new platform, a new workload, or a new attack invalidates the relevant boundary until it is re-measured.

A claim that is not on this page is not supported. Add a page before adding a sentence to the README.

## Reproduce

```bash
make demo
```

Then read each evidence page for its scenario command and expected output. A page without a reproduce command is not evidence.
