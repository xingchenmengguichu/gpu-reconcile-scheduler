package main

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/leaseagent"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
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
type telemetrySnapshotDeviceReleaseSource struct {
	Path               string
	DeclaredSource     string
	MaxAgeMillis       int64
	BaselineUsedMiB    int64
	BaselineUsedSlices int
	Now                func() int64
}

func (s telemetrySnapshotDeviceReleaseSource) Validate() error {
	if strings.TrimSpace(s.Path) == "" {
		return errors.New("device-release snapshot path is required")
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
	if err := s.Validate(); err != nil {
		return deviceReleaseSnapshot{}, err
	}
	if nowMillis < 0 {
		return deviceReleaseSnapshot{}, errors.New("device-release: nowMillis must be >= 0")
	}
	cards, snapshot, err := telemetry.Load(s.Path, nowMillis, s.MaxAgeMillis)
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
		released := fresh &&
			card.MeasuredUsedMiB <= s.BaselineUsedMiB &&
			(!card.MeasuredSliceKnown || card.MeasuredUsedSlices <= s.BaselineUsedSlices)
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
