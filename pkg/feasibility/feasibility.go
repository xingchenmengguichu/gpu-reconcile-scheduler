// Package feasibility checks hard placement constraints.
package feasibility

import (
	"fmt"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

// Reason codes returned by Check. They are stable strings for metrics and
// audit records.
const (
	ReasonOK             = "ok"
	ReasonStale          = "stale_telemetry"
	ReasonInvalidRequest = "invalid_request"
	ReasonSlices         = "slices"
	ReasonDeclaredMemory = "declared_memory"
	ReasonFormPolicy     = "form_policy"
)

// FormPolicy selects how model.Card.Form is enforced. The zero value and
// "legacy" preserve the existing aggregate slice/memory behavior exactly;
// "strict" opts into explicit card form enforcement.
type FormPolicy string

const (
	FormPolicyLegacy FormPolicy = "legacy"
	FormPolicyStrict FormPolicy = "strict"
)

// Validate rejects policies other than the zero/legacy and strict values.
func (p FormPolicy) Validate() error {
	switch p {
	case "", FormPolicyLegacy, FormPolicyStrict:
		return nil
	default:
		return fmt.Errorf("feasibility: unknown form policy %q", p)
	}
}

// Strict reports whether the policy enables card form enforcement.
func (p FormPolicy) Strict() bool { return p == FormPolicyStrict }

// CheckFormPolicy is the canonical card form check shared by every scheduling
// stage. Legacy and zero policies accept every card so existing decisions are
// unchanged. Strict policy keeps aggregate sharing for timeslice cards, makes
// whole and vgpu cards exclusive full-card leases, and fails closed for empty,
// unknown, or invalid policies.
//
// Whole/vgpu exclusivity is enforced by requiring a full-slice request and an
// unused declared card (SliceCount > 0, MemoryMiB > 0, UsedSlices == 0,
// DeclaredFreeMiB == MemoryMiB, pod.Slices == card.SliceCount, and a positive
// request memory within card.MemoryMiB). The request memory does not have to
// equal the nominal card memory: the reconciliation gate still applies the
// measured free-minus-margin check, and real cards can reserve memory outside
// the schedulable free total. Once the first full-slice lease binds,
// UsedSlices == SliceCount blocks another strict lease on the same card.
func CheckFormPolicy(policy FormPolicy, pod model.Pod, card model.Card) model.Decision {
	switch policy {
	case "", FormPolicyLegacy:
		return model.Decision{Admit: true, Reason: ReasonOK}
	case FormPolicyStrict:
		return checkStrictForm(pod, card)
	default:
		return model.Decision{Admit: false, Reason: ReasonFormPolicy}
	}
}

func checkStrictForm(pod model.Pod, card model.Card) model.Decision {
	switch card.Form {
	case model.FormTimeSlice:
		return model.Decision{Admit: true, Reason: ReasonOK}
	case model.FormWhole, model.FormVGPU:
		if card.SliceCount <= 0 || card.MemoryMiB <= 0 ||
			card.UsedSlices != 0 || card.DeclaredFreeMiB != card.MemoryMiB ||
			pod.Slices != card.SliceCount || pod.MemoryMiB <= 0 ||
			pod.MemoryMiB > card.MemoryMiB {
			return model.Decision{Admit: false, Reason: ReasonFormPolicy}
		}
		return model.Decision{Admit: true, Reason: ReasonOK}
	default:
		return model.Decision{Admit: false, Reason: ReasonFormPolicy}
	}
}

// Checker implements the Feasibility interface. FormPolicy is optional; its
// zero value preserves the legacy aggregate behavior.
type Checker struct {
	FormPolicy FormPolicy
}

// Validate reports whether the checker's form policy is valid.
func (c Checker) Validate() error { return c.FormPolicy.Validate() }

// Check reports whether a pod satisfies the card's hard constraints and names
// the first failing constraint.
func (c Checker) Check(pod model.Pod, card model.Card) model.Decision {
	if pod.Slices < 0 || pod.MemoryMiB < 0 {
		return model.Decision{Admit: false, Reason: ReasonInvalidRequest}
	}
	if card.Stale {
		return model.Decision{Admit: false, Reason: ReasonStale}
	}
	if decision := CheckFormPolicy(c.FormPolicy, pod, card); !decision.Admit {
		return decision
	}
	if card.FreeSlices() < pod.Slices {
		return model.Decision{Admit: false, Reason: ReasonSlices}
	}
	if card.DeclaredFreeMiB < pod.MemoryMiB {
		return model.Decision{Admit: false, Reason: ReasonDeclaredMemory}
	}
	return model.Decision{Admit: true, Reason: ReasonOK}
}

// Fits reports whether a pod satisfies the card's hard constraints.
func (c Checker) Fits(pod model.Pod, card model.Card) bool {
	return c.Check(pod, card).Admit
}
