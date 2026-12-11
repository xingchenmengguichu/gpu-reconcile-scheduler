// Package directory keeps the declared and measured view of every card.
package directory

import (
	"sync"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

// Directory is a thread-safe, in-memory card directory.
type Directory struct {
	mu    sync.RWMutex
	cards map[string]*model.Card
	atMS  int64
}

// New creates a directory from cards.
func New(cards []model.Card) *Directory {
	d := &Directory{cards: make(map[string]*model.Card, len(cards))}
	for i := range cards {
		c := cards[i]
		d.cards[c.ID] = &c
	}
	return d
}

// Snapshot returns a copy of all cards.
func (d *Directory) Snapshot() model.Snapshot {
	d.mu.RLock()
	defer d.mu.RUnlock()
	out := make([]model.Card, 0, len(d.cards))
	for _, c := range d.cards {
		out = append(out, *c)
	}
	return model.Snapshot{Cards: out, AtMS: d.atMS}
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

// Bind subtracts a pod from both declared and measured free memory.
func (d *Directory) Bind(cardID string, pod model.Pod) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if c, ok := d.cards[cardID]; ok {
		c.UsedSlices += pod.Slices
		c.DeclaredFreeMiB -= pod.MemoryMiB
		c.MeasuredFreeMiB -= pod.MemoryMiB
	}
}

// Release adds a pod back to both declared and measured free memory.
func (d *Directory) Release(cardID string, pod model.Pod) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if c, ok := d.cards[cardID]; ok {
		c.UsedSlices -= pod.Slices
		c.DeclaredFreeMiB += pod.MemoryMiB
		c.MeasuredFreeMiB += pod.MemoryMiB
	}
}

// SetMeasured updates the measured view of a card.
func (d *Directory) SetMeasured(cardID string, freeMiB, usedMiB int64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if c, ok := d.cards[cardID]; ok {
		c.MeasuredFreeMiB = freeMiB
		c.MeasuredUsedMiB = usedMiB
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
func (d *Directory) SetTime(atMS int64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.atMS = atMS
}
