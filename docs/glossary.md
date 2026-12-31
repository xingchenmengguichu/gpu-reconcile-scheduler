# Glossary

Terms used by the active scope in `docs/scope.md`. Historical documents may
use additional terms; they are not part of the active contract. Lease transition
field and validation details live on the [lease state machine page](architecture/lease-state-machine.md).

| Term | Meaning |
|---|---|
| Active lease | A lease in the active state. It occupies its committed slices and memory until an evidence-gated terminal transition, and the idle timer never reclaims it. |
| Admission | The eligibility decision for a pod and card. The gate and feasibility check decide eligibility; the score only orders eligible cards. |
| Capacity ledger | The deterministic append-only double-entry accounting core for capacity and quota reservations, settlements, releases, borrows, transfers, compensations, and reconciliation differences. It is not a billing ledger or a local lease authority. |
| Atomic bind | A bind that either places the whole request or leaves the card unchanged. A partial bind is a defect. |
| Audit event | A record of a decision or lease lifecycle action for observability and replay. It is distinct from the lease-owned transition history. |
| Declared state | The accounting view: allocatable memory, requested slices, and free capacity implied by existing requests. |
| Evidence observer | A named caller with the `evidence_observer` role. It may submit complete terminal evidence on `/complete` or `/abort`; the server records `observed_by`, and a lease owner cannot self-attest. |
| Feasibility | Declared hard constraints and the optional card-form policy. It does not check freshness; freshness belongs to the gate. |
| Gap | Declared free memory minus measured free memory. A positive gap means the declared view overstates free capacity. |
| Lease | An occupancy contract with immutable pod, device, and placement identity, a start time, one current state, an append-only transition history, and one terminal state. |
| Lease transition (`LeaseTransition`) | One recorded lease state change: sequence, previous and resulting state, operation, transition time, and idempotency key when present. Terminal evidence is stored separately on the lease. |
| Margin | Extra free memory required by the gate beyond the pod request. It absorbs measurement noise and small undeclared allocations. |
| Measured state | The device view: free and used memory read from the GPU, with a sample timestamp and freshness flag. |
| Pending lease | A lease before activation. It may expire at timeout unless it accepted a bound Pod, device, or claim identity; after that binding it requires release evidence before terminalization. |
| Pod-gone | The bound Pod reached a terminal phase (`Succeeded` or `Failed`) or the API confirmed the bound Pod UID is absent or replaced. A still-present Pod with a deletion timestamp is not Pod-gone. |
| Paired group | One or more prefill/decode member pairs placed all-or-none; a group holds all member capacity until terminal evidence releases the whole group. |
| Plan version | A monotonic regional fencing value carried by ledger transactions; an older plan version fails closed. |
| Prefill/decode role group | A paired placement and lifecycle unit with immutable prefill/decode roles, KV topology constraints, and group-level failure/release states. |
| Pre-bind gate | The check that rejects a missing, stale, future, or short measured sample before a pod is bound, followed by declared provenance, optional declared freshness, and optional measured slice accounting. |
| Region epoch | A monotonic regional fencing value for ledger transactions; a stale epoch fails closed and cannot mutate balances. |
| Regional plan | An immutable allocation request delivered from the global controller to a region-local authority with region epoch and plan version fencing. |
| Reclaim | The idle-timeout path for pending leases. It returns capacity once; active leases are never timer-reclaimed and end only through an evidence-gated terminal transition. |
| Snapshot | An immutable copy of card state and telemetry at one instant. |
| Stale telemetry | A measurement older than the configured maximum age, missing a sample timestamp, or later than the decision clock. The gate rejects it. |
| Terminal evidence | Pod-gone and device-release observations with a valid non-future timestamp and matching lease identity. Incomplete or invalid evidence leaves capacity committed. |
| Terminal state | An absorbing lease state that returns capacity and cannot be reused: released, expired, or failed. |
| Transition history (`TransitionHistory`) | The ordered, append-only list of a lease's `LeaseTransition` records (`transition_history`). It persists with the lease, a replay returns the recorded transition instead of appending another entry, and a terminal state has no outgoing transition. See [lease-state-machine.md](architecture/lease-state-machine.md). |
| Validation surface | `docs/scope.md` plus the active documents it lists. Other pages are historical records. |
