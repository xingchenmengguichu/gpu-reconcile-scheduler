package lease

import (
	"errors"
	"fmt"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

// BindOptions binds a live preallocation lease to the exact Kubernetes objects
// that own it. ClaimID/ClaimUID are set after the ResourceClaim is created and
// PodUID after the actual Pod is created. Values are write-once: a non-empty
// field can never be changed to a different value.
type BindOptions struct {
	ClaimID   string
	ClaimUID  string
	PodUID    string
	RequestID string
	Caller    string
	Admin     bool
}

// BindWithOptions atomically records immutable claim/Pod bindings on a live
// lease. Repeating the same binding is a successful no-op; conflicting values
// or a terminal lease fail closed.
func (s *Store) BindWithOptions(leaseID string, nowMillis int64, opts BindOptions) (model.Lease, bool, error) {
	topts, err := TransitionOptions{
		Caller: opts.Caller, RequestID: opts.RequestID, Kind: "bind", Admin: opts.Admin,
	}.withKind("bind")
	if err != nil {
		return model.Lease{}, false, err
	}
	if nowMillis < 0 {
		return model.Lease{}, false, fmt.Errorf("lease: nowMillis must be >= 0")
	}
	if opts.ClaimID == "" && opts.ClaimUID == "" && opts.PodUID == "" {
		return model.Lease{}, false, fmt.Errorf("lease: bind requires at least one identity field")
	}
	for _, field := range []struct {
		name  string
		value string
	}{
		{"claim_id", opts.ClaimID}, {"claim_uid", opts.ClaimUID}, {"pod_uid", opts.PodUID},
	} {
		if !validLeaseToken(field.value) {
			return model.Lease{}, false, fmt.Errorf("lease: invalid %s", field.name)
		}
	}
	var result model.Lease
	replayed := false
	err = s.withWriterLock(func() error {
		if err := s.reloadLocked(); err != nil {
			return err
		}
		current, ok := s.manager.Get(leaseID)
		if !ok {
			return fmt.Errorf("%w: %q", ErrLeaseNotFound, leaseID)
		}
		if !callerAllowed(current, topts.Caller, topts.Admin) {
			return fmt.Errorf("%w: lease %q", ErrForbidden, leaseID)
		}
		if current.State != model.LeasePending && current.State != model.LeaseActive {
			return fmt.Errorf("%w: lease %q is terminal", ErrInvalidTransition, leaseID)
		}
		if s.ActivePolicy() && current.State == model.LeaseActive && opts.PodUID != "" && current.PodUID == "" {
			return fmt.Errorf("%w: lease %q is active; pod_uid cannot be bound after activation", ErrConflict, leaseID)
		}
		if err := checkTransitionClock(current, nowMillis); err != nil {
			return err
		}
		replay, err := transitionReplay(current, topts)
		if err != nil {
			return err
		}
		nextClaimID := current.ClaimID
		if opts.ClaimID != "" {
			if nextClaimID != "" && nextClaimID != opts.ClaimID {
				return fmt.Errorf("%w: lease %q claim id is already %q", ErrConflict, leaseID, nextClaimID)
			}
			nextClaimID = opts.ClaimID
		}
		nextClaimUID := current.ClaimUID
		if opts.ClaimUID != "" {
			if nextClaimUID != "" && nextClaimUID != opts.ClaimUID {
				return fmt.Errorf("%w: lease %q claim UID is already %q", ErrConflict, leaseID, nextClaimUID)
			}
			if nextClaimID == "" {
				return fmt.Errorf("%w: lease %q cannot bind claim UID without claim id", ErrConflict, leaseID)
			}
			nextClaimUID = opts.ClaimUID
		}
		nextPodUID := current.PodUID
		if opts.PodUID != "" {
			if nextPodUID != "" && nextPodUID != opts.PodUID {
				return fmt.Errorf("%w: lease %q pod UID is already %q", ErrConflict, leaseID, nextPodUID)
			}
			nextPodUID = opts.PodUID
		}
		if replay {
			if current.ClaimID != nextClaimID || current.ClaimUID != nextClaimUID || current.PodUID != nextPodUID {
				return fmt.Errorf("%w: request_id %q was already used for a different binding", ErrConflict, opts.RequestID)
			}
			result = current
			replayed = true
			return nil
		}
		if current.ClaimID == nextClaimID && current.ClaimUID == nextClaimUID && current.PodUID == nextPodUID {
			result = current
			replayed = true
			return nil
		}
		for _, other := range s.manager.List() {
			if other.ID == leaseID {
				continue
			}
			if nextClaimUID != "" && other.ClaimUID == nextClaimUID {
				return fmt.Errorf("%w: claim UID %q already belongs to lease %q", ErrConflict, nextClaimUID, other.ID)
			}
			if other.State != model.LeasePending && other.State != model.LeaseActive {
				continue
			}
			if nextClaimID != "" && other.ClaimID == nextClaimID {
				return fmt.Errorf("%w: claim %q already belongs to live lease %q", ErrConflict, nextClaimID, other.ID)
			}
		}
		before := s.manager.Snapshot()
		seq := s.manager.nextSequence()
		s.manager.mu.Lock()
		l := s.manager.leases[leaseID]
		l.ClaimID = nextClaimID
		l.ClaimUID = nextClaimUID
		l.PodUID = nextPodUID
		if nextPodUID != "" && l.PodBoundMillis == 0 {
			l.PodBoundMillis = nowMillis
		}
		s.manager.leases[leaseID] = l
		s.manager.mu.Unlock()
		updated := s.manager.setTransitionMetadata(leaseID, topts.Kind, topts.RequestID)
		if err := s.checkRevisionLocked(); err != nil {
			_ = restoreWithSequence(s.manager, before, seq)
			return err
		}
		if err := s.saveJournalLocked(s.manager.Snapshot(), s.tombstones, s.manager.terminalEvidenceSnapshot(), s.epoch, s.manager.nextSequence(), s.revision+1); err != nil {
			if errors.Is(err, ErrCommitUncertain) {
				s.revision++
				result = updated
				return fmt.Errorf("lease: persist bind: %w", err)
			}
			if errors.Is(err, ErrOutcomeUnknown) {
				result = updated
				return fmt.Errorf("lease: persist bind: %w", s.wrapUnknownOutcomeLocked(err))
			}
			_ = restoreWithSequence(s.manager, before, seq)
			return fmt.Errorf("lease: persist bind: %w", err)
		}
		s.revision++
		result = updated
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrCommitUncertain) || errors.Is(err, ErrOutcomeUnknown) {
			return result, replayed, err
		}
		return model.Lease{}, false, err
	}
	return result, replayed, nil
}
