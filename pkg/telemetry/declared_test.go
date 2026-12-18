package telemetry

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLegacyParseDeclaredFallbackIsNotIndependentEvidence(t *testing.T) {
	snapshot, err := ParseAt("0, 8192, 4096, 4096\n", "node-a", "timeslice", 4, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Cards[0].DeclaredFreeMiB != nil {
		t.Fatalf("4-column parse invented a declared channel: %+v", snapshot.Cards[0])
	}
	path := filepath.Join(t.TempDir(), "snapshot.json")
	if err := WriteFile(path, snapshot); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "declared_free_mib") {
		t.Fatalf("legacy snapshot wrote a declared channel: %s", raw)
	}
	cards, loaded, err := Load(path, 1000, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(cards) != 1 || cards[0].DeclaredFreeMiB != 4096 || cards[0].MeasuredFreeMiB != 4096 || cards[0].GapMiB() != 0 {
		t.Fatalf("fallback card = %+v, want declared==measured==4096", cards)
	}
	if loaded.Cards[0].DeclaredFreeMiB != nil {
		t.Fatalf("loaded legacy snapshot gained declared provenance: %+v", loaded.Cards[0])
	}

	declared := int64(2048)
	if err := ApplyDeclared(&loaded, DeclaredView{Cards: map[string]DeclaredCard{
		"node-a/card-0": {DeclaredFreeMiB: &declared},
	}}); err != nil {
		t.Fatal(err)
	}
	if err := WriteFile(path, loaded); err != nil {
		t.Fatal(err)
	}
	cards, _, err = Load(path, 1000, 0)
	if err != nil {
		t.Fatal(err)
	}
	if cards[0].DeclaredFreeMiB != 2048 || cards[0].GapMiB() != -2048 {
		t.Fatalf("declared view did not replace fallback: %+v", cards[0])
	}
}

func TestApplyDeclaredLeavesUnlistedCardUnknown(t *testing.T) {
	snapshot := Snapshot{SampledAtMillis: 1000, Cards: []Card{
		{ID: "card-0", Node: "node-a", MemoryMiB: 8192, SliceCount: 4, FreeMiB: 8192, UsedMiB: 0},
		{ID: "card-1", Node: "node-a", MemoryMiB: 8192, SliceCount: 4, FreeMiB: 8192, UsedMiB: 0},
	}}
	declared := int64(4096)
	if err := ApplyDeclared(&snapshot, DeclaredView{Cards: map[string]DeclaredCard{
		"card-0": {DeclaredFreeMiB: &declared},
	}}); err != nil {
		t.Fatal(err)
	}
	if snapshot.Cards[1].DeclaredFreeMiB != nil {
		t.Fatalf("unlisted card gained declared channel: %+v", snapshot.Cards[1])
	}
	data, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		Cards []map[string]any `json:"cards"`
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if _, ok := decoded.Cards[0]["declared_free_mib"]; !ok {
		t.Fatalf("listed card lost declared channel in JSON: %s", data)
	}
	if _, ok := decoded.Cards[1]["declared_free_mib"]; ok {
		t.Fatalf("unlisted card serialized an invented declared channel: %s", data)
	}
}

func TestApplyDeclared(t *testing.T) {
	declared := int64(4096)
	used := 2
	sensitive := int64(512)
	snapshot := Snapshot{Cards: []Card{
		{ID: "card-0", MemoryMiB: 8192, SliceCount: 4, FreeMiB: 6144, UsedMiB: 2048},
		{ID: "card-1", MemoryMiB: 8192, SliceCount: 4, FreeMiB: 8192, UsedMiB: 0},
	}}
	view := DeclaredView{Cards: map[string]DeclaredCard{
		"card-0": {DeclaredFreeMiB: &declared, UsedSlices: &used, SensitiveUsedMiB: &sensitive},
	}}
	if err := ApplyDeclared(&snapshot, view); err != nil {
		t.Fatal(err)
	}
	if snapshot.Cards[0].DeclaredFreeMiB == nil || *snapshot.Cards[0].DeclaredFreeMiB != 4096 {
		t.Fatalf("declared free not applied: %+v", snapshot.Cards[0])
	}
	if snapshot.Cards[0].UsedSlices != 2 {
		t.Fatalf("used slices not applied: %+v", snapshot.Cards[0])
	}
	if snapshot.Cards[0].SensitiveUsedMiB != 512 {
		t.Fatalf("sensitive used not applied: %+v", snapshot.Cards[0])
	}
	if snapshot.Cards[1].DeclaredFreeMiB != nil {
		t.Fatalf("unlisted card was changed: %+v", snapshot.Cards[1])
	}
}

func TestApplyDeclaredRejectsUnknownCard(t *testing.T) {
	used := 1
	snapshot := Snapshot{Cards: []Card{{ID: "card-0", MemoryMiB: 8192, SliceCount: 4}}}
	err := ApplyDeclared(&snapshot, DeclaredView{Cards: map[string]DeclaredCard{
		"card-missing": {UsedSlices: &used},
	}})
	if err == nil || !strings.Contains(err.Error(), "unknown card") {
		t.Fatalf("error = %v", err)
	}
}

func TestApplyDeclaredRejectsOutOfRange(t *testing.T) {
	tooMuch := int64(9000)
	snapshot := Snapshot{Cards: []Card{{ID: "card-0", MemoryMiB: 8192, SliceCount: 4}}}
	if err := ApplyDeclared(&snapshot, DeclaredView{Cards: map[string]DeclaredCard{
		"card-0": {DeclaredFreeMiB: &tooMuch},
	}}); err == nil {
		t.Fatal("expected a declared-free range error")
	}
	tooMany := 5
	if err := ApplyDeclared(&snapshot, DeclaredView{Cards: map[string]DeclaredCard{
		"card-0": {UsedSlices: &tooMany},
	}}); err == nil {
		t.Fatal("expected a used-slice range error")
	}
	negative := int64(-1)
	if err := ApplyDeclared(&snapshot, DeclaredView{Cards: map[string]DeclaredCard{
		"card-0": {SensitiveUsedMiB: &negative},
	}}); err == nil {
		t.Fatal("expected a negative sensitive-used error")
	}
	snapshotWithUse := Snapshot{Cards: []Card{{ID: "card-0", MemoryMiB: 8192, SliceCount: 4, UsedMiB: 1024}}}
	aboveUsed := int64(2048)
	if err := ApplyDeclared(&snapshotWithUse, DeclaredView{Cards: map[string]DeclaredCard{
		"card-0": {SensitiveUsedMiB: &aboveUsed},
	}}); err == nil {
		t.Fatal("expected a sensitive-used above used error")
	}
	atUsed := int64(1024)
	if err := ApplyDeclared(&snapshotWithUse, DeclaredView{Cards: map[string]DeclaredCard{
		"card-0": {SensitiveUsedMiB: &atUsed},
	}}); err != nil {
		t.Fatalf("sensitive used equal to used should be accepted: %v", err)
	}
}

func TestLoadDeclared(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "declared.json")
	if err := os.WriteFile(path, []byte(`{"cards":{"card-0":{"declared_free_mib":4096,"used_slices":2,"sensitive_used_mib":512}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	view, err := LoadDeclared(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Cards) != 1 || view.Cards["card-0"].UsedSlices == nil || *view.Cards["card-0"].UsedSlices != 2 || view.Cards["card-0"].SensitiveUsedMiB == nil || *view.Cards["card-0"].SensitiveUsedMiB != 512 {
		t.Fatalf("view = %+v", view)
	}

	unknown := filepath.Join(dir, "unknown.json")
	if err := os.WriteFile(unknown, []byte(`{"cards":{"card-0":{"declared_free_mib":1}},"typo":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadDeclared(unknown); err == nil {
		t.Fatal("expected an unknown-field error")
	}

	empty := filepath.Join(dir, "empty.json")
	if err := os.WriteFile(empty, []byte(`{"cards":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadDeclared(empty); err == nil {
		t.Fatal("expected an empty-view error")
	}
}
