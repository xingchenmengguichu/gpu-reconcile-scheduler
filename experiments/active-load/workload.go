package main

import (
	"fmt"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

const (
	retryDelay         = 200 * time.Microsecond
	maxReserveAttempts = 100_000
	evidenceReason     = "active-load terminal evidence"
)

type trialState struct {
	mutex     sync.Mutex
	errors    []error
	conflicts int
	retries   int
	leaseIDs  []string
	recorder  latencyRecorder
}

func newTrialState() *trialState {
	return &trialState{}
}

func (state *trialState) addError(err error) {
	if err == nil {
		return
	}
	state.mutex.Lock()
	state.errors = append(state.errors, err)
	state.mutex.Unlock()
}

func (state *trialState) addConflict() {
	state.mutex.Lock()
	state.conflicts++
	state.mutex.Unlock()
}

func (state *trialState) addRetry() {
	state.mutex.Lock()
	state.retries++
	state.mutex.Unlock()
}

func (state *trialState) addLeaseID(id string) {
	state.mutex.Lock()
	state.leaseIDs = append(state.leaseIDs, id)
	state.mutex.Unlock()
}

func (state *trialState) leaseIDsSnapshot() []string {
	state.mutex.Lock()
	defer state.mutex.Unlock()
	return append([]string(nil), state.leaseIDs...)
}

func (state *trialState) conflictCount() int {
	state.mutex.Lock()
	defer state.mutex.Unlock()
	return state.conflicts
}

func (state *trialState) retryCount() int {
	state.mutex.Lock()
	defer state.mutex.Unlock()
	return state.retries
}

func (state *trialState) errorCount() int {
	state.mutex.Lock()
	defer state.mutex.Unlock()
	return len(state.errors)
}

func (state *trialState) firstError() error {
	state.mutex.Lock()
	defer state.mutex.Unlock()
	if len(state.errors) == 0 {
		return nil
	}
	return state.errors[0]
}

type contentionOutcome struct {
	winners   int
	conflicts int
}

func runContentionPhase(trial, workers int, environment *loopbackEnvironment, state *trialState) (contentionOutcome, error) {
	results := make([]httpResult, workers)
	start := make(chan struct{})
	var wait sync.WaitGroup
	for worker := 0; worker < workers; worker++ {
		wait.Add(1)
		go func(worker int) {
			defer wait.Done()
			<-start
			podID := fmt.Sprintf("contention-%d-%d", trial, worker)
			results[worker] = environment.request(http.MethodPost, "/reserve", ownerCallerToken, admission.AdmitRequest{
				Pod:    protocol.Pod{ID: podID, Slices: podSliceCount, MemoryMiB: podMemoryMiB},
				CardID: "card-0",
				Node:   "node-a",
			})
		}(worker)
	}
	close(start)
	wait.Wait()

	outcome := contentionOutcome{}
	winnerLeaseID := ""
	winnerWorker := -1
	for worker, result := range results {
		state.recorder.observe(result.latency)
		if result.err != nil {
			return outcome, result.err
		}
		switch result.statusCode {
		case http.StatusOK:
			outcome.winners++
			decoded, err := leaseResponseStatus(result)
			if err != nil {
				return outcome, err
			}
			if decoded.Lease.ID == "" {
				return outcome, fmt.Errorf("contention winner %d returned an empty lease id", worker)
			}
			winnerLeaseID = decoded.Lease.ID
			winnerWorker = worker
		case http.StatusConflict:
			outcome.conflicts++
		default:
			return outcome, fmt.Errorf("contention worker %d reserve returned %d: %s", worker, result.statusCode, string(result.body))
		}
	}
	if outcome.winners != 1 || outcome.conflicts != workers-1 {
		return outcome, fmt.Errorf("contention phase winners=%d conflicts=%d, want 1 and %d", outcome.winners, outcome.conflicts, workers-1)
	}
	state.addLeaseID(winnerLeaseID)
	podUID := fmt.Sprintf("contention-uid-%d-%d", trial, winnerWorker)
	if _, err := bindLease(environment, winnerLeaseID, podUID, state, true); err != nil {
		return outcome, fmt.Errorf("contention bind: %w", err)
	}
	if _, err := activateLease(environment, winnerLeaseID, state, true); err != nil {
		return outcome, fmt.Errorf("contention activate: %w", err)
	}
	if _, err := terminalizeLease(environment, winnerLeaseID, podUID, "card-0", "/complete", environment.clock.Now(), state, true); err != nil {
		return outcome, fmt.Errorf("contention complete: %w", err)
	}
	return outcome, nil
}

type taskOutcome struct {
	err error
}

func runWorkloadPhase(trial int, options experimentOptions, tasks []lifecycleTask, environment *loopbackEnvironment, state *trialState) (int, int, error) {
	outcomes := make([]taskOutcome, len(tasks))
	var next atomic.Int64
	var wait sync.WaitGroup
	for worker := 0; worker < options.Workers; worker++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			for {
				index := int(next.Add(1) - 1)
				if index >= len(tasks) {
					return
				}
				err := executeLifecycleTask(trial, index, tasks[index], environment, state)
				outcomes[index].err = err
				if err != nil {
					state.addError(err)
					return
				}
			}
		}()
	}
	wait.Wait()
	if err := state.firstError(); err != nil {
		return 0, 0, err
	}
	completed := 0
	aborted := 0
	for index, outcome := range outcomes {
		if outcome.err != nil {
			return 0, 0, outcome.err
		}
		if tasks[index].Aborted {
			aborted++
		} else {
			completed++
		}
	}
	if completed+aborted != len(tasks) {
		return 0, 0, fmt.Errorf("workload outcomes=%d, want %d", completed+aborted, len(tasks))
	}
	return completed, aborted, nil
}

