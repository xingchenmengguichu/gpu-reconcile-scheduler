// Package roleplacement plans paired prefill/decode role groups and tracks
// their lifecycle without implementing an inference engine, KV router, or
// request scheduler.
//
// Placement is deterministic and all-or-none over cards: every pair gets one
// prefill card and one decode card, each pair satisfies the declared KV
// network/topology constraint, and a failure leaves the inventory unchanged.
// The lifecycle model keeps every member's capacity held until terminal
// evidence is present for the whole group; half-group capacity is never
// silently released.
package roleplacement

import (
	"errors"
	"fmt"
	"sort"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/topology"
)

// Role is one logical role in a prefill/decode group.
type Role string

const (
	RolePrefill Role = "prefill"
	RoleDecode  Role = "decode"
)

// Valid reports whether r is a supported role.
func (r Role) Valid() bool { return r == RolePrefill || r == RoleDecode }

// MaxPairs bounds one role group. The deterministic backtracking planner stays
// finite; larger groups need a separate planner decision.
const MaxPairs = 16

// MaxSearchNodes bounds planner backtracking so an adversarial inventory
// cannot make planning unbounded.
const MaxSearchNodes = 1_000_000

// Pair is one prefill/decode member pair.
type Pair struct {
	Prefill model.Pod
	Decode  model.Pod
}

// Constraint is the hard KV transfer topology constraint for each paired
// prefill/decode placement.
type Constraint struct {
	// MaxDistance is the maximum declared hierarchy distance between the
	// prefill and decode cards: 0 same node, 1 same switch, 2 same rack,
	// 3 same domain, 4 different domain.
	MaxDistance int
	// AllowedLinks optionally requires a declared direct link class on the
	// pair. Empty accepts any declared link state, including LinkNone.
	AllowedLinks []topology.LinkClass
}

// Validate checks the constraint bounds.
func (c Constraint) Validate() error {
	if c.MaxDistance < topology.DistanceSameNode || c.MaxDistance > topology.MaxDistance {
		return fmt.Errorf("%w: max distance %d must be in %d..%d", ErrInvalidRequest, c.MaxDistance, topology.DistanceSameNode, topology.MaxDistance)
	}
	seen := make(map[topology.LinkClass]struct{}, len(c.AllowedLinks))
	for _, link := range c.AllowedLinks {
		if !link.Valid() {
			return fmt.Errorf("%w: unsupported allowed link class %q", ErrInvalidRequest, link)
		}
		if _, duplicate := seen[link]; duplicate {
			return fmt.Errorf("%w: duplicate allowed link class %q", ErrInvalidRequest, link)
		}
		seen[link] = struct{}{}
	}
	return nil
}

func (c Constraint) allowsLink(link topology.LinkClass) bool {
	if len(c.AllowedLinks) == 0 {
		return true
	}
	for _, allowed := range c.AllowedLinks {
		if allowed == link {
			return true
		}
	}
	return false
}

// Request is one paired role group planning request over a card snapshot.
type Request struct {
	GroupID    string
	Pairs      []Pair
	Cards      []model.Card
	Leases     []model.Lease
	Topology   *topology.Topology
	Constraint Constraint
}

// MemberAssignment is one planned member placement.
type MemberAssignment struct {
	MemberID  string
	Role      Role
	PairIndex int
	Placement model.Placement
}

// Plan is an all-or-none group placement. PairDistances and PairLinks match
// the input pair order.
type Plan struct {
	GroupID       string
	Assignments   []MemberAssignment
	PairDistances []int
	PairLinks     []topology.LinkClass
}

// Errors returned by planning and lifecycle operations.
var (
	ErrInvalidRequest   = errors.New("role placement: invalid request")
	ErrInvalidInventory = errors.New("role placement: invalid inventory")
	ErrUnschedulable    = errors.New("role placement: unschedulable")
	ErrSearchLimit      = errors.New("role placement: search limit exceeded")
)

