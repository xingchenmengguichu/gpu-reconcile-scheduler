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
// observation time of the evidence; zero passes structural Validate but is
// rejected when active release evidence is recorded or persisted.
type TerminalEvidence struct {
	PodGone          bool   `json:"pod_gone"`
	DeviceReleased   bool   `json:"device_released"`
	ObservedAtMillis int64  `json:"observed_at_millis,omitempty"`
	LeaseID          string `json:"lease_id,omitempty"`
	PodUID           string `json:"pod_uid,omitempty"`
	CardID           string `json:"card_id,omitempty"`
	Node             string `json:"node,omitempty"`
	DeviceID         string `json:"device_id,omitempty"`
	PartitionID      string `json:"partition_id,omitempty"`
	ClaimUID         string `json:"claim_uid,omitempty"`
	ObservedBy       string `json:"observed_by,omitempty"`
	Reason           string `json:"reason,omitempty"`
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

// leaseHasBoundIdentity reports whether a lease carries a bound workload,
// device, or claim identity. A bound pending lease is no longer a bare hold: a
// timer cannot prove that the bound Pod/device stopped using capacity.
func leaseHasBoundIdentity(l model.Lease) bool {
	return l.PodUID != "" || l.DeviceID != "" || l.PartitionID != "" || l.ClaimID != "" || l.ClaimUID != ""
}

// RequiresTerminalEvidence reports whether l needs release evidence before
// terminalization when enforcement is enabled. Active leases always need both
// PodGone and DeviceReleased; pending leases with a bound Pod/device/claim
// identity also need evidence, while unbound pending holds keep timeout and
// unreserve behavior.
func RequiresTerminalEvidence(l model.Lease) bool {
	if l.State == model.LeaseActive {
		return true
	}
	return l.State == model.LeasePending && leaseHasBoundIdentity(l)
}

// validateEvidenceIdentity rejects evidence copied from another lease, Pod,
// card, device, partition, or claim when the target lease already carries that
// identity. Empty legacy identity fields remain compatible.
func validateEvidenceIdentity(l model.Lease, e TerminalEvidence) error {
	if e.LeaseID != "" && e.LeaseID != l.ID {
		return fmt.Errorf("%w: lease %q evidence references lease %q", ErrInvalidTerminalEvidence, l.ID, e.LeaseID)
	}
	if e.PodUID != "" && e.PodUID != l.PodUID {
		return fmt.Errorf("%w: lease %q evidence pod_uid %q does not match %q", ErrInvalidTerminalEvidence, l.ID, e.PodUID, l.PodUID)
	}
	if e.CardID != "" && e.CardID != l.Placement.CardID {
		return fmt.Errorf("%w: lease %q evidence card_id %q does not match %q", ErrInvalidTerminalEvidence, l.ID, e.CardID, l.Placement.CardID)
	}
	if e.Node != "" && e.Node != l.Placement.Node {
		return fmt.Errorf("%w: lease %q evidence node %q does not match %q", ErrInvalidTerminalEvidence, l.ID, e.Node, l.Placement.Node)
	}
	if e.DeviceID != "" && e.DeviceID != l.DeviceID {
		return fmt.Errorf("%w: lease %q evidence device_id %q does not match %q", ErrInvalidTerminalEvidence, l.ID, e.DeviceID, l.DeviceID)
	}
	if e.PartitionID != "" && e.PartitionID != l.PartitionID {
		return fmt.Errorf("%w: lease %q evidence partition_id %q does not match %q", ErrInvalidTerminalEvidence, l.ID, e.PartitionID, l.PartitionID)
	}
	if e.ClaimUID != "" && e.ClaimUID != l.ClaimUID {
		return fmt.Errorf("%w: lease %q evidence claim_uid %q does not match %q", ErrInvalidTerminalEvidence, l.ID, e.ClaimUID, l.ClaimUID)
	}
	return nil
}

// terminalEvidenceLowerBound returns the earliest instant a release
// observation may describe: the activation or Pod-bind time when recorded, or
// the start time for legacy leases without those fields.
func terminalEvidenceLowerBound(l model.Lease) int64 {
	lower := l.StartMillis
	if l.ActivationMillis > lower {
		lower = l.ActivationMillis
	}
	if l.PodBoundMillis > lower {
		lower = l.PodBoundMillis
	}
	return lower
}

// validateTransitionEvidence validates optional or required evidence for one
// terminal transition against the current lease lifetime. Evidence supplied for
// an active lease must be complete even when enforcement is optional, carry a
// nonzero observation timestamp at or after the lease activation/start time,
// and not be observed after the transition clock. A pending lease never
// requires evidence; a supplied payload only needs a non-negative, non-future
// timestamp to preserve legacy behavior.
func validateTransitionEvidence(current model.Lease, nowMillis int64, evidence *TerminalEvidence, required bool) error {
	leaseID := current.ID
	needsEvidence := RequiresTerminalEvidence(current)
	if evidence == nil {
		if needsEvidence && required {
			return fmt.Errorf("%w: lease %q requires pod_gone and device_released", ErrTerminalEvidenceRequired, leaseID)
		}
		return nil
	}
	if needsEvidence {
		if !evidence.PodGone {
			return fmt.Errorf("%w: lease %q requires pod_gone", ErrTerminalEvidenceRequired, leaseID)
		}
		if !evidence.DeviceReleased {
			return fmt.Errorf("%w: lease %q requires device_released", ErrTerminalEvidenceRequired, leaseID)
		}
	}
	if err := validateEvidenceIdentity(current, *evidence); err != nil {
		return err
	}
	if evidence.ObservedAtMillis < 0 {
		return fmt.Errorf("%w: lease %q observed_at_millis %d must be >= 0", ErrInvalidTerminalEvidence, leaseID, evidence.ObservedAtMillis)
	}
	if needsEvidence {
		if evidence.ObservedAtMillis == 0 {
			return fmt.Errorf("%w: lease %q observed_at_millis must be nonzero", ErrInvalidTerminalEvidence, leaseID)
		}
		if lower := terminalEvidenceLowerBound(current); evidence.ObservedAtMillis < lower {
			return fmt.Errorf("%w: lease %q observed_at_millis %d precedes lease start %d", ErrInvalidTerminalEvidence, leaseID, evidence.ObservedAtMillis, lower)
		}
	}
	if evidence.ObservedAtMillis > nowMillis {
		return fmt.Errorf("%w: lease %q observed_at_millis %d is after transition time %d", ErrInvalidTerminalEvidence, leaseID, evidence.ObservedAtMillis, nowMillis)
	}
	return nil
}

// validateStoredTerminalEvidence checks evidence loaded from a journal or
// supplied to Restore. Records must reference a terminal lease, carry both
// release facts, and be observed inside the terminal lease lifetime: nonzero,
// at or after the lease activation/start time, and no later than the terminal
// timestamp. Legacy completed/expired records without evidence are unchanged;
// any evidence that is present must satisfy these bounds.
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
		if err := validateEvidenceIdentity(target, record); err != nil {
			return err
		}
		if record.ObservedAtMillis == 0 {
			return fmt.Errorf("%w: lease %q stored evidence observed_at_millis must be nonzero", ErrInvalidTerminalEvidence, leaseID)
		}
		if lower := terminalEvidenceLowerBound(target); record.ObservedAtMillis < lower {
			return fmt.Errorf("%w: lease %q evidence observed at %d precedes lease start %d", ErrInvalidTerminalEvidence, leaseID, record.ObservedAtMillis, lower)
		}
		if record.ObservedAtMillis > target.EndMillis {
			return fmt.Errorf("%w: lease %q evidence observed at %d after terminal end %d", ErrInvalidTerminalEvidence, leaseID, record.ObservedAtMillis, target.EndMillis)
		}
	}
	return nil
}

// validateStoredTerminalEvidenceForLeases validates persisted evidence against
// a lease slice. Journal.Save uses it before rewriting evidence that survives
// compaction/filtering so a malformed record cannot be carried forward.
func validateStoredTerminalEvidenceForLeases(evidence map[string]TerminalEvidence, leases []model.Lease) error {
	if len(evidence) == 0 {
		return nil
	}
	byID := make(map[string]model.Lease, len(leases))
	for _, l := range leases {
		byID[l.ID] = l
	}
	return validateStoredTerminalEvidence(evidence, byID)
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
