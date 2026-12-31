package lease

import (
	"errors"
	"fmt"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

// Selection is the placement and exact device chosen under the store writer
// lock by a select-and-reserve create. The store validates the selected card,
// device, and live-lease invariants before it persists the pending lease.
type Selection struct {
	Placement   model.Placement
	Card        model.Card
	DeviceID    string
	PartitionID string
}

// SelectionOptions configures a select-and-reserve create. CreateOptions
// carries the same metadata and idempotency keys as an explicit /reserve
// request. SelectAt runs under the writer lock with the reloaded lease set and
// the commit clock after replay resolution, so card selection and lease
// creation share one critical section. CheckAt and Check are rejected because
// SelectAt is the only decision callback for this path.
type SelectionOptions struct {
	CreateOptions
	SelectAt func(leases []model.Lease, commitNow int64) (Selection, error)
}

// ReserveSelectionWithOptions selects a card and exact device under the writer
// lock and creates one pending lease for pod. Replays resolve by RequestID or
// AllocationID before SelectAt runs and return the original lease without
// selecting again, including when the original lease is already terminal. A
// replay with another caller returns ErrForbidden; a replay with a different
// payload returns ErrConflict. Selection and pending-lease creation persist in
// one journal revision, so concurrent callers cannot select the same card when
// SelectAt excludes live leases.
func (s *Store) ReserveSelectionWithOptions(pod model.Pod, nowMillis int64, opts SelectionOptions) (model.Lease, bool, error) {
	if nowMillis < 0 {
		return model.Lease{}, false, fmt.Errorf("lease: nowMillis must be >= 0")
	}
	if opts.SelectAt == nil {
		return model.Lease{}, false, fmt.Errorf("%w: selection callback is required", ErrInvalidCreate)
	}
	if opts.Check != nil || opts.CheckAt != nil {
		return model.Lease{}, false, fmt.Errorf("%w: selection does not accept Check or CheckAt", ErrInvalidCreate)
	}
	var created model.Lease
	replayed := false
	err := s.withWriterLock(func() error {
		if err := s.reloadLocked(); err != nil {
			return err
		}
		leases := s.manager.List()
		if opts.RequestID != "" || opts.AllocationID != "" {
			existing, replay, err := s.matchSelectionReplay(leases, pod, opts)
			if err != nil {
				return err
			}
			if replay {
				created = existing
				replayed = true
				return nil
			}
		}
		commitNow := nowMillis
		if opts.Now != nil {
			commitNow = opts.Now()
			if commitNow < 0 {
				return fmt.Errorf("lease: commit clock returned a negative timestamp")
			}
		}
		if !ValidLeaseWindow(commitNow, opts.ScheduledStartMillis, opts.ScheduledEndMillis) {
			return fmt.Errorf("%w: invalid scheduled_start_millis/scheduled_end_millis window", ErrInvalidCreate)
		}
		if !ValidHardEnd(commitNow, opts.ScheduledStartMillis, opts.ScheduledEndMillis, opts.HardEndMillis) {
			return fmt.Errorf("%w: invalid hard_end_millis", ErrInvalidCreate)
		}
		selection, err := opts.SelectAt(leases, commitNow)
		if err != nil {
			return err
		}
		if err := validateSelection(selection); err != nil {
			return err
		}
		if err := checkAdmission(pod, selection.Placement, selection.Card, leases, selection.DeviceID, selection.PartitionID); err != nil {
			return err
		}
		if err := checkLiveLeaseIdentity(leases, opts.AllocationID, opts.ClaimID, opts.ClaimUID); err != nil {
			return err
		}
		created = s.manager.createWithDevice(
			pod, selection.Placement, model.LeasePending, commitNow,
			opts.RequestID, opts.Caller, selection.DeviceID, selection.PartitionID, opts.Source,
			opts.ClaimID, opts.AllocationID, opts.ClaimUID,
			opts.ScheduledStartMillis, opts.ScheduledEndMillis, opts.HardEndMillis,
		)
		if created.ID == "" {
			return fmt.Errorf("%w: lease manager rejected the create request", ErrInvalidCreate)
		}
		if err := s.checkRevisionLocked(); err != nil {
			s.manager.Claim(created.ID, []model.LeaseState{model.LeasePending}, model.LeaseFailed, commitNow)
			return err
		}
		if err := s.saveJournalLocked(s.manager.Snapshot(), s.tombstones, s.manager.terminalEvidenceSnapshot(), s.epoch, s.manager.nextSequence(), s.revision+1); err != nil {
			if errors.Is(err, ErrCommitUncertain) {
				s.revision++
				return fmt.Errorf("lease: persist admission: %w", err)
			}
			if errors.Is(err, ErrOutcomeUnknown) {
				return fmt.Errorf("lease: persist admission: %w", s.wrapUnknownOutcomeLocked(err))
			}
			s.manager.Claim(created.ID, []model.LeaseState{model.LeasePending}, model.LeaseFailed, commitNow)
			return fmt.Errorf("lease: persist admission: %w", err)
		}
		s.revision++
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrCommitUncertain) || errors.Is(err, ErrOutcomeUnknown) {
			return created, replayed, err
		}
		return model.Lease{}, false, err
	}
	return created, replayed, nil
}

func validateSelection(selection Selection) error {
	if selection.Card.ID == "" || selection.Placement.CardID == "" {
		return fmt.Errorf("%w: selection requires a card placement", ErrInvalidCreate)
	}
	if selection.Card.ID != selection.Placement.CardID {
		return fmt.Errorf("%w: selection card %q does not match placement card %q", ErrInvalidCreate, selection.Card.ID, selection.Placement.CardID)
	}
	if selection.Placement.Node != "" && selection.Card.Node != "" && selection.Placement.Node != selection.Card.Node {
		return fmt.Errorf("%w: selection node %q does not match card %q node %q", ErrInvalidCreate, selection.Placement.Node, selection.Card.ID, selection.Card.Node)
	}
	if selection.DeviceID == "" {
		return fmt.Errorf("%w: selection requires an exact device identity", ErrInvalidCreate)
	}
	pool, _, ok := model.ParseDeviceIdentity(selection.DeviceID)
	if !ok || pool == "" {
		return fmt.Errorf("%w: selected device %q must be a canonical pool/device identity", ErrInvalidCreate, selection.DeviceID)
	}
	return nil
}

// matchSelectionReplay resolves a select-and-reserve retry without requiring
// a placement from the caller. A request_id or allocation_id match returns the
// original lease as long as caller and payload identity agree; a reused key
// with a different payload or caller fails closed. Two keys that point to
// different leases are a conflict rather than an arbitrary winner.
func (s *Store) matchSelectionReplay(leases []model.Lease, pod model.Pod, opts SelectionOptions) (model.Lease, bool, error) {
	var byRequestID *model.Lease
	var byAllocation *model.Lease
	for i := range leases {
		existing := &leases[i]
		if opts.RequestID != "" && existing.RequestID == opts.RequestID {
			byRequestID = existing
		}
		if opts.AllocationID != "" && existing.AllocationID == opts.AllocationID {
			byAllocation = existing
		}
	}
	live := func(candidate *model.Lease) bool {
		return candidate != nil && (candidate.State == model.LeasePending || candidate.State == model.LeaseActive)
	}
	// A live lease always blocks a second allocation for the same identity. A
	// live successor may exist after an earlier terminal lease; prefer it over
	// the terminal predecessor instead of reporting a conflict.
	if live(byRequestID) || live(byAllocation) {
		if live(byRequestID) && live(byAllocation) && byRequestID.ID != byAllocation.ID {
			return model.Lease{}, false, fmt.Errorf("%w: request_id %q and allocation_id %q belong to different live leases", ErrConflict, opts.RequestID, opts.AllocationID)
		}
		if live(byAllocation) {
			byRequestID = byAllocation
		} else {
			byAllocation = byRequestID
		}
	}
	var candidate model.Lease
	switch {
	case byRequestID != nil && byAllocation != nil && byRequestID.ID != byAllocation.ID:
		return model.Lease{}, false, fmt.Errorf("%w: request_id %q and allocation_id %q belong to different leases", ErrConflict, opts.RequestID, opts.AllocationID)
	case byRequestID != nil:
		candidate = *byRequestID
	case byAllocation != nil:
		// A terminal predecessor is an idempotent replay only for its original
		// request ID (or an explicit allocation-only lookup). A fresh request ID
		// starts a new lease after an explicit terminal transition.
		if opts.RequestID == "" || byAllocation.RequestID == opts.RequestID {
			candidate = *byAllocation
		}
	}
	if candidate.ID != "" {
		if opts.Caller != "" && !opts.Admin && candidate.Caller != opts.Caller {
			return model.Lease{}, false, fmt.Errorf("%w: selection identity belongs to another caller", ErrForbidden)
		}
		if candidate.CreateKind != "" && candidate.CreateKind != "reserve" {
			return model.Lease{}, false, fmt.Errorf("%w: selection identity belongs to a different create kind", ErrConflict)
		}
		if !selectionPayloadMatches(candidate, pod, opts) {
			return model.Lease{}, false, fmt.Errorf("%w: selection identity was already used for a different request", ErrConflict)
		}
		return candidate, true, nil
	}
	if opts.RequestID != "" {
		if tomb, ok := s.tombstoneLocked(opts.RequestID); ok {
			if opts.Caller != "" && !opts.Admin && tomb.Caller != opts.Caller {
				return model.Lease{}, false, fmt.Errorf("%w: request_id %q belongs to another caller", ErrForbidden, opts.RequestID)
			}
			return model.Lease{}, false, &RequestCompactedError{RequestID: opts.RequestID, LeaseID: tomb.LeaseID, State: tomb.State}
		}
	}
	return model.Lease{}, false, nil
}

// selectionPayloadMatches compares the caller-supplied identity and request
// payload with an existing lease. Placement and device are intentionally not
// compared because the selection caller does not supply them; the stored
// lease keeps the original committed placement and exact device.
func selectionPayloadMatches(existing model.Lease, pod model.Pod, opts SelectionOptions) bool {
	podIdentityMatches := pod.PodUID == "" || existing.PodUID == pod.PodUID
	claimIdentityMatches := opts.ClaimUID == "" || existing.ClaimUID == opts.ClaimUID
	return existing.PodID == pod.ID && podIdentityMatches &&
		existing.DurationMillis == pod.DurationMillis &&
		existing.DeviceID != "" &&
		existing.ClaimID == opts.ClaimID && existing.AllocationID == opts.AllocationID &&
		claimIdentityMatches && existing.HardEndMillis == opts.HardEndMillis &&
		existing.Source == opts.Source && existing.ScheduledStartMillis == opts.ScheduledStartMillis &&
		existing.ScheduledEndMillis == opts.ScheduledEndMillis &&
		existing.Slices == pod.Slices && existing.MemoryMiB == pod.MemoryMiB &&
		existing.Tenant == pod.Tenant && existing.Sensitive == pod.Sensitive &&
		existing.Priority == pod.Priority && existing.DeadlineMillis == pod.DeadlineMillis
}
