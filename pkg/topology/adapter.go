package topology

import (
	"fmt"
	"sort"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/nodemap"
)

// CardIDs extracts card IDs from a model inventory for use as Request.Candidates
// or Filter input. It deliberately does not infer Switch, Rack, Domain, or
// link classes from model.Card.Node; callers must supply those in Spec. Empty
// or duplicate card IDs are rejected, and the number of cards is bounded.
func CardIDs(cards []model.Card) ([]string, error) {
	if len(cards) > MaxCandidates {
		return nil, fmt.Errorf("%w: %d cards exceed %d", ErrLimitExceeded, len(cards), MaxCandidates)
	}
	ids := make([]string, 0, len(cards))
	seen := make(map[string]struct{}, len(cards))
	for i, card := range cards {
		if !validLabel(card.ID) {
			return nil, fmt.Errorf("%w: card at index %d has an invalid id", ErrInvalidRequest, i)
		}
		if _, duplicate := seen[card.ID]; duplicate {
			return nil, fmt.Errorf("%w: %q", ErrDuplicateCandidate, card.ID)
		}
		seen[card.ID] = struct{}{}
		ids = append(ids, card.ID)
	}
	return ids, nil
}

// CardIDsForNode returns the sorted card IDs on node. When aliases is non-nil,
// node and card node names are resolved through it; card IDs are never
// rewritten. A nil map keeps exact node-name matching.
func CardIDsForNode(cards []model.Card, node string, aliases *nodemap.Map) ([]string, error) {
	if node == "" {
		return nil, fmt.Errorf("%w: node is empty", ErrInvalidRequest)
	}
	target := node
	if aliases != nil {
		resolved, err := aliases.Canonical(node)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidRequest, err)
		}
		target = resolved
	}
	ids := make([]string, 0)
	seen := make(map[string]struct{})
	for i, card := range cards {
		cardNode := card.Node
		if aliases != nil {
			resolved, err := aliases.Canonical(card.Node)
			if err != nil {
				return nil, fmt.Errorf("%w: card at index %d: %v", ErrInvalidRequest, i, err)
			}
			cardNode = resolved
		}
		if cardNode != target {
			continue
		}
		if !validLabel(card.ID) {
			return nil, fmt.Errorf("%w: card at index %d has an invalid id", ErrInvalidRequest, i)
		}
		if _, duplicate := seen[card.ID]; duplicate {
			return nil, fmt.Errorf("%w: %q", ErrDuplicateCandidate, card.ID)
		}
		seen[card.ID] = struct{}{}
		ids = append(ids, card.ID)
	}
	sort.Strings(ids)
	return ids, nil
}

// FilterCards adapts topology filtering to a model.Card inventory. It returns
// the matching card IDs sorted ascending, or an error when the inventory has
// invalid or duplicate IDs. It does not run gate, feasibility, or scoring and
// does not change their default behavior.
func (t *Topology) FilterCards(cards []model.Card, constraint Constraint) ([]string, error) {
	ids, err := CardIDs(cards)
	if err != nil {
		return nil, err
	}
	return t.Filter(ids, constraint)
}
