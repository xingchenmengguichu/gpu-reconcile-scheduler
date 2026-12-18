package execute

import (
	"errors"
	"sync"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/directory"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/evaluate"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func newExecutor() (*Executor, *directory.Directory) {
	dir := directory.New([]model.Card{{
		ID: "card-0", Node: "node-0", SliceCount: 4, MemoryMiB: 8192,
		DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192,
	}})
	return &Executor{
		Directory: dir,
		Leases:    lease.New(),
		Recorder:  &evaluate.Recorder{},
	}, dir
}

func TestBindAndEvict(t *testing.T) {
	exec, dir := newExecutor()
	pod := model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1024}
	l := exec.Bind(pod, model.Placement{Node: "node-0", CardID: "card-0"}, 0)

	card, _ := dir.Card("card-0")
	if card.DeclaredFreeMiB != 7168 || card.UsedSlices != 1 {
		t.Fatalf("bind did not update directory: %+v", card)
	}
	if !exec.Evict(l.ID, "test", 1000) {
		t.Fatal("evict should succeed")
	}
	card, _ = dir.Card("card-0")
	if card.DeclaredFreeMiB != 8192 || card.UsedSlices != 0 {
		t.Fatalf("evict did not restore directory: %+v", card)
	}
	m := exec.Recorder.Metrics()
	if m.Admitted != 1 || m.Reclaimed != 1 {
		t.Fatalf("unexpected metrics: %+v", m)
	}
}

func TestReclaimUsesLiveness(t *testing.T) {
	exec, dir := newExecutor()
	pod := model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1024}
	l := exec.Bind(pod, model.Placement{Node: "node-0", CardID: "card-0"}, 0)
	if !exec.MarkActive(l.ID, 8000) {
		t.Fatal("MarkActive rejected a live lease")
	}
	if reclaimed := exec.Reclaim(9000, 5000); len(reclaimed) != 0 {
		t.Fatalf("reclaimed a lease whose heartbeat is recent: %+v", reclaimed)
	}
	if reclaimed := exec.Reclaim(13001, 5000); len(reclaimed) != 1 {
		t.Fatalf("reclaim = %+v, want one expired lease", reclaimed)
	}
	card, _ := dir.Card("card-0")
	if card.DeclaredFreeMiB != 8192 || card.UsedSlices != 0 {
		t.Fatalf("reclaim did not return capacity: %+v", card)
	}
}

func TestComplete(t *testing.T) {
	exec, _ := newExecutor()
	pod := model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1024}
	l := exec.Bind(pod, model.Placement{Node: "node-0", CardID: "card-0"}, 0)
	if !exec.Complete(l.ID, 1000) {
		t.Fatal("complete should succeed")
	}
	if m := exec.Recorder.Metrics(); m.Completed != 1 {
		t.Fatalf("completed = %d, want 1", m.Completed)
	}
}

func TestBindRejectsUnknownCard(t *testing.T) {
	exec, _ := newExecutor()
	l := exec.Bind(model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1024}, model.Placement{Node: "node-0", CardID: "missing"}, 0)
	if l.ID != "" {
		t.Fatalf("unknown card should return a zero lease: %+v", l)
	}
	if m := exec.Recorder.Metrics(); m.Admitted != 0 {
		t.Fatalf("unknown card must not be admitted: %+v", m)
	}
}

func TestReserveRejectsOvercommit(t *testing.T) {
	exec, dir := newExecutor()
	l := exec.Reserve(model.Pod{ID: "pod-0", Slices: 5, MemoryMiB: 1024}, model.Placement{Node: "node-0", CardID: "card-0"}, 0)
	if l.ID != "" {
		t.Fatalf("over-slice reservation should return a zero lease: %+v", l)
	}
	card, _ := dir.Card("card-0")
	if card.UsedSlices != 0 || card.DeclaredFreeMiB != 8192 || card.MeasuredFreeMiB != 8192 {
		t.Fatalf("rejected reservation mutated the directory: %+v", card)
	}
}

func TestReserveRejectsNegativeRequest(t *testing.T) {
	exec, _ := newExecutor()
	l := exec.Reserve(model.Pod{ID: "pod-0", Slices: -1, MemoryMiB: -1}, model.Placement{Node: "node-0", CardID: "card-0"}, 0)
	if l.ID != "" {
		t.Fatalf("negative request should return a zero lease: %+v", l)
	}
}

