package main

import (
	"context"
	"fmt"
	"strings"
	"testing"

	admissionclient "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission/client"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sfake "k8s.io/client-go/kubernetes/fake"
)

func compactionLineageCard(measuredAtMillis int64) model.Card {
	card := gateTestCard()
	card.SliceCount = 256
	card.MemoryMiB = 1 << 20
	card.DeclaredFreeMiB = 1 << 20
	card.MeasuredFreeMiB = 1 << 20
	card.MeasuredUsedMiB = 0
	card.MeasuredAtMillis = measuredAtMillis
	return card
}

func expireLineageLeaseAt(t *testing.T, fixture *admissionFixture, leaseID string, nowMillis int64) {
	t.Helper()
	reclaimed, err := fixture.store.Reclaim(nowMillis, 0)
	if err != nil {
		t.Fatalf("Reclaim lineage lease %q: %v", leaseID, err)
	}
	if len(reclaimed) != 1 || reclaimed[0].ID != leaseID || reclaimed[0].State != model.LeaseExpired {
		t.Fatalf("reclaimed leases at %d = %+v, want expired lease %q", nowMillis, reclaimed, leaseID)
	}
	*fixture.clock = nowMillis
}

func buildSelectiveTerminalLineage(t *testing.T, fixture *admissionFixture, pod *corev1.Pod, compacted []bool) ([]string, string, int) {
	t.Helper()
	fixture.source.set([]model.Card{compactionLineageCard(1000)})
	uid := string(pod.UID)
	podID := podIdentity(pod)
	requestID := createRequestID(uid, "node-a", "card-a")
	leaseIDs := make([]string, len(compacted))
	compactedCount := 0
	for index, isCompacted := range compacted {
		if isCompacted {
			compactedCount++
		}
		leaseID := reserveLineageLease(t, fixture, podID, requestID, int64(1500+index))
		leaseIDs[index] = leaseID
		endMillis := int64(3500)
		if isCompacted {
			endMillis = 2500
		}
		expireLineageLeaseAt(t, fixture, leaseID, endMillis)
		requestID = createRequestIDAfterTerminal(uid, "node-a", "card-a", leaseID)
	}
	removed, err := fixture.store.Compact(3000)
	if err != nil {
		t.Fatalf("Compact lineage: %v", err)
	}
	if removed != compactedCount {
		t.Fatalf("Compact removed %d leases, want %d compacted leases", removed, compactedCount)
	}
	*fixture.clock = 4000
	fixture.source.set([]model.Card{compactionLineageCard(3500)})
	return leaseIDs, requestID, compactedCount
}

func lineagePatternSummary(pattern []bool) (compacted, recorded int, firstRecorded bool) {
	for _, isCompacted := range pattern {
		if isCompacted {
			compacted++
		} else {
			recorded++
		}
	}
	firstRecorded = len(pattern) > 0 && !pattern[0]
	return compacted, recorded, firstRecorded
}

func expectedLineageAttempts(pattern []bool, succeeds bool) (attempts, retries int) {
	compacted, _, firstRecorded := lineagePatternSummary(pattern)
	rootProbe := 0
	if firstRecorded {
		rootProbe = 1
	}
	if !succeeds {
		if compacted <= maxCompactedCreateReplayRetries {
			panic("expectedLineageAttempts called for a recoverable lineage")
		}
		return rootProbe + maxCompactedCreateReplayRetries + 1, rootProbe + maxCompactedCreateReplayRetries
	}
	return rootProbe + compacted + 1, rootProbe + compacted
}

func assertLineageReplayMetrics(t *testing.T, controller *Controller, retries, recovered, exhausted int) {
	t.Helper()
	text := gateMetricsText(t, controller.registry)
	for _, outcome := range []struct {
		name  string
		value int
	}{
		{name: "retry", value: retries},
		{name: "recovered", value: recovered},
		{name: "exhausted", value: exhausted},
	} {
		prefix := fmt.Sprintf(`lease_gate_controller_terminal_create_replays_total{outcome=%q}`, outcome.name)
		if outcome.value > 0 {
			want := fmt.Sprintf("%s %d", prefix, outcome.value)
			if !strings.Contains(text, want) {
				t.Fatalf("metrics missing %q:\n%s", want, text)
			}
			continue
		}
		if strings.Contains(text, prefix) {
			t.Fatalf("metrics unexpectedly contain %s:\n%s", prefix, text)
		}
	}
}

