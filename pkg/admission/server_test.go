package admission

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestServerMaintainZeroIdleDisablesReclaim(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := lease.OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 2, MemoryMiB: 2048}
	if _, err := store.Admit(model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 1024},
		model.Placement{Node: "node-a", CardID: "card-a"}, card, 1000); err != nil {
		t.Fatal(err)
	}
	opts := ServerOptions{Store: store, IdleAfterMillis: 0}
	if err := opts.maintain(100000); err != nil {
		t.Fatal(err)
	}
	snap, err := store.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Leases) != 1 || snap.Leases[0].State != model.LeaseActive {
		t.Fatalf("zero idle-after expired a lease: %+v", snap.Leases)
	}
	opts.IdleAfterMillis = 1000
	if err := opts.maintain(100000); err != nil {
		t.Fatal(err)
	}
	snap, err = store.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Leases) != 1 || snap.Leases[0].State != model.LeaseExpired {
		t.Fatalf("positive idle-after did not expire the lease: %+v", snap.Leases)
	}
}

func TestRunRejectsStoreWithoutJournalPath(t *testing.T) {
	store, err := lease.OpenStore("")
	if err != nil {
		t.Fatal(err)
	}
	err = Run(context.Background(), ServerOptions{
		Store:             store,
		Interval:          time.Second,
		AllowRequestCards: true,
	})
	if err == nil {
		t.Fatal("Run accepted a store without a journal path")
	}
}
