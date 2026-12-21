package execute

import (
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func assertNoCapacityChange(t *testing.T, exec *Executor, dir interface {
	Card(string) (model.Card, bool)
}) {
	t.Helper()
	card, _ := dir.Card("card-0")
	if card.UsedSlices != 0 || card.DeclaredFreeMiB != 8192 || card.MeasuredFreeMiB != 8192 || card.MeasuredUsedMiB != 0 {
		t.Fatalf("invalid bind mutated directory: %+v", card)
	}
	if leases := exec.Leases.List(); len(leases) != 0 {
		t.Fatalf("invalid bind created leases: %+v", leases)
	}
	m := exec.Recorder.Metrics()
	if m.Admitted != 0 || m.Reclaimed != 0 || m.Rejected != 0 {
		t.Fatalf("invalid bind changed metrics: %+v", m)
	}
	if events := exec.Recorder.Events(); len(events) != 0 {
		t.Fatalf("invalid bind recorded events: %+v", events)
	}
}

func invalidPods() map[string]model.Pod {
	return map[string]model.Pod{
		"empty id":          {ID: "", Slices: 1, MemoryMiB: 1024},
		"negative prio":     {ID: "pod-0", Slices: 1, MemoryMiB: 1024, Priority: -1},
		"negative deadline": {ID: "pod-0", Slices: 1, MemoryMiB: 1024, DeadlineMillis: -1},
	}
}

func TestBindRejectsInvalidPodWithoutLeakingCapacity(t *testing.T) {
	placement := model.Placement{Node: "node-0", CardID: "card-0"}
	for name, pod := range invalidPods() {
		t.Run(name, func(t *testing.T) {
			exec, _ := newExecutor()
			if l := exec.Bind(pod, placement, 1000); l.ID != "" {
				t.Fatalf("Bind accepted invalid pod: %+v", l)
			}
			assertNoCapacityChange(t, exec, exec.Directory)
			// A valid bind afterwards must still see the full capacity.
			valid := exec.Bind(model.Pod{ID: "pod-valid", Slices: 1, MemoryMiB: 1024}, placement, 1000)
			if valid.ID == "" {
				t.Fatal("valid bind failed after rejected bind")
			}
		})
	}
}

func TestReserveRejectsInvalidPodWithoutLeakingCapacity(t *testing.T) {
	placement := model.Placement{Node: "node-0", CardID: "card-0"}
	for name, pod := range invalidPods() {
		t.Run(name, func(t *testing.T) {
			exec, _ := newExecutor()
			if l := exec.Reserve(pod, placement, 1000); l.ID != "" {
				t.Fatalf("Reserve accepted invalid pod: %+v", l)
			}
			assertNoCapacityChange(t, exec, exec.Directory)
			valid := exec.Reserve(model.Pod{ID: "pod-valid", Slices: 1, MemoryMiB: 1024}, placement, 1000)
			if valid.ID == "" {
				t.Fatal("valid reserve failed after rejected reserve")
			}
		})
	}
}

func TestTxBindRejectsInvalidPodWithoutLeakingCapacity(t *testing.T) {
	placement := model.Placement{Node: "node-0", CardID: "card-0"}
	for name, pod := range invalidPods() {
		t.Run(name, func(t *testing.T) {
			exec, _ := newExecutor()
			err := exec.WithTransaction(func(tx *Tx) error {
				if l := tx.Bind(pod, placement, 1000); l.ID != "" {
					t.Fatalf("Tx.Bind accepted invalid pod: %+v", l)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			assertNoCapacityChange(t, exec, exec.Directory)
			// A later transaction must still see the full capacity.
			err = exec.WithTransaction(func(tx *Tx) error {
				if l := tx.Bind(model.Pod{ID: "pod-valid", Slices: 1, MemoryMiB: 1024}, placement, 1000); l.ID == "" {
					t.Fatal("valid Tx.Bind failed after rejected bind")
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestTxReserveRejectsInvalidPodWithoutLeakingCapacity(t *testing.T) {
	placement := model.Placement{Node: "node-0", CardID: "card-0"}
	for name, pod := range invalidPods() {
		t.Run(name, func(t *testing.T) {
			exec, _ := newExecutor()
			err := exec.WithTransaction(func(tx *Tx) error {
				if l := tx.Reserve(pod, placement, 1000); l.ID != "" {
					t.Fatalf("Tx.Reserve accepted invalid pod: %+v", l)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			assertNoCapacityChange(t, exec, exec.Directory)
			err = exec.WithTransaction(func(tx *Tx) error {
				if l := tx.Reserve(model.Pod{ID: "pod-valid", Slices: 1, MemoryMiB: 1024}, placement, 1000); l.ID == "" {
					t.Fatal("valid Tx.Reserve failed after rejected reserve")
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if events := exec.Recorder.Events(); len(events) != 1 || events[0].Kind != "reserve" {
				t.Fatalf("committed Tx.Reserve events = %+v, want one reserve event", events)
			}
		})
	}
}
