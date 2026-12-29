package preempt

import (
	"errors"
	"fmt"
)

// Eviction lifecycle limits. Request and attempt identifiers must be non-empty
// printable non-space ASCII strings within these byte bounds; lifecycle subject
// identifiers use the larger bound to accommodate namespace/name pod IDs.
const (
	MaxEvictionRequestIDBytes = 128
	MaxEvictionAttemptIDBytes = 128
	MaxEvictionSubjectIDBytes = 1024
)

// Eviction lifecycle error reasons. Every rejected constructor call or
// observation reports one of these bounded reason codes.
const (
	EvictionReasonUninitialized         = "eviction_lifecycle_uninitialized"
	EvictionReasonInvalidConfig         = "eviction_lifecycle_invalid_config"
	EvictionReasonInvalidRequestID      = "eviction_lifecycle_invalid_request_id"
	EvictionReasonInvalidAttemptID      = "eviction_lifecycle_invalid_attempt_id"
	EvictionReasonInvalidObservation    = "eviction_lifecycle_invalid_observation"
	EvictionReasonAttemptMismatch       = "eviction_lifecycle_attempt_mismatch"
	EvictionReasonNegativeTime          = "eviction_lifecycle_negative_time"
	EvictionReasonClockRegression       = "eviction_lifecycle_clock_regression"
	EvictionReasonSubmissionNotAccepted = "eviction_lifecycle_submission_not_accepted"
	EvictionReasonDuplicateObservation  = "eviction_lifecycle_duplicate_observation"
	EvictionReasonRequestIDConflict     = "eviction_lifecycle_request_id_conflict"
	EvictionReasonTerminalState         = "eviction_lifecycle_terminal_state"
)

// Eviction rebind decision reasons.
const (
	EvictionRebindReasonReleased              = "released"
	EvictionRebindReasonUninitialized         = "eviction_lifecycle_uninitialized"
	EvictionRebindReasonSubmissionNotAccepted = "submission_not_accepted"
	EvictionRebindReasonPodNotTerminated      = "pod_not_terminated"
	EvictionRebindReasonDeviceNotReleased     = "device_not_released"
	EvictionRebindReasonFailed                = "eviction_failed"
	EvictionRebindReasonAborted               = "eviction_aborted"
	EvictionRebindReasonNotReleased           = "eviction_not_released"
)

var (
	// ErrEvictionLifecycleInvalid reports an invalid lifecycle configuration.
	ErrEvictionLifecycleInvalid = errors.New("preempt: invalid eviction lifecycle")
	// ErrEvictionLifecycleUninitialized reports an operation on a zero-value
	// lifecycle that was not created by NewEvictionLifecycle.
	ErrEvictionLifecycleUninitialized = errors.New("preempt: eviction lifecycle is not initialized")
	// ErrEvictionLifecycleRejected reports an observation rejected without
	// changing the lifecycle.
	ErrEvictionLifecycleRejected = errors.New("preempt: eviction lifecycle observation rejected")
)

// EvictionLifecycleState is the observed phase of one asynchronous eviction
// and device release. The zero value is unknown and fails closed.
type EvictionLifecycleState string

const (
	EvictionStateUnknown         EvictionLifecycleState = ""
	EvictionStateRequested       EvictionLifecycleState = "requested"
	EvictionStateSubmitted       EvictionLifecycleState = "submitted"
	EvictionStatePodTerminating  EvictionLifecycleState = "pod_terminating"
	EvictionStateAwaitingPodGone EvictionLifecycleState = "awaiting_pod_gone"
	EvictionStateAwaitingRelease EvictionLifecycleState = "awaiting_release"
	EvictionStateReleased        EvictionLifecycleState = "released"
	EvictionStateFailed          EvictionLifecycleState = "failed"
	EvictionStateAborted         EvictionLifecycleState = "aborted"
)

// IsValid reports whether the state is one of the defined phases.
func (s EvictionLifecycleState) IsValid() bool {
	switch s {
	case EvictionStateRequested, EvictionStateSubmitted, EvictionStatePodTerminating,
		EvictionStateAwaitingPodGone, EvictionStateAwaitingRelease,
		EvictionStateReleased, EvictionStateFailed, EvictionStateAborted:
		return true
	default:
		return false
	}
}

// IsTerminal reports whether the state is irreversible. Released, Failed, and
// Aborted are terminal; Unknown is invalid rather than terminal.
func (s EvictionLifecycleState) IsTerminal() bool {
	switch s {
	case EvictionStateReleased, EvictionStateFailed, EvictionStateAborted:
		return true
	default:
		return false
	}
}

