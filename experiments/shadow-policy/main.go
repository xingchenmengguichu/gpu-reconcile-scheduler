// Command shadow-policy evaluates baseline and candidate gate/scoring policies
// side by side over deterministic JSONL requests.
//
// It is a pure offline shadow evaluation: it calls reconcile.Gate.Check,
// scoring.Scorer.Score, and preempt.Plan only. It never binds, reserves,
// evicts, or mutates leases, devices, or cluster state. Output is one
// deterministic JSON object per input record, in input order.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"sort"
	"strings"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/preempt"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
)

const (
	maxLineBytes      = 1 << 20
	maxCardsPerRecord = 1024
	maxVictimsPerReq  = 4096
)

type policy struct {
	MarginMiB    int64
	MaxAgeMillis int64
	Interference float64
	Gap          float64
	Packing      float64
}

func defaultPolicy() policy {
	return policy{
		MarginMiB:    128,
		MaxAgeMillis: 0,
		Interference: 1,
		Gap:          1,
		Packing:      0.5,
	}
}

func (p policy) validate(name string) error {
	if p.MarginMiB < 0 {
		return fmt.Errorf("%s margin_mib must be non-negative", name)
	}
	if p.MaxAgeMillis < 0 {
		return fmt.Errorf("%s max_age_millis must be non-negative", name)
	}
	for _, weight := range []struct {
		label string
		value float64
	}{
		{"interference", p.Interference},
		{"gap", p.Gap},
		{"packing", p.Packing},
	} {
		if math.IsNaN(weight.value) || math.IsInf(weight.value, 0) || weight.value < 0 {
			return fmt.Errorf("%s %s weight must be finite and non-negative", name, weight.label)
		}
	}
	return nil
}

func (p policy) gate(nowMillis int64) reconcile.Gate {
	return reconcile.Gate{
		MarginMiB:    p.MarginMiB,
		MaxAgeMillis: p.MaxAgeMillis,
		NowMillis:    nowMillis,
	}
}

func (p policy) scorer() scoring.Scorer {
	return scoring.Scorer{Weights: scoring.Weights{
		Interference: p.Interference,
		Gap:          p.Gap,
		Packing:      p.Packing,
	}}
}

// shadowRequest is one deterministic JSONL input record. Protocol types keep
// the ordered-card and pod contract shared with the extender.
type shadowRequest struct {
	RequestID string            `json:"request_id"`
	NowMillis int64             `json:"now_millis,omitempty"`
	Pod       protocol.Pod      `json:"pod"`
	Cards     []protocol.Card   `json:"cards"`
	Victims   []protocol.Victim `json:"victims,omitempty"`
}

type preemptResult struct {
	Feasible bool     `json:"feasible"`
	Reason   string   `json:"reason,omitempty"`
	Order    []string `json:"order"`
}

type cardResult struct {
	CardID     string         `json:"card_id"`
	GateAdmit  bool           `json:"gate_admit"`
	GateReason string         `json:"gate_reason"`
	Score      float64        `json:"score"`
	Preempt    *preemptResult `json:"preempt,omitempty"`
}

type policyResult struct {
	ChosenCard string       `json:"chosen_card"`
	GateReason string       `json:"gate_reason"`
	Score      float64      `json:"score"`
	Cards      []cardResult `json:"cards"`
}

type diffResult struct {
	Changed           bool    `json:"changed"`
	ChosenCardChanged bool    `json:"chosen_card_changed"`
	GateReasonChanged bool    `json:"gate_reason_changed"`
	ScoreDelta        float64 `json:"score_delta"`
	PreemptChanged    bool    `json:"preempt_changed"`
	CardsChanged      bool    `json:"cards_changed"`
}

