package main

import (
	"fmt"
	"net/http"
	"sync"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func runPodDeleteScenario() ([]metricRow, error) {
	rows := make([]metricRow, 0)
	for trial := 1; trial <= trialsPerScenario; trial++ {
		timerRows, err := runPodDeleteTrial(trial, true)
		if err != nil {
			return nil, fmt.Errorf("%s/%s trial %d: %w", scenarioPodDelete, armTimerOnly, trial, err)
		}
		rows = append(rows, timerRows...)
		evidenceRows, err := runPodDeleteTrial(trial, false)
		if err != nil {
			return nil, fmt.Errorf("%s/%s trial %d: %w", scenarioPodDelete, armEvidenceGated, trial, err)
		}
		rows = append(rows, evidenceRows...)
	}
	return rows, nil
}

func runPodDeleteTrial(trial int, timerOnly bool) ([]metricRow, error) {
	scenario := scenarioPodDelete
	arm := armEvidenceGated
	if timerOnly {
		arm = armTimerOnly
	}
	rows := make([]metricRow, 0)
	clock := newFakeClock(logicalStartMillis)
	source := newDeterministicCardSource()
	var environment *admissionEnvironment
	var err error
	if timerOnly {
		environment, err = newTimerOnlyAdmissionEnvironment(clock, source)
	} else {
		environment, err = newActiveAdmissionEnvironment(clock, source)
	}
	if err != nil {
		return nil, err
	}
	defer environment.close()

	podID := fmt.Sprintf("pod-delete-%d-%d", experimentSeed, trial)
	podUID := fmt.Sprintf("uid-delete-%d-%d", experimentSeed, trial)
	prefix := fmt.Sprintf("delete-%d", trial)
	created, err := bindAndActivateLease(environment, podID, podUID, prefix)
	if err != nil {
		return nil, err
	}

	clock.Set(created.activationMillis + logicalTickMillis/2)
	heartbeatResponse, err := sendAdmissionRequest(environment.mux, http.MethodPost, "/heartbeat", admission.LeaseIDRequest{
		LeaseID:   created.leaseID,
		RequestID: prefix + "-heartbeat",
	}, ownerCallerToken)
	if err != nil {
		return nil, err
	}
	if heartbeatResponse.statusCode != http.StatusOK {
		return nil, fmt.Errorf("heartbeat returned %d: %s", heartbeatResponse.statusCode, string(heartbeatResponse.body))
	}

	podState := &syntheticPodState{clock: clock}
	deviceSource := &syntheticDeviceReleaseSource{clock: clock}
	observer := &syntheticObserver{podState: podState, deviceSource: deviceSource}
	deleteAt := created.activationMillis + logicalTickMillis
	clock.Set(deleteAt)
	podState.Delete()

	timerNow := deleteAt + idleAfterMillis + logicalTickMillis
	clock.Set(timerNow)
	expiredCount, err := runTimerReclaimTick(environment.store, timerNow, idleAfterMillis)
	if err != nil {
		return nil, err
	}
	leaseAfterTimer, found := environment.store.Manager().Get(created.leaseID)
	if !found {
		return nil, fmt.Errorf("lease %s missing after timer tick", created.leaseID)
	}
	timerReclaimed := expiredCount == 1 && leaseAfterTimer.State == model.LeaseExpired
	prematureRelease := isTerminalLeaseState(leaseAfterTimer.State) && !deviceSource.Released()

	reusePodID := fmt.Sprintf("pod-reuse-%d-%d", experimentSeed, trial)
	reuseResponse, err := sendAdmissionRequest(environment.mux, http.MethodPost, "/reserve", admission.AdmitRequest{
		Pod: protocol.Pod{
			ID:        reusePodID,
			Slices:    podSliceCount,
			MemoryMiB: podMemoryMiB,
		},
		CardID:    cardID,
		Node:      nodeID,
		RequestID: prefix + "-reuse-before-device-release",
	}, ownerCallerToken)
	if err != nil {
		return nil, err
	}
	reuseAdmitted := reuseResponse.statusCode == http.StatusOK
	reuseRejected := reuseResponse.statusCode == http.StatusConflict

	var expectedReclaimed int64
	if timerOnly {
		expectedReclaimed = 1
	}
	addMetric(&rows, scenario, arm, trial, "idle_timer_reclaimed_active", booleanValue(timerReclaimed), expectedReclaimed)
	addMetric(&rows, scenario, arm, trial, "premature_release_before_device_release", booleanValue(prematureRelease), expectedReclaimed)
	addMetric(&rows, scenario, arm, trial, "premature_reuse_admitted", booleanValue(reuseAdmitted), expectedReclaimed)
	addMetric(&rows, scenario, arm, trial, "reuse_rejected_while_device_unreleased", booleanValue(reuseRejected), 1-expectedReclaimed)
	if timerOnly {
		return rows, nil
	}

	partialEvidence := completeEvidence(created.leaseID, podUID, clock.Now())
	partialEvidence.DeviceReleased = false
	partialResponse, err := requestComplete(environment.mux, created.leaseID, prefix+"-complete-partial", &partialEvidence, observerCallerToken)
	if err != nil {
		return nil, err
	}
	partialRejected := responseHasErrorCode(partialResponse, http.StatusConflict, admission.ErrorCodeTerminalEvidenceRequired)
	addMetric(&rows, scenario, arm, trial, "partial_evidence_rejected", booleanValue(partialRejected), 1)

	leaseWhileHeld, found := environment.store.Manager().Get(created.leaseID)
	heldActive := found && leaseWhileHeld.State == model.LeaseActive
	addMetric(&rows, scenario, arm, trial, "active_lease_held_while_device_unreleased", booleanValue(heldActive), 1)

	clock.Set(deleteAt + idleAfterMillis + 2*logicalTickMillis)
	deviceSource.Release()
	fullEvidence, evidenceReady := observer.Evidence(created.leaseID, podUID)
	if !evidenceReady {
		return nil, fmt.Errorf("synthetic observer did not have complete evidence")
	}
	fullResponse, err := requestComplete(environment.mux, created.leaseID, prefix+"-complete-after-device-release", &fullEvidence, observerCallerToken)
	if err != nil {
		return nil, err
	}
	releasedAfterDevice := false
	if fullResponse.statusCode == http.StatusOK {
		completedLease, decodeErr := decodeLeaseResponse(fullResponse)
		if decodeErr != nil {
			return nil, decodeErr
		}
		releasedAfterDevice = completedLease.Lease.State == string(model.LeaseReleased)
	}
	addMetric(&rows, scenario, arm, trial, "release_after_device_observed", booleanValue(releasedAfterDevice), 1)

	reuseAfterReleaseResponse, err := sendAdmissionRequest(environment.mux, http.MethodPost, "/reserve", admission.AdmitRequest{
		Pod: protocol.Pod{
			ID:        fmt.Sprintf("pod-reuse-released-%d-%d", experimentSeed, trial),
			Slices:    podSliceCount,
			MemoryMiB: podMemoryMiB,
		},
		CardID:    cardID,
		Node:      nodeID,
		RequestID: prefix + "-reuse-after-evidence-release",
	}, ownerCallerToken)
	if err != nil {
		return nil, err
	}
	addMetric(&rows, scenario, arm, trial, "capacity_reusable_after_evidence_release", booleanValue(reuseAfterReleaseResponse.statusCode == http.StatusOK), 1)
	return rows, nil
}

type concurrentPodRequest struct {
	request admission.AdmitRequest
}

type concurrentPodResult struct {
	statusCode int
	err        error
}

func runConcurrentCapacityScenario(admit bool) ([]metricRow, error) {
	scenario := scenarioConcurrentReserve
	path := "/reserve"
	if admit {
		scenario = scenarioConcurrentAdmit
		path = "/admit"
	}
	rows := make([]metricRow, 0)
	for trial := 1; trial <= trialsPerScenario; trial++ {
		trialRows, err := runConcurrentCapacityTrial(scenario, path, admit, trial)
		if err != nil {
			return nil, fmt.Errorf("%s trial %d: %w", scenario, trial, err)
		}
		rows = append(rows, trialRows...)
	}
	return rows, nil
}

func runConcurrentCapacityTrial(scenario, path string, admit bool, trial int) ([]metricRow, error) {
	rows := make([]metricRow, 0)
	clock := newFakeClock(logicalStartMillis)
	source := newDeterministicCardSource()
	environment, err := newActiveAdmissionEnvironment(clock, source)
	if err != nil {
		return nil, err
	}
	defer environment.close()

	orderedRequests := make([]concurrentPodRequest, 0, concurrencyPodCount)
	for _, index := range deterministicPermutation(trial, concurrencyPodCount) {
		podUID := ""
		if admit {
			podUID = fmt.Sprintf("uid-race-%d-%d-%d", experimentSeed, trial, index)
		}
		orderedRequests = append(orderedRequests, concurrentPodRequest{
			request: admission.AdmitRequest{
				Pod: protocol.Pod{
					ID:        fmt.Sprintf("pod-race-%d-%d-%d", experimentSeed, trial, index),
					PodUID:    podUID,
					Slices:    podSliceCount,
					MemoryMiB: podMemoryMiB,
				},
				CardID:    cardID,
				Node:      nodeID,
				RequestID: fmt.Sprintf("race-%d-%d", trial, index),
			},
		})
	}

	start := make(chan struct{})
	results := make(chan concurrentPodResult, concurrencyPodCount)
	var waitGroup sync.WaitGroup
	for _, item := range orderedRequests {
		waitGroup.Add(1)
		go func(request admission.AdmitRequest) {
			defer waitGroup.Done()
			<-start
			response, requestErr := sendAdmissionRequest(environment.mux, http.MethodPost, path, request, ownerCallerToken)
			results <- concurrentPodResult{statusCode: response.statusCode, err: requestErr}
		}(item.request)
	}
	close(start)
	waitGroup.Wait()
	close(results)

	winnerCount := 0
	conflictCount := 0
	otherStatusCount := 0
	for result := range results {
		if result.err != nil {
			otherStatusCount++
			continue
		}
		switch result.statusCode {
		case http.StatusOK:
			winnerCount++
		case http.StatusConflict:
			conflictCount++
		default:
			otherStatusCount++
		}
	}

	snapshot, err := environment.store.Snapshot()
	if err != nil {
		return nil, err
	}
	liveCount, activeCount, pendingCount, committedMemoryMiB, committedSlices := summarizeLiveLeases(snapshot.Leases)
	expectedActive := int64(0)
	expectedPending := int64(0)
	if admit {
		expectedActive = 1
	} else {
		expectedPending = 1
	}
	uniqueCapacity := winnerCount == 1 &&
		conflictCount == concurrencyPodCount-1 &&
		otherStatusCount == 0 &&
		liveCount == 1 &&
		committedMemoryMiB == podMemoryMiB &&
		committedSlices == podSliceCount &&
		committedMemoryMiB <= cardMemoryMiB &&
		committedSlices <= cardSliceCount

	addMetric(&rows, scenario, armEvidenceGated, trial, "winner_count", int64(winnerCount), 1)
	addMetric(&rows, scenario, armEvidenceGated, trial, "conflict_count", int64(conflictCount), int64(concurrencyPodCount-1))
	addMetric(&rows, scenario, armEvidenceGated, trial, "other_status_count", int64(otherStatusCount), 0)
	addMetric(&rows, scenario, armEvidenceGated, trial, "live_lease_count", int64(liveCount), 1)
	addMetric(&rows, scenario, armEvidenceGated, trial, "active_lease_count", int64(activeCount), expectedActive)
	addMetric(&rows, scenario, armEvidenceGated, trial, "pending_lease_count", int64(pendingCount), expectedPending)
	addMetric(&rows, scenario, armEvidenceGated, trial, "committed_memory_mib", committedMemoryMiB, podMemoryMiB)
	addMetric(&rows, scenario, armEvidenceGated, trial, "committed_slices", int64(committedSlices), podSliceCount)
	addMetric(&rows, scenario, armEvidenceGated, trial, "unique_capacity", booleanValue(uniqueCapacity), 1)
	return rows, nil
}

func runEvidenceValidationScenario() ([]metricRow, error) {
	rows := make([]metricRow, 0)
	for trial := 1; trial <= trialsPerScenario; trial++ {
		trialRows, err := runEvidenceValidationTrial(trial)
		if err != nil {
			return nil, fmt.Errorf("%s trial %d: %w", scenarioEvidenceValidation, trial, err)
		}
		rows = append(rows, trialRows...)
	}
	return rows, nil
}

func runEvidenceValidationTrial(trial int) ([]metricRow, error) {
	scenario := scenarioEvidenceValidation
	arm := armEvidenceGated
	rows := make([]metricRow, 0)
	clock := newFakeClock(logicalStartMillis)
	source := newDeterministicCardSource()
	environment, err := newActiveAdmissionEnvironment(clock, source)
	if err != nil {
		return nil, err
	}
	defer environment.close()

	podID := fmt.Sprintf("pod-evidence-%d-%d", experimentSeed, trial)
	podUID := fmt.Sprintf("uid-evidence-%d-%d", experimentSeed, trial)
	prefix := fmt.Sprintf("evidence-%d", trial)
	created, err := bindAndActivateLease(environment, podID, podUID, prefix)
	if err != nil {
		return nil, err
	}
	revisionBeforeRejections := environment.store.Revision()
	baseEvidence := completeEvidence(created.leaseID, podUID, clock.Now())

	missingResponse, err := requestComplete(environment.mux, created.leaseID, prefix+"-missing", nil, observerCallerToken)
	if err != nil {
		return nil, err
	}
	addMetric(&rows, scenario, arm, trial, "missing_evidence_rejected",
		booleanValue(responseHasErrorCode(missingResponse, http.StatusConflict, admission.ErrorCodeTerminalEvidenceRequired)), 1)

	partialPodGone := baseEvidence
	partialPodGone.DeviceReleased = false
	partialPodGoneResponse, err := requestComplete(environment.mux, created.leaseID, prefix+"-partial-pod-gone", &partialPodGone, observerCallerToken)
	if err != nil {
		return nil, err
	}
	addMetric(&rows, scenario, arm, trial, "partial_pod_gone_evidence_rejected",
		booleanValue(responseHasErrorCode(partialPodGoneResponse, http.StatusConflict, admission.ErrorCodeTerminalEvidenceRequired)), 1)

	partialDeviceReleased := baseEvidence
	partialDeviceReleased.PodGone = false
	partialDeviceReleasedResponse, err := requestComplete(environment.mux, created.leaseID, prefix+"-partial-device-released", &partialDeviceReleased, observerCallerToken)
	if err != nil {
		return nil, err
	}
	addMetric(&rows, scenario, arm, trial, "partial_device_released_evidence_rejected",
		booleanValue(responseHasErrorCode(partialDeviceReleasedResponse, http.StatusConflict, admission.ErrorCodeTerminalEvidenceRequired)), 1)

	wrongPodUID := baseEvidence
	wrongPodUID.PodUID = "uid-wrong-pod"
	wrongPodUIDResponse, err := requestComplete(environment.mux, created.leaseID, prefix+"-wrong-pod-uid", &wrongPodUID, observerCallerToken)
	if err != nil {
		return nil, err
	}
	addMetric(&rows, scenario, arm, trial, "wrong_pod_uid_evidence_rejected",
		booleanValue(responseHasErrorCode(wrongPodUIDResponse, http.StatusBadRequest, admission.ErrorCodeInvalidTerminalEvidence)), 1)

	wrongLeaseID := baseEvidence
	wrongLeaseID.LeaseID = "lease-wrong-id"
	wrongLeaseIDResponse, err := requestComplete(environment.mux, created.leaseID, prefix+"-wrong-lease-id", &wrongLeaseID, observerCallerToken)
	if err != nil {
		return nil, err
	}
	addMetric(&rows, scenario, arm, trial, "wrong_lease_id_evidence_rejected",
		booleanValue(responseHasErrorCode(wrongLeaseIDResponse, http.StatusBadRequest, admission.ErrorCodeInvalidTerminalEvidence)), 1)

	wrongCardID := baseEvidence
	wrongCardID.CardID = "card-wrong"
	wrongCardIDResponse, err := requestComplete(environment.mux, created.leaseID, prefix+"-wrong-card-id", &wrongCardID, observerCallerToken)
	if err != nil {
		return nil, err
	}
	addMetric(&rows, scenario, arm, trial, "wrong_card_id_evidence_rejected",
		booleanValue(responseHasErrorCode(wrongCardIDResponse, http.StatusBadRequest, admission.ErrorCodeInvalidTerminalEvidence)), 1)

	wrongNode := baseEvidence
	wrongNode.Node = "node-wrong"
	wrongNodeResponse, err := requestComplete(environment.mux, created.leaseID, prefix+"-wrong-node", &wrongNode, observerCallerToken)
	if err != nil {
		return nil, err
	}
	addMetric(&rows, scenario, arm, trial, "wrong_node_evidence_rejected",
		booleanValue(responseHasErrorCode(wrongNodeResponse, http.StatusBadRequest, admission.ErrorCodeInvalidTerminalEvidence)), 1)

	futureObservation := baseEvidence
	futureObservation.ObservedAtMillis = clock.Now() + 1
	futureObservation.PodGoneAtMillis = futureObservation.ObservedAtMillis
	futureObservation.DeviceReleasedAtMillis = futureObservation.ObservedAtMillis
	futureObservationResponse, err := requestComplete(environment.mux, created.leaseID, prefix+"-future-observation", &futureObservation, observerCallerToken)
	if err != nil {
		return nil, err
	}
	addMetric(&rows, scenario, arm, trial, "future_observation_evidence_rejected",
		booleanValue(responseHasErrorCode(futureObservationResponse, http.StatusBadRequest, admission.ErrorCodeInvalidTerminalEvidence)), 1)

	preActivationObservation := baseEvidence
	preActivationObservation.ObservedAtMillis = created.activationMillis - 1
	preActivationObservation.PodGoneAtMillis = preActivationObservation.ObservedAtMillis
	preActivationObservation.DeviceReleasedAtMillis = preActivationObservation.ObservedAtMillis
	if preActivationObservation.ObservedAtMillis < 0 || preActivationObservation.PodGoneAtMillis < 0 {
		return nil, fmt.Errorf("activation time %d is too small for pre-activation evidence", created.activationMillis)
	}
	preActivationResponse, err := requestComplete(environment.mux, created.leaseID, prefix+"-pre-activation", &preActivationObservation, observerCallerToken)
	if err != nil {
		return nil, err
	}
	addMetric(&rows, scenario, arm, trial, "pre_activation_observation_rejected",
		booleanValue(responseHasErrorCode(preActivationResponse, http.StatusBadRequest, admission.ErrorCodeInvalidTerminalEvidence)), 1)

	ownerEvidenceResponse, err := requestComplete(environment.mux, created.leaseID, prefix+"-owner-evidence", &baseEvidence, ownerCallerToken)
	if err != nil {
		return nil, err
	}
	addMetric(&rows, scenario, arm, trial, "owner_evidence_rejected",
		booleanValue(responseHasErrorCode(ownerEvidenceResponse, http.StatusForbidden, "")), 1)

	unauthenticatedResponse, err := requestComplete(environment.mux, created.leaseID, prefix+"-unauthenticated-evidence", &baseEvidence, "")
	if err != nil {
		return nil, err
	}
	addMetric(&rows, scenario, arm, trial, "unauthenticated_evidence_rejected",
		booleanValue(responseHasErrorCode(unauthenticatedResponse, http.StatusUnauthorized, "")), 1)

	observerCreateResponse, err := sendAdmissionRequest(environment.mux, http.MethodPost, "/reserve", admission.AdmitRequest{
		Pod: protocol.Pod{
			ID:        fmt.Sprintf("pod-observer-create-%d-%d", experimentSeed, trial),
			Slices:    podSliceCount,
			MemoryMiB: podMemoryMiB,
		},
		CardID:    cardID,
		Node:      nodeID,
		RequestID: prefix + "-observer-create",
	}, observerCallerToken)
	if err != nil {
		return nil, err
	}
	addMetric(&rows, scenario, arm, trial, "observer_create_route_rejected",
		booleanValue(responseHasErrorCode(observerCreateResponse, http.StatusForbidden, "")), 1)

	leaseAfterRejections, found := environment.store.Manager().Get(created.leaseID)
	_, storedAfterRejections := environment.store.TerminalEvidenceFor(created.leaseID)
	activeAfterRejections := found && leaseAfterRejections.State == model.LeaseActive && leaseAfterRejections.EndMillis == 0 && !storedAfterRejections
	addMetric(&rows, scenario, arm, trial, "lease_active_after_rejected_evidence", booleanValue(activeAfterRejections), 1)
	addMetric(&rows, scenario, arm, trial, "revision_unchanged_after_rejected_evidence",
		booleanValue(environment.store.Revision() == revisionBeforeRejections), 1)

	validRequestID := prefix + "-complete-valid"
	validResponse, err := requestComplete(environment.mux, created.leaseID, validRequestID, &baseEvidence, observerCallerToken)
	if err != nil {
		return nil, err
	}
	accepted := false
	if validResponse.statusCode == http.StatusOK {
		completed, decodeErr := decodeLeaseResponse(validResponse)
		if decodeErr != nil {
			return nil, decodeErr
		}
		accepted = completed.Lease.State == string(model.LeaseReleased)
	}
	addMetric(&rows, scenario, arm, trial, "observer_complete_accepted", booleanValue(accepted), 1)

	storedEvidence, storedFound := environment.store.TerminalEvidenceFor(created.leaseID)
	observedByRecorded := storedFound &&
		storedEvidence.ObservedBy == observerCallerName &&
		storedEvidence.PodGone &&
		storedEvidence.DeviceReleased &&
		storedEvidence.PodUID == podUID
	addMetric(&rows, scenario, arm, trial, "observer_recorded_as_observed_by", booleanValue(observedByRecorded), 1)
	revisionAfterComplete := environment.store.Revision()

	replayResponse, err := requestComplete(environment.mux, created.leaseID, validRequestID, &baseEvidence, observerCallerToken)
	if err != nil {
		return nil, err
	}
	replayAccepted := false
	if replayResponse.statusCode == http.StatusOK {
		replayed, decodeErr := decodeLeaseResponse(replayResponse)
		if decodeErr != nil {
			return nil, decodeErr
		}
		replayAccepted = replayed.Replayed && replayed.Lease.State == string(model.LeaseReleased)
	}
	addMetric(&rows, scenario, arm, trial, "replay_same_request_id_accepted", booleanValue(replayAccepted), 1)
	addMetric(&rows, scenario, arm, trial, "replay_revision_unchanged",
		booleanValue(environment.store.Revision() == revisionAfterComplete), 1)

	duplicateResponse, err := requestComplete(environment.mux, created.leaseID, validRequestID+"-duplicate", &baseEvidence, observerCallerToken)
	if err != nil {
		return nil, err
	}
	addMetric(&rows, scenario, arm, trial, "duplicate_new_request_id_rejected",
		booleanValue(duplicateResponse.statusCode == http.StatusConflict), 1)
	addMetric(&rows, scenario, arm, trial, "duplicate_revision_unchanged",
		booleanValue(environment.store.Revision() == revisionAfterComplete), 1)

	firstReserveResponse, err := sendAdmissionRequest(environment.mux, http.MethodPost, "/reserve", admission.AdmitRequest{
		Pod: protocol.Pod{
			ID:        fmt.Sprintf("pod-post-release-%d-%d", experimentSeed, trial),
			Slices:    podSliceCount,
			MemoryMiB: podMemoryMiB,
		},
		CardID:    cardID,
		Node:      nodeID,
		RequestID: prefix + "-post-release-first",
	}, ownerCallerToken)
	if err != nil {
		return nil, err
	}
	firstReserveAccepted := firstReserveResponse.statusCode == http.StatusOK
	snapshotAfterFirst, err := environment.store.Snapshot()
	if err != nil {
		return nil, err
	}
	liveAfterFirst, _, _, committedAfterFirst, _ := summarizeLiveLeases(snapshotAfterFirst.Leases)

	secondReserveResponse, err := sendAdmissionRequest(environment.mux, http.MethodPost, "/reserve", admission.AdmitRequest{
		Pod: protocol.Pod{
			ID:        fmt.Sprintf("pod-post-release-second-%d-%d", experimentSeed, trial),
			Slices:    podSliceCount,
			MemoryMiB: podMemoryMiB,
		},
		CardID:    cardID,
		Node:      nodeID,
		RequestID: prefix + "-post-release-second",
	}, ownerCallerToken)
	if err != nil {
		return nil, err
	}
	secondReserveRejected := secondReserveResponse.statusCode == http.StatusConflict
	addMetric(&rows, scenario, arm, trial, "post_release_first_reserve_accepted", booleanValue(firstReserveAccepted), 1)
	addMetric(&rows, scenario, arm, trial, "post_release_second_reserve_rejected", booleanValue(secondReserveRejected), 1)
	addMetric(&rows, scenario, arm, trial, "post_release_live_lease_count", int64(liveAfterFirst), 1)
	addMetric(&rows, scenario, arm, trial, "post_release_committed_memory_mib", committedAfterFirst, podMemoryMiB)
	addMetric(&rows, scenario, arm, trial, "capacity_returned_once",
		booleanValue(firstReserveAccepted && secondReserveRejected && liveAfterFirst == 1 && committedAfterFirst == podMemoryMiB), 1)
	return rows, nil
}

func runTelemetryFreshnessScenario() ([]metricRow, error) {
	rows := make([]metricRow, 0)
	for trial := 1; trial <= trialsPerScenario; trial++ {
		trialRows, err := runTelemetryFreshnessTrial(trial)
		if err != nil {
			return nil, fmt.Errorf("%s trial %d: %w", scenarioTelemetryFreshness, trial, err)
		}
		rows = append(rows, trialRows...)
	}
	return rows, nil
}

func runTelemetryFreshnessTrial(trial int) ([]metricRow, error) {
	scenario := scenarioTelemetryFreshness
	arm := armEvidenceGated
	rows := make([]metricRow, 0)
	clock := newFakeClock(logicalStartMillis)
	source := newDeterministicCardSource()
	environment, err := newActiveAdmissionEnvironment(clock, source)
	if err != nil {
		return nil, err
	}
	defer environment.close()

	revisionStart := environment.store.Revision()
	staleOffset := -(telemetryMaxAgeMillis + 1)
	source.SetMeasuredOffset(staleOffset)
	staleResponse, err := sendAdmissionRequest(environment.mux, http.MethodPost, "/reserve", admission.AdmitRequest{
		Pod: protocol.Pod{
			ID:        fmt.Sprintf("pod-stale-%d-%d", experimentSeed, trial),
			Slices:    podSliceCount,
			MemoryMiB: podMemoryMiB,
		},
		CardID:    cardID,
		Node:      nodeID,
		RequestID: fmt.Sprintf("telemetry-%d-stale-reserve", trial),
	}, ownerCallerToken)
	if err != nil {
		return nil, err
	}
	staleRejected := staleResponse.statusCode == http.StatusConflict && responseContains(staleResponse, "stale_telemetry")
	addMetric(&rows, scenario, arm, trial, "stale_reserve_rejected", booleanValue(staleRejected), 1)

	source.SetMeasuredOffset(1)
	futureResponse, err := sendAdmissionRequest(environment.mux, http.MethodPost, "/reserve", admission.AdmitRequest{
		Pod: protocol.Pod{
			ID:        fmt.Sprintf("pod-future-%d-%d", experimentSeed, trial),
			Slices:    podSliceCount,
			MemoryMiB: podMemoryMiB,
		},
		CardID:    cardID,
		Node:      nodeID,
		RequestID: fmt.Sprintf("telemetry-%d-future-reserve", trial),
	}, ownerCallerToken)
	if err != nil {
		return nil, err
	}
	futureRejected := futureResponse.statusCode == http.StatusConflict && responseContains(futureResponse, "stale_telemetry")
	addMetric(&rows, scenario, arm, trial, "future_reserve_rejected", booleanValue(futureRejected), 1)

	noLeaseCreated := len(environment.store.Manager().List()) == 0 && environment.store.Revision() == revisionStart
	addMetric(&rows, scenario, arm, trial, "rejected_reserves_created_no_lease", booleanValue(noLeaseCreated), 1)

	source.SetMeasuredOffset(0)
	prefix := fmt.Sprintf("telemetry-%d", trial)
	pending, err := reservePendingLease(environment, fmt.Sprintf("pod-telemetry-pending-%d-%d", experimentSeed, trial), prefix)
	if err != nil {
		return nil, err
	}
	pendingUID := fmt.Sprintf("uid-telemetry-pending-%d-%d", experimentSeed, trial)
	if err := bindPendingLease(environment, pending.leaseID, pendingUID, prefix); err != nil {
		return nil, err
	}
	revisionBeforeActivation := environment.store.Revision()

	source.SetMeasuredOffset(staleOffset)
	staleActivationResponse, err := sendAdmissionRequest(environment.mux, http.MethodPost, "/activate", admission.LeaseIDRequest{
		LeaseID:   pending.leaseID,
		RequestID: prefix + "-activate-stale",
	}, ownerCallerToken)
	if err != nil {
		return nil, err
	}
	addMetric(&rows, scenario, arm, trial, "stale_activation_rejected",
		booleanValue(responseHasErrorCode(staleActivationResponse, http.StatusConflict, admission.ErrorCodeActivationRejected)), 1)
	pendingAfterStale, found := environment.store.Manager().Get(pending.leaseID)
	addMetric(&rows, scenario, arm, trial, "pending_lease_unchanged_after_stale_activation",
		booleanValue(found && pendingAfterStale.State == model.LeasePending && pendingAfterStale.ActivationMillis == 0), 1)
	addMetric(&rows, scenario, arm, trial, "revision_unchanged_after_stale_activation",
		booleanValue(environment.store.Revision() == revisionBeforeActivation), 1)

	source.SetMeasuredOffset(1)
	futureActivationResponse, err := sendAdmissionRequest(environment.mux, http.MethodPost, "/activate", admission.LeaseIDRequest{
		LeaseID:   pending.leaseID,
		RequestID: prefix + "-activate-future",
	}, ownerCallerToken)
	if err != nil {
		return nil, err
	}
	addMetric(&rows, scenario, arm, trial, "future_activation_rejected",
		booleanValue(responseHasErrorCode(futureActivationResponse, http.StatusConflict, admission.ErrorCodeActivationRejected)), 1)
	pendingAfterFuture, found := environment.store.Manager().Get(pending.leaseID)
	addMetric(&rows, scenario, arm, trial, "pending_lease_unchanged_after_future_activation",
		booleanValue(found && pendingAfterFuture.State == model.LeasePending && pendingAfterFuture.ActivationMillis == 0), 1)
	addMetric(&rows, scenario, arm, trial, "revision_unchanged_after_future_activation",
		booleanValue(environment.store.Revision() == revisionBeforeActivation), 1)

	source.SetMeasuredOffset(0)
	freshActivationResponse, err := sendAdmissionRequest(environment.mux, http.MethodPost, "/activate", admission.LeaseIDRequest{
		LeaseID:   pending.leaseID,
		RequestID: prefix + "-activate-fresh",
	}, ownerCallerToken)
	if err != nil {
		return nil, err
	}
	freshAccepted := false
	if freshActivationResponse.statusCode == http.StatusOK {
		activated, decodeErr := decodeLeaseResponse(freshActivationResponse)
		if decodeErr != nil {
			return nil, decodeErr
		}
		freshAccepted = activated.Lease.State == string(model.LeaseActive)
	}
	addMetric(&rows, scenario, arm, trial, "fresh_activation_accepted", booleanValue(freshAccepted), 1)
	return rows, nil
}

func runJournalRestartScenario() ([]metricRow, error) {
	rows := make([]metricRow, 0)
	for trial := 1; trial <= trialsPerScenario; trial++ {
		trialRows, err := runJournalRestartTrial(trial)
		if err != nil {
			return nil, fmt.Errorf("%s trial %d: %w", scenarioJournalRestart, trial, err)
		}
		rows = append(rows, trialRows...)
	}
	return rows, nil
}

func runJournalRestartTrial(trial int) ([]metricRow, error) {
	scenario := scenarioJournalRestart
	arm := armEvidenceGated
	rows := make([]metricRow, 0)
	clock := newFakeClock(logicalStartMillis)
	source := newDeterministicCardSource()
	environment, err := newActiveAdmissionEnvironment(clock, source)
	if err != nil {
		return nil, err
	}
	defer environment.close()

	podID := fmt.Sprintf("pod-restart-%d-%d", experimentSeed, trial)
	podUID := fmt.Sprintf("uid-restart-%d-%d", experimentSeed, trial)
	prefix := fmt.Sprintf("restart-%d", trial)
	created, err := bindAndActivateLease(environment, podID, podUID, prefix)
	if err != nil {
		return nil, err
	}
	journalPath := environment.journalPath

	reopenedStore, err := lease.OpenStore(journalPath)
	if err != nil {
		return nil, fmt.Errorf("reopen journal: %w", err)
	}
	policyRecovered := reopenedStore.ActivePolicy() && reopenedStore.RequireTerminalEvidence()
	addMetric(&rows, scenario, arm, trial, "journal_policy_recovered", booleanValue(policyRecovered), 1)

	reopenedHandler, err := newActiveAdmissionHandler(reopenedStore, clock, source)
	if err != nil {
		return nil, err
	}
	reopenedMux := reopenedHandler.Mux()
	status, err := fetchStatus(reopenedMux, ownerCallerToken)
	if err != nil {
		return nil, err
	}
	recoveredActive := false
	for _, leaseView := range status.Leases {
		if leaseView.ID == created.leaseID &&
			leaseView.State == string(model.LeaseActive) &&
			leaseView.PodUID == podUID {
			recoveredActive = true
		}
	}
	recoveredActive = recoveredActive && status.Live == 1 && len(status.Leases) == 1
	addMetric(&rows, scenario, arm, trial, "active_lease_recovered_after_restart", booleanValue(recoveredActive), 1)
	addMetric(&rows, scenario, arm, trial, "live_lease_count_after_restart", int64(status.Live), 1)

	occupiedResponse, err := sendAdmissionRequest(reopenedMux, http.MethodPost, "/reserve", admission.AdmitRequest{
		Pod: protocol.Pod{
			ID:        fmt.Sprintf("pod-restart-blocked-%d-%d", experimentSeed, trial),
			Slices:    podSliceCount,
			MemoryMiB: podMemoryMiB,
		},
		CardID:    cardID,
		Node:      nodeID,
		RequestID: prefix + "-reserve-while-restarted-active",
	}, ownerCallerToken)
	if err != nil {
		return nil, err
	}
	addMetric(&rows, scenario, arm, trial, "capacity_still_occupied_after_restart",
		booleanValue(occupiedResponse.statusCode == http.StatusConflict), 1)

	clock.Set(created.activationMillis + idleAfterMillis + logicalTickMillis)
	expiredCount, err := runTimerReclaimTick(reopenedStore, clock.Now(), idleAfterMillis)
	if err != nil {
		return nil, err
	}
	leaseAfterTick, found := reopenedStore.Manager().Get(created.leaseID)
	addMetric(&rows, scenario, arm, trial, "restart_timer_reclaim_count", int64(expiredCount), 0)
	addMetric(&rows, scenario, arm, trial, "active_not_timer_reclaimed_after_restart",
		booleanValue(found && leaseAfterTick.State == model.LeaseActive && expiredCount == 0), 1)

	missingResponse, err := requestComplete(reopenedMux, created.leaseID, prefix+"-complete-missing", nil, observerCallerToken)
	if err != nil {
		return nil, err
	}
	addMetric(&rows, scenario, arm, trial, "restart_release_requires_evidence",
		booleanValue(responseHasErrorCode(missingResponse, http.StatusConflict, admission.ErrorCodeTerminalEvidenceRequired)), 1)

	evidence := completeEvidence(created.leaseID, podUID, clock.Now())
	completeResponse, err := requestComplete(reopenedMux, created.leaseID, prefix+"-complete-after-restart", &evidence, observerCallerToken)
	if err != nil {
		return nil, err
	}
	releaseAccepted := false
	if completeResponse.statusCode == http.StatusOK {
		completed, decodeErr := decodeLeaseResponse(completeResponse)
		if decodeErr != nil {
			return nil, decodeErr
		}
		releaseAccepted = completed.Lease.State == string(model.LeaseReleased)
	}
	addMetric(&rows, scenario, arm, trial, "observer_release_accepted_after_restart", booleanValue(releaseAccepted), 1)

	firstReserveResponse, err := sendAdmissionRequest(reopenedMux, http.MethodPost, "/reserve", admission.AdmitRequest{
		Pod: protocol.Pod{
			ID:        fmt.Sprintf("pod-restart-reuse-%d-%d", experimentSeed, trial),
			Slices:    podSliceCount,
			MemoryMiB: podMemoryMiB,
		},
		CardID:    cardID,
		Node:      nodeID,
		RequestID: prefix + "-reserve-after-restart-release",
	}, ownerCallerToken)
	if err != nil {
		return nil, err
	}
	firstAccepted := firstReserveResponse.statusCode == http.StatusOK
	snapshotAfterFirst, err := reopenedStore.Snapshot()
	if err != nil {
		return nil, err
	}
	liveAfterFirst, _, _, _, _ := summarizeLiveLeases(snapshotAfterFirst.Leases)
	secondReserveResponse, err := sendAdmissionRequest(reopenedMux, http.MethodPost, "/reserve", admission.AdmitRequest{
		Pod: protocol.Pod{
			ID:        fmt.Sprintf("pod-restart-reuse-second-%d-%d", experimentSeed, trial),
			Slices:    podSliceCount,
			MemoryMiB: podMemoryMiB,
		},
		CardID:    cardID,
		Node:      nodeID,
		RequestID: prefix + "-reserve-after-restart-release-second",
	}, ownerCallerToken)
	if err != nil {
		return nil, err
	}
	secondRejected := secondReserveResponse.statusCode == http.StatusConflict
	addMetric(&rows, scenario, arm, trial, "capacity_returned_after_restart_evidence", booleanValue(firstAccepted), 1)
	addMetric(&rows, scenario, arm, trial, "restart_capacity_returned_once",
		booleanValue(firstAccepted && secondRejected && liveAfterFirst == 1), 1)

	finalStore, err := lease.OpenStore(journalPath)
	if err != nil {
		return nil, fmt.Errorf("reopen journal after release: %w", err)
	}
	finalLease, found := finalStore.Manager().Get(created.leaseID)
	storedEvidence, evidenceFound := finalStore.TerminalEvidenceFor(created.leaseID)
	persisted := found &&
		finalLease.State == model.LeaseReleased &&
		evidenceFound &&
		storedEvidence.ObservedBy == observerCallerName &&
		storedEvidence.PodUID == podUID
	addMetric(&rows, scenario, arm, trial, "released_state_persisted_after_restart", booleanValue(persisted), 1)
	return rows, nil
}

func responseHasErrorCode(response admissionHTTPResponse, statusCode int, errorCode string) bool {
	if response.statusCode != statusCode {
		return false
	}
	if errorCode == "" {
		return true
	}
	decoded, err := decodeErrorResponse(response)
	if err != nil {
		return false
	}
	return decoded.Code == errorCode
}

func summarizeLiveLeases(leases []model.Lease) (liveCount, activeCount, pendingCount int, committedMemoryMiB int64, committedSlices int) {
	for _, item := range leases {
		if item.State != model.LeaseActive && item.State != model.LeasePending {
			continue
		}
		liveCount++
		if item.State == model.LeaseActive {
			activeCount++
		} else {
			pendingCount++
		}
		committedMemoryMiB += item.MemoryMiB
		committedSlices += item.Slices
	}
	return liveCount, activeCount, pendingCount, committedMemoryMiB, committedSlices
}
