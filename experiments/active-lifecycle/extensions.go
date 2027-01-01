package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/catalog"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

const (
	scenarioMulticardZone   = "multicard_node_zone"
	scenarioDRARollback     = "dra_claim_failure_rollback"
	rollbackArmClaimFailed  = "claim_create_failed"
	rollbackArmActivateFail = "activation_failed"
	rollbackArmBindConflict = "bind_conflict"
	rollbackArmDuplicate    = "duplicate_claim"
)

func lifecycleCardAt(node, suffix, uuid, pci string) model.Card {
	return model.Card{
		ID: node + "/card-" + suffix, Node: node, UUID: uuid, PCIAddress: pci,
		Form: model.FormTimeSlice, SliceCount: 4, UsedSlices: 0,
		MeasuredUsedSlices: 0, MeasuredSliceKnown: true,
		MemoryMiB: 8192, DeclaredFreeMiB: 8192, DeclaredKnown: true,
		DeclaredSampledAtMillis: 900, MeasuredFreeMiB: 8192, MeasuredUsedMiB: 0,
		MeasuredAtMillis: 900,
	}
}

func lifecyclePodAt(prefix, uid string) model.Pod {
	pod := model.Pod{ID: "pod-" + prefix, Slices: 1, MemoryMiB: 1024, Tenant: "tenant-a"}
	if uid != "" {
		pod.PodUID = uid
	}
	return pod
}

func catalogSamplesForCards(cards []model.Card, zones []string, leases []model.Lease, nowMillis int64) ([]catalog.DeclaredSample, []catalog.MeasuredSample, []catalog.LeaseSample) {
	declared := make([]catalog.DeclaredSample, 0, len(cards))
	measured := make([]catalog.MeasuredSample, 0, len(cards))
	for index, card := range cards {
		zone := zones[index]
		declared = append(declared, catalog.DeclaredSample{
			Cluster: "cluster-a", Node: card.Node, Zone: zone, CardID: card.ID,
			UUID: card.UUID, PCIAddress: card.PCIAddress, Form: catalog.FormTimeSlice,
			SliceCount: 4, MemoryMiB: 8192, FreeSlices: 4, FreeMemoryMiB: 8192, Static: true,
		})
		measured = append(measured, catalog.MeasuredSample{
			Cluster: "cluster-a", Node: card.Node, Zone: zone, CardID: card.ID,
			UUID: card.UUID, PCIAddress: card.PCIAddress, Form: catalog.FormTimeSlice,
			SliceCount: 4, MemoryMiB: 8192, FreeSlices: 4, UsedSlices: 0,
			SliceKnown: true, FreeMemoryMiB: 8192, UsedMemoryMiB: 0, SampledAtMillis: nowMillis - 500,
		})
	}
	leaseSamples := make([]catalog.LeaseSample, 0, len(leases))
	for _, current := range leases {
		leaseSamples = append(leaseSamples, catalog.LeaseSample{
			ID: current.ID, Cluster: "cluster-a", Node: current.Placement.Node,
			CardID: current.Placement.CardID, Slices: current.Slices, MemoryMiB: current.MemoryMiB,
		})
	}
	return declared, measured, leaseSamples
}

func catalogEntryFor(snapshot catalog.Snapshot, cardID string) (catalog.Entry, bool) {
	for _, entry := range snapshot.Entries {
		if entry.CardID == cardID {
			return entry, true
		}
	}
	return catalog.Entry{}, false
}

