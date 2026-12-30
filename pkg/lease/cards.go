package lease

import "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"

// Card overlay arithmetic
//
// A card sample is a point-in-time view. A live lease that began or activated
// at or after the sample time is not reflected in that view, so its full
// committed request is subtracted from the free values conservatively. This
// prevents sequential decisions from reusing the same free capacity while the
// sample is unchanged. Pending leases are always overlaid because they have not
// bound a workload yet.
//
// The same live leases also bound remaining capacity by their committed
// requests: remaining free memory cannot exceed card capacity minus the sum of
// live lease requests, and used slices cannot fall below the sum of live lease
// slice requests. The snapshot/overlay bound and the commitment bound use the
// conservative minimum rather than subtracting an already-reflected lease
// twice. Actual per-lease usage is not part of model.Lease, so the full request
// remains reserved even when measured usage is lower.
//
// Declared and measured channels use independent sample times. The declared
// channel uses DeclaredSampledAtMillis when positive and falls back to
// MeasuredAtMillis only for legacy cards without declared provenance. The
// measured channel always uses MeasuredAtMillis. The two channels can therefore
// carry different sample times without treating a lease as reflected in the
// older declared view merely because a newer measured sample observed it.

// EffectiveCard subtracts live reservations admitted after a card sample from
// the declared and measured channels independently, then bounds both by the
// committed requests of live leases on that card. It does not mutate its inputs.
func EffectiveCard(card model.Card, leases []model.Lease) model.Card {
	return applyCardOverlay(card, aggregateCardLeases(card, leases, ""))
}

// Overlay is an indexed view of live leases for repeated card overlays. It
// builds per-card and per-Pod contributions once from the live lease set. When
// cards are supplied at construction, each card's timestamp-dependent
// contributions are precomputed so EffectiveCard and EffectiveCardExcluding are
// O(1) map lookups. A card that was not supplied is answered from its own
// card lease bucket, never by rescanning the full lease list. An Overlay is
// immutable after construction and safe for concurrent readers.
type Overlay struct {
	byCard map[string]*cardLeaseBucket
	cards  map[cardOverlayKey]cardOverlay
}

type cardOverlayKey struct {
	id         string
	declaredAt int64
	measuredAt int64
}

type overlayLease struct {
	podUID       string
	pending      bool
	activationAt int64
	slices       int
	memoryMiB    int64
}

type cardLeaseBucket struct {
	leases []overlayLease
}

// cardOverlay is the aggregate contribution for one card sample time pair,
// split by Pod UID so excluding the scheduled Pod is a subtraction.
type cardOverlay struct {
	totals overlayContribution
	pods   map[string]overlayContribution
}

// overlayContribution carries raw positive lease requests for the three
// overlay scopes EffectiveCard needs: all live leases, leases newer than the
// declared sample, and leases newer than the measured sample. Raw totals are
// clamped to the card limits by applyCardOverlay, which keeps the capping
// behavior identical to a direct per-lease scan.
type overlayContribution struct {
	slices         int
	memory         int64
	declaredSlices int
	declaredMemory int64
	measuredSlices int
	measuredMemory int64
	saturated      bool
}

// NewOverlay indexes pending and active leases by card. Optional cards
// precompute their declared/measured aggregate contributions so repeated
// EffectiveCard and EffectiveCardExcluding calls are O(1). A nil or empty lease
// list produces a no-op overlay.
func NewOverlay(leases []model.Lease, cards ...model.Card) *Overlay {
	overlay := &Overlay{
		byCard: make(map[string]*cardLeaseBucket),
		cards:  make(map[cardOverlayKey]cardOverlay, len(cards)),
	}
	for _, live := range leases {
		if live.State != model.LeasePending && live.State != model.LeaseActive {
			continue
		}
		if live.Slices <= 0 && live.MemoryMiB <= 0 {
			continue
		}
		record := overlayLease{
			podUID:    live.PodUID,
			slices:    live.Slices,
			memoryMiB: live.MemoryMiB,
		}
		if live.State == model.LeasePending {
			record.pending = true
		} else {
			record.activationAt = live.ActivationMillis
			if record.activationAt <= 0 {
				record.activationAt = live.StartMillis
			}
		}
		bucket := overlay.byCard[live.Placement.CardID]
		if bucket == nil {
			bucket = &cardLeaseBucket{}
			overlay.byCard[live.Placement.CardID] = bucket
		}
		bucket.leases = append(bucket.leases, record)
	}
	for _, card := range cards {
		overlay.indexCard(card)
	}
	return overlay
}

