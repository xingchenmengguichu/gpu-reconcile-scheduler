package plugin

import (
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/directory"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/execute"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestPluginReserveRejectsPlacementNodeMismatch(t *testing.T) {
	dir := directory.New([]model.Card{{
		ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096,
		DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096,
	}})
	exec := &execute.Executor{Directory: dir, Leases: lease.New()}
	plugin := &Plugin{Directory: dir, Executor: exec}
	if _, err := plugin.Reserve(
		model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 1024},
		model.Placement{Node: "node-b", CardID: "card-a"}, 1000,
	); err == nil || !strings.Contains(err.Error(), "placement node") {
		t.Fatalf("Reserve error = %v, want placement node mismatch", err)
	}
	if len(exec.Leases.List()) != 0 {
		t.Fatalf("mismatched reserve created leases: %+v", exec.Leases.List())
	}
	created, err := plugin.Reserve(
		model.Pod{ID: "pod-2", Slices: 1, MemoryMiB: 1024},
		model.Placement{Node: "node-a", CardID: "card-a"}, 1000,
	)
	if err != nil || created.ID == "" {
		t.Fatalf("matching Reserve = %+v, %v", created, err)
	}
}
