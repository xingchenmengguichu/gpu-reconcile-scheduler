package gang

import (
	"errors"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func TestPlanPlacementsRejectsMalformedCardInventory(t *testing.T) {
	base := model.Card{
		ID: "card-0", Node: "node-0", SliceCount: 2,
		MemoryMiB: 4096, DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096,
	}
	cases := []struct {
		name   string
		mutate func(*model.Card)
	}{
		{"negative slice count", func(c *model.Card) { c.SliceCount = -1 }},
		{"negative used slices", func(c *model.Card) { c.UsedSlices = -1 }},
		{"used exceeds slice count", func(c *model.Card) { c.UsedSlices = 3 }},
		{"negative memory", func(c *model.Card) { c.MemoryMiB = -1 }},
		{"negative declared free", func(c *model.Card) { c.DeclaredFreeMiB = -1 }},
		{"negative measured free", func(c *model.Card) { c.MeasuredFreeMiB = -1 }},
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

func TestReserveRejectsPlacementNodeMismatch(t *testing.T) {
	exec := newExecutor(testCards())
	placements := []model.Placement{{Node: "node-other", CardID: "card-0"}}
	pods := []model.Pod{{ID: "pod-0", Slices: 1, MemoryMiB: 1024}}
	if _, err := Reserve(exec, placements, pods, 10); err == nil {
		t.Fatal("Reserve accepted a placement whose node differs from the card node")
	}
	card, _ := exec.Directory.Card("card-0")
	if card.UsedSlices != 0 || card.DeclaredFreeMiB != 8192 || card.MeasuredFreeMiB != 8192 {
		t.Fatalf("failed reserve mutated card: %+v", card)
	}
	for _, lease := range exec.Leases.List() {
		if lease.State == model.LeasePending || lease.State == model.LeaseActive {
			t.Fatalf("failed reserve left live lease: %+v", lease)
		}
	}
}
