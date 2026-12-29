package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/extender"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/leaseagent"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

const (
	overlayOwnMemoryMiB   int64 = 896
	overlayOtherMemoryMiB int64 = 896
	overlayLargeMemoryMiB int64 = 1_536
)

type togglableAdmissionProxy struct {
	mutex       sync.RWMutex
	handler     http.Handler
	unavailable bool
	invalid     bool
	server      *httptest.Server
}

func newTogglableAdmissionProxy() *togglableAdmissionProxy {
	proxy := &togglableAdmissionProxy{}
	proxy.server = httptest.NewServer(proxy)
	return proxy
}

func (proxy *togglableAdmissionProxy) Close() {
	if proxy != nil && proxy.server != nil {
		proxy.server.Close()
	}
}

func (proxy *togglableAdmissionProxy) SetTarget(handler http.Handler) {
	proxy.mutex.Lock()
	defer proxy.mutex.Unlock()
	proxy.handler = handler
	proxy.unavailable = false
	proxy.invalid = false
}

func (proxy *togglableAdmissionProxy) SetUnavailable(unavailable bool) {
	proxy.mutex.Lock()
	defer proxy.mutex.Unlock()
	proxy.unavailable = unavailable
	if unavailable {
		proxy.invalid = false
	}
}

func (proxy *togglableAdmissionProxy) SetInvalid(invalid bool) {
	proxy.mutex.Lock()
	defer proxy.mutex.Unlock()
	proxy.invalid = invalid
	if invalid {
		proxy.unavailable = false
	}
}

