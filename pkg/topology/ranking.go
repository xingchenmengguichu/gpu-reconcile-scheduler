package topology

import (
	"container/heap"
	"fmt"
	"sort"
)

// Query limits. They bound filter and ranking work in addition to the spec
// bounds and reject oversized requests explicitly.
const (
	// MaxCandidates is the maximum number of candidate card IDs in a query.
	MaxCandidates = MaxEndpoints
	// MaxPeers is the maximum number of peer card IDs in a query.
	MaxPeers = MaxEndpoints
	// MaxPairs is the maximum candidates x peers product evaluated by Rank.
	MaxPairs = 10000000
	// MaxWeight is the maximum absolute value of each integer ranking weight.
	MaxWeight = 1000000
	// ScoreMax is the maximum ranking score.
	ScoreMax = 1000
)

// Constraint restricts candidates to matching hierarchy labels. An empty field
// is a wildcard; a non-empty field requires an exact match.
type Constraint struct {
	Node   string
	Switch string
	Rack   string
	Domain string
}

// Validate rejects non-empty fields that are not valid bounded labels.
func (c Constraint) Validate() error {
	for _, field := range []struct {
		name  string
		value string
	}{
		{"node", c.Node},
		{"switch", c.Switch},
		{"rack", c.Rack},
		{"domain", c.Domain},
	} {
		if field.value != "" && !validLabel(field.value) {
			return fmt.Errorf("%w: invalid %s label", ErrInvalidConstraint, field.name)
		}
	}
	return nil
}

// Matches reports whether an endpoint satisfies every non-empty constraint
// field.
func (c Constraint) Matches(endpoint Endpoint) bool {
	return (c.Node == "" || c.Node == endpoint.Node) &&
		(c.Switch == "" || c.Switch == endpoint.Switch) &&
		(c.Rack == "" || c.Rack == endpoint.Rack) &&
		(c.Domain == "" || c.Domain == endpoint.Domain)
}

// Weights controls the integer soft-signal weights used by Rank. Weights are
// non-negative, bounded by MaxWeight, and at least one must be positive.
type Weights struct {
	// Locality rewards candidates closer in the hierarchy to the peers.
	Locality int64
	// FaultDomain rewards candidates in a different Domain from the peers.
	FaultDomain int64
	// Bandwidth rewards candidates with a declared high-tier link to the
	// peers: NVLink over PCIe over no declared link.
	Bandwidth int64
}

// Validate rejects negative, oversized, or all-zero weights.
func (w Weights) Validate() error {
	if w.Locality < 0 || w.Locality > MaxWeight ||
		w.FaultDomain < 0 || w.FaultDomain > MaxWeight ||
		w.Bandwidth < 0 || w.Bandwidth > MaxWeight {
		return fmt.Errorf("%w: weights must be in 0..%d", ErrInvalidWeights, MaxWeight)
	}
	if w.Locality+w.FaultDomain+w.Bandwidth == 0 {
		return fmt.Errorf("%w: at least one weight must be positive", ErrInvalidWeights)
	}
	return nil
}

// Request is the input to Filter and Rank. Peers are already placed cards of
// related pods (for example gang members); candidates are the cards under
// consideration.
type Request struct {
	Candidates []string
	Peers      []string
	Constraint Constraint
	Weights    Weights
}

// Ranked is one candidate's deterministic topology score.
type Ranked struct {
	CardID string
	Score  int
}

