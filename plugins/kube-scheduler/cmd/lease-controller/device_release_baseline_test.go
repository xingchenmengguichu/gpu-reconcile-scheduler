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

func writeDeviceReleaseBaselineFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "baseline.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func multiCardSnapshotCard(cardID, node, uuid, pci string, usedMiB int64, usedSlices int, sampledAtMillis int64) telemetry.Card {
	declaredFree := int64(8192)
	return telemetry.Card{
		ID:                 cardID,
		Node:               node,
		UUID:               uuid,
		PCIAddress:         pci,
		Form:               string(model.FormTimeSlice),
		SliceCount:         4,
		MeasuredUsedSlices: usedSlices,
		MeasuredSliceKnown: true,
		MemoryMiB:          8192,
		FreeMiB:            8192 - usedMiB,
		UsedMiB:            usedMiB,
		DeclaredFreeMiB:    &declaredFree,
		DeclaredSource:     model.DeclaredSourceStaticCapacity,
		SampledAtMillis:    sampledAtMillis,
	}
}

func writeMultiCardTelemetrySnapshot(t *testing.T, sampledAtMillis int64, cards ...telemetry.Card) string {
	t.Helper()
	data, err := json.Marshal(telemetry.Snapshot{
		SampledAtMillis: sampledAtMillis,
		Cards:           cards,
	})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "telemetry.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDeviceReleaseBaselineFileValidation(t *testing.T) {
	validEntry := `{"used_mib":0,"used_slices":0}`
	cases := []struct {
		name    string
		content string
		want    string
	}{
		{name: "empty file", content: "", want: "empty"},
		{name: "whitespace file", content: " \n\t", want: "empty"},
		{name: "invalid json", content: `{"cards":`, want: "device-release baseline file"},
		{name: "unknown root field", content: `{"cards":{"node-a/card-0":` + validEntry + `},"extra":1}`, want: "unknown field"},
		{name: "unknown card field", content: `{"cards":{"node-a/card-0":{"used_mib":0,"used_slices":0,"extra":1}}}`, want: "unknown field"},
		{name: "missing used_mib", content: `{"cards":{"node-a/card-0":{"used_slices":0}}}`, want: "used_mib is required"},
		{name: "missing used_slices", content: `{"cards":{"node-a/card-0":{"used_mib":0}}}`, want: "used_slices is required"},
		{name: "negative used_mib", content: `{"cards":{"node-a/card-0":{"used_mib":-1,"used_slices":0}}}`, want: ">= 0"},
		{name: "negative used_slices", content: `{"cards":{"node-a/card-0":{"used_mib":0,"used_slices":-1}}}`, want: ">= 0"},
		{name: "duplicate entry key", content: `{"cards":{"node-a/card-0":{"used_mib":0,"used_slices":0,"used_mib":1}}}`, want: "duplicate"},
		{name: "duplicate card key ignoring case", content: `{"cards":{"node-a/card-0":` + validEntry + `,"NODE-A/CARD-0":` + validEntry + `}}`, want: "duplicate"},
		{name: "duplicate card uuid", content: `{"cards":{"node-a/card-0":{"used_mib":0,"used_slices":0,"uuid":"GPU-a"},"node-a/card-1":{"used_mib":0,"used_slices":0,"uuid":"GPU-a"}}}`, want: "duplicate card uuid"},
		{name: "duplicate card pci", content: `{"cards":{"node-a/card-0":{"used_mib":0,"used_slices":0,"pci_address":"0000:01:00.0"},"node-a/card-1":{"used_mib":0,"used_slices":0,"pci_address":"0000:01:00.0"}}}`, want: "duplicate card pci address"},
		{name: "invalid uuid", content: `{"cards":{"node-a/card-0":{"used_mib":0,"used_slices":0,"uuid":" GPU-a"}}}`, want: "card uuid"},
		{name: "invalid pci", content: `{"cards":{"node-a/card-0":{"used_mib":0,"used_slices":0,"pci_address":"0000:01:00.0 "}}}`, want: "card pci address"},
		{name: "empty cards", content: `{"cards":{}}`, want: "at least one"},
		{name: "empty card id", content: `{"cards":{"":` + validEntry + `}}`, want: "card id is required"},
		{name: "whitespace card id", content: `{"cards":{" node-a/card-0":` + validEntry + `}}`, want: "whitespace"},
		{name: "trailing json", content: `{"cards":{"node-a/card-0":` + validEntry + `}} {}`, want: "one json object"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			path := writeDeviceReleaseBaselineFile(t, testCase.content)
			source := telemetrySnapshotDeviceReleaseSource{
				Path: "telemetry.json", DeclaredSource: model.DeclaredSourceStaticCapacity,
				MaxAgeMillis: 1000, BaselineFile: path,
			}
			err := source.Validate()
			if err == nil || !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(testCase.want)) {
				t.Fatalf("Validate error = %v, want substring %q", err, testCase.want)
			}
		})
	}

	t.Run("missing file", func(t *testing.T) {
		source := telemetrySnapshotDeviceReleaseSource{
			Path: "telemetry.json", DeclaredSource: model.DeclaredSourceStaticCapacity,
			MaxAgeMillis: 1000, BaselineFile: filepath.Join(t.TempDir(), "missing.json"),
		}
		if err := source.Validate(); err == nil || !strings.Contains(err.Error(), "device-release baseline file") {
			t.Fatalf("Validate error = %v, want missing file error", err)
		}
	})
}

