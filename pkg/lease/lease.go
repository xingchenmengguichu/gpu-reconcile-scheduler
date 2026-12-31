// Package lease owns occupancy contracts: lease state transitions, terminal
// release evidence rules, card snapshot overlays, and the single-writer
// journal store. It enforces lease identity and conflict invariants, but not
// the telemetry gate, card ownership manifest, or directory capacity; callers
// bind those atomically through the Store create and transition paths.
package lease

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

// Manager is an in-memory lease store.
type Manager struct {
	mu                            sync.Mutex
	leases                        map[string]model.Lease
	terminalEvidence              map[string]TerminalEvidence
	requireTerminalEvidence       bool
	requireTerminalEvidencePinned bool
	activePolicy                  bool
	activePolicyPinned            bool
	evidenceMaxAgeMillis          int64
	seq                           int
}

// New creates an empty legacy lease manager. It keeps the historical evidence
// policy unless strict enforcement is enabled later. New active-path callers
// should use NewActive.
func New() *Manager {
	return &Manager{
		leases:           make(map[string]model.Lease),
		terminalEvidence: make(map[string]TerminalEvidence),
	}
}

// NewActive creates an empty lease manager for the active contract. Active
// leases require complete PodGone and DeviceReleased evidence before any
// terminal transition, and the idle timer never reclaims an active lease. The
// evidence requirement cannot be disabled afterwards.
func NewActive() *Manager {
	m := New()
	m.requireTerminalEvidence = true
	m.requireTerminalEvidencePinned = true
	m.activePolicy = true
	m.activePolicyPinned = true
	m.evidenceMaxAgeMillis = DefaultEvidenceMaxAgeMillis
	return m
}

// SetRequireTerminalEvidence toggles strict evidence enforcement for this
// manager. A manager created by NewActive pins the policy: once true, a later
// false call is ignored so a runtime caller cannot downgrade the active
// evidence contract. Legacy managers may still toggle the policy for explicit
// compatibility paths. When enabled, Release, Claim, and Reclaim reject or
// skip active leases that lack complete TerminalEvidence. Pending leases are
// unchanged.
func (m *Manager) SetRequireTerminalEvidence(require bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !require && (m.requireTerminalEvidencePinned || m.activePolicy) {
		return
	}
	m.requireTerminalEvidence = require
}

// RequireTerminalEvidence reports whether strict evidence enforcement is on.
func (m *Manager) RequireTerminalEvidence() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.requireTerminalEvidence || m.activePolicy
}

// SetActivePolicy enables or disables the active identity policy. Enabling is
// permanent: active leases require Pod identity, activation requires a bound
// Pod UID, and terminal evidence must echo the lease identity. Active policy
// also requires complete terminal evidence. Once enabled, a later false call is
// ignored so a runtime caller or restored journal cannot weaken it.
func (m *Manager) SetActivePolicy(active bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !active && m.activePolicyPinned {
		return
	}
	m.activePolicy = active
	if active {
		m.activePolicyPinned = true
		m.requireTerminalEvidence = true
		if m.evidenceMaxAgeMillis <= 0 {
			m.evidenceMaxAgeMillis = DefaultEvidenceMaxAgeMillis
		}
	}
}

// ActivePolicy reports whether the active identity policy is enabled.
func (m *Manager) ActivePolicy() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.activePolicy
}

// SetEvidenceMaxAgeMillis configures the maximum age of the device-release
// observation accepted by a new terminal transition. Zero disables the age
// check on the legacy path, while the active policy requires a positive bound.
func (m *Manager) SetEvidenceMaxAgeMillis(maxAgeMillis int64) error {
	if maxAgeMillis < 0 {
		return fmt.Errorf("lease: evidence max age must be >= 0")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.activePolicy && maxAgeMillis == 0 {
		return fmt.Errorf("lease: active evidence max age must be > 0")
	}
	m.evidenceMaxAgeMillis = maxAgeMillis
	return nil
}

// EvidenceMaxAgeMillis returns the configured maximum age of a device-release
// observation at a terminal transition.
func (m *Manager) EvidenceMaxAgeMillis() int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.evidenceMaxAgeMillis
}

// TerminalEvidenceFor returns the persisted release evidence for a terminal
// lease. The boolean is false when no evidence was recorded.
func (m *Manager) TerminalEvidenceFor(leaseID string) (TerminalEvidence, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	record, ok := m.terminalEvidence[leaseID]
	return record, ok
}

