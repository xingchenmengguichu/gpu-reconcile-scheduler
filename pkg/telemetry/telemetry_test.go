package telemetry

import (
	"bytes"
	"os"
	"path/filepath"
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
