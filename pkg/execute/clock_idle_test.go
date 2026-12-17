package execute

import (
	"fmt"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestExecutorRejectsNegativeAndRegressingClocks(t *testing.T) {
	exec, dir := newExecutor()
	pod := model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1024}
	placement := model.Placement{Node: "node-0", CardID: "card-0"}

	if l := exec.Bind(pod, placement, -1); l.ID != "" {
		t.Fatalf("negative bind returned %+v", l)
	}
	if l := exec.Reserve(pod, placement, -1); l.ID != "" {
		t.Fatalf("negative reserve returned %+v", l)
	}
	card, _ := dir.Card("card-0")
	if card.UsedSlices != 0 || card.DeclaredFreeMiB != 8192 {
		t.Fatalf("rejected negative clock mutated directory: %+v", card)
	}

	l := exec.Bind(pod, placement, 1000)
	if exec.MarkActive(l.ID, 999) {
		t.Fatal("MarkActive accepted a regressed clock")
	}
	if exec.Complete(l.ID, 999) {
		t.Fatal("Complete accepted a regressed clock")
	}
	if got, ok := exec.Leases.Get(l.ID); !ok || got.State != model.LeaseActive {
		t.Fatalf("failed complete changed lease: %+v", got)
	}
	if exec.Evict(l.ID, "test", 999) {
		t.Fatal("Evict accepted a regressed clock")
	}
	if err := exec.Leases.Restore(exec.Leases.Snapshot()); err != nil {
		t.Fatalf("executor leases do not restore: %v", err)
	}
	if !exec.Complete(l.ID, 1500) {
		t.Fatal("valid complete failed")
	}
}

func TestIdleCUSUMObserveDoesNotDeadlockWithTransactionHook(t *testing.T) {
	exec, _ := newExecutor()
	detector, err := NewIdleCUSUM(exec, IdleCUSUMConfig{})
	if err != nil {
		t.Fatal(err)
	}
	lease := exec.Bind(model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1024}, model.Placement{Node: "node-0", CardID: "card-0"}, 0)

	started := make(chan struct{})
	allowScore := make(chan struct{})
	txDone := make(chan error, 1)
	go func() {
		txDone <- exec.WithTransaction(func(tx *Tx) error {
			close(started)
			<-allowScore
			scoreDone := make(chan float64, 1)
			go func() { scoreDone <- detector.Score(lease.ID) }()
			select {
			case <-scoreDone:
				return nil
			case <-time.After(500 * time.Millisecond):
				return fmt.Errorf("Score blocked behind Observe while transaction held")
			}
		})
	}()
	<-started
	observeDone := make(chan error, 1)
	go func() {
		_, observeErr := detector.Observe(lease.ID, 0.8, 100)
		observeDone <- observeErr
	}()
	// Give Observe time to reach the executor lock while the transaction holds it.
	time.Sleep(50 * time.Millisecond)
	close(allowScore)
	if err := <-txDone; err != nil {
		t.Fatal(err)
	}
	if err := <-observeDone; err != nil {
		t.Fatal(err)
	}
}

func TestIdleCUSUMRejectsRegressingAndNegativeClocks(t *testing.T) {
	exec, _ := newExecutor()
	detector, err := NewIdleCUSUM(exec, IdleCUSUMConfig{})
	if err != nil {
		t.Fatal(err)
	}
	lease := exec.Bind(model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1024}, model.Placement{Node: "node-0", CardID: "card-0"}, 1000)
	if _, err := detector.Observe(lease.ID, 0.8, -1); err == nil {
		t.Fatal("negative clock accepted")
	}
	if _, err := detector.Observe(lease.ID, 0.8, 999); err == nil {
		t.Fatal("clock before lease start accepted")
	}
	if _, err := detector.Observe(lease.ID, 0.8, 1000); err != nil {
		t.Fatalf("valid observation failed: %v", err)
	}
	if _, err := detector.Observe(lease.ID, 0.8, 999); err == nil {
		t.Fatal("regressed observation clock accepted")
	}
	if got, ok := exec.Leases.Get(lease.ID); !ok || got.State != model.LeaseActive {
		t.Fatalf("failed observations changed lease: %+v", got)
	}
	if err := exec.Leases.Restore(exec.Leases.Snapshot()); err != nil {
		t.Fatalf("snapshot after failed observations does not restore: %v", err)
	}
}

func TestIdleCUSUMClearsStaleScoreAndBufferAfterExternalTerminal(t *testing.T) {
	exec, _ := newExecutor()
	detector, err := NewIdleCUSUM(exec, IdleCUSUMConfig{CleanupBufferMillis: 500})
	if err != nil {
		t.Fatal(err)
	}
	lease := exec.Bind(model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1024}, model.Placement{Node: "node-0", CardID: "card-0"}, 0)
	for i := 0; i < 7; i++ {
		if _, err := detector.Observe(lease.ID, 0.02, int64(i*100)); err != nil {
			t.Fatal(err)
		}
	}
	if !detector.Buffered(lease.ID) {
		t.Fatal("expected cleanup buffer before external complete")
	}
	if !exec.Complete(lease.ID, 700) {
		t.Fatal("external complete failed")
	}
	if detector.Buffered(lease.ID) {
		t.Fatal("Buffered returned true for a terminal lease")
	}
	if score := detector.Score(lease.ID); score != 0 {
		t.Fatalf("Score returned %v for a terminal lease", score)
	}
	detector.mu.Lock()
	_, retained := detector.states[lease.ID]
	detector.mu.Unlock()
	if retained {
		t.Fatal("terminal lease state was retained after Score/Buffered")
	}
}

func TestIdleCUSUMPrunesTerminatedLeaseStateOnSweep(t *testing.T) {
	exec, _ := newExecutor()
	detector, err := NewIdleCUSUM(exec, IdleCUSUMConfig{})
	if err != nil {
		t.Fatal(err)
	}
	lease1 := exec.Bind(model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 1024}, model.Placement{Node: "node-0", CardID: "card-0"}, 0)
	if _, err := detector.Observe(lease1.ID, 0.8, 0); err != nil {
		t.Fatal(err)
	}
	if !exec.Complete(lease1.ID, 100) {
		t.Fatal("complete lease1 failed")
	}
	lease2 := exec.Bind(model.Pod{ID: "pod-2", Slices: 1, MemoryMiB: 1024}, model.Placement{Node: "node-0", CardID: "card-0"}, 100)
	for i := 0; i < 260; i++ {
		if _, err := detector.Observe(lease2.ID, 0.8, int64(200+i)); err != nil {
			t.Fatal(err)
		}
	}
	detector.mu.Lock()
	_, kept1 := detector.states[lease1.ID]
	_, kept2 := detector.states[lease2.ID]
	detector.mu.Unlock()
	if kept1 {
		t.Fatal("terminated lease state survived detector sweep")
	}
	if !kept2 {
		t.Fatal("live lease state was pruned")
	}
}
