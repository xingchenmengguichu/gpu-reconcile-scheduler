package evaluate

import (
	"math"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestRecorder(t *testing.T) {
	r := &Recorder{}
	r.Admitted()
	r.Admitted()
	r.Completed()
	r.DeadlineMet()
	r.Reclaimed()
	r.StartupFailure()
	r.AddGap(1088)

	m := r.Metrics()
	if m.Admitted != 2 || m.Completed != 1 || m.DeadlineMet != 1 || m.Reclaimed != 1 || m.StartupFailures != 1 {
		t.Fatalf("unexpected metrics: %+v", m)
	}
	if m.ReconcileGapMiB != 1088 {
		t.Fatalf("gap = %d, want 1088", m.ReconcileGapMiB)
	}
}

func TestRecorderGapSaturatesAtInt64Bounds(t *testing.T) {
	const minInt64 = int64(-1 << 63)
	r := &Recorder{}
	r.AddGap(math.MaxInt64)
	r.AddGap(math.MaxInt64)
	if got := r.Metrics().ReconcileGapMiB; got != math.MaxInt64 {
		t.Fatalf("positive gap overflowed to %d, want %d", got, int64(math.MaxInt64))
	}

	negative := &Recorder{}
	negative.AddGap(minInt64)
	negative.AddGap(-1)
	if got := negative.Metrics().ReconcileGapMiB; got != minInt64 {
		t.Fatalf("negative gap overflowed to %d, want %d", got, minInt64)
	}

	normal := &Recorder{}
	normal.AddGap(1024)
	normal.AddGap(-256)
	if got := normal.Metrics().ReconcileGapMiB; got != 768 {
		t.Fatalf("normal gap = %d, want 768", got)
	}
}

func TestEventBufferIsBounded(t *testing.T) {
	r := &Recorder{}
	for i := 0; i < maxEvents+10; i++ {
		r.Record(model.Event{Kind: "test"})
	}
	if got := len(r.Events()); got != maxEvents {
		t.Fatalf("events = %d, want %d", got, maxEvents)
	}
}
