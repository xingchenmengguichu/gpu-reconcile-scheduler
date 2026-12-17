// Package audit checks capacity conservation over a directory snapshot and a
// lease list. It is a read-only library; it does not mutate either store and
// does not define a CLI or a durable event stream.
package audit

import (
	"fmt"
	"math"
	"sort"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

// Snapshot is the pair of views the checker compares. BaseDeclared maps a card
// ID to the declared free memory before the active and pending leases were
// applied. Cards without a base entry are checked for slice and lease
// consistency only.
type Snapshot struct {
	Cards        []model.Card
	Leases       []model.Lease
	BaseDeclared map[string]int64
}

// Check returns human-readable violations. An empty result means the snapshot
// passed A1-A4:
//
//	A1 declared conservation: base - active/pending lease memory == declared free
//	A2 slice conservation: used slices == active/pending lease slices
//	A3 terminal and live lease shape
//	A4 duplicate, unknown, or invalid leases
//
// Measured conservation is deliberately not checked: the measured channel is
// refreshed from a sample, and without a refresh baseline an exact equation
// would produce false positives.
func Check(s Snapshot) []string {
	var violations []string
	cardIndex := make(map[string]model.Card, len(s.Cards))
	for _, card := range s.Cards {
		if card.ID == "" {
			violations = append(violations, "card with empty ID")
			continue
		}
		if _, duplicate := cardIndex[card.ID]; duplicate {
			violations = append(violations, fmt.Sprintf("duplicate card %q", card.ID))
		}
		cardIndex[card.ID] = card
		if card.MemoryMiB <= 0 {
			violations = append(violations, fmt.Sprintf("card %q has non-positive memory %d", card.ID, card.MemoryMiB))
		}
		if card.SliceCount < 0 {
			violations = append(violations, fmt.Sprintf("card %q has a negative slice count", card.ID))
		}
		if card.DeclaredFreeMiB < 0 || card.DeclaredFreeMiB > card.MemoryMiB {
			violations = append(violations, fmt.Sprintf("card %q: declared free %d outside 0..%d", card.ID, card.DeclaredFreeMiB, card.MemoryMiB))
		}
		if !model.ValidMemorySplit(card.MemoryMiB, card.MeasuredFreeMiB, card.MeasuredUsedMiB) {
			violations = append(violations, fmt.Sprintf("card %q: measured free %d and used %d are inconsistent with memory %d", card.ID, card.MeasuredFreeMiB, card.MeasuredUsedMiB, card.MemoryMiB))
		}
		if card.SensitiveUsedMiB < 0 || card.SensitiveUsedMiB > card.MeasuredUsedMiB || card.SensitiveUsedMiB > card.MemoryMiB {
			violations = append(violations, fmt.Sprintf("card %q: sensitive used %d is outside measured used %d", card.ID, card.SensitiveUsedMiB, card.MeasuredUsedMiB))
		}
	}

	leaseSeen := make(map[string]struct{}, len(s.Leases))
	type held struct {
		memory         int64
		slices         int
		memoryOverflow bool
		sliceOverflow  bool
	}
	heldByCard := make(map[string]held)
	maxInt := int(^uint(0) >> 1)
	for _, lease := range s.Leases {
		if lease.ID == "" {
			violations = append(violations, "lease with empty ID")
			continue
		}
		if _, duplicate := leaseSeen[lease.ID]; duplicate {
			violations = append(violations, fmt.Sprintf("duplicate lease %q", lease.ID))
		}
		leaseSeen[lease.ID] = struct{}{}
		if lease.MemoryMiB < 0 || lease.Slices < 0 {
			violations = append(violations, fmt.Sprintf("lease %q has a negative resource", lease.ID))
		}
		cardID := lease.Placement.CardID
		if cardID == "" {
			violations = append(violations, fmt.Sprintf("lease %q has no card", lease.ID))
			continue
		}
		card, cardKnown := cardIndex[cardID]
		if !cardKnown {
			violations = append(violations, fmt.Sprintf("lease %q references unknown card %q", lease.ID, cardID))
		} else if lease.Placement.Node != "" && card.Node != "" && lease.Placement.Node != card.Node {
			violations = append(violations, fmt.Sprintf("lease %q node %q does not match card %q node %q", lease.ID, lease.Placement.Node, cardID, card.Node))
		}
		switch lease.State {
		case model.LeasePending, model.LeaseActive:
			if lease.PodID == "" {
				violations = append(violations, fmt.Sprintf("live lease %q has no pod", lease.ID))
			}
			memory, slices := lease.MemoryMiB, lease.Slices
			if memory < 0 {
				memory = 0
			}
			if slices < 0 {
				slices = 0
			}
			current := heldByCard[cardID]
			if memory > math.MaxInt64-current.memory {
				current.memoryOverflow = true
			} else {
				current.memory += memory
			}
			if slices > maxInt-current.slices {
				current.sliceOverflow = true
			} else {
				current.slices += slices
			}
			heldByCard[cardID] = current
		case model.LeaseReleased, model.LeaseExpired, model.LeaseFailed:
			if lease.EndMillis < lease.StartMillis {
				violations = append(violations, fmt.Sprintf("terminal lease %q ends before it starts", lease.ID))
			}
		default:
			violations = append(violations, fmt.Sprintf("lease %q has unknown state %q", lease.ID, lease.State))
		}
	}

	sort.Strings(violations)
	for _, card := range s.Cards {
		if card.ID == "" {
			continue
		}
		live := heldByCard[card.ID]
		if live.memoryOverflow {
			violations = append(violations, fmt.Sprintf("card %q: live lease memory overflows int64", card.ID))
		}
		if live.sliceOverflow {
			violations = append(violations, fmt.Sprintf("card %q: live lease slices overflow int", card.ID))
		}
		if card.UsedSlices != live.slices {
			violations = append(violations, fmt.Sprintf(
				"card %q: used slices %d, live leases hold %d", card.ID, card.UsedSlices, live.slices))
		}
		if card.UsedSlices < 0 || card.UsedSlices > card.SliceCount {
			violations = append(violations, fmt.Sprintf(
				"card %q: used slices %d outside 0..%d", card.ID, card.UsedSlices, card.SliceCount))
		}
		if base, ok := s.BaseDeclared[card.ID]; ok {
			if base < 0 || base > card.MemoryMiB {
				violations = append(violations, fmt.Sprintf(
					"card %q: base declared free %d outside 0..%d", card.ID, base, card.MemoryMiB))
			} else if !live.memoryOverflow {
				expected := base - live.memory
				if card.DeclaredFreeMiB != expected {
					violations = append(violations, fmt.Sprintf(
						"card %q: declared free %d, base %d minus %d leased = %d",
						card.ID, card.DeclaredFreeMiB, base, live.memory, expected))
				}
			}
		}
	}
	for cardID := range s.BaseDeclared {
		if _, ok := cardIndex[cardID]; !ok {
			violations = append(violations, fmt.Sprintf("base declared references unknown card %q", cardID))
		}
	}
	sort.Strings(violations)
	return violations
}
