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

func activeTestPodWithUID(id string) model.Pod {
	pod := activeTestPod(id)
	pod.PodUID = "pod-uid-" + id
	return pod
}

func activeTestEvidence(l model.Lease, observedAtMillis int64) TerminalEvidence {
	return TerminalEvidence{
		PodGone: true, DeviceReleased: true,
		ObservedAtMillis: observedAtMillis, PodGoneAtMillis: observedAtMillis, DeviceReleasedAtMillis: observedAtMillis,
		LeaseID: l.ID, PodUID: l.PodUID, CardID: l.Placement.CardID, Node: l.Placement.Node,
		DeviceID: l.DeviceID, PartitionID: l.PartitionID, ClaimUID: l.ClaimUID,
	}
}

func TestActiveManagerRequiresEvidenceNeverReclaimsActiveAndCannotDowngrade(t *testing.T) {
	placement := activeTestPlacement()
	manager := NewActive()
	if !manager.RequireTerminalEvidence() {
		t.Fatal("NewActive manager did not enable terminal evidence enforcement")
	}
	active := manager.Acquire(activeTestPodWithUID("active"), placement, 1000)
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

	evidence := activeTestEvidence(active, 1500)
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
	if err := store.SetRequireTerminalEvidence(false); err != nil {
		t.Fatalf("active store downgrade call: %v", err)
	}
	if !store.RequireTerminalEvidence() {
		t.Fatal("active store downgraded terminal evidence policy")
	}

	created, err := store.Admit(activeTestPodWithUID("pod-store"), activeTestPlacement(), activeTestCard(), 1000)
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
	if err := reopened.SetRequireTerminalEvidence(false); err != nil {
		t.Fatalf("reopened active store downgrade call: %v", err)
	}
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
	completed, err := reopened.CompleteWithEvidence(created.ID, 2000, activeTestEvidence(created, 1500))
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
	created, err := store.Admit(activeTestPodWithUID("pod-takeover"), activeTestPlacement(), activeTestCard(), 1000)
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

func TestBoundPendingLeaseIsProtectedAndEvidenceMustMatchIdentity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := OpenActiveStore(path)
	if err != nil {
		t.Fatal(err)
	}
	boundPod := activeTestPod("pod-bound-pending")
	boundPod.PodUID = "pod-uid-bound"
	bound, err := store.Reserve(boundPod, activeTestPlacement(), activeTestCard(), 1000)
	if err != nil {
		t.Fatal(err)
	}
	if bound.PodBoundMillis != 1000 || bound.PodUID != "pod-uid-bound" {
		t.Fatalf("bound pending = %+v, want pod UID and bind clock 1000", bound)
	}
	if reclaimed, err := store.Reclaim(100_000, 1); err != nil || len(reclaimed) != 0 {
		t.Fatalf("bound pending reclaim = %+v err=%v, want none", reclaimed, err)
	}
	if _, err := store.Abort(bound.ID, 2000); !errors.Is(err, ErrTerminalEvidenceRequired) {
		t.Fatalf("bound pending abort without evidence = %v, want ErrTerminalEvidenceRequired", err)
	}
	wrongPod := TerminalEvidence{
		PodGone: true, DeviceReleased: true,
		ObservedAtMillis: 1500, PodGoneAtMillis: 1500, DeviceReleasedAtMillis: 1500,
		LeaseID: bound.ID, PodUID: "pod-uid-wrong", CardID: "card-a", Node: "node-a",
	}
	if _, err := store.AbortWithEvidence(bound.ID, 2000, wrongPod); !errors.Is(err, ErrInvalidTerminalEvidence) {
		t.Fatalf("wrong PodUID evidence error = %v, want ErrInvalidTerminalEvidence", err)
	}
	wrongLease := TerminalEvidence{
		PodGone: true, DeviceReleased: true,
		ObservedAtMillis: 1500, PodGoneAtMillis: 1500, DeviceReleasedAtMillis: 1500,
		LeaseID: "lease-other", PodUID: "pod-uid-bound", CardID: "card-a", Node: "node-a",
	}
	if _, err := store.AbortWithEvidence(bound.ID, 2000, wrongLease); !errors.Is(err, ErrInvalidTerminalEvidence) {
		t.Fatalf("wrong LeaseID evidence error = %v, want ErrInvalidTerminalEvidence", err)
	}
	wrongCard := TerminalEvidence{
		PodGone: true, DeviceReleased: true,
		ObservedAtMillis: 1500, PodGoneAtMillis: 1500, DeviceReleasedAtMillis: 1500,
		LeaseID: bound.ID, PodUID: "pod-uid-bound", CardID: "card-other", Node: "node-a",
	}
	if _, err := store.AbortWithEvidence(bound.ID, 2000, wrongCard); !errors.Is(err, ErrInvalidTerminalEvidence) {
		t.Fatalf("wrong CardID evidence error = %v, want ErrInvalidTerminalEvidence", err)
	}
	evidence := TerminalEvidence{
		PodGone: true, DeviceReleased: true,
		ObservedAtMillis: 1500, PodGoneAtMillis: 1500, DeviceReleasedAtMillis: 1500,
		LeaseID: bound.ID, PodUID: "pod-uid-bound", CardID: "card-a", Node: "node-a",
	}
	aborted, err := store.AbortWithEvidence(bound.ID, 2000, evidence)
	if err != nil || aborted.State != model.LeaseFailed {
		t.Fatalf("bound pending abort with identity evidence = %+v err=%v", aborted, err)
	}

	unbound, err := store.Reserve(activeTestPod("pod-unbound"), activeTestPlacement(), activeTestCard(), 1000)
	if err != nil {
		t.Fatal(err)
	}
	if reclaimed, err := store.Reclaim(100_000, 1); err != nil || len(reclaimed) != 1 || reclaimed[0].ID != unbound.ID {
		t.Fatalf("unbound pending reclaim = %+v err=%v, want only unbound pending", reclaimed, err)
	}
}

