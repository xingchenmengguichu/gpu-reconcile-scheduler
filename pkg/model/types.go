// Package model contains the domain types shared by the scheduler stages.
package model

import "fmt"

// Form is the sharing form of a GPU card.
type Form string

const (
	FormTimeSlice Form = "timeslice"
	FormVGPU      Form = "vgpu"
	FormWhole     Form = "whole"
)

// Card is one GPU device. Declared and measured values are kept separately;
// the gap between them is the reason reconciliation exists.
type Card struct {
	ID   string
	Node string
	// UUID and PCIAddress are optional stable device identities. Empty means
	// the collector did not report them; legacy cards keep empty values and
	// the existing ID-based behavior is unchanged.
	UUID       string `json:"uuid,omitempty"`
	PCIAddress string `json:"pci_address,omitempty"`
	Form       Form
	SliceCount int
	UsedSlices int
	// MeasuredUsedSlices and MeasuredSliceKnown optionally carry measured
	// channel slice occupancy. Legacy cards have MeasuredSliceKnown=false and
	// MeasuredUsedSlices=0; the gate ignores them unless its opt-in measured
	// slice accounting check is enabled, at which point unknown fails closed.
	MeasuredUsedSlices int  `json:"measured_used_slices,omitempty"`
	MeasuredSliceKnown bool `json:"measured_slice_known,omitempty"`
	MemoryMiB          int64
	DeclaredFreeMiB    int64
	// DeclaredKnown reports whether the declared-free value came from an
	// explicit declared observation rather than the legacy measured fallback.
	// Legacy snapshots and request payloads may leave it false; the default
	// gate-only path ignores it, while strict lease mode requires it together
	// with a positive DeclaredSampledAtMillis.
	DeclaredKnown bool
	// DeclaredSampledAtMillis is the optional sample time of the declared
	// view in Unix milliseconds. Zero means the declared channel has no
	// explicit provenance, as in legacy snapshots where declared free falls
	// back to measured free. It is never synthesized from MeasuredAtMillis.
	// Strict lease mode rejects a missing declared timestamp as
	// declared_unavailable; configured declared freshness rejects stale,
	// future, or missing timestamps through the gate. For the allocator source
	// it is required and nonzero; static-capacity declarations carry no
	// allocator timestamp.
	DeclaredSampledAtMillis int64 `json:"declared_sampled_at_millis,omitempty"`
	// DeclaredSource is the explicit provenance of the declared channel:
	// "static-capacity" for an explicit fixed capacity declaration or
	// "allocator" for sampled allocator state. Empty keeps the legacy
	// compatibility path. Unknown non-empty values are rejected.
	DeclaredSource string `json:"declared_source,omitempty"`
	// AllocatorID, AllocatorEpoch, and AllocatorSequence identify the
	// allocator sample when DeclaredSource is "allocator". They must be empty
	// or zero for static-capacity declarations.
	AllocatorID       string `json:"allocator_id,omitempty"`
	AllocatorEpoch    int64  `json:"allocator_epoch,omitempty"`
	AllocatorSequence int64  `json:"allocator_sequence,omitempty"`
	MeasuredFreeMiB   int64
	MeasuredUsedMiB   int64
	// SensitiveUsedMiB is the measured used memory attributed to sensitive
	// pods. It is a subset of MeasuredUsedMiB and is used to keep noisy pods
	// away from a card that already hosts sensitive work. A snapshot that does
	// not carry it leaves it at zero.
	SensitiveUsedMiB int64
	MeasuredAtMillis int64
	Stale            bool
}

// FreeSlices returns the declared free slice count.
func (c Card) FreeSlices() int { return c.SliceCount - c.UsedSlices }

// GapMiB returns declared free memory minus measured free memory. A positive
// value means the declared view overstates free capacity.
func (c Card) GapMiB() int64 { return c.DeclaredFreeMiB - c.MeasuredFreeMiB }

