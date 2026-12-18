package dra

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

const validMappingDocument = `{
  "devices": [
    {
      "pool": "node-a",
      "device": "gpu-1",
      "node": "node-a",
      "card_id": "node-a/card-1",
      "uuid": "GPU-2222",
      "pci_address": "0000:02:00.0",
      "form": "timeslice",
      "memory_mib": 4096,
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
    },
    {
      "pool": "node-b",
      "device": "gpu-0",
      "node": "node-b",
      "card_id": "node-b/card-0",
      "uuid": "GPU-3333",
      "pci_address": "0000:01:00.0",
      "form": "vgpu",
      "memory_mib": 16384,
      "slice_count": 8
    }
  ]
}`

func TestParseCardMappingsBuildsMappedDevices(t *testing.T) {
	mapping, err := ParseCardMappings([]byte(validMappingDocument))
	if err != nil {
		t.Fatal(err)
	}
	if len(mapping.Mappings()) != 3 {
		t.Fatalf("mappings = %d, want 3", len(mapping.Mappings()))
	}
	devices, err := mapping.Devices("node-a", "node-a")
	if err != nil {
		t.Fatal(err)
	}
	if len(devices) != 2 || devices[0].ID != "gpu-0" || devices[1].ID != "gpu-1" {
		t.Fatalf("devices = %+v, want sorted gpu-0 and gpu-1", devices)
	}
	if !devices[0].Healthy {
		t.Fatal("mapped device is not healthy")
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
	other, err := mapping.Devices("node-b", "node-b")
	if err != nil {
		t.Fatal(err)
	}
	if len(other) != 1 || other[0].Card.Node != "node-b" || other[0].Card.PCIAddress != "0000:01:00.0" {
		t.Fatalf("node-b devices = %+v", other)
	}
	// A pool's devices cannot be requested under another node, and a pool
	// without mappings fails closed instead of falling back to legacy devices.
	if _, err := mapping.Devices("node-a", "node-b"); err == nil || !strings.Contains(err.Error(), "node") {
		t.Fatalf("cross-node Devices error = %v, want node mismatch", err)
	}
	if _, err := mapping.Devices("node-c", "node-c"); err == nil || !strings.Contains(err.Error(), "no devices") {
		t.Fatalf("missing pool Devices error = %v, want no devices", err)
	}
}

func TestLoadCardMappingsReadsStrictFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mapping.json")
	if err := os.WriteFile(path, []byte(validMappingDocument), 0o600); err != nil {
		t.Fatal(err)
	}
	mapping, err := LoadCardMappings(path)
	if err != nil {
		t.Fatal(err)
	}
	if devices, err := mapping.Devices("node-a", "node-a"); err != nil || len(devices) != 2 {
		t.Fatalf("Devices = %d, %v; want two", len(devices), err)
	}
	if _, err := LoadCardMappings(filepath.Join(t.TempDir(), "missing.json")); err == nil {
		t.Fatal("missing mapping file unexpectedly loaded")
	}
	if _, err := LoadCardMappings(""); err == nil {
		t.Fatal("empty mapping path unexpectedly loaded")
	}
}

