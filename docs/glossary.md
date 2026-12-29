# Glossary

Terms used by the active scope in `docs/scope.md`. Historical documents may
use additional terms; they are not part of the active contract.

| Term | Meaning |
|---|---|
| Admission | The eligibility decision for a pod and card. The gate and feasibility check decide eligibility; the score only orders eligible cards. |
| Atomic bind | A bind that either places the whole request or leaves the card unchanged. A partial bind is a defect. |
| Audit event | A record of a decision or lease transition. Used to reconstruct what happened. |
| Declared state | The accounting view: allocatable memory, requested slices, and free capacity implied by existing requests. |
| Feasibility | Declared hard constraints only. It does not check freshness or the sharing form; freshness belongs to the gate. |
| Gap | Declared free memory minus measured free memory. A positive gap means the declared view overstates free capacity. |
| Lease | An occupancy contract with an immutable pod, device, and placement identity, a start time, and one terminal state. |
| Margin | Extra free memory required by the gate beyond the pod request. It absorbs measurement noise and small undeclared allocations. |
| Measured state | The device view: free and used memory read from the GPU, with a sample timestamp and freshness flag. |
| Pre-bind gate | The check that rejects a missing, stale, future, or short measured sample before a pod is bound. |
| Reclaim | The transition that ends a pending lease by timeout, or ends an active lease only after pod-gone and device-release evidence, and returns capacity once. |
| Snapshot | An immutable copy of card state and telemetry at one instant. |
| Stale telemetry | A measurement older than the configured maximum age, or one with a missing timestamp. The gate rejects it. |
| Terminal state | An absorbing lease state that returns capacity and cannot be reused: released, expired, or failed. |
| Validation surface | `docs/scope.md` plus the active documents it lists. Other pages are historical records. |
