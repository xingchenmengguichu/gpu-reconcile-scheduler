// Package placement composes reconciliation, feasibility, scoring, optional
// topology constraints/link ranking, and optional exact device availability
// into one deterministic placement decision. It mutates nothing; callers commit
// the chosen placement through admission.
package placement

import (
	"errors"
	"fmt"
	"math"
	"sort"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scheduling"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/topology"
)

// Device is an optional exact allocatable device candidate (DRA device or
// partition). Empty Devices keeps the legacy card-only placement path.
type Device struct {
	PoolID      string
	DeviceID    string
	PartitionID string
	CardID      string
	// CapacitySlices and CapacityMemoryMiB describe the assignable capacity of
	// this exact device/partition. Zero means legacy/unbounded metadata and
	// leaves capacity enforcement to the card-level checks.
	CapacitySlices    int
	CapacityMemoryMiB int64
	Healthy           bool
	ReadyAtMillis     int64
	ClaimUID          string
}

func (d Device) fits(slices int, memoryMiB int64) bool {
	if d.CapacitySlices > 0 && slices > d.CapacitySlices {
		return false
	}
	if d.CapacityMemoryMiB > 0 && memoryMiB > d.CapacityMemoryMiB {
		return false
	}
	return true
}

func (d Device) identity() string {
	if d.PoolID == "" {
		return d.DeviceID
	}
	return d.PoolID + "/" + d.DeviceID
}

// Planner is the immutable policy for one placement. Gate/Checker/Policy follow
// the existing default semantics; Topology is consulted for constraints and
// link ranking only when its fields are non-zero.
type Planner struct {
	Gate     reconcile.Gate
	Checker  feasibility.Checker
	Policy   scheduling.Policy
	Topology *topology.Topology
	// Constraint optionally restricts topology candidates (for example a rack
	// or domain affinity). It requires Topology.
	Constraint topology.Constraint
	// Peers are already placed card IDs used by the topology link ranking.
	Peers []string
	// LinkWeights and LinkWeight enable explicit topology link ranking. A zero
	// LinkWeight preserves the base+aggregate policy score exactly.
	LinkWeights topology.Weights
	LinkWeight  float64
}

// Plan is one deterministic placement decision.
type Plan struct {
	Placement     model.Placement
	DeviceID      string
	PoolID        string
	PartitionID   string
	Score         float64
	BaseScore     float64
	TopologyScore int
	Rejected      map[string]string
}

// Validate checks policy values and topology requirements.
func (p Planner) Validate() error {
	if err := p.Policy.Validate(); err != nil {
		return fmt.Errorf("placement: %w", err)
	}
	if p.LinkWeight != 0 {
		if math.IsNaN(p.LinkWeight) || math.IsInf(p.LinkWeight, 0) || p.LinkWeight < 0 || p.LinkWeight > 1 {
			return errors.New("placement: link weight must be finite and in [0,1]")
		}
		if p.LinkWeight > 0 {
			if p.Topology == nil || !p.Topology.Valid() {
				return errors.New("placement: a valid topology is required when link weight is positive")
			}
			if err := p.LinkWeights.Validate(); err != nil {
				return fmt.Errorf("placement: %w", err)
			}
		}
	}
	if p.Topology != nil && !p.Topology.Valid() {
		return errors.New("placement: topology is invalid")
	}
	if p.Constraint != (topology.Constraint{}) {
		if p.Topology == nil || !p.Topology.Valid() {
			return errors.New("placement: a valid topology is required with a topology constraint")
		}
		if err := p.Constraint.Validate(); err != nil {
			return fmt.Errorf("placement: %w", err)
		}
	}
	return nil
}

