// Package preempt plans which leases to release for a pending pod and provides
// deterministic, evidence-gated eviction lifecycle and two-phase rebind
// coordination. Planning and state machines consume caller-supplied clocks and
// hooks; the optional EvictionClient is the only component that performs HTTP
// calls, and callers configure its endpoint and credentials explicitly.
package preempt

import (
	"math"
	"sort"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

// ReasonInsufficientAfterPreemption is returned when releasing every eligible
// victim still does not satisfy the request.
const ReasonInsufficientAfterPreemption = "insufficient_after_preemption"

// ReasonStale is returned when the card's measurement is missing, old, or from
// the future.
const ReasonStale = reconcile.ReasonStale

// ReasonDeclaredStale is returned when the declared-channel sample is missing,
// old, or from the future while declared freshness is enabled.
const ReasonDeclaredStale = reconcile.ReasonDeclaredStale

// ReasonWouldFailGate is returned when the selected victims free enough raw
// memory but the reconciliation gate would still reject the result.
const ReasonWouldFailGate = "would_fail_gate"

// ReasonInvalidRequest is returned for a negative incoming request.
const ReasonInvalidRequest = "invalid_request"

// ReasonFormPolicy is returned when strict form policy rejects the incoming
// request or the card state after victim release.
const ReasonFormPolicy = feasibility.ReasonFormPolicy

// Protection is an optional eviction protection class for a victim. The zero
// value is the legacy normal class and preserves existing ordering exactly.
type Protection string

const (
	// ProtectionNone is the default: a normal eviction candidate.
	ProtectionNone Protection = ""
	// ProtectionNever is a hard protection: the victim is never selected.
	ProtectionNever Protection = "never"
	// ProtectionBestEffort is a fallback class: best-effort victims are
	// ordered after every normal victim and used only when normal victims
	// cannot close the deficit.
	ProtectionBestEffort Protection = "best_effort"
)

// Short aliases for the two non-default protection classes.
const (
	Never      = ProtectionNever
	BestEffort = ProtectionBestEffort
)

// Victim is one lease that can be released to make room for a pod.
type Victim struct {
	LeaseID     string
	PodID       string
	CardID      string
	Priority    int
	RestartCost float64
	MemoryMiB   int64
	Slices      int
	// Protection optionally protects the victim from preemption. Zero is
	// legacy/normal. Never is never chosen; BestEffort is a fallback class.
	Protection Protection
	// StartMillis is the lease start time used with Request.MinRuntimeMillis.
	// It is ignored when MinRuntimeMillis is zero.
	StartMillis int64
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
	// NowMillis and MinRuntimeMillis optionally enforce a minimum victim
	// runtime. Both zero preserve legacy behavior. When MinRuntimeMillis > 0,
	// NowMillis must be positive, every victim StartMillis must be in
	// (0, NowMillis], and victims younger than MinRuntimeMillis are skipped
	// until the window passes. Negative clocks fail closed.
	NowMillis        int64
	MinRuntimeMillis int64
	// FormPolicy optionally enforces Card.Form. Zero and legacy preserve the
	// existing behavior; strict requires an exclusive full-card whole/vgpu
	// lease after victim release and rejects empty/unknown forms.
	FormPolicy feasibility.FormPolicy
}

// VictimPlan is an ordered victim list. Order is empty when the pod already
// fits or when no set of victims can satisfy it.
type VictimPlan struct {
	Order    []string
	Feasible bool
	Reason   string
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

func validProtection(protection Protection) bool {
	switch protection {
	case ProtectionNone, ProtectionNever, ProtectionBestEffort:
		return true
	default:
		return false
	}
}

// validRequestClocks rejects negative clocks and a missing clock when a
// minimum runtime is requested. Zero/zero preserves the legacy no-check path.
func validRequestClocks(req Request) bool {
	if req.NowMillis < 0 || req.MinRuntimeMillis < 0 ||
		req.Gate.MarginMiB < 0 || req.Gate.MaxAgeMillis < 0 || req.Gate.NowMillis < 0 ||
		req.Gate.DeclaredMaxAgeMillis < 0 {
		return false
	}
	if req.MinRuntimeMillis > 0 && req.NowMillis <= 0 {
		return false
	}
	return true
}

// validVictimClocks rejects negative starts and, when a minimum runtime is
// requested, missing or future starts. StartMillis is ignored otherwise.
func validVictimClocks(req Request, victim Victim) bool {
	if victim.StartMillis < 0 {
		return false
	}
	if req.MinRuntimeMillis > 0 {
		if victim.StartMillis <= 0 || victim.StartMillis > req.NowMillis {
			return false
		}
	}
	return true
}

// recentVictim reports whether a victim is still inside the minimum runtime
// window. The caller must have validated clocks first.
func recentVictim(req Request, victim Victim) bool {
	return req.MinRuntimeMillis > 0 && req.NowMillis-victim.StartMillis < req.MinRuntimeMillis
}

// Plan selects a victim set that releases enough measured memory and free
// slices for the pod.
//
// Candidates are ordered by protection class (normal before BestEffort), then
// lowest priority, lowest restart cost, largest memory release, largest slice
// release, then lease ID. Never-protected victims and victims still inside the
// minimum runtime window are skipped. A victim is selected only while it
// contributes to a remaining deficit, so BestEffort victims are fallbacks only
// after normal victims fail to close the deficit. The returned order contains
// lease IDs.
//
// If the pod already fits, the plan is feasible with an empty order. If the
// candidates cannot close both deficits, the plan is infeasible with
// ReasonInsufficientAfterPreemption. Invalid or negative clocks, unknown
// protections, and duplicate victim lease IDs (even when one duplicate would
// have been filtered out) fail closed with ReasonInvalidRequest, matching
// Execute's duplicate-victim rejection.
func Plan(req Request) VictimPlan {
	if req.Pod.Slices < 0 || req.Pod.MemoryMiB < 0 || req.Pod.Priority < 0 || req.Gate.MarginMiB < 0 {
		return VictimPlan{Feasible: false, Reason: ReasonInvalidRequest}
	}
	if err := req.FormPolicy.Validate(); err != nil {
		return VictimPlan{Feasible: false, Reason: ReasonInvalidRequest}
	}
	if !validRequestClocks(req) {
		return VictimPlan{Feasible: false, Reason: ReasonInvalidRequest}
	}
	seenLeaseIDs := make(map[string]struct{}, len(req.Victims))
	for _, victim := range req.Victims {
		if !validProtection(victim.Protection) || !validVictimClocks(req, victim) {
			return VictimPlan{Feasible: false, Reason: ReasonInvalidRequest}
		}
		if _, duplicate := seenLeaseIDs[victim.LeaseID]; duplicate {
			return VictimPlan{Feasible: false, Reason: ReasonInvalidRequest}
		}
		seenLeaseIDs[victim.LeaseID] = struct{}{}
	}
	if req.Card.MemoryMiB < 0 || req.Card.SliceCount < 0 || req.Card.UsedSlices < 0 ||
		req.Card.MeasuredFreeMiB < 0 || req.Card.DeclaredFreeMiB < 0 || req.Card.MeasuredUsedMiB < 0 {
		return VictimPlan{Feasible: false, Reason: ReasonInvalidRequest}
	}
	if req.Card.UsedSlices > req.Card.SliceCount || req.Card.DeclaredFreeMiB > req.Card.MemoryMiB ||
		!validMemorySplit(req.Card.MemoryMiB, req.Card.MeasuredFreeMiB, req.Card.MeasuredUsedMiB) {
		return VictimPlan{Feasible: false, Reason: ReasonInvalidRequest}
	}
	if req.Card.ID != "" {
		// A single-card plan cannot satisfy a request larger than the card.
		if req.Pod.MemoryMiB > req.Card.MemoryMiB || req.Pod.Slices > req.Card.SliceCount {
			return VictimPlan{Feasible: false, Reason: ReasonInsufficientAfterPreemption}
		}
		if req.Gate.MarginMiB > req.Card.MemoryMiB {
			return VictimPlan{Feasible: false, Reason: ReasonInsufficientAfterPreemption}
		}
	}
	if req.Card.Stale {
		return VictimPlan{Feasible: false, Reason: ReasonStale}
	}
	if !req.Gate.Disabled {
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
		if req.Gate.DeclaredMaxAgeMillis > 0 && req.Card.DeclaredSource != model.DeclaredSourceStaticCapacity {
			if req.Gate.NowMillis <= 0 ||
				req.Card.DeclaredSampledAtMillis <= 0 ||
				req.Card.DeclaredSampledAtMillis > req.Gate.NowMillis ||
				req.Gate.NowMillis-req.Card.DeclaredSampledAtMillis > req.Gate.DeclaredMaxAgeMillis {
				return VictimPlan{Feasible: false, Reason: ReasonDeclaredStale}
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
		if decision := feasibility.CheckFormPolicy(req.FormPolicy, req.Pod, req.Card); !decision.Admit {
			return VictimPlan{Order: []string{}, Feasible: false, Reason: ReasonFormPolicy}
		}
		return VictimPlan{Order: order, Feasible: true}
	}

	victims := make([]Victim, 0, len(req.Victims))
	for _, victim := range req.Victims {
		if victim.LeaseID == "" || victim.MemoryMiB < 0 || victim.Slices < 0 {
			continue
		}
		if victim.Protection == ProtectionNever || recentVictim(req, victim) {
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
		victims = append(victims, victim)
	}
	sort.SliceStable(victims, func(i, j int) bool {
		left, right := victims[i], victims[j]
		if left.Protection != right.Protection {
			return left.Protection != ProtectionBestEffort
		}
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
		if victim.MemoryMiB > req.Card.MemoryMiB-releasedMemory {
			releasedMemory = req.Card.MemoryMiB
		} else {
			releasedMemory += victim.MemoryMiB
		}
		if victim.Slices > req.Card.SliceCount-releasedSlices {
			releasedSlices = req.Card.SliceCount
		} else {
			releasedSlices += victim.Slices
		}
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
	if releasedMemory > after.MemoryMiB-after.MeasuredFreeMiB {
		after.MeasuredFreeMiB = after.MemoryMiB
	} else {
		after.MeasuredFreeMiB += releasedMemory
	}
	if releasedMemory > after.MemoryMiB-after.DeclaredFreeMiB {
		after.DeclaredFreeMiB = after.MemoryMiB
	} else {
		after.DeclaredFreeMiB += releasedMemory
	}
	if releasedMemory > after.MeasuredUsedMiB {
		after.MeasuredUsedMiB = 0
	} else {
		after.MeasuredUsedMiB -= releasedMemory
	}
	if releasedSlices > after.UsedSlices {
		after.UsedSlices = 0
	} else {
		after.UsedSlices -= releasedSlices
	}
	if decision := req.Gate.Check(req.Pod, after); !decision.Admit {
		return VictimPlan{Order: []string{}, Feasible: false, Reason: ReasonWouldFailGate}
	}
	if after.DeclaredFreeMiB < req.Pod.MemoryMiB || after.FreeSlices() < req.Pod.Slices {
		return VictimPlan{Order: []string{}, Feasible: false, Reason: ReasonWouldFailGate}
	}
	if decision := feasibility.CheckFormPolicy(req.FormPolicy, req.Pod, after); !decision.Admit {
		return VictimPlan{Order: []string{}, Feasible: false, Reason: ReasonFormPolicy}
	}
	return VictimPlan{Order: order, Feasible: true}
}
