// Package preempt plans which leases to release for a pending pod.
package preempt

import (
	"math"
	"sort"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

// ReasonInsufficientAfterPreemption is returned when releasing every eligible
// victim still does not satisfy the request.
const ReasonInsufficientAfterPreemption = "insufficient_after_preemption"

// ReasonStale is returned when the card's measurement is missing, old, or from
// the future.
const ReasonStale = reconcile.ReasonStale

// ReasonWouldFailGate is returned when the selected victims free enough raw
// memory but the reconciliation gate would still reject the result.
const ReasonWouldFailGate = "would_fail_gate"

// ReasonInvalidRequest is returned for a negative incoming request.
const ReasonInvalidRequest = "invalid_request"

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

// Request is a pod, the card it targets, the leases on that card, and the
// reconciliation policy that the result must satisfy.
type Request struct {
	Pod     model.Pod
	Card    model.Card
	Victims []Victim
	Gate    reconcile.Gate
	// PrioritySet distinguishes an explicit priority 0 from the legacy
	// "unspecified" default. When it is false and Pod.Priority is 0, the legacy
	// behavior keeps priority out of victim selection. When it is true, a
	// priority-0 preemptor may only displace a victim with a negative priority.
	PrioritySet bool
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
	if req.Pod.Slices < 0 || req.Pod.MemoryMiB < 0 || req.Pod.Priority < 0 || req.Gate.MarginMiB < 0 {
		return VictimPlan{Feasible: false, Reason: ReasonInvalidRequest}
	}
	if req.Card.MemoryMiB < 0 || req.Card.SliceCount < 0 || req.Card.UsedSlices < 0 ||
		req.Card.MeasuredFreeMiB < 0 || req.Card.DeclaredFreeMiB < 0 {
		return VictimPlan{Feasible: false, Reason: ReasonInvalidRequest}
	}
	if req.Card.ID != "" {
		if req.Card.UsedSlices > req.Card.SliceCount {
			return VictimPlan{Feasible: false, Reason: ReasonInvalidRequest}
		}
		// A single-card plan cannot satisfy a request larger than the card.
		if req.Pod.MemoryMiB > req.Card.MemoryMiB || req.Pod.Slices > req.Card.SliceCount {
			return VictimPlan{Feasible: false, Reason: ReasonInsufficientAfterPreemption}
		}
		if req.Gate.MarginMiB > req.Card.MemoryMiB {
			return VictimPlan{Feasible: false, Reason: ReasonInsufficientAfterPreemption}
		}
	}
	if !req.Gate.Disabled {
		if req.Card.Stale {
			return VictimPlan{Feasible: false, Reason: ReasonStale}
		}
		if req.Gate.NowMillis > 0 && req.Card.MeasuredAtMillis > req.Gate.NowMillis {
			return VictimPlan{Feasible: false, Reason: ReasonStale}
		}
		if req.Gate.MaxAgeMillis > 0 {
			if req.Gate.NowMillis <= 0 ||
				req.Card.MeasuredAtMillis <= 0 ||
				req.Gate.NowMillis-req.Card.MeasuredAtMillis > req.Gate.MaxAgeMillis {
				return VictimPlan{Feasible: false, Reason: ReasonStale}
			}
		}
	}
	margin := req.Gate.MarginMiB
	if margin < 0 || req.Gate.Disabled {
		margin = 0
	}
	if req.Pod.MemoryMiB > math.MaxInt64-margin {
		return VictimPlan{Feasible: false, Reason: ReasonInvalidRequest}
	}
	total := req.Pod.MemoryMiB + margin
	needMemory := int64(0)
	if total > req.Card.MeasuredFreeMiB {
		needMemory = total - req.Card.MeasuredFreeMiB
	}
	needSlices := req.Pod.Slices - req.Card.FreeSlices()
	if needSlices < 0 {
		needSlices = 0
	}
	order := make([]string, 0, len(req.Victims))
	if needMemory == 0 && needSlices == 0 {
		if req.Card.DeclaredFreeMiB < req.Pod.MemoryMiB {
			return VictimPlan{Order: []string{}, Feasible: false, Reason: ReasonWouldFailGate}
		}
		return VictimPlan{Order: order, Feasible: true}
	}

	victims := make([]Victim, 0, len(req.Victims))
	seen := make(map[string]struct{}, len(req.Victims))
	for _, victim := range req.Victims {
		if victim.LeaseID == "" || victim.MemoryMiB < 0 || victim.Slices < 0 {
			continue
		}
		if _, duplicate := seen[victim.LeaseID]; duplicate {
			continue
		}
		if req.Card.ID != "" {
			// An unknown card is not evidence that the victim sits on the
			// target card. Require the explicit placement and bound the
			// release by the card capacity.
			if victim.CardID != req.Card.ID {
				continue
			}
			if victim.MemoryMiB > req.Card.MemoryMiB || victim.Slices > req.Card.SliceCount {
				continue
			}
		}
		// A preemptor with an explicit positive priority may only displace
		// lower-priority victims. Priority 0 is treated as "unspecified" for
		// the legacy payload; PrioritySet distinguishes an explicit zero.
		if (req.PrioritySet || req.Pod.Priority > 0) && victim.Priority >= req.Pod.Priority {
			continue
		}
		seen[victim.LeaseID] = struct{}{}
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

	var releasedMemory int64
	var releasedSlices int
	for _, victim := range victims {
		if needMemory == 0 && needSlices == 0 {
			break
		}
		useful := (needMemory > 0 && victim.MemoryMiB > 0) || (needSlices > 0 && victim.Slices > 0)
		if !useful {
			continue
		}
		order = append(order, victim.LeaseID)
		releasedMemory += victim.MemoryMiB
		releasedSlices += victim.Slices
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
	after := req.Card
	after.MeasuredFreeMiB += releasedMemory
	if after.MeasuredFreeMiB > after.MemoryMiB {
		after.MeasuredFreeMiB = after.MemoryMiB
	}
	after.DeclaredFreeMiB += releasedMemory
	if after.DeclaredFreeMiB > after.MemoryMiB {
		after.DeclaredFreeMiB = after.MemoryMiB
	}
	after.MeasuredUsedMiB -= releasedMemory
	if after.MeasuredUsedMiB < 0 {
		after.MeasuredUsedMiB = 0
	}
	after.UsedSlices -= releasedSlices
	if after.UsedSlices < 0 {
		after.UsedSlices = 0
	}
	if decision := req.Gate.Check(req.Pod, after); !decision.Admit {
		return VictimPlan{Order: []string{}, Feasible: false, Reason: ReasonWouldFailGate}
	}
	if after.DeclaredFreeMiB < req.Pod.MemoryMiB || after.FreeSlices() < req.Pod.Slices {
		return VictimPlan{Order: []string{}, Feasible: false, Reason: ReasonWouldFailGate}
	}
	return VictimPlan{Order: order, Feasible: true}
}