func (o *Overlay) indexCard(card model.Card) {
	if o == nil {
		return
	}
	key := cardOverlayKey{id: card.ID, declaredAt: declaredSampleMillis(card), measuredAt: card.MeasuredAtMillis}
	if _, exists := o.cards[key]; exists {
		return
	}
	bucket := o.byCard[card.ID]
	o.cards[key] = buildCardOverlay(card, bucket)
}

// EffectiveCard returns the effective card with every live lease on the card
// overlaid. It has the same semantics as EffectiveCard(card, leases).
func (o *Overlay) EffectiveCard(card model.Card) model.Card {
	if o == nil {
		return EffectiveCard(card, nil)
	}
	key := cardOverlayKey{id: card.ID, declaredAt: declaredSampleMillis(card), measuredAt: card.MeasuredAtMillis}
	if indexed, ok := o.cards[key]; ok {
		return applyCardOverlay(card, indexed.totals)
	}
	return applyCardOverlay(card, buildCardOverlay(card, o.byCard[card.ID]).totals)
}

// EffectiveCardExcluding returns the effective card with every live lease
// whose PodUID matches podUID removed from the overlay first. An empty podUID
// excludes nothing. Duplicate live leases for the same Pod are all excluded.
func (o *Overlay) EffectiveCardExcluding(card model.Card, podUID string) model.Card {
	if o == nil || podUID == "" {
		return o.EffectiveCard(card)
	}
	key := cardOverlayKey{id: card.ID, declaredAt: declaredSampleMillis(card), measuredAt: card.MeasuredAtMillis}
	if indexed, ok := o.cards[key]; ok && !indexed.totals.saturated {
		if pod, found := indexed.pods[podUID]; found {
			if pod.saturated {
				return applyCardOverlay(card, buildCardOverlayExcluding(card, o.byCard[card.ID], podUID).totals)
			}
			return applyCardOverlay(card, indexed.totals.subtract(pod))
		}
		return applyCardOverlay(card, indexed.totals)
	}
	return applyCardOverlay(card, buildCardOverlayExcluding(card, o.byCard[card.ID], podUID).totals)
}

func declaredSampleMillis(card model.Card) int64 {
	if card.DeclaredSampledAtMillis > 0 {
		return card.DeclaredSampledAtMillis
	}
	return card.MeasuredAtMillis
}

// leaseOverlaysSnapshot mirrors OverlaysCardSnapshot for an indexed lease
// record. Pending leases always overlay; active leases overlay when their
// activation time is at or after the sample.
func leaseOverlaysSnapshot(live overlayLease, measuredAtMillis int64) bool {
	if live.pending {
		return true
	}
	return live.activationAt >= measuredAtMillis
}

func aggregateCardLeases(card model.Card, leases []model.Lease, excludePodUID string) overlayContribution {
	declaredAt := declaredSampleMillis(card)
	var totals overlayContribution
	for _, live := range leases {
		if live.State != model.LeasePending && live.State != model.LeaseActive {
			continue
		}
		if live.Placement.CardID != card.ID {
			continue
		}
		if excludePodUID != "" && live.PodUID == excludePodUID {
			continue
		}
		record := overlayLease{
			podUID:    live.PodUID,
			slices:    live.Slices,
			memoryMiB: live.MemoryMiB,
		}
		if live.State == model.LeasePending {
			record.pending = true
		} else {
			record.activationAt = live.ActivationMillis
			if record.activationAt <= 0 {
				record.activationAt = live.StartMillis
			}
		}
		totals.addLease(record, card.MeasuredAtMillis, declaredAt)
	}
	return totals
}

func buildCardOverlay(card model.Card, bucket *cardLeaseBucket) cardOverlay {
	return buildCardOverlayExcluding(card, bucket, "")
}

func buildCardOverlayExcluding(card model.Card, bucket *cardLeaseBucket, excludePodUID string) cardOverlay {
	result := cardOverlay{pods: make(map[string]overlayContribution)}
	if bucket == nil {
		return result
	}
	declaredAt := declaredSampleMillis(card)
	for _, live := range bucket.leases {
		if excludePodUID != "" && live.podUID == excludePodUID {
			continue
		}
		var entry overlayContribution
		entry.addLease(live, card.MeasuredAtMillis, declaredAt)
		result.totals.merge(entry)
		if live.podUID != "" {
			pod := result.pods[live.podUID]
			pod.merge(entry)
			result.pods[live.podUID] = pod
		}
	}
	return result
}