func executeLifecycleTask(trial, index int, task lifecycleTask, environment *loopbackEnvironment, state *trialState) error {
	podID := fmt.Sprintf("pod-%d-%d", trial, index)
	podUID := fmt.Sprintf("uid-%d-%d", trial, index)
	leaseID, err := reserveLeaseWithRetry(environment, state, podID, task.CardID)
	if err != nil {
		return err
	}
	state.addLeaseID(leaseID)
	if _, err := bindLease(environment, leaseID, podUID, state, true); err != nil {
		return fmt.Errorf("pod %s bind: %w", podID, err)
	}
	if _, err := activateLease(environment, leaseID, state, true); err != nil {
		return fmt.Errorf("pod %s activate: %w", podID, err)
	}
	method := "/complete"
	if task.Aborted {
		method = "/abort"
	}
	if _, err := terminalizeLease(environment, leaseID, podUID, task.CardID, method, environment.clock.Now(), state, true); err != nil {
		return fmt.Errorf("pod %s %s: %w", podID, method, err)
	}
	return nil
}

func reserveLeaseWithRetry(environment *loopbackEnvironment, state *trialState, podID, cardID string) (string, error) {
	request := admission.AdmitRequest{
		Pod:    protocol.Pod{ID: podID, Slices: podSliceCount, MemoryMiB: podMemoryMiB},
		CardID: cardID,
		Node:   "node-a",
	}
	for attempt := 0; attempt < maxReserveAttempts; attempt++ {
		result := environment.request(http.MethodPost, "/reserve", ownerCallerToken, request)
		state.recorder.observe(result.latency)
		if result.err != nil {
			return "", result.err
		}
		switch result.statusCode {
		case http.StatusOK:
			decoded, err := leaseResponseStatus(result)
			if err != nil {
				return "", err
			}
			if decoded.Lease.ID == "" {
				return "", fmt.Errorf("reserve for %s returned an empty lease id", podID)
			}
			return decoded.Lease.ID, nil
		case http.StatusConflict:
			state.addConflict()
			state.addRetry()
			time.Sleep(retryDelay)
		default:
			return "", fmt.Errorf("reserve for %s returned %d: %s", podID, result.statusCode, string(result.body))
		}
	}
	return "", fmt.Errorf("reserve for %s exceeded %d attempts", podID, maxReserveAttempts)
}

func reserveLeaseExpecting(environment *loopbackEnvironment, podID, cardID string, expectedStatus int) (string, error) {
	result := environment.request(http.MethodPost, "/reserve", ownerCallerToken, admission.AdmitRequest{
		Pod:    protocol.Pod{ID: podID, Slices: podSliceCount, MemoryMiB: podMemoryMiB},
		CardID: cardID,
		Node:   "node-a",
	})
	if result.err != nil {
		return "", result.err
	}
	if result.statusCode != expectedStatus {
		return "", fmt.Errorf("reserve for %s returned %d, want %d: %s", podID, result.statusCode, expectedStatus, string(result.body))
	}
	if expectedStatus != http.StatusOK {
		return "", nil
	}
	decoded, err := leaseResponseStatus(result)
	if err != nil {
		return "", err
	}
	if decoded.Lease.ID == "" {
		return "", fmt.Errorf("reserve for %s returned an empty lease id", podID)
	}
	return decoded.Lease.ID, nil
}

