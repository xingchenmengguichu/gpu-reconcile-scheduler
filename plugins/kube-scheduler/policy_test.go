//go:build k8s

package kubescheduler

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"k8s.io/kube-scheduler/framework"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/topology"
)

func policyTestTopology(t *testing.T, endpoints ...topology.Endpoint) *topology.Topology {
	t.Helper()
	compiled, err := topology.New(topology.Spec{Endpoints: endpoints})
	if err != nil {
		t.Fatal(err)
	}
	return compiled
}

func policyPackedCard() model.Card {
	return model.Card{
		ID: "card-packed", Node: "node-a", SliceCount: 4, UsedSlices: 3,
		MemoryMiB: 8192, DeclaredFreeMiB: 2048, MeasuredFreeMiB: 2048, MeasuredUsedMiB: 6144,
		MeasuredAtMillis: 1000,
	}
}

func policyRoomyCard(node string) model.Card {
	return model.Card{
		ID: "card-roomy", Node: node, SliceCount: 4, UsedSlices: 1,
		MemoryMiB: 8192, DeclaredFreeMiB: 7168, MeasuredFreeMiB: 7168, MeasuredUsedMiB: 1024,
		MeasuredAtMillis: 1000,
	}
}

func TestPluginPolicyDefaultParity(t *testing.T) {
	packed := policyPackedCard()
	roomy := policyRoomyCard("node-a")
	topo := policyTestTopology(t,
		topology.Endpoint{ID: packed.ID, Node: "node-a", Switch: "switch-0", Rack: "rack-0", Domain: "domain-0"},
		topology.Endpoint{ID: roomy.ID, Node: "node-a", Switch: "switch-0", Rack: "rack-0", Domain: "domain-0"},
	)
	source := StaticCardSource{"node-a": {packed, roomy}}
	base := Config{
		MarginMiB: 0, MaxAgeMillis: 1000, Cards: source, Now: fixedNow(1000),
	}
	legacy := NewWithConfig(base)
	zeroTopology := base
	zeroTopology.Topology = topo
	zeroWeights := NewWithConfig(zeroTopology)
	node := fakeNode("node-a")
	pod := gpuPod("train", 1, 1024)

	legacyScore, legacyStatus := legacy.Score(context.Background(), newFakeState(), pod, node)
	zeroScore, zeroStatus := zeroWeights.Score(context.Background(), newFakeState(), pod, node)
	if !legacyStatus.IsSuccess() || !zeroStatus.IsSuccess() || legacyScore != zeroScore {
		t.Fatalf("scores legacy=%d/%v zero=%d/%v", legacyScore, legacyStatus.Code(), zeroScore, zeroStatus.Code())
	}

	legacyState := newFakeState()
	if status := legacy.Reserve(context.Background(), legacyState, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("legacy reserve = %v: %s", status.Code(), status.Message())
	}
	zeroState := newFakeState()
	if status := zeroWeights.Reserve(context.Background(), zeroState, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("zero reserve = %v: %s", status.Code(), status.Message())
	}
	legacyData, zeroData := readCycleData(legacyState), readCycleData(zeroState)
	if legacyData == nil || zeroData == nil || legacyData.Placement != zeroData.Placement {
		t.Fatalf("placements legacy=%+v zero=%+v", legacyData, zeroData)
	}
}