// EvictionObservationKind is one externally observed eviction lifecycle fact.
// SubmissionAccepted means the Eviction API accepted the request; it does not
// imply the pod is gone or the device is free. PodGone is Pod deletion or
// termination evidence, and DeviceReleased is device unprepare or driver
// release evidence. Both are required before a rebind may be allowed.
type EvictionObservationKind string

const (
	EvictionObservationSubmissionAccepted EvictionObservationKind = "submission_accepted"
	EvictionObservationPodTerminating     EvictionObservationKind = "pod_terminating"
	EvictionObservationPodGone            EvictionObservationKind = "pod_gone"
	EvictionObservationDeviceReleased     EvictionObservationKind = "device_released"
	EvictionObservationFailed             EvictionObservationKind = "failed"
	EvictionObservationAborted            EvictionObservationKind = "aborted"
)

// IsValid reports whether the observation kind is defined.
func (k EvictionObservationKind) IsValid() bool {
	switch k {
	case EvictionObservationSubmissionAccepted, EvictionObservationPodTerminating,
		EvictionObservationPodGone, EvictionObservationDeviceReleased,
		EvictionObservationFailed, EvictionObservationAborted:
		return true
	default:
		return false
	}
}

// EvictionLifecycleConfig identifies one eviction request attempt and its start
// clock. RequestID names the eviction request and AttemptID scopes every
// observation to that attempt. NowMillis is the requested timestamp and must be
// non-negative.
type EvictionLifecycleConfig struct {
	LeaseID   string
	PodID     string
	RequestID string
	AttemptID string
	NowMillis int64
}

// EvictionObservation is one callers-observed fact for a lifecycle attempt.
// RequestID is the idempotency key for the transition: repeating the same
// RequestID with the same Kind and AttemptID is a no-op replay, while reusing it
// for another Kind or AttemptID is rejected as a conflict. AttemptID must match
// the lifecycle attempt. NowMillis is the observation timestamp and may not
// precede the previously accepted observation.
type EvictionObservation struct {
	Kind      EvictionObservationKind
	RequestID string
	AttemptID string
	NowMillis int64
}

// EvictionLifecycleIdentity is the immutable identity of a lifecycle.
type EvictionLifecycleIdentity struct {
	LeaseID   string
	PodID     string
	RequestID string
	AttemptID string
}

// EvictionEvidence records the release observations accepted so far. A rebind
// requires both PodGone and DeviceReleased; SubmissionAccepted alone frees
// nothing, and PodTerminating is progress evidence only.
type EvictionEvidence struct {
	SubmissionAccepted bool
	PodTerminating     bool
	PodGone            bool
	DeviceReleased     bool
}

// ReleaseConfirmed reports whether both required release observations have been
// accepted.
func (e EvictionEvidence) ReleaseConfirmed() bool {
	return e.PodGone && e.DeviceReleased
}

// EvictionRebindDecision is the fail-closed answer to whether capacity held by
// the evicted pod may be rebound to a new workload.
type EvictionRebindDecision struct {
	Allowed bool
	Reason  string
}

// EvictionLifecycleError is an inspectable lifecycle rejection. Reason is a
// bounded reason code; State, Kind, RequestID, and AttemptID describe the
// rejected call. The error wraps ErrEvictionLifecycleInvalid,
// ErrEvictionLifecycleUninitialized, or ErrEvictionLifecycleRejected.
type EvictionLifecycleError struct {
	Reason    string
	State     EvictionLifecycleState
	Kind      EvictionObservationKind
	RequestID string
	AttemptID string
	Detail    string
	sentinel  error
}

func (e *EvictionLifecycleError) Error() string {
	if e == nil {
		return "preempt: eviction lifecycle error"
	}
	if e.Detail == "" {
		return fmt.Sprintf("preempt: eviction lifecycle %s", e.Reason)
	}
	return fmt.Sprintf("preempt: eviction lifecycle %s: %s", e.Reason, e.Detail)
}

// Unwrap exposes the error category to errors.Is.
func (e *EvictionLifecycleError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.sentinel
}

type appliedEvictionObservation struct {
	kind      EvictionObservationKind
	attemptID string
}

