package gang

import (
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/directory"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/execute"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestReserveRejectsDuplicateOrEmptyPodIDs(t *testing.T) {
	exec := newExecutor(testCards())
	placement := []model.Placement{{Node: "node-0", CardID: "card-0"}, {Node: "node-0", CardID: "card-0"}}
	for name, pods := range map[string][]model.Pod{
		"duplicate": {{ID: "pod-0", Slices: 1, MemoryMiB: 1024}, {ID: "pod-0", Slices: 1, MemoryMiB: 1024}},
		"empty":     {{ID: "", Slices: 1, MemoryMiB: 1024}, {ID: "pod-1", Slices: 1, MemoryMiB: 1024}},
	} {
		if _, err := Reserve(exec, placement, pods, 1); err == nil || !strings.Contains(err.Error(), "pod") {
			t.Fatalf("%s: Reserve err = %v, want pod id validation error", name, err)
		}
	}
	if len(exec.Leases.List()) != 0 {
		t.Fatalf("invalid group left leases: %+v", exec.Leases.List())
	}
	card, _ := exec.Directory.Card("card-0")
	if card.UsedSlices != 0 || card.DeclaredFreeMiB != 8192 {
		t.Fatalf("invalid group consumed capacity: %+v", card)
	}
}

func TestReserveWorksWithoutRecorder(t *testing.T) {
	exec := &execute.Executor{
		Directory: directory.New(testCards()),
		Leases:    lease.New(),
	}
	plan, err := Reserve(exec,
		[]model.Placement{{Node: "node-0", CardID: "card-0"}},
		[]model.Pod{{ID: "pod-0", Slices: 1, MemoryMiB: 1024}},
		1,
	)
	if err != nil || len(plan.LeaseIDs) != 1 {
		t.Fatalf("Reserve without recorder = %+v, err=%v", plan, err)
	}
	if !UnreserveIfPending(exec, plan.LeaseIDs, 2) {
		t.Fatal("cleanup failed")
	}
}

func UnreserveIfPending(exec *execute.Executor, ids []string, now int64) bool {
	Unreserve(exec, ids, now)
	for _, id := range ids {
		if l, ok := exec.Leases.Get(id); ok && l.State == model.LeasePending {
			return false
		}
	}
	return true
}
