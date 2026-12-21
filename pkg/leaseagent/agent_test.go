package leaseagent

import (
	"strings"
	"sync"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func newAgent(t *testing.T, policy Policy) *Agent {
	t.Helper()
	agent, err := New(policy)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return agent
}

func activeLease(id, uid string) model.Lease {
	return model.Lease{
		ID: id, PodID: "ns/pod", PodUID: uid,
		Placement: model.Placement{Node: "node-a", CardID: "card-a"},
		State:     model.LeaseActive,
	}
}

func TestPolicyValidation(t *testing.T) {
	if _, err := New(Policy{HeartbeatIntervalMillis: -1}); err == nil {
		t.Fatal("negative heartbeat interval accepted")
	}
	if _, err := New(Policy{RetryBaseMillis: 100, RetryMaxMillis: 50}); err == nil {
		t.Fatal("retry base above max accepted")
	}
	a := newAgent(t, Policy{})
	if a.policy.HeartbeatIntervalMillis != DefaultHeartbeatIntervalMillis ||
		a.policy.MissingGraceMillis != DefaultMissingGraceMillis {
		t.Fatalf("defaults not applied: %+v", a.policy)
	}
}

func TestRunningHeartbeatCadenceAndIdempotency(t *testing.T) {
	a := newAgent(t, Policy{HeartbeatIntervalMillis: 30_000})
	leases := []model.Lease{activeLease("lease-1", "uid-1")}
	pods := []PodObservation{{UID: "uid-1", Phase: PodRunning}}

	actions := a.Plan(1_000, leases, pods)
	if len(actions) != 1 || actions[0].Kind != ActionHeartbeat || actions[0].LeaseID != "lease-1" {
		t.Fatalf("first plan = %+v, want heartbeat", actions)
	}
	first := actions[0]
	if len(first.RequestID) > 128 || strings.ContainsAny(first.RequestID, " \n\r\t") {
		t.Fatalf("invalid request id %q", first.RequestID)
	}
	again := a.Plan(1_000, leases, pods)
	if len(again) != 1 || again[0] != first {
		t.Fatalf("unresolved repeated plan = %+v, want same action %+v", again, first)
	}
	if delay := a.Resolve(1_000, first, nil); delay != 0 {
		t.Fatalf("resolve success delay = %d, want 0", delay)
	}
	if got := a.Plan(1_000, leases, pods); len(got) != 0 {
		t.Fatalf("plan immediately after heartbeat = %+v, want none", got)
	}
	leases[0].LastActiveMillis = 1_000
	if got := a.Plan(30_999, leases, pods); len(got) != 0 {
		t.Fatalf("plan before interval elapsed = %+v, want none", got)
	}
	got := a.Plan(31_000, leases, pods)
	if len(got) != 1 || got[0].Kind != ActionHeartbeat || got[0].RequestID == first.RequestID {
		t.Fatalf("plan after interval = %+v, want new heartbeat id", got)
	}
}

func TestTerminalActionsAndBackoff(t *testing.T) {
	a := newAgent(t, Policy{HeartbeatIntervalMillis: 10_000, RetryBaseMillis: 1_000, RetryMaxMillis: 4_000})
	leases := []model.Lease{activeLease("lease-1", "uid-1")}
	pods := []PodObservation{{UID: "uid-1", Phase: PodSucceeded}}

	actions := a.Plan(100, leases, pods)
	if len(actions) != 1 || actions[0].Kind != ActionComplete || actions[0].Reason != "pod_succeeded" {
		t.Fatalf("plan = %+v, want complete", actions)
	}
	first := actions[0]
	if delay := a.Resolve(100, first, errTest); delay != 1_000 {
		t.Fatalf("first retry delay = %d, want 1000", delay)
	}
	if got := a.Plan(500, leases, pods); len(got) != 0 {
		t.Fatalf("plan during backoff = %+v, want none", got)
	}
	got := a.Plan(1_100, leases, pods)
	if len(got) != 1 || got[0] != first {
		t.Fatalf("retry at 1100 = %+v, want same action %+v", got, first)
	}
	if delay := a.Resolve(1_100, got[0], errTest); delay != 2_000 {
		t.Fatalf("second retry delay = %d, want 2000", delay)
	}
	if got := a.Plan(2_000, leases, pods); len(got) != 0 {
		t.Fatalf("plan before second retry = %+v, want none", got)
	}
	if got := a.Plan(3_100, leases, pods); len(got) != 1 || got[0] != first {
		t.Fatalf("third attempt = %+v, want same action", got)
	}
	if delay := a.Resolve(3_100, first, nil); delay != 0 {
		t.Fatalf("successful resolve delay = %d, want 0", delay)
	}
	terminal := []model.Lease{func() model.Lease {
		l := activeLease("lease-1", "uid-1")
		l.State = model.LeaseReleased
		return l
	}()}
	if got := a.Plan(3_200, terminal, pods); len(got) != 0 {
		t.Fatalf("terminal lease plan = %+v, want none", got)
	}
}

func TestPendingLeaseSucceededAborts(t *testing.T) {
	a := newAgent(t, Policy{})
	lease := activeLease("lease-1", "uid-1")
	lease.State = model.LeasePending
	actions := a.Plan(10, []model.Lease{lease}, []PodObservation{{UID: "uid-1", Phase: PodSucceeded}})
	if len(actions) != 1 || actions[0].Kind != ActionAbort || actions[0].Reason != "pod_succeeded_pending" {
		t.Fatalf("plan = %+v, want abort for pending lease", actions)
	}
}

func TestFailedDeletingAndUnknownPodStates(t *testing.T) {
	a := newAgent(t, Policy{})
	lease := activeLease("lease-1", "uid-1")
	for _, tc := range []struct {
		name   string
		pod    PodObservation
		kind   ActionKind
		reason string
	}{
		{"failed", PodObservation{UID: "uid-1", Phase: PodFailed}, ActionAbort, "pod_failed"},
		{"deleting", PodObservation{UID: "uid-1", Phase: PodRunning, Deleting: true}, ActionAbort, "pod_deleting"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			actions := a.Plan(10, []model.Lease{lease}, []PodObservation{tc.pod})
			if len(actions) != 1 || actions[0].Kind != tc.kind || actions[0].Reason != tc.reason {
				t.Fatalf("plan = %+v, want %s/%s", actions, tc.kind, tc.reason)
			}
		})
	}
	for _, phase := range []PodPhase{PodPending, PodUnknown, ""} {
		if got := a.Plan(20, []model.Lease{lease}, []PodObservation{{UID: "uid-1", Phase: phase}}); len(got) != 0 {
			t.Fatalf("phase %q plan = %+v, want none", phase, got)
		}
	}
}

