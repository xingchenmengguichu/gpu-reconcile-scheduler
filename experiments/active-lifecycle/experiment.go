package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/capacityledger"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/roleplacement"
)

const (
	evidenceClassLifecycle       = "deterministic_lifecycle"
	experimentSeed         int64 = 20270101

	scenarioTransitionMatrix = "transition_matrix"
	scenarioEvidenceGate     = "evidence_gate"
	scenarioReplayRestart    = "replay_restart_compaction"
	scenarioConcurrent       = "concurrent_terminal"
	scenarioRoleGroupLedger  = "role_group_and_ledger"
)

type metricRow struct {
	Scenario      string
	Case          string
	EvidenceClass string
	Metric        string
	Observed      int64
	Expected      int64
	Pass          bool
}

type scenarioRunner struct {
	Name string
	Run  func() ([]metricRow, error)
}

func scenarioRunners() []scenarioRunner {
	return []scenarioRunner{
		{Name: scenarioTransitionMatrix, Run: runTransitionMatrix},
		{Name: scenarioEvidenceGate, Run: runEvidenceGate},
		{Name: scenarioReplayRestart, Run: runReplayRestartCompaction},
		{Name: scenarioConcurrent, Run: runConcurrentTerminal},
		{Name: scenarioRoleGroupLedger, Run: runRoleGroupAndLedger},
		{Name: scenarioMulticardZone, Run: runMulticardNodeZone},
		{Name: scenarioDRARollback, Run: runDRAClaimFailureRollback},
	}
}

func runExperiment() ([]metricRow, error) {
	rows := make([]metricRow, 0)
	for _, runner := range scenarioRunners() {
		scenarioRows, err := runner.Run()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", runner.Name, err)
		}
		rows = append(rows, scenarioRows...)
	}
	return rows, nil
}

func addMetric(rows *[]metricRow, scenario, caseName, metric string, observed, expected int64) {
	*rows = append(*rows, metricRow{
		Scenario:      scenario,
		Case:          caseName,
		EvidenceClass: evidenceClassLifecycle,
		Metric:        metric,
		Observed:      observed,
		Expected:      expected,
		Pass:          observed == expected,
	})
}

func addBool(rows *[]metricRow, scenario, caseName, metric string, observed bool) {
	value := int64(0)
	if observed {
		value = 1
	}
	addMetric(rows, scenario, caseName, metric, value, 1)
}

func failedCheckCount(rows []metricRow) int {
	failed := 0
	for _, row := range rows {
		if !row.Pass {
			failed++
		}
	}
	return failed
}

func lifecyclePlacement() model.Placement {
	return model.Placement{Node: "node-a", CardID: "node-a/card-0"}
}

func lifecyclePod(uid string) model.Pod {
	pod := model.Pod{ID: "pod-" + uid, Slices: 1, MemoryMiB: 1024, Tenant: "tenant-a"}
	if uid != "" {
		pod.PodUID = uid
	}
	return pod
}

func lifecycleCard() model.Card {
	return model.Card{
		ID: "node-a/card-0", Node: "node-a", UUID: "GPU-LIFECYCLE-1", PCIAddress: "0000:01:00.0",
		Form: model.FormTimeSlice, SliceCount: 4, UsedSlices: 0,
		MeasuredUsedSlices: 0, MeasuredSliceKnown: true,
		MemoryMiB: 8192, DeclaredFreeMiB: 8192, DeclaredKnown: true,
		DeclaredSampledAtMillis: 900, MeasuredFreeMiB: 8192, MeasuredUsedMiB: 0,
		MeasuredAtMillis: 900,
	}
}

func lifecycleEvidence(current model.Lease, observed int64) lease.TerminalEvidence {
	return lease.TerminalEvidence{
		PodGone: true, DeviceReleased: true,
		ObservedAtMillis:       observed,
		PodGoneAtMillis:        observed,
		DeviceReleasedAtMillis: observed,
		LeaseID:                current.ID,
		PodUID:                 current.PodUID,
		CardID:                 current.Placement.CardID,
		Node:                   current.Placement.Node,
		DeviceID:               current.DeviceID,
		PartitionID:            current.PartitionID,
		ClaimUID:               current.ClaimUID,
	}
}

