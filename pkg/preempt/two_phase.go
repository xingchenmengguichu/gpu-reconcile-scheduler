package preempt

import (
	"errors"
	"fmt"
	"sync"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/execute"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

var (
	// ErrTwoPhaseInvalidState reports an operation that does not match the
	// coordinator's current phase or a malformed two-phase configuration.
	ErrTwoPhaseInvalidState = errors.New("preempt: invalid two-phase eviction state")
	// ErrTwoPhaseHookRequired reports a Start call without a SubmitEviction hook.
	// The coordinator never calls Kubernetes or the network directly.
	ErrTwoPhaseHookRequired = errors.New("preempt: two-phase eviction hook is required")
	// ErrTwoPhaseRollbackRefused reports a rollback attempt after at least one
	// eviction submission was accepted. A remotely evicted victim is never
	// restored to active capacity.
	ErrTwoPhaseRollbackRefused = errors.New("preempt: rollback refused after eviction submission")
	// ErrTwoPhaseRebindNotAllowed reports a rebind before every victim has both
	// release facts recorded and its lease terminalized.
	ErrTwoPhaseRebindNotAllowed = errors.New("preempt: rebind not allowed")
	// ErrTwoPhaseAlreadyRebound reports a second rebind of the same attempt.
	ErrTwoPhaseAlreadyRebound = errors.New("preempt: incoming pod already rebound")
	// ErrTwoPhaseBindFailed reports a bind that returned no lease.
	ErrTwoPhaseBindFailed = errors.New("preempt: incoming pod bind failed")
	// ErrTwoPhaseRestoreRejected reports an invalid persisted attempt snapshot.
	// Restore fails closed without changing leases or directory capacity.
	ErrTwoPhaseRestoreRejected = errors.New("preempt: two-phase eviction snapshot rejected")
)

// TwoPhaseStatus is the lifecycle phase of one two-phase eviction attempt.
type TwoPhaseStatus string

const (
	// TwoPhaseStatusDraining means at least one victim submission was accepted
	// and its capacity remains committed until both release facts are observed.
	TwoPhaseStatusDraining TwoPhaseStatus = "draining"
	// TwoPhaseStatusReleased means every planned victim was terminalized
	// through the evidence-gated lease transition and the incoming pod may bind.
	TwoPhaseStatusReleased TwoPhaseStatus = "released"
	// TwoPhaseStatusFailed means a submission or lifecycle observation failed.
	// Submitted victims still drain and may be observed, but rebind is denied.
	TwoPhaseStatusFailed TwoPhaseStatus = "failed"
	// TwoPhaseStatusAborted means the attempt was rolled back before any
	// eviction submission was accepted.
	TwoPhaseStatusAborted TwoPhaseStatus = "aborted"
	// TwoPhaseStatusRebound means the incoming pod was bound after all victims
	// released their capacity.
	TwoPhaseStatusRebound TwoPhaseStatus = "rebound"
)

// TwoPhaseVictimPhase is the local phase of one victim lease.
type TwoPhaseVictimPhase string

const (
	// TwoPhaseVictimPending means the victim was not submitted and its active
	// lease still holds capacity.
	TwoPhaseVictimPending TwoPhaseVictimPhase = "pending"
	// TwoPhaseVictimDraining means submission was accepted, the lease remains
	// active, and directory capacity remains committed.
	TwoPhaseVictimDraining TwoPhaseVictimPhase = "draining"
	// TwoPhaseVictimReleased means both release facts were observed and the
	// victim lease was terminalized through the evidence-gated transition.
	TwoPhaseVictimReleased TwoPhaseVictimPhase = "released"
	// TwoPhaseVictimFailed means submission was rejected or the eviction
	// lifecycle reported failure. The lease is not terminalized.
	TwoPhaseVictimFailed TwoPhaseVictimPhase = "failed"
	// TwoPhaseVictimAborted means the victim was aborted before submission.
	TwoPhaseVictimAborted TwoPhaseVictimPhase = "aborted"
)

// TwoPhaseHooks injects deterministic local boundaries. The production path
// does not call Kubernetes or any network client; callers provide fake or
// local adapters.
type TwoPhaseHooks struct {
	// SubmitEviction requests eviction of one victim. Return nil only when the
	// eviction API accepted the request. It must not mutate executor state.
	SubmitEviction func(victim model.Lease, attemptID, requestID string, nowMillis int64) error
	// BindIncoming optionally replaces tx.Bind while the executor transaction
	// lock is held. A nil hook uses tx.Bind unchanged. The hook must use tx
	// mutations and must not call Executor methods, which would deadlock.
	BindIncoming func(tx *execute.Tx, pod model.Pod, placement model.Placement, nowMillis int64) model.Lease
}

// TwoPhaseConfig names one attempt and the prefix used for generated eviction
// and observation request identifiers.
type TwoPhaseConfig struct {
	AttemptID     string
	RequestPrefix string
}

// TwoPhaseVictimSnapshot is the persisted state of one victim.
type TwoPhaseVictimSnapshot struct {
	LeaseID          string                    `json:"lease_id"`
	PodID            string                    `json:"pod_id"`
	Phase            TwoPhaseVictimPhase       `json:"phase"`
	Lifecycle        EvictionLifecycleSnapshot `json:"lifecycle"`
	ReleasedAtMillis int64                     `json:"released_at_millis,omitempty"`
	CapacityReturned bool                      `json:"capacity_returned,omitempty"`
}

// TwoPhaseSnapshot is the serializable state of one attempt. It is suitable
// for a local file or journal chosen by the caller; Restore validates it before
// adopting it and never returns capacity or rebinds as a side effect.
type TwoPhaseSnapshot struct {
	AttemptID       string                   `json:"attempt_id"`
	RequestPrefix   string                   `json:"request_prefix"`
	Status          TwoPhaseStatus           `json:"status"`
	Placement       model.Placement          `json:"placement"`
	IncomingPod     model.Pod                `json:"incoming_pod"`
	Victims         []TwoPhaseVictimSnapshot `json:"victims,omitempty"`
	IncomingLeaseID string                   `json:"incoming_lease_id,omitempty"`
	Failure         string                   `json:"failure,omitempty"`
}

type twoPhaseVictim struct {
	leaseID                string
	podID                  string
	phase                  TwoPhaseVictimPhase
	lifecycle              EvictionLifecycle
	releasedAtMillis       int64
	capacityReturned       bool
	podGoneAtMillis        int64
	deviceReleasedAtMillis int64
}

type twoPhaseAttempt struct {
	attemptID       string
	requestPrefix   string
	status          TwoPhaseStatus
	placement       model.Placement
	incomingPod     model.Pod
	victims         []twoPhaseVictim
	byLease         map[string]int
	incomingLeaseID string
	failure         string
}

// TwoPhaseEviction coordinates asynchronous preemption with evidence-gated
// terminalization. It is deterministic: callers supply timestamps and hooks,
// and no goroutine, clock, or cluster client is started. Mutating methods
// serialize on both its own mutex and the executor transaction mutex.
type TwoPhaseEviction struct {
	mu       sync.Mutex
	executor *execute.Executor
	hooks    TwoPhaseHooks
	attempt  *twoPhaseAttempt
}

// NewTwoPhaseEviction creates a coordinator over exec. Hooks are optional at
// construction; Start requires SubmitEviction and rejects a nil hook.
func NewTwoPhaseEviction(exec *execute.Executor, hooks TwoPhaseHooks) (*TwoPhaseEviction, error) {
	if exec == nil || exec.Directory == nil || exec.Leases == nil {
		return nil, fmt.Errorf("%w: executor is incomplete", ErrTwoPhaseInvalidState)
	}
	return &TwoPhaseEviction{executor: exec, hooks: hooks}, nil
}

// Start validates a feasible plan, creates one EvictionLifecycle per victim in
// plan order, and submits each eviction through SubmitEviction. An accepted
// submission moves the victim to draining while its lease remains active and
// its directory capacity remains committed. If a submission is rejected, the
// attempt becomes failed; earlier accepted victims remain draining and are not
// rolled back. No lease is terminalized and no directory capacity is returned
// during Start.
func (e *TwoPhaseEviction) Start(req Request, plan VictimPlan, placement model.Placement, config TwoPhaseConfig, nowMillis int64) (TwoPhaseSnapshot, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.attempt != nil {
		return TwoPhaseSnapshot{}, fmt.Errorf("%w: attempt already active", ErrTwoPhaseInvalidState)
	}
	if nowMillis < 0 {
		return TwoPhaseSnapshot{}, fmt.Errorf("%w: nowMillis must be >= 0", ErrTwoPhaseInvalidState)
	}
	if !validBoundedIdentifier(config.AttemptID, MaxEvictionAttemptIDBytes) {
		return TwoPhaseSnapshot{}, fmt.Errorf("%w: attempt_id must be printable non-space ASCII within %d bytes", ErrTwoPhaseInvalidState, MaxEvictionAttemptIDBytes)
	}
	if !validBoundedIdentifier(config.RequestPrefix, MaxEvictionRequestIDBytes) {
		return TwoPhaseSnapshot{}, fmt.Errorf("%w: request_prefix must be printable non-space ASCII within %d bytes", ErrTwoPhaseInvalidState, MaxEvictionRequestIDBytes)
	}
	if e.hooks.SubmitEviction == nil {
		return TwoPhaseSnapshot{}, fmt.Errorf("%w: SubmitEviction must be set", ErrTwoPhaseHookRequired)
	}

	var result TwoPhaseSnapshot
	err := e.executor.WithTransaction(func(tx *execute.Tx) error {
		victimLeases, preflightErr := validateTwoPhasePreflight(tx.Executor(), req, plan, placement)
		if preflightErr != nil {
			return preflightErr
		}
		victims := make([]twoPhaseVictim, 0, len(victimLeases))
		submitIDs := make([]string, len(victimLeases))
		failedIDs := make([]string, len(victimLeases))
		for index, victimLease := range victimLeases {
			lifecycleRequestID := fmt.Sprintf("%s-evict-%d", config.RequestPrefix, index)
			submitIDs[index] = fmt.Sprintf("%s-submit-%d", config.RequestPrefix, index)
			failedIDs[index] = fmt.Sprintf("%s-failed-%d", config.RequestPrefix, index)
			for _, generated := range []string{lifecycleRequestID, submitIDs[index], failedIDs[index]} {
				if !validBoundedIdentifier(generated, MaxEvictionRequestIDBytes) {
					return fmt.Errorf("%w: generated request_id %q exceeds %d printable ASCII bytes", ErrTwoPhaseInvalidState, generated, MaxEvictionRequestIDBytes)
				}
			}
			lifecycle, lifecycleErr := NewEvictionLifecycle(EvictionLifecycleConfig{
				LeaseID:   victimLease.ID,
				PodID:     victimLease.PodID,
				RequestID: lifecycleRequestID,
				AttemptID: config.AttemptID,
				NowMillis: nowMillis,
			})
			if lifecycleErr != nil {
				return lifecycleErr
			}
			victims = append(victims, twoPhaseVictim{
				leaseID:   victimLease.ID,
				podID:     victimLease.PodID,
				phase:     TwoPhaseVictimPending,
				lifecycle: lifecycle,
			})
		}
		attempt := &twoPhaseAttempt{
			attemptID:     config.AttemptID,
			requestPrefix: config.RequestPrefix,
			placement:     placement,
			incomingPod:   req.Pod,
			victims:       victims,
			byLease:       make(map[string]int, len(victims)),
		}
		for index := range attempt.victims {
			attempt.byLease[attempt.victims[index].leaseID] = index
		}
		for index := range attempt.victims {
			victim := &attempt.victims[index]
			// Revalidate the whole preflight while the executor transaction lock
			// is held immediately before each submission. A concurrent completion,
			// abort, reclaim, bind, or capacity change can therefore not slip
			// between the initial preflight and the hook call.
			if _, revalidateErr := validateTwoPhasePreflight(tx.Executor(), req, plan, placement); revalidateErr != nil {
				return revalidateErr
			}
			submitErr := e.hooks.SubmitEviction(victimLeases[index], config.AttemptID, submitIDs[index], nowMillis)
			if submitErr != nil {
				next, _, observationErr := victim.lifecycle.Observe(EvictionObservation{
					Kind: EvictionObservationFailed, RequestID: failedIDs[index], AttemptID: config.AttemptID, NowMillis: nowMillis,
				})
				if observationErr == nil {
					victim.lifecycle = next
				}
				victim.phase = TwoPhaseVictimFailed
				attempt.status = TwoPhaseStatusFailed
				attempt.failure = submitErr.Error()
				e.attempt = attempt
				result = snapshotTwoPhaseAttempt(attempt)
				return fmt.Errorf("preempt: submit eviction for lease %q: %w", victim.leaseID, submitErr)
			}
			next, _, observationErr := victim.lifecycle.Observe(EvictionObservation{
				Kind: EvictionObservationSubmissionAccepted, RequestID: submitIDs[index], AttemptID: config.AttemptID, NowMillis: nowMillis,
			})
			if observationErr != nil {
				victim.phase = TwoPhaseVictimFailed
				attempt.status = TwoPhaseStatusFailed
				attempt.failure = observationErr.Error()
				e.attempt = attempt
				result = snapshotTwoPhaseAttempt(attempt)
				return observationErr
			}
			victim.lifecycle = next
			victim.phase = TwoPhaseVictimDraining
		}
		if len(attempt.victims) == 0 {
			attempt.status = TwoPhaseStatusReleased
		} else {
			attempt.status = TwoPhaseStatusDraining
		}
		e.attempt = attempt
		result = snapshotTwoPhaseAttempt(attempt)
		return nil
	})
	if err != nil {
		return result, err
	}
	return result, nil
}

// Observe applies one eviction lifecycle observation for leaseID. On the
// transition to released (both PodGone and DeviceReleased recorded), it
// terminalizes the victim through the evidence-gated executor transition and
// returns directory capacity exactly once. Other evidence keeps the lease
// active and its capacity committed. Observations may arrive in any order
// accepted by EvictionLifecycle.
func (e *TwoPhaseEviction) Observe(leaseID string, observation EvictionObservation) (TwoPhaseSnapshot, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.observeLocked(leaseID, observation)
}

// ObservePodGone records pod_gone evidence with the current attempt identity.
func (e *TwoPhaseEviction) ObservePodGone(leaseID, requestID string, nowMillis int64) (TwoPhaseSnapshot, error) {
	return e.observeWithKind(leaseID, EvictionObservationPodGone, requestID, nowMillis)
}

// ObserveDeviceReleased records device_released evidence with the current
// attempt identity.
func (e *TwoPhaseEviction) ObserveDeviceReleased(leaseID, requestID string, nowMillis int64) (TwoPhaseSnapshot, error) {
	return e.observeWithKind(leaseID, EvictionObservationDeviceReleased, requestID, nowMillis)
}

func (e *TwoPhaseEviction) observeWithKind(leaseID string, kind EvictionObservationKind, requestID string, nowMillis int64) (TwoPhaseSnapshot, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.attempt == nil {
		return TwoPhaseSnapshot{}, fmt.Errorf("%w: no active attempt", ErrTwoPhaseInvalidState)
	}
	observation := EvictionObservation{
		Kind:      kind,
		RequestID: requestID,
		AttemptID: e.attempt.attemptID,
		NowMillis: nowMillis,
	}
	return e.observeLocked(leaseID, observation)
}

func (e *TwoPhaseEviction) observeLocked(leaseID string, observation EvictionObservation) (TwoPhaseSnapshot, error) {
	attempt := e.attempt
	if attempt == nil {
		return TwoPhaseSnapshot{}, fmt.Errorf("%w: no active attempt", ErrTwoPhaseInvalidState)
	}
	if attempt.status == TwoPhaseStatusAborted || attempt.status == TwoPhaseStatusRebound {
		return snapshotTwoPhaseAttempt(attempt), fmt.Errorf("%w: attempt is %s", ErrTwoPhaseInvalidState, attempt.status)
	}
	index, ok := attempt.byLease[leaseID]
	if !ok {
		return snapshotTwoPhaseAttempt(attempt), fmt.Errorf("%w: lease %q is not part of this attempt", ErrInvalidVictim, leaseID)
	}
	victim := &attempt.victims[index]
	next, replayed, err := victim.lifecycle.Observe(observation)
	if err != nil {
		return snapshotTwoPhaseAttempt(attempt), err
	}
	if replayed {
		return snapshotTwoPhaseAttempt(attempt), nil
	}
	switch observation.Kind {
	case EvictionObservationPodGone:
		victim.podGoneAtMillis = observation.NowMillis
	case EvictionObservationDeviceReleased:
		victim.deviceReleasedAtMillis = observation.NowMillis
	}
	switch next.State() {
	case EvictionStateReleased:
		if !next.RebindAllowed() || !next.Evidence().ReleaseConfirmed() {
			return snapshotTwoPhaseAttempt(attempt), fmt.Errorf("%w: lease %q release evidence is incomplete", ErrTwoPhaseInvalidState, leaseID)
		}
		podGoneAt := victim.podGoneAtMillis
		if podGoneAt <= 0 {
			podGoneAt = next.UpdatedAtMillis()
		}
		deviceReleasedAt := victim.deviceReleasedAtMillis
		if deviceReleasedAt < podGoneAt {
			// A device-release observation that predates Pod-gone cannot order
			// the terminal transition; anchor it at the later Pod-gone instant.
			deviceReleasedAt = podGoneAt
		}
		evidence := lease.TerminalEvidence{
			PodGone:                true,
			DeviceReleased:         true,
			ObservedAtMillis:       deviceReleasedAt,
			PodGoneAtMillis:        podGoneAt,
			DeviceReleasedAtMillis: deviceReleasedAt,
		}
		capacityReturned, releaseErr := e.releaseVictim(leaseID, victim.podID, evidence, observation.NowMillis)
		if releaseErr != nil {
			return snapshotTwoPhaseAttempt(attempt), releaseErr
		}
		victim.lifecycle = next
		victim.phase = TwoPhaseVictimReleased
		victim.releasedAtMillis = observation.NowMillis
		victim.capacityReturned = capacityReturned
		if attempt.status == TwoPhaseStatusDraining && attempt.allVictimsReleased() {
			attempt.status = TwoPhaseStatusReleased
		}
	case EvictionStateFailed:
		victim.lifecycle = next
		victim.phase = TwoPhaseVictimFailed
		if attempt.status == TwoPhaseStatusDraining {
			attempt.status = TwoPhaseStatusFailed
		}
		attempt.failure = "eviction observation failed"
	case EvictionStateAborted:
		victim.lifecycle = next
		victim.phase = TwoPhaseVictimAborted
		if attempt.status == TwoPhaseStatusDraining {
			attempt.status = TwoPhaseStatusFailed
		}
		attempt.failure = "eviction observation aborted"
	default:
		victim.lifecycle = next
		if victim.phase == TwoPhaseVictimPending {
			victim.phase = TwoPhaseVictimDraining
		}
	}
	return snapshotTwoPhaseAttempt(attempt), nil
}

// releaseVictim terminalizes an active victim lease through the evidence-gated
// executor transition and returns its directory capacity. A terminal lease
// observed after a restart is treated as already terminalized so capacity is
// never returned twice.
func (e *TwoPhaseEviction) releaseVictim(leaseID, podID string, evidence lease.TerminalEvidence, nowMillis int64) (bool, error) {
	capacityReturned := false
	err := e.executor.WithTransaction(func(tx *execute.Tx) error {
		current, ok := tx.Executor().Leases.Get(leaseID)
		if !ok {
			return fmt.Errorf("%w: lease %q not found", ErrInvalidVictim, leaseID)
		}
		if current.PodID != podID {
			return fmt.Errorf("%w: lease %q pod %q does not match %q", ErrInvalidVictim, leaseID, current.PodID, podID)
		}
		if current.State == model.LeaseActive {
			released, releaseErr := tx.EvictWithEvidence(leaseID, "preempt", nowMillis, evidence)
			if releaseErr != nil {
				return releaseErr
			}
			if !released {
				return fmt.Errorf("%w: lease %q was not released", ErrTwoPhaseInvalidState, leaseID)
			}
			capacityReturned = true
			return nil
		}
		if isTerminalLeaseState(current.State) {
			if err := validateTerminalVictimEvidence(e.executor, current, 0); err != nil {
				return fmt.Errorf("%w: terminal victim %q: %v", ErrTwoPhaseInvalidState, leaseID, err)
			}
			return nil
		}
		return fmt.Errorf("%w: lease %q is %s", ErrTwoPhaseInvalidState, leaseID, current.State)
	})
	if err != nil {
		return false, err
	}
	return capacityReturned, nil
}

// Rebind binds the incoming pod only after every victim is released and every
// lifecycle confirms both release facts. A bind failure never restores or
// resurrects a victim lease; the released capacity stays free.
func (e *TwoPhaseEviction) Rebind(nowMillis int64) (ExecutionResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	attempt := e.attempt
	if attempt == nil {
		return ExecutionResult{}, fmt.Errorf("%w: no active attempt", ErrTwoPhaseInvalidState)
	}
	if attempt.status == TwoPhaseStatusRebound {
		return ExecutionResult{}, fmt.Errorf("%w: incoming lease %q", ErrTwoPhaseAlreadyRebound, attempt.incomingLeaseID)
	}
	if attempt.status != TwoPhaseStatusReleased {
		return ExecutionResult{}, fmt.Errorf("%w: attempt status is %s", ErrTwoPhaseRebindNotAllowed, attempt.status)
	}
	if nowMillis < 0 {
		return ExecutionResult{}, fmt.Errorf("%w: nowMillis must be >= 0", ErrTwoPhaseInvalidState)
	}
	evicted := make([]string, 0, len(attempt.victims))
	for _, victim := range attempt.victims {
		if victim.phase != TwoPhaseVictimReleased ||
			!victim.lifecycle.RebindAllowed() ||
			!victim.lifecycle.Evidence().ReleaseConfirmed() {
			return ExecutionResult{}, fmt.Errorf("%w: victim %q has not confirmed release", ErrTwoPhaseRebindNotAllowed, victim.leaseID)
		}
		evicted = append(evicted, victim.leaseID)
	}
	var created model.Lease
	err := e.executor.WithTransaction(func(tx *execute.Tx) error {
		if e.hooks.BindIncoming != nil {
			created = e.hooks.BindIncoming(tx, attempt.incomingPod, attempt.placement, nowMillis)
		} else {
			created = tx.Bind(attempt.incomingPod, attempt.placement, nowMillis)
		}
		if created.ID == "" {
			return fmt.Errorf("%w: bind returned no lease", ErrTwoPhaseBindFailed)
		}
		return nil
	})
	if err != nil {
		return ExecutionResult{Evicted: evicted}, err
	}
	attempt.status = TwoPhaseStatusRebound
	attempt.incomingLeaseID = created.ID
	return ExecutionResult{Evicted: evicted, LeaseID: created.ID}, nil
}

// Rollback aborts an attempt only before any eviction submission was accepted.
// After submission acceptance it refuses and leaves every victim lease and
// directory reservation untouched, because a remote eviction cannot be undone
// locally.
func (e *TwoPhaseEviction) Rollback(nowMillis int64) (TwoPhaseSnapshot, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	attempt := e.attempt
	if attempt == nil {
		return TwoPhaseSnapshot{}, fmt.Errorf("%w: no active attempt", ErrTwoPhaseInvalidState)
	}
	if nowMillis < 0 {
		return snapshotTwoPhaseAttempt(attempt), fmt.Errorf("%w: nowMillis must be >= 0", ErrTwoPhaseInvalidState)
	}
	if attempt.status == TwoPhaseStatusAborted {
		return snapshotTwoPhaseAttempt(attempt), nil
	}
	for _, victim := range attempt.victims {
		if victim.lifecycle.Evidence().SubmissionAccepted ||
			victim.phase == TwoPhaseVictimDraining ||
			victim.phase == TwoPhaseVictimReleased {
			return snapshotTwoPhaseAttempt(attempt), fmt.Errorf("%w: victim %q phase %s", ErrTwoPhaseRollbackRefused, victim.leaseID, victim.phase)
		}
	}
	attempt.status = TwoPhaseStatusAborted
	attempt.failure = "rolled back before submission"
	return snapshotTwoPhaseAttempt(attempt), nil
}

// Snapshot returns a deep, serializable copy of the current attempt. A fresh
// coordinator with no attempt returns the zero value.
func (e *TwoPhaseEviction) Snapshot() TwoPhaseSnapshot {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.attempt == nil {
		return TwoPhaseSnapshot{}
	}
	return snapshotTwoPhaseAttempt(e.attempt)
}

// Restore adopts a persisted attempt after a restart. It validates every
// lifecycle, phase, and lease invariant before changing coordinator state and
// never terminalizes leases, returns capacity, or rebinds during adoption.
func (e *TwoPhaseEviction) Restore(snapshot TwoPhaseSnapshot) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.attempt != nil {
		return fmt.Errorf("%w: attempt already active", ErrTwoPhaseInvalidState)
	}
	var restored *twoPhaseAttempt
	err := e.executor.WithTransaction(func(tx *execute.Tx) error {
		var restoreErr error
		restored, restoreErr = restoreTwoPhaseAttempt(snapshot, tx.Executor())
		return restoreErr
	})
	if err != nil {
		return err
	}
	e.attempt = restored
	return nil
}

