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

// telemetrySnapshotDeviceReleaseSource is the minimal production-configurable
// device-release source. It reads fresh telemetry snapshots and confirms
// release only when the lease card's measured occupancy is at or below the
// configured baseline. It never infers release from Pod lifecycle state.
type telemetrySnapshotDeviceReleaseSource struct {
	Path               string
	MaxAgeMillis       int64
	BaselineUsedMiB    int64
	BaselineUsedSlices int
	Now                func() int64
}

func (s telemetrySnapshotDeviceReleaseSource) Validate() error {
	if strings.TrimSpace(s.Path) == "" {
		return errors.New("device-release snapshot path is required")
	}
	if s.MaxAgeMillis <= 0 {
		return errors.New("device-release snapshot max age must be > 0")
	}
	if s.BaselineUsedMiB < 0 || s.BaselineUsedSlices < 0 {
		return errors.New("device-release baseline values must be >= 0")
	}
	return nil
}

// ObserveDeviceRelease checks the fresh snapshot for the lease's card and
// node. Missing, stale, mismatched, or above-baseline samples are reported as
// not released rather than synthesized.
func (s telemetrySnapshotDeviceReleaseSource) ObserveDeviceRelease(record model.Lease) (leaseagent.DeviceReleaseObservation, error) {
	if err := s.Validate(); err != nil {
		return leaseagent.DeviceReleaseObservation{}, err
	}
	nowMillis := time.Now().UnixMilli()
	if s.Now != nil {
		nowMillis = s.Now()
	}
	cards, snapshot, err := telemetry.Load(s.Path, nowMillis, s.MaxAgeMillis)
	if err != nil {
		return leaseagent.DeviceReleaseObservation{}, fmt.Errorf("device-release snapshot: %w", err)
	}
	cardID := strings.TrimSpace(record.Placement.CardID)
	if cardID == "" {
		return leaseagent.DeviceReleaseObservation{}, errors.New("device-release: lease has no card identity")
	}
	var matched *model.Card
	for index := range cards {
		card := &cards[index]
		if card.ID != cardID {
			continue
		}
		if record.Placement.Node != "" && card.Node != record.Placement.Node {
			return leaseagent.DeviceReleaseObservation{}, fmt.Errorf(
				"device-release snapshot: card %q belongs to node %q, lease expects %q",
				cardID, card.Node, record.Placement.Node,
			)
		}
		matched = card
		break
	}
	if matched == nil {
		return leaseagent.DeviceReleaseObservation{}, fmt.Errorf("device-release snapshot: card %q not found", cardID)
	}
	if matched.Stale {
		return leaseagent.DeviceReleaseObservation{}, nil
	}
	observedAtMillis := matched.MeasuredAtMillis
	if observedAtMillis <= 0 {
		observedAtMillis = snapshot.SampledAtMillis
	}
	if observedAtMillis <= 0 {
		return leaseagent.DeviceReleaseObservation{}, nil
	}
	if matched.MeasuredUsedMiB > s.BaselineUsedMiB {
		return leaseagent.DeviceReleaseObservation{}, nil
	}
	if matched.MeasuredSliceKnown && matched.MeasuredUsedSlices > s.BaselineUsedSlices {
		return leaseagent.DeviceReleaseObservation{}, nil
	}
	return leaseagent.DeviceReleaseObservation{
		Released:         true,
		ObservedAtMillis: observedAtMillis,
	}, nil
}
