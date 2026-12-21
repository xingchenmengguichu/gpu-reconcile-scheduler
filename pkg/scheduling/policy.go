// Package scheduling composes the existing scoring.Scorer with opt-in
// fragmentation and topology headroom weights. With zero opt-in weights the
// policy delegates to scoring.Scorer with no extra arithmetic, preserving its
// scores and deterministic card-ID tie-break exactly.
package scheduling

import (
	"errors"
	"fmt"
	"math"
	"sort"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/topology"
)

// Errors returned by policy validation and scoring. Invalid configuration,
// malformed requests, and missing topology mappings fail closed.
var (
	ErrInvalidPolicy  = errors.New("scheduling: invalid policy")
	ErrInvalidRequest = errors.New("scheduling: invalid request")
	ErrUnknownCard    = errors.New("scheduling: unknown card")
)

// Weights are the explicit opt-in policy weights. Both default to zero, which
// disables the policy and preserves the legacy scoring path exactly.
type Weights struct {
	// Fragmentation weights the coarse aggregate-capacity proxy from
	// topology.PlacementAnalysis.FragmentationScore.
	Fragmentation float64
	// Topology weights the hierarchy residual headroom proxy from
	// topology.PlacementAnalysis.TopologyScore.
	Topology float64
}

// Validate rejects negative, NaN, or infinite weights. All-zero weights are
// valid and mean the opt-in policy is disabled.
func (w Weights) Validate() error {
	if !finiteNonNegative(w.Fragmentation) || !finiteNonNegative(w.Topology) {
		return fmt.Errorf("%w: weights must be finite and >= 0", ErrInvalidPolicy)
	}
	if math.IsInf(w.Fragmentation+w.Topology, 0) {
		return fmt.Errorf("%w: weight sum must be finite", ErrInvalidPolicy)
	}
	return nil
}

// Enabled reports whether either opt-in weight is positive. Callers check this
// before constructing a policy so a zero configuration takes the legacy path.
func (w Weights) Enabled() bool {
	return w.Fragmentation > 0 || w.Topology > 0
}

// Policy combines the existing scoring.Scorer with optional fragmentation and
// topology headroom signals. The base scorer is used unchanged; when both new
// weights are zero, Topology is not consulted and the result matches the base
// scoring.Scorer exactly.
type Policy struct {
	Base    scoring.Scorer
	Weights Weights
	// FormPolicy optionally enforces model.Card.Form. Zero and legacy keep
	// the existing behavior; strict rejects empty/unknown forms and enforces
	// exclusive full-card leases for whole/vgpu cards with a zero score.
	FormPolicy feasibility.FormPolicy
	Topology   *topology.Topology
}

// Request selects candidates to score from a complete card inventory. The
// inventory is used for residual capacity aggregation, so it should include
// cards that are not candidates. When CandidateIDs is empty, every inventory
// card is scored.
type Request struct {
	Pod          model.Pod
	Inventory    []model.Card
	CandidateIDs []string
}

// ScoredCard is one card's policy score in 0..100.
type ScoredCard struct {
	CardID string  `json:"card_id"`
	Score  float64 `json:"score"`
}

// Enabled reports whether the opt-in weights are active.
func (p Policy) Enabled() bool { return p.Weights.Enabled() }

// Validate checks the base weights, opt-in weights, and topology requirement.
// Positive opt-in weights require a compiled, valid topology so missing
// mappings or topology typos cannot silently degrade to the legacy score.
func (p Policy) Validate() error {
	if err := p.Weights.Validate(); err != nil {
		return err
	}
	if err := validateBaseWeights(p.Base.Weights); err != nil {
		return err
	}
	if err := p.FormPolicy.Validate(); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidPolicy, err)
	}
	if err := p.Base.FormPolicy.Validate(); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidPolicy, err)
	}
	if p.FormPolicy != "" && p.Base.FormPolicy != "" && p.FormPolicy != p.Base.FormPolicy {
		return fmt.Errorf("%w: conflicting base and policy form policies", ErrInvalidPolicy)
	}
	if p.Topology != nil && !p.Topology.Valid() {
		return fmt.Errorf("%w: topology is invalid", ErrInvalidPolicy)
	}
	if p.Weights.Enabled() && (p.Topology == nil || !p.Topology.Valid()) {
		return fmt.Errorf("%w: a valid topology is required when fragmentation or topology weight is positive", ErrInvalidPolicy)
	}
	return nil
}