func TestTelemetrySnapshotDeviceReleaseSourcePerCardBaselineAndIdentity(t *testing.T) {
	baseline := `{"cards":{` +
		`"node-a/card-0":{"used_mib":128,"used_slices":1,"uuid":"GPU-a","pci_address":"0000:01:00.0"},` +
		`"node-a/card-1":{"used_mib":256,"used_slices":2,"uuid":"GPU-b","pci_address":"0000:02:00.0"}}}`
	baselinePath := writeDeviceReleaseBaselineFile(t, baseline)
	cases := []struct {
		name      string
		cards     []telemetry.Card
		wantCard0 bool
		wantCard1 bool
	}{
		{
			name: "both match per-card thresholds",
			cards: []telemetry.Card{
				multiCardSnapshotCard("node-a/card-0", "node-a", "GPU-a", "0000:01:00.0", 128, 1, 1500),
				multiCardSnapshotCard("node-a/card-1", "node-a", "GPU-b", "0000:02:00.0", 256, 2, 1500),
			},
			wantCard0: true, wantCard1: true,
		},
		{
			name: "one card held above its baseline",
			cards: []telemetry.Card{
				multiCardSnapshotCard("node-a/card-0", "node-a", "GPU-a", "0000:01:00.0", 128, 0, 1500),
				multiCardSnapshotCard("node-a/card-1", "node-a", "GPU-b", "0000:02:00.0", 257, 0, 1500),
			},
			wantCard0: true, wantCard1: false,
		},
		{
			name: "slices above per-card baseline",
			cards: []telemetry.Card{
				multiCardSnapshotCard("node-a/card-0", "node-a", "GPU-a", "0000:01:00.0", 0, 2, 1500),
				multiCardSnapshotCard("node-a/card-1", "node-a", "GPU-b", "0000:02:00.0", 0, 2, 1500),
			},
			wantCard0: false, wantCard1: true,
		},
		{
			name: "wrong uuid blocks only that card",
			cards: []telemetry.Card{
				multiCardSnapshotCard("node-a/card-0", "node-a", "GPU-wrong", "0000:01:00.0", 0, 0, 1500),
				multiCardSnapshotCard("node-a/card-1", "node-a", "GPU-b", "0000:02:00.0", 0, 0, 1500),
			},
			wantCard0: false, wantCard1: true,
		},
		{
			name: "missing snapshot uuid blocks when baseline asserts uuid",
			cards: []telemetry.Card{
				multiCardSnapshotCard("node-a/card-0", "node-a", "", "0000:01:00.0", 0, 0, 1500),
				multiCardSnapshotCard("node-a/card-1", "node-a", "GPU-b", "0000:02:00.0", 0, 0, 1500),
			},
			wantCard0: false, wantCard1: true,
		},
		{
			name: "wrong pci blocks that card",
			cards: []telemetry.Card{
				multiCardSnapshotCard("node-a/card-0", "node-a", "GPU-a", "0000:09:00.0", 0, 0, 1500),
				multiCardSnapshotCard("node-a/card-1", "node-a", "GPU-b", "0000:02:00.0", 0, 0, 1500),
			},
			wantCard0: false, wantCard1: true,
		},
		{
			name: "missing snapshot pci blocks when baseline asserts pci",
			cards: []telemetry.Card{
				multiCardSnapshotCard("node-a/card-0", "node-a", "GPU-a", "", 0, 0, 1500),
				multiCardSnapshotCard("node-a/card-1", "node-a", "GPU-b", "0000:02:00.0", 0, 0, 1500),
			},
			wantCard0: false, wantCard1: true,
		},
		{
			name: "stale snapshot blocks release",
			cards: []telemetry.Card{
				multiCardSnapshotCard("node-a/card-0", "node-a", "GPU-a", "0000:01:00.0", 0, 0, 100),
				multiCardSnapshotCard("node-a/card-1", "node-a", "GPU-b", "0000:02:00.0", 0, 0, 1500),
			},
			wantCard0: false, wantCard1: true,
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			path := writeMultiCardTelemetrySnapshot(t, 1500, testCase.cards...)
			source := telemetrySnapshotDeviceReleaseSource{
				Path: path, DeclaredSource: model.DeclaredSourceStaticCapacity,
				MaxAgeMillis: 1000, BaselineFile: baselinePath,
				BaselineUsedMiB: 0, BaselineUsedSlices: 0,
			}
			view, err := source.Load(2000)
			if err != nil {
				t.Fatal(err)
			}
			for _, check := range []struct {
				cardID string
				want   bool
			}{
				{"node-a/card-0", testCase.wantCard0},
				{"node-a/card-1", testCase.wantCard1},
			} {
				sample, err := view.sampleFor(check.cardID, "node-a")
				if err != nil {
					t.Fatal(err)
				}
				if sample.Released != check.want {
					t.Fatalf("card %s released = %v, want %v", check.cardID, sample.Released, check.want)
				}
			}
		})
	}
}