// ValidMemorySplit reports whether non-negative free and used memory fit
// within total without overflowing int64. Use this instead of free+used >
// total so malformed extreme values cannot wrap around and pass validation.
func ValidMemorySplit(total, free, used int64) bool {
	if total < 0 || free < 0 || used < 0 {
		return false
	}
	if free > total || used > total {
		return false
	}
	return used <= total-free
}

// Pod is a scheduling request.
type Pod struct {
	ID string
	// PodUID is an optional stable pod identity from Kubernetes. It separates a
	// recreated pod from a predecessor with the same namespace/name; empty keeps
	// legacy callers that only have a pod name.
	PodUID    string
	Slices    int
	MemoryMiB int64
	// DurationMillis is the requested run time when known. The reference gate
	// and scorer do not use it; reservation and lifecycle paths may carry it to
	// estimate release times.
	DurationMillis int64
	SubmitMillis   int64
	// DeadlineMillis is reserved for a deadline-aware queue policy. The
	// reference executor and scorer do not read it yet.
	DeadlineMillis int64
	Priority       int
	Tenant         string
	Sensitive      bool
}

// Placement is a node and card assignment.
type Placement struct {
	Node   string
	CardID string
}

// Decision is the result of a reconciliation or feasibility check.
type Decision struct {
	Admit  bool
	Reason string
}

// LeaseState is the lifecycle state of an occupancy contract.
type LeaseState string

const (
	LeasePending  LeaseState = "pending"
	LeaseActive   LeaseState = "active"
	LeaseReleased LeaseState = "released"
	LeaseExpired  LeaseState = "expired"
	LeaseFailed   LeaseState = "failed"
)

// LeaseTransition is one persisted state change in a lease lifecycle.
// Sequence starts at 1 and is contiguous within a lease. FromState is empty
// only for the creation record. AtMillis is the transition clock and RequestID
// is the idempotency key supplied for that transition, when any.
type LeaseTransition struct {
	Sequence  int        `json:"sequence"`
	FromState LeaseState `json:"from_state,omitempty"`
	ToState   LeaseState `json:"to_state"`
	Operation string     `json:"operation"`
	AtMillis  int64      `json:"at_millis"`
	RequestID string     `json:"request_id,omitempty"`
}