// UnschedulableError names the first pair/member that could not be placed.
type UnschedulableError struct {
	GroupID   string
	PairIndex int
	Role      Role
	MemberID  string
	Reason    string
}

func (e *UnschedulableError) Error() string {
	return fmt.Sprintf("role placement: group %q pair %d role %q member %q is unschedulable: %s",
		e.GroupID, e.PairIndex, e.Role, e.MemberID, e.Reason)
}

// Unwrap exposes ErrUnschedulable to errors.Is.
func (e *UnschedulableError) Unwrap() error { return ErrUnschedulable }

// PlanGroup finds the first deterministic all-or-none placement for every
// pair. Cards are tried in ascending ID order; pairs are assigned in input
// order. Every card is used at most once across all members in the group;
// live leases are overlaid with lease.EffectiveCard. Gate and feasibility are
// hard checks and never depend on a score.
func PlanGroup(req Request, gate reconcile.Gate, checker feasibility.Checker) (Plan, error) {
	if err := validateRequest(req, checker); err != nil {
		return Plan{}, err
	}
	cards := append([]model.Card(nil), req.Cards...)
	sort.Slice(cards, func(i, j int) bool { return cards[i].ID < cards[j].ID })
	for i := range cards {
		cards[i] = lease.EffectiveCard(cards[i], req.Leases)
	}
	planner := groupPlanner{
		request:     req,
		gate:        gate,
		checker:     checker,
		cards:       cards,
		usedCards:   make([]bool, len(cards)),
		assignments: make([]MemberAssignment, 0, len(req.Pairs)*2),
		distances:   make([]int, len(req.Pairs)),
		links:       make([]topology.LinkClass, len(req.Pairs)),
	}
	if !planner.placePair(0) {
		if planner.limitHit {
			return Plan{}, ErrSearchLimit
		}
		if planner.failure != nil {
			return Plan{}, planner.failure
		}
		return Plan{}, &UnschedulableError{GroupID: req.GroupID, Reason: "no feasible paired placement"}
	}
	return Plan{
		GroupID:       req.GroupID,
		Assignments:   append([]MemberAssignment(nil), planner.assignments...),
		PairDistances: append([]int(nil), planner.distances...),
		PairLinks:     append([]topology.LinkClass(nil), planner.links...),
	}, nil
}

