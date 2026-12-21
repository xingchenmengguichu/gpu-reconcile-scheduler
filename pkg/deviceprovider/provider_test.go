package deviceprovider

import (
	"context"
	"testing"
)

func TestParseNVIDIASMIInventory(t *testing.T) {
	const data = `0, GPU-aaaa, 00000000:01:00.0, NVIDIA RTX 4060 Laptop GPU, 8188
1, GPU-bbbb, 00000000:02:00.0, NVIDIA RTX 4060 Laptop GPU, 8188
`
	snapshot, err := ParseNVIDIASMI("node-a", []byte(data), 5000)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.ObservedAtMillis != 5000 || len(snapshot.Devices) != 2 {
		t.Fatalf("snapshot=%+v", snapshot)
	}
	first := snapshot.Devices[0]
	if first.CardID != "node-a/card-0" || first.DeviceID != "gpu-0" || first.UUID != "GPU-aaaa" ||
		first.PCIAddress != "00000000:01:00.0" || first.MemoryMiB != 8188 || first.Node != "node-a" {
		t.Fatalf("first device=%+v", first)
	}
}

func TestParseNVIDIASMIRejectsInvalidOrDuplicate(t *testing.T) {
	for name, data := range map[string]string{
		"empty":     "",
		"missing":   "0, GPU-aaaa, 0000:01:00.0, GPU\n",
		"badmemory": "0, GPU-aaaa, 0000:01:00.0, GPU, zero\n",
		"dupuuid":   "0, GPU-aaaa, 0000:01:00.0, GPU, 1024\n1, GPU-aaaa, 0000:02:00.0, GPU, 1024\n",
		"duppci":    "0, GPU-aaaa, 0000:01:00.0, GPU, 1024\n1, GPU-bbbb, 0000:01:00.0, GPU, 1024\n",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseNVIDIASMI("node-a", []byte(data), 5000); err == nil {
				t.Fatal("invalid inventory accepted")
			}
		})
	}
	if _, err := ParseNVIDIASMI("", []byte("0, GPU-aaaa, 0000:01:00.0, GPU, 1024\n"), 5000); err == nil {
		t.Fatal("empty node accepted")
	}
}

func TestStaticProviderSnapshot(t *testing.T) {
	provider := StaticProvider{{PoolID: "node-a", Node: "node-a", DeviceID: "gpu-0", CardID: "node-a/card-0", Healthy: true}}
	snapshot, err := provider.Snapshot(context.Background(), 7000)
	if err != nil || snapshot.ObservedAtMillis != 7000 || len(snapshot.Devices) != 1 {
		t.Fatalf("snapshot=%+v err=%v", snapshot, err)
	}
}