func TestMissingGraceAndRecreatedPodIdentity(t *testing.T) {
	a := newAgent(t, Policy{MissingGraceMillis: 1_000, HeartbeatIntervalMillis: 10_000})
	lease := activeLease("lease-1", "uid-old")
	leases := []model.Lease{lease}
	// The recreated pod has the same name but a different UID and must not be
	// used to complete or heartbeat the predecessor lease.
	newPod := []PodObservation{{Namespace: "ns", Name: "pod", UID: "uid-new", Phase: PodRunning}}
	if got := a.Plan(0, leases, newPod); len(got) != 0 {
		t.Fatalf("first missing observation = %+v, want none during grace", got)
	}
	if got := a.Plan(999, leases, newPod); len(got) != 0 {
		t.Fatalf("within grace = %+v, want none", got)
	}
	got := a.Plan(1_000, leases, newPod)
	if len(got) != 1 || got[0].Kind != ActionAbort || got[0].Reason != "pod_missing" {
		t.Fatalf("after grace = %+v, want abort pod_missing", got)
	}
	a.Resolve(1_000, got[0], nil)

	a2 := newAgent(t, Policy{MissingGraceMillis: 1_000})
	if got := a2.Plan(0, leases, nil); len(got) != 0 {
		t.Fatalf("missing start = %+v", got)
	}
	if got := a2.Plan(500, leases, []PodObservation{{UID: "uid-old", Phase: PodRunning}}); len(got) != 1 {
		t.Fatalf("pod returned = %+v, want heartbeat", got)
	}
	// Returning pod resets the missing timer: a later short gap must not abort.
	if got := a2.Plan(1_000, leases, nil); len(got) != 0 {
		t.Fatalf("second missing start = %+v, want none", got)
	}
	if got := a2.Plan(1_500, leases, nil); len(got) != 0 {
		t.Fatalf("second gap within grace = %+v, want none", got)
	}
}

