// Command partition plans card placement for a group of pods in gang mode, or
// plans a partition layout/repartition in layout mode. It is a planner-only
// JSON-in/JSON-out prototype; it never binds, reserves, evicts, or touches a
// device, kubelet, or cluster.
package main

import (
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
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/partitionlayout"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/strictjson"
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

// layoutRequest is the strict JSON input for -mode=layout.
//
// operation is "place" (FindPlacement over one or more layouts) or
// "repartition" (PlanRepartition on exactly one layout with an explicit
// in_use list). in_use must be the caller's union of active leases and
// allocated-but-unprepared claims; those instance IDs are never destroyed.
type layoutRequest struct {
	Operation string                   `json:"operation"`
	Catalog   *partitionlayout.Catalog `json:"catalog"`
	Layouts   []partitionlayout.Layout `json:"layouts"`
	Profile   string                   `json:"profile"`
	InUse     []string                 `json:"in_use,omitempty"`
}

type layoutPlacement struct {
	GPU     string `json:"gpu"`
	Profile string `json:"profile"`
	Start   int    `json:"start"`
}

type layoutRepartition struct {
	GPU     string   `json:"gpu"`
	Profile string   `json:"profile"`
	Start   int      `json:"start"`
	Destroy []string `json:"destroy"`
	NoOp    bool     `json:"no_op"`
}

type layoutResponse struct {
	Operation   string             `json:"operation"`
	Placement   *layoutPlacement   `json:"placement,omitempty"`
	Repartition *layoutRepartition `json:"repartition,omitempty"`
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("partition", flag.ContinueOnError)
	fs.SetOutput(stderr)
	input := fs.String("input", "", "JSON request file; reads standard input when empty")
	mode := fs.String("mode", "gang", "planning mode: gang (group placement) or layout (partition layout/repartition)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if *mode != "gang" && *mode != "layout" {
		fmt.Fprintf(stderr, "partition: unknown mode %q (want gang or layout)\n", *mode)
		return 2
	}

	data, err := readInput(*input, stdin)
	if err != nil {
		fmt.Fprintf(stderr, "partition: %v\n", err)
		return 1
	}
	if *mode == "layout" {
		resp, err := planLayoutRequest(data)
		if err != nil {
			fmt.Fprintf(stderr, "partition: layout: %v\n", err)
			return 1
		}
		if err := json.NewEncoder(stdout).Encode(resp); err != nil {
			fmt.Fprintf(stderr, "partition: write layout plan: %v\n", err)
			return 1
		}
		return 0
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

func planLayoutRequest(data []byte) (layoutResponse, error) {
	req, err := decodeLayoutRequest(data)
	if err != nil {
		return layoutResponse{}, fmt.Errorf("decode request: %w", err)
	}
	if req.Catalog == nil {
		return layoutResponse{}, fmt.Errorf("catalog is required")
	}
	cat := *req.Catalog
	if err := cat.Validate(); err != nil {
		return layoutResponse{}, err
	}
	if req.Profile == "" {
		return layoutResponse{}, fmt.Errorf("profile is required")
	}
	if _, ok := cat.Profile(req.Profile); !ok {
		return layoutResponse{}, fmt.Errorf("%w: %q", partitionlayout.ErrUnknownProfile, req.Profile)
	}
	if len(req.Layouts) == 0 {
		return layoutResponse{}, fmt.Errorf("layouts is required")
	}
	for i, layout := range req.Layouts {
		if err := layout.Validate(cat); err != nil {
			return layoutResponse{}, fmt.Errorf("layout %d: %w", i, err)
		}
	}

	switch req.Operation {
	case "place":
		if len(req.InUse) != 0 {
			return layoutResponse{}, fmt.Errorf("in_use is only valid for repartition")
		}
		gpu, start, ok := partitionlayout.FindPlacement(req.Layouts, cat, req.Profile)
		if !ok {
			return layoutResponse{}, fmt.Errorf("no zero-destruction placement for profile %q", req.Profile)
		}
		return layoutResponse{
			Operation: "place",
			Placement: &layoutPlacement{GPU: gpu, Profile: req.Profile, Start: start},
		}, nil
	case "repartition":
		if len(req.Layouts) != 1 {
			return layoutResponse{}, fmt.Errorf("repartition requires exactly one layout")
		}
		layout := req.Layouts[0]
		inUse := make(map[string]struct{}, len(req.InUse))
		for _, id := range req.InUse {
			if id == "" {
				return layoutResponse{}, fmt.Errorf("in_use contains an empty instance id")
			}
			if _, duplicate := inUse[id]; duplicate {
				return layoutResponse{}, fmt.Errorf("in_use contains duplicate instance id %q", id)
			}
			known := false
			for _, instance := range layout.Instances {
				if instance.ID == id {
					known = true
					break
				}
			}
			if !known {
				return layoutResponse{}, fmt.Errorf("in_use instance %q is not in the layout", id)
			}
			inUse[id] = struct{}{}
		}
		destroy, start, ok := partitionlayout.PlanRepartition(layout, cat, req.Profile, func(id string) bool {
			_, protected := inUse[id]
			return protected
		})
		if !ok {
			return layoutResponse{}, fmt.Errorf("no repartition plan for profile %q", req.Profile)
		}
		out := make([]string, 0, len(destroy))
		out = append(out, destroy...)
		return layoutResponse{
			Operation: "repartition",
			Repartition: &layoutRepartition{
				GPU: layout.GPU, Profile: req.Profile, Start: start,
				Destroy: out, NoOp: len(out) == 0,
			},
		}, nil
	default:
		return layoutResponse{}, fmt.Errorf("operation must be place or repartition")
	}
}

// decodeStrict decodes one JSON object. Duplicate keys at any nesting level,
// unknown fields, and trailing values are rejected instead of silently ignored.
func decodeStrict(data []byte, dst any) error {
	if err := strictjson.Decode(data, dst); err != nil {
		if errors.Is(err, strictjson.ErrEmpty) {
			return fmt.Errorf("request body is empty")
		}
		return err
	}
	return nil
}

// decodeRequest strictly decodes one gang-mode JSON object.
func decodeRequest(data []byte) (request, error) {
	var req request
	if err := decodeStrict(data, &req); err != nil {
		return request{}, err
	}
	return req, nil
}

// decodeLayoutRequest strictly decodes one layout-mode JSON object.
func decodeLayoutRequest(data []byte) (layoutRequest, error) {
	var req layoutRequest
	if err := decodeStrict(data, &req); err != nil {
		return layoutRequest{}, err
	}
	return req, nil
}

const maxInputBytes = 4 << 20

func readInput(name string, stdin io.Reader) ([]byte, error) {
	var reader io.Reader
	if name == "" {
		if stdin == nil {
			return nil, fmt.Errorf("standard input is unavailable")
		}
		reader = stdin
	} else {
		file, err := os.Open(name)
		if err != nil {
			return nil, err
		}
		defer func() { _ = file.Close() }()
		reader = file
	}
	// Bound the read before parsing so oversized input cannot exhaust memory.
	data, err := io.ReadAll(io.LimitReader(reader, maxInputBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxInputBytes {
		return nil, fmt.Errorf("input exceeds %d bytes", maxInputBytes)
	}
	return data, nil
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
