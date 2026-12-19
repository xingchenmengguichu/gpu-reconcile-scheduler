// Package topology provides an opt-in, deterministic description of GPU
// placement topology for local analysis and scheduling experiments.
//
// The model is declared by the caller: endpoints carry bounded string labels
// for a Node -> Switch -> Rack -> Domain hierarchy, and explicit undirected
// PCIe/NVLink links can be added between endpoints. The package validates the
// hierarchy for consistency, computes integer distances and link classes, and
// offers deterministic constraint filtering and ranking. It does not discover
// real cluster fabric, measure bandwidth, or model collective communication.
//
// The active scheduler does not import this package. Default gate,
// feasibility, scoring, and partition planning behavior are unchanged.
package topology

import (
	"errors"
	"fmt"
	"unicode/utf8"
)

// Bounds on accepted input. They keep construction and query work finite and
// reject malformed or oversized topology declarations instead of degrading.
const (
	// MaxEndpoints is the maximum number of cards a Spec can declare.
	MaxEndpoints = 10000
	// MaxLinks is the maximum number of explicit links a Spec can declare.
	MaxLinks = 100000
	// MaxLabelBytes is the maximum byte length of an endpoint ID or hierarchy label.
	MaxLabelBytes = 128
	// MaxSpecBytes is the maximum byte size of a JSON topology declaration.
	MaxSpecBytes = 32 << 20
)

// Errors returned by spec validation and topology queries. Callers can use
// errors.Is to classify a fail-closed rejection.
var (
	ErrInvalidSpec           = errors.New("topology: invalid spec")
	ErrInvalidEndpoint       = errors.New("topology: invalid endpoint")
	ErrDuplicateEndpoint     = errors.New("topology: duplicate endpoint")
	ErrInconsistentHierarchy = errors.New("topology: inconsistent hierarchy")
	ErrInvalidLink           = errors.New("topology: invalid link")
	ErrDuplicateLink         = errors.New("topology: duplicate link")
	ErrLimitExceeded         = errors.New("topology: input exceeds limit")
	ErrNoTopology            = errors.New("topology: no topology")
	ErrInvalidConstraint     = errors.New("topology: invalid constraint")
	ErrInvalidRequest        = errors.New("topology: invalid request")
	ErrInvalidWeights        = errors.New("topology: invalid weights")
	ErrDuplicateCandidate    = errors.New("topology: duplicate candidate")
	ErrDuplicatePeer         = errors.New("topology: duplicate peer")
	ErrUnknownEndpoint       = errors.New("topology: unknown endpoint")
	ErrInvalidCard           = errors.New("topology: invalid card capacity")
	ErrInsufficientCapacity  = errors.New("topology: insufficient capacity")
	ErrIncompleteInventory   = errors.New("topology: incomplete inventory")
)

// Hierarchy distance values. The distance is the number of hierarchy
// boundaries crossed, from the closest shared level to the broadest.
const (
	DistanceSameNode        = 0
	DistanceSameSwitch      = 1
	DistanceSameRack        = 2
	DistanceSameDomain      = 3
	DistanceDifferentDomain = 4
	// MaxDistance is the largest possible hierarchy distance.
	MaxDistance = DistanceDifferentDomain
)

// LinkClass is the declared bandwidth tier of an explicit endpoint link.
type LinkClass uint8

const (
	// LinkNone means no explicit link was declared for the endpoint pair.
	LinkNone LinkClass = iota
	// LinkPCIe is an explicit PCIe-class link.
	LinkPCIe
	// LinkNVLink is an explicit NVLink-class link.
	LinkNVLink
)

// Valid reports whether c is a link class accepted in a Spec.
func (c LinkClass) Valid() bool { return c == LinkPCIe || c == LinkNVLink }

// String returns the stable label for c.
func (c LinkClass) String() string {
	switch c {
	case LinkNone:
		return "none"
	case LinkPCIe:
		return "pcie"
	case LinkNVLink:
		return "nvlink"
	default:
		return "unknown"
	}
}

// Endpoint is one card's declared position in the topology hierarchy. All
// four location labels are required and bounded.
type Endpoint struct {
	ID     string `json:"id"`
	Node   string `json:"node"`
	Switch string `json:"switch"`
	Rack   string `json:"rack"`
	Domain string `json:"domain"`
}

// Link is one explicit undirected link between two endpoints. A pair may have
// at most one link, and self-links are rejected.
type Link struct {
	A     string    `json:"a"`
	B     string    `json:"b"`
	Class LinkClass `json:"class"`
}

