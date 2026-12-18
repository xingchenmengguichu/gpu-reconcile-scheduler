package topology

import (
	"fmt"
	"math"
	"math/bits"
	"sort"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

// CapacityScoreMax is the maximum integer score returned by the placement
// capacity helpers.
const CapacityScoreMax = 1000

// Capacity is an aggregate slice and memory capacity. Memory is in MiB.
type Capacity struct {
	Slices    int64
	MemoryMiB int64
}

// PlacementAnalysis is a deterministic aggregate-capacity view after a
// hypothetical placement of a pod on one candidate card. All scores are
// integers in 0..CapacityScoreMax; higher is better except StrandedProxy, where
// higher means more free capacity is left in blocks too small to fit another
// pod of the same shape.
//
// The analysis is a coarse aggregate-capacity proxy. It uses only the declared
// card inventory and the caller-declared hierarchy in Topology; it is not a
// real allocation-hole map, does not measure link bandwidth, and does not model
// collective communication or fabric contention. Free memory is the
// conservative minimum of the declared and measured free views.
type PlacementAnalysis struct {
	CardID string
	Node   string
	Switch string
	Rack   string
	Domain string

	ResidualCard   Capacity
	ResidualNode   Capacity
	ResidualSwitch Capacity
	ResidualRack   Capacity
	ResidualDomain Capacity

	TotalCard   Capacity
	TotalNode   Capacity
	TotalSwitch Capacity
	TotalRack   Capacity
	TotalDomain Capacity

	// StrandedMiB is the residual free memory in blocks that cannot fit another
	// pod with the same slice and memory request.
	StrandedMiB int64
	// StrandedProxy is StrandedMiB normalized against the total memory of the
	// supplied inventory, in 0..CapacityScoreMax.
	StrandedProxy int
	// CardHeadroom is the residual slice/memory ratio on the candidate card.
	CardHeadroom int
	// FragmentationScore combines candidate-card headroom with the inverse of
	// the global stranded proxy: (CardHeadroom + (CapacityScoreMax -
	// StrandedProxy)) / 2. It is a coarse roominess/fragmentation heuristic,
	// not a best-fit packing score: a card with more post-placement free
	// capacity scores higher, and residual capacity in blocks too small for
	// another pod of the same shape lowers the score. Callers that want
	// best-fit packing should use scoring.Weights.Packing.
	FragmentationScore int
	// TopologyScore is the average residual ratio across the candidate's node,
	// switch, rack, and domain scopes.
	TopologyScore int
	// Score is the average of FragmentationScore and TopologyScore.
	Score int
}

// AnalyzePlacement returns the post-placement residual analysis for one
// candidate card. It fails closed when the topology is invalid, the pod has
// negative values, any inventory card is malformed or has no topology mapping,
// the candidate is absent, or the pod does not fit.
func (t *Topology) AnalyzePlacement(cards []model.Card, pod model.Pod, candidateID string) (PlacementAnalysis, error) {
	results, err := t.AnalyzePlacements(cards, pod, []string{candidateID})
	if err != nil {
		return PlacementAnalysis{}, err
	}
	if len(results) == 0 {
		return PlacementAnalysis{}, fmt.Errorf("%w: candidate %q", ErrUnknownEndpoint, candidateID)
	}
	return results[0], nil
}

// AnalyzePlacements returns one post-placement residual analysis per candidate
// in candidateIDs order. The supplied cards are treated as the complete card
// inventory for scope aggregation; every card must map to a declared topology
// endpoint (and, when card.Node is set, to the same node label). Missing
// mappings, duplicate IDs, malformed capacities, and candidates that do not fit
// return an error instead of being skipped or scored as zero.
func (t *Topology) AnalyzePlacements(cards []model.Card, pod model.Pod, candidateIDs []string) ([]PlacementAnalysis, error) {
	if !t.Valid() {
		return nil, ErrNoTopology
	}
	if pod.Slices < 0 || pod.MemoryMiB < 0 {
		return nil, fmt.Errorf("%w: pod slices and memory must be >= 0", ErrInvalidRequest)
	}
	if len(cards) > MaxCandidates {
		return nil, fmt.Errorf("%w: %d cards exceed %d", ErrLimitExceeded, len(cards), MaxCandidates)
	}
	if len(candidateIDs) > MaxCandidates {
		return nil, fmt.Errorf("%w: %d candidates exceed %d", ErrLimitExceeded, len(candidateIDs), MaxCandidates)
	}
	seenCandidates := make(map[string]struct{}, len(candidateIDs))
	for _, id := range candidateIDs {
		if !validLabel(id) {
			return nil, fmt.Errorf("%w: invalid candidate id", ErrInvalidRequest)
		}
		if _, duplicate := seenCandidates[id]; duplicate {
			return nil, fmt.Errorf("%w: %q", ErrDuplicateCandidate, id)
		}
		seenCandidates[id] = struct{}{}
	}
	if len(cards) == 0 {
		if len(candidateIDs) > 0 {
			return nil, fmt.Errorf("%w: candidate card %q has no inventory entry", ErrUnknownEndpoint, candidateIDs[0])
		}
		if t.Len() > 0 {
			return nil, fmt.Errorf("%w: inventory is empty; topology declares %d endpoint(s)", ErrIncompleteInventory, t.Len())
		}
		return []PlacementAnalysis{}, nil
	}

	type cardState struct {
		endpoint           Endpoint
		total              Capacity
		free               Capacity
		currentStrandedMiB int64
	}
	states := make([]cardState, 0, len(cards))
	cardIndex := make(map[string]int, len(cards))
	nodeTotals := make(map[string]Capacity)
	nodeResidual := make(map[string]Capacity)
	switchTotals := make(map[string]Capacity)
	switchResidual := make(map[string]Capacity)
	rackTotals := make(map[string]Capacity)
	rackResidual := make(map[string]Capacity)
	domainTotals := make(map[string]Capacity)
	domainResidual := make(map[string]Capacity)
	var inventoryTotal Capacity
	var baseStrandedMiB int64

	for i, card := range cards {
		if !validLabel(card.ID) {
			return nil, fmt.Errorf("%w: card at index %d has an invalid id", ErrInvalidCard, i)
		}
		if _, duplicate := cardIndex[card.ID]; duplicate {
			return nil, fmt.Errorf("%w: %q", ErrDuplicateCandidate, card.ID)
		}
		endpoint, ok := t.endpoints[card.ID]
		if !ok {
			return nil, fmt.Errorf("%w: card %q has no topology endpoint", ErrUnknownEndpoint, card.ID)
		}
		if card.Node != "" && card.Node != endpoint.Node {
			return nil, fmt.Errorf("%w: card %q is on node %q in inventory but node %q in topology", ErrUnknownEndpoint, card.ID, card.Node, endpoint.Node)
		}
		total, free, err := cardCapacity(card)
		if err != nil {
			return nil, fmt.Errorf("%w: card %q: %v", ErrInvalidCard, card.ID, err)
		}
		if !canFitPod(free, pod) {
			baseStrandedMiB += free.MemoryMiB
		}
		var overflow error
		inventoryTotal, overflow = addCapacity(inventoryTotal, total)
		if overflow != nil {
			return nil, fmt.Errorf("%w: inventory capacity overflow", ErrLimitExceeded)
		}
		if nodeTotals[endpoint.Node], overflow = addCapacity(nodeTotals[endpoint.Node], total); overflow != nil {
			return nil, fmt.Errorf("%w: node capacity overflow", ErrLimitExceeded)
		}
		if nodeResidual[endpoint.Node], overflow = addCapacity(nodeResidual[endpoint.Node], free); overflow != nil {
			return nil, fmt.Errorf("%w: node capacity overflow", ErrLimitExceeded)
		}
		if switchTotals[endpoint.Switch], overflow = addCapacity(switchTotals[endpoint.Switch], total); overflow != nil {
			return nil, fmt.Errorf("%w: switch capacity overflow", ErrLimitExceeded)
		}
		if switchResidual[endpoint.Switch], overflow = addCapacity(switchResidual[endpoint.Switch], free); overflow != nil {
			return nil, fmt.Errorf("%w: switch capacity overflow", ErrLimitExceeded)
		}
		if rackTotals[endpoint.Rack], overflow = addCapacity(rackTotals[endpoint.Rack], total); overflow != nil {
			return nil, fmt.Errorf("%w: rack capacity overflow", ErrLimitExceeded)
		}
		if rackResidual[endpoint.Rack], overflow = addCapacity(rackResidual[endpoint.Rack], free); overflow != nil {
			return nil, fmt.Errorf("%w: rack capacity overflow", ErrLimitExceeded)
		}
		if domainTotals[endpoint.Domain], overflow = addCapacity(domainTotals[endpoint.Domain], total); overflow != nil {
			return nil, fmt.Errorf("%w: domain capacity overflow", ErrLimitExceeded)
		}
		if domainResidual[endpoint.Domain], overflow = addCapacity(domainResidual[endpoint.Domain], free); overflow != nil {
			return nil, fmt.Errorf("%w: domain capacity overflow", ErrLimitExceeded)
		}
		state := cardState{endpoint: endpoint, total: total, free: free}
		if !canFitPod(free, pod) {
			state.currentStrandedMiB = free.MemoryMiB
		}
		cardIndex[card.ID] = len(states)
		states = append(states, state)
	}

	if len(cardIndex) != len(t.endpoints) {
		missing := make([]string, 0, len(t.endpoints)-len(cardIndex))
		for id := range t.endpoints {
			if _, ok := cardIndex[id]; !ok {
				missing = append(missing, id)
			}
		}
		sort.Strings(missing)
		return nil, fmt.Errorf("%w: inventory has %d card(s) for %d topology endpoint(s); missing %q", ErrIncompleteInventory, len(cardIndex), len(t.endpoints), missing)
	}

	podCapacity := Capacity{Slices: int64(pod.Slices), MemoryMiB: pod.MemoryMiB}
	results := make([]PlacementAnalysis, 0, len(candidateIDs))
	for _, id := range candidateIDs {
		index, ok := cardIndex[id]
		if !ok {
			return nil, fmt.Errorf("%w: candidate card %q has no inventory entry", ErrUnknownEndpoint, id)
		}
		state := states[index]
		if !canFitPod(state.free, pod) {
			return nil, fmt.Errorf("%w: card %q cannot fit the pod", ErrInsufficientCapacity, id)
		}
		postCard, err := subtractCapacity(state.free, podCapacity)
		if err != nil {
			return nil, err
		}
		residualNode, err := subtractCapacity(nodeResidual[state.endpoint.Node], podCapacity)
		if err != nil {
			return nil, err
		}
		residualSwitch, err := subtractCapacity(switchResidual[state.endpoint.Switch], podCapacity)
		if err != nil {
			return nil, err
		}
		residualRack, err := subtractCapacity(rackResidual[state.endpoint.Rack], podCapacity)
		if err != nil {
			return nil, err
		}
		residualDomain, err := subtractCapacity(domainResidual[state.endpoint.Domain], podCapacity)
		if err != nil {
			return nil, err
		}

		strandedMiB := baseStrandedMiB - state.currentStrandedMiB
		if !canFitPod(postCard, pod) {
			strandedMiB += postCard.MemoryMiB
		}
		if strandedMiB < 0 {
			strandedMiB = 0
		}
		strandedProxy := scaledRatio(strandedMiB, inventoryTotal.MemoryMiB)
		cardHeadroom := capacityRatio(postCard, state.total)
		nodeRatio := capacityRatio(residualNode, nodeTotals[state.endpoint.Node])
		switchRatio := capacityRatio(residualSwitch, switchTotals[state.endpoint.Switch])
		rackRatio := capacityRatio(residualRack, rackTotals[state.endpoint.Rack])
		domainRatio := capacityRatio(residualDomain, domainTotals[state.endpoint.Domain])
		topologyScore := (nodeRatio + switchRatio + rackRatio + domainRatio) / 4
		fragmentationScore := (cardHeadroom + (CapacityScoreMax - strandedProxy)) / 2
		overall := (fragmentationScore + topologyScore) / 2

		results = append(results, PlacementAnalysis{
			CardID:             id,
			Node:               state.endpoint.Node,
			Switch:             state.endpoint.Switch,
			Rack:               state.endpoint.Rack,
			Domain:             state.endpoint.Domain,
			ResidualCard:       postCard,
			ResidualNode:       residualNode,
			ResidualSwitch:     residualSwitch,
			ResidualRack:       residualRack,
			ResidualDomain:     residualDomain,
			TotalCard:          state.total,
			TotalNode:          nodeTotals[state.endpoint.Node],
			TotalSwitch:        switchTotals[state.endpoint.Switch],
			TotalRack:          rackTotals[state.endpoint.Rack],
			TotalDomain:        domainTotals[state.endpoint.Domain],
			StrandedMiB:        strandedMiB,
			StrandedProxy:      strandedProxy,
			CardHeadroom:       cardHeadroom,
			FragmentationScore: fragmentationScore,
			TopologyScore:      topologyScore,
			Score:              overall,
		})
	}
	return results, nil
}

func cardCapacity(card model.Card) (Capacity, Capacity, error) {
	if card.SliceCount <= 0 || card.UsedSlices < 0 || card.UsedSlices > card.SliceCount {
		return Capacity{}, Capacity{}, fmt.Errorf("invalid slice count")
	}
	if card.MemoryMiB <= 0 || card.DeclaredFreeMiB < 0 || card.MeasuredFreeMiB < 0 || card.MeasuredUsedMiB < 0 {
		return Capacity{}, Capacity{}, fmt.Errorf("invalid memory values")
	}
	if card.DeclaredFreeMiB > card.MemoryMiB || card.MeasuredFreeMiB > card.MemoryMiB {
		return Capacity{}, Capacity{}, fmt.Errorf("free memory exceeds total memory")
	}
	if !model.ValidMemorySplit(card.MemoryMiB, card.MeasuredFreeMiB, card.MeasuredUsedMiB) {
		return Capacity{}, Capacity{}, fmt.Errorf("inconsistent measured memory split")
	}
	if card.SensitiveUsedMiB < 0 || card.SensitiveUsedMiB > card.MeasuredUsedMiB || card.SensitiveUsedMiB > card.MemoryMiB {
		return Capacity{}, Capacity{}, fmt.Errorf("invalid sensitive used memory")
	}
	freeMemory := card.DeclaredFreeMiB
	if card.MeasuredFreeMiB < freeMemory {
		freeMemory = card.MeasuredFreeMiB
	}
	total := Capacity{Slices: int64(card.SliceCount), MemoryMiB: card.MemoryMiB}
	free := Capacity{
		Slices:    int64(card.SliceCount - card.UsedSlices),
		MemoryMiB: freeMemory,
	}
	return total, free, nil
}

func canFitPod(free Capacity, pod model.Pod) bool {
	return free.Slices >= int64(pod.Slices) && free.MemoryMiB >= pod.MemoryMiB
}

func addCapacity(a, b Capacity) (Capacity, error) {
	if a.Slices < 0 || a.MemoryMiB < 0 || b.Slices < 0 || b.MemoryMiB < 0 {
		return Capacity{}, fmt.Errorf("negative capacity")
	}
	if b.Slices > math.MaxInt64-a.Slices || b.MemoryMiB > math.MaxInt64-a.MemoryMiB {
		return Capacity{}, fmt.Errorf("capacity overflow")
	}
	return Capacity{Slices: a.Slices + b.Slices, MemoryMiB: a.MemoryMiB + b.MemoryMiB}, nil
}

func subtractCapacity(a, b Capacity) (Capacity, error) {
	if b.Slices < 0 || b.MemoryMiB < 0 || b.Slices > a.Slices || b.MemoryMiB > a.MemoryMiB {
		return Capacity{}, fmt.Errorf("%w: residual capacity", ErrInsufficientCapacity)
	}
	return Capacity{Slices: a.Slices - b.Slices, MemoryMiB: a.MemoryMiB - b.MemoryMiB}, nil
}

func capacityRatio(free, total Capacity) int {
	if total.Slices <= 0 || total.MemoryMiB <= 0 {
		return 0
	}
	if free.Slices < 0 {
		free.Slices = 0
	}
	if free.MemoryMiB < 0 {
		free.MemoryMiB = 0
	}
	if free.Slices > total.Slices {
		free.Slices = total.Slices
	}
	if free.MemoryMiB > total.MemoryMiB {
		free.MemoryMiB = total.MemoryMiB
	}
	slices := scaledRatio(free.Slices, total.Slices)
	memory := scaledRatio(free.MemoryMiB, total.MemoryMiB)
	return (slices + memory) / 2
}

// scaledRatio computes part*CapacityScoreMax/total without overflowing int64.
func scaledRatio(part, total int64) int {
	if part <= 0 || total <= 0 {
		return 0
	}
	if part >= total {
		return CapacityScoreMax
	}
	hi, lo := bits.Mul64(uint64(part), uint64(CapacityScoreMax))
	if hi >= uint64(total) {
		return CapacityScoreMax
	}
	value, _ := bits.Div64(hi, lo, uint64(total))
	if value > CapacityScoreMax {
		value = CapacityScoreMax
	}
	return int(value)
}
