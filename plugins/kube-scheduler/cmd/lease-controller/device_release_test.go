package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/telemetry"
)

func writeDeviceReleaseSnapshot(t *testing.T, usedMiB int64, usedSlices int, sampledAtMillis int64) string {
	t.Helper()
	snapshot := telemetry.Snapshot{
		SampledAtMillis: sampledAtMillis,
		Cards: []telemetry.Card{{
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
		}},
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
				Path: path, MaxAgeMillis: testCase.maxAge, Now: func() int64 { return testCase.now },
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
