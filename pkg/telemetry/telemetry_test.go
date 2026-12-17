package telemetry

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "telemetry.json")
	err := WriteFile(path, Snapshot{
		SampledAtMillis: 10_000,
		Cards: []Card{{
			ID: "card-0", Node: "node-0", SliceCount: 4, MemoryMiB: 8192,
			UsedMiB: 2048, FreeMiB: 6144,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	cards, _, err := Load(path, 11_000, 5_000)
	if err != nil {
		t.Fatal(err)
	}
	if len(cards) != 1 || cards[0].MeasuredFreeMiB != 6144 || cards[0].Stale {
		t.Fatalf("unexpected cards: %+v", cards)
	}
	if cards[0].GapMiB() != 0 {
		t.Fatalf("gap = %d, want 0", cards[0].GapMiB())
	}
}

func TestLoadKeepsSensitiveUsed(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "telemetry.json")
	if err := WriteFile(path, Snapshot{
		SampledAtMillis: 10_000,
		Cards: []Card{{
			ID: "card-0", Node: "node-0", SliceCount: 4, MemoryMiB: 8192,
			UsedMiB: 4096, FreeMiB: 4096, SensitiveUsedMiB: 1024,
		}},
	}); err != nil {
		t.Fatal(err)
	}
	cards, _, err := Load(path, 10_000, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(cards) != 1 || cards[0].SensitiveUsedMiB != 1024 {
		t.Fatalf("sensitive used memory did not survive the load: %+v", cards)
	}
}

func TestLoadMarksSensitiveAboveUsedStale(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "telemetry.json")
	if err := WriteFile(path, Snapshot{
		SampledAtMillis: 10_000,
		Cards: []Card{{
			ID: "card-0", Node: "node-0", SliceCount: 4, MemoryMiB: 8192,
			UsedMiB: 1024, FreeMiB: 7168, SensitiveUsedMiB: 2048,
		}},
	}); err != nil {
		t.Fatal(err)
	}
	cards, _, err := Load(path, 10_000, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(cards) != 1 || !cards[0].Stale {
		t.Fatalf("sensitive used above used must be stale: %+v", cards)
	}
}

func TestLoadStale(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "telemetry.json")
	if err := WriteFile(path, Snapshot{
		SampledAtMillis: 10_000,
		Cards:           []Card{{ID: "card-0", Node: "node-0", SliceCount: 4, MemoryMiB: 8192, UsedMiB: 2048}},
	}); err != nil {
		t.Fatal(err)
	}
	cards, _, err := Load(path, 30_000, 5_000)
	if err != nil {
		t.Fatal(err)
	}
	if !cards[0].Stale {
		t.Fatal("old sample should be stale")
	}
}

func TestLoadFutureSampleIsStale(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "telemetry.json")
	if err := WriteFile(path, Snapshot{
		SampledAtMillis: 20_000,
		Cards:           []Card{{ID: "card-0", Node: "node-0", SliceCount: 4, MemoryMiB: 8192, UsedMiB: 2048}},
	}); err != nil {
		t.Fatal(err)
	}
	cards, _, err := Load(path, 10_000, 5_000)
	if err != nil {
		t.Fatal(err)
	}
	if !cards[0].Stale {
		t.Fatal("future sample should be stale")
	}
}

func TestLoadMarksInconsistentSampleStale(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "telemetry.json")
	data := []byte(`{"sampled_at_millis":1000,"cards":[{"id":"card-0","node":"node-0","slice_count":4,"memory_mib":8192,"free_mib":9000,"used_mib":1024}]}`)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	cards, _, err := Load(path, 1000, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !cards[0].Stale {
		t.Fatal("free > memory should be stale")
	}
}

func TestLoadKeepsDeclaredChannelSeparate(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "telemetry.json")
	data := []byte(`{"sampled_at_millis":1000,"cards":[{"id":"card-0","node":"node-0","slice_count":4,"memory_mib":8192,"free_mib":6144,"used_mib":2048,"declared_free_mib":4096}]}`)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	cards, _, err := Load(path, 1000, 0)
	if err != nil {
		t.Fatal(err)
	}
	if cards[0].DeclaredFreeMiB != 4096 || cards[0].MeasuredFreeMiB != 6144 {
		t.Fatalf("channels were not kept separate: %+v", cards[0])
	}
	if cards[0].GapMiB() != -2048 {
		t.Fatalf("gap = %d, want -2048", cards[0].GapMiB())
	}
}

func TestLoadKeepsExplicitDeclaredZero(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "telemetry.json")
	data := []byte(`{"sampled_at_millis":1000,"cards":[{"id":"card-0","node":"node-0","slice_count":4,"memory_mib":8192,"free_mib":6144,"used_mib":2048,"declared_free_mib":0}]}`)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	cards, _, err := Load(path, 1000, 0)
	if err != nil {
		t.Fatal(err)
	}
	if cards[0].DeclaredFreeMiB != 0 || cards[0].Stale {
		t.Fatalf("explicit declared zero was rewritten or marked stale: %+v", cards[0])
	}
	if cards[0].GapMiB() != -6144 {
		t.Fatalf("gap = %d, want -6144", cards[0].GapMiB())
	}

	omitted := filepath.Join(dir, "omitted.json")
	data = []byte(`{"sampled_at_millis":1000,"cards":[{"id":"card-0","node":"node-0","slice_count":4,"memory_mib":8192,"free_mib":6144,"used_mib":2048}]}`)
	if err := os.WriteFile(omitted, data, 0o600); err != nil {
		t.Fatal(err)
	}
	cards, _, err = Load(omitted, 1000, 0)
	if err != nil {
		t.Fatal(err)
	}
	if cards[0].DeclaredFreeMiB != 6144 || cards[0].GapMiB() != 0 {
		t.Fatalf("omitted declared free should fall back to measured: %+v", cards[0])
	}
}

func TestLoadRejectsDuplicate(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "telemetry.json")
	data := []byte(`{"sampled_at_millis":1000,"cards":[{"id":"a","slice_count":1},{"id":"a","slice_count":1}]}`)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Load(path, 1000, 0); err == nil {
		t.Fatal("expected duplicate-id error")
	}
}

func TestPublish(t *testing.T) {
	registry := metrics.New()
	Publish(registry, []model.Card{
		{ID: "card-0", Node: "node-0", MeasuredFreeMiB: 6144, MeasuredUsedMiB: 2048, MeasuredAtMillis: 9_000},
	}, 10_000)
	var out bytes.Buffer
	if err := registry.WritePrometheus(&out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `telemetry_free_mib{card="card-0",node="node-0"} 6144`) {
		t.Fatalf("metrics output missing free memory:\n%s", out.String())
	}
	if !strings.Contains(out.String(), `telemetry_sample_age_seconds{card="card-0",node="node-0"} 1`) {
		t.Fatalf("metrics output missing age:\n%s", out.String())
	}
}

func TestWriteFileLeavesOnlyTheTarget(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "node.json")
	if err := WriteFile(path, Snapshot{
		SampledAtMillis: 10_000,
		Cards: []Card{{
			ID: "card-0", Node: "node-0", SliceCount: 4, MemoryMiB: 8192, FreeMiB: 8192,
		}},
	}); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "node.json" {
		t.Fatalf("directory contains non-target files: %v", entries)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("snapshot mode = %o, want 600", info.Mode().Perm())
		}
	}
}
