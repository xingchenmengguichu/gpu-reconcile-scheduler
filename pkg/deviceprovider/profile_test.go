package deviceprovider

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/strictjson"
)

const validModelJSON = `{"model":"NVIDIA A100-SXM4-40GB","vendor":"nvidia","memory_mib":40960,"mig_slices":7,"mig_profiles":[{"profile":"1g.5gb","compute_slices":1,"memory_mib":5120,"slice_count":1},{"profile":"2g.10gb","compute_slices":2,"memory_mib":10240,"slice_count":1},{"profile":"7g.40gb","compute_slices":7,"memory_mib":40960,"slice_count":1}]}`

func profileDocumentJSON(models string) string {
	return `{"schema_version":1,"provider":{"id":"synthetic-nvidia","vendor":"nvidia","name":"Synthetic offline fixture","synthetic":true},"attribute_domain":"gpu-reconcile.io","cdi":{"vendor":"dra.gpu-reconcile.io","class":"gpu","version":"0.6.0"},"models":[` + models + `]}`
}

func validProfileJSON() string {
	return profileDocumentJSON(validModelJSON)
}

const testListing = `GPU 0: NVIDIA A100-SXM4-40GB (UUID: GPU-a100-0)
  MIG 1g.5gb Device 0: (UUID: MIG-a100-0/1/0)
  MIG 2g.10gb Device 1: (UUID: MIG-a100-0/2/1)
GPU 1: NVIDIA A100-SXM4-40GB (UUID: GPU-a100-1)
  MIG 1g.5gb Device 0: (UUID: MIG-a100-1/1/0)
`

func TestParseProfilesValidAndGetters(t *testing.T) {
	profiles, err := ParseProfiles([]byte(validProfileJSON()))
	if err != nil {
		t.Fatal(err)
	}
	if provider := profiles.Provider(); provider.ID != "synthetic-nvidia" || provider.Vendor != "nvidia" || !provider.Synthetic {
		t.Fatalf("provider=%+v", provider)
	}
	if got := profiles.AttributeDomain(); got != "gpu-reconcile.io" {
		t.Fatalf("attribute domain=%q", got)
	}
	if cdi := profiles.CDI(); cdi.Vendor != "dra.gpu-reconcile.io" || cdi.Class != "gpu" || cdi.Version != "0.6.0" {
		t.Fatalf("cdi=%+v", cdi)
	}
	models := profiles.Models()
	if len(models) != 1 || models[0].Model != "NVIDIA A100-SXM4-40GB" || models[0].MemoryMiB != 40960 || models[0].MIGSlices != 7 {
		t.Fatalf("models=%+v", models)
	}
	modelProfile, ok := profiles.Model("NVIDIA A100-SXM4-40GB")
	if !ok || len(modelProfile.MIGProfiles) != 3 {
		t.Fatalf("model=%+v ok=%v", modelProfile, ok)
	}
	migProfile, ok := profiles.MIGProfile("NVIDIA A100-SXM4-40GB", "2g.10gb")
	if !ok || migProfile.ComputeSlices != 2 || migProfile.MemoryMiB != 10240 || migProfile.SliceCount != 1 {
		t.Fatalf("mig profile=%+v ok=%v", migProfile, ok)
	}
	if _, ok := profiles.MIGProfile("NVIDIA A100-SXM4-40GB", "9g.99gb"); ok {
		t.Fatal("unknown MIG profile reported as present")
	}
	identity, err := profiles.CDIIdentity("gpu-0-mig-0-0")
	if err != nil {
		t.Fatal(err)
	}
	wantIdentity := CDIIdentity{
		Vendor: "dra.gpu-reconcile.io", Class: "gpu", Kind: "dra.gpu-reconcile.io/gpu",
		DeviceName: "gpu-0-mig-0-0", QualifiedName: "dra.gpu-reconcile.io/gpu=gpu-0-mig-0-0",
	}
	if identity != wantIdentity {
		t.Fatalf("identity=%+v, want %+v", identity, wantIdentity)
	}
}