func TestBindRecordsPodBoundClockAndRejectsEarlyEvidence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := OpenActiveStore(path)
	if err != nil {
		t.Fatal(err)
	}
	reserved, err := store.Reserve(activeTestPod("pod-bind-clock"), activeTestPlacement(), activeTestCard(), 1000)
	if err != nil {
		t.Fatal(err)
	}
	bound, _, err := store.BindWithOptions(reserved.ID, 1100, BindOptions{PodUID: "pod-uid-clock"})
	if err != nil || bound.PodBoundMillis != 1100 {
		t.Fatalf("bind clock = %+v err=%v, want 1100", bound, err)
	}
	if _, err := store.Activate(bound.ID, 1200); err != nil {
		t.Fatal(err)
	}
	early := TerminalEvidence{
		PodGone: true, DeviceReleased: true,
		ObservedAtMillis: 1150, PodGoneAtMillis: 1150, DeviceReleasedAtMillis: 1150,
		LeaseID: bound.ID, PodUID: "pod-uid-clock",
	}
	if _, err := store.CompleteWithEvidence(bound.ID, 2000, early); !errors.Is(err, ErrInvalidTerminalEvidence) {
		t.Fatalf("evidence before PodBoundMillis error = %v, want ErrInvalidTerminalEvidence", err)
	}
	valid := activeTestEvidence(bound, 1200)
	if completed, err := store.CompleteWithEvidence(bound.ID, 2000, valid); err != nil || completed.State != model.LeaseReleased {
		t.Fatalf("valid bind-bound evidence = %+v err=%v", completed, err)
	}
}

