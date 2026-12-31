package lease

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func selectionTestCard() model.Card {
	return model.Card{
		ID: "card-a", Node: "node-a", Form: model.FormTimeSlice,
		SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192,
		MeasuredFreeMiB: 8192, MeasuredUsedMiB: 0, MeasuredAtMillis: 1000,
	}
}

func TestReserveSelectionWithOptionsCreatesPendingLeaseAndReplays(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	pod := model.Pod{ID: "ns/pod-a", Slices: 1, MemoryMiB: 1024}
	selection := Selection{
		Placement: model.Placement{Node: "node-a", CardID: "card-a"},
		Card:      selectionTestCard(),
		DeviceID:  "node-a/gpu-0",
	}
	calls := 0
	selectAt := func(leases []model.Lease, commitNow int64) (Selection, error) {
		calls++
		if commitNow != 1000 {
			t.Fatalf("commitNow = %d, want 1000", commitNow)
		}
		if len(leases) != 0 {
			t.Fatalf("initial selection sees leases = %+v, want none", leases)
		}
		return selection, nil
	}
	opts := SelectionOptions{
		CreateOptions: CreateOptions{
			RequestID: "request-1", Caller: "controller", ClaimID: "ns/claim-a",
			AllocationID: "allocation-1", Source: "multicard-dra",
		},
		SelectAt: selectAt,
	}
	created, replayed, err := store.ReserveSelectionWithOptions(pod, 1000, opts)
	if err != nil {
		t.Fatalf("ReserveSelectionWithOptions: %v", err)
	}
	if replayed || created.ID != "lease-1" || created.State != model.LeasePending ||
		created.Placement != selection.Placement || created.DeviceID != "node-a/gpu-0" ||
		created.ClaimID != "ns/claim-a" || created.AllocationID != "allocation-1" ||
		created.Source != "multicard-dra" || calls != 1 {
		t.Fatalf("created = %+v replayed=%v calls=%d", created, replayed, calls)
	}
	if len(created.TransitionHistory) != 1 || created.TransitionHistory[0].Operation != "reserve" ||
		created.TransitionHistory[0].ToState != model.LeasePending {
		t.Fatalf("transition history = %+v, want one reserve creation", created.TransitionHistory)
	}

	revision := store.Revision()
	byAllocation := opts
	byAllocation.RequestID = "different-request-id"
	replay, replayed, err := store.ReserveSelectionWithOptions(pod, 2000, byAllocation)
	if err != nil {
		t.Fatalf("allocation replay: %v", err)
	}
	if !replayed || replay.ID != created.ID || calls != 1 || store.Revision() != revision {
		t.Fatalf("allocation replay = %+v replayed=%v calls=%d revision=%d", replay, replayed, calls, store.Revision())
	}

	conflictPod := model.Pod{ID: "ns/pod-other", Slices: 1, MemoryMiB: 1024}
	if _, _, err := store.ReserveSelectionWithOptions(conflictPod, 2000, opts); !errors.Is(err, ErrConflict) {
		t.Fatalf("payload conflict error = %v, want ErrConflict", err)
	}
	foreign := opts
	foreign.Caller = "other-controller"
	if _, _, err := store.ReserveSelectionWithOptions(pod, 2000, foreign); !errors.Is(err, ErrForbidden) {
		t.Fatalf("foreign caller error = %v, want ErrForbidden", err)
	}
	if store.Revision() != revision || calls != 1 {
		t.Fatalf("rejected replays changed revision=%d calls=%d", store.Revision(), calls)
	}

	// A restarted store replays the original lease without running selection,
	// even when the callback would fail.
	reopened, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	restartedCalls := 0
	restartedOpts := opts
	restartedOpts.SelectAt = func([]model.Lease, int64) (Selection, error) {
		restartedCalls++
		return Selection{}, errors.New("selection must not run on replay")
	}
	restarted, replayed, err := reopened.ReserveSelectionWithOptions(pod, 3000, restartedOpts)
	if err != nil {
		t.Fatalf("restart replay: %v", err)
	}
	if !replayed || restarted.ID != created.ID || restartedCalls != 0 {
		t.Fatalf("restart replay = %+v replayed=%v selectionCalls=%d", restarted, replayed, restartedCalls)
	}
	live, err := reopened.LiveLeases()
	if err != nil {
		t.Fatal(err)
	}
	if len(live) != 1 || live[0].ID != created.ID {
		t.Fatalf("restarted live leases = %+v, want original pending lease", live)
	}
}

