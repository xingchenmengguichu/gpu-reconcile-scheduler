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

func writeDeviceReleaseSnapshot(t *testing.T, usedMiB int64, usedSlices int, sampledAtMillis int64) string {
	t.Helper()
	return writeDeviceReleaseSnapshotWithSource(t, usedMiB, usedSlices, sampledAtMillis, model.DeclaredSourceStaticCapacity)
}

func writeDeviceReleaseSnapshotWithSource(t *testing.T, usedMiB int64, usedSlices int, sampledAtMillis int64, declaredSource string) string {
	t.Helper()
	card := telemetry.Card{
		ID:                 "card-a",
		Node:               "node-a",
		Form:               string(model.FormTimeSlice),
		SliceCount:         4,
		UsedSlices:         usedSlices,
		MeasuredUsedSlices: usedSlices,
		MeasuredSliceKnown: true,
		MemoryMiB:          4096,
		FreeMiB:            4096 - usedMiB,
		UsedMiB:            usedMiB,
		SampledAtMillis:    sampledAtMillis,
	}
	if declaredSource != "" {
		declaredFree := int64(4096)
		card.DeclaredFreeMiB = &declaredFree
		card.DeclaredSource = declaredSource
	}
	snapshot := telemetry.Snapshot{
		SampledAtMillis: sampledAtMillis,
		Cards:           []telemetry.Card{card},
	}
	data, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "telemetry.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestTelemetrySnapshotDeviceReleaseSource(t *testing.T) {
	leaseRecord := model.Lease{
		ID:        "lease-1",
		Placement: model.Placement{Node: "node-a", CardID: "card-a"},
	}
	cases := []struct {
		name       string
		usedMiB    int64
		usedSlices int
		sampledAt  int64
		now        int64
		maxAge     int64
		node       string
		card       string
		want       bool
		wantErr    bool
	}{
		{
			name: "released below baseline", usedMiB: 0, usedSlices: 0,
			sampledAt: 1500, now: 2000, maxAge: 1000, node: "node-a", card: "card-a", want: true,
		},
		{
			name: "memory still held", usedMiB: 512, usedSlices: 0,
			sampledAt: 1500, now: 2000, maxAge: 1000, node: "node-a", card: "card-a", want: false,
		},
		{
			name: "slices still held", usedMiB: 0, usedSlices: 1,
			sampledAt: 1500, now: 2000, maxAge: 1000, node: "node-a", card: "card-a", want: false,
		},
		{
			name: "stale snapshot", usedMiB: 0, usedSlices: 0,
			sampledAt: 100, now: 5000, maxAge: 1000, node: "node-a", card: "card-a", want: false,
		},
		{
			name: "node mismatch", usedMiB: 0, usedSlices: 0,
			sampledAt: 1500, now: 2000, maxAge: 1000, node: "node-b", card: "card-a", wantErr: true,
		},
		{
			name: "missing card", usedMiB: 0, usedSlices: 0,
			sampledAt: 1500, now: 2000, maxAge: 1000, node: "node-a", card: "card-b", wantErr: true,
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			path := writeDeviceReleaseSnapshot(t, testCase.usedMiB, testCase.usedSlices, testCase.sampledAt)
			source := telemetrySnapshotDeviceReleaseSource{
				Path: path, DeclaredSource: model.DeclaredSourceStaticCapacity,
				MaxAgeMillis: testCase.maxAge, Now: func() int64 { return testCase.now },
			}
			record := leaseRecord
			record.Placement.Node = testCase.node
			record.Placement.CardID = testCase.card
			observation, err := source.ObserveDeviceRelease(record)
			if testCase.wantErr {
				if err == nil {
					t.Fatalf("ObserveDeviceRelease error = nil, want error")
				}
				return
			}
			if err != nil {
				t.Fatalf("ObserveDeviceRelease: %v", err)
			}
			if observation.Released != testCase.want {
				t.Fatalf("ObserveDeviceRelease released = %v, want %v", observation.Released, testCase.want)
			}
			if testCase.want && observation.ObservedAtMillis != testCase.sampledAt {
				t.Fatalf("ObservedAtMillis = %d, want %d", observation.ObservedAtMillis, testCase.sampledAt)
			}
		})
	}

	if _, err := (telemetrySnapshotDeviceReleaseSource{MaxAgeMillis: 1000}).ObserveDeviceRelease(leaseRecord); err == nil {
		t.Fatal("empty snapshot path accepted")
	}
}

func TestTelemetrySnapshotDeviceReleaseSourceRequiresDeclaredSourceProvenance(t *testing.T) {
	leaseRecord := model.Lease{
		ID:        "lease-1",
		Placement: model.Placement{Node: "node-a", CardID: "card-a"},
	}
	t.Run("missing snapshot declared source", func(t *testing.T) {
		path := writeDeviceReleaseSnapshotWithSource(t, 0, 0, 1500, "")
		source := telemetrySnapshotDeviceReleaseSource{
			Path: path, DeclaredSource: model.DeclaredSourceStaticCapacity,
			MaxAgeMillis: 1000, Now: func() int64 { return 2000 },
		}
		_, err := source.ObserveDeviceRelease(leaseRecord)
		if err == nil || !strings.Contains(err.Error(), "declared_source") {
			t.Fatalf("ObserveDeviceRelease error = %v, want missing declared_source rejection", err)
		}
	})

	t.Run("mismatched snapshot declared source", func(t *testing.T) {
		path := writeDeviceReleaseSnapshotWithSource(t, 0, 0, 1500, model.DeclaredSourceStaticCapacity)
		source := telemetrySnapshotDeviceReleaseSource{
			Path: path, DeclaredSource: model.DeclaredSourceAllocator,
			MaxAgeMillis: 1000, Now: func() int64 { return 2000 },
		}
		_, err := source.ObserveDeviceRelease(leaseRecord)
		if err == nil || !strings.Contains(err.Error(), "does not match expected") {
			t.Fatalf("ObserveDeviceRelease error = %v, want declared source mismatch rejection", err)
		}
	})

	t.Run("missing expected declared source", func(t *testing.T) {
		path := writeDeviceReleaseSnapshot(t, 0, 0, 1500)
		source := telemetrySnapshotDeviceReleaseSource{
			Path: path, MaxAgeMillis: 1000, Now: func() int64 { return 2000 },
		}
		_, err := source.ObserveDeviceRelease(leaseRecord)
		if err == nil || !strings.Contains(err.Error(), "declared source is required") {
			t.Fatalf("ObserveDeviceRelease error = %v, want configured declared source requirement", err)
		}
	})

	t.Run("invalid expected declared source", func(t *testing.T) {
		path := writeDeviceReleaseSnapshot(t, 0, 0, 1500)
		source := telemetrySnapshotDeviceReleaseSource{
			Path: path, DeclaredSource: "bogus",
			MaxAgeMillis: 1000, Now: func() int64 { return 2000 },
		}
		if err := source.Validate(); err == nil || !strings.Contains(err.Error(), "static-capacity or allocator") {
			t.Fatalf("Validate error = %v, want invalid declared source rejection", err)
		}
	})
}
