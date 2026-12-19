package dra

import (
	"strings"
	"testing"
)

func TestCardMappingAllowsMultiplePartitionsOfOnePhysicalCard(t *testing.T) {
	data := []byte(`{"devices":[
		{"pool":"node-a","device":"gpu-0-part-0","partition_id":"part-0","node":"node-a","card_id":"node-a/card-0","uuid":"GPU-0","pci_address":"0000:01:00.0","form":"whole","memory_mib":2048,"slice_count":1},
		{"pool":"node-a","device":"gpu-0-part-1","partition_id":"part-1","node":"node-a","card_id":"node-a/card-0","uuid":"GPU-0","pci_address":"0000:01:00.0","form":"whole","memory_mib":2048,"slice_count":1}
	]}`)
	mappings, err := ParseCardMappings(data)
	if err != nil {
		t.Fatalf("ParseCardMappings: %v", err)
	}
	devices, err := mappings.Devices("node-a", "node-a")
	if err != nil {
		t.Fatal(err)
	}
	if len(devices) != 2 || devices[0].Card.ID != "node-a/card-0" || devices[1].Card.ID != "node-a/card-0" {
		t.Fatalf("devices = %+v", devices)
	}
	if devices[0].PartitionID != "part-0" || devices[1].PartitionID != "part-1" {
		t.Fatalf("partition ids = %+v", devices)
	}
	allocator, err := New([]Pool{{ID: "node-a", Node: "node-a", Generation: 1, Devices: devices}}, nil)
	if err != nil {
		t.Fatalf("allocator: %v", err)
	}
	if got := len(allocator.Pools()[0].Devices); got != 2 {
		t.Fatalf("pool devices = %d, want 2", got)
	}
}

func TestCardMappingRejectsDuplicateOrMixedPartitions(t *testing.T) {
	for name, data := range map[string]string{
		"duplicate partition": `{"devices":[
			{"pool":"node-a","device":"gpu-0","partition_id":"part-0","node":"node-a","card_id":"node-a/card-0","uuid":"GPU-0","pci_address":"0000:01:00.0","form":"whole","memory_mib":2048,"slice_count":1},
			{"pool":"node-a","device":"gpu-1","partition_id":"part-0","node":"node-a","card_id":"node-a/card-0","uuid":"GPU-0","pci_address":"0000:01:00.0","form":"whole","memory_mib":2048,"slice_count":1}
		]}`,
		"mixed partitionless": `{"devices":[
			{"pool":"node-a","device":"gpu-0","node":"node-a","card_id":"node-a/card-0","uuid":"GPU-0","pci_address":"0000:01:00.0","form":"whole","memory_mib":2048,"slice_count":1},
			{"pool":"node-a","device":"gpu-1","partition_id":"part-1","node":"node-a","card_id":"node-a/card-0","uuid":"GPU-0","pci_address":"0000:01:00.0","form":"whole","memory_mib":2048,"slice_count":1}
		]}`,
		"conflicting partition identity": `{"devices":[
			{"pool":"node-a","device":"gpu-0","partition_id":"part-0","node":"node-a","card_id":"node-a/card-0","uuid":"GPU-0","pci_address":"0000:01:00.0","form":"whole","memory_mib":2048,"slice_count":1},
			{"pool":"node-a","device":"gpu-1","partition_id":"part-1","node":"node-a","card_id":"node-a/card-0","uuid":"GPU-1","pci_address":"0000:01:00.0","form":"whole","memory_mib":2048,"slice_count":1}
		]}`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseCardMappings([]byte(data)); err == nil {
				t.Fatal("invalid partition mapping accepted")
			} else if name == "conflicting partition identity" && !strings.Contains(err.Error(), "conflicting identity") {
				t.Fatalf("error = %v, want conflicting identity", err)
			}
		})
	}
}
