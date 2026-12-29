package lease

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func strictTestCard() model.Card {
	return model.Card{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096, DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096}
}

func TestTerminalEvidenceBoundsAgainstLeaseLifetime(t *testing.T) {
	m := New()
	placement := model.Placement{Node: "node-a", CardID: "card-a"}
	active := m.Acquire(model.Pod{ID: "pod-bounds", Slices: 1, MemoryMiB: 1024}, placement, 1000)
	if active.ID == "" {
		t.Fatal("fixture acquire failed")
	}
	incomplete := TerminalEvidence{PodGone: true, ObservedAtMillis: 1500}
	if _, err := m.ClaimWithEvidence(active.ID, []model.LeaseState{model.LeaseActive}, model.LeaseReleased, 2000, incomplete); !errors.Is(err, ErrTerminalEvidenceRequired) {
		t.Fatalf("incomplete evidence error = %v, want ErrTerminalEvidenceRequired", err)
	}
	if _, err := m.ClaimWithEvidence(active.ID, []model.LeaseState{model.LeaseActive}, model.LeaseReleased, 2000, TerminalEvidence{
		PodGone: true, DeviceReleased: true, ObservedAtMillis: 1500,
	}); !errors.Is(err, ErrTerminalEvidenceRequired) {
		t.Fatalf("v1 evidence error = %v, want ErrTerminalEvidenceRequired", err)
	}
	for _, observed := range []int64{999, -1} {
		if _, err := m.ClaimWithEvidence(active.ID, []model.LeaseState{model.LeaseActive}, model.LeaseReleased, 2000, TerminalEvidence{
			PodGone: true, DeviceReleased: true,
			ObservedAtMillis: observed, PodGoneAtMillis: observed, DeviceReleasedAtMillis: observed,
		}); !errors.Is(err, ErrInvalidTerminalEvidence) {
			t.Fatalf("observed=%d error = %v, want ErrInvalidTerminalEvidence", observed, err)
		}
	}
	valid := TerminalEvidence{
		PodGone: true, DeviceReleased: true,
		ObservedAtMillis: 1000, PodGoneAtMillis: 1000, DeviceReleasedAtMillis: 1000,
	}
	released, err := m.ClaimWithEvidence(active.ID, []model.LeaseState{model.LeaseActive}, model.LeaseReleased, 2000, valid)
	if err != nil || released.State != model.LeaseReleased {
		t.Fatalf("valid evidence claim = %+v err=%v", released, err)
	}
}

func TestStorePersistsTerminalEvidencePolicyAcrossReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetRequireTerminalEvidence(true); err != nil {
		t.Fatal(err)
	}
	created, err := store.Admit(
		model.Pod{ID: "pod-policy", Slices: 1, MemoryMiB: 1024},
		model.Placement{Node: "node-a", CardID: "card-a"},
		strictTestCard(), 1000,
	)
	if err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reopened.RequireTerminalEvidence() {
		t.Fatal("strict terminal evidence policy was not restored from journal")
	}
	if _, err := reopened.Complete(created.ID, 2000); !errors.Is(err, ErrTerminalEvidenceRequired) {
		t.Fatalf("reopened strict Complete error = %v, want ErrTerminalEvidenceRequired", err)
	}
	if _, err := reopened.CompleteWithEvidence(created.ID, 2000, TerminalEvidence{
		PodGone: true, DeviceReleased: true,
		ObservedAtMillis: 1500, PodGoneAtMillis: 1400, DeviceReleasedAtMillis: 1500,
	}); err != nil {
		t.Fatalf("reopened strict complete with evidence: %v", err)
	}
}

func TestStoreActivationWindowStrictAndLegacy(t *testing.T) {
	for _, tc := range []struct {
		name      string
		enforce   bool
		wantError bool
	}{
		{name: "legacy after end", enforce: false},
		{name: "strict after end", enforce: true, wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, err := OpenStore(filepath.Join(t.TempDir(), "leases.json"))
			if err != nil {
				t.Fatal(err)
			}
			created, _, err := store.ReserveWithOptions(
				model.Pod{ID: "pod-window", Slices: 1, MemoryMiB: 1024},
				model.Placement{Node: "node-a", CardID: "card-a"},
				strictTestCard(), 1000, CreateOptions{
					RequestID: "reserve-window", ScheduledStartMillis: 1000, ScheduledEndMillis: 2000,
				},
			)
			if err != nil {
				t.Fatal(err)
			}
			activated, _, err := store.ActivateWithOptions(created.ID, 3000, TransitionOptions{
				RequestID: "activate-window", EnforceActivationWindow: tc.enforce,
			})
			if tc.wantError {
				if !errors.Is(err, ErrAfterWindow) {
					t.Fatalf("strict activate error = %v, want ErrAfterWindow", err)
				}
				current, ok := store.Manager().Get(created.ID)
				if !ok || current.State != model.LeasePending {
					t.Fatalf("rejected activation mutated lease = %+v ok=%v", current, ok)
				}
				return
			}
			if err != nil || activated.State != model.LeaseActive {
				t.Fatalf("legacy activate = %+v err=%v, want active", activated, err)
			}
		})
	}
}

type eagerUnknownBackend struct {
	*fakeSnapshotBackend
}

func (b *eagerUnknownBackend) CompareAndSwap(expected int64, data []byte) (int64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.fenced {
		return 0, ErrFenced
	}
	if expected != b.rev {
		return 0, ErrStaleRevision
	}
	b.data = append([]byte(nil), data...)
	b.exists = true
	b.rev++
	return 0, ErrOutcomeUnknown
}

func TestUnknownOutcomeAfterCommitReconcilesBackendState(t *testing.T) {
	backend := &eagerUnknownBackend{fakeSnapshotBackend: &fakeSnapshotBackend{}}
	store, err := OpenStoreWithBackend(backend)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = store.AdmitWithOptions(
		model.Pod{ID: "pod-unknown", Slices: 1, MemoryMiB: 1024},
		model.Placement{Node: "node-a", CardID: "card-a"},
		strictTestCard(), 1000, CreateOptions{RequestID: "admit-unknown"},
	)
	if !errors.Is(err, ErrOutcomeUnknown) {
		t.Fatalf("Admit error = %v, want ErrOutcomeUnknown", err)
	}
	snap, err := store.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot after unknown outcome: %v", err)
	}
	if len(snap.Leases) != 1 || snap.Leases[0].PodID != "pod-unknown" {
		t.Fatalf("store did not reconcile committed backend lease: %+v", snap.Leases)
	}
	if store.Revision() != 1 {
		t.Fatalf("store revision = %d, want 1", store.Revision())
	}
}

func TestStorePersistsTerminalEvidencePolicyWithoutMutation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetRequireTerminalEvidence(true); err != nil {
		t.Fatalf("persist strict policy: %v", err)
	}
	if !store.RequireTerminalEvidence() {
		t.Fatal("strict policy not enabled in store")
	}
	reopened, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reopened.RequireTerminalEvidence() {
		t.Fatal("strict policy was lost on reopen without another mutation")
	}
	if err := reopened.SetRequireTerminalEvidence(false); err != nil {
		t.Fatalf("persist legacy policy: %v", err)
	}
	reopened, err = OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.RequireTerminalEvidence() {
		t.Fatal("legacy policy update was lost on reopen")
	}
}