func TestParseProfilesRejectsStrictJSONAndValidationErrors(t *testing.T) {
	valid := validProfileJSON()
	strictCases := map[string]struct {
		data       string
		wantSubstr string
		wantDupKey bool
	}{
		"empty":                 {data: "  \n"},
		"not object":            {data: "[]"},
		"malformed":             {data: `{"schema_version":`},
		"trailing value":        {data: valid + ` {}`},
		"unknown top-level":     {data: strings.Replace(valid, `"schema_version":1,`, `"schema_version":1,"extra":true,`, 1), wantSubstr: "unknown field"},
		"unknown provider":      {data: strings.Replace(valid, `"synthetic":true`, `"synthetic":true,"nvml":true`, 1), wantSubstr: "unknown field"},
		"unknown cdi":           {data: strings.Replace(valid, `"version":"0.6.0"`, `"version":"0.6.0","runtime":"nvidia"`, 1), wantSubstr: "unknown field"},
		"unknown model":         {data: strings.Replace(valid, `"mig_slices":7,`, `"mig_slices":7,"nvml_index":0,`, 1), wantSubstr: "unknown field"},
		"unknown mig profile":   {data: strings.Replace(valid, `"slice_count":1}`, `"slice_count":1,"gpu_instance":1}`, 1), wantSubstr: "unknown field"},
		"duplicate top-level":   {data: strings.Replace(valid, `"attribute_domain":"gpu-reconcile.io",`, `"attribute_domain":"gpu-reconcile.io","attribute_domain":"gpu-reconcile.io",`, 1), wantDupKey: true},
		"duplicate nested":      {data: strings.Replace(valid, `"vendor":"nvidia","memory_mib"`, `"vendor":"nvidia","vendor":"nvidia","memory_mib"`, 1), wantDupKey: true},
		"case-only duplicate":   {data: strings.Replace(valid, `"attribute_domain":"gpu-reconcile.io",`, `"attribute_domain":"gpu-reconcile.io","Attribute_Domain":"gpu-reconcile.io",`, 1), wantDupKey: true},
		"duplicate model key":   {data: strings.Replace(valid, `"mig_slices":7,`, `"mig_slices":7,"mig_slices":7,`, 1), wantDupKey: true},
		"duplicate profile key": {data: strings.Replace(valid, `"profile":"1g.5gb"`, `"profile":"1g.5gb","profile":"1g.5gb"`, 1), wantDupKey: true},
	}
	for name, tc := range strictCases {
		t.Run(name, func(t *testing.T) {
			_, err := ParseProfiles([]byte(tc.data))
			if err == nil {
				t.Fatal("ParseProfiles accepted invalid document")
			}
			if tc.wantDupKey && !errors.Is(err, strictjson.ErrDuplicateKey) {
				t.Fatalf("error=%v, want duplicate key", err)
			}
			if tc.wantSubstr != "" && !strings.Contains(err.Error(), tc.wantSubstr) {
				t.Fatalf("error=%q, want substring %q", err.Error(), tc.wantSubstr)
			}
			if !errors.Is(err, ErrInvalidProfile) && !errors.Is(err, strictjson.ErrDuplicateKey) && !errors.Is(err, strictjson.ErrMultipleValues) {
				// JSON decoder errors (unknown field, malformed) are wrapped by
				// ParseProfiles without ErrInvalidProfile; that is acceptable as
				// long as parsing failed closed.
				if tc.wantSubstr == "" && !strings.Contains(err.Error(), "deviceprovider: parse profile") {
					t.Fatalf("unexpected error %v", err)
				}
			}
		})
	}

	validationCases := map[string]string{
		"missing provider":          `{"schema_version":1,"attribute_domain":"gpu-reconcile.io","cdi":{"vendor":"dra.gpu-reconcile.io","class":"gpu","version":"0.6.0"},"models":[]}`,
		"schema version missing":    strings.Replace(valid, `"schema_version":1,`, ``, 1),
		"schema version wrong":      strings.Replace(valid, `"schema_version":1`, `"schema_version":2`, 1),
		"provider id missing":       strings.Replace(valid, `"id":"synthetic-nvidia",`, ``, 1),
		"provider vendor bad":       strings.Replace(valid, `"vendor":"nvidia"`, `"vendor":"NVIDIA"`, 1),
		"provider name missing":     strings.Replace(valid, `"name":"Synthetic offline fixture",`, ``, 1),
		"provider not synthetic":    strings.Replace(valid, `"synthetic":true`, `"synthetic":false`, 1),
		"attribute domain bad":      strings.Replace(valid, `"attribute_domain":"gpu-reconcile.io"`, `"attribute_domain":"GPU_bad"`, 1),
		"cdi vendor bad":            strings.Replace(valid, `"vendor":"dra.gpu-reconcile.io"`, `"vendor":"bad/vendor"`, 1),
		"cdi class bad":             strings.Replace(valid, `"class":"gpu"`, `"class":"GPU"`, 1),
		"cdi version bad":           strings.Replace(valid, `"version":"0.6.0"`, `"version":"0.6"`, 1),
		"empty models":              profileDocumentJSON(""),
		"duplicate model":           profileDocumentJSON(validModelJSON + "," + validModelJSON),
		"model vendor mismatch":     profileDocumentJSON(strings.Replace(validModelJSON, `"vendor":"nvidia"`, `"vendor":"amd"`, 1)),
		"model memory zero":         profileDocumentJSON(strings.Replace(validModelJSON, `"memory_mib":40960`, `"memory_mib":0`, 1)),
		"model mig slices zero":     profileDocumentJSON(strings.Replace(validModelJSON, `"mig_slices":7`, `"mig_slices":0`, 1)),
		"model empty name":          profileDocumentJSON(strings.Replace(validModelJSON, `"model":"NVIDIA A100-SXM4-40GB"`, `"model":""`, 1)),
		"duplicate mig profile":     profileDocumentJSON(strings.Replace(validModelJSON, `"profile":"2g.10gb"`, `"profile":"1g.5gb"`, 1)),
		"bad mig profile token":     profileDocumentJSON(strings.Replace(validModelJSON, `"profile":"1g.5gb"`, `"profile":"1g"`, 1)),
		"geometry compute mismatch": profileDocumentJSON(strings.Replace(validModelJSON, `"compute_slices":1`, `"compute_slices":2`, 1)),
		"geometry memory mismatch":  profileDocumentJSON(strings.Replace(validModelJSON, `"memory_mib":5120`, `"memory_mib":6144`, 1)),
		"profile compute overflow":  profileDocumentJSON(strings.Replace(validModelJSON, `"mig_slices":7`, `"mig_slices":4`, 1)),
		"profile memory overflow":   profileDocumentJSON(strings.Replace(validModelJSON, `"memory_mib":40960`, `"memory_mib":30000`, 1)),
		"profile slices overflow":   profileDocumentJSON(strings.Replace(validModelJSON, `"profile":"1g.5gb","compute_slices":1,"memory_mib":5120,"slice_count":1`, `"profile":"1g.5gb","compute_slices":1,"memory_mib":5120,"slice_count":8`, 1)),
	}
	for name, data := range validationCases {
		t.Run("validation "+name, func(t *testing.T) {
			if _, err := ParseProfiles([]byte(data)); err == nil {
				t.Fatal("ParseProfiles accepted invalid profile")
			} else if !errors.Is(err, ErrInvalidProfile) {
				t.Fatalf("error=%v, want ErrInvalidProfile", err)
			}
		})
	}
}

