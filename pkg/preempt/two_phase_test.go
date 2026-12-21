package preempt

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/directory"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/evaluate"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/execute"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func newSubmitRecorder() (*int, TwoPhaseHooks) {
	calls := 0
	return &calls, TwoPhaseHooks{
		SubmitEviction: func(model.Lease, string, string, int64) error {
			calls++
			return nil
		},
	}
}

func startedTwoPhase(t *testing.T, fixture preemptFixture, hooks TwoPhaseHooks, nowMillis int64) (*TwoPhaseEviction, TwoPhaseSnapshot) {
	t.Helper()
	coordinator, err := NewTwoPhaseEviction(fixture.exec, hooks)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := coordinator.Start(fixture.req, fixture.plan, fixture.placement, TwoPhaseConfig{
		AttemptID: "attempt-1", RequestPrefix: "preempt-1",
	}, nowMillis)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	return coordinator, snapshot
}

func rebuildExecutorFromLeases(t *testing.T, leases []model.Lease, evidence ...map[string]lease.TerminalEvidence) *execute.Executor {
	t.Helper()
	card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096, DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096}
	dir := directory.New([]model.Card{card})
	for _, record := range leases {
		if record.State != model.LeaseActive && record.State != model.LeasePending {
			continue
		}
		pod := model.Pod{ID: record.PodID, Slices: record.Slices, MemoryMiB: record.MemoryMiB, Tenant: record.Tenant, Sensitive: record.Sensitive}
		if _, ok := dir.TryBind(record.Placement.CardID, pod); !ok {
			t.Fatalf("rebuild directory for lease %q failed", record.ID)
		}
	}
	manager := lease.New()
	var stored map[string]lease.TerminalEvidence
	if len(evidence) > 0 {
		stored = evidence[0]
	}
	if err := manager.RestoreWithEvidence(leases, stored); err != nil {
		t.Fatalf("restore leases: %v", err)
	}
	return &execute.Executor{Directory: dir, Leases: manager, Recorder: &evaluate.Recorder{}}
}

func requireVictimPhases(t *testing.T, snapshot TwoPhaseSnapshot, want ...TwoPhaseVictimPhase) {
	t.Helper()
	if len(snapshot.Victims) != len(want) {
		t.Fatalf("victims = %+v, want %d phases", snapshot.Victims, len(want))
	}
	for index, phase := range want {
		if snapshot.Victims[index].Phase != phase {
			t.Fatalf("victim %d phase = %s, want %s", index, snapshot.Victims[index].Phase, phase)
		}
	}
}

