// Package preempt plans which leases to release for a pending pod.
package preempt

import (
	"sort"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

// ReasonInsufficientAfterPreemption is returned when releasing every eligible
// victim still does not satisfy the request.
const ReasonInsufficientAfterPreemption = "insufficient_after_preemption"

// Victim is one lease that can be released to make room for a pod.
type Victim struct {
	LeaseID     string
	PodID       string
	CardID      string
	Priority    int
	RestartCost float64
	MemoryMiB   int64
	Slices      int
}

// Request is a pod, the card it targets, and the leases on that card.
type Request struct {
	Pod     model.Pod
	Card    model.Card
	Victims []Victim
}

// VictimPlan is an ordered victim list. Order is empty when the pod already
// fits or when no set of victims can satisfy it.
type VictimPlan struct {
	Order    []string
	Feasible bool
	Reason   string
}

// Plan selects a victim set that releases enough measured memory and free
// slices for the pod.
//
// Candidates are ordered by lowest priority, then lowest restart cost, then
// largest memory release, then largest slice release, then lease ID. A victim
// is selected only while it contributes to a remaining deficit. The returned
// order contains lease IDs.
//
// If the pod already fits, the plan is feasible with an empty order. If the
// candidates cannot close both deficits, the plan is infeasible with
// ReasonInsufficientAfterPreemption.
func Plan(req Request) VictimPlan {
	needMemory := req.Pod.MemoryMiB - req.Card.MeasuredFreeMiB
	if needMemory < 0 {
		needMemory = 0
	}
	needSlices := req.Pod.Slices - req.Card.FreeSlices()
	if needSlices < 0 {
		needSlices = 0
	}
	order := make([]string, 0, len(req.Victims))
	if needMemory == 0 && needSlices == 0 {
		return VictimPlan{Order: order, Feasible: true}
	}

	victims := make([]Victim, 0, len(req.Victims))
	for _, victim := range req.Victims {
		if req.Card.ID != "" && victim.CardID != "" && victim.CardID != req.Card.ID {
			continue
		}
		victims = append(victims, victim)
	}
	sort.SliceStable(victims, func(i, j int) bool {
		left, right := victims[i], victims[j]
		if left.Priority != right.Priority {
			return left.Priority < right.Priority
		}
		if left.RestartCost != right.RestartCost {
			return left.RestartCost < right.RestartCost
		}
		if left.MemoryMiB != right.MemoryMiB {
			return left.MemoryMiB > right.MemoryMiB
		}
		if left.Slices != right.Slices {
			return left.Slices > right.Slices
		}
		return left.LeaseID < right.LeaseID
	})

	for _, victim := range victims {
		if needMemory == 0 && needSlices == 0 {
			break
		}
		useful := (needMemory > 0 && victim.MemoryMiB > 0) || (needSlices > 0 && victim.Slices > 0)
		if !useful {
			continue
		}
		order = append(order, victim.LeaseID)
		needMemory -= victim.MemoryMiB
		if needMemory < 0 {
			needMemory = 0
		}
		needSlices -= victim.Slices
		if needSlices < 0 {
			needSlices = 0
		}
	}
	if needMemory > 0 || needSlices > 0 {
		return VictimPlan{Order: []string{}, Feasible: false, Reason: ReasonInsufficientAfterPreemption}
	}
	return VictimPlan{Order: order, Feasible: true}
}
