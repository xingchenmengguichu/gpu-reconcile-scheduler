package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/leaseagent"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/strictjson"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/telemetry"
)

// deviceReleaseSample is one card's independently observed release state from
// a single snapshot load.
type deviceReleaseSample struct {
	CardID           string
	Node             string
	ObservedAtMillis int64
	Released         bool
}

// deviceReleaseSnapshot is the loaded view for one reconcile pass. The snapshot
// file is read once by the probe and every lease is evaluated against this
// immutable view.
type deviceReleaseSnapshot struct {
	samples map[string]deviceReleaseSample
}

func newDeviceReleaseSnapshot() deviceReleaseSnapshot {
	return deviceReleaseSnapshot{samples: make(map[string]deviceReleaseSample)}
}

func (s *deviceReleaseSnapshot) add(sample deviceReleaseSample) {
	if s == nil || sample.CardID == "" {
		return
	}
	if s.samples == nil {
		s.samples = make(map[string]deviceReleaseSample)
	}
	s.samples[sample.CardID] = sample
}

func (s deviceReleaseSnapshot) sampleFor(cardID, node string) (deviceReleaseSample, error) {
	cardID = strings.TrimSpace(cardID)
	if cardID == "" {
		return deviceReleaseSample{}, errors.New("device-release: lease has no card identity")
	}
	sample, ok := s.samples[cardID]
	if !ok {
		return deviceReleaseSample{}, fmt.Errorf("device-release snapshot: card %q not found", cardID)
	}
	if node != "" && sample.Node != node {
		return deviceReleaseSample{}, fmt.Errorf(
			"device-release snapshot: card %q belongs to node %q, lease expects %q",
			cardID, sample.Node, node,
		)
	}
	return sample, nil
}

const maxDeviceReleaseBaselineBytes = 1 << 20

type deviceReleaseBaselineDocument struct {
	Cards map[string]deviceReleaseBaselineDocumentEntry `json:"cards"`
}

type deviceReleaseBaselineDocumentEntry struct {
	UsedMiB    *int64 `json:"used_mib"`
	UsedSlices *int   `json:"used_slices"`
	UUID       string `json:"uuid,omitempty"`
	PCIAddress string `json:"pci_address,omitempty"`
}

type deviceReleaseBaselineEntry struct {
	UsedMiB    int64
	UsedSlices int
	UUID       string
	PCIAddress string
}

// loadDeviceReleaseBaselineFile parses the strict per-card baseline document.
// Unknown fields, duplicate keys, duplicate card identities, missing required
// thresholds, invalid identity values, negative thresholds, and empty files
// all fail closed.
func loadDeviceReleaseBaselineFile(path string) (map[string]deviceReleaseBaselineEntry, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("device-release baseline file: %w", err)
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, maxDeviceReleaseBaselineBytes+1))
	if err != nil {
		return nil, fmt.Errorf("device-release baseline file: %w", err)
	}
	if len(data) > maxDeviceReleaseBaselineBytes {
		return nil, fmt.Errorf("device-release baseline file exceeds %d bytes", maxDeviceReleaseBaselineBytes)
	}
	if strings.TrimSpace(string(data)) == "" {
		return nil, errors.New("device-release baseline file is empty")
	}
	var document deviceReleaseBaselineDocument
	if err := strictjson.Decode(data, &document); err != nil {
		return nil, fmt.Errorf("device-release baseline file: %w", err)
	}
	if len(document.Cards) == 0 {
		return nil, errors.New("device-release baseline file: cards must contain at least one card entry")
	}
	cardIDs := make([]string, 0, len(document.Cards))
	for cardID := range document.Cards {
		cardIDs = append(cardIDs, cardID)
	}
	sort.Strings(cardIDs)
	entries := make(map[string]deviceReleaseBaselineEntry, len(cardIDs))
	seenUUID := make(map[string]string, len(cardIDs))
	seenPCI := make(map[string]string, len(cardIDs))
	for _, cardID := range cardIDs {
		if err := validateBaselineCardID(cardID); err != nil {
			return nil, fmt.Errorf("device-release baseline file: %w", err)
		}
		raw := document.Cards[cardID]
		if raw.UsedMiB == nil {
			return nil, fmt.Errorf("device-release baseline file: card %q: used_mib is required", cardID)
		}
		if raw.UsedSlices == nil {
			return nil, fmt.Errorf("device-release baseline file: card %q: used_slices is required", cardID)
		}
		if *raw.UsedMiB < 0 || *raw.UsedSlices < 0 {
			return nil, fmt.Errorf("device-release baseline file: card %q: baseline thresholds must be >= 0", cardID)
		}
		if err := model.ValidateCardIdentity(model.Card{ID: cardID, UUID: raw.UUID, PCIAddress: raw.PCIAddress}); err != nil {
			return nil, fmt.Errorf("device-release baseline file: %w", err)
		}
		if raw.UUID != "" {
			if previous, duplicate := seenUUID[raw.UUID]; duplicate {
				return nil, fmt.Errorf("device-release baseline file: duplicate card uuid %q for %q and %q", raw.UUID, previous, cardID)
			}
			seenUUID[raw.UUID] = cardID
		}
		if raw.PCIAddress != "" {
			if previous, duplicate := seenPCI[raw.PCIAddress]; duplicate {
				return nil, fmt.Errorf("device-release baseline file: duplicate card pci address %q for %q and %q", raw.PCIAddress, previous, cardID)
			}
			seenPCI[raw.PCIAddress] = cardID
		}
		entries[cardID] = deviceReleaseBaselineEntry{
			UsedMiB: *raw.UsedMiB, UsedSlices: *raw.UsedSlices,
			UUID: raw.UUID, PCIAddress: raw.PCIAddress,
		}
	}
	return entries, nil
}