func runObservedLineageController(t *testing.T, fixture *admissionFixture, kube *k8sfake.Clientset) (*Controller, *observedAdmissionClient, error) {
	t.Helper()
	client := &observedAdmissionClient{inner: fixture.client}
	controller := newFakeController(t, kube, client, "node-a", "card-a", newTestClock())
	return controller, client, controller.ReconcileOnce(context.Background())
}

func assertLineageConverged(t *testing.T, fixture *admissionFixture, kube *k8sfake.Clientset, pod *corev1.Pod, terminalCount int, expectedRequestID string) model.Lease {
	t.Helper()
	updated, err := kube.CoreV1().Pods("default").Get(context.Background(), pod.Name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if hasSchedulingGate(updated) || updated.Annotations[annotationLeaseID] == "" {
		t.Fatalf("pod after lineage recovery = annotations %v gates %+v, want leased and ungated", updated.Annotations, updated.Spec.SchedulingGates)
	}
	leases := fixtureLeases(fixture)
	live, terminal := countLiveAndTerminalLeases(leases)
	if len(leases) != terminalCount+1 || live != 1 || terminal != terminalCount {
		t.Fatalf("leases after lineage recovery = %+v (live=%d terminal=%d), want one live and %d terminal", leases, live, terminal, terminalCount)
	}
	var active *model.Lease
	for index := range leases {
		if leases[index].State == model.LeaseActive {
			active = &leases[index]
			break
		}
	}
	if active == nil {
		t.Fatalf("leases after lineage recovery = %+v, want one active lease", leases)
	}
	if active.PodUID != string(pod.UID) || active.PodID != podIdentity(pod) ||
		active.Placement.Node != "node-a" || active.Placement.CardID != "card-a" {
		t.Fatalf("active lease = %+v, want bound pod %q on node-a/card-a", active, pod.UID)
	}
	if updated.Annotations[annotationLeaseID] != active.ID {
		t.Fatalf("pod lease annotation = %q, want active lease %q", updated.Annotations[annotationLeaseID], active.ID)
	}
	if expectedRequestID != "" && active.RequestID != expectedRequestID {
		t.Fatalf("active lease request ID = %q, want %q", active.RequestID, expectedRequestID)
	}
	statusLeases, err := fixture.client.StatusLeases(context.Background())
	if err != nil {
		t.Fatalf("StatusLeases: %v", err)
	}
	statusLive, statusTerminal := countLiveAndTerminalLeases(statusLeases)
	if statusLive != 1 || statusTerminal != terminalCount || len(statusLeases) != terminalCount+1 {
		t.Fatalf("status leases after lineage recovery = %+v (live=%d terminal=%d), want one live and %d terminal", statusLeases, statusLive, statusTerminal, terminalCount)
	}
	return *active
}

func pruneAllLineageTombstones(t *testing.T, fixture *admissionFixture) {
	t.Helper()
	removed, err := fixture.store.CompactWithOptions(3000, lease.CompactOptions{
		NowMillis:                12000,
		TombstoneRetentionMillis: 1000,
	})
	if err != nil {
		t.Fatalf("prune lineage tombstones: %v", err)
	}
	if removed != 0 {
		t.Fatalf("tombstone prune removed %d leases, want 0", removed)
	}
}

func TestCompactedLineageBoundaryMatrix(t *testing.T) {
	interleaved := make([]bool, 0, 40)
	for index := 0; index < 40; index++ {
		interleaved = append(interleaved, index%5 != 4)
	}
	interleavedBeyond := make([]bool, 0, 41)
	for index := 0; index < 41; index++ {
		interleavedBeyond = append(interleavedBeyond, index%5 != 4)
	}
	recordedPrefixThenBoundary := append([]bool{false, false, false}, make([]bool, 32)...)
	for index := range recordedPrefixThenBoundary[3:] {
		recordedPrefixThenBoundary[3+index] = true
	}
	recordedPrefixThenBeyond := append([]bool{false, false}, make([]bool, 33)...)
	for index := range recordedPrefixThenBeyond[2:] {
		recordedPrefixThenBeyond[2+index] = true
	}
	compactedThirtyTwo := make([]bool, 32)
	for index := range compactedThirtyTwo {
		compactedThirtyTwo[index] = true
	}
	compactedThirtyThree := make([]bool, 33)
	for index := range compactedThirtyThree {
		compactedThirtyThree[index] = true
	}
	cases := []struct {
		name    string
		pattern []bool
	}{
		{name: "empty lineage"}, // no terminal predecessor
		{name: "recorded only", pattern: []bool{false, false, false}},
		{name: "one compacted tombstone", pattern: []bool{true}},
		{name: "thirty one compacted", pattern: compactedThirtyTwo[:31]},
		{name: "thirty two compacted boundary", pattern: compactedThirtyTwo},
		{name: "thirty two compacted with recorded tail", pattern: append(append([]bool{}, compactedThirtyTwo...), false, false, false, false)},
		{name: "recorded prefix then thirty two compacted", pattern: recordedPrefixThenBoundary},
		{name: "interleaved thirty two compacted", pattern: interleaved},
		{name: "thirty three compacted beyond boundary", pattern: compactedThirtyThree},
		{name: "thirty three compacted with recorded tail", pattern: append(append([]bool{}, compactedThirtyThree...), false, false, false)},
		{name: "recorded prefix then thirty three compacted", pattern: recordedPrefixThenBeyond},
		{name: "interleaved thirty three compacted", pattern: interleavedBeyond},
	}
	for _, testCase := range cases {
		testCase := testCase
		t.Run(testCase.name, func(t *testing.T) {
			fixture := newAdmissionFixture(t)
			pod := gatedGPUPod("gpu-pod", "uid-compacted-matrix-"+strings.ReplaceAll(testCase.name, " ", "-"))
			kube := k8sfake.NewSimpleClientset(pod)
			_, expectedRequestID, _ := buildSelectiveTerminalLineage(t, fixture, pod, testCase.pattern)
			compacted, recorded, _ := lineagePatternSummary(testCase.pattern)
			succeeds := compacted <= maxCompactedCreateReplayRetries
			beforeControllerRevision := fixture.store.Revision()
			controller, client, err := runObservedLineageController(t, fixture, kube)
			if succeeds {
				if err != nil {
					t.Fatalf("ReconcileOnce: %v", err)
				}
				attempts, retries := expectedLineageAttempts(testCase.pattern, true)
				if got := len(client.requestIDs("reserve")); got != attempts {
					t.Fatalf("reserve attempts = %d, want %d", got, attempts)
				}
				recovered := 0
				if retries > 0 {
					recovered = 1
				}
				assertLineageReplayMetrics(t, controller, retries, recovered, 0)
				if fixture.store.Revision() != beforeControllerRevision+3 {
					t.Fatalf("revision after lineage recovery = %d, want %d", fixture.store.Revision(), beforeControllerRevision+3)
				}
				assertLineageConverged(t, fixture, kube, pod, recorded, expectedRequestID)
				return
			}

			if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("retry limit %d", maxCompactedCreateReplayRetries)) {
				t.Fatalf("ReconcileOnce error = %v, want compacted retry limit", err)
			}
			attempts, retries := expectedLineageAttempts(testCase.pattern, false)
			if got := len(client.requestIDs("reserve")); got != attempts {
				t.Fatalf("reserve attempts = %d, want %d", got, attempts)
			}
			assertLineageReplayMetrics(t, controller, retries, 0, 1)
			if fixture.store.Revision() != beforeControllerRevision {
				t.Fatalf("failed lineage recovery changed revision to %d, want %d", fixture.store.Revision(), beforeControllerRevision)
			}
			updated, getErr := kube.CoreV1().Pods("default").Get(context.Background(), pod.Name, metav1.GetOptions{})
			if getErr != nil {
				t.Fatal(getErr)
			}
			if !hasSchedulingGate(updated) || updated.Annotations[annotationLeaseID] != "" {
				t.Fatalf("pod after exhausted lineage = annotations %v gates %+v, want gate retained and no lease annotation", updated.Annotations, updated.Spec.SchedulingGates)
			}
			leases := fixtureLeases(fixture)
			live, terminal := countLiveAndTerminalLeases(leases)
			if len(leases) != recorded || live != 0 || terminal != recorded {
				t.Fatalf("leases after exhausted lineage = %+v (live=%d terminal=%d), want %d recorded terminal leases", leases, live, terminal, recorded)
			}

			restarted, restartedClient, restartedErr := runObservedLineageController(t, fixture, kube)
			if restartedErr == nil || !strings.Contains(restartedErr.Error(), fmt.Sprintf("retry limit %d", maxCompactedCreateReplayRetries)) {
				t.Fatalf("restarted ReconcileOnce error = %v, want compacted retry limit", restartedErr)
			}
			if got := len(restartedClient.requestIDs("reserve")); got != attempts {
				t.Fatalf("restarted reserve attempts = %d, want %d", got, attempts)
			}
			assertLineageReplayMetrics(t, restarted, retries, 0, 1)
			if fixture.store.Revision() != beforeControllerRevision {
				t.Fatalf("restarted failed recovery changed revision to %d, want %d", fixture.store.Revision(), beforeControllerRevision)
			}

			pruneAllLineageTombstones(t, fixture)
			afterPruneRevision := fixture.store.Revision()
			recoveredController, _, recoveredErr := runObservedLineageController(t, fixture, kube)
			if recoveredErr != nil {
				t.Fatalf("ReconcileOnce after tombstone retention: %v", recoveredErr)
			}
			if fixture.store.Revision() != afterPruneRevision+3 {
				t.Fatalf("revision after tombstone retention recovery = %d, want %d", fixture.store.Revision(), afterPruneRevision+3)
			}
			assertLineageConverged(t, fixture, kube, pod, recorded, "")
			if recoveredLive, _ := countLiveAndTerminalLeases(fixtureLeases(fixture)); recoveredLive != 1 {
				t.Fatalf("live leases after tombstone retention recovery = %d, want 1", recoveredLive)
			}
			if strings.Contains(gateMetricsText(t, recoveredController.registry), `outcome="exhausted"`) {
				t.Fatal("recovered controller unexpectedly reported exhausted replay metrics")
			}
		})
	}
}

