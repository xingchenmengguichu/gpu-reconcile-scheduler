package lease

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func conformanceLeasePlacement() model.Placement {
	return model.Placement{Node: "node-a", CardID: "card-a"}
}

func conformanceLeaseCard() model.Card {
	return model.Card{
		ID:         "card-a",
		Node:       "node-a",
		Form:       model.FormTimeSlice,
		SliceCount: 2,
		MemoryMiB:  2048,
	}
}

func conformanceSnapshotCard() model.Card {
	return model.Card{
		ID:                 "card-a",
		Node:               "node-a",
		Form:               model.FormTimeSlice,
		SliceCount:         2,
		UsedSlices:         0,
		MemoryMiB:          2048,
		DeclaredFreeMiB:    2048,
		MeasuredFreeMiB:    2048,
		MeasuredUsedMiB:    0,
		MeasuredSliceKnown: true,
		MeasuredUsedSlices: 0,
		MeasuredAtMillis:   1000,
	}
}

func conformanceLeasePod(id, podUID string) model.Pod {
	return model.Pod{ID: id, PodUID: podUID, Slices: 1, MemoryMiB: 1024}
}

func conformanceLeaseEvidence(leaseID, podUID string, observedAtMillis int64) TerminalEvidence {
	return TerminalEvidence{
		PodGone:                true,
		DeviceReleased:         true,
		ObservedAtMillis:       observedAtMillis,
		PodGoneAtMillis:        observedAtMillis,
		DeviceReleasedAtMillis: observedAtMillis,
		LeaseID:                leaseID,
		PodUID:                 podUID,
		CardID:                 "card-a",
		Node:                   "node-a",
	}
}

func conformanceActiveStore(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := OpenActiveStore(path)
	if err != nil {
		t.Fatalf("OpenActiveStore: %v", err)
	}
	return store, path
}