func validateBaselineCardID(cardID string) error {
	if cardID == "" {
		return errors.New("card id is required")
	}
	if cardID != strings.TrimSpace(cardID) {
		return fmt.Errorf("card id %q must not have leading or trailing whitespace", cardID)
	}
	for _, r := range cardID {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("card id %q contains control characters", cardID)
		}
	}
	return nil
}

// deviceReleaseProbe loads one independent device-release snapshot for a
// reconcile pass. Observers must not infer release from Pod lifecycle state.
// The shipped telemetry source is card-baseline scoped: it proves only that the
// whole card's measured occupancy is at or below a configured baseline. It
// cannot attribute release to one lease when multiple leases share the card or
// when background occupancy is below that baseline. The observer therefore
// requires a single live lease per card (enforced by admission's
// max-live-leases-per-card in the active loop), the bound Pod UID confirmed
// gone, and a fresh sample ordered after that confirmation before submitting
// evidence. Per-allocation hardware release requires a separate device or
// allocator probe represented by this interface.
type deviceReleaseProbe interface {
	Load(nowMillis int64) (deviceReleaseSnapshot, error)
}

// telemetrySnapshotDeviceReleaseSource is the minimal production-configurable
// device-release source. It reads fresh telemetry snapshots and confirms
// release only when the lease card's measured occupancy is at or below the
// configured baseline. It never infers release from Pod lifecycle state. Every
// snapshot card must carry an explicit valid declared_source matching the
// configured DeclaredSource; legacy snapshots without provenance or snapshots
// from another declared source are rejected. The baseline is card-wide, so
// callers must also enforce single-card occupancy and ordered Pod-UID absence;
// this source cannot prove per-lease release.
//
// When BaselineFile is set, each snapshot card must have an explicit entry in
// that strict JSON file. A card without an entry, or whose configured uuid or
// pci address does not match the snapshot card identity, is never marked
// released. This mode never falls back to the global BaselineUsedMiB or
// BaselineUsedSlices values, including their zero defaults. The global values
// apply only when BaselineFile is empty, preserving single-card compatibility.
type telemetrySnapshotDeviceReleaseSource struct {
	Path string
	// Dir loads one snapshot per node from every *.json file in the directory
	// and merges their cards. Path and Dir are mutually exclusive.
	Dir                string
	DeclaredSource     string
	MaxAgeMillis       int64
	BaselineFile       string
	BaselineUsedMiB    int64
	BaselineUsedSlices int
	Now                func() int64
}

// Validate rejects an unreadable or malformed per-card baseline file at
// startup. A baseline file is optional; without it the global threshold flags
// keep their existing behavior.
func (s telemetrySnapshotDeviceReleaseSource) Validate() error {
	if err := s.validateConfig(); err != nil {
		return err
	}
	if s.BaselineFile != "" {
		if _, err := loadDeviceReleaseBaselineFile(s.BaselineFile); err != nil {
			return err
		}
	}
	return nil
}

func (s telemetrySnapshotDeviceReleaseSource) validateConfig() error {
	if strings.TrimSpace(s.Path) == "" && strings.TrimSpace(s.Dir) == "" {
		return errors.New("device-release snapshot path is required")
	}
	if strings.TrimSpace(s.Path) != "" && strings.TrimSpace(s.Dir) != "" {
		return errors.New("device-release snapshot path and directory are mutually exclusive")
	}
	if strings.TrimSpace(s.DeclaredSource) == "" {
		return errors.New("device-release declared source is required")
	}
	if !model.KnownDeclaredSource(s.DeclaredSource) {
		return fmt.Errorf("device-release declared source %q must be static-capacity or allocator", s.DeclaredSource)
	}
	if s.MaxAgeMillis <= 0 {
		return errors.New("device-release snapshot max age must be > 0")
	}
	if s.BaselineUsedMiB < 0 || s.BaselineUsedSlices < 0 {
		return errors.New("device-release baseline values must be >= 0")
	}
	return nil
}

