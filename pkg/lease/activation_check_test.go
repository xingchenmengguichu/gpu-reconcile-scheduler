package lease

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestActivateWithCheckRunsCheckUnderWriterLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	card := strictTestCard()
	card.ID = "card-a"
	placement := model.Placement{Node: "node-a", CardID: "card-a"}
	created, err := store.Reserve(
		model.Pod{ID: "pod-activation-lock", Slices: 1, MemoryMiB: 1024},
		placement, card, 1000,
	)
	if err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{})
	proceed := make(chan struct{})
	activationErr := make(chan error, 1)
	go func() {
		_, _, err := store.ActivateWithCheck(created.ID, 1100, TransitionOptions{}, func(current model.Lease, leases []model.Lease) error {
			close(entered)
			<-proceed
			if current.ID != created.ID || len(leases) != 1 {
				return errUnexpectedCheckState
			}
			return nil
		})
		activationErr <- err
	}()
	<-entered

	otherCard := model.Card{ID: "card-b", Node: "node-a", SliceCount: 4, MemoryMiB: 4096}
	otherPlacement := model.Placement{Node: "node-a", CardID: "card-b"}
	writerErr := make(chan error, 1)
	go func() {
		other, err := OpenStore(path)
		if err != nil {
			writerErr <- err
			return
		}
		_, err = other.Reserve(
			model.Pod{ID: "pod-other-writer", Slices: 1, MemoryMiB: 1024},
			otherPlacement, otherCard, 1200,
		)
		writerErr <- err
	}()
	select {
	case err := <-writerErr:
		t.Fatalf("second writer completed while activation check held the writer lock: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(proceed)
	if err := <-activationErr; err != nil {
		t.Fatalf("activate with check: %v", err)
	}
	if err := <-writerErr; err != nil {
		t.Fatalf("second writer after activation: %v", err)
	}
}

var errUnexpectedCheckState = &checkStateError{}

type checkStateError struct{}

func (*checkStateError) Error() string { return "unexpected activation check state" }
