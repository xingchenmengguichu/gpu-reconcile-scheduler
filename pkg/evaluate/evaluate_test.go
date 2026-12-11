package evaluate

import "testing"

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
