package directory

import (
	"fmt"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func BenchmarkSnapshot(b *testing.B) {
	const cards = 128
	items := make([]model.Card, cards)
	for i := range items {
		items[i] = model.Card{ID: fmt.Sprintf("card-%03d", i), SliceCount: 8, MemoryMiB: 24576, DeclaredFreeMiB: 16384, MeasuredFreeMiB: 12288}
	}
	d := New(items)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = d.Snapshot()
	}
}
