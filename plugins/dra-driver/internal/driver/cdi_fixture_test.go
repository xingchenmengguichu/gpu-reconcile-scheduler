package driver

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/dra"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	resourceapi "k8s.io/api/resource/v1"
	drapb "k8s.io/kubelet/pkg/apis/dra/v1"
)

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "cdi", name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestCDIFixturesParseAndMatchWriterOutput(t *testing.T) {
	cases := []struct {
		name       string
		fixture    string
		claimUID   string
		deviceName string
		deviceNode string
	}{
		{
			name: "whole GPU", fixture: "whole-gpu.yaml",
			claimUID: "claim-whole-uid", deviceName: "gpu-0",
			deviceNode: "/dev/gpu-reconcile-fake-gpu-0",
		},
		{
			name: "MIG partition", fixture: "mig-partition.yaml",
			claimUID: "claim-mig-uid", deviceName: "gpu-0-mig-0-0",
			deviceNode: "/dev/gpu-reconcile-fake-gpu-0-mig-0-0",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fixtureBytes := readFixture(t, tc.fixture)
			spec, err := ParseCDISpec(fixtureBytes)
			if err != nil {
				t.Fatalf("ParseCDISpec: %v", err)
			}
			if spec.CDIVersion != supportedCDIVersion || spec.Kind != testDriver+"/gpu" {
				t.Fatalf("spec header = %+v", spec)
			}
			if len(spec.Devices) != 1 || spec.Devices[0].Name != tc.deviceName {
				t.Fatalf("spec devices = %+v", spec.Devices)
			}
			device := spec.Devices[0]
			wantEnv := []string{
				envFakeDevice + "=" + tc.deviceName,
				envClaim + "=" + tc.claimUID,
			}
			if !reflect.DeepEqual(device.ContainerEdits.Env, wantEnv) {
				t.Fatalf("env = %v, want %v", device.ContainerEdits.Env, wantEnv)
			}
			if !reflect.DeepEqual(device.ContainerEdits.DeviceNodes, []CDIDeviceNode{{Path: tc.deviceNode}}) {
				t.Fatalf("device nodes = %+v", device.ContainerEdits.DeviceNodes)
			}

			dir := t.TempDir()
			writer := &CDIWriter{Dir: dir, DriverName: testDriver, DeviceNodePrefix: "/dev/gpu-reconcile-fake-"}
			if err := writer.Write(tc.claimUID, []PreparedDevice{{
				PoolName: testNode, DeviceName: tc.deviceName, RequestName: "gpu", Generation: 1,
			}}); err != nil {
				t.Fatalf("Write: %v", err)
			}
			written, err := os.ReadFile(writer.specPath(tc.claimUID))
			if err != nil {
				t.Fatal(err)
			}
			if string(written) != string(fixtureBytes) {
				t.Fatalf("writer output differs from fixture:\nwriter:\n%s\nfixture:\n%s", written, fixtureBytes)
			}
			readSpec, err := writer.Read(tc.claimUID)
			if err != nil {
				t.Fatalf("Read: %v", err)
			}
			if !reflect.DeepEqual(readSpec, spec) {
				t.Fatalf("Read spec = %+v, want %+v", readSpec, spec)
			}
			if err := writer.Validate(tc.claimUID); err != nil {
				t.Fatalf("Validate: %v", err)
			}
			if err := writer.Remove(tc.claimUID); err != nil {
				t.Fatalf("Remove: %v", err)
			}
			if _, err := writer.Read(tc.claimUID); err == nil {
				t.Fatal("Read succeeded after Remove")
			}
			if err := writer.Validate(tc.claimUID); err == nil {
				t.Fatal("Validate succeeded after Remove")
			}
			if err := writer.Remove(tc.claimUID); err != nil {
				t.Fatalf("second Remove: %v", err)
			}
		})
	}
}

func TestCDIMultiDeviceWriteReadValidateAndRemove(t *testing.T) {
	dir := t.TempDir()
	writer := &CDIWriter{Dir: dir, DriverName: testDriver, DeviceNodePrefix: "/dev/gpu-reconcile-fake-"}
	devices := []PreparedDevice{
		{PoolName: testNode, DeviceName: "gpu-0", RequestName: "gpu", Generation: 1},
		{PoolName: testNode, DeviceName: "gpu-0-mig-0-0", RequestName: "mig", Generation: 1},
	}
	if err := writer.Write("claim-multi-uid", devices); err != nil {
		t.Fatal(err)
	}
	spec, err := writer.Read("claim-multi-uid")
	if err != nil {
		t.Fatal(err)
	}
	if len(spec.Devices) != 2 || spec.Devices[0].Name != "gpu-0" || spec.Devices[1].Name != "gpu-0-mig-0-0" {
		t.Fatalf("multi-device spec = %+v", spec)
	}
	if err := writer.Validate("claim-multi-uid"); err != nil {
		t.Fatal(err)
	}
	if err := writer.Remove("claim-multi-uid"); err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("directory entries after Remove = %v, err=%v", entries, err)
	}
}