func TestParseCardMappingsRejectsMalformedDocuments(t *testing.T) {
	entry := func(fields string) string {
		return `{"devices":[{"pool":"node-a","device":"gpu-0","node":"node-a","card_id":"node-a/card-0",` + fields + `}]}`
	}
	cases := []struct {
		name string
		data string
		want string
	}{
		{"empty document", "  \n\t ", "empty"},
		{"array document", `[{"pool":"node-a"}]`, "one JSON object"},
		{"null document", `null`, "one JSON object"},
		{"unknown top-level field", `{"devices":[],"extra":true}`, "unknown field"},
		{"unknown nested field", `{"devices":[{"pool":"node-a","device":"gpu-0","node":"node-a","card_id":"node-a/card-0","memory_mib":8192,"slice_count":1,"extra":"x"}]}`, "unknown field"},
		{"trailing object", `{"devices":[]}{"devices":[]}`, "one JSON object"},
		{"trailing text", `{"devices":[]} trailing`, "device mapping"},
		{"no devices", `{"devices":[]}`, "no devices"},
		{"missing payload", `{}`, "no devices"},
		{"missing pool", `{"devices":[{"device":"gpu-0","node":"node-a","card_id":"node-a/card-0","memory_mib":8192,"slice_count":1}]}`, "mapping pool is empty"},
		{"missing device", `{"devices":[{"pool":"node-a","node":"node-a","card_id":"node-a/card-0","memory_mib":8192,"slice_count":1}]}`, "mapping device is empty"},
		{"missing node", `{"devices":[{"pool":"node-a","device":"gpu-0","card_id":"node-a/card-0","memory_mib":8192,"slice_count":1}]}`, "mapping node is empty"},
		{"missing card id", `{"devices":[{"pool":"node-a","device":"gpu-0","node":"node-a","memory_mib":8192,"slice_count":1}]}`, "mapping card_id is empty"},
		{"missing memory", entry(`"slice_count":1`), "capacity"},
		{"missing slice count", entry(`"memory_mib":8192`), "capacity"},
		{"zero memory", entry(`"memory_mib":0,"slice_count":1`), "capacity"},
		{"negative memory", entry(`"memory_mib":-1,"slice_count":1`), "capacity"},
		{"zero slice count", entry(`"memory_mib":8192,"slice_count":0`), "capacity"},
		{"negative slice count", entry(`"memory_mib":8192,"slice_count":-1`), "capacity"},
		{"overflowing memory", entry(`"memory_mib":9223372036854775807,"slice_count":1`), "quantity range"},
		{"pool with slash", `{"devices":[{"pool":"node/a","device":"gpu-0","node":"node/a","card_id":"node-a/card-0","memory_mib":8192,"slice_count":1}]}`, "pool"},
		{"pool with whitespace", `{"devices":[{"pool":" node-a","device":"gpu-0","node":" node-a","card_id":"node-a/card-0","memory_mib":8192,"slice_count":1}]}`, "whitespace"},
		{"device with slash", `{"devices":[{"pool":"node-a","device":"gpu/0","node":"node-a","card_id":"node-a/card-0","memory_mib":8192,"slice_count":1}]}`, "must not contain"},
		{"device with whitespace", `{"devices":[{"pool":"node-a","device":"gpu 0","node":"node-a","card_id":"node-a/card-0","memory_mib":8192,"slice_count":1}]}`, "printable non-space"},
		{"card id with control character", `{"devices":[{"pool":"node-a","device":"gpu-0","node":"node-a","card_id":"node-a/card\u0001","memory_mib":8192,"slice_count":1}]}`, "printable"},
		{"unknown form", entry(`"form":"mig","memory_mib":8192,"slice_count":1`), "unknown card form"},
		{"cross-node mapping", `{"devices":[{"pool":"node-a","device":"gpu-0","node":"node-b","card_id":"node-b/card-0","memory_mib":8192,"slice_count":1}]}`, "cross-node"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			_, err := ParseCardMappings([]byte(testCase.data))
			if err == nil || !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("ParseCardMappings error = %v, want substring %q", err, testCase.want)
			}
		})
	}
}