func TestLegacyLeaseWithoutPodUIDIsLeftAlone(t *testing.T) {
	a := newAgent(t, Policy{MissingGraceMillis: 100})
	lease := activeLease("lease-old", "")
	lease.PodID = "ns/legacy"
	pods := []PodObservation{{Namespace: "ns", Name: "legacy", UID: "uid-1", Phase: PodSucceeded}}
	if got := a.Plan(0, []model.Lease{lease}, pods); len(got) != 0 {
		t.Fatalf("legacy lease plan = %+v, want none", got)
	}
	if got := a.Plan(10_000, []model.Lease{lease}, nil); len(got) != 0 {
		t.Fatalf("missing legacy lease plan = %+v, want none", got)
	}
}

func TestDuplicateObservationsAreStable(t *testing.T) {
	a := newAgent(t, Policy{})
	leases := []model.Lease{activeLease("lease-1", "uid-1")}
	pods := []PodObservation{
		{UID: "uid-1", Phase: PodFailed},
		{UID: "uid-1", Phase: PodRunning},
	}
	got := a.Plan(10, leases, pods)
	if len(got) != 1 || got[0].Kind != ActionAbort {
		t.Fatalf("duplicate observations plan = %+v, want stable first observation abort", got)
	}
}

func TestStrictEvidenceBlocksDeviceBoundUntilObserverReleases(t *testing.T) {
	a := newAgent(t, Policy{RequireTerminalEvidence: true})
	bound := activeLease("lease-1", "uid-1")
	bound.DeviceID = "node-a/gpu-0"
	bound.ClaimID = "ns/claim"
	bound.ClaimUID = "claim-uid"
	pods := []PodObservation{{UID: "uid-1", Phase: PodSucceeded}}

	got := a.Plan(100, []model.Lease{bound}, pods)
	if len(got) != 1 || got[0].Kind != ActionComplete || got[0].BlockedReason != ReasonDeviceReleaseUnconfirmed || got[0].Evidence != nil {
		t.Fatalf("strict blocked plan = %+v, want complete blocked without evidence", got)
	}
	if again := a.Plan(200, []model.Lease{bound}, pods); len(again) != 1 ||
		again[0].BlockedReason != ReasonDeviceReleaseUnconfirmed || again[0].Evidence != nil {
		t.Fatalf("repeated blocked plan = %+v, want pending blocked action", again)
	}
	released := false
	a.SetDeviceReleaseObserver(func(l model.Lease) bool {
		return released && l.ID == "lease-1"
	})
	if still := a.Plan(300, []model.Lease{bound}, pods); len(still) != 1 || still[0].BlockedReason != ReasonDeviceReleaseUnconfirmed {
		t.Fatalf("observer false plan = %+v, want blocked", still)
	}
	released = true
	ready := a.Plan(400, []model.Lease{bound}, pods)
	if len(ready) != 1 || ready[0].Kind != ActionComplete || ready[0].BlockedReason != "" || ready[0].Evidence == nil {
		t.Fatalf("observer true plan = %+v, want executable complete with evidence", ready)
	}
	evidence := ready[0].Evidence
	if !evidence.PodGone || !evidence.DeviceReleased || evidence.ObservedAtMillis != 400 {
		t.Fatalf("evidence = %+v, want PodGone+DeviceReleased observed at 400", evidence)
	}
	a.Resolve(400, ready[0], nil)
	terminal := bound
	terminal.State = model.LeaseReleased
	if after := a.Plan(500, []model.Lease{terminal}, pods); len(after) != 0 {
		t.Fatalf("terminal lease plan = %+v, want none", after)
	}
}

func TestStrictEvidenceUnboundLeaseCompletesWithBothFacts(t *testing.T) {
	a := newAgent(t, Policy{RequireTerminalEvidence: true})
	lease := activeLease("lease-1", "uid-1")
	actions := a.Plan(100, []model.Lease{lease}, []PodObservation{{UID: "uid-1", Phase: PodSucceeded}})
	if len(actions) != 1 || actions[0].Kind != ActionComplete || actions[0].BlockedReason != "" || actions[0].Evidence == nil {
		t.Fatalf("unbound plan = %+v, want complete with evidence", actions)
	}
	ev := actions[0].Evidence
	if !ev.PodGone || !ev.DeviceReleased || ev.ObservedAtMillis != 100 {
		t.Fatalf("unbound evidence = %+v", ev)
	}
}

