package lease

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func readJournalBytes(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read journal: %v", err)
	}
	return data
}

func TestActivateWithCheckAtUsesSingleCommitClock(t *testing.T) {
	store, err := OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	created, _, err := store.ReserveWithOptions(
		model.Pod{ID: "pod-commit", Slices: 1, MemoryMiB: 1024},
		model.Placement{Node: "node-a", CardID: "card-a"},
		strictTestCard(), 1000, CreateOptions{RequestID: "reserve-commit"},
	)
	if err != nil {
		t.Fatal(err)
	}
	clockCalls := 0
	var checkClock int64
	active, replayed, err := store.ActivateWithCheckAt(created.ID, 1500, TransitionOptions{
		RequestID: "activate-commit",
		Now: func() int64 {
			clockCalls++
			return 2500
		},
	}, func(current model.Lease, leases []model.Lease, commitNow int64) error {
		checkClock = commitNow
		if current.ID != created.ID || current.State != model.LeasePending || len(leases) != 1 {
			return errUnexpectedCheckState
		}
		return nil
	})
	if err != nil {
		t.Fatalf("ActivateWithCheckAt: %v", err)
	}
	if replayed || active.State != model.LeaseActive {
		t.Fatalf("activated = %+v replayed=%v, want active", active, replayed)
	}
	if clockCalls != 1 {
		t.Fatalf("commit clock calls = %d, want 1", clockCalls)
	}
	if checkClock != 2500 {
		t.Fatalf("check commit clock = %d, want 2500", checkClock)
	}
	if active.ActivationMillis != 2500 || active.LastActiveMillis != 2500 {
		t.Fatalf("activation timestamps = %d/%d, want 2500/2500", active.ActivationMillis, active.LastActiveMillis)
	}
}

func TestActivateWithCheckAtRejectsAtCommitClockWithoutPersisting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	created, _, err := store.ReserveWithOptions(
		model.Pod{ID: "pod-commit-check", Slices: 1, MemoryMiB: 1024},
		model.Placement{Node: "node-a", CardID: "card-a"},
		strictTestCard(), 1000, CreateOptions{RequestID: "reserve-commit-check"},
	)
	if err != nil {
		t.Fatal(err)
	}
	beforeBytes := readJournalBytes(t, path)
	beforeRevision := store.Revision()
	reject := errors.New("stale at commit clock")
	clockCalls := 0
	checkCalls := 0
	_, _, err = store.ActivateWithCheckAt(created.ID, 1500, TransitionOptions{
		RequestID: "activate-commit-check",
		Now: func() int64 {
			clockCalls++
			return 3000
		},
	}, func(_ model.Lease, _ []model.Lease, commitNow int64) error {
		checkCalls++
		if commitNow != 3000 {
			t.Fatalf("check commitNow = %d, want 3000", commitNow)
		}
		return reject
	})
	if !errors.Is(err, reject) {
		t.Fatalf("ActivateWithCheckAt error = %v, want %v", err, reject)
	}
	if clockCalls != 1 || checkCalls != 1 {
		t.Fatalf("clock calls=%d check calls=%d, want 1/1", clockCalls, checkCalls)
	}
	current, ok := store.Manager().Get(created.ID)
	if !ok || current.State != model.LeasePending || current.ActivationMillis != 0 {
		t.Fatalf("lease after rejected commit check = %+v ok=%v, want pending", current, ok)
	}
	if store.Revision() != beforeRevision {
		t.Fatalf("revision after rejected commit check = %d, want %d", store.Revision(), beforeRevision)
	}
	if afterBytes := readJournalBytes(t, path); string(afterBytes) != string(beforeBytes) {
		t.Fatal("rejected commit check rewrote the journal")
	}
}

