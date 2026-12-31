package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/telemetry"
)

func writeReleaseSnapshotFile(t *testing.T, dir, name string, cards ...telemetry.Card) {
	t.Helper()
	data, err := json.Marshal(telemetry.Snapshot{Cards: cards})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func releaseCard(node, id string, usedMiB int64) telemetry.Card {
	declaredFree := int64(4096)
	return telemetry.Card{
		ID: id, Node: node, Form: string(model.FormTimeSlice), SliceCount: 1,
		UsedSlices: 0, MemoryMiB: 4096, FreeMiB: 4096 - usedMiB, UsedMiB: usedMiB,
		DeclaredFreeMiB: &declaredFree, DeclaredSource: model.DeclaredSourceStaticCapacity,
		SampledAtMillis: 1500,
	}
}

func TestTelemetrySnapshotDeviceReleaseSourceDirectory(t *testing.T) {
	dir := t.TempDir()
	writeReleaseSnapshotFile(t, dir, "node-a.json", releaseCard("node-a", "node-a/card-0", 0))
	writeReleaseSnapshotFile(t, dir, "node-b.json", releaseCard("node-b", "node-b/card-1", 0))
	source := telemetrySnapshotDeviceReleaseSource{
		Dir: dir, DeclaredSource: model.DeclaredSourceStaticCapacity,
		MaxAgeMillis: 1000, Now: func() int64 { return 2000 },
	}
	if err := source.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	view, err := source.Load(2000)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	for _, record := range []model.Lease{
		{ID: "a", Placement: model.Placement{Node: "node-a", CardID: "node-a/card-0"}},
		{ID: "b", Placement: model.Placement{Node: "node-b", CardID: "node-b/card-1"}},
	} {
		sample, err := view.sampleFor(record.Placement.CardID, record.Placement.Node)
		if err != nil {
			t.Fatalf("sampleFor %s/%s: %v", record.Placement.Node, record.Placement.CardID, err)
		}
		if !sample.Released {
			t.Fatalf("sample %s/%s = %+v, want released", record.Placement.Node, record.Placement.CardID, sample)
		}
	}
}

func TestTelemetrySnapshotDeviceReleaseSourceDirRejectsDuplicatesAndPathConflict(t *testing.T) {
	dir := t.TempDir()
	writeReleaseSnapshotFile(t, dir, "one.json", releaseCard("node-a", "node-a/card-0", 0))
	writeReleaseSnapshotFile(t, dir, "two.json", releaseCard("node-a", "node-a/card-0", 0))
	source := telemetrySnapshotDeviceReleaseSource{
		Dir: dir, DeclaredSource: model.DeclaredSourceStaticCapacity, MaxAgeMillis: 1000,
	}
	if _, err := source.Load(2000); err == nil || !strings.Contains(err.Error(), "duplicate card id") {
		t.Fatalf("duplicate directory error = %v", err)
	}
	conflict := telemetrySnapshotDeviceReleaseSource{
		Path: filepath.Join(dir, "one.json"), Dir: dir,
		DeclaredSource: model.DeclaredSourceStaticCapacity, MaxAgeMillis: 1000,
	}
	if err := conflict.Validate(); err == nil || !strings.Contains(err.Error(), "mutually exclusive") {
		t.Fatalf("path+dir validation error = %v", err)
	}
}