func TestTwoPhaseHappyPathReleasesOnlyAfterBothEvidenceAndRebinds(t *testing.T) {
	fixture := newPreemptFixture(t)
	clock := newFakeEvictionClock(1000)
	calls, hooks := newSubmitRecorder()
	coordinator, snapshot := startedTwoPhase(t, fixture, hooks, clock.now())
	if snapshot.Status != TwoPhaseStatusDraining {
		t.Fatalf("status = %s, want draining", snapshot.Status)
	}
	requireVictimPhases(t, snapshot, TwoPhaseVictimDraining, TwoPhaseVictimDraining)
	if *calls != 2 {
		t.Fatalf("submission calls = %d, want 2", *calls)
	}
	cardBefore, _ := fixture.dir.Card("card-a")
	if cardBefore.UsedSlices != 2 || cardBefore.DeclaredFreeMiB != 0 {
		t.Fatalf("submission prematurely released capacity: %+v", cardBefore)
	}
	for _, victim := range []model.Lease{fixture.v1, fixture.v2} {
		current, ok := fixture.exec.Leases.Get(victim.ID)
		if !ok || current.State != model.LeaseActive {
			t.Fatalf("victim %q state after submission = %+v, want active", victim.ID, current)
		}
	}
	if _, err := coordinator.Rebind(clock.advance(10)); !errors.Is(err, ErrTwoPhaseRebindNotAllowed) {
		t.Fatalf("early rebind error = %v, want ErrTwoPhaseRebindNotAllowed", err)
	}
	if len(fixture.exec.Leases.List()) != 2 {
		t.Fatalf("early rebind admitted a pod: %+v", fixture.exec.Leases.List())
	}
	cardAfterEarly, _ := fixture.dir.Card("card-a")
	if cardAfterEarly != cardBefore {
		t.Fatalf("early rebind changed directory: got %+v, want %+v", cardAfterEarly, cardBefore)
	}

	// Pod-gone alone keeps the victim active and committed.
	snapshot, err := coordinator.ObservePodGone(fixture.v1.ID, "pod-gone-v1", clock.advance(100))
	if err != nil {
		t.Fatalf("ObservePodGone: %v", err)
	}
	requireVictimPhases(t, snapshot, TwoPhaseVictimDraining, TwoPhaseVictimDraining)
	if current, _ := fixture.exec.Leases.Get(fixture.v1.ID); current.State != model.LeaseActive {
		t.Fatalf("pod-gone alone terminalized victim: %+v", current)
	}
	cardPartial, _ := fixture.dir.Card("card-a")
	if cardPartial != cardBefore {
		t.Fatalf("pod-gone alone returned capacity: got %+v, want %+v", cardPartial, cardBefore)
	}

	// Device release completes both facts and releases only this victim.
	snapshot, err = coordinator.ObserveDeviceReleased(fixture.v1.ID, "device-released-v1", clock.advance(100))
	if err != nil {
		t.Fatalf("ObserveDeviceReleased: %v", err)
	}
	requireVictimPhases(t, snapshot, TwoPhaseVictimReleased, TwoPhaseVictimDraining)
	if !snapshot.Victims[0].CapacityReturned {
		t.Fatal("released victim did not report returned capacity")
	}
	releasedV1, _ := fixture.exec.Leases.Get(fixture.v1.ID)
	if releasedV1.State != model.LeaseFailed {
		t.Fatalf("victim v1 state = %s, want failed", releasedV1.State)
	}
	if stored, ok := fixture.exec.Leases.TerminalEvidenceFor(fixture.v1.ID); !ok || !stored.PodGone || !stored.DeviceReleased {
		t.Fatalf("victim evidence = %+v ok=%v", stored, ok)
	}
	cardMid, _ := fixture.dir.Card("card-a")
	if cardMid.UsedSlices != 1 || cardMid.DeclaredFreeMiB != 2048 || cardMid.MeasuredFreeMiB != 2048 {
		t.Fatalf("card after first release = %+v, want one victim still committed", cardMid)
	}
	if _, err := coordinator.Rebind(clock.advance(10)); !errors.Is(err, ErrTwoPhaseRebindNotAllowed) {
		t.Fatalf("partial release rebind error = %v, want ErrTwoPhaseRebindNotAllowed", err)
	}

	// Second victim drains in the opposite evidence order.
	if _, err := coordinator.ObserveDeviceReleased(fixture.v2.ID, "device-released-v2", clock.advance(100)); err != nil {
		t.Fatalf("ObserveDeviceReleased v2: %v", err)
	}
	snapshot, err = coordinator.ObservePodGone(fixture.v2.ID, "pod-gone-v2", clock.advance(100))
	if err != nil {
		t.Fatalf("ObservePodGone v2: %v", err)
	}
	if snapshot.Status != TwoPhaseStatusReleased {
		t.Fatalf("status after both releases = %s, want released", snapshot.Status)
	}
	requireVictimPhases(t, snapshot, TwoPhaseVictimReleased, TwoPhaseVictimReleased)
	cardReleased, _ := fixture.dir.Card("card-a")
	if cardReleased.UsedSlices != 0 || cardReleased.DeclaredFreeMiB != 4096 || cardReleased.MeasuredFreeMiB != 4096 {
		t.Fatalf("card after all releases = %+v, want full card free", cardReleased)
	}

	result, err := coordinator.Rebind(clock.advance(100))
	if err != nil {
		t.Fatalf("Rebind: %v", err)
	}
	if result.LeaseID == "" || len(result.Evicted) != 2 {
		t.Fatalf("rebind result = %+v", result)
	}
	incoming, ok := fixture.exec.Leases.Get(result.LeaseID)
	if !ok || incoming.State != model.LeaseActive || incoming.PodID != "incoming" {
		t.Fatalf("incoming lease = %+v ok=%v", incoming, ok)
	}
	cardFinal, _ := fixture.dir.Card("card-a")
	if cardFinal.UsedSlices != 1 || cardFinal.DeclaredFreeMiB != 0 || cardFinal.MeasuredFreeMiB != 0 {
		t.Fatalf("card after rebind = %+v", cardFinal)
	}
	rebound := coordinator.Snapshot()
	if rebound.Status != TwoPhaseStatusRebound || rebound.IncomingLeaseID != result.LeaseID {
		t.Fatalf("rebound snapshot = %+v", rebound)
	}
	if _, err := coordinator.Rebind(clock.advance(100)); !errors.Is(err, ErrTwoPhaseAlreadyRebound) {
		t.Fatalf("second rebind error = %v, want ErrTwoPhaseAlreadyRebound", err)
	}
}

