package deviceprovider

import (
	"reflect"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestMapDeviceAttributesProviderNeutral(t *testing.T) {
	device := Device{
		PoolID: "node-a", Node: "node-a",
		DeviceID: "gpu-0", CardID: "node-a/card-0",
		PartitionID: "mig-0-0", UUID: "MIG-a100/1/0",
		PCIAddress: "0000:01:00.0", Model: "NVIDIA A100-SXM4-40GB",
		Form: model.FormWhole, MemoryMiB: 5120, SliceCount: 1, Healthy: true,
		Attributes: map[string]string{
			"mig_profile": "1g.5gb",
			"other":       "ignored",
		},
	}
	originalAttributes := map[string]string{
		"mig_profile": "1g.5gb",
		"other":       "ignored",
	}
	const domain = "gpu.reconcile.example"
	attributes, err := MapDeviceAttributes(device, domain)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		domain + "/uuid":         "MIG-a100/1/0",
		domain + "/pci_address":  "0000:01:00.0",
		domain + "/model":        "NVIDIA A100-SXM4-40GB",
		domain + "/device_id":    "gpu-0",
		domain + "/card_id":      "node-a/card-0",
		domain + "/partition_id": "mig-0-0",
		domain + "/form":         "whole",
		domain + "/mig_profile":  "1g.5gb",
	}
	if !reflect.DeepEqual(attributes, want) {
		t.Fatalf("attributes=%+v, want %+v", attributes, want)
	}
	if !reflect.DeepEqual(device.Attributes, originalAttributes) {
		t.Fatalf("input attributes mutated: %+v", device.Attributes)
	}
	attributes["extra"] = "mutated"
	repeated, err := MapDeviceAttributes(device, domain)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(repeated, want) {
		t.Fatalf("repeated attributes=%+v, want %+v", repeated, want)
	}
}

func TestMapDeviceAttributesOmitsAbsentOptionalFields(t *testing.T) {
	device := Device{
		DeviceID: "gpu-0", CardID: "node-a/card-0",
		Model: "NVIDIA RTX 4060 Laptop GPU", Form: model.FormWhole,
	}
	attributes, err := MapDeviceAttributes(device, "deviceprovider")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"deviceprovider/model":     "NVIDIA RTX 4060 Laptop GPU",
		"deviceprovider/device_id": "gpu-0",
		"deviceprovider/card_id":   "node-a/card-0",
		"deviceprovider/form":      "whole",
	}
	if !reflect.DeepEqual(attributes, want) {
		t.Fatalf("attributes=%+v, want %+v", attributes, want)
	}
}

func TestMapDeviceAttributesFromParsedMIG(t *testing.T) {
	const data = "GPU 0: NVIDIA A100-SXM4-40GB (UUID: GPU-a100)\n" +
		"  MIG 1g.5gb Device 0: (UUID: MIG-a100/1/0)\n"
	snapshot, err := ParseNVIDIASMIListings("node-a", []byte(data), 5000)
	if err != nil {
		t.Fatal(err)
	}
	attributes, err := MapDeviceAttributes(snapshot.Devices[1], "gpu.reconcile.example")
	if err != nil {
		t.Fatal(err)
	}
	if attributes["gpu.reconcile.example/card_id"] != "node-a/card-0" ||
		attributes["gpu.reconcile.example/device_id"] != "gpu-0" ||
		attributes["gpu.reconcile.example/partition_id"] != "mig-0-0" ||
		attributes["gpu.reconcile.example/uuid"] != "MIG-a100/1/0" ||
		attributes["gpu.reconcile.example/mig_profile"] != "1g.5gb" ||
		attributes["gpu.reconcile.example/form"] != "whole" {
		t.Fatalf("mapped MIG attributes=%+v", attributes)
	}
}

func TestMapDeviceAttributesValidatesDomainFormAndProfile(t *testing.T) {
	device := Device{DeviceID: "gpu-0", CardID: "node-a/card-0", Form: model.FormWhole}
	for _, domain := range []string{"deviceprovider", "gpu.reconcile.example", "a-b.c1", "0.example"} {
		if _, err := MapDeviceAttributes(device, domain); err != nil {
			t.Fatalf("valid domain %q rejected: %v", domain, err)
		}
	}
	invalidDomains := []string{
		"", "GPU.example", "gpu_example", "-gpu.example", "gpu-.example",
		"gpu..example", ".gpu.example", "gpu.example.", "gpu/example",
		"gpu example", "gpu.example\n", "a." + strings.Repeat("b", 64) + ".example",
		strings.Repeat("a", 254), "gpu.-example", "gpu.example-",
	}
	for _, domain := range invalidDomains {
		if _, err := MapDeviceAttributes(device, domain); err == nil {
			t.Fatalf("invalid domain %q accepted", domain)
		}
	}

	unknownForm := device
	unknownForm.Form = model.Form("mig")
	if _, err := MapDeviceAttributes(unknownForm, "gpu.example"); err == nil {
		t.Fatal("unknown form accepted")
	}

	for name, profile := range map[string]string{
		"invalid":  "1g.0gb",
		"overflow": "1g.9223372036854775807gb",
		"empty":    "",
	} {
		t.Run("mig profile "+name, func(t *testing.T) {
			invalid := device
			invalid.Attributes = map[string]string{"mig_profile": profile}
			if _, err := MapDeviceAttributes(invalid, "gpu.example"); err == nil {
				t.Fatalf("invalid mig_profile %q accepted", profile)
			}
		})
	}

	badValue := device
	badValue.Model = "NVIDIA\tGPU"
	if _, err := MapDeviceAttributes(badValue, "gpu.example"); err == nil {
		t.Fatal("control character in model accepted")
	}
}
