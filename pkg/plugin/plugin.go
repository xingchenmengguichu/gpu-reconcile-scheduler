// Package plugin implements the scheduler-agnostic plugin lifecycle: Filter,
// Score, Reserve, PreBind, Unreserve, and Bind. The tagged kube-scheduler
// adapter calls this core; the core does not import Kubernetes types.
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
	ErrNotAbortable         = errors.New("plugin: lease is not active or pending")
	ErrInsufficientCapacity = errors.New("plugin: card has insufficient capacity")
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

// Score ranks the supplied cards. Pass the cards that survived Filter. The
// checker form policy is applied as hard constraint so a rejected card scores
// zero even when Score is called directly.
func (p *Plugin) Score(pod model.Pod, cards []model.Card) []ScoredCard {
	scorer := p.Scorer
	if scorer.FormPolicy == "" {
		scorer.FormPolicy = p.Checker.FormPolicy
	}
	scores := make([]ScoredCard, 0, len(cards))
	for _, card := range cards {
		score := 0.0
		if feasibility.CheckFormPolicy(p.Checker.FormPolicy, pod, card).Admit {
			score = scorer.Score(pod, card)
		}
		scores = append(scores, ScoredCard{CardID: card.ID, Score: score})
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
	if placement.Node != "" && card.Node != "" && placement.Node != card.Node {
		return model.Lease{}, fmt.Errorf("plugin: placement node %q does not match card %q node %q", placement.Node, card.ID, card.Node)
	}
	gate := p.Gate
	gate.NowMillis = nowMillis
	if decision := gate.Check(pod, card); !decision.Admit {
		return model.Lease{}, fmt.Errorf("plugin: gate: %s", decision.Reason)
	}
	if fit := p.Checker.Check(pod, card); !fit.Admit {
		return model.Lease{}, fmt.Errorf("plugin: feasibility: %s", fit.Reason)
	}
	lease := p.Executor.Reserve(pod, placement, nowMillis)
	if lease.ID == "" {
		return model.Lease{}, ErrInsufficientCapacity
	}
	return lease, nil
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

// Abort releases an active or pending lease after a bind failure. Call it when
// Bind returns an error after PreBind activated the lease; otherwise the active
// lease keeps the capacity until idle reclaim.
func (p *Plugin) Abort(leaseID, reason string, nowMillis int64) error {
	if !p.Executor.Abort(leaseID, reason, nowMillis) {
		return ErrNotAbortable
	}
	return nil
}

// Bind calls the adapter's bind function. Without one it returns
// ErrBindOwnedByScheduler; the core never talks to the Kubernetes API. If the
// adapter returns an error after PreBind activated the lease, call Abort with
// the lease ID so the capacity is returned instead of waiting for reclaim.
func (p *Plugin) Bind(pod model.Pod, placement model.Placement) error {
	if p.BindFunc == nil {
		return ErrBindOwnedByScheduler
	}
	return p.BindFunc(pod, placement)
}