// Adopt is an alias for Restore used by a restarted process adopting an
// in-flight attempt snapshot.
func (e *TwoPhaseEviction) Adopt(snapshot TwoPhaseSnapshot) error {
	return e.Restore(snapshot)
}

func (a *twoPhaseAttempt) allVictimsReleased() bool {
	for _, victim := range a.victims {
		if victim.phase != TwoPhaseVictimReleased {
			return false
		}
	}
	return true
}

func snapshotTwoPhaseAttempt(attempt *twoPhaseAttempt) TwoPhaseSnapshot {
	snapshot := TwoPhaseSnapshot{
		AttemptID:       attempt.attemptID,
		RequestPrefix:   attempt.requestPrefix,
		Status:          attempt.status,
		Placement:       attempt.placement,
		IncomingPod:     attempt.incomingPod,
		IncomingLeaseID: attempt.incomingLeaseID,
		Failure:         attempt.failure,
	}
	if len(attempt.victims) > 0 {
		snapshot.Victims = make([]TwoPhaseVictimSnapshot, 0, len(attempt.victims))
		for _, victim := range attempt.victims {
			snapshot.Victims = append(snapshot.Victims, TwoPhaseVictimSnapshot{
				LeaseID:          victim.leaseID,
				PodID:            victim.podID,
				Phase:            victim.phase,
				Lifecycle:        victim.lifecycle.Snapshot(),
				ReleasedAtMillis: victim.releasedAtMillis,
				CapacityReturned: victim.capacityReturned,
			})
		}
	}
	return snapshot
}

