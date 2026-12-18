package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/dra"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func writeTestFile(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

const mappedDeviceDocument = `{
  "devices": [
    {
      "pool": "node-a",
      "device": "gpu-1",
      "node": "node-a",
      "card_id": "node-a/card-1",
      "uuid": "GPU-2222",
      "pci_address": "0000:02:00.0",
      "form": "timeslice",
      "memory_mib": 16384,
      "slice_count": 4
    },
    {
      "pool": "node-a",
      "device": "gpu-0",
      "node": "node-a",
      "card_id": "node-a/card-0",
      "uuid": "GPU-1111",
      "pci_address": "0000:01:00.0",
      "form": "whole",
      "memory_mib": 8192,
      "slice_count": 1
    }
  ]
}`

func TestLoadDevicesLegacyOutputUnchanged(t *testing.T) {
	devices, mapped, err := loadDevices("node-a", 2, 8192, "")
	if err != nil {
		t.Fatal(err)
	}
	if mapped {
		t.Fatal("legacy device load reported mapping")
	}
	if len(devices) != 2 {
		t.Fatalf("devices = %d, want 2", len(devices))
	}
	for i, device := range devices {
		wantID := "gpu-" + string(rune('0'+i))
		if device.ID != wantID || !device.Healthy {
			t.Fatalf("device %d = %+v, want %s healthy", i, device, wantID)
		}
		card := device.Card
		if card.ID != wantID || card.Node != "node-a" || card.MemoryMiB != 8192 || card.SliceCount != 1 ||
			card.UUID != "" || card.PCIAddress != "" || card.Form != "" {
			t.Fatalf("legacy card %d = %+v", i, card)
		}
	}
	if _, _, err := loadDevices("node-a", 0, 8192, ""); err == nil {
		t.Fatal("device count zero accepted")
	}
}

func TestLoadDevicesMapped(t *testing.T) {
	path := writeTestFile(t, "mapping.json", mappedDeviceDocument)
	devices, mapped, err := loadDevices("node-a", 0, 0, path)
	if err != nil {
		t.Fatal(err)
	}
	if !mapped {
		t.Fatal("mapped device load did not report mapping")
	}
	if len(devices) != 2 || devices[0].ID != "gpu-0" || devices[1].ID != "gpu-1" {
		t.Fatalf("devices = %+v, want sorted gpu-0 and gpu-1", devices)
	}
	card := devices[0].Card
	if card.ID != "node-a/card-0" || card.Node != "node-a" || card.UUID != "GPU-1111" ||
		card.PCIAddress != "0000:01:00.0" || card.Form != model.FormWhole ||
		card.MemoryMiB != 8192 || card.SliceCount != 1 {
		t.Fatalf("mapped card = %+v", card)
	}
	if devices[1].Card.Form != model.FormTimeSlice || devices[1].Card.SliceCount != 4 {
		t.Fatalf("second mapped card = %+v", devices[1].Card)
	}

	missingPool := writeTestFile(t, "missing-pool.json", `{"devices":[{"pool":"node-b","device":"gpu-0","node":"node-b","card_id":"node-b/card-0","memory_mib":8192,"slice_count":1}]}`)
	if _, _, err := loadDevices("node-a", 2, 8192, missingPool); err == nil || !strings.Contains(err.Error(), "no devices") {
		t.Fatalf("missing pool mapping error = %v, want no devices", err)
	}
	alias := writeTestFile(t, "alias.json", `{"devices":[{"pool":"node-a","device":"gpu-0","node":"node-a","card_id":"node-a/card-0","memory_mib":8192,"slice_count":1},{"pool":"node-a","device":"gpu-1","node":"node-a","card_id":"node-a/card-0","memory_mib":8192,"slice_count":1}]}`)
	if _, _, err := loadDevices("node-a", 2, 8192, alias); err == nil || !strings.Contains(err.Error(), "duplicate card id") {
		t.Fatalf("aliased canonical card error = %v, want duplicate card id", err)
	}
	unknownField := writeTestFile(t, "unknown.json", `{"devices":[],"extra":true}`)
	if _, _, err := loadDevices("node-a", 2, 8192, unknownField); err == nil || !strings.Contains(err.Error(), "unknown field") {
		t.Fatalf("unknown mapping field error = %v, want unknown field", err)
	}
}

