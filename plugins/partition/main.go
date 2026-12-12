// Command partition plans card placement for a group of pods.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/gang"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

type request struct {
	Cards []protocol.Card `json:"cards"`
	Pods  []protocol.Pod  `json:"pods"`
}

type placement struct {
	Node   string `json:"node"`
	CardID string `json:"card_id"`
}

type response struct {
	Placements []placement `json:"placements"`
}

func main() {
	input := flag.String("input", "", "JSON request file; reads standard input when empty")
	flag.Parse()

	data, err := readInput(*input)
	if err != nil {
		fmt.Fprintf(os.Stderr, "partition: %v\n", err)
		os.Exit(1)
	}
	var req request
	if err := json.Unmarshal(data, &req); err != nil {
		fmt.Fprintf(os.Stderr, "partition: decode request: %v\n", err)
		os.Exit(1)
	}

	cards := make([]model.Card, 0, len(req.Cards))
	for _, card := range req.Cards {
		cards = append(cards, toCard(card))
	}
	pods := make([]model.Pod, 0, len(req.Pods))
	for _, pod := range req.Pods {
		pods = append(pods, toPod(pod))
	}
	placements, err := plan(cards, pods)
	if err != nil {
		fmt.Fprintf(os.Stderr, "partition: %v\n", err)
		os.Exit(1)
	}

	resp := response{Placements: make([]placement, 0, len(placements))}
	for _, p := range placements {
		resp.Placements = append(resp.Placements, placement{Node: p.Node, CardID: p.CardID})
	}
	if err := json.NewEncoder(os.Stdout).Encode(resp); err != nil {
		fmt.Fprintf(os.Stderr, "partition: write plan: %v\n", err)
		os.Exit(1)
	}
}

func readInput(name string) ([]byte, error) {
	if name == "" {
		return io.ReadAll(os.Stdin)
	}
	return os.ReadFile(name)
}

// plan places the group with the shared gang planner. The reconciliation gate
// is disabled because this planner consumes an inventory snapshot; the
// feasibility checker still rejects stale, over-slice, and over-memory cards.
func plan(cards []model.Card, pods []model.Pod) ([]model.Placement, error) {
	return gang.PlanPlacements(
		gang.Request{Pods: pods, Cards: cards},
		reconcile.Gate{Disabled: true},
		feasibility.Checker{},
	)
}

func toPod(p protocol.Pod) model.Pod {
	return model.Pod{
		ID: p.ID, Slices: p.Slices, MemoryMiB: p.MemoryMiB,
		DeadlineMillis: p.DeadlineMillis, Priority: p.Priority,
		Tenant: p.Tenant, Sensitive: p.Sensitive,
	}
}

func toCard(c protocol.Card) model.Card {
	return model.Card{
		ID: c.ID, Node: c.Node, Form: model.Form(c.Form),
		SliceCount: c.SliceCount, UsedSlices: c.UsedSlices, MemoryMiB: c.MemoryMiB,
		DeclaredFreeMiB: c.DeclaredFreeMiB, MeasuredFreeMiB: c.MeasuredFreeMiB,
		MeasuredUsedMiB: c.MeasuredUsedMiB, MeasuredAtMillis: c.MeasuredAtMillis, Stale: c.Stale,
	}
}