func bindLease(environment *loopbackEnvironment, leaseID, podUID string, state *trialState, record bool) (admission.LeaseResponse, error) {
	result := environment.request(http.MethodPost, "/bind", ownerCallerToken, admission.BindRequest{
		LeaseID: leaseID,
		PodUID:  podUID,
	})
	if record {
		state.recorder.observe(result.latency)
	}
	if result.err != nil {
		return admission.LeaseResponse{}, result.err
	}
	if result.statusCode != http.StatusOK {
		return admission.LeaseResponse{}, fmt.Errorf("bind %s returned %d: %s", leaseID, result.statusCode, string(result.body))
	}
	decoded, err := leaseResponseStatus(result)
	if err != nil {
		return admission.LeaseResponse{}, err
	}
	if decoded.Lease.State != string(model.LeasePending) {
		return admission.LeaseResponse{}, fmt.Errorf("bind %s left state %q, want %q", leaseID, decoded.Lease.State, model.LeasePending)
	}
	if decoded.Lease.PodUID != podUID {
		return admission.LeaseResponse{}, fmt.Errorf("bind %s recorded pod_uid %q, want %q", leaseID, decoded.Lease.PodUID, podUID)
	}
	return decoded, nil
}

func activateLease(environment *loopbackEnvironment, leaseID string, state *trialState, record bool) (admission.LeaseResponse, error) {
	result := environment.request(http.MethodPost, "/activate", ownerCallerToken, admission.LeaseIDRequest{LeaseID: leaseID})
	if record {
		state.recorder.observe(result.latency)
	}
	if result.err != nil {
		return admission.LeaseResponse{}, result.err
	}
	if result.statusCode != http.StatusOK {
		return admission.LeaseResponse{}, fmt.Errorf("activate %s returned %d: %s", leaseID, result.statusCode, string(result.body))
	}
	decoded, err := leaseResponseStatus(result)
	if err != nil {
		return admission.LeaseResponse{}, err
	}
	if decoded.Lease.State != string(model.LeaseActive) {
		return admission.LeaseResponse{}, fmt.Errorf("activate %s left state %q, want %q", leaseID, decoded.Lease.State, model.LeaseActive)
	}
	return decoded, nil
}

func terminalizeLease(environment *loopbackEnvironment, leaseID, podUID, cardID, path string, nowMillis int64, state *trialState, record bool) (admission.LeaseResponse, error) {
	evidence := lease.TerminalEvidence{
		PodGone:                true,
		DeviceReleased:         true,
		ObservedAtMillis:       nowMillis,
		PodGoneAtMillis:        nowMillis,
		DeviceReleasedAtMillis: nowMillis,
		LeaseID:                leaseID,
		PodUID:                 podUID,
		CardID:                 cardID,
		Node:                   "node-a",
		Reason:                 evidenceReason,
	}
	result := environment.request(http.MethodPost, path, observerCallerToken, admission.LeaseIDRequest{
		LeaseID:          leaseID,
		TerminalEvidence: &evidence,
	})
	if record {
		state.recorder.observe(result.latency)
	}
	if result.err != nil {
		return admission.LeaseResponse{}, result.err
	}
	if result.statusCode != http.StatusOK {
		return admission.LeaseResponse{}, fmt.Errorf("%s %s returned %d: %s", path, leaseID, result.statusCode, string(result.body))
	}
	decoded, err := leaseResponseStatus(result)
	if err != nil {
		return admission.LeaseResponse{}, err
	}
	expectedState := string(model.LeaseReleased)
	if path == "/abort" {
		expectedState = string(model.LeaseFailed)
	}
	if decoded.Lease.State != expectedState {
		return admission.LeaseResponse{}, fmt.Errorf("%s %s left state %q, want %q", path, leaseID, decoded.Lease.State, expectedState)
	}
	return decoded, nil
}

func inspectJournalDirectory(directory string) (int, int, error) {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return 0, 0, fmt.Errorf("inspect journal directory: %w", err)
	}
	files := 0
	temporary := 0
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		files++
		name := entry.Name()
		if strings.HasPrefix(name, ".lease-journal-") || strings.HasPrefix(name, ".lease-probe-") || strings.HasSuffix(name, ".tmp") {
			temporary++
		}
	}
	return files, temporary, nil
}

