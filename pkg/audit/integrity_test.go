package audit

import (
	"math"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestCheckRejectsMalformedCardAndBase(t *testing.T) {
	t.Run("non-positive memory", func(t *testing.T) {
		snapshot := baseSnapshot()
		snapshot.Cards[0].MemoryMiB = 0
		snapshot.BaseDeclared = nil
		requireViolation(t, Check(snapshot), "non-positive memory")
	})
	t.Run("declared free out of range", func(t *testing.T) {
		snapshot := baseSnapshot()
		snapshot.Cards[0].DeclaredFreeMiB = -1
		snapshot.BaseDeclared = nil
		requireViolation(t, Check(snapshot), "declared free")
	})
	t.Run("measured split", func(t *testing.T) {
		snapshot := baseSnapshot()
		snapshot.Cards[0].MeasuredFreeMiB = 5000
		snapshot.Cards[0].MeasuredUsedMiB = 5000
		snapshot.BaseDeclared = nil
		requireViolation(t, Check(snapshot), "inconsistent")
	})
	t.Run("negative sensitive", func(t *testing.T) {
		snapshot := baseSnapshot()
		snapshot.Cards[0].SensitiveUsedMiB = -1
		requireViolation(t, Check(snapshot), "sensitive used")
	})
	t.Run("base range", func(t *testing.T) {
		snapshot := baseSnapshot()
		snapshot.BaseDeclared["card-0"] = 9000
		requireViolation(t, Check(snapshot), "base declared free")
	})
	t.Run("unknown base card", func(t *testing.T) {
		snapshot := baseSnapshot()
		snapshot.BaseDeclared["missing"] = 1024
		requireViolation(t, Check(snapshot), "unknown card")
	})
}

func TestCheckDetectsLeaseOverflowAndNodeMismatch(t *testing.T) {
	t.Run("memory overflow", func(t *testing.T) {
		snapshot := baseSnapshot()
		snapshot.BaseDeclared = nil
		snapshot.Leases = []model.Lease{
			{ID: "lease-1", PodID: "pod-1", State: model.LeaseActive, Placement: model.Placement{Node: "node-0", CardID: "card-0"}, MemoryMiB: math.MaxInt64, Slices: 0},
			{ID: "lease-2", PodID: "pod-2", State: model.LeaseActive, Placement: model.Placement{Node: "node-0", CardID: "card-0"}, MemoryMiB: 1, Slices: 1},
		}
		snapshot.Cards[0].UsedSlices = 1
		requireViolation(t, Check(snapshot), "overflows int64")
	})
	t.Run("slice overflow", func(t *testing.T) {
		maxInt := int(^uint(0) >> 1)
		snapshot := baseSnapshot()
		snapshot.Leases = []model.Lease{
			{ID: "lease-1", PodID: "pod-1", State: model.LeaseActive, Placement: model.Placement{Node: "node-0", CardID: "card-0"}, MemoryMiB: 1, Slices: maxInt},
			{ID: "lease-2", PodID: "pod-2", State: model.LeaseActive, Placement: model.Placement{Node: "node-0", CardID: "card-0"}, MemoryMiB: 1, Slices: 1},
		}
		snapshot.Cards[0].SliceCount = maxInt
		snapshot.Cards[0].UsedSlices = 1
		requireViolation(t, Check(snapshot), "overflow int")
	})
	t.Run("node mismatch", func(t *testing.T) {
		snapshot := baseSnapshot()
		snapshot.Leases[0].Placement.Node = "node-other"
		violations := Check(snapshot)
		requireViolation(t, violations, "does not match card")
	})
	t.Run("negative lease does not mask live sum", func(t *testing.T) {
		snapshot := baseSnapshot()
		snapshot.Leases = append(snapshot.Leases, model.Lease{
			ID: "lease-negative", PodID: "pod-2", State: model.LeaseActive,
			Placement: model.Placement{Node: "node-0", CardID: "card-0"}, MemoryMiB: -1024, Slices: 0,
		})
		violations := Check(snapshot)
		requireViolation(t, violations, "negative resource")
		for _, violation := range violations {
			if strings.Contains(violation, "declared free") {
				t.Fatalf("negative lease shifted the declared-free comparison: %v", violations)
			}
		}
	})
}