// restoreTwoPhaseAttempt validates and rebuilds a persisted attempt without
// mutating leases or directory capacity. It checks envelope and lifecycle
// identity, victim phases against the current lease state, terminal evidence
// bounds, and status/victim consistency; any mismatch returns
// ErrTwoPhaseRestoreRejected rather than adopting a partial attempt.
func restoreTwoPhaseAttempt(snapshot TwoPhaseSnapshot, exec *execute.Executor) (*twoPhaseAttempt, error) {
	if !validBoundedIdentifier(snapshot.AttemptID, MaxEvictionAttemptIDBytes) {
		return nil, fmt.Errorf("%w: attempt_id %q is invalid", ErrTwoPhaseRestoreRejected, snapshot.AttemptID)
	}
	if !validBoundedIdentifier(snapshot.RequestPrefix, MaxEvictionRequestIDBytes) {
		return nil, fmt.Errorf("%w: request_prefix %q is invalid", ErrTwoPhaseRestoreRejected, snapshot.RequestPrefix)
	}
	if !validTwoPhaseStatus(snapshot.Status) {
		return nil, fmt.Errorf("%w: status %q is invalid", ErrTwoPhaseRestoreRejected, snapshot.Status)
	}
	if snapshot.IncomingPod.ID == "" || snapshot.IncomingPod.Slices < 0 || snapshot.IncomingPod.MemoryMiB < 0 ||
		snapshot.IncomingPod.Priority < 0 || snapshot.IncomingPod.DeadlineMillis < 0 ||
		snapshot.Placement.CardID == "" {
		return nil, fmt.Errorf("%w: incoming pod or placement is invalid", ErrTwoPhaseRestoreRejected)
	}
	if snapshot.IncomingLeaseID != "" && snapshot.Status != TwoPhaseStatusRebound {
		return nil, fmt.Errorf("%w: incoming lease is set outside a rebound attempt", ErrTwoPhaseRestoreRejected)
	}
	if snapshot.Status == TwoPhaseStatusRebound && snapshot.IncomingLeaseID == "" {
		return nil, fmt.Errorf("%w: rebound attempt has no incoming lease", ErrTwoPhaseRestoreRejected)
	}
	attempt := &twoPhaseAttempt{
		attemptID:       snapshot.AttemptID,
		requestPrefix:   snapshot.RequestPrefix,
		status:          snapshot.Status,
		placement:       snapshot.Placement,
		incomingPod:     snapshot.IncomingPod,
		byLease:         make(map[string]int, len(snapshot.Victims)),
		incomingLeaseID: snapshot.IncomingLeaseID,
		failure:         snapshot.Failure,
	}
	allReleased := true
	for index, saved := range snapshot.Victims {
		if saved.LeaseID == "" || saved.PodID == "" {
			return nil, fmt.Errorf("%w: victim identity is empty", ErrTwoPhaseRestoreRejected)
		}
		if _, duplicate := attempt.byLease[saved.LeaseID]; duplicate {
			return nil, fmt.Errorf("%w: duplicate victim %q", ErrTwoPhaseRestoreRejected, saved.LeaseID)
		}
		lifecycle, err := RestoreEvictionLifecycle(saved.Lifecycle)
		if err != nil {
			return nil, fmt.Errorf("%w: victim %q lifecycle: %v", ErrTwoPhaseRestoreRejected, saved.LeaseID, err)
		}
		identity := lifecycle.Identity()
		if identity.LeaseID != saved.LeaseID || identity.PodID != saved.PodID || identity.AttemptID != snapshot.AttemptID {
			return nil, fmt.Errorf("%w: victim %q lifecycle identity does not match", ErrTwoPhaseRestoreRejected, saved.LeaseID)
		}
		if !validTwoPhaseVictimPhase(saved.Phase) {
			return nil, fmt.Errorf("%w: victim %q phase %q is invalid", ErrTwoPhaseRestoreRejected, saved.LeaseID, saved.Phase)
		}
		if err := validateTwoPhaseVictimState(saved, lifecycle, exec); err != nil {
			return nil, err
		}
		if saved.CapacityReturned && saved.Phase != TwoPhaseVictimReleased {
			return nil, fmt.Errorf("%w: victim %q returned capacity without release", ErrTwoPhaseRestoreRejected, saved.LeaseID)
		}
		if saved.Phase != TwoPhaseVictimReleased {
			allReleased = false
		}
		attempt.byLease[saved.LeaseID] = index
		attempt.victims = append(attempt.victims, twoPhaseVictim{
			leaseID:          saved.LeaseID,
			podID:            saved.PodID,
			phase:            saved.Phase,
			lifecycle:        lifecycle,
			releasedAtMillis: saved.ReleasedAtMillis,
			capacityReturned: saved.CapacityReturned,
		})
		if lifecycle.Evidence().PodGone {
			attempt.victims[index].podGoneAtMillis = lifecycle.UpdatedAtMillis()
		}
		if lifecycle.Evidence().DeviceReleased {
			attempt.victims[index].deviceReleasedAtMillis = lifecycle.UpdatedAtMillis()
		}
	}
	if err := validateTwoPhaseStatusSnapshot(snapshot, attempt, allReleased); err != nil {
		return nil, err
	}
	return attempt, nil
}

