// Package plugin implements the scheduler-agnostic plugin lifecycle: Filter,
// Score, Reserve, PreBind, Unreserve, and Bind. The kube-scheduler adapter
// calls these methods; the core does not import Kubernetes types.
package plugin

import (
	"errors"
	"fmt"
	"sort"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/directory"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/execute"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
)

// Errors returned by the lifecycle methods.
var (
	ErrUnknownCard          = errors.New("plugin: unknown card")
	ErrNotPending           = errors.New("plugin: lease is not pending")
	ErrBindOwnedByScheduler = errors.New("plugin: bind is owned by the scheduler adapter")
)

// BindFunc performs the actual bind. The core leaves it nil because binding is
// owned by kube-scheduler; an adapter injects the API call.
type BindFunc func(pod model.Pod, placement model.Placement) error

// Plugin is the scheduler-agnostic lifecycle.
type Plugin struct {
	Directory *directory.Directory
	Executor  *execute.Executor
	Gate      reconcile.Gate
	Checker   feasibility.Checker
	Scorer    scoring.Scorer
	BindFunc  BindFunc
}

// ScoredCard is one card's score.
type ScoredCard struct {
	CardID string
	Score  float64
}

// Filter applies the gate and the feasibility check. It returns the passing
// card IDs and the first rejection reason when none pass.
func (p *Plugin) Filter(pod model.Pod, cards []model.Card, nowMillis int64) ([]string, string) {
	gate := p.Gate
	gate.NowMillis = nowMillis
	out := make([]string, 0, len(cards))
	firstReason := ""
	for _, card := range cards {
		decision := gate.Check(pod, card)
		if !decision.Admit {
			if firstReason == "" {
				firstReason = decision.Reason
			}
			continue
		}
		fit := p.Checker.Check(pod, card)
		if !fit.Admit {
			if firstReason == "" {
				firstReason = fit.Reason
			}
			continue
		}
		out = append(out, card.ID)
	}
	if len(out) > 0 {
		firstReason = ""
	}
	return out, firstReason
}

// Score ranks the supplied cards. Pass the cards that survived Filter.
func (p *Plugin) Score(pod model.Pod, cards []model.Card) []ScoredCard {
	scores := make([]ScoredCard, 0, len(cards))
	for _, card := range cards {
		scores = append(scores, ScoredCard{CardID: card.ID, Score: p.Scorer.Score(pod, card)})
	}
	sort.SliceStable(scores, func(i, j int) bool {
		if scores[i].Score == scores[j].Score {
			return scores[i].CardID < scores[j].CardID
		}
		return scores[i].Score > scores[j].Score
	})
	return scores
}

// Reserve validates the card again, holds its capacity, and opens a pending
// lease.
func (p *Plugin) Reserve(pod model.Pod, placement model.Placement, nowMillis int64) (model.Lease, error) {
	card, ok := p.Directory.Card(placement.CardID)
	if !ok {
		return model.Lease{}, ErrUnknownCard
	}
	gate := p.Gate
	gate.NowMillis = nowMillis
	if decision := gate.Check(pod, card); !decision.Admit {
		return model.Lease{}, fmt.Errorf("plugin: gate: %s", decision.Reason)
	}
	if fit := p.Checker.Check(pod, card); !fit.Admit {
		return model.Lease{}, fmt.Errorf("plugin: feasibility: %s", fit.Reason)
	}
	return p.Executor.Reserve(pod, placement, nowMillis), nil
}

// PreBind activates a pending reservation.
func (p *Plugin) PreBind(leaseID string, nowMillis int64) error {
	if !p.Executor.Activate(leaseID, nowMillis) {
		return ErrNotPending
	}
	return nil
}

// Unreserve rolls back a pending reservation and returns its capacity.
func (p *Plugin) Unreserve(leaseID string, nowMillis int64) error {
	if !p.Executor.Unreserve(leaseID, nowMillis) {
		return ErrNotPending
	}
	return nil
}

// Bind calls the adapter's bind function. Without one it returns
// ErrBindOwnedByScheduler; the core never talks to the Kubernetes API.
func (p *Plugin) Bind(pod model.Pod, placement model.Placement) error {
	if p.BindFunc == nil {
		return ErrBindOwnedByScheduler
	}
	return p.BindFunc(pod, placement)
}
