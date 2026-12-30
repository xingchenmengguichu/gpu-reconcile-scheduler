// Package leaseagent reconciles observed pod state with admission leases.
//
// It is a pure planning layer: callers supply the current lease snapshot and
// pod observations, receive idempotent actions, execute them through the
// admission client, and report results back for retry/backoff. It never talks
// to Kubernetes or the admission service itself.
package leaseagent

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"sync"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

// ReasonDeviceReleaseUnconfirmed is the blocked-action reason emitted when
// strict terminal evidence is enabled and a device-bound lease has no
// device-release observation yet.
const ReasonDeviceReleaseUnconfirmed = "device_release_unconfirmed"

// PodPhase is the observed pod lifecycle phase relevant to a lease. PodMissing
// means the controller has no observation for the pod UID, not that the pod was
// explicitly deleted.
type PodPhase string

const (
	PodPending   PodPhase = "Pending"
	PodRunning   PodPhase = "Running"
	PodSucceeded PodPhase = "Succeeded"
	PodFailed    PodPhase = "Failed"
	PodUnknown   PodPhase = "Unknown"
	PodMissing   PodPhase = "Missing"
)

// PodObservation is the bounded pod view needed to decide a lease action.
type PodObservation struct {
	Namespace string
	Name      string
	UID       string
	NodeName  string
	Phase     PodPhase
	// Deleting reports that the Pod carries a deletion timestamp. It is not a
	// Pod-gone signal: a still-present terminating Pod keeps capacity occupied
	// until it reaches a terminal phase or is confirmed absent from the API.
	Deleting bool
	// LeaseID, LeaseCardID, and LeaseNode carry the gate controller's Pod
	// annotations that associate the Pod with its admission lease.
	LeaseID     string
	LeaseCardID string
	LeaseNode   string
}

// ActionKind is one admission lease operation.
type ActionKind string

const (
	ActionHeartbeat ActionKind = "heartbeat"
	ActionComplete  ActionKind = "complete"
	ActionAbort     ActionKind = "abort"
)

// Action is an idempotent lease operation. RequestID is stable across retries
// of the same decision so admission replay returns the committed result.
type Action struct {
	Kind      ActionKind
	LeaseID   string
	PodUID    string
	RequestID string
	Reason    string
	// Evidence carries structured PodGone/DeviceReleased proof for terminal
	// transitions in strict mode. Nil preserves the legacy request-only path.
	Evidence *lease.TerminalEvidence
	// BlockedReason is non-empty when strict evidence is missing; callers must
	// not execute the action and should keep it pending until evidence arrives.
	BlockedReason string
}

// Policy bounds heartbeat cadence, missing-pod grace, and retry backoff.
type Policy struct {
	HeartbeatIntervalMillis int64
	MissingGraceMillis      int64
	RetryBaseMillis         int64
	RetryMaxMillis          int64
	// RequireTerminalEvidence opts into structured terminal evidence for leases
	// that require it under the active contract and blocks them until an
	// injected DeviceReleaseSource confirms independent device release. Default
	// false keeps the legacy request-only behavior exactly.
	RequireTerminalEvidence bool
	// DeferTerminalEvidence suppresses terminal actions that require strict
	// evidence so an owner controller only heartbeats and cleans up legacy
	// unbound leases while a separate evidence observer terminalizes them.
	DeferTerminalEvidence bool
	// EvidenceMaxAgeMillis bounds how old the device-release observation may be
	// at the planning commit clock. Zero selects the default.
	EvidenceMaxAgeMillis int64
}

const (
	DefaultHeartbeatIntervalMillis = 30_000
	DefaultMissingGraceMillis      = 120_000
	DefaultRetryBaseMillis         = 1_000
	DefaultRetryMaxMillis          = 30_000
	DefaultEvidenceMaxAgeMillis    = 30_000
)

func (p Policy) normalized() Policy {
	if p.HeartbeatIntervalMillis == 0 {
		p.HeartbeatIntervalMillis = DefaultHeartbeatIntervalMillis
	}
	if p.MissingGraceMillis == 0 {
		p.MissingGraceMillis = DefaultMissingGraceMillis
	}
	if p.RetryBaseMillis == 0 {
		p.RetryBaseMillis = DefaultRetryBaseMillis
	}
	if p.RetryMaxMillis == 0 {
		p.RetryMaxMillis = DefaultRetryMaxMillis
	}
	if p.EvidenceMaxAgeMillis == 0 {
		p.EvidenceMaxAgeMillis = DefaultEvidenceMaxAgeMillis
	}
	return p
}