func TestPluginPolicyOptInSelection(t *testing.T) {
	packed := policyPackedCard()
	roomy := policyRoomyCard("node-a")
	sameNodeTopology := policyTestTopology(t,
		topology.Endpoint{ID: packed.ID, Node: "node-a", Switch: "switch-0", Rack: "rack-0", Domain: "domain-0"},
		topology.Endpoint{ID: roomy.ID, Node: "node-a", Switch: "switch-0", Rack: "rack-0", Domain: "domain-0"},
	)
	pod := gpuPod("train", 1, 1024)

	legacy := NewWithConfig(Config{
		MarginMiB: 0, MaxAgeMillis: 1000, Now: fixedNow(1000),
		Cards: StaticCardSource{"node-a": {packed, roomy}},
	})
	legacyState := newFakeState()
	if status := legacy.Reserve(context.Background(), legacyState, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("legacy reserve = %v: %s", status.Code(), status.Message())
	}
	if data := readCycleData(legacyState); data == nil || data.Placement.CardID != packed.ID {
		t.Fatalf("legacy placement = %+v, want %s", data, packed.ID)
	}

	opted := NewWithConfig(Config{
		MarginMiB: 0, MaxAgeMillis: 1000, Now: fixedNow(1000),
		Cards:               StaticCardSource{"node-a": {packed, roomy}},
		Topology:            sameNodeTopology,
		FragmentationWeight: 100,
	})
	state := newFakeState()
	if status := opted.Reserve(context.Background(), state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("policy reserve = %v: %s", status.Code(), status.Message())
	}
	if data := readCycleData(state); data == nil || data.Placement.CardID != roomy.ID {
		t.Fatalf("policy placement = %+v, want %s", data, roomy.ID)
	}

	// Node-level Score also changes deterministically when opt-in weights are on.
	roomyB := policyRoomyCard("node-b")
	roomyB.ID = "card-roomy-b"
	crossNodeTopology := policyTestTopology(t,
		topology.Endpoint{ID: packed.ID, Node: "node-a", Switch: "switch-0", Rack: "rack-0", Domain: "domain-0"},
		topology.Endpoint{ID: roomyB.ID, Node: "node-b", Switch: "switch-0", Rack: "rack-0", Domain: "domain-0"},
	)
	crossSource := StaticCardSource{"node-a": {packed}, "node-b": {roomyB}}
	legacyCross := NewWithConfig(Config{
		MarginMiB: 0, MaxAgeMillis: 1000, Now: fixedNow(1000), Cards: crossSource,
	})
	legacyA, statusA := legacyCross.Score(context.Background(), newFakeState(), pod, fakeNode("node-a"))
	legacyB, statusB := legacyCross.Score(context.Background(), newFakeState(), pod, fakeNode("node-b"))
	if !statusA.IsSuccess() || !statusB.IsSuccess() || legacyA <= legacyB {
		t.Fatalf("legacy scores a=%d b=%d status=%v/%v", legacyA, legacyB, statusA.Code(), statusB.Code())
	}
	crossOpted := NewWithConfig(Config{
		MarginMiB: 0, MaxAgeMillis: 1000, Now: fixedNow(1000), Cards: crossSource,
		Topology: crossNodeTopology, FragmentationWeight: 100,
	})
	policyA, statusA := crossOpted.Score(context.Background(), newFakeState(), pod, fakeNode("node-a"))
	policyB, statusB := crossOpted.Score(context.Background(), newFakeState(), pod, fakeNode("node-b"))
	if !statusA.IsSuccess() || !statusB.IsSuccess() || policyB <= policyA {
		t.Fatalf("policy scores a=%d b=%d status=%v/%v", policyA, policyB, statusA.Code(), statusB.Code())
	}
	if policyA < 0 || policyA > framework.MaxNodeScore || policyB < 0 || policyB > framework.MaxNodeScore {
		t.Fatalf("policy scores outside bounds: a=%d b=%d", policyA, policyB)
	}
}

