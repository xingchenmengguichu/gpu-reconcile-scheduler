package lease

import (
	"fmt"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

// RequestCompactedError reports that a create request_id refers to a terminal
// lease removed by compaction. It wraps ErrRequestCompacted and carries the
// removed lease identity so callers can derive a successor request without
// parsing the human-readable message.
type RequestCompactedError struct {
	RequestID string
	LeaseID   string
	State     model.LeaseState
}

func (e *RequestCompactedError) Error() string {
	if e == nil {
		return ErrRequestCompacted.Error()
	}
	return fmt.Sprintf("%v: request_id %q belongs to lease %q", ErrRequestCompacted, e.RequestID, e.LeaseID)
}

func (e *RequestCompactedError) Unwrap() error {
	return ErrRequestCompacted
}

// requestTombstone records a create request_id whose terminal lease was removed
// by compaction. It lets a late retry fail deterministically instead of
// creating a second lease. Tombstones are bounded by the retention window used
// by the serve maintenance loop.
type requestTombstone struct {
	RequestID       string           `json:"request_id"`
	Caller          string           `json:"caller,omitempty"`
	LeaseID         string           `json:"lease_id"`
	State           model.LeaseState `json:"state"`
	EndMillis       int64            `json:"end_millis,omitempty"`
	RemovedAtMillis int64            `json:"removed_at_millis,omitempty"`
}

func validateTombstones(tombstones []requestTombstone, leases []model.Lease) error {
	live := make(map[string]struct{}, len(leases))
	for _, l := range leases {
		if l.RequestID != "" {
			live[l.RequestID] = struct{}{}
		}
	}
	seen := make(map[string]struct{}, len(tombstones))
	for i, t := range tombstones {
		if t.RequestID == "" {
			return fmt.Errorf("lease: tombstone %d has empty request_id", i)
		}
		if _, duplicate := seen[t.RequestID]; duplicate {
			return fmt.Errorf("lease: duplicate tombstone for request_id %q", t.RequestID)
		}
		if _, duplicate := live[t.RequestID]; duplicate {
			return fmt.Errorf("lease: request_id %q exists in both leases and tombstones", t.RequestID)
		}
		if t.LeaseID == "" {
			return fmt.Errorf("lease: tombstone for request_id %q has empty lease_id", t.RequestID)
		}
		switch t.State {
		case model.LeaseReleased, model.LeaseExpired, model.LeaseFailed:
		default:
			return fmt.Errorf("lease: tombstone for request_id %q has non-terminal state %q", t.RequestID, t.State)
		}
		if t.EndMillis < 0 || t.RemovedAtMillis < 0 {
			return fmt.Errorf("lease: tombstone for request_id %q has a negative timestamp", t.RequestID)
		}
		seen[t.RequestID] = struct{}{}
	}
	return nil
}

func tombstoneForLease(l model.Lease, removedAtMillis int64) requestTombstone {
	return requestTombstone{
		RequestID:       l.RequestID,
		Caller:          l.Caller,
		LeaseID:         l.ID,
		State:           l.State,
		EndMillis:       l.EndMillis,
		RemovedAtMillis: removedAtMillis,
	}
}

func pruneTombstones(tombstones []requestTombstone, cutoffMillis int64) []requestTombstone {
	kept := tombstones[:0:0]
	for _, t := range tombstones {
		if t.RemovedAtMillis < cutoffMillis {
			continue
		}
		kept = append(kept, t)
	}
	return kept
}

func sameTombstones(a, b []requestTombstone) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (s *Store) tombstoneLocked(requestID string) (requestTombstone, bool) {
	for _, t := range s.tombstones {
		if t.RequestID == requestID {
			return t, true
		}
	}
	return requestTombstone{}, false
}
