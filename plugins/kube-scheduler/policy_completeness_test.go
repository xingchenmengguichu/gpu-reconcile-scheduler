//go:build k8s

package kubescheduler

import (
	"context"
	"strings"
	"testing"

	"k8s.io/kube-scheduler/framework"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/topology"
)

func TestPluginPolicyRejectsPartialClusterInventory(t *testing.T) {
	cardA := policyClusterCard("card-a", "node-a", 1, 6144)
	cardB := policyClusterCard("card-b", "node-b", 0, 8192)
	topo := policyTestTopology(t,
		topology.Endpoint{ID: "card-a", Node: "node-a", Switch: "switch-0", Rack: "rack-0", Domain: "domain-0"},
		topology.Endpoint{ID: "card-b", Node: "node-b", Switch: "switch-0", Rack: "rack-0", Domain: "domain-0"},
	)
	plugin := NewWithConfig(Config{
		MarginMiB: 0, MaxAgeMillis: 1000, Now: fixedNow(1000),
		Cards:               StaticCardSource{"node-a": {cardA}},
		Topology:            topo,
		TopologyWeight:      1,
		FragmentationWeight: 1,
	})
	// The snapshot omits node-b/card-b even though cardB is a declared
	// topology endpoint and the source's AllCards returns only cardA.
	if score, status := plugin.Score(context.Background(), newFakeState(), gpuPod("partial", 1, 1024), fakeNode("node-a")); status.Code() != framework.Error || !strings.Contains(status.Message(), "incomplete inventory") {
		t.Fatalf("Score partial inventory = %d/%v: %s, want Error incomplete inventory", score, status.Code(), status.Message())
	}
	if status := plugin.Reserve(context.Background(), newFakeState(), gpuPod("partial", 1, 1024), "node-a"); status.Code() != framework.Error || !strings.Contains(status.Message(), "incomplete inventory") {
		t.Fatalf("Reserve partial inventory = %v: %s, want Error incomplete inventory", status.Code(), status.Message())
	}
	_ = cardB
}
