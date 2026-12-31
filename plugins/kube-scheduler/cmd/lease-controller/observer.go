package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	admissionclient "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission/client"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/leaseagent"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

// evidenceClient is the narrow admission surface available to the independent
// observer. It cannot read status, heartbeat, create, bind, or activate leases;
// it only submits complete terminal evidence.
type evidenceClient interface {
	CompleteLeaseWithEvidence(ctx context.Context, leaseID, requestID string, evidence lease.TerminalEvidence) (model.Lease, error)
	AbortLeaseWithEvidence(ctx context.Context, leaseID, requestID string, evidence lease.TerminalEvidence) (model.Lease, error)
}

// liveLeaseReader is the separate read-only admission surface the observer uses
// to hydrate active and bound-pending work after a restart. It only calls
// GET /live-leases and never shares the evidence-observer credential.
type liveLeaseReader interface {
	LiveLeases(ctx context.Context, node string) ([]model.Lease, error)
}

// observerPodTerminal reports whether the observed Pod phase is terminal.
// A Pod carrying a deletion timestamp is neither terminal nor gone until its
// phase is Succeeded/Failed or the API confirms its UID is absent.
func observerPodTerminal(pod leaseagent.PodObservation) bool {
	return pod.Phase == leaseagent.PodSucceeded || pod.Phase == leaseagent.PodFailed
}

func observerPodIdentity(pod leaseagent.PodObservation) string {
	namespace := strings.TrimSpace(pod.Namespace)
	name := strings.TrimSpace(pod.Name)
	if namespace != "" && name != "" {
		return namespace + "/" + name
	}
	if name != "" {
		return name
	}
	return ""
}

// observerCardKey scopes card occupancy to the canonical node/card identity so
// a card ID reused on another node cannot collide in observer state.
func observerCardKey(node, cardID string) string {
	return strings.TrimSpace(node) + "\x00" + strings.TrimSpace(cardID)
}

func observerPodNamespace(podID string) string {
	namespace, _, ok := strings.Cut(strings.TrimSpace(podID), "/")
	if !ok {
		return ""
	}
	return namespace
}

func observerPodIdentityParts(podID string) (namespace, name string, ok bool) {
	namespace, name, found := strings.Cut(strings.TrimSpace(podID), "/")
	namespace = strings.TrimSpace(namespace)
	name = strings.TrimSpace(name)
	if !found || namespace == "" || name == "" || strings.Contains(name, "/") {
		return "", "", false
	}
	return namespace, name, true
}

// observerAnnotationsConsistent treats Pod lease annotations as consistency
// assertions. A completely absent annotation set is allowed and reports
// present=false; a partial or mismatching set reports present=true, ok=false.
func observerAnnotationsConsistent(pod leaseagent.PodObservation, live model.Lease) (present bool, ok bool) {
	raw := []string{pod.LeaseID, pod.LeaseCardID, pod.LeaseNode}
	trimmed := make([]string, len(raw))
	any := false
	for index, value := range raw {
		trimmed[index] = strings.TrimSpace(value)
		if trimmed[index] != "" {
			any = true
		}
	}
	if !any {
		return false, true
	}
	for index, value := range raw {
		if trimmed[index] == "" || strings.ContainsAny(value, " \t\r\n") {
			return true, false
		}
	}
	if trimmed[0] != live.ID || trimmed[1] != live.Placement.CardID || trimmed[2] != live.Placement.Node {
		return true, false
	}
	return true, true
}

// observerReconciler hydrates active and bound-pending leases from admission,
// matches them to observed Pods by lease ID and Pod UID, records Pod-gone time
// per lease only for a terminal Pod phase or API-confirmed absence/replacement
// of the bound Pod UID, and submits complete terminal evidence through the
// observer credential only after a fresh independent device-release sample at
// or after Pod-gone. A deletion timestamp alone is not Pod-gone. Pod
// annotations are consistency assertions, never the source of lease identity.
type observerReconciler struct {
	mu            sync.Mutex
	closed        map[string]struct{}
	podGoneAt     map[string]int64
	knownPodID    map[string]string
	cardConflicts map[string]bool
	cardClearedAt map[string]int64
	client        evidenceClient
	liveLeases    liveLeaseReader
	releases      deviceReleaseProbe
	agent         *leaseagent.Agent
	registry      *metrics.Registry
	namespace     string
	// podLookup confirms candidate Pod absence with a direct API GET when the
	// informer/list snapshot has no observation for the lease-bound Pod UID.
	// Nil keeps the snapshot-only behavior for callers without a client.
	podLookup podGetter
}

