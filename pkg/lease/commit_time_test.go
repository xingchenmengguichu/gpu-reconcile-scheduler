package lease

import (
	"path/filepath"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestCreateUsesCommitClockForIdempotentCreateCallback(t *testing.T) {
	store, err := OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096}
	pod := model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 1024}
	placement := model.Placement{Node: "node-a", CardID: "card-a"}
	var seen []int64
	created, replayed, err := store.ReserveWithOptions(
		pod, placement, card, 1000,
		CreateOptions{
			RequestID: "req-1",
			Caller:    "caller-a",
			Now:       func() int64 { return 2500 },
			CheckAt: func(_ []model.Lease, commitNow int64) error {
				seen = append(seen, commitNow)
				return nil
			},
		},
	)
	if err != nil {
		t.Fatalf("ReserveWithOptions: %v", err)
	}
	if replayed {
		t.Fatal("first create unexpectedly replayed")
	}
	if len(seen) != 1 || seen[0] != 2500 {
		t.Fatalf("CheckAt clocks = %v, want [2500]", seen)
	}
	if created.StartMillis != 2500 || created.LastActiveMillis != 2500 {
		t.Fatalf("lease timestamps = start %d last %d, want 2500/2500", created.StartMillis, created.LastActiveMillis)
	}
	if created.ActivationMillis != 0 {
		t.Fatalf("pending lease activation = %d, want 0", created.ActivationMillis)
	}

	// A replay returns the committed lease without re-running the create
	// callback or the commit clock.
	replayedLease, replayed, err := store.ReserveWithOptions(
		pod, placement, card, 9999,
		CreateOptions{
			RequestID: "req-1",
			Caller:    "caller-a",
			Now:       func() int64 { return 9999 },
			CheckAt: func(_ []model.Lease, _ int64) error {
				t.Fatal("replay re-ran CheckAt")
				return nil
			},
		},
	)
	if err != nil {
		t.Fatalf("replay ReserveWithOptions: %v", err)
	}
	if !replayed || replayedLease.ID != created.ID || replayedLease.StartMillis != 2500 {
		t.Fatalf("replay = %+v replayed=%v, want original lease %q at 2500", replayedLease, replayed, created.ID)
	}
}

func TestCreateRejectsConflictingCallbacksAndNegativeCommitClock(t *testing.T) {
	store, err := OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096}
	pod := model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 1024}
	placement := model.Placement{Node: "node-a", CardID: "card-a"}
	if _, _, err := store.AdmitWithOptions(pod, placement, card, 1000, CreateOptions{
		Check:   func([]model.Lease) error { return nil },
		CheckAt: func([]model.Lease, int64) error { return nil },
	}); err == nil {
		t.Fatal("AdmitWithOptions accepted both Check and CheckAt")
	}
	if _, _, err := store.AdmitWithOptions(pod, placement, card, 1000, CreateOptions{
		Now: func() int64 { return -1 },
	}); err == nil {
		t.Fatal("AdmitWithOptions accepted a negative commit clock")
	}
	if len(store.Manager().List()) != 0 {
		t.Fatalf("failed creates left leases: %+v", store.Manager().List())
	}
}