func TestTwoPhaseOutOfOrderEvidence(t *testing.T) {
	fixture := newPreemptFixture(t)
	clock := newFakeEvictionClock(2000)
	coordinator, _ := startedTwoPhase(t, fixture, mustSubmitHooks(t), clock.now())
	cardBefore, _ := fixture.dir.Card("card-a")
	for _, victim := range []model.Lease{fixture.v1, fixture.v2} {
		snapshot, err := coordinator.ObserveDeviceReleased(victim.ID, "device-"+victim.ID, clock.advance(100))
		if err != nil {
			t.Fatalf("ObserveDeviceReleased %s: %v", victim.ID, err)
		}
		if snapshot.Status != TwoPhaseStatusDraining {
			t.Fatalf("status after device release = %s, want draining", snapshot.Status)
		}
		if current, _ := fixture.exec.Leases.Get(victim.ID); current.State != model.LeaseActive {
			t.Fatalf("device release alone terminalized victim %q: %+v", victim.ID, current)
		}
		card, _ := fixture.dir.Card("card-a")
		if card != cardBefore {
			t.Fatalf("device release alone returned capacity: got %+v, want %+v", card, cardBefore)
		}
	}
	snapshot := coordinator.Snapshot()
	requireVictimPhases(t, snapshot, TwoPhaseVictimDraining, TwoPhaseVictimDraining)
	for _, victim := range snapshot.Victims {
		if victim.Lifecycle.State != EvictionStateAwaitingPodGone {
			t.Fatalf("lifecycle state after device release = %s, want awaiting_pod_gone", victim.Lifecycle.State)
		}
	}
	if _, err := coordinator.Rebind(clock.advance(100)); !errors.Is(err, ErrTwoPhaseRebindNotAllowed) {
		t.Fatalf("rebind before pod gone error = %v, want ErrTwoPhaseRebindNotAllowed", err)
	}
	for index, victim := range []model.Lease{fixture.v1, fixture.v2} {
		snapshot, err := coordinator.ObservePodGone(victim.ID, "pod-"+victim.ID, clock.advance(100))
		if err != nil {
			t.Fatalf("ObservePodGone %s: %v", victim.ID, err)
		}
		if snapshot.Victims[index].Phase != TwoPhaseVictimReleased {
			t.Fatalf("victim %s phase after pod gone = %s, want released", victim.ID, snapshot.Victims[index].Phase)
		}
		if index == 0 && snapshot.Status != TwoPhaseStatusDraining {
			t.Fatalf("status after first pod gone = %s, want draining", snapshot.Status)
		}
	}
	if snapshot := coordinator.Snapshot(); snapshot.Status != TwoPhaseStatusReleased {
		t.Fatalf("status after both pod gone = %s, want released", snapshot.Status)
	}
	if result, err := coordinator.Rebind(clock.advance(100)); err != nil || result.LeaseID == "" {
		t.Fatalf("Rebind after out-of-order evidence = %+v, %v", result, err)
	}
}

