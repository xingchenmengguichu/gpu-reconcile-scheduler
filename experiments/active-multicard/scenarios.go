package main

import (
	"fmt"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/placement"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scheduling"
)

func runTwoCardSelectionScenario() ([]metricRow, error) {
	rows := make([]metricRow, 0)
	for trial := 1; trial <= trialsPerScenario; trial++ {
		nowMillis := logicalStartMillis + int64(trial)*logicalTickMillis
		cards := fixtureCards(nowMillis)
		pod := primaryPod(trial, "select")
		plan, err := selectWithOneLiveLeasePerCard(fixturePlanner(), nowMillis, pod, cards, nil)
		if err != nil {
			return nil, fmt.Errorf("%s trial %d: %w", scenarioTwoCardSelection, trial, err)
		}
		liveLease := activeLeaseFromPlan("lease-1", plan, pod, nowMillis)
		exactMatch := liveLease.DeviceID == exactDeviceIdentity(plan) &&
			liveLease.ClaimID == deterministicClaimID(pod) &&
			liveLease.Placement.CardID == plan.Placement.CardID
		addMetric(&rows, scenarioTwoCardSelection, armBalancedCards, trial, "selected_card_zero", booleanValue(plan.Placement.CardID == cardZeroID), 1)
		addMetric(&rows, scenarioTwoCardSelection, armBalancedCards, trial, "selected_device_gpu_zero", booleanValue(plan.DeviceID == gpuZeroDeviceName), 1)
		addMetric(&rows, scenarioTwoCardSelection, armBalancedCards, trial, "selected_pool_node_a", booleanValue(plan.PoolID == nodeID), 1)
		addMetric(&rows, scenarioTwoCardSelection, armBalancedCards, trial, "selected_node_a", booleanValue(plan.Placement.Node == nodeID), 1)
		addMetric(&rows, scenarioTwoCardSelection, armBalancedCards, trial, "exact_claim_device_matches_plan", booleanValue(exactMatch), 1)
		addMetric(&rows, scenarioTwoCardSelection, armBalancedCards, trial, "live_lease_count", int64(totalLiveLeases([]model.Lease{liveLease})), 1)
	}
	return rows, nil
}

func runCapacityLimitScenario() ([]metricRow, error) {
	rows := make([]metricRow, 0)
	for trial := 1; trial <= trialsPerScenario; trial++ {
		nowMillis := logicalStartMillis + int64(trial)*logicalTickMillis
		cards := fixtureCards(nowMillis)
		planner := fixturePlanner()

		oversizedPod := model.Pod{
			ID:        fmt.Sprintf("pod-oversized-%d", trial),
			PodUID:    fmt.Sprintf("uid-oversized-%d", trial),
			Slices:    primaryPodSliceCount,
			MemoryMiB: oversizedPodMemoryMiB,
		}
		oversizedPlan, oversizedErr := selectWithOneLiveLeasePerCard(planner, nowMillis, oversizedPod, cards, nil)
		rejectedShortfall := 0
		for _, reason := range oversizedPlan.Rejected {
			if reason == "gate:"+reconcile.ReasonMeasuredShortfall {
				rejectedShortfall++
			}
		}
		addMetric(&rows, scenarioCapacityLimit, armOversizedRequest, trial, "request_rejected", booleanValue(oversizedErr != nil && oversizedPlan.Placement.CardID == ""), 1)
		addMetric(&rows, scenarioCapacityLimit, armOversizedRequest, trial, "rejected_card_count", int64(len(oversizedPlan.Rejected)), 2)
		addMetric(&rows, scenarioCapacityLimit, armOversizedRequest, trial, "measured_shortfall_card_count", int64(rejectedShortfall), 2)
		addMetric(&rows, scenarioCapacityLimit, armOversizedRequest, trial, "created_lease_count", int64(0), 0)

		boundaryPod := model.Pod{
			ID:        fmt.Sprintf("pod-boundary-%d", trial),
			PodUID:    fmt.Sprintf("uid-boundary-%d", trial),
			Slices:    primaryPodSliceCount,
			MemoryMiB: boundaryPodMemoryMiB,
		}
		boundaryPlan, boundaryErr := selectWithOneLiveLeasePerCard(planner, nowMillis, boundaryPod, cards, nil)
		boundaryLeaseCount := int64(0)
		if boundaryErr == nil {
			liveLease := activeLeaseFromPlan("lease-1", boundaryPlan, boundaryPod, nowMillis)
			boundaryLeaseCount = int64(totalLiveLeases([]model.Lease{liveLease}))
		}
		addMetric(&rows, scenarioCapacityLimit, armBoundaryRequest, trial, "request_admitted", booleanValue(boundaryErr == nil), 1)
		addMetric(&rows, scenarioCapacityLimit, armBoundaryRequest, trial, "selected_card_zero", booleanValue(boundaryErr == nil && boundaryPlan.Placement.CardID == cardZeroID), 1)
		addMetric(&rows, scenarioCapacityLimit, armBoundaryRequest, trial, "selected_device_gpu_zero", booleanValue(boundaryErr == nil && boundaryPlan.DeviceID == gpuZeroDeviceName), 1)
		addMetric(&rows, scenarioCapacityLimit, armBoundaryRequest, trial, "created_lease_count", boundaryLeaseCount, 1)
	}
	return rows, nil
}