// Filter returns the candidate card IDs that exist in the topology and match
// constraint, sorted ascending by ID. Missing cards are excluded fail-closed.
// Invalid or duplicate candidate IDs and invalid constraints return an error,
// as does an invalid topology.
func (t *Topology) Filter(candidates []string, constraint Constraint) ([]string, error) {
	if !t.Valid() {
		return nil, ErrNoTopology
	}
	if err := constraint.Validate(); err != nil {
		return nil, err
	}
	if len(candidates) > MaxCandidates {
		return nil, fmt.Errorf("%w: %d candidates exceed %d", ErrLimitExceeded, len(candidates), MaxCandidates)
	}

	seen := make(map[string]struct{}, len(candidates))
	for _, id := range candidates {
		if !validLabel(id) {
			return nil, fmt.Errorf("%w: invalid candidate id", ErrInvalidRequest)
		}
		if _, duplicate := seen[id]; duplicate {
			return nil, fmt.Errorf("%w: %q", ErrDuplicateCandidate, id)
		}
		seen[id] = struct{}{}
	}

	out := make([]string, 0, len(candidates))
	for _, id := range candidates {
		endpoint, ok := t.endpoints[id]
		if !ok {
			continue
		}
		if constraint.Matches(endpoint) {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out, nil
}

// Rank filters and scores candidate cards against optional peer cards. Scores
// are integers in 0..ScoreMax; no floating-point arithmetic is used. Candidates
// are ordered by score descending, then by card ID ascending. Missing
// candidates are excluded fail-closed; an unknown peer, invalid topology,
// invalid constraint, invalid weights, duplicate IDs, or oversized input
// returns an error.
//
// With no peers there is no relational signal: every surviving candidate
// receives score 0 and the card-ID tie-break orders the result.
func (t *Topology) Rank(req Request) ([]Ranked, error) {
	if !t.Valid() {
		return nil, ErrNoTopology
	}
	if err := req.Constraint.Validate(); err != nil {
		return nil, err
	}
	if err := req.Weights.Validate(); err != nil {
		return nil, err
	}
	if len(req.Candidates) > MaxCandidates {
		return nil, fmt.Errorf("%w: %d candidates exceed %d", ErrLimitExceeded, len(req.Candidates), MaxCandidates)
	}
	if len(req.Peers) > MaxPeers {
		return nil, fmt.Errorf("%w: %d peers exceed %d", ErrLimitExceeded, len(req.Peers), MaxPeers)
	}

	peerIDs := make([]string, len(req.Peers))
	peerEndpoints := make([]Endpoint, len(req.Peers))
	seenPeers := make(map[string]struct{}, len(req.Peers))
	for i, id := range req.Peers {
		if !validLabel(id) {
			return nil, fmt.Errorf("%w: invalid peer id at index %d", ErrInvalidRequest, i)
		}
		if _, duplicate := seenPeers[id]; duplicate {
			return nil, fmt.Errorf("%w: %q", ErrDuplicatePeer, id)
		}
		seenPeers[id] = struct{}{}
		endpoint, ok := t.endpoints[id]
		if !ok {
			return nil, fmt.Errorf("%w: peer %q", ErrUnknownEndpoint, id)
		}
		peerIDs[i] = id
		peerEndpoints[i] = endpoint
	}

	candidates, err := t.Filter(req.Candidates, req.Constraint)
	if err != nil {
		return nil, err
	}
	ranked := make([]Ranked, 0, len(candidates))
	if len(candidates) == 0 {
		return ranked, nil
	}
	if len(peerEndpoints) == 0 {
		for _, id := range candidates {
			ranked = append(ranked, Ranked{CardID: id, Score: 0})
		}
		return ranked, nil
	}
	if int64(len(candidates))*int64(len(peerEndpoints)) > MaxPairs {
		return nil, fmt.Errorf("%w: %d candidates x %d peers exceeds %d pairs", ErrLimitExceeded, len(candidates), len(peerEndpoints), MaxPairs)
	}

	totalWeight := req.Weights.Locality + req.Weights.FaultDomain + req.Weights.Bandwidth
	for _, id := range candidates {
		candidate := t.endpoints[id]
		var localitySum, faultDomainSum, bandwidthSum int64
		var peerCount int64
		for i, peerID := range peerIDs {
			// A candidate is never its own peer: self-locality would inject a
			// large constant into every score and obscure real topology.
			if peerID == id {
				continue
			}
			peerCount++
			peer := peerEndpoints[i]
			relation := Relation{Distance: hierarchyDistance(candidate, peer)}
			if class, ok := t.links[orderedPair(id, peerID)]; ok {
				relation.Link = class
			}
			localitySum += closenessScore(relation.Distance)
			if candidate.Domain != peer.Domain {
				faultDomainSum += ScoreMax
			}
			// Use the widest path bottleneck through declared links rather
			// than only direct links. Unknown paths score zero.
			bandwidthSum += t.linkBandwidth(id, peerID)
		}
		if peerCount == 0 || totalWeight <= 0 {
			ranked = append(ranked, Ranked{CardID: id, Score: 0})
			continue
		}
		locality := localitySum / peerCount
		faultDomain := faultDomainSum / peerCount
		bandwidth := bandwidthSum / peerCount
		weighted := req.Weights.Locality*locality +
			req.Weights.FaultDomain*faultDomain +
			req.Weights.Bandwidth*bandwidth
		ranked = append(ranked, Ranked{CardID: id, Score: int(weighted / totalWeight)})
	}
	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].Score != ranked[j].Score {
			return ranked[i].Score > ranked[j].Score
		}
		return ranked[i].CardID < ranked[j].CardID
	})
	return ranked, nil
}

// linkBandwidth returns the maximum bottleneck score along a path of explicit
// links between a and b. This models a multi-hop fabric as limited by its
// weakest link instead of treating one direct link as the whole topology.
func (t *Topology) linkBandwidth(a, b string) int64 {
	if a == b {
		return 0
	}
	if t.adjacency[a] == nil || t.adjacency[b] == nil {
		return 0
	}
	best := map[string]int64{a: ScoreMax}
	queue := &bandwidthHeap{{node: a, score: ScoreMax}}
	heap.Init(queue)
	for queue.Len() > 0 {
		current := heap.Pop(queue).(bandwidthItem)
		if known, ok := best[current.node]; !ok || current.score < known {
			continue
		}
		if current.node == b {
			return current.score
		}
		for next, width := range t.adjacency[current.node] {
			candidate := current.score
			if width < candidate {
				candidate = width
			}
			if known, ok := best[next]; !ok || candidate > known {
				best[next] = candidate
				heap.Push(queue, bandwidthItem{node: next, score: candidate})
			}
		}
	}
	return 0
}

type bandwidthItem struct {
	node  string
	score int64
}

type bandwidthHeap []bandwidthItem

func (h bandwidthHeap) Len() int { return len(h) }
func (h bandwidthHeap) Less(i, j int) bool {
	if h[i].score != h[j].score {
		return h[i].score > h[j].score
	}
	return h[i].node < h[j].node
}
func (h bandwidthHeap) Swap(i, j int) { h[i], h[j] = h[j], h[i] }
func (h *bandwidthHeap) Push(x any)   { *h = append(*h, x.(bandwidthItem)) }
func (h *bandwidthHeap) Pop() any {
	old := *h
	n := len(old)
	item := old[n-1]
	*h = old[:n-1]
	return item
}

// closenessScore maps hierarchy distance 0..4 to 1000..0 linearly.
func closenessScore(distance int) int64 {
	return int64(MaxDistance-distance) * ScoreMax / MaxDistance
}

// linkScore maps the declared link tier to an integer score. An undeclared
// link scores 0 rather than assuming a hardware tier.
func linkScore(class LinkClass) int64 {
	switch class {
	case LinkNVLink:
		return ScoreMax
	case LinkPCIe:
		return ScoreMax / 2
	default:
		return 0
	}
}
