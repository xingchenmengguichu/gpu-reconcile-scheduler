package topology

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/nodemap"
)

func TestCardIDsAndFilterCardsAdapter(t *testing.T) {
	topo := mustTopology(t, testSpec())
	cards := []model.Card{
		{ID: "card-3", Node: "ignored-node"},
		{ID: "card-1", Node: "ignored-node"},
		{ID: "missing"},
	}
	ids, err := CardIDs(cards)
	if err != nil {
		t.Fatalf("CardIDs: %v", err)
	}
	wantIDs := []string{"card-3", "card-1", "missing"}
	if !reflect.DeepEqual(ids, wantIDs) {
		t.Fatalf("CardIDs = %v, want %v", ids, wantIDs)
	}

	got, err := topo.FilterCards(cards, Constraint{})
	if err != nil {
		t.Fatalf("FilterCards: %v", err)
	}
	if want := []string{"card-1", "card-3"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("FilterCards = %v, want %v", got, want)
	}
	got, err = topo.FilterCards(cards, Constraint{Rack: "rack-0"})
	if err != nil {
		t.Fatalf("FilterCards rack: %v", err)
	}
	if want := []string{"card-1", "card-3"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("FilterCards rack = %v, want %v", got, want)
	}
}

func TestCardIDsForNodeWithAliases(t *testing.T) {
	cards := []model.Card{
		{ID: "gpu-a/card-0", Node: "gpu-a"},
		{ID: "gpu-a/card-1", Node: "gpu-a"},
		{ID: "node-b/card-0", Node: "node-b"},
	}
	ids, err := CardIDsForNode(cards, "gpu-a", nil)
	if err != nil || !reflect.DeepEqual(ids, []string{"gpu-a/card-0", "gpu-a/card-1"}) {
		t.Fatalf("exact CardIDsForNode = %v, %v", ids, err)
	}
	mapping, err := nodemap.ParseJSON([]byte(`{"nodes":[{"canonical":"node-a","aliases":["gpu-a"]},{"canonical":"node-b"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	ids, err = CardIDsForNode(cards, "node-a", mapping)
	if err != nil || !reflect.DeepEqual(ids, []string{"gpu-a/card-0", "gpu-a/card-1"}) {
		t.Fatalf("aliased CardIDsForNode = %v, %v", ids, err)
	}
	if exact, err := CardIDsForNode(cards, "node-a", nil); err != nil || len(exact) != 0 {
		t.Fatalf("exact unmatched CardIDsForNode = %v, %v; want empty, nil", exact, err)
	}
	unknown, err := nodemap.ParseJSON([]byte(`{"nodes":[{"canonical":"node-b"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := CardIDsForNode(cards, "node-a", unknown); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("unknown alias error = %v", err)
	}
	if _, err := CardIDsForNode(cards, "", nil); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("empty node error = %v", err)
	}
}

func TestCardIDsRejectsInvalidInventory(t *testing.T) {
	if ids, err := CardIDs(nil); err != nil || len(ids) != 0 {
		t.Fatalf("CardIDs(nil) = %v, %v; want empty, nil", ids, err)
	}
	if _, err := CardIDs([]model.Card{{ID: "card-0"}, {ID: "card-0"}}); !errors.Is(err, ErrDuplicateCandidate) {
		t.Fatalf("duplicate card error = %v", err)
	}
	if _, err := CardIDs([]model.Card{{ID: ""}}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("empty card id error = %v", err)
	}
	long := strings.Repeat("a", MaxLabelBytes+1)
	if _, err := CardIDs([]model.Card{{ID: long}}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("long card id error = %v", err)
	}
	if _, err := CardIDs(make([]model.Card, MaxCandidates+1)); !errors.Is(err, ErrLimitExceeded) {
		t.Fatalf("card limit error = %v", err)
	}
	topo := mustTopology(t, testSpec())
	if _, err := topo.FilterCards([]model.Card{{ID: "card-0"}, {ID: "card-0"}}, Constraint{}); !errors.Is(err, ErrDuplicateCandidate) {
		t.Fatalf("FilterCards duplicate error = %v", err)
	}
	if _, err := topo.FilterCards([]model.Card{{ID: "card-0"}}, Constraint{Domain: long}); !errors.Is(err, ErrInvalidConstraint) {
		t.Fatalf("FilterCards constraint error = %v", err)
	}
	var nilTopo *Topology
	if _, err := nilTopo.FilterCards([]model.Card{{ID: "card-0"}}, Constraint{}); !errors.Is(err, ErrNoTopology) {
		t.Fatalf("nil FilterCards error = %v, want ErrNoTopology", err)
	}
}
