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

// ErrPodUIDRequired reports an active-contract identity operation that needs a
// non-empty Pod UID, such as creating or activating an active lease.
var ErrPodUIDRequired = errors.New("lease: pod_uid is required")

// DefaultEvidenceMaxAgeMillis is the default maximum age of a device-release
// observation at a terminal transition on the active contract.
const DefaultEvidenceMaxAgeMillis int64 = 30_000

// TerminalEvidence is the structured proof required before an active occupancy
// may become terminal when evidence enforcement is enabled. PodGone means the
// workload pod is terminated or deleted. DeviceReleased means the device or
// claim has been unprepared or released. ObservedAtMillis is the non-negative
// observation time of the evidence; zero passes structural Validate but is
// rejected when active release evidence is recorded or persisted.
type TerminalEvidence struct {
	PodGone          bool  `json:"pod_gone"`
	DeviceReleased   bool  `json:"device_released"`
	ObservedAtMillis int64 `json:"observed_at_millis,omitempty"`
	// PodGoneAtMillis and DeviceReleasedAtMillis order the two release facts
	// for evidence v2. They are optional on legacy records and required on new
	// active terminal transitions.
	PodGoneAtMillis        int64  `json:"pod_gone_at_millis,omitempty"`
	DeviceReleasedAtMillis int64  `json:"device_released_at_millis,omitempty"`
	LeaseID                string `json:"lease_id,omitempty"`
	PodUID                 string `json:"pod_uid,omitempty"`
	CardID                 string `json:"card_id,omitempty"`
	Node                   string `json:"node,omitempty"`
	DeviceID               string `json:"device_id,omitempty"`
	PartitionID            string `json:"partition_id,omitempty"`
	ClaimUID               string `json:"claim_uid,omitempty"`
	ObservedBy             string `json:"observed_by,omitempty"`
	Reason                 string `json:"reason,omitempty"`
}

// Complete reports whether both release facts are present.
func (e TerminalEvidence) Complete() bool {
	return e.PodGone && e.DeviceReleased
}

