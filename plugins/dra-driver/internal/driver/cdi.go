// CDI spec files connect the driver's devices to the container runtime. One
// spec file per claim lists that claim's devices; a device's qualified name
// is "<driverName>/gpu=<device>". Each device gets one environment variable
// and one read-only bind mount, which is enough for a conformance driver and
// keeps the fixture free of real device nodes.
package driver

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// CDIWriter writes and removes per-claim CDI spec files atomically.
type CDIWriter struct {
	// Dir is the CDI spec directory the runtime scans, typically /var/run/cdi.
	Dir string
	// DriverName is the CDI vendor part of the qualified name.
	DriverName string
	// DeviceNodePrefix is the path prefix of the character devices that stand
	// in for the synthetic GPUs. The node must pre-create them (mknod); the
	// device for "<device>" is "<prefix><device>", and CDI injects it under
	// the same path in the container because CDI device nodes cannot be
	// renamed.
	DeviceNodePrefix string
}

// PreparedDevice is one device that was prepared for a claim.
type PreparedDevice struct {
	PoolName    string
	DeviceName  string
	RequestName string
	Generation  int64
}

// QualifiedName is the CDI qualified device name of a device.
func (w *CDIWriter) QualifiedName(device string) string {
	return w.DriverName + "/gpu=" + device
}

// specPath maps a claim UID to one deterministic spec file name. The UID is
// hashed so unusual characters in a UID cannot form a path.
func (w *CDIWriter) specPath(claimUID string) string {
	sum := sha256.Sum256([]byte(claimUID))
	return filepath.Join(w.Dir, fmt.Sprintf("gpu-reconcile-%x.yaml", sum[:8]))
}

// Write atomically replaces the claim's CDI spec file with one device entry
// per prepared device. Each device is one injected node under /dev plus the
// two environment variables; device nodes are the runtime path every real
// GPU driver uses, so the conformance exercises the same injection mechanism.
func (w *CDIWriter) Write(claimUID string, devices []PreparedDevice) error {
	if len(devices) == 0 {
		return fmt.Errorf("cdi: claim %q has no prepared devices", claimUID)
	}
	if claimUID == "" {
		return fmt.Errorf("cdi: claim UID is required")
	}
	entries := make([]cdiDevice, 0, len(devices))
	seen := make(map[string]struct{}, len(devices))
	for _, device := range devices {
		if device.DeviceName == "" {
			return fmt.Errorf("cdi: claim %q has an empty device name", claimUID)
		}
		if _, duplicate := seen[device.DeviceName]; duplicate {
			return fmt.Errorf("cdi: claim %q repeats device %q", claimUID, device.DeviceName)
		}
		seen[device.DeviceName] = struct{}{}
		entries = append(entries, cdiDevice{
			Name: device.DeviceName,
			ContainerEdits: cdiEdits{
				Env: []string{
					"GPU_RECONCILE_FAKE_DEVICE=" + device.DeviceName,
					"GPU_RECONCILE_CLAIM=" + claimUID,
				},
				DeviceNodes: []cdiDeviceNode{{
					Path: w.DeviceNodePrefix + device.DeviceName,
				}},
			},
		})
	}
	spec := cdiSpec{
		CDIVersion: "0.6.0",
		Kind:       w.DriverName + "/gpu",
		Devices:    entries,
	}
	data, err := yaml.Marshal(spec)
	if err != nil {
		return fmt.Errorf("cdi: marshal spec for claim %q: %w", claimUID, err)
	}
	if err := os.MkdirAll(w.Dir, 0o755); err != nil {
		return fmt.Errorf("cdi: create %s: %w", w.Dir, err)
	}
	path := w.specPath(claimUID)
	file, err := os.CreateTemp(w.Dir, "gpu-reconcile-*.yaml.tmp")
	if err != nil {
		return fmt.Errorf("cdi: create temp file: %w", err)
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		_ = os.Remove(file.Name())
		return fmt.Errorf("cdi: write spec: %w", err)
	}
	if err := os.Chmod(file.Name(), 0o644); err != nil {
		_ = file.Close()
		_ = os.Remove(file.Name())
		return fmt.Errorf("cdi: chmod spec: %w", err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		_ = os.Remove(file.Name())
		return fmt.Errorf("cdi: sync spec: %w", err)
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(file.Name())
		return fmt.Errorf("cdi: close spec: %w", err)
	}
	if err := os.Rename(file.Name(), path); err != nil {
		_ = os.Remove(file.Name())
		return fmt.Errorf("cdi: rename spec: %w", err)
	}
	if err := syncDir(w.Dir); err != nil {
		return fmt.Errorf("cdi: sync dir: %w", err)
	}
	return nil
}

// Remove deletes the claim's spec file. A missing file is not an error.
func (w *CDIWriter) Remove(claimUID string) error {
	err := os.Remove(w.specPath(claimUID))
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("cdi: remove spec for claim %q: %w", claimUID, err)
	}
	if err == nil {
		if err := syncDir(w.Dir); err != nil {
			return fmt.Errorf("cdi: sync dir: %w", err)
		}
	}
	return nil
}

// The CDI spec schema subset this driver emits. Field names follow the CDI
// spec v0.6.0; yaml.v3 keeps the emitted file stable.
type cdiSpec struct {
	CDIVersion string      `yaml:"cdiVersion"`
	Kind       string      `yaml:"kind"`
	Devices    []cdiDevice `yaml:"devices"`
}

type cdiDevice struct {
	Name           string   `yaml:"name"`
	ContainerEdits cdiEdits `yaml:"containerEdits"`
}

type cdiEdits struct {
	Env         []string        `yaml:"env,omitempty"`
	DeviceNodes []cdiDeviceNode `yaml:"deviceNodes,omitempty"`
}

// A CDI device node is injected under the same path it has on the node; the
// spec has no containerPath field, and strict parsers reject it.
type cdiDeviceNode struct {
	Path string `yaml:"path"`
}
