package driver

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"

	"gopkg.in/yaml.v3"
)

// This file adds a strict parser/validator for the small CDI spec schema
// subset this driver emits. It exists so synthetic whole-GPU and MIG fixtures
// can be read, validated, and checked against CDIWriter output without a real
// CDI runtime or NVIDIA driver. It is not a CDI runtime or NVIDIA validator.

const (
	// supportedCDIVersion is the CDI spec version this driver emits and accepts.
	supportedCDIVersion = "0.6.0"
	cdiClass            = "gpu"
	envFakeDevice       = "GPU_RECONCILE_FAKE_DEVICE"
	envClaim            = "GPU_RECONCILE_CLAIM"
	maxCDISpecBytes     = 1 << 20
	maxCDIDeviceName    = 253
	maxCDIDevicePath    = 4096
)

// CDISpec is the CDI spec schema subset this driver emits. Field names follow
// CDI spec v0.6.0; yaml.v3 keeps emitted files stable.
type CDISpec struct {
	CDIVersion string      `yaml:"cdiVersion"`
	Kind       string      `yaml:"kind"`
	Devices    []CDIDevice `yaml:"devices"`
}

// CDIDevice is one named device entry in a CDI spec.
type CDIDevice struct {
	Name           string            `yaml:"name"`
	ContainerEdits CDIContainerEdits `yaml:"containerEdits"`
}

// CDIContainerEdits is the container-edit subset this driver emits.
type CDIContainerEdits struct {
	Env         []string        `yaml:"env,omitempty"`
	DeviceNodes []CDIDeviceNode `yaml:"deviceNodes,omitempty"`
}

// CDIDeviceNode is injected under the same path it has on the node; the spec
// has no containerPath field, and strict parsers reject it.
type CDIDeviceNode struct {
	Path string `yaml:"path"`
}

// ParseCDISpec strictly decodes and validates one CDI spec document. Malformed
// YAML, duplicate keys, unknown fields, trailing documents, and invalid
// device/node/env values fail closed. Validation covers only the driver's
// synthetic schema subset; it is not real CDI runtime or NVIDIA validation.
func ParseCDISpec(data []byte) (CDISpec, error) {
	if len(data) > maxCDISpecBytes {
		return CDISpec{}, fmt.Errorf("cdi: spec exceeds %d bytes", maxCDISpecBytes)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return CDISpec{}, fmt.Errorf("cdi: spec is empty")
	}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	var spec CDISpec
	if err := decoder.Decode(&spec); err != nil {
		if errors.Is(err, io.EOF) {
			return CDISpec{}, fmt.Errorf("cdi: spec is empty")
		}
		return CDISpec{}, fmt.Errorf("cdi: parse spec: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return CDISpec{}, fmt.Errorf("cdi: spec must contain one YAML document")
		}
		return CDISpec{}, fmt.Errorf("cdi: trailing YAML content: %w", err)
	}
	if err := ValidateCDISpec(spec); err != nil {
		return CDISpec{}, err
	}
	return spec, nil
}

// ValidateCDISpec validates the driver's CDI spec schema subset: version, kind
// shape, unique device names, env entries, and absolute clean /dev device node
// paths. It does not validate against a real CDI runtime or NVIDIA driver.
func ValidateCDISpec(spec CDISpec) error {
	if spec.CDIVersion != supportedCDIVersion {
		return fmt.Errorf("cdi: unsupported cdiVersion %q (want %q)", spec.CDIVersion, supportedCDIVersion)
	}
	if _, _, err := splitCDIKind(spec.Kind); err != nil {
		return err
	}
	if len(spec.Devices) == 0 {
		return fmt.Errorf("cdi: spec has no devices")
	}
	seen := make(map[string]struct{}, len(spec.Devices))
	for index, device := range spec.Devices {
		if err := validateCDIDeviceName(device.Name); err != nil {
			return fmt.Errorf("cdi: device %d: %w", index, err)
		}
		if _, duplicate := seen[device.Name]; duplicate {
			return fmt.Errorf("cdi: duplicate device name %q", device.Name)
		}
		seen[device.Name] = struct{}{}
		if err := validateCDIContainerEdits(device.Name, device.ContainerEdits); err != nil {
			return err
		}
	}
	return nil
}

