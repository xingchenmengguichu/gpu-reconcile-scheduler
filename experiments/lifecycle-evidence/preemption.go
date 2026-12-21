package main

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/directory"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/evaluate"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/execute"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/preempt"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

const (
	preemptCardID = "card-preempt"
	preemptNode   = "node-preempt"
)

type preemptionSchedule struct {
	missing   string
	inOrder   bool
	lateExtra int
}

func scheduleForPreemption(p profile, seed int64) preemptionSchedule {
	schedule := preemptionSchedule{inOrder: seed%2 == 0}
	if seed%2 == 1 {
		schedule.lateExtra = p.LateExtraTicks
	}
	switch seed % 4 {
	case 2:
		schedule.missing = "pod_gone"
	case 3:
		schedule.missing = "device_released"
	}
	return schedule
}

func preemptCard() model.Card {
	return model.Card{
		ID:               preemptCardID,
		Node:             preemptNode,
		Form:             model.FormTimeSlice,
		SliceCount:       cardSlices,
		MemoryMiB:        cardMemoryMiB,
		DeclaredFreeMiB:  cardMemoryMiB,
		MeasuredFreeMiB:  cardMemoryMiB,
		MeasuredUsedMiB:  0,
		MeasuredAtMillis: 1000,
	}
}

func incomingPreemptPod() model.Pod {
	return model.Pod{
		ID:             "incoming-pod",
		Slices:         1,
		MemoryMiB:      cardMemoryMiB,
		DurationMillis: 1000,
		DeadlineMillis: 1_000_000,
		Tenant:         "tenant-a",
	}
}

func newStrictPreemptFixture(strict bool) (*execute.Executor, *directory.Directory, model.Placement, model.Lease, model.Lease, error) {
	dir := directory.New([]model.Card{preemptCard()})
	manager := lease.New()
	if strict {
		manager.SetRequireTerminalEvidence(true)
	}
	exec := &execute.Executor{
		Directory:               dir,
		Leases:                  manager,
		Recorder:                &evaluate.Recorder{},
		RequireTerminalEvidence: strict,
	}
	placement := model.Placement{Node: preemptNode, CardID: preemptCardID}
	const baseMillis int64 = 10_000
	first := exec.Bind(probePod("victim-1", 2048), placement, baseMillis-2000)
	second := exec.Bind(probePod("victim-2", 2048), placement, baseMillis-1000)
	if first.ID == "" || second.ID == "" {
		return nil, nil, model.Placement{}, model.Lease{}, model.Lease{}, fmt.Errorf("preemption fixture bind failed")
	}
	return exec, dir, placement, first, second, nil
}

func rebuildPreemptExecutor(leases []model.Lease) (*execute.Executor, *directory.Directory, error) {
	dir := directory.New([]model.Card{preemptCard()})
	for _, record := range leases {
		if record.State != model.LeaseActive && record.State != model.LeasePending {
			continue
		}
		if record.Placement.CardID != preemptCardID {
			return nil, nil, fmt.Errorf("lease %q is on unexpected card %q", record.ID, record.Placement.CardID)
		}
		pod := model.Pod{
			ID:             record.PodID,
			PodUID:         record.PodUID,
			Slices:         record.Slices,
			MemoryMiB:      record.MemoryMiB,
			Priority:       record.Priority,
			DeadlineMillis: record.DeadlineMillis,
			Tenant:         record.Tenant,
			Sensitive:      record.Sensitive,
		}
		if _, ok := dir.TryBind(record.Placement.CardID, pod); !ok {
			return nil, nil, fmt.Errorf("rebuild directory for lease %q failed", record.ID)
		}
	}
	manager := lease.New()
	manager.SetRequireTerminalEvidence(true)
	if err := manager.Restore(leases); err != nil {
		return nil, nil, fmt.Errorf("rebuild lease manager: %w", err)
	}
	return &execute.Executor{
		Directory:               dir,
		Leases:                  manager,
		Recorder:                &evaluate.Recorder{},
		RequireTerminalEvidence: true,
	}, dir, nil
}