func TestPluginPolicyFailsClosed(t *testing.T) {
	packed := policyPackedCard()
	roomy := policyRoomyCard("node-b")
	pod := gpuPod("train", 1, 1024)
	source := StaticCardSource{"node-a": {packed}, "node-b": {roomy}}

	t.Run("missing card mapping", func(t *testing.T) {
		topo := policyTestTopology(t,
			topology.Endpoint{ID: packed.ID, Node: "node-a", Switch: "switch-0", Rack: "rack-0", Domain: "domain-0"},
		)
		plugin := NewWithConfig(Config{
			MarginMiB: 0, MaxAgeMillis: 1000, Now: fixedNow(1000), Cards: source,
			Topology: topo, FragmentationWeight: 1,
		})
		if score, status := plugin.Score(context.Background(), newFakeState(), pod, fakeNode("node-b")); status.Code() != framework.Error {
			t.Fatalf("score = %d status = %v: %s, want Error", score, status.Code(), status.Message())
		}
		if status := plugin.Reserve(context.Background(), newFakeState(), pod, "node-b"); status.Code() != framework.Error {
			t.Fatalf("reserve status = %v: %s, want Error", status.Code(), status.Message())
		}
	})
	t.Run("node mapping mismatch", func(t *testing.T) {
		topo := policyTestTopology(t,
			topology.Endpoint{ID: packed.ID, Node: "node-a", Switch: "switch-0", Rack: "rack-0", Domain: "domain-0"},
		)
		wrong := packed
		wrong.Node = "node-other"
		plugin := NewWithConfig(Config{
			MarginMiB: 0, MaxAgeMillis: 1000, Now: fixedNow(1000), Cards: StaticCardSource{"node-a": {wrong}},
			Topology: topo, FragmentationWeight: 1,
		})
		if _, status := plugin.Score(context.Background(), newFakeState(), pod, fakeNode("node-a")); status.Code() != framework.Error {
			t.Fatalf("status = %v: %s, want Error", status.Code(), status.Message())
		}
	})
	t.Run("invalid configuration", func(t *testing.T) {
		topo := policyTestTopology(t,
			topology.Endpoint{ID: packed.ID, Node: "node-a", Switch: "switch-0", Rack: "rack-0", Domain: "domain-0"},
		)
		cases := []Config{
			{MarginMiB: 0, MaxAgeMillis: 1000, Now: fixedNow(1000), Cards: source, FragmentationWeight: 1},
			{MarginMiB: 0, MaxAgeMillis: 1000, Now: fixedNow(1000), Cards: source, Topology: topo, TopologyWeight: -1},
			{MarginMiB: 0, MaxAgeMillis: 1000, Now: fixedNow(1000), Cards: source, Topology: topo, TopologyFile: "topology.json"},
		}
		for i, cfg := range cases {
			plugin := NewWithConfig(cfg)
			if _, status := plugin.Score(context.Background(), newFakeState(), pod, fakeNode("node-a")); status.Code() != framework.Error {
				t.Fatalf("case %d: status = %v: %s, want Error", i, status.Code(), status.Message())
			}
		}
	})
	t.Run("topology file", func(t *testing.T) {
		dir := t.TempDir()
		validPath := filepath.Join(dir, "valid.json")
		spec := topology.Spec{Endpoints: []topology.Endpoint{
			{ID: packed.ID, Node: "node-a", Switch: "switch-0", Rack: "rack-0", Domain: "domain-0"},
			{ID: roomy.ID, Node: "node-b", Switch: "switch-0", Rack: "rack-0", Domain: "domain-0"},
		}}
		data, err := json.Marshal(spec)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(validPath, data, 0o600); err != nil {
			t.Fatal(err)
		}
		plugin := NewWithConfig(Config{
			MarginMiB: 0, MaxAgeMillis: 1000, Now: fixedNow(1000), Cards: source,
			TopologyFile: validPath, FragmentationWeight: 1,
		})
		if _, status := plugin.Score(context.Background(), newFakeState(), pod, fakeNode("node-a")); !status.IsSuccess() {
			t.Fatalf("valid topology file score = %v: %s", status.Code(), status.Message())
		}
		badPath := filepath.Join(dir, "bad.json")
		if err := os.WriteFile(badPath, []byte(`{"endpoints":[{"id":"card-packed"}],"extra":1}`), 0o600); err != nil {
			t.Fatal(err)
		}
		bad := NewWithConfig(Config{
			MarginMiB: 0, MaxAgeMillis: 1000, Now: fixedNow(1000), Cards: source,
			TopologyFile: badPath, FragmentationWeight: 1,
		})
		if _, status := bad.Score(context.Background(), newFakeState(), pod, fakeNode("node-a")); status.Code() != framework.Error {
			t.Fatalf("bad topology file score status = %v: %s, want Error", status.Code(), status.Message())
		}
	})
}
