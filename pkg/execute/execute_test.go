package execute

import (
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
