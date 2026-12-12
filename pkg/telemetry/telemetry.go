// Package telemetry reads and writes the JSON snapshot produced by the
// nvidia-smi collector and converts it into the directory's card model.
package telemetry

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

// Card is one GPU sample in the snapshot file.
type Card struct {
	ID              string `json:"id"`
	Node            string `json:"node"`
	Form            string `json:"form,omitempty"`
	SliceCount      int    `json:"slice_count"`
	UsedSlices      int    `json:"used_slices"`
	MemoryMiB       int64  `json:"memory_mib"`
	FreeMiB         int64  `json:"free_mib"`
	UsedMiB         int64  `json:"used_mib"`
	SampledAtMillis int64  `json:"sampled_at_millis,omitempty"`
}

// Snapshot is the collector output.
type Snapshot struct {
	SampledAtMillis int64  `json:"sampled_at_millis"`
	Cards           []Card `json:"cards"`
}

// Load reads a snapshot and returns cards ready for the gate. A card is marked
// stale when the snapshot or the card has no timestamp, or when the sample is
// older than maxAgeMillis. A maxAge of zero disables the age check but still
// requires a timestamp.
func Load(path string, nowMillis, maxAgeMillis int64) ([]model.Card, Snapshot, error) {
	var snapshot Snapshot
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, snapshot, err
	}
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return nil, snapshot, fmt.Errorf("telemetry: %w", err)
	}
	if len(snapshot.Cards) == 0 {
		return nil, snapshot, fmt.Errorf("telemetry: snapshot has no cards")
	}
	seen := make(map[string]bool, len(snapshot.Cards))
	cards := make([]model.Card, 0, len(snapshot.Cards))
	for i, c := range snapshot.Cards {
		if c.ID == "" {
			return nil, snapshot, fmt.Errorf("telemetry: card %d has no id", i)
		}
		if seen[c.ID] {
			return nil, snapshot, fmt.Errorf("telemetry: duplicate card id %q", c.ID)
		}
		seen[c.ID] = true
		if c.MemoryMiB < 0 || c.FreeMiB < 0 || c.UsedMiB < 0 {
			return nil, snapshot, fmt.Errorf("telemetry: card %q has a negative memory value", c.ID)
		}
		if c.SliceCount < 0 || c.UsedSlices < 0 || c.UsedSlices > c.SliceCount {
			return nil, snapshot, fmt.Errorf("telemetry: card %q has an invalid slice count", c.ID)
		}
		form := c.Form
		if form == "" {
			form = string(model.FormTimeSlice)
		}
		free := c.FreeMiB
		if free == 0 && c.MemoryMiB > 0 {
			free = c.MemoryMiB - c.UsedMiB
			if free < 0 {
				free = 0
			}
		}
		stamp := c.SampledAtMillis
		if stamp <= 0 {
			stamp = snapshot.SampledAtMillis
		}
		stale := stamp <= 0
		if !stale && maxAgeMillis > 0 && nowMillis-stamp > maxAgeMillis {
			stale = true
		}
		cards = append(cards, model.Card{
			ID:               c.ID,
			Node:             c.Node,
			Form:             model.Form(form),
			SliceCount:       c.SliceCount,
			UsedSlices:       c.UsedSlices,
			MemoryMiB:        c.MemoryMiB,
			DeclaredFreeMiB:  free,
			MeasuredFreeMiB:  free,
			MeasuredUsedMiB:  c.UsedMiB,
			MeasuredAtMillis: stamp,
			Stale:            stale,
		})
	}
	return cards, snapshot, nil
}

// Publish replaces the telemetry gauges in the registry.
func Publish(registry *metrics.Registry, cards []model.Card, nowMillis int64) {
	registry.Delete("telemetry_free_mib")
	registry.Delete("telemetry_used_mib")
	registry.Delete("telemetry_stale_cards")
	registry.Delete("telemetry_sample_age_seconds")
	registry.Delete("telemetry_cards")
	byNode := make(map[string]float64)
	for _, card := range cards {
		registry.Set("telemetry_free_mib", metrics.Labels{"node": card.Node, "card": card.ID}, float64(card.MeasuredFreeMiB))
		registry.Set("telemetry_used_mib", metrics.Labels{"node": card.Node, "card": card.ID}, float64(card.MeasuredUsedMiB))
		stale := 0.0
		if card.Stale {
			stale = 1
		}
		registry.Set("telemetry_stale_cards", metrics.Labels{"node": card.Node, "card": card.ID}, stale)
		age := 0.0
		if card.MeasuredAtMillis > 0 && nowMillis > card.MeasuredAtMillis {
			age = float64(nowMillis-card.MeasuredAtMillis) / 1000
		}
		registry.Set("telemetry_sample_age_seconds", metrics.Labels{"node": card.Node, "card": card.ID}, age)
		byNode[card.Node]++
	}
	for node, count := range byNode {
		registry.Set("telemetry_cards", metrics.Labels{"node": node}, count)
	}
}

// WriteFile writes a snapshot atomically.
func WriteFile(path string, snapshot Snapshot) error {
	if snapshot.SampledAtMillis <= 0 {
		snapshot.SampledAtMillis = time.Now().UnixMilli()
	}
	data, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "telemetry-*.json")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}