// Validate rejects negative policy durations. Zero selects the default.
func (p Policy) Validate() error {
	if p.HeartbeatIntervalMillis < 0 || p.MissingGraceMillis < 0 || p.RetryBaseMillis < 0 || p.RetryMaxMillis < 0 || p.EvidenceMaxAgeMillis < 0 {
		return fmt.Errorf("leaseagent: policy durations must be >= 0")
	}
	if p.RetryMaxMillis > 0 && p.RetryBaseMillis > p.RetryMaxMillis {
		return fmt.Errorf("leaseagent: retry base must not exceed retry max")
	}
	return nil
}

type pendingAction struct {
	action      Action
	nextAttempt int64
	attempts    int
}

// Agent tracks missing-pod grace, heartbeat cadence, and retry backoff for one
// controller instance. It is safe for concurrent Plan/Resolve calls.
type Agent struct {
	mu                  sync.Mutex
	policy              Policy
	missingSince        map[string]int64
	lastHeartbeat       map[string]int64
	podGoneAt           map[string]int64
	pending             map[string]*pendingAction
	deviceReleaseSource DeviceReleaseSource
}

// SetDeviceReleaseObserver injects the explicit device-release observation
// used by strict terminal-evidence mode. It is called with the live lease and
// must only return true after an independent device/claim release succeeded;
// nil keeps every lease that requires evidence blocked.
func (a *Agent) SetDeviceReleaseObserver(observer func(model.Lease) bool) {
	if a == nil {
		return
	}
	var source DeviceReleaseSource
	if observer != nil {
		source = deviceReleaseObserverFunc(observer)
	}
	a.SetDeviceReleaseSource(source)
}

// SetDeviceReleaseSource injects the independent device-release source used by
// strict terminal-evidence mode. A nil source keeps every lease that requires
// evidence blocked.
func (a *Agent) SetDeviceReleaseSource(source DeviceReleaseSource) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.deviceReleaseSource = source
}

