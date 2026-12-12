// Package gang plans all-or-none placement for a group of pods.
package gang

import (
	"errors"
	"fmt"
	"sort"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/execute"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

// ReasonNoCards is returned when a pod group has no cards to consider.
const ReasonNoCards = "no_cards"

// ReasonInvalidRequest is returned for a negative slice or memory request.
const ReasonInvalidRequest = "invalid_request"

// ErrUnschedulable is the sentinel error for an all-or-none planning failure.
var ErrUnschedulable = errors.New("gang: unschedulable")

// ErrInvalidInventory is returned for duplicate or empty card IDs.
var ErrInvalidInventory = errors.New("gang: invalid inventory")

// ReasonDuplicateID is returned for a duplicate pod ID.
const ReasonDuplicateID = "duplicate_id"

// UnschedulableError names the pod that could not be placed and the first
// rejection reason.
type UnschedulableError struct {
	PodID  string
	Reason string
}

// Error implements error.
func (e *UnschedulableError) Error() string {
	return fmt.Sprintf("gang: pod %q is unschedulable: %s", e.PodID, e.Reason)
}

// Unwrap exposes ErrUnschedulable to errors.Is.
func (e *UnschedulableError) Unwrap() error { return ErrUnschedulable }

// Request is a group of pods and a snapshot of the cards.
type Request struct {
	Pods  []model.Pod
	Cards []model.Card
}

// Plan is a group placement and, after reservation, its lease IDs.
type Plan struct {
	Placements []model.Placement
	LeaseIDs   []string
}

// PlanPlacements places every pod or none of them. It works on a local copy of
// the cards, visits pods in input order, and considers cards in ID order. The
// returned placements use the same index as the pod slice.
//
// A pod must pass the reconciliation gate and the feasibility check before it
// is placed. Capacity consumed by an earlier pod is subtracted from the local
// copy, so a group cannot oversubscribe a card. If a pod cannot be placed, the
// result is an UnschedulableError holding the pod ID and the first reason seen
// while scanning the cards.
func PlanPlacements(req Request, gate reconcile.Gate, checker feasibility.Checker) ([]model.Placement, error) {
	podSeen := make(map[string]struct{}, len(req.Pods))
	for _, pod := range req.Pods {
		if pod.Slices < 0 || pod.MemoryMiB < 0 {
			return nil, &UnschedulableError{PodID: pod.ID, Reason: ReasonInvalidRequest}
		}
		if pod.ID == "" {
			return nil, &UnschedulableError{Reason: ReasonInvalidRequest}
		}
		if _, duplicate := podSeen[pod.ID]; duplicate {
			return nil, &UnschedulableError{PodID: pod.ID, Reason: ReasonDuplicateID}
		}
		podSeen[pod.ID] = struct{}{}
	}
	cardSeen := make(map[string]struct{}, len(req.Cards))
	for _, card := range req.Cards {
		if card.ID == "" {
			return nil, fmt.Errorf("%w: empty card id", ErrInvalidInventory)
		}
		if _, duplicate := cardSeen[card.ID]; duplicate {
			return nil, fmt.Errorf("%w: duplicate card id %q", ErrInvalidInventory, card.ID)
		}
		cardSeen[card.ID] = struct{}{}
	}
	cards := append([]model.Card(nil), req.Cards...)
	sort.Slice(cards, func(i, j int) bool { return cards[i].ID < cards[j].ID })

	placements := make([]model.Placement, 0, len(req.Pods))
	for _, pod := range req.Pods {
		chosen := -1
		reason := ReasonNoCards
		for i := range cards {
			card := cards[i]
			if decision := gate.Check(pod, card); !decision.Admit {
				if reason == ReasonNoCards {
					reason = decision.Reason
				}
				continue
			}
			if decision := checker.Check(pod, card); !decision.Admit {
				if reason == ReasonNoCards {
					reason = decision.Reason
				}
				continue
			}
			chosen = i
			break
		}
		if chosen < 0 {
			return nil, &UnschedulableError{PodID: pod.ID, Reason: reason}
		}
		card := &cards[chosen]
		placements = append(placements, model.Placement{Node: card.Node, CardID: card.ID})
		card.UsedSlices += pod.Slices
		card.DeclaredFreeMiB -= pod.MemoryMiB
		card.MeasuredFreeMiB -= pod.MemoryMiB
		card.MeasuredUsedMiB += pod.MemoryMiB
	}
	return placements, nil
}

// Reserve holds every placement with a pending lease. The placement and pod
// slices must have the same length because a placement belongs to the pod at
// the same index.
//
// If a card is unknown, no longer has enough free capacity, or a reservation
// returns no lease, Reserve rolls back the leases it already opened and returns
// an error. The caller must treat the group as unplaced.
func Reserve(exec *execute.Executor, placements []model.Placement, pods []model.Pod, nowMillis int64) (Plan, error) {
	if len(placements) != len(pods) {
		return Plan{}, fmt.Errorf("gang: %d placements for %d pods", len(placements), len(pods))
	}

	plan := Plan{
		Placements: append([]model.Placement(nil), placements...),
		LeaseIDs:   make([]string, 0, len(placements)),
	}
	for i, placement := range placements {
		card, ok := exec.Directory.Card(placement.CardID)
		if !ok {
			Unreserve(exec, plan.LeaseIDs, nowMillis)
			return Plan{}, fmt.Errorf("gang: pod %q: card %q not found", pods[i].ID, placement.CardID)
		}
		if card.FreeSlices() < pods[i].Slices || card.DeclaredFreeMiB < pods[i].MemoryMiB || card.MeasuredFreeMiB < pods[i].MemoryMiB {
			Unreserve(exec, plan.LeaseIDs, nowMillis)
			return Plan{}, fmt.Errorf(
				"gang: pod %q: card %q has %d free slices, %d declared MiB, and %d measured MiB",
				pods[i].ID, placement.CardID, card.FreeSlices(), card.DeclaredFreeMiB, card.MeasuredFreeMiB,
			)
		}
		lease := exec.Reserve(pods[i], placement, nowMillis)
		if lease.ID == "" {
			Unreserve(exec, plan.LeaseIDs, nowMillis)
			return Plan{}, fmt.Errorf("gang: pod %q: reserve returned no lease", pods[i].ID)
		}
		plan.LeaseIDs = append(plan.LeaseIDs, lease.ID)
	}
	return plan, nil
}

// Activate promotes every pending lease to active. It validates the whole set
// before changing any state, so one unknown or non-pending lease leaves the
// group pending and returns false.
func Activate(exec *execute.Executor, leaseIDs []string, nowMillis int64) bool {
	seen := make(map[string]struct{}, len(leaseIDs))
	for _, leaseID := range leaseIDs {
		if _, duplicate := seen[leaseID]; duplicate {
			return false
		}
		seen[leaseID] = struct{}{}
		lease, ok := exec.Leases.Get(leaseID)
		if !ok || lease.State != model.LeasePending {
			return false
		}
	}
	for _, leaseID := range leaseIDs {
		if !exec.Activate(leaseID, nowMillis) {
			return false
		}
	}
	return true
}

// Unreserve rolls back every pending lease in reverse order. Leases that are
// unknown or already terminal are skipped.
func Unreserve(exec *execute.Executor, leaseIDs []string, nowMillis int64) {
	for i := len(leaseIDs) - 1; i >= 0; i-- {
		exec.Unreserve(leaseIDs[i], nowMillis)
	}
}