func TestActivateWithOptionsCommitClockRejectsScheduledAndHardEnd(t *testing.T) {
	cases := []struct {
		name           string
		scheduledStart int64
		scheduledEnd   int64
		hardEnd        int64
		commitNow      int64
	}{
		{name: "scheduled end", scheduledStart: 1000, scheduledEnd: 2000, commitNow: 2000},
		{name: "hard end", hardEnd: 2500, commitNow: 2500},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "leases.json")
			store, err := OpenStore(path)
			if err != nil {
				t.Fatal(err)
			}
			created, _, err := store.ReserveWithOptions(
				model.Pod{ID: "pod-window-commit", Slices: 1, MemoryMiB: 1024},
				model.Placement{Node: "node-a", CardID: "card-a"},
				strictTestCard(), 1000, CreateOptions{
					RequestID:            "reserve-window-commit",
					ScheduledStartMillis: tc.scheduledStart,
					ScheduledEndMillis:   tc.scheduledEnd,
					HardEndMillis:        tc.hardEnd,
				},
			)
			if err != nil {
				t.Fatal(err)
			}
			beforeBytes := readJournalBytes(t, path)
			beforeRevision := store.Revision()
			_, _, err = store.ActivateWithOptions(created.ID, 1500, TransitionOptions{
				RequestID:               "activate-window-commit",
				EnforceActivationWindow: true,
				Now:                     func() int64 { return tc.commitNow },
			})
			if !errors.Is(err, ErrAfterWindow) {
				t.Fatalf("ActivateWithOptions error = %v, want ErrAfterWindow", err)
			}
			current, ok := store.Manager().Get(created.ID)
			if !ok || current.State != model.LeasePending || current.ActivationMillis != 0 {
				t.Fatalf("lease after rejected window = %+v ok=%v, want pending", current, ok)
			}
			if store.Revision() != beforeRevision {
				t.Fatalf("revision after rejected window = %d, want %d", store.Revision(), beforeRevision)
			}
			if afterBytes := readJournalBytes(t, path); string(afterBytes) != string(beforeBytes) {
				t.Fatal("rejected window activation rewrote the journal")
			}
		})
	}
}

func TestActivationRejectsNegativeCommitClock(t *testing.T) {
	store, err := OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	created, _, err := store.ReserveWithOptions(
		model.Pod{ID: "pod-negative-clock", Slices: 1, MemoryMiB: 1024},
		model.Placement{Node: "node-a", CardID: "card-a"},
		strictTestCard(), 1000, CreateOptions{RequestID: "reserve-negative-clock"},
	)
	if err != nil {
		t.Fatal(err)
	}
	checkCalls := 0
	_, _, err = store.ActivateWithCheckAt(created.ID, 1500, TransitionOptions{
		RequestID: "activate-negative-clock",
		Now:       func() int64 { return -1 },
	}, func(model.Lease, []model.Lease, int64) error {
		checkCalls++
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "commit clock") {
		t.Fatalf("negative commit clock error = %v, want commit clock rejection", err)
	}
	if checkCalls != 0 {
		t.Fatalf("check ran despite negative commit clock: calls=%d", checkCalls)
	}
	current, ok := store.Manager().Get(created.ID)
	if !ok || current.State != model.LeasePending {
		t.Fatalf("lease after negative commit clock = %+v ok=%v, want pending", current, ok)
	}
}

func TestActivateReplaySkipsCommitClockAndCheck(t *testing.T) {
	store, err := OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	created, _, err := store.ReserveWithOptions(
		model.Pod{ID: "pod-replay-commit", Slices: 1, MemoryMiB: 1024},
		model.Placement{Node: "node-a", CardID: "card-a"},
		strictTestCard(), 1000, CreateOptions{
			RequestID:            "reserve-replay-commit",
			ScheduledStartMillis: 1000,
			ScheduledEndMillis:   2000,
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	first, replayed, err := store.ActivateWithCheckAt(created.ID, 1500, TransitionOptions{
		RequestID:               "activate-replay-commit",
		EnforceActivationWindow: true,
		Now:                     func() int64 { return 1500 },
	}, func(model.Lease, []model.Lease, int64) error { return nil })
	if err != nil || replayed || first.State != model.LeaseActive || first.ActivationMillis != 1500 {
		t.Fatalf("first activation = %+v replayed=%v err=%v", first, replayed, err)
	}
	revision := store.Revision()
	clockCalls := 0
	checkCalls := 0
	replay, replayed, err := store.ActivateWithCheckAt(created.ID, 1500, TransitionOptions{
		RequestID:               "activate-replay-commit",
		EnforceActivationWindow: true,
		Now: func() int64 {
			clockCalls++
			return 5000
		},
	}, func(model.Lease, []model.Lease, int64) error {
		checkCalls++
		return errors.New("replay ran activation check")
	})
	if err != nil || !replayed {
		t.Fatalf("replay = %+v replayed=%v err=%v", replay, replayed, err)
	}
	if replay.ID != created.ID || replay.State != model.LeaseActive || replay.ActivationMillis != 1500 {
		t.Fatalf("replayed lease = %+v, want original active lease at 1500", replay)
	}
	if clockCalls != 0 {
		t.Fatalf("replay sampled commit clock %d times, want 0", clockCalls)
	}
	if checkCalls != 0 {
		t.Fatalf("replay ran activation check %d times, want 0", checkCalls)
	}
	if store.Revision() != revision {
		t.Fatalf("replay revision = %d, want %d", store.Revision(), revision)
	}
}
