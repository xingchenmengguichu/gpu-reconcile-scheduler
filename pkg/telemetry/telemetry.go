// Package telemetry reads and writes the JSON snapshot produced by the
// nvidia-smi collector and converts it into the directory's card model.
//
// Snapshot cards may optionally carry declared-channel provenance: an
// explicit declared_free_mib and a declared_sampled_at_millis timestamp. Zero
// or omitted declared provenance is the legacy state. ParseSnapshot falls back
// to measured free for legacy cards, keeps their gap structurally zero, and
// never synthesizes a declared timestamp from the measured sample time.
package telemetry

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/strictjson"
)

const maxSnapshotBytes = 16 << 20

// Card is one GPU sample in the snapshot file. DeclaredFreeMiB is optional; a
// nil pointer means the collector did not provide the declared channel, while
// a pointer to zero means the allocator reports zero free memory. The two cases
// must not be merged. Legacy 4-column snapshots omit the field; ParseSnapshot
// falls back to measured free when building model.Card, so gap is structurally
// zero for those snapshots and must not be treated as independent evidence of
// declared/measured agreement.
type Card struct {
	ID         string `json:"id"`
	Node       string `json:"node"`
	UUID       string `json:"uuid,omitempty"`
	PCIAddress string `json:"pci_address,omitempty"`
	Form       string `json:"form,omitempty"`
	SliceCount int    `json:"slice_count"`
	UsedSlices int    `json:"used_slices"`
	// MeasuredUsedSlices and MeasuredSliceKnown optionally carry measured
	// channel slice occupancy. Legacy snapshots omit both; MeasuredSliceKnown
	// false with a zero measured value keeps that unknown legacy state.
	MeasuredUsedSlices int   `json:"measured_used_slices,omitempty"`
	MeasuredSliceKnown bool  `json:"measured_slice_known,omitempty"`
	MemoryMiB          int64 `json:"memory_mib"`
	FreeMiB            int64 `json:"free_mib"`
	UsedMiB            int64 `json:"used_mib"`
	// SensitiveUsedMiB is optional. A collector that knows which processes
	// belong to sensitive pods can report it; the nvidia-smi collector cannot,
	// and a missing value keeps the one-way interference policy. Because the
	// field is a plain int64, a missing value and an explicit zero are
	// indistinguishable after conversion to model.Card.
	SensitiveUsedMiB int64  `json:"sensitive_used_mib,omitempty"`
	DeclaredFreeMiB  *int64 `json:"declared_free_mib,omitempty"`
	// DeclaredSampledAtMillis is optional provenance for the declared channel
	// in Unix milliseconds. Zero or absent means unspecified and is never
	// filled from SampledAtMillis, so legacy snapshots keep no declared
	// timestamp. A negative value is invalid.
	DeclaredSampledAtMillis int64 `json:"declared_sampled_at_millis,omitempty"`
	// DeclaredSource is the explicit provenance of the declared channel:
	// "static-capacity" or "allocator". Empty keeps legacy snapshots compatible.
	// AllocatorID, AllocatorEpoch, and AllocatorSequence carry allocator sample
	// identity when DeclaredSource is "allocator".
	DeclaredSource    string `json:"declared_source,omitempty"`
	AllocatorID       string `json:"allocator_id,omitempty"`
	AllocatorEpoch    int64  `json:"allocator_epoch,omitempty"`
	AllocatorSequence int64  `json:"allocator_sequence,omitempty"`
	SampledAtMillis   int64  `json:"sampled_at_millis,omitempty"`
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
	file, err := os.Open(path)
	if err != nil {
		return nil, snapshot, err
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, maxSnapshotBytes+1))
	if err != nil {
		return nil, snapshot, err
	}
	return ParseSnapshot(data, nowMillis, maxAgeMillis)
}

