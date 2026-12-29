package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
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

type observerPodIdentity struct {
	LeaseID string
	CardID  string
	Node    string
}

func observerPodIdentityFromObservation(pod leaseagent.PodObservation) (observerPodIdentity, bool) {
	identity := observerPodIdentity{
		LeaseID: strings.TrimSpace(pod.LeaseID),
		CardID:  strings.TrimSpace(pod.LeaseCardID),
		Node:    strings.TrimSpace(pod.LeaseNode),
	}
	if identity.LeaseID == "" || identity.CardID == "" || identity.Node == "" {
		return observerPodIdentity{}, false
	}
	for _, value := range []string{identity.LeaseID, identity.CardID, identity.Node} {
		if strings.ContainsAny(value, " \t\r\n") {
			return observerPodIdentity{}, false
		}
	}
	return identity, true
}

func observerPodTerminal(pod leaseagent.PodObservation) bool {
	return pod.Phase == leaseagent.PodSucceeded || pod.Phase == leaseagent.PodFailed
}

// observerReconciler tracks Pods carrying gate controller lease annotations,
// waits for Pod-gone and an independent device-release observation, and
// submits complete terminal evidence through the observer credential. It
// never calls status or heartbeat endpoints and never fabricates release.
type observerReconciler struct {
	mu       sync.Mutex
	tracked  map[string]leaseagent.PodObservation
	closed   map[string]struct{}
	client   evidenceClient
	agent    *leaseagent.Agent
	registry *metrics.Registry
}

func newObserverReconciler(client evidenceClient, agent *leaseagent.Agent, registry *metrics.Registry) *observerReconciler {
	return &observerReconciler{
		tracked:  make(map[string]leaseagent.PodObservation),
		closed:   make(map[string]struct{}),
		client:   client,
		agent:    agent,
		registry: registry,
	}
}

// Reconcile consumes one Pod list snapshot. A Pod becomes a terminal candidate
// when its phase is Succeeded or Failed, or when a previously tracked Pod is no
// longer present (Pod-gone) and the missing grace window elapses.
func (r *observerReconciler) Reconcile(ctx context.Context, pods []leaseagent.PodObservation, nowMillis int64) error {
	if r == nil || r.client == nil || r.agent == nil {
		return errors.New("lease-controller: observer client and agent are required")
	}
	if nowMillis < 0 {
		nowMillis = 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.tracked == nil {
		r.tracked = make(map[string]leaseagent.PodObservation)
	}
	if r.closed == nil {
		r.closed = make(map[string]struct{})
	}

	current := make(map[string]leaseagent.PodObservation, len(pods))
	for _, pod := range pods {
		if pod.UID == "" {
			continue
		}
		if _, duplicate := current[pod.UID]; duplicate {
			continue
		}
		if _, done := r.closed[pod.UID]; done {
			continue
		}
		current[pod.UID] = pod
	}
	leaseOwners := make(map[string]string)
	duplicateLeases := make(map[string]bool)
	for uid, pod := range current {
		identity, ok := observerPodIdentityFromObservation(pod)
		if !ok {
			continue
		}
		if owner, exists := leaseOwners[identity.LeaseID]; exists && owner != uid {
			duplicateLeases[identity.LeaseID] = true
		} else {
			leaseOwners[identity.LeaseID] = uid
		}
	}

	for uid, pod := range current {
		identity, ok := observerPodIdentityFromObservation(pod)
		if !ok || duplicateLeases[identity.LeaseID] {
			if _, tracked := r.tracked[uid]; tracked {
				delete(r.tracked, uid)
				count(r.registry, "lease_controller_evidence_blocked_total", metrics.Labels{
					"action": "observe", "reason": "identity_mismatch",
				})
			}
			continue
		}
		if previous, tracked := r.tracked[uid]; tracked {
			previousIdentity, ok := observerPodIdentityFromObservation(previous)
			if !ok || previousIdentity != identity {
				delete(r.tracked, uid)
				count(r.registry, "lease_controller_evidence_blocked_total", metrics.Labels{
					"action": "observe", "reason": "identity_mismatch",
				})
				continue
			}
		}
		r.tracked[uid] = pod
	}
	observedUIDs := make(map[string]struct{}, len(pods))
	for _, pod := range pods {
		if pod.UID != "" {
			observedUIDs[pod.UID] = struct{}{}
		}
	}
	for uid := range r.closed {
		if _, present := observedUIDs[uid]; !present {
			delete(r.closed, uid)
		}
	}
	trackedLeaseOwners := make(map[string]string, len(r.tracked))
	trackedDuplicates := make(map[string]bool)
	for uid, tracked := range r.tracked {
		identity, ok := observerPodIdentityFromObservation(tracked)
		if !ok {
			continue
		}
		if owner, exists := trackedLeaseOwners[identity.LeaseID]; exists && owner != uid {
			trackedDuplicates[identity.LeaseID] = true
		} else {
			trackedLeaseOwners[identity.LeaseID] = uid
		}
	}

	leases := make([]model.Lease, 0, len(r.tracked))
	observations := make([]leaseagent.PodObservation, 0, len(r.tracked))
	for uid, tracked := range r.tracked {
		identity, ok := observerPodIdentityFromObservation(tracked)
		if !ok || trackedDuplicates[identity.LeaseID] {
			if trackedDuplicates[identity.LeaseID] {
				count(r.registry, "lease_controller_evidence_blocked_total", metrics.Labels{
					"action": "observe", "reason": "identity_mismatch",
				})
			}
			continue
		}
		currentPod, present := current[uid]
		if present {
			if currentPod.NodeName != "" && currentPod.NodeName != identity.Node {
				count(r.registry, "lease_controller_evidence_blocked_total", metrics.Labels{
					"action": "observe", "reason": "identity_mismatch",
				})
				continue
			}
			if !observerPodTerminal(currentPod) {
				continue
			}
			// A terminal phase is a terminated workload even if a deletion
			// timestamp is also present; report the phase-derived action.
			currentPod.Deleting = false
		}
		leases = append(leases, model.Lease{
			ID:        identity.LeaseID,
			PodID:     tracked.Namespace + "/" + tracked.Name,
			PodUID:    uid,
			Placement: model.Placement{Node: identity.Node, CardID: identity.CardID},
			State:     model.LeaseActive,
		})
		if present {
			observations = append(observations, currentPod)
		}
	}

	actions := r.agent.Plan(nowMillis, leases, observations)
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
			count(r.registry, "lease_controller_evidence_blocked_total", metrics.Labels{
				"action": string(action.Kind), "reason": action.BlockedReason,
			})
			count(r.registry, "lease_controller_actions_total", metrics.Labels{
				"action": string(action.Kind), "outcome": "blocked",
			})
			continue
		}
		if action.Evidence == nil {
			count(r.registry, "lease_controller_evidence_blocked_total", metrics.Labels{
				"action": string(action.Kind), "reason": "evidence_missing",
			})
			count(r.registry, "lease_controller_actions_total", metrics.Labels{
				"action": string(action.Kind), "outcome": "blocked",
			})
			continue
		}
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
			delete(r.tracked, action.PodUID)
			r.closed[action.PodUID] = struct{}{}
		}
		r.agent.Resolve(nowMillis, action, err)
	}
	return nil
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
