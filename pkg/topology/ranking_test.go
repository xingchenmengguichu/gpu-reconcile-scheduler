package topology

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestRankExactScoresSinglePeer(t *testing.T) {
	topo := mustTopology(t, testSpec())
	all := []string{"card-5", "card-4", "card-3", "card-2", "card-1", "card-0"}
	cases := []struct {
		name    string
		weights Weights
		want    []Ranked
	}{
		{
			name:    "locality",
			weights: Weights{Locality: 1},
			want: []Ranked{
				{CardID: "card-0", Score: 1000},
				{CardID: "card-1", Score: 1000},
				{CardID: "card-2", Score: 750},
				{CardID: "card-3", Score: 500},
				{CardID: "card-4", Score: 250},
				{CardID: "card-5", Score: 0},
			},
		},
		{
			name:    "bandwidth",
			weights: Weights{Bandwidth: 1},
			want: []Ranked{
				{CardID: "card-1", Score: 1000},
				{CardID: "card-2", Score: 500},
				{CardID: "card-0", Score: 0},
				{CardID: "card-3", Score: 0},
				{CardID: "card-4", Score: 0},
				{CardID: "card-5", Score: 0},
			},
		},
		{
			name:    "fault domain",
			weights: Weights{FaultDomain: 1},
			want: []Ranked{
				{CardID: "card-5", Score: 1000},
				{CardID: "card-0", Score: 0},
				{CardID: "card-1", Score: 0},
				{CardID: "card-2", Score: 0},
				{CardID: "card-3", Score: 0},
				{CardID: "card-4", Score: 0},
			},
		},
		{
			name:    "combined integer floor",
			weights: Weights{Locality: 2, FaultDomain: 1, Bandwidth: 3},
			want: []Ranked{
				{CardID: "card-1", Score: 833},
				{CardID: "card-2", Score: 500},
				{CardID: "card-0", Score: 333},
				{CardID: "card-3", Score: 166},
				{CardID: "card-5", Score: 166},
				{CardID: "card-4", Score: 83},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := topo.Rank(Request{
				Candidates: all,
				Peers:      []string{"card-0"},
				Weights:    tc.weights,
			})
			if err != nil {
				t.Fatalf("Rank: %v", err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("Rank = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestRankMultiplePeersAveragesDeterministically(t *testing.T) {
	topo := mustTopology(t, testSpec())
	got, err := topo.Rank(Request{
		Candidates: []string{"card-2"},
		Peers:      []string{"card-0", "card-5"},
		Weights:    Weights{Locality: 1, FaultDomain: 1, Bandwidth: 1},
	})
	if err != nil {
		t.Fatalf("Rank: %v", err)
	}
	want := []Ranked{{CardID: "card-2", Score: 375}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Rank = %+v, want %+v", got, want)
	}
}

func TestRankNoPeersAndTieBreakByID(t *testing.T) {
	topo := mustTopology(t, testSpec())
	for _, candidates := range [][]string{
		{"card-4", "card-0", "card-2"},
		{"card-2", "card-4", "card-0"},
	} {
		got, err := topo.Rank(Request{
			Candidates: candidates,
			Weights:    Weights{Locality: 1},
		})
		if err != nil {
			t.Fatalf("Rank: %v", err)
		}
		want := []Ranked{
			{CardID: "card-0", Score: 0},
			{CardID: "card-2", Score: 0},
			{CardID: "card-4", Score: 0},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("Rank = %+v, want %+v", got, want)
		}
	}
}

func TestRankDeterministicAcrossInputOrders(t *testing.T) {
	topo := mustTopology(t, testSpec())
	base := Request{
		Candidates: []string{"card-5", "card-4", "card-3", "card-2", "card-1", "card-0"},
		Peers:      []string{"card-0", "card-5"},
		Weights:    Weights{Locality: 2, FaultDomain: 1, Bandwidth: 1},
	}
	want, err := topo.Rank(base)
	if err != nil {
		t.Fatalf("Rank: %v", err)
	}
	reordered := Request{
		Candidates: []string{"card-3", "card-0", "card-4", "card-1", "card-5", "card-2"},
		Peers:      []string{"card-5", "card-0"},
		Weights:    base.Weights,
	}
	got, err := topo.Rank(reordered)
	if err != nil {
		t.Fatalf("Rank reordered: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Rank depends on input order: %+v vs %+v", got, want)
	}
}

func TestRankConstraintAndMissingCandidates(t *testing.T) {
	topo := mustTopology(t, testSpec())
	got, err := topo.Rank(Request{
		Candidates: []string{"missing", "card-2", "card-0", "card-1"},
		Peers:      []string{"card-0"},
		Constraint: Constraint{Node: "node-0"},
		Weights:    Weights{Locality: 1},
	})
	if err != nil {
		t.Fatalf("Rank: %v", err)
	}
	want := []Ranked{
		{CardID: "card-0", Score: 1000},
		{CardID: "card-1", Score: 1000},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Rank = %+v, want %+v", got, want)
	}

	got, err = topo.Rank(Request{
		Candidates: []string{"missing"},
		Peers:      []string{"card-0"},
		Weights:    Weights{Locality: 1},
	})
	if err != nil {
		t.Fatalf("Rank all-missing: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("Rank all-missing = %+v, want empty", got)
	}

	got, err = topo.Rank(Request{
		Candidates: nil,
		Peers:      []string{"card-0"},
		Weights:    Weights{Locality: 1},
	})
	if err != nil {
		t.Fatalf("Rank empty: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("Rank empty = %+v, want empty", got)
	}
}

func TestRankRejectsInvalidRequests(t *testing.T) {
	topo := mustTopology(t, testSpec())
	long := strings.Repeat("a", MaxLabelBytes+1)
	cases := []struct {
		name string
		req  Request
		want error
	}{
		{
			name: "zero weights",
			req:  Request{Candidates: []string{"card-0"}},
			want: ErrInvalidWeights,
		},
		{
			name: "negative weight",
			req:  Request{Candidates: []string{"card-0"}, Weights: Weights{Locality: -1}},
			want: ErrInvalidWeights,
		},
		{
			name: "oversized weight",
			req:  Request{Candidates: []string{"card-0"}, Weights: Weights{Bandwidth: MaxWeight + 1}},
			want: ErrInvalidWeights,
		},
		{
			name: "invalid constraint",
			req: Request{
				Candidates: []string{"card-0"},
				Constraint: Constraint{Rack: long},
				Weights:    Weights{Locality: 1},
			},
			want: ErrInvalidConstraint,
		},
		{
			name: "unknown peer",
			req: Request{
				Candidates: []string{"card-0"},
				Peers:      []string{"missing"},
				Weights:    Weights{Locality: 1},
			},
			want: ErrUnknownEndpoint,
		},
		{
			name: "duplicate peer",
			req: Request{
				Candidates: []string{"card-0"},
				Peers:      []string{"card-1", "card-1"},
				Weights:    Weights{Locality: 1},
			},
			want: ErrDuplicatePeer,
		},
		{
			name: "invalid peer id",
			req: Request{
				Candidates: []string{"card-0"},
				Peers:      []string{""},
				Weights:    Weights{Locality: 1},
			},
			want: ErrInvalidRequest,
		},
		{
			name: "duplicate candidate",
			req: Request{
				Candidates: []string{"card-0", "card-0"},
				Weights:    Weights{Locality: 1},
			},
			want: ErrDuplicateCandidate,
		},
		{
			name: "invalid candidate",
			req: Request{
				Candidates: []string{"card-0\u0000"},
				Weights:    Weights{Locality: 1},
			},
			want: ErrInvalidRequest,
		},
		{
			name: "candidate limit",
			req: Request{
				Candidates: make([]string, MaxCandidates+1),
				Weights:    Weights{Locality: 1},
			},
			want: ErrLimitExceeded,
		},
		{
			name: "peer limit",
			req: Request{
				Candidates: []string{"card-0"},
				Peers:      make([]string, MaxPeers+1),
				Weights:    Weights{Locality: 1},
			},
			want: ErrLimitExceeded,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := topo.Rank(tc.req)
			if err == nil || got != nil {
				t.Fatalf("Rank = (%+v, %v), want (nil, error)", got, err)
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("error = %v, want errors.Is %v", err, tc.want)
			}
		})
	}
}

func TestRankBoundsAndMaximumWeights(t *testing.T) {
	topo := mustTopology(t, testSpec())
	all := []string{"card-0", "card-1", "card-2", "card-3", "card-4", "card-5"}
	got, err := topo.Rank(Request{
		Candidates: all,
		Peers:      []string{"card-0", "card-5"},
		Weights:    Weights{Locality: MaxWeight, FaultDomain: MaxWeight, Bandwidth: MaxWeight},
	})
	if err != nil {
		t.Fatalf("Rank: %v", err)
	}
	if len(got) != len(all) {
		t.Fatalf("Rank returned %d results, want %d", len(got), len(all))
	}
	for _, item := range got {
		if item.Score < 0 || item.Score > ScoreMax {
			t.Fatalf("score out of range: %+v", item)
		}
	}
	// card-1 has locality 1000 and NVLink 1000 against card-0, and differs
	// from card-5's domain. Averaging still yields a bounded integer score.
	byID := make(map[string]int, len(got))
	for _, item := range got {
		byID[item.CardID] = item.Score
	}
	if got[0].CardID != "card-1" {
		t.Fatalf("top candidate = %+v, want card-1", got[0])
	}
	if byID["card-1"] < 0 || byID["card-1"] > ScoreMax {
		t.Fatalf("card-1 score out of range: %d", byID["card-1"])
	}
}

func TestRankPairLimit(t *testing.T) {
	const endpoints = 5000
	spec := Spec{Endpoints: make([]Endpoint, endpoints)}
	ids := make([]string, endpoints)
	for i := range spec.Endpoints {
		id := fmt.Sprintf("card-%05d", i)
		ids[i] = id
		spec.Endpoints[i] = Endpoint{
			ID: id, Node: "node-0", Switch: "switch-0", Rack: "rack-0", Domain: "domain-0",
		}
	}
	topo := mustTopology(t, spec)
	_, err := topo.Rank(Request{
		Candidates: ids,
		Peers:      ids[:3000],
		Weights:    Weights{Locality: 1},
	})
	if !errors.Is(err, ErrLimitExceeded) {
		t.Fatalf("pair limit error = %v, want ErrLimitExceeded", err)
	}
}
