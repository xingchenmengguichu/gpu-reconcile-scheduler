package evaluate

import (
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func BenchmarkRecorderRecordFull(b *testing.B) {
	r := &Recorder{}
	for i := 0; i < maxEvents; i++ {
		r.Record(model.Event{Kind: "seed", AtMillis: int64(i)})
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		r.Record(model.Event{Kind: "test", AtMillis: int64(i)})
	}
}

func BenchmarkRecorderEventsFull(b *testing.B) {
	r := &Recorder{}
	for i := 0; i < maxEvents; i++ {
		r.Record(model.Event{Kind: "seed", AtMillis: int64(i)})
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = r.Events()
	}
}