// Lease is an occupancy contract. Every lease reaches a terminal state.
type Lease struct {
	ID          string
	PodID       string
	Placement   Placement
	State       LeaseState
	StartMillis int64
	// PodUID is the optional stable pod identity supplied at creation. Legacy
	// leases have an empty value and remain valid.
	PodUID string `json:"pod_uid,omitempty"`
	// DurationMillis is the requested or expected run time for reservation and
	// release-time estimates. It is metadata; lifecycle clocks remain explicit.
	DurationMillis int64 `json:"duration_millis,omitempty"`
	// DeviceID and PartitionID optionally bind the lease to an exact DRA device
	// or partition identity. Empty means a legacy card-level lease.
	DeviceID    string `json:"device_id,omitempty"`
	PartitionID string `json:"partition_id,omitempty"`
	// ClaimID optionally binds a preallocated DRA lease to a ResourceClaim
	// identity ("namespace/name"). The DRA driver matches it during prepare
	// instead of creating a new lease.
	ClaimID string `json:"claim_id,omitempty"`
	// AllocationID is the stable controller intent identity that owns this
	// lease across restarts. It is immutable after creation and prevents a
	// preallocation lease from being confused with another booking that reuses
	// the same names.
	AllocationID string `json:"allocation_id,omitempty"`
	// ClaimUID is the exact Kubernetes ResourceClaim UID bound after the claim
	// is created. A claim name alone is never sufficient to adopt a lease.
	ClaimUID string `json:"claim_uid,omitempty"`
	// HardEndMillis is the enforceable end of the occupancy when the workload
	// has a real deadline (for example the managed Pod activeDeadlineSeconds).
	// Zero means the lease has no enforceable hard end and active occupancy
	// must not be projected away by the planner.
	HardEndMillis int64 `json:"hard_end_millis,omitempty"`
	// Source optionally identifies the lifecycle owner that created the lease
	// (for example "dra" or "reservation"). It scopes terminal transitions:
	// the DRA driver owns unprepare completion for "dra" leases. Empty is a
	// legacy scheduler/controller lease.
	Source string `json:"source,omitempty"`
	// ScheduledStartMillis and ScheduledEndMillis carry the planned reservation
	// window. A pending reservation hold occupies capacity from StartMillis
	// (hold time) through ScheduledEndMillis, and may activate at
	// ScheduledStartMillis. Zero keeps legacy immediate-lease timing.
	ScheduledStartMillis int64 `json:"scheduled_start_millis,omitempty"`
	ScheduledEndMillis   int64 `json:"scheduled_end_millis,omitempty"`
	// ActivationMillis records when a pending lease became active. It is zero
	// for pending leases and for legacy active leases that predate the field;
	// readers fall back to StartMillis for those legacy records.
	ActivationMillis int64 `json:"activation_millis,omitempty"`
	// PodBoundMillis records when PodUID was first bound to the lease. It is a
	// lower bound for release-evidence observation timestamps.
	PodBoundMillis   int64 `json:"pod_bound_millis,omitempty"`
	EndMillis        int64
	LastActiveMillis int64
	MemoryMiB        int64
	Slices           int
	Tenant           string
	Sensitive        bool
	// Priority and DeadlineMillis preserve the create-payload fields checked on
	// request_id replay. Legacy journals omit them; CreateKind records whether
	// the lease was opened by admit or reserve so the same id cannot replay a
	// different create operation.
	Priority       int    `json:"priority,omitempty"`
	DeadlineMillis int64  `json:"deadline_millis,omitempty"`
	CreateKind     string `json:"create_kind,omitempty"`
	// RequestID is the optional caller idempotency key for a create request.
	// Replaying the same key with the same pod and placement returns the
	// original lease instead of admitting twice.
	RequestID string `json:"request_id,omitempty"`
	// Caller records the authenticated identity that created the lease.
	Caller string `json:"caller,omitempty"`
	// LastTransition and LastTransitionRequestID record the most recent
	// lifecycle transition that carried an idempotency key, so an identical
	// transition retry can replay the resulting lease.
	LastTransition          string `json:"last_transition,omitempty"`
	LastTransitionRequestID string `json:"last_transition_request_id,omitempty"`
	// TransitionHistory is the persisted, ordered record of state changes for
	// this lease. It is lifecycle metadata, not lease identity. Readers must
	// deep-copy the slice before exposing or mutating it.
	TransitionHistory []LeaseTransition `json:"transition_history,omitempty"`
}

// MaxLeaseTransitionHistory bounds a lease lifecycle: create, activate, and
// one terminal transition. A legacy lease with no history may append a shorter
// suffix that also fits this bound.
const MaxLeaseTransitionHistory = 3

// ValidLeaseState reports whether state is one of the five lease states.
func ValidLeaseState(state LeaseState) bool {
	switch state {
	case LeasePending, LeaseActive, LeaseReleased, LeaseExpired, LeaseFailed:
		return true
	default:
		return false
	}
}

// KnownLeaseTransitionOperation reports whether operation names a supported
// lease state transition operation. MarkActive and Bind do not change state and
// never appear in TransitionHistory.
func KnownLeaseTransitionOperation(operation string) bool {
	switch operation {
	case "reserve", "admit", "activate", "complete", "abort", "unreserve", "evict", "reclaim", "claim", "release":
		return true
	default:
		return false
	}
}

func terminalLeaseState(state LeaseState) bool {
	return state == LeaseReleased || state == LeaseExpired || state == LeaseFailed
}