// LoadDir loads every *.json snapshot in dir in sorted filename order and
// merges their cards. Each file is validated with the same rules as Load, so a
// stale node snapshot marks only its own cards stale. Duplicate card IDs across
// files and identity conflicts are rejected fail-closed. The returned snapshot
// carries the newest file timestamp; callers that need per-card ages use the
// card timestamps.
func LoadDir(dir string, nowMillis, maxAgeMillis int64) ([]model.Card, Snapshot, error) {
	matches, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return nil, Snapshot{}, fmt.Errorf("telemetry: snapshot directory: %w", err)
	}
	if len(matches) == 0 {
		return nil, Snapshot{}, fmt.Errorf("telemetry: snapshot directory %q has no *.json snapshots", dir)
	}
	sort.Strings(matches)
	var merged Snapshot
	cards := make([]model.Card, 0, len(matches))
	sources := make(map[string]string)
	for _, path := range matches {
		loaded, snapshot, err := Load(path, nowMillis, maxAgeMillis)
		if err != nil {
			return nil, Snapshot{}, fmt.Errorf("telemetry: load snapshot %s: %w", path, err)
		}
		for _, card := range loaded {
			if previous, duplicate := sources[card.ID]; duplicate {
				return nil, Snapshot{}, fmt.Errorf("telemetry: duplicate card id %q in %s and %s", card.ID, previous, path)
			}
			sources[card.ID] = path
			cards = append(cards, card)
		}
		if snapshot.SampledAtMillis > merged.SampledAtMillis {
			merged.SampledAtMillis = snapshot.SampledAtMillis
		}
	}
	if err := model.ValidateCardIdentities(cards); err != nil {
		return nil, Snapshot{}, fmt.Errorf("telemetry: %w", err)
	}
	return cards, merged, nil
}

// ParseSnapshot validates snapshot bytes and returns cards ready for the gate,
// using the same size limit and checks as Load.
func ParseSnapshot(data []byte, nowMillis, maxAgeMillis int64) ([]model.Card, Snapshot, error) {
	var snapshot Snapshot
	if len(data) > maxSnapshotBytes {
		return nil, snapshot, fmt.Errorf("telemetry: snapshot exceeds %d bytes", maxSnapshotBytes)
	}
	if err := strictjson.Decode(data, &snapshot); err != nil {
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
		if err := validateSnapshotNode(c.Node); err != nil {
			return nil, snapshot, fmt.Errorf("telemetry: card %q: %w", c.ID, err)
		}
		if err := model.ValidateCardIdentity(model.Card{
			ID: c.ID, Node: c.Node, UUID: c.UUID, PCIAddress: c.PCIAddress,
		}); err != nil {
			return nil, snapshot, fmt.Errorf("telemetry: %w", err)
		}
		if c.MemoryMiB <= 0 || c.FreeMiB < 0 || c.UsedMiB < 0 {
			return nil, snapshot, fmt.Errorf("telemetry: card %q has an invalid memory value", c.ID)
		}
		if c.SliceCount < 0 || c.UsedSlices < 0 || c.UsedSlices > c.SliceCount {
			return nil, snapshot, fmt.Errorf("telemetry: card %q has an invalid slice count", c.ID)
		}
		if c.MeasuredUsedSlices < 0 || c.MeasuredUsedSlices > c.SliceCount {
			return nil, snapshot, fmt.Errorf("telemetry: card %q has an invalid measured slice count", c.ID)
		}
		if !c.MeasuredSliceKnown && c.MeasuredUsedSlices != 0 {
			return nil, snapshot, fmt.Errorf("telemetry: card %q measured used slices %d conflicts with measured_slice_known=false", c.ID, c.MeasuredUsedSlices)
		}
		form := c.Form
		if form == "" {
			form = string(model.FormTimeSlice)
		}
		switch model.Form(form) {
		case model.FormTimeSlice, model.FormVGPU, model.FormWhole:
		default:
			return nil, snapshot, fmt.Errorf("telemetry: card %q has unknown form %q", c.ID, c.Form)
		}
		if err := validateSnapshotDeclaredSource(c); err != nil {
			return nil, snapshot, fmt.Errorf("telemetry: card %q: %w", c.ID, err)
		}
		if err := validateDeclaredConservation(c); err != nil {
			return nil, snapshot, fmt.Errorf("telemetry: card %q: %w", c.ID, err)
		}
		stale := false
		if !model.ValidMemorySplit(c.MemoryMiB, c.FreeMiB, c.UsedMiB) {
			stale = true
		}
		if c.SensitiveUsedMiB < 0 || c.SensitiveUsedMiB > c.UsedMiB || c.SensitiveUsedMiB > c.MemoryMiB {
			stale = true
		}
		// Legacy 4-column snapshots omit declared_free_mib. model.Card has a
		// single int64 declared value, so the fallback copies measured free to
		// keep the card usable; it is not an independent declared observation
		// and makes GapMiB structurally zero for these snapshots. The declared
		// timestamp is not synthesized, so legacy cards retain zero.
		declared := c.FreeMiB
		if c.DeclaredFreeMiB != nil {
			declared = *c.DeclaredFreeMiB
		}
		stamp := c.SampledAtMillis
		if stamp <= 0 {
			stamp = snapshot.SampledAtMillis
		}
		if stamp <= 0 {
			stale = true
		}
		if !stale && nowMillis > 0 && stamp > nowMillis {
			stale = true
		}
		if !stale && maxAgeMillis > 0 && nowMillis-stamp > maxAgeMillis {
			stale = true
		}
		cards = append(cards, model.Card{
			ID:              c.ID,
			Node:            c.Node,
			UUID:            c.UUID,
			PCIAddress:      c.PCIAddress,
			Form:            model.Form(form),
			SliceCount:      c.SliceCount,
			UsedSlices:      c.UsedSlices,
			MemoryMiB:       c.MemoryMiB,
			DeclaredFreeMiB: declared,
			// DeclaredKnown is true only for an explicit declared_free_mib
			// observation. The legacy measured-to-declared fallback keeps it
			// false so strict closed-loop checks can distinguish provenance.
			DeclaredKnown:           c.DeclaredFreeMiB != nil,
			DeclaredSampledAtMillis: c.DeclaredSampledAtMillis,
			DeclaredSource:          c.DeclaredSource,
			AllocatorID:             c.AllocatorID,
			AllocatorEpoch:          c.AllocatorEpoch,
			AllocatorSequence:       c.AllocatorSequence,
			MeasuredUsedSlices:      c.MeasuredUsedSlices,
			MeasuredSliceKnown:      c.MeasuredSliceKnown,
			MeasuredFreeMiB:         c.FreeMiB,
			MeasuredUsedMiB:         c.UsedMiB,
			SensitiveUsedMiB:        c.SensitiveUsedMiB,
			MeasuredAtMillis:        stamp,
			Stale:                   stale,
		})
	}
	if err := model.ValidateCardIdentities(cards); err != nil {
		return nil, snapshot, fmt.Errorf("telemetry: %w", err)
	}
	return cards, snapshot, nil
}