// SetPodGoneAt records the earliest observed Pod-gone instant for a lease. An
// observer that tracks Pod-gone across passes uses it to keep the agent's
// evidence ordering aligned with its own observation history.
func (a *Agent) SetPodGoneAt(leaseID string, atMillis int64) {
	if a == nil || leaseID == "" || atMillis <= 0 {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if existing := a.podGoneAt[leaseID]; existing == 0 || atMillis < existing {
		a.podGoneAt[leaseID] = atMillis
	}
}

// RequireTerminalEvidence reports whether strict evidence mode is enabled.
func (a *Agent) RequireTerminalEvidence() bool {
	if a == nil {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.policy.RequireTerminalEvidence
}

// New creates an agent with the given policy. Zero durations use defaults.
func New(policy Policy) (*Agent, error) {
	if err := policy.Validate(); err != nil {
		return nil, err
	}
	return &Agent{
		policy:        policy.normalized(),
		missingSince:  make(map[string]int64),
		lastHeartbeat: make(map[string]int64),
		podGoneAt:     make(map[string]int64),
		pending:       make(map[string]*pendingAction),
	}, nil
}

// Plan returns actions that should be executed now. Leases are processed in
// stable ID order. A terminal lease is ignored and its local state is dropped.
// A lease without PodUID is left alone (legacy records have no reliable pod
// identity). A missing pod is never aborted before MissingGraceMillis elapses.
func (a *Agent) Plan(nowMillis int64, leases []model.Lease, pods []PodObservation) []Action {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if nowMillis < 0 {
		nowMillis = 0
	}
	byUID := make(map[string]PodObservation, len(pods))
	for _, pod := range pods {
		if pod.UID == "" {
			continue
		}
		if _, duplicate := byUID[pod.UID]; duplicate {
			// Duplicate observations are ambiguous; keep the first stable entry
			// and let the caller correct the source rather than guessing.
			continue
		}
		byUID[pod.UID] = pod
	}
	live := make(map[string]struct{}, len(leases))
	sorted := append([]model.Lease(nil), leases...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].ID < sorted[j].ID })
	out := make([]Action, 0)
	for _, lease := range sorted {
		if lease.ID == "" {
			continue
		}
		if lease.State != model.LeasePending && lease.State != model.LeaseActive {
			delete(a.pending, lease.ID)
			delete(a.missingSince, lease.ID)
			delete(a.lastHeartbeat, lease.ID)
			delete(a.podGoneAt, lease.ID)
			continue
		}
		live[lease.ID] = struct{}{}
		if lease.PodUID == "" {
			// A legacy name-only lease has no stable pod identity. Do not guess
			// from a pod name; heartbeat/complete is the embedding controller's
			// explicit responsibility for those records.
			delete(a.pending, lease.ID)
			delete(a.missingSince, lease.ID)
			delete(a.podGoneAt, lease.ID)
			continue
		}
		desired, ok := a.desiredAction(lease, byUID[lease.PodUID], nowMillis)
		if !ok {
			// No action is desired now (for example the pod is still Pending or
			// the heartbeat interval has not elapsed). Clear any stale pending
			// action; a failed retry still has a desired action and is kept below.
			delete(a.pending, lease.ID)
			continue
		}
		pending, exists := a.pending[lease.ID]
		if !exists || pending.action.Kind != desired.Kind || pending.action.PodUID != lease.PodUID ||
			(desired.Kind != ActionHeartbeat && pending.action.RequestID != desired.RequestID) {
			pending = &pendingAction{action: desired, nextAttempt: nowMillis}
			a.pending[lease.ID] = pending
		} else if pending.action.BlockedReason != desired.BlockedReason {
			// Keep the pending request ID/backoff state while refreshing whether
			// strict terminal evidence is now available or still missing.
			pending.action.BlockedReason = desired.BlockedReason
			if desired.BlockedReason == "" && desired.Evidence != nil {
				pending.action.Evidence = desired.Evidence
			} else {
				pending.action.Evidence = nil
			}
		} else if desired.Evidence != nil && pending.action.Evidence == nil {
			pending.action.Evidence = desired.Evidence
		} else if desired.Evidence != nil && pending.action.Evidence != nil &&
			a.evidenceStale(*pending.action.Evidence, nowMillis) {
			// Keep a retry's evidence stable while it is fresh for idempotent
			// replay, but refresh it once the old observation would be stale at
			// the planning commit clock.
			pending.action.Evidence = desired.Evidence
		}
		if nowMillis >= pending.nextAttempt {
			out = append(out, pending.action)
		}
	}
	for id := range a.pending {
		if _, ok := live[id]; !ok {
			delete(a.pending, id)
		}
	}
	for id := range a.missingSince {
		if _, ok := live[id]; !ok {
			delete(a.missingSince, id)
		}
	}
	for id := range a.lastHeartbeat {
		if _, ok := live[id]; !ok {
			delete(a.lastHeartbeat, id)
		}
	}
	for id := range a.podGoneAt {
		if _, ok := live[id]; !ok {
			delete(a.podGoneAt, id)
		}
	}
	return out
}

