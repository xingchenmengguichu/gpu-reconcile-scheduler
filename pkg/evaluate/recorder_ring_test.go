package evaluate

import (
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestRecorderRingPreservesChronologicalDropOldest(t *testing.T) {
	r := &Recorder{}
	total := maxEvents*2 + 7
	for i := 0; i < total; i++ {
		r.Record(model.Event{Kind: "test", AtMillis: int64(i)})
	}
	events := r.Events()
	if len(events) != maxEvents {
		t.Fatalf("events = %d, want %d", len(events), maxEvents)
	}
	first := total - maxEvents
	for i, event := range events {
		if event.AtMillis != int64(first+i) {
			t.Fatalf("event[%d].AtMillis = %d, want %d", i, event.AtMillis, first+i)
		}
	}
}

func TestRecorderEventsEmptyAndPartial(t *testing.T) {
	r := &Recorder{}
	if got := len(r.Events()); got != 0 {
		t.Fatalf("empty events = %d, want 0", got)
	}
	r.Record(model.Event{Kind: "a", AtMillis: 1})
	r.Record(model.Event{Kind: "b", AtMillis: 2})
	events := r.Events()
	if len(events) != 2 || events[0].AtMillis != 1 || events[1].AtMillis != 2 {
		t.Fatalf("partial events = %+v", events)
	}
	// Events returns a copy; mutating it must not corrupt the recorder.
	events[0].AtMillis = 99
	if again := r.Events(); again[0].AtMillis != 1 {
		t.Fatalf("Events returned a shared slice: %+v", again)
	}
}
