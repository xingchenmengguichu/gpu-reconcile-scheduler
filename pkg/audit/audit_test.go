package audit

import (
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func baseSnapshot() Snapshot {
	return Snapshot{
		Cards: []model.Card{{
			ID: "card-0", Node: "node-0", SliceCount: 4, UsedSlices: 1,
			MemoryMiB: 8192, DeclaredFreeMiB: 7168, MeasuredFreeMiB: 7168,
		}},
		Leases: []model.Lease{{
			ID: "lease-1", PodID: "pod-0", State: model.LeaseActive,
			Placement:   model.Placement{Node: "node-0", CardID: "card-0"},
			StartMillis: 1, MemoryMiB: 1024, Slices: 1,
		}},
		BaseDeclared: map[string]int64{"card-0": 8192},
	}
}

func requireViolation(t *testing.T, violations []string, fragment string) {
	t.Helper()
	for _, violation := range violations {
		if strings.Contains(violation, fragment) {
			return
		}
	}
	t.Fatalf("violations %v do not contain %q", violations, fragment)
}

func TestCheckCleanSnapshot(t *testing.T) {
	if violations := Check(baseSnapshot()); len(violations) != 0 {
		t.Fatalf("clean snapshot violations: %v", violations)
	}
}

func TestCheckDeclaredConservation(t *testing.T) {
	snapshot := baseSnapshot()
	snapshot.Cards[0].DeclaredFreeMiB = 8000
	requireViolation(t, Check(snapshot), "declared free")
}

func TestCheckSliceConservation(t *testing.T) {
	snapshot := baseSnapshot()
	snapshot.Cards[0].UsedSlices = 2
	requireViolation(t, Check(snapshot), "used slices")
}

func TestCheckTerminalLease(t *testing.T) {
	snapshot := baseSnapshot()
	snapshot.Leases = append(snapshot.Leases, model.Lease{
		ID: "lease-terminal", PodID: "pod-1", State: model.LeaseReleased,
		Placement: model.Placement{CardID: "card-0"}, StartMillis: 10, EndMillis: 5,
	})
	requireViolation(t, Check(snapshot), "ends before it starts")
}

func TestCheckDuplicateAndUnknownLease(t *testing.T) {
	snapshot := baseSnapshot()
	snapshot.Leases = append(snapshot.Leases,
		model.Lease{ID: "lease-1", PodID: "pod-1", State: model.LeasePending, Placement: model.Placement{CardID: "missing"}},
		model.Lease{ID: "lease-unknown", PodID: "pod-2", State: "bogus", Placement: model.Placement{CardID: "card-0"}},
	)
	violations := Check(snapshot)
	requireViolation(t, violations, "duplicate lease")
	requireViolation(t, violations, "unknown card")
	requireViolation(t, violations, "unknown state")
}
