package evaluate

import (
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

func TestEventBufferIsBounded(t *testing.T) {
	r := &Recorder{}
	for i := 0; i < maxEvents+10; i++ {
		r.Record(model.Event{Kind: "test"})
	}
	if got := len(r.Events()); got != maxEvents {
		t.Fatalf("events = %d, want %d", got, maxEvents)
	}
}