func validateRequest(req Request, checker feasibility.Checker) error {
	if err := validateToken("group id", req.GroupID); err != nil {
		return err
	}
	if len(req.Pairs) == 0 || len(req.Pairs) > MaxPairs {
		return fmt.Errorf("%w: pairs must contain 1..%d entries", ErrInvalidRequest, MaxPairs)
	}
	if err := req.Constraint.Validate(); err != nil {
		return err
	}
	if req.Topology == nil || !req.Topology.Valid() {
		return fmt.Errorf("%w: a valid topology is required", ErrInvalidRequest)
	}
	if err := checker.FormPolicy.Validate(); err != nil {
		return fmt.Errorf("%w: form policy: %v", ErrInvalidRequest, err)
	}
	pods := make(map[string]struct{}, len(req.Pairs)*2)
	for pairIndex, pair := range req.Pairs {
		for _, member := range []struct {
			role Role
			pod  model.Pod
		}{{RolePrefill, pair.Prefill}, {RoleDecode, pair.Decode}} {
			if err := validateToken("member id", member.pod.ID); err != nil {
				return fmt.Errorf("%w: pair %d %s: %v", ErrInvalidRequest, pairIndex, member.role, err)
			}
			if _, duplicate := pods[member.pod.ID]; duplicate {
				return fmt.Errorf("%w: duplicate pod id %q", ErrInvalidRequest, member.pod.ID)
			}
			pods[member.pod.ID] = struct{}{}
			if member.pod.Slices < 0 || member.pod.MemoryMiB < 0 ||
				member.pod.Priority < 0 || member.pod.DeadlineMillis < 0 ||
				member.pod.DurationMillis < 0 {
				return fmt.Errorf("%w: pair %d %s has a negative resource or time", ErrInvalidRequest, pairIndex, member.role)
			}
			if member.pod.Slices == 0 && member.pod.MemoryMiB == 0 {
				return fmt.Errorf("%w: pair %d %s requests no resources", ErrInvalidRequest, pairIndex, member.role)
			}
			if member.pod.Tenant != "" {
				if err := validateToken("tenant", member.pod.Tenant); err != nil {
					return err
				}
			}
		}
	}
	if len(req.Cards) == 0 {
		return fmt.Errorf("%w: no cards", ErrInvalidInventory)
	}
	if err := model.ValidateCardIdentities(req.Cards); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidInventory, err)
	}
	seen := make(map[string]struct{}, len(req.Cards))
	for _, card := range req.Cards {
		if card.ID == "" {
			return fmt.Errorf("%w: empty card id", ErrInvalidInventory)
		}
		if _, duplicate := seen[card.ID]; duplicate {
			return fmt.Errorf("%w: duplicate card id %q", ErrInvalidInventory, card.ID)
		}
		seen[card.ID] = struct{}{}
		if card.Node == "" || card.MemoryMiB <= 0 || card.SliceCount < 0 ||
			card.UsedSlices < 0 || card.UsedSlices > card.SliceCount ||
			card.DeclaredFreeMiB < 0 || card.MeasuredFreeMiB < 0 || card.MeasuredUsedMiB < 0 ||
			card.DeclaredFreeMiB > card.MemoryMiB ||
			!model.ValidMemorySplit(card.MemoryMiB, card.MeasuredFreeMiB, card.MeasuredUsedMiB) {
			return fmt.Errorf("%w: card %q has invalid inventory counters", ErrInvalidInventory, card.ID)
		}
		if err := model.ValidateCardIdentity(card); err != nil {
			return fmt.Errorf("%w: %v", ErrInvalidInventory, err)
		}
		endpoint, ok := req.Topology.Endpoint(card.ID)
		if !ok {
			return fmt.Errorf("%w: topology is missing card %q", ErrInvalidInventory, card.ID)
		}
		if endpoint.Node != card.Node {
			return fmt.Errorf("%w: card %q node %q does not match topology node %q", ErrInvalidInventory, card.ID, card.Node, endpoint.Node)
		}
	}
	return nil
}

type groupPlanner struct {
	request     Request
	gate        reconcile.Gate
	checker     feasibility.Checker
	cards       []model.Card
	usedCards   []bool
	assignments []MemberAssignment
	distances   []int
	links       []topology.LinkClass
	nodes       int
	limitHit    bool
	failure     *UnschedulableError
}