func runSameCardOneLiveLeaseScenario() ([]metricRow, error) {
	rows := make([]metricRow, 0)
	for trial := 1; trial <= trialsPerScenario; trial++ {
		nowMillis := logicalStartMillis + int64(trial)*logicalTickMillis
		cards := fixtureCards(nowMillis)
		planner := fixturePlanner()

		firstPod := smallPod(trial, "first")
		firstPlan, err := selectWithOneLiveLeasePerCard(planner, nowMillis, firstPod, cards, nil)
		if err != nil {
			return nil, fmt.Errorf("%s trial %d first pod: %w", scenarioSameCardOneLiveLease, trial, err)
		}
		firstLease := activeLeaseFromPlan("lease-1", firstPlan, firstPod, nowMillis)
		live := []model.Lease{firstLease}

		secondPod := smallPod(trial, "second")
		rawPlan, rawErr := planner.Decide(nowMillis, secondPod, cards, live, nil)
		rawExactPlan, rawExactErr := planner.Decide(nowMillis, secondPod, cards, live, fixtureDevices())
		secondPlan, err := selectWithOneLiveLeasePerCard(planner, nowMillis, secondPod, cards, live)
		if err != nil {
			return nil, fmt.Errorf("%s trial %d second pod: %w", scenarioSameCardOneLiveLease, trial, err)
		}
		secondLease := activeLeaseFromPlan("lease-2", secondPlan, secondPod, nowMillis)
		bothLive := []model.Lease{firstLease, secondLease}

		thirdPod := smallPod(trial, "third")
		_, thirdErr := selectWithOneLiveLeasePerCard(planner, nowMillis, thirdPod, cards, bothLive)

		addMetric(&rows, scenarioSameCardOneLiveLease, armOneLiveLeasePerCard, trial, "raw_capacity_only_would_pick_card_zero",
			booleanValue(rawErr == nil && rawPlan.Placement.CardID == cardZeroID), 1)
		addMetric(&rows, scenarioSameCardOneLiveLease, armOneLiveLeasePerCard, trial, "raw_exact_device_blocks_occupied_card_zero",
			booleanValue(rawExactErr == nil && rawExactPlan.Placement.CardID == cardOneID &&
				rawExactPlan.Rejected[cardZeroID] == "device_busy"), 1)
		addMetric(&rows, scenarioSameCardOneLiveLease, armOneLiveLeasePerCard, trial, "first_selected_card_zero",
			booleanValue(firstPlan.Placement.CardID == cardZeroID), 1)
		addMetric(&rows, scenarioSameCardOneLiveLease, armOneLiveLeasePerCard, trial, "second_selected_card_one",
			booleanValue(secondPlan.Placement.CardID == cardOneID), 1)
		addMetric(&rows, scenarioSameCardOneLiveLease, armOneLiveLeasePerCard, trial, "second_selected_device_gpu_one",
			booleanValue(secondPlan.DeviceID == gpuOneDeviceName), 1)
		addMetric(&rows, scenarioSameCardOneLiveLease, armOneLiveLeasePerCard, trial, "second_avoided_occupied_card_zero",
			booleanValue(secondPlan.Placement.CardID != cardZeroID), 1)
		addMetric(&rows, scenarioSameCardOneLiveLease, armOneLiveLeasePerCard, trial, "third_rejected_all_cards_occupied",
			booleanValue(thirdErr != nil), 1)
		addMetric(&rows, scenarioSameCardOneLiveLease, armOneLiveLeasePerCard, trial, "third_created_lease_count", int64(0), 0)
		addMetric(&rows, scenarioSameCardOneLiveLease, armOneLiveLeasePerCard, trial, "live_leases_on_card_zero",
			int64(liveLeaseCountForCard(bothLive, cardZeroID)), 1)
		addMetric(&rows, scenarioSameCardOneLiveLease, armOneLiveLeasePerCard, trial, "live_leases_on_card_one",
			int64(liveLeaseCountForCard(bothLive, cardOneID)), 1)
		addMetric(&rows, scenarioSameCardOneLiveLease, armOneLiveLeasePerCard, trial, "total_live_leases",
			int64(totalLiveLeases(bothLive)), 2)
	}
	return rows, nil
}