// Read reads and strictly parses the claim's CDI spec file.
func (w *CDIWriter) Read(claimUID string) (CDISpec, error) {
	if w == nil {
		return CDISpec{}, fmt.Errorf("cdi: writer is nil")
	}
	if claimUID == "" {
		return CDISpec{}, fmt.Errorf("cdi: claim UID is required")
	}
	data, err := os.ReadFile(w.specPath(claimUID))
	if err != nil {
		return CDISpec{}, fmt.Errorf("cdi: read spec for claim %q: %w", claimUID, err)
	}
	spec, err := ParseCDISpec(data)
	if err != nil {
		return CDISpec{}, fmt.Errorf("cdi: claim %q: %w", claimUID, err)
	}
	return spec, nil
}

// Validate reads the claim's CDI spec and checks that it matches this writer's
// driver kind, device node prefix, and device/claim environment bindings.
func (w *CDIWriter) Validate(claimUID string) error {
	spec, err := w.Read(claimUID)
	if err != nil {
		return err
	}
	wantKind := w.DriverName + "/" + cdiClass
	if spec.Kind != wantKind {
		return fmt.Errorf("cdi: claim %q kind %q does not match writer kind %q", claimUID, spec.Kind, wantKind)
	}
	for _, device := range spec.Devices {
		env := make(map[string]string, len(device.ContainerEdits.Env))
		for _, entry := range device.ContainerEdits.Env {
			key, value, err := splitEnvEntry(entry)
			if err != nil {
				return fmt.Errorf("cdi: claim %q device %q: %w", claimUID, device.Name, err)
			}
			env[key] = value
		}
		if env[envFakeDevice] != device.Name {
			return fmt.Errorf("cdi: claim %q device %q env %s=%q does not match device name", claimUID, device.Name, envFakeDevice, env[envFakeDevice])
		}
		if env[envClaim] != claimUID {
			return fmt.Errorf("cdi: claim %q device %q env %s=%q does not match claim", claimUID, device.Name, envClaim, env[envClaim])
		}
		for _, node := range device.ContainerEdits.DeviceNodes {
			if node.Path != w.DeviceNodePrefix+device.Name {
				return fmt.Errorf("cdi: claim %q device %q device node %q does not match prefix %q", claimUID, device.Name, node.Path, w.DeviceNodePrefix)
			}
		}
	}
	return nil
}

func splitCDIKind(kind string) (string, string, error) {
	if kind == "" {
		return "", "", fmt.Errorf("cdi: kind is required")
	}
	if len(kind) > maxCDIDeviceName {
		return "", "", fmt.Errorf("cdi: kind exceeds %d bytes", maxCDIDeviceName)
	}
	if strings.Count(kind, "/") != 1 {
		return "", "", fmt.Errorf("cdi: kind %q must be <vendor>/<class>", kind)
	}
	parts := strings.SplitN(kind, "/", 2)
	vendor, class := parts[0], parts[1]
	if err := validateCDIVendor(vendor); err != nil {
		return "", "", err
	}
	if err := validateCDIClass(class); err != nil {
		return "", "", err
	}
	return vendor, class, nil
}

func validateCDIVendor(vendor string) error {
	if vendor == "" {
		return fmt.Errorf("cdi: kind vendor is required")
	}
	if len(vendor) > maxCDIDeviceName {
		return fmt.Errorf("cdi: kind vendor exceeds %d bytes", maxCDIDeviceName)
	}
	for _, label := range strings.Split(vendor, ".") {
		if err := validateLowerLabel(label); err != nil {
			return fmt.Errorf("cdi: kind vendor %q: %v", vendor, err)
		}
	}
	return nil
}

func validateCDIClass(class string) error {
	if class == "" {
		return fmt.Errorf("cdi: kind class is required")
	}
	if err := validateLowerLabel(class); err != nil {
		return fmt.Errorf("cdi: kind class %q: %v", class, err)
	}
	return nil
}

func validateLowerLabel(label string) error {
	if label == "" || len(label) > 63 {
		return fmt.Errorf("label must be 1..63 bytes")
	}
	if !isLowerAlphaNumericCDI(label[0]) || !isLowerAlphaNumericCDI(label[len(label)-1]) {
		return fmt.Errorf("label must start and end with a lowercase letter or digit")
	}
	for i := 0; i < len(label); i++ {
		ch := label[i]
		if isLowerAlphaNumericCDI(ch) || ch == '-' {
			continue
		}
		return fmt.Errorf("label contains an invalid character")
	}
	return nil
}

