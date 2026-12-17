// Package directory keeps the declared and measured view of every card.
package directory

import (
	"sort"
	"sync"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

// Directory is a thread-safe, in-memory card directory.
type Directory struct {
	mu       sync.RWMutex
	cards    map[string]*model.Card
	order    []string
	atMillis int64
}

// New creates a directory from cards. Card IDs are sorted once so Snapshot
// copies in deterministic order without sorting on every call. A duplicate ID
// keeps the last card, matching the map semantics.
func New(cards []model.Card) *Directory {
	d := &Directory{cards: make(map[string]*model.Card, len(cards))}
	for i := range cards {
		c := cards[i]
		d.cards[c.ID] = &c
	}
	d.order = make([]string, 0, len(d.cards))
	for id := range d.cards {
		d.order = append(d.order, id)
	}
	sort.Strings(d.order)
	return d
}

// Snapshot returns a copy of all cards, sorted by card ID so callers see a
// deterministic order.
func (d *Directory) Snapshot() model.Snapshot {
	d.mu.RLock()
	defer d.mu.RUnlock()
	out := make([]model.Card, 0, len(d.order))
	for _, id := range d.order {
		if c, ok := d.cards[id]; ok {
			out = append(out, *c)
		}
	}
	return model.Snapshot{Cards: out, AtMillis: d.atMillis}
}

// Card returns one card by ID.
func (d *Directory) Card(id string) (model.Card, bool) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	c, ok := d.cards[id]
	if !ok {
		return model.Card{}, false
	}
	return *c, true
}

// Bind subtracts a pod from both free-memory views. The reference simulator
// treats a successful bind as immediate usage; a real adapter refreshes the
// measured view from telemetry instead. It does not validate capacity; use
// TryBind when the check and the mutation must be atomic.
func (d *Directory) Bind(cardID string, pod model.Pod) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if c, ok := d.cards[cardID]; ok {
		c.UsedSlices += pod.Slices
		c.DeclaredFreeMiB -= pod.MemoryMiB
		c.MeasuredFreeMiB -= pod.MemoryMiB
		c.MeasuredUsedMiB += pod.MemoryMiB
		if pod.Sensitive {
			c.SensitiveUsedMiB += pod.MemoryMiB
		}
	}
}

// TryBind validates the request against the card and applies the bind under
// one write lock. It returns false for an unknown card, a negative request, or
// a request that exceeds slices, declared free memory, or measured free memory.
func (d *Directory) TryBind(cardID string, pod model.Pod) (model.Card, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	c, ok := d.cards[cardID]
	if !ok || pod.Slices < 0 || pod.MemoryMiB < 0 {
		return model.Card{}, false
	}
	if c.SliceCount < 0 || c.UsedSlices < 0 || c.UsedSlices > c.SliceCount ||
		c.DeclaredFreeMiB < 0 || c.MeasuredFreeMiB < 0 || c.MeasuredUsedMiB < 0 || c.SensitiveUsedMiB < 0 {
		return *c, false
	}
	if pod.Slices > c.SliceCount-c.UsedSlices ||
		c.DeclaredFreeMiB < pod.MemoryMiB || c.MeasuredFreeMiB < pod.MemoryMiB {
		return *c, false
	}
	maxInt64 := int64(^uint64(0) >> 1)
	if pod.MemoryMiB > maxInt64-c.MeasuredUsedMiB ||
		(pod.Sensitive && pod.MemoryMiB > maxInt64-c.SensitiveUsedMiB) {
		return *c, false
	}
	c.UsedSlices += pod.Slices
	c.DeclaredFreeMiB -= pod.MemoryMiB
	c.MeasuredFreeMiB -= pod.MemoryMiB
	c.MeasuredUsedMiB += pod.MemoryMiB
	if pod.Sensitive {
		c.SensitiveUsedMiB += pod.MemoryMiB
	}
	return *c, true
}

// Release adds a pod back to both free-memory views. Counters saturate at
// zero and the card capacity so a stale or duplicate release cannot push the
// snapshot outside valid bounds.
func (d *Directory) Release(cardID string, pod model.Pod) {
	d.mu.Lock()
	defer d.mu.Unlock()
	c, ok := d.cards[cardID]
	if !ok {
		return
	}
	slices := pod.Slices
	if slices < 0 {
		slices = 0
	}
	memory := pod.MemoryMiB
	if memory < 0 {
		memory = 0
	}
	usedSlices := c.UsedSlices - slices
	if usedSlices < 0 {
		usedSlices = 0
	}
	if c.SliceCount >= 0 && usedSlices > c.SliceCount {
		usedSlices = c.SliceCount
	}
	c.UsedSlices = usedSlices
	addCapped := func(current, delta, limit int64) int64 {
		if delta <= 0 {
			return current
		}
		if current > limit-delta {
			return limit
		}
		return current + delta
	}
	c.DeclaredFreeMiB = addCapped(c.DeclaredFreeMiB, memory, c.MemoryMiB)
	c.MeasuredFreeMiB = addCapped(c.MeasuredFreeMiB, memory, c.MemoryMiB)
	if memory >= c.MeasuredUsedMiB {
		c.MeasuredUsedMiB = 0
	} else {
		c.MeasuredUsedMiB -= memory
	}
	if pod.Sensitive {
		if memory >= c.SensitiveUsedMiB {
			c.SensitiveUsedMiB = 0
		} else {
			c.SensitiveUsedMiB -= memory
		}
		if c.SensitiveUsedMiB > c.MeasuredUsedMiB {
			c.SensitiveUsedMiB = c.MeasuredUsedMiB
		}
	}
}

// SetMeasured updates the measured view of a card and stamps it with the
// directory clock set by SetTime.
func (d *Directory) SetMeasured(cardID string, freeMiB, usedMiB int64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if c, ok := d.cards[cardID]; ok {
		c.MeasuredFreeMiB = freeMiB
		c.MeasuredUsedMiB = usedMiB
		c.MeasuredAtMillis = d.atMillis
	}
}

// SetStale marks a card's telemetry as stale.
func (d *Directory) SetStale(cardID string, stale bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if c, ok := d.cards[cardID]; ok {
		c.Stale = stale
	}
}

// SetTime records the directory clock.
func (d *Directory) SetTime(atMillis int64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.atMillis = atMillis
}
