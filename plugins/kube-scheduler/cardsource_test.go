//go:build k8s

package kubescheduler

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/nodemap"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/telemetry"
)

func writeTelemetrySnapshot(t *testing.T, path string, snapshot telemetry.Snapshot) {
	t.Helper()
	if err := telemetry.WriteFile(path, snapshot); err != nil {
		t.Fatal(err)
	}
}

func TestSnapshotCardSourceSingleFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "node-a.json")
	writeTelemetrySnapshot(t, path, telemetry.Snapshot{
		SampledAtMillis: 9_000,
		Cards: []telemetry.Card{
			{ID: "card-b", Node: "node-a", SliceCount: 4, MemoryMiB: 4096, FreeMiB: 2048, UsedMiB: 2048},
			{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096, FreeMiB: 4096, UsedMiB: 0},
			{ID: "card-c", Node: "node-b", SliceCount: 2, MemoryMiB: 2048, FreeMiB: 2048, UsedMiB: 0},
		},
	})
	source := SnapshotCardSource{
		Path:         path,
		MaxAgeMillis: 5_000,
		Now:          fixedNow(10_000),
	}
	cards, err := source.NodeCards("node-a")
	if err != nil {
		t.Fatal(err)
	}
	if len(cards) != 2 || cards[0].ID != "card-a" || cards[1].ID != "card-b" {
		t.Fatalf("node-a cards = %+v", cards)
	}
	if cards[0].Stale || cards[0].MeasuredFreeMiB != 4096 || cards[0].MeasuredAtMillis != 9_000 {
		t.Fatalf("card-a = %+v", cards[0])
	}
	if _, err := source.NodeCards("node-missing"); err == nil || !strings.Contains(err.Error(), "no cards") {
		t.Fatalf("missing node error = %v", err)
	}
}

func TestSnapshotCardSourceDirectoryRefreshAndStale(t *testing.T) {
	dir := t.TempDir()
	writeTelemetrySnapshot(t, filepath.Join(dir, "node-a.json"), telemetry.Snapshot{
		SampledAtMillis: 9_000,
		Cards:           []telemetry.Card{{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096, FreeMiB: 4096, UsedMiB: 0}},
	})
	writeTelemetrySnapshot(t, filepath.Join(dir, "node-b.json"), telemetry.Snapshot{
		SampledAtMillis: 9_000,
		Cards:           []telemetry.Card{{ID: "card-b", Node: "node-b", SliceCount: 4, MemoryMiB: 4096, FreeMiB: 4096, UsedMiB: 0}},
	})
	source := SnapshotCardSource{Dir: dir, MaxAgeMillis: 5_000, Now: fixedNow(10_000)}
	cards, err := source.NodeCards("node-a")
	if err != nil {
		t.Fatal(err)
	}
	if len(cards) != 1 || cards[0].ID != "card-a" {
		t.Fatalf("initial node-a cards = %+v", cards)
	}

	// A collector writes a new file; the next call observes it without restart.
	writeTelemetrySnapshot(t, filepath.Join(dir, "node-a.json"), telemetry.Snapshot{
		SampledAtMillis: 9_500,
		Cards:           []telemetry.Card{{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096, FreeMiB: 1024, UsedMiB: 3072}},
	})
	cards, err = source.NodeCards("node-a")
	if err != nil {
		t.Fatal(err)
	}
	if len(cards) != 1 || cards[0].MeasuredFreeMiB != 1024 || cards[0].MeasuredUsedMiB != 3072 {
		t.Fatalf("refreshed node-a cards = %+v", cards)
	}

	// An old timestamp is surfaced as stale so Filter rejects it with a reason.
	old := SnapshotCardSource{Dir: dir, MaxAgeMillis: 1_000, Now: fixedNow(12_000)}
	cards, err = old.NodeCards("node-a")
	if err != nil {
		t.Fatal(err)
	}
	if !cards[0].Stale {
		t.Fatalf("expected stale card, got %+v", cards[0])
	}
}

func TestSnapshotCardSourceRejectsDuplicateCards(t *testing.T) {
	dir := t.TempDir()
	writeTelemetrySnapshot(t, filepath.Join(dir, "node-a.json"), telemetry.Snapshot{
		SampledAtMillis: 9_000,
		Cards:           []telemetry.Card{{ID: "card-0", Node: "node-a", SliceCount: 4, MemoryMiB: 4096, FreeMiB: 4096, UsedMiB: 0}},
	})
	writeTelemetrySnapshot(t, filepath.Join(dir, "node-b.json"), telemetry.Snapshot{
		SampledAtMillis: 9_000,
		Cards:           []telemetry.Card{{ID: "card-0", Node: "node-b", SliceCount: 4, MemoryMiB: 4096, FreeMiB: 4096, UsedMiB: 0}},
	})
	source := SnapshotCardSource{Dir: dir, Now: fixedNow(10_000)}
	if _, err := source.NodeCards("node-a"); err == nil || !strings.Contains(err.Error(), "duplicate card id") {
		t.Fatalf("duplicate card error = %v", err)
	}
}

