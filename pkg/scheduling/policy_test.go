package scheduling

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/topology"
)

var testBaseWeights = scoring.Weights{Interference: 1, Gap: 1, Packing: 0.5}

func testPolicyTopology(t *testing.T) *topology.Topology {
	t.Helper()
	compiled, err := topology.New(topology.Spec{Endpoints: []topology.Endpoint{
		{ID: "card-a", Node: "node-a", Switch: "switch-0", Rack: "rack-0", Domain: "domain-0"},
		{ID: "card-b", Node: "node-b", Switch: "switch-0", Rack: "rack-0", Domain: "domain-0"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	return compiled
}

func testPolicyCards() []model.Card {
	return []model.Card{
		{
			ID: "card-a", Node: "node-a", SliceCount: 4, UsedSlices: 3,
			MemoryMiB: 8192, DeclaredFreeMiB: 2048, MeasuredFreeMiB: 2048, MeasuredUsedMiB: 6144,
		},
		{
			ID: "card-b", Node: "node-b", SliceCount: 4, UsedSlices: 1,
			MemoryMiB: 8192, DeclaredFreeMiB: 7168, MeasuredFreeMiB: 7168, MeasuredUsedMiB: 1024,
		},
	}
}

func legacyScored(pod model.Pod, cards []model.Card, weights scoring.Weights) []ScoredCard {
	scorer := scoring.Scorer{Weights: weights}
	out := make([]ScoredCard, 0, len(cards))
	for _, card := range cards {
		out = append(out, ScoredCard{CardID: card.ID, Score: scorer.Score(pod, card)})
	}
	sortScored(out)
	return out
}

func TestPolicyDefaultParityExact(t *testing.T) {
	topo := testPolicyTopology(t)
	cards := testPolicyCards()
	pod := model.Pod{ID: "pod", Slices: 1, MemoryMiB: 1024}
	want := legacyScored(pod, cards, testBaseWeights)

	policies := []Policy{
		{Base: scoring.Scorer{Weights: testBaseWeights}},
		{Base: scoring.Scorer{Weights: testBaseWeights}, Topology: topo},
		{Base: scoring.Scorer{Weights: testBaseWeights}, Weights: Weights{}},
	}
	for i, policy := range policies {
		if policy.Enabled() {
			t.Fatalf("policy %d should be disabled", i)
		}
		got, err := policy.Score(Request{Pod: pod, Inventory: cards})
		if err != nil {
			t.Fatalf("policy %d: %v", i, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("policy %d scores = %+v, want %+v", i, got, want)
		}
		wantBytes, _ := json.Marshal(want)
		gotBytes, _ := json.Marshal(got)
		if !bytes.Equal(gotBytes, wantBytes) {
			t.Fatalf("policy %d JSON = %s, want %s", i, gotBytes, wantBytes)
		}
	}

	// Candidate selection and input order must not change legacy scores/order.
	got, err := (Policy{Base: scoring.Scorer{Weights: testBaseWeights}, Topology: topo}).Score(Request{
		Pod:          pod,
		Inventory:    []model.Card{cards[1], cards[0]},
		CandidateIDs: []string{"card-b", "card-a"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("subset scores = %+v, want %+v", got, want)
	}
	if bits := math.Float64bits(got[0].Score); bits != math.Float64bits(want[0].Score) {
		t.Fatalf("score bits changed: %x vs %x", bits, math.Float64bits(want[0].Score))
	}
}

func TestPolicyOptInChangesSelectionDeterministically(t *testing.T) {
	topo := testPolicyTopology(t)
	cards := testPolicyCards()
	pod := model.Pod{ID: "pod", Slices: 1, MemoryMiB: 1024}
	legacy, err := (Policy{Base: scoring.Scorer{Weights: testBaseWeights}}).Score(Request{Pod: pod, Inventory: cards})
	if err != nil {
		t.Fatal(err)
	}
	if legacy[0].CardID != "card-a" {
		t.Fatalf("legacy winner = %+v, want card-a", legacy)
	}
	for _, weights := range []Weights{
		{Fragmentation: 100},
		{Topology: 100},
		{Fragmentation: 50, Topology: 50},
	} {
		policy := Policy{
			Base:     scoring.Scorer{Weights: testBaseWeights},
			Weights:  weights,
			Topology: topo,
		}
		var first []byte
		for i := 0; i < 5; i++ {
			got, err := policy.Score(Request{Pod: pod, Inventory: cards})
			if err != nil {
				t.Fatalf("weights %+v: %v", weights, err)
			}
			if len(got) != 2 || got[0].CardID != "card-b" {
				t.Fatalf("weights %+v winner = %+v, want card-b", weights, got)
			}
			if got[0].Score <= got[1].Score {
				t.Fatalf("weights %+v not strictly ordered: %+v", weights, got)
			}
			encoded, _ := json.Marshal(got)
			if first == nil {
				first = encoded
			} else if !bytes.Equal(first, encoded) {
				t.Fatalf("weights %+v non-deterministic: %s vs %s", weights, first, encoded)
			}
		}
	}
}

func TestPolicyOptInUsesFullInventoryScope(t *testing.T) {
	topo := testPolicyTopology(t)
	cards := testPolicyCards()
	pod := model.Pod{ID: "pod", Slices: 1, MemoryMiB: 1024}
	policy := Policy{
		Base:     scoring.Scorer{Weights: testBaseWeights},
		Weights:  Weights{Fragmentation: 100},
		Topology: topo,
	}
	full, err := policy.Score(Request{Pod: pod, Inventory: cards, CandidateIDs: []string{"card-a"}})
	if err != nil {
		t.Fatal(err)
	}
	subset, err := policy.Score(Request{Pod: pod, Inventory: []model.Card{cards[0]}, CandidateIDs: []string{"card-a"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(full) != 1 || len(subset) != 1 {
		t.Fatalf("scores full=%+v subset=%+v", full, subset)
	}
	if full[0].Score == subset[0].Score {
		t.Fatalf("full inventory score %v equals subset score; non-candidate inventory was ignored", full[0].Score)
	}
}

func TestPolicyScoresStayWithinBounds(t *testing.T) {
	topo := testPolicyTopology(t)
	cards := testPolicyCards()
	pod := model.Pod{ID: "pod", Slices: 1, MemoryMiB: 1024}
	for _, weights := range []Weights{
		{Fragmentation: 0.001},
		{Fragmentation: 1, Topology: 1},
		{Fragmentation: 1000, Topology: 0.5},
		{Topology: 1e6},
	} {
		policy := Policy{Base: scoring.Scorer{Weights: testBaseWeights}, Weights: weights, Topology: topo}
		got, err := policy.Score(Request{Pod: pod, Inventory: cards})
		if err != nil {
			t.Fatalf("weights %+v: %v", weights, err)
		}
		for _, item := range got {
			if item.Score < 0 || item.Score > 100 || math.IsNaN(item.Score) || math.IsInf(item.Score, 0) {
				t.Fatalf("weights %+v score %v outside 0..100", weights, item.Score)
			}
		}
	}
}

func TestPolicyZeroBaseUsesOptInWeightsOnly(t *testing.T) {
	topo := testPolicyTopology(t)
	cards := testPolicyCards()
	policy := Policy{
		Weights:  Weights{Fragmentation: 1},
		Topology: topo,
	}
	got, err := policy.Score(Request{Pod: model.Pod{ID: "pod", Slices: 1, MemoryMiB: 1024}, Inventory: cards})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].CardID != "card-b" {
		t.Fatalf("scores = %+v", got)
	}
	if math.Abs(got[0].Score-81.2) > 1e-9 || math.Abs(got[1].Score-50) > 1e-9 {
		t.Fatalf("scores = %+v, want roomy 81.2 and packed 50", got)
	}
}

func TestPolicyFailsClosed(t *testing.T) {
	topo := testPolicyTopology(t)
	cards := testPolicyCards()
	pod := model.Pod{ID: "pod", Slices: 1, MemoryMiB: 1024}
	enabled := Weights{Fragmentation: 1}

	t.Run("negative new weight", func(t *testing.T) {
		_, err := (Policy{Base: scoring.Scorer{Weights: testBaseWeights}, Weights: Weights{Fragmentation: -1}, Topology: topo}).
			Score(Request{Pod: pod, Inventory: cards})
		if !errors.Is(err, ErrInvalidPolicy) {
			t.Fatalf("error = %v, want ErrInvalidPolicy", err)
		}
	})
	t.Run("NaN new weight", func(t *testing.T) {
		_, err := (Policy{Base: scoring.Scorer{Weights: testBaseWeights}, Weights: Weights{Topology: math.NaN()}, Topology: topo}).
			Score(Request{Pod: pod, Inventory: cards})
		if !errors.Is(err, ErrInvalidPolicy) {
			t.Fatalf("error = %v, want ErrInvalidPolicy", err)
		}
	})
	t.Run("positive weight without topology", func(t *testing.T) {
		_, err := (Policy{Base: scoring.Scorer{Weights: testBaseWeights}, Weights: enabled}).
			Score(Request{Pod: pod, Inventory: cards})
		if !errors.Is(err, ErrInvalidPolicy) {
			t.Fatalf("error = %v, want ErrInvalidPolicy", err)
		}
	})
	t.Run("invalid topology pointer", func(t *testing.T) {
		var zero topology.Topology
		_, err := (Policy{Base: scoring.Scorer{Weights: testBaseWeights}, Weights: enabled, Topology: &zero}).
			Score(Request{Pod: pod, Inventory: cards})
		if !errors.Is(err, ErrInvalidPolicy) {
			t.Fatalf("error = %v, want ErrInvalidPolicy", err)
		}
	})
	t.Run("negative base weight", func(t *testing.T) {
		_, err := (Policy{Base: scoring.Scorer{Weights: scoring.Weights{Interference: -1}}, Weights: enabled, Topology: topo}).
			Score(Request{Pod: pod, Inventory: cards})
		if !errors.Is(err, ErrInvalidPolicy) {
			t.Fatalf("error = %v, want ErrInvalidPolicy", err)
		}
	})
	t.Run("missing card mapping", func(t *testing.T) {
		inventory := append(append([]model.Card(nil), cards...), model.Card{
			ID: "card-x", Node: "node-x", SliceCount: 4, MemoryMiB: 8192,
			DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192,
		})
		_, err := (Policy{Base: scoring.Scorer{Weights: testBaseWeights}, Weights: enabled, Topology: topo}).
			Score(Request{Pod: pod, Inventory: inventory, CandidateIDs: []string{"card-a"}})
		if !errors.Is(err, topology.ErrUnknownEndpoint) {
			t.Fatalf("error = %v, want topology.ErrUnknownEndpoint", err)
		}
	})
	t.Run("node mapping mismatch", func(t *testing.T) {
		inventory := append([]model.Card(nil), cards...)
		inventory[0].Node = "node-other"
		_, err := (Policy{Base: scoring.Scorer{Weights: testBaseWeights}, Weights: enabled, Topology: topo}).
			Score(Request{Pod: pod, Inventory: inventory})
		if !errors.Is(err, topology.ErrUnknownEndpoint) {
			t.Fatalf("error = %v, want topology.ErrUnknownEndpoint", err)
		}
	})
	t.Run("unknown candidate", func(t *testing.T) {
		_, err := (Policy{Base: scoring.Scorer{Weights: testBaseWeights}, Weights: enabled, Topology: topo}).
			Score(Request{Pod: pod, Inventory: cards, CandidateIDs: []string{"card-missing"}})
		if !errors.Is(err, ErrUnknownCard) {
			t.Fatalf("error = %v, want ErrUnknownCard", err)
		}
	})
	t.Run("duplicate candidate", func(t *testing.T) {
		_, err := (Policy{Base: scoring.Scorer{Weights: testBaseWeights}, Weights: enabled, Topology: topo}).
			Score(Request{Pod: pod, Inventory: cards, CandidateIDs: []string{"card-a", "card-a"}})
		if !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("error = %v, want ErrInvalidRequest", err)
		}
	})
	t.Run("duplicate inventory", func(t *testing.T) {
		inventory := append(append([]model.Card(nil), cards...), cards[0])
		_, err := (Policy{Base: scoring.Scorer{Weights: testBaseWeights}, Weights: enabled, Topology: topo}).
			Score(Request{Pod: pod, Inventory: inventory})
		if !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("error = %v, want ErrInvalidRequest", err)
		}
	})
	t.Run("insufficient capacity", func(t *testing.T) {
		_, err := (Policy{Base: scoring.Scorer{Weights: testBaseWeights}, Weights: enabled, Topology: topo}).
			Score(Request{Pod: model.Pod{ID: "pod", Slices: 2, MemoryMiB: 1024}, Inventory: cards, CandidateIDs: []string{"card-a"}})
		if !errors.Is(err, topology.ErrInsufficientCapacity) {
			t.Fatalf("error = %v, want topology.ErrInsufficientCapacity", err)
		}
	})
	t.Run("negative pod", func(t *testing.T) {
		_, err := (Policy{Base: scoring.Scorer{Weights: testBaseWeights}, Weights: enabled, Topology: topo}).
			Score(Request{Pod: model.Pod{ID: "pod", Slices: -1}, Inventory: cards})
		if !errors.Is(err, topology.ErrInvalidRequest) {
			t.Fatalf("error = %v, want topology.ErrInvalidRequest", err)
		}
	})
}

func TestPolicyEmptyCandidates(t *testing.T) {
	topo := testPolicyTopology(t)
	policy := Policy{Base: scoring.Scorer{Weights: testBaseWeights}, Weights: Weights{Fragmentation: 1}, Topology: topo}
	got, err := policy.Score(Request{Pod: model.Pod{ID: "pod", Slices: 1, MemoryMiB: 1024}})
	if err != nil || len(got) != 0 {
		t.Fatalf("empty inventory = %+v, %v", got, err)
	}
}
