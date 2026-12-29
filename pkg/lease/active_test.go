package lease

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func activeTestPlacement() model.Placement {
	return model.Placement{Node: "node-a", CardID: "card-a"}
}

func activeTestPod(id string) model.Pod {
	return model.Pod{ID: id, Slices: 1, MemoryMiB: 1024}
}

func activeTestCard() model.Card {
	return model.Card{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096}
}

func TestActiveManagerRequiresEvidenceNeverReclaimsActiveAndCannotDowngrade(t *testing.T) {
	placement := activeTestPlacement()
	manager := NewActive()
	if !manager.RequireTerminalEvidence() {
		t.Fatal("NewActive manager did not enable terminal evidence enforcement")
	}
	active := manager.Acquire(activeTestPod("active"), placement, 1000)
	pending := manager.Reserve(activeTestPod("pending"), placement, 1000)
	if active.ID == "" || pending.ID == "" {
		t.Fatal("fixture leases were rejected")
	}

	manager.SetRequireTerminalEvidence(false)
	if !manager.RequireTerminalEvidence() {
		t.Fatal("active manager downgraded terminal evidence policy")
	}
	if _, ok := manager.Claim(active.ID, []model.LeaseState{model.LeaseActive}, model.LeaseReleased, 2000); ok {
		t.Fatal("active Claim terminalized an active lease without evidence")
	}
	if _, ok := manager.Release(active.ID, model.LeaseFailed, 2000); ok {
		t.Fatal("active Release terminalized an active lease without evidence")
	}
	if _, err := manager.ClaimWithEvidence(active.ID,
		[]model.LeaseState{model.LeaseActive}, model.LeaseReleased, 2000,
		TerminalEvidence{PodGone: true, ObservedAtMillis: 2000},
	); !errors.Is(err, ErrTerminalEvidenceRequired) {
		t.Fatalf("incomplete active evidence error = %v, want ErrTerminalEvidenceRequired", err)
	}

	reclaimed := manager.Reclaim(100_000, 1)
	if len(reclaimed) != 1 || reclaimed[0].ID != pending.ID || reclaimed[0].State != model.LeaseExpired {
		t.Fatalf("active reclaim = %+v, want only pending lease expired", reclaimed)
	}
	stillActive, ok := manager.Get(active.ID)
	if !ok || stillActive.State != model.LeaseActive || stillActive.EndMillis != 0 {
		t.Fatalf("active lease mutated by reclaim or rejected transitions: %+v", stillActive)
	}

	evidence := TerminalEvidence{PodGone: true, DeviceReleased: true, ObservedAtMillis: 1500}
	released, err := manager.ClaimWithEvidence(active.ID,
		[]model.LeaseState{model.LeaseActive}, model.LeaseReleased, 2000, evidence)
	if err != nil || released.State != model.LeaseReleased {
		t.Fatalf("active evidence claim = %+v, err=%v", released, err)
	}
}

func TestActiveManagerRestoreKeepsStrictPolicy(t *testing.T) {
	placement := activeTestPlacement()
	manager := NewActive()
	active := model.Lease{
		ID: "lease-1", PodID: "pod-active", Placement: placement,
		State: model.LeaseActive, StartMillis: 100, ActivationMillis: 100, LastActiveMillis: 100,
		Slices: 1, MemoryMiB: 1024,
	}
	pending := model.Lease{
		ID: "lease-2", PodID: "pod-pending", Placement: placement,
		State: model.LeasePending, StartMillis: 100, LastActiveMillis: 100,
		Slices: 1, MemoryMiB: 1024,
	}
	if err := manager.Restore([]model.Lease{active, pending}); err != nil {
		t.Fatal(err)
	}
	manager.SetRequireTerminalEvidence(false)
	if !manager.RequireTerminalEvidence() {
		t.Fatal("active manager lost strict policy after restore")
	}
	if reclaimed := manager.Reclaim(10_000, 1); len(reclaimed) != 1 || reclaimed[0].ID != pending.ID {
		t.Fatalf("restored active reclaim = %+v, want only pending", reclaimed)
	}
	if current, ok := manager.Get(active.ID); !ok || current.State != model.LeaseActive {
		t.Fatalf("restored active lease was reclaimed: %+v ok=%v", current, ok)
	}
	if _, ok := manager.Claim(active.ID, []model.LeaseState{model.LeaseActive}, model.LeaseReleased, 2000); ok {
		t.Fatal("restored active lease terminalized without evidence")
	}
}