type outputRecord struct {
	RequestID string       `json:"request_id"`
	Baseline  policyResult `json:"baseline"`
	Candidate policyResult `json:"candidate"`
	Diff      diffResult   `json:"diff"`
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("shadow-policy", flag.ContinueOnError)
	fs.SetOutput(stderr)
	input := fs.String("in", "", "JSONL request file; reads standard input when empty")
	base := defaultPolicy()
	candidate := defaultPolicy()
	addPolicyFlags(fs, "baseline", &base)
	addPolicyFlags(fs, "candidate", &candidate)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if err := base.validate("baseline"); err != nil {
		fmt.Fprintf(stderr, "shadow-policy: %v\n", err)
		return 2
	}
	if err := candidate.validate("candidate"); err != nil {
		fmt.Fprintf(stderr, "shadow-policy: %v\n", err)
		return 2
	}
	data, err := readInput(*input, stdin)
	if err != nil {
		fmt.Fprintf(stderr, "shadow-policy: %v\n", err)
		return 1
	}
	records, err := decodeInput(data)
	if err != nil {
		fmt.Fprintf(stderr, "shadow-policy: %v\n", err)
		return 1
	}
	encoder := json.NewEncoder(stdout)
	encoder.SetEscapeHTML(false)
	for _, req := range records {
		baseResult := evaluatePolicy(req, base)
		candidateResult := evaluatePolicy(req, candidate)
		out := outputRecord{
			RequestID: req.RequestID,
			Baseline:  baseResult,
			Candidate: candidateResult,
			Diff:      diffPolicies(baseResult, candidateResult),
		}
		if err := encoder.Encode(out); err != nil {
			fmt.Fprintf(stderr, "shadow-policy: write output: %v\n", err)
			return 1
		}
	}
	return 0
}

func addPolicyFlags(fs *flag.FlagSet, prefix string, p *policy) {
	fs.Int64Var(&p.MarginMiB, prefix+"-margin-mib", p.MarginMiB, prefix+" reconciliation gate margin MiB")
	fs.Int64Var(&p.MaxAgeMillis, prefix+"-max-age-millis", p.MaxAgeMillis, prefix+" gate max sample age millis (0 disables)")
	fs.Float64Var(&p.Interference, prefix+"-interference-weight", p.Interference, prefix+" scoring interference weight")
	fs.Float64Var(&p.Gap, prefix+"-gap-weight", p.Gap, prefix+" scoring gap weight")
	fs.Float64Var(&p.Packing, prefix+"-packing-weight", p.Packing, prefix+" scoring packing weight")
}

func readInput(name string, stdin io.Reader) ([]byte, error) {
	if name == "" {
		if stdin == nil {
			return nil, fmt.Errorf("standard input is unavailable")
		}
		return io.ReadAll(stdin)
	}
	return os.ReadFile(name)
}

func decodeInput(data []byte) ([]shadowRequest, error) {
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 0, 64*1024), maxLineBytes)
	records := make([]shadowRequest, 0)
	seenIDs := make(map[string]struct{})
	lineNumber := 0
	for scanner.Scan() {
		lineNumber++
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			return nil, fmt.Errorf("line %d: empty record", lineNumber)
		}
		var req shadowRequest
		decoder := json.NewDecoder(bytes.NewReader(line))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&req); err != nil {
			if errors.Is(err, io.EOF) {
				return nil, fmt.Errorf("line %d: empty record", lineNumber)
			}
			return nil, fmt.Errorf("line %d: decode record: %w", lineNumber, err)
		}
		var extra any
		if err := decoder.Decode(&extra); err != io.EOF {
			if err == nil {
				return nil, fmt.Errorf("line %d: record must contain one JSON object", lineNumber)
			}
			return nil, fmt.Errorf("line %d: decode record: %w", lineNumber, err)
		}
		if err := validateRequest(req); err != nil {
			return nil, fmt.Errorf("line %d: %w", lineNumber, err)
		}
		if _, duplicate := seenIDs[req.RequestID]; duplicate {
			return nil, fmt.Errorf("line %d: duplicate request_id %q", lineNumber, req.RequestID)
		}
		seenIDs[req.RequestID] = struct{}{}
		records = append(records, req)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read JSONL: %w", err)
	}
	if len(records) == 0 {
		return nil, fmt.Errorf("input has no records")
	}
	return records, nil
}