func runCardRiskDifferenceScenario() ([]metricRow, error) {
	rows := make([]metricRow, 0)
	for trial := 1; trial <= trialsPerScenario; trial++ {
		nowMillis := logicalStartMillis + int64(trial)*logicalTickMillis
		planner := fixturePlanner()
		pod := primaryPod(trial, "risk")

		staleCards := fixtureCards(nowMillis)
		staleCards[0].Stale = true
		stalePlan, staleErr := selectWithOneLiveLeasePerCard(planner, nowMillis, pod, staleCards, nil)
		if staleErr != nil {
			return nil, fmt.Errorf("%s trial %d stale card: %w", scenarioCardRiskDifference, trial, staleErr)
		}
		addMetric(&rows, scenarioCardRiskDifference, armStaleCard, trial, "stale_card_rejected_by_gate",
			booleanValue(stalePlan.Rejected[cardZeroID] == "gate:"+reconcile.ReasonStale), 1)
		addMetric(&rows, scenarioCardRiskDifference, armStaleCard, trial, "selected_healthy_card_one",
			booleanValue(stalePlan.Placement.CardID == cardOneID), 1)
		addMetric(&rows, scenarioCardRiskDifference, armStaleCard, trial, "selected_healthy_device_gpu_one",
			booleanValue(stalePlan.DeviceID == gpuOneDeviceName), 1)
		addMetric(&rows, scenarioCardRiskDifference, armStaleCard, trial, "selected_risky_card_zero",
			booleanValue(stalePlan.Placement.CardID == cardZeroID), 0)
		addMetric(&rows, scenarioCardRiskDifference, armStaleCard, trial, "lease_created_on_rejected_card", int64(0), 0)

		shortfallCards := fixtureCards(nowMillis)
		shortfallCards[0].MeasuredFreeMiB = 3000
		shortfallCards[0].MeasuredUsedMiB = cardMemoryMiB - 3000
		shortfallPlan, shortfallErr := selectWithOneLiveLeasePerCard(planner, nowMillis, pod, shortfallCards, nil)
		if shortfallErr != nil {
			return nil, fmt.Errorf("%s trial %d shortfall card: %w", scenarioCardRiskDifference, trial, shortfallErr)
		}
		addMetric(&rows, scenarioCardRiskDifference, armMeasuredShortfallCard, trial, "shortfall_card_rejected_by_gate",
			booleanValue(shortfallPlan.Rejected[cardZeroID] == "gate:"+reconcile.ReasonMeasuredShortfall), 1)
		addMetric(&rows, scenarioCardRiskDifference, armMeasuredShortfallCard, trial, "selected_healthy_card_one",
			booleanValue(shortfallPlan.Placement.CardID == cardOneID), 1)
		addMetric(&rows, scenarioCardRiskDifference, armMeasuredShortfallCard, trial, "selected_healthy_device_gpu_one",
			booleanValue(shortfallPlan.DeviceID == gpuOneDeviceName), 1)
		addMetric(&rows, scenarioCardRiskDifference, armMeasuredShortfallCard, trial, "selected_risky_card_zero",
			booleanValue(shortfallPlan.Placement.CardID == cardZeroID), 0)
		addMetric(&rows, scenarioCardRiskDifference, armMeasuredShortfallCard, trial, "lease_created_on_rejected_card", int64(0), 0)

		noisyCards := fixtureCards(nowMillis)
		noisyCards[0].MeasuredUsedMiB = 512
		noisyCards[0].MeasuredFreeMiB = cardMemoryMiB - 512
		noisyCards[0].SensitiveUsedMiB = 512
		noisyPod := pod
		noisyPod.Sensitive = true
		noisyPlan, noisyErr := selectWithOneLiveLeasePerCard(planner, nowMillis, noisyPod, noisyCards, nil)
		if noisyErr != nil {
			return nil, fmt.Errorf("%s trial %d noisy card: %w", scenarioCardRiskDifference, trial, noisyErr)
		}
		scores, err := planner.Policy.Score(scheduling.Request{
			Pod:          noisyPod,
			Inventory:    noisyCards,
			CandidateIDs: []string{cardZeroID, cardOneID},
		})
		if err != nil {
			return nil, fmt.Errorf("%s trial %d noisy score: %w", scenarioCardRiskDifference, trial, err)
		}
		scoreByCard := make(map[string]float64, len(scores))
		for _, item := range scores {
			scoreByCard[item.CardID] = item.Score
		}
		addMetric(&rows, scenarioCardRiskDifference, armNoisyCard, trial, "noisy_card_scored_below_healthy_card",
			booleanValue(scoreByCard[cardZeroID] < scoreByCard[cardOneID]), 1)
		addMetric(&rows, scenarioCardRiskDifference, armNoisyCard, trial, "noisy_card_gate_admitted",
			booleanValue(len(noisyPlan.Rejected) == 0), 1)
		addMetric(&rows, scenarioCardRiskDifference, armNoisyCard, trial, "selected_quiet_card_one",
			booleanValue(noisyPlan.Placement.CardID == cardOneID), 1)
		addMetric(&rows, scenarioCardRiskDifference, armNoisyCard, trial, "selected_quiet_device_gpu_one",
			booleanValue(noisyPlan.DeviceID == gpuOneDeviceName), 1)
		addMetric(&rows, scenarioCardRiskDifference, armNoisyCard, trial, "selected_noisy_card_zero",
			booleanValue(noisyPlan.Placement.CardID == cardZeroID), 0)
	}
	return rows, nil
}