func TestTwoPhaseMissingEvidenceAndReplay(t *testing.T) {
	fixture := newPreemptFixture(t)
	clock := newFakeEvictionClock(1000)
	_, hooks := newSubmitRecorder()
	coordinator, _ := startedTwoPhase(t, fixture, hooks, clock.now())
	cardBefore, _ := fixture.dir.Card("card-a")

	if _, err := coordinator.ObservePodGone(fixture.v1.ID, "pod-gone-v1", clock.advance(100)); err != nil {
		t.Fatal(err)
	}
	// Repeating the same request is an idempotent replay with no state change.
	replayed, err := coordinator.ObservePodGone(fixture.v1.ID, "pod-gone-v1", clock.advance(100))
	if err != nil {
		t.Fatalf("replayed observation: %v", err)
	}
	if replayed.Victims[0].Phase != TwoPhaseVictimDraining {
		t.Fatalf("replay changed victim phase: %+v", replayed.Victims[0])
	}
	if _, err := coordinator.ObserveDeviceReleased(fixture.v2.ID, "device-released-v2", clock.advance(100)); err != nil {
		t.Fatal(err)
	}
	snapshot := coordinator.Snapshot()
	requireVictimPhases(t, snapshot, TwoPhaseVictimDraining, TwoPhaseVictimDraining)
	for _, victim := range []model.Lease{fixture.v1, fixture.v2} {
		current, _ := fixture.exec.Leases.Get(victim.ID)
		if current.State != model.LeaseActive {
			t.Fatalf("missing evidence terminalized victim %q: %+v", victim.ID, current)
		}
	}
	card, _ := fixture.dir.Card("card-a")
	if card != cardBefore {
		t.Fatalf("missing evidence changed directory: got %+v, want %+v", card, cardBefore)
	}
	if _, err := coordinator.Rebind(clock.advance(100)); !errors.Is(err, ErrTwoPhaseRebindNotAllowed) {
		t.Fatalf("rebind with missing evidence error = %v, want ErrTwoPhaseRebindNotAllowed", err)
	}
	if len(fixture.exec.Leases.List()) != 2 {
		t.Fatalf("missing evidence admitted a pod: %+v", fixture.exec.Leases.List())
	}
}