// Decide evaluates cards with live lease overlays and returns the best feasible
// placement. Gate and feasibility run before scoring; topology constraints and
// device availability are hard filters. Ties break by card ID ascending, then
// device identity ascending.
func (p Planner) Decide(nowMillis int64, pod model.Pod, cards []model.Card, leases []model.Lease, devices []Device) (Plan, error) {
	if err := p.Validate(); err != nil {
		return Plan{}, err
	}
	if nowMillis < 0 {
		return Plan{}, errors.New("placement: nowMillis must be >= 0")
	}
	if pod.ID == "" {
		return Plan{}, errors.New("placement: pod id is required")
	}
	if len(cards) == 0 {
		return Plan{}, errors.New("placement: no cards")
	}
	sortedCards := append([]model.Card(nil), cards...)
	sort.Slice(sortedCards, func(i, j int) bool { return sortedCards[i].ID < sortedCards[j].ID })
	byID := make(map[string]model.Card, len(sortedCards))
	for _, card := range sortedCards {
		if card.ID == "" {
			return Plan{}, errors.New("placement: card has no id")
		}
		if _, duplicate := byID[card.ID]; duplicate {
			return Plan{}, fmt.Errorf("placement: duplicate card %q", card.ID)
		}
		byID[card.ID] = card
	}
	if p.LinkWeight > 0 || p.Constraint != (topology.Constraint{}) {
		for _, card := range sortedCards {
			if !p.Topology.Has(card.ID) {
				return Plan{}, fmt.Errorf("placement: topology is missing card %q", card.ID)
			}
		}
	}
	effectiveCards := make([]model.Card, 0, len(sortedCards))
	effectiveByID := make(map[string]model.Card, len(sortedCards))
	for _, card := range sortedCards {
		effective := lease.EffectiveCard(card, leases)
		effectiveCards = append(effectiveCards, effective)
		effectiveByID[effective.ID] = effective
	}
	devicesByCard := make(map[string][]Device, len(devices))
	for _, device := range devices {
		if device.CardID == "" || device.DeviceID == "" {
			return Plan{}, errors.New("placement: device requires card id and device id")
		}
		devicesByCard[device.CardID] = append(devicesByCard[device.CardID], device)
	}
	for id := range devicesByCard {
		sort.Slice(devicesByCard[id], func(i, j int) bool {
			return devicesByCard[id][i].identity() < devicesByCard[id][j].identity()
		})
	}
	liveDeviceUse := make(map[string]struct{})
	for _, l := range leases {
		if l.State != model.LeasePending && l.State != model.LeaseActive {
			continue
		}
		if l.DeviceID == "" {
			liveDeviceUse["card:"+l.Placement.CardID] = struct{}{}
			continue
		}
		liveDeviceUse[l.DeviceID] = struct{}{}
		if l.PartitionID != "" {
			liveDeviceUse["partition:"+l.Placement.CardID+"\x00"+l.PartitionID] = struct{}{}
		}
	}

	baseGate := p.Gate
	baseGate.NowMillis = nowMillis
	rejected := make(map[string]string)
	feasibleIDs := make([]string, 0, len(sortedCards))
	deviceChoice := make(map[string]Device, len(sortedCards))
	for _, card := range sortedCards {
		effective := effectiveByID[card.ID]
		if decision := baseGate.Check(pod, effective); !decision.Admit {
			rejected[card.ID] = "gate:" + decision.Reason
			continue
		}
		if decision := p.Checker.Check(pod, effective); !decision.Admit {
			rejected[card.ID] = "feasibility:" + decision.Reason
			continue
		}
		if len(devices) > 0 {
			chosen, reason := selectDevice(devicesByCard[card.ID], liveDeviceUse, nowMillis, pod.Slices, pod.MemoryMiB)
			if reason != "" {
				rejected[card.ID] = reason
				continue
			}
			deviceChoice[card.ID] = chosen
		}
		feasibleIDs = append(feasibleIDs, card.ID)
	}
	if len(feasibleIDs) == 0 {
		return Plan{Rejected: rejected}, errors.New("placement: no feasible card")
	}
	if p.Topology != nil && p.Constraint != (topology.Constraint{}) {
		filtered, err := p.Topology.Filter(feasibleIDs, p.Constraint)
		if err != nil {
			return Plan{}, fmt.Errorf("placement: topology filter: %w", err)
		}
		allowed := make(map[string]struct{}, len(filtered))
		for _, id := range filtered {
			allowed[id] = struct{}{}
		}
		next := feasibleIDs[:0]
		for _, id := range feasibleIDs {
			if _, ok := allowed[id]; ok {
				next = append(next, id)
			} else {
				rejected[id] = "topology_constraint"
			}
		}
		feasibleIDs = next
		if len(feasibleIDs) == 0 {
			return Plan{Rejected: rejected}, errors.New("placement: no card satisfies the topology constraint")
		}
	}
	policy := p.Policy
	if policy.Topology == nil {
		policy.Topology = p.Topology
	}
	scoreList, err := policy.Score(scheduling.Request{
		Pod: pod, Inventory: effectiveCards, CandidateIDs: feasibleIDs,
	})
	if err != nil {
		return Plan{}, fmt.Errorf("placement: score: %w", err)
	}
	baseScores := make(map[string]float64, len(scoreList))
	for _, item := range scoreList {
		baseScores[item.CardID] = item.Score
	}
	linkScores := make(map[string]int, len(feasibleIDs))
	if p.LinkWeight > 0 {
		ranked, err := p.Topology.Rank(topology.Request{
			Candidates: feasibleIDs, Peers: p.Peers, Constraint: p.Constraint, Weights: p.LinkWeights,
		})
		if err != nil {
			return Plan{}, fmt.Errorf("placement: topology rank: %w", err)
		}
		for _, item := range ranked {
			linkScores[item.CardID] = item.Score
		}
	}
	best := Plan{Rejected: rejected, Score: math.Inf(-1)}
	found := false
	for _, id := range feasibleIDs {
		base, ok := baseScores[id]
		if !ok {
			rejected[id] = "score_missing"
			continue
		}
		link := linkScores[id]
		linkNormalized := float64(link) * 100 / float64(topology.ScoreMax)
		// LinkWeight is a bounded blend in [0,1], so the combined score stays
		// on the same 0..100 scale as the base policy score.
		combined := (1-p.LinkWeight)*base + p.LinkWeight*linkNormalized
		if !found || combined > best.Score {
			found = true
			best = Plan{
				Placement:     model.Placement{Node: effectiveByID[id].Node, CardID: id},
				Score:         combined,
				BaseScore:     base,
				TopologyScore: link,
				Rejected:      rejected,
			}
			if chosen, ok := deviceChoice[id]; ok {
				best.PoolID = chosen.PoolID
				best.DeviceID = chosen.DeviceID
				best.PartitionID = chosen.PartitionID
			}
		}
	}
	if !found {
		return Plan{Rejected: rejected}, errors.New("placement: no scoreable card")
	}
	return best, nil
}

func selectDevice(devices []Device, live map[string]struct{}, nowMillis int64, slices int, memoryMiB int64) (Device, string) {
	if len(devices) == 0 {
		return Device{}, "device_unavailable"
	}
	for _, device := range devices {
		if !device.Healthy || !device.fits(slices, memoryMiB) {
			continue
		}
		if device.ReadyAtMillis > nowMillis {
			continue
		}
		if device.ClaimUID != "" {
			continue
		}
		if _, used := live["card:"+device.CardID]; used {
			continue
		}
		if _, used := live[device.identity()]; used {
			continue
		}
		if device.PartitionID != "" {
			if _, used := live["partition:"+device.CardID+"\x00"+device.PartitionID]; used {
				continue
			}
		}
		return device, ""
	}
	return Device{}, "device_busy"
}
