package topology

import (
	"errors"
	"reflect"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func capacityTopology(t *testing.T) *Topology {
	t.Helper()
	return mustTopology(t, Spec{Endpoints: []Endpoint{
		{ID: "card-a", Node: "node-a", Switch: "switch-0", Rack: "rack-0", Domain: "domain-0"},
		{ID: "card-b", Node: "node-b", Switch: "switch-0", Rack: "rack-0", Domain: "domain-0"},
	}})
}

func packedAndRoomyCards() []model.Card {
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

func TestAnalyzePlacementExactAggregateScores(t *testing.T) {
	topo := capacityTopology(t)
	cards := packedAndRoomyCards()
	pod := model.Pod{ID: "pod", Slices: 1, MemoryMiB: 1024}

	packed, err := topo.AnalyzePlacement(cards, pod, "card-a")
	if err != nil {
		t.Fatalf("AnalyzePlacement(card-a): %v", err)
	}
	roomy, err := topo.AnalyzePlacement(cards, pod, "card-b")
	if err != nil {
		t.Fatalf("AnalyzePlacement(card-b): %v", err)
	}
	if packed.FragmentationScore != 500 || packed.TopologyScore != 343 || packed.Score != 421 {
		t.Fatalf("packed scores = %+v, want frag=500 topo=343 score=421", packed)
	}
	if packed.CardHeadroom != 62 || packed.StrandedMiB != 1024 || packed.StrandedProxy != 62 {
		t.Fatalf("packed headroom/stranded = %+v", packed)
	}
	if roomy.FragmentationScore != 812 || roomy.TopologyScore != 484 || roomy.Score != 648 {
		t.Fatalf("roomy scores = %+v, want frag=812 topo=484 score=648", roomy)
	}
	if roomy.CardHeadroom != 625 || roomy.StrandedMiB != 0 || roomy.StrandedProxy != 0 {
		t.Fatalf("roomy headroom/stranded = %+v", roomy)
	}
	if packed.ResidualCard != (Capacity{Slices: 0, MemoryMiB: 1024}) {
		t.Fatalf("packed residual card = %+v", packed.ResidualCard)
	}
	if roomy.ResidualCard != (Capacity{Slices: 2, MemoryMiB: 6144}) {
		t.Fatalf("roomy residual card = %+v", roomy.ResidualCard)
	}
	if packed.ResidualDomain != (Capacity{Slices: 3, MemoryMiB: 8192}) {
		t.Fatalf("packed residual domain = %+v", packed.ResidualDomain)
	}
	for _, analysis := range []PlacementAnalysis{packed, roomy} {
		for _, value := range []int{
			analysis.StrandedProxy, analysis.CardHeadroom, analysis.FragmentationScore,
			analysis.TopologyScore, analysis.Score,
		} {
			if value < 0 || value > CapacityScoreMax {
				t.Fatalf("value %d outside 0..%d in %+v", value, CapacityScoreMax, analysis)
			}
		}
	}
}

func TestAnalyzePlacementsDeterministicAcrossInputOrder(t *testing.T) {
	topo := capacityTopology(t)
	cards := packedAndRoomyCards()
	pod := model.Pod{ID: "pod", Slices: 1, MemoryMiB: 1024}
	first, err := topo.AnalyzePlacements(cards, pod, []string{"card-a", "card-b"})
	if err != nil {
		t.Fatal(err)
	}
	reversedCards := []model.Card{cards[1], cards[0]}
	second, err := topo.AnalyzePlacements(reversedCards, pod, []string{"card-b", "card-a"})
	if err != nil {
		t.Fatal(err)
	}
	want := []PlacementAnalysis{first[1], first[0]}
	if !reflect.DeepEqual(second, want) {
		t.Fatalf("reordered analysis = %+v, want %+v", second, want)
	}
}

func TestAnalyzePlacementUsesConservativeFreeMemory(t *testing.T) {
	topo := capacityTopology(t)
	cards := packedAndRoomyCards()
	cards[0].DeclaredFreeMiB = 4096
	cards[0].MeasuredFreeMiB = 2048
	pod := model.Pod{ID: "pod", Slices: 1, MemoryMiB: 1024}
	got, err := topo.AnalyzePlacement(cards, pod, "card-a")
	if err != nil {
		t.Fatal(err)
	}
	// The declared view overstates 2048 MiB of free memory; analysis must use
	// the measured minimum and compute the same residual as the tight view.
	if got.ResidualCard != (Capacity{Slices: 0, MemoryMiB: 1024}) {
		t.Fatalf("residual card = %+v", got.ResidualCard)
	}
}

func TestAnalyzePlacementFailsClosed(t *testing.T) {
	topo := capacityTopology(t)
	cards := packedAndRoomyCards()
	pod := model.Pod{ID: "pod", Slices: 1, MemoryMiB: 1024}
	valid := Endpoint{ID: "card-x", Node: "node-x", Switch: "switch-0", Rack: "rack-0", Domain: "domain-0"}

	t.Run("no topology", func(t *testing.T) {
		var zero Topology
		if _, err := zero.AnalyzePlacement(cards, pod, "card-a"); !errors.Is(err, ErrNoTopology) {
			t.Fatalf("error = %v, want ErrNoTopology", err)
		}
	})
	t.Run("negative pod", func(t *testing.T) {
		if _, err := topo.AnalyzePlacement(cards, model.Pod{Slices: -1}, "card-a"); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("error = %v, want ErrInvalidRequest", err)
		}
	})
	t.Run("missing card mapping", func(t *testing.T) {
		withUnknown := append(append([]model.Card(nil), cards...), model.Card{
			ID: "card-x", Node: "node-x", SliceCount: 4, MemoryMiB: 8192,
			DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192,
		})
		if _, err := topo.AnalyzePlacement(withUnknown, pod, "card-a"); !errors.Is(err, ErrUnknownEndpoint) {
			t.Fatalf("error = %v, want ErrUnknownEndpoint", err)
		}
	})
	t.Run("node mapping mismatch", func(t *testing.T) {
		wrongNode := append([]model.Card(nil), cards...)
		wrongNode[0].Node = "node-other"
		if _, err := topo.AnalyzePlacement(wrongNode, pod, "card-a"); !errors.Is(err, ErrUnknownEndpoint) {
			t.Fatalf("error = %v, want ErrUnknownEndpoint", err)
		}
	})
	t.Run("unknown candidate", func(t *testing.T) {
		if _, err := topo.AnalyzePlacement(cards, pod, "card-missing"); !errors.Is(err, ErrUnknownEndpoint) {
			t.Fatalf("error = %v, want ErrUnknownEndpoint", err)
		}
	})
	t.Run("insufficient capacity", func(t *testing.T) {
		if _, err := topo.AnalyzePlacement(cards, model.Pod{Slices: 2, MemoryMiB: 1024}, "card-a"); !errors.Is(err, ErrInsufficientCapacity) {
			t.Fatalf("error = %v, want ErrInsufficientCapacity", err)
		}
	})
	t.Run("invalid card capacity", func(t *testing.T) {
		bad := append([]model.Card(nil), cards...)
		bad[0].UsedSlices = 9
		if _, err := topo.AnalyzePlacement(bad, pod, "card-a"); !errors.Is(err, ErrInvalidCard) {
			t.Fatalf("error = %v, want ErrInvalidCard", err)
		}
	})
	t.Run("duplicate inventory", func(t *testing.T) {
		dup := append(append([]model.Card(nil), cards...), cards[0])
		if _, err := topo.AnalyzePlacement(dup, pod, "card-a"); !errors.Is(err, ErrDuplicateCandidate) {
			t.Fatalf("error = %v, want ErrDuplicateCandidate", err)
		}
	})
	t.Run("duplicate candidate", func(t *testing.T) {
		if _, err := topo.AnalyzePlacements(cards, pod, []string{"card-a", "card-a"}); !errors.Is(err, ErrDuplicateCandidate) {
			t.Fatalf("error = %v, want ErrDuplicateCandidate", err)
		}
	})
	t.Run("capacity overflow", func(t *testing.T) {
		big := []model.Card{
			{ID: "card-a", Node: "node-a", SliceCount: 1, MemoryMiB: 1 << 62, DeclaredFreeMiB: 1 << 62, MeasuredFreeMiB: 1 << 62},
			{ID: "card-b", Node: "node-b", SliceCount: 1, MemoryMiB: 1 << 62, DeclaredFreeMiB: 1 << 62, MeasuredFreeMiB: 1 << 62},
		}
		// The first card's node scope alone fits, but the second card makes the
		// switch/rack/domain total exceed int64.
		if _, err := topo.AnalyzePlacements(big, model.Pod{ID: "p"}, []string{"card-a"}); !errors.Is(err, ErrLimitExceeded) {
			t.Fatalf("error = %v, want ErrLimitExceeded", err)
		}
		_ = valid
	})
}