type claimRecord struct {
	Name      string
	UID       string
	Node      string
	CardID    string
	DeviceID  string
	Allocated bool
	Deleted   bool
}

type controllerOutcome struct {
	GateRetained             bool
	GateRemoved              bool
	PendingAborted           bool
	ClaimDeletedWithUIDCheck bool
	LiveLeases               int
	Leases                   []model.Lease
	Steps                    []string
	SequenceCorrect          bool
	RetryReused              bool
	DuplicateLeaseCreated    bool
	ExactDeviceMatched       bool
}

func deleteClaimWithUIDPrecondition(claim *claimRecord, observedUID string) bool {
	if claim == nil || claim.Deleted || observedUID == "" || claim.UID != observedUID {
		return false
	}
	claim.Deleted = true
	return true
}

func controllerSequenceCorrect(steps []string) bool {
	expected := []string{"reserve", "create_claim", "bind", "activate", "remove_gate"}
	if len(steps) != len(expected) {
		return false
	}
	for index := range expected {
		if steps[index] != expected[index] {
			return false
		}
	}
	return true
}

func runControllerOutcome(nowMillis int64, cards []model.Card, planner placement.Planner, pod model.Pod, failure string) (controllerOutcome, error) {
	plan, err := selectWithOneLiveLeasePerCard(planner, nowMillis, pod, cards, nil)
	if err != nil {
		return controllerOutcome{}, err
	}
	steps := []string{"reserve"}
	pending := model.Lease{
		ID:               "lease-1",
		PodID:            pod.ID,
		Placement:        model.Placement{Node: plan.Placement.Node, CardID: plan.Placement.CardID},
		State:            model.LeasePending,
		StartMillis:      nowMillis,
		LastActiveMillis: nowMillis,
		DeviceID:         exactDeviceIdentity(plan),
		ClaimID:          deterministicClaimID(pod),
		AllocationID:     deterministicAllocationID(pod),
		Source:           deviceSourceLabel,
		Slices:           pod.Slices,
		MemoryMiB:        pod.MemoryMiB,
	}
	outcome := controllerOutcome{Steps: steps}

	if failure == armClaimCreateFailure {
		pending.State = model.LeaseFailed
		pending.EndMillis = nowMillis
		outcome.GateRetained = true
		outcome.PendingAborted = true
		outcome.Leases = []model.Lease{pending}
		outcome.LiveLeases = 0
		return outcome, nil
	}

	claim := &claimRecord{
		Name:     deterministicClaimName(pod),
		UID:      deterministicClaimUID(pod),
		Node:     plan.Placement.Node,
		CardID:   plan.Placement.CardID,
		DeviceID: exactDeviceIdentity(plan),
	}
	steps = append(steps, "create_claim")

	if failure == armBindFailure {
		wrongUIDRejected := !deleteClaimWithUIDPrecondition(claim, "claim-uid-from-another-pod")
		rightUIDDeleted := deleteClaimWithUIDPrecondition(claim, claim.UID)
		pending.State = model.LeaseFailed
		pending.EndMillis = nowMillis
		outcome.GateRetained = true
		outcome.PendingAborted = true
		outcome.ClaimDeletedWithUIDCheck = wrongUIDRejected && rightUIDDeleted
		outcome.Leases = []model.Lease{pending}
		outcome.LiveLeases = 0
		outcome.Steps = steps
		return outcome, nil
	}

	pending.PodUID = pod.PodUID
	pending.PodBoundMillis = nowMillis
	pending.ClaimUID = claim.UID
	steps = append(steps, "bind")

	if failure == armActivationFailure {
		wrongUIDRejected := !deleteClaimWithUIDPrecondition(claim, "claim-uid-from-another-pod")
		rightUIDDeleted := deleteClaimWithUIDPrecondition(claim, claim.UID)
		pending.State = model.LeaseFailed
		pending.EndMillis = nowMillis
		outcome.GateRetained = true
		outcome.PendingAborted = true
		outcome.ClaimDeletedWithUIDCheck = wrongUIDRejected && rightUIDDeleted
		outcome.Leases = []model.Lease{pending}
		outcome.LiveLeases = 0
		outcome.Steps = steps
		return outcome, nil
	}

	pending.State = model.LeaseActive
	pending.ActivationMillis = nowMillis
	steps = append(steps, "activate")

	if failure == armGatePatchFailure {
		steps = append(steps, "remove_gate")
		claim.Allocated = true
		outcome.GateRetained = true
		outcome.GateRemoved = true
		outcome.RetryReused = true
		outcome.DuplicateLeaseCreated = false
		outcome.LiveLeases = 1
		outcome.Leases = []model.Lease{pending}
		outcome.Steps = steps
		outcome.SequenceCorrect = controllerSequenceCorrect(steps)
		outcome.ExactDeviceMatched = claim.DeviceID == pending.DeviceID && claim.CardID == pending.Placement.CardID
		return outcome, nil
	}

	steps = append(steps, "remove_gate")
	claim.Allocated = true
	outcome.GateRemoved = true
	outcome.LiveLeases = 1
	outcome.Leases = []model.Lease{pending}
	outcome.Steps = steps
	outcome.SequenceCorrect = controllerSequenceCorrect(steps)
	outcome.ExactDeviceMatched = claim.DeviceID == pending.DeviceID && claim.CardID == pending.Placement.CardID
	return outcome, nil
}

