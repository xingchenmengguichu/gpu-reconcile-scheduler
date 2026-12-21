package topology

import (
	"fmt"
	"testing"
)

func benchmarkTopology(b *testing.B) *Topology {
	b.Helper()
	const nodes = 64
	const cardsPerNode = 4
	endpoints := make([]Endpoint, 0, nodes*cardsPerNode)
	links := make([]Link, 0, nodes*cardsPerNode)
	for n := 0; n < nodes; n++ {
		node := fmt.Sprintf("node-%02d", n)
		switchID := fmt.Sprintf("switch-%02d", n/8)
		rack := fmt.Sprintf("rack-%d", n/32)
		domain := "domain-0"
		firstID := ""
		previousID := ""
		for g := 0; g < cardsPerNode; g++ {
			id := fmt.Sprintf("card-%02d-%d", n, g)
			if firstID == "" {
				firstID = id
			}
			if previousID != "" {
				links = append(links, Link{A: previousID, B: id, Class: LinkNVLink})
			}
			previousID = id
			endpoints = append(endpoints, Endpoint{
				ID: id, Node: node, Switch: switchID, Rack: rack, Domain: domain,
			})
		}
		links = append(links, Link{A: previousID, B: firstID, Class: LinkNVLink})
	}
	topo, err := New(Spec{Endpoints: endpoints, Links: links})
	if err != nil {
		b.Fatalf("New benchmark topology: %v", err)
	}
	return topo
}

func BenchmarkRank(b *testing.B) {
	topo := benchmarkTopology(b)
	candidates := make([]string, 0, 128)
	for i := 0; i < 64; i++ {
		candidates = append(candidates,
			fmt.Sprintf("card-%02d-0", i),
			fmt.Sprintf("card-%02d-2", i),
		)
	}
	peers := []string{
		"card-00-1", "card-05-3", "card-11-1", "card-17-2",
		"card-31-1", "card-47-3", "card-55-2", "card-63-1",
	}
	req := Request{
		Candidates: candidates,
		Peers:      peers,
		Weights:    Weights{Locality: 2, FaultDomain: 1, Bandwidth: 1},
	}
	if _, err := topo.Rank(req); err != nil {
		b.Fatalf("Rank setup failed: %v", err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := topo.Rank(req); err != nil {
			b.Fatalf("Rank: %v", err)
		}
	}
}