// validateTwoPhaseVictimState checks the persisted victim phase against its
// lifecycle state and the executor's current lease. Released victims must have
// a terminal lease with persisted evidence; draining victims may be active or
// terminal with evidence (a restart may observe an already-completed release);
// other phases must still hold an active lease. It mutates nothing.
func validateTwoPhaseVictimState(saved TwoPhaseVictimSnapshot, lifecycle EvictionLifecycle, exec *execute.Executor) error {
	switch saved.Phase {
	case TwoPhaseVictimPending:
		if lifecycle.State() != EvictionStateRequested {
			return fmt.Errorf("%w: pending victim %q lifecycle state is %s", ErrTwoPhaseRestoreRejected, saved.LeaseID, lifecycle.State())
		}
	case TwoPhaseVictimDraining:
		switch lifecycle.State() {
		case EvictionStateSubmitted, EvictionStatePodTerminating, EvictionStateAwaitingPodGone, EvictionStateAwaitingRelease:
		default:
			return fmt.Errorf("%w: draining victim %q lifecycle state is %s", ErrTwoPhaseRestoreRejected, saved.LeaseID, lifecycle.State())
		}
		if !lifecycle.Evidence().SubmissionAccepted {
			return fmt.Errorf("%w: draining victim %q lacks submission acceptance", ErrTwoPhaseRestoreRejected, saved.LeaseID)
		}
	case TwoPhaseVictimReleased:
		if lifecycle.State() != EvictionStateReleased || !lifecycle.RebindAllowed() || !lifecycle.Evidence().ReleaseConfirmed() {
			return fmt.Errorf("%w: released victim %q lifecycle is not released", ErrTwoPhaseRestoreRejected, saved.LeaseID)
		}
		if saved.ReleasedAtMillis < lifecycle.UpdatedAtMillis() {
			return fmt.Errorf("%w: released victim %q timestamp precedes evidence", ErrTwoPhaseRestoreRejected, saved.LeaseID)
		}
	case TwoPhaseVictimFailed:
		if lifecycle.State() != EvictionStateFailed {
			return fmt.Errorf("%w: failed victim %q lifecycle state is %s", ErrTwoPhaseRestoreRejected, saved.LeaseID, lifecycle.State())
		}
	case TwoPhaseVictimAborted:
		if lifecycle.State() != EvictionStateAborted && lifecycle.State() != EvictionStateRequested {
			return fmt.Errorf("%w: aborted victim %q lifecycle state is %s", ErrTwoPhaseRestoreRejected, saved.LeaseID, lifecycle.State())
		}
	}
	current, ok := exec.Leases.Get(saved.LeaseID)
	if !ok {
		return fmt.Errorf("%w: victim lease %q not found", ErrInvalidVictim, saved.LeaseID)
	}
	if current.PodID != saved.PodID {
		return fmt.Errorf("%w: victim lease %q pod %q does not match snapshot %q", ErrInvalidVictim, saved.LeaseID, current.PodID, saved.PodID)
	}
	switch saved.Phase {
	case TwoPhaseVictimReleased:
		if !isTerminalLeaseState(current.State) {
			return fmt.Errorf("%w: released victim %q lease is %s", ErrTwoPhaseRestoreRejected, saved.LeaseID, current.State)
		}
		if err := validateTerminalVictimEvidence(exec, current, saved.ReleasedAtMillis); err != nil {
			return fmt.Errorf("%w: released victim %q: %v", ErrTwoPhaseRestoreRejected, saved.LeaseID, err)
		}
	case TwoPhaseVictimDraining:
		if current.State != model.LeaseActive && !isTerminalLeaseState(current.State) {
			return fmt.Errorf("%w: draining victim %q lease is %s", ErrTwoPhaseRestoreRejected, saved.LeaseID, current.State)
		}
		if isTerminalLeaseState(current.State) {
			if err := validateTerminalVictimEvidence(exec, current, 0); err != nil {
				return fmt.Errorf("%w: draining terminal victim %q: %v", ErrTwoPhaseRestoreRejected, saved.LeaseID, err)
			}
		}
	default:
		if current.State != model.LeaseActive {
			return fmt.Errorf("%w: victim %q lease is %s, want active", ErrTwoPhaseRestoreRejected, saved.LeaseID, current.State)
		}
	}
	return nil
}