func (m *Manager) terminalEvidenceSnapshot() map[string]TerminalEvidence {
	m.mu.Lock()
	defer m.mu.Unlock()
	return copyTerminalEvidence(m.terminalEvidence)
}

func copyTerminalEvidence(evidence map[string]TerminalEvidence) map[string]TerminalEvidence {
	if len(evidence) == 0 {
		return nil
	}
	copied := make(map[string]TerminalEvidence, len(evidence))
	for leaseID, record := range evidence {
		copied[leaseID] = record
	}
	return copied
}

func cloneTransitionHistory(history []model.LeaseTransition) []model.LeaseTransition {
	if len(history) == 0 {
		return nil
	}
	copied := make([]model.LeaseTransition, len(history))
	copy(copied, history)
	return copied
}

// cloneLease returns a lease whose mutable slice metadata is owned by the
// caller. Manager and Store never expose their internal transition history.
func cloneLease(l model.Lease) model.Lease {
	l.TransitionHistory = cloneTransitionHistory(l.TransitionHistory)
	return l
}

// transitionStateLocked is the single place a lease state changes and its
// transition history is appended. FromState is the state before the change, so
// creation (which starts from the zero state) records an empty FromState. The
// caller must hold m.mu or own l before inserting it into the map.
func (m *Manager) transitionStateLocked(l *model.Lease, to model.LeaseState, operation string, atMillis int64, requestID string) {
	from := l.State
	l.State = to
	l.TransitionHistory = append(l.TransitionHistory, model.LeaseTransition{
		Sequence:  len(l.TransitionHistory) + 1,
		FromState: from,
		ToState:   to,
		Operation: operation,
		AtMillis:  atMillis,
		RequestID: requestID,
	})
}

// Acquire creates an active lease for a pod. The caller must already have
// reserved the placement in the directory.
func (m *Manager) Acquire(pod model.Pod, placement model.Placement, nowMillis int64) model.Lease {
	return m.create(pod, placement, model.LeaseActive, nowMillis, "", "")
}

// Reserve creates a pending lease. The caller must have reserved the placement
// in the directory. PreBind activates the lease; Unreserve releases it.
func (m *Manager) Reserve(pod model.Pod, placement model.Placement, nowMillis int64) model.Lease {
	return m.create(pod, placement, model.LeasePending, nowMillis, "", "")
}

func (m *Manager) create(pod model.Pod, placement model.Placement, state model.LeaseState, nowMillis int64, requestID, caller string) model.Lease {
	return m.createWithDevice(pod, placement, state, nowMillis, requestID, caller, "", "", "", "", "", "", 0, 0, 0)
}

