package extender

import (
	"math"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestRestoreCardSaturatesExtremeVictims(t *testing.T) {
	max := int64(math.MaxInt64)
	card := model.Card{
		ID: "card-a", Node: "node-a", SliceCount: 4, UsedSlices: 4,
		MemoryMiB: max, DeclaredFreeMiB: 0, MeasuredFreeMiB: 0, MeasuredUsedMiB: max,
	}
	restored := restoreCard(card, []model.Pod{
		{ID: "v1", Slices: math.MaxInt, MemoryMiB: max},
		{ID: "v2", Slices: math.MaxInt, MemoryMiB: max},
	})
	if restored.UsedSlices != 0 || restored.MeasuredFreeMiB != max || restored.DeclaredFreeMiB != max || restored.MeasuredUsedMiB != 0 {
		t.Fatalf("restoreCard overflowed: %+v", restored)
	}
}