func TestActiveConformanceIdentityRecovery(t *testing.T) {
	t.Run("reserve create", func(t *testing.T) {
		store, _ := conformanceActiveStore(t)
		pod := conformanceLeasePod("pod-create", "pod-uid-create")
		created, replayed, err := store.ReserveWithOptions(
			pod, conformanceLeasePlacement(), conformanceLeaseCard(), 1000,
			CreateOptions{
				RequestID:    "reserve-create",
				ClaimID:      "ns/claim-create",
				ClaimUID:     "claim-uid-create",
				AllocationID: "allocation-create",
			},
		)
		if err != nil || replayed {
			t.Fatalf("reserve create = %+v replayed=%v err=%v", created, replayed, err)
		}
		if created.State != model.LeasePending || created.PodID != pod.ID ||
			created.PodUID != pod.PodUID || created.PodBoundMillis != 1000 ||
			created.ClaimID != "ns/claim-create" || created.ClaimUID != "claim-uid-create" ||
			created.AllocationID != "allocation-create" || created.StartMillis != 1000 ||
			created.Slices != pod.Slices || created.MemoryMiB != pod.MemoryMiB {
			t.Fatalf("created lease = %+v", created)
		}
		activated, err := store.Activate(created.ID, 1100)
		if err != nil || activated.State != model.LeaseActive || activated.ActivationMillis != 1100 {
			t.Fatalf("activate = %+v err=%v", activated, err)
		}
		if activated.PodUID != pod.PodUID || activated.ClaimUID != "claim-uid-create" {
			t.Fatalf("activated identity = %+v", activated)
		}
	})

	t.Run("duplicate live occupancy", func(t *testing.T) {
		store, _ := conformanceActiveStore(t)
		pod := conformanceLeasePod("pod-live", "pod-uid-live")
		created, _, err := store.ReserveWithOptions(
			pod, conformanceLeasePlacement(), conformanceLeaseCard(), 1000,
			CreateOptions{RequestID: "reserve-live", ClaimID: "ns/claim-live"},
		)
		if err != nil {
			t.Fatalf("first reserve: %v", err)
		}
		revision := store.Revision()

		if _, _, err := store.ReserveWithOptions(
			conformanceLeasePod("pod-live", "pod-uid-live"), conformanceLeasePlacement(), conformanceLeaseCard(), 1100,
			CreateOptions{RequestID: "reserve-live-duplicate", ClaimID: "ns/claim-live-duplicate"},
		); !errors.Is(err, ErrConflict) {
			t.Fatalf("duplicate pod identity error = %v, want ErrConflict", err)
		}
		if _, _, err := store.ReserveWithOptions(
			conformanceLeasePod("pod-live-other", "pod-uid-live-other"), conformanceLeasePlacement(), conformanceLeaseCard(), 1200,
			CreateOptions{RequestID: "reserve-live-claim", ClaimID: "ns/claim-live"},
		); !errors.Is(err, ErrConflict) {
			t.Fatalf("duplicate claim identity error = %v, want ErrConflict", err)
		}
		if store.Revision() != revision {
			t.Fatalf("rejected duplicate changed revision to %d, want %d", store.Revision(), revision)
		}
		leases := store.Manager().List()
		if len(leases) != 1 || leases[0].ID != created.ID || leases[0].State != model.LeasePending {
			t.Fatalf("leases after duplicate attempts = %+v", leases)
		}

		exactStore, _ := conformanceActiveStore(t)
		first, _, err := exactStore.ReserveWithOptions(
			conformanceLeasePod("pod-device-live", "pod-uid-device-live"), conformanceLeasePlacement(), conformanceLeaseCard(), 1000,
			CreateOptions{RequestID: "reserve-device-live", DeviceID: "node-a/gpu-0", Source: "placement"},
		)
		if err != nil {
			t.Fatalf("first exact-device reserve: %v", err)
		}
		if _, _, err := exactStore.ReserveWithOptions(
			conformanceLeasePod("pod-device-other", "pod-uid-device-other"), conformanceLeasePlacement(), conformanceLeaseCard(), 1100,
			CreateOptions{RequestID: "reserve-device-duplicate", DeviceID: "node-a/gpu-0", Source: "placement"},
		); !errors.Is(err, ErrConflict) {
			t.Fatalf("duplicate device identity error = %v, want ErrConflict", err)
		}
		exactLeases := exactStore.Manager().List()
		if len(exactLeases) != 1 || exactLeases[0].ID != first.ID {
			t.Fatalf("exact-device leases after duplicate = %+v", exactLeases)
		}
	})

	t.Run("snapshot cannot free live capacity", func(t *testing.T) {
		store, _ := conformanceActiveStore(t)
		created, _, err := store.ReserveWithOptions(
			conformanceLeasePod("pod-snapshot", "pod-uid-snapshot"),
			conformanceLeasePlacement(), conformanceLeaseCard(), 1000,
			CreateOptions{RequestID: "reserve-snapshot"},
		)
		if err != nil {
			t.Fatalf("reserve snapshot lease: %v", err)
		}
		effective := EffectiveCard(conformanceSnapshotCard(), []model.Lease{created})
		if effective.UsedSlices != 1 || effective.MeasuredUsedSlices != 1 ||
			effective.DeclaredFreeMiB != 1024 || effective.MeasuredFreeMiB != 1024 {
			t.Fatalf("effective card with live lease = %+v, want one committed unit", effective)
		}
	})

	t.Run("replay restore", func(t *testing.T) {
		store, path := conformanceActiveStore(t)
		pod := conformanceLeasePod("pod-replay", "pod-uid-replay")
		createOptions := CreateOptions{
			RequestID:    "reserve-replay",
			ClaimID:      "ns/claim-replay",
			ClaimUID:     "claim-uid-replay",
			AllocationID: "allocation-replay",
		}
		created, replayed, err := store.ReserveWithOptions(
			pod, conformanceLeasePlacement(), conformanceLeaseCard(), 1000, createOptions,
		)
		if err != nil || replayed {
			t.Fatalf("first reserve = %+v replayed=%v err=%v", created, replayed, err)
		}
		revision := store.Revision()
		replayedCreate, replayed, err := store.ReserveWithOptions(
			pod, conformanceLeasePlacement(), conformanceLeaseCard(), 1100, createOptions,
		)
		if err != nil || !replayed || replayedCreate.ID != created.ID ||
			replayedCreate.PodUID != pod.PodUID || store.Revision() != revision {
			t.Fatalf("create replay = %+v replayed=%v revision=%d err=%v", replayedCreate, replayed, store.Revision(), err)
		}

		bound, replayed, err := store.BindWithOptions(created.ID, 1200, BindOptions{
			PodUID: pod.PodUID, RequestID: "bind-replay",
		})
		if err != nil || !replayed || bound.PodUID != pod.PodUID || store.Revision() != revision {
			t.Fatalf("bind replay = %+v replayed=%v revision=%d err=%v", bound, replayed, store.Revision(), err)
		}
		if _, _, err := store.BindWithOptions(created.ID, 1300, BindOptions{
			PodUID: "pod-uid-other", RequestID: "bind-conflict",
		}); !errors.Is(err, ErrConflict) {
			t.Fatalf("conflicting bind error = %v, want ErrConflict", err)
		}
		current, ok := store.Manager().Get(created.ID)
		if !ok || current.PodUID != pod.PodUID || current.ClaimID != createOptions.ClaimID ||
			current.ClaimUID != createOptions.ClaimUID || current.AllocationID != createOptions.AllocationID {
			t.Fatalf("live lease identity after rejected bind = %+v ok=%v", current, ok)
		}

		reopened, err := OpenActiveStore(path)
		if err != nil {
			t.Fatalf("reopen active store: %v", err)
		}
		restored, ok := reopened.Manager().Get(created.ID)
		if !ok || restored.State != model.LeasePending || restored.PodUID != pod.PodUID ||
			restored.ClaimID != createOptions.ClaimID || restored.ClaimUID != createOptions.ClaimUID ||
			restored.AllocationID != createOptions.AllocationID {
			t.Fatalf("restored lease = %+v ok=%v", restored, ok)
		}
		activated, err := reopened.Activate(created.ID, 1400)
		if err != nil || activated.State != model.LeaseActive || activated.ActivationMillis != 1400 {
			t.Fatalf("activate restored lease = %+v err=%v", activated, err)
		}
	})

	t.Run("terminal absorption", func(t *testing.T) {
		store, _ := conformanceActiveStore(t)
		pod := conformanceLeasePod("pod-terminal", "pod-uid-terminal")
		created, err := store.Admit(pod, conformanceLeasePlacement(), conformanceLeaseCard(), 1000)
		if err != nil {
			t.Fatalf("admit terminal lease: %v", err)
		}
		evidence := conformanceLeaseEvidence(created.ID, pod.PodUID, 1500)
		completed, replayed, err := store.CompleteWithOptions(created.ID, 2000, TransitionOptions{
			RequestID: "complete-terminal", Evidence: &evidence,
		})
		if err != nil || replayed || completed.State != model.LeaseReleased || completed.EndMillis != 2000 {
			t.Fatalf("complete = %+v replayed=%v err=%v", completed, replayed, err)
		}
		revision := store.Revision()

		if _, err := store.Activate(created.ID, 2100); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("activate terminal error = %v, want ErrInvalidTransition", err)
		}
		if _, err := store.CompleteWithEvidence(created.ID, 2100, evidence); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("complete terminal error = %v, want ErrInvalidTransition", err)
		}
		if _, err := store.AbortWithEvidence(created.ID, 2100, evidence); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("abort terminal error = %v, want ErrInvalidTransition", err)
		}
		if _, err := store.Unreserve(created.ID, 2100); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("unreserve terminal error = %v, want ErrInvalidTransition", err)
		}
		if _, err := store.MarkActive(created.ID, 2100); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("heartbeat terminal error = %v, want ErrInvalidTransition", err)
		}
		if _, _, err := store.BindWithOptions(created.ID, 2100, BindOptions{PodUID: pod.PodUID}); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("bind terminal error = %v, want ErrInvalidTransition", err)
		}
		if reclaimed, err := store.Reclaim(100000, 1); err != nil || len(reclaimed) != 0 {
			t.Fatalf("reclaim after terminal = %+v err=%v, want none", reclaimed, err)
		}
		if store.Revision() != revision {
			t.Fatalf("rejected terminal transitions changed revision to %d, want %d", store.Revision(), revision)
		}
		current, ok := store.Manager().Get(created.ID)
		if !ok || current.State != model.LeaseReleased || current.EndMillis != 2000 {
			t.Fatalf("terminal lease after rejected transitions = %+v ok=%v", current, ok)
		}
		stored, ok := store.TerminalEvidenceFor(created.ID)
		if !ok || stored != evidence {
			t.Fatalf("terminal evidence = %+v ok=%v, want %+v", stored, ok, evidence)
		}
	})

	t.Run("terminal cannot resurrect", func(t *testing.T) {
		terminal := model.Lease{
			ID: "lease-9", PodID: "pod-restored", PodUID: "pod-uid-restored",
			Placement: conformanceLeasePlacement(), State: model.LeaseReleased,
			StartMillis: 1000, ActivationMillis: 1100, LastActiveMillis: 1100, EndMillis: 2000,
			Slices: 1, MemoryMiB: 1024,
		}
		manager := NewActive()
		if err := manager.Restore([]model.Lease{terminal}); err != nil {
			t.Fatalf("restore terminal lease: %v", err)
		}
		restored, ok := manager.Get(terminal.ID)
		if !ok || restored.State != model.LeaseReleased || restored.EndMillis != 2000 {
			t.Fatalf("restored terminal lease = %+v ok=%v", restored, ok)
		}
		if _, ok := manager.Activate(terminal.ID, 3000); ok {
			t.Fatal("restored terminal lease activated")
		}
		if _, ok := manager.Release(terminal.ID, model.LeaseFailed, 3000); ok {
			t.Fatal("restored terminal lease released again")
		}
		evidence := conformanceLeaseEvidence(terminal.ID, terminal.PodUID, 1500)
		if _, err := manager.ClaimWithEvidence(
			terminal.ID, []model.LeaseState{model.LeaseActive, model.LeasePending},
			model.LeaseExpired, 3000, evidence,
		); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("terminal claim error = %v, want ErrInvalidTransition", err)
		}
		if reclaimed := manager.Reclaim(100000, 1); len(reclaimed) != 0 {
			t.Fatalf("terminal reclaim = %+v, want none", reclaimed)
		}
		current, ok := manager.Get(terminal.ID)
		if !ok || current.State != model.LeaseReleased || current.EndMillis != 2000 {
			t.Fatalf("terminal lease after rejected actions = %+v ok=%v", current, ok)
		}
	})

	t.Run("bound pending protection", func(t *testing.T) {
		store, _ := conformanceActiveStore(t)
		pod := conformanceLeasePod("pod-bound", "pod-uid-bound")
		bound, _, err := store.ReserveWithOptions(
			pod, conformanceLeasePlacement(), conformanceLeaseCard(), 1000,
			CreateOptions{RequestID: "reserve-bound"},
		)
		if err != nil {
			t.Fatalf("reserve bound pending: %v", err)
		}
		if bound.PodUID != pod.PodUID || bound.PodBoundMillis != 1000 {
			t.Fatalf("bound pending lease = %+v", bound)
		}
		revision := store.Revision()
		if reclaimed, err := store.Reclaim(100000, 1); err != nil || len(reclaimed) != 0 {
			t.Fatalf("bound pending reclaim = %+v err=%v, want none", reclaimed, err)
		}
		if _, err := store.Abort(bound.ID, 2000); !errors.Is(err, ErrTerminalEvidenceRequired) {
			t.Fatalf("bound pending abort without evidence error = %v, want ErrTerminalEvidenceRequired", err)
		}
		if _, err := store.Unreserve(bound.ID, 2000); !errors.Is(err, ErrTerminalEvidenceRequired) {
			t.Fatalf("bound pending unreserve without evidence error = %v, want ErrTerminalEvidenceRequired", err)
		}
		if store.Revision() != revision {
			t.Fatalf("rejected bound pending transitions changed revision to %d, want %d", store.Revision(), revision)
		}
		evidence := conformanceLeaseEvidence(bound.ID, bound.PodUID, 1500)
		aborted, err := store.AbortWithEvidence(bound.ID, 2000, evidence)
		if err != nil || aborted.State != model.LeaseFailed {
			t.Fatalf("bound pending abort with evidence = %+v err=%v", aborted, err)
		}
		if reclaimed, err := store.Reclaim(100000, 1); err != nil || len(reclaimed) != 0 {
			t.Fatalf("terminal bound pending reclaim = %+v err=%v, want none", reclaimed, err)
		}
	})

	t.Run("capacity returned once", func(t *testing.T) {
		store, _ := conformanceActiveStore(t)
		pod := conformanceLeasePod("pod-capacity", "pod-uid-capacity")
		active, err := store.Admit(pod, conformanceLeasePlacement(), conformanceLeaseCard(), 1000)
		if err != nil {
			t.Fatalf("admit capacity lease: %v", err)
		}
		snapshot := conformanceSnapshotCard()
		effective := EffectiveCard(snapshot, []model.Lease{active})
		if effective.UsedSlices != 1 || effective.DeclaredFreeMiB != 1024 || effective.MeasuredFreeMiB != 1024 {
			t.Fatalf("effective card with active lease = %+v, want one committed unit", effective)
		}
		evidence := conformanceLeaseEvidence(active.ID, pod.PodUID, 1500)
		if _, _, err := store.CompleteWithOptions(active.ID, 2000, TransitionOptions{
			RequestID: "complete-capacity", Evidence: &evidence,
		}); err != nil {
			t.Fatalf("complete active lease: %v", err)
		}
		terminal, ok := store.Manager().Get(active.ID)
		if !ok || terminal.State != model.LeaseReleased {
			t.Fatalf("terminal lease = %+v ok=%v", terminal, ok)
		}
		effective = EffectiveCard(snapshot, []model.Lease{terminal})
		if effective.UsedSlices != 0 || effective.DeclaredFreeMiB != 2048 || effective.MeasuredFreeMiB != 2048 {
			t.Fatalf("effective card after terminal lease = %+v, want full capacity returned", effective)
		}
		revision := store.Revision()
		if _, err := store.CompleteWithEvidence(active.ID, 2100, evidence); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("duplicate completion error = %v, want ErrInvalidTransition", err)
		}
		if store.Revision() != revision {
			t.Fatalf("duplicate completion changed revision to %d, want %d", store.Revision(), revision)
		}
		nextPod := conformanceLeasePod("pod-capacity-next", "pod-uid-capacity-next")
		next, err := store.Admit(nextPod, conformanceLeasePlacement(), conformanceLeaseCard(), 3000)
		if err != nil {
			t.Fatalf("admit after capacity return: %v", err)
		}
		effective = EffectiveCard(snapshot, []model.Lease{terminal, next})
		if effective.UsedSlices != 1 || effective.DeclaredFreeMiB != 1024 || effective.MeasuredFreeMiB != 1024 {
			t.Fatalf("effective card with replaced lease = %+v, want one committed unit", effective)
		}
	})
}

