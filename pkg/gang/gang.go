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

func validMemorySplit(total, free, used int64) bool {
	if total < 0 || free < 0 || used < 0 {
		return false
	}
	if free > total || used > total {
		return false
	}
	return used <= total-free
}

// PlanPlacements places every pod or none of them. It works on a local copy of
// the cards. Pods are visited most-constrained-first: the number of cards that
// pass the gate and feasibility check, ascending, then the original pod index.
// Cards are considered in ID order. The returned placements use the same index
// as the pod slice.
//
// The ordering is a heuristic, not an exact two-dimensional packing proof. It
// removes the common greedy false negative where a large pod is placed after a
// small pod has consumed the only card that could hold it.
//
// A pod must pass the reconciliation gate and the feasibility check before it
// is placed. Capacity consumed by an earlier pod is subtracted from the local
// copy, so a group cannot oversubscribe a card. If a pod cannot be placed, the
// result is an UnschedulableError holding the pod ID and the first reason seen
// while scanning the cards.
func PlanPlacements(req Request, gate reconcile.Gate, checker feasibility.Checker) ([]model.Placement, error) {
	if err := checker.FormPolicy.Validate(); err != nil {
		return nil, fmt.Errorf("gang: form policy: %w", err)
	}
	podSeen := make(map[string]struct{}, len(req.Pods))
	for _, pod := range req.Pods {
		if pod.Slices < 0 || pod.MemoryMiB < 0 || pod.Priority < 0 || pod.DeadlineMillis < 0 {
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
		if card.SliceCount < 0 || card.UsedSlices < 0 || card.UsedSlices > card.SliceCount ||
			card.MemoryMiB < 0 || card.DeclaredFreeMiB < 0 || card.MeasuredFreeMiB < 0 || card.MeasuredUsedMiB < 0 ||
			card.DeclaredFreeMiB > card.MemoryMiB ||
			!validMemorySplit(card.MemoryMiB, card.MeasuredFreeMiB, card.MeasuredUsedMiB) {
			return nil, fmt.Errorf("%w: card %q has invalid inventory counters", ErrInvalidInventory, card.ID)
		}
		if _, duplicate := cardSeen[card.ID]; duplicate {
			return nil, fmt.Errorf("%w: duplicate card id %q", ErrInvalidInventory, card.ID)
		}
		cardSeen[card.ID] = struct{}{}
	}
	cards := append([]model.Card(nil), req.Cards...)
	sort.Slice(cards, func(i, j int) bool { return cards[i].ID < cards[j].ID })

	// Count eligible cards before any placement. The count is only an ordering
	// hint; capacity is still re-checked for each pod against the updated copy.
	ordered := make([]int, len(req.Pods))
	counts := make([]int, len(req.Pods))
	for i := range ordered {
		ordered[i] = i
		for _, card := range cards {
			if gate.Check(req.Pods[i], card).Admit && checker.Check(req.Pods[i], card).Admit {
				counts[i]++
			}
		}
	}
	sort.SliceStable(ordered, func(i, j int) bool {
		left, right := ordered[i], ordered[j]
		if counts[left] != counts[right] {
			return counts[left] < counts[right]
		}
		return left < right
	})

	placements := make([]model.Placement, len(req.Pods))
	for _, podIndex := range ordered {
		pod := req.Pods[podIndex]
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
		placements[podIndex] = model.Placement{Node: card.Node, CardID: card.ID}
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
// an error. The whole reservation runs in one executor transaction, so a
// concurrent scheduling cycle never observes a partially committed group and
// failure mid-loop restores capacity before releasing the executor lock. The
// caller must treat the group as unplaced.
func Reserve(exec *execute.Executor, placements []model.Placement, pods []model.Pod, nowMillis int64) (Plan, error) {
	return reserve(exec, placements, pods, nil, feasibility.Checker{}, nowMillis)
}

// ReserveWithGate re-checks the reconciliation gate and hard feasibility for
// each card immediately before reserving it. Use it when planning and
// reservation are separated in time and the telemetry may have changed.
func ReserveWithGate(exec *execute.Executor, placements []model.Placement, pods []model.Pod, gate reconcile.Gate, checker feasibility.Checker, nowMillis int64) (Plan, error) {
	return reserve(exec, placements, pods, &gate, checker, nowMillis)
}

// ReserveWithFormPolicy reserves every placement using the supplied card form
// policy. Zero and legacy preserve Reserve; strict enforces exclusive
// full-card whole/vgpu leases during the transactional commit checks.
func ReserveWithFormPolicy(exec *execute.Executor, placements []model.Placement, pods []model.Pod, policy feasibility.FormPolicy, nowMillis int64) (Plan, error) {
	if err := policy.Validate(); err != nil {
		return Plan{}, fmt.Errorf("gang: form policy: %w", err)
	}
	return reserve(exec, placements, pods, nil, feasibility.Checker{FormPolicy: policy}, nowMillis)
}

func reserve(exec *execute.Executor, placements []model.Placement, pods []model.Pod, gate *reconcile.Gate, checker feasibility.Checker, nowMillis int64) (Plan, error) {
	if err := checker.FormPolicy.Validate(); err != nil {
		return Plan{}, fmt.Errorf("gang: form policy: %w", err)
	}
	if exec == nil || exec.Directory == nil || exec.Leases == nil {
		return Plan{}, fmt.Errorf("gang: executor is incomplete")
	}
	if len(placements) != len(pods) {
		return Plan{}, fmt.Errorf("gang: %d placements for %d pods", len(placements), len(pods))
	}
	podSeen := make(map[string]struct{}, len(pods))
	for i, pod := range pods {
		if pod.ID == "" {
			return Plan{}, fmt.Errorf("gang: pod at index %d has no id", i)
		}
		if pod.Slices < 0 || pod.MemoryMiB < 0 || pod.Priority < 0 || pod.DeadlineMillis < 0 {
			return Plan{}, fmt.Errorf("gang: pod %q has a negative resource, priority, or deadline", pod.ID)
		}
		if _, duplicate := podSeen[pod.ID]; duplicate {
			return Plan{}, fmt.Errorf("gang: duplicate pod id %q", pod.ID)
		}
		podSeen[pod.ID] = struct{}{}
	}

	var plan Plan
	err := exec.WithTransaction(func(tx *execute.Tx) error {
		e := tx.Executor()
		opened := make([]string, 0, len(placements))
		committed := false
		defer func() {
			if committed {
				return
			}
			for i := len(opened) - 1; i >= 0; i-- {
				tx.Unreserve(opened[i], nowMillis)
			}
		}()
		for i, placement := range placements {
			card, ok := e.Directory.Card(placement.CardID)
			if !ok {
				return fmt.Errorf("gang: pod %q: card %q not found", pods[i].ID, placement.CardID)
			}
			if placement.CardID == "" || placement.Node != card.Node {
				return fmt.Errorf("gang: pod %q: placement node %q does not match card %q node %q", pods[i].ID, placement.Node, placement.CardID, card.Node)
			}
			if decision := feasibility.CheckFormPolicy(checker.FormPolicy, pods[i], card); !decision.Admit {
				return fmt.Errorf("gang: pod %q: card %q failed feasibility: %s", pods[i].ID, card.ID, decision.Reason)
			}
			if card.FreeSlices() < pods[i].Slices || card.DeclaredFreeMiB < pods[i].MemoryMiB || card.MeasuredFreeMiB < pods[i].MemoryMiB {
				return fmt.Errorf(
					"gang: pod %q: card %q has %d free slices, %d declared MiB, and %d measured MiB",
					pods[i].ID, placement.CardID, card.FreeSlices(), card.DeclaredFreeMiB, card.MeasuredFreeMiB,
				)
			}
			if gate != nil {
				if decision := gate.Check(pods[i], card); !decision.Admit {
					return fmt.Errorf("gang: pod %q: gate rejected card %q: %s", pods[i].ID, card.ID, decision.Reason)
				}
			}
			// Feasibility is always checked. Reserve (the ungated path) must not
			// skip the stale, slice, and declared-memory checks just because the
			// caller did not pass a gate.
			if decision := checker.Check(pods[i], card); !decision.Admit {
				return fmt.Errorf("gang: pod %q: card %q failed feasibility: %s", pods[i].ID, card.ID, decision.Reason)
			}
			lease := tx.Reserve(pods[i], placement, nowMillis)
			if lease.ID == "" {
				return fmt.Errorf("gang: pod %q: reserve returned no lease", pods[i].ID)
			}
			opened = append(opened, lease.ID)
		}
		plan = Plan{
			Placements: append([]model.Placement(nil), placements...),
			LeaseIDs:   opened,
		}
		committed = true
		return nil
	})
	if err != nil {
		return Plan{}, err
	}
	return plan, nil
}

// Activate promotes every pending lease to active atomically. If any lease is
// unknown, duplicated, or non-pending, none are activated and the group stays
// pending.
func Activate(exec *execute.Executor, leaseIDs []string, nowMillis int64) bool {
	if exec == nil || exec.Leases == nil {
		return false
	}
	return exec.ActivateAll(leaseIDs, nowMillis)
}

// Unreserve rolls back every pending lease in reverse order. Leases that are
// unknown or already terminal are skipped.
func Unreserve(exec *execute.Executor, leaseIDs []string, nowMillis int64) {
	if exec == nil || exec.Directory == nil || exec.Leases == nil {
		return
	}
	for i := len(leaseIDs) - 1; i >= 0; i-- {
		exec.Unreserve(leaseIDs[i], nowMillis)
	}
}
