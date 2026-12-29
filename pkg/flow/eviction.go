package flow

import (
	"errors"
	"fmt"
	"path/filepath"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/directory"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/evaluate"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/execute"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/preempt"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

// runTwoPhaseEvictionScenario exercises the local pkg/preempt two-phase
// coordinator end to end through its public library surface: submit eviction,
// reject early rebind, persist/reopen a mid-drain snapshot, observe PodGone and
// DeviceReleased evidence in mixed order, terminalize victims with evidence,
// and rebind the incoming pod. It is an opt-in local flow adapter backed by the
// in-memory executor and a temporary snapshot file; it starts no controller,
// calls no Kubernetes API, and proves no real-cluster eviction conformance.
func runTwoPhaseEvictionScenario(dir string, add func(format string, args ...any)) error {
	const baseTime = int64(20_000)
	card := model.Card{
		ID: "card-evict", Node: "node-a", Form: model.FormWhole,
		SliceCount: 4, MemoryMiB: 4096, DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096,
	}
	dirState := directory.New([]model.Card{card})
	exec := &execute.Executor{
		Directory: dirState, Leases: lease.New(), Recorder: &evaluate.Recorder{},
		RequireTerminalEvidence: true,
	}
	placement := model.Placement{Node: "node-a", CardID: "card-evict"}
	victimOne := exec.Bind(model.Pod{ID: "victim-1", Slices: 1, MemoryMiB: 2048, Priority: 1}, placement, baseTime)
	victimTwo := exec.Bind(model.Pod{ID: "victim-2", Slices: 1, MemoryMiB: 2048, Priority: 1}, placement, baseTime+10)
	if victimOne.ID == "" || victimTwo.ID == "" || victimOne.ID == victimTwo.ID {
		return errors.New("flow: two-phase eviction fixture failed to bind victims")
	}
	cardView, ok := dirState.Card("card-evict")
	if !ok {
		return errors.New("flow: two-phase eviction card missing")
	}
	request := preempt.Request{
		Pod:  model.Pod{ID: "evict-incoming", Slices: 1, MemoryMiB: 4096, Priority: 5},
		Card: cardView,
		Victims: []preempt.Victim{
			{LeaseID: victimOne.ID, PodID: victimOne.PodID, CardID: "card-evict", Priority: victimOne.Priority, MemoryMiB: victimOne.MemoryMiB, Slices: victimOne.Slices},
			{LeaseID: victimTwo.ID, PodID: victimTwo.PodID, CardID: "card-evict", Priority: victimTwo.Priority, MemoryMiB: victimTwo.MemoryMiB, Slices: victimTwo.Slices},
		},
		Gate: reconcile.Gate{MarginMiB: 0},
	}
	plan := preempt.Plan(request)
	if !plan.Feasible || len(plan.Order) != 2 {
		return fmt.Errorf("flow: two-phase eviction plan not feasible: %+v", plan)
	}
	submissions := 0
	hooks := preempt.TwoPhaseHooks{
		SubmitEviction: func(model.Lease, string, string, int64) error {
			submissions++
			return nil
		},
	}
	coordinator, err := preempt.NewTwoPhaseEviction(exec, hooks)
	if err != nil {
		return fmt.Errorf("flow: two-phase eviction coordinator: %w", err)
	}
	snapshot, err := coordinator.Start(request, plan, placement, preempt.TwoPhaseConfig{
		AttemptID: "flow-two-phase-1", RequestPrefix: "flow-evict",
	}, baseTime)
	if err != nil {
		return fmt.Errorf("flow: two-phase eviction start: %w", err)
	}
	if snapshot.Status != preempt.TwoPhaseStatusDraining || len(snapshot.Victims) != 2 || submissions != 2 {
		return fmt.Errorf("flow: two-phase start snapshot=%+v submissions=%d", snapshot, submissions)
	}
	for _, victim := range []model.Lease{victimOne, victimTwo} {
		current, found := exec.Leases.Get(victim.ID)
		if !found || current.State != model.LeaseActive {
			return fmt.Errorf("flow: two-phase submission mutated victim %q: %+v", victim.ID, current)
		}
	}
	cardAfterStart, _ := dirState.Card("card-evict")
	if cardAfterStart.UsedSlices != 2 || cardAfterStart.DeclaredFreeMiB != 0 || cardAfterStart.MeasuredFreeMiB != 0 {
		return fmt.Errorf("flow: two-phase submission released capacity early: %+v", cardAfterStart)
	}
	add("flow step=eviction start attempt=%s status=%s victims=%d submissions=%d card_used_slices=%d declared_free_mib=%d",
		snapshot.AttemptID, snapshot.Status, len(snapshot.Victims), submissions, cardAfterStart.UsedSlices, cardAfterStart.DeclaredFreeMiB)

	if _, err := coordinator.Rebind(baseTime + 10); !errors.Is(err, preempt.ErrTwoPhaseRebindNotAllowed) {
		return fmt.Errorf("flow: two-phase early rebind error=%v, want ErrTwoPhaseRebindNotAllowed", err)
	}
	if len(exec.Leases.List()) != 2 {
		return fmt.Errorf("flow: early rebind admitted a pod: %+v", exec.Leases.List())
	}
	add("flow step=eviction early_rebind=rejected status=%s", snapshot.Status)

	snapshot, err = coordinator.ObservePodGone(victimOne.ID, "flow-evict-pod-gone-1", baseTime+100)
	if err != nil {
		return fmt.Errorf("flow: observe pod gone victim 1: %w", err)
	}
	if snapshot.Victims[0].Phase != preempt.TwoPhaseVictimDraining || snapshot.Victims[1].Phase != preempt.TwoPhaseVictimDraining {
		return fmt.Errorf("flow: pod gone alone changed victim phase: %+v", snapshot.Victims)
	}
	if current, _ := exec.Leases.Get(victimOne.ID); current.State != model.LeaseActive {
		return fmt.Errorf("flow: pod gone alone terminalized victim 1: %+v", current)
	}
	cardPartial, _ := dirState.Card("card-evict")
	if cardPartial.UsedSlices != 2 || cardPartial.DeclaredFreeMiB != 0 {
		return fmt.Errorf("flow: pod gone alone returned capacity: %+v", cardPartial)
	}
	add("flow step=eviction observation lease=%s kind=pod_gone victim_phase=%s status=%s card_used_slices=%d",
		victimOne.ID, snapshot.Victims[0].Phase, snapshot.Status, cardPartialUsed(dirState))

	// Persist the mid-drain attempt, reopen it from disk, rebuild the executor
	// from the lease snapshot, and adopt the loaded snapshot. No capacity may be
	// returned and an early rebind must still be rejected after the reopen.
	snapshotPath := filepath.Join(dir, "two-phase-eviction-snapshot.json")
	if err := preempt.SaveTwoPhaseSnapshot(snapshotPath, snapshot); err != nil {
		return fmt.Errorf("flow: save two-phase snapshot: %w", err)
	}
	loaded, err := preempt.LoadTwoPhaseSnapshot(snapshotPath)
	if err != nil {
		return fmt.Errorf("flow: load two-phase snapshot: %w", err)
	}
	if loaded.AttemptID != snapshot.AttemptID || loaded.Status != snapshot.Status || len(loaded.Victims) != len(snapshot.Victims) {
		return fmt.Errorf("flow: loaded two-phase snapshot mismatch: %+v", loaded)
	}
	restartedExec, restartedDir, err := rebuildFlowEvictionExecutor(exec, card)
	if err != nil {
		return err
	}
	restarted, err := preempt.NewTwoPhaseEviction(restartedExec, hooks)
	if err != nil {
		return fmt.Errorf("flow: restarted two-phase coordinator: %w", err)
	}
	if err := restarted.Restore(loaded); err != nil {
		return fmt.Errorf("flow: restore two-phase snapshot: %w", err)
	}
	restoredSnapshot := restarted.Snapshot()
	if restoredSnapshot.Status != preempt.TwoPhaseStatusDraining || restoredSnapshot.Victims[0].Phase != preempt.TwoPhaseVictimDraining {
		return fmt.Errorf("flow: restored snapshot=%+v", restoredSnapshot)
	}
	cardRestored, _ := restartedDir.Card("card-evict")
	if cardRestored.UsedSlices != 2 || cardRestored.DeclaredFreeMiB != 0 {
		return fmt.Errorf("flow: snapshot restore changed capacity: %+v", cardRestored)
	}
	for _, victim := range []model.Lease{victimOne, victimTwo} {
		current, found := restartedExec.Leases.Get(victim.ID)
		if !found || current.State != model.LeaseActive {
			return fmt.Errorf("flow: snapshot restore mutated victim %q: %+v", victim.ID, current)
		}
	}
	if _, err := restarted.Rebind(baseTime + 200); !errors.Is(err, preempt.ErrTwoPhaseRebindNotAllowed) {
		return fmt.Errorf("flow: restored early rebind error=%v, want ErrTwoPhaseRebindNotAllowed", err)
	}
	add("flow step=eviction snapshot saved=true loaded=true restored=true status=%s card_used_slices=%d declared_free_mib=%d",
		restoredSnapshot.Status, cardRestored.UsedSlices, cardRestored.DeclaredFreeMiB)

	// Add the remaining facts in mixed order: victim 1 gets device release,
	// victim 2 gets device release first and pod gone second.
	snapshot, err = restarted.ObserveDeviceReleased(victimOne.ID, "flow-evict-device-released-1", baseTime+300)
	if err != nil {
		return fmt.Errorf("flow: observe device released victim 1: %w", err)
	}
	if snapshot.Victims[0].Phase != preempt.TwoPhaseVictimReleased || snapshot.Status != preempt.TwoPhaseStatusDraining {
		return fmt.Errorf("flow: victim 1 release snapshot=%+v", snapshot)
	}
	releasedOne, found := restartedExec.Leases.Get(victimOne.ID)
	if !found || releasedOne.State != model.LeaseFailed {
		return fmt.Errorf("flow: victim 1 lease after release=%+v found=%v", releasedOne, found)
	}
	evidenceOne, ok := restartedExec.Leases.TerminalEvidenceFor(victimOne.ID)
	if !ok || !evidenceOne.Complete() {
		return fmt.Errorf("flow: victim 1 release evidence=%+v ok=%v", evidenceOne, ok)
	}
	if !snapshot.Victims[0].CapacityReturned {
		return fmt.Errorf("flow: victim 1 release did not return capacity: %+v", snapshot.Victims[0])
	}
	cardMid, _ := restartedDir.Card("card-evict")
	if cardMid.UsedSlices != 1 || cardMid.DeclaredFreeMiB != 2048 || cardMid.MeasuredFreeMiB != 2048 {
		return fmt.Errorf("flow: card after victim 1 release=%+v", cardMid)
	}
	add("flow step=eviction release lease=%s state=%s evidence=complete capacity_returned=1 status=%s card_used_slices=%d declared_free_mib=%d",
		victimOne.ID, releasedOne.State, snapshot.Status, cardMid.UsedSlices, cardMid.DeclaredFreeMiB)

	// Replaying the already-applied pod-gone request after restore must be a
	// no-op and must not return capacity a second time.
	replayedSnapshot, err := restarted.ObservePodGone(victimOne.ID, "flow-evict-pod-gone-1", baseTime+350)
	if err != nil {
		return fmt.Errorf("flow: replay pod gone victim 1: %w", err)
	}
	if len(replayedSnapshot.Victims) != 2 || replayedSnapshot.Victims[0].Phase != preempt.TwoPhaseVictimReleased {
		return fmt.Errorf("flow: replay snapshot=%+v", replayedSnapshot)
	}
	cardReplay, _ := restartedDir.Card("card-evict")
	if cardReplay != cardMid {
		return fmt.Errorf("flow: replay returned capacity twice: got=%+v want=%+v", cardReplay, cardMid)
	}
	add("flow step=eviction replay kind=pod_gone lease=%s capacity_unchanged=true card_used_slices=%d",
		victimOne.ID, cardReplay.UsedSlices)

	snapshot, err = restarted.ObserveDeviceReleased(victimTwo.ID, "flow-evict-device-released-2", baseTime+400)
	if err != nil {
		return fmt.Errorf("flow: observe device released victim 2: %w", err)
	}
	if snapshot.Victims[1].Phase != preempt.TwoPhaseVictimDraining || snapshot.Status != preempt.TwoPhaseStatusDraining {
		return fmt.Errorf("flow: device release alone released victim 2: %+v", snapshot)
	}
	if current, _ := restartedExec.Leases.Get(victimTwo.ID); current.State != model.LeaseActive {
		return fmt.Errorf("flow: device release alone terminalized victim 2: %+v", current)
	}
	if _, err := restarted.Rebind(baseTime + 450); !errors.Is(err, preempt.ErrTwoPhaseRebindNotAllowed) {
		return fmt.Errorf("flow: partial release rebind error=%v, want ErrTwoPhaseRebindNotAllowed", err)
	}
	add("flow step=eviction observation lease=%s kind=device_released victim_phase=%s partial_rebind=rejected card_used_slices=%d",
		victimTwo.ID, snapshot.Victims[1].Phase, cardPartialUsed(restartedDir))

	snapshot, err = restarted.ObservePodGone(victimTwo.ID, "flow-evict-pod-gone-2", baseTime+500)
	if err != nil {
		return fmt.Errorf("flow: observe pod gone victim 2: %w", err)
	}
	if snapshot.Status != preempt.TwoPhaseStatusReleased || snapshot.Victims[1].Phase != preempt.TwoPhaseVictimReleased {
		return fmt.Errorf("flow: victim 2 release snapshot=%+v", snapshot)
	}
	releasedTwo, found := restartedExec.Leases.Get(victimTwo.ID)
	if !found || releasedTwo.State != model.LeaseFailed {
		return fmt.Errorf("flow: victim 2 lease after release=%+v found=%v", releasedTwo, found)
	}
	evidenceTwo, ok := restartedExec.Leases.TerminalEvidenceFor(victimTwo.ID)
	if !ok || !evidenceTwo.Complete() {
		return fmt.Errorf("flow: victim 2 release evidence=%+v ok=%v", evidenceTwo, ok)
	}
	cardReleased, _ := restartedDir.Card("card-evict")
	if cardReleased.UsedSlices != 0 || cardReleased.DeclaredFreeMiB != 4096 || cardReleased.MeasuredFreeMiB != 4096 {
		return fmt.Errorf("flow: card after all releases=%+v", cardReleased)
	}
	add("flow step=eviction release lease=%s state=%s evidence=complete capacity_returned=1 status=%s card_used_slices=%d declared_free_mib=%d",
		victimTwo.ID, releasedTwo.State, snapshot.Status, cardReleased.UsedSlices, cardReleased.DeclaredFreeMiB)

	result, err := restarted.Rebind(baseTime + 700)
	if err != nil {
		return fmt.Errorf("flow: two-phase rebind: %w", err)
	}
	if result.LeaseID == "" || len(result.Evicted) != 2 {
		return fmt.Errorf("flow: two-phase rebind result=%+v", result)
	}
	incoming, found := restartedExec.Leases.Get(result.LeaseID)
	if !found || incoming.State != model.LeaseActive || incoming.PodID != "evict-incoming" {
		return fmt.Errorf("flow: incoming lease=%+v found=%v", incoming, found)
	}
	for _, victim := range []model.Lease{victimOne, victimTwo} {
		current, found := restartedExec.Leases.Get(victim.ID)
		if !found || current.State != model.LeaseFailed {
			return fmt.Errorf("flow: victim %q resurrected after rebind: %+v", victim.ID, current)
		}
	}
	cardFinal, _ := restartedDir.Card("card-evict")
	if cardFinal.UsedSlices != 1 || cardFinal.DeclaredFreeMiB != 0 || cardFinal.MeasuredFreeMiB != 0 {
		return fmt.Errorf("flow: card after two-phase rebind=%+v", cardFinal)
	}
	if finalSnapshot := restarted.Snapshot(); finalSnapshot.Status != preempt.TwoPhaseStatusRebound || finalSnapshot.IncomingLeaseID != result.LeaseID {
		return fmt.Errorf("flow: final two-phase snapshot=%+v", finalSnapshot)
	}
	add("flow step=eviction rebind incoming_lease=%s status=%s evicted=%d card_used_slices=%d declared_free_mib=%d",
		result.LeaseID, preempt.TwoPhaseStatusRebound, len(result.Evicted), cardFinal.UsedSlices, cardFinal.DeclaredFreeMiB)
	return nil
}

func cardPartialUsed(dir *directory.Directory) int {
	card, _ := dir.Card("card-evict")
	return card.UsedSlices
}

func rebuildFlowEvictionExecutor(source *execute.Executor, card model.Card) (*execute.Executor, *directory.Directory, error) {
	leases := source.Leases.Snapshot()
	evidence := map[string]lease.TerminalEvidence{}
	for _, item := range leases {
		if record, ok := source.Leases.TerminalEvidenceFor(item.ID); ok {
			evidence[item.ID] = record
		}
	}
	dirState := directory.New([]model.Card{card})
	for _, item := range leases {
		if item.State != model.LeaseActive && item.State != model.LeasePending {
			continue
		}
		pod := model.Pod{
			ID: item.PodID, Slices: item.Slices, MemoryMiB: item.MemoryMiB,
			Tenant: item.Tenant, Sensitive: item.Sensitive,
		}
		if _, ok := dirState.TryBind(item.Placement.CardID, pod); !ok {
			return nil, nil, fmt.Errorf("flow: rebuild directory for lease %q failed", item.ID)
		}
	}
	manager := lease.New()
	if err := manager.RestoreWithEvidence(leases, evidence); err != nil {
		return nil, nil, fmt.Errorf("flow: restore leases for two-phase snapshot: %w", err)
	}
	manager.SetRequireTerminalEvidence(true)
	return &execute.Executor{
		Directory: dirState, Leases: manager, Recorder: &evaluate.Recorder{},
		RequireTerminalEvidence: true,
	}, dirState, nil
}
