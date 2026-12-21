package deviceprovider

import (
	"math"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestParseNVIDIASMIListingsWholeGPUsAndDeterminism(t *testing.T) {
	const data = "GPU 1: NVIDIA H100 SXM5 80GB (UUID: GPU-h100)\r\n" +
		"\n" +
		"GPU 0: NVIDIA RTX 4060 Laptop GPU (UUID: GPU-rtx)\n"
	snapshot, err := ParseNVIDIASMIListings("node-a", []byte(data), 5000)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.ObservedAtMillis != 5000 || len(snapshot.Devices) != 2 {
		t.Fatalf("snapshot=%+v", snapshot)
	}
	first := snapshot.Devices[0]
	if first.PoolID != "node-a" || first.Node != "node-a" ||
		first.CardID != "node-a/card-0" || first.DeviceID != "gpu-0" ||
		first.PartitionID != "" || first.UUID != "GPU-rtx" ||
		first.Model != "NVIDIA RTX 4060 Laptop GPU" ||
		first.Form != model.FormWhole || first.MemoryMiB != 0 || first.SliceCount != 1 ||
		!first.Healthy || first.ReadyAtMillis != 5000 {
		t.Fatalf("first device=%+v", first)
	}
	if !reflect.DeepEqual(first.Attributes, map[string]string{
		"uuid": "GPU-rtx", "model": "NVIDIA RTX 4060 Laptop GPU",
	}) {
		t.Fatalf("first attributes=%+v", first.Attributes)
	}
	second := snapshot.Devices[1]
	if second.CardID != "node-a/card-1" || second.DeviceID != "gpu-1" ||
		second.UUID != "GPU-h100" || second.Model != "NVIDIA H100 SXM5 80GB" {
		t.Fatalf("second device=%+v", second)
	}
	repeated, err := ParseNVIDIASMIListings("node-a", []byte(data), 5000)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(snapshot, repeated) {
		t.Fatalf("non-deterministic snapshot: first=%+v second=%+v", snapshot, repeated)
	}
}

func TestParseNVIDIASMIListingsMIGPartitions(t *testing.T) {
	const data = `GPU 0: NVIDIA A100-SXM4-40GB (UUID: GPU-a100)
  MIG 2g.10gb Device 1: (UUID: MIG-a100/2/1)
  MIG 1g.5gb Device 0: (UUID: MIG-a100/1/0)
GPU 1: NVIDIA A100-SXM4-40GB (UUID: GPU-a101)
  MIG 1g.10gb Device 0: (UUID: MIG-a101/1/0)
`
	snapshot, err := ParseNVIDIASMIListings("node-a", []byte(data), 6000)
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Devices) != 5 {
		t.Fatalf("devices=%d, want 5: %+v", len(snapshot.Devices), snapshot.Devices)
	}
	parent := snapshot.Devices[0]
	if parent.DeviceID != "gpu-0" || parent.CardID != "node-a/card-0" ||
		parent.PartitionID != "" || parent.UUID != "GPU-a100" {
		t.Fatalf("parent=%+v", parent)
	}
	firstPartition := snapshot.Devices[1]
	if firstPartition.PoolID != "node-a" || firstPartition.Node != "node-a" ||
		firstPartition.CardID != parent.CardID || firstPartition.DeviceID != parent.DeviceID ||
		firstPartition.PartitionID != "mig-0-0" || firstPartition.UUID != "MIG-a100/1/0" ||
		firstPartition.Model != parent.Model || firstPartition.Form != model.FormWhole ||
		firstPartition.MemoryMiB != 5120 || firstPartition.SliceCount != 1 ||
		!firstPartition.Healthy || firstPartition.ReadyAtMillis != 6000 {
		t.Fatalf("first partition=%+v", firstPartition)
	}
	wantFirstAttributes := map[string]string{
		"uuid":             "MIG-a100/1/0",
		"model":            "NVIDIA A100-SXM4-40GB",
		"mig_profile":      "1g.5gb",
		"mig_device":       "0",
		"parent_card_id":   "node-a/card-0",
		"parent_device_id": "gpu-0",
		"parent_uuid":      "GPU-a100",
	}
	if !reflect.DeepEqual(firstPartition.Attributes, wantFirstAttributes) {
		t.Fatalf("first partition attributes=%+v", firstPartition.Attributes)
	}
	secondPartition := snapshot.Devices[2]
	if secondPartition.PartitionID != "mig-0-1" || secondPartition.UUID != "MIG-a100/2/1" ||
		secondPartition.MemoryMiB != 10240 ||
		secondPartition.Attributes["mig_profile"] != "2g.10gb" ||
		secondPartition.Attributes["mig_device"] != "1" {
		t.Fatalf("second partition=%+v", secondPartition)
	}
	secondParent := snapshot.Devices[3]
	if secondParent.CardID != "node-a/card-1" || secondParent.DeviceID != "gpu-1" ||
		secondParent.UUID != "GPU-a101" || secondParent.PartitionID != "" {
		t.Fatalf("second parent=%+v", secondParent)
	}
	secondGPUPartition := snapshot.Devices[4]
	if secondGPUPartition.PartitionID != "mig-1-0" || secondGPUPartition.UUID != "MIG-a101/1/0" ||
		secondGPUPartition.MemoryMiB != 10240 ||
		secondGPUPartition.CardID != secondParent.CardID ||
		secondGPUPartition.DeviceID != secondParent.DeviceID {
		t.Fatalf("second GPU partition=%+v", secondGPUPartition)
	}
	seenPartitions := make(map[string]struct{}, 3)
	for _, device := range snapshot.Devices {
		if device.PartitionID == "" {
			continue
		}
		if _, duplicate := seenPartitions[device.PartitionID]; duplicate {
			t.Fatalf("duplicate partition id %q", device.PartitionID)
		}
		seenPartitions[device.PartitionID] = struct{}{}
	}
	if len(seenPartitions) != 3 {
		t.Fatalf("partition ids=%v", seenPartitions)
	}
	repeated, err := ParseNVIDIASMIListings("node-a", []byte(data), 6000)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(snapshot, repeated) {
		t.Fatalf("non-deterministic MIG snapshot: first=%+v second=%+v", snapshot, repeated)
	}
}