func seedLifecycleState(source string) (*lease.Manager, model.Lease, error) {
	manager := lease.NewActive()
	placement := lifecyclePlacement()
	boundPod := lifecyclePod("uid-lifecycle-1")
	unboundPod := lifecyclePod("")
	var current model.Lease
	switch source {
	case "pending_unbound":
		current = manager.Reserve(unboundPod, placement, 1000)
	case "pending_bound":
		current = manager.Reserve(boundPod, placement, 1000)
	case "active", "released":
		reserved := manager.Reserve(boundPod, placement, 1000)
		activated, ok := manager.Activate(reserved.ID, 1200)
		if !ok {
			return nil, model.Lease{}, fmt.Errorf("activate seed: %+v", activated)
		}
		if source == "active" {
			current = activated
			break
		}
		evidence := lifecycleEvidence(activated, 1300)
		updated, err := manager.ClaimWithEvidence(activated.ID, []model.LeaseState{model.LeaseActive}, model.LeaseReleased, 1300, evidence)
		if err != nil {
			return nil, model.Lease{}, fmt.Errorf("release seed: %w", err)
		}
		current = updated
	case "expired":
		reserved := manager.Reserve(unboundPod, placement, 1000)
		reclaimed := manager.ReclaimWithOptions(2000, 500, lease.ReclaimOptions{SkipActive: true})
		if len(reclaimed) != 1 || reclaimed[0].ID != reserved.ID {
			return nil, model.Lease{}, fmt.Errorf("expire seed reclaimed %+v", reclaimed)
		}
		current = reclaimed[0]
	case "failed":
		reserved := manager.Reserve(unboundPod, placement, 1000)
		updated, ok := manager.Claim(reserved.ID, []model.LeaseState{model.LeasePending}, model.LeaseFailed, 1200)
		if !ok {
			return nil, model.Lease{}, fmt.Errorf("fail seed: %+v", updated)
		}
		current = updated
	default:
		return nil, model.Lease{}, fmt.Errorf("unknown source %q", source)
	}
	if current.ID == "" || current.State == "" {
		return nil, model.Lease{}, fmt.Errorf("seed %s produced invalid lease", source)
	}
	return manager, current, nil
}

func transitionAllowed(source, operation string) bool {
	switch operation {
	case "activate":
		return source == "pending_bound"
	case "complete":
		return source == "active"
	case "abort":
		return source == "pending_unbound" || source == "pending_bound" || source == "active"
	case "reclaim":
		return source == "pending_unbound"
	case "heartbeat":
		return source == "pending_unbound" || source == "pending_bound" || source == "active"
	default:
		return false
	}
}

