package telemetry

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestApplyDeclared(t *testing.T) {
	declared := int64(4096)
	used := 2
	snapshot := Snapshot{Cards: []Card{
		{ID: "card-0", MemoryMiB: 8192, SliceCount: 4, FreeMiB: 6144, UsedMiB: 2048},
		{ID: "card-1", MemoryMiB: 8192, SliceCount: 4, FreeMiB: 8192, UsedMiB: 0},
	}}
	view := DeclaredView{Cards: map[string]DeclaredCard{
		"card-0": {DeclaredFreeMiB: &declared, UsedSlices: &used},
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
}

func TestLoadDeclared(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "declared.json")
	if err := os.WriteFile(path, []byte(`{"cards":{"card-0":{"declared_free_mib":4096,"used_slices":2}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	view, err := LoadDeclared(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Cards) != 1 || view.Cards["card-0"].UsedSlices == nil || *view.Cards["card-0"].UsedSlices != 2 {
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
