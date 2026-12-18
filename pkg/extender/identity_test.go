package extender

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/telemetry"
)

func TestValidateCardsRejectsDuplicateAndInvalidIdentity(t *testing.T) {
	legacy := []protocol.Card{
		{ID: "card-0", Node: "node-a", SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192},
		{ID: "card-1", Node: "node-a", SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192},
	}
	if err := validateCards(legacy); err != nil {
		t.Fatalf("legacy cards rejected: %v", err)
	}
	withIdentity := []protocol.Card{
		{ID: "node-a/card-0", Node: "node-a", UUID: "GPU-1", PCIAddress: "0000:01:00.0", SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192},
		{ID: "node-b/card-0", Node: "node-b", UUID: "GPU-2", PCIAddress: "0000:02:00.0", SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192},
	}
	if err := validateCards(withIdentity); err != nil {
		t.Fatalf("distinct identities rejected: %v", err)
	}
	converted := toCard(withIdentity[0])
	if converted.UUID != "GPU-1" || converted.PCIAddress != "0000:01:00.0" {
		t.Fatalf("toCard lost identity: %+v", converted)
	}

	cases := []struct {
		name  string
		cards []protocol.Card
		want  string
	}{
		{
			name: "duplicate uuid across nodes",
			cards: []protocol.Card{
				{ID: "node-a/card-0", Node: "node-a", UUID: "GPU-1", SliceCount: 1, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192},
				{ID: "node-b/card-0", Node: "node-b", UUID: "GPU-1", SliceCount: 1, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192},
			},
			want: "duplicate card uuid",
		},
		{
			name: "duplicate pci same node",
			cards: []protocol.Card{
				{ID: "node-a/card-0", Node: "node-a", PCIAddress: "0000:01:00.0", SliceCount: 1, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192},
				{ID: "node-a/card-1", Node: "node-a", PCIAddress: "0000:01:00.0", SliceCount: 1, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192},
			},
			want: "duplicate card pci address",
		},
		{
			name: "invalid uuid",
			cards: []protocol.Card{
				{ID: "card-0", Node: "node-a", UUID: "GPU 1", SliceCount: 1, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192},
			},
			want: "printable",
		},
		{
			name: "invalid pci",
			cards: []protocol.Card{
				{ID: "card-0", Node: "node-a", PCIAddress: "0000:01:00.0 ", SliceCount: 1, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192},
			},
			want: "whitespace",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := validateCards(tc.cards); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("validateCards error = %v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestFilterAcceptsCardIdentity(t *testing.T) {
	h := newTestHandler()
	req := protocol.FilterRequest{
		Pod: protocol.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 3700},
		Cards: []protocol.Card{
			{ID: "card-0", Node: "node-0", UUID: "GPU-0", PCIAddress: "0000:01:00.0", SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 4096},
			{ID: "card-1", Node: "node-0", UUID: "GPU-1", PCIAddress: "0000:02:00.0", SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192},
		},
	}
	rec := post(t, h.filter, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var resp protocol.FilterResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Cards) != 1 || resp.Cards[0] != "card-1" {
		t.Fatalf("response = %+v", resp)
	}
}

func TestStandardSnapshotMergeRejectsDuplicateIdentity(t *testing.T) {
	card := func(id, node, uuid, pci string) map[string]any {
		out := standardCard(id, node, 0, 4096, 4096, 0)
		if uuid != "" {
			out["uuid"] = uuid
		}
		if pci != "" {
			out["pci_address"] = pci
		}
		return out
	}
	files := func(cardsA, cardsB []map[string]any) []snapshotFile {
		encode := func(cards []map[string]any) []byte {
			data, err := json.Marshal(map[string]any{"sampled_at_millis": standardStamp, "cards": cards})
			if err != nil {
				t.Fatal(err)
			}
			return data
		}
		return []snapshotFile{
			{path: "a.json", data: encode(cardsA)},
			{path: "b.json", data: encode(cardsB)},
		}
	}

	valid := files(
		[]map[string]any{card("node-a/card-0", "node-a", "GPU-a", "0000:01:00.0")},
		[]map[string]any{card("node-b/card-0", "node-b", "GPU-b", "0000:02:00.0")},
	)
	cards, err := parseStandardCards(valid, standardStamp)
	if err != nil || len(cards) != 2 {
		t.Fatalf("valid merged cards = %+v, err=%v", cards, err)
	}

	dupUUID := files(
		[]map[string]any{card("node-a/card-0", "node-a", "GPU-shared", "0000:01:00.0")},
		[]map[string]any{card("node-b/card-0", "node-b", "GPU-shared", "0000:02:00.0")},
	)
	if _, err := parseStandardCards(dupUUID, standardStamp); err == nil || !strings.Contains(err.Error(), "duplicate card uuid") {
		t.Fatalf("duplicate uuid error = %v", err)
	}

	// PCI addresses are node-local; the same bus address on different nodes is
	// valid, while a duplicate on one node is rejected.
	samePCI := files(
		[]map[string]any{card("node-a/card-0", "node-a", "GPU-a", "0000:01:00.0")},
		[]map[string]any{card("node-b/card-0", "node-b", "GPU-b", "0000:01:00.0")},
	)
	if cards, err := parseStandardCards(samePCI, standardStamp); err != nil || len(cards) != 2 {
		t.Fatalf("node-local PCI reuse = %+v, err=%v", cards, err)
	}

	dupPCI := files(
		[]map[string]any{card("node-a/card-0", "node-a", "GPU-a", "0000:01:00.0")},
		[]map[string]any{card("node-a/card-1", "node-a", "GPU-b", "0000:01:00.0")},
	)
	if _, err := parseStandardCards(dupPCI, standardStamp); err == nil || !strings.Contains(err.Error(), "duplicate card pci address") {
		t.Fatalf("duplicate pci error = %v", err)
	}
}

func TestAdminTelemetryRejectsDuplicateIdentity(t *testing.T) {
	snapshot := telemetry.Snapshot{
		SampledAtMillis: 1000,
		Cards: []telemetry.Card{
			{ID: "node-a/card-0", Node: "node-a", UUID: "GPU-1", SliceCount: 4, MemoryMiB: 4096, FreeMiB: 4096, UsedMiB: 0},
			{ID: "node-a/card-1", Node: "node-a", UUID: "GPU-1", SliceCount: 4, MemoryMiB: 4096, FreeMiB: 4096, UsedMiB: 0},
		},
	}
	if err := validateTelemetrySnapshot(snapshot, "node-a", 2000); err == nil || !strings.Contains(err.Error(), "duplicate card uuid") {
		t.Fatalf("duplicate admin telemetry error = %v", err)
	}
}
