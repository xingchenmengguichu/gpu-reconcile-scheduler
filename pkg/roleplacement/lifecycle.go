package roleplacement

import (
	"errors"
	"fmt"
	"sort"
)

// FailurePolicy controls how a group that fails after activation releases its
// held capacity.
type FailurePolicy string

const (
	// FailurePolicyReleaseAllOnFailure releases the whole group's capacity
	// after every member has terminal evidence.
	FailurePolicyReleaseAllOnFailure FailurePolicy = "release-all-on-failure"
	// FailurePolicyHoldForOperator keeps capacity held after all evidence is
	// present until an explicit Compensate call approves the group release.
	FailurePolicyHoldForOperator FailurePolicy = "hold-for-operator"
)

// Valid reports whether p is a supported failure policy.
func (p FailurePolicy) Valid() bool {
	return p == FailurePolicyReleaseAllOnFailure || p == FailurePolicyHoldForOperator
}

// GroupState is the lifecycle state of a role group.
type GroupState string

const (
	GroupPending  GroupState = "pending"
	GroupActive   GroupState = "active"
	GroupFailing  GroupState = "failing"
	GroupReleased GroupState = "released"
)

// MemberState is the lifecycle state of one group member.
type MemberState string

const (
	MemberPending  MemberState = "pending"
	MemberActive   MemberState = "active"
	MemberFailed   MemberState = "failed"
	MemberReleased MemberState = "released"
)

// ReleaseEvidence is one member's terminal release observation. Both Pod-gone
// and device-release booleans must be true before capacity can return.
type ReleaseEvidence struct {
	PodGone          bool
	DeviceReleased   bool
	ObservedAtMillis int64
}

// Member is the immutable identity of one group member.
type Member struct {
	ID        string
	Role      Role
	PairIndex int
	CardID    string
}

// MemberStatus is the tracked state of one member.
type MemberStatus struct {
	Member
	State        MemberState
	FailedReason string
	Evidence     *ReleaseEvidence
}

// Transition is one ordered group lifecycle transition.
type Transition struct {
	Sequence  int
	From      GroupState
	To        GroupState
	Operation string
	MemberID  string
	RequestID string
	AtMillis  int64
	Reason    string
}

// Errors returned by lifecycle operations.
var (
	ErrInvalidState   = errors.New("role placement: invalid group state")
	ErrTerminalGroup  = errors.New("role placement: group is terminal")
	ErrUnknownMember  = errors.New("role placement: unknown member")
	ErrEvidenceNeeded = errors.New("role placement: release evidence incomplete")
	ErrConflict       = errors.New("role placement: conflicting replay")
)

// Group is a deterministic paired-gang lifecycle model. Its identity and
// member identities are immutable. Capacity is returned exactly once when the
// whole group reaches released; a single failed member never releases a
// partial group.
type Group struct {
	id               string
	policy           FailurePolicy
	state            GroupState
	members          []MemberStatus
	history          []Transition
	capacityReturned bool
	operations       map[string]string
}

// NewGroup validates immutable member identities and creates a pending group.
// Every pair index must contain exactly one prefill and one decode member.
func NewGroup(id string, members []Member, policy FailurePolicy) (*Group, error) {
	if err := validateToken("group id", id); err != nil {
		return nil, err
	}
	if !policy.Valid() {
		return nil, fmt.Errorf("%w: unsupported failure policy %q", ErrInvalidRequest, policy)
	}
	if len(members) == 0 {
		return nil, fmt.Errorf("%w: group has no members", ErrInvalidRequest)
	}
	seen := make(map[string]struct{}, len(members))
	seenCards := make(map[string]struct{}, len(members))
	roles := make(map[int]map[Role]int)
	statuses := make([]MemberStatus, 0, len(members))
	for _, member := range members {
		if err := validateToken("member id", member.ID); err != nil {
			return nil, err
		}
		if _, duplicate := seen[member.ID]; duplicate {
			return nil, fmt.Errorf("%w: duplicate member id %q", ErrInvalidRequest, member.ID)
		}
		seen[member.ID] = struct{}{}
		if !member.Role.Valid() {
			return nil, fmt.Errorf("%w: member %q has unsupported role %q", ErrInvalidRequest, member.ID, member.Role)
		}
		if err := validateToken("card id", member.CardID); err != nil {
			return nil, err
		}
		if _, duplicate := seenCards[member.CardID]; duplicate {
			return nil, fmt.Errorf("%w: duplicate card id %q", ErrInvalidRequest, member.CardID)
		}
		seenCards[member.CardID] = struct{}{}
		if member.PairIndex < 0 {
			return nil, fmt.Errorf("%w: member %q has negative pair index", ErrInvalidRequest, member.ID)
		}
		if roles[member.PairIndex] == nil {
			roles[member.PairIndex] = make(map[Role]int)
		}
		roles[member.PairIndex][member.Role]++
		statuses = append(statuses, MemberStatus{Member: member, State: MemberPending})
	}
	for pairIndex, byRole := range roles {
		if byRole[RolePrefill] != 1 || byRole[RoleDecode] != 1 || len(byRole) != 2 {
			return nil, fmt.Errorf("%w: pair %d requires exactly one prefill and one decode member", ErrInvalidRequest, pairIndex)
		}
	}
	return &Group{
		id:         id,
		policy:     policy,
		state:      GroupPending,
		members:    statuses,
		operations: make(map[string]string),
	}, nil
}