func runTransitionMatrix() ([]metricRow, error) {
	rows := make([]metricRow, 0, 90)
	sources := []string{"pending_unbound", "pending_bound", "active", "released", "expired", "failed"}
	operations := []string{"activate", "complete", "abort", "reclaim", "heartbeat"}
	for _, source := range sources {
		for _, operation := range operations {
			manager, current, err := seedLifecycleState(source)
			if err != nil {
				return nil, err
			}
			caseName := source + "/" + operation
			expectedAllowed := transitionAllowed(source, operation)
			accepted := false
			switch operation {
			case "activate":
				_, accepted = manager.Activate(current.ID, 2500)
			case "complete":
				evidence := lifecycleEvidence(current, 2400)
				_, err = manager.ClaimWithEvidence(current.ID, []model.LeaseState{model.LeaseActive}, model.LeaseReleased, 2500, evidence)
				accepted = err == nil
			case "abort":
				evidence := lifecycleEvidence(current, 2400)
				_, err = manager.ClaimWithEvidence(current.ID, []model.LeaseState{model.LeaseActive, model.LeasePending}, model.LeaseFailed, 2500, evidence)
				accepted = err == nil
			case "reclaim":
				reclaimed := manager.ReclaimWithOptions(5000, 1000, lease.ReclaimOptions{SkipActive: true})
				for _, candidate := range reclaimed {
					if candidate.ID == current.ID {
						accepted = true
					}
				}
			case "heartbeat":
				accepted = manager.MarkActive(current.ID, 2500)
			}
			addBool(&rows, scenarioTransitionMatrix, caseName, "accepted", accepted == expectedAllowed)
			addMetric(&rows, scenarioTransitionMatrix, caseName, "accepted_value", boolToInt(accepted), boolToInt(expectedAllowed))
			updated, ok := manager.Get(current.ID)
			expectedState := current.State
			if expectedAllowed && operation != "heartbeat" {
				switch operation {
				case "activate":
					expectedState = model.LeaseActive
				case "complete":
					expectedState = model.LeaseReleased
				case "abort":
					expectedState = model.LeaseFailed
				case "reclaim":
					expectedState = model.LeaseExpired
				}
			}
			addBool(&rows, scenarioTransitionMatrix, caseName, "state_matches", ok && updated.State == expectedState)
			historyErr := model.ValidateLeaseTransitionHistory(updated)
			addBool(&rows, scenarioTransitionMatrix, caseName, "history_valid", historyErr == nil)
		}
	}
	return rows, nil
}