func TestTwoPhaseRollbackAfterSubmissionNeverResurrectsVictim(t *testing.T) {
	t.Run("rollback before submission is local and capacity neutral", func(t *testing.T) {
		fixture := newPreemptFixture(t)
		clock := newFakeEvictionClock(1000)
		hookErr := errors.New("eviction API rejected")
		coordinator, err := NewTwoPhaseEviction(fixture.exec, TwoPhaseHooks{
			SubmitEviction: func(model.Lease, string, string, int64) error { return hookErr },
		})
		if err != nil {
			t.Fatal(err)
		}
		snapshot, startErr := coordinator.Start(fixture.req, fixture.plan, fixture.placement,
			TwoPhaseConfig{AttemptID: "attempt-fail", RequestPrefix: "preempt-fail"}, clock.now())
		if !errors.Is(startErr, hookErr) {
			t.Fatalf("Start error = %v, want hook error", startErr)
		}
		if snapshot.Status != TwoPhaseStatusFailed {
			t.Fatalf("status = %s, want failed", snapshot.Status)
		}
		rolledBack, rollbackErr := coordinator.Rollback(clock.advance(100))
		if rollbackErr != nil {
			t.Fatalf("Rollback before submission: %v", rollbackErr)
		}
		if rolledBack.Status != TwoPhaseStatusAborted {
			t.Fatalf("status after rollback = %s, want aborted", rolledBack.Status)
		}
		for _, victim := range []model.Lease{fixture.v1, fixture.v2} {
			if current, _ := fixture.exec.Leases.Get(victim.ID); current.State != model.LeaseActive {
				t.Fatalf("rollback changed victim %q: %+v", victim.ID, current)
			}
		}
	})

	t.Run("rollback after accepted submission is refused and never resurrects", func(t *testing.T) {
		fixture := newPreemptFixture(t)
		clock := newFakeEvictionClock(1000)
		secondError := errors.New("second eviction rejected")
		submissions := 0
		coordinator, err := NewTwoPhaseEviction(fixture.exec, TwoPhaseHooks{
			SubmitEviction: func(model.Lease, string, string, int64) error {
				submissions++
				if submissions == 2 {
					return secondError
				}
				return nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		snapshot, startErr := coordinator.Start(fixture.req, fixture.plan, fixture.placement,
			TwoPhaseConfig{AttemptID: "attempt-partial", RequestPrefix: "preempt-partial"}, clock.now())
		if !errors.Is(startErr, secondError) {
			t.Fatalf("Start error = %v, want second submission error", startErr)
		}
		if snapshot.Status != TwoPhaseStatusFailed {
			t.Fatalf("status = %s, want failed", snapshot.Status)
		}
		requireVictimPhases(t, snapshot, TwoPhaseVictimDraining, TwoPhaseVictimFailed)
		cardBefore, _ := fixture.dir.Card("card-a")
		if cardBefore.UsedSlices != 2 || cardBefore.DeclaredFreeMiB != 0 {
			t.Fatalf("partial submission released capacity: %+v", cardBefore)
		}
		refusedSnapshot, rollbackErr := coordinator.Rollback(clock.advance(100))
		if !errors.Is(rollbackErr, ErrTwoPhaseRollbackRefused) {
			t.Fatalf("Rollback after submission error = %v, want ErrTwoPhaseRollbackRefused", rollbackErr)
		}
		if refusedSnapshot.Victims[0].Phase != TwoPhaseVictimDraining {
			t.Fatalf("refused rollback changed draining victim: %+v", refusedSnapshot.Victims[0])
		}
		for _, victim := range []model.Lease{fixture.v1, fixture.v2} {
			if current, _ := fixture.exec.Leases.Get(victim.ID); current.State != model.LeaseActive {
				t.Fatalf("refused rollback changed victim %q: %+v", victim.ID, current)
			}
		}
		cardAfter, _ := fixture.dir.Card("card-a")
		if cardAfter != cardBefore {
			t.Fatalf("refused rollback changed directory: got %+v, want %+v", cardAfter, cardBefore)
		}

		// The remotely evicted victim can still be observed and released; the
		// rejected victim never rebinds or resurrects.
		if _, err := coordinator.ObservePodGone(fixture.v1.ID, "pod-gone-v1", clock.advance(100)); err != nil {
			t.Fatal(err)
		}
		releasedSnapshot, err := coordinator.ObserveDeviceReleased(fixture.v1.ID, "device-released-v1", clock.advance(100))
		if err != nil {
			t.Fatal(err)
		}
		if releasedSnapshot.Victims[0].Phase != TwoPhaseVictimReleased ||
			releasedSnapshot.Victims[1].Phase != TwoPhaseVictimFailed ||
			releasedSnapshot.Status != TwoPhaseStatusFailed {
			t.Fatalf("post-failure snapshot = %+v", releasedSnapshot)
		}
		if current, _ := fixture.exec.Leases.Get(fixture.v1.ID); current.State != model.LeaseFailed {
			t.Fatalf("draining victim was not terminalized: %+v", current)
		}
		if current, _ := fixture.exec.Leases.Get(fixture.v2.ID); current.State != model.LeaseActive {
			t.Fatalf("unsubmitted victim changed state: %+v", current)
		}
		cardAfterRelease, _ := fixture.dir.Card("card-a")
		if cardAfterRelease.UsedSlices != 1 || cardAfterRelease.DeclaredFreeMiB != 2048 {
			t.Fatalf("card after draining victim release = %+v", cardAfterRelease)
		}
		if _, err := coordinator.Rollback(clock.advance(100)); !errors.Is(err, ErrTwoPhaseRollbackRefused) {
			t.Fatalf("second rollback error = %v, want ErrTwoPhaseRollbackRefused", err)
		}
		if _, err := coordinator.Rebind(clock.advance(100)); !errors.Is(err, ErrTwoPhaseRebindNotAllowed) {
			t.Fatalf("rebind after failed attempt error = %v, want ErrTwoPhaseRebindNotAllowed", err)
		}
	})

	t.Run("rollback after release refuses to resurrect terminal victims", func(t *testing.T) {
		fixture := newPreemptFixture(t)
		clock := newFakeEvictionClock(1000)
		coordinator, _ := startedTwoPhase(t, fixture, mustSubmitHooks(t), clock.now())
		for _, victim := range []model.Lease{fixture.v1, fixture.v2} {
			if _, err := coordinator.ObservePodGone(victim.ID, "pod-gone-"+victim.ID, clock.advance(100)); err != nil {
				t.Fatal(err)
			}
			if _, err := coordinator.ObserveDeviceReleased(victim.ID, "device-released-"+victim.ID, clock.advance(100)); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := coordinator.Rollback(clock.advance(100)); !errors.Is(err, ErrTwoPhaseRollbackRefused) {
			t.Fatalf("rollback after release error = %v, want ErrTwoPhaseRollbackRefused", err)
		}
		for _, victim := range []model.Lease{fixture.v1, fixture.v2} {
			if current, _ := fixture.exec.Leases.Get(victim.ID); current.State != model.LeaseFailed {
				t.Fatalf("released victim %q changed state: %+v", victim.ID, current)
			}
		}
		card, _ := fixture.dir.Card("card-a")
		if card.UsedSlices != 0 || card.DeclaredFreeMiB != 4096 {
			t.Fatalf("rollback after release changed capacity: %+v", card)
		}
	})
}

func mustSubmitHooks(t *testing.T) TwoPhaseHooks {
	t.Helper()
	return TwoPhaseHooks{SubmitEviction: func(model.Lease, string, string, int64) error { return nil }}
}

func TestTwoPhaseRebindFailureKeepsReleasedCapacity(t *testing.T) {
	fixture := newPreemptFixture(t)
	clock := newFakeEvictionClock(1000)
	coordinator, _ := startedTwoPhase(t, fixture, mustSubmitHooks(t), clock.now())
	for _, victim := range []model.Lease{fixture.v1, fixture.v2} {
		if _, err := coordinator.ObservePodGone(victim.ID, "pod-gone-"+victim.ID, clock.advance(100)); err != nil {
			t.Fatal(err)
		}
		if _, err := coordinator.ObserveDeviceReleased(victim.ID, "device-released-"+victim.ID, clock.advance(100)); err != nil {
			t.Fatal(err)
		}
	}
	// A failed incoming bind must leave victims terminal and capacity free.
	coordinator.hooks.BindIncoming = func(*execute.Tx, model.Pod, model.Placement, int64) model.Lease {
		return model.Lease{}
	}
	result, err := coordinator.Rebind(clock.advance(100))
	if !errors.Is(err, ErrTwoPhaseBindFailed) {
		t.Fatalf("Rebind error = %v, want ErrTwoPhaseBindFailed", err)
	}
	if len(result.Evicted) != 2 {
		t.Fatalf("failed rebind evicted list = %+v, want two victims", result.Evicted)
	}
	for _, victim := range []model.Lease{fixture.v1, fixture.v2} {
		if current, _ := fixture.exec.Leases.Get(victim.ID); current.State != model.LeaseFailed {
			t.Fatalf("failed rebind resurrected victim %q: %+v", victim.ID, current)
		}
	}
	card, _ := fixture.dir.Card("card-a")
	if card.UsedSlices != 0 || card.DeclaredFreeMiB != 4096 || card.MeasuredFreeMiB != 4096 {
		t.Fatalf("failed rebind changed returned capacity: %+v", card)
	}
	// The caller may retry the bind after the failure.
	coordinator.hooks.BindIncoming = nil
	result, err = coordinator.Rebind(clock.advance(100))
	if err != nil || result.LeaseID == "" {
		t.Fatalf("retry Rebind = %+v, %v", result, err)
	}
	if current, ok := fixture.exec.Leases.Get(result.LeaseID); !ok || current.State != model.LeaseActive {
		t.Fatalf("retried incoming lease = %+v ok=%v", current, ok)
	}
}

func TestTwoPhaseRestartRestoreReplayAndAdoption(t *testing.T) {
	fixture := newPreemptFixture(t)
	clock := newFakeEvictionClock(1000)
	coordinator, _ := startedTwoPhase(t, fixture, mustSubmitHooks(t), clock.now())
	if _, err := coordinator.ObservePodGone(fixture.v1.ID, "pod-gone-v1", clock.advance(100)); err != nil {
		t.Fatal(err)
	}
	snapshot := coordinator.Snapshot()
	encoded, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	var persisted TwoPhaseSnapshot
	if err := json.Unmarshal(encoded, &persisted); err != nil {
		t.Fatalf("unmarshal snapshot: %v", err)
	}
	snapshot = persisted
	activeLeases := fixture.exec.Leases.Snapshot()
	restartedExec := rebuildExecutorFromLeases(t, activeLeases)
	restarted, err := NewTwoPhaseEviction(restartedExec, mustSubmitHooks(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := restarted.Restore(snapshot); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	cardRestored, _ := restartedExec.Directory.Card("card-a")
	if cardRestored.UsedSlices != 2 || cardRestored.DeclaredFreeMiB != 0 {
		t.Fatalf("Restore mutated directory capacity: %+v", cardRestored)
	}
	if current, _ := restartedExec.Leases.Get(fixture.v1.ID); current.State != model.LeaseActive {
		t.Fatalf("Restore terminalized victim: %+v", current)
	}

	// Replaying the already accepted observation after the restart is a no-op.
	replayed, err := restarted.ObservePodGone(fixture.v1.ID, "pod-gone-v1", clock.advance(100))
	if err != nil {
		t.Fatalf("replayed observation after restore: %v", err)
	}
	if replayed.Victims[0].Phase != TwoPhaseVictimDraining {
		t.Fatalf("replayed observation after restore changed phase: %+v", replayed.Victims[0])
	}
	if current, _ := restartedExec.Leases.Get(fixture.v1.ID); current.State != model.LeaseActive {
		t.Fatalf("replayed observation after restore terminalized victim: %+v", current)
	}

	// Completing evidence after the restart releases exactly once and rebinds.
	if _, err := restarted.ObserveDeviceReleased(fixture.v1.ID, "device-released-v1", clock.advance(100)); err != nil {
		t.Fatalf("ObserveDeviceReleased v1 after restore: %v", err)
	}
	for _, kind := range []EvictionObservationKind{EvictionObservationPodGone, EvictionObservationDeviceReleased} {
		requestID := "pod-gone-v2"
		if kind == EvictionObservationDeviceReleased {
			requestID = "device-released-v2"
		}
		if _, err := restarted.Observe(fixture.v2.ID, EvictionObservation{
			Kind: kind, RequestID: requestID, AttemptID: "attempt-1", NowMillis: clock.advance(100),
		}); err != nil {
			t.Fatalf("Observe(%s) after restore: %v", kind, err)
		}
	}
	result, err := restarted.Rebind(clock.advance(100))
	if err != nil || result.LeaseID == "" {
		t.Fatalf("Rebind after restore = %+v, %v", result, err)
	}
	if card, _ := restartedExec.Directory.Card("card-a"); card.UsedSlices != 1 || card.DeclaredFreeMiB != 0 {
		t.Fatalf("card after adopted rebind = %+v", card)
	}
}

func TestTwoPhaseAdoptionAfterTerminalLeaseWithoutDoubleRelease(t *testing.T) {
	fixture := newPreemptFixture(t)
	clock := newFakeEvictionClock(1000)
	coordinator, _ := startedTwoPhase(t, fixture, mustSubmitHooks(t), clock.now())
	staleSnapshot := coordinator.Snapshot()
	if _, err := coordinator.ObservePodGone(fixture.v1.ID, "pod-gone-v1", clock.advance(100)); err != nil {
		t.Fatal(err)
	}
	if _, err := coordinator.ObserveDeviceReleased(fixture.v1.ID, "device-released-v1", clock.advance(100)); err != nil {
		t.Fatal(err)
	}
	// Simulate a crash after the victim lease was persisted terminal but
	// before the attempt snapshot recorded its release.
	restartedExec := rebuildExecutorFromLeases(t, fixture.exec.Leases.Snapshot(), fixture.exec.Leases.TerminalEvidenceSnapshot())
	cardBefore, _ := restartedExec.Directory.Card("card-a")
	if cardBefore.UsedSlices != 1 || cardBefore.DeclaredFreeMiB != 2048 {
		t.Fatalf("restart directory = %+v, want only v2 committed", cardBefore)
	}
	restarted, err := NewTwoPhaseEviction(restartedExec, mustSubmitHooks(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := restarted.Adopt(staleSnapshot); err != nil {
		t.Fatalf("Adopt stale snapshot: %v", err)
	}
	if _, err := restarted.ObservePodGone(fixture.v1.ID, "pod-gone-v1-after", clock.advance(100)); err != nil {
		t.Fatal(err)
	}
	snapshot, err := restarted.ObserveDeviceReleased(fixture.v1.ID, "device-released-v1-after", clock.advance(100))
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Victims[0].Phase != TwoPhaseVictimReleased || snapshot.Victims[0].CapacityReturned {
		t.Fatalf("adopted released victim = %+v, want released without second capacity return", snapshot.Victims[0])
	}
	cardAfter, _ := restartedExec.Directory.Card("card-a")
	if cardAfter != cardBefore {
		t.Fatalf("adopted release returned capacity twice: got %+v, want %+v", cardAfter, cardBefore)
	}
}

func TestTwoPhaseRestoreRejectsInvalidSnapshotFailClosed(t *testing.T) {
	fixture := newPreemptFixture(t)
	clock := newFakeEvictionClock(1000)
	coordinator, _ := startedTwoPhase(t, fixture, mustSubmitHooks(t), clock.now())
	validSnapshot := coordinator.Snapshot()
	cardBefore, _ := fixture.dir.Card("card-a")

	// Claiming released without both evidence violates the lifecycle snapshot.
	corrupted := validSnapshot
	corrupted.Victims = append([]TwoPhaseVictimSnapshot(nil), validSnapshot.Victims...)
	corrupted.Victims[0].Phase = TwoPhaseVictimReleased
	restartedExec := rebuildExecutorFromLeases(t, fixture.exec.Leases.Snapshot())
	restarted, err := NewTwoPhaseEviction(restartedExec, mustSubmitHooks(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := restarted.Restore(corrupted); !errors.Is(err, ErrTwoPhaseRestoreRejected) {
		t.Fatalf("Restore corrupted snapshot error = %v, want ErrTwoPhaseRestoreRejected", err)
	}
	if restarted.Snapshot().AttemptID != "" {
		t.Fatalf("rejected Restore installed state: %+v", restarted.Snapshot())
	}

	// A zero coordinator refuses every mutating call and never mutates capacity.
	freshExec := rebuildExecutorFromLeases(t, fixture.exec.Leases.Snapshot())
	fresh, err := NewTwoPhaseEviction(freshExec, mustSubmitHooks(t))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fresh.Rebind(clock.advance(100)); !errors.Is(err, ErrTwoPhaseInvalidState) {
		t.Fatalf("Rebind without attempt error = %v, want ErrTwoPhaseInvalidState", err)
	}
	if _, err := fresh.ObservePodGone(fixture.v1.ID, "pod-gone", clock.advance(100)); !errors.Is(err, ErrTwoPhaseInvalidState) {
		t.Fatalf("Observe without attempt error = %v, want ErrTwoPhaseInvalidState", err)
	}
	if _, err := fresh.Rollback(clock.advance(100)); !errors.Is(err, ErrTwoPhaseInvalidState) {
		t.Fatalf("Rollback without attempt error = %v, want ErrTwoPhaseInvalidState", err)
	}
	cardAfter, _ := fixture.dir.Card("card-a")
	if cardAfter != cardBefore {
		t.Fatalf("invalid restore operations changed original directory: got %+v, want %+v", cardAfter, cardBefore)
	}
	if freshCard, _ := freshExec.Directory.Card("card-a"); freshCard.UsedSlices != 2 || freshCard.DeclaredFreeMiB != 0 {
		t.Fatalf("invalid restore operations changed fresh directory: %+v", freshCard)
	}
}
