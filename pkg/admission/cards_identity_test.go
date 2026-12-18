package admission

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/nodemap"
)

func TestValidateCardIdentityAndConversion(t *testing.T) {
	card := protocol.Card{
		ID: "card-a", Node: "node-a", UUID: "GPU-abc", PCIAddress: "0000:01:00.0",
		SliceCount: 2, MemoryMiB: 2048, DeclaredFreeMiB: 2048, MeasuredFreeMiB: 2048,
		MeasuredAtMillis: 1000,
	}
	if err := validateCard(card); err != nil {
		t.Fatalf("valid identity card rejected: %v", err)
	}
	converted := toCard(card)
	if converted.UUID != card.UUID || converted.PCIAddress != card.PCIAddress {
		t.Fatalf("toCard lost identity: %+v", converted)
	}
	legacy := card
	legacy.UUID, legacy.PCIAddress = "", ""
	if err := validateCard(legacy); err != nil {
		t.Fatalf("legacy card rejected: %v", err)
	}
	for _, invalid := range []protocol.Card{
		func() protocol.Card { c := card; c.UUID = "GPU abc"; return c }(),
		func() protocol.Card { c := card; c.UUID = " GPU-abc"; return c }(),
		func() protocol.Card { c := card; c.PCIAddress = "0000:01\t:00.0"; return c }(),
		func() protocol.Card { c := card; c.UUID = strings.Repeat("a", 129); return c }(),
	} {
		if err := validateCard(invalid); err == nil {
			t.Fatalf("invalid identity card accepted: %+v", invalid)
		}
	}
}

func TestSnapshotCardSourceRejectsDuplicateIdentitiesAcrossFiles(t *testing.T) {
	dir := t.TempDir()
	withIdentity := func(id, node, uuid, pci string) map[string]any {
		card := snapshotCard(id, node)
		if uuid != "" {
			card["uuid"] = uuid
		}
		if pci != "" {
			card["pci_address"] = pci
		}
		return card
	}
	writeSnapshot(t, filepath.Join(dir, "node-a.json"), 1000, withIdentity("node-a/card-0", "node-a", "GPU-shared", "0000:01:00.0"))
	writeSnapshot(t, filepath.Join(dir, "node-b.json"), 1000, withIdentity("node-b/card-0", "node-b", "GPU-other", "0000:02:00.0"))
	if cards, err := (SnapshotCardSource{Dir: dir}).Cards(1500); err != nil || len(cards) != 2 || cards[0].UUID == "" {
		t.Fatalf("valid merged identities = %+v, err=%v", cards, err)
	}

	dupUUID := t.TempDir()
	writeSnapshot(t, filepath.Join(dupUUID, "node-a.json"), 1000, withIdentity("node-a/card-0", "node-a", "GPU-shared", "0000:01:00.0"))
	writeSnapshot(t, filepath.Join(dupUUID, "node-b.json"), 1000, withIdentity("node-b/card-0", "node-b", "GPU-shared", "0000:02:00.0"))
	if _, err := (SnapshotCardSource{Dir: dupUUID}).Cards(1500); err == nil || !strings.Contains(err.Error(), "duplicate card uuid") {
		t.Fatalf("duplicate uuid error = %v", err)
	}

	// PCI addresses are node-local: the same address on different nodes is
	// valid, while a duplicate on one node must be rejected.
	samePCI := t.TempDir()
	writeSnapshot(t, filepath.Join(samePCI, "node-a.json"), 1000, withIdentity("node-a/card-0", "node-a", "GPU-a", "0000:01:00.0"))
	writeSnapshot(t, filepath.Join(samePCI, "node-b.json"), 1000, withIdentity("node-b/card-0", "node-b", "GPU-b", "0000:01:00.0"))
	if cards, err := (SnapshotCardSource{Dir: samePCI}).Cards(1500); err != nil || len(cards) != 2 {
		t.Fatalf("node-local PCI reuse = %+v, err=%v", cards, err)
	}

	dupPCI := t.TempDir()
	writeSnapshot(t, filepath.Join(dupPCI, "node-a.json"), 1000, withIdentity("node-a/card-0", "node-a", "GPU-a", "0000:01:00.0"))
	writeSnapshot(t, filepath.Join(dupPCI, "node-a-second.json"), 1000, withIdentity("node-a/card-1", "node-a", "GPU-b", "0000:01:00.0"))
	if _, err := (SnapshotCardSource{Dir: dupPCI}).Cards(1500); err == nil || !strings.Contains(err.Error(), "duplicate card pci address") {
		t.Fatalf("duplicate pci error = %v", err)
	}
}

func TestSnapshotCardSourceNodeMapPreservesIDs(t *testing.T) {
	dir := t.TempDir()
	writeSnapshot(t, filepath.Join(dir, "gpu-a.json"), 1000, snapshotCard("gpu-a/card-0", "gpu-a"))
	mapping, err := nodemap.ParseJSON([]byte(`{"nodes":[{"canonical":"node-a","aliases":["gpu-a"]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	cards, err := (SnapshotCardSource{Dir: dir, NodeMap: mapping}).Cards(1500)
	if err != nil {
		t.Fatal(err)
	}
	if len(cards) != 1 || cards[0].Node != "node-a" || cards[0].ID != "gpu-a/card-0" {
		t.Fatalf("mapped cards = %+v, want canonical node and unchanged ID", cards)
	}
	unknown := t.TempDir()
	writeSnapshot(t, filepath.Join(unknown, "other.json"), 1000, snapshotCard("other/card-0", "other"))
	if _, err := (SnapshotCardSource{Dir: unknown, NodeMap: mapping}).Cards(1500); err == nil || !strings.Contains(err.Error(), "unknown node") {
		t.Fatalf("unknown node error = %v", err)
	}
}
