package telemetry

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadDirMergesPerNodeSnapshotsAndKeepsStalenessPerCard(t *testing.T) {
	dir := t.TempDir()
	if err := WriteFile(filepath.Join(dir, "node-a.json"), Snapshot{
		SampledAtMillis: 10_000,
		Cards: []Card{{
			ID: "node-a/card-0", Node: "node-a", SliceCount: 1, UsedSlices: 0,
			MemoryMiB: 8192, UsedMiB: 0, FreeMiB: 8192, SampledAtMillis: 10_000,
		}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := WriteFile(filepath.Join(dir, "node-b.json"), Snapshot{
		SampledAtMillis: 1_000,
		Cards: []Card{{
			ID: "node-b/card-0", Node: "node-b", SliceCount: 1, UsedSlices: 0,
			MemoryMiB: 8192, UsedMiB: 1024, FreeMiB: 7168, SampledAtMillis: 1_000,
		}},
	}); err != nil {
		t.Fatal(err)
	}
	cards, snapshot, err := LoadDir(dir, 11_000, 5_000)
	if err != nil {
		t.Fatalf("LoadDir: %v", err)
	}
	if len(cards) != 2 {
		t.Fatalf("cards = %+v, want 2", cards)
	}
	if snapshot.SampledAtMillis != 10_000 {
		t.Fatalf("snapshot sampled_at = %d, want newest 10000", snapshot.SampledAtMillis)
	}
	if cards[0].ID != "node-a/card-0" || cards[0].Stale {
		t.Fatalf("node-a card = %+v, want fresh", cards[0])
	}
	if cards[1].ID != "node-b/card-0" || !cards[1].Stale {
		t.Fatalf("node-b card = %+v, want stale", cards[1])
	}
}

func TestLoadDirRejectsDuplicateCardsAndEmptyDirectory(t *testing.T) {
	dir := t.TempDir()
	if _, _, err := LoadDir(dir, 11_000, 5_000); err == nil || !strings.Contains(err.Error(), "no *.json snapshots") {
		t.Fatalf("empty directory error = %v", err)
	}
	card := Card{
		ID: "node-a/card-0", Node: "node-a", SliceCount: 1,
		MemoryMiB: 8192, UsedMiB: 0, FreeMiB: 8192, SampledAtMillis: 10_000,
	}
	for _, name := range []string{"one.json", "two.json"} {
		if err := WriteFile(filepath.Join(dir, name), Snapshot{
			SampledAtMillis: 10_000,
			Cards:           []Card{card},
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := LoadDir(dir, 11_000, 5_000); err == nil || !strings.Contains(err.Error(), "duplicate card id") {
		t.Fatalf("duplicate card error = %v", err)
	}
}