func openFileDescriptorCount() (int, bool) {
	return platformOpenFileDescriptorCount()
}

func runTrial(options experimentOptions, trial int) (trialResult, error) {
	result := trialResult{
		Trial:      trial,
		Seed:       options.Seed,
		Workers:    options.Workers,
		Operations: options.Operations,
		Cards:      options.Cards,
	}
	clock := newFakeClock(logicalStartMillis)
	source := newStaticCardSource(options.Cards)
	environment, err := createLoopbackEnvironment(clock, source)
	if err != nil {
		return result, err
	}
	defer func() {
		if environment != nil {
			environment.closeServer()
			environment.removeDirectory()
		}
	}()
	state := newTrialState()
	tasks := buildLifecycleTasks(options, trial)

	loadStarted := time.Now()
	contention, err := runContentionPhase(trial, options.Workers, environment, state)
	if err != nil {
		return result, err
	}
	result.ContentionWinners = contention.winners
	result.ContentionConflicts = contention.conflicts
	completed, aborted, err := runWorkloadPhase(trial, options, tasks, environment, state)
	if err != nil {
		return result, err
	}
	loadElapsed := time.Since(loadStarted)
	result.WorkloadCompleted = completed
	result.WorkloadAborted = aborted
	result.ElapsedMillis = float64(loadElapsed) / float64(time.Millisecond)
	if loadElapsed > 0 {
		result.ThroughputOperationsPerSecond = float64(completed+aborted) / loadElapsed.Seconds()
	}
	latencies := state.recorder.snapshot()
	result.Latencies = latencies
	result.P50Millis = percentileMillis(latencies, 0.50)
	result.P99Millis = percentileMillis(latencies, 0.99)
	result.Conflicts = state.conflictCount()
	result.Retries = state.retryCount()
	result.Errors = state.errorCount()

	clock.set(logicalStartMillis + compactionLiveOffsetMillis)
	compactionPodID := fmt.Sprintf("compaction-live-%d", trial)
	compactionPodUID := fmt.Sprintf("compaction-uid-%d", trial)
	compactionLeaseID, err := reserveLeaseExpecting(environment, compactionPodID, "card-0", http.StatusOK)
	if err != nil {
		return result, fmt.Errorf("create live lease before compaction: %w", err)
	}
	state.addLeaseID(compactionLeaseID)
	if _, err := bindLease(environment, compactionLeaseID, compactionPodUID, state, false); err != nil {
		return result, fmt.Errorf("compaction live bind: %w", err)
	}
	if _, err := activateLease(environment, compactionLeaseID, state, false); err != nil {
		return result, fmt.Errorf("compaction live activate: %w", err)
	}

	beforeSnapshot, err := environment.store.Snapshot()
	if err != nil {
		return result, fmt.Errorf("snapshot before compaction: %w", err)
	}
	result.LeasesBeforeCompaction = len(beforeSnapshot.Leases)
	for _, storedLease := range beforeSnapshot.Leases {
		if storedLease.State != model.LeaseActive && storedLease.State != model.LeasePending {
			result.TerminalBeforeCompaction++
		}
	}
	journalInfo, err := os.Stat(environment.journalPath)
	if err != nil {
		return result, fmt.Errorf("stat journal before compaction: %w", err)
	}
	result.JournalBytesBeforeCompaction = journalInfo.Size()
	removed, err := environment.store.CompactWithOptions(
		logicalStartMillis+compactionCutoffOffsetMillis,
		lease.CompactOptions{
			NowMillis:                logicalStartMillis + compactionLiveOffsetMillis,
			TombstoneRetentionMillis: compactionRetentionMillis,
		},
	)
	if err != nil {
		return result, fmt.Errorf("compact journal: %w", err)
	}
	result.CompactionRemoved = removed
	result.ExpectedCompactionRemoved = options.Operations + 1
	afterSnapshot, err := environment.store.Snapshot()
	if err != nil {
		return result, fmt.Errorf("snapshot after compaction: %w", err)
	}
	result.LeasesAfterCompaction = len(afterSnapshot.Leases)
	for _, storedLease := range afterSnapshot.Leases {
		if storedLease.State == model.LeaseActive || storedLease.State == model.LeasePending {
			result.LiveAfterCompaction++
		} else {
			result.TerminalAfterCompaction++
		}
	}
	journalInfo, err = os.Stat(environment.journalPath)
	if err != nil {
		return result, fmt.Errorf("stat journal after compaction: %w", err)
	}
	result.JournalBytesAfterCompaction = journalInfo.Size()
	if _, temporaryFiles, err := inspectJournalDirectory(environment.directory); err != nil {
		return result, err
	} else if temporaryFiles != 0 {
		return result, fmt.Errorf("journal directory retained %d temporary file(s) after compaction", temporaryFiles)
	}

	environment.closeServer()
	restarted, err := startLoopbackEnvironment(clock, source, environment.directory, environment.journalPath)
	if err != nil {
		return result, fmt.Errorf("reopen active admission service: %w", err)
	}
	environment = restarted

	restartSnapshot, err := environment.store.Snapshot()
	if err != nil {
		return result, fmt.Errorf("snapshot after restart: %w", err)
	}
	for _, storedLease := range restartSnapshot.Leases {
		if storedLease.ID == compactionLeaseID && storedLease.State == model.LeaseActive {
			result.RestartLiveRecovered = 1
		}
	}
	if environment.store.ActivePolicy() && environment.store.RequireTerminalEvidence() {
		result.RestartPolicyRecovered = 1
	}
	if result.RestartLiveRecovered != 1 || result.RestartPolicyRecovered != 1 {
		return result, fmt.Errorf("restart recovered live=%d policy=%d, want 1 and 1", result.RestartLiveRecovered, result.RestartPolicyRecovered)
	}
	if _, err := reserveLeaseExpecting(environment, fmt.Sprintf("restart-conflict-%d", trial), "card-0", http.StatusConflict); err != nil {
		return result, fmt.Errorf("capacity check after restart: %w", err)
	}
	result.RestartCapacityRejected = 1
	if _, err := terminalizeLease(environment, compactionLeaseID, compactionPodUID, "card-0", "/complete", clock.Now(), state, false); err != nil {
		return result, fmt.Errorf("complete recovered lease: %w", err)
	}
	result.RestartReleaseAccepted = 1

	postRestartPodID := fmt.Sprintf("restart-reuse-%d", trial)
	postRestartPodUID := fmt.Sprintf("restart-reuse-uid-%d", trial)
	postRestartLeaseID, err := reserveLeaseExpecting(environment, postRestartPodID, "card-0", http.StatusOK)
	if err != nil {
		return result, fmt.Errorf("reuse capacity after restart: %w", err)
	}
	state.addLeaseID(postRestartLeaseID)
	previousNumber, _ := leaseIDNumber(compactionLeaseID)
	newNumber, newNumberOK := leaseIDNumber(postRestartLeaseID)
	if newNumberOK && newNumber > previousNumber {
		result.RestartSequenceContinued = 1
	}
	if _, err := bindLease(environment, postRestartLeaseID, postRestartPodUID, state, false); err != nil {
		return result, fmt.Errorf("post-restart bind: %w", err)
	}
	if _, err := activateLease(environment, postRestartLeaseID, state, false); err != nil {
		return result, fmt.Errorf("post-restart activate: %w", err)
	}
	if _, err := terminalizeLease(environment, postRestartLeaseID, postRestartPodUID, "card-0", "/complete", clock.Now(), state, false); err != nil {
		return result, fmt.Errorf("post-restart complete: %w", err)
	}
	result.RestartCapacityReusable = 1

	finalSnapshot, err := environment.store.Snapshot()
	if err != nil {
		return result, fmt.Errorf("final snapshot: %w", err)
	}
	for _, storedLease := range finalSnapshot.Leases {
		if storedLease.State == model.LeaseActive || storedLease.State == model.LeasePending {
			result.FinalLiveLeases++
		} else {
			result.FinalTerminalLeases++
		}
	}
	journalInfo, err = os.Stat(environment.journalPath)
	if err != nil {
		return result, fmt.Errorf("stat final journal: %w", err)
	}
	result.JournalBytesFinal = journalInfo.Size()
	files, temporaryFiles, err := inspectJournalDirectory(environment.directory)
	if err != nil {
		return result, err
	}
	result.JournalFiles = files
	result.TemporaryFiles = temporaryFiles

	expectedLeaseCount := options.Operations + 3
	leaseIDs := state.leaseIDsSnapshot()
	unique := make(map[string]bool, len(leaseIDs))
	seenNumbers := make(map[int]bool, len(leaseIDs))
	maxLength := 0
	maxNumber := 0
	allValid := true
	for _, id := range leaseIDs {
		unique[id] = true
		if len(id) > maxLength {
			maxLength = len(id)
		}
		number, ok := leaseIDNumber(id)
		if !ok {
			allValid = false
			continue
		}
		seenNumbers[number] = true
		if number > maxNumber {
			maxNumber = number
		}
	}
	result.LeaseIDMaxLength = maxLength
	result.LeaseIDMaxNumericSuffix = maxNumber
	result.LeaseIDsUnique = len(unique) == len(leaseIDs) && len(leaseIDs) == expectedLeaseCount
	lengthLimit := len("lease-") + len(strconv.Itoa(expectedLeaseCount))
	result.LeaseIDsBounded = allValid && len(seenNumbers) == len(leaseIDs) && maxSeenLeaseNumber(seenNumbers) <= expectedLeaseCount && maxLength <= lengthLimit
	result.LeaseIDsComplete = result.LeaseIDsUnique && len(seenNumbers) == expectedLeaseCount && maxNumber == expectedLeaseCount && allNumbersPresent(seenNumbers, expectedLeaseCount)

	result.LostCapacity = booleanValueInt(result.FinalLiveLeases != 0 || result.WorkloadCompleted+result.WorkloadAborted != options.Operations)
	result.DuplicateCapacity = booleanValueInt(result.ContentionWinners != 1 || result.ContentionConflicts != options.Workers-1 || result.RestartCapacityRejected != 1 || !result.LeaseIDsUnique)

	if state.errorCount() != 0 {
		return result, fmt.Errorf("workload recorded %d error(s): %v", state.errorCount(), state.firstError())
	}
	if result.Errors != 0 || result.LostCapacity != 0 || result.DuplicateCapacity != 0 {
		return result, fmt.Errorf("errors=%d lost_capacity=%d duplicate_capacity=%d", result.Errors, result.LostCapacity, result.DuplicateCapacity)
	}
	if result.CompactionRemoved != result.ExpectedCompactionRemoved {
		return result, fmt.Errorf("compaction removed %d leases, want %d", result.CompactionRemoved, result.ExpectedCompactionRemoved)
	}
	if result.LeasesAfterCompaction != 1 || result.LiveAfterCompaction != 1 || result.TerminalAfterCompaction != 0 {
		return result, fmt.Errorf("post-compaction leases=%d live=%d terminal=%d, want 1, 1, 0", result.LeasesAfterCompaction, result.LiveAfterCompaction, result.TerminalAfterCompaction)
	}
	if result.JournalBytesAfterCompaction >= result.JournalBytesBeforeCompaction {
		return result, fmt.Errorf("journal size did not shrink after compaction: before=%d after=%d", result.JournalBytesBeforeCompaction, result.JournalBytesAfterCompaction)
	}
	if !result.LeaseIDsBounded || !result.LeaseIDsUnique || !result.LeaseIDsComplete {
		return result, fmt.Errorf("lease id checks bounded=%t unique=%t complete=%t (count=%d max_number=%d max_length=%d)", result.LeaseIDsBounded, result.LeaseIDsUnique, result.LeaseIDsComplete, len(leaseIDs), maxNumber, maxLength)
	}
	if result.RestartSequenceContinued != 1 || result.RestartCapacityReusable != 1 {
		return result, fmt.Errorf("restart sequence_continued=%d capacity_reusable=%d", result.RestartSequenceContinued, result.RestartCapacityReusable)
	}
	if result.FinalLiveLeases != 0 || result.FinalTerminalLeases != 2 {
		return result, fmt.Errorf("final leases live=%d terminal=%d, want 0 and 2", result.FinalLiveLeases, result.FinalTerminalLeases)
	}
	if result.TemporaryFiles != 0 {
		return result, fmt.Errorf("journal directory retained %d temporary file(s)", result.TemporaryFiles)
	}

	environment.closeServer()
	var memoryStats runtime.MemStats
	runtime.ReadMemStats(&memoryStats)
	result.MemoryAllocBytes = memoryStats.HeapAlloc
	descriptorCount, descriptorsAvailable := openFileDescriptorCount()
	result.OpenFileDescriptors = descriptorCount
	result.FileDescriptorsAvailable = descriptorsAvailable
	return result, nil
}

func booleanValueInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func maxSeenLeaseNumber(seen map[int]bool) int {
	maximum := 0
	for number := range seen {
		if number > maximum {
			maximum = number
		}
	}
	return maximum
}

func allNumbersPresent(seen map[int]bool, expected int) bool {
	if len(seen) != expected {
		return false
	}
	for number := 1; number <= expected; number++ {
		if !seen[number] {
			return false
		}
	}
	return true
}