func TestActiveStorePersistsStrictPolicyAndRejectsDowngradeAfterReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := OpenActiveStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if !store.RequireTerminalEvidence() {
		t.Fatal("OpenActiveStore did not enable terminal evidence enforcement")
	}
	store.SetRequireTerminalEvidence(false)
	if !store.RequireTerminalEvidence() {
		t.Fatal("active store downgraded terminal evidence policy")
	}

	created, err := store.Admit(activeTestPod("pod-store"), activeTestPlacement(), activeTestCard(), 1000)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Complete(created.ID, 2000); !errors.Is(err, ErrTerminalEvidenceRequired) {
		t.Fatalf("active Complete without evidence error = %v, want ErrTerminalEvidenceRequired", err)
	}
	if _, err := store.Abort(created.ID, 2000); !errors.Is(err, ErrTerminalEvidenceRequired) {
		t.Fatalf("active Abort without evidence error = %v, want ErrTerminalEvidenceRequired", err)
	}
	if reclaimed, err := store.Reclaim(100_000, 1); err != nil || len(reclaimed) != 0 {
		t.Fatalf("active store reclaim = %+v, err=%v, want none", reclaimed, err)
	}

	if err := store.Save(); err != nil {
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
	if !file.RequireTerminalEvidence {
		t.Fatal("active store did not persist the strict terminal-evidence policy")
	}
	// Simulate a stale or downgraded journal snapshot written without the policy.
	file.RequireTerminalEvidence = false
	tampered, err := json.Marshal(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, tampered, 0o600); err != nil {
		t.Fatal(err)
	}

	reopened, err := OpenActiveStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reopened.RequireTerminalEvidence() {
		t.Fatal("reopened active store loaded downgraded policy from journal")
	}
	reopened.SetRequireTerminalEvidence(false)
	if !reopened.RequireTerminalEvidence() {
		t.Fatal("reopened active store downgraded policy at runtime")
	}
	if err := reopened.Reload(); err != nil {
		t.Fatal(err)
	}
	if !reopened.RequireTerminalEvidence() {
		t.Fatal("active store reload downgraded policy from journal")
	}
	if _, err := reopened.Complete(created.ID, 2000); !errors.Is(err, ErrTerminalEvidenceRequired) {
		t.Fatalf("reopened active Complete without evidence error = %v, want ErrTerminalEvidenceRequired", err)
	}
	completed, err := reopened.CompleteWithEvidence(created.ID, 2000, TerminalEvidence{
		PodGone: true, DeviceReleased: true, ObservedAtMillis: 1500,
	})
	if err != nil || completed.State != model.LeaseReleased {
		t.Fatalf("reopened active CompleteWithEvidence = %+v, err=%v", completed, err)
	}

	legacyOpen, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if !legacyOpen.RequireTerminalEvidence() {
		t.Fatal("journal saved by active store did not retain strict policy for reopen")
	}
}

func TestActiveStoreTakeoverAndReloadKeepStrictPolicy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := OpenActiveStore(path)
	if err != nil {
		t.Fatal(err)
	}
	created, err := store.Admit(activeTestPod("pod-takeover"), activeTestPlacement(), activeTestCard(), 1000)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Takeover(); err != nil {
		t.Fatal(err)
	}
	if !store.RequireTerminalEvidence() {
		t.Fatal("active store lost strict policy after takeover")
	}
	if err := store.Reload(); err != nil {
		t.Fatal(err)
	}
	if !store.RequireTerminalEvidence() {
		t.Fatal("active store lost strict policy after reload")
	}
	if _, err := store.Abort(created.ID, 2000); !errors.Is(err, ErrTerminalEvidenceRequired) {
		t.Fatalf("Abort without evidence after takeover = %v, want ErrTerminalEvidenceRequired", err)
	}
	reopened, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reopened.RequireTerminalEvidence() {
		t.Fatal("takeover did not persist the active terminal-evidence policy")
	}
}

func TestActiveStorePersistsStrictPolicyOnOpenWithActiveLease(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	legacy, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	active, err := legacy.Admit(activeTestPod("pod-legacy-active"), activeTestPlacement(), activeTestCard(), 1000)
	if err != nil {
		t.Fatal(err)
	}
	if active.State != model.LeaseActive {
		t.Fatalf("legacy admit state = %q, want active", active.State)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var raw journalFile
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	if raw.RequireTerminalEvidence {
		t.Fatal("legacy journal unexpectedly persisted the strict policy")
	}

	store, err := OpenActiveStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if !store.RequireTerminalEvidence() {
		t.Fatal("OpenActiveStore did not enable strict terminal evidence")
	}
	data, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	if !raw.RequireTerminalEvidence {
		t.Fatal("OpenActiveStore did not persist strict policy for an existing active lease")
	}

	legacyReopen, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if !legacyReopen.RequireTerminalEvidence() {
		t.Fatal("journal rewritten by OpenActiveStore did not retain strict policy")
	}
	if reclaimed, err := legacyReopen.Reclaim(100_000, 1); err != nil || len(reclaimed) != 0 {
		t.Fatalf("legacy reopen reclaimed active lease: %+v err=%v", reclaimed, err)
	}
	if _, err := legacyReopen.Complete(active.ID, 2000); !errors.Is(err, ErrTerminalEvidenceRequired) {
		t.Fatalf("legacy reopen Complete without evidence = %v, want ErrTerminalEvidenceRequired", err)
	}
}

func TestActiveStoreWithBackendPersistsStrictPolicyOnOpen(t *testing.T) {
	backend := &fakeSnapshotBackend{term: 1}
	legacy, err := OpenStoreWithBackend(backend)
	if err != nil {
		t.Fatal(err)
	}
	active, err := legacy.Admit(activeTestPod("pod-backend-active"), activeTestPlacement(), activeTestCard(), 1000)
	if err != nil {
		t.Fatal(err)
	}
	if active.State != model.LeaseActive {
		t.Fatalf("legacy backend admit state = %q, want active", active.State)
	}
	store, err := OpenActiveStoreWithBackend(backend)
	if err != nil {
		t.Fatal(err)
	}
	if !store.RequireTerminalEvidence() {
		t.Fatal("OpenActiveStoreWithBackend did not enable strict terminal evidence")
	}
	reopened, err := OpenStoreWithBackend(backend)
	if err != nil {
		t.Fatal(err)
	}
	if !reopened.RequireTerminalEvidence() {
		t.Fatal("OpenActiveStoreWithBackend did not persist strict policy for an existing active lease")
	}
	if _, err := reopened.Complete(active.ID, 2000); !errors.Is(err, ErrTerminalEvidenceRequired) {
		t.Fatalf("backend reopen Complete without evidence = %v, want ErrTerminalEvidenceRequired", err)
	}
}