func TestStartupOwnershipCheck(t *testing.T) {
	devices, _, err := loadDevices("node-a", 0, 0, writeTestFile(t, "mapping.json", mappedDeviceDocument))
	if err != nil {
		t.Fatal(err)
	}
	allocator, err := dra.New([]dra.Pool{{ID: "node-a", Node: "node-a", Generation: 1, Devices: devices}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	valid := writeTestFile(t, "ownership.json", `{"cards":[{"node":"node-a","card_id":"node-a/card-0","uuid":"GPU-1111","pci_address":"0000:01:00.0","owner":"dra"},{"node":"node-a","card_id":"node-a/card-1","uuid":"GPU-2222","pci_address":"0000:02:00.0","owner":"dra"},{"node":"node-b","card_id":"node-b/card-0","owner":"lease"}]}`)
	if err := checkStartupOwnership(allocator, "node-a", valid); err != nil {
		t.Fatalf("valid startup ownership check: %v", err)
	}
	if err := checkStartupOwnership(allocator, "node-a", ""); err != nil {
		t.Fatalf("empty ownership file should skip check: %v", err)
	}

	cases := []struct {
		name string
		data string
		want string
	}{
		{
			name: "missing entry",
			data: `{"cards":[{"node":"node-a","card_id":"node-a/card-0","uuid":"GPU-1111","pci_address":"0000:01:00.0","owner":"dra"}]}`,
			want: "missing",
		},
		{
			name: "lease owned entry",
			data: `{"cards":[{"node":"node-a","card_id":"node-a/card-0","uuid":"GPU-1111","pci_address":"0000:01:00.0","owner":"lease"},{"node":"node-a","card_id":"node-a/card-1","uuid":"GPU-2222","pci_address":"0000:02:00.0","owner":"dra"}]}`,
			want: "owned by",
		},
		{
			name: "conflicting identity",
			data: `{"cards":[{"node":"node-a","card_id":"node-a/card-0","uuid":"GPU-9999","pci_address":"0000:01:00.0","owner":"dra"},{"node":"node-a","card_id":"node-a/card-1","uuid":"GPU-2222","pci_address":"0000:02:00.0","owner":"dra"}]}`,
			want: "conflicts",
		},
		{
			name: "overlapping owners",
			data: `{"cards":[{"node":"node-a","card_id":"node-a/card-0","uuid":"GPU-1111","pci_address":"0000:01:00.0","owner":"dra"},{"node":"node-a","card_id":"node-a/card-1","uuid":"GPU-2222","pci_address":"0000:02:00.0","owner":"dra"},{"node":"node-a","card_id":"node-a/card-1","owner":"lease"}]}`,
			want: "overlap",
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			path := writeTestFile(t, "ownership.json", testCase.data)
			err := checkStartupOwnership(allocator, "node-a", path)
			if err == nil || !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("checkStartupOwnership error = %v, want substring %q", err, testCase.want)
			}
		})
	}

	legacyDevices, _, err := loadDevices("node-a", 2, 8192, "")
	if err != nil {
		t.Fatal(err)
	}
	legacyAllocator, err := dra.New([]dra.Pool{{ID: "node-a", Node: "node-a", Generation: 1, Devices: legacyDevices}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	legacyOwnership := writeTestFile(t, "legacy-ownership.json", `{"cards":[{"node":"node-a","card_id":"gpu-0","owner":"dra"},{"node":"node-a","card_id":"gpu-1","owner":"dra"}]}`)
	if err := checkStartupOwnership(legacyAllocator, "node-a", legacyOwnership); err != nil {
		t.Fatalf("legacy startup ownership check: %v", err)
	}
}
