# Glossary

Terms used in the code, the evidence pages, and the comparisons.

| Term | Meaning |
|---|---|
| Admission | The decision that a pod may bind to a card. The gate, feasibility check, and score all contribute. |
| Atomic bind | A bind that either places the whole request or leaves the card unchanged. A partial bind is a defect. |
| Audit event | A record of a scheduling or lease transition. Used to reconstruct a decision. |
| Controlled scenario | A deterministic simulator input with fixed cards and pods. It reproduces a mechanism, not a production workload. |
| Cross-channel trust | Opt-in consistency checks in `pkg/trust` over source, timestamp, memory sum, sensitive value, declared leases, and self-report. Not wired into the default gate or extender; collusion and in-tolerance false reports are not detected. |
| Cumulative ledger | Tenant usage accumulated over time instead of sampled at one instant. Used for fairness. |
| Declared state | The accounting view: allocatable memory, requested slices, and the directory's free counters. |
| Dual-track directory | A directory that keeps declared and measured values separately for every card. |
| Evidence page | A page with Claim, Setup, Result, Boundary, and Reproduce sections. |
| Extender | An HTTP decision service. It serves a card-based protocol for a controller that knows the cards and the standard kube-scheduler extender protocol under `/extender`; it does not bind or attach a device. |
| Feasibility | Hard constraints: free slices, declared memory, and freshness. It does not check the sharing form. A score never overrides feasibility. |
| Feature gate | A configuration switch for an experimental mechanism. This repository does not ship a feature-gate map. |
| Gap | Declared free memory minus measured free memory. A positive gap means the ledger overstates free capacity. |
| Gang | A group of pods that must be placed together. `pkg/gang` implements all-or-none planning and reservation; it is not wired to a scheduler. |
| Idle occupancy | Capacity held by a lease with no active work. |
| Interference | The effect of a neighbor on a sensitive pod. The reference score uses measured memory use as a proxy. |
| Lease | An occupancy contract with a pod, a placement, a start time, and a terminal state. |
| Margin | Extra free memory required by the gate beyond the pod request. It absorbs measurement noise and small undeclared allocations. |
| Measured state | The device view: free and used memory read from the GPU, with a freshness flag. |
| Percentage point (pp) | The arithmetic difference between two percentages. Used for share deviation. |
| Pre-bind gate | The reconciliation check that runs before a pod is bound. |
| Reclaim | The transition that returns capacity from an idle lease to the directory. |
| Reference demo | `make demo` or a named `go run ./cmd/gpu-reconcile-scheduler sim -scenario ...` command. Reproduces a mechanism on small deterministic inputs. |
| Research matrix | An earlier controlled experiment set that is not reproduced in this repository. Do not cite it as a result of this repository. |
| Research prototype | Code and documentation for studying a mechanism. Not a production scheduler. |
| Share deviation | The maximum absolute difference between a tenant's achieved share and its target share, in percentage points. |
| Snapshot | An immutable copy of the directory at one instant. Stages read a snapshot, not live mutable state. |
| Spearman rank correlation | A rank-based correlation between two series. Used to compare declared and measured free-memory rankings. |
| Stale telemetry | A measurement older than the configured maximum age. The gate rejects it rather than guessing. |
| Terminal state | A lease state that returns capacity and ends the lease: released, expired, or failed. |