func newObserverReconciler(client evidenceClient, liveLeases liveLeaseReader, releases deviceReleaseProbe, agent *leaseagent.Agent, registry *metrics.Registry) *observerReconciler {
	return &observerReconciler{
		closed:        make(map[string]struct{}),
		podGoneAt:     make(map[string]int64),
		knownPodID:    make(map[string]string),
		cardConflicts: make(map[string]bool),
		cardClearedAt: make(map[string]int64),
		client:        client,
		liveLeases:    liveLeases,
		releases:      releases,
		agent:         agent,
		registry:      registry,
	}
}

// observerReasonCompetingLiveLease is the evidence-block reason reported when
// more than one live lease occupies the same card. The card-wide baseline
// cannot attribute release to one lease while another occupancy exists.
const observerReasonCompetingLiveLease = "competing_live_lease"

// observerPassReleaseSource binds one loaded snapshot, the Pod-gone times
// recorded in the same pass, and the live-lease card occupancy of that pass.
// It refuses a release observation for a card with a competing live lease, for
// a lease whose Pod UID is not confirmed gone, and for a sample observed before
// Pod-gone.
type observerPassReleaseSource struct {
	snapshot        deviceReleaseSnapshot
	podGoneAt       map[string]int64
	liveCardCounts  map[string]int
	cardClearedAt   map[string]int64
	blockedLeaseIDs map[string]string
	nowMillis       int64
}

func (s observerPassReleaseSource) ObserveDeviceRelease(record model.Lease) (leaseagent.DeviceReleaseObservation, error) {
	if record.PodUID == "" || s.blockedLeaseIDs[record.ID] != "" {
		return leaseagent.DeviceReleaseObservation{}, nil
	}
	cardKey := observerCardKey(record.Placement.Node, record.Placement.CardID)
	if s.liveCardCounts[cardKey] > 1 {
		return leaseagent.DeviceReleaseObservation{}, nil
	}
	goneAt, ok := s.podGoneAt[record.ID]
	if !ok || goneAt <= 0 || goneAt > s.nowMillis {
		return leaseagent.DeviceReleaseObservation{}, nil
	}
	lower := leaseEvidenceLowerBound(record)
	if goneAt < lower {
		return leaseagent.DeviceReleaseObservation{}, nil
	}
	sample, err := s.snapshot.sampleFor(record.Placement.CardID, record.Placement.Node)
	if err != nil || !sample.Released {
		return leaseagent.DeviceReleaseObservation{}, nil
	}
	if clearedAt := s.cardClearedAt[cardKey]; clearedAt > 0 && sample.ObservedAtMillis < clearedAt {
		return leaseagent.DeviceReleaseObservation{}, nil
	}
	if sample.ObservedAtMillis < goneAt || sample.ObservedAtMillis > s.nowMillis {
		return leaseagent.DeviceReleaseObservation{}, nil
	}
	return leaseagent.DeviceReleaseObservation{
		Released:         true,
		ObservedAtMillis: sample.ObservedAtMillis,
	}, nil
}

func leaseEvidenceLowerBound(record model.Lease) int64 {
	lower := record.StartMillis
	if record.PodBoundMillis > lower {
		lower = record.PodBoundMillis
	}
	if record.ActivationMillis > lower {
		lower = record.ActivationMillis
	}
	return lower
}

func observerLeaseNeedsRecovery(live model.Lease) bool {
	if live.State == model.LeaseActive {
		return true
	}
	return live.State == model.LeasePending && lease.RequiresTerminalEvidence(live)
}

