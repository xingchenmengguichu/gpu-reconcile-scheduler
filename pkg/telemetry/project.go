package telemetry

import (
	"fmt"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

// ProjectDeclared derives the allocator-visible declared view from an
// authoritative card inventory and live leases. It uses the same conservative
// overlay and commitment bound as admission's effective-card accounting, so a
// projected declared view cannot claim more free capacity or fewer used slices
// than admission sees. It does not discover hardware or override a stale
// snapshot; callers still apply the gate and freshness policy.
//
// The optional declared sample timestamp is carried through only when the
// card has one. Legacy cards keep an unspecified (nil) declared timestamp, and
// ProjectDeclared never substitutes the measured timestamp.
func ProjectDeclared(cards []model.Card, leases []model.Lease) (DeclaredView, error) {
	view := DeclaredView{Cards: make(map[string]DeclaredCard, len(cards))}
	known := make(map[string]model.Card, len(cards))
	for _, card := range cards {
		if card.ID == "" {
			return DeclaredView{}, fmt.Errorf("telemetry: declared projection card has no id")
		}
		if _, duplicate := known[card.ID]; duplicate {
			return DeclaredView{}, fmt.Errorf("telemetry: declared projection duplicate card %q", card.ID)
		}
		if card.MemoryMiB < 0 {
			return DeclaredView{}, fmt.Errorf("telemetry: declared projection card %q has negative memory %d", card.ID, card.MemoryMiB)
		}
		if card.DeclaredFreeMiB < 0 || card.DeclaredFreeMiB > card.MemoryMiB {
			return DeclaredView{}, fmt.Errorf("telemetry: declared projection card %q declared free %d outside 0..%d", card.ID, card.DeclaredFreeMiB, card.MemoryMiB)
		}
		if card.SliceCount < 0 || card.UsedSlices < 0 || card.UsedSlices > card.SliceCount {
			return DeclaredView{}, fmt.Errorf("telemetry: declared projection card %q has invalid slice counts %d/%d", card.ID, card.UsedSlices, card.SliceCount)
		}
		if err := card.Validate(); err != nil {
			return DeclaredView{}, fmt.Errorf("telemetry: declared projection card %q: %w", card.ID, err)
		}
		if card.DeclaredSampledAtMillis < 0 {
			return DeclaredView{}, fmt.Errorf("telemetry: declared projection card %q has negative declared sample timestamp %d", card.ID, card.DeclaredSampledAtMillis)
		}
		if err := model.ValidateCardDeclared(card); err != nil {
			return DeclaredView{}, fmt.Errorf("telemetry: declared projection card %q: %w", card.ID, err)
		}
		known[card.ID] = card
	}
	for _, l := range leases {
		if l.State != model.LeaseActive && l.State != model.LeasePending {
			continue
		}
		card, ok := known[l.Placement.CardID]
		if !ok {
			return DeclaredView{}, fmt.Errorf("telemetry: live lease %q references unknown card %q", l.ID, l.Placement.CardID)
		}
		if l.Placement.Node != "" && card.Node != "" && l.Placement.Node != card.Node {
			return DeclaredView{}, fmt.Errorf("telemetry: live lease %q node %q does not match card %q node %q", l.ID, l.Placement.Node, card.ID, card.Node)
		}
	}
	for _, card := range cards {
		effective := lease.EffectiveCard(card, leases)
		entry := DeclaredCard{
			DeclaredFreeMiB: int64Ptr(effective.DeclaredFreeMiB),
			UsedSlices:      intPtr(effective.UsedSlices),
		}
		if effective.SensitiveUsedMiB > 0 {
			entry.SensitiveUsedMiB = int64Ptr(effective.SensitiveUsedMiB)
		}
		if effective.DeclaredSampledAtMillis > 0 {
			entry.DeclaredSampledAtMillis = int64Ptr(effective.DeclaredSampledAtMillis)
		}
		entry.DeclaredSource = effective.DeclaredSource
		entry.AllocatorID = effective.AllocatorID
		entry.AllocatorEpoch = effective.AllocatorEpoch
		entry.AllocatorSequence = effective.AllocatorSequence
		if effective.UUID != "" {
			entry.UUID = stringPtr(effective.UUID)
		}
		if effective.PCIAddress != "" {
			entry.PCIAddress = stringPtr(effective.PCIAddress)
		}
		if effective.MeasuredSliceKnown {
			entry.MeasuredUsedSlices = intPtr(effective.MeasuredUsedSlices)
			entry.MeasuredSliceKnown = boolPtr(effective.MeasuredSliceKnown)
		}
		view.Cards[effective.ID] = entry
	}
	return view, nil
}

func int64Ptr(value int64) *int64 { return &value }

func stringPtr(value string) *string { return &value }

func intPtr(value int) *int { return &value }

func boolPtr(value bool) *bool { return &value }
