//go:build k8s

package kubescheduler

import (
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestStaticCardSourceValidatesIdentity(t *testing.T) {
	legacy := StaticCardSource{"node-a": {
		{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096},
	}}
	if cards, err := legacy.NodeCards("node-a"); err != nil || len(cards) != 1 {
		t.Fatalf("legacy static cards = %+v, err=%v", cards, err)
	}

	withIdentity := StaticCardSource{"node-a": {
		{ID: "card-a", Node: "node-a", UUID: "GPU-a", PCIAddress: "0000:01:00.0", SliceCount: 4, MemoryMiB: 4096},
	}}
	cards, err := withIdentity.NodeCards("node-a")
	if err != nil {
		t.Fatal(err)
	}
	if len(cards) != 1 || cards[0].UUID != "GPU-a" || cards[0].PCIAddress != "0000:01:00.0" {
		t.Fatalf("identity not preserved: %+v", cards)
	}

	cases := []struct {
		name  string
		cards []model.Card
		want  string
	}{
		{
			name: "duplicate uuid",
			cards: []model.Card{
				{ID: "card-a", Node: "node-a", UUID: "GPU-x"},
				{ID: "card-b", Node: "node-a", UUID: "GPU-x"},
			},
			want: "duplicate card uuid",
		},
		{
			name: "duplicate pci",
			cards: []model.Card{
				{ID: "card-a", Node: "node-a", PCIAddress: "0000:01:00.0"},
				{ID: "card-b", Node: "node-a", PCIAddress: "0000:01:00.0"},
			},
			want: "duplicate card pci address",
		},
		{
			name: "conflicting identity same id",
			cards: []model.Card{
				{ID: "card-a", Node: "node-a", UUID: "GPU-a"},
				{ID: "card-a", Node: "node-a", UUID: "GPU-b"},
			},
			want: "conflicting identity",
		},
		{
			name: "invalid uuid",
			cards: []model.Card{
				{ID: "card-a", Node: "node-a", UUID: "GPU a"},
			},
			want: "printable",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			source := StaticCardSource{"node-a": tc.cards}
			if _, err := source.NodeCards("node-a"); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("NodeCards error = %v, want substring %q", err, tc.want)
			}
		})
	}
}
