package admission

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/strictjson"
)

const maxNodeZonesBytes = 1 << 20

// nodeZoneFile is the strict JSON shape of a node-to-zone catalog:
//
//	{"zones":{"node-a":"zone-a","node-b":"zone-b"}}
//
// Admission uses the catalog only for opt-in selection zone filtering. Cards
// still carry their own node and capacity; the catalog does not invent
// topologies or override telemetry.
type nodeZoneFile struct {
	Zones map[string]string `json:"zones"`
}

// LoadNodeZonesFile strictly decodes and validates a node-to-zone catalog.
func LoadNodeZonesFile(path string) (map[string]string, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("node zones: %w", err)
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, maxNodeZonesBytes+1))
	if err != nil {
		return nil, fmt.Errorf("node zones: read %s: %w", path, err)
	}
	if len(data) > maxNodeZonesBytes {
		return nil, fmt.Errorf("node zones: %s exceeds %d bytes", path, maxNodeZonesBytes)
	}
	var decoded nodeZoneFile
	if err := strictjson.Decode(data, &decoded); err != nil {
		return nil, fmt.Errorf("node zones: %w", err)
	}
	if err := ValidateNodeZones(decoded.Zones); err != nil {
		return nil, fmt.Errorf("node zones: %w", err)
	}
	return decoded.Zones, nil
}

func copyNodeZones(zones map[string]string) map[string]string {
	if len(zones) == 0 {
		return nil
	}
	copied := make(map[string]string, len(zones))
	for node, zone := range zones {
		copied[node] = zone
	}
	return copied
}

// ValidateNodeZones rejects empty, oversized, or malformed node and zone
// names. An empty map is valid and keeps zone filtering disabled.
func ValidateNodeZones(zones map[string]string) error {
	for node, zone := range zones {
		if strings.TrimSpace(node) == "" || node != strings.TrimSpace(node) {
			return fmt.Errorf("node name %q must be non-empty without surrounding whitespace", node)
		}
		if len(node) > maxIdentifierBytes {
			return fmt.Errorf("node name %q exceeds %d bytes", node, maxIdentifierBytes)
		}
		if strings.TrimSpace(zone) == "" || zone != strings.TrimSpace(zone) {
			return fmt.Errorf("zone for node %q must be non-empty without surrounding whitespace", node)
		}
		if len(zone) > maxIdentifierBytes {
			return fmt.Errorf("zone %q for node %q exceeds %d bytes", zone, node, maxIdentifierBytes)
		}
		for _, field := range []struct{ name, value string }{{"node", node}, {"zone", zone}} {
			for _, r := range field.value {
				if r < 0x21 || r > 0x7e {
					return fmt.Errorf("%s %q must contain printable non-space ASCII characters", field.name, field.value)
				}
			}
		}
	}
	return nil
}