// EvictionLifecycle is a pure, deterministic state machine for one
// asynchronous eviction and device-release lifecycle. Callers create it with
// NewEvictionLifecycle and feed observed facts through Observe. Methods never
// call Kubernetes, admission, or a clock; they only consume the supplied
// NowMillis.
//
// Observe is immutable: a successful transition returns a new value, a replay
// returns the receiver with replayed=true, and a rejected observation returns
// the receiver unchanged together with an *EvictionLifecycleError. The zero
// value is invalid and fails closed. A lifecycle is not safe for concurrent
// mutation by reference; because values are immutable, callers may share
// snapshots across goroutines.
type EvictionLifecycle struct {
	identity        EvictionLifecycleIdentity
	createdAtMillis int64
	updatedAtMillis int64
	state           EvictionLifecycleState
	evidence        EvictionEvidence
	applied         map[string]appliedEvictionObservation
}

// NewEvictionLifecycle validates config and returns a lifecycle in the
// requested state. An invalid configuration returns a zero-value lifecycle and
// an *EvictionLifecycleError wrapping ErrEvictionLifecycleInvalid.
func NewEvictionLifecycle(config EvictionLifecycleConfig) (EvictionLifecycle, error) {
	if !validBoundedIdentifier(config.LeaseID, MaxEvictionSubjectIDBytes) {
		return EvictionLifecycle{}, invalidEvictionLifecycleError(
			EvictionReasonInvalidConfig,
			fmt.Sprintf("lease_id must be 1..%d printable non-space ASCII bytes", MaxEvictionSubjectIDBytes),
		)
	}
	if !validBoundedIdentifier(config.PodID, MaxEvictionSubjectIDBytes) {
		return EvictionLifecycle{}, invalidEvictionLifecycleError(
			EvictionReasonInvalidConfig,
			fmt.Sprintf("pod_id must be 1..%d printable non-space ASCII bytes", MaxEvictionSubjectIDBytes),
		)
	}
	if !validBoundedIdentifier(config.RequestID, MaxEvictionRequestIDBytes) {
		return EvictionLifecycle{}, invalidEvictionLifecycleError(
			EvictionReasonInvalidRequestID,
			fmt.Sprintf("request_id must be 1..%d printable non-space ASCII bytes", MaxEvictionRequestIDBytes),
		)
	}
	if !validBoundedIdentifier(config.AttemptID, MaxEvictionAttemptIDBytes) {
		return EvictionLifecycle{}, invalidEvictionLifecycleError(
			EvictionReasonInvalidAttemptID,
			fmt.Sprintf("attempt_id must be 1..%d printable non-space ASCII bytes", MaxEvictionAttemptIDBytes),
		)
	}
	if config.NowMillis < 0 {
		return EvictionLifecycle{}, invalidEvictionLifecycleError(
			EvictionReasonNegativeTime,
			fmt.Sprintf("now_millis %d must be >= 0", config.NowMillis),
		)
	}
	return EvictionLifecycle{
		identity: EvictionLifecycleIdentity{
			LeaseID:   config.LeaseID,
			PodID:     config.PodID,
			RequestID: config.RequestID,
			AttemptID: config.AttemptID,
		},
		createdAtMillis: config.NowMillis,
		updatedAtMillis: config.NowMillis,
		state:           EvictionStateRequested,
		applied:         make(map[string]appliedEvictionObservation),
	}, nil
}