func TestValidateCardMappingsRejectsDuplicatesConflictsAndAliases(t *testing.T) {
	base := func(pool, device, node, cardID, uuid, pci, form string, memory int64, slices int) CardMapping {
		return CardMapping{
			Pool: pool, Device: device, Node: node, CardID: cardID,
			UUID: uuid, PCIAddress: pci, Form: model.Form(form), MemoryMiB: memory, SliceCount: slices,
		}
	}
	valid := base("node-a", "gpu-0", "node-a", "node-a/card-0", "GPU-1", "0000:01:00.0", "whole", 8192, 1)
	cases := []struct {
		name     string
		mappings []CardMapping
		want     string
	}{
		{
			name: "duplicate device mapping",
			mappings: []CardMapping{
				valid,
				base("node-a", "gpu-0", "node-a", "node-a/card-1", "GPU-2", "0000:02:00.0", "whole", 8192, 1),
			},
			want: "duplicate mapping",
		},
		{
			name: "multi-device alias of one canonical card",
			mappings: []CardMapping{
				valid,
				base("node-a", "gpu-1", "node-a", "node-a/card-0", "GPU-1", "0000:01:00.0", "whole", 8192, 1),
			},
			want: "duplicate card id",
		},
		{
			name: "conflicting canonical card identity",
			mappings: []CardMapping{
				valid,
				base("node-a", "gpu-1", "node-a", "node-a/card-0", "GPU-2", "0000:02:00.0", "whole", 8192, 1),
			},
			want: "conflicting identity",
		},
		{
			name: "duplicate uuid across devices",
			mappings: []CardMapping{
				valid,
				base("node-a", "gpu-1", "node-a", "node-a/card-1", "GPU-1", "0000:02:00.0", "whole", 8192, 1),
			},
			want: "duplicate card uuid",
		},
		{
			name: "duplicate node-local pci address",
			mappings: []CardMapping{
				valid,
				base("node-a", "gpu-1", "node-a", "node-a/card-1", "GPU-2", "0000:01:00.0", "whole", 8192, 1),
			},
			want: "duplicate card pci address",
		},
		{
			name: "duplicate canonical card id scalar",
			mappings: []CardMapping{
				valid,
				base("node-a", "gpu-1", "node-a", "node-a/card-0", "GPU-9", "0000:09:00.0", "whole", 8192, 1),
			},
			want: "conflicting identity",
		},
		{
			name: "duplicate uuid across nodes",
			mappings: []CardMapping{
				valid,
				base("node-b", "gpu-0", "node-b", "node-b/card-0", "GPU-1", "0000:01:00.0", "whole", 8192, 1),
			},
			want: "duplicate card uuid",
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if err := ValidateCardMappings(testCase.mappings); err == nil || !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("ValidateCardMappings error = %v, want substring %q", err, testCase.want)
			}
		})
	}
	// Node-local PCI reuse on different nodes is valid; forms may be omitted.
	if err := ValidateCardMappings([]CardMapping{
		valid,
		base("node-b", "gpu-0", "node-b", "node-b/card-0", "GPU-2", "0000:01:00.0", "", 8192, 1),
	}); err != nil {
		t.Fatalf("valid node-local PCI reuse rejected: %v", err)
	}
}

func TestPoolValidationRejectsMappedIdentityConflicts(t *testing.T) {
	device := func(id string, card model.Card) Device {
		return Device{ID: id, Healthy: true, Card: card}
	}
	validCard := func(id, uuid, pci string) model.Card {
		return model.Card{ID: id, Node: "node-a", UUID: uuid, PCIAddress: pci, MemoryMiB: 8192, SliceCount: 1}
	}
	cases := []struct {
		name  string
		pools []Pool
		want  string
	}{
		{
			name: "card node differs from pool node",
			pools: []Pool{testPool("pool-a", "node-a", 1,
				device("device-a", model.Card{ID: "node-b/card-0", Node: "node-b", MemoryMiB: 8192, SliceCount: 1}))},
			want: "does not match pool",
		},
		{
			name: "duplicate canonical card id within pool",
			pools: []Pool{testPool("pool-a", "node-a", 1,
				device("device-a", validCard("node-a/card-0", "GPU-1", "0000:01:00.0")),
				device("device-b", validCard("node-a/card-0", "GPU-1", "0000:01:00.0")))},
			want: "duplicate card id",
		},
		{
			name: "duplicate uuid within pool",
			pools: []Pool{testPool("pool-a", "node-a", 1,
				device("device-a", validCard("node-a/card-0", "GPU-1", "0000:01:00.0")),
				device("device-b", validCard("node-a/card-1", "GPU-1", "0000:02:00.0")))},
			want: "duplicate card uuid",
		},
		{
			name: "duplicate node-local pci within pool",
			pools: []Pool{testPool("pool-a", "node-a", 1,
				device("device-a", validCard("node-a/card-0", "GPU-1", "0000:01:00.0")),
				device("device-b", validCard("node-a/card-1", "GPU-2", "0000:01:00.0")))},
			want: "duplicate card pci address",
		},
		{
			name: "canonical card conflict across pools",
			pools: []Pool{
				testPool("pool-a", "node-a", 1, device("device-a", validCard("node-a/card-0", "GPU-1", "0000:01:00.0"))),
				testPool("pool-b", "node-b", 1, device("device-b", model.Card{ID: "node-a/card-0", Node: "node-b", UUID: "GPU-2", PCIAddress: "0000:02:00.0", MemoryMiB: 8192, SliceCount: 1})),
			},
			want: "conflicting identity",
		},
		{
			name: "duplicate uuid across pools",
			pools: []Pool{
				testPool("pool-a", "node-a", 1, device("device-a", validCard("node-a/card-0", "GPU-1", "0000:01:00.0"))),
				testPool("pool-b", "node-b", 1, device("device-b", model.Card{ID: "node-b/card-0", Node: "node-b", UUID: "GPU-1", PCIAddress: "0000:02:00.0", MemoryMiB: 8192, SliceCount: 1})),
			},
			want: "duplicate card uuid",
		},
		{
			name: "invalid form",
			pools: []Pool{testPool("pool-a", "node-a", 1,
				device("device-a", model.Card{ID: "node-a/card-0", Node: "node-a", Form: "mig", MemoryMiB: 8192, SliceCount: 1}))},
			want: "unknown card form",
		},
		{
			name: "invalid optional identity",
			pools: []Pool{testPool("pool-a", "node-a", 1,
				device("device-a", model.Card{ID: "node-a/card-0", Node: "node-a", UUID: "GPU 1", MemoryMiB: 8192, SliceCount: 1}))},
			want: "printable non-space",
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if _, err := New(testCase.pools, nil); err == nil || !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("New error = %v, want substring %q", err, testCase.want)
			}
		})
	}
	// PCI reuse is node-local, so equal PCI addresses on two nodes are valid.
	if _, err := New([]Pool{
		testPool("pool-a", "node-a", 1, device("device-a", validCard("node-a/card-0", "GPU-1", "0000:01:00.0"))),
		testPool("pool-b", "node-b", 1, device("device-b", model.Card{ID: "node-b/card-0", Node: "node-b", UUID: "GPU-2", PCIAddress: "0000:01:00.0", MemoryMiB: 8192, SliceCount: 2})),
	}, nil); err != nil {
		t.Fatalf("valid node-local PCI reuse rejected: %v", err)
	}
}

