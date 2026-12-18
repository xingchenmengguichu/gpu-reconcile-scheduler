package plugin

import (
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/directory"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/execute"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
)

func newFormPolicyPlugin(cards []model.Card, policy feasibility.FormPolicy) *Plugin {
	dir := directory.New(cards)
	return &Plugin{
		Directory: dir,
		Executor: &execute.Executor{
			Directory: dir,
			Leases:    lease.New(),
		},
		Gate:    reconcile.Gate{Disabled: true},
		Checker: feasibility.Checker{FormPolicy: policy},
		Scorer: scoring.Scorer{
			Weights:    scoring.Weights{Interference: 1, Gap: 1, Packing: 0.5},
			FormPolicy: policy,
		},
	}
}

func formPolicyPluginCard(id string, form model.Form, slices int, memory int64) model.Card {
	return model.Card{
		ID: id, Node: "node-a", Form: form, SliceCount: slices, UsedSlices: 0,
		MemoryMiB: memory, DeclaredFreeMiB: memory, MeasuredFreeMiB: memory,
		MeasuredAtMillis: 1000,
	}
}

func TestPluginStrictFilter(t *testing.T) {
	whole := formPolicyPluginCard("whole", model.FormWhole, 4, 8192)
	timeslice := formPolicyPluginCard("ts", model.FormTimeSlice, 4, 8192)
	empty := formPolicyPluginCard("empty", "", 4, 8192)
	plugin := newFormPolicyPlugin([]model.Card{whole, timeslice, empty}, feasibility.FormPolicyStrict)

	partial := model.Pod{ID: "partial", Slices: 1, MemoryMiB: 1024}
	ids, reason := plugin.Filter(partial, []model.Card{whole}, 1000)
	if len(ids) != 0 || reason != feasibility.ReasonFormPolicy {
		t.Fatalf("partial whole filter = %v/%q, want form_policy rejection", ids, reason)
	}
	ids, reason = plugin.Filter(partial, []model.Card{timeslice}, 1000)
	if len(ids) != 1 || ids[0] != "ts" || reason != "" {
		t.Fatalf("timeslice filter = %v/%q, want ts", ids, reason)
	}
	ids, reason = plugin.Filter(partial, []model.Card{empty}, 1000)
	if len(ids) != 0 || reason != feasibility.ReasonFormPolicy {
		t.Fatalf("empty form filter = %v/%q, want form_policy rejection", ids, reason)
	}
	full := model.Pod{ID: "full", Slices: 4, MemoryMiB: 8192}
	ids, reason = plugin.Filter(full, []model.Card{whole}, 1000)
	if len(ids) != 1 || ids[0] != "whole" || reason != "" {
		t.Fatalf("full whole filter = %v/%q, want whole", ids, reason)
	}
	partialMemory := model.Pod{ID: "partial-memory", Slices: 4, MemoryMiB: 4096}
	ids, reason = plugin.Filter(partialMemory, []model.Card{whole}, 1000)
	if len(ids) != 1 || ids[0] != "whole" || reason != "" {
		t.Fatalf("full-slice partial-memory whole filter = %v/%q, want whole", ids, reason)
	}

	legacy := newFormPolicyPlugin([]model.Card{whole}, feasibility.FormPolicyLegacy)
	if ids, _ := legacy.Filter(partial, []model.Card{whole}, 1000); len(ids) != 1 {
		t.Fatalf("legacy partial whole filter = %v, want allowed", ids)
	}

	used := whole
	used.ID = "used"
	used.UsedSlices = 1
	if ids, reason := plugin.Filter(model.Pod{ID: "remaining", Slices: 3, MemoryMiB: 8192}, []model.Card{used}, 1000); len(ids) != 0 || reason != feasibility.ReasonFormPolicy {
		t.Fatalf("non-empty whole filter = %v/%q, want form_policy", ids, reason)
	}
}

