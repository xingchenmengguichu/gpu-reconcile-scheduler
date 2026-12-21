package lease

import (
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func dualChannelCard(declaredAt, measuredAt int64) model.Card {
	return model.Card{
		ID: "card-a", Node: "node-a", SliceCount: 4, UsedSlices: 2,
		MeasuredSliceKnown: true, MeasuredUsedSlices: 2,
		MemoryMiB: 4096, DeclaredFreeMiB: 2048, DeclaredSampledAtMillis: declaredAt,
		MeasuredFreeMiB: 2048, MeasuredUsedMiB: 2048, MeasuredAtMillis: measuredAt,
	}
}

func TestEffectiveCardUsesDeclaredSampleTimeForDeclaredChannel(t *testing.T) {
	// Declared view is older than the lease activation; measured view is newer.
	// The lease must still be added to the declared channel, while the newer
	// measured sample already reflects it.
	card := dualChannelCard(1000, 2000)
	activated := model.Lease{
		ID: "lease-1", Placement: model.Placement{Node: "node-a", CardID: "card-a"},
		State: model.LeaseActive, StartMillis: 1000, ActivationMillis: 1500,
		Slices: 1, MemoryMiB: 1024,
	}
	got := EffectiveCard(card, []model.Lease{activated})
	if got.UsedSlices != 3 || got.DeclaredFreeMiB != 1024 {
		t.Fatalf("declared channel = used %d free %d, want used 3 free 1024", got.UsedSlices, got.DeclaredFreeMiB)
	}
	if got.MeasuredUsedSlices != 2 || got.MeasuredFreeMiB != 2048 {
		t.Fatalf("measured channel = used %d free %d, want measured sample unchanged at 2/2048",
			got.MeasuredUsedSlices, got.MeasuredFreeMiB)
	}
}

func TestEffectiveCardUsesMeasuredSampleTimeForMeasuredChannel(t *testing.T) {
	// Reverse ordering: declared sample is newer, measured sample is older.
	// Only the measured channel needs the post-sample lease subtracted.
	card := dualChannelCard(2000, 1000)
	activated := model.Lease{
		ID: "lease-1", Placement: model.Placement{Node: "node-a", CardID: "card-a"},
		State: model.LeaseActive, StartMillis: 1000, ActivationMillis: 1500,
		Slices: 1, MemoryMiB: 1024,
	}
	got := EffectiveCard(card, []model.Lease{activated})
	if got.UsedSlices != 2 || got.DeclaredFreeMiB != 2048 {
		t.Fatalf("declared channel = used %d free %d, want declared sample unchanged at 2/2048",
			got.UsedSlices, got.DeclaredFreeMiB)
	}
	if got.MeasuredUsedSlices != 3 || got.MeasuredFreeMiB != 1024 {
		t.Fatalf("measured channel = used %d free %d, want used 3 free 1024",
			got.MeasuredUsedSlices, got.MeasuredFreeMiB)
	}
}

func TestEffectiveCardLegacyDeclaredFallbackUsesMeasuredSampleTime(t *testing.T) {
	// DeclaredSampledAtMillis=0 preserves the legacy single-timestamp path.
	card := model.Card{
		ID: "card-a", Node: "node-a", SliceCount: 4, UsedSlices: 2,
		MemoryMiB: 4096, DeclaredFreeMiB: 2048, MeasuredFreeMiB: 2048,
		MeasuredAtMillis: 2000, MeasuredUsedMiB: 2048,
	}
	activated := model.Lease{
		ID: "lease-1", Placement: model.Placement{Node: "node-a", CardID: "card-a"},
		State: model.LeaseActive, StartMillis: 1000, ActivationMillis: 1500,
		Slices: 1, MemoryMiB: 1024,
	}
	got := EffectiveCard(card, []model.Lease{activated})
	if got.UsedSlices != 2 || got.DeclaredFreeMiB != 2048 {
		t.Fatalf("legacy fallback changed declared fields: %+v", got)
	}
	if got.MeasuredFreeMiB != 2048 {
		t.Fatalf("legacy fallback measured free = %d, want 2048", got.MeasuredFreeMiB)
	}
}

func TestEffectiveCardPendingLeaseOverlaysBothChannelTimes(t *testing.T) {
	card := dualChannelCard(1000, 2000)
	pending := model.Lease{
		ID: "lease-pending", Placement: model.Placement{Node: "node-a", CardID: "card-a"},
		State: model.LeasePending, StartMillis: 1, Slices: 1, MemoryMiB: 1024,
	}
	got := EffectiveCard(card, []model.Lease{pending})
	if got.UsedSlices != 3 || got.MeasuredUsedSlices != 3 ||
		got.DeclaredFreeMiB != 1024 || got.MeasuredFreeMiB != 1024 {
		t.Fatalf("pending overlay = %+v, want both channels used 3 and free 1024", got)
	}
}