func runEvidenceGate() ([]metricRow, error) {
	rows := make([]metricRow, 0, 48)
	cases := []struct {
		name         string
		mutate       func(*lease.TerminalEvidence)
		wantAccepted bool
	}{
		{"valid", func(*lease.TerminalEvidence) {}, true},
		{"missing_pod_gone", func(e *lease.TerminalEvidence) { e.PodGone = false }, false},
		{"missing_device_released", func(e *lease.TerminalEvidence) { e.DeviceReleased = false }, false},
		{"future_observed", func(e *lease.TerminalEvidence) { e.ObservedAtMillis = 3100 }, false},
		{"stale_evidence", func(e *lease.TerminalEvidence) {
			e.ObservedAtMillis = 1500
			e.PodGoneAtMillis = 1500
			e.DeviceReleasedAtMillis = 1500
		}, false},
		{"wrong_lease_id", func(e *lease.TerminalEvidence) { e.LeaseID = "other-lease" }, false},
		{"wrong_pod_uid", func(e *lease.TerminalEvidence) { e.PodUID = "other-pod" }, false},
		{"wrong_card_id", func(e *lease.TerminalEvidence) { e.CardID = "other-card" }, false},
		{"device_before_pod", func(e *lease.TerminalEvidence) {
			e.PodGoneAtMillis = 2800
			e.DeviceReleasedAtMillis = 2700
		}, false},
		{"missing_ordered_timestamps", func(e *lease.TerminalEvidence) {
			e.PodGoneAtMillis = 0
			e.DeviceReleasedAtMillis = 0
		}, false},
	}
	for _, testCase := range cases {
		manager := lease.NewActive()
		if err := manager.SetEvidenceMaxAgeMillis(1000); err != nil {
			return nil, err
		}
		reserved := manager.Reserve(lifecyclePod("uid-lifecycle-1"), lifecyclePlacement(), 1000)
		activated, ok := manager.Activate(reserved.ID, 1200)
		if !ok {
			return nil, fmt.Errorf("evidence seed activation failed")
		}
		beforeCard := lease.EffectiveCard(lifecycleCard(), manager.Snapshot())
		evidence := lifecycleEvidence(activated, 2800)
		evidence.LeaseID = activated.ID
		evidence.PodUID = activated.PodUID
		evidence.CardID = activated.Placement.CardID
		evidence.Node = activated.Placement.Node
		testCase.mutate(&evidence)
		_, err := manager.ClaimWithEvidence(activated.ID, []model.LeaseState{model.LeaseActive}, model.LeaseReleased, 3000, evidence)
		accepted := err == nil
		addBool(&rows, scenarioEvidenceGate, testCase.name, "accepted", accepted == testCase.wantAccepted)
		addMetric(&rows, scenarioEvidenceGate, testCase.name, "accepted_value", boolToInt(accepted), boolToInt(testCase.wantAccepted))
		updated, ok := manager.Get(activated.ID)
		expectedState := model.LeaseActive
		if testCase.wantAccepted {
			expectedState = model.LeaseReleased
		}
		addBool(&rows, scenarioEvidenceGate, testCase.name, "state_matches", ok && updated.State == expectedState)
		addBool(&rows, scenarioEvidenceGate, testCase.name, "history_valid", model.ValidateLeaseTransitionHistory(updated) == nil)
		afterCard := lease.EffectiveCard(lifecycleCard(), manager.Snapshot())
		capacityReturned := afterCard.MeasuredFreeMiB - beforeCard.MeasuredFreeMiB
		expectedReturned := int64(0)
		if testCase.wantAccepted {
			expectedReturned = 1024
		}
		addMetric(&rows, scenarioEvidenceGate, testCase.name, "capacity_returned_mib", capacityReturned, expectedReturned)
		_, evidenceProtected := manager.TerminalEvidenceFor(activated.ID)
		addBool(&rows, scenarioEvidenceGate, testCase.name, "evidence_present", evidenceProtected == testCase.wantAccepted)
		if testCase.wantAccepted {
			historyLength := len(updated.TransitionHistory)
			duplicateEvidence := lifecycleEvidence(activated, 2900)
			_, duplicateErr := manager.ClaimWithEvidence(activated.ID, []model.LeaseState{model.LeaseActive}, model.LeaseReleased, 3100, duplicateEvidence)
			duplicate, _ := manager.Get(activated.ID)
			addBool(&rows, scenarioEvidenceGate, testCase.name+"/duplicate_terminal", "rejected", duplicateErr != nil)
			addBool(&rows, scenarioEvidenceGate, testCase.name+"/duplicate_terminal", "state_unchanged",
				duplicate.State == model.LeaseReleased && len(duplicate.TransitionHistory) == historyLength)
			finalCard := lease.EffectiveCard(lifecycleCard(), manager.Snapshot())
			addMetric(&rows, scenarioEvidenceGate, testCase.name+"/duplicate_terminal", "capacity_returned_mib",
				finalCard.MeasuredFreeMiB-beforeCard.MeasuredFreeMiB, 1024)
		}
	}
	return rows, nil
}