// Observe applies one observation and returns the resulting lifecycle. It
// returns replayed=true when the same RequestID, Kind, and AttemptID were
// already applied; a replay does not change state or timestamps and does not
// check the observation clock against the current lifecycle timestamp.
//
// Rejected observations return the receiver unchanged and an
// *EvictionLifecycleError. A zero-value lifecycle rejects every observation
// with ErrEvictionLifecycleUninitialized.
func (l EvictionLifecycle) Observe(observation EvictionObservation) (EvictionLifecycle, bool, error) {
	if !l.initialized() {
		return l, false, &EvictionLifecycleError{
			Reason:    EvictionReasonUninitialized,
			State:     EvictionStateUnknown,
			Kind:      observation.Kind,
			RequestID: observation.RequestID,
			AttemptID: observation.AttemptID,
			Detail:    "observe requires a lifecycle from NewEvictionLifecycle",
			sentinel:  ErrEvictionLifecycleUninitialized,
		}
	}
	if !observation.Kind.IsValid() {
		return l, false, l.reject(EvictionReasonInvalidObservation, observation,
			fmt.Sprintf("unknown observation kind %q", observation.Kind))
	}
	if !validBoundedIdentifier(observation.RequestID, MaxEvictionRequestIDBytes) {
		return l, false, l.reject(EvictionReasonInvalidRequestID, observation,
			fmt.Sprintf("request_id must be 1..%d printable non-space ASCII bytes", MaxEvictionRequestIDBytes))
	}
	if !validBoundedIdentifier(observation.AttemptID, MaxEvictionAttemptIDBytes) {
		return l, false, l.reject(EvictionReasonInvalidAttemptID, observation,
			fmt.Sprintf("attempt_id must be 1..%d printable non-space ASCII bytes", MaxEvictionAttemptIDBytes))
	}
	if observation.NowMillis < 0 {
		return l, false, l.reject(EvictionReasonNegativeTime, observation,
			fmt.Sprintf("now_millis %d must be >= 0", observation.NowMillis))
	}
	if applied, ok := l.applied[observation.RequestID]; ok {
		if applied.kind == observation.Kind && applied.attemptID == observation.AttemptID {
			return l, true, nil
		}
		return l, false, l.reject(EvictionReasonRequestIDConflict, observation,
			fmt.Sprintf("request_id %q was already applied to kind %q for attempt %q",
				observation.RequestID, applied.kind, applied.attemptID))
	}
	if observation.AttemptID != l.identity.AttemptID {
		return l, false, l.reject(EvictionReasonAttemptMismatch, observation,
			fmt.Sprintf("attempt_id %q does not match lifecycle attempt %q", observation.AttemptID, l.identity.AttemptID))
	}
	if observation.NowMillis < l.updatedAtMillis {
		return l, false, l.reject(EvictionReasonClockRegression, observation,
			fmt.Sprintf("now_millis %d precedes lifecycle timestamp %d", observation.NowMillis, l.updatedAtMillis))
	}
	if l.state.IsTerminal() {
		return l, false, l.reject(EvictionReasonTerminalState, observation,
			fmt.Sprintf("state %q is terminal", l.state))
	}

	next := l
	next.updatedAtMillis = observation.NowMillis
	switch observation.Kind {
	case EvictionObservationSubmissionAccepted:
		if l.evidence.SubmissionAccepted {
			return l, false, l.reject(EvictionReasonDuplicateObservation, observation,
				"submission acceptance was already observed")
		}
		next.evidence.SubmissionAccepted = true
	case EvictionObservationPodTerminating:
		if !l.evidence.SubmissionAccepted {
			return l, false, l.reject(EvictionReasonSubmissionNotAccepted, observation,
				"submission acceptance must be observed before pod termination evidence")
		}
		if l.evidence.PodTerminating {
			return l, false, l.reject(EvictionReasonDuplicateObservation, observation,
				"pod termination was already observed")
		}
		next.evidence.PodTerminating = true
	case EvictionObservationPodGone:
		if !l.evidence.SubmissionAccepted {
			return l, false, l.reject(EvictionReasonSubmissionNotAccepted, observation,
				"submission acceptance must be observed before pod termination evidence")
		}
		if l.evidence.PodGone {
			return l, false, l.reject(EvictionReasonDuplicateObservation, observation,
				"pod gone was already observed")
		}
		next.evidence.PodGone = true
	case EvictionObservationDeviceReleased:
		if !l.evidence.SubmissionAccepted {
			return l, false, l.reject(EvictionReasonSubmissionNotAccepted, observation,
				"submission acceptance must be observed before device release evidence")
		}
		if l.evidence.DeviceReleased {
			return l, false, l.reject(EvictionReasonDuplicateObservation, observation,
				"device release was already observed")
		}
		next.evidence.DeviceReleased = true
	case EvictionObservationFailed:
		next.state = EvictionStateFailed
	case EvictionObservationAborted:
		next.state = EvictionStateAborted
	default:
		return l, false, l.reject(EvictionReasonInvalidObservation, observation,
			fmt.Sprintf("unknown observation kind %q", observation.Kind))
	}

	next.applied = make(map[string]appliedEvictionObservation, len(l.applied)+1)
	for requestID, applied := range l.applied {
		next.applied[requestID] = applied
	}
	next.applied[observation.RequestID] = appliedEvictionObservation{
		kind:      observation.Kind,
		attemptID: observation.AttemptID,
	}
	if next.state != EvictionStateFailed && next.state != EvictionStateAborted {
		next.state = deriveEvictionState(next.evidence)
	}
	return next, false, nil
}