func TestPluginStrictScore(t *testing.T) {
	whole := formPolicyPluginCard("whole", model.FormWhole, 4, 8192)
	timeslice := formPolicyPluginCard("ts", model.FormTimeSlice, 4, 8192)
	plugin := newFormPolicyPlugin([]model.Card{whole, timeslice}, feasibility.FormPolicyStrict)
	partial := model.Pod{ID: "partial", Slices: 1, MemoryMiB: 1024}
	scores := plugin.Score(partial, []model.Card{whole, timeslice})
	byID := map[string]float64{}
	for _, score := range scores {
		byID[score.CardID] = score.Score
	}
	if byID["whole"] != 0 {
		t.Fatalf("strict partial whole score = %f, want 0", byID["whole"])
	}
	if byID["ts"] <= 0 {
		t.Fatalf("timeslice score = %f, want > 0", byID["ts"])
	}
	full := model.Pod{ID: "full", Slices: 4, MemoryMiB: 8192}
	for _, score := range plugin.Score(full, []model.Card{whole}) {
		if score.Score <= 0 {
			t.Fatalf("full whole score = %f, want > 0", score.Score)
		}
	}

	// Scorer-level policy still fails closed when the checker has no policy.
	scorerOnly := newFormPolicyPlugin([]model.Card{whole}, "")
	scorerOnly.Scorer.FormPolicy = feasibility.FormPolicyStrict
	for _, score := range scorerOnly.Score(partial, []model.Card{whole}) {
		if score.Score != 0 {
			t.Fatalf("scorer strict score = %f, want 0", score.Score)
		}
	}
}

func TestPluginStrictReserveAndRelease(t *testing.T) {
	whole := formPolicyPluginCard("whole", model.FormWhole, 4, 8192)
	vgpu := formPolicyPluginCard("vgpu", model.FormVGPU, 2, 4096)
	timeslice := formPolicyPluginCard("ts", model.FormTimeSlice, 4, 8192)
	plugin := newFormPolicyPlugin([]model.Card{whole, vgpu, timeslice}, feasibility.FormPolicyStrict)

	partial := model.Pod{ID: "partial", Slices: 1, MemoryMiB: 1024}
	if _, err := plugin.Reserve(partial, model.Placement{Node: "node-a", CardID: "whole"}, 1000); err == nil || !strings.Contains(err.Error(), feasibility.ReasonFormPolicy) {
		t.Fatalf("partial whole reserve err = %v, want form_policy", err)
	}

	full := model.Pod{ID: "full", Slices: 4, MemoryMiB: 8192}
	first, err := plugin.Reserve(full, model.Placement{Node: "node-a", CardID: "whole"}, 1000)
	if err != nil {
		t.Fatalf("full whole reserve: %v", err)
	}
	if _, err := plugin.Reserve(full, model.Placement{Node: "node-a", CardID: "whole"}, 1100); err == nil {
		t.Fatal("second full-card lease on whole card succeeded")
	}
	if err := plugin.Unreserve(first.ID, 1200); err != nil {
		t.Fatalf("unreserve: %v", err)
	}
	if _, err := plugin.Reserve(full, model.Placement{Node: "node-a", CardID: "whole"}, 1300); err != nil {
		t.Fatalf("reserve after unreserve: %v", err)
	}

	// vGPU exclusivity is enforced too.
	vgpuFull := model.Pod{ID: "vgpu-full", Slices: 2, MemoryMiB: 4096}
	if _, err := plugin.Reserve(vgpuFull, model.Placement{Node: "node-a", CardID: "vgpu"}, 1000); err != nil {
		t.Fatalf("vgpu reserve: %v", err)
	}
	if _, err := plugin.Reserve(vgpuFull, model.Placement{Node: "node-a", CardID: "vgpu"}, 1100); err == nil {
		t.Fatal("second vgpu full-card lease succeeded")
	}

	tsPod := model.Pod{ID: "ts", Slices: 1, MemoryMiB: 1024}
	if _, err := plugin.Reserve(tsPod, model.Placement{Node: "node-a", CardID: "ts"}, 1000); err != nil {
		t.Fatalf("timeslice reserve 1: %v", err)
	}
	tsPod2 := model.Pod{ID: "ts2", Slices: 1, MemoryMiB: 1024}
	if _, err := plugin.Reserve(tsPod2, model.Placement{Node: "node-a", CardID: "ts"}, 1100); err != nil {
		t.Fatalf("timeslice reserve 2: %v", err)
	}
}
