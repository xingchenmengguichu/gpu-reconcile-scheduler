package telemetry

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseSnapshotRejectsOverflowingMemorySplit(t *testing.T) {
	max := int64(math.MaxInt64)
	snapshot := Snapshot{
		SampledAtMillis: 1000,
		Cards: []Card{{
			ID: "card-a", Node: "node-a", SliceCount: 1,
			MemoryMiB: max, FreeMiB: max, UsedMiB: max, SampledAtMillis: 1000,
		}},
	}
	data, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	cards, _, err := ParseSnapshot(data, 1000, 0)
	if err != nil {
		t.Fatalf("ParseSnapshot: %v", err)
	}
	if len(cards) != 1 || !cards[0].Stale {
		t.Fatalf("overflowing memory split was accepted as fresh: %+v", cards)
	}

	snapshot.Cards[0].MemoryMiB = 4096
	snapshot.Cards[0].FreeMiB = 1024
	snapshot.Cards[0].UsedMiB = 3072
	data, err = json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	cards, _, err = ParseSnapshot(data, 1000, 0)
	if err != nil {
		t.Fatalf("ParseSnapshot valid: %v", err)
	}
	if len(cards) != 1 || cards[0].Stale {
		t.Fatalf("valid memory split marked stale: %+v", cards)
	}
}

func TestLoadDeclaredRejectsTrailingJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "declared.json")
	if err := os.WriteFile(path, []byte(`{"cards":{"card-0":{"used_slices":1}}}{"cards":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := LoadDeclared(path)
	if err == nil || !strings.Contains(err.Error(), "one JSON object") {
		t.Fatalf("trailing declared JSON err = %v, want one-object error", err)
	}
}
