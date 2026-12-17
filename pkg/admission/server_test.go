package admission

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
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

func TestRunCancelsCleanly(t *testing.T) {
	dir := t.TempDir()
	store, err := lease.OpenStore(filepath.Join(dir, "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	snapshot := filepath.Join(dir, "snapshot.json")
	writeSnapshot(t, snapshot, 1000, snapshotCard("card-a", "node-a"))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, ServerOptions{
			Addr:     "127.0.0.1:0",
			Store:    store,
			Gate:     reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
			Cards:    SnapshotCardSource{Path: snapshot},
			Interval: time.Hour,
			Now:      func() int64 { return 1500 },
		})
	}()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run returned %v after cancel, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not shut down within 5s")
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