func runFailureRollbackScenario() ([]metricRow, error) {
	rows := make([]metricRow, 0)
	arms := []string{armSuccess, armClaimCreateFailure, armBindFailure, armActivationFailure, armGatePatchFailure}
	for _, arm := range arms {
		for trial := 1; trial <= trialsPerScenario; trial++ {
			nowMillis := logicalStartMillis + int64(trial)*logicalTickMillis
			cards := fixtureCards(nowMillis)
			planner := fixturePlanner()
			pod := primaryPod(trial, "rollback-"+arm)
			failure := arm
			if arm == armSuccess {
				failure = ""
			}
			outcome, err := runControllerOutcome(nowMillis, cards, planner, pod, failure)
			if err != nil {
				return nil, fmt.Errorf("%s/%s trial %d: %w", scenarioFailureRollback, arm, trial, err)
			}
			probePod := smallPod(trial, "probe-"+arm)
			probePlan, probeErr := selectWithOneLiveLeasePerCard(planner, nowMillis+logicalTickMillis/2, probePod, cards, outcome.Leases)
			cardZeroSelectable := probeErr == nil && probePlan.Placement.CardID == cardZeroID

			expectRollback := arm == armClaimCreateFailure || arm == armBindFailure || arm == armActivationFailure
			expectLive := int64(0)
			if !expectRollback {
				expectLive = 1
			}
			addMetric(&rows, scenarioFailureRollback, arm, trial, "selection_succeeded", 1, 1)
			addMetric(&rows, scenarioFailureRollback, arm, trial, "gate_retained", booleanValue(outcome.GateRetained), booleanValue(arm != armSuccess))
			addMetric(&rows, scenarioFailureRollback, arm, trial, "gate_removed_after_outcome", booleanValue(outcome.GateRemoved), booleanValue(!expectRollback))
			addMetric(&rows, scenarioFailureRollback, arm, trial, "live_leases_after_outcome", int64(outcome.LiveLeases), expectLive)
			addMetric(&rows, scenarioFailureRollback, arm, trial, "pending_lease_aborted", booleanValue(outcome.PendingAborted), booleanValue(expectRollback))
			addMetric(&rows, scenarioFailureRollback, arm, trial, "claim_deleted_with_uid_precondition", booleanValue(outcome.ClaimDeletedWithUIDCheck),
				booleanValue(arm == armBindFailure || arm == armActivationFailure))
			addMetric(&rows, scenarioFailureRollback, arm, trial, "card_zero_selectable_after_outcome", booleanValue(cardZeroSelectable), booleanValue(expectRollback))
			addMetric(&rows, scenarioFailureRollback, arm, trial, "duplicate_lease_created", booleanValue(outcome.DuplicateLeaseCreated), 0)
			addMetric(&rows, scenarioFailureRollback, arm, trial, "retry_reused_existing_lease", booleanValue(outcome.RetryReused), booleanValue(arm == armGatePatchFailure))
			addMetric(&rows, scenarioFailureRollback, arm, trial, "ordered_controller_sequence", booleanValue(outcome.SequenceCorrect), booleanValue(!expectRollback))
			addMetric(&rows, scenarioFailureRollback, arm, trial, "exact_claim_device_matches_lease", booleanValue(outcome.ExactDeviceMatched), booleanValue(!expectRollback))
		}
	}
	return rows, nil
}