func (c *overlayContribution) addLease(live overlayLease, measuredAtMillis, declaredAtMillis int64) {
	c.addValues(live, &c.slices, &c.memory)
	if leaseOverlaysSnapshot(live, declaredAtMillis) {
		c.addValues(live, &c.declaredSlices, &c.declaredMemory)
	}
	if leaseOverlaysSnapshot(live, measuredAtMillis) {
		c.addValues(live, &c.measuredSlices, &c.measuredMemory)
	}
}

func (c *overlayContribution) addValues(live overlayLease, slices *int, memory *int64) {
	if live.slices > 0 {
		value, saturated := addSaturatedInt(*slices, live.slices)
		*slices = value
		c.saturated = c.saturated || saturated
	}
	if live.memoryMiB > 0 {
		value, saturated := addSaturatedInt64(*memory, live.memoryMiB)
		*memory = value
		c.saturated = c.saturated || saturated
	}
}

func (c *overlayContribution) merge(other overlayContribution) {
	c.slices = addPlainInt(c.slices, other.slices, &c.saturated)
	c.memory = addPlainInt64(c.memory, other.memory, &c.saturated)
	c.declaredSlices = addPlainInt(c.declaredSlices, other.declaredSlices, &c.saturated)
	c.declaredMemory = addPlainInt64(c.declaredMemory, other.declaredMemory, &c.saturated)
	c.measuredSlices = addPlainInt(c.measuredSlices, other.measuredSlices, &c.saturated)
	c.measuredMemory = addPlainInt64(c.measuredMemory, other.measuredMemory, &c.saturated)
	c.saturated = c.saturated || other.saturated
}

func (c overlayContribution) subtract(other overlayContribution) overlayContribution {
	c.slices -= other.slices
	c.memory -= other.memory
	c.declaredSlices -= other.declaredSlices
	c.declaredMemory -= other.declaredMemory
	c.measuredSlices -= other.measuredSlices
	c.measuredMemory -= other.measuredMemory
	if c.slices < 0 {
		c.slices = 0
	}
	if c.memory < 0 {
		c.memory = 0
	}
	if c.declaredSlices < 0 {
		c.declaredSlices = 0
	}
	if c.declaredMemory < 0 {
		c.declaredMemory = 0
	}
	if c.measuredSlices < 0 {
		c.measuredSlices = 0
	}
	if c.measuredMemory < 0 {
		c.measuredMemory = 0
	}
	return c
}

func addSaturatedInt(current, delta int) (int, bool) {
	const maximum = int(^uint(0) >> 1)
	if delta > maximum-current {
		return maximum, true
	}
	return current + delta, false
}

func addSaturatedInt64(current, delta int64) (int64, bool) {
	const maximum = int64(^uint64(0) >> 1)
	if delta > maximum-current {
		return maximum, true
	}
	return current + delta, false
}

func addPlainInt(current, delta int, saturated *bool) int {
	value, overflowed := addSaturatedInt(current, delta)
	if overflowed {
		*saturated = true
	}
	return value
}

func addPlainInt64(current, delta int64, saturated *bool) int64 {
	value, overflowed := addSaturatedInt64(current, delta)
	if overflowed {
		*saturated = true
	}
	return value
}

func applyCardOverlay(card model.Card, contribution overlayContribution) model.Card {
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
	declaredFree := card.DeclaredFreeMiB
	if declaredFree < 0 {
		declaredFree = 0
	}
	measuredFree := card.MeasuredFreeMiB
	if measuredFree < 0 {
		measuredFree = 0
	}
	committedSlices := clampInt(contribution.slices, totalSlices)
	committedMemory := clampInt64(contribution.memory, totalMemory)
	postDeclaredSlices := clampInt(contribution.declaredSlices, remainingDeclared)
	postDeclaredMemory := clampInt64(contribution.declaredMemory, declaredFree)
	postMeasuredSlices := clampInt(contribution.measuredSlices, remainingMeasured)
	postMeasuredMemory := clampInt64(contribution.measuredMemory, measuredFree)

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

func clampInt(value, limit int) int {
	if value > limit {
		return limit
	}
	if value < 0 {
		return 0
	}
	return value
}

func clampInt64(value, limit int64) int64 {
	if value > limit {
		return limit
	}
	if value < 0 {
		return 0
	}
	return value
}

func subtractFloorZero(value, amount int64) int64 {
	if amount >= value {
		return 0
	}
	return value - amount
}