func (a *Agent) desiredAction(lease model.Lease, pod PodObservation, nowMillis int64) (Action, bool) {
	observed := pod.UID != ""
	if observed && pod.NodeName != "" && lease.Placement.Node != "" && pod.NodeName != lease.Placement.Node {
		// A pod UID observed on another node does not describe this lease. Do
		// not heartbeat or terminate the lease from a mismatched observation.
		return Action{}, false
	}
	// The DRA driver owns activation completion at NodeUnprepareResources for
	// both driver-created and placement-preallocated device leases. A generic
	// pod controller may heartbeat a running lease, but must not complete/abort
	// it on terminal pod state before kubelet unprepares the device.
	preallocated := lease.Source == "dra" || lease.Source == "placement" ||
		(lease.Source == "reservation" && lease.ClaimUID != "")
	if preallocated && (!observed || pod.Deleting || pod.Phase == PodSucceeded || pod.Phase == PodFailed) {
		return Action{}, false
	}
	if !observed {
		// A missing observation is not a deletion. Wait for the grace window
		// before failing the lease, and reset the timer if the UID reappears.
		since, seen := a.missingSince[lease.ID]
		if !seen {
			a.missingSince[lease.ID] = nowMillis
			a.markPodGone(lease.ID, nowMillis)
			return Action{}, false
		}
		if nowMillis-since < a.policy.MissingGraceMillis {
			return Action{}, false
		}
		return a.withTerminalEvidence(Action{
			Kind: ActionAbort, LeaseID: lease.ID, PodUID: lease.PodUID,
			RequestID: requestID(ActionAbort, lease.ID, lease.PodUID, "pod_missing", ""),
			Reason:    "pod_missing",
		}, lease, nowMillis)
	}
	delete(a.missingSince, lease.ID)
	// A deletion timestamp alone is not Pod-gone. A terminating Pod with a
	// non-terminal phase is still present and keeps the lease occupied; only a
	// terminal phase (or a caller-confirmed absence) reaches a terminal action.
	switch pod.Phase {
	case PodSucceeded:
		a.markPodGone(lease.ID, nowMillis)
		if lease.State == model.LeaseActive {
			return a.withTerminalEvidence(Action{
				Kind: ActionComplete, LeaseID: lease.ID, PodUID: lease.PodUID,
				RequestID: requestID(ActionComplete, lease.ID, lease.PodUID, "pod_succeeded", ""),
				Reason:    "pod_succeeded",
			}, lease, nowMillis)
		}
		return a.withTerminalEvidence(Action{
			Kind: ActionAbort, LeaseID: lease.ID, PodUID: lease.PodUID,
			RequestID: requestID(ActionAbort, lease.ID, lease.PodUID, "pod_succeeded_pending", ""),
			Reason:    "pod_succeeded_pending",
		}, lease, nowMillis)
	case PodFailed:
		a.markPodGone(lease.ID, nowMillis)
		return a.withTerminalEvidence(Action{
			Kind: ActionAbort, LeaseID: lease.ID, PodUID: lease.PodUID,
			RequestID: requestID(ActionAbort, lease.ID, lease.PodUID, "pod_failed", ""),
			Reason:    "pod_failed",
		}, lease, nowMillis)
	case PodRunning:
		delete(a.podGoneAt, lease.ID)
		base := lease.LastActiveMillis
		if a.lastHeartbeat[lease.ID] > base {
			base = a.lastHeartbeat[lease.ID]
		}
		if base > 0 && nowMillis-base < a.policy.HeartbeatIntervalMillis {
			return Action{}, false
		}
		bucket := nowMillis / a.policy.HeartbeatIntervalMillis
		return Action{
			Kind: ActionHeartbeat, LeaseID: lease.ID, PodUID: lease.PodUID,
			RequestID: requestID(ActionHeartbeat, lease.ID, lease.PodUID, "running", strconv.FormatInt(bucket, 10)),
			Reason:    "pod_running",
		}, true
	default:
		// Pending/Unknown pod state has no lease transition yet. The pod may
		// still bind or start; admission reclaim handles a pending lease that
		// never activates.
		delete(a.podGoneAt, lease.ID)
		return Action{}, false
	}
}

// markPodGone records the first planning clock at which the pod was observed
// gone for a lease. Subsequent gone observations keep the earlier instant.
func (a *Agent) markPodGone(leaseID string, nowMillis int64) {
	if _, exists := a.podGoneAt[leaseID]; !exists {
		a.podGoneAt[leaseID] = nowMillis
	}
}

