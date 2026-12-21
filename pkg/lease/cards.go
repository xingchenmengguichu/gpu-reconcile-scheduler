package lease

import "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"

// EffectiveCard subtracts live reservations admitted after a card sample from
// the declared and measured free values and bounds the result by the committed
// requests of live leases on that card. A sample cannot include leases that did
// not exist when it was taken; subtracting those conservatively prevents
// sequential scheduling decisions from reusing the same free capacity while the
// snapshot is unchanged.
//
// The snapshot/overlay bound and the lease-commitment bound use the
// conservative minimum rather than subtracting an already-reflected lease
// twice, so a pre-sample active lease is not double-counted. The commitment
// bound also closes the underused-active-lease gap: when measured usage is
// below an active lease request, remaining capacity cannot exceed card capacity
// minus the sum of live lease requests. Actual per-lease usage is not part of
// model.Lease, so the full committed request remains reserved here.
func EffectiveCard(card model.Card, leases []model.Lease) model.Card {
	remaining := card.SliceCount - card.UsedSlices
	if remaining < 0 {
		remaining = 0
	}
	totalSlices := card.SliceCount
	if totalSlices < 0 {
		totalSlices = 0
	}
	totalMemory := card.MemoryMiB
	if totalMemory < 0 {
		totalMemory = 0
	}
	maxFree := card.DeclaredFreeMiB
	if card.MeasuredFreeMiB > maxFree {
		maxFree = card.MeasuredFreeMiB
	}
	if maxFree < 0 {
		maxFree = 0
	}
	postSlices := 0
	var postMemory int64
	committedSlices := 0
	var committedMemory int64
	for _, l := range leases {
		if l.State != model.LeaseActive && l.State != model.LeasePending {
			continue
		}
		if l.Placement.CardID != card.ID {
			continue
		}
		if l.Slices > 0 && committedSlices < totalSlices {
			if l.Slices >= totalSlices-committedSlices {
				committedSlices = totalSlices
			} else {
				committedSlices += l.Slices
			}
		}
		if l.MemoryMiB > 0 && committedMemory < totalMemory {
			if l.MemoryMiB >= totalMemory-committedMemory {
				committedMemory = totalMemory
			} else {
				committedMemory += l.MemoryMiB
			}
		}
		if !OverlaysCardSnapshot(l, card.MeasuredAtMillis) {
			continue
		}
		if l.Slices > 0 && postSlices < remaining {
			if l.Slices >= remaining-postSlices {
				postSlices = remaining
			} else {
				postSlices += l.Slices
			}
		}
		if l.MemoryMiB > 0 && postMemory < maxFree {
			if l.MemoryMiB >= maxFree-postMemory {
				postMemory = maxFree
			} else {
				postMemory += l.MemoryMiB
			}
		}
	}
	if postSlices > 0 {
		if postSlices >= remaining {
			card.UsedSlices = card.SliceCount
		} else {
			card.UsedSlices += postSlices
		}
	}
	if postMemory > 0 {
		card.DeclaredFreeMiB = subtractFloorZero(card.DeclaredFreeMiB, postMemory)
		card.MeasuredFreeMiB = subtractFloorZero(card.MeasuredFreeMiB, postMemory)
	}
	if committedSlices > card.UsedSlices {
		card.UsedSlices = committedSlices
	}
	if card.MeasuredSliceKnown && committedSlices > card.MeasuredUsedSlices {
		if committedSlices >= card.SliceCount {
			card.MeasuredUsedSlices = card.SliceCount
		} else {
			card.MeasuredUsedSlices = committedSlices
		}
	}
	if committedMemory > 0 {
		freeLimit := totalMemory - committedMemory
		if card.DeclaredFreeMiB > freeLimit {
			card.DeclaredFreeMiB = freeLimit
		}
		if card.MeasuredFreeMiB > freeLimit {
			card.MeasuredFreeMiB = freeLimit
		}
	}
	return card
}

func subtractFloorZero(value, amount int64) int64 {
	if amount >= value {
		return 0
	}
	return value - amount
}