func TestPoolValidationRejectsReplacementIdentityConflict(t *testing.T) {
	allocator, err := New([]Pool{
		testPool("pool-a", "node-a", 1, testDevice("device-a", "node-a")),
		testPool("pool-b", "node-b", 1, Device{ID: "device-b", Healthy: true, Card: model.Card{
			ID: "node-b/card-0", Node: "node-b", UUID: "GPU-1", PCIAddress: "0000:01:00.0", MemoryMiB: 8192, SliceCount: 1,
		}}),
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = allocator.ReplacePool("pool-a", testPool("pool-a", "node-a", 2, Device{
		ID: "device-new", Healthy: true, Card: model.Card{
			ID: "node-a/card-0", Node: "node-a", UUID: "GPU-1", PCIAddress: "0000:02:00.0", MemoryMiB: 8192, SliceCount: 1,
		},
	}))
	if err == nil || !strings.Contains(err.Error(), "duplicate card uuid") {
		t.Fatalf("ReplacePool error = %v, want duplicate uuid across pools", err)
	}
	if pool, ok := allocator.Pool("pool-a"); !ok || pool.Generation != 1 {
		t.Fatalf("pool changed after rejected replacement: %+v, %v", pool, ok)
	}
}

func TestLegacyPoolStillDefaultsCardIdentity(t *testing.T) {
	allocator, err := New([]Pool{testPool("pool-a", "node-a", 1, Device{
		ID: "device-a", Healthy: true,
		Card: model.Card{MemoryMiB: 8192, SliceCount: 2},
	})}, nil)
	if err != nil {
		t.Fatal(err)
	}
	pool, ok := allocator.Pool("pool-a")
	if !ok || len(pool.Devices) != 1 {
		t.Fatalf("pool = %+v, %v", pool, ok)
	}
	card := pool.Devices[0].Card
	if card.ID != "pool-a/device-a" || card.Node != "node-a" || card.UUID != "" || card.PCIAddress != "" || card.Form != "" ||
		card.MemoryMiB != 8192 || card.SliceCount != 2 {
		t.Fatalf("legacy card = %+v", card)
	}
}