func seededLineagePattern(seed uint32, length, threshold, denominator int) []bool {
	value := seed & 0x7fffffff
	pattern := make([]bool, length)
	for index := range pattern {
		value = (value*1103515245 + 12345) & 0x7fffffff
		pattern[index] = int(value%uint32(denominator)) < threshold
	}
	return pattern
}

func TestCompactedLineageDeterministicSeedSequences(t *testing.T) {
	cases := []struct {
		name    string
		pattern []bool
	}{
		{name: "seed one exact boundary", pattern: seededLineagePattern(1, 40, 7, 10)},
		{name: "seed two beyond boundary", pattern: seededLineagePattern(2, 40, 9, 10)},
		{name: "seed four recorded root beyond boundary", pattern: seededLineagePattern(4, 40, 9, 10)},
	}
	for _, testCase := range cases {
		testCase := testCase
		t.Run(testCase.name, func(t *testing.T) {
			fixture := newAdmissionFixture(t)
			pod := gatedGPUPod("gpu-pod", "uid-compacted-seed-"+strings.ReplaceAll(testCase.name, " ", "-"))
			kube := k8sfake.NewSimpleClientset(pod)
			_, expectedRequestID, _ := buildSelectiveTerminalLineage(t, fixture, pod, testCase.pattern)
			compacted, recorded, _ := lineagePatternSummary(testCase.pattern)
			beforeControllerRevision := fixture.store.Revision()
			controller, client, err := runObservedLineageController(t, fixture, kube)
			if compacted <= maxCompactedCreateReplayRetries {
				if err != nil {
					t.Fatalf("ReconcileOnce: %v", err)
				}
				attempts, retries := expectedLineageAttempts(testCase.pattern, true)
				if got := len(client.requestIDs("reserve")); got != attempts {
					t.Fatalf("reserve attempts = %d, want %d", got, attempts)
				}
				recovered := 0
				if retries > 0 {
					recovered = 1
				}
				assertLineageReplayMetrics(t, controller, retries, recovered, 0)
				if fixture.store.Revision() != beforeControllerRevision+3 {
					t.Fatalf("revision after seed recovery = %d, want %d", fixture.store.Revision(), beforeControllerRevision+3)
				}
				assertLineageConverged(t, fixture, kube, pod, recorded, expectedRequestID)
				return
			}
			if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("retry limit %d", maxCompactedCreateReplayRetries)) {
				t.Fatalf("ReconcileOnce error = %v, want compacted retry limit", err)
			}
			attempts, retries := expectedLineageAttempts(testCase.pattern, false)
			if got := len(client.requestIDs("reserve")); got != attempts {
				t.Fatalf("reserve attempts = %d, want %d", got, attempts)
			}
			assertLineageReplayMetrics(t, controller, retries, 0, 1)
			if fixture.store.Revision() != beforeControllerRevision {
				t.Fatalf("failed seed recovery changed revision to %d, want %d", fixture.store.Revision(), beforeControllerRevision)
			}
			pruneAllLineageTombstones(t, fixture)
			afterPruneRevision := fixture.store.Revision()
			if _, _, recoveredErr := runObservedLineageController(t, fixture, kube); recoveredErr != nil {
				t.Fatalf("ReconcileOnce after tombstone retention: %v", recoveredErr)
			}
			if fixture.store.Revision() != afterPruneRevision+3 {
				t.Fatalf("revision after seed tombstone recovery = %d, want %d", fixture.store.Revision(), afterPruneRevision+3)
			}
			assertLineageConverged(t, fixture, kube, pod, recorded, "")
		})
	}
}