func (m *Manager) createWithDevice(pod model.Pod, placement model.Placement, state model.LeaseState, nowMillis int64, requestID, caller, deviceID, partitionID, source, claimID, allocationID, claimUID string, scheduledStart, scheduledEnd, hardEnd int64) model.Lease {
	if nowMillis < 0 || pod.ID == "" || pod.Slices < 0 || pod.MemoryMiB < 0 ||
		pod.Priority < 0 || pod.DeadlineMillis < 0 || pod.DurationMillis < 0 || placement.CardID == "" ||
		!validLeaseToken(pod.PodUID) || !validLeaseToken(deviceID) || !validLeaseToken(partitionID) || !validLeaseToken(source) ||
		!validLeaseToken(claimID) || !validLeaseToken(allocationID) || !validLeaseToken(claimUID) ||
		!ValidLeaseWindow(nowMillis, scheduledStart, scheduledEnd) ||
		!ValidHardEnd(nowMillis, scheduledStart, scheduledEnd, hardEnd) {
		return model.Lease{}
	}
	if claimUID != "" && claimID == "" {
		return model.Lease{}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if state == model.LeaseActive && m.activePolicy && pod.PodUID == "" {
		return model.Lease{}
	}
	m.seq++
	id := fmt.Sprintf("lease-%d", m.seq)
	createKind := "admit"
	if state == model.LeasePending {
		createKind = "reserve"
	}
	l := model.Lease{
		ID:                   id,
		PodID:                pod.ID,
		PodUID:               pod.PodUID,
		Placement:            placement,
		StartMillis:          nowMillis,
		DurationMillis:       pod.DurationMillis,
		DeviceID:             deviceID,
		PartitionID:          partitionID,
		ClaimID:              claimID,
		AllocationID:         allocationID,
		ClaimUID:             claimUID,
		HardEndMillis:        hardEnd,
		Source:               source,
		ScheduledStartMillis: scheduledStart,
		ScheduledEndMillis:   scheduledEnd,
		LastActiveMillis:     nowMillis,
		MemoryMiB:            pod.MemoryMiB,
		Slices:               pod.Slices,
		Tenant:               pod.Tenant,
		Sensitive:            pod.Sensitive,
		Priority:             pod.Priority,
		DeadlineMillis:       pod.DeadlineMillis,
		CreateKind:           createKind,
		RequestID:            requestID,
		Caller:               caller,
	}
	if pod.PodUID != "" {
		l.PodBoundMillis = nowMillis
	}
	if state == model.LeaseActive {
		// Direct admit/acquire creates an already-active lease. Pending
		// reservations leave ActivationMillis zero until Activate assigns it.
		l.ActivationMillis = nowMillis
	}
	m.transitionStateLocked(&l, state, createKind, nowMillis, requestID)
	m.leases[id] = l
	return cloneLease(l)
}

// ValidLeaseWindow reports whether scheduledStart and scheduledEnd form a
// valid optional reservation window for a lease starting at startMillis. A
// zero end requires a zero start, a non-zero end must not precede the start,
// a non-zero scheduled start must not precede startMillis, and the window must
// not already have ended at startMillis.
func ValidLeaseWindow(startMillis, scheduledStart, scheduledEnd int64) bool {
	if scheduledStart < 0 || scheduledEnd < 0 {
		return false
	}
	if scheduledEnd == 0 {
		return scheduledStart == 0
	}
	if scheduledEnd < scheduledStart {
		return false
	}
	if scheduledStart > 0 && scheduledStart < startMillis {
		return false
	}
	return scheduledEnd >= startMillis
}

// validLeaseToken accepts empty optional metadata or a bounded printable-ASCII
// token. It keeps PodUID, DeviceID, and PartitionID from carrying control
// characters into journal records or logs while allowing UUIDs, PCI addresses,
// and DRA pool/device identifiers.
func validLeaseToken(value string) bool {
	if len(value) > 1024 {
		return false
	}
	for _, r := range value {
		if r < 0x21 || r > 0x7e {
			return false
		}
	}
	return true
}

// ValidHardEnd checks the optional enforceable end of an occupancy. A hard end
// is always at or after the lease start and cannot precede a declared
// scheduled start or end; zero means no enforceable end.
func ValidHardEnd(startMillis, scheduledStart, scheduledEnd, hardEnd int64) bool {
	if hardEnd < 0 {
		return false
	}
	if hardEnd == 0 {
		return true
	}
	if hardEnd < startMillis {
		return false
	}
	if scheduledStart > 0 && hardEnd < scheduledStart {
		return false
	}
	if scheduledEnd > 0 && hardEnd < scheduledEnd {
		return false
	}
	return true
}

// Activate moves a pending lease to active. It returns false for an unknown or
// non-pending lease.
func (m *Manager) Activate(id string, nowMillis int64) (model.Lease, bool) {
	return m.activateWithOperation(id, nowMillis, "activate", "")
}

func (m *Manager) activateWithOperation(id string, nowMillis int64, operation, requestID string) (model.Lease, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.leases[id]
	if !ok || l.State != model.LeasePending || !liveClockOK(l, nowMillis) {
		return cloneLease(l), false
	}
	if m.activePolicy && l.PodUID == "" {
		return cloneLease(l), false
	}
	if l.ScheduledStartMillis > 0 && nowMillis < l.ScheduledStartMillis {
		return cloneLease(l), false
	}
	m.transitionStateLocked(&l, model.LeaseActive, operation, nowMillis, requestID)
	l.ActivationMillis = nowMillis
	l.LastActiveMillis = nowMillis
	m.leases[id] = l
	return cloneLease(l), true
}

// ActivateAll moves a set of pending leases to active under one lock. It
// validates every lease before changing any state, so a duplicate, unknown, or
// non-pending ID leaves the whole set pending. This is the group-activation
// primitive used by gang admission.
func (m *Manager) ActivateAll(ids []string, nowMillis int64) ([]model.Lease, bool) {
	if len(ids) == 0 {
		return nil, true
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	seen := make(map[string]struct{}, len(ids))
	leases := make([]model.Lease, 0, len(ids))
	for _, id := range ids {
		if _, duplicate := seen[id]; duplicate {
			return nil, false
		}
		seen[id] = struct{}{}
		l, ok := m.leases[id]
		if !ok || l.State != model.LeasePending || !liveClockOK(l, nowMillis) {
			return nil, false
		}
		if m.activePolicy && l.PodUID == "" {
			return nil, false
		}
		if l.ScheduledStartMillis > 0 && nowMillis < l.ScheduledStartMillis {
			return nil, false
		}
		leases = append(leases, l)
	}
	for i, l := range leases {
		m.transitionStateLocked(&l, model.LeaseActive, "activate", nowMillis, "")
		l.ActivationMillis = nowMillis
		l.LastActiveMillis = nowMillis
		m.leases[l.ID] = l
		leases[i] = cloneLease(l)
	}
	return leases, true
}

// Release moves an active or pending lease to a terminal state. It returns
// false for an unknown lease, a lease that is already terminal, or a target
// state that is not terminal. When SetRequireTerminalEvidence is enabled, an
// active lease is rejected without complete release evidence; Release has no
// evidence argument, so strict callers must use ReleaseWithEvidence or Claim.
//
// Release changes the lease record only; it does not return directory capacity.
// Use Executor.Unreserve, Executor.Evict, or Executor.Complete when the
// capacity must be returned exactly once.
func (m *Manager) Release(id string, state model.LeaseState, nowMillis int64) (model.Lease, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, err := m.releaseLocked(id, state, nowMillis, nil, m.requireTerminalEvidence || m.activePolicy)
	if err != nil {
		return l, false
	}
	return l, true
}

// ReleaseWithEvidence is Release with required release evidence. Every active
// lease and every bound pending lease requires both PodGone and DeviceReleased;
// unbound pending leases keep the legacy no-evidence path, while any supplied
// payload still needs a valid non-negative, non-future timestamp.
func (m *Manager) ReleaseWithEvidence(id string, state model.LeaseState, nowMillis int64, evidence TerminalEvidence) (model.Lease, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.releaseLocked(id, state, nowMillis, &evidence, true)
}

func (m *Manager) releaseLocked(id string, state model.LeaseState, nowMillis int64, evidence *TerminalEvidence, required bool) (model.Lease, error) {
	if !isTerminal(state) {
		return model.Lease{}, fmt.Errorf("%w: target state %q is not terminal", ErrInvalidTransition, state)
	}
	l, ok := m.leases[id]
	if !ok {
		return model.Lease{}, fmt.Errorf("%w: %q", ErrLeaseNotFound, id)
	}
	if l.State != model.LeaseActive && l.State != model.LeasePending {
		return cloneLease(l), fmt.Errorf("%w: lease %q is already terminal", ErrInvalidTransition, id)
	}
	if !liveClockOK(l, nowMillis) {
		return cloneLease(l), fmt.Errorf("%w: lease %q at %d, now is %d", ErrClockRegression, id, l.LastActiveMillis, nowMillis)
	}
	if err := validateTransitionEvidence(l, nowMillis, evidence, required, m.activePolicy, m.evidenceMaxAgeMillis); err != nil {
		return cloneLease(l), err
	}
	needsEvidence := RequiresTerminalEvidence(l)
	m.transitionStateLocked(&l, state, "release", nowMillis, "")
	l.EndMillis = nowMillis
	m.leases[id] = l
	if needsEvidence && evidence != nil {
		m.terminalEvidence[id] = *evidence
	}
	return cloneLease(l), nil
}

// Claim atomically moves a lease from one of the allowed states to a terminal
// target state. The caller uses the successful claim as the single owner of
// the capacity release, so concurrent completion, eviction, or cancellation
// cannot return the same capacity twice.
func (m *Manager) Claim(id string, allowed []model.LeaseState, target model.LeaseState, nowMillis int64) (model.Lease, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, err := m.claimLocked(id, allowed, target, nowMillis, nil, m.requireTerminalEvidence || m.activePolicy, m.evidenceMaxAgeMillis, "claim", "")
	if err != nil {
		return l, false
	}
	return l, true
}

// ClaimWithEvidence is Claim with required release evidence. Active and bound
// pending leases must supply both PodGone and DeviceReleased with a
// non-negative, non-future ObservedAtMillis. Unbound pending leases remain
// unchanged and do not require evidence.
func (m *Manager) ClaimWithEvidence(id string, allowed []model.LeaseState, target model.LeaseState, nowMillis int64, evidence TerminalEvidence) (model.Lease, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.claimLocked(id, allowed, target, nowMillis, &evidence, true, m.evidenceMaxAgeMillis, "claim", "")
}

func (m *Manager) claimWithEvidenceRules(id string, allowed []model.LeaseState, target model.LeaseState, nowMillis int64, evidence *TerminalEvidence, required bool, evidenceMaxAgeMillis int64, operation, requestID string) (model.Lease, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if evidenceMaxAgeMillis < 0 {
		return model.Lease{}, fmt.Errorf("lease: evidence max age must be >= 0")
	}
	return m.claimLocked(id, allowed, target, nowMillis, evidence, required, evidenceMaxAgeMillis, operation, requestID)
}

func (m *Manager) claimLocked(id string, allowed []model.LeaseState, target model.LeaseState, nowMillis int64, evidence *TerminalEvidence, required bool, evidenceMaxAgeMillis int64, operation, requestID string) (model.Lease, error) {
	if !isTerminal(target) {
		return model.Lease{}, fmt.Errorf("%w: target state %q is not terminal", ErrInvalidTransition, target)
	}
	l, ok := m.leases[id]
	if !ok {
		return model.Lease{}, fmt.Errorf("%w: %q", ErrLeaseNotFound, id)
	}
	allowedState := false
	for _, state := range allowed {
		if l.State == state {
			allowedState = true
			break
		}
	}
	if !allowedState {
		return cloneLease(l), fmt.Errorf("%w: lease %q cannot move to %s", ErrInvalidTransition, id, target)
	}
	if !liveClockOK(l, nowMillis) {
		return cloneLease(l), fmt.Errorf("%w: lease %q at %d, now is %d", ErrClockRegression, id, l.LastActiveMillis, nowMillis)
	}
	if err := validateTransitionEvidence(l, nowMillis, evidence, required, m.activePolicy, evidenceMaxAgeMillis); err != nil {
		return cloneLease(l), err
	}
	needsEvidence := RequiresTerminalEvidence(l)
	m.transitionStateLocked(&l, target, operation, nowMillis, requestID)
	l.EndMillis = nowMillis
	m.leases[id] = l
	if needsEvidence && evidence != nil {
		m.terminalEvidence[id] = *evidence
	}
	return cloneLease(l), nil
}

func isTerminal(state model.LeaseState) bool {
	return state == model.LeaseReleased || state == model.LeaseExpired || state == model.LeaseFailed
}

// liveClockOK enforces non-negative, non-regressing transition timestamps for
// in-memory mutations so snapshots always pass Manager.Restore validation.
func liveClockOK(l model.Lease, nowMillis int64) bool {
	if nowMillis < 0 || nowMillis < l.StartMillis || nowMillis < l.LastActiveMillis {
		return false
	}
	return l.ActivationMillis <= 0 || nowMillis >= l.ActivationMillis
}

// OverlaysCardSnapshot reports whether a live lease must be subtracted from a
// telemetry card snapshot on top of the snapshot's own occupancy. Pending
// leases have not bound a pod and are always overlaid. Active leases use the
// activation timestamp so a lease reserved before a sample and activated after
// it is still overlaid; legacy active journals without ActivationMillis fall
// back to StartMillis. An activation/start at or after the sample time is
// treated conservatively as post-sample, while older active leases are assumed
// reflected in the sample. Terminal leases never consume capacity.
func OverlaysCardSnapshot(lease model.Lease, measuredAtMillis int64) bool {
	switch lease.State {
	case model.LeasePending:
		return true
	case model.LeaseActive:
		activatedAt := lease.ActivationMillis
		if activatedAt <= 0 {
			activatedAt = lease.StartMillis
		}
		return activatedAt >= measuredAtMillis
	default:
		return false
	}
}

// MarkActive records activity on an active or pending lease, which postpones
// idle reclaim. It returns false for an unknown or terminal lease.
func (m *Manager) MarkActive(id string, nowMillis int64) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.leases[id]
	if !ok || (l.State != model.LeaseActive && l.State != model.LeasePending) || !liveClockOK(l, nowMillis) {
		return false
	}
	l.LastActiveMillis = nowMillis
	m.leases[id] = l
	return true
}

// setTransitionMetadata records or clears the idempotency metadata for the
// most recent transition on a lease.
func (m *Manager) setTransitionMetadata(id, kind, requestID string) model.Lease {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.leases[id]
	if !ok {
		return l
	}
	if requestID == "" {
		l.LastTransition = ""
		l.LastTransitionRequestID = ""
	} else {
		l.LastTransition = kind
		l.LastTransitionRequestID = requestID
	}
	m.leases[id] = l
	return cloneLease(l)
}

// ReclaimOptions configures ReclaimWithOptions. The zero value preserves the
// legacy reclaim behavior.
type ReclaimOptions struct {
	// SkipActive prevents idle reclaim from expiring active leases. Strict
	// terminal-evidence callers use it because elapsed idle time cannot prove
	// the pod is gone or the device is released.
	SkipActive bool
}

// Reclaim returns active or pending leases idle for at least idleAfterMillis
// and moves them to the expired state. A pending lease uses the same window as
// a reservation timeout. The caller must return their capacity; the reference
// executor does this in Executor.Reclaim.
func (m *Manager) Reclaim(nowMillis, idleAfterMillis int64) []model.Lease {
	return m.ReclaimWithOptions(nowMillis, idleAfterMillis, ReclaimOptions{})
}

// ReclaimWithOptions is Reclaim with optional strict terminal-evidence
// handling. When SkipActive is true or the manager requires terminal evidence,
// active leases are never expired by the idle timer. Pending leases keep their
// existing reservation-timeout and exact-device protections.
func (m *Manager) ReclaimWithOptions(nowMillis, idleAfterMillis int64, opts ReclaimOptions) []model.Lease {
	if nowMillis < 0 || idleAfterMillis < 0 {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	skipActive := opts.SkipActive || m.requireTerminalEvidence || m.activePolicy
	var out []model.Lease
	for id, l := range m.leases {
		if l.State != model.LeaseActive && l.State != model.LeasePending {
			continue
		}
		if l.State == model.LeaseActive && skipActive {
			continue
		}
		// A bound pending lease has accepted a workload/device/claim identity
		// and is no longer a bare reservation; elapsed time alone cannot prove
		// the bound resource is gone.
		if l.State == model.LeasePending && leaseHasBoundIdentity(l) {
			continue
		}
		// Exact-device leases are released only by an explicit
		// unprepare/cancel/GC decision. The predicate is structural: a timer
		// cannot prove the device is no longer in use regardless of the
		// lifecycle source spelling, and active leases on a reachable node must
		// never be handed to another workload by idle timeout.
		if l.DeviceID != "" {
			continue
		}
		if nowMillis-l.LastActiveMillis < idleAfterMillis {
			continue
		}
		if l.ActivationMillis > 0 && nowMillis < l.ActivationMillis {
			continue
		}
		m.transitionStateLocked(&l, model.LeaseExpired, "reclaim", nowMillis, "")
		l.EndMillis = nowMillis
		m.leases[id] = l
		out = append(out, cloneLease(l))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Get returns a lease by ID.
func (m *Manager) Get(id string) (model.Lease, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.leases[id]
	return cloneLease(l), ok
}

// List returns all leases sorted by ID.
func (m *Manager) List() []model.Lease {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]model.Lease, 0, len(m.leases))
	for _, l := range m.leases {
		out = append(out, cloneLease(l))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// LiveLeases returns pending and active leases sorted by ID. Terminal leases
// are neither copied nor sorted; callers that need the full history use
// Snapshot or List.
func (m *Manager) LiveLeases() []model.Lease {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]model.Lease, 0, len(m.leases))
	for _, l := range m.leases {
		if l.State != model.LeasePending && l.State != model.LeaseActive {
			continue
		}
		out = append(out, cloneLease(l))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Snapshot returns a copy of all leases for a persistence adapter.
func (m *Manager) Snapshot() []model.Lease {
	return m.List()
}

// Restore replaces the store with the saved leases. It is for a process
// restart, not for multi-replica coordination: separate hosts restoring the
// same state still need leader election and a linearizable shared store. The
// caller must also rebuild directory occupancy from the restored active/pending
// leases and validate the result against a fresh measured snapshot; Restore
// does not mutate the directory.
func (m *Manager) Restore(leases []model.Lease) error {
	return m.restore(leases, nil)
}

// RestoreWithEvidence replaces the lease set and terminal evidence together.
// It validates evidence against terminal lease lifetimes before mutating state
// and is the restart path for callers that do not use Store.
func (m *Manager) RestoreWithEvidence(leases []model.Lease, evidence map[string]TerminalEvidence) error {
	return m.restore(leases, evidence)
}

// TerminalEvidenceSnapshot returns a defensive copy of all persisted terminal
// release evidence for journaling or restart reconstruction.
func (m *Manager) TerminalEvidenceSnapshot() map[string]TerminalEvidence {
	return m.terminalEvidenceSnapshot()
}

// restore replaces the lease set and optional terminal evidence. Evidence
// records are validated against terminal leases before any state changes.
func (m *Manager) restore(leases []model.Lease, evidence map[string]TerminalEvidence) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	restored := make(map[string]model.Lease, len(leases))
	requestIDs := make(map[string]string, len(leases))
	liveAllocations := make(map[string]string)
	liveClaims := make(map[string]string)
	liveClaimUIDs := make(map[string]string)
	liveDevices := make(map[string]string)
	livePartitions := make(map[string]string)
	next := 0
	for _, input := range leases {
		l := cloneLease(input)
		if l.ID == "" {
			return fmt.Errorf("lease: empty ID")
		}
		if _, exists := restored[l.ID]; exists {
			return fmt.Errorf("lease: duplicate ID %q", l.ID)
		}
		if l.RequestID != "" {
			if previous, exists := requestIDs[l.RequestID]; exists {
				return fmt.Errorf("lease: request_id %q is shared by %q and %q", l.RequestID, previous, l.ID)
			}
			requestIDs[l.RequestID] = l.ID
		}
		if l.LastTransitionRequestID != "" && l.LastTransition == "" {
			return fmt.Errorf("lease: %q has a transition request_id without a transition kind", l.ID)
		}
		if l.LastTransition != "" {
			switch l.LastTransition {
			case "activate", "unreserve", "complete", "abort", "heartbeat", "bind":
			default:
				return fmt.Errorf("lease: %q has unknown last transition %q", l.ID, l.LastTransition)
			}
		}
		if l.MemoryMiB < 0 || l.Slices < 0 || l.DurationMillis < 0 {
			return fmt.Errorf("lease: %q has a negative resource", l.ID)
		}
		if !validLeaseToken(l.PodUID) || !validLeaseToken(l.DeviceID) || !validLeaseToken(l.PartitionID) || !validLeaseToken(l.Source) ||
			!validLeaseToken(l.ClaimID) || !validLeaseToken(l.AllocationID) || !validLeaseToken(l.ClaimUID) {
			return fmt.Errorf("lease: %q has invalid pod/device metadata", l.ID)
		}
		if l.ClaimUID != "" && l.ClaimID == "" {
			return fmt.Errorf("lease: %q has a claim UID without a claim id", l.ID)
		}
		if l.PartitionID != "" && l.DeviceID == "" {
			return fmt.Errorf("lease: %q has a partition id without a device id", l.ID)
		}
		if l.Priority < 0 || l.DeadlineMillis < 0 {
			return fmt.Errorf("lease: %q has a negative priority or deadline", l.ID)
		}
		if l.CreateKind != "" && l.CreateKind != "admit" && l.CreateKind != "reserve" {
			return fmt.Errorf("lease: %q has unknown create kind %q", l.ID, l.CreateKind)
		}
		if l.StartMillis < 0 || l.LastActiveMillis < 0 || l.EndMillis < 0 || l.ActivationMillis < 0 ||
			l.ScheduledStartMillis < 0 || l.ScheduledEndMillis < 0 || l.HardEndMillis < 0 || l.PodBoundMillis < 0 {
			return fmt.Errorf("lease: %q has a negative timestamp", l.ID)
		}
		if l.PodBoundMillis > 0 {
			if l.PodUID == "" {
				return fmt.Errorf("lease: %q has a pod bound time without pod_uid", l.ID)
			}
			if l.PodBoundMillis < l.StartMillis {
				return fmt.Errorf("lease: %q pod bound time precedes start", l.ID)
			}
			if l.EndMillis > 0 && l.PodBoundMillis > l.EndMillis {
				return fmt.Errorf("lease: %q pod bound time follows terminal end", l.ID)
			}
		}
		if !ValidLeaseWindow(l.StartMillis, l.ScheduledStartMillis, l.ScheduledEndMillis) {
			return fmt.Errorf("lease: %q has an invalid scheduled window", l.ID)
		}
		if !ValidHardEnd(l.StartMillis, l.ScheduledStartMillis, l.ScheduledEndMillis, l.HardEndMillis) {
			return fmt.Errorf("lease: %q has an invalid hard end", l.ID)
		}
		if l.LastActiveMillis < l.StartMillis {
			return fmt.Errorf("lease: %q activity precedes start", l.ID)
		}
		if l.ActivationMillis > 0 && l.ActivationMillis < l.StartMillis {
			return fmt.Errorf("lease: %q activation precedes start", l.ID)
		}
		if l.Placement.CardID == "" {
			return fmt.Errorf("lease: %q has no card", l.ID)
		}
		switch l.State {
		case model.LeasePending:
			if l.ActivationMillis != 0 {
				return fmt.Errorf("lease: pending lease %q has an activation timestamp", l.ID)
			}
			if l.PodID == "" {
				return fmt.Errorf("lease: live lease %q has no pod", l.ID)
			}
		case model.LeaseActive:
			if l.PodID == "" {
				return fmt.Errorf("lease: live lease %q has no pod", l.ID)
			}
		case model.LeaseReleased, model.LeaseExpired, model.LeaseFailed:
			if l.EndMillis < l.StartMillis {
				return fmt.Errorf("lease: terminal lease %q ends before it starts", l.ID)
			}
			if l.ActivationMillis > 0 && l.EndMillis > 0 && l.ActivationMillis > l.EndMillis {
				return fmt.Errorf("lease: terminal lease %q activates after it ends", l.ID)
			}
		default:
			return fmt.Errorf("lease: %q has unknown state %q", l.ID, l.State)
		}
		if err := model.ValidateLeaseTransitionHistory(l); err != nil {
			return err
		}
		if l.State == model.LeasePending || l.State == model.LeaseActive {
			if err := rememberRestoredLiveLease(l, liveAllocations, liveClaims, liveClaimUIDs, liveDevices, livePartitions); err != nil {
				return err
			}
		}
		restored[l.ID] = l
		if strings.HasPrefix(l.ID, "lease-") {
			n, err := strconv.Atoi(strings.TrimPrefix(l.ID, "lease-"))
			if err != nil {
				return fmt.Errorf("lease: invalid ID %q", l.ID)
			}
			if n > next {
				next = n
			}
		}
	}
	if err := validateStoredTerminalEvidence(evidence, restored, m.activePolicy); err != nil {
		return err
	}
	restoredEvidence := make(map[string]TerminalEvidence, len(evidence))
	for leaseID, record := range evidence {
		restoredEvidence[leaseID] = record
	}
	m.leases = restored
	m.terminalEvidence = restoredEvidence
	m.seq = next
	return nil
}

// rememberRestoredLiveLease rejects cross-lease conflicts that the live create
// paths already enforce. Terminal records are historical and may repeat an old
// identity; only pending/active leases participate.
func rememberRestoredLiveLease(
	lease model.Lease,
	liveAllocations, liveClaims, liveClaimUIDs, liveDevices, livePartitions map[string]string,
) error {
	check := func(scope, value string, seen map[string]string) error {
		if value == "" {
			return nil
		}
		if previous, exists := seen[value]; exists {
			return fmt.Errorf("lease: live %s %q is shared by %q and %q", scope, value, previous, lease.ID)
		}
		seen[value] = lease.ID
		return nil
	}
	if err := check("allocation", lease.AllocationID, liveAllocations); err != nil {
		return err
	}
	if err := check("claim", lease.ClaimID, liveClaims); err != nil {
		return err
	}
	if err := check("claim UID", lease.ClaimUID, liveClaimUIDs); err != nil {
		return err
	}
	if err := check("device", lease.DeviceID, liveDevices); err != nil {
		return err
	}
	if lease.PartitionID != "" {
		key := lease.Placement.CardID + "\x00" + lease.PartitionID
		if previous, exists := livePartitions[key]; exists {
			return fmt.Errorf("lease: live partition %q on card %q is shared by %q and %q", lease.PartitionID, lease.Placement.CardID, previous, lease.ID)
		}
		livePartitions[key] = lease.ID
	}
	return nil
}