// Load reads the snapshot once and returns the per-card release observations
// for this pass. Missing, stale, future, mismatched, or above-baseline samples
// are marked not released rather than synthesized. A card with a missing,
// unknown, or mismatched declared_source returns an error so legacy provenance
// snapshots are rejected rather than treated as release evidence.
func (s telemetrySnapshotDeviceReleaseSource) Load(nowMillis int64) (deviceReleaseSnapshot, error) {
	if err := s.validateConfig(); err != nil {
		return deviceReleaseSnapshot{}, err
	}
	if nowMillis < 0 {
		return deviceReleaseSnapshot{}, errors.New("device-release: nowMillis must be >= 0")
	}
	var baselines map[string]deviceReleaseBaselineEntry
	if s.BaselineFile != "" {
		var err error
		baselines, err = loadDeviceReleaseBaselineFile(s.BaselineFile)
		if err != nil {
			return deviceReleaseSnapshot{}, err
		}
	}
	var (
		cards    []model.Card
		snapshot telemetry.Snapshot
		err      error
	)
	if strings.TrimSpace(s.Dir) != "" {
		cards, snapshot, err = telemetry.LoadDir(s.Dir, nowMillis, s.MaxAgeMillis)
	} else {
		cards, snapshot, err = telemetry.Load(s.Path, nowMillis, s.MaxAgeMillis)
	}
	if err != nil {
		return deviceReleaseSnapshot{}, fmt.Errorf("device-release snapshot: %w", err)
	}
	view := newDeviceReleaseSnapshot()
	for _, card := range cards {
		switch {
		case strings.TrimSpace(card.DeclaredSource) == "":
			return deviceReleaseSnapshot{}, fmt.Errorf("device-release snapshot: card %q has no declared_source (want %q)", card.ID, s.DeclaredSource)
		case !model.KnownDeclaredSource(card.DeclaredSource):
			return deviceReleaseSnapshot{}, fmt.Errorf("device-release snapshot: card %q has unknown declared_source %q (want %q)", card.ID, card.DeclaredSource, s.DeclaredSource)
		case card.DeclaredSource != s.DeclaredSource:
			return deviceReleaseSnapshot{}, fmt.Errorf("device-release snapshot: card %q declared_source %q does not match expected %q", card.ID, card.DeclaredSource, s.DeclaredSource)
		}
		observedAtMillis := card.MeasuredAtMillis
		if observedAtMillis <= 0 {
			observedAtMillis = snapshot.SampledAtMillis
		}
		fresh := !card.Stale && observedAtMillis > 0 &&
			observedAtMillis <= nowMillis && nowMillis-observedAtMillis <= s.MaxAgeMillis
		baselineUsedMiB := s.BaselineUsedMiB
		baselineUsedSlices := s.BaselineUsedSlices
		baselineOK := true
		if s.BaselineFile != "" {
			entry, ok := baselines[card.ID]
			switch {
			case !ok:
				baselineOK = false
			case entry.UUID != "" && card.UUID != entry.UUID:
				baselineOK = false
			case entry.PCIAddress != "" && card.PCIAddress != entry.PCIAddress:
				baselineOK = false
			default:
				baselineUsedMiB = entry.UsedMiB
				baselineUsedSlices = entry.UsedSlices
			}
		}
		released := baselineOK && fresh &&
			card.MeasuredUsedMiB <= baselineUsedMiB &&
			(!card.MeasuredSliceKnown || card.MeasuredUsedSlices <= baselineUsedSlices)
		view.add(deviceReleaseSample{
			CardID:           card.ID,
			Node:             card.Node,
			ObservedAtMillis: observedAtMillis,
			Released:         released,
		})
	}
	return view, nil
}

// ObserveDeviceRelease checks the fresh snapshot for the lease's card and
// node. It remains available for the single-lease source contract; the
// observer itself calls Load once per reconcile pass.
func (s telemetrySnapshotDeviceReleaseSource) ObserveDeviceRelease(record model.Lease) (leaseagent.DeviceReleaseObservation, error) {
	nowMillis := time.Now().UnixMilli()
	if s.Now != nil {
		nowMillis = s.Now()
	}
	view, err := s.Load(nowMillis)
	if err != nil {
		return leaseagent.DeviceReleaseObservation{}, err
	}
	sample, err := view.sampleFor(record.Placement.CardID, record.Placement.Node)
	if err != nil {
		return leaseagent.DeviceReleaseObservation{}, err
	}
	if !sample.Released {
		return leaseagent.DeviceReleaseObservation{}, nil
	}
	return leaseagent.DeviceReleaseObservation{
		Released:         true,
		ObservedAtMillis: sample.ObservedAtMillis,
	}, nil
}