func TestResolveSnapshotWholeAndMIGMapping(t *testing.T) {
	profiles, err := ParseProfiles([]byte(validProfileJSON()))
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := ParseNVIDIASMIListings("node-a", []byte(testListing), 5000)
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := profiles.ResolveSnapshot(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if len(resolved) != 5 {
		t.Fatalf("resolved=%d, want 5", len(resolved))
	}
	wantOrder := []string{"gpu-0", "gpu-0-mig-0-0", "gpu-0-mig-0-1", "gpu-1", "gpu-1-mig-1-0"}
	for i, device := range resolved {
		if device.CDI.DeviceName != wantOrder[i] {
			t.Fatalf("resolved[%d] device name=%q, want %q", i, device.CDI.DeviceName, wantOrder[i])
		}
		if device.CDI.QualifiedName != device.CDI.Kind+"="+device.CDI.DeviceName {
			t.Fatalf("resolved[%d] qualified name=%q", i, device.CDI.QualifiedName)
		}
		if device.Attributes["gpu-reconcile.io/profile"] == "" || device.Attributes["gpu-reconcile.io/memory_mib"] == "" {
			t.Fatalf("resolved[%d] missing profile attributes: %+v", i, device.Attributes)
		}
	}
	whole := resolved[0]
	if whole.Profile != "whole" || whole.Form != model.FormWhole || whole.MemoryMiB != 40960 || whole.SliceCount != 1 ||
		whole.UUID != "GPU-a100-0" || whole.CardUUID != "GPU-a100-0" || whole.CDI.QualifiedName != "dra.gpu-reconcile.io/gpu=gpu-0" {
		t.Fatalf("whole=%+v", whole)
	}
	wantWholeAttributes := map[string]string{
		"gpu-reconcile.io/uuid":        "GPU-a100-0",
		"gpu-reconcile.io/model":       "NVIDIA A100-SXM4-40GB",
		"gpu-reconcile.io/device_id":   "gpu-0",
		"gpu-reconcile.io/card_id":     "node-a/card-0",
		"gpu-reconcile.io/form":        "whole",
		"gpu-reconcile.io/profile":     "whole",
		"gpu-reconcile.io/memory_mib":  "40960",
		"gpu-reconcile.io/slice_count": "1",
	}
	if !reflect.DeepEqual(whole.Attributes, wantWholeAttributes) {
		t.Fatalf("whole attributes=%+v, want %+v", whole.Attributes, wantWholeAttributes)
	}
	partition := resolved[1]
	if partition.Profile != "1g.5gb" || partition.MemoryMiB != 5120 || partition.SliceCount != 1 || partition.ComputeSlices != 1 ||
		partition.PartitionID != "mig-0-0" || partition.UUID != "MIG-a100-0/1/0" || partition.CardUUID != "GPU-a100-0" ||
		partition.CDI.QualifiedName != "dra.gpu-reconcile.io/gpu=gpu-0-mig-0-0" {
		t.Fatalf("partition=%+v", partition)
	}
	wantPartitionAttributes := map[string]string{
		"gpu-reconcile.io/uuid":           "MIG-a100-0/1/0",
		"gpu-reconcile.io/model":          "NVIDIA A100-SXM4-40GB",
		"gpu-reconcile.io/device_id":      "gpu-0",
		"gpu-reconcile.io/card_id":        "node-a/card-0",
		"gpu-reconcile.io/partition_id":   "mig-0-0",
		"gpu-reconcile.io/form":           "whole",
		"gpu-reconcile.io/mig_profile":    "1g.5gb",
		"gpu-reconcile.io/profile":        "1g.5gb",
		"gpu-reconcile.io/memory_mib":     "5120",
		"gpu-reconcile.io/slice_count":    "1",
		"gpu-reconcile.io/compute_slices": "1",
		"gpu-reconcile.io/parent_uuid":    "GPU-a100-0",
		"gpu-reconcile.io/mig_device":     "0",
	}
	if !reflect.DeepEqual(partition.Attributes, wantPartitionAttributes) {
		t.Fatalf("partition attributes=%+v, want %+v", partition.Attributes, wantPartitionAttributes)
	}

	repeated, err := profiles.ResolveSnapshot(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(resolved, repeated) {
		t.Fatalf("non-deterministic resolution:\nfirst=%+v\nsecond=%+v", resolved, repeated)
	}

	// Reversing the snapshot order must not change the sorted mapping output.
	reversedSnapshot := Snapshot{ObservedAtMillis: snapshot.ObservedAtMillis, Devices: make([]Device, len(snapshot.Devices))}
	for i := range snapshot.Devices {
		reversedSnapshot.Devices[len(snapshot.Devices)-1-i] = snapshot.Devices[i]
	}
	reversed, err := profiles.ResolveSnapshot(reversedSnapshot)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(resolved, reversed) {
		t.Fatalf("reversed snapshot order changed mapping:\nforward=%+v\nreversed=%+v", resolved, reversed)
	}
}

func TestResolveDeviceStandalone(t *testing.T) {
	profiles, err := ParseProfiles([]byte(validProfileJSON()))
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := ParseNVIDIASMIListings("node-a", []byte(testListing), 5000)
	if err != nil {
		t.Fatal(err)
	}
	whole, err := profiles.ResolveDevice(snapshot.Devices[0])
	if err != nil {
		t.Fatal(err)
	}
	if whole.CDI.DeviceName != "gpu-0" || whole.Profile != "whole" {
		t.Fatalf("whole=%+v", whole)
	}
	partition, err := profiles.ResolveDevice(snapshot.Devices[1])
	if err != nil {
		t.Fatal(err)
	}
	if partition.CDI.DeviceName != "gpu-0-mig-0-0" || partition.CardUUID != "GPU-a100-0" {
		t.Fatalf("partition=%+v", partition)
	}

	missingParent := snapshot.Devices[1]
	missingParent.Attributes = map[string]string{"mig_profile": "1g.5gb"}
	if _, err := profiles.ResolveDevice(missingParent); !errors.Is(err, ErrInvalidPartition) {
		t.Fatalf("missing parent error=%v, want ErrInvalidPartition", err)
	}
}

func TestResolveSnapshotFailClosed(t *testing.T) {
	profiles, err := ParseProfiles([]byte(validProfileJSON()))
	if err != nil {
		t.Fatal(err)
	}
	baseSnapshot := func(t *testing.T) Snapshot {
		t.Helper()
		snapshot, err := ParseNVIDIASMIListings("node-a", []byte(testListing), 5000)
		if err != nil {
			t.Fatal(err)
		}
		return snapshot
	}
	clone := func(snapshot Snapshot) Snapshot {
		cloned := Snapshot{ObservedAtMillis: snapshot.ObservedAtMillis, Devices: make([]Device, len(snapshot.Devices))}
		for i, device := range snapshot.Devices {
			cloned.Devices[i] = device
			attributes := make(map[string]string, len(device.Attributes))
			for key, value := range device.Attributes {
				attributes[key] = value
			}
			cloned.Devices[i].Attributes = attributes
		}
		return cloned
	}

	t.Run("empty snapshot", func(t *testing.T) {
		if _, err := profiles.ResolveSnapshot(Snapshot{ObservedAtMillis: 1}); err == nil {
			t.Fatal("empty snapshot accepted")
		}
	})
	t.Run("unknown model", func(t *testing.T) {
		snapshot := clone(baseSnapshot(t))
		snapshot.Devices[0].Model = "NVIDIA Unknown"
		if _, err := profiles.ResolveSnapshot(snapshot); !errors.Is(err, ErrUnknownModel) {
			t.Fatalf("error=%v, want ErrUnknownModel", err)
		}
	})
	t.Run("unknown profile", func(t *testing.T) {
		snapshot := clone(baseSnapshot(t))
		snapshot.Devices[1].Attributes["mig_profile"] = "9g.99gb"
		if _, err := profiles.ResolveSnapshot(snapshot); !errors.Is(err, ErrUnknownProfile) {
			t.Fatalf("error=%v, want ErrUnknownProfile", err)
		}
	})
	t.Run("duplicate UUID", func(t *testing.T) {
		snapshot := clone(baseSnapshot(t))
		snapshot.Devices[4].UUID = snapshot.Devices[1].UUID
		if _, err := profiles.ResolveSnapshot(snapshot); !errors.Is(err, ErrDuplicateUUID) {
			t.Fatalf("error=%v, want ErrDuplicateUUID", err)
		}
	})
	t.Run("empty UUID", func(t *testing.T) {
		snapshot := clone(baseSnapshot(t))
		snapshot.Devices[0].UUID = ""
		if _, err := profiles.ResolveSnapshot(snapshot); !errors.Is(err, ErrInvalidIdentity) {
			t.Fatalf("error=%v, want ErrInvalidIdentity", err)
		}
	})
	t.Run("whole memory over capacity", func(t *testing.T) {
		snapshot := clone(baseSnapshot(t))
		snapshot.Devices[0].MemoryMiB = 40961
		if _, err := profiles.ResolveSnapshot(snapshot); !errors.Is(err, ErrInvalidGeometry) {
			t.Fatalf("error=%v, want ErrInvalidGeometry", err)
		}
	})
	t.Run("partition memory mismatch", func(t *testing.T) {
		snapshot := clone(baseSnapshot(t))
		snapshot.Devices[1].MemoryMiB = 4096
		if _, err := profiles.ResolveSnapshot(snapshot); !errors.Is(err, ErrInvalidGeometry) {
			t.Fatalf("error=%v, want ErrInvalidGeometry", err)
		}
	})
	t.Run("partition slice mismatch", func(t *testing.T) {
		snapshot := clone(baseSnapshot(t))
		snapshot.Devices[1].SliceCount = 2
		if _, err := profiles.ResolveSnapshot(snapshot); !errors.Is(err, ErrInvalidGeometry) {
			t.Fatalf("error=%v, want ErrInvalidGeometry", err)
		}
	})
	t.Run("partition without partition id", func(t *testing.T) {
		snapshot := clone(baseSnapshot(t))
		snapshot.Devices[1].PartitionID = ""
		if _, err := profiles.ResolveSnapshot(snapshot); !errors.Is(err, ErrInvalidPartition) {
			t.Fatalf("error=%v, want ErrInvalidPartition", err)
		}
	})
	t.Run("partition without profile", func(t *testing.T) {
		snapshot := clone(baseSnapshot(t))
		delete(snapshot.Devices[1].Attributes, "mig_profile")
		if _, err := profiles.ResolveSnapshot(snapshot); !errors.Is(err, ErrInvalidPartition) {
			t.Fatalf("error=%v, want ErrInvalidPartition", err)
		}
	})
	t.Run("parent UUID mismatch", func(t *testing.T) {
		snapshot := clone(baseSnapshot(t))
		snapshot.Devices[1].Attributes["parent_uuid"] = "GPU-other"
		if _, err := profiles.ResolveSnapshot(snapshot); !errors.Is(err, ErrInvalidPartition) {
			t.Fatalf("error=%v, want ErrInvalidPartition", err)
		}
	})
	t.Run("parent card mismatch", func(t *testing.T) {
		snapshot := clone(baseSnapshot(t))
		snapshot.Devices[1].Attributes["parent_card_id"] = "node-a/card-9"
		if _, err := profiles.ResolveSnapshot(snapshot); !errors.Is(err, ErrInvalidPartition) {
			t.Fatalf("error=%v, want ErrInvalidPartition", err)
		}
	})
	t.Run("duplicate whole GPU on card", func(t *testing.T) {
		snapshot := clone(baseSnapshot(t))
		// Same card gets a second whole device with a distinct UUID/device ID.
		duplicateWhole := snapshot.Devices[0]
		duplicateWhole.DeviceID = "gpu-9"
		duplicateWhole.UUID = "GPU-a100-9"
		duplicateWhole.Attributes = map[string]string{"uuid": "GPU-a100-9", "model": duplicateWhole.Model}
		snapshot.Devices = append(snapshot.Devices, duplicateWhole)
		if _, err := profiles.ResolveSnapshot(snapshot); !errors.Is(err, ErrInvalidGeometry) {
			t.Fatalf("error=%v, want ErrInvalidGeometry", err)
		}
	})
	t.Run("duplicate partition id", func(t *testing.T) {
		snapshot := clone(baseSnapshot(t))
		duplicate := snapshot.Devices[1]
		duplicate.DeviceID = "gpu-9"
		duplicate.UUID = "MIG-a100-0/1/9"
		duplicate.Attributes = map[string]string{}
		for key, value := range snapshot.Devices[1].Attributes {
			duplicate.Attributes[key] = value
		}
		duplicate.Attributes["uuid"] = duplicate.UUID
		duplicate.Attributes["parent_device_id"] = duplicate.DeviceID
		snapshot.Devices = append(snapshot.Devices, duplicate)
		if _, err := profiles.ResolveSnapshot(snapshot); !errors.Is(err, ErrInvalidGeometry) {
			t.Fatalf("error=%v, want ErrInvalidGeometry", err)
		}
	})

	t.Run("aggregate compute over capacity", func(t *testing.T) {
		const listing = "GPU 0: NVIDIA A100-SXM4-40GB (UUID: GPU-a100-0)\n" +
			"  MIG 2g.10gb Device 0: (UUID: MIG-a/0)\n" +
			"  MIG 2g.10gb Device 1: (UUID: MIG-a/1)\n" +
			"  MIG 2g.10gb Device 2: (UUID: MIG-a/2)\n" +
			"  MIG 2g.10gb Device 3: (UUID: MIG-a/3)\n"
		snapshot, err := ParseNVIDIASMIListings("node-a", []byte(listing), 5000)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := profiles.ResolveSnapshot(snapshot); !errors.Is(err, ErrInvalidGeometry) {
			t.Fatalf("error=%v, want ErrInvalidGeometry", err)
		}
	})
	t.Run("aggregate memory over capacity", func(t *testing.T) {
		const modelJSON = `{"model":"NVIDIA Synthetic-10GB","vendor":"nvidia","memory_mib":10000,"mig_slices":7,"mig_profiles":[{"profile":"1g.5gb","compute_slices":1,"memory_mib":5120,"slice_count":1}]}`
		smallProfiles, err := ParseProfiles([]byte(profileDocumentJSON(modelJSON)))
		if err != nil {
			t.Fatal(err)
		}
		const listing = "GPU 0: NVIDIA Synthetic-10GB (UUID: GPU-syn-0)\n" +
			"  MIG 1g.5gb Device 0: (UUID: MIG-syn/0)\n" +
			"  MIG 1g.5gb Device 1: (UUID: MIG-syn/1)\n"
		snapshot, err := ParseNVIDIASMIListings("node-a", []byte(listing), 5000)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := smallProfiles.ResolveSnapshot(snapshot); !errors.Is(err, ErrInvalidGeometry) {
			t.Fatalf("error=%v, want ErrInvalidGeometry", err)
		}
	})
	t.Run("aggregate slice count over capacity", func(t *testing.T) {
		const modelJSON = `{"model":"NVIDIA Synthetic-40GB","vendor":"nvidia","memory_mib":40960,"mig_slices":7,"mig_profiles":[{"profile":"1g.5gb","compute_slices":1,"memory_mib":5120,"slice_count":4}]}`
		sliceProfiles, err := ParseProfiles([]byte(profileDocumentJSON(modelJSON)))
		if err != nil {
			t.Fatal(err)
		}
		const listing = "GPU 0: NVIDIA Synthetic-40GB (UUID: GPU-syn-0)\n" +
			"  MIG 1g.5gb Device 0: (UUID: MIG-syn/0)\n" +
			"  MIG 1g.5gb Device 1: (UUID: MIG-syn/1)\n"
		snapshot, err := ParseNVIDIASMIListings("node-a", []byte(listing), 5000)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := sliceProfiles.ResolveSnapshot(snapshot); !errors.Is(err, ErrInvalidGeometry) {
			t.Fatalf("error=%v, want ErrInvalidGeometry", err)
		}
	})
}

func TestCDIIdentityRejectsUnsafeDeviceNames(t *testing.T) {
	profiles, err := ParseProfiles([]byte(validProfileJSON()))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"", "gpu 0", "gpu/0", "gpu=0", "gpu\n0", ".", "..", strings.Repeat("a", 254)} {
		if _, err := profiles.CDIIdentity(name); err == nil {
			t.Fatalf("CDIIdentity accepted unsafe name %q", name)
		}
	}
}