func TestActivePolicyRequiresBoundPodUIDForCreateAndActivate(t *testing.T) {
	manager := NewActive()
	if rejected := manager.Acquire(activeTestPod("no-uid"), activeTestPlacement(), 1000); rejected.ID != "" {
		t.Fatalf("active manager acquired a lease without pod_uid: %+v", rejected)
	}

	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := OpenActiveStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Admit(activeTestPod("no-uid"), activeTestPlacement(), activeTestCard(), 1000); !errors.Is(err, ErrPodUIDRequired) {
		t.Fatalf("active Admit without pod_uid error = %v, want ErrPodUIDRequired", err)
	}
	pending, err := store.Reserve(activeTestPod("pending-no-uid"), activeTestPlacement(), activeTestCard(), 1000)
	if err != nil {
		t.Fatalf("active Reserve without pod_uid: %v", err)
	}
	if pending.PodUID != "" || pending.State != model.LeasePending {
		t.Fatalf("pending lease = %+v, want unbound pending", pending)
	}
	if _, err := store.Activate(pending.ID, 1100); !errors.Is(err, ErrPodUIDRequired) {
		t.Fatalf("Activate without bound pod_uid error = %v, want ErrPodUIDRequired", err)
	}
	stillPending, ok := store.Manager().Get(pending.ID)
	if !ok || stillPending.State != model.LeasePending || stillPending.ActivationMillis != 0 {
		t.Fatalf("rejected activation changed lease: %+v ok=%v", stillPending, ok)
	}
	bound, _, err := store.BindWithOptions(pending.ID, 1200, BindOptions{PodUID: "pod-uid-bound"})
	if err != nil || bound.PodUID != "pod-uid-bound" || bound.PodBoundMillis != 1200 {
		t.Fatalf("bind pending pod UID = %+v err=%v", bound, err)
	}
	active, err := store.Activate(bound.ID, 1300)
	if err != nil || active.State != model.LeaseActive {
		t.Fatalf("activate bound pending = %+v err=%v", active, err)
	}
}

func TestActiveRestoreKeepsUnboundActiveLeaseAndFailsClosed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	legacy, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	created, err := legacy.Admit(activeTestPod("legacy-active"), activeTestPlacement(), activeTestCard(), 1000)
	if err != nil {
		t.Fatal(err)
	}
	if created.PodUID != "" || created.State != model.LeaseActive {
		t.Fatalf("legacy active fixture = %+v", created)
	}

	store, err := OpenActiveStore(path)
	if err != nil {
		t.Fatalf("OpenActiveStore with legacy active lease: %v", err)
	}
	restored, ok := store.Manager().Get(created.ID)
	if !ok || restored.State != model.LeaseActive || restored.PodUID != "" {
		t.Fatalf("restored active lease = %+v ok=%v, want occupied active without pod_uid", restored, ok)
	}
	if _, _, err := store.BindWithOptions(created.ID, 1500, BindOptions{PodUID: "late-pod-uid"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("late pod_uid bind on active lease error = %v, want ErrConflict", err)
	}
	if _, err := store.CompleteWithEvidence(created.ID, 2000, TerminalEvidence{
		PodGone: true, DeviceReleased: true,
		ObservedAtMillis: 1500, PodGoneAtMillis: 1500, DeviceReleasedAtMillis: 1500,
		LeaseID: created.ID, PodUID: "late-pod-uid", CardID: "card-a", Node: "node-a",
	}); !errors.Is(err, ErrInvalidTerminalEvidence) {
		t.Fatalf("complete unrecoverable active lease error = %v, want ErrInvalidTerminalEvidence", err)
	}
	if _, err := store.Abort(created.ID, 2000); !errors.Is(err, ErrTerminalEvidenceRequired) {
		t.Fatalf("abort unrecoverable active lease error = %v, want ErrTerminalEvidenceRequired", err)
	}
	if reclaimed, err := store.Reclaim(100_000, 1); err != nil || len(reclaimed) != 0 {
		t.Fatalf("reclaim released active lease: %+v err=%v", reclaimed, err)
	}
	current, ok := store.Manager().Get(created.ID)
	if !ok || current.State != model.LeaseActive || current.EndMillis != 0 {
		t.Fatalf("active lease after rejected terminalization = %+v ok=%v", current, ok)
	}
}

