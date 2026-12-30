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
		a.policy.MissingGraceMillis != DefaultMissingGraceMillis ||
		a.policy.EvidenceMaxAgeMillis != DefaultEvidenceMaxAgeMillis {
		t.Fatalf("defaults not applied: %+v", a.policy)
	}
	if _, err := New(Policy{EvidenceMaxAgeMillis: -1}); err == nil {
		t.Fatal("negative evidence max age accepted")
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

func TestFailedAndUnknownPodStates(t *testing.T) {
	a := newAgent(t, Policy{})
	lease := activeLease("lease-1", "uid-1")
	actions := a.Plan(10, []model.Lease{lease}, []PodObservation{{UID: "uid-1", Phase: PodFailed}})
	if len(actions) != 1 || actions[0].Kind != ActionAbort || actions[0].Reason != "pod_failed" {
		t.Fatalf("plan = %+v, want abort pod_failed", actions)
	}
	for _, phase := range []PodPhase{PodPending, PodUnknown, ""} {
		if got := a.Plan(20, []model.Lease{lease}, []PodObservation{{UID: "uid-1", Phase: phase}}); len(got) != 0 {
			t.Fatalf("phase %q plan = %+v, want none", phase, got)
		}
	}
}

func TestRunningDeletingPodIsNotPodGone(t *testing.T) {
	a := newAgent(t, Policy{RequireTerminalEvidence: true, HeartbeatIntervalMillis: 1_000})
	lease := activeLease("lease-1", "uid-1")
	source := NewStaticDeviceReleaseSource()
	source.SetRelease("lease-1", 1_000)
	a.SetDeviceReleaseSource(source)

	terminating := PodObservation{UID: "uid-1", Phase: PodRunning, Deleting: true}
	for _, now := range []int64{1_000, 5_000, 9_000} {
		actions := a.Plan(now, []model.Lease{lease}, []PodObservation{terminating})
		for _, action := range actions {
			if action.Kind != ActionHeartbeat || action.Evidence != nil || action.BlockedReason != "" {
				t.Fatalf("terminating pod at %d planned %+v, want no terminal action", now, action)
			}
		}
		if goneAt := a.podGoneAt[lease.ID]; goneAt != 0 {
			t.Fatalf("terminating pod recorded pod-gone at %d, want none", goneAt)
		}
		for _, action := range actions {
			a.Resolve(now, action, nil)
		}
	}

	for _, testCase := range []struct {
		name   string
		phase  PodPhase
		kind   ActionKind
		reason string
	}{
		{"succeeded", PodSucceeded, ActionComplete, "pod_succeeded"},
		{"failed", PodFailed, ActionAbort, "pod_failed"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			agent := newAgent(t, Policy{RequireTerminalEvidence: true})
			release := NewStaticDeviceReleaseSource()
			release.SetRelease("lease-1", 100)
			agent.SetDeviceReleaseSource(release)
			actions := agent.Plan(100, []model.Lease{lease}, []PodObservation{{UID: "uid-1", Phase: testCase.phase, Deleting: true}})
			if len(actions) != 1 || actions[0].Kind != testCase.kind || actions[0].Reason != testCase.reason ||
				actions[0].BlockedReason != "" || actions[0].Evidence == nil ||
				!actions[0].Evidence.PodGone || !actions[0].Evidence.DeviceReleased ||
				actions[0].Evidence.PodGoneAtMillis != 100 || actions[0].Evidence.DeviceReleasedAtMillis != 100 {
				t.Fatalf("terminal deleting pod plan = %+v, want %s with evidence", actions, testCase.kind)
			}
		})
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
	if !evidence.PodGone || !evidence.DeviceReleased || evidence.ObservedAtMillis != 400 ||
		evidence.PodGoneAtMillis != 100 || evidence.DeviceReleasedAtMillis != 400 {
		t.Fatalf("evidence = %+v, want PodGone at 100 and DeviceReleased at 400", evidence)
	}
	a.Resolve(400, ready[0], nil)
	terminal := bound
	terminal.State = model.LeaseReleased
	if after := a.Plan(500, []model.Lease{terminal}, pods); len(after) != 0 {
		t.Fatalf("terminal lease plan = %+v, want none", after)
	}
}

func TestStrictEvidenceActiveLeaseRequiresIndependentDeviceRelease(t *testing.T) {
	a := newAgent(t, Policy{RequireTerminalEvidence: true})
	lease := activeLease("lease-1", "uid-1")
	pods := []PodObservation{{UID: "uid-1", Phase: PodSucceeded}}

	blocked := a.Plan(100, []model.Lease{lease}, pods)
	if len(blocked) != 1 || blocked[0].Kind != ActionComplete ||
		blocked[0].BlockedReason != ReasonDeviceReleaseUnconfirmed || blocked[0].Evidence != nil {
		t.Fatalf("device-less active plan without source = %+v, want blocked complete without evidence", blocked)
	}
	source := NewStaticDeviceReleaseSource()
	a.SetDeviceReleaseSource(source)
	if still := a.Plan(150, []model.Lease{lease}, pods); len(still) != 1 ||
		still[0].BlockedReason != ReasonDeviceReleaseUnconfirmed || still[0].Evidence != nil {
		t.Fatalf("plan while source silent = %+v, want blocked", still)
	}
	source.SetRelease("lease-1", 0)
	ready := a.Plan(200, []model.Lease{lease}, pods)
	if len(ready) != 1 || ready[0].Kind != ActionComplete || ready[0].BlockedReason != "" || ready[0].Evidence == nil {
		t.Fatalf("released active plan = %+v, want executable complete with evidence", ready)
	}
	evidence := ready[0].Evidence
	if !evidence.PodGone || !evidence.DeviceReleased || evidence.ObservedAtMillis != 200 ||
		evidence.PodGoneAtMillis != 100 || evidence.DeviceReleasedAtMillis != 200 ||
		evidence.LeaseID != "lease-1" || evidence.PodUID != "uid-1" ||
		evidence.CardID != "card-a" || evidence.Node != "node-a" || evidence.Reason != "pod_succeeded" {
		t.Fatalf("evidence = %+v, want complete matching identity", evidence)
	}
	again := a.Plan(250, []model.Lease{lease}, pods)
	if len(again) != 1 || again[0] != ready[0] {
		t.Fatalf("repeated plan = %+v, want identical pending action %+v", again, ready[0])
	}
	a.Resolve(250, ready[0], nil)
	terminal := lease
	terminal.State = model.LeaseReleased
	if after := a.Plan(300, []model.Lease{terminal}, pods); len(after) != 0 {
		t.Fatalf("terminal lease plan = %+v, want none", after)
	}
}

func TestStrictEvidenceMissingPodAndDeviceBound(t *testing.T) {
	pods := []PodObservation{}
	release := newAgent(t, Policy{RequireTerminalEvidence: true, MissingGraceMillis: 1_000})
	source := NewStaticDeviceReleaseSource()
	release.SetDeviceReleaseSource(source)
	unbound := activeLease("lease-gone", "uid-gone")
	if got := release.Plan(0, []model.Lease{unbound}, pods); len(got) != 0 {
		t.Fatalf("missing pod before grace = %+v, want none", got)
	}
	blockedPlan := release.Plan(1_000, []model.Lease{unbound}, pods)
	if len(blockedPlan) != 1 || blockedPlan[0].Kind != ActionAbort || blockedPlan[0].Reason != "pod_missing" ||
		blockedPlan[0].BlockedReason != ReasonDeviceReleaseUnconfirmed || blockedPlan[0].Evidence != nil {
		t.Fatalf("missing pod without independent release = %+v, want blocked abort without evidence", blockedPlan)
	}
	source.SetRelease("lease-gone", 0)
	got := release.Plan(1_500, []model.Lease{unbound}, pods)
	if len(got) != 1 || got[0].Kind != ActionAbort || got[0].Reason != "pod_missing" || got[0].Evidence == nil ||
		!got[0].Evidence.PodGone || !got[0].Evidence.DeviceReleased || got[0].Evidence.ObservedAtMillis != 1_500 ||
		got[0].Evidence.PodGoneAtMillis != 1_000 || got[0].Evidence.DeviceReleasedAtMillis != 1_500 {
		t.Fatalf("missing pod after independent release = %+v, want abort with both evidence facts", got)
	}

	blocked := newAgent(t, Policy{RequireTerminalEvidence: true, MissingGraceMillis: 1_000})
	blocked.SetDeviceReleaseSource(NewStaticDeviceReleaseSource())
	bound := activeLease("lease-bound", "uid-bound")
	bound.DeviceID = "node-a/gpu-0"
	if first := blocked.Plan(0, []model.Lease{bound}, pods); len(first) != 0 {
		t.Fatalf("bound missing before grace = %+v, want none", first)
	}
	boundPlan := blocked.Plan(1_000, []model.Lease{bound}, pods)
	if len(boundPlan) != 1 || boundPlan[0].Kind != ActionAbort || boundPlan[0].BlockedReason != ReasonDeviceReleaseUnconfirmed ||
		boundPlan[0].Evidence != nil {
		t.Fatalf("bound missing after grace = %+v, want blocked abort", boundPlan)
	}
}

func TestStrictEvidenceBoundPendingRequiresIndependentRelease(t *testing.T) {
	a := newAgent(t, Policy{RequireTerminalEvidence: true})
	source := NewStaticDeviceReleaseSource()
	a.SetDeviceReleaseSource(source)
	pending := activeLease("lease-pending", "uid-pending")
	pending.State = model.LeasePending
	pending.DeviceID = "node-a/gpu-0"
	pending.ClaimID = "ns/claim"
	pods := []PodObservation{{UID: "uid-pending", Phase: PodFailed}}

	blocked := a.Plan(100, []model.Lease{pending}, pods)
	if len(blocked) != 1 || blocked[0].Kind != ActionAbort || blocked[0].Reason != "pod_failed" ||
		blocked[0].BlockedReason != ReasonDeviceReleaseUnconfirmed || blocked[0].Evidence != nil {
		t.Fatalf("strict bound pending abort without release = %+v, want blocked", blocked)
	}
	source.SetRelease("lease-pending", 150)
	ready := a.Plan(200, []model.Lease{pending}, pods)
	if len(ready) != 1 || ready[0].Kind != ActionAbort || ready[0].BlockedReason != "" || ready[0].Evidence == nil {
		t.Fatalf("strict bound pending abort with release = %+v, want evidence", ready)
	}
	ev := ready[0].Evidence
	if ev.LeaseID != "lease-pending" || ev.PodUID != "uid-pending" || ev.CardID != "card-a" ||
		ev.Node != "node-a" || ev.DeviceID != "node-a/gpu-0" || ev.ObservedAtMillis != 150 ||
		ev.PodGoneAtMillis != 100 || ev.DeviceReleasedAtMillis != 150 ||
		!ev.PodGone || !ev.DeviceReleased {
		t.Fatalf("bound pending evidence = %+v", ev)
	}

	// A legacy unbound pending lease without a bound pod identity is left alone.
	legacy := activeLease("lease-legacy-pending", "")
	legacy.State = model.LeasePending
	legacy.PodID = "ns/legacy-pending"
	if got := a.Plan(250, []model.Lease{legacy}, nil); len(got) != 0 {
		t.Fatalf("legacy unbound pending plan = %+v, want none", got)
	}
}

func TestStrictEvidenceDeferTerminalEvidenceLeavesObserverActions(t *testing.T) {
	a := newAgent(t, Policy{RequireTerminalEvidence: true, DeferTerminalEvidence: true})
	a.SetDeviceReleaseSource(funcSource(func(model.Lease) bool { return true }))
	active := activeLease("lease-1", "uid-1")
	active.DeviceID = "node-a/gpu-0"
	if got := a.Plan(100, []model.Lease{active}, []PodObservation{{UID: "uid-1", Phase: PodSucceeded}}); len(got) != 0 {
		t.Fatalf("deferred owner terminal plan = %+v, want none", got)
	}
	pending := activeLease("lease-pending", "uid-pending")
	pending.State = model.LeasePending
	if got := a.Plan(100, []model.Lease{pending}, []PodObservation{{UID: "uid-pending", Phase: PodFailed}}); len(got) != 0 {
		t.Fatalf("deferred owner pending plan = %+v, want none", got)
	}
	running := a.Plan(200, []model.Lease{active}, []PodObservation{{UID: "uid-1", Phase: PodRunning}})
	if len(running) != 1 || running[0].Kind != ActionHeartbeat {
		t.Fatalf("deferred owner heartbeat plan = %+v, want heartbeat", running)
	}
}

func TestStrictEvidenceRejectsStaleOrInvalidDeviceReleaseObservation(t *testing.T) {
	lease := activeLease("lease-1", "uid-1")
	lease.StartMillis = 100
	lease.ActivationMillis = 200
	pods := []PodObservation{{UID: "uid-1", Phase: PodSucceeded}}

	cases := []struct {
		name     string
		now      int64
		observed int64
		maxAge   int64
		wantOK   bool
	}{
		{name: "before pod gone", now: 300, observed: 249, maxAge: 1000, wantOK: false},
		{name: "future observation", now: 300, observed: 350, maxAge: 1000, wantOK: false},
		{name: "stale observation", now: 400, observed: 250, maxAge: 100, wantOK: false},
		{name: "exact pod gone", now: 300, observed: 250, maxAge: 1000, wantOK: true},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			a := newAgent(t, Policy{RequireTerminalEvidence: true, EvidenceMaxAgeMillis: testCase.maxAge})
			// First observe Pod-gone at 250 while the release source is silent.
			if first := a.Plan(250, []model.Lease{lease}, pods); len(first) != 1 ||
				first[0].BlockedReason != ReasonDeviceReleaseUnconfirmed || first[0].Evidence != nil {
				t.Fatalf("initial pod-gone plan = %+v, want blocked", first)
			}
			source := NewStaticDeviceReleaseSource()
			source.SetRelease("lease-1", testCase.observed)
			a.SetDeviceReleaseSource(source)
			got := a.Plan(testCase.now, []model.Lease{lease}, pods)
			if len(got) != 1 {
				t.Fatalf("plan = %+v, want one action", got)
			}
			if testCase.wantOK {
				if got[0].BlockedReason != "" || got[0].Evidence == nil ||
					got[0].Evidence.ObservedAtMillis != testCase.observed ||
					got[0].Evidence.PodGoneAtMillis != 250 ||
					got[0].Evidence.DeviceReleasedAtMillis != testCase.observed {
					t.Fatalf("plan = %+v, want released evidence at %d", got, testCase.observed)
				}
			} else if got[0].BlockedReason != ReasonDeviceReleaseUnconfirmed || got[0].Evidence != nil {
				t.Fatalf("plan = %+v, want blocked evidence", got)
			}
		})
	}

	a := newAgent(t, Policy{RequireTerminalEvidence: true})
	if first := a.Plan(250, []model.Lease{lease}, pods); len(first) != 1 ||
		first[0].BlockedReason != ReasonDeviceReleaseUnconfirmed {
		t.Fatalf("pod-gone record plan = %+v, want blocked", first)
	}
	// A later device-release observation must be at or after the tracked
	// Pod-gone instant, not merely at or after lease activation.
	source := NewStaticDeviceReleaseSource()
	source.SetRelease("lease-1", 260)
	a.SetDeviceReleaseSource(source)
	if ready := a.Plan(300, []model.Lease{lease}, pods); len(ready) != 1 ||
		ready[0].Evidence == nil || ready[0].Evidence.PodGoneAtMillis != 250 ||
		ready[0].Evidence.DeviceReleasedAtMillis != 260 {
		t.Fatalf("tracked pod-gone evidence plan = %+v, want pod gone 250 and release 260", ready)
	}

	errorAgent := newAgent(t, Policy{RequireTerminalEvidence: true})
	errorAgent.SetDeviceReleaseSource(errorSource{})
	if got := errorAgent.Plan(300, []model.Lease{lease}, pods); len(got) != 1 ||
		got[0].BlockedReason != ReasonDeviceReleaseUnconfirmed || got[0].Evidence != nil {
		t.Fatalf("source error plan = %+v, want blocked", got)
	}
}