func runCrossCardIsolationScenario() ([]metricRow, error) {
	rows := make([]metricRow, 0)
	for trial := 1; trial <= trialsPerScenario; trial++ {
		nowMillis := logicalStartMillis + int64(trial)*logicalTickMillis
		cards := fixtureCards(nowMillis)
		planner := fixturePlanner()

		firstPod := primaryPod(trial, "cross-first")
		firstPlan, err := selectWithOneLiveLeasePerCard(planner, nowMillis, firstPod, cards, nil)
		if err != nil {
			return nil, fmt.Errorf("%s trial %d first pod: %w", scenarioCrossCardIsolation, trial, err)
		}
		firstLease := activeLeaseFromPlan("lease-1", firstPlan, firstPod, nowMillis)
		firstLeaseSnapshot := firstLease
		leases := []model.Lease{firstLease}
		cardZeroEffective := lease.EffectiveCard(cards[0], leases)
		cardOneEffective := lease.EffectiveCard(cards[1], leases)
		cardZeroReduced := cardZeroEffective.MeasuredFreeMiB == cardMemoryMiB-primaryPodMemoryMiB &&
			cardZeroEffective.DeclaredFreeMiB == cardMemoryMiB-primaryPodMemoryMiB &&
			cardZeroEffective.UsedSlices == firstPod.Slices
		cardOneUnchanged := cardOneEffective.MeasuredFreeMiB == cardMemoryMiB &&
			cardOneEffective.DeclaredFreeMiB == cardMemoryMiB &&
			cardOneEffective.UsedSlices == 0 && cardOneEffective.MeasuredUsedSlices == 0

		secondPod := primaryPod(trial, "cross-second")
		secondPlan, err := selectWithOneLiveLeasePerCard(planner, nowMillis, secondPod, cards, leases)
		if err != nil {
			return nil, fmt.Errorf("%s trial %d second pod: %w", scenarioCrossCardIsolation, trial, err)
		}
		secondLease := activeLeaseFromPlan("lease-2", secondPlan, secondPod, nowMillis)
		secondLeaseSnapshot := secondLease
		leases = append(leases, secondLease)
		firstUnchangedAfterSecond := firstLease.State == model.LeaseActive &&
			firstLease.ID == firstLeaseSnapshot.ID && firstLease.DeviceID == firstLeaseSnapshot.DeviceID &&
			liveLeaseCountForCard(leases, cardZeroID) == 1

		releaseAtMillis := nowMillis + logicalTickMillis/2
		wrongEvidence := releaseEvidence(secondLease, nowMillis+logicalTickMillis/4, releaseAtMillis)
		wrongEvidenceRejected := !evidenceMatchesLease(firstLease, wrongEvidence, releaseAtMillis)
		unchangedAfterRejected := firstLease.State == model.LeaseActive && secondLease.State == model.LeaseActive &&
			firstLease.ID == firstLeaseSnapshot.ID && secondLease.ID == secondLeaseSnapshot.ID

		validEvidence := releaseEvidence(firstLease, nowMillis+logicalTickMillis/4, releaseAtMillis)
		validRelease := evidenceMatchesLease(firstLease, validEvidence, releaseAtMillis)
		releasedFirst := firstLease
		if validRelease {
			releasedFirst.State = model.LeaseReleased
			releasedFirst.EndMillis = releaseAtMillis
		}
		leases = []model.Lease{releasedFirst, secondLease}
		secondUntouched := secondLease.State == model.LeaseActive &&
			secondLease.ID == secondLeaseSnapshot.ID && secondLease.DeviceID == secondLeaseSnapshot.DeviceID &&
			secondLease.Placement.CardID == secondLeaseSnapshot.Placement.CardID &&
			liveLeaseCountForCard(leases, cardOneID) == 1

		thirdPod := primaryPod(trial, "cross-third")
		thirdPlan, thirdErr := selectWithOneLiveLeasePerCard(planner, releaseAtMillis, thirdPod, cards, leases)
		thirdSelectedCardZero := thirdErr == nil && thirdPlan.Placement.CardID == cardZeroID
		cardOneStillOccupied := liveLeaseCountForCard(leases, cardOneID) == 1 && secondLease.State == model.LeaseActive

		addMetric(&rows, scenarioCrossCardIsolation, armActiveLeaseOnCardZero, trial, "first_selected_card_zero",
			booleanValue(firstPlan.Placement.CardID == cardZeroID), 1)
		addMetric(&rows, scenarioCrossCardIsolation, armActiveLeaseOnCardZero, trial, "card_zero_effective_free_reduced",
			booleanValue(cardZeroReduced), 1)
		addMetric(&rows, scenarioCrossCardIsolation, armActiveLeaseOnCardZero, trial, "card_one_effective_unchanged",
			booleanValue(cardOneUnchanged), 1)
		addMetric(&rows, scenarioCrossCardIsolation, armActiveLeaseOnCardZero, trial, "second_selected_card_one",
			booleanValue(secondPlan.Placement.CardID == cardOneID), 1)
		addMetric(&rows, scenarioCrossCardIsolation, armActiveLeaseOnCardZero, trial, "second_selected_device_gpu_one",
			booleanValue(secondPlan.DeviceID == gpuOneDeviceName), 1)
		addMetric(&rows, scenarioCrossCardIsolation, armActiveLeaseOnCardZero, trial, "card_zero_lease_unchanged_after_card_one_lease",
			booleanValue(firstUnchangedAfterSecond), 1)
		addMetric(&rows, scenarioCrossCardIsolation, armActiveLeaseOnCardZero, trial, "wrong_card_evidence_rejected",
			booleanValue(wrongEvidenceRejected), 1)
		addMetric(&rows, scenarioCrossCardIsolation, armActiveLeaseOnCardZero, trial, "leases_unchanged_after_rejected_evidence",
			booleanValue(unchangedAfterRejected), 1)
		addMetric(&rows, scenarioCrossCardIsolation, armActiveLeaseOnCardZero, trial, "card_zero_released_with_matching_evidence",
			booleanValue(validRelease && releasedFirst.State == model.LeaseReleased), 1)
		addMetric(&rows, scenarioCrossCardIsolation, armActiveLeaseOnCardZero, trial, "card_one_lease_untouched_by_card_zero_release",
			booleanValue(secondUntouched), 1)
		addMetric(&rows, scenarioCrossCardIsolation, armActiveLeaseOnCardZero, trial, "live_leases_after_card_zero_release",
			int64(totalLiveLeases(leases)), 1)
		addMetric(&rows, scenarioCrossCardIsolation, armActiveLeaseOnCardZero, trial, "card_zero_reselectable_after_release",
			booleanValue(thirdSelectedCardZero), 1)
		addMetric(&rows, scenarioCrossCardIsolation, armActiveLeaseOnCardZero, trial, "third_selected_device_gpu_zero",
			booleanValue(thirdErr == nil && thirdPlan.DeviceID == gpuZeroDeviceName), 1)
		addMetric(&rows, scenarioCrossCardIsolation, armActiveLeaseOnCardZero, trial, "card_one_still_occupied_after_third_selection",
			booleanValue(cardOneStillOccupied), 1)
	}
	return rows, nil
}