func runPreemptionScenario(p profile, seed int64, arm string, row *rawRow) error {
	const baseMillis int64 = 10_000
	schedule := scheduleForPreemption(p, seed)
	strict := strictArm(arm)
	exec, dir, placement, victimOne, victimTwo, err := newStrictPreemptFixture(strict)
	if err != nil {
		return err
	}
	incoming := incomingPreemptPod()
	if arm == armLegacy {
		if !exec.Evict(victimOne.ID, "preempt", baseMillis) || !exec.Evict(victimTwo.ID, "preempt", baseMillis) {
			return fmt.Errorf("legacy preemption evict failed")
		}
		row.PrematureRelease += 2
		for _, victim := range []model.Lease{victimOne, victimTwo} {
			if _, exists := exec.Leases.TerminalEvidenceFor(victim.ID); exists {
				return fmt.Errorf("legacy preemption recorded evidence for %q", victim.ID)
			}
		}
		incomingLease := exec.Bind(incoming, placement, baseMillis)
		if incomingLease.ID == "" {
			return fmt.Errorf("legacy preemption rebind failed")
		}
		if schedule.missing != "" || p.EvidenceDelayTicks > 0 {
			row.DuplicateRebind++
		}
		card, _ := dir.Card(preemptCardID)
		if card.UsedSlices != 1 || card.DeclaredFreeMiB != 0 {
			return fmt.Errorf("legacy preemption card after rebind = %+v", card)
		}
		return nil
	}

	if arm == armEvidenceGated {
		return runEvidenceGatedPreemption(p, row, exec, dir, placement, victimOne, victimTwo, schedule, baseMillis)
	}
	return runTwoPhasePreemption(p, row, exec, dir, placement, victimOne, victimTwo, schedule, baseMillis)
}

func runEvidenceGatedPreemption(p profile, row *rawRow, exec *execute.Executor, dir *directory.Directory, placement model.Placement, victimOne, victimTwo model.Lease, schedule preemptionSchedule, baseMillis int64) error {
	beforeCard, _ := dir.Card(preemptCardID)
	if ok, err := exec.EvictWithEvidence(victimOne.ID, "preempt", baseMillis, lease.TerminalEvidence{PodGone: true, ObservedAtMillis: baseMillis}); ok || !errors.Is(err, lease.ErrTerminalEvidenceRequired) {
		return fmt.Errorf("evidence-gated partial eviction = %v, %v; want ErrTerminalEvidenceRequired", ok, err)
	}
	afterReject, _ := dir.Card(preemptCardID)
	if afterReject != beforeCard {
		return fmt.Errorf("evidence-gated partial eviction mutated directory: got %+v want %+v", afterReject, beforeCard)
	}
	rejectedLease, _ := exec.Leases.Get(victimOne.ID)
	if rejectedLease.State != model.LeaseActive {
		return fmt.Errorf("evidence-gated partial eviction mutated lease: %+v", rejectedLease)
	}
	row.RejectedMissingEvidence++

	roleVictims := []model.Lease{victimOne, victimTwo}
	roleMissing := []bool{schedule.missing != "", false}
	roleLate := []int{0, schedule.lateExtra}
	roleReleased := []bool{false, false}
	incomingBound := false

	for tick := 0; tick < p.HorizonTicks; tick++ {
		now := baseMillis + int64(tick)*logicalClockStepMillis
		for role, victim := range roleVictims {
			if roleMissing[role] {
				continue
			}
			releaseTick := p.EvidenceDelayTicks + roleLate[role] + 1
			if tick != releaseTick {
				continue
			}
			before, _ := dir.Card(preemptCardID)
			ok, err := exec.EvictWithEvidence(victim.ID, "preempt", now, validEvidence(now))
			if err != nil || !ok {
				return fmt.Errorf("evidence-gated eviction for %q at tick %d = %v, %v", victim.ID, tick, ok, err)
			}
			stored, hasEvidence := exec.Leases.TerminalEvidenceFor(victim.ID)
			if !hasEvidence || stored != validEvidence(now) {
				return fmt.Errorf("evidence-gated eviction stored evidence = %+v ok=%v", stored, hasEvidence)
			}
			current, _ := exec.Leases.Get(victim.ID)
			if current.State != model.LeaseFailed {
				return fmt.Errorf("evidence-gated victim %q state = %s", victim.ID, current.State)
			}
			after, _ := dir.Card(preemptCardID)
			if after.UsedSlices != before.UsedSlices-1 || after.DeclaredFreeMiB != before.DeclaredFreeMiB+victim.MemoryMiB {
				return fmt.Errorf("evidence-gated eviction capacity before=%+v after=%+v", before, after)
			}
			roleReleased[role] = true
			row.EvidenceDelayTicks += tick
		}
		if !incomingBound && roleReleased[0] && roleReleased[1] {
			bound := exec.Bind(incomingPreemptPod(), placement, now)
			if bound.ID == "" {
				return fmt.Errorf("evidence-gated incoming bind failed at tick %d", tick)
			}
			incomingBound = true
		}
		for role := range roleVictims {
			if !roleReleased[role] {
				row.CapacityHeldTicks++
			}
		}
		if !incomingBound {
			row.WaitTicks++
		}
	}

	card, _ := dir.Card(preemptCardID)
	if schedule.missing == "" {
		if !incomingBound {
			return fmt.Errorf("evidence-gated preemption never rebound with complete evidence")
		}
		if card.UsedSlices != 1 || card.DeclaredFreeMiB != 0 {
			return fmt.Errorf("evidence-gated card after rebind = %+v", card)
		}
		return nil
	}
	if incomingBound {
		return fmt.Errorf("evidence-gated preemption rebound despite missing evidence")
	}
	if card.UsedSlices != 1 || card.DeclaredFreeMiB != 2048 {
		return fmt.Errorf("evidence-gated held card = %+v", card)
	}
	return nil
}

