# Roadmap

> **Historical record:** this page is now a short index. Current scope and status are defined by [Project scope](docs/scope.md) and [requirements traceability](docs/architecture/requirements-traceability.md). The detailed earlier roadmap is preserved in git history and the [requirements traceability archive](docs/architecture/requirements-traceability-archive.md).

## Current direction

- The claim stays narrow: one node, one GPU, OOM boundary, measured gate, and evidence-gated terminal lease (C1-C3).
- Active engineering scope is the Helm `activeLoop` installer, the four active-loop images, and packaged build, Helm, and kind functional verification.
- The next claim-grade step is the native Linux single-GPU run. It is owner-gated and unrun.
- Frozen areas stay historical until a new scope decision: policy experiments, reservation and batch paths, the operator console, DRA and MIG, multi-node, HA, and Kustomize.

## Milestones

| Date | Milestone | Record |
|---|---|---|
| 2026-12-17 | Earlier release and status snapshot | [Requirements traceability archive](docs/architecture/requirements-traceability-archive.md) and [CHANGELOG](CHANGELOG.md) |
| 2026-12-18 to 2026-12-22 | Local correctness, identity, closure, and evidence waves | [Requirements traceability archive](docs/architecture/requirements-traceability-archive.md), ADRs 0006-0026 |
| 2026-12-28 | First single-node collect run; negative platform result on Windows/WDDM | [Single-node results](experiments/single-node/RESULTS.md) |
| 2026-12-29 | Platform-limited WSL2 lease-only functional run (`claim_grade=false`) | [Platform-limited archive](experiments/single-node/platform-limited/README.md) |
| 2026-12-30 | Deployable active loop (ADR 0029), release assurance (ADR 0030), and v0.0.8 publication | [v0.0.8 release record](docs/operations/releases/v0.0.8.md) |
| Current | Native Linux claim-grade and closed-loop deployment phases owner-gated and unrun | [Project scope](docs/scope.md) |

## Where to follow the current plan

- [Project scope](docs/scope.md) and its [evidence matrix](docs/scope.md#evidence-boundary) define the active claim and evidence classes.
- [Requirements traceability](docs/architecture/requirements-traceability.md) maps C1-C3, active engineering scope, CI, and owner-gated boundaries.
- [Install on Kubernetes](docs/getting-started/install.md#active-loop-profile-activeloop) covers the supported `activeLoop` installer.
- [ADR 0029](docs/adr/0029-deployable-active-loop.md) and [ADR 0030](docs/adr/0030-release-assurance-and-active-loop-hardening.md) define active engineering and owner-gated release work.
- The [gap register](docs/operations/gap-register.md), [assessment](docs/architecture/assessment-2026-12.md), and [completion roadmap](docs/operations/completion-roadmap.md) remain historical records.

## Out of scope

- Replacing kube-scheduler.
- A raw throughput leaderboard.
- Claims about production clusters, real out-of-memory rates, or a same-workload win over Volcano, Kueue, KAI, or HAMi.
- Proprietary hardware or a closed telemetry format.