func completeLineageLease(t *testing.T, fixture *admissionFixture, leaseID, podUID string, nowMillis int64) {
	t.Helper()
	*fixture.clock = nowMillis
	fixture.source.set([]model.Card{compactionLineageCard(nowMillis - 500)})
	observer, err := admissionclient.New(fixture.server.URL, "observer-token")
	if err != nil {
		t.Fatal(err)
	}
	evidence := lease.TerminalEvidence{
		PodGone:                true,
		DeviceReleased:         true,
		ObservedAtMillis:       nowMillis,
		PodGoneAtMillis:        nowMillis,
		DeviceReleasedAtMillis: nowMillis,
		LeaseID:                leaseID,
		PodUID:                 podUID,
		CardID:                 "card-a",
		Node:                   "node-a",
	}
	completed, err := observer.CompleteWithEvidence(context.Background(), leaseID, "complete-lineage-"+leaseID, evidence)
	if err != nil {
		t.Fatalf("CompleteWithEvidence for %q: %v", leaseID, err)
	}
	if completed.Lease.State != string(model.LeaseReleased) || completed.Lease.EndMillis != nowMillis {
		t.Fatalf("completed lease = %+v, want released at %d", completed.Lease, nowMillis)
	}
}

func resetLineagePod(t *testing.T, kube *k8sfake.Clientset, podName, resourceVersion string) {
	t.Helper()
	pod, err := kube.CoreV1().Pods("default").Get(context.Background(), podName, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	delete(pod.Annotations, annotationLeaseID)
	delete(pod.Annotations, annotationLeaseCardID)
	delete(pod.Annotations, annotationLeaseNode)
	pod.Spec.SchedulingGates = []corev1.PodSchedulingGate{{Name: schedulingGateName}}
	pod.ResourceVersion = resourceVersion
	if _, err := kube.CoreV1().Pods("default").Update(context.Background(), pod, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
}

func resetLineageAdmissionClock(t *testing.T, fixture *admissionFixture, nowMillis int64) {
	t.Helper()
	*fixture.clock = nowMillis
	fixture.source.set([]model.Card{compactionLineageCard(nowMillis - 500)})
}

func TestCompactedLineageSteppedRecoveryAcrossRestarts(t *testing.T) {
	fixture := newAdmissionFixture(t)
	pod := gatedGPUPod("gpu-pod", "uid-compacted-stepped")
	kube := k8sfake.NewSimpleClientset(pod)
	uid := string(pod.UID)
	pattern := make([]bool, 31)
	for index := range pattern {
		pattern[index] = true
	}
	_, expectedFirstRequestID, _ := buildSelectiveTerminalLineage(t, fixture, pod, pattern)

	controller, client, err := runObservedLineageController(t, fixture, kube)
	if err != nil {
		t.Fatalf("first ReconcileOnce: %v", err)
	}
	if got := len(client.requestIDs("reserve")); got != 32 {
		t.Fatalf("first reserve attempts = %d, want 32", got)
	}
	assertLineageReplayMetrics(t, controller, 31, 1, 0)
	first := assertLineageConverged(t, fixture, kube, pod, 0, expectedFirstRequestID)

	// Capture the current live lease, finalize it and compact its tombstone so
	// the lineage crosses the thirty-two compacted boundary.
	activeID := first.ID
	completeLineageLease(t, fixture, activeID, uid, 4100)
	if removed, err := fixture.store.Compact(4250); err != nil || removed != 1 {
		t.Fatalf("compact first recovered lease removed=%d err=%v, want 1", removed, err)
	}
	resetLineagePod(t, kube, pod.Name, "2")
	resetLineageAdmissionClock(t, fixture, 4300)

	secondController, secondClient, secondErr := runObservedLineageController(t, fixture, kube)
	if secondErr != nil {
		t.Fatalf("second ReconcileOnce at thirty-two compacted: %v", secondErr)
	}
	if got := len(secondClient.requestIDs("reserve")); got != 33 {
		t.Fatalf("second reserve attempts = %d, want 33", got)
	}
	assertLineageReplayMetrics(t, secondController, 32, 1, 0)
	expectedSecondRequestID := createRequestIDAfterTerminal(uid, "node-a", "card-a", activeID)
	second := assertLineageConverged(t, fixture, kube, pod, 0, expectedSecondRequestID)

	// Finalize and compact the second recovered lease, crossing to thirty-three
	// consecutive compacted tombstones.
	completeLineageLease(t, fixture, second.ID, uid, 4400)
	if removed, err := fixture.store.Compact(4500); err != nil || removed != 1 {
		t.Fatalf("compact second recovered lease removed=%d err=%v, want 1", removed, err)
	}
	revisionBeforeExhaustion := fixture.store.Revision()
	resetLineagePod(t, kube, pod.Name, "3")
	resetLineageAdmissionClock(t, fixture, 4600)

	thirdController, thirdClient, thirdErr := runObservedLineageController(t, fixture, kube)
	if thirdErr == nil || !strings.Contains(thirdErr.Error(), fmt.Sprintf("retry limit %d", maxCompactedCreateReplayRetries)) {
		t.Fatalf("third ReconcileOnce error = %v, want compacted retry limit", thirdErr)
	}
	if got := len(thirdClient.requestIDs("reserve")); got != 33 {
		t.Fatalf("third reserve attempts = %d, want 33", got)
	}
	assertLineageReplayMetrics(t, thirdController, 32, 0, 1)
	if fixture.store.Revision() != revisionBeforeExhaustion {
		t.Fatalf("exhausted recovery changed revision to %d, want %d", fixture.store.Revision(), revisionBeforeExhaustion)
	}
	updated, getErr := kube.CoreV1().Pods("default").Get(context.Background(), pod.Name, metav1.GetOptions{})
	if getErr != nil {
		t.Fatal(getErr)
	}
	if !hasSchedulingGate(updated) || updated.Annotations[annotationLeaseID] != "" {
		t.Fatalf("pod after exhaustion = annotations %v gates %+v, want gate retained and no annotation", updated.Annotations, updated.Spec.SchedulingGates)
	}
	if leases := fixtureLeases(fixture); len(leases) != 0 {
		t.Fatalf("leases after exhaustion = %+v, want none live or recorded", leases)
	}

	pruneAllLineageTombstones(t, fixture)
	afterPruneRevision := fixture.store.Revision()
	fourthController, _, fourthErr := runObservedLineageController(t, fixture, kube)
	if fourthErr != nil {
		t.Fatalf("fourth ReconcileOnce after tombstone prune: %v", fourthErr)
	}
	if fixture.store.Revision() != afterPruneRevision+3 {
		t.Fatalf("revision after tombstone prune recovery = %d, want %d", fixture.store.Revision(), afterPruneRevision+3)
	}
	if strings.Contains(gateMetricsText(t, fourthController.registry), `outcome="exhausted"`) {
		t.Fatal("fourth controller unexpectedly reported exhausted replay metrics")
	}
	third := assertLineageConverged(t, fixture, kube, pod, 0, createRequestID(uid, "node-a", "card-a"))
	if third.State != model.LeaseActive {
		t.Fatalf("third recovered lease = %+v, want active", third)
	}
}
