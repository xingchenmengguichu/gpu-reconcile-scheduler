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

	// A pre-sample active lease already reflected in the sample is not
	// subtracted a second time: the snapshot and commitment bounds agree.
	activeOlder := activeSame
	activeOlder.StartMillis = 999
	reflected := card
	reflected.UsedSlices = 1
	reflected.DeclaredFreeMiB = 1024
	reflected.MeasuredFreeMiB = 1024
	reflected.MeasuredUsedMiB = 1024
	if got := effectiveCard(reflected, []model.Lease{activeOlder}); got != reflected {
		t.Fatalf("pre-sample reflected active lease changed card: got %+v, want %+v", got, reflected)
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

func TestEffectiveCardOverlaysLeaseActivatedAfterSample(t *testing.T) {
	// Reserve at T1, sample at T2, activate at T3. The sample already reflects
	// unrelated usage, and the lease request must still be subtracted on top.
	card := model.Card{
		ID: "card-a", Node: "node-a", SliceCount: 2, UsedSlices: 0, MemoryMiB: 2048,
		DeclaredFreeMiB: 1536, MeasuredFreeMiB: 1536, MeasuredUsedMiB: 512,
		MeasuredAtMillis: 2000,
	}
	activated := model.Lease{
		ID: "lease-activated", Placement: model.Placement{Node: "node-a", CardID: "card-a"},
		State: model.LeaseActive, StartMillis: 1000, ActivationMillis: 3000,
		Slices: 1, MemoryMiB: 1024,
	}
	got := effectiveCard(card, []model.Lease{activated})
	if got.UsedSlices != 1 || got.DeclaredFreeMiB != 512 || got.MeasuredFreeMiB != 512 {
		t.Fatalf("post-sample activation overlay = %+v, want used 1 and free 512", got)
	}
}

func TestEffectiveCardReservesFullRequestForUnderusedActiveLease(t *testing.T) {
	card := model.Card{
		ID: "card-a", Node: "node-a", SliceCount: 2, UsedSlices: 0, MemoryMiB: 2048,
		DeclaredFreeMiB: 2048, MeasuredFreeMiB: 2048, MeasuredUsedMiB: 0,
		MeasuredAtMillis: 2000,
	}
	active := model.Lease{
		ID: "lease-old", Placement: model.Placement{Node: "node-a", CardID: "card-a"},
		State: model.LeaseActive, StartMillis: 1000, ActivationMillis: 1000,
		Slices: 1, MemoryMiB: 1536,
	}
	// The snapshot reports zero measured usage (underused active lease), but
	// the lease still commits one slice and 1536 MiB.
	got := effectiveCard(card, []model.Lease{active})
	if got.UsedSlices != 1 || got.DeclaredFreeMiB != 512 || got.MeasuredFreeMiB != 512 {
		t.Fatalf("underused active lease overlay = %+v, want used 1 and free 512", got)
	}

	// When the snapshot already reflects the full request, the commitment bound
	// does not double-subtract.
	reflected := model.Card{
		ID: "card-a", Node: "node-a", SliceCount: 2, UsedSlices: 1, MemoryMiB: 2048,
		DeclaredFreeMiB: 512, MeasuredFreeMiB: 512, MeasuredUsedMiB: 1536,
		MeasuredAtMillis: 2000,
	}
	if got := effectiveCard(reflected, []model.Lease{active}); got != reflected {
		t.Fatalf("reflected underused request was double-counted: got %+v, want %+v", got, reflected)
	}
}

func TestEffectiveCardPreservesCapacityInvariants(t *testing.T) {
	base := model.Card{
		ID: "card-a", Node: "node-a", SliceCount: 4, UsedSlices: 0, MemoryMiB: 8192,
		DeclaredFreeMiB: 7168, MeasuredFreeMiB: 6144, MeasuredUsedMiB: 2048,
		MeasuredAtMillis: 2000,
	}
	leases := []model.Lease{
		{ID: "lease-old", State: model.LeaseActive, Placement: model.Placement{CardID: "card-a"},
			StartMillis: 1000, ActivationMillis: 1000, Slices: 1, MemoryMiB: 1024},
		{ID: "lease-new", State: model.LeaseActive, Placement: model.Placement{CardID: "card-a"},
			StartMillis: 2500, ActivationMillis: 2500, Slices: 2, MemoryMiB: 4096},
		{ID: "lease-pending", State: model.LeasePending, Placement: model.Placement{CardID: "card-a"},
			StartMillis: 500, Slices: 1, MemoryMiB: 2048},
		{ID: "lease-terminal", State: model.LeaseReleased, Placement: model.Placement{CardID: "card-a"},
			StartMillis: 1500, Slices: 4, MemoryMiB: 8192},
	}
	got := effectiveCard(base, leases)
	if got.UsedSlices < 0 || got.UsedSlices > got.SliceCount {
		t.Fatalf("effective used slices out of range: %+v", got)
	}
	if got.DeclaredFreeMiB < 0 || got.DeclaredFreeMiB > got.MemoryMiB {
		t.Fatalf("effective declared free out of range: %+v", got)
	}
	if got.MeasuredFreeMiB < 0 || got.MeasuredFreeMiB > got.MemoryMiB || got.MeasuredUsedMiB < 0 || got.MeasuredUsedMiB > got.MemoryMiB {
		t.Fatalf("effective measured counters out of range: %+v", got)
	}
	if !model.ValidMemorySplit(got.MemoryMiB, got.MeasuredFreeMiB, got.MeasuredUsedMiB) {
		t.Fatalf("effective measured split invalid: %+v", got)
	}
	if got.MeasuredFreeMiB+got.MeasuredUsedMiB > got.MemoryMiB {
		t.Fatalf("effective used+freed exceeds capacity: %+v", got)
	}
}
