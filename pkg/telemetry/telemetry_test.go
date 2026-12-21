package telemetry

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func mustJSONString(t *testing.T, value string) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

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
	data := []byte(`{"sampled_at_millis":1000,"cards":[{"id":"a","node":"node-a","slice_count":1,"memory_mib":1024,"free_mib":1024,"used_mib":0},{"id":"a","node":"node-b","slice_count":1,"memory_mib":1024,"free_mib":1024,"used_mib":0}]}`)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Load(path, 1000, 0); err == nil {
		t.Fatal("expected duplicate-id error")
	}
}

func TestParseSnapshotValidatesNode(t *testing.T) {
	valid := `{"sampled_at_millis":1000,"cards":[{"id":"card-0","node":"node-a","slice_count":1,"memory_mib":1024,"free_mib":1024,"used_mib":0}]}`
	if _, _, err := ParseSnapshot([]byte(valid), 1000, 0); err != nil {
		t.Fatalf("valid node rejected: %v", err)
	}
	cases := []struct {
		name string
		node string
		want string
	}{
		{"empty", "", "node is required"},
		{"whitespace only", "   ", "node is required"},
		{"padded", " node-a", "whitespace"},
		{"slash", "node/a", "must not contain '/'"},
		{"control", "node\u0001a", "control"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data := `{"sampled_at_millis":1000,"cards":[{"id":"card-0","node":` + mustJSONString(t, tc.node) + `,"slice_count":1,"memory_mib":1024,"free_mib":1024,"used_mib":0}]}`
			if _, _, err := ParseSnapshot([]byte(data), 1000, 0); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("ParseSnapshot error = %v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestParseSnapshotAgeAndFutureUseMaxAge(t *testing.T) {
	snapshot, err := ParseAt("0, 8192, 4096, 4096\n", "node-a", "timeslice", 4, 1000)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	old, _, err := ParseSnapshot(data, 10_000, 1_000)
	if err != nil {
		t.Fatal(err)
	}
	if len(old) != 1 || !old[0].Stale {
		t.Fatalf("old sample was not marked stale by max-age: %+v", old)
	}
	fresh, _, err := ParseSnapshot(data, 1_500, 1_000)
	if err != nil {
		t.Fatal(err)
	}
	if len(fresh) != 1 || fresh[0].Stale {
		t.Fatalf("fresh sample marked stale: %+v", fresh)
	}
	future, _, err := ParseSnapshot(data, 500, 1_000)
	if err != nil {
		t.Fatal(err)
	}
	if len(future) != 1 || !future[0].Stale {
		t.Fatalf("future sample was not marked stale: %+v", future)
	}

	// An omitted per-card timestamp falls back to the snapshot timestamp.
	fallback := []byte(`{"sampled_at_millis":1000,"cards":[{"id":"card-0","node":"node-0","slice_count":4,"memory_mib":8192,"free_mib":8192,"used_mib":0}]}`)
	cards, _, err := ParseSnapshot(fallback, 10_000, 1_000)
	if err != nil {
		t.Fatal(err)
	}
	if len(cards) != 1 || !cards[0].Stale || cards[0].MeasuredAtMillis != 1000 {
		t.Fatalf("snapshot-level timestamp fallback = %+v, want stale at 1000", cards)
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