func validateTerminalVictimEvidence(exec *execute.Executor, current model.Lease, releaseBoundMillis int64) error {
	stored, ok := exec.Leases.TerminalEvidenceFor(current.ID)
	if !ok {
		return fmt.Errorf("terminal lease has no persisted release evidence")
	}
	if err := stored.Validate(); err != nil {
		return err
	}
	if stored.ObservedAtMillis == 0 {
		return fmt.Errorf("release evidence has zero observation timestamp")
	}
	lower := current.ActivationMillis
	if lower == 0 {
		lower = current.StartMillis
	}
	if stored.PodGoneAtMillis > 0 || stored.DeviceReleasedAtMillis > 0 {
		if stored.PodGoneAtMillis <= 0 || stored.DeviceReleasedAtMillis <= 0 {
			return fmt.Errorf("release evidence v2 timestamps are incomplete")
		}
		if lower > 0 && stored.PodGoneAtMillis < lower {
			return fmt.Errorf("release evidence pod gone at %d precedes lease start %d", stored.PodGoneAtMillis, lower)
		}
		if stored.DeviceReleasedAtMillis < stored.PodGoneAtMillis {
			return fmt.Errorf("release evidence device released at %d precedes pod gone %d", stored.DeviceReleasedAtMillis, stored.PodGoneAtMillis)
		}
		if current.EndMillis > 0 && stored.DeviceReleasedAtMillis > current.EndMillis {
			return fmt.Errorf("release evidence device released at %d after terminal end %d", stored.DeviceReleasedAtMillis, current.EndMillis)
		}
		if releaseBoundMillis > 0 && stored.DeviceReleasedAtMillis > releaseBoundMillis {
			return fmt.Errorf("release evidence device released at %d after snapshot release time %d", stored.DeviceReleasedAtMillis, releaseBoundMillis)
		}
		return nil
	}
	if lower > 0 && stored.ObservedAtMillis < lower {
		return fmt.Errorf("release evidence observed at %d precedes lease start %d", stored.ObservedAtMillis, lower)
	}
	if current.EndMillis > 0 && stored.ObservedAtMillis > current.EndMillis {
		return fmt.Errorf("release evidence observed at %d after terminal end %d", stored.ObservedAtMillis, current.EndMillis)
	}
	if releaseBoundMillis > 0 && stored.ObservedAtMillis > releaseBoundMillis {
		return fmt.Errorf("release evidence observed at %d after snapshot release time %d", stored.ObservedAtMillis, releaseBoundMillis)
	}
	return nil
}