// Validate checks that the timestamps are non-negative and both release facts
// are present. It returns ErrInvalidTerminalEvidence for a negative timestamp
// and ErrTerminalEvidenceRequired for missing release facts. Ordered v2
// timestamps are optional here for legacy records and are checked by the
// transition and restore validators.
func (e TerminalEvidence) Validate() error {
	if e.ObservedAtMillis < 0 {
		return fmt.Errorf("%w: observed_at_millis %d must be >= 0", ErrInvalidTerminalEvidence, e.ObservedAtMillis)
	}
	if e.PodGoneAtMillis < 0 {
		return fmt.Errorf("%w: pod_gone_at_millis %d must be >= 0", ErrInvalidTerminalEvidence, e.PodGoneAtMillis)
	}
	if e.DeviceReleasedAtMillis < 0 {
		return fmt.Errorf("%w: device_released_at_millis %d must be >= 0", ErrInvalidTerminalEvidence, e.DeviceReleasedAtMillis)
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
// unreserve behavior. A multi-card selection lease with no ClaimUID or PodUID
// is still only a reservation: the Pod gate has not been removed, so it may be
// aborted or expired without device-release evidence.
func RequiresTerminalEvidence(l model.Lease) bool {
	if l.State == model.LeaseActive {
		return true
	}
	if l.State != model.LeasePending {
		return false
	}
	if l.Source == model.LeaseSourceMultiCardDRA && l.ClaimUID == "" && l.PodUID == "" {
		return false
	}
	return leaseHasBoundIdentity(l)
}

// validateEvidenceIdentity rejects evidence copied from another lease, Pod,
// card, device, partition, or claim when the target lease already carries that
// identity. When activeEvidence is true, the evidence must echo the lease
// identity: a non-empty Pod UID equal to the lease Pod UID, lease_id, card_id,
// node, and any device, partition, or claim UID present on the lease. Empty
// legacy identity fields remain compatible when activeEvidence is false.
func validateEvidenceIdentity(l model.Lease, e TerminalEvidence, activeEvidence bool) error {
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
	if !activeEvidence {
		return nil
	}
	if e.PodUID == "" {
		return fmt.Errorf("%w: lease %q evidence requires pod_uid", ErrInvalidTerminalEvidence, l.ID)
	}
	if e.LeaseID == "" {
		return fmt.Errorf("%w: lease %q evidence requires lease_id", ErrInvalidTerminalEvidence, l.ID)
	}
	if e.CardID == "" {
		return fmt.Errorf("%w: lease %q evidence requires card_id", ErrInvalidTerminalEvidence, l.ID)
	}
	if l.Placement.Node != "" && e.Node == "" {
		return fmt.Errorf("%w: lease %q evidence requires node", ErrInvalidTerminalEvidence, l.ID)
	}
	if l.DeviceID != "" && e.DeviceID == "" {
		return fmt.Errorf("%w: lease %q evidence requires device_id", ErrInvalidTerminalEvidence, l.ID)
	}
	if l.PartitionID != "" && e.PartitionID == "" {
		return fmt.Errorf("%w: lease %q evidence requires partition_id", ErrInvalidTerminalEvidence, l.ID)
	}
	if l.ClaimUID != "" && e.ClaimUID == "" {
		return fmt.Errorf("%w: lease %q evidence requires claim_uid", ErrInvalidTerminalEvidence, l.ID)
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

// normalizeTransitionEvidence sets observed_at_millis to device_released_at_millis
// when both ordered v2 timestamps are present and observed_at_millis is not
// negative. A legacy payload without ordered timestamps and an invalid negative
// observation are left untouched so validation or replay comparison rejects
// them. Callers normalize both new transitions that require evidence and
// terminal replays, so a replayed payload compares equal to the persisted
// normalized record.
func normalizeTransitionEvidence(evidence *TerminalEvidence) {
	if evidence == nil || evidence.ObservedAtMillis < 0 {
		return
	}
	if evidence.PodGoneAtMillis > 0 && evidence.DeviceReleasedAtMillis > 0 {
		evidence.ObservedAtMillis = evidence.DeviceReleasedAtMillis
	}
}

// validateTransitionEvidence validates optional or required evidence for one
// terminal transition against the current lease lifetime. New terminal
// transitions for an active or bound pending lease require ordered v2
// timestamps: pod_gone_at_millis at or after the lease lower bound,
// device_released_at_millis at or after pod_gone_at_millis, both at or before
// the transition clock, and device_released_at_millis no older than the
// configured maximum evidence age. Missing, partial, v1, or stale evidence is
// rejected with ErrTerminalEvidenceRequired. An unbound pending lease never
// requires evidence; a supplied legacy payload only needs a non-negative,
// non-future timestamp.
func validateTransitionEvidence(current model.Lease, nowMillis int64, evidence *TerminalEvidence, required bool, activePolicy bool, evidenceMaxAgeMillis int64) error {
	leaseID := current.ID
	needsEvidence := RequiresTerminalEvidence(current)
	if evidence == nil {
		if needsEvidence && (required || activePolicy) {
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
		if evidence.PodGoneAtMillis < 0 {
			return fmt.Errorf("%w: lease %q pod_gone_at_millis %d must be >= 0", ErrInvalidTerminalEvidence, leaseID, evidence.PodGoneAtMillis)
		}
		if evidence.DeviceReleasedAtMillis < 0 {
			return fmt.Errorf("%w: lease %q device_released_at_millis %d must be >= 0", ErrInvalidTerminalEvidence, leaseID, evidence.DeviceReleasedAtMillis)
		}
		if evidence.PodGoneAtMillis == 0 || evidence.DeviceReleasedAtMillis == 0 {
			return fmt.Errorf("%w: lease %q requires nonzero pod_gone_at_millis and device_released_at_millis", ErrTerminalEvidenceRequired, leaseID)
		}
	}
	if err := validateEvidenceIdentity(current, *evidence, activePolicy && needsEvidence); err != nil {
		return err
	}
	if evidence.ObservedAtMillis < 0 {
		return fmt.Errorf("%w: lease %q observed_at_millis %d must be >= 0", ErrInvalidTerminalEvidence, leaseID, evidence.ObservedAtMillis)
	}
	if evidence.ObservedAtMillis > nowMillis {
		return fmt.Errorf("%w: lease %q observed_at_millis %d is after transition time %d", ErrInvalidTerminalEvidence, leaseID, evidence.ObservedAtMillis, nowMillis)
	}
	if needsEvidence {
		lower := terminalEvidenceLowerBound(current)
		if evidence.PodGoneAtMillis < lower {
			return fmt.Errorf("%w: lease %q pod_gone_at_millis %d precedes lease start %d", ErrInvalidTerminalEvidence, leaseID, evidence.PodGoneAtMillis, lower)
		}
		if evidence.DeviceReleasedAtMillis < evidence.PodGoneAtMillis {
			return fmt.Errorf("%w: lease %q device_released_at_millis %d precedes pod_gone_at_millis %d", ErrInvalidTerminalEvidence, leaseID, evidence.DeviceReleasedAtMillis, evidence.PodGoneAtMillis)
		}
		if evidence.PodGoneAtMillis > nowMillis {
			return fmt.Errorf("%w: lease %q pod_gone_at_millis %d is after transition time %d", ErrInvalidTerminalEvidence, leaseID, evidence.PodGoneAtMillis, nowMillis)
		}
		if evidence.DeviceReleasedAtMillis > nowMillis {
			return fmt.Errorf("%w: lease %q device_released_at_millis %d is after transition time %d", ErrInvalidTerminalEvidence, leaseID, evidence.DeviceReleasedAtMillis, nowMillis)
		}
		if evidenceMaxAgeMillis > 0 && nowMillis-evidence.DeviceReleasedAtMillis > evidenceMaxAgeMillis {
			return fmt.Errorf("%w: lease %q device_released_at_millis %d is older than evidence max age %d", ErrTerminalEvidenceRequired, leaseID, evidence.DeviceReleasedAtMillis, evidenceMaxAgeMillis)
		}
		normalizeTransitionEvidence(evidence)
	}
	return nil
}

// validateStoredTerminalEvidence checks evidence loaded from a journal or
// supplied to Restore. Records must reference a terminal lease, carry both
// release facts, and describe observations inside the terminal lease lifetime.
// Already-persisted legacy records that lack both v2 timestamps remain readable
// and are validated by the v1 observed_at_millis rules. V2 records must carry
// both ordered timestamps and keep observed_at_millis consistent when present.
// Legacy completed/expired records without evidence are unchanged.
func validateStoredTerminalEvidence(evidence map[string]TerminalEvidence, leases map[string]model.Lease, activePolicy bool) error {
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
		if err := validateEvidenceIdentity(target, record, activePolicy); err != nil {
			return err
		}
		lower := terminalEvidenceLowerBound(target)
		legacy := record.PodGoneAtMillis == 0 && record.DeviceReleasedAtMillis == 0
		if legacy {
			if record.ObservedAtMillis == 0 {
				return fmt.Errorf("%w: lease %q stored evidence observed_at_millis must be nonzero", ErrInvalidTerminalEvidence, leaseID)
			}
			if record.ObservedAtMillis < lower {
				return fmt.Errorf("%w: lease %q evidence observed at %d precedes lease start %d", ErrInvalidTerminalEvidence, leaseID, record.ObservedAtMillis, lower)
			}
			if record.ObservedAtMillis > target.EndMillis {
				return fmt.Errorf("%w: lease %q evidence observed at %d after terminal end %d", ErrInvalidTerminalEvidence, leaseID, record.ObservedAtMillis, target.EndMillis)
			}
			continue
		}
		if record.PodGoneAtMillis <= 0 || record.DeviceReleasedAtMillis <= 0 {
			return fmt.Errorf("%w: lease %q stored evidence requires both pod_gone_at_millis and device_released_at_millis", ErrInvalidTerminalEvidence, leaseID)
		}
		if record.PodGoneAtMillis < lower {
			return fmt.Errorf("%w: lease %q evidence pod gone at %d precedes lease start %d", ErrInvalidTerminalEvidence, leaseID, record.PodGoneAtMillis, lower)
		}
		if record.DeviceReleasedAtMillis < record.PodGoneAtMillis {
			return fmt.Errorf("%w: lease %q evidence device released at %d precedes pod gone %d", ErrInvalidTerminalEvidence, leaseID, record.DeviceReleasedAtMillis, record.PodGoneAtMillis)
		}
		if record.DeviceReleasedAtMillis > target.EndMillis {
			return fmt.Errorf("%w: lease %q evidence device released at %d after terminal end %d", ErrInvalidTerminalEvidence, leaseID, record.DeviceReleasedAtMillis, target.EndMillis)
		}
		if record.ObservedAtMillis != 0 && record.ObservedAtMillis != record.DeviceReleasedAtMillis {
			return fmt.Errorf("%w: lease %q evidence observed at %d does not match device release %d", ErrInvalidTerminalEvidence, leaseID, record.ObservedAtMillis, record.DeviceReleasedAtMillis)
		}
	}
	return nil
}

// validateStoredTerminalEvidenceForLeases validates persisted evidence against
// a lease slice. Journal.Save uses it before rewriting evidence that survives
// compaction/filtering so a malformed record cannot be carried forward.
func validateStoredTerminalEvidenceForLeases(evidence map[string]TerminalEvidence, leases []model.Lease, activePolicy bool) error {
	if len(evidence) == 0 {
		return nil
	}
	byID := make(map[string]model.Lease, len(leases))
	for _, l := range leases {
		byID[l.ID] = l
	}
	return validateStoredTerminalEvidence(evidence, byID, activePolicy)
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