// validateSnapshotNode rejects node labels that cannot key a snapshot card.
// Node labels key card IDs as "<node>/card-<index>", so empty, slash-bearing,
// padded, or control-bearing labels would make IDs ambiguous or unkeyable.
func validateSnapshotNode(node string) error {
	if strings.TrimSpace(node) == "" {
		return fmt.Errorf("node is required")
	}
	if node != strings.TrimSpace(node) {
		return fmt.Errorf("node %q must not have leading or trailing whitespace", node)
	}
	if strings.Contains(node, "/") {
		return fmt.Errorf("node %q must not contain '/'", node)
	}
	for _, r := range node {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("node %q contains control characters", node)
		}
	}
	return nil
}

// Publish replaces the telemetry gauges in the registry. Each family is
// swapped atomically, so a scrape sees a complete snapshot.
func Publish(registry *metrics.Registry, cards []model.Card, nowMillis int64) {
	byNode := make(map[string]float64)
	freeSeries := make([]metrics.Series, 0, len(cards))
	usedSeries := make([]metrics.Series, 0, len(cards))
	staleSeries := make([]metrics.Series, 0, len(cards))
	ageSeries := make([]metrics.Series, 0, len(cards))
	for _, card := range cards {
		labels := metrics.Labels{"node": card.Node, "card": card.ID}
		freeSeries = append(freeSeries, metrics.Series{Labels: labels, Value: float64(card.MeasuredFreeMiB)})
		usedSeries = append(usedSeries, metrics.Series{Labels: labels, Value: float64(card.MeasuredUsedMiB)})
		stale := 0.0
		if card.Stale {
			stale = 1
		}
		staleSeries = append(staleSeries, metrics.Series{Labels: labels, Value: stale})
		age := 0.0
		if card.MeasuredAtMillis > 0 && nowMillis > card.MeasuredAtMillis {
			age = float64(nowMillis-card.MeasuredAtMillis) / 1000
		}
		ageSeries = append(ageSeries, metrics.Series{Labels: labels, Value: age})
		byNode[card.Node]++
	}
	registry.ReplaceGauge("telemetry_free_mib", freeSeries)
	registry.ReplaceGauge("telemetry_used_mib", usedSeries)
	registry.ReplaceGauge("telemetry_stale_cards", staleSeries)
	registry.ReplaceGauge("telemetry_sample_age_seconds", ageSeries)
	nodeSeries := make([]metrics.Series, 0, len(byNode))
	for node, count := range byNode {
		nodeSeries = append(nodeSeries, metrics.Series{Labels: metrics.Labels{"node": node}, Value: count})
	}
	registry.ReplaceGauge("telemetry_cards", nodeSeries)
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
	// Keep the temporary name out of the *.json glob the standard catalog
	// watches. A visible in-progress file would otherwise be parsed as a
	// snapshot and could fail the whole catalog.
	tmp, err := os.CreateTemp(dir, ".telemetry-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(name, path); err != nil {
		return err
	}
	return syncDir(dir)
}
