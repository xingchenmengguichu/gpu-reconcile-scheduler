package admission

import (
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestEffectiveCardIncludesSameMillisecondAndPendingOverlays(t *testing.T) {
	card := model.Card{
		ID: "card-a", Node: "node-a", SliceCount: 2, UsedSlices: 0, MemoryMiB: 2048,
		DeclaredFreeMiB: 2048, MeasuredFreeMiB: 2048, MeasuredAtMillis: 1000,
	}
	activeSame := model.Lease{
		ID: "lease-same", Placement: model.Placement{Node: "node-a", CardID: "card-a"},
		State: model.LeaseActive, StartMillis: 1000, Slices: 1, MemoryMiB: 1024,
	}
	got := effectiveCard(card, []model.Lease{activeSame})
	if got.UsedSlices != 1 || got.DeclaredFreeMiB != 1024 || got.MeasuredFreeMiB != 1024 {
		t.Fatalf("same-millisecond overlay = %+v, want used 1 and free 1024", got)
	}
	activeOlder := activeSame
	activeOlder.StartMillis = 999
	if got := effectiveCard(card, []model.Lease{activeOlder}); got != card {
		t.Fatalf("pre-sample active lease changed card: %+v", got)
	}
	pendingOlder := activeSame
	pendingOlder.State = model.LeasePending
	pendingOlder.StartMillis = 1
	got = effectiveCard(card, []model.Lease{pendingOlder})
	if got.UsedSlices != 1 || got.DeclaredFreeMiB != 1024 || got.MeasuredFreeMiB != 1024 {
		t.Fatalf("pre-sample pending overlay = %+v, want used 1 and free 1024", got)
	}
	terminal := activeSame
	terminal.State = model.LeaseReleased
	if got := effectiveCard(card, []model.Lease{terminal}); got != card {
		t.Fatalf("terminal lease changed card: %+v", got)
	}
}