func TestCDIInvalidFixturesRejected(t *testing.T) {
	cases := map[string]string{
		"malformed.yaml":           "parse spec",
		"unknown-field.yaml":       "mounts",
		"duplicate-device.yaml":    "duplicate device name",
		"invalid-device-node.yaml": "device node path",
		"duplicate-key.yaml":       "already defined",
	}
	for name, want := range cases {
		t.Run(name, func(t *testing.T) {
			data := readFixture(t, filepath.Join("invalid", name))
			_, err := ParseCDISpec(data)
			if err == nil {
				t.Fatal("ParseCDISpec accepted invalid fixture")
			}
			if want != "" && !strings.Contains(err.Error(), want) {
				t.Fatalf("error = %q, want substring %q", err.Error(), want)
			}
		})
	}
}

func TestValidateCDISpecRejectsInvalidFields(t *testing.T) {
	validDevice := func() CDIDevice {
		return CDIDevice{
			Name: "gpu-0",
			ContainerEdits: CDIContainerEdits{
				Env:         []string{envFakeDevice + "=gpu-0", envClaim + "=claim-1"},
				DeviceNodes: []CDIDeviceNode{{Path: "/dev/gpu-reconcile-fake-gpu-0"}},
			},
		}
	}
	validSpec := func() CDISpec {
		return CDISpec{CDIVersion: supportedCDIVersion, Kind: testDriver + "/gpu", Devices: []CDIDevice{validDevice()}}
	}
	if err := ValidateCDISpec(validSpec()); err != nil {
		t.Fatalf("valid spec rejected: %v", err)
	}
	cases := map[string]func(*CDISpec){
		"bad version":        func(s *CDISpec) { s.CDIVersion = "0.5.0" },
		"missing kind":       func(s *CDISpec) { s.Kind = "" },
		"kind extra slash":   func(s *CDISpec) { s.Kind = "dra.example/gpu/extra" },
		"kind bad vendor":    func(s *CDISpec) { s.Kind = "DRA.example/gpu" },
		"kind bad class":     func(s *CDISpec) { s.Kind = "dra.example/GPU" },
		"no devices":         func(s *CDISpec) { s.Devices = nil },
		"empty device name":  func(s *CDISpec) { s.Devices[0].Name = "" },
		"device slash":       func(s *CDISpec) { s.Devices[0].Name = "gpu/0" },
		"device equals":      func(s *CDISpec) { s.Devices[0].Name = "gpu=0" },
		"device space":       func(s *CDISpec) { s.Devices[0].Name = "gpu 0" },
		"duplicate device":   func(s *CDISpec) { s.Devices = append(s.Devices, s.Devices[0]) },
		"no device nodes":    func(s *CDISpec) { s.Devices[0].ContainerEdits.DeviceNodes = nil },
		"relative node path": func(s *CDISpec) { s.Devices[0].ContainerEdits.DeviceNodes[0].Path = "gpu-0" },
		"empty node path":    func(s *CDISpec) { s.Devices[0].ContainerEdits.DeviceNodes[0].Path = "" },
		"non-dev node path":  func(s *CDISpec) { s.Devices[0].ContainerEdits.DeviceNodes[0].Path = "/etc/passwd" },
		"traversal node path": func(s *CDISpec) {
			s.Devices[0].ContainerEdits.DeviceNodes[0].Path = "/dev/../etc/passwd"
		},
		"unclean node path": func(s *CDISpec) { s.Devices[0].ContainerEdits.DeviceNodes[0].Path = "/dev//gpu-0" },
		"space node path":   func(s *CDISpec) { s.Devices[0].ContainerEdits.DeviceNodes[0].Path = "/dev/gpu 0" },
		"duplicate node": func(s *CDISpec) {
			node := s.Devices[0].ContainerEdits.DeviceNodes[0]
			s.Devices[0].ContainerEdits.DeviceNodes = append(s.Devices[0].ContainerEdits.DeviceNodes, node)
		},
		"env without equals": func(s *CDISpec) { s.Devices[0].ContainerEdits.Env = []string{"BROKEN"} },
		"env empty key":      func(s *CDISpec) { s.Devices[0].ContainerEdits.Env = []string{"=value"} },
		"env bad key":        func(s *CDISpec) { s.Devices[0].ContainerEdits.Env = []string{"1BAD=value"} },
		"env duplicate key": func(s *CDISpec) {
			s.Devices[0].ContainerEdits.Env = []string{"KEY=a", "KEY=b"}
		},
		"env newline": func(s *CDISpec) {
			s.Devices[0].ContainerEdits.Env = []string{"KEY=a\nb"}
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			spec := validSpec()
			mutate(&spec)
			if err := ValidateCDISpec(spec); err == nil {
				t.Fatal("ValidateCDISpec accepted invalid spec")
			}
		})
	}
}