func (p *groupPlanner) placePair(pairIndex int) bool {
	if pairIndex == len(p.request.Pairs) {
		return true
	}
	pair := p.request.Pairs[pairIndex]
	prefillCandidates := p.candidates(pair.Prefill)
	if len(prefillCandidates) == 0 {
		if p.failure == nil {
			p.failure = &UnschedulableError{GroupID: p.request.GroupID, PairIndex: pairIndex, Role: RolePrefill, MemberID: pair.Prefill.ID, Reason: "no feasible card"}
		}
		return false
	}
	for _, prefillIndex := range prefillCandidates {
		if p.usedCards[prefillIndex] {
			continue
		}
		p.usedCards[prefillIndex] = true
		prefillCard := p.cards[prefillIndex]
		afterPrefill := append([]model.Card(nil), p.cards...)
		applyPod(&afterPrefill[prefillIndex], pair.Prefill)
		decodeCandidates := p.candidatesWithCards(afterPrefill, pair.Decode)
		if len(decodeCandidates) == 0 && p.failure == nil {
			p.failure = &UnschedulableError{GroupID: p.request.GroupID, PairIndex: pairIndex, Role: RoleDecode, MemberID: pair.Decode.ID, Reason: "no feasible card"}
		}
		availableDecode := false
		for _, decodeIndex := range decodeCandidates {
			if decodeIndex == prefillIndex || p.usedCards[decodeIndex] {
				continue
			}
			availableDecode = true
			decodeCard := afterPrefill[decodeIndex]
			relation, ok := p.request.Topology.Relation(prefillCard.ID, decodeCard.ID)
			if !ok {
				continue
			}
			if relation.Distance > p.request.Constraint.MaxDistance || !p.request.Constraint.allowsLink(relation.Link) {
				if p.failure == nil {
					p.failure = &UnschedulableError{
						GroupID: p.request.GroupID, PairIndex: pairIndex, Role: RoleDecode, MemberID: pair.Decode.ID,
						Reason: fmt.Sprintf("no card satisfies KV constraint with prefill card %q", prefillCard.ID),
					}
				}
				continue
			}
			p.nodes++
			if p.nodes > MaxSearchNodes {
				p.limitHit = true
				return false
			}
			afterDecode := append([]model.Card(nil), afterPrefill...)
			applyPod(&afterDecode[decodeIndex], pair.Decode)
			p.assignments = append(p.assignments,
				MemberAssignment{MemberID: pair.Prefill.ID, Role: RolePrefill, PairIndex: pairIndex, Placement: model.Placement{Node: prefillCard.Node, CardID: prefillCard.ID}},
				MemberAssignment{MemberID: pair.Decode.ID, Role: RoleDecode, PairIndex: pairIndex, Placement: model.Placement{Node: decodeCard.Node, CardID: decodeCard.ID}},
			)
			p.distances[pairIndex] = relation.Distance
			p.links[pairIndex] = relation.Link
			previousCards := p.cards
			p.cards = afterDecode
			p.usedCards[decodeIndex] = true
			if p.placePair(pairIndex + 1) {
				return true
			}
			p.usedCards[decodeIndex] = false
			p.cards = previousCards
			p.assignments = p.assignments[:len(p.assignments)-2]
			if p.limitHit {
				return false
			}
		}
		if !availableDecode && p.failure == nil {
			p.failure = &UnschedulableError{GroupID: p.request.GroupID, PairIndex: pairIndex, Role: RoleDecode, MemberID: pair.Decode.ID, Reason: "no feasible card"}
		}
		p.usedCards[prefillIndex] = false
		if p.limitHit {
			return false
		}
	}
	return false
}

func (p *groupPlanner) candidates(pod model.Pod) []int {
	return p.candidatesWithCards(p.cards, pod)
}

func (p *groupPlanner) candidatesWithCards(cards []model.Card, pod model.Pod) []int {
	out := make([]int, 0, len(cards))
	for i := range cards {
		if decision := p.gate.Check(pod, cards[i]); !decision.Admit {
			continue
		}
		if decision := p.checker.Check(pod, cards[i]); !decision.Admit {
			continue
		}
		if cards[i].FreeSlices() < pod.Slices ||
			cards[i].DeclaredFreeMiB < pod.MemoryMiB ||
			cards[i].MeasuredFreeMiB < pod.MemoryMiB {
			continue
		}
		out = append(out, i)
	}
	return out
}

func applyPod(card *model.Card, pod model.Pod) {
	card.UsedSlices += pod.Slices
	if card.MeasuredSliceKnown {
		card.MeasuredUsedSlices += pod.Slices
	}
	card.DeclaredFreeMiB -= pod.MemoryMiB
	card.MeasuredFreeMiB -= pod.MemoryMiB
	card.MeasuredUsedMiB += pod.MemoryMiB
}

func validateToken(label, value string) error {
	if value == "" || len(value) > 256 || value[0] == ' ' || value[len(value)-1] == ' ' {
		return fmt.Errorf("%w: %s is empty or has surrounding whitespace", ErrInvalidRequest, label)
	}
	for _, r := range value {
		if r < 0x21 || r > 0x7e {
			return fmt.Errorf("%w: %s must contain printable non-space ASCII characters", ErrInvalidRequest, label)
		}
	}
	return nil
}
