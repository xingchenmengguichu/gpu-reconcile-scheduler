package reconcile

import (
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestGateMonotoneInMarginAndMeasuredFree(t *testing.T) {
	pod := model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 1024}
	base := model.Card{
		ID: "card-1", Node: "node-a", SliceCount: 8, MemoryMiB: 4096,
		DeclaredFreeMiB: 4096, MeasuredFreeMiB: 2048, MeasuredAtMillis: 900,
	}
	gate := Gate{MaxAgeMillis: 1000, NowMillis: 1000}

	// Margin monotonicity: for a fixed card, larger margins can only reject
	// more; once a margin rejects, no larger margin may admit.
	for _, measured := range []int64{0, 512, 1024, 1536, 2048, 4096} {
		card := base
		card.MeasuredFreeMiB = measured
		rejected := false
		for _, margin := range []int64{0, 64, 128, 256, 512, 1024, 2048} {
			g := gate
			g.MarginMiB = margin
			admit := g.Check(pod, card).Admit
			if rejected && admit {
				t.Fatalf("measured %d: rejected at a smaller margin but admitted at margin %d", measured, margin)
			}
			if !admit {
				rejected = true
			}
		}
	}

	// Measured-free monotonicity: for a fixed margin, larger measured free
	// memory can only admit more; once a value admits, no larger value may
	// reject.
	for _, margin := range []int64{0, 64, 128, 256, 512} {
		g := gate
		g.MarginMiB = margin
		admitted := false
		for _, measured := range []int64{0, 128, 256, 512, 1024, 2048, 4096} {
			card := base
			card.MeasuredFreeMiB = measured
			admit := g.Check(pod, card).Admit
			if admitted && !admit {
				t.Fatalf("margin %d: admitted at a smaller measured value but rejected at %d", margin, measured)
			}
			if admit {
				admitted = true
			}
		}
	}
}
