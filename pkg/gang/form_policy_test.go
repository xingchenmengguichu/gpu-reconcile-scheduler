package gang

import (
	"errors"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func formPolicyCards() []model.Card {
	return []model.Card{
		{
			ID: "card-0", Node: "node-0", Form: model.FormWhole, SliceCount: 4,
			MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192,
		},
		{
			ID: "card-1", Node: "node-0", Form: model.FormVGPU, SliceCount: 2,
			MemoryMiB: 4096, DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096,
		},
		{
			ID: "card-2", Node: "node-0", Form: model.FormTimeSlice, SliceCount: 4,
			MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192,
		},
	}
}

func TestPlanPlacementsStrictFormPolicy(t *testing.T) {
	cards := formPolicyCards()
	strict := feasibility.Checker{FormPolicy: feasibility.FormPolicyStrict}

	// Slice-partial requests on whole/vgpu cards are rejected; timeslice sharing
	// stays. A full-slice request with partial memory is accepted by the strict
	// form policy because the gate enforces measured free minus margin.
	_, err := PlanPlacements(Request{
		Pods:  []model.Pod{{ID: "partial", Slices: 1, MemoryMiB: 1024}},
		Cards: cards[:1],
	}, reconcile.Gate{}, strict)
	var unschedulable *UnschedulableError
	if !errors.As(err, &unschedulable) || unschedulable.Reason != feasibility.ReasonFormPolicy {
		t.Fatalf("partial whole request err = %v, want form_policy unschedulable", err)
	}
	partialMemory := model.Pod{ID: "whole-partial-memory", Slices: 4, MemoryMiB: 4096}
	placements, err := PlanPlacements(Request{
		Pods:  []model.Pod{partialMemory},
		Cards: cards[:1],
	}, reconcile.Gate{}, strict)
	if err != nil {
		t.Fatalf("full-slice partial-memory whole request rejected: %v", err)
	}
	if len(placements) != 1 || placements[0].CardID != "card-0" {
		t.Fatalf("full-slice partial-memory placements = %+v, want card-0", placements)
	}

	placements, err = PlanPlacements(Request{
		Pods: []model.Pod{
			{ID: "ts-1", Slices: 2, MemoryMiB: 4096},
			{ID: "ts-2", Slices: 2, MemoryMiB: 4096},
		},
		Cards: cards[2:],
	}, reconcile.Gate{}, strict)
	if err != nil {
		t.Fatalf("timeslice sharing rejected: %v", err)
	}
	if len(placements) != 2 || placements[0].CardID != "card-2" || placements[1].CardID != "card-2" {
		t.Fatalf("timeslice placements = %+v", placements)
	}

	// Two vgpu pods cannot share one full card even though the legacy plan sees
	// enough aggregate capacity for a second partial request.
	_, err = PlanPlacements(Request{
		Pods: []model.Pod{
			{ID: "vgpu-full", Slices: 2, MemoryMiB: 4096},
			{ID: "vgpu-second", Slices: 1, MemoryMiB: 1024},
		},
		Cards: cards[1:2],
	}, reconcile.Gate{}, strict)
	if !errors.As(err, &unschedulable) || unschedulable.Reason != feasibility.ReasonFormPolicy {
		t.Fatalf("second vgpu request err = %v, want form_policy unschedulable", err)
	}

	// Legacy zero/legacy checker keeps accepting partial whole-card requests.
	if _, err := PlanPlacements(Request{
		Pods:  []model.Pod{{ID: "legacy-partial", Slices: 1, MemoryMiB: 1024}},
		Cards: cards[:1],
	}, reconcile.Gate{}, feasibility.Checker{}); err != nil {
		t.Fatalf("legacy partial whole request rejected: %v", err)
	}
	if _, err := PlanPlacements(Request{
		Pods:  []model.Pod{{ID: "legacy-partial", Slices: 1, MemoryMiB: 1024}},
		Cards: cards[:1],
	}, reconcile.Gate{}, feasibility.Checker{FormPolicy: feasibility.FormPolicyLegacy}); err != nil {
		t.Fatalf("explicit legacy partial whole request rejected: %v", err)
	}
}

func TestReserveWithFormPolicyRollback(t *testing.T) {
	cards := formPolicyCards()
	exec := newExecutor(cards)
	pods := []model.Pod{
		{ID: "pod-full", Slices: 4, MemoryMiB: 8192},
		{ID: "pod-partial", Slices: 1, MemoryMiB: 1024},
	}
	placements := []model.Placement{
		{Node: "node-0", CardID: "card-0"},
		{Node: "node-0", CardID: "card-1"},
	}
	_, err := ReserveWithFormPolicy(exec, placements, pods, feasibility.FormPolicyStrict, 10)
	if err == nil {
		t.Fatal("expected strict form policy reserve error")
	}
	if !strings.Contains(err.Error(), feasibility.ReasonFormPolicy) {
		t.Fatalf("reserve error = %v, want form_policy", err)
	}
	card, ok := exec.Directory.Card("card-0")
	if !ok {
		t.Fatal("card-0 missing after rollback")
	}
	if card.UsedSlices != 0 || card.DeclaredFreeMiB != 8192 || card.MeasuredFreeMiB != 8192 {
		t.Fatalf("rollback did not restore card-0 capacity: %+v", card)
	}
	for _, lease := range exec.Leases.List() {
		if lease.State == model.LeasePending || lease.State == model.LeaseActive {
			t.Fatalf("rollback left a live lease: %+v", lease)
		}
	}

	// Full-card vGPU leases on separate cards succeed under strict policy.
	exec = newExecutor(cards)
	pods = []model.Pod{
		{ID: "whole", Slices: 4, MemoryMiB: 8192},
		{ID: "vgpu", Slices: 2, MemoryMiB: 4096},
	}
	placements = []model.Placement{
		{Node: "node-0", CardID: "card-0"},
		{Node: "node-0", CardID: "card-1"},
	}
	plan, err := ReserveWithFormPolicy(exec, placements, pods, feasibility.FormPolicyStrict, 10)
	if err != nil {
		t.Fatalf("strict full-card reserve: %v", err)
	}
	if len(plan.LeaseIDs) != 2 {
		t.Fatalf("lease ids = %v, want 2", plan.LeaseIDs)
	}
}

func TestReserveWithFormPolicyValidatesPolicy(t *testing.T) {
	exec := newExecutor(formPolicyCards())
	_, err := ReserveWithFormPolicy(exec, nil, nil, feasibility.FormPolicy("bogus"), 10)
	if err == nil {
		t.Fatal("invalid form policy accepted")
	}
}