// Spec is the untrusted topology declaration accepted by New.
type Spec struct {
	Endpoints []Endpoint `json:"endpoints"`
	Links     []Link     `json:"links,omitempty"`
}

// Relation is the deterministic relationship between two endpoints. Distance
// is the hierarchy distance (0..4); Link is the explicit declared link class,
// or LinkNone when no direct link was declared.
type Relation struct {
	Distance int
	Link     LinkClass
}

type endpointPair struct {
	a string
	b string
}

type nodeParent struct {
	switchID string
	rackID   string
	domainID string
}

type switchParent struct {
	rackID   string
	domainID string
}

// Topology is an immutable compiled topology. The zero value is not usable:
// queries fail closed rather than assuming a default topology.
type Topology struct {
	endpoints map[string]Endpoint
	links     map[endpointPair]LinkClass
	adjacency map[string]map[string]int64
}

// New validates spec and compiles it into an immutable Topology. Invalid or
// oversized input returns an error and no topology.
func New(spec Spec) (*Topology, error) {
	if len(spec.Endpoints) == 0 {
		return nil, fmt.Errorf("%w: no endpoints", ErrInvalidSpec)
	}
	if len(spec.Endpoints) > MaxEndpoints {
		return nil, fmt.Errorf("%w: %d endpoints exceed %d", ErrLimitExceeded, len(spec.Endpoints), MaxEndpoints)
	}
	if len(spec.Links) > MaxLinks {
		return nil, fmt.Errorf("%w: %d links exceed %d", ErrLimitExceeded, len(spec.Links), MaxLinks)
	}

	t := &Topology{
		endpoints: make(map[string]Endpoint, len(spec.Endpoints)),
		links:     make(map[endpointPair]LinkClass, len(spec.Links)),
		adjacency: make(map[string]map[string]int64, len(spec.Endpoints)),
	}
	nodeParents := make(map[string]nodeParent)
	switchParents := make(map[string]switchParent)
	rackParents := make(map[string]string)

	for i, endpoint := range spec.Endpoints {
		if !validLabel(endpoint.ID) {
			return nil, fmt.Errorf("%w: endpoint %d has an invalid id", ErrInvalidEndpoint, i)
		}
		for _, field := range []struct {
			name  string
			value string
		}{
			{"node", endpoint.Node},
			{"switch", endpoint.Switch},
			{"rack", endpoint.Rack},
			{"domain", endpoint.Domain},
		} {
			if !validLabel(field.value) {
				return nil, fmt.Errorf("%w: endpoint %q has an invalid %s label", ErrInvalidEndpoint, endpoint.ID, field.name)
			}
		}
		if _, duplicate := t.endpoints[endpoint.ID]; duplicate {
			return nil, fmt.Errorf("%w: endpoint %q", ErrDuplicateEndpoint, endpoint.ID)
		}
		if err := checkHierarchy(endpoint, nodeParents, switchParents, rackParents); err != nil {
			return nil, err
		}
		t.endpoints[endpoint.ID] = endpoint
	}

	for i, link := range spec.Links {
		if !link.Class.Valid() {
			return nil, fmt.Errorf("%w: link %d has invalid class %d", ErrInvalidLink, i, link.Class)
		}
		if !validLabel(link.A) || !validLabel(link.B) {
			return nil, fmt.Errorf("%w: link %d has an invalid endpoint id", ErrInvalidLink, i)
		}
		if link.A == link.B {
			return nil, fmt.Errorf("%w: link %d is a self-link on %q", ErrInvalidLink, i, link.A)
		}
		if _, ok := t.endpoints[link.A]; !ok {
			return nil, fmt.Errorf("%w: link %d references unknown endpoint %q", ErrInvalidLink, i, link.A)
		}
		if _, ok := t.endpoints[link.B]; !ok {
			return nil, fmt.Errorf("%w: link %d references unknown endpoint %q", ErrInvalidLink, i, link.B)
		}
		pair := orderedPair(link.A, link.B)
		if _, duplicate := t.links[pair]; duplicate {
			return nil, fmt.Errorf("%w: endpoints %q and %q", ErrDuplicateLink, pair.a, pair.b)
		}
		t.links[pair] = link.Class
		score := linkScore(link.Class)
		if t.adjacency[link.A] == nil {
			t.adjacency[link.A] = make(map[string]int64)
		}
		if t.adjacency[link.B] == nil {
			t.adjacency[link.B] = make(map[string]int64)
		}
		t.adjacency[link.A][link.B] = score
		t.adjacency[link.B][link.A] = score
	}
	return t, nil
}