func TestStrictEvidenceMissingPodAndDeviceBound(t *testing.T) {
	pods := []PodObservation{}
	release := newAgent(t, Policy{RequireTerminalEvidence: true, MissingGraceMillis: 1_000})
	unbound := activeLease("lease-gone", "uid-gone")
	if got := release.Plan(0, []model.Lease{unbound}, pods); len(got) != 0 {
		t.Fatalf("missing pod before grace = %+v, want none", got)
	}
	got := release.Plan(1_000, []model.Lease{unbound}, pods)
	if len(got) != 1 || got[0].Kind != ActionAbort || got[0].Reason != "pod_missing" || got[0].Evidence == nil ||
		!got[0].Evidence.PodGone || !got[0].Evidence.DeviceReleased || got[0].Evidence.ObservedAtMillis != 1_000 {
		t.Fatalf("missing pod after grace = %+v, want abort with both evidence facts", got)
	}

	blocked := newAgent(t, Policy{RequireTerminalEvidence: true, MissingGraceMillis: 1_000})
	bound := activeLease("lease-bound", "uid-bound")
	bound.DeviceID = "node-a/gpu-0"
	if first := blocked.Plan(0, []model.Lease{bound}, pods); len(first) != 0 {
		t.Fatalf("bound missing before grace = %+v, want none", first)
	}
	blockedPlan := blocked.Plan(1_000, []model.Lease{bound}, pods)
	if len(blockedPlan) != 1 || blockedPlan[0].Kind != ActionAbort || blockedPlan[0].BlockedReason != ReasonDeviceReleaseUnconfirmed ||
		blockedPlan[0].Evidence != nil {
		t.Fatalf("bound missing after grace = %+v, want blocked abort", blockedPlan)
	}
}

func TestStrictEvidencePendingAbortKeepsLegacyPath(t *testing.T) {
	a := newAgent(t, Policy{RequireTerminalEvidence: true})
	pending := activeLease("lease-pending", "uid-pending")
	pending.State = model.LeasePending
	pending.DeviceID = "node-a/gpu-0"
	pending.ClaimID = "ns/claim"
	got := a.Plan(100, []model.Lease{pending}, []PodObservation{{UID: "uid-pending", Phase: PodFailed}})
	if len(got) != 1 || got[0].Kind != ActionAbort || got[0].Reason != "pod_failed" ||
		got[0].BlockedReason != "" || got[0].Evidence != nil {
		t.Fatalf("strict pending abort = %+v, want legacy abort without evidence/block", got)
	}
}

func TestLegacyEvidenceModePreservesActions(t *testing.T) {
	a := newAgent(t, Policy{})
	bound := activeLease("lease-1", "uid-1")
	bound.DeviceID = "node-a/gpu-0"
	bound.ClaimID = "ns/claim"
	a.SetDeviceReleaseObserver(func(model.Lease) bool { return true })
	actions := a.Plan(100, []model.Lease{bound}, []PodObservation{{UID: "uid-1", Phase: PodSucceeded}})
	if len(actions) != 1 || actions[0].Kind != ActionComplete || actions[0].Reason != "pod_succeeded" ||
		actions[0].BlockedReason != "" || actions[0].Evidence != nil {
		t.Fatalf("legacy plan = %+v, want unchanged request-only complete", actions)
	}
}

func TestConcurrentPlanResolve(t *testing.T) {
	a := newAgent(t, Policy{HeartbeatIntervalMillis: 1_000})
	leases := []model.Lease{activeLease("lease-1", "uid-1")}
	pods := []PodObservation{{UID: "uid-1", Phase: PodRunning}}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(offset int64) {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				now := int64(j)*1_000 + offset
				for _, action := range a.Plan(now, leases, pods) {
					a.Resolve(now, action, nil)
				}
			}
		}(int64(i))
	}
	wg.Wait()
}

var errTest = testError("transient")

type testError string

func (e testError) Error() string { return string(e) }
