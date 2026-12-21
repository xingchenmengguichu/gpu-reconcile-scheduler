package lease

import (
	"errors"
	"fmt"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

// ErrTerminalEvidenceRequired reports a terminal transition that requires
// release evidence but was called with missing or incomplete evidence.
var ErrTerminalEvidenceRequired = errors.New("lease: terminal evidence is required")

// ErrInvalidTerminalEvidence reports malformed release evidence, such as a
// negative or future observation timestamp.
var ErrInvalidTerminalEvidence = errors.New("lease: invalid terminal evidence")

// TerminalEvidence is the structured proof required before an active occupancy
// may become terminal when evidence enforcement is enabled. PodGone means the
// workload pod is terminated or deleted. DeviceReleased means the device or
// claim has been unprepared or released. ObservedAtMillis is the non-negative
// observation time of the evidence.
type TerminalEvidence struct {
	PodGone          bool  `json:"pod_gone"`
	DeviceReleased   bool  `json:"device_released"`
	ObservedAtMillis int64 `json:"observed_at_millis,omitempty"`
}

// Complete reports whether both release facts are present.
func (e TerminalEvidence) Complete() bool {
	return e.PodGone && e.DeviceReleased
}

// Validate checks that the timestamp is non-negative and both release facts
// are present. It returns ErrInvalidTerminalEvidence for a negative timestamp
// and ErrTerminalEvidenceRequired for missing release facts.
func (e TerminalEvidence) Validate() error {
	if e.ObservedAtMillis < 0 {
		return fmt.Errorf("%w: observed_at_millis %d must be >= 0", ErrInvalidTerminalEvidence, e.ObservedAtMillis)
	}
	if !e.PodGone {
		return fmt.Errorf("%w: pod_gone is required", ErrTerminalEvidenceRequired)
	}
	if !e.DeviceReleased {
		return fmt.Errorf("%w: device_released is required", ErrTerminalEvidenceRequired)
	}
	return nil
}

// RequiresTerminalEvidence reports whether l is an active occupancy that needs
// release evidence before terminalization when enforcement is enabled. Pending
// leases never bound a pod or device, so pending unreserve and abort keep their
// legacy behavior. Every active lease requires both PodGone and DeviceReleased,
// including card-level leases and exact-device, partition, preallocated, or
// claim-owned leases; the predicate is deliberately structural rather than
// limited to one lifecycle source.
func RequiresTerminalEvidence(l model.Lease) bool {
	return l.State == model.LeaseActive
}

// validateTransitionEvidence validates optional or required evidence for one
// terminal transition. Evidence supplied for an active lease must be complete
// even when enforcement is optional. A pending lease never requires evidence;
// a supplied payload only needs a non-negative, non-future timestamp.
func validateTransitionEvidence(leaseID string, state model.LeaseState, nowMillis int64, evidence *TerminalEvidence, required bool) error {
	active := state == model.LeaseActive
	if evidence == nil {
		if active && required {
			return fmt.Errorf("%w: lease %q requires pod_gone and device_released", ErrTerminalEvidenceRequired, leaseID)
		}
		return nil
	}
	if evidence.ObservedAtMillis < 0 {
		return fmt.Errorf("%w: lease %q observed_at_millis %d must be >= 0", ErrInvalidTerminalEvidence, leaseID, evidence.ObservedAtMillis)
	}
	if evidence.ObservedAtMillis > nowMillis {
		return fmt.Errorf("%w: lease %q observed_at_millis %d is after transition time %d", ErrInvalidTerminalEvidence, leaseID, evidence.ObservedAtMillis, nowMillis)
	}
	if active {
		if !evidence.PodGone {
			return fmt.Errorf("%w: lease %q requires pod_gone", ErrTerminalEvidenceRequired, leaseID)
		}
		if !evidence.DeviceReleased {
			return fmt.Errorf("%w: lease %q requires device_released", ErrTerminalEvidenceRequired, leaseID)
		}
	}
	return nil
}

// validateStoredTerminalEvidence checks evidence loaded from a journal or
// supplied to Restore. Records must reference a terminal lease, carry both
// release facts, and be observed no later than the terminal timestamp.
func validateStoredTerminalEvidence(evidence map[string]TerminalEvidence, leases map[string]model.Lease) error {
	for leaseID, record := range evidence {
		target, ok := leases[leaseID]
		if !ok {
			return fmt.Errorf("%w: evidence references unknown lease %q", ErrInvalidTerminalEvidence, leaseID)
		}
		if !isTerminal(target.State) {
			return fmt.Errorf("%w: evidence references non-terminal lease %q", ErrInvalidTerminalEvidence, leaseID)
		}
		if err := record.Validate(); err != nil {
			return fmt.Errorf("lease: %q stored %w", leaseID, err)
		}
		if record.ObservedAtMillis > target.EndMillis {
			return fmt.Errorf("%w: lease %q evidence observed at %d after terminal end %d", ErrInvalidTerminalEvidence, leaseID, record.ObservedAtMillis, target.EndMillis)
		}
	}
	return nil
}

// filterTerminalEvidence keeps evidence records whose lease is still present in
// leases and remains terminal. Compaction and raw Journal.Save use it so a
// removed or non-terminal lease cannot retain stale evidence.
func filterTerminalEvidence(evidence map[string]TerminalEvidence, leases []model.Lease) map[string]TerminalEvidence {
	if len(evidence) == 0 {
		return nil
	}
	terminal := make(map[string]struct{}, len(leases))
	for _, l := range leases {
		if isTerminal(l.State) {
			terminal[l.ID] = struct{}{}
		}
	}
	filtered := make(map[string]TerminalEvidence, len(evidence))
	for leaseID, record := range evidence {
		if _, ok := terminal[leaseID]; ok {
			filtered[leaseID] = record
		}
	}
	if len(filtered) == 0 {
		return nil
	}
	return filtered
}
