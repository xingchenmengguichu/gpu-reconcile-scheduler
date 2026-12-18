// Command partition plans card placement for a group of pods.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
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
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("partition", flag.ContinueOnError)
	fs.SetOutput(stderr)
	input := fs.String("input", "", "JSON request file; reads standard input when empty")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	data, err := readInput(*input, stdin)
	if err != nil {
		fmt.Fprintf(stderr, "partition: %v\n", err)
		return 1
	}
	req, err := decodeRequest(data)
	if err != nil {
		fmt.Fprintf(stderr, "partition: decode request: %v\n", err)
		return 1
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
		fmt.Fprintf(stderr, "partition: %v\n", err)
		return 1
	}

	resp := response{Placements: make([]placement, 0, len(placements))}
	for _, p := range placements {
		resp.Placements = append(resp.Placements, placement{Node: p.Node, CardID: p.CardID})
	}
	if err := json.NewEncoder(stdout).Encode(resp); err != nil {
		fmt.Fprintf(stderr, "partition: write plan: %v\n", err)
		return 1
	}
	return 0
}

// decodeRequest strictly decodes one JSON object. Unknown fields and trailing
// values are rejected instead of silently ignored.
func decodeRequest(data []byte) (request, error) {
	var req request
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		if errors.Is(err, io.EOF) {
			return request{}, fmt.Errorf("request body is empty")
		}
		return request{}, err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return request{}, fmt.Errorf("request body must contain one JSON object")
		}
		return request{}, err
	}
	return req, nil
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
		ID: c.ID, Node: c.Node, UUID: c.UUID, PCIAddress: c.PCIAddress, Form: model.Form(c.Form),
		SliceCount: c.SliceCount, UsedSlices: c.UsedSlices, MemoryMiB: c.MemoryMiB,
		DeclaredFreeMiB: c.DeclaredFreeMiB, MeasuredFreeMiB: c.MeasuredFreeMiB,
		MeasuredUsedMiB: c.MeasuredUsedMiB, MeasuredAtMillis: c.MeasuredAtMillis, Stale: c.Stale,
	}
}