func TestDoubleEvictReturnsCapacityOnce(t *testing.T) {
	exec, dir := newExecutor()
	pod := model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1024}
	l := exec.Bind(pod, model.Placement{Node: "node-0", CardID: "card-0"}, 0)

	var wg sync.WaitGroup
	results := make(chan bool, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results <- exec.Evict(l.ID, "test", 1000)
		}()
	}
	wg.Wait()
	close(results)
	successes := 0
	for ok := range results {
		if ok {
			successes++
		}
	}
	if successes != 1 {
		t.Fatalf("evict succeeded %d times, want 1", successes)
	}
	card, _ := dir.Card("card-0")
	if card.DeclaredFreeMiB != 8192 || card.MeasuredFreeMiB != 8192 || card.UsedSlices != 0 {
		t.Fatalf("capacity returned more than once: %+v", card)
	}
	if m := exec.Recorder.Metrics(); m.Reclaimed != 1 {
		t.Fatalf("reclaimed = %d, want 1", m.Reclaimed)
	}
}

func TestConcurrentReserveDoesNotOvercommit(t *testing.T) {
	exec, dir := newExecutor()
	const workers = 8
	var wg sync.WaitGroup
	leases := make(chan model.Lease, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			leases <- exec.Reserve(
				model.Pod{ID: "pod", Slices: 1, MemoryMiB: 1024},
				model.Placement{Node: "node-0", CardID: "card-0"},
				0,
			)
		}()
	}
	wg.Wait()
	close(leases)
	created := 0
	for l := range leases {
		if l.ID != "" {
			created++
		}
	}
	if created != 4 {
		t.Fatalf("created %d leases, want 4", created)
	}
	card, _ := dir.Card("card-0")
	if card.UsedSlices != 4 || card.DeclaredFreeMiB != 4096 || card.MeasuredFreeMiB != 4096 {
		t.Fatalf("card overcommitted: %+v", card)
	}
}

func TestTxReserveUnreserveBuffersEventsUntilCommit(t *testing.T) {
	exec, dir := newExecutor()
	placement := model.Placement{Node: "node-0", CardID: "card-0"}
	errRollback := errors.New("rollback")
	err := exec.WithTransaction(func(tx *Tx) error {
		first := tx.Reserve(model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1024}, placement, 10)
		if first.ID == "" {
			t.Fatal("Tx.Reserve returned no lease")
		}
		if !tx.Unreserve(first.ID, 20) {
			t.Fatal("Tx.Unreserve rejected a pending lease")
		}
		if events := exec.Recorder.Events(); len(events) != 0 {
			t.Fatalf("uncommitted transaction recorded events: %+v", events)
		}
		return errRollback
	})
	if !errors.Is(err, errRollback) {
		t.Fatalf("transaction error = %v, want rollback sentinel", err)
	}
	if events := exec.Recorder.Events(); len(events) != 0 {
		t.Fatalf("rolled-back transaction recorded events: %+v", events)
	}
	card, _ := dir.Card("card-0")
	if card.UsedSlices != 0 || card.DeclaredFreeMiB != 8192 || card.MeasuredFreeMiB != 8192 {
		t.Fatalf("rolled-back transaction left capacity consumed: %+v", card)
	}
	if lease, ok := exec.Leases.Get("lease-1"); !ok || lease.State != model.LeaseFailed {
		t.Fatalf("rolled-back lease = %+v, ok=%v, want failed", lease, ok)
	}

	err = exec.WithTransaction(func(tx *Tx) error {
		l := tx.Reserve(model.Pod{ID: "pod-commit", Slices: 1, MemoryMiB: 1024}, placement, 30)
		if l.ID == "" {
			t.Fatal("committed Tx.Reserve returned no lease")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	events := exec.Recorder.Events()
	if len(events) != 1 || events[0].Kind != "reserve" || events[0].PodID != "pod-commit" {
		t.Fatalf("committed transaction events = %+v, want one reserve event", events)
	}
}

func TestReclaimReturnsCapacity(t *testing.T) {
	exec, dir := newExecutor()
	pod := model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 2048}
	exec.Bind(pod, model.Placement{Node: "node-0", CardID: "card-0"}, 0)

	if got := exec.Reclaim(4000, 5000); len(got) != 0 {
		t.Fatalf("lease should not be idle yet: %+v", got)
	}
	card, _ := dir.Card("card-0")
	if card.DeclaredFreeMiB != 6144 {
		t.Fatalf("capacity changed before reclaim: %+v", card)
	}

	if got := exec.Reclaim(10000, 5000); len(got) != 1 || got[0].State != model.LeaseExpired {
		t.Fatalf("lease should expire: %+v", got)
	}
	card, _ = dir.Card("card-0")
	if card.DeclaredFreeMiB != 8192 || card.MeasuredFreeMiB != 8192 || card.UsedSlices != 0 {
		t.Fatalf("reclaim did not return capacity: %+v", card)
	}
	if m := exec.Recorder.Metrics(); m.Reclaimed != 1 {
		t.Fatalf("reclaimed = %d, want 1", m.Reclaimed)
	}
}