func validTransitionOperation(transition LeaseTransition) bool {
	liveSource := transition.FromState == LeasePending || transition.FromState == LeaseActive
	switch transition.Operation {
	case "reserve":
		return transition.FromState == "" && transition.ToState == LeasePending
	case "admit":
		return transition.FromState == "" && transition.ToState == LeaseActive
	case "activate":
		return transition.FromState == LeasePending && transition.ToState == LeaseActive
	case "complete":
		return transition.FromState == LeaseActive && transition.ToState == LeaseReleased
	case "abort":
		return liveSource && transition.ToState == LeaseFailed
	case "unreserve":
		return transition.FromState == LeasePending && transition.ToState == LeaseFailed
	case "evict":
		return transition.FromState == LeaseActive && transition.ToState == LeaseFailed
	case "reclaim":
		return liveSource && transition.ToState == LeaseExpired
	case "claim", "release":
		return liveSource && terminalLeaseState(transition.ToState)
	default:
		return false
	}
}

// ValidateLeaseTransitionHistory validates a lease's persisted transition
// history against its current state and start time. Empty history is valid for
// legacy journals. Non-empty history must start at sequence 1, be contiguous,
// have a creation record (empty FromState) or a live legacy suffix as its first
// record, never follow a terminal state, end at the lease's current state, keep
// non-decreasing timestamps at or after StartMillis, and use known operations
// that match the state pair. Callers validate the lease state itself
// separately.
func ValidateLeaseTransitionHistory(l Lease) error {
	history := l.TransitionHistory
	if len(history) == 0 {
		return nil
	}
	if len(history) > MaxLeaseTransitionHistory {
		return fmt.Errorf("lease: %q has %d transition records, want at most %d", l.ID, len(history), MaxLeaseTransitionHistory)
	}
	var previousTo LeaseState
	var previousAt int64
	for index, transition := range history {
		if transition.Sequence != index+1 {
			return fmt.Errorf("lease: %q transition sequence %d at index %d, want %d", l.ID, transition.Sequence, index, index+1)
		}
		if !ValidLeaseState(transition.ToState) {
			return fmt.Errorf("lease: %q transition %d has unknown to_state %q", l.ID, transition.Sequence, transition.ToState)
		}
		if transition.AtMillis < 0 || transition.AtMillis < l.StartMillis {
			return fmt.Errorf("lease: %q transition %d at %d precedes lease start %d", l.ID, transition.Sequence, transition.AtMillis, l.StartMillis)
		}
		if index > 0 && transition.AtMillis < previousAt {
			return fmt.Errorf("lease: %q transition %d at %d precedes prior transition at %d", l.ID, transition.Sequence, transition.AtMillis, previousAt)
		}
		if index > 0 && terminalLeaseState(previousTo) {
			return fmt.Errorf("lease: %q transition %d follows terminal state %q", l.ID, transition.Sequence, previousTo)
		}
		if transition.FromState == "" {
			if index != 0 {
				return fmt.Errorf("lease: %q transition %d has empty from_state after the first record", l.ID, transition.Sequence)
			}
			if transition.ToState != LeasePending && transition.ToState != LeaseActive {
				return fmt.Errorf("lease: %q creation transition ends in %q, want pending or active", l.ID, transition.ToState)
			}
		} else {
			if !ValidLeaseState(transition.FromState) {
				return fmt.Errorf("lease: %q transition %d has unknown from_state %q", l.ID, transition.Sequence, transition.FromState)
			}
			if transition.FromState == transition.ToState {
				return fmt.Errorf("lease: %q transition %d does not change state %q", l.ID, transition.Sequence, transition.ToState)
			}
			if index == 0 {
				if terminalLeaseState(transition.FromState) {
					return fmt.Errorf("lease: %q transition history starts from terminal state %q", l.ID, transition.FromState)
				}
			} else if transition.FromState != previousTo {
				return fmt.Errorf("lease: %q transition %d starts at %q, want %q", l.ID, transition.Sequence, transition.FromState, previousTo)
			}
		}
		if !KnownLeaseTransitionOperation(transition.Operation) {
			return fmt.Errorf("lease: %q transition %d has unknown operation %q", l.ID, transition.Sequence, transition.Operation)
		}
		if !validTransitionOperation(transition) {
			return fmt.Errorf("lease: %q transition %d cannot use operation %q for %q to %q", l.ID, transition.Sequence, transition.Operation, transition.FromState, transition.ToState)
		}
		previousTo = transition.ToState
		previousAt = transition.AtMillis
	}
	if previousTo != l.State {
		return fmt.Errorf("lease: %q transition history ends at %q, lease state is %q", l.ID, previousTo, l.State)
	}
	return nil
}