// Identity returns the immutable lifecycle identity.
func (l EvictionLifecycle) Identity() EvictionLifecycleIdentity { return l.identity }

// State returns the current lifecycle phase. The zero-value lifecycle reports
// EvictionStateUnknown.
func (l EvictionLifecycle) State() EvictionLifecycleState { return l.state }

// Evidence returns a copy of the accepted release evidence.
func (l EvictionLifecycle) Evidence() EvictionEvidence { return l.evidence }

// CreatedAtMillis returns the configuration timestamp.
func (l EvictionLifecycle) CreatedAtMillis() int64 { return l.createdAtMillis }

// UpdatedAtMillis returns the timestamp of the last accepted observation, or
// the configuration timestamp before any observation.
func (l EvictionLifecycle) UpdatedAtMillis() int64 { return l.updatedAtMillis }

// RebindAllowed reports whether a new workload may bind the released capacity.
// It is true only in the Released state with both required evidences recorded.
func (l EvictionLifecycle) RebindAllowed() bool { return l.RebindDecision().Allowed }

// RebindDecision reports whether a rebind is allowed and, when denied, the
// reason code. The zero-value lifecycle and every incomplete or failed
// lifecycle deny the rebind.
func (l EvictionLifecycle) RebindDecision() EvictionRebindDecision {
	if !l.initialized() {
		return EvictionRebindDecision{Reason: EvictionRebindReasonUninitialized}
	}
	switch l.state {
	case EvictionStateFailed:
		return EvictionRebindDecision{Reason: EvictionRebindReasonFailed}
	case EvictionStateAborted:
		return EvictionRebindDecision{Reason: EvictionRebindReasonAborted}
	case EvictionStateReleased:
		if l.evidence.ReleaseConfirmed() {
			return EvictionRebindDecision{Allowed: true, Reason: EvictionRebindReasonReleased}
		}
		return EvictionRebindDecision{Reason: EvictionRebindReasonNotReleased}
	}
	switch {
	case !l.evidence.SubmissionAccepted:
		return EvictionRebindDecision{Reason: EvictionRebindReasonSubmissionNotAccepted}
	case !l.evidence.PodGone:
		return EvictionRebindDecision{Reason: EvictionRebindReasonPodNotTerminated}
	case !l.evidence.DeviceReleased:
		return EvictionRebindDecision{Reason: EvictionRebindReasonDeviceNotReleased}
	default:
		return EvictionRebindDecision{Reason: EvictionRebindReasonNotReleased}
	}
}

func (l EvictionLifecycle) initialized() bool {
	return l.state.IsValid() &&
		l.identity.LeaseID != "" && l.identity.PodID != "" &&
		l.identity.RequestID != "" && l.identity.AttemptID != "" &&
		l.applied != nil
}

func (l EvictionLifecycle) reject(reason string, observation EvictionObservation, detail string) error {
	return &EvictionLifecycleError{
		Reason:    reason,
		State:     l.state,
		Kind:      observation.Kind,
		RequestID: observation.RequestID,
		AttemptID: observation.AttemptID,
		Detail:    detail,
		sentinel:  ErrEvictionLifecycleRejected,
	}
}

func invalidEvictionLifecycleError(reason, detail string) error {
	return &EvictionLifecycleError{
		Reason:   reason,
		State:    EvictionStateUnknown,
		Detail:   detail,
		sentinel: ErrEvictionLifecycleInvalid,
	}
}

// deriveEvictionState maps accepted evidence to the non-terminal or released
// lifecycle state: both release facts yield released; otherwise evidence
// precedence yields awaiting_release, awaiting_pod_gone, pod_terminating, or
// submitted. Failed and aborted are set explicitly by Observe, not derived.
func deriveEvictionState(evidence EvictionEvidence) EvictionLifecycleState {
	switch {
	case evidence.ReleaseConfirmed():
		return EvictionStateReleased
	case evidence.PodGone:
		return EvictionStateAwaitingRelease
	case evidence.DeviceReleased:
		return EvictionStateAwaitingPodGone
	case evidence.PodTerminating:
		return EvictionStatePodTerminating
	case evidence.SubmissionAccepted:
		return EvictionStateSubmitted
	default:
		return EvictionStateRequested
	}
}

func validBoundedIdentifier(value string, limit int) bool {
	if value == "" || len(value) > limit {
		return false
	}
	for i := 0; i < len(value); i++ {
		if value[i] < 0x21 || value[i] > 0x7e {
			return false
		}
	}
	return true
}