// Reconcile consumes one Pod list snapshot, hydrates live leases from the
// read-only admission surface, loads the device-release snapshot once, and
// executes at most the terminal actions proven by independent evidence.
func (r *observerReconciler) Reconcile(ctx context.Context, pods []leaseagent.PodObservation, nowMillis int64) error {
	if r == nil || r.client == nil || r.agent == nil || r.liveLeases == nil || r.releases == nil {
		return errors.New("lease-controller: observer client, live lease reader, device release probe, and agent are required")
	}
	if nowMillis < 0 {
		nowMillis = 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed == nil {
		r.closed = make(map[string]struct{})
	}
	if r.podGoneAt == nil {
		r.podGoneAt = make(map[string]int64)
	}
	if r.knownPodID == nil {
		r.knownPodID = make(map[string]string)
	}
	if r.cardConflicts == nil {
		r.cardConflicts = make(map[string]bool)
	}
	if r.cardClearedAt == nil {
		r.cardClearedAt = make(map[string]int64)
	}

	live, err := r.liveLeases.LiveLeases(ctx, "")
	if err != nil {
		count(r.registry, "lease_controller_errors_total", metrics.Labels{"operation": "live_leases"})
		return fmt.Errorf("lease-controller: read live leases: %w", err)
	}

	liveByID := make(map[string]model.Lease, len(live))
	duplicateLeases := make(map[string]bool)
	for _, item := range live {
		if strings.TrimSpace(item.ID) == "" {
			continue
		}
		if _, duplicate := liveByID[item.ID]; duplicate {
			duplicateLeases[item.ID] = true
			continue
		}
		liveByID[item.ID] = item
	}
	for leaseID := range r.closed {
		if _, present := liveByID[leaseID]; !present {
			delete(r.closed, leaseID)
		}
	}
	for leaseID := range r.podGoneAt {
		if _, present := liveByID[leaseID]; !present {
			delete(r.podGoneAt, leaseID)
		}
	}
	for leaseID := range r.knownPodID {
		if _, present := liveByID[leaseID]; !present {
			delete(r.knownPodID, leaseID)
		}
	}

	podsByUID := make(map[string]leaseagent.PodObservation, len(pods))
	duplicatePodUIDs := make(map[string]bool)
	for _, pod := range pods {
		if pod.UID == "" {
			continue
		}
		if _, duplicate := podsByUID[pod.UID]; duplicate {
			duplicatePodUIDs[pod.UID] = true
			continue
		}
		podsByUID[pod.UID] = pod
	}
	leaseClaimants := make(map[string]map[string]struct{})
	for uid, pod := range podsByUID {
		leaseID := strings.TrimSpace(pod.LeaseID)
		if leaseID == "" {
			continue
		}
		if leaseClaimants[leaseID] == nil {
			leaseClaimants[leaseID] = make(map[string]struct{})
		}
		leaseClaimants[leaseID][uid] = struct{}{}
	}
	podsByName := make(map[string][]leaseagent.PodObservation, len(podsByUID))
	for _, pod := range podsByUID {
		if identity := observerPodIdentity(pod); identity != "" {
			podsByName[identity] = append(podsByName[identity], pod)
		}
	}
	liveCardCounts := make(map[string]int, len(liveByID))
	for _, item := range liveByID {
		if item.State != model.LeasePending && item.State != model.LeaseActive {
			continue
		}
		if strings.TrimSpace(item.Placement.CardID) == "" {
			continue
		}
		liveCardCounts[observerCardKey(item.Placement.Node, item.Placement.CardID)]++
	}
	for cardKey, liveCount := range liveCardCounts {
		if liveCount > 1 {
			r.cardConflicts[cardKey] = true
			delete(r.cardClearedAt, cardKey)
			continue
		}
		if r.cardConflicts[cardKey] {
			r.cardConflicts[cardKey] = false
			r.cardClearedAt[cardKey] = nowMillis
		}
	}
	for cardKey := range r.cardConflicts {
		if liveCardCounts[cardKey] == 0 {
			delete(r.cardConflicts, cardKey)
		}
	}
	for cardKey := range r.cardClearedAt {
		if liveCardCounts[cardKey] == 0 {
			delete(r.cardClearedAt, cardKey)
		}
	}
	blockedLeaseIDs := make(map[string]string)

	leaseIDs := make([]string, 0, len(liveByID))
	for leaseID := range liveByID {
		leaseIDs = append(leaseIDs, leaseID)
	}
	sort.Strings(leaseIDs)

	planLeases := make([]model.Lease, 0, len(leaseIDs))
	observations := make([]leaseagent.PodObservation, 0, len(podsByUID))
	for _, leaseID := range leaseIDs {
		if _, done := r.closed[leaseID]; done {
			continue
		}
		liveLease := liveByID[leaseID]
		if duplicateLeases[leaseID] || !observerLeaseNeedsRecovery(liveLease) {
			continue
		}
		if strings.TrimSpace(liveLease.PodUID) == "" {
			r.recordBlocked("observe", "identity_mismatch")
			continue
		}
		if strings.TrimSpace(liveLease.Placement.Node) == "" || strings.TrimSpace(liveLease.Placement.CardID) == "" {
			r.recordBlocked("observe", "identity_mismatch")
			continue
		}
		if duplicatePodUIDs[liveLease.PodUID] {
			r.recordBlocked("observe", "identity_mismatch")
			continue
		}

		pod, present := podsByUID[liveLease.PodUID]
		var lookupReplacement *leaseagent.PodObservation
		leasePodID := strings.TrimSpace(liveLease.PodID)
		knownPodID := strings.TrimSpace(r.knownPodID[leaseID])
		if leasePodID != "" && knownPodID != "" && leasePodID != knownPodID {
			r.recordBlocked("observe", "identity_mismatch")
			continue
		}
		effectivePodID := leasePodID
		if effectivePodID == "" {
			effectivePodID = knownPodID
		}
		if present {
			observedPodID := observerPodIdentity(pod)
			if effectivePodID != "" && observedPodID != "" && observedPodID != effectivePodID {
				r.recordBlocked("observe", "identity_mismatch")
				continue
			}
			if effectivePodID == "" {
				effectivePodID = observedPodID
			}
		}
		if r.namespace != "" {
			if effectivePodID == "" || observerPodNamespace(effectivePodID) != r.namespace {
				continue
			}
		}
		if effectivePodID != "" {
			r.knownPodID[leaseID] = effectivePodID
		}

		if !present && r.podLookup != nil {
			namespace, name, ok := observerPodIdentityParts(effectivePodID)
			if !ok {
				r.recordBlocked("observe", "identity_mismatch")
				continue
			}
			fetched, found, lookupErr := lookupObserverPod(ctx, r.podLookup, namespace, name)
			if lookupErr != nil {
				count(r.registry, "lease_controller_errors_total", metrics.Labels{"operation": "pod_lookup"})
				slog.Warn("observer pod lookup failed", "lease", leaseID, "pod", effectivePodID, "error", lookupErr)
				r.recordBlocked("observe", "pod_lookup_error")
				continue
			}
			if found {
				fetchedObs := observePod(fetched)
				if fetchedObs.UID == liveLease.PodUID {
					// The API still has the bound Pod even though the snapshot
					// did not; a stale informer cache must not prove Pod-gone.
					observedPodID := observerPodIdentity(fetchedObs)
					if effectivePodID != "" && observedPodID != effectivePodID {
						r.recordBlocked("observe", "identity_mismatch")
						continue
					}
					if annPresent, annOK := observerAnnotationsConsistent(fetchedObs, liveLease); annPresent && !annOK {
						r.recordBlocked("observe", "annotation_conflict")
						continue
					}
					pod = fetchedObs
					present = true
				} else if strings.TrimSpace(fetchedObs.LeaseID) == liveLease.ID {
					// A replacement Pod with the same name claims this lease.
					r.recordBlocked("observe", "annotation_conflict")
					continue
				} else {
					// A different UID at the same name proves the bound Pod UID
					// is absent from the API. The replacement belongs to another
					// Pod; if it is active on the lease node, the same-name
					// replacement check below still blocks release.
					replacement := fetchedObs
					lookupReplacement = &replacement
				}
			}
		}

		// A still-present Pod is Pod-gone only in a terminal phase. A
		// deletion timestamp alone leaves the Pod present and occupies capacity.
		leaseGone := true
		if present && !observerPodTerminal(pod) {
			leaseGone = false
			delete(r.podGoneAt, leaseID)
		}
		if leaseGone {
			if _, recorded := r.podGoneAt[leaseID]; !recorded {
				r.podGoneAt[leaseID] = nowMillis
			}
		}

		blockedReason := ""
		if present && strings.TrimSpace(pod.NodeName) != "" && strings.TrimSpace(pod.NodeName) != liveLease.Placement.Node {
			blockedReason = "identity_mismatch"
		}
		if blockedReason == "" && present {
			annPresent, annOK := observerAnnotationsConsistent(pod, liveLease)
			if annPresent && !annOK {
				blockedReason = "annotation_conflict"
			}
		}
		if blockedReason == "" {
			for claimantUID := range leaseClaimants[leaseID] {
				if claimantUID != liveLease.PodUID {
					blockedReason = "annotation_conflict"
					break
				}
			}
		}
		if blockedReason == "" && liveCardCounts[observerCardKey(liveLease.Placement.Node, liveLease.Placement.CardID)] > 1 {
			r.recordBlocked("observe", observerReasonCompetingLiveLease)
			blockedLeaseIDs[leaseID] = observerReasonCompetingLiveLease
		}
		if blockedReason == "" && effectivePodID != "" {
			candidates := podsByName[effectivePodID]
			if lookupReplacement != nil {
				candidates = append(append([]leaseagent.PodObservation(nil), candidates...), *lookupReplacement)
			}
			for _, candidate := range candidates {
				if candidate.UID == liveLease.PodUID {
					continue
				}
				if observerPodTerminal(candidate) {
					continue
				}
				// A same-name Pod that is not scheduled on the lease's node
				// cannot occupy the leased card. Treating an unscheduled
				// replacement as occupancy would block terminalization while
				// the replacement waits for the card to be released.
				if strings.TrimSpace(candidate.NodeName) == "" ||
					strings.TrimSpace(candidate.NodeName) != strings.TrimSpace(liveLease.Placement.Node) {
					continue
				}
				r.recordBlocked("observe", "pod_replaced")
				blockedLeaseIDs[leaseID] = "pod_replaced"
				break
			}
		}
		if blockedReason != "" {
			r.recordBlocked("observe", blockedReason)
			continue
		}

		planLease := liveLease
		if planLease.PodID == "" && effectivePodID != "" {
			planLease.PodID = effectivePodID
		}
		if goneAt := r.podGoneAt[leaseID]; goneAt > 0 {
			r.agent.SetPodGoneAt(leaseID, goneAt)
		}
		planLeases = append(planLeases, planLease)
		if present {
			observed := pod
			if observerPodTerminal(observed) {
				// A terminal phase is a terminated workload even if a deletion
				// timestamp is also present; report the phase-derived action.
				observed.Deleting = false
			}
			observations = append(observations, observed)
		}
	}

	snapshot, err := r.releases.Load(nowMillis)
	if err != nil {
		count(r.registry, "lease_controller_errors_total", metrics.Labels{"operation": "device_release_snapshot"})
		return fmt.Errorf("lease-controller: load device release snapshot: %w", err)
	}
	podGoneAt := make(map[string]int64, len(r.podGoneAt))
	for leaseID, goneAt := range r.podGoneAt {
		podGoneAt[leaseID] = goneAt
	}
	cardClearedAt := make(map[string]int64, len(r.cardClearedAt))
	for cardID, clearedAt := range r.cardClearedAt {
		cardClearedAt[cardID] = clearedAt
	}
	passSource := observerPassReleaseSource{
		snapshot: snapshot, podGoneAt: podGoneAt,
		liveCardCounts: liveCardCounts, cardClearedAt: cardClearedAt,
		blockedLeaseIDs: blockedLeaseIDs, nowMillis: nowMillis,
	}
	r.agent.SetDeviceReleaseSource(passSource)

	actions := r.agent.Plan(nowMillis, planLeases, observations)
	count(r.registry, "lease_controller_reconcile_total", metrics.Labels{"outcome": "ok"})
	for _, action := range actions {
		if action.Kind != leaseagent.ActionComplete && action.Kind != leaseagent.ActionAbort {
			// Observer mode only submits terminal evidence; it never heartbeats.
			r.agent.Resolve(nowMillis, action, nil)
			continue
		}
		if action.BlockedReason != "" {
			slog.Warn("observer lease action blocked awaiting evidence",
				"action", action.Kind, "lease", action.LeaseID, "reason", action.Reason, "blocked_reason", action.BlockedReason)
			r.countBlockedAction(action)
			continue
		}
		if action.Evidence == nil {
			r.countEvidenceMissing(action)
			continue
		}
		liveLease, liveOK := liveByID[action.LeaseID]
		var observation leaseagent.DeviceReleaseObservation
		released := false
		if liveOK {
			observed, observeErr := passSource.ObserveDeviceRelease(liveLease)
			if observeErr == nil && observed.Released {
				observation = observed
				released = true
			}
		}
		goneAt, goneOK := podGoneAt[action.LeaseID]
		if !liveOK || !goneOK || !released || goneAt <= 0 ||
			goneAt > nowMillis || goneAt < leaseEvidenceLowerBound(liveLease) ||
			observation.ObservedAtMillis < goneAt || observation.ObservedAtMillis > nowMillis {
			action.BlockedReason = leaseagent.ReasonDeviceReleaseUnconfirmed
			action.Evidence = nil
			slog.Warn("observer lease action blocked awaiting ordered fresh evidence",
				"action", action.Kind, "lease", action.LeaseID, "reason", action.Reason,
				"blocked_reason", action.BlockedReason)
			r.countBlockedAction(action)
			continue
		}
		evidence := *action.Evidence
		evidence.PodGoneAtMillis = goneAt
		evidence.DeviceReleasedAtMillis = observation.ObservedAtMillis
		evidence.ObservedAtMillis = observation.ObservedAtMillis
		action.Evidence = &evidence

		actionCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := executeTerminalEvidence(actionCtx, r.client, action)
		cancel()
		outcome := "ok"
		if err != nil {
			if terminalAlreadyApplied(err) {
				outcome = "already_terminal"
				err = nil
			} else {
				outcome = "error"
				slog.Warn("observer lease action failed",
					"action", action.Kind, "lease", action.LeaseID, "reason", action.Reason, "error", err)
			}
		}
		count(r.registry, "lease_controller_actions_total", metrics.Labels{
			"action": string(action.Kind), "outcome": outcome,
		})
		if err == nil {
			delete(r.podGoneAt, action.LeaseID)
			r.closed[action.LeaseID] = struct{}{}
		}
		r.agent.Resolve(nowMillis, action, err)
	}
	return nil
}

func (r *observerReconciler) recordBlocked(action, reason string) {
	count(r.registry, "lease_controller_evidence_blocked_total", metrics.Labels{
		"action": action, "reason": reason,
	})
}

func (r *observerReconciler) countBlockedAction(action leaseagent.Action) {
	count(r.registry, "lease_controller_evidence_blocked_total", metrics.Labels{
		"action": string(action.Kind), "reason": action.BlockedReason,
	})
	count(r.registry, "lease_controller_actions_total", metrics.Labels{
		"action": string(action.Kind), "outcome": "blocked",
	})
}

func (r *observerReconciler) countEvidenceMissing(action leaseagent.Action) {
	count(r.registry, "lease_controller_evidence_blocked_total", metrics.Labels{
		"action": string(action.Kind), "reason": "evidence_missing",
	})
	count(r.registry, "lease_controller_actions_total", metrics.Labels{
		"action": string(action.Kind), "outcome": "blocked",
	})
}

func executeTerminalEvidence(ctx context.Context, client evidenceClient, action leaseagent.Action) error {
	if action.Evidence == nil {
		return errors.New("lease-controller: terminal evidence is required")
	}
	switch action.Kind {
	case leaseagent.ActionComplete:
		_, err := client.CompleteLeaseWithEvidence(ctx, action.LeaseID, action.RequestID, *action.Evidence)
		if err != nil && pendingLeaseCannotComplete(err) {
			// The Pod finished while its bound lease was still pending. The
			// observer does not read status, so it falls back to the abort
			// transition, which accepts pending leases with the same complete
			// evidence.
			_, err = client.AbortLeaseWithEvidence(ctx, action.LeaseID, action.RequestID, *action.Evidence)
		}
		return err
	case leaseagent.ActionAbort:
		_, err := client.AbortLeaseWithEvidence(ctx, action.LeaseID, action.RequestID, *action.Evidence)
		return err
	default:
		return fmt.Errorf("lease-controller: unknown terminal action %q", action.Kind)
	}
}

func terminalAlreadyApplied(err error) bool {
	var apiError *admissionclient.APIError
	if !errors.As(err, &apiError) || apiError.StatusCode != http.StatusConflict {
		return false
	}
	return strings.Contains(strings.ToLower(apiError.Message), "already terminal")
}

func pendingLeaseCannotComplete(err error) bool {
	var apiError *admissionclient.APIError
	if !errors.As(err, &apiError) || apiError.StatusCode != http.StatusConflict {
		return false
	}
	return strings.Contains(strings.ToLower(apiError.Message), "cannot move to released")
}