func runTwoPhasePreemption(p profile, row *rawRow, exec *execute.Executor, dir *directory.Directory, placement model.Placement, victimOne, victimTwo model.Lease, schedule preemptionSchedule, baseMillis int64) error {
	card, _ := dir.Card(preemptCardID)
	victims := []preempt.Victim{
		{LeaseID: victimOne.ID, PodID: victimOne.PodID, CardID: preemptCardID, Priority: victimOne.Priority, MemoryMiB: victimOne.MemoryMiB, Slices: victimOne.Slices},
		{LeaseID: victimTwo.ID, PodID: victimTwo.PodID, CardID: preemptCardID, Priority: victimTwo.Priority, MemoryMiB: victimTwo.MemoryMiB, Slices: victimTwo.Slices},
	}
	request := preempt.Request{
		Pod:     incomingPreemptPod(),
		Card:    card,
		Victims: victims,
		Gate:    reconcile.Gate{},
	}
	plan := preempt.Plan(request)
	if !plan.Feasible || len(plan.Order) != 2 {
		return fmt.Errorf("two-phase plan not feasible: %+v", plan)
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
		return err
	}
	snapshot, err := coordinator.Start(request, plan, placement, preempt.TwoPhaseConfig{
		AttemptID:     "attempt-1",
		RequestPrefix: "preempt-1",
	}, baseMillis)
	if err != nil {
		return fmt.Errorf("two-phase start: %w", err)
	}
	if snapshot.Status != preempt.TwoPhaseStatusDraining || len(snapshot.Victims) != 2 || submissions != 2 {
		return fmt.Errorf("two-phase start snapshot = %+v submissions=%d", snapshot, submissions)
	}
	cardAfterStart, _ := dir.Card(preemptCardID)
	if cardAfterStart != card {
		return fmt.Errorf("two-phase start changed capacity: got %+v want %+v", cardAfterStart, card)
	}
	for _, victim := range []model.Lease{victimOne, victimTwo} {
		current, _ := exec.Leases.Get(victim.ID)
		if current.State != model.LeaseActive {
			return fmt.Errorf("two-phase start mutated victim %q: %+v", victim.ID, current)
		}
	}
	if _, err := coordinator.Rebind(baseMillis + 100); !errors.Is(err, preempt.ErrTwoPhaseRebindNotAllowed) {
		return fmt.Errorf("two-phase early rebind error = %v, want ErrTwoPhaseRebindNotAllowed", err)
	}
	if cardAfterEarly, _ := dir.Card(preemptCardID); cardAfterEarly != card {
		return fmt.Errorf("two-phase early rebind changed capacity")
	}

	if _, err := coordinator.Rollback(baseMillis + 200); !errors.Is(err, preempt.ErrTwoPhaseRollbackRefused) {
		return fmt.Errorf("two-phase rollback error = %v, want ErrTwoPhaseRollbackRefused", err)
	}
	if cardAfterRollback, _ := dir.Card(preemptCardID); cardAfterRollback != card {
		return fmt.Errorf("two-phase refused rollback changed capacity")
	}
	row.RestartFailClosed++

	midSnapshot := coordinator.Snapshot()
	encoded, err := json.Marshal(midSnapshot)
	if err != nil {
		return fmt.Errorf("marshal two-phase snapshot: %w", err)
	}
	var persisted preempt.TwoPhaseSnapshot
	if err := json.Unmarshal(encoded, &persisted); err != nil {
		return fmt.Errorf("unmarshal two-phase snapshot: %w", err)
	}
	rebuiltExec, rebuiltDir, err := rebuildPreemptExecutor(exec.Leases.Snapshot())
	if err != nil {
		return err
	}
	restoredCoordinator, err := preempt.NewTwoPhaseEviction(rebuiltExec, preempt.TwoPhaseHooks{
		SubmitEviction: func(model.Lease, string, string, int64) error { return nil },
	})
	if err != nil {
		return err
	}
	if err := restoredCoordinator.Restore(persisted); err != nil {
		return fmt.Errorf("restore mid-drain snapshot: %w", err)
	}
	restoredSnapshot := restoredCoordinator.Snapshot()
	if restoredSnapshot.Status != preempt.TwoPhaseStatusDraining || len(restoredSnapshot.Victims) != 2 {
		return fmt.Errorf("restored snapshot = %+v, want draining with two victims", restoredSnapshot)
	}
	restoredCard, _ := rebuiltDir.Card(preemptCardID)
	if restoredCard != card {
		return fmt.Errorf("restore changed capacity: got %+v want %+v", restoredCard, card)
	}
	for _, victim := range []model.Lease{victimOne, victimTwo} {
		current, _ := rebuiltExec.Leases.Get(victim.ID)
		if current.State != model.LeaseActive {
			return fmt.Errorf("restore changed victim %q: %+v", victim.ID, current)
		}
	}
	if _, err := restoredCoordinator.Rebind(baseMillis + 300); !errors.Is(err, preempt.ErrTwoPhaseRebindNotAllowed) {
		return fmt.Errorf("restored early rebind error = %v, want ErrTwoPhaseRebindNotAllowed", err)
	}
	row.RestartFailClosed++

	badCoordinator, err := preempt.NewTwoPhaseEviction(rebuiltExec, preempt.TwoPhaseHooks{
		SubmitEviction: func(model.Lease, string, string, int64) error { return nil },
	})
	if err != nil {
		return err
	}
	badReleased := persisted
	badReleased.Victims = append([]preempt.TwoPhaseVictimSnapshot(nil), persisted.Victims...)
	badReleased.Victims[0].Phase = preempt.TwoPhaseVictimReleased
	badReleased.Victims[0].CapacityReturned = true
	badReleased.Victims[0].ReleasedAtMillis = baseMillis + 400
	if err := badCoordinator.Restore(badReleased); !errors.Is(err, preempt.ErrTwoPhaseRestoreRejected) {
		return fmt.Errorf("restore tampered released victim error = %v, want ErrTwoPhaseRestoreRejected", err)
	}
	if cardAfterBad, _ := rebuiltDir.Card(preemptCardID); cardAfterBad != card {
		return fmt.Errorf("rejected restore changed capacity: got %+v want %+v", cardAfterBad, card)
	}
	for _, victim := range []model.Lease{victimOne, victimTwo} {
		current, _ := rebuiltExec.Leases.Get(victim.ID)
		if current.State != model.LeaseActive {
			return fmt.Errorf("rejected restore changed victim %q: %+v", victim.ID, current)
		}
	}
	if badCoordinator.Snapshot().Status != "" {
		return fmt.Errorf("rejected restore adopted attempt: %+v", badCoordinator.Snapshot())
	}
	row.RestartFailClosed++

	badStatus := persisted
	badStatus.Status = preempt.TwoPhaseStatusReleased
	if err := badCoordinator.Restore(badStatus); !errors.Is(err, preempt.ErrTwoPhaseRestoreRejected) {
		return fmt.Errorf("restore tampered released status error = %v, want ErrTwoPhaseRestoreRejected", err)
	}
	if cardAfterBadStatus, _ := rebuiltDir.Card(preemptCardID); cardAfterBadStatus != card {
		return fmt.Errorf("released-status rejected restore changed capacity")
	}
	row.RestartFailClosed++

	exec = rebuiltExec
	dir = rebuiltDir
	coordinator = restoredCoordinator

	roleVictims := []model.Lease{victimOne, victimTwo}
	roleMissing := []bool{schedule.missing != "", false}
	roleLate := []int{0, schedule.lateExtra}
	roleReleased := []bool{false, false}
	incomingBound := false
	partialRebindChecked := false

	for tick := 0; tick < p.HorizonTicks; tick++ {
		now := baseMillis + int64(tick)*logicalClockStepMillis
		for role, victim := range roleVictims {
			firstTick := p.EvidenceDelayTicks + roleLate[role]
			if tick == firstTick {
				firstKind := preempt.EvictionObservationPodGone
				if !schedule.inOrder {
					firstKind = preempt.EvictionObservationDeviceReleased
				}
				if roleMissing[role] {
					if schedule.missing == "pod_gone" {
						firstKind = preempt.EvictionObservationDeviceReleased
					} else {
						firstKind = preempt.EvictionObservationPodGone
					}
				}
				requestID := fmt.Sprintf("observe-%d-%s", role, kindName(firstKind))
				if err := observeTwoPhase(coordinator, victim.ID, firstKind, requestID, now); err != nil {
					return err
				}
				checkSnap, _ := findVictimSnapshot(coordinator.Snapshot(), victim.ID)
				if checkSnap.Phase != preempt.TwoPhaseVictimDraining {
					return fmt.Errorf("two-phase first fact changed phase to %s", checkSnap.Phase)
				}
				current, _ := exec.Leases.Get(victim.ID)
				if current.State != model.LeaseActive {
					return fmt.Errorf("two-phase first fact terminalized victim %q: %+v", victim.ID, current)
				}
				if checkSnap.Lifecycle.PodGone && checkSnap.Lifecycle.DeviceReleased {
					return fmt.Errorf("two-phase first fact completed release evidence for %q", victim.ID)
				}
			}
			if roleMissing[role] {
				continue
			}
			secondTick := firstTick + 1
			if tick != secondTick {
				continue
			}
			secondKind := preempt.EvictionObservationDeviceReleased
			if !schedule.inOrder {
				secondKind = preempt.EvictionObservationPodGone
			}
			requestID := fmt.Sprintf("observe-%d-%s", role, kindName(secondKind))
			if err := observeTwoPhase(coordinator, victim.ID, secondKind, requestID, now); err != nil {
				return err
			}
			checkSnap, _ := findVictimSnapshot(coordinator.Snapshot(), victim.ID)
			if checkSnap.Phase != preempt.TwoPhaseVictimReleased || !checkSnap.Lifecycle.PodGone || !checkSnap.Lifecycle.DeviceReleased {
				return fmt.Errorf("two-phase release evidence incomplete for %q: %+v", victim.ID, checkSnap)
			}
			if !checkSnap.CapacityReturned {
				return fmt.Errorf("two-phase released victim %q did not return capacity", victim.ID)
			}
			current, _ := exec.Leases.Get(victim.ID)
			if current.State != model.LeaseFailed {
				return fmt.Errorf("two-phase released victim %q state = %s", victim.ID, current.State)
			}
			if stored, ok := exec.Leases.TerminalEvidenceFor(victim.ID); !ok || !stored.PodGone || !stored.DeviceReleased {
				return fmt.Errorf("two-phase stored evidence incomplete for %q: %+v ok=%v", victim.ID, stored, ok)
			}
			roleReleased[role] = true
			row.EvidenceDelayTicks += tick
		}
		allReleased := roleReleased[0] && roleReleased[1]
		if !allReleased && (roleReleased[0] || roleReleased[1]) && !partialRebindChecked {
			if _, err := coordinator.Rebind(now); !errors.Is(err, preempt.ErrTwoPhaseRebindNotAllowed) {
				return fmt.Errorf("two-phase partial rebind error = %v, want ErrTwoPhaseRebindNotAllowed", err)
			}
			partialRebindChecked = true
		}
		if allReleased && !incomingBound {
			result, err := coordinator.Rebind(now)
			if err != nil || result.LeaseID == "" || len(result.Evicted) != 2 {
				return fmt.Errorf("two-phase rebind = %+v err=%v", result, err)
			}
			incomingLease, ok := exec.Leases.Get(result.LeaseID)
			if !ok || incomingLease.State != model.LeaseActive || incomingLease.PodID != "incoming-pod" {
				return fmt.Errorf("two-phase incoming lease = %+v ok=%v", incomingLease, ok)
			}
			incomingBound = true
			if _, err := coordinator.Rebind(now + 500); !errors.Is(err, preempt.ErrTwoPhaseAlreadyRebound) {
				return fmt.Errorf("two-phase duplicate rebind error = %v, want ErrTwoPhaseAlreadyRebound", err)
			}
		}
		for role := range roleVictims {
			if !roleReleased[role] {
				row.CapacityHeldTicks++
			}
		}
		if !incomingBound {
			row.WaitTicks++
		}
	}

	finalSnap := coordinator.Snapshot()
	if schedule.missing == "" {
		if !incomingBound {
			return fmt.Errorf("two-phase preemption never rebound")
		}
		if finalSnap.Status != preempt.TwoPhaseStatusRebound {
			return fmt.Errorf("two-phase final status = %s, want rebound", finalSnap.Status)
		}
		finalCard, _ := dir.Card(preemptCardID)
		if finalCard.UsedSlices != 1 || finalCard.DeclaredFreeMiB != 0 {
			return fmt.Errorf("two-phase card after rebind = %+v", finalCard)
		}
		return nil
	}
	if incomingBound {
		return fmt.Errorf("two-phase preemption rebound despite missing evidence")
	}
	if finalSnap.Status != preempt.TwoPhaseStatusDraining {
		return fmt.Errorf("two-phase missing-evidence status = %s, want draining", finalSnap.Status)
	}
	finalCard, _ := dir.Card(preemptCardID)
	if finalCard.UsedSlices != 1 || finalCard.DeclaredFreeMiB != 2048 {
		return fmt.Errorf("two-phase held card = %+v", finalCard)
	}
	missingSnapshot, _ := findVictimSnapshot(finalSnap, victimOne.ID)
	if missingSnapshot.Phase != preempt.TwoPhaseVictimDraining {
		return fmt.Errorf("two-phase missing victim phase = %s, want draining", missingSnapshot.Phase)
	}
	return nil
}

