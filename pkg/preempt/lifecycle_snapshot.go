package preempt

import "fmt"

// EvictionAppliedObservation is the replay record for one accepted lifecycle
// observation. It is exported so a lifecycle snapshot can be persisted and
// adopted after a restart.
type EvictionAppliedObservation struct {
	Kind      EvictionObservationKind `json:"kind"`
	AttemptID string                  `json:"attempt_id"`
}

// EvictionLifecycleSnapshot is a serializable copy of an EvictionLifecycle.
// RestoreEvictionLifecycle validates and rebuilds the lifecycle so an adopted
// eviction keeps its idempotency map, evidence, and state transitions.
type EvictionLifecycleSnapshot struct {
	LeaseID            string                                `json:"lease_id"`
	PodID              string                                `json:"pod_id"`
	RequestID          string                                `json:"request_id"`
	AttemptID          string                                `json:"attempt_id"`
	CreatedAtMillis    int64                                 `json:"created_at_millis"`
	UpdatedAtMillis    int64                                 `json:"updated_at_millis"`
	State              EvictionLifecycleState                `json:"state"`
	SubmissionAccepted bool                                  `json:"submission_accepted"`
	PodTerminating     bool                                  `json:"pod_terminating"`
	PodGone            bool                                  `json:"pod_gone"`
	DeviceReleased     bool                                  `json:"device_released"`
	Applied            map[string]EvictionAppliedObservation `json:"applied,omitempty"`
}

// Snapshot returns a serializable copy of the lifecycle. A zero-value lifecycle
// produces a snapshot that RestoreEvictionLifecycle rejects.
func (l EvictionLifecycle) Snapshot() EvictionLifecycleSnapshot {
	snapshot := EvictionLifecycleSnapshot{
		LeaseID:            l.identity.LeaseID,
		PodID:              l.identity.PodID,
		RequestID:          l.identity.RequestID,
		AttemptID:          l.identity.AttemptID,
		CreatedAtMillis:    l.createdAtMillis,
		UpdatedAtMillis:    l.updatedAtMillis,
		State:              l.state,
		SubmissionAccepted: l.evidence.SubmissionAccepted,
		PodTerminating:     l.evidence.PodTerminating,
		PodGone:            l.evidence.PodGone,
		DeviceReleased:     l.evidence.DeviceReleased,
	}
	if len(l.applied) > 0 {
		snapshot.Applied = make(map[string]EvictionAppliedObservation, len(l.applied))
		for requestID, applied := range l.applied {
			snapshot.Applied[requestID] = EvictionAppliedObservation{
				Kind:      applied.kind,
				AttemptID: applied.attemptID,
			}
		}
	}
	return snapshot
}

// RestoreEvictionLifecycle validates snapshot and returns an equivalent
// EvictionLifecycle. Invalid or inconsistent snapshots fail closed with an
// *EvictionLifecycleError wrapping ErrEvictionLifecycleInvalid.
func RestoreEvictionLifecycle(snapshot EvictionLifecycleSnapshot) (EvictionLifecycle, error) {
	base, err := NewEvictionLifecycle(EvictionLifecycleConfig{
		LeaseID:   snapshot.LeaseID,
		PodID:     snapshot.PodID,
		RequestID: snapshot.RequestID,
		AttemptID: snapshot.AttemptID,
		NowMillis: snapshot.CreatedAtMillis,
	})
	if err != nil {
		return EvictionLifecycle{}, err
	}
	if !snapshot.State.IsValid() {
		return EvictionLifecycle{}, invalidEvictionLifecycleError(
			EvictionReasonInvalidConfig,
			fmt.Sprintf("snapshot state %q is not valid", snapshot.State),
		)
	}
	if snapshot.UpdatedAtMillis < snapshot.CreatedAtMillis {
		return EvictionLifecycle{}, invalidEvictionLifecycleError(
			EvictionReasonClockRegression,
			fmt.Sprintf("snapshot updated_at_millis %d precedes created_at_millis %d", snapshot.UpdatedAtMillis, snapshot.CreatedAtMillis),
		)
	}
	evidence := EvictionEvidence{
		SubmissionAccepted: snapshot.SubmissionAccepted,
		PodTerminating:     snapshot.PodTerminating,
		PodGone:            snapshot.PodGone,
		DeviceReleased:     snapshot.DeviceReleased,
	}
	if !evidence.SubmissionAccepted && (evidence.PodTerminating || evidence.PodGone || evidence.DeviceReleased) {
		return EvictionLifecycle{}, invalidEvictionLifecycleError(
			EvictionReasonInvalidObservation,
			"snapshot has release evidence without submission acceptance",
		)
	}
	if snapshot.State != EvictionStateFailed && snapshot.State != EvictionStateAborted {
		if derived := deriveEvictionState(evidence); derived != snapshot.State {
			return EvictionLifecycle{}, invalidEvictionLifecycleError(
				EvictionReasonInvalidConfig,
				fmt.Sprintf("snapshot state %q does not match evidence state %q", snapshot.State, derived),
			)
		}
	}
	if snapshot.State == EvictionStateRequested {
		if evidence != (EvictionEvidence{}) || len(snapshot.Applied) != 0 || snapshot.UpdatedAtMillis != snapshot.CreatedAtMillis {
			return EvictionLifecycle{}, invalidEvictionLifecycleError(
				EvictionReasonInvalidConfig,
				"requested snapshot carries observations or updated timestamps",
			)
		}
	}
	if snapshot.State != EvictionStateRequested && len(snapshot.Applied) == 0 {
		return EvictionLifecycle{}, invalidEvictionLifecycleError(
			EvictionReasonInvalidConfig,
			"observed snapshot has no applied observations",
		)
	}
	applied := make(map[string]appliedEvictionObservation, len(snapshot.Applied))
	for requestID, entry := range snapshot.Applied {
		if !validBoundedIdentifier(requestID, MaxEvictionRequestIDBytes) {
			return EvictionLifecycle{}, invalidEvictionLifecycleError(
				EvictionReasonInvalidRequestID,
				fmt.Sprintf("snapshot applied request_id %q is invalid", requestID),
			)
		}
		if !entry.Kind.IsValid() {
			return EvictionLifecycle{}, invalidEvictionLifecycleError(
				EvictionReasonInvalidObservation,
				fmt.Sprintf("snapshot applied kind %q is invalid", entry.Kind),
			)
		}
		if entry.AttemptID != snapshot.AttemptID {
			return EvictionLifecycle{}, invalidEvictionLifecycleError(
				EvictionReasonAttemptMismatch,
				fmt.Sprintf("snapshot applied attempt_id %q does not match %q", entry.AttemptID, snapshot.AttemptID),
			)
		}
		applied[requestID] = appliedEvictionObservation{kind: entry.Kind, attemptID: entry.AttemptID}
	}
	base.updatedAtMillis = snapshot.UpdatedAtMillis
	base.state = snapshot.State
	base.evidence = evidence
	base.applied = applied
	return base, nil
}
