package lease

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestTerminalEvidenceValidation(t *testing.T) {
	valid := TerminalEvidence{PodGone: true, DeviceReleased: true, ObservedAtMillis: 1000}
	if !valid.Complete() {
		t.Fatal("valid evidence reported incomplete")
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid evidence rejected: %v", err)
	}
	if err := (TerminalEvidence{PodGone: true, DeviceReleased: true}).Validate(); err != nil {
		t.Fatalf("zero observation timestamp must be accepted: %v", err)
	}
	if err := (TerminalEvidence{PodGone: true, DeviceReleased: true, ObservedAtMillis: -1}).Validate(); !errors.Is(err, ErrInvalidTerminalEvidence) {
		t.Fatalf("negative timestamp error = %v, want ErrInvalidTerminalEvidence", err)
	}
	if err := (TerminalEvidence{DeviceReleased: true}).Validate(); !errors.Is(err, ErrTerminalEvidenceRequired) {
		t.Fatalf("missing pod gone error = %v, want ErrTerminalEvidenceRequired", err)
	}
	if err := (TerminalEvidence{PodGone: true}).Validate(); !errors.Is(err, ErrTerminalEvidenceRequired) {
		t.Fatalf("missing device released error = %v, want ErrTerminalEvidenceRequired", err)
	}
	if !RequiresTerminalEvidence(model.Lease{State: model.LeaseActive}) {
		t.Fatal("active lease must require terminal evidence")
	}
	if RequiresTerminalEvidence(model.Lease{State: model.LeasePending}) ||
		RequiresTerminalEvidence(model.Lease{State: model.LeaseReleased}) ||
		RequiresTerminalEvidence(model.Lease{State: model.LeaseExpired}) ||
		RequiresTerminalEvidence(model.Lease{State: model.LeaseFailed}) {
		t.Fatal("only active leases require terminal evidence")
	}
}

func TestManagerEvidenceEnforcementAndDefaultParity(t *testing.T) {
	placement := model.Placement{Node: "node-a", CardID: "card-a"}
	legacy := New()
	legacyLease := legacy.Acquire(model.Pod{ID: "legacy", Slices: 1, MemoryMiB: 1024}, placement, 100)
	if legacyLease.ID == "" {
		t.Fatal("legacy acquire failed")
	}
	released, ok := legacy.Claim(legacyLease.ID, []model.LeaseState{model.LeaseActive}, model.LeaseReleased, 200)
	if !ok || released.State != model.LeaseReleased {
		t.Fatalf("legacy claim = %+v ok=%v, want legacy success", released, ok)
	}
	if _, ok := legacy.TerminalEvidenceFor(legacyLease.ID); ok {
		t.Fatal("legacy transition recorded evidence")
	}

	manager := New()
	active := manager.Acquire(model.Pod{ID: "active", Slices: 1, MemoryMiB: 1024}, placement, 100)
	pending := manager.Reserve(model.Pod{ID: "pending", Slices: 1, MemoryMiB: 1024}, placement, 100)
	if active.ID == "" || pending.ID == "" {
		t.Fatal("fixture leases were rejected")
	}
	manager.SetRequireTerminalEvidence(true)
	if !manager.RequireTerminalEvidence() {
		t.Fatal("strict evidence flag was not enabled")
	}

	if _, ok := manager.Claim(active.ID, []model.LeaseState{model.LeaseActive}, model.LeaseReleased, 200); ok {
		t.Fatal("strict Claim terminalized an active lease without evidence")
	}
	if _, ok := manager.Release(active.ID, model.LeaseFailed, 200); ok {
		t.Fatal("strict Release terminalized an active lease without evidence")
	}
	reclaimed := manager.Reclaim(10_000, 1000)
	if len(reclaimed) != 1 || reclaimed[0].ID != pending.ID || reclaimed[0].State != model.LeaseExpired {
		t.Fatalf("strict reclaim = %+v, want only pending lease expired", reclaimed)
	}
	unchanged, ok := manager.Get(active.ID)
	if !ok || unchanged.State != model.LeaseActive || unchanged.EndMillis != 0 {
		t.Fatalf("active lease mutated by rejected strict transitions: %+v", unchanged)
	}

	if _, err := manager.ClaimWithEvidence(active.ID,
		[]model.LeaseState{model.LeaseActive}, model.LeaseReleased, 300,
		TerminalEvidence{PodGone: true},
	); !errors.Is(err, ErrTerminalEvidenceRequired) {
		t.Fatalf("incomplete evidence error = %v, want ErrTerminalEvidenceRequired", err)
	}
	if _, err := manager.ClaimWithEvidence(active.ID,
		[]model.LeaseState{model.LeaseActive}, model.LeaseReleased, 300,
		TerminalEvidence{PodGone: true, DeviceReleased: true, ObservedAtMillis: -5},
	); !errors.Is(err, ErrInvalidTerminalEvidence) {
		t.Fatalf("negative evidence timestamp error = %v, want ErrInvalidTerminalEvidence", err)
	}
	evidence := TerminalEvidence{PodGone: true, DeviceReleased: true, ObservedAtMillis: 300}
	completed, err := manager.ClaimWithEvidence(active.ID,
		[]model.LeaseState{model.LeaseActive}, model.LeaseReleased, 300, evidence,
	)
	if err != nil || completed.State != model.LeaseReleased || completed.EndMillis != 300 {
		t.Fatalf("evidence claim = %+v err=%v", completed, err)
	}
	if stored, ok := manager.TerminalEvidenceFor(active.ID); !ok || stored != evidence {
		t.Fatalf("stored evidence = %+v ok=%v, want %+v", stored, ok, evidence)
	}

	// Pending leases stay on the legacy path even in strict mode: a zero
	// evidence payload is ignored because no pod or device was ever bound.
	secondPending := manager.Reserve(model.Pod{ID: "pending-2", Slices: 1, MemoryMiB: 1024}, placement, 20_000)
	if secondPending.ID == "" {
		t.Fatal("second pending lease was rejected")
	}
	aborted, err := manager.ClaimWithEvidence(secondPending.ID,
		[]model.LeaseState{model.LeasePending}, model.LeaseFailed, 20_100,
		TerminalEvidence{},
	)
	if err != nil || aborted.State != model.LeaseFailed {
		t.Fatalf("pending strict abort = %+v err=%v", aborted, err)
	}
	if _, ok := manager.TerminalEvidenceFor(secondPending.ID); ok {
		t.Fatal("pending abort recorded terminal evidence")
	}
}

func TestStoreEvidencePersistenceReplayAndReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096}
	placement := model.Placement{Node: "node-a", CardID: "card-a"}
	created, err := store.Admit(model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 1024}, placement, card, 1000)
	if err != nil {
		t.Fatal(err)
	}
	revision := store.Revision()

	if _, err := store.CompleteWithEvidence(created.ID, 2000, TerminalEvidence{}); !errors.Is(err, ErrTerminalEvidenceRequired) {
		t.Fatalf("missing evidence error = %v, want ErrTerminalEvidenceRequired", err)
	}
	if _, err := store.CompleteWithEvidence(created.ID, 2000, TerminalEvidence{PodGone: true, DeviceReleased: true, ObservedAtMillis: -1}); !errors.Is(err, ErrInvalidTerminalEvidence) {
		t.Fatalf("negative timestamp error = %v, want ErrInvalidTerminalEvidence", err)
	}
	if _, err := store.CompleteWithEvidence(created.ID, 2000, TerminalEvidence{PodGone: true, DeviceReleased: true, ObservedAtMillis: 2001}); !errors.Is(err, ErrInvalidTerminalEvidence) {
		t.Fatalf("future timestamp error = %v, want ErrInvalidTerminalEvidence", err)
	}
	if _, _, err := store.CompleteWithOptions(created.ID, 2000, TransitionOptions{
		RequestID: "complete-1", RequireEvidence: true,
	}); !errors.Is(err, ErrTerminalEvidenceRequired) {
		t.Fatalf("missing evidence option error = %v, want ErrTerminalEvidenceRequired", err)
	}
	if store.Revision() != revision {
		t.Fatalf("rejected transitions changed revision to %d, want %d", store.Revision(), revision)
	}
	stillActive, ok := store.Manager().Get(created.ID)
	if !ok || stillActive.State != model.LeaseActive || stillActive.EndMillis != 0 {
		t.Fatalf("rejected transitions mutated lease: %+v", stillActive)
	}
	if _, ok := store.TerminalEvidenceFor(created.ID); ok {
		t.Fatal("rejected transition stored evidence")
	}

	evidence := TerminalEvidence{PodGone: true, DeviceReleased: true, ObservedAtMillis: 1900}
	completed, replayed, err := store.CompleteWithOptions(created.ID, 2000, TransitionOptions{
		RequestID: "complete-1", RequireEvidence: true, Evidence: &evidence,
	})
	if err != nil || replayed || completed.State != model.LeaseReleased || completed.EndMillis != 2000 {
		t.Fatalf("complete = %+v replayed=%v err=%v", completed, replayed, err)
	}
	revision = store.Revision()
	stored, ok := store.TerminalEvidenceFor(created.ID)
	if !ok || stored != evidence {
		t.Fatalf("stored evidence = %+v ok=%v, want %+v", stored, ok, evidence)
	}
	again, replayed, err := store.CompleteWithOptions(created.ID, 2100, TransitionOptions{
		RequestID: "complete-1", RequireEvidence: true, Evidence: &evidence,
	})
	if err != nil || !replayed || again.EndMillis != 2000 || store.Revision() != revision {
		t.Fatalf("replay = %+v replayed=%v rev=%d err=%v", again, replayed, store.Revision(), err)
	}
	invalid := TerminalEvidence{PodGone: true, DeviceReleased: true, ObservedAtMillis: -1}
	if _, _, err := store.CompleteWithOptions(created.ID, 2200, TransitionOptions{
		RequestID: "complete-1", RequireEvidence: true, Evidence: &invalid,
	}); !errors.Is(err, ErrInvalidTerminalEvidence) {
		t.Fatalf("invalid evidence replay error = %v, want ErrInvalidTerminalEvidence", err)
	}

	reopened, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	restored, ok := reopened.Manager().Get(created.ID)
	if !ok || restored.State != model.LeaseReleased || restored.EndMillis != 2000 {
		t.Fatalf("reopened lease = %+v ok=%v", restored, ok)
	}
	restoredEvidence, ok := reopened.TerminalEvidenceFor(created.ID)
	if !ok || restoredEvidence != evidence {
		t.Fatalf("reopened evidence = %+v ok=%v, want %+v", restoredEvidence, ok, evidence)
	}
	replayedLease, replayed, err := reopened.CompleteWithOptions(created.ID, 2300, TransitionOptions{
		RequestID: "complete-1", RequireEvidence: true, Evidence: &evidence,
	})
	if err != nil || !replayed || replayedLease.EndMillis != 2000 || reopened.Revision() != revision {
		t.Fatalf("reopened replay = %+v replayed=%v rev=%d err=%v", replayedLease, replayed, reopened.Revision(), err)
	}
	loaded, loadedEvidence, err := (&Journal{Path: path}).LoadWithEvidence()
	if err != nil || len(loaded) != 1 || loadedEvidence[created.ID] != evidence {
		t.Fatalf("journal load with evidence = leases:%+v evidence:%+v err=%v", loaded, loadedEvidence, err)
	}
}

