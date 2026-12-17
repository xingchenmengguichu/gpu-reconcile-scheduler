package execute

import (
	"math"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestIdleCUSUMConstantIdleAlarmsAtSevenSamples(t *testing.T) {
	exec, dir := newExecutor()
	detector, err := NewIdleCUSUM(exec, IdleCUSUMConfig{})
	if err != nil {
		t.Fatal(err)
	}
	lease := exec.Bind(model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1024}, model.Placement{Node: "node-0", CardID: "card-0"}, 0)
	for i := 0; i < 6; i++ {
		decision, err := detector.Observe(lease.ID, 0.02, int64(i*100))
		if err != nil {
			t.Fatal(err)
		}
		if decision != IdleNone {
			t.Fatalf("sample %d decision = %s, want none", i+1, decision)
		}
	}
	if score := detector.Score(lease.ID); math.Abs(score-2.34) > 1e-9 {
		t.Fatalf("score after 6 idle samples = %v, want 2.34", score)
	}
	decision, err := detector.Observe(lease.ID, 0.02, 600)
	if err != nil {
		t.Fatal(err)
	}
	if decision != IdleExpired {
		t.Fatalf("decision on sample 7 = %s, want expired", decision)
	}
	if l, ok := exec.Leases.Get(lease.ID); !ok || l.State != model.LeaseExpired {
		t.Fatalf("lease state = %+v", l)
	}
	card, _ := dir.Card("card-0")
	if card.DeclaredFreeMiB != 8192 || card.MeasuredFreeMiB != 8192 || card.UsedSlices != 0 {
		t.Fatalf("capacity not returned: %+v", card)
	}
	if m := exec.Recorder.Metrics(); m.Reclaimed != 1 {
		t.Fatalf("reclaimed = %d, want 1", m.Reclaimed)
	}
}

func TestIdleCUSUMBusySampleDecaysWithoutImmediateReset(t *testing.T) {
	exec, _ := newExecutor()
	detector, err := NewIdleCUSUM(exec, IdleCUSUMConfig{})
	if err != nil {
		t.Fatal(err)
	}
	lease := exec.Bind(model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1024}, model.Placement{Node: "node-0", CardID: "card-0"}, 0)
	for i := 0; i < 5; i++ {
		if _, err := detector.Observe(lease.ID, 0.02, int64(i*100)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := detector.Observe(lease.ID, 0.8, 500); err != nil {
		t.Fatal(err)
	}
	if score := detector.Score(lease.ID); math.Abs(score-1.56) > 1e-9 {
		t.Fatalf("score after busy sample = %v, want 1.56", score)
	}
	// Two idle samples take 1.56 to 1.95 and 2.34; the third alarms.
	for i := 0; i < 2; i++ {
		decision, err := detector.Observe(lease.ID, 0.02, int64(600+i*100))
		if err != nil {
			t.Fatal(err)
		}
		if decision != IdleNone {
			t.Fatalf("idle sample %d decision = %s, want none", i+1, decision)
		}
	}
	decision, err := detector.Observe(lease.ID, 0.02, 800)
	if err != nil {
		t.Fatal(err)
	}
	if decision != IdleExpired {
		t.Fatalf("third idle sample decision = %s, want expired", decision)
	}
}

func TestIdleCUSUMLowSampleAboveFixedThresholdAccumulates(t *testing.T) {
	exec, _ := newExecutor()
	detector, err := NewIdleCUSUM(exec, IdleCUSUMConfig{})
	if err != nil {
		t.Fatal(err)
	}
	lease := exec.Bind(model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1024}, model.Placement{Node: "node-0", CardID: "card-0"}, 0)
	for i := 0; i < 11; i++ {
		decision, err := detector.Observe(lease.ID, 0.2, int64(i*100))
		if err != nil {
			t.Fatal(err)
		}
		if decision != IdleNone {
			t.Fatalf("sample %d decision = %s, want none", i+1, decision)
		}
	}
	decision, err := detector.Observe(lease.ID, 0.2, 1200)
	if err != nil {
		t.Fatal(err)
	}
	if decision != IdleExpired {
		t.Fatalf("sample 12 decision = %s, want expired", decision)
	}
}