func TestCDIWriterRejectsInvalidInputsWithoutFiles(t *testing.T) {
	prefixCases := map[string]string{
		"empty prefix":     "",
		"relative prefix":  "dev/gpu-reconcile-fake-",
		"traversal prefix": "/dev/../etc/",
		"non-dev prefix":   "/etc/gpu-reconcile-fake-",
		"space prefix":     "/dev/gpu reconcile-",
	}
	for name, prefix := range prefixCases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writer := &CDIWriter{Dir: dir, DriverName: testDriver, DeviceNodePrefix: prefix}
			if err := writer.Write("claim-1", []PreparedDevice{{DeviceName: "gpu-0"}}); err == nil {
				t.Fatal("Write accepted invalid device node prefix")
			}
			if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
				t.Fatalf("invalid write left files: %v, err=%v", entries, err)
			}
		})
	}
	deviceCases := []string{"gpu/0", "gpu=0", "gpu 0", "..", "."}
	for _, name := range deviceCases {
		t.Run("device "+name, func(t *testing.T) {
			dir := t.TempDir()
			writer := &CDIWriter{Dir: dir, DriverName: testDriver, DeviceNodePrefix: "/dev/gpu-reconcile-fake-"}
			if err := writer.Write("claim-1", []PreparedDevice{{DeviceName: name}}); err == nil {
				t.Fatalf("Write accepted invalid device name %q", name)
			}
			if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
				t.Fatalf("invalid write left files: %v, err=%v", entries, err)
			}
		})
	}
	t.Run("duplicate device", func(t *testing.T) {
		dir := t.TempDir()
		writer := &CDIWriter{Dir: dir, DriverName: testDriver, DeviceNodePrefix: "/dev/gpu-reconcile-fake-"}
		if err := writer.Write("claim-1", []PreparedDevice{{DeviceName: "gpu-0"}, {DeviceName: "gpu-0"}}); err == nil {
			t.Fatal("Write accepted duplicate device")
		}
		if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
			t.Fatalf("invalid write left files: %v, err=%v", entries, err)
		}
	})
	t.Run("control character claim UID", func(t *testing.T) {
		dir := t.TempDir()
		writer := &CDIWriter{Dir: dir, DriverName: testDriver, DeviceNodePrefix: "/dev/gpu-reconcile-fake-"}
		if err := writer.Write("claim\n1", []PreparedDevice{{DeviceName: "gpu-0"}}); err == nil {
			t.Fatal("Write accepted control character in claim UID")
		}
		if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
			t.Fatalf("invalid write left files: %v, err=%v", entries, err)
		}
	})
}