func TestSnapshotCardSourceRejectsDuplicateIdentities(t *testing.T) {
	dir := t.TempDir()
	writeTelemetrySnapshot(t, filepath.Join(dir, "node-a.json"), telemetry.Snapshot{
		SampledAtMillis: 9_000,
		Cards: []telemetry.Card{{
			ID: "node-a/card-0", Node: "node-a", UUID: "GPU-a", PCIAddress: "0000:01:00.0",
			SliceCount: 4, MemoryMiB: 4096, FreeMiB: 4096, UsedMiB: 0,
		}},
	})
	writeTelemetrySnapshot(t, filepath.Join(dir, "node-b.json"), telemetry.Snapshot{
		SampledAtMillis: 9_000,
		Cards: []telemetry.Card{{
			ID: "node-b/card-0", Node: "node-b", UUID: "GPU-b", PCIAddress: "0000:02:00.0",
			SliceCount: 4, MemoryMiB: 4096, FreeMiB: 4096, UsedMiB: 0,
		}},
	})
	cards, err := (SnapshotCardSource{Dir: dir, Now: fixedNow(10_000)}).NodeCards("node-a")
	if err != nil || len(cards) != 1 || cards[0].UUID != "GPU-a" || cards[0].PCIAddress != "0000:01:00.0" {
		t.Fatalf("identity cards = %+v, err=%v", cards, err)
	}

	dupUUID := t.TempDir()
	writeTelemetrySnapshot(t, filepath.Join(dupUUID, "node-a.json"), telemetry.Snapshot{
		SampledAtMillis: 9_000,
		Cards: []telemetry.Card{{
			ID: "node-a/card-0", Node: "node-a", UUID: "GPU-shared",
			SliceCount: 4, MemoryMiB: 4096, FreeMiB: 4096, UsedMiB: 0,
		}},
	})
	writeTelemetrySnapshot(t, filepath.Join(dupUUID, "node-b.json"), telemetry.Snapshot{
		SampledAtMillis: 9_000,
		Cards: []telemetry.Card{{
			ID: "node-b/card-0", Node: "node-b", UUID: "GPU-shared",
			SliceCount: 4, MemoryMiB: 4096, FreeMiB: 4096, UsedMiB: 0,
		}},
	})
	if _, err := (SnapshotCardSource{Dir: dupUUID, Now: fixedNow(10_000)}).NodeCards("node-a"); err == nil || !strings.Contains(err.Error(), "duplicate card uuid") {
		t.Fatalf("duplicate uuid error = %v", err)
	}

	dupPCI := t.TempDir()
	writeTelemetrySnapshot(t, filepath.Join(dupPCI, "node-a.json"), telemetry.Snapshot{
		SampledAtMillis: 9_000,
		Cards: []telemetry.Card{{
			ID: "node-a/card-0", Node: "node-a", PCIAddress: "0000:01:00.0",
			SliceCount: 4, MemoryMiB: 4096, FreeMiB: 4096, UsedMiB: 0,
		}},
	})
	writeTelemetrySnapshot(t, filepath.Join(dupPCI, "node-a-second.json"), telemetry.Snapshot{
		SampledAtMillis: 9_000,
		Cards: []telemetry.Card{{
			ID: "node-a/card-1", Node: "node-a", PCIAddress: "0000:01:00.0",
			SliceCount: 4, MemoryMiB: 4096, FreeMiB: 4096, UsedMiB: 0,
		}},
	})
	if _, err := (SnapshotCardSource{Dir: dupPCI, Now: fixedNow(10_000)}).NodeCards("node-a"); err == nil || !strings.Contains(err.Error(), "duplicate card pci address") {
		t.Fatalf("duplicate pci error = %v", err)
	}
}

func TestSnapshotCardSourceNodeMapPreservesIDs(t *testing.T) {
	dir := t.TempDir()
	writeTelemetrySnapshot(t, filepath.Join(dir, "gpu-a.json"), telemetry.Snapshot{
		SampledAtMillis: 9_000,
		Cards: []telemetry.Card{{
			ID: "gpu-a/card-0", Node: "gpu-a",
			SliceCount: 4, MemoryMiB: 4096, FreeMiB: 4096, UsedMiB: 0,
		}},
	})
	mapping, err := nodemap.ParseJSON([]byte(`{"nodes":[{"canonical":"node-a","aliases":["gpu-a"]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	cards, err := (SnapshotCardSource{Dir: dir, Now: fixedNow(10_000), NodeMap: mapping}).NodeCards("node-a")
	if err != nil {
		t.Fatal(err)
	}
	if len(cards) != 1 || cards[0].Node != "node-a" || cards[0].ID != "gpu-a/card-0" {
		t.Fatalf("mapped cards = %+v, want canonical node and unchanged ID", cards)
	}
}

func TestSnapshotCardSourceRejectsInvalidConfig(t *testing.T) {
	dir := t.TempDir()
	cases := []SnapshotCardSource{
		{},
		{Path: filepath.Join(dir, "a.json"), Dir: dir},
		{Dir: dir, MaxAgeMillis: -1},
		{Dir: dir},
		{Path: filepath.Join(dir, "missing.json")},
		{Path: filepath.Join(dir, "a.json")},
	}
	for i, source := range cases {
		if _, err := source.NodeCards("node-a"); err == nil {
			t.Fatalf("case %d accepted invalid source %+v", i, source)
		}
	}
	if _, err := (SnapshotCardSource{Path: "ignored"}).NodeCards(""); err == nil {
		t.Fatal("empty node name should be rejected")
	}
	bad := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(bad, []byte(`{"sampled_at_millis":9000,"cards":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := (SnapshotCardSource{Path: bad, Now: fixedNow(10_000)}).NodeCards("node-a"); err == nil {
		t.Fatal("empty snapshot should be rejected")
	}
}