// withTerminalEvidence attaches strict release evidence to a terminal action.
// Legacy mode keeps the request-only behavior. In strict mode a lease that
// requires terminal evidence (every active lease and every bound pending
// lease) stays blocked until an independent DeviceReleaseSource confirms
// release observed at or after the tracked pod-gone time and still fresh at
// the planning commit clock. Pod state alone never synthesizes DeviceReleased.
// An owner agent with DeferTerminalEvidence leaves such actions to the
// separate observer.
func (a *Agent) withTerminalEvidence(action Action, record model.Lease, nowMillis int64) (Action, bool) {
	if !a.policy.RequireTerminalEvidence || !lease.RequiresTerminalEvidence(record) {
		return action, true
	}
	if a.policy.DeferTerminalEvidence {
		return Action{}, false
	}
	podGoneAt := a.podGoneAt[record.ID]
	if podGoneAt <= 0 {
		podGoneAt = nowMillis
		a.podGoneAt[record.ID] = podGoneAt
	}
	lower := evidenceLowerBound(record)
	if podGoneAt < lower || podGoneAt > nowMillis {
		action.BlockedReason = ReasonDeviceReleaseUnconfirmed
		action.Evidence = nil
		return action, true
	}
	observation, ok := a.deviceReleaseObservation(record)
	if !ok {
		action.BlockedReason = ReasonDeviceReleaseUnconfirmed
		action.Evidence = nil
		return action, true
	}
	observedAt := observation.ObservedAtMillis
	if observedAt <= 0 {
		observedAt = nowMillis
	}
	if observedAt < podGoneAt || observedAt < lower || observedAt > nowMillis ||
		a.evidenceStaleAt(observedAt, nowMillis) {
		action.BlockedReason = ReasonDeviceReleaseUnconfirmed
		action.Evidence = nil
		return action, true
	}
	action.Evidence = &lease.TerminalEvidence{
		PodGone:                true,
		DeviceReleased:         true,
		ObservedAtMillis:       observedAt,
		PodGoneAtMillis:        podGoneAt,
		DeviceReleasedAtMillis: observedAt,
		LeaseID:                record.ID,
		PodUID:                 record.PodUID,
		CardID:                 record.Placement.CardID,
		Node:                   record.Placement.Node,
		DeviceID:               record.DeviceID,
		PartitionID:            record.PartitionID,
		ClaimUID:               record.ClaimUID,
		Reason:                 action.Reason,
	}
	return action, true
}

func (a *Agent) evidenceStale(evidence lease.TerminalEvidence, nowMillis int64) bool {
	return a.evidenceStaleAt(evidence.DeviceReleasedAtMillis, nowMillis)
}

func (a *Agent) evidenceStaleAt(observedAtMillis, nowMillis int64) bool {
	maxAge := a.policy.EvidenceMaxAgeMillis
	if maxAge <= 0 {
		return false
	}
	if observedAtMillis <= 0 {
		return true
	}
	return nowMillis-observedAtMillis > maxAge
}

func (a *Agent) deviceReleaseObservation(record model.Lease) (DeviceReleaseObservation, bool) {
	if a.deviceReleaseSource == nil {
		return DeviceReleaseObservation{}, false
	}
	observation, err := a.deviceReleaseSource.ObserveDeviceRelease(record)
	if err != nil || !observation.Released {
		return DeviceReleaseObservation{}, false
	}
	return observation, true
}

func evidenceLowerBound(record model.Lease) int64 {
	lower := record.StartMillis
	if record.ActivationMillis > lower {
		lower = record.ActivationMillis
	}
	if record.PodBoundMillis > lower {
		lower = record.PodBoundMillis
	}
	return lower
}

// Resolve records the result of executing an action. A nil error clears the
// pending action and updates heartbeat cadence. A non-nil error keeps the same
// action/RequestID and schedules an exponential backoff retry. The returned
// delay is 0 after success and the retry delay in milliseconds after failure.
func (a *Agent) Resolve(nowMillis int64, action Action, err error) int64 {
	if a == nil {
		return 0
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	pending, ok := a.pending[action.LeaseID]
	if !ok || pending.action.Kind != action.Kind || pending.action.RequestID != action.RequestID {
		return 0
	}
	if err == nil {
		if action.Kind == ActionHeartbeat {
			a.lastHeartbeat[action.LeaseID] = nowMillis
		}
		delete(a.pending, action.LeaseID)
		return 0
	}
	pending.attempts++
	delay := a.policy.RetryBaseMillis
	for i := 1; i < pending.attempts; i++ {
		if delay >= a.policy.RetryMaxMillis {
			break
		}
		delay *= 2
	}
	if delay > a.policy.RetryMaxMillis {
		delay = a.policy.RetryMaxMillis
	}
	pending.nextAttempt = nowMillis + delay
	return delay
}

func requestID(kind ActionKind, leaseID, podUID, reason, bucket string) string {
	sum := sha256.Sum256([]byte(string(kind) + "\x00" + leaseID + "\x00" + podUID + "\x00" + reason + "\x00" + bucket))
	return string(kind) + "-" + hex.EncodeToString(sum[:16])
}