// Score ranks the selected cards deterministically: score descending, then card
// ID ascending. With zero opt-in weights, each score is exactly
// Base.Score(pod, card) with no extra arithmetic. With opt-in weights, the base
// 0..100 score and the 0..100 analysis components are blended by the base
// weight sum and the two new weights; invalid inputs and missing topology
// mappings return an error rather than a fallback score.
func (p Policy) Score(req Request) ([]ScoredCard, error) {
	if err := p.Validate(); err != nil {
		return nil, err
	}
	cards, ids, err := resolveCandidates(req.Inventory, req.CandidateIDs)
	if err != nil {
		return nil, err
	}
	formPolicy := p.FormPolicy
	if formPolicy == "" {
		formPolicy = p.Base.FormPolicy
	}
	if !p.Weights.Enabled() {
		scores := make([]ScoredCard, 0, len(cards))
		base := p.Base
		if base.FormPolicy == "" {
			base.FormPolicy = formPolicy
		}
		for _, card := range cards {
			score := 0.0
			if feasibility.CheckFormPolicy(formPolicy, req.Pod, card).Admit {
				score = base.Score(req.Pod, card)
			}
			scores = append(scores, ScoredCard{CardID: card.ID, Score: score})
		}
		sortScored(scores)
		return scores, nil
	}
	analyses, err := p.Topology.AnalyzePlacements(req.Inventory, req.Pod, ids)
	if err != nil {
		return nil, fmt.Errorf("scheduling: placement analysis: %w", err)
	}
	if len(analyses) != len(cards) {
		return nil, fmt.Errorf("%w: analysis count does not match candidates", ErrInvalidRequest)
	}
	baseTotal := p.Base.Weights.Interference + p.Base.Weights.Gap + p.Base.Weights.Packing
	newTotal := p.Weights.Fragmentation + p.Weights.Topology
	scores := make([]ScoredCard, 0, len(cards))
	for i, card := range cards {
		if !feasibility.CheckFormPolicy(formPolicy, req.Pod, card).Admit {
			scores = append(scores, ScoredCard{CardID: card.ID, Score: 0})
			continue
		}
		baseScore := p.Base.Score(req.Pod, card)
		fragmentation := float64(analyses[i].FragmentationScore) / 10
		topologyScore := float64(analyses[i].TopologyScore) / 10
		var score float64
		if baseTotal > 0 {
			score = (baseTotal*baseScore +
				p.Weights.Fragmentation*fragmentation +
				p.Weights.Topology*topologyScore) / (baseTotal + newTotal)
		} else {
			score = (p.Weights.Fragmentation*fragmentation +
				p.Weights.Topology*topologyScore) / newTotal
		}
		if math.IsNaN(score) || math.IsInf(score, 0) {
			return nil, fmt.Errorf("%w: score is not finite", ErrInvalidPolicy)
		}
		scores = append(scores, ScoredCard{CardID: card.ID, Score: clampPercent(score)})
	}
	sortScored(scores)
	return scores, nil
}

func resolveCandidates(inventory []model.Card, candidateIDs []string) ([]model.Card, []string, error) {
	if len(inventory) > topology.MaxCandidates {
		return nil, nil, fmt.Errorf("%w: %d cards exceed %d", ErrInvalidRequest, len(inventory), topology.MaxCandidates)
	}
	if len(candidateIDs) > topology.MaxCandidates {
		return nil, nil, fmt.Errorf("%w: %d candidates exceed %d", ErrInvalidRequest, len(candidateIDs), topology.MaxCandidates)
	}
	byID := make(map[string]model.Card, len(inventory))
	for i, card := range inventory {
		if card.ID == "" {
			return nil, nil, fmt.Errorf("%w: card at index %d has an empty id", ErrInvalidRequest, i)
		}
		if _, duplicate := byID[card.ID]; duplicate {
			return nil, nil, fmt.Errorf("%w: duplicate card id %q", ErrInvalidRequest, card.ID)
		}
		byID[card.ID] = card
	}
	if len(candidateIDs) == 0 {
		cards := append([]model.Card(nil), inventory...)
		ids := make([]string, len(cards))
		for i, card := range cards {
			ids[i] = card.ID
		}
		return cards, ids, nil
	}
	seen := make(map[string]struct{}, len(candidateIDs))
	cards := make([]model.Card, 0, len(candidateIDs))
	ids := make([]string, 0, len(candidateIDs))
	for _, id := range candidateIDs {
		if _, duplicate := seen[id]; duplicate {
			return nil, nil, fmt.Errorf("%w: duplicate candidate id %q", ErrInvalidRequest, id)
		}
		seen[id] = struct{}{}
		card, ok := byID[id]
		if !ok {
			return nil, nil, fmt.Errorf("%w: %q", ErrUnknownCard, id)
		}
		cards = append(cards, card)
		ids = append(ids, id)
	}
	return cards, ids, nil
}

func sortScored(scores []ScoredCard) {
	sort.SliceStable(scores, func(i, j int) bool {
		if scores[i].Score == scores[j].Score {
			return scores[i].CardID < scores[j].CardID
		}
		return scores[i].Score > scores[j].Score
	})
}

func validateBaseWeights(w scoring.Weights) error {
	if !finiteNonNegative(w.Interference) || !finiteNonNegative(w.Gap) || !finiteNonNegative(w.Packing) {
		return fmt.Errorf("%w: base scoring weights must be finite and >= 0", ErrInvalidPolicy)
	}
	if math.IsInf(w.Interference+w.Gap+w.Packing, 0) {
		return fmt.Errorf("%w: base weight sum must be finite", ErrInvalidPolicy)
	}
	return nil
}

func finiteNonNegative(value float64) bool {
	return value >= 0 && !math.IsNaN(value) && !math.IsInf(value, 0)
}

func clampPercent(value float64) float64 {
	if value < 0 {
		return 0
	}
	if value > 100 {
		return 100
	}
	return value
}
