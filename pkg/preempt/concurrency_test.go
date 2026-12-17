package preempt

import (
	"errors"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/directory"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/evaluate"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/execute"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestExecutePreemptionSerializesConcurrentLifecycle(t *testing.T) {
	dir := directory.New([]model.Card{
		{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096, DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096},
		{ID: "card-b", Node: "node-a", SliceCount: 2, MemoryMiB: 2048, DeclaredFreeMiB: 2048, MeasuredFreeMiB: 2048},
	})
	exec := &execute.Executor{Directory: dir, Leases: lease.New(), Recorder: &evaluate.Recorder{}}
	cardA := model.Placement{Node: "node-a", CardID: "card-a"}
	v1 := exec.Bind(model.Pod{ID: "victim-1", Slices: 1, MemoryMiB: 2048}, cardA, 10)
	v2 := exec.Bind(model.Pod{ID: "victim-2", Slices: 1, MemoryMiB: 2048}, cardA, 20)
	other := exec.Bind(model.Pod{ID: "other", Slices: 1, MemoryMiB: 1024}, model.Placement{Node: "node-a", CardID: "card-b"}, 30)
	card, _ := dir.Card("card-a")
	req := Request{
		Pod:  model.Pod{ID: "incoming", Slices: 1, MemoryMiB: 4096},
		Card: card,
		Victims: []Victim{
			{LeaseID: v1.ID, PodID: v1.PodID, CardID: "card-a", MemoryMiB: v1.MemoryMiB, Slices: v1.Slices},
			{LeaseID: v2.ID, PodID: v2.PodID, CardID: "card-a", MemoryMiB: v2.MemoryMiB, Slices: v2.Slices},
		},
		Gate: reconcileGate(0),
	}
	plan := Plan(req)
	if !plan.Feasible {
		t.Fatalf("plan not feasible: %+v", plan)
	}

	entered := make(chan struct{})
	release := make(chan struct{})
	hooks := ExecutionHooks{
		Bind: func(*execute.Tx, model.Pod, model.Placement, int64) model.Lease {
			close(entered)
			<-release
			return model.Lease{}
		},
	}
	done := make(chan error, 1)
	go func() {
		_, err := ExecuteWithHooks(exec, req, plan, cardA, 100, hooks)
		done <- err
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("transaction hook was not reached")
	}

	completed := make(chan bool, 1)
	go func() { completed <- exec.Complete(other.ID, 100) }()
	select {
	case <-completed:
		t.Fatal("concurrent Complete ran while the preemption transaction held the executor")
	case <-time.After(100 * time.Millisecond):
	}
	close(release)

	err := <-done
	var execErr *ExecutionError
	if !errors.As(err, &execErr) || !execErr.BindFailed || execErr.RollbackErr != nil {
		t.Fatalf("transaction error = %v, want bind failure with clean rollback", err)
	}
	if !<-completed {
		t.Fatal("concurrent Complete failed after the transaction released the executor")
	}
	for _, id := range []string{v1.ID, v2.ID} {
		restored, _ := exec.Leases.Get(id)
		if restored.State != model.LeaseActive {
			t.Fatalf("victim %s state = %s, want active", id, restored.State)
		}
	}
	finished, _ := exec.Leases.Get(other.ID)
	if finished.State != model.LeaseReleased {
		t.Fatalf("concurrent lease state = %s, want released; rollback overwrote lifecycle work", finished.State)
	}
	cardB, _ := dir.Card("card-b")
	if cardB.UsedSlices != 0 || cardB.DeclaredFreeMiB != 2048 || cardB.MeasuredFreeMiB != 2048 {
		t.Fatalf("card-b after concurrent completion = %+v", cardB)
	}
}
