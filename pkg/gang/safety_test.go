package gang

import (
	"errors"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/execute"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func TestPlanPlacementsRejectsInconsistentMemorySplit(t *testing.T) {
	base := model.Card{
		ID: "card-0", Node: "node-0", SliceCount: 2,
		MemoryMiB: 4096, DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096,
	}
	cases := []struct {
		name   string
		mutate func(*model.Card)
	}{
		{"measured used negative", func(c *model.Card) { c.MeasuredUsedMiB = -1 }},
		{"measured used exceeds memory", func(c *model.Card) { c.MeasuredUsedMiB = 8192 }},
		{"free plus used exceeds total", func(c *model.Card) { c.MeasuredUsedMiB = 2048; c.MeasuredFreeMiB = 4096 }},
		{"declared free exceeds total", func(c *model.Card) { c.DeclaredFreeMiB = 8192 }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			card := base
			tc.mutate(&card)
			req := Request{
				Pods:  []model.Pod{{ID: "pod-0", Slices: 1, MemoryMiB: 1024}},
				Cards: []model.Card{card},
			}
			if _, err := PlanPlacements(req, reconcile.Gate{}, feasibility.Checker{}); !errors.Is(err, ErrInvalidInventory) {
				t.Fatalf("PlanPlacements err = %v, want ErrInvalidInventory", err)
			}
		})
	}
}

func TestReserveAndHelpersRejectIncompleteExecutor(t *testing.T) {
	pods := []model.Pod{{ID: "pod-0", Slices: 1, MemoryMiB: 1024}}
	placements := []model.Placement{{Node: "node-0", CardID: "card-0"}}
	if _, err := Reserve(nil, placements, pods, 1); err == nil {
		t.Fatal("Reserve accepted a nil executor")
	}
	if _, err := Reserve(&execute.Executor{}, placements, pods, 1); err == nil {
		t.Fatal("Reserve accepted an executor without directory or leases")
	}
	if Activate(nil, []string{"lease-1"}, 1) {
		t.Fatal("Activate accepted a nil executor")
	}
	if Activate(&execute.Executor{}, []string{"lease-1"}, 1) {
		t.Fatal("Activate accepted an executor without leases")
	}
	Unreserve(nil, []string{"lease-1"}, 1)
	Unreserve(&execute.Executor{}, []string{"lease-1"}, 1)
}