func kindName(kind preempt.EvictionObservationKind) string {
	switch kind {
	case preempt.EvictionObservationPodGone:
		return "pod-gone"
	case preempt.EvictionObservationDeviceReleased:
		return "device-released"
	default:
		return "unknown"
	}
}

func observeTwoPhase(coordinator *preempt.TwoPhaseEviction, leaseID string, kind preempt.EvictionObservationKind, requestID string, now int64) error {
	var (
		snapshot preempt.TwoPhaseSnapshot
		err      error
	)
	switch kind {
	case preempt.EvictionObservationPodGone:
		snapshot, err = coordinator.ObservePodGone(leaseID, requestID, now)
	case preempt.EvictionObservationDeviceReleased:
		snapshot, err = coordinator.ObserveDeviceReleased(leaseID, requestID, now)
	default:
		return fmt.Errorf("unsupported observation kind %q", kind)
	}
	if err != nil {
		return fmt.Errorf("observe %s for %q: %w", kindName(kind), leaseID, err)
	}
	if snapshot.Status == "" {
		return fmt.Errorf("observe %s for %q returned empty snapshot", kindName(kind), leaseID)
	}
	return nil
}

func findVictimSnapshot(snapshot preempt.TwoPhaseSnapshot, leaseID string) (preempt.TwoPhaseVictimSnapshot, bool) {
	for _, victim := range snapshot.Victims {
		if victim.LeaseID == leaseID {
			return victim, true
		}
	}
	return preempt.TwoPhaseVictimSnapshot{}, false
}