func TestReserveSelectionWithOptionsReplaysTerminalLeaseWithoutReselecting(t *testing.T) {
	store, err := OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	pod := model.Pod{ID: "ns/pod-terminal", Slices: 1, MemoryMiB: 1024}
	selection := Selection{
		Placement: model.Placement{Node: "node-a", CardID: "card-a"},
		Card:      selectionTestCard(),
		DeviceID:  "node-a/gpu-0",
	}
	opts := SelectionOptions{
		CreateOptions: CreateOptions{
			RequestID: "request-terminal", Caller: "controller", ClaimID: "ns/claim-terminal",
			AllocationID: "allocation-terminal", Source: "multicard-dra",
		},
		SelectAt: func([]model.Lease, int64) (Selection, error) { return selection, nil },
	}
	created, _, err := store.ReserveSelectionWithOptions(pod, 1000, opts)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.UnreserveWithOptions(created.ID, 1100, TransitionOptions{Caller: "controller"}); err != nil {
		t.Fatalf("unreserve: %v", err)
	}
	calls := 0
	opts.SelectAt = func([]model.Lease, int64) (Selection, error) {
		calls++
		return selection, nil
	}
	replayed, replay, err := store.ReserveSelectionWithOptions(pod, 1200, opts)
	if err != nil {
		t.Fatalf("terminal replay: %v", err)
	}
	if !replay || replayed.ID != created.ID || replayed.State != model.LeaseFailed || calls != 0 {
		t.Fatalf("terminal replay = %+v replay=%v calls=%d", replayed, replay, calls)
	}
	if leases := store.Manager().List(); len(leases) != 1 {
		t.Fatalf("leases after terminal replay = %+v, want only the original", leases)
	}
}

func TestReserveSelectionReplacesTerminalLeaseWithFreshRequestID(t *testing.T) {
	store, err := OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	pod := model.Pod{ID: "ns/pod-successor", Slices: 1, MemoryMiB: 1024}
	selection := Selection{
		Placement: model.Placement{Node: "node-a", CardID: "card-a"},
		Card:      selectionTestCard(),
		DeviceID:  "node-a/gpu-0",
	}
	opts := SelectionOptions{
		CreateOptions: CreateOptions{
			RequestID: "request-original", Caller: "controller", ClaimID: "ns/claim-successor",
			AllocationID: "allocation-successor", Source: "multicard-dra",
		},
		SelectAt: func([]model.Lease, int64) (Selection, error) { return selection, nil },
	}
	created, _, err := store.ReserveSelectionWithOptions(pod, 1000, opts)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.UnreserveWithOptions(created.ID, 1100, TransitionOptions{Caller: "controller"}); err != nil {
		t.Fatalf("unreserve: %v", err)
	}
	calls := 0
	opts.RequestID = "request-successor"
	opts.SelectAt = func(leases []model.Lease, _ int64) (Selection, error) {
		calls++
		for _, lease := range leases {
			if lease.State == model.LeasePending && lease.Placement.CardID == "card-a" {
				t.Fatalf("replacement selection saw live card lease %+v", lease)
			}
		}
		return selection, nil
	}
	successor, replay, err := store.ReserveSelectionWithOptions(pod, 1300, opts)
	if err != nil {
		t.Fatalf("terminal replacement: %v", err)
	}
	if replay || successor.ID == created.ID || successor.State != model.LeasePending || calls != 1 {
		t.Fatalf("terminal replacement = %+v replay=%v calls=%d, want new pending lease", successor, replay, calls)
	}
	leases := store.Manager().List()
	if len(leases) != 2 {
		t.Fatalf("leases after terminal replacement = %+v, want terminal predecessor plus live successor", leases)
	}
	// Replaying the original request ID after a successor exists returns the
	// live successor instead of conflicting with the terminal predecessor.
	old := opts
	old.RequestID = "request-original"
	replayed, replay, err := store.ReserveSelectionWithOptions(pod, 1400, old)
	if err != nil {
		t.Fatalf("original request replay after successor: %v", err)
	}
	if !replay || replayed.ID != successor.ID || replayed.State != model.LeasePending || calls != 1 {
		t.Fatalf("original replay = %+v replay=%v calls=%d, want live successor", replayed, replay, calls)
	}
}

func TestReserveSelectionWithOptionsRejectsInvalidSelection(t *testing.T) {
	store, err := OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	pod := model.Pod{ID: "ns/pod-invalid", Slices: 1, MemoryMiB: 1024}
	cases := map[string]Selection{
		"missing device":     {Placement: model.Placement{Node: "node-a", CardID: "card-a"}, Card: selectionTestCard()},
		"bare device":        {Placement: model.Placement{Node: "node-a", CardID: "card-a"}, Card: selectionTestCard(), DeviceID: "gpu-0"},
		"missing card":       {Placement: model.Placement{Node: "node-a", CardID: "card-a"}, DeviceID: "node-a/gpu-0"},
		"placement mismatch": {Placement: model.Placement{Node: "node-a", CardID: "card-b"}, Card: selectionTestCard(), DeviceID: "node-a/gpu-0"},
		"node mismatch":      {Placement: model.Placement{Node: "node-b", CardID: "card-a"}, Card: selectionTestCard(), DeviceID: "node-a/gpu-0"},
	}
	for name, selection := range cases {
		t.Run(name, func(t *testing.T) {
			_, _, err := store.ReserveSelectionWithOptions(pod, 1000, SelectionOptions{
				CreateOptions: CreateOptions{RequestID: "request-" + name, AllocationID: "allocation-" + name},
				SelectAt:      func([]model.Lease, int64) (Selection, error) { return selection, nil },
			})
			if !errors.Is(err, ErrInvalidCreate) {
				t.Fatalf("error = %v, want ErrInvalidCreate", err)
			}
		})
	}
	if leases := store.Manager().List(); len(leases) != 0 || store.Revision() != 0 {
		t.Fatalf("invalid selection mutated store: leases=%+v revision=%d", leases, store.Revision())
	}
}