func TestParseNVIDIASMIListingsRejectsInvalidInput(t *testing.T) {
	validParent := "GPU 0: NVIDIA A100-SXM4-40GB (UUID: GPU-a100)\n"
	cases := map[string]string{
		"empty":                     "",
		"blank lines only":          "\n \n\t\n",
		"malformed parent":          "GPU zero: Model (UUID: GPU-a)\n",
		"missing parent uuid":       "GPU 0: Model\n",
		"wrong parent uuid prefix":  "GPU 0: Model (UUID: gpu-a)\n",
		"empty parent model":        "GPU 0:  (UUID: GPU-a)\n",
		"indented parent":           " GPU 0: Model (UUID: GPU-a)\n",
		"missing model":             "GPU 0: (UUID: GPU-a)\n",
		"parent index overflow":     "GPU 999999999999999999999999: Model (UUID: GPU-a)\n",
		"unexpected trailing line":  validParent + "trailing garbage\n",
		"orphan mig":                "  MIG 1g.5gb Device 0: (UUID: MIG-a)\n" + validParent,
		"unindented mig":            validParent + "MIG 1g.5gb Device 0: (UUID: MIG-a)\n",
		"tab indented mig":          validParent + "\tMIG 1g.5gb Device 0: (UUID: MIG-a)\n",
		"missing mig uuid":          validParent + "  MIG 1g.5gb Device 0: (UUID: )\n",
		"missing mig uuid wrapper":  validParent + "  MIG 1g.5gb Device 0:\n",
		"wrong mig uuid prefix":     validParent + "  MIG 1g.5gb Device 0: (UUID: GPU-mig)\n",
		"malformed mig profile":     validParent + "  MIG 1g Device 0: (UUID: MIG-a)\n",
		"zero mig compute":          validParent + "  MIG 0g.5gb Device 0: (UUID: MIG-a)\n",
		"zero mig memory":           validParent + "  MIG 1g.0gb Device 0: (UUID: MIG-a)\n",
		"leading zero mig profile":  validParent + "  MIG 01g.5gb Device 0: (UUID: MIG-a)\n",
		"profile suffix":            validParent + "  MIG 1g.5gb+me Device 0: (UUID: MIG-a)\n",
		"duplicate gpu index":       "GPU 0: Model A (UUID: GPU-a)\nGPU 0: Model B (UUID: GPU-b)\n",
		"duplicate gpu uuid":        "GPU 0: Model A (UUID: GPU-a)\nGPU 1: Model B (UUID: GPU-a)\n",
		"duplicate mig index":       validParent + "  MIG 1g.5gb Device 0: (UUID: MIG-a)\n  MIG 1g.10gb Device 0: (UUID: MIG-b)\n",
		"duplicate mig uuid":        validParent + "  MIG 1g.5gb Device 0: (UUID: MIG-a)\n  MIG 1g.10gb Device 1: (UUID: MIG-a)\n",
		"duplicate mig uuid later":  validParent + "  MIG 1g.5gb Device 0: (UUID: MIG-a)\nGPU 1: Model B (UUID: GPU-b)\n  MIG 1g.10gb Device 0: (UUID: MIG-a)\n",
		"mig index overflow":        validParent + "  MIG 1g.5gb Device 999999999999999999999999: (UUID: MIG-a)\n",
		"mig memory overflow":       validParent + "  MIG 1g.9223372036854775807gb Device 0: (UUID: MIG-a)\n",
		"mig memory parse overflow": validParent + "  MIG 1g.999999999999999999999999gb Device 0: (UUID: MIG-a)\n",
		"mig compute overflow":      validParent + "  MIG 999999999999999999999999g.5gb Device 0: (UUID: MIG-a)\n",
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseNVIDIASMIListings("node-a", []byte(data), 5000); err == nil {
				t.Fatalf("invalid listing accepted: %q", data)
			}
		})
	}
	for name, node := range map[string]string{"empty node": "", "blank node": " \t"} {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseNVIDIASMIListings(node, []byte(validParent), 5000); err == nil {
				t.Fatal("invalid node accepted")
			}
		})
	}
	if _, err := ParseNVIDIASMIListings("node-a", []byte(validParent), -1); err == nil {
		t.Fatal("negative observedAtMillis accepted")
	}
}