func runReplayRestartCompaction() ([]metricRow, error) {
	rows := make([]metricRow, 0, 20)
	dir, err := os.MkdirTemp("", "active-lifecycle-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	path := filepath.Join(dir, "leases.json")
	store, err := lease.OpenActiveStore(path)
	if err != nil {
		return nil, err
	}
	card := lifecycleCard()
	placement := lifecyclePlacement()
	pod := lifecyclePod("uid-lifecycle-1")
	reserved, replayed, err := store.ReserveWithOptions(pod, placement, card, 1000, lease.CreateOptions{RequestID: "req-reserve"})
	if err != nil || replayed {
		return nil, fmt.Errorf("reserve: replayed=%v err=%w", replayed, err)
	}
	bound, _, err := store.BindWithOptions(reserved.ID, 1100, lease.BindOptions{PodUID: pod.PodUID, RequestID: "req-bind"})
	if err != nil {
		return nil, err
	}
	activated, replayed, err := store.ActivateWithOptions(bound.ID, 1200, lease.TransitionOptions{RequestID: "req-activate"})
	if err != nil || replayed {
		return nil, fmt.Errorf("activate: replayed=%v err=%w", replayed, err)
	}
	replayedLease, replayedFlag, replayErr := store.ActivateWithOptions(bound.ID, 1250, lease.TransitionOptions{RequestID: "req-activate"})
	addBool(&rows, scenarioReplayRestart, "activate_replay", "replayed", replayedFlag && replayErr == nil)
	addBool(&rows, scenarioReplayRestart, "activate_replay", "history_unchanged",
		replayedLease.State == model.LeaseActive && len(replayedLease.TransitionHistory) == len(activated.TransitionHistory))
	evidence := lifecycleEvidence(activated, 1400)
	completed, replayed, err := store.CompleteWithOptions(activated.ID, 1400, lease.TransitionOptions{
		RequestID: "req-complete", RequireEvidence: true, Evidence: &evidence,
	})
	if err != nil || replayed {
		return nil, fmt.Errorf("complete: replayed=%v err=%w", replayed, err)
	}
	reopened, err := lease.OpenActiveStore(path)
	if err != nil {
		return nil, err
	}
	recovered, ok := reopened.Manager().Get(completed.ID)
	addBool(&rows, scenarioReplayRestart, "restart", "state_released", ok && recovered.State == model.LeaseReleased)
	addMetric(&rows, scenarioReplayRestart, "restart", "history_length", int64(len(recovered.TransitionHistory)), 3)
	addBool(&rows, scenarioReplayRestart, "restart", "history_valid", model.ValidateLeaseTransitionHistory(recovered) == nil)
	_, evidencePresent := reopened.TerminalEvidenceFor(completed.ID)
	addBool(&rows, scenarioReplayRestart, "restart", "evidence_present", evidencePresent)
	addBool(&rows, scenarioReplayRestart, "restart", "strict_policy_preserved", reopened.ActivePolicy() && reopened.RequireTerminalEvidence())

	secondPod := lifecyclePod("uid-lifecycle-2")
	secondReserved, _, err := reopened.ReserveWithOptions(secondPod, placement, card, 1500, lease.CreateOptions{RequestID: "req-reserve-2"})
	if err != nil {
		return nil, err
	}
	secondBound, _, err := reopened.BindWithOptions(secondReserved.ID, 1550, lease.BindOptions{PodUID: secondPod.PodUID, RequestID: "req-bind-2"})
	if err != nil {
		return nil, err
	}
	secondActive, _, err := reopened.ActivateWithOptions(secondBound.ID, 1600, lease.TransitionOptions{RequestID: "req-activate-2"})
	if err != nil {
		return nil, err
	}
	removed, err := reopened.CompactWithOptions(1450, lease.CompactOptions{NowMillis: 1700, TombstoneRetentionMillis: 10000})
	if err != nil {
		return nil, err
	}
	addMetric(&rows, scenarioReplayRestart, "compaction", "removed_terminal", int64(removed), 1)
	after, err := lease.OpenActiveStore(path)
	if err != nil {
		return nil, err
	}
	_, hasCompacted := after.Manager().Get(completed.ID)
	live, hasLive := after.Manager().Get(secondActive.ID)
	addBool(&rows, scenarioReplayRestart, "compaction", "terminal_removed", !hasCompacted)
	addBool(&rows, scenarioReplayRestart, "compaction", "live_preserved", hasLive && live.State == model.LeaseActive)
	_, _, compactedErr := after.ReserveWithOptions(pod, placement, card, 2100, lease.CreateOptions{RequestID: "req-reserve"})
	addBool(&rows, scenarioReplayRestart, "compaction", "compacted_request_rejected", errors.Is(compactedErr, lease.ErrRequestCompacted))
	return rows, nil
}

func runConcurrentTerminal() ([]metricRow, error) {
	rows := make([]metricRow, 0, 8)
	dir, err := os.MkdirTemp("", "active-lifecycle-concurrent-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	store, err := lease.OpenActiveStore(filepath.Join(dir, "leases.json"))
	if err != nil {
		return nil, err
	}
	card := lifecycleCard()
	placement := lifecyclePlacement()
	pod := lifecyclePod("uid-lifecycle-1")
	reserved, _, err := store.ReserveWithOptions(pod, placement, card, 1000, lease.CreateOptions{RequestID: "req-concurrent-reserve"})
	if err != nil {
		return nil, err
	}
	bound, _, err := store.BindWithOptions(reserved.ID, 1100, lease.BindOptions{PodUID: pod.PodUID, RequestID: "req-concurrent-bind"})
	if err != nil {
		return nil, err
	}
	activated, _, err := store.ActivateWithOptions(bound.ID, 1200, lease.TransitionOptions{RequestID: "req-concurrent-activate"})
	if err != nil {
		return nil, err
	}
	beforeCard := lease.EffectiveCard(card, store.Manager().Snapshot())
	evidence := lifecycleEvidence(activated, 1800)
	var successes int64
	var failures int64
	var wait sync.WaitGroup
	for index := 0; index < 8; index++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			if _, err := store.CompleteWithEvidence(activated.ID, 1800, evidence); err != nil {
				atomic.AddInt64(&failures, 1)
				return
			}
			atomic.AddInt64(&successes, 1)
		}()
	}
	wait.Wait()
	addMetric(&rows, scenarioConcurrent, "complete_race", "successes", atomic.LoadInt64(&successes), 1)
	addMetric(&rows, scenarioConcurrent, "complete_race", "failures", atomic.LoadInt64(&failures), 7)
	final, ok := store.Manager().Get(activated.ID)
	addBool(&rows, scenarioConcurrent, "complete_race", "state_released", ok && final.State == model.LeaseReleased)
	addMetric(&rows, scenarioConcurrent, "complete_race", "history_length", int64(len(final.TransitionHistory)), 3)
	addBool(&rows, scenarioConcurrent, "complete_race", "history_valid", model.ValidateLeaseTransitionHistory(final) == nil)
	afterCard := lease.EffectiveCard(card, store.Manager().Snapshot())
	addMetric(&rows, scenarioConcurrent, "complete_race", "capacity_returned_mib", afterCard.MeasuredFreeMiB-beforeCard.MeasuredFreeMiB, 1024)
	return rows, nil
}

