package admission

import (
	"fmt"
	"sort"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

// DeviceBinding is one exact DRA device or partition published for a canonical
// card. PoolID and DeviceID form the canonical lease DeviceID "<pool>/<device>".
type DeviceBinding struct {
	PoolID      string
	DeviceID    string
	CardID      string
	PartitionID string
	// Slices and MemoryMiB optionally declare the exact assignable capacity of
	// this device/partition. Zero leaves capacity to the card-level checks.
	Slices    int
	MemoryMiB int64
}

// DeviceSource supplies the authoritative exact-device inventory at a clock.
// Admission uses it to verify that a requested device exists on the resolved
// card and matches any requested partition before committing a lease.
type DeviceSource interface {
	Devices(nowMillis int64) ([]DeviceBinding, error)
}

// StaticDeviceSource is an immutable local device inventory used by tests and
// simple deployments.
type StaticDeviceSource []DeviceBinding

// Devices implements DeviceSource.
func (s StaticDeviceSource) Devices(int64) ([]DeviceBinding, error) {
	return append([]DeviceBinding(nil), s...), nil
}

// ValidateDeviceBindings rejects malformed or ambiguous device inventory.
func ValidateDeviceBindings(bindings []DeviceBinding) error {
	seen := make(map[string]struct{}, len(bindings))
	for i, binding := range bindings {
		if binding.PoolID == "" || binding.DeviceID == "" || binding.CardID == "" {
			return fmt.Errorf("admission: device binding %d requires pool_id, device_id, and card_id", i)
		}
		identity, err := model.DeviceIdentity(binding.PoolID, binding.DeviceID)
		if err != nil {
			return fmt.Errorf("admission: device binding %d: %w", i, err)
		}
		if _, duplicate := seen[identity]; duplicate {
			return fmt.Errorf("admission: duplicate device binding %q", identity)
		}
		seen[identity] = struct{}{}
		if binding.PartitionID != "" && len(binding.PartitionID) > maxIdentifierBytes {
			return fmt.Errorf("admission: device binding %q partition_id is too long", identity)
		}
		if binding.Slices < 0 || binding.MemoryMiB < 0 {
			return fmt.Errorf("admission: device binding %q has negative capacity", identity)
		}
	}
	return nil
}

// SortedDeviceBindings returns a deterministic copy of bindings.
func SortedDeviceBindings(bindings []DeviceBinding) []DeviceBinding {
	out := append([]DeviceBinding(nil), bindings...)
	sort.Slice(out, func(i, j int) bool {
		if out[i].PoolID != out[j].PoolID {
			return out[i].PoolID < out[j].PoolID
		}
		if out[i].DeviceID != out[j].DeviceID {
			return out[i].DeviceID < out[j].DeviceID
		}
		return out[i].PartitionID < out[j].PartitionID
	})
	return out
}

// canonicalRequestDeviceID normalizes a request device_id to the canonical
// pool/device form. A bare device ID is qualified with the resolved node as its
// pool; malformed identities are rejected.
func canonicalRequestDeviceID(node, raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	pool, device, ok := model.ParseDeviceIdentity(raw)
	if !ok {
		return "", fmt.Errorf("device_id must be a printable pool/device identity")
	}
	if pool == "" {
		if node == "" {
			return "", fmt.Errorf("device_id %q has no pool and node is empty", raw)
		}
		pool = node
	}
	return model.DeviceIdentity(pool, device)
}

// validateDeviceBinding checks a request or pending lease against the
// configured exact-device inventory. A device request requires a DeviceSource
// and a canonical pool/device identity, must exist on the resolved card, must
// match the requested partition exactly, and respects optional device
// capacity. It returns 0 when valid, 400 for a malformed/unknown/mismatched
// request, 409 for insufficient device capacity, and 503 when the inventory
// cannot be read.
func (h *Handler) validateDeviceBinding(now int64, card model.Card, pod model.Pod, deviceID, partitionID string) (int, string) {
	if deviceID == "" {
		if partitionID != "" {
			return 400, "partition_id requires device_id"
		}
		return 0, ""
	}
	pool, device, ok := model.ParseDeviceIdentity(deviceID)
	if !ok || pool == "" {
		return 400, "device_id must be a canonical pool/device identity"
	}
	if h.devices == nil {
		return 400, "device inventory is not configured; exact device requests cannot be validated"
	}
	bindings, err := h.devices.Devices(now)
	if err != nil {
		return 503, "device inventory unavailable: " + err.Error()
	}
	for _, binding := range bindings {
		if binding.PoolID != pool || binding.DeviceID != device {
			continue
		}
		if binding.CardID != card.ID {
			return 400, fmt.Sprintf("device %q belongs to card %q, not requested card %q", deviceID, binding.CardID, card.ID)
		}
		if binding.PartitionID != partitionID {
			if binding.PartitionID == "" {
				return 400, fmt.Sprintf("device %q has no partition, but partition_id %q was requested", deviceID, partitionID)
			}
			return 400, fmt.Sprintf("device %q requires partition_id %q", deviceID, binding.PartitionID)
		}
		if binding.Slices > 0 && pod.Slices > binding.Slices {
			return 409, fmt.Sprintf("pod needs %d slices, device %q has %d", pod.Slices, deviceID, binding.Slices)
		}
		if binding.MemoryMiB > 0 && pod.MemoryMiB > binding.MemoryMiB {
			return 409, fmt.Sprintf("pod needs %d MiB, device %q has %d MiB", pod.MemoryMiB, deviceID, binding.MemoryMiB)
		}
		return 0, ""
	}
	return 400, fmt.Sprintf("device %q is not published for the requested node", deviceID)
}