func TestDeviceReleaseBaselineFileDoesNotFallbackToGlobalOrZero(t *testing.T) {
	baselinePath := writeDeviceReleaseBaselineFile(t, `{"cards":{"node-a/card-0":{"used_mib":0,"used_slices":0}}}`)
	snapshotPath := writeMultiCardTelemetrySnapshot(t, 1500,
		multiCardSnapshotCard("node-a/card-0", "node-a", "GPU-a", "0000:01:00.0", 0, 0, 1500),
		multiCardSnapshotCard("node-a/card-1", "node-a", "GPU-b", "0000:02:00.0", 0, 0, 1500),
	)
	source := telemetrySnapshotDeviceReleaseSource{
		Path: snapshotPath, DeclaredSource: model.DeclaredSourceStaticCapacity,
		MaxAgeMillis: 1000, BaselineFile: baselinePath,
		BaselineUsedMiB: 4096, BaselineUsedSlices: 4,
	}
	view, err := source.Load(2000)
	if err != nil {
		t.Fatal(err)
	}
	listed, err := view.sampleFor("node-a/card-0", "node-a")
	if err != nil || !listed.Released {
		t.Fatalf("listed card sample = %+v, err=%v, want released", listed, err)
	}
	missing, err := view.sampleFor("node-a/card-1", "node-a")
	if err != nil {
		t.Fatal(err)
	}
	if missing.Released {
		t.Fatal("card without a baseline entry was released through the global or zero baseline")
	}
}

func TestDeviceReleaseBaselineFileBlocksAfterIndexReordering(t *testing.T) {
	baselinePath := writeDeviceReleaseBaselineFile(t, `{"cards":{"node-a/card-0":{"used_mib":0,"used_slices":0,"uuid":"GPU-a","pci_address":"0000:01:00.0"}}}`)
	snapshotPath := writeMultiCardTelemetrySnapshot(t, 1500,
		multiCardSnapshotCard("node-a/card-0", "node-a", "GPU-b", "0000:02:00.0", 0, 0, 1500),
		multiCardSnapshotCard("node-a/card-1", "node-a", "GPU-a", "0000:01:00.0", 0, 0, 1500),
	)
	source := telemetrySnapshotDeviceReleaseSource{
		Path: snapshotPath, DeclaredSource: model.DeclaredSourceStaticCapacity,
		MaxAgeMillis: 1000, BaselineFile: baselinePath,
	}
	view, err := source.Load(2000)
	if err != nil {
		t.Fatal(err)
	}
	for _, cardID := range []string{"node-a/card-0", "node-a/card-1"} {
		sample, err := view.sampleFor(cardID, "node-a")
		if err != nil {
			t.Fatal(err)
		}
		if sample.Released {
			t.Fatalf("card %s released after index reorder; baseline identity mismatch must block", cardID)
		}
	}
}

func TestTelemetrySnapshotDeviceReleaseSourceGlobalBaselineWithoutFile(t *testing.T) {
	path := writeDeviceReleaseSnapshot(t, 0, 0, 1500)
	source := telemetrySnapshotDeviceReleaseSource{
		Path: path, DeclaredSource: model.DeclaredSourceStaticCapacity,
		MaxAgeMillis: 1000, BaselineUsedMiB: 0, BaselineUsedSlices: 0,
		Now: func() int64 { return 2000 },
	}
	record := model.Lease{ID: "lease-1", Placement: model.Placement{Node: "node-a", CardID: "card-a"}}
	observation, err := source.ObserveDeviceRelease(record)
	if err != nil {
		t.Fatal(err)
	}
	if !observation.Released || observation.ObservedAtMillis != 1500 {
		t.Fatalf("global baseline observation = %+v, want released at 1500", observation)
	}
}