func runMulticardNodeZone() ([]metricRow, error) {
	rows := make([]metricRow, 0, 24)
	dir, err := os.MkdirTemp("", "active-lifecycle-multicard-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	path := filepath.Join(dir, "leases.json")
	store, err := lease.OpenActiveStore(path)
	if err != nil {
		return nil, err
	}
	cards := []model.Card{
		lifecycleCardAt("node-a", "0", "GPU-MC-A", "0000:01:00.0"),
		lifecycleCardAt("node-a", "1", "GPU-MC-B", "0000:02:00.0"),
		lifecycleCardAt("node-b", "0", "GPU-MC-C", "0000:03:00.0"),
	}
	zones := []string{"zone-a", "zone-a", "zone-b"}
	activated := make([]model.Lease, 0, len(cards))
	for index, card := range cards {
		base := int64(1000 + index*1000)
		pod := lifecyclePodAt(fmt.Sprintf("mc-%d", index), fmt.Sprintf("uid-mc-%d", index))
		placement := model.Placement{Node: card.Node, CardID: card.ID}
		reserved, replayed, err := store.ReserveWithOptions(pod, placement, card, base, lease.CreateOptions{
			RequestID: fmt.Sprintf("req-mc-reserve-%d", index), Caller: "controller",
			ClaimID: fmt.Sprintf("default/claim-mc-%d", index), AllocationID: fmt.Sprintf("alloc-mc-%d", index),
			Source: model.LeaseSourceMultiCardDRA,
		})
		if err != nil || replayed {
			return nil, fmt.Errorf("multicard reserve %d: replayed=%v err=%w", index, replayed, err)
		}
		bound, replayed, err := store.BindWithOptions(reserved.ID, base+100, lease.BindOptions{
			ClaimUID: fmt.Sprintf("claim-uid-mc-%d", index), RequestID: fmt.Sprintf("req-mc-bind-%d", index), Caller: "controller",
		})
		if err != nil || replayed {
			return nil, fmt.Errorf("multicard bind %d: replayed=%v err=%w", index, replayed, err)
		}
		active, replayed, err := store.ActivateWithOptions(bound.ID, base+200, lease.TransitionOptions{
			RequestID: fmt.Sprintf("req-mc-activate-%d", index), Caller: "controller",
		})
		if err != nil || replayed {
			return nil, fmt.Errorf("multicard activate %d: replayed=%v err=%w", index, replayed, err)
		}
		activated = append(activated, active)
	}
	addMetric(&rows, scenarioMulticardZone, "setup", "active_leases", int64(len(activated)), 3)
	distinctCards := map[string]struct{}{}
	distinctNodes := map[string]struct{}{}
	for _, current := range activated {
		distinctCards[current.Placement.CardID] = struct{}{}
		distinctNodes[current.Placement.Node] = struct{}{}
		addBool(&rows, scenarioMulticardZone, "setup", "history_valid_"+current.Placement.CardID,
			model.ValidateLeaseTransitionHistory(current) == nil)
	}
	addMetric(&rows, scenarioMulticardZone, "setup", "distinct_cards", int64(len(distinctCards)), 3)
	addMetric(&rows, scenarioMulticardZone, "setup", "distinct_nodes", int64(len(distinctNodes)), 2)

	declared, measured, leaseSamples := catalogSamplesForCards(cards, zones, activated, 6000)
	snapshotBefore, err := catalog.Reconcile(catalog.Config{NowMillis: 6000, MaxAgeMillis: 5000}, declared, measured, leaseSamples)
	if err != nil {
		return nil, fmt.Errorf("catalog before release: %w", err)
	}
	addMetric(&rows, scenarioMulticardZone, "catalog_before", "entries", int64(len(snapshotBefore.Entries)), 3)
	zonesSeen := map[string]struct{}{}
	for _, entry := range snapshotBefore.Entries {
		zonesSeen[entry.Zone] = struct{}{}
		addMetric(&rows, scenarioMulticardZone, "catalog_before", "lease_memory_"+entry.Node+"/"+entry.CardID, entry.LeaseMemoryMiB, 1024)
	}
	addMetric(&rows, scenarioMulticardZone, "catalog_before", "distinct_zones", int64(len(zonesSeen)), 2)

	cardA := cards[0]
	beforeCard := lease.EffectiveCard(cardA, store.Manager().Snapshot())
	evidence := lifecycleEvidence(activated[0], 6000)
	released, replayed, err := store.CompleteWithOptions(activated[0].ID, 6000, lease.TransitionOptions{
		RequestID: "req-mc-complete", Caller: "controller", RequireEvidence: true, Evidence: &evidence,
	})
	if err != nil || replayed || released.State != model.LeaseReleased {
		return nil, fmt.Errorf("multicard complete: replayed=%v state=%s err=%w", replayed, released.State, err)
	}
	addBool(&rows, scenarioMulticardZone, "release_card_a", "released", released.State == model.LeaseReleased)
	addBool(&rows, scenarioMulticardZone, "release_card_a", "history_valid", model.ValidateLeaseTransitionHistory(released) == nil)
	_, duplicateReplay, duplicateErr := store.CompleteWithOptions(activated[0].ID, 6100, lease.TransitionOptions{
		RequestID: "req-mc-complete-dup", Caller: "controller", RequireEvidence: true, Evidence: &evidence,
	})
	addBool(&rows, scenarioMulticardZone, "release_card_a", "duplicate_release_rejected", duplicateErr != nil && !duplicateReplay)
	afterCard := lease.EffectiveCard(cardA, store.Manager().Snapshot())
	addMetric(&rows, scenarioMulticardZone, "release_card_a", "capacity_returned_mib",
		afterCard.MeasuredFreeMiB-beforeCard.MeasuredFreeMiB, 1024)

	live, err := store.LiveLeases()
	if err != nil {
		return nil, err
	}
	addMetric(&rows, scenarioMulticardZone, "release_card_a", "live_leases_after", int64(len(live)), 2)
	otherActive := 0
	for _, current := range live {
		if current.ID == activated[1].ID || current.ID == activated[2].ID {
			if current.State == model.LeaseActive {
				otherActive++
			}
		}
	}
	addMetric(&rows, scenarioMulticardZone, "release_card_a", "other_active_leases", int64(otherActive), 2)

	declared, measured, leaseSamples = catalogSamplesForCards(cards, zones, live, 6100)
	snapshotAfter, err := catalog.Reconcile(catalog.Config{NowMillis: 6100, MaxAgeMillis: 5000}, declared, measured, leaseSamples)
	if err != nil {
		return nil, fmt.Errorf("catalog after release: %w", err)
	}
	entryA, okA := catalogEntryFor(snapshotAfter, cardA.ID)
	addBool(&rows, scenarioMulticardZone, "catalog_after", "card_a_entry_present", okA)
	if okA {
		addMetric(&rows, scenarioMulticardZone, "catalog_after", "card_a_lease_memory_mib", entryA.LeaseMemoryMiB, 0)
	}
	for _, card := range cards[1:] {
		entry, ok := catalogEntryFor(snapshotAfter, card.ID)
		addBool(&rows, scenarioMulticardZone, "catalog_after", "card_entry_present_"+card.ID, ok)
		if ok {
			addMetric(&rows, scenarioMulticardZone, "catalog_after", "lease_memory_mib_"+card.ID, entry.LeaseMemoryMiB, 1024)
		}
	}

	reopened, err := lease.OpenActiveStore(path)
	if err != nil {
		return nil, err
	}
	liveAfterRestart, err := reopened.LiveLeases()
	if err != nil {
		return nil, err
	}
	addMetric(&rows, scenarioMulticardZone, "restart", "live_leases", int64(len(liveAfterRestart)), 2)
	recoveredA, okRecovered := reopened.Manager().Get(activated[0].ID)
	addBool(&rows, scenarioMulticardZone, "restart", "released_state_preserved",
		okRecovered && recoveredA.State == model.LeaseReleased && model.ValidateLeaseTransitionHistory(recoveredA) == nil)
	return rows, nil
}

func runDRAClaimFailureRollback() ([]metricRow, error) {
	rows := make([]metricRow, 0, 32)
	arms := []string{rollbackArmClaimFailed, rollbackArmActivateFail, rollbackArmBindConflict, rollbackArmDuplicate}
	for _, arm := range arms {
		dir, err := os.MkdirTemp("", "active-lifecycle-dra-rollback-")
		if err != nil {
			return nil, err
		}
		path := filepath.Join(dir, "leases.json")
		store, err := lease.OpenActiveStore(path)
		if err != nil {
			_ = os.RemoveAll(dir)
			return nil, err
		}
		card := lifecycleCardAt("node-a", "0", "GPU-DRA-ROLLBACK", "0000:04:00.0")
		placement := model.Placement{Node: card.Node, CardID: card.ID}
		base := int64(1000)
		claimID := "default/claim-rollback"
		if arm == rollbackArmDuplicate {
			claimID = "default/claim-duplicate"
		}
		pod := lifecyclePodAt("rollback-"+arm, "")
		if arm == rollbackArmBindConflict || arm == rollbackArmDuplicate {
			pod.PodUID = "uid-rollback-" + arm
		}
		reserved, replayed, err := store.ReserveWithOptions(pod, placement, card, base, lease.CreateOptions{
			RequestID: "req-reserve-" + arm, Caller: "controller", ClaimID: claimID,
			AllocationID: "alloc-" + arm, Source: model.LeaseSourceMultiCardDRA,
		})
		if err != nil || replayed {
			_ = os.RemoveAll(dir)
			return nil, fmt.Errorf("%s reserve: replayed=%v err=%w", arm, replayed, err)
		}
		addBool(&rows, scenarioDRARollback, arm, "pending_created", reserved.State == model.LeasePending)

		rollbackTarget := reserved
		switch arm {
		case rollbackArmClaimFailed:
			// The claim was never created: roll the pending selection back
			// before any workload identity binds.
			aborted, replay, err := store.AbortWithOptions(reserved.ID, base+100, lease.TransitionOptions{
				RequestID: "req-abort-" + arm, Caller: "controller",
			})
			if err != nil || replay || aborted.State != model.LeaseFailed {
				_ = os.RemoveAll(dir)
				return nil, fmt.Errorf("%s abort: replay=%v state=%s err=%w", arm, replay, aborted.State, err)
			}
			rollbackTarget = aborted
			addBool(&rows, scenarioDRARollback, arm, "aborted_without_evidence", true)
		case rollbackArmActivateFail:
			_, replay, activateErr := store.ActivateWithOptions(reserved.ID, base+100, lease.TransitionOptions{
				RequestID: "req-activate-" + arm, Caller: "controller",
			})
			addBool(&rows, scenarioDRARollback, arm, "activation_rejected_without_pod_uid", activateErr != nil && !replay)
			current, ok := store.Manager().Get(reserved.ID)
			addBool(&rows, scenarioDRARollback, arm, "stays_pending_after_failed_activate", ok && current.State == model.LeasePending)
			aborted, replay, err := store.AbortWithOptions(reserved.ID, base+200, lease.TransitionOptions{
				RequestID: "req-abort-" + arm, Caller: "controller",
			})
			if err != nil || replay || aborted.State != model.LeaseFailed {
				_ = os.RemoveAll(dir)
				return nil, fmt.Errorf("%s abort after activation failure: replay=%v state=%s err=%w", arm, replay, aborted.State, err)
			}
			rollbackTarget = aborted
		case rollbackArmBindConflict:
			bound, replay, err := store.BindWithOptions(reserved.ID, base+100, lease.BindOptions{
				ClaimUID: "claim-uid-rollback-1", RequestID: "req-bind-" + arm, Caller: "controller",
			})
			if err != nil || replay || bound.ClaimUID != "claim-uid-rollback-1" {
				_ = os.RemoveAll(dir)
				return nil, fmt.Errorf("%s bind: replay=%v claim_uid=%q err=%w", arm, replay, bound.ClaimUID, err)
			}
			_, _, conflictErr := store.BindWithOptions(reserved.ID, base+150, lease.BindOptions{
				ClaimUID: "claim-uid-rollback-2", RequestID: "req-bind-conflict-" + arm, Caller: "controller",
			})
			addBool(&rows, scenarioDRARollback, arm, "conflicting_bind_rejected", errors.Is(conflictErr, lease.ErrConflict))
			current, ok := store.Manager().Get(reserved.ID)
			addBool(&rows, scenarioDRARollback, arm, "binding_preserved_after_conflict",
				ok && current.State == model.LeasePending && current.ClaimUID == "claim-uid-rollback-1")
			evidence := lifecycleEvidence(current, base+200)
			aborted, replay, err := store.AbortWithOptions(reserved.ID, base+250, lease.TransitionOptions{
				RequestID: "req-abort-" + arm, Caller: "controller", RequireEvidence: true, Evidence: &evidence,
			})
			if err != nil || replay || aborted.State != model.LeaseFailed {
				_ = os.RemoveAll(dir)
				return nil, fmt.Errorf("%s abort with evidence: replay=%v state=%s err=%w", arm, replay, aborted.State, err)
			}
			rollbackTarget = aborted
		case rollbackArmDuplicate:
			duplicatePod := lifecyclePodAt("duplicate-probe", "uid-duplicate-probe")
			secondCard := lifecycleCardAt("node-b", "0", "GPU-DRA-ROLLBACK-2", "0000:05:00.0")
			secondPlacement := model.Placement{Node: secondCard.Node, CardID: secondCard.ID}
			_, _, duplicateErr := store.ReserveWithOptions(duplicatePod, secondPlacement, secondCard, base+100, lease.CreateOptions{
				RequestID: "req-reserve-duplicate", Caller: "controller", ClaimID: claimID,
				AllocationID: "alloc-duplicate-probe", Source: model.LeaseSourceMultiCardDRA,
			})
			addBool(&rows, scenarioDRARollback, arm, "duplicate_claim_rejected", duplicateErr != nil)
			evidence := lifecycleEvidence(reserved, base+200)
			aborted, replay, err := store.AbortWithOptions(reserved.ID, base+250, lease.TransitionOptions{
				RequestID: "req-abort-" + arm, Caller: "controller", RequireEvidence: true, Evidence: &evidence,
			})
			if err != nil || replay || aborted.State != model.LeaseFailed {
				_ = os.RemoveAll(dir)
				return nil, fmt.Errorf("%s abort after duplicate conflict: replay=%v state=%s err=%w", arm, replay, aborted.State, err)
			}
			rollbackTarget = aborted
		}

		addBool(&rows, scenarioDRARollback, arm, "rollback_aborted", rollbackTarget.State == model.LeaseFailed)
		addBool(&rows, scenarioDRARollback, arm, "rollback_history_valid", model.ValidateLeaseTransitionHistory(rollbackTarget) == nil)
		live, err := store.LiveLeases()
		if err != nil {
			_ = os.RemoveAll(dir)
			return nil, err
		}
		addMetric(&rows, scenarioDRARollback, arm, "live_leases_after_rollback", int64(len(live)), 0)

		probePod := lifecyclePodAt("probe-"+arm, "")
		probe, replayedProbe, probeErr := store.ReserveWithOptions(probePod, placement, card, base+500, lease.CreateOptions{
			RequestID: "req-probe-" + arm, Caller: "controller", ClaimID: "default/claim-probe-" + arm,
			AllocationID: "alloc-probe-" + arm, Source: model.LeaseSourceMultiCardDRA,
		})
		selectable := probeErr == nil && !replayedProbe && probe.ID != ""
		addBool(&rows, scenarioDRARollback, arm, "card_selectable_after_rollback", selectable)
		if selectable {
			abortedProbe, _, probeAbortErr := store.AbortWithOptions(probe.ID, base+600, lease.TransitionOptions{
				RequestID: "req-probe-abort-" + arm, Caller: "controller",
			})
			addBool(&rows, scenarioDRARollback, arm, "probe_cleanup_idempotent",
				probeAbortErr == nil && abortedProbe.State == model.LeaseFailed)
		}
		_ = os.RemoveAll(dir)
	}
	return rows, nil
}