func TestStrictEvidenceRefreshesStalePendingObservation(t *testing.T) {
	a := newAgent(t, Policy{
		RequireTerminalEvidence: true, EvidenceMaxAgeMillis: 100,
		RetryBaseMillis: 50, RetryMaxMillis: 50,
	})
	lease := activeLease("lease-1", "uid-1")
	pods := []PodObservation{{UID: "uid-1", Phase: PodSucceeded}}
	source := NewStaticDeviceReleaseSource()
	a.SetDeviceReleaseSource(source)

	if observed := a.Plan(150, []model.Lease{lease}, pods); len(observed) != 1 ||
		observed[0].BlockedReason != ReasonDeviceReleaseUnconfirmed {
		t.Fatalf("initial pod-gone plan = %+v, want blocked", observed)
	}
	source.SetRelease("lease-1", 200)
	first := a.Plan(300, []model.Lease{lease}, pods)
	if len(first) != 1 || first[0].Evidence == nil ||
		first[0].Evidence.PodGoneAtMillis != 150 ||
		first[0].Evidence.DeviceReleasedAtMillis != 200 {
		t.Fatalf("first plan = %+v, want fresh evidence at 200", first)
	}
	a.Resolve(300, first[0], errTest)
	stale := a.Plan(350, []model.Lease{lease}, pods)
	if len(stale) != 1 || stale[0].BlockedReason != ReasonDeviceReleaseUnconfirmed || stale[0].Evidence != nil {
		t.Fatalf("stale retry plan = %+v, want blocked without evidence", stale)
	}
	source.SetRelease("lease-1", 380)
	refreshed := a.Plan(400, []model.Lease{lease}, pods)
	if len(refreshed) != 1 || refreshed[0].Evidence == nil ||
		refreshed[0].Evidence.DeviceReleasedAtMillis != 380 ||
		refreshed[0].Evidence.PodGoneAtMillis != 150 {
		t.Fatalf("refreshed plan = %+v, want release at 380", refreshed)
	}
}

type funcSource func(model.Lease) bool

func (f funcSource) ObserveDeviceRelease(record model.Lease) (DeviceReleaseObservation, error) {
	return DeviceReleaseObservation{Released: f(record)}, nil
}

type errorSource struct{}

func (errorSource) ObserveDeviceRelease(model.Lease) (DeviceReleaseObservation, error) {
	return DeviceReleaseObservation{}, errTest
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