func isLowerAlphaNumericCDI(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9')
}

func validateCDIDeviceName(name string) error {
	if name == "" {
		return fmt.Errorf("device name is required")
	}
	if len(name) > maxCDIDeviceName {
		return fmt.Errorf("device name exceeds %d bytes", maxCDIDeviceName)
	}
	if name == "." || name == ".." {
		return fmt.Errorf("device name %q is not allowed", name)
	}
	for i := 0; i < len(name); i++ {
		ch := name[i]
		if ch <= 0x20 || ch >= 0x7f {
			return fmt.Errorf("device name must contain only printable non-space ASCII characters")
		}
		if ch == '/' || ch == '=' {
			return fmt.Errorf("device name must not contain '/' or '='")
		}
	}
	return nil
}

func validateCDIContainerEdits(deviceName string, edits CDIContainerEdits) error {
	if len(edits.DeviceNodes) == 0 {
		return fmt.Errorf("cdi: device %q has no deviceNodes", deviceName)
	}
	seenEnv := make(map[string]struct{}, len(edits.Env))
	for index, entry := range edits.Env {
		key, _, err := splitEnvEntry(entry)
		if err != nil {
			return fmt.Errorf("cdi: device %q env %d: %w", deviceName, index, err)
		}
		if _, duplicate := seenEnv[key]; duplicate {
			return fmt.Errorf("cdi: device %q repeats env key %q", deviceName, key)
		}
		seenEnv[key] = struct{}{}
	}
	seenNodes := make(map[string]struct{}, len(edits.DeviceNodes))
	for index, node := range edits.DeviceNodes {
		if err := validateDeviceNodePath(node.Path); err != nil {
			return fmt.Errorf("cdi: device %q deviceNodes %d: %w", deviceName, index, err)
		}
		if _, duplicate := seenNodes[node.Path]; duplicate {
			return fmt.Errorf("cdi: device %q repeats device node %q", deviceName, node.Path)
		}
		seenNodes[node.Path] = struct{}{}
	}
	return nil
}

func splitEnvEntry(entry string) (string, string, error) {
	if entry == "" {
		return "", "", fmt.Errorf("env entry is empty")
	}
	if len(entry) > maxCDIDevicePath {
		return "", "", fmt.Errorf("env entry exceeds %d bytes", maxCDIDevicePath)
	}
	if entry != strings.TrimSpace(entry) {
		return "", "", fmt.Errorf("env entry has leading or trailing whitespace")
	}
	for i := 0; i < len(entry); i++ {
		ch := entry[i]
		if ch < 0x20 || ch > 0x7e {
			return "", "", fmt.Errorf("env entry must contain only printable ASCII characters")
		}
	}
	separator := strings.IndexByte(entry, '=')
	if separator <= 0 {
		return "", "", fmt.Errorf("env entry %q must be KEY=VALUE", entry)
	}
	key, value := entry[:separator], entry[separator+1:]
	if len(key) > 128 {
		return "", "", fmt.Errorf("env key exceeds 128 bytes")
	}
	for i := 0; i < len(key); i++ {
		ch := key[i]
		if i == 0 {
			if !((ch >= 'A' && ch <= 'Z') || (ch >= 'a' && ch <= 'z') || ch == '_') {
				return "", "", fmt.Errorf("env key %q has an invalid first character", key)
			}
			continue
		}
		if !((ch >= 'A' && ch <= 'Z') || (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '_') {
			return "", "", fmt.Errorf("env key %q contains an invalid character", key)
		}
	}
	return key, value, nil
}

func validateDeviceNodePath(value string) error {
	if value == "" {
		return fmt.Errorf("device node path is empty")
	}
	if len(value) > maxCDIDevicePath {
		return fmt.Errorf("device node path exceeds %d bytes", maxCDIDevicePath)
	}
	for i := 0; i < len(value); i++ {
		ch := value[i]
		if ch <= 0x20 || ch >= 0x7f {
			return fmt.Errorf("device node path must contain only printable non-space ASCII characters")
		}
	}
	if !strings.HasPrefix(value, "/dev/") || len(value) <= len("/dev/") {
		return fmt.Errorf("device node path %q must be under /dev/", value)
	}
	if path.Clean(value) != value {
		return fmt.Errorf("device node path %q must be absolute and clean", value)
	}
	return nil
}