func TestIdleCUSUMCleanupBufferCancelsAndExpires(t *testing.T) {
	exec, dir := newExecutor()
	detector, err := NewIdleCUSUM(exec, IdleCUSUMConfig{CleanupBufferMillis: 500})
	if err != nil {
		t.Fatal(err)
	}
	lease := exec.Bind(model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1024}, model.Placement{Node: "node-0", CardID: "card-0"}, 0)
	for i := 0; i < 6; i++ {
		if _, err := detector.Observe(lease.ID, 0.02, int64(i*100)); err != nil {
			t.Fatal(err)
		}
	}
	decision, err := detector.Observe(lease.ID, 0.02, 700)
	if err != nil {
		t.Fatal(err)
	}
	if decision != IdleBuffered || !detector.Buffered(lease.ID) {
		t.Fatalf("decision = %s buffered = %v, want buffered", decision, detector.Buffered(lease.ID))
	}
	card, _ := dir.Card("card-0")
	if card.DeclaredFreeMiB != 7168 || card.UsedSlices != 1 {
		t.Fatalf("buffer must not release capacity: %+v", card)
	}
	// A busy sample inside the window cancels the buffer and keeps the lease.
	decision, err = detector.Observe(lease.ID, 0.8, 800)
	if err != nil {
		t.Fatal(err)
	}
	if decision != IdleCancelled || detector.Buffered(lease.ID) {
		t.Fatalf("decision = %s buffered = %v, want cancelled", decision, detector.Buffered(lease.ID))
	}
	if l, _ := exec.Leases.Get(lease.ID); l.State != model.LeaseActive {
		t.Fatalf("lease state after cancel = %s", l.State)
	}
	// Idle samples alarm again and a second buffer expires at its boundary.
	if decision, err = detector.Observe(lease.ID, 0.02, 900); err != nil || decision != IdleBuffered {
		t.Fatalf("re-alarm decision = %s err = %v", decision, err)
	}
	if decision, err = detector.Observe(lease.ID, 0.02, 1399); err != nil || decision != IdleBuffered {
		t.Fatalf("buffer before boundary decision = %s err = %v", decision, err)
	}
	if decision, err = detector.Observe(lease.ID, 0.02, 1400); err != nil || decision != IdleExpired {
		t.Fatalf("buffer boundary decision = %s err = %v", decision, err)
	}
	card, _ = dir.Card("card-0")
	if card.DeclaredFreeMiB != 8192 || card.UsedSlices != 0 {
		t.Fatalf("expiry did not return capacity: %+v", card)
	}
}

func TestIdleCUSUMRejectsInvalidInput(t *testing.T) {
	exec, _ := newExecutor()
	if _, err := NewIdleCUSUM(nil, IdleCUSUMConfig{}); err == nil {
		t.Fatal("nil executor must be rejected")
	}
	badConfigs := []IdleCUSUMConfig{
		{MuHigh: 0.2, MuLow: 0.3},
		{MuHigh: 1.2, MuLow: 0.1},
		{MuLow: -0.1, MuHigh: 0.5},
		{Samples: -1},
		{CleanupBufferMillis: -1},
		{BusyThreshold: 1.2},
		{MuHigh: math.NaN()},
	}
	for _, cfg := range badConfigs {
		if _, err := NewIdleCUSUM(exec, cfg); err == nil {
			t.Fatalf("config %+v should be rejected", cfg)
		}
	}
	detector, err := NewIdleCUSUM(exec, IdleCUSUMConfig{})
	if err != nil {
		t.Fatal(err)
	}
	lease := exec.Bind(model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1024}, model.Placement{Node: "node-0", CardID: "card-0"}, 0)
	for _, sample := range []float64{-0.1, 1.1, math.NaN(), math.Inf(1)} {
		if _, err := detector.Observe(lease.ID, sample, 0); err == nil {
			t.Fatalf("sample %v should be rejected", sample)
		}
	}
	if _, err := detector.Observe("", 0.1, 0); err == nil {
		t.Fatal("empty lease ID should be rejected")
	}
	if decision, err := detector.Observe("missing", 0.1, 0); err != nil || decision != IdleNone {
		t.Fatalf("missing lease decision = %s err = %v", decision, err)
	}
	if decision, err := detector.Observe(lease.ID, 0.8, 100); err != nil || decision != IdleNone {
		t.Fatalf("busy sample decision = %s err = %v", decision, err)
	}
	exec.Complete(lease.ID, 200)
	if decision, err := detector.Observe(lease.ID, 0.02, 300); err != nil || decision != IdleNone {
		t.Fatalf("terminal lease decision = %s err = %v", decision, err)
	}
	if score := detector.Score(lease.ID); score != 0 {
		t.Fatalf("terminal lease score = %v, want 0", score)
	}
}