func TestActiveEvidenceRequiresEchoedLeaseIdentity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := OpenActiveStore(path)
	if err != nil {
		t.Fatal(err)
	}
	pod := activeTestPodWithUID("pod-identity")
	created, _, err := store.AdmitWithOptions(pod, activeTestPlacement(), activeTestCard(), 1000, CreateOptions{
		DeviceID: "node-a/gpu-0", PartitionID: "part-0", ClaimID: "default/claim-1", ClaimUID: "claim-uid-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	valid := activeTestEvidence(created, 1500)
	cases := []struct {
		name   string
		mutate func(*TerminalEvidence)
	}{
		{name: "missing pod_uid", mutate: func(e *TerminalEvidence) { e.PodUID = "" }},
		{name: "wrong pod_uid", mutate: func(e *TerminalEvidence) { e.PodUID = "pod-uid-other" }},
		{name: "missing lease_id", mutate: func(e *TerminalEvidence) { e.LeaseID = "" }},
		{name: "missing card_id", mutate: func(e *TerminalEvidence) { e.CardID = "" }},
		{name: "missing node", mutate: func(e *TerminalEvidence) { e.Node = "" }},
		{name: "missing device_id", mutate: func(e *TerminalEvidence) { e.DeviceID = "" }},
		{name: "missing partition_id", mutate: func(e *TerminalEvidence) { e.PartitionID = "" }},
		{name: "missing claim_uid", mutate: func(e *TerminalEvidence) { e.ClaimUID = "" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			evidence := valid
			tc.mutate(&evidence)
			if _, err := store.CompleteWithEvidence(created.ID, 2000, evidence); !errors.Is(err, ErrInvalidTerminalEvidence) {
				t.Fatalf("complete with %s error = %v, want ErrInvalidTerminalEvidence", tc.name, err)
			}
			current, ok := store.Manager().Get(created.ID)
			if !ok || current.State != model.LeaseActive {
				t.Fatalf("lease after rejected evidence = %+v ok=%v, want active", current, ok)
			}
		})
	}
	if completed, err := store.CompleteWithEvidence(created.ID, 2000, valid); err != nil || completed.State != model.LeaseReleased {
		t.Fatalf("complete with full identity evidence = %+v err=%v", completed, err)
	}
}

func TestActiveStrictEvidenceSeparateFromLegacyTerminalEvidencePolicy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	legacy, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := legacy.SetRequireTerminalEvidence(true); err != nil {
		t.Fatal(err)
	}
	if legacy.ActivePolicy() {
		t.Fatal("legacy strict terminal evidence enabled the active identity policy")
	}
	created, err := legacy.Admit(activeTestPod("legacy-strict"), activeTestPlacement(), activeTestCard(), 1000)
	if err != nil {
		t.Fatalf("legacy strict Admit without pod_uid: %v", err)
	}
	if _, err := legacy.CompleteWithEvidence(created.ID, 2000, TerminalEvidence{
		PodGone: true, DeviceReleased: true,
		ObservedAtMillis: 1500, PodGoneAtMillis: 1500, DeviceReleasedAtMillis: 1500,
	}); err != nil {
		t.Fatalf("legacy strict CompleteWithEvidence without pod_uid: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var raw journalFile
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	if raw.ActivePolicy || !raw.RequireTerminalEvidence {
		t.Fatalf("legacy strict journal policies active=%v terminal=%v, want false/true", raw.ActivePolicy, raw.RequireTerminalEvidence)
	}

	activePath := filepath.Join(t.TempDir(), "active.json")
	activeStore, err := OpenActiveStore(activePath)
	if err != nil {
		t.Fatal(err)
	}
	if !activeStore.ActivePolicy() || !activeStore.RequireTerminalEvidence() {
		t.Fatal("OpenActiveStore did not enable both active identity and terminal evidence policies")
	}
	data, err = os.ReadFile(activePath)
	if err != nil {
		t.Fatal(err)
	}
	var activeRaw journalFile
	if err := json.Unmarshal(data, &activeRaw); err != nil {
		t.Fatal(err)
	}
	if !activeRaw.ActivePolicy || !activeRaw.RequireTerminalEvidence {
		t.Fatalf("active journal policies active=%v terminal=%v, want both true", activeRaw.ActivePolicy, activeRaw.RequireTerminalEvidence)
	}
}

func TestRestoreRejectsInconsistentPodBoundMillis(t *testing.T) {
	cases := []struct {
		name   string
		podUID string
		bound  int64
	}{
		{name: "bound time without pod_uid", podUID: "", bound: 1000},
		{name: "bound time before start", podUID: "uid-1", bound: 900},
		{name: "negative bound time", podUID: "uid-1", bound: -1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			leaseRecord := model.Lease{
				ID: "lease-1", PodID: "pod-1", Placement: activeTestPlacement(),
				State: model.LeaseActive, StartMillis: 1000, ActivationMillis: 1000,
				LastActiveMillis: 1000, PodUID: tc.podUID, PodBoundMillis: tc.bound,
				Slices: 1, MemoryMiB: 1024,
			}
			if err := New().Restore([]model.Lease{leaseRecord}); err == nil {
				t.Fatalf("Restore accepted %s", tc.name)
			}
		})
	}
}
