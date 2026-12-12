// Package audit checks capacity conservation over a directory snapshot and a
// lease list. It is a read-only library; it does not mutate either store and
// does not define a CLI or a durable event stream.
package audit

import (
	"fmt"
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
	}

	leaseSeen := make(map[string]struct{}, len(s.Leases))
	type held struct {
		memory int64
		slices int
	}
	heldByCard := make(map[string]held)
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
		if _, ok := cardIndex[cardID]; !ok {
			violations = append(violations, fmt.Sprintf("lease %q references unknown card %q", lease.ID, cardID))
		}
		switch lease.State {
		case model.LeasePending, model.LeaseActive:
			if lease.PodID == "" {
				violations = append(violations, fmt.Sprintf("live lease %q has no pod", lease.ID))
			}
			current := heldByCard[cardID]
			current.memory += lease.MemoryMiB
			current.slices += lease.Slices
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
		if card.UsedSlices != live.slices {
			violations = append(violations, fmt.Sprintf(
				"card %q: used slices %d, live leases hold %d", card.ID, card.UsedSlices, live.slices))
		}
		if card.UsedSlices < 0 || card.UsedSlices > card.SliceCount {
			violations = append(violations, fmt.Sprintf(
				"card %q: used slices %d outside 0..%d", card.ID, card.UsedSlices, card.SliceCount))
		}
		if base, ok := s.BaseDeclared[card.ID]; ok {
			expected := base - live.memory
			if card.DeclaredFreeMiB != expected {
				violations = append(violations, fmt.Sprintf(
					"card %q: declared free %d, base %d minus %d leased = %d",
					card.ID, card.DeclaredFreeMiB, base, live.memory, expected))
			}
		}
	}
	sort.Strings(violations)
	return violations
}