// ID returns the immutable group identity.
func (g *Group) ID() string { return g.id }

// Policy returns the configured half-failure policy.
func (g *Group) Policy() FailurePolicy { return g.policy }

// State returns the current group state.
func (g *Group) State() GroupState { return g.state }

// CapacityReturned reports whether the group has released its held capacity.
func (g *Group) CapacityReturned() bool { return g.capacityReturned }

// Members returns a deep copy of member statuses in deterministic order.
func (g *Group) Members() []MemberStatus {
	out := make([]MemberStatus, len(g.members))
	for i, member := range g.members {
		out[i] = member
		if member.Evidence != nil {
			evidence := *member.Evidence
			out[i].Evidence = &evidence
		}
	}
	return out
}

// History returns a deep copy of the ordered transition history.
func (g *Group) History() []Transition {
	return append([]Transition(nil), g.history...)
}

// Activate transitions the whole group from pending to active atomically. A
// replay with the same request id is idempotent.
func (g *Group) Activate(requestID string, nowMillis int64) error {
	if err := validateOperation("activate", "", requestID, nowMillis); err != nil {
		return err
	}
	if requestID == "" {
		return fmt.Errorf("%w: activate requires a request id", ErrInvalidRequest)
	}
	if replayed, err := g.checkReplay("activate", "", requestID, ""); replayed || err != nil {
		return err
	}
	if g.state == GroupReleased {
		return ErrTerminalGroup
	}
	if g.state != GroupPending {
		return fmt.Errorf("%w: activate requires pending, got %s", ErrInvalidState, g.state)
	}
	g.state = GroupActive
	for i := range g.members {
		g.members[i].State = MemberActive
	}
	g.appendTransition(GroupPending, GroupActive, "activate", "", requestID, nowMillis, "")
	g.recordOperation("activate", "", requestID, "")
	return nil
}

// Fail records one member failure or loss and moves the active group into
// failing. Capacity stays held for every member until the release path
// completes; a pending group must be activated first.
func (g *Group) Fail(memberID, requestID string, nowMillis int64, reason string) error {
	if err := validateOperation("fail", memberID, requestID, nowMillis); err != nil {
		return err
	}
	if requestID == "" {
		return fmt.Errorf("%w: fail requires a request id", ErrInvalidRequest)
	}
	if reason == "" || len(reason) > 256 {
		return fmt.Errorf("%w: failure reason is required and bounded", ErrInvalidRequest)
	}
	if replayed, err := g.checkReplay("fail", memberID, requestID, reason); replayed || err != nil {
		return err
	}
	if g.state == GroupReleased {
		return ErrTerminalGroup
	}
	index := g.memberIndex(memberID)
	if index < 0 {
		return fmt.Errorf("%w: %q", ErrUnknownMember, memberID)
	}
	if g.state != GroupActive && g.state != GroupFailing {
		return fmt.Errorf("%w: fail requires active or failing, got %s", ErrInvalidState, g.state)
	}
	if g.members[index].State == MemberReleased {
		return fmt.Errorf("%w: member %q is already released", ErrInvalidState, memberID)
	}
	from := g.state
	g.state = GroupFailing
	if g.members[index].State != MemberFailed {
		g.members[index].State = MemberFailed
	}
	if g.members[index].FailedReason == "" {
		g.members[index].FailedReason = reason
	}
	g.appendTransition(from, GroupFailing, "fail", memberID, requestID, nowMillis, reason)
	g.recordOperation("fail", memberID, requestID, reason)
	return nil
}

