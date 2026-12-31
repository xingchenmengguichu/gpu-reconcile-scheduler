package roleplacement

import (
	"errors"
	"testing"
)

func testMembers() []Member {
	return []Member{
		{ID: "p1", Role: RolePrefill, PairIndex: 0, CardID: "card-1"},
		{ID: "d1", Role: RoleDecode, PairIndex: 0, CardID: "card-2"},
		{ID: "p2", Role: RolePrefill, PairIndex: 1, CardID: "card-3"},
		{ID: "d2", Role: RoleDecode, PairIndex: 1, CardID: "card-4"},
	}
}

func TestGroupLifecycleReleaseAllRequiresWholeGroupEvidence(t *testing.T) {
	group, err := NewGroup("group-1", testMembers(), FailurePolicyReleaseAllOnFailure)
	if err != nil {
		t.Fatal(err)
	}
	if group.State() != GroupPending || group.CapacityReturned() {
		t.Fatalf("initial state=%s returned=%v", group.State(), group.CapacityReturned())
	}
	if err := group.Activate("activate-1", 1000); err != nil {
		t.Fatal(err)
	}
	if err := group.Activate("activate-1", 1100); err != nil {
		t.Fatalf("activate replay: %v", err)
	}
	if group.State() != GroupActive || len(group.History()) != 1 {
		t.Fatalf("active state=%s history=%+v", group.State(), group.History())
	}
	if err := group.Fail("p1", "fail-1", 1200, "node-lost"); err != nil {
		t.Fatal(err)
	}
	if err := group.Fail("p1", "fail-1", 1300, "node-lost"); err != nil {
		t.Fatalf("fail replay: %v", err)
	}
	if group.State() != GroupFailing || group.CapacityReturned() {
		t.Fatalf("failing state=%s returned=%v", group.State(), group.CapacityReturned())
	}
	for _, member := range group.Members() {
		if member.ID == "p1" && member.State != MemberFailed {
			t.Fatalf("p1 state = %s, want failed", member.State)
		}
		if member.ID != "p1" && member.State != MemberActive {
			t.Fatalf("%s state = %s, want active/holding", member.ID, member.State)
		}
	}
	evidence := ReleaseEvidence{PodGone: true, DeviceReleased: true, ObservedAtMillis: 1400}
	for _, index := range []int{0, 1, 2} {
		memberID := group.Members()[index].ID
		if err := group.ObserveRelease(memberID, evidence, 1500); err != nil {
			t.Fatalf("ObserveRelease %s: %v", memberID, err)
		}
		if group.State() != GroupFailing || group.CapacityReturned() {
			t.Fatalf("partial evidence released group early: state=%s returned=%v", group.State(), group.CapacityReturned())
		}
	}
	if err := group.ObserveRelease("d2", evidence, 1500); err != nil {
		t.Fatal(err)
	}
	if group.State() != GroupReleased || !group.CapacityReturned() {
		t.Fatalf("complete evidence state=%s returned=%v", group.State(), group.CapacityReturned())
	}
	for _, member := range group.Members() {
		if member.State != MemberReleased || member.Evidence == nil {
			t.Fatalf("member %s after release = %+v", member.ID, member)
		}
	}
	if err := group.ObserveRelease("d2", evidence, 1500); err != nil {
		t.Fatalf("idempotent final evidence: %v", err)
	}
	if err := group.Activate("activate-1", 1600); err != nil {
		t.Fatalf("idempotent activate replay after terminal: %v", err)
	}
	if err := group.Activate("activate-2", 1600); !errors.Is(err, ErrTerminalGroup) {
		t.Fatalf("terminal activate error = %v", err)
	}
	history := group.History()
	if len(history) < 3 || history[0].Sequence != 1 || history[1].Sequence != 2 ||
		history[1].From != GroupActive || history[1].To != GroupFailing ||
		history[len(history)-1].From != GroupFailing || history[len(history)-1].To != GroupReleased ||
		history[len(history)-1].Operation != "release" {
		t.Fatalf("history = %+v", history)
	}
}

func TestGroupLifecycleHoldPolicyAndCompensate(t *testing.T) {
	group, err := NewGroup("group-hold", testMembers()[:2], FailurePolicyHoldForOperator)
	if err != nil {
		t.Fatal(err)
	}
	if err := group.Activate("activate-1", 1000); err != nil {
		t.Fatal(err)
	}
	if err := group.Fail("d1", "fail-1", 1100, "preempted"); err != nil {
		t.Fatal(err)
	}
	evidence := ReleaseEvidence{PodGone: true, DeviceReleased: true, ObservedAtMillis: 1150}
	if err := group.ObserveRelease("p1", evidence, 1200); err != nil {
		t.Fatal(err)
	}
	if err := group.ObserveRelease("d1", evidence, 1200); err != nil {
		t.Fatal(err)
	}
	if group.State() != GroupFailing || group.CapacityReturned() {
		t.Fatalf("hold policy released without operator: state=%s returned=%v", group.State(), group.CapacityReturned())
	}
	if err := group.Compensate("compensate-1", 1300); err != nil {
		t.Fatal(err)
	}
	if group.State() != GroupReleased || !group.CapacityReturned() {
		t.Fatalf("compensated state=%s returned=%v", group.State(), group.CapacityReturned())
	}
	if err := group.Compensate("compensate-1", 1400); err != nil {
		t.Fatalf("compensate replay: %v", err)
	}
	if err := group.Compensate("compensate-2", 1400); !errors.Is(err, ErrTerminalGroup) {
		t.Fatalf("terminal compensate error = %v", err)
	}
}