func validateTwoPhaseStatusSnapshot(snapshot TwoPhaseSnapshot, attempt *twoPhaseAttempt, allReleased bool) error {
	switch snapshot.Status {
	case TwoPhaseStatusDraining:
		if len(attempt.victims) == 0 {
			return fmt.Errorf("%w: draining attempt has no victims", ErrTwoPhaseRestoreRejected)
		}
		sawDraining := false
		for _, victim := range attempt.victims {
			switch victim.phase {
			case TwoPhaseVictimDraining:
				sawDraining = true
			case TwoPhaseVictimReleased:
			default:
				return fmt.Errorf("%w: draining attempt has victim %q in phase %s", ErrTwoPhaseRestoreRejected, victim.leaseID, victim.phase)
			}
		}
		if !sawDraining {
			return fmt.Errorf("%w: draining attempt has no draining victim", ErrTwoPhaseRestoreRejected)
		}
	case TwoPhaseStatusReleased, TwoPhaseStatusRebound:
		if !allReleased {
			return fmt.Errorf("%w: %s attempt has unreleased victims", ErrTwoPhaseRestoreRejected, snapshot.Status)
		}
	case TwoPhaseStatusFailed:
		if len(attempt.victims) > 0 && allReleased {
			return fmt.Errorf("%w: failed attempt has every victim released", ErrTwoPhaseRestoreRejected)
		}
	case TwoPhaseStatusAborted:
		for _, victim := range attempt.victims {
			if victim.lifecycle.Evidence().SubmissionAccepted ||
				victim.phase == TwoPhaseVictimDraining ||
				victim.phase == TwoPhaseVictimReleased {
				return fmt.Errorf("%w: aborted attempt victim %q was submitted", ErrTwoPhaseRestoreRejected, victim.leaseID)
			}
		}
	default:
		return fmt.Errorf("%w: unknown status %q", ErrTwoPhaseRestoreRejected, snapshot.Status)
	}
	return nil
}