// checkHierarchy enforces a tree: a node belongs to one switch, rack, and
// domain; a switch to one rack and domain; and a rack to one domain. A
// conflicting declaration is rejected rather than resolved by input order.
func checkHierarchy(endpoint Endpoint, nodeParents map[string]nodeParent, switchParents map[string]switchParent, rackParents map[string]string) error {
	np := nodeParent{switchID: endpoint.Switch, rackID: endpoint.Rack, domainID: endpoint.Domain}
	if previous, ok := nodeParents[endpoint.Node]; ok {
		if previous != np {
			return fmt.Errorf("%w: node %q has conflicting switch, rack, or domain", ErrInconsistentHierarchy, endpoint.Node)
		}
	} else {
		nodeParents[endpoint.Node] = np
	}

	sp := switchParent{rackID: endpoint.Rack, domainID: endpoint.Domain}
	if previous, ok := switchParents[endpoint.Switch]; ok {
		if previous != sp {
			return fmt.Errorf("%w: switch %q has conflicting rack or domain", ErrInconsistentHierarchy, endpoint.Switch)
		}
	} else {
		switchParents[endpoint.Switch] = sp
	}

	if previous, ok := rackParents[endpoint.Rack]; ok {
		if previous != endpoint.Domain {
			return fmt.Errorf("%w: rack %q has conflicting domain", ErrInconsistentHierarchy, endpoint.Rack)
		}
	} else {
		rackParents[endpoint.Rack] = endpoint.Domain
	}
	return nil
}

func validLabel(value string) bool {
	if len(value) == 0 || len(value) > MaxLabelBytes || !utf8.ValidString(value) {
		return false
	}
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

func orderedPair(a, b string) endpointPair {
	if a > b {
		a, b = b, a
	}
	return endpointPair{a: a, b: b}
}

// Valid reports whether t is a compiled topology. A nil or zero-value
// Topology is invalid and every query fails closed.
func (t *Topology) Valid() bool { return t != nil && len(t.endpoints) > 0 }

// Len returns the number of declared endpoints, or 0 for an invalid topology.
func (t *Topology) Len() int {
	if !t.Valid() {
		return 0
	}
	return len(t.endpoints)
}

// Endpoint returns a copy of the endpoint with the given card ID.
func (t *Topology) Endpoint(id string) (Endpoint, bool) {
	if !t.Valid() {
		return Endpoint{}, false
	}
	endpoint, ok := t.endpoints[id]
	return endpoint, ok
}

// Has reports whether the topology declares the card ID.
func (t *Topology) Has(id string) bool {
	_, ok := t.Endpoint(id)
	return ok
}

// Relation returns the hierarchy distance and explicit link class between two
// endpoints. It returns false for an invalid topology or an unknown endpoint.
func (t *Topology) Relation(a, b string) (Relation, bool) {
	if !t.Valid() {
		return Relation{}, false
	}
	ea, ok := t.endpoints[a]
	if !ok {
		return Relation{}, false
	}
	eb, ok := t.endpoints[b]
	if !ok {
		return Relation{}, false
	}
	relation := Relation{Distance: hierarchyDistance(ea, eb)}
	if class, ok := t.links[orderedPair(a, b)]; ok {
		relation.Link = class
	}
	return relation, true
}

// Distance returns the hierarchy distance between two endpoints. The distance
// is 0 for the same or co-located node, then 1 for same switch, 2 for same
// rack, 3 for same domain, and 4 for a different domain. It returns false for
// an invalid topology or an unknown endpoint.
func (t *Topology) Distance(a, b string) (int, bool) {
	relation, ok := t.Relation(a, b)
	if !ok {
		return 0, false
	}
	return relation.Distance, true
}

// LinkBetween returns the explicit link class between two endpoints. It
// returns LinkNone with true when both endpoints are declared but no direct
// link was declared, and false for an invalid topology or unknown endpoint.
func (t *Topology) LinkBetween(a, b string) (LinkClass, bool) {
	relation, ok := t.Relation(a, b)
	if !ok {
		return LinkNone, false
	}
	return relation.Link, true
}

func hierarchyDistance(a, b Endpoint) int {
	switch {
	case a.Node == b.Node:
		return DistanceSameNode
	case a.Switch == b.Switch:
		return DistanceSameSwitch
	case a.Rack == b.Rack:
		return DistanceSameRack
	case a.Domain == b.Domain:
		return DistanceSameDomain
	default:
		return DistanceDifferentDomain
	}
}