func (proxy *togglableAdmissionProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	proxy.mutex.RLock()
	handler := proxy.handler
	unavailable := proxy.unavailable
	invalid := proxy.invalid
	proxy.mutex.RUnlock()
	if unavailable {
		http.Error(w, "admission unavailable", http.StatusServiceUnavailable)
		return
	}
	if invalid {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"leases":null}`))
		return
	}
	if handler == nil {
		http.Error(w, "admission unavailable", http.StatusServiceUnavailable)
		return
	}
	handler.ServeHTTP(w, r)
}

func writeSingleCardSnapshot(nowMillis int64) (string, string, error) {
	directory, err := os.MkdirTemp("", "active-loop-extender-")
	if err != nil {
		return "", "", fmt.Errorf("create extender snapshot directory: %w", err)
	}
	path := filepath.Join(directory, "snapshot.json")
	snapshot := map[string]any{
		"sampled_at_millis": nowMillis,
		"cards": []map[string]any{{
			"id":                         cardID,
			"node":                       nodeID,
			"form":                       "timeslice",
			"slice_count":                cardSliceCount,
			"used_slices":                0,
			"measured_used_slices":       0,
			"measured_slice_known":       true,
			"memory_mib":                 cardMemoryMiB,
			"free_mib":                   cardMeasuredFreeMiB,
			"used_mib":                   cardMeasuredUsedMiB,
			"declared_free_mib":          cardMemoryMiB,
			"declared_sampled_at_millis": nowMillis,
			"sampled_at_millis":          nowMillis,
		}},
	}
	data, err := json.Marshal(snapshot)
	if err != nil {
		_ = os.RemoveAll(directory)
		return "", "", fmt.Errorf("encode extender snapshot: %w", err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		_ = os.RemoveAll(directory)
		return "", "", fmt.Errorf("write extender snapshot: %w", err)
	}
	return directory, path, nil
}

func tryStartExtender(snapshotPath, admissionURL, admissionToken string, now func() int64) (string, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", fmt.Errorf("reserve extender port: %w", err)
	}
	address := listener.Addr().String()
	if err := listener.Close(); err != nil {
		return "", fmt.Errorf("release extender port: %w", err)
	}
	errorChannel := make(chan error, 1)
	go func() {
		errorChannel <- extender.RunActive(extender.Options{
			Addr:                address,
			MarginMiB:           0,
			MaxAge:              time.Duration(telemetryMaxAgeMillis) * time.Millisecond,
			TelemetrySnapshot:   snapshotPath,
			LeaseAdmissionURL:   admissionURL,
			LeaseAdmissionToken: admissionToken,
			RequireLease:        true,
			Now:                 now,
		})
	}()
	client := &http.Client{Timeout: 250 * time.Millisecond}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case err := <-errorChannel:
			if err == nil {
				err = errors.New("extender stopped before becoming ready")
			}
			return "", err
		default:
		}
		response, err := client.Get("http://" + address + "/healthz")
		if err == nil {
			_ = response.Body.Close()
			if response.StatusCode == http.StatusOK {
				return "http://" + address, nil
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	return "", fmt.Errorf("extender did not become ready at %s", address)
}

func startExtender(snapshotPath, admissionURL, admissionToken string, now func() int64) (string, error) {
	var lastError error
	for attempt := 0; attempt < 5; attempt++ {
		baseURL, err := tryStartExtender(snapshotPath, admissionURL, admissionToken, now)
		if err == nil {
			return baseURL, nil
		}
		lastError = err
	}
	if lastError == nil {
		lastError = errors.New("extender start failed")
	}
	return "", lastError
}

func postJSON(client *http.Client, target string, payload any, out any) (int, error) {
	data, err := json.Marshal(payload)
	if err != nil {
		return 0, fmt.Errorf("encode request for %s: %w", target, err)
	}
	request, err := http.NewRequestWithContext(context.Background(), http.MethodPost, target, bytes.NewReader(data))
	if err != nil {
		return 0, fmt.Errorf("build request for %s: %w", target, err)
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return 0, fmt.Errorf("post %s: %w", target, err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return response.StatusCode, fmt.Errorf("read response from %s: %w", target, err)
	}
	if out != nil && response.StatusCode == http.StatusOK {
		if err := json.Unmarshal(body, out); err != nil {
			return response.StatusCode, fmt.Errorf("decode response from %s: %w", target, err)
		}
	}
	return response.StatusCode, nil
}

func gpuExtenderPod(name, uid string, slices int, memoryMiB int64) map[string]any {
	return map[string]any{
		"metadata": map[string]any{
			"name":      name,
			"namespace": "default",
			"uid":       uid,
		},
		"spec": map[string]any{
			"containers": []map[string]any{{
				"resources": map[string]any{
					"requests": map[string]any{
						"nvidia.com/gpu":    slices,
						"nvidia.com/gpumem": memoryMiB,
					},
				},
			}},
		},
	}
}

func cpuExtenderPod(name string) map[string]any {
	return map[string]any{
		"metadata": map[string]any{
			"name":      name,
			"namespace": "default",
		},
		"spec": map[string]any{
			"containers": []map[string]any{{}},
		},
	}
}

func filterPayload(pod map[string]any) map[string]any {
	return map[string]any{
		"Pod":       pod,
		"NodeNames": []string{nodeID},
	}
}

func runAdmissionOutageScenario() ([]metricRow, error) {
	rows := make([]metricRow, 0)
	for trial := 1; trial <= trialsPerScenario; trial++ {
		trialRows, err := runAdmissionOutageTrial(trial)
		if err != nil {
			return nil, fmt.Errorf("%s trial %d: %w", scenarioAdmissionOutage, trial, err)
		}
		rows = append(rows, trialRows...)
	}
	return rows, nil
}

func runAdmissionOutageTrial(trial int) ([]metricRow, error) {
	scenario := scenarioAdmissionOutage
	arm := armEvidenceGated
	rows := make([]metricRow, 0)
	clock := newFakeClock(logicalStartMillis)
	source := newDeterministicCardSource()
	environment, err := newActiveAdmissionEnvironment(clock, source)
	if err != nil {
		return nil, err
	}
	defer environment.close()

	podID := fmt.Sprintf("pod-outage-%d-%d", experimentSeed, trial)
	podUID := fmt.Sprintf("uid-outage-%d-%d", experimentSeed, trial)
	prefix := fmt.Sprintf("outage-%d", trial)
	reserveRequest := admission.AdmitRequest{
		Pod: protocol.Pod{
			ID:        podID,
			Slices:    podSliceCount,
			MemoryMiB: podMemoryMiB,
		},
		CardID:    cardID,
		Node:      nodeID,
		RequestID: prefix + "-reserve",
	}

	source.SetUnavailable(true)
	revisionStart := environment.store.Revision()
	reserveResponse, err := sendAdmissionRequest(environment.mux, http.MethodPost, "/reserve", reserveRequest, ownerCallerToken)
	if err != nil {
		return nil, err
	}
	reserveRejected := reserveResponse.statusCode == http.StatusServiceUnavailable
	noLeaseCreated := len(environment.store.Manager().List()) == 0 && environment.store.Revision() == revisionStart
	addMetric(&rows, scenario, arm, trial, "reserve_during_card_outage_rejected", booleanValue(reserveRejected), 1)
	addMetric(&rows, scenario, arm, trial, "rejected_reserve_created_no_lease", booleanValue(noLeaseCreated), 1)

	source.SetUnavailable(false)
	pending, err := reservePendingLease(environment, podID, prefix)
	if err != nil {
		return nil, err
	}
	if err := bindPendingLease(environment, pending.leaseID, podUID, prefix); err != nil {
		return nil, err
	}
	revisionBeforeActivation := environment.store.Revision()

	source.SetUnavailable(true)
	activateResponse, err := sendAdmissionRequest(environment.mux, http.MethodPost, "/activate", admission.LeaseIDRequest{
		LeaseID:   pending.leaseID,
		RequestID: prefix + "-activate",
	}, ownerCallerToken)
	if err != nil {
		return nil, err
	}
	activationRejected := responseHasErrorCode(activateResponse, http.StatusServiceUnavailable, admission.ErrorCodeActivationCardSource)
	pendingAfterOutage, found := environment.store.Manager().Get(pending.leaseID)
	pendingUnchanged := found && pendingAfterOutage.State == model.LeasePending && pendingAfterOutage.ActivationMillis == 0
	addMetric(&rows, scenario, arm, trial, "activation_during_card_outage_rejected", booleanValue(activationRejected), 1)
	addMetric(&rows, scenario, arm, trial, "pending_unchanged_during_card_outage", booleanValue(pendingUnchanged), 1)
	addMetric(&rows, scenario, arm, trial, "revision_unchanged_during_card_outage",
		booleanValue(environment.store.Revision() == revisionBeforeActivation), 1)

	replayResponse, err := sendAdmissionRequest(environment.mux, http.MethodPost, "/reserve", reserveRequest, ownerCallerToken)
	if err != nil {
		return nil, err
	}
	replayed := false
	if replayResponse.statusCode == http.StatusOK {
		decoded, decodeErr := decodeLeaseResponse(replayResponse)
		if decodeErr != nil {
			return nil, decodeErr
		}
		replayed = decoded.Replayed && decoded.Lease.ID == pending.leaseID && decoded.Lease.State == string(model.LeasePending)
	}
	addMetric(&rows, scenario, arm, trial, "create_replay_during_card_outage_accepted", booleanValue(replayed), 1)
	addMetric(&rows, scenario, arm, trial, "replay_revision_unchanged_during_card_outage",
		booleanValue(environment.store.Revision() == revisionBeforeActivation), 1)

	source.SetUnavailable(false)
	activateAfterResponse, err := sendAdmissionRequest(environment.mux, http.MethodPost, "/activate", admission.LeaseIDRequest{
		LeaseID:   pending.leaseID,
		RequestID: prefix + "-activate-after-outage",
	}, ownerCallerToken)
	if err != nil {
		return nil, err
	}
	activated := false
	if activateAfterResponse.statusCode == http.StatusOK {
		decoded, decodeErr := decodeLeaseResponse(activateAfterResponse)
		if decodeErr != nil {
			return nil, decodeErr
		}
		activated = decoded.Lease.State == string(model.LeaseActive) && decoded.Lease.PodUID == podUID
	}
	addMetric(&rows, scenario, arm, trial, "activation_after_card_outage_accepted", booleanValue(activated), 1)
	return rows, nil
}

func runLeaseFeedOutageScenario() ([]metricRow, error) {
	snapshotDirectory, snapshotPath, err := writeSingleCardSnapshot(logicalStartMillis)
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(snapshotDirectory) }()
	proxy := newTogglableAdmissionProxy()
	defer proxy.Close()
	baseURL, err := startExtender(snapshotPath, proxy.server.URL, readerCallerToken, func() int64 { return logicalStartMillis })
	if err != nil {
		return nil, fmt.Errorf("%s: start extender: %w", scenarioLeaseFeedOutage, err)
	}
	client := &http.Client{Timeout: 10 * time.Second}
	rows := make([]metricRow, 0)
	scenario := scenarioLeaseFeedOutage
	arm := armEvidenceGated
	for trial := 1; trial <= trialsPerScenario; trial++ {
		podName := fmt.Sprintf("pod-feed-outage-%d-%d", experimentSeed, trial)
		podUID := fmt.Sprintf("uid-feed-outage-%d-%d", experimentSeed, trial)
		payload := filterPayload(gpuExtenderPod(podName, podUID, podSliceCount, podMemoryMiB))

		proxy.SetUnavailable(true)
		var filterOutcome extender.ExtenderFilterResult
		status, err := postJSON(client, baseURL+"/extender/filter", payload, &filterOutcome)
		if err != nil {
			return nil, err
		}
		filterFailClosed := status == http.StatusOK &&
			filterOutcome.NodeNames != nil && len(*filterOutcome.NodeNames) == 0 &&
			filterOutcome.FailedNodes[nodeID] == extender.ReasonLeaseUnavailable
		addMetric(&rows, scenario, arm, trial, "filter_outage_fail_closed", booleanValue(filterFailClosed), 1)

		prioritizeStatus, err := postJSON(client, baseURL+"/extender/prioritize", payload, nil)
		if err != nil {
			return nil, err
		}
		addMetric(&rows, scenario, arm, trial, "prioritize_outage_fail_closed",
			booleanValue(prioritizeStatus == http.StatusServiceUnavailable), 1)

		proxy.SetInvalid(true)
		var invalidOutcome extender.ExtenderFilterResult
		invalidStatus, err := postJSON(client, baseURL+"/extender/filter", payload, &invalidOutcome)
		if err != nil {
			return nil, err
		}
		invalidRejected := invalidStatus == http.StatusOK &&
			invalidOutcome.NodeNames != nil && len(*invalidOutcome.NodeNames) == 0 &&
			invalidOutcome.FailedNodes[nodeID] == extender.ReasonLeaseUnavailable
		addMetric(&rows, scenario, arm, trial, "invalid_feed_fail_closed", booleanValue(invalidRejected), 1)

		proxy.SetUnavailable(true)
		var cpuOutcome extender.ExtenderFilterResult
		cpuStatus, err := postJSON(client, baseURL+"/extender/filter", filterPayload(cpuExtenderPod(fmt.Sprintf("cpu-feed-outage-%d-%d", experimentSeed, trial))), &cpuOutcome)
		if err != nil {
			return nil, err
		}
		cpuAdmitted := cpuStatus == http.StatusOK &&
			cpuOutcome.NodeNames != nil && len(*cpuOutcome.NodeNames) == 1 && (*cpuOutcome.NodeNames)[0] == nodeID &&
			len(cpuOutcome.FailedNodes) == 0
		addMetric(&rows, scenario, arm, trial, "cpu_pod_admitted_during_lease_outage", booleanValue(cpuAdmitted), 1)
	}
	return rows, nil
}

func runLeaseOverlayScenario() ([]metricRow, error) {
	snapshotDirectory, snapshotPath, err := writeSingleCardSnapshot(logicalStartMillis)
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(snapshotDirectory) }()
	proxy := newTogglableAdmissionProxy()
	defer proxy.Close()
	baseURL, err := startExtender(snapshotPath, proxy.server.URL, readerCallerToken, func() int64 { return logicalStartMillis })
	if err != nil {
		return nil, fmt.Errorf("%s: start extender: %w", scenarioLeaseOverlay, err)
	}
	rows := make([]metricRow, 0)
	for trial := 1; trial <= trialsPerScenario; trial++ {
		trialRows, err := runLeaseOverlayTrial(baseURL, proxy, trial)
		if err != nil {
			return nil, fmt.Errorf("%s trial %d: %w", scenarioLeaseOverlay, trial, err)
		}
		rows = append(rows, trialRows...)
	}
	return rows, nil
}

func runLeaseOverlayTrial(extenderURL string, proxy *togglableAdmissionProxy, trial int) ([]metricRow, error) {
	scenario := scenarioLeaseOverlay
	arm := armEvidenceGated
	rows := make([]metricRow, 0)
	clock := newFakeClock(logicalStartMillis)
	source := newDeterministicCardSource()
	environment, err := newActiveAdmissionEnvironment(clock, source)
	if err != nil {
		return nil, err
	}
	defer environment.close()
	proxy.SetTarget(environment.mux)

	prefix := fmt.Sprintf("overlay-%d", trial)
	ownPodID := fmt.Sprintf("pod-overlay-own-%d-%d", experimentSeed, trial)
	ownPodUID := fmt.Sprintf("uid-overlay-own-%d-%d", experimentSeed, trial)
	ownLease, err := bindAndActivateLeaseWithRequest(environment, ownPodID, ownPodUID, podSliceCount, overlayOwnMemoryMiB, prefix+"-own")
	if err != nil {
		return nil, err
	}
	otherPodID := fmt.Sprintf("pod-overlay-other-%d-%d", experimentSeed, trial)
	otherPodUID := fmt.Sprintf("uid-overlay-other-%d-%d", experimentSeed, trial)
	otherLease, err := reservePendingLeaseWithRequest(environment, otherPodID, podSliceCount, overlayOtherMemoryMiB, prefix+"-other")
	if err != nil {
		return nil, err
	}
	if err := bindPendingLease(environment, otherLease.leaseID, otherPodUID, prefix+"-other"); err != nil {
		return nil, err
	}
	if _, err := activatePendingLease(environment, otherLease.leaseID, prefix+"-other"); err != nil {
		return nil, err
	}

	liveResponse, err := sendAdmissionRequest(environment.mux, http.MethodGet, "/live-leases", nil, readerCallerToken)
	if err != nil {
		return nil, err
	}
	liveCount := 0
	ownLive := false
	if liveResponse.statusCode == http.StatusOK {
		var decoded admission.LiveLeasesResponse
		if err := json.Unmarshal(liveResponse.body, &decoded); err != nil {
			return nil, fmt.Errorf("decode live-leases: %w", err)
		}
		liveCount = len(decoded.Leases)
		for _, view := range decoded.Leases {
			if view.ID == ownLease.leaseID && view.PodUID == ownPodUID && view.State == string(model.LeaseActive) {
				ownLive = true
			}
		}
	}
	addMetric(&rows, scenario, arm, trial, "read_only_live_leases_view_count", int64(liveCount), 2)
	addMetric(&rows, scenario, arm, trial, "own_lease_visible_in_live_view", booleanValue(ownLive), 1)

	client := &http.Client{Timeout: 10 * time.Second}
	var selfOutcome extender.ExtenderFilterResult
	selfStatus, err := postJSON(client, extenderURL+"/extender/filter",
		filterPayload(gpuExtenderPod(ownPodID, ownPodUID, podSliceCount, overlayOwnMemoryMiB)), &selfOutcome)
	if err != nil {
		return nil, err
	}
	selfAdmitted := selfStatus == http.StatusOK &&
		selfOutcome.NodeNames != nil && len(*selfOutcome.NodeNames) == 1 && (*selfOutcome.NodeNames)[0] == nodeID &&
		len(selfOutcome.FailedNodes) == 0
	addMetric(&rows, scenario, arm, trial, "self_exclusion_admitted", booleanValue(selfAdmitted), 1)

	var otherOutcome extender.ExtenderFilterResult
	otherStatus, err := postJSON(client, extenderURL+"/extender/filter",
		filterPayload(gpuExtenderPod(ownPodID, ownPodUID, podSliceCount, overlayLargeMemoryMiB)), &otherOutcome)
	if err != nil {
		return nil, err
	}
	otherRespected := otherStatus == http.StatusOK &&
		otherOutcome.NodeNames != nil && len(*otherOutcome.NodeNames) == 0 &&
		otherOutcome.FailedNodes[nodeID] == reconcile.ReasonMeasuredShortfall
	addMetric(&rows, scenario, arm, trial, "other_lease_overlay_respected", booleanValue(otherRespected), 1)

	results := make(chan bool, concurrencyPodCount)
	var waitGroup sync.WaitGroup
	for worker := 0; worker < concurrencyPodCount; worker++ {
		waitGroup.Add(1)
		go func() {
			defer waitGroup.Done()
			var outcome extender.ExtenderFilterResult
			status, requestErr := postJSON(client, extenderURL+"/extender/filter",
				filterPayload(gpuExtenderPod(ownPodID, ownPodUID, podSliceCount, overlayOwnMemoryMiB)), &outcome)
			admitted := requestErr == nil && status == http.StatusOK &&
				outcome.NodeNames != nil && len(*outcome.NodeNames) == 1 && (*outcome.NodeNames)[0] == nodeID &&
				len(outcome.FailedNodes) == 0
			results <- admitted
		}()
	}
	waitGroup.Wait()
	close(results)
	admittedCount := int64(0)
	for admitted := range results {
		if admitted {
			admittedCount++
		}
	}
	addMetric(&rows, scenario, arm, trial, "concurrent_filter_admitted", admittedCount, int64(concurrencyPodCount))
	return rows, nil
}

func runLeaseagentEvidenceScenario() ([]metricRow, error) {
	rows := make([]metricRow, 0)
	for trial := 1; trial <= trialsPerScenario; trial++ {
		trialRows, err := runLeaseagentEvidenceTrial(trial)
		if err != nil {
			return nil, fmt.Errorf("%s trial %d: %w", scenarioLeaseagentEvidence, trial, err)
		}
		rows = append(rows, trialRows...)
	}
	return rows, nil
}

func runLeaseagentEvidenceTrial(trial int) ([]metricRow, error) {
	scenario := scenarioLeaseagentEvidence
	arm := armEvidenceGated
	rows := make([]metricRow, 0)
	clock := newFakeClock(logicalStartMillis)
	source := newDeterministicCardSource()
	environment, err := newActiveAdmissionEnvironment(clock, source)
	if err != nil {
		return nil, err
	}
	defer environment.close()

	podID := fmt.Sprintf("pod-agent-%d-%d", experimentSeed, trial)
	podUID := fmt.Sprintf("uid-agent-%d-%d", experimentSeed, trial)
	prefix := fmt.Sprintf("agent-%d", trial)
	created, err := bindAndActivateLease(environment, podID, podUID, prefix)
	if err != nil {
		return nil, err
	}
	activeLease, found := environment.store.Manager().Get(created.leaseID)
	if !found || activeLease.State != model.LeaseActive {
		return nil, fmt.Errorf("lease %s is not active after setup", created.leaseID)
	}
	policy := leaseagent.Policy{
		HeartbeatIntervalMillis: logicalTickMillis,
		MissingGraceMillis:      2 * logicalTickMillis,
		RetryBaseMillis:         100,
		RetryMaxMillis:          400,
		RequireTerminalEvidence: true,
	}
	agent, err := leaseagent.New(policy)
	if err != nil {
		return nil, err
	}
	release := leaseagent.NewStaticDeviceReleaseSource()
	agent.SetDeviceReleaseSource(release)
	observation := leaseagent.PodObservation{
		Namespace:   "default",
		Name:        podID,
		UID:         podUID,
		NodeName:    nodeID,
		Phase:       leaseagent.PodSucceeded,
		LeaseID:     created.leaseID,
		LeaseCardID: cardID,
		LeaseNode:   nodeID,
	}
	actions := agent.Plan(clock.Now(), []model.Lease{activeLease}, []leaseagent.PodObservation{observation})
	blocked := len(actions) == 1 &&
		actions[0].Kind == leaseagent.ActionComplete &&
		actions[0].Reason == "pod_succeeded" &&
		actions[0].BlockedReason == leaseagent.ReasonDeviceReleaseUnconfirmed &&
		actions[0].Evidence == nil
	addMetric(&rows, scenario, arm, trial, "blocked_without_device_release", booleanValue(blocked), 1)

	ownerPolicy := policy
	ownerPolicy.DeferTerminalEvidence = true
	ownerAgent, err := leaseagent.New(ownerPolicy)
	if err != nil {
		return nil, err
	}
	ownerActions := ownerAgent.Plan(clock.Now(), []model.Lease{activeLease}, []leaseagent.PodObservation{observation})
	addMetric(&rows, scenario, arm, trial, "owner_deferred_terminal_action_absent", booleanValue(len(ownerActions) == 0), 1)

	clock.Set(logicalStartMillis + 2*logicalTickMillis)
	release.SetRelease(created.leaseID, clock.Now())
	actions = agent.Plan(clock.Now(), []model.Lease{activeLease}, []leaseagent.PodObservation{observation})
	evidenceReady := len(actions) == 1 &&
		actions[0].Kind == leaseagent.ActionComplete &&
		actions[0].BlockedReason == "" &&
		actions[0].RequestID != "" &&
		actions[0].Evidence != nil
	addMetric(&rows, scenario, arm, trial, "evidence_ready_after_device_release", booleanValue(evidenceReady), 1)
	identityMatches := false
	if evidenceReady {
		evidence := actions[0].Evidence
		identityMatches = evidence.PodGone && evidence.DeviceReleased &&
			evidence.ObservedAtMillis == clock.Now() &&
			evidence.LeaseID == created.leaseID &&
			evidence.PodUID == podUID &&
			evidence.CardID == cardID &&
			evidence.Node == nodeID
	}
	addMetric(&rows, scenario, arm, trial, "evidence_identity_matches_lease", booleanValue(identityMatches), 1)

	releaseAccepted := false
	if evidenceReady {
		response, err := requestComplete(environment.mux, actions[0].LeaseID, actions[0].RequestID, actions[0].Evidence, observerCallerToken)
		if err != nil {
			return nil, err
		}
		if response.statusCode == http.StatusOK {
			decoded, decodeErr := decodeLeaseResponse(response)
			if decodeErr != nil {
				return nil, decodeErr
			}
			releaseAccepted = decoded.Lease.State == string(model.LeaseReleased)
		}
		if releaseAccepted {
			agent.Resolve(clock.Now(), actions[0], nil)
		}
	}
	addMetric(&rows, scenario, arm, trial, "complete_accepted_by_admission", booleanValue(releaseAccepted), 1)

	updated, found := environment.store.Manager().Get(created.leaseID)
	afterActions := []leaseagent.Action{}
	if found {
		afterActions = agent.Plan(clock.Now(), []model.Lease{updated}, []leaseagent.PodObservation{observation})
	}
	addMetric(&rows, scenario, arm, trial, "no_duplicate_action_after_resolve", booleanValue(len(afterActions) == 0), 1)
	snapshot, err := environment.store.Snapshot()
	if err != nil {
		return nil, err
	}
	liveCount, _, _, _, _ := summarizeLiveLeases(snapshot.Leases)
	addMetric(&rows, scenario, arm, trial, "live_lease_count_after_complete", int64(liveCount), 0)
	return rows, nil
}