// Snapshot is an immutable view of the directory at one instant.
type Snapshot struct {
	Cards    []Card
	AtMillis int64
}

// Event is an audit record.
type Event struct {
	Kind     string
	PodID    string
	CardID   string
	AtMillis int64
	Detail   string
}

// Metrics is the evaluator's aggregate view.
type Metrics struct {
	Admitted        int
	Rejected        int
	StartupFailures int
	Completed       int
	// DeadlineMet is an evaluator hook; the reference core does not record a
	// deadline transition, so a zero means "not recorded", not "none happened".
	DeadlineMet     int
	Reclaimed       int
	ReconcileGapMiB int64
}

// LeaseSourceMultiCardDRA identifies leases created by the multi-card DRA
// selection path. A pending lease from this source without a bound claim UID or
// Pod UID is a reservation only and may be aborted before any workload binds.
const LeaseSourceMultiCardDRA = "multicard-dra"

// Declared source values for Card.DeclaredSource.
const (
	DeclaredSourceStaticCapacity = "static-capacity"
	DeclaredSourceAllocator      = "allocator"
)

// KnownDeclaredSource reports whether source is an explicit declared-channel
// source value. Empty is the legacy compatibility state and is not reported as
// a known explicit source.
func KnownDeclaredSource(source string) bool {
	return source == DeclaredSourceStaticCapacity || source == DeclaredSourceAllocator
}

// ValidateCardDeclared validates the declared-channel source contract on a
// card. Legacy cards with an empty source keep their historical behavior.
// Static-capacity declarations carry no allocator identity or timestamp;
// allocator samples require identity, epoch, sequence, and a nonzero sample
// timestamp.
func ValidateCardDeclared(card Card) error {
	switch card.DeclaredSource {
	case "":
		if card.AllocatorID != "" || card.AllocatorEpoch != 0 || card.AllocatorSequence != 0 {
			return fmt.Errorf("card %q allocator metadata requires declared_source=allocator", card.ID)
		}
		return nil
	case DeclaredSourceStaticCapacity:
		if card.AllocatorID != "" || card.AllocatorEpoch != 0 || card.AllocatorSequence != 0 {
			return fmt.Errorf("card %q static-capacity declaration must not carry allocator identity", card.ID)
		}
		if card.DeclaredSampledAtMillis != 0 {
			return fmt.Errorf("card %q static-capacity declaration must not carry a declared sample timestamp", card.ID)
		}
		return nil
	case DeclaredSourceAllocator:
		if err := ValidateCardIdentityValue("allocator id", card.AllocatorID); err != nil {
			return fmt.Errorf("card %q: %w", card.ID, err)
		}
		if card.AllocatorID == "" {
			return fmt.Errorf("card %q allocator source requires allocator_id", card.ID)
		}
		if card.AllocatorEpoch <= 0 {
			return fmt.Errorf("card %q allocator source requires positive allocator_epoch", card.ID)
		}
		if card.AllocatorSequence <= 0 {
			return fmt.Errorf("card %q allocator source requires positive allocator_sequence", card.ID)
		}
		if card.DeclaredSampledAtMillis <= 0 {
			return fmt.Errorf("card %q allocator source requires a positive declared_sampled_at_millis", card.ID)
		}
		return nil
	default:
		return fmt.Errorf("card %q has unknown declared source %q", card.ID, card.DeclaredSource)
	}
}
