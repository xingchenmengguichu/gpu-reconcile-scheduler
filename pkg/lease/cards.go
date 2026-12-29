package lease

import "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"

// EffectiveCard subtracts live reservations admitted after a card sample from
// the declared and measured channels independently, then bounds both by the
// committed requests of live leases on that card. A sample cannot include
// leases that did not exist when it was taken; subtracting those conservatively
// prevents sequential scheduling decisions from reusing the same free capacity
// while the snapshot is unchanged.
//
// Declared fields use DeclaredSampledAtMillis when present, falling back to
// MeasuredAtMillis only for legacy cards without declared provenance. Measured
// fields always use MeasuredAtMillis. The two channels can therefore carry
// different sample times without treating a lease as reflected in the older
// declared view merely because a newer measured sample observed it.
//
// The snapshot/overlay bound and the lease-commitment bound use the
// conservative minimum rather than subtracting an already-reflected lease
// twice, so a pre-sample active lease is not double-counted. The commitment
// bound also closes the underused-active-lease gap: when measured usage is
// below an active lease request, remaining capacity cannot exceed card capacity
// minus the sum of live lease requests. Actual per-lease usage is not part of
// model.Lease, so the full committed request remains reserved here.
func EffectiveCard(card model.Card, leases []model.Lease) model.Card {
	remainingDeclared := card.SliceCount - card.UsedSlices
	if remainingDeclared < 0 {
		remainingDeclared = 0
	}
	remainingMeasured := card.SliceCount - card.MeasuredUsedSlices
	if remainingMeasured < 0 {
		remainingMeasured = 0
	}
	totalSlices := card.SliceCount
	if totalSlices < 0 {
		totalSlices = 0
	}
	totalMemory := card.MemoryMiB
	if totalMemory < 0 {
		totalMemory = 0
	}
	declaredAt := card.DeclaredSampledAtMillis
	if declaredAt <= 0 {
		declaredAt = card.MeasuredAtMillis
	}
	declaredFree := card.DeclaredFreeMiB
	if declaredFree < 0 {
		declaredFree = 0
	}
	measuredFree := card.MeasuredFreeMiB
	if measuredFree < 0 {
		measuredFree = 0
	}
	postDeclaredSlices := 0
	var postDeclaredMemory int64
	postMeasuredSlices := 0
	var postMeasuredMemory int64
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
		if OverlaysCardSnapshot(l, declaredAt) {
			if l.Slices > 0 && postDeclaredSlices < remainingDeclared {
				if l.Slices >= remainingDeclared-postDeclaredSlices {
					postDeclaredSlices = remainingDeclared
				} else {
					postDeclaredSlices += l.Slices
				}
			}
			if l.MemoryMiB > 0 && postDeclaredMemory < declaredFree {
				if l.MemoryMiB >= declaredFree-postDeclaredMemory {
					postDeclaredMemory = declaredFree
				} else {
					postDeclaredMemory += l.MemoryMiB
				}
			}
		}
		if OverlaysCardSnapshot(l, card.MeasuredAtMillis) {
			if l.Slices > 0 && postMeasuredSlices < remainingMeasured {
				if l.Slices >= remainingMeasured-postMeasuredSlices {
					postMeasuredSlices = remainingMeasured
				} else {
					postMeasuredSlices += l.Slices
				}
			}
			if l.MemoryMiB > 0 && postMeasuredMemory < measuredFree {
				if l.MemoryMiB >= measuredFree-postMeasuredMemory {
					postMeasuredMemory = measuredFree
				} else {
					postMeasuredMemory += l.MemoryMiB
				}
			}
		}
	}
	if postDeclaredSlices > 0 {
		if postDeclaredSlices >= remainingDeclared {
			card.UsedSlices = card.SliceCount
		} else {
			card.UsedSlices += postDeclaredSlices
		}
	}
	if postDeclaredMemory > 0 {
		card.DeclaredFreeMiB = subtractFloorZero(card.DeclaredFreeMiB, postDeclaredMemory)
	}
	if card.MeasuredSliceKnown && postMeasuredSlices > 0 {
		if postMeasuredSlices >= remainingMeasured {
			card.MeasuredUsedSlices = card.SliceCount
		} else {
			card.MeasuredUsedSlices += postMeasuredSlices
		}
	}
	if postMeasuredMemory > 0 {
		card.MeasuredFreeMiB = subtractFloorZero(card.MeasuredFreeMiB, postMeasuredMemory)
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