// ObserveRelease records terminal release evidence for one member. Evidence
// is accepted only while the group is failing (or already released for an
// identical idempotent observation). With ReleaseAllOnFailure and complete
// evidence for every member, the group releases capacity exactly once.
func (g *Group) ObserveRelease(memberID string, evidence ReleaseEvidence, nowMillis int64) error {
	if err := validateOperation("observe-release", memberID, "", nowMillis); err != nil {
		return err
	}
	if !evidence.PodGone || !evidence.DeviceReleased {
		return fmt.Errorf("%w: member %q requires Pod-gone and device-release evidence", ErrEvidenceNeeded, memberID)
	}
	if evidence.ObservedAtMillis <= 0 || evidence.ObservedAtMillis > nowMillis {
		return fmt.Errorf("%w: member %q evidence timestamp is missing or in the future", ErrInvalidRequest, memberID)
	}
	index := g.memberIndex(memberID)
	if index < 0 {
		return fmt.Errorf("%w: %q", ErrUnknownMember, memberID)
	}
	if g.state == GroupReleased {
		if existing := g.members[index].Evidence; existing != nil && *existing == evidence {
			return nil
		}
		return ErrTerminalGroup
	}
	if g.state != GroupFailing {
		return fmt.Errorf("%w: release evidence requires a failing group, got %s", ErrInvalidState, g.state)
	}
	if existing := g.members[index].Evidence; existing != nil {
		if *existing == evidence {
			return nil
		}
		return fmt.Errorf("%w: member %q already has different release evidence", ErrConflict, memberID)
	}
	copied := evidence
	g.members[index].Evidence = &copied
	if g.policy == FailurePolicyReleaseAllOnFailure && g.allEvidencePresent() {
		return g.releaseGroup("release", "", nowMillis)
	}
	return nil
}

// Compensate releases a failing group after every member has terminal evidence.
// It is the explicit operator action for HoldForOperator. A ReleaseAllOnFailure
// group releases automatically once all evidence is present.
func (g *Group) Compensate(requestID string, nowMillis int64) error {
	if err := validateOperation("compensate", "", requestID, nowMillis); err != nil {
		return err
	}
	if requestID == "" {
		return fmt.Errorf("%w: compensate requires a request id", ErrInvalidRequest)
	}
	if replayed, err := g.checkReplay("compensate", "", requestID, ""); replayed || err != nil {
		return err
	}
	if g.state == GroupReleased {
		return ErrTerminalGroup
	}
	if g.state != GroupFailing {
		return fmt.Errorf("%w: compensate requires failing, got %s", ErrInvalidState, g.state)
	}
	if !g.allEvidencePresent() {
		return ErrEvidenceNeeded
	}
	if err := g.releaseGroup("compensate", requestID, nowMillis); err != nil {
		return err
	}
	g.recordOperation("compensate", "", requestID, "")
	return nil
}

func (g *Group) releaseGroup(operation, requestID string, nowMillis int64) error {
	from := g.state
	g.state = GroupReleased
	for i := range g.members {
		g.members[i].State = MemberReleased
	}
	if !g.capacityReturned {
		g.capacityReturned = true
	}
	g.appendTransition(from, GroupReleased, operation, "", requestID, nowMillis, "")
	return nil
}

func (g *Group) allEvidencePresent() bool {
	for _, member := range g.members {
		if member.Evidence == nil || !member.Evidence.PodGone || !member.Evidence.DeviceReleased {
			return false
		}
	}
	return true
}

func (g *Group) memberIndex(memberID string) int {
	for i := range g.members {
		if g.members[i].ID == memberID {
			return i
		}
	}
	return -1
}

func (g *Group) appendTransition(from, to GroupState, operation, memberID, requestID string, atMillis int64, reason string) {
	g.history = append(g.history, Transition{
		Sequence: len(g.history) + 1, From: from, To: to, Operation: operation,
		MemberID: memberID, RequestID: requestID, AtMillis: atMillis, Reason: reason,
	})
}

func (g *Group) checkReplay(operation, memberID, requestID, payload string) (bool, error) {
	key := operation + "\x00" + requestID
	if requestID == "" {
		return false, nil
	}
	canonical := operation + "\x00" + memberID + "\x00" + payload
	if previous, ok := g.operations[key]; ok {
		if previous != canonical {
			return false, fmt.Errorf("%w: request id %q was already used for %s", ErrConflict, requestID, operation)
		}
		return true, nil
	}
	return false, nil
}

func (g *Group) recordOperation(operation, memberID, requestID, payload string) {
	if requestID == "" {
		return
	}
	g.operations[operation+"\x00"+requestID] = operation + "\x00" + memberID + "\x00" + payload
}

func validateOperation(operation, memberID, requestID string, nowMillis int64) error {
	_ = operation
	if err := validateToken("member id", memberID); err != nil && memberID != "" {
		return err
	}
	if requestID != "" {
		if err := validateToken("request id", requestID); err != nil {
			return err
		}
	}
	if nowMillis < 0 {
		return fmt.Errorf("%w: at_millis must be >= 0", ErrInvalidRequest)
	}
	return nil
}

// MemberIDs returns member IDs sorted ascending. It is a small deterministic
// helper for callers that build transition or evidence loops.
func MemberIDs(members []Member) []string {
	ids := make([]string, 0, len(members))
	for _, member := range members {
		ids = append(ids, member.ID)
	}
	sort.Strings(ids)
	return ids
}