func TestActiveConformanceEvidenceBinding(t *testing.T) {
	t.Run("active never timer reclaimed", func(t *testing.T) {
		manager := NewActive()
		pod := conformanceLeasePod("pod-active-timer", "pod-uid-active-timer")
		active := manager.Acquire(pod, conformanceLeasePlacement(), 1000)
		if active.ID == "" {
			t.Fatal("acquire active lease failed")
		}
		if reclaimed := manager.Reclaim(100000, 1); len(reclaimed) != 0 {
			t.Fatalf("manager reclaimed active lease: %+v", reclaimed)
		}
		current, ok := manager.Get(active.ID)
		if !ok || current.State != model.LeaseActive || current.EndMillis != 0 {
			t.Fatalf("active lease after reclaim = %+v ok=%v", current, ok)
		}

		store, _ := conformanceActiveStore(t)
		created, err := store.Admit(pod, conformanceLeasePlacement(), conformanceLeaseCard(), 1000)
		if err != nil {
			t.Fatalf("admit active lease: %v", err)
		}
		revision := store.Revision()
		reclaimed, err := store.Reclaim(100000, 1)
		if err != nil || len(reclaimed) != 0 {
			t.Fatalf("store reclaim = %+v err=%v, want none", reclaimed, err)
		}
		if store.Revision() != revision {
			t.Fatalf("reclaim changed revision to %d, want %d", store.Revision(), revision)
		}
		current, ok = store.Manager().Get(created.ID)
		if !ok || current.State != model.LeaseActive || current.EndMillis != 0 {
			t.Fatalf("store active lease after reclaim = %+v ok=%v", current, ok)
		}
	})

	t.Run("incomplete evidence rejected", func(t *testing.T) {
		store, _ := conformanceActiveStore(t)
		pod := conformanceLeasePod("pod-incomplete", "pod-uid-incomplete")
		created, err := store.Admit(pod, conformanceLeasePlacement(), conformanceLeaseCard(), 1000)
		if err != nil {
			t.Fatalf("admit incomplete lease: %v", err)
		}
		revision := store.Revision()
		if _, err := store.Complete(created.ID, 2000); !errors.Is(err, ErrTerminalEvidenceRequired) {
			t.Fatalf("complete without evidence error = %v, want ErrTerminalEvidenceRequired", err)
		}
		for _, evidence := range []TerminalEvidence{
			{ObservedAtMillis: 1500},
			{PodGone: true, ObservedAtMillis: 1500},
			{DeviceReleased: true, ObservedAtMillis: 1500},
		} {
			if _, err := store.CompleteWithEvidence(created.ID, 2000, evidence); !errors.Is(err, ErrTerminalEvidenceRequired) {
				t.Fatalf("complete with partial evidence %+v error = %v, want ErrTerminalEvidenceRequired", evidence, err)
			}
		}
		if store.Revision() != revision {
			t.Fatalf("rejected evidence changed revision to %d, want %d", store.Revision(), revision)
		}
		current, ok := store.Manager().Get(created.ID)
		if !ok || current.State != model.LeaseActive || current.EndMillis != 0 {
			t.Fatalf("lease after rejected evidence = %+v ok=%v", current, ok)
		}
		if _, ok := store.TerminalEvidenceFor(created.ID); ok {
			t.Fatal("rejected evidence was stored")
		}
	})

	t.Run("wrong identity rejected", func(t *testing.T) {
		store, _ := conformanceActiveStore(t)
		pod := conformanceLeasePod("pod-identity", "pod-uid-identity")
		created, _, err := store.ReserveWithOptions(
			pod, conformanceLeasePlacement(), conformanceLeaseCard(), 1000,
			CreateOptions{
				RequestID:    "reserve-identity",
				DeviceID:     "node-a/gpu-0",
				PartitionID:  "part-0",
				ClaimID:      "ns/claim-identity",
				ClaimUID:     "claim-uid-identity",
				AllocationID: "allocation-identity",
				Source:       "placement",
			},
		)
		if err != nil {
			t.Fatalf("reserve identity lease: %v", err)
		}
		if _, err := store.Activate(created.ID, 1100); err != nil {
			t.Fatalf("activate identity lease: %v", err)
		}
		valid := TerminalEvidence{
			PodGone: true, DeviceReleased: true,
			ObservedAtMillis: 1500, PodGoneAtMillis: 1500, DeviceReleasedAtMillis: 1500,
			LeaseID: created.ID, PodUID: pod.PodUID,
			CardID: conformanceLeasePlacement().CardID, Node: conformanceLeasePlacement().Node,
			DeviceID: "node-a/gpu-0", PartitionID: "part-0", ClaimUID: "claim-uid-identity",
		}
		revision := store.Revision()
		cases := []struct {
			name   string
			mutate func(*TerminalEvidence)
		}{
			{name: "lease identity", mutate: func(e *TerminalEvidence) { e.LeaseID = "lease-other" }},
			{name: "pod identity", mutate: func(e *TerminalEvidence) { e.PodUID = "pod-uid-other" }},
			{name: "card identity", mutate: func(e *TerminalEvidence) { e.CardID = "card-other" }},
			{name: "node identity", mutate: func(e *TerminalEvidence) { e.Node = "node-other" }},
			{name: "device identity", mutate: func(e *TerminalEvidence) { e.DeviceID = "node-a/gpu-9" }},
			{name: "partition identity", mutate: func(e *TerminalEvidence) { e.PartitionID = "part-9" }},
			{name: "claim identity", mutate: func(e *TerminalEvidence) { e.ClaimUID = "claim-uid-other" }},
		}
		for _, testCase := range cases {
			evidence := valid
			testCase.mutate(&evidence)
			if _, err := store.CompleteWithEvidence(created.ID, 2000, evidence); !errors.Is(err, ErrInvalidTerminalEvidence) {
				t.Fatalf("%s error = %v, want ErrInvalidTerminalEvidence", testCase.name, err)
			}
		}
		if store.Revision() != revision {
			t.Fatalf("wrong identity evidence changed revision to %d, want %d", store.Revision(), revision)
		}
		current, ok := store.Manager().Get(created.ID)
		if !ok || current.State != model.LeaseActive || current.EndMillis != 0 {
			t.Fatalf("lease after wrong identity evidence = %+v ok=%v", current, ok)
		}
		if _, ok := store.TerminalEvidenceFor(created.ID); ok {
			t.Fatal("wrong identity evidence was stored")
		}
		released, err := store.CompleteWithEvidence(created.ID, 2000, valid)
		if err != nil || released.State != model.LeaseReleased {
			t.Fatalf("valid identity evidence = %+v err=%v", released, err)
		}
	})

	t.Run("invalid future timestamp rejected", func(t *testing.T) {
		store, _ := conformanceActiveStore(t)
		pod := conformanceLeasePod("pod-timestamp", "pod-uid-timestamp")
		created, _, err := store.ReserveWithOptions(
			pod, conformanceLeasePlacement(), conformanceLeaseCard(), 1000,
			CreateOptions{RequestID: "reserve-timestamp"},
		)
		if err != nil {
			t.Fatalf("reserve timestamp lease: %v", err)
		}
		if _, err := store.Activate(created.ID, 1200); err != nil {
			t.Fatalf("activate timestamp lease: %v", err)
		}
		valid := conformanceLeaseEvidence(created.ID, pod.PodUID, 1500)
		revision := store.Revision()
		cases := []struct {
			name           string
			podGone        int64
			deviceReleased int64
			wantErr        error
		}{
			{name: "zero", podGone: 0, deviceReleased: 0, wantErr: ErrTerminalEvidenceRequired},
			{name: "negative", podGone: -1, deviceReleased: 1500, wantErr: ErrInvalidTerminalEvidence},
			{name: "before activation", podGone: 1199, deviceReleased: 1500, wantErr: ErrInvalidTerminalEvidence},
			{name: "future", podGone: 1500, deviceReleased: 2001, wantErr: ErrInvalidTerminalEvidence},
		}
		for _, testCase := range cases {
			evidence := valid
			evidence.PodGoneAtMillis = testCase.podGone
			evidence.DeviceReleasedAtMillis = testCase.deviceReleased
			if _, err := store.CompleteWithEvidence(created.ID, 2000, evidence); !errors.Is(err, testCase.wantErr) {
				t.Fatalf("%s timestamp error = %v, want %v", testCase.name, err, testCase.wantErr)
			}
		}
		if store.Revision() != revision {
			t.Fatalf("invalid timestamp evidence changed revision to %d, want %d", store.Revision(), revision)
		}
		current, ok := store.Manager().Get(created.ID)
		if !ok || current.State != model.LeaseActive || current.EndMillis != 0 {
			t.Fatalf("lease after invalid timestamp evidence = %+v ok=%v", current, ok)
		}

		pendingPod := conformanceLeasePod("pod-timestamp-pending", "pod-uid-timestamp-pending")
		pending, _, err := store.ReserveWithOptions(
			pendingPod, conformanceLeasePlacement(), conformanceLeaseCard(), 1300,
			CreateOptions{RequestID: "reserve-timestamp-pending"},
		)
		if err != nil {
			t.Fatalf("reserve pending timestamp lease: %v", err)
		}
		pendingEvidence := conformanceLeaseEvidence(pending.ID, pendingPod.PodUID, 1500)
		if _, err := store.AbortWithEvidence(pending.ID, 1400, pendingEvidence); !errors.Is(err, ErrInvalidTerminalEvidence) {
			t.Fatalf("pending future evidence error = %v, want ErrInvalidTerminalEvidence", err)
		}
		pendingCurrent, ok := store.Manager().Get(pending.ID)
		if !ok || pendingCurrent.State != model.LeasePending {
			t.Fatalf("pending lease after future evidence = %+v ok=%v", pendingCurrent, ok)
		}
		released, err := store.CompleteWithEvidence(created.ID, 2000, valid)
		if err != nil || released.State != model.LeaseReleased {
			t.Fatalf("valid timestamp evidence = %+v err=%v", released, err)
		}
	})

	t.Run("duplicate terminal replay", func(t *testing.T) {
		store, path := conformanceActiveStore(t)
		pod := conformanceLeasePod("pod-replay-terminal", "pod-uid-replay-terminal")
		created, err := store.Admit(pod, conformanceLeasePlacement(), conformanceLeaseCard(), 1000)
		if err != nil {
			t.Fatalf("admit replay terminal lease: %v", err)
		}
		evidence := conformanceLeaseEvidence(created.ID, pod.PodUID, 1500)
		options := TransitionOptions{RequestID: "complete-replay", Evidence: &evidence}
		completed, replayed, err := store.CompleteWithOptions(created.ID, 2000, options)
		if err != nil || replayed || completed.State != model.LeaseReleased || completed.EndMillis != 2000 {
			t.Fatalf("first complete = %+v replayed=%v err=%v", completed, replayed, err)
		}
		revision := store.Revision()
		again, replayed, err := store.CompleteWithOptions(created.ID, 2100, options)
		if err != nil || !replayed || again.State != model.LeaseReleased || again.EndMillis != 2000 {
			t.Fatalf("matching replay = %+v replayed=%v err=%v", again, replayed, err)
		}
		if store.Revision() != revision {
			t.Fatalf("replay changed revision to %d, want %d", store.Revision(), revision)
		}
		altered := evidence
		altered.PodGoneAtMillis = 1400
		altered.DeviceReleasedAtMillis = 1600
		altered.ObservedAtMillis = 1600
		alteredOptions := TransitionOptions{RequestID: "complete-replay", Evidence: &altered}
		if _, _, err := store.CompleteWithOptions(created.ID, 2200, alteredOptions); !errors.Is(err, ErrInvalidTerminalEvidence) {
			t.Fatalf("altered replay evidence error = %v, want ErrInvalidTerminalEvidence", err)
		}
		partialOptions := TransitionOptions{
			RequestID: "complete-replay",
			Evidence:  &TerminalEvidence{PodGone: true, ObservedAtMillis: 1500},
		}
		if _, _, err := store.CompleteWithOptions(created.ID, 2200, partialOptions); !errors.Is(err, ErrInvalidTerminalEvidence) {
			t.Fatalf("partial replay evidence error = %v, want ErrInvalidTerminalEvidence", err)
		}
		newOptions := TransitionOptions{RequestID: "complete-replay-2", Evidence: &evidence}
		if _, _, err := store.CompleteWithOptions(created.ID, 2300, newOptions); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("new request id on terminal lease error = %v, want ErrInvalidTransition", err)
		}
		reopened, err := OpenActiveStore(path)
		if err != nil {
			t.Fatalf("reopen replay store: %v", err)
		}
		persisted, replayed, err := reopened.CompleteWithOptions(created.ID, 2400, options)
		if err != nil || !replayed || persisted.EndMillis != 2000 || reopened.Revision() != revision {
			t.Fatalf("reopened replay = %+v replayed=%v revision=%d err=%v", persisted, replayed, reopened.Revision(), err)
		}
		stored, ok := reopened.TerminalEvidenceFor(created.ID)
		if !ok || stored != evidence {
			t.Fatalf("persisted evidence = %+v ok=%v, want %+v", stored, ok, evidence)
		}
	})

	t.Run("terminal resurrection rejected", func(t *testing.T) {
		store, path := conformanceActiveStore(t)
		pod := conformanceLeasePod("pod-resurrect", "pod-uid-resurrect")
		created, err := store.Admit(pod, conformanceLeasePlacement(), conformanceLeaseCard(), 1000)
		if err != nil {
			t.Fatalf("admit resurrection lease: %v", err)
		}
		evidence := conformanceLeaseEvidence(created.ID, pod.PodUID, 1500)
		completed, _, err := store.CompleteWithOptions(created.ID, 2000, TransitionOptions{
			RequestID: "complete-resurrect", Evidence: &evidence,
		})
		if err != nil || completed.State != model.LeaseReleased {
			t.Fatalf("complete resurrection lease = %+v err=%v", completed, err)
		}
		reopened, err := OpenActiveStore(path)
		if err != nil {
			t.Fatalf("reopen resurrection store: %v", err)
		}
		restored, ok := reopened.Manager().Get(created.ID)
		if !ok || restored.State != model.LeaseReleased || restored.EndMillis != 2000 {
			t.Fatalf("restored terminal lease = %+v ok=%v", restored, ok)
		}
		if _, err := reopened.Activate(created.ID, 3000); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("reopen activate terminal error = %v, want ErrInvalidTransition", err)
		}
		if _, err := reopened.AbortWithEvidence(created.ID, 3000, evidence); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("reopen abort terminal error = %v, want ErrInvalidTransition", err)
		}
		if _, err := reopened.CompleteWithEvidence(created.ID, 3000, evidence); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("reopen complete terminal error = %v, want ErrInvalidTransition", err)
		}
		if _, ok := reopened.Manager().Release(created.ID, model.LeaseFailed, 3000); ok {
			t.Fatal("reopened terminal lease was released again")
		}
		if reclaimed, err := reopened.Reclaim(100000, 1); err != nil || len(reclaimed) != 0 {
			t.Fatalf("reopened terminal reclaim = %+v err=%v, want none", reclaimed, err)
		}

		manager := NewActive()
		if err := manager.RestoreWithEvidence([]model.Lease{restored}, map[string]TerminalEvidence{created.ID: evidence}); err != nil {
			t.Fatalf("restore terminal lease with evidence: %v", err)
		}
		current, ok := manager.Get(created.ID)
		if !ok || current.State != model.LeaseReleased {
			t.Fatalf("manager restored terminal lease = %+v ok=%v", current, ok)
		}
		if _, ok := manager.Activate(created.ID, 3000); ok {
			t.Fatal("manager restored terminal lease activated")
		}
		if _, err := manager.ClaimWithEvidence(
			created.ID, []model.LeaseState{model.LeaseActive, model.LeasePending},
			model.LeaseExpired, 3000, evidence,
		); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("manager terminal claim error = %v, want ErrInvalidTransition", err)
		}
		stored, ok := manager.TerminalEvidenceFor(created.ID)
		if !ok || stored != evidence {
			t.Fatalf("manager restored evidence = %+v ok=%v, want %+v", stored, ok, evidence)
		}
	})

	t.Run("capacity released exactly once", func(t *testing.T) {
		manager := NewActive()
		pod := conformanceLeasePod("pod-release-once", "pod-uid-release-once")
		active := manager.Acquire(pod, conformanceLeasePlacement(), 1000)
		if active.ID == "" {
			t.Fatal("acquire active lease failed")
		}
		evidence := conformanceLeaseEvidence(active.ID, pod.PodUID, 1500)
		released, err := manager.ClaimWithEvidence(
			active.ID, []model.LeaseState{model.LeaseActive}, model.LeaseReleased, 2000, evidence,
		)
		if err != nil || released.State != model.LeaseReleased || released.EndMillis != 2000 {
			t.Fatalf("first claim = %+v err=%v", released, err)
		}
		if _, ok := manager.Claim(active.ID, []model.LeaseState{model.LeaseActive}, model.LeaseFailed, 2001); ok {
			t.Fatal("second capacity claim succeeded")
		}
		if _, err := manager.ClaimWithEvidence(
			active.ID, []model.LeaseState{model.LeaseActive}, model.LeaseFailed, 2001, evidence,
		); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("second evidence claim error = %v, want ErrInvalidTransition", err)
		}
		if reclaimed := manager.Reclaim(100000, 1); len(reclaimed) != 0 {
			t.Fatalf("terminal lease reclaimed = %+v, want none", reclaimed)
		}
		current, ok := manager.Get(active.ID)
		if !ok || current.State != model.LeaseReleased || current.EndMillis != 2000 {
			t.Fatalf("lease after repeated release = %+v ok=%v", current, ok)
		}
		stored, ok := manager.TerminalEvidenceFor(active.ID)
		if !ok || stored != evidence {
			t.Fatalf("stored evidence = %+v ok=%v, want %+v", stored, ok, evidence)
		}

		store, _ := conformanceActiveStore(t)
		created, err := store.Admit(pod, conformanceLeasePlacement(), conformanceLeaseCard(), 1000)
		if err != nil {
			t.Fatalf("admit release-once lease: %v", err)
		}
		storeEvidence := conformanceLeaseEvidence(created.ID, pod.PodUID, 1500)
		if _, _, err := store.CompleteWithOptions(created.ID, 2000, TransitionOptions{
			RequestID: "complete-release-once", Evidence: &storeEvidence,
		}); err != nil {
			t.Fatalf("complete release-once lease: %v", err)
		}
		revision := store.Revision()
		if _, err := store.CompleteWithEvidence(created.ID, 2100, storeEvidence); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("duplicate store completion error = %v, want ErrInvalidTransition", err)
		}
		if store.Revision() != revision {
			t.Fatalf("duplicate completion changed revision to %d, want %d", store.Revision(), revision)
		}
		snapshot := store.Manager().TerminalEvidenceSnapshot()
		if len(snapshot) != 1 || snapshot[created.ID] != storeEvidence {
			t.Fatalf("terminal evidence snapshot = %+v, want exactly one record", snapshot)
		}
	})

	t.Run("unbound active rejected", func(t *testing.T) {
		store, _ := conformanceActiveStore(t)
		if _, err := store.Admit(
			conformanceLeasePod("pod-unbound", ""),
			conformanceLeasePlacement(), conformanceLeaseCard(), 1000,
		); !errors.Is(err, ErrPodUIDRequired) {
			t.Fatalf("active admit without pod_uid error = %v, want ErrPodUIDRequired", err)
		}
		pending, _, err := store.ReserveWithOptions(
			conformanceLeasePod("pod-unbound-pending", ""),
			conformanceLeasePlacement(), conformanceLeaseCard(), 1000,
			CreateOptions{RequestID: "reserve-unbound"},
		)
		if err != nil {
			t.Fatalf("reserve unbound pending: %v", err)
		}
		if _, err := store.Activate(pending.ID, 1100); !errors.Is(err, ErrPodUIDRequired) {
			t.Fatalf("activate without pod_uid error = %v, want ErrPodUIDRequired", err)
		}
		current, ok := store.Manager().Get(pending.ID)
		if !ok || current.State != model.LeasePending || current.ActivationMillis != 0 {
			t.Fatalf("unbound lease after rejected activation = %+v ok=%v", current, ok)
		}

		active, err := store.Admit(
			conformanceLeasePod("pod-identity-required", "pod-uid-identity-required"),
			conformanceLeasePlacement(), conformanceLeaseCard(), 1200,
		)
		if err != nil {
			t.Fatalf("admit identity-required lease: %v", err)
		}
		evidence := conformanceLeaseEvidence(active.ID, active.PodUID, 1500)
		evidence.PodUID = ""
		if _, err := store.CompleteWithEvidence(active.ID, 2000, evidence); !errors.Is(err, ErrInvalidTerminalEvidence) {
			t.Fatalf("active evidence without pod_uid error = %v, want ErrInvalidTerminalEvidence", err)
		}
		if _, _, err := store.BindWithOptions(active.ID, 1900, BindOptions{PodUID: "pod-uid-late"}); !errors.Is(err, ErrConflict) {
			t.Fatalf("late pod_uid bind on active lease error = %v, want ErrConflict", err)
		}
		stillActive, ok := store.Manager().Get(active.ID)
		if !ok || stillActive.State != model.LeaseActive || stillActive.PodUID != active.PodUID {
			t.Fatalf("active lease after rejected identity changes = %+v ok=%v", stillActive, ok)
		}
	})
}
