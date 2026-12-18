package lease

import (
	"path/filepath"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestActivationTimestampPersistsAndDrivesOverlay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096}
	placement := model.Placement{Node: "node-a", CardID: "card-a"}

	direct, err := store.Admit(model.Pod{ID: "pod-direct", Slices: 1, MemoryMiB: 1024}, placement, card, 500)
	if err != nil {
		t.Fatal(err)
	}
	if direct.ActivationMillis != 500 {
		t.Fatalf("direct active lease activation = %d, want 500", direct.ActivationMillis)
	}
	if !OverlaysCardSnapshot(direct, 500) {
		t.Fatal("same-millisecond direct activation must be overlaid conservatively")
	}
	if OverlaysCardSnapshot(direct, 501) {
		t.Fatal("direct activation older than the sample should be treated as reflected")
	}

	// Regression: Reserve at T1, telemetry sample at T2, Activate at T3. The
	// old StartMillis predicate compared T1 < T2 and dropped the active lease
	// from the capacity overlay, allowing overcommit.
	reserved, err := store.Reserve(model.Pod{ID: "pod-pending", Slices: 1, MemoryMiB: 1024}, placement, card, 1_000)
	if err != nil {
		t.Fatal(err)
	}
	if reserved.ActivationMillis != 0 {
		t.Fatalf("pending lease activation = %d, want 0", reserved.ActivationMillis)
	}
	if !OverlaysCardSnapshot(reserved, 2_000) {
		t.Fatal("pending lease must always be overlaid")
	}
	activated, err := store.Activate(reserved.ID, 3_000)
	if err != nil {
		t.Fatal(err)
	}
	if activated.ActivationMillis != 3_000 {
		t.Fatalf("activated lease activation = %d, want 3000", activated.ActivationMillis)
	}
	if !OverlaysCardSnapshot(activated, 2_000) {
		t.Fatal("lease activated after the sample (T3 > T2) must still be overlaid despite StartMillis T1 < T2")
	}
	if !OverlaysCardSnapshot(activated, 3_000) {
		t.Fatal("same-millisecond activation must be overlaid conservatively")
	}
	if OverlaysCardSnapshot(activated, 3_001) {
		t.Fatal("activation older than the sample should be treated as reflected")
	}

	reopened, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	persisted, ok := reopened.Manager().Get(reserved.ID)
	if !ok || persisted.State != model.LeaseActive || persisted.ActivationMillis != 3_000 {
		t.Fatalf("reopened active lease = %+v ok=%v, want activation 3000", persisted, ok)
	}
}

func TestManagerActivationTimestampsAndGroupActivation(t *testing.T) {
	m := New()
	placement := model.Placement{Node: "node-a", CardID: "card-a"}
	pod := model.Pod{ID: "pod", Slices: 1, MemoryMiB: 1024}

	direct := m.Acquire(pod, placement, 1_000)
	if direct.ActivationMillis != 1_000 {
		t.Fatalf("Acquire activation = %d, want 1000", direct.ActivationMillis)
	}
	first := m.Reserve(model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 1024}, placement, 1_000)
	second := m.Reserve(model.Pod{ID: "pod-2", Slices: 1, MemoryMiB: 1024}, placement, 1_000)
	if first.ActivationMillis != 0 || second.ActivationMillis != 0 {
		t.Fatalf("Reserve activation = %d/%d, want 0/0", first.ActivationMillis, second.ActivationMillis)
	}
	leases, ok := m.ActivateAll([]string{first.ID, second.ID}, 2_000)
	if !ok {
		t.Fatal("ActivateAll failed")
	}
	for _, l := range leases {
		if l.State != model.LeaseActive || l.ActivationMillis != 2_000 || l.LastActiveMillis != 2_000 {
			t.Fatalf("ActivateAll lease = %+v, want active activation/last active 2000", l)
		}
	}
	if err := m.Restore(m.Snapshot()); err != nil {
		t.Fatalf("activated leases do not round-trip restore: %v", err)
	}
}

func TestTransitionsCannotOccurBeforeActivation(t *testing.T) {
	m := New()
	future := model.Lease{
		ID: "lease-1", PodID: "pod-1", Placement: model.Placement{Node: "node-a", CardID: "card-a"},
		State: model.LeaseActive, StartMillis: 1_000, LastActiveMillis: 1_000,
		ActivationMillis: 2_000,
	}
	if err := m.Restore([]model.Lease{future}); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Release(future.ID, model.LeaseReleased, 1_500); ok {
		t.Fatal("release before activation timestamps must fail")
	}
	if reclaimed := m.Reclaim(1_500, 0); len(reclaimed) != 0 {
		t.Fatalf("reclaim before activation timestamps must skip: %+v", reclaimed)
	}
	if _, ok := m.Claim(future.ID, []model.LeaseState{model.LeaseActive}, model.LeaseReleased, 2_000); !ok {
		t.Fatal("claim at activation timestamp failed")
	}
}

func TestRestoreValidatesActivationTimes(t *testing.T) {
	base := model.Lease{
		ID: "lease-1", PodID: "pod-1", Placement: model.Placement{Node: "node-a", CardID: "card-a"},
		State: model.LeaseActive, StartMillis: 1_000, LastActiveMillis: 1_000,
	}
	legacyActive := base
	if err := New().Restore([]model.Lease{legacyActive}); err != nil {
		t.Fatalf("legacy active lease without activation rejected: %v", err)
	}
	legacyPending := model.Lease{
		ID: "lease-2", PodID: "pod-2", Placement: model.Placement{Node: "node-a", CardID: "card-a"},
		State: model.LeasePending, StartMillis: 1_000, LastActiveMillis: 1_000,
	}
	if err := New().Restore([]model.Lease{legacyPending}); err != nil {
		t.Fatalf("legacy pending lease without activation rejected: %v", err)
	}

	validTerminal := model.Lease{
		ID: "lease-3", PodID: "pod-3", Placement: model.Placement{Node: "node-a", CardID: "card-a"},
		State: model.LeaseReleased, StartMillis: 1_000, EndMillis: 3_000,
		LastActiveMillis: 1_000, ActivationMillis: 2_000,
	}
	if err := New().Restore([]model.Lease{validTerminal}); err != nil {
		t.Fatalf("valid terminal lease activation rejected: %v", err)
	}

	invalid := []struct {
		name   string
		mutate func(*model.Lease)
	}{
		{"negative activation", func(l *model.Lease) { l.ActivationMillis = -1 }},
		{"activation before start", func(l *model.Lease) { l.ActivationMillis = 999 }},
		{"pending with activation", func(l *model.Lease) {
			l.State = model.LeasePending
			l.ActivationMillis = 1_000
		}},
		{"terminal activation after end", func(l *model.Lease) {
			l.State = model.LeaseReleased
			l.EndMillis = 2_500
			l.ActivationMillis = 3_000
		}},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			l := base
			l.ActivationMillis = 1_000
			tc.mutate(&l)
			if err := New().Restore([]model.Lease{l}); err == nil {
				t.Fatalf("Restore accepted invalid activation lease: %+v", l)
			}
		})
	}
}