func validTwoPhaseStatus(status TwoPhaseStatus) bool {
	switch status {
	case TwoPhaseStatusDraining, TwoPhaseStatusReleased, TwoPhaseStatusFailed, TwoPhaseStatusAborted, TwoPhaseStatusRebound:
		return true
	default:
		return false
	}
}

func validTwoPhaseVictimPhase(phase TwoPhaseVictimPhase) bool {
	switch phase {
	case TwoPhaseVictimPending, TwoPhaseVictimDraining, TwoPhaseVictimReleased, TwoPhaseVictimFailed, TwoPhaseVictimAborted:
		return true
	default:
		return false
	}
}

func isTerminalLeaseState(state model.LeaseState) bool {
	return state == model.LeaseReleased || state == model.LeaseExpired || state == model.LeaseFailed
}

func validateTwoPhasePreflight(exec *execute.Executor, req Request, plan VictimPlan, placement model.Placement) ([]model.Lease, error) {
	if !plan.Feasible {
		return nil, fmt.Errorf("%w: %s", ErrNotFeasible, plan.Reason)
	}
	if placement.CardID == "" || (req.Card.ID != "" && placement.CardID != req.Card.ID) {
		return nil, fmt.Errorf("%w: placement card %q does not match request card %q", ErrInvalidPlacement, placement.CardID, req.Card.ID)
	}
	card, ok := exec.Directory.Card(placement.CardID)
	if !ok {
		return nil, fmt.Errorf("%w: card %q not found", ErrInvalidPlacement, placement.CardID)
	}
	if placement.Node != "" && card.Node != "" && placement.Node != card.Node {
		return nil, fmt.Errorf("%w: placement node %q does not match card node %q", ErrInvalidPlacement, placement.Node, card.Node)
	}
	if card.MemoryMiB < 0 || card.SliceCount < 0 || card.UsedSlices < 0 ||
		card.UsedSlices > card.SliceCount || card.DeclaredFreeMiB < 0 || card.MeasuredFreeMiB < 0 || card.MeasuredUsedMiB < 0 ||
		card.DeclaredFreeMiB > card.MemoryMiB ||
		!validMemorySplit(card.MemoryMiB, card.MeasuredFreeMiB, card.MeasuredUsedMiB) {
		return nil, fmt.Errorf("%w: card %q has invalid capacity", ErrInvalidPlacement, placement.CardID)
	}
	if req.Pod.ID == "" || req.Pod.Slices < 0 || req.Pod.MemoryMiB < 0 || req.Pod.Priority < 0 || req.Pod.DeadlineMillis < 0 {
		return nil, fmt.Errorf("%w: incoming pod has invalid fields", ErrNotFeasible)
	}
	if err := req.FormPolicy.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNotFeasible, err)
	}
	if !validRequestClocks(req) {
		return nil, fmt.Errorf("%w: request has an invalid clock", ErrNotFeasible)
	}

	byLease := make(map[string]Victim, len(req.Victims))
	for _, victim := range req.Victims {
		if _, duplicate := byLease[victim.LeaseID]; duplicate {
			return nil, fmt.Errorf("%w: duplicate victim %q in request", ErrInvalidVictim, victim.LeaseID)
		}
		byLease[victim.LeaseID] = victim
	}
	seen := make(map[string]struct{}, len(plan.Order))
	leases := make([]model.Lease, 0, len(plan.Order))
	for _, leaseID := range plan.Order {
		if leaseID == "" {
			return nil, fmt.Errorf("%w: empty victim lease id", ErrInvalidVictim)
		}
		if _, duplicate := seen[leaseID]; duplicate {
			return nil, fmt.Errorf("%w: duplicate victim %q", ErrInvalidVictim, leaseID)
		}
		seen[leaseID] = struct{}{}
		victim, ok := byLease[leaseID]
		if !ok {
			return nil, fmt.Errorf("%w: planned victim %q is not in the request", ErrInvalidVictim, leaseID)
		}
		if !validProtection(victim.Protection) {
			return nil, fmt.Errorf("%w: victim %q has unknown protection %q", ErrInvalidVictim, leaseID, victim.Protection)
		}
		if !validVictimClocks(req, victim) {
			return nil, fmt.Errorf("%w: victim %q has an invalid start clock", ErrInvalidVictim, leaseID)
		}
		if victim.Protection == ProtectionNever {
			return nil, fmt.Errorf("%w: victim %q is protected (never)", ErrInvalidVictim, leaseID)
		}
		if recentVictim(req, victim) {
			return nil, fmt.Errorf("%w: victim %q is still inside its minimum runtime", ErrInvalidVictim, leaseID)
		}
		if victim.CardID != "" && victim.CardID != placement.CardID {
			return nil, fmt.Errorf("%w: victim %q is on card %q, not %q", ErrInvalidVictim, leaseID, victim.CardID, placement.CardID)
		}
		if victim.MemoryMiB < 0 || victim.Slices < 0 {
			return nil, fmt.Errorf("%w: victim %q has negative resources", ErrInvalidVictim, leaseID)
		}
		leaseRecord, ok := exec.Leases.Get(leaseID)
		if !ok || leaseRecord.State != model.LeaseActive {
			return nil, fmt.Errorf("%w: lease %q is not active", ErrInvalidVictim, leaseID)
		}
		if leaseRecord.Placement.CardID != placement.CardID {
			return nil, fmt.Errorf("%w: lease %q is on card %q, not %q", ErrInvalidVictim, leaseID, leaseRecord.Placement.CardID, placement.CardID)
		}
		if leaseRecord.MemoryMiB < 0 || leaseRecord.Slices < 0 {
			return nil, fmt.Errorf("%w: lease %q has negative resources", ErrInvalidVictim, leaseID)
		}
		if victim.PodID != leaseRecord.PodID || victim.Slices != leaseRecord.Slices || victim.MemoryMiB != leaseRecord.MemoryMiB {
			return nil, fmt.Errorf("%w: victim %q accounting does not match stored lease", ErrInvalidVictim, leaseID)
		}
		if victim.Priority != leaseRecord.Priority {
			return nil, fmt.Errorf("%w: victim %q priority does not match stored lease", ErrInvalidVictim, leaseID)
		}
		if (req.PrioritySet || req.Pod.Priority > 0) && leaseRecord.Priority >= req.Pod.Priority {
			return nil, fmt.Errorf("%w: victim %q priority %d is not lower than preemptor priority %d", ErrInvalidVictim, leaseID, leaseRecord.Priority, req.Pod.Priority)
		}
		leases = append(leases, leaseRecord)
	}
	var releasedMemory int64
	releasedSlices := 0
	for _, leaseRecord := range leases {
		if leaseRecord.MemoryMiB > card.MemoryMiB-releasedMemory {
			releasedMemory = card.MemoryMiB
		} else {
			releasedMemory += leaseRecord.MemoryMiB
		}
		if leaseRecord.Slices > card.SliceCount-releasedSlices {
			releasedSlices = card.SliceCount
		} else {
			releasedSlices += leaseRecord.Slices
		}
	}
	after := card
	if releasedMemory > after.MemoryMiB-after.MeasuredFreeMiB {
		after.MeasuredFreeMiB = after.MemoryMiB
	} else {
		after.MeasuredFreeMiB += releasedMemory
	}
	if releasedMemory > after.MemoryMiB-after.DeclaredFreeMiB {
		after.DeclaredFreeMiB = after.MemoryMiB
	} else {
		after.DeclaredFreeMiB += releasedMemory
	}
	if releasedMemory > after.MeasuredUsedMiB {
		after.MeasuredUsedMiB = 0
	} else {
		after.MeasuredUsedMiB -= releasedMemory
	}
	if releasedSlices > after.UsedSlices {
		after.UsedSlices = 0
	} else {
		after.UsedSlices -= releasedSlices
	}
	if decision := req.Gate.Check(req.Pod, after); !decision.Admit {
		return nil, fmt.Errorf("%w: gate rejects after actual victim release: %s", ErrNotFeasible, decision.Reason)
	}
	if decision := (feasibility.Checker{FormPolicy: req.FormPolicy}).Check(req.Pod, after); !decision.Admit {
		return nil, fmt.Errorf("%w: feasibility rejects after actual victim release: %s", ErrNotFeasible, decision.Reason)
	}
	return leases, nil
}