func TestStoreStrictModeReclaimPendingAndExactDeviceLease(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetRequireTerminalEvidence(true); err != nil {
		t.Fatal(err)
	}
	if !store.RequireTerminalEvidence() {
		t.Fatal("store strict evidence flag was not enabled")
	}
	card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096}
	placement := model.Placement{Node: "node-a", CardID: "card-a"}
	otherCard := model.Card{ID: "card-b", Node: "node-a", SliceCount: 4, MemoryMiB: 4096}
	otherPlacement := model.Placement{Node: "node-a", CardID: "card-b"}
	pending, _, err := store.ReserveWithOptions(
		model.Pod{ID: "pod-pending", Slices: 1, MemoryMiB: 1024}, otherPlacement, otherCard, 1000,
		CreateOptions{RequestID: "reserve-1"},
	)
	if err != nil {
		t.Fatal(err)
	}
	exact, _, err := store.ReserveWithOptions(
		model.Pod{ID: "pod-exact", Slices: 1, MemoryMiB: 1024}, placement, card, 1000,
		CreateOptions{
			RequestID: "reserve-exact", DeviceID: "node-a/gpu-0", PartitionID: "part-0",
			ClaimID: "default/claim-1", AllocationID: "alloc-1", Source: "dra",
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.BindWithOptions(exact.ID, 1100, BindOptions{ClaimUID: "claim-uid-1", PodUID: "pod-uid-1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Activate(exact.ID, 1200); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Complete(exact.ID, 2000); !errors.Is(err, ErrTerminalEvidenceRequired) {
		t.Fatalf("strict legacy complete error = %v, want ErrTerminalEvidenceRequired", err)
	}
	if _, err := store.Abort(exact.ID, 2000); !errors.Is(err, ErrTerminalEvidenceRequired) {
		t.Fatalf("strict legacy abort error = %v, want ErrTerminalEvidenceRequired", err)
	}
	reclaimed, err := store.Reclaim(100_000, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if len(reclaimed) != 1 || reclaimed[0].ID != pending.ID || reclaimed[0].State != model.LeaseExpired {
		t.Fatalf("strict reclaim = %+v, want only pending lease expired", reclaimed)
	}
	stillActive, ok := store.Manager().Get(exact.ID)
	if !ok || stillActive.State != model.LeaseActive {
		t.Fatalf("strict reclaim changed active exact-device lease: %+v", stillActive)
	}
	evidence := TerminalEvidence{
		PodGone: true, DeviceReleased: true, ObservedAtMillis: 2500,
		LeaseID: exact.ID, PodUID: "pod-uid-1", CardID: "card-a", Node: "node-a",
		DeviceID: "node-a/gpu-0", PartitionID: "part-0", ClaimUID: "claim-uid-1",
	}
	released, err := store.CompleteWithEvidence(exact.ID, 2500, evidence)
	if err != nil || released.State != model.LeaseReleased {
		t.Fatalf("strict evidence completion = %+v err=%v", released, err)
	}
	reopened, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if restored, ok := reopened.TerminalEvidenceFor(exact.ID); !ok || restored != evidence {
		t.Fatalf("reopened exact-device evidence = %+v ok=%v, want %+v", restored, ok, evidence)
	}

	// Pending reservations with a bound device/claim identity require evidence;
	// bare pending holds keep timeout and unreserve behavior.
	secondPending, _, err := store.ReserveWithOptions(
		model.Pod{ID: "pod-pending-2", Slices: 1, MemoryMiB: 1024}, otherPlacement, otherCard, 200_000,
		CreateOptions{RequestID: "reserve-2", DeviceID: "node-a/gpu-1", Source: "placement"},
	)
	if err != nil {
		t.Fatal(err)
	}
	pendingEvidence := TerminalEvidence{
		PodGone: true, DeviceReleased: true, ObservedAtMillis: 200_050,
		LeaseID: secondPending.ID, DeviceID: "node-a/gpu-1",
	}
	abortedPending, err := store.AbortWithEvidence(secondPending.ID, 200_100, pendingEvidence)
	if err != nil || abortedPending.State != model.LeaseFailed {
		t.Fatalf("strict bound pending abort = %+v err=%v", abortedPending, err)
	}
	publicPath := filepath.Join(t.TempDir(), "public.json")
	publicStore, err := OpenStore(publicPath)
	if err != nil {
		t.Fatal(err)
	}
	publicCard := model.Card{ID: "card-public", Node: "node-a", SliceCount: 4, MemoryMiB: 4096}
	publicPlacement := model.Placement{Node: "node-a", CardID: "card-public"}
	publicPending, err := publicStore.Reserve(model.Pod{ID: "pod-pending", Slices: 1, MemoryMiB: 1024}, publicPlacement, publicCard, 1000)
	if err != nil {
		t.Fatal(err)
	}
	aborted, err := publicStore.AbortWithEvidence(publicPending.ID, 1100, TerminalEvidence{})
	if err != nil || aborted.State != model.LeaseFailed {
		t.Fatalf("public pending abort with evidence = %+v err=%v", aborted, err)
	}
}

func TestStoreRejectsInvalidPersistedEvidence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096}
	placement := model.Placement{Node: "node-a", CardID: "card-a"}
	lease1, err := store.Admit(model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 1024}, placement, card, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CompleteWithEvidence(lease1.ID, 2000, TerminalEvidence{
		PodGone: true, DeviceReleased: true, ObservedAtMillis: 1900,
	}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var file journalFile
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatal(err)
	}
	record := file.TerminalEvidence[lease1.ID]
	record.ObservedAtMillis = -1
	file.TerminalEvidence[lease1.ID] = record
	data, err = json.Marshal(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenStore(path); !errors.Is(err, ErrInvalidTerminalEvidence) {
		t.Fatalf("open with invalid stored evidence error = %v, want ErrInvalidTerminalEvidence", err)
	}

	// Evidence attached to a live lease also fails closed.
	activePath := filepath.Join(t.TempDir(), "active.json")
	activeStore, err := OpenStore(activePath)
	if err != nil {
		t.Fatal(err)
	}
	active, err := activeStore.Admit(model.Pod{ID: "pod-2", Slices: 1, MemoryMiB: 1024}, placement, card, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if err := activeStore.Save(); err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(activePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatal(err)
	}
	file.TerminalEvidence = map[string]TerminalEvidence{
		active.ID: {PodGone: true, DeviceReleased: true, ObservedAtMillis: 1000},
	}
	data, err = json.Marshal(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(activePath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenStore(activePath); !errors.Is(err, ErrInvalidTerminalEvidence) {
		t.Fatalf("open with evidence for active lease error = %v, want ErrInvalidTerminalEvidence", err)
	}
}

func TestJournalSavePreservesEvidenceForTerminalLease(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096}
	placement := model.Placement{Node: "node-a", CardID: "card-a"}
	created, err := store.Admit(model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 1024}, placement, card, 1000)
	if err != nil {
		t.Fatal(err)
	}
	evidence := TerminalEvidence{PodGone: true, DeviceReleased: true, ObservedAtMillis: 1500}
	if _, err := store.CompleteWithEvidence(created.ID, 1600, evidence); err != nil {
		t.Fatal(err)
	}
	leases := store.Manager().Snapshot()
	if err := (&Journal{Path: path}).Save(leases); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if restored, ok := reopened.TerminalEvidenceFor(created.ID); !ok || restored != evidence {
		t.Fatalf("journal save lost evidence: %+v ok=%v", restored, ok)
	}
}