func TestCDIRecoveryAndGenerationChangeWithFixtures(t *testing.T) {
	wholeFixture := readFixture(t, "whole-gpu.yaml")
	writer := &CDIWriter{Dir: t.TempDir(), DriverName: testDriver, DeviceNodePrefix: "/dev/gpu-reconcile-fake-"}
	state := &StateStore{Path: filepath.Join(t.TempDir(), "state.json")}
	if err := state.Add(StateEntry{
		ClaimUID: "claim-whole-uid", PodUID: "pod-whole", Pool: testNode, Device: "gpu-0", Generation: 1,
	}); err != nil {
		t.Fatal(err)
	}
	// Recovery at the recorded generation rewrites the exact fixture spec.
	server, err := NewServer(testDriver, testNode, testAllocatorAt(t, 1), writer, state, nil, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	if err := server.Recover(); err != nil {
		t.Fatalf("Recover: %v", err)
	}
	written, err := os.ReadFile(writer.specPath("claim-whole-uid"))
	if err != nil {
		t.Fatal(err)
	}
	if string(written) != string(wholeFixture) {
		t.Fatalf("recovered spec differs from fixture:\nrecovered:\n%s\nfixture:\n%s", written, wholeFixture)
	}
	if err := writer.Validate("claim-whole-uid"); err != nil {
		t.Fatalf("Validate recovered spec: %v", err)
	}

	// A pool generation change invalidates the recorded state: recovery moves
	// the old-generation claim into quarantine, removes its CDI spec, and
	// blocks reuse of the device until unprepare clears the quarantine.
	changed, err := NewServer(testDriver, testNode, testAllocatorAt(t, 2), writer, state, func(context.Context, string, string) (*resourceapi.ResourceClaim, error) {
		return allocatedClaim("claim-whole-uid", driverResult("gpu-0")), nil
	}, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	if err := changed.Recover(); err != nil {
		t.Fatalf("Recover across generation change: %v", err)
	}
	if entries, err := state.Load(); err != nil || len(entries) != 0 {
		t.Fatalf("active state after generation change = %+v, err=%v", entries, err)
	}
	quarantined, err := state.LoadQuarantined()
	if err != nil || len(quarantined) != 1 || quarantined[0].ClaimUID != "claim-whole-uid" || quarantined[0].Generation != 1 {
		t.Fatalf("quarantined state after generation change = %+v, err=%v", quarantined, err)
	}
	if _, err := os.Stat(writer.specPath("claim-whole-uid")); !os.IsNotExist(err) {
		t.Fatalf("generation change left CDI spec behind: %v", err)
	}
	prepareResp, err := changed.NodePrepareResources(context.Background(), &drapb.NodePrepareResourcesRequest{
		Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-1", Uid: "claim-whole-uid"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := prepareResp.Claims["claim-whole-uid"]; got == nil || !strings.Contains(got.Error, "quarantined") {
		t.Fatalf("prepare after generation change = %+v, want quarantine refusal", got)
	}
	unprepareResp, err := changed.NodeUnprepareResources(context.Background(), &drapb.NodeUnprepareResourcesRequest{
		Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-1", Uid: "claim-whole-uid"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := unprepareResp.Claims["claim-whole-uid"]; got == nil || got.Error != "" {
		t.Fatalf("unprepare after quarantine = %+v", got)
	}
	if remaining, err := state.LoadQuarantined(); err != nil || len(remaining) != 0 {
		t.Fatalf("quarantine after unprepare = %+v, err=%v", remaining, err)
	}

	// MIG partition fixture recovery uses a partitioned allocator device.
	migWriter := &CDIWriter{Dir: t.TempDir(), DriverName: testDriver, DeviceNodePrefix: "/dev/gpu-reconcile-fake-"}
	migState := &StateStore{Path: filepath.Join(t.TempDir(), "state.json")}
	if err := migState.Add(StateEntry{
		ClaimUID: "claim-mig-uid", PodUID: "pod-mig", Pool: testNode, Device: "gpu-0-mig-0-0", Generation: 1,
	}); err != nil {
		t.Fatal(err)
	}
	migAllocator, err := dra.New([]dra.Pool{{
		ID: testNode, Node: testNode, Generation: 1,
		Devices: []dra.Device{{
			ID: "gpu-0-mig-0-0", PartitionID: "mig-0-0", Healthy: true,
			Card: model.Card{
				ID: "node-a/card-0", Node: testNode, UUID: "GPU-a100-0",
				PCIAddress: "0000:01:00.0", Form: model.FormWhole,
				MemoryMiB: 5120, SliceCount: 1,
			},
		}},
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	migServer, err := NewServer(testDriver, testNode, migAllocator, migWriter, migState, nil, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	if err := migServer.Recover(); err != nil {
		t.Fatalf("MIG Recover: %v", err)
	}
	migWritten, err := os.ReadFile(migWriter.specPath("claim-mig-uid"))
	if err != nil {
		t.Fatal(err)
	}
	migFixture := readFixture(t, "mig-partition.yaml")
	if string(migWritten) != string(migFixture) {
		t.Fatalf("recovered MIG spec differs from fixture:\nrecovered:\n%s\nfixture:\n%s", migWritten, migFixture)
	}
	if err := migWriter.Validate("claim-mig-uid"); err != nil {
		t.Fatalf("Validate recovered MIG spec: %v", err)
	}
}

func TestCDIReadAndValidateRejectCorruptSpecFiles(t *testing.T) {
	writer := &CDIWriter{Dir: t.TempDir(), DriverName: testDriver, DeviceNodePrefix: "/dev/gpu-reconcile-fake-"}
	if err := os.MkdirAll(writer.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{
		"claim-malformed": readFixture(t, filepath.Join("invalid", "malformed.yaml")),
		"claim-unknown":   readFixture(t, filepath.Join("invalid", "unknown-field.yaml")),
	} {
		if err := os.WriteFile(writer.specPath(name), data, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := writer.Read(name); err == nil {
			t.Fatalf("Read accepted corrupt spec for %s", name)
		}
		if err := writer.Validate(name); err == nil {
			t.Fatalf("Validate accepted corrupt spec for %s", name)
		}
	}
	// A structurally valid spec from another writer must not validate as this
	// writer's claim/device/prefix binding.
	other := &CDIWriter{Dir: t.TempDir(), DriverName: "other.example", DeviceNodePrefix: "/dev/other-fake-"}
	if err := other.Write("claim-other", []PreparedDevice{{DeviceName: "gpu-0"}}); err != nil {
		t.Fatal(err)
	}
	otherData, err := os.ReadFile(other.specPath("claim-other"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(writer.specPath("claim-other"), otherData, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writer.Validate("claim-other"); err == nil {
		t.Fatal("Validate accepted a spec with a different kind/prefix")
	}
}