func runRoleGroupAndLedger() ([]metricRow, error) {
	rows := make([]metricRow, 0, 20)
	members := []roleplacement.Member{
		{ID: "prefill-1", Role: roleplacement.RolePrefill, PairIndex: 0, CardID: "node-a/card-0"},
		{ID: "decode-1", Role: roleplacement.RoleDecode, PairIndex: 0, CardID: "node-b/card-0"},
	}
	group, err := roleplacement.NewGroup("group-1", members, roleplacement.FailurePolicyHoldForOperator)
	if err != nil {
		return nil, err
	}
	if err := group.Activate("req-group-activate", 1000); err != nil {
		return nil, err
	}
	if err := group.Fail("prefill-1", "req-group-fail", 1100, "device unavailable"); err != nil {
		return nil, err
	}
	evidence := roleplacement.ReleaseEvidence{PodGone: true, DeviceReleased: true, ObservedAtMillis: 1200}
	if err := group.ObserveRelease("prefill-1", evidence, 1300); err != nil {
		return nil, err
	}
	addBool(&rows, scenarioRoleGroupLedger, "role_group", "half_evidence_holds_capacity", group.State() == roleplacement.GroupFailing && !group.CapacityReturned())
	if err := group.ObserveRelease("decode-1", evidence, 1300); err != nil {
		return nil, err
	}
	addBool(&rows, scenarioRoleGroupLedger, "role_group", "all_evidence_hold_policy_holds_capacity", group.State() == roleplacement.GroupFailing && !group.CapacityReturned())
	if err := group.Compensate("req-group-compensate", 1400); err != nil {
		return nil, err
	}
	addBool(&rows, scenarioRoleGroupLedger, "role_group", "compensate_releases_once", group.State() == roleplacement.GroupReleased && group.CapacityReturned())
	replayErr := group.Compensate("req-group-compensate", 1500)
	addBool(&rows, scenarioRoleGroupLedger, "role_group", "compensate_replay_idempotent", replayErr == nil)
	terminalErr := group.Compensate("req-group-compensate-2", 1600)
	addBool(&rows, scenarioRoleGroupLedger, "role_group", "second_compensate_rejected", errors.Is(terminalErr, roleplacement.ErrTerminalGroup))

	coordinator := capacityledger.NewCoordinator()
	if err := coordinator.OpenRegion("region-a", 2, 2048, 1000); err != nil {
		return nil, err
	}
	if err := coordinator.SetQuota("tenant-a", 2, 2048, 1000); err != nil {
		return nil, err
	}
	if _, err := coordinator.Reserve("region-a", "tenant-a", "res-1", 1, 1024, 1, 1, 1100); err != nil {
		return nil, err
	}
	if _, err := coordinator.Settle("region-a", "res-1", "lease-1", 1, 1, 1200); err != nil {
		return nil, err
	}
	settledReplay, err := coordinator.Settle("region-a", "res-1", "lease-1", 1, 1, 1250)
	addBool(&rows, scenarioRoleGroupLedger, "capacity_ledger", "settle_replay_idempotent", err == nil && settledReplay)
	inUse := coordinator.Ledger().Balance(capacityledger.InUseAccount("region-a", "tenant-a"), capacityledger.ResourceCards)
	addMetric(&rows, scenarioRoleGroupLedger, "capacity_ledger", "inuse_cards_after_settle", inUse, 1)
	if _, err := coordinator.Release("region-a", "lease-1", 1, 2, 1300); err != nil {
		return nil, err
	}
	releaseReplay, err := coordinator.Release("region-a", "lease-1", 1, 2, 1350)
	addBool(&rows, scenarioRoleGroupLedger, "capacity_ledger", "release_replay_idempotent", err == nil && releaseReplay)
	freeCards := coordinator.Ledger().Balance(capacityledger.FreeAccount("region-a"), capacityledger.ResourceCards)
	quotaCards := coordinator.Ledger().Balance(capacityledger.QuotaAvailableAccount("tenant-a"), capacityledger.ResourceCards)
	addMetric(&rows, scenarioRoleGroupLedger, "capacity_ledger", "free_cards_after_release", freeCards, 2)
	addMetric(&rows, scenarioRoleGroupLedger, "capacity_ledger", "quota_available_cards_after_release", quotaCards, 2)
	addBool(&rows, scenarioRoleGroupLedger, "capacity_ledger", "ledger_verifies", coordinator.Ledger().Verify() == nil)
	if _, err := coordinator.Reserve("region-a", "tenant-a", "res-2", 1, 1024, 1, 3, 1400); err != nil {
		return nil, err
	}
	if _, err := coordinator.Compensate("region-a", "res-2", 1, 3, 1450); err != nil {
		return nil, err
	}
	compensateReplay, err := coordinator.Compensate("region-a", "res-2", 1, 3, 1500)
	addBool(&rows, scenarioRoleGroupLedger, "capacity_ledger", "compensate_replay_idempotent", err == nil && compensateReplay)
	freeAfterCompensate := coordinator.Ledger().Balance(capacityledger.FreeAccount("region-a"), capacityledger.ResourceCards)
	quotaAfterCompensate := coordinator.Ledger().Balance(capacityledger.QuotaAvailableAccount("tenant-a"), capacityledger.ResourceCards)
	addMetric(&rows, scenarioRoleGroupLedger, "capacity_ledger", "free_cards_after_compensate", freeAfterCompensate, 2)
	addMetric(&rows, scenarioRoleGroupLedger, "capacity_ledger", "quota_available_cards_after_compensate", quotaAfterCompensate, 2)
	addBool(&rows, scenarioRoleGroupLedger, "capacity_ledger", "ledger_verifies_after_compensate", coordinator.Ledger().Verify() == nil)
	return rows, nil
}

func boolToInt(value bool) int64 {
	if value {
		return 1
	}
	return 0
}