func TestGroupLifecycleRejectsInvalidEvidenceAndOperations(t *testing.T) {
	if _, err := NewGroup("", testMembers(), FailurePolicyReleaseAllOnFailure); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("empty id error = %v", err)
	}
	if _, err := NewGroup("bad-pairs", []Member{
		{ID: "p1", Role: RolePrefill, PairIndex: 0, CardID: "card-1"},
		{ID: "p2", Role: RolePrefill, PairIndex: 0, CardID: "card-2"},
	}, FailurePolicyReleaseAllOnFailure); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("unpaired group error = %v", err)
	}
	if _, err := NewGroup("bad-policy", testMembers()[:2], FailurePolicy("unknown")); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("bad policy error = %v", err)
	}
	group, err := NewGroup("group-invalid", testMembers()[:2], FailurePolicyReleaseAllOnFailure)
	if err != nil {
		t.Fatal(err)
	}
	if err := group.Activate("a1", 1000); err != nil {
		t.Fatal(err)
	}
	if err := group.Activate("a1", 1000); err != nil {
		t.Fatal(err)
	}
	if err := group.Fail("missing", "fail-missing", 1100, "lost"); !errors.Is(err, ErrUnknownMember) {
		t.Fatalf("unknown member error = %v", err)
	}
	if err := group.Fail("p1", "fail-1", 1100, ""); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("empty reason error = %v", err)
	}
	if err := group.Fail("p1", "fail-1", 1100, "lost"); err != nil {
		t.Fatal(err)
	}
	if err := group.Fail("p1", "fail-1", 1100, "different"); !errors.Is(err, ErrConflict) {
		t.Fatalf("fail replay conflict error = %v", err)
	}
	if err := group.ObserveRelease("p1", ReleaseEvidence{PodGone: true, DeviceReleased: false, ObservedAtMillis: 1200}, 1300); !errors.Is(err, ErrEvidenceNeeded) {
		t.Fatalf("incomplete evidence error = %v", err)
	}
	if err := group.ObserveRelease("p1", ReleaseEvidence{PodGone: true, DeviceReleased: true, ObservedAtMillis: 1400}, 1300); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("future evidence error = %v", err)
	}
	if err := group.Compensate("compensate-before-evidence", 1300); !errors.Is(err, ErrEvidenceNeeded) {
		t.Fatalf("premature compensate error = %v", err)
	}
	evidence := ReleaseEvidence{PodGone: true, DeviceReleased: true, ObservedAtMillis: 1200}
	if err := group.ObserveRelease("p1", evidence, 1300); err != nil {
		t.Fatal(err)
	}
	if err := group.ObserveRelease("p1", evidence, 1300); err != nil {
		t.Fatalf("identical evidence replay: %v", err)
	}
	other := ReleaseEvidence{PodGone: true, DeviceReleased: true, ObservedAtMillis: 1250}
	if err := group.ObserveRelease("p1", other, 1300); !errors.Is(err, ErrConflict) {
		t.Fatalf("conflicting evidence error = %v", err)
	}
	ids := MemberIDs(testMembers())
	if len(ids) != 4 || ids[0] != "d1" || ids[3] != "p2" {
		t.Fatalf("MemberIDs = %v", ids)
	}
}

func TestGroupLifecycleRejectsDuplicateCardsAndMissingRequestIDs(t *testing.T) {
	duplicateCards := testMembers()
	duplicateCards[2].CardID = duplicateCards[0].CardID
	if _, err := NewGroup("group-duplicate-card", duplicateCards, FailurePolicyReleaseAllOnFailure); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("duplicate card group error = %v", err)
	}
	group, err := NewGroup("group-request-id", testMembers()[:2], FailurePolicyHoldForOperator)
	if err != nil {
		t.Fatal(err)
	}
	if err := group.Activate("", 1000); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("empty activate request id error = %v", err)
	}
	if err := group.Activate("activate-1", 1000); err != nil {
		t.Fatal(err)
	}
	if err := group.Fail("p1", "", 1100, "lost"); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("empty fail request id error = %v", err)
	}
	if err := group.Fail("p1", "fail-1", 1100, "lost"); err != nil {
		t.Fatal(err)
	}
	historyLength := len(group.History())
	if err := group.Fail("p1", "", 1100, "lost"); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("empty repeated fail request id error = %v", err)
	}
	if len(group.History()) != historyLength {
		t.Fatalf("rejected fail appended history: %+v", group.History())
	}
	if err := group.Compensate("", 1200); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("empty compensate request id error = %v", err)
	}
}
