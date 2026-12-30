package protocol

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCardIdentityRoundTrip(t *testing.T) {
	card := Card{
		ID: "node-a/card-0", Node: "node-a", UUID: "GPU-1234abcd", PCIAddress: "0000:01:00.0",
		Form: "timeslice", SliceCount: 4, MemoryMiB: 8192,
		DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096, MeasuredUsedMiB: 4096,
		MeasuredAtMillis: 1000,
	}
	data, err := json.Marshal(card)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"uuid":"GPU-1234abcd"`) || !strings.Contains(string(data), `"pci_address":"0000:01:00.0"`) {
		t.Fatalf("marshaled card missing identity: %s", data)
	}
	var decoded Card
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.UUID != card.UUID || decoded.PCIAddress != card.PCIAddress || decoded.ID != card.ID || decoded.Node != card.Node {
		t.Fatalf("round-tripped card = %+v, want identity %+v", decoded, card)
	}
}

func TestLegacyCardPayloadOmitsIdentity(t *testing.T) {
	card := Card{
		ID: "card-0", Node: "node-a", Form: "timeslice", SliceCount: 4,
		MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192,
		MeasuredAtMillis: 1000,
	}
	data, err := json.Marshal(card)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), `"uuid"`) || strings.Contains(string(data), `"pci_address"`) {
		t.Fatalf("legacy payload gained identity fields: %s", data)
	}
	if strings.Contains(string(data), `"declared_sampled_at_millis"`) {
		t.Fatalf("legacy payload gained declared timestamp: %s", data)
	}
	var decoded Card
	if err := json.Unmarshal([]byte(`{"id":"card-0","node":"node-a","form":"timeslice","slice_count":4,"used_slices":0,"memory_mib":8192,"declared_free_mib":8192,"measured_free_mib":8192,"measured_used_mib":0,"measured_at_millis":1000,"stale":false}`), &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.UUID != "" || decoded.PCIAddress != "" {
		t.Fatalf("legacy payload decoded with identity: %+v", decoded)
	}
	if decoded.DeclaredSampledAtMillis != 0 {
		t.Fatalf("legacy payload decoded with declared timestamp: %+v", decoded)
	}
}

func TestCardDeclaredSampledAtRoundTrip(t *testing.T) {
	card := Card{
		ID: "card-0", Node: "node-a", Form: "timeslice", SliceCount: 4,
		MemoryMiB: 8192, DeclaredFreeMiB: 4096, DeclaredSampledAtMillis: 900,
		MeasuredFreeMiB: 8192, MeasuredAtMillis: 1000,
	}
	data, err := json.Marshal(card)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"declared_sampled_at_millis":900`) {
		t.Fatalf("marshaled card missing declared timestamp: %s", data)
	}
	var decoded Card
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.DeclaredSampledAtMillis != 900 {
		t.Fatalf("round-tripped card = %+v, want declared timestamp 900", decoded)
	}
}

func TestCardMeasuredSliceAccountingRoundTrip(t *testing.T) {
	card := Card{
		ID: "card-0", Node: "node-a", Form: "timeslice", SliceCount: 4,
		MeasuredUsedSlices: 2, MeasuredSliceKnown: true,
		MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192, MeasuredAtMillis: 1000,
	}
	data, err := json.Marshal(card)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"measured_used_slices":2`) || !strings.Contains(string(data), `"measured_slice_known":true`) {
		t.Fatalf("marshaled card missing measured slice accounting: %s", data)
	}
	var decoded Card
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.MeasuredUsedSlices != 2 || !decoded.MeasuredSliceKnown {
		t.Fatalf("round-tripped card = %+v, want measured slice accounting", decoded)
	}
	legacy := Card{ID: "card-0", Node: "node-a", Form: "timeslice", SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192}
	legacyData, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(legacyData), "measured_used_slices") || strings.Contains(string(legacyData), "measured_slice_known") {
		t.Fatalf("legacy card gained measured slice fields: %s", legacyData)
	}
	knownZero := Card{
		ID: "card-0", Node: "node-a", Form: "timeslice", SliceCount: 4,
		MeasuredSliceKnown: true, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192,
	}
	knownData, err := json.Marshal(knownZero)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(knownData), `"measured_slice_known":true`) {
		t.Fatalf("known-zero card lost known flag: %s", knownData)
	}
}

func TestCardDeclaredSourceRoundTrip(t *testing.T) {
	card := Card{
		ID: "card-0", Node: "node-a", Form: "timeslice", SliceCount: 4,
		MemoryMiB: 8192, DeclaredFreeMiB: 4096, DeclaredSampledAtMillis: 900,
		DeclaredSource: "allocator", AllocatorID: "alloc-a", AllocatorEpoch: 2, AllocatorSequence: 7,
		MeasuredFreeMiB: 6144, MeasuredUsedMiB: 2048, MeasuredAtMillis: 1000,
	}
	data, err := json.Marshal(card)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{`"declared_source":"allocator"`, `"allocator_id":"alloc-a"`, `"allocator_epoch":2`, `"allocator_sequence":7`} {
		if !strings.Contains(string(data), field) {
			t.Fatalf("marshaled card missing %s: %s", field, data)
		}
	}
	var decoded Card
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.DeclaredSource != card.DeclaredSource || decoded.AllocatorID != card.AllocatorID ||
		decoded.AllocatorEpoch != card.AllocatorEpoch || decoded.AllocatorSequence != card.AllocatorSequence {
		t.Fatalf("round-tripped card = %+v", decoded)
	}
}