func validateRequest(req shadowRequest) error {
	if strings.TrimSpace(req.RequestID) == "" {
		return fmt.Errorf("request_id is required")
	}
	if req.NowMillis < 0 {
		return fmt.Errorf("request %q: now_millis must be non-negative", req.RequestID)
	}
	if strings.TrimSpace(req.Pod.ID) == "" {
		return fmt.Errorf("request %q: pod id is required", req.RequestID)
	}
	pod := req.Pod
	if pod.Slices < 0 || pod.MemoryMiB < 0 || pod.Priority < 0 || pod.DeadlineMillis < 0 {
		return fmt.Errorf("request %q: pod has a negative field", req.RequestID)
	}
	if len(req.Cards) == 0 {
		return fmt.Errorf("request %q: cards is required", req.RequestID)
	}
	if len(req.Cards) > maxCardsPerRecord {
		return fmt.Errorf("request %q: too many cards (%d > %d)", req.RequestID, len(req.Cards), maxCardsPerRecord)
	}
	cardByID := make(map[string]protocol.Card, len(req.Cards))
	for _, card := range req.Cards {
		if strings.TrimSpace(card.ID) == "" {
			return fmt.Errorf("request %q: card id is required", req.RequestID)
		}
		if _, duplicate := cardByID[card.ID]; duplicate {
			return fmt.Errorf("request %q: duplicate card id %q", req.RequestID, card.ID)
		}
		if card.MemoryMiB <= 0 || card.SliceCount <= 0 {
			return fmt.Errorf("request %q: card %q capacity must be positive", req.RequestID, card.ID)
		}
		if card.UsedSlices < 0 || card.UsedSlices > card.SliceCount {
			return fmt.Errorf("request %q: card %q used_slices is out of range", req.RequestID, card.ID)
		}
		if card.DeclaredFreeMiB < 0 || card.DeclaredFreeMiB > card.MemoryMiB ||
			card.MeasuredFreeMiB < 0 || card.MeasuredFreeMiB > card.MemoryMiB ||
			card.MeasuredUsedMiB < 0 || card.MeasuredUsedMiB > card.MemoryMiB ||
			card.SensitiveUsedMiB < 0 || card.SensitiveUsedMiB > card.MeasuredUsedMiB {
			return fmt.Errorf("request %q: card %q memory field is out of range", req.RequestID, card.ID)
		}
		if !model.ValidMemorySplit(card.MemoryMiB, card.MeasuredFreeMiB, card.MeasuredUsedMiB) {
			return fmt.Errorf("request %q: card %q measured memory exceeds capacity", req.RequestID, card.ID)
		}
		if card.MeasuredAtMillis < 0 {
			return fmt.Errorf("request %q: card %q measured_at_millis must be non-negative", req.RequestID, card.ID)
		}
		cardByID[card.ID] = card
	}
	if len(req.Victims) > maxVictimsPerReq {
		return fmt.Errorf("request %q: too many victims (%d > %d)", req.RequestID, len(req.Victims), maxVictimsPerReq)
	}
	seenVictims := make(map[string]struct{}, len(req.Victims))
	for _, victim := range req.Victims {
		if strings.TrimSpace(victim.LeaseID) == "" {
			return fmt.Errorf("request %q: victim lease_id is required", req.RequestID)
		}
		if _, duplicate := seenVictims[victim.LeaseID]; duplicate {
			return fmt.Errorf("request %q: duplicate victim lease_id %q", req.RequestID, victim.LeaseID)
		}
		seenVictims[victim.LeaseID] = struct{}{}
		if victim.CardID == "" {
			return fmt.Errorf("request %q: victim %q card_id is required", req.RequestID, victim.LeaseID)
		}
		if _, ok := cardByID[victim.CardID]; !ok {
			return fmt.Errorf("request %q: victim %q references unknown card %q", req.RequestID, victim.LeaseID, victim.CardID)
		}
		if victim.MemoryMiB < 0 || victim.Slices < 0 {
			return fmt.Errorf("request %q: victim %q has a negative resource", req.RequestID, victim.LeaseID)
		}
		if math.IsNaN(victim.RestartCost) || math.IsInf(victim.RestartCost, 0) || victim.RestartCost < 0 {
			return fmt.Errorf("request %q: victim %q restart_cost must be finite and non-negative", req.RequestID, victim.LeaseID)
		}
	}
	return nil
}

func toPod(p protocol.Pod) model.Pod {
	return model.Pod{
		ID:             p.ID,
		Slices:         p.Slices,
		MemoryMiB:      p.MemoryMiB,
		DeadlineMillis: p.DeadlineMillis,
		Priority:       p.Priority,
		Tenant:         p.Tenant,
		Sensitive:      p.Sensitive,
	}
}

func toCard(c protocol.Card) model.Card {
	return model.Card{
		ID:               c.ID,
		Node:             c.Node,
		Form:             model.Form(c.Form),
		SliceCount:       c.SliceCount,
		UsedSlices:       c.UsedSlices,
		MemoryMiB:        c.MemoryMiB,
		DeclaredFreeMiB:  c.DeclaredFreeMiB,
		MeasuredFreeMiB:  c.MeasuredFreeMiB,
		MeasuredUsedMiB:  c.MeasuredUsedMiB,
		SensitiveUsedMiB: c.SensitiveUsedMiB,
		MeasuredAtMillis: c.MeasuredAtMillis,
		Stale:            c.Stale,
	}
}

