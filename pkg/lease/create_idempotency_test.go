package lease

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestCreateReplayChecksOperationAndPodMetadata(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096}
	placement := model.Placement{Node: "node-a", CardID: "card-a"}
	pod := model.Pod{
		ID: "pod-idem", Slices: 1, MemoryMiB: 1024, Tenant: "team-a",
		Priority: 3, DeadlineMillis: 5000,
	}
	opts := CreateOptions{RequestID: "req-1"}
	created, replayed, err := store.AdmitWithOptions(pod, placement, card, 1000, opts)
	if err != nil || replayed {
		t.Fatalf("first admit = %+v, replayed=%v, err=%v", created, replayed, err)
	}
	if created.CreateKind != "admit" || created.Priority != 3 || created.DeadlineMillis != 5000 {
		t.Fatalf("stored create metadata = %+v", created)
	}
	replay, replayed, err := store.AdmitWithOptions(pod, placement, card, 1100, opts)
	if err != nil || !replayed || replay.ID != created.ID {
		t.Fatalf("identical admit replay = %+v, replayed=%v, err=%v", replay, replayed, err)
	}
	changedPriority := pod
	changedPriority.Priority = 4
	if _, _, err := store.AdmitWithOptions(changedPriority, placement, card, 1200, opts); !errors.Is(err, ErrConflict) {
		t.Fatalf("changed priority replay err = %v, want ErrConflict", err)
	}
	changedDeadline := pod
	changedDeadline.DeadlineMillis = 6000
	if _, _, err := store.AdmitWithOptions(changedDeadline, placement, card, 1200, opts); !errors.Is(err, ErrConflict) {
		t.Fatalf("changed deadline replay err = %v, want ErrConflict", err)
	}
	if _, _, err := store.ReserveWithOptions(pod, placement, card, 1200, opts); !errors.Is(err, ErrConflict) {
		t.Fatalf("reserve replay of admit id err = %v, want ErrConflict", err)
	}

	reservePod := model.Pod{ID: "pod-reserve", Slices: 1, MemoryMiB: 1024, Tenant: "team-a"}
	reserveOpts := CreateOptions{RequestID: "req-2"}
	reserved, replayed, err := store.ReserveWithOptions(reservePod, placement, card, 1300, reserveOpts)
	if err != nil || replayed || reserved.CreateKind != "reserve" {
		t.Fatalf("first reserve = %+v, replayed=%v, err=%v", reserved, replayed, err)
	}
	if _, _, err := store.AdmitWithOptions(reservePod, placement, card, 1400, reserveOpts); !errors.Is(err, ErrConflict) {
		t.Fatalf("admit replay of reserve id err = %v, want ErrConflict", err)
	}
	reopened, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	persisted, ok := reopened.Manager().Get(created.ID)
	if !ok || persisted.CreateKind != "admit" || persisted.Priority != 3 || persisted.DeadlineMillis != 5000 {
		t.Fatalf("persisted create metadata = %+v, ok=%v", persisted, ok)
	}
}

func TestLegacyJournalReplayStillWorks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	legacy := journalFile{
		Version:  1,
		Revision: 1,
		NextSeq:  1,
		Leases: []model.Lease{{
			ID: "lease-1", PodID: "pod-legacy",
			Placement: model.Placement{Node: "node-a", CardID: "card-a"},
			State:     model.LeaseActive, StartMillis: 1000, LastActiveMillis: 1000,
			MemoryMiB: 1024, Slices: 1, Tenant: "team-a", RequestID: "legacy-req",
		}},
	}
	data, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096}
	placement := model.Placement{Node: "node-a", CardID: "card-a"}
	pod := model.Pod{ID: "pod-legacy", Slices: 1, MemoryMiB: 1024, Tenant: "team-a", Priority: 7, DeadlineMillis: 9000}
	replayedLease, replayed, err := store.AdmitWithOptions(pod, placement, card, 2000, CreateOptions{RequestID: "legacy-req"})
	if err != nil || !replayed || replayedLease.ID != "lease-1" {
		t.Fatalf("legacy replay = %+v, replayed=%v, err=%v", replayedLease, replayed, err)
	}
}

func TestOpenStoreRejectsUnknownCreateKind(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	file := journalFile{
		Version: 1,
		Leases: []model.Lease{{
			ID: "lease-1", PodID: "pod-1",
			Placement: model.Placement{Node: "node-a", CardID: "card-a"},
			State:     model.LeaseActive, StartMillis: 1, LastActiveMillis: 1,
			MemoryMiB: 1, Slices: 1, CreateKind: "bogus",
		}},
	}
	data, err := json.Marshal(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenStore(path); err == nil {
		t.Fatal("OpenStore accepted an unknown create_kind")
	}
}