func TestParseMIGProfile(t *testing.T) {
	valid := map[string]int64{
		"1g.5gb":  5120,
		"1g.10gb": 10240,
		"2g.10gb": 10240,
		"7g.80gb": 81920,
	}
	for profile, want := range valid {
		got, err := parseMIGProfile(profile)
		if err != nil || got != want {
			t.Fatalf("parseMIGProfile(%q) = %d, %v; want %d", profile, got, err, want)
		}
	}
	maxGiB := strconv.FormatInt(math.MaxInt64/1024, 10)
	if got, err := parseMIGProfile("1g." + maxGiB + "gb"); err != nil || got != (math.MaxInt64/1024)*1024 {
		t.Fatalf("max representable profile = %d, %v", got, err)
	}
	overMaxGiB := strconv.FormatInt(math.MaxInt64/1024+1, 10)
	invalid := []string{
		"", "1g", "1g.", ".5gb", "0g.5gb", "1g.0gb", "01g.5gb", "1g.05gb",
		"1g.5gb+me", "1g.5tb", "1g.5gb.extra", "1g.5gb ",
		"1g." + overMaxGiB + "gb",
		"999999999999999999999999g.5gb",
	}
	for _, profile := range invalid {
		if _, err := parseMIGProfile(profile); err == nil {
			t.Fatalf("parseMIGProfile(%q) accepted", profile)
		}
	}
	if !strings.Contains(func() string {
		_, err := parseMIGProfile("1g." + overMaxGiB + "gb")
		if err == nil {
			return ""
		}
		return err.Error()
	}(), "overflow") {
		t.Fatal("overflow profile error should mention overflow")
	}
}