func evaluatePolicy(req shadowRequest, p policy) policyResult {
	pod := toPod(req.Pod)
	cards := make([]model.Card, 0, len(req.Cards))
	for _, card := range req.Cards {
		cards = append(cards, toCard(card))
	}
	sort.Slice(cards, func(i, j int) bool { return cards[i].ID < cards[j].ID })
	victims := make([]preempt.Victim, 0, len(req.Victims))
	for _, victim := range req.Victims {
		victims = append(victims, preempt.Victim{
			LeaseID:     victim.LeaseID,
			PodID:       victim.PodID,
			CardID:      victim.CardID,
			Priority:    victim.Priority,
			RestartCost: victim.RestartCost,
			MemoryMiB:   victim.MemoryMiB,
			Slices:      victim.Slices,
		})
	}
	gate := p.gate(req.NowMillis)
	scorer := p.scorer()
	result := policyResult{Cards: make([]cardResult, 0, len(cards))}
	for _, card := range cards {
		decision := gate.Check(pod, card)
		cardOut := cardResult{
			CardID:     card.ID,
			GateAdmit:  decision.Admit,
			GateReason: decision.Reason,
			Score:      scorer.Score(pod, card),
		}
		if !decision.Admit {
			plan := preempt.Plan(preempt.Request{
				Pod:         pod,
				Card:        card,
				Victims:     victims,
				Gate:        gate,
				PrioritySet: req.Pod.PrioritySet,
			})
			order := make([]string, 0, len(plan.Order))
			order = append(order, plan.Order...)
			cardOut.Preempt = &preemptResult{Feasible: plan.Feasible, Reason: plan.Reason, Order: order}
		}
		result.Cards = append(result.Cards, cardOut)
	}

	bestAdmit := -1
	for i := range result.Cards {
		card := result.Cards[i]
		if !card.GateAdmit {
			continue
		}
		if bestAdmit < 0 || card.Score > result.Cards[bestAdmit].Score {
			bestAdmit = i
		}
	}
	if bestAdmit >= 0 {
		chosen := result.Cards[bestAdmit]
		result.ChosenCard = chosen.CardID
		result.GateReason = chosen.GateReason
		result.Score = chosen.Score
		return result
	}
	bestFallback := -1
	for i := range result.Cards {
		card := result.Cards[i]
		if card.Preempt == nil || !card.Preempt.Feasible {
			continue
		}
		if bestFallback < 0 {
			bestFallback = i
			continue
		}
		previous := result.Cards[bestFallback]
		if card.Score > previous.Score || (card.Score == previous.Score && len(card.Preempt.Order) < len(previous.Preempt.Order)) {
			bestFallback = i
		}
	}
	if bestFallback >= 0 {
		chosen := result.Cards[bestFallback]
		result.ChosenCard = chosen.CardID
		result.GateReason = chosen.GateReason
		result.Score = chosen.Score
		return result
	}
	result.GateReason = "no_eligible_card"
	return result
}

func diffPolicies(baseline, candidate policyResult) diffResult {
	diff := diffResult{
		ChosenCardChanged: baseline.ChosenCard != candidate.ChosenCard,
		GateReasonChanged: baseline.GateReason != candidate.GateReason,
		ScoreDelta:        candidate.Score - baseline.Score,
	}
	if diff.ScoreDelta == 0 {
		diff.ScoreDelta = 0
	}
	cardsChanged := len(baseline.Cards) != len(candidate.Cards)
	preemptChanged := false
	for i := 0; !cardsChanged && i < len(baseline.Cards); i++ {
		left, right := baseline.Cards[i], candidate.Cards[i]
		if left.CardID != right.CardID || left.GateAdmit != right.GateAdmit ||
			left.GateReason != right.GateReason || left.Score != right.Score ||
			!preemptEqual(left.Preempt, right.Preempt) {
			cardsChanged = true
		}
		if !preemptEqual(left.Preempt, right.Preempt) {
			preemptChanged = true
		}
	}
	diff.PreemptChanged = preemptChanged
	diff.CardsChanged = cardsChanged
	diff.Changed = diff.ChosenCardChanged || diff.GateReasonChanged || diff.ScoreDelta != 0 || diff.PreemptChanged || diff.CardsChanged
	return diff
}

func preemptEqual(a, b *preemptResult) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	if a.Feasible != b.Feasible || a.Reason != b.Reason || len(a.Order) != len(b.Order) {
		return false
	}
	for i := range a.Order {
		if a.Order[i] != b.Order[i] {
			return false
		}
	}
	return true
}
