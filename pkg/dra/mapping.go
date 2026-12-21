package dra

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

const (
	maxNameBytes      = 253
	maxCardIDBytes    = 512
	maxMemoryMiBValue = math.MaxInt64 / (1024 * 1024)
)

// CardMapping maps one published DRA (pool, device) pair to a canonical card
// identity and capacity. The JSON shape is strict: unknown fields and trailing
// data are rejected. Node must match Pool because this fixture names each pool
// after its node; mapping a pool to another node is rejected as cross-node.
type CardMapping struct {
	Pool        string     `json:"pool"`
	Device      string     `json:"device"`
	PartitionID string     `json:"partition_id,omitempty"`
	Node        string     `json:"node"`
	CardID      string     `json:"card_id"`
	UUID        string     `json:"uuid,omitempty"`
	PCIAddress  string     `json:"pci_address,omitempty"`
	Form        model.Form `json:"form,omitempty"`
	MemoryMiB   int64      `json:"memory_mib"`
	SliceCount  int        `json:"slice_count"`
	// CardMemoryMiB and CardSliceCount optionally declare the physical card
	// total when these devices are partitions. When set, the sum of partition
	// capacities on a card cannot exceed the physical total. They are ignored
	// for partitionless whole-card mappings.
	CardMemoryMiB  int64 `json:"card_memory_mib,omitempty"`
	CardSliceCount int   `json:"card_slice_count,omitempty"`
}

// CardMappingConfig is the strict JSON shape of a device mapping file:
//
//	{"devices":[{"pool":"node-a","device":"gpu-0","node":"node-a",
//	  "card_id":"node-a/card-0","uuid":"GPU-...","pci_address":"0000:01:00.0",
//	  "form":"whole","memory_mib":8192,"slice_count":1}]}
type CardMappingConfig struct {
	Devices []CardMapping `json:"devices"`
}

// CardMappingSet is a validated immutable set of device-to-card mappings.
type CardMappingSet struct {
	mappings []CardMapping
}

// ParseCardMappings strictly decodes and validates a mapping document.
func ParseCardMappings(data []byte) (*CardMappingSet, error) {
	var config CardMappingConfig
	if err := decodeStrictJSON(data, &config, "device mapping"); err != nil {
		return nil, err
	}
	return NewCardMappingSet(config.Devices)
}

// LoadCardMappings reads, strictly decodes, and validates a mapping file.
func LoadCardMappings(path string) (*CardMappingSet, error) {
	data, err := readConfigFile(path, "device mapping")
	if err != nil {
		return nil, err
	}
	return ParseCardMappings(data)
}

// NewCardMappingSet validates mappings and returns an immutable set.
func NewCardMappingSet(mappings []CardMapping) (*CardMappingSet, error) {
	if err := ValidateCardMappings(mappings); err != nil {
		return nil, err
	}
	return &CardMappingSet{mappings: append([]CardMapping(nil), mappings...)}, nil
}

// Mappings returns a copy of the validated mappings.
func (s *CardMappingSet) Mappings() []CardMapping {
	if s == nil {
		return nil
	}
	return append([]CardMapping(nil), s.mappings...)
}

func validateDRAIdentifier(kind, value string, allowSlash bool, maxBytes int) error {
	if value == "" {
		return fmt.Errorf("dra: %s is empty", kind)
	}
	if len(value) > maxBytes {
		return fmt.Errorf("dra: %s %q exceeds %d bytes", kind, value, maxBytes)
	}
	if value != strings.TrimSpace(value) {
		return fmt.Errorf("dra: %s %q has leading or trailing whitespace", kind, value)
	}
	for i := 0; i < len(value); i++ {
		ch := value[i]
		if ch <= 0x20 || ch >= 0x7f {
			return fmt.Errorf("dra: %s %q must contain only printable non-space ASCII characters", kind, value)
		}
		if ch == '/' && !allowSlash {
			return fmt.Errorf("dra: %s %q must not contain '/'", kind, value)
		}
	}
	return nil
}

func validateCardForm(form model.Form) error {
	switch form {
	case "", model.FormTimeSlice, model.FormVGPU, model.FormWhole:
		return nil
	default:
		return fmt.Errorf("dra: unknown card form %q", form)
	}
}

func validateMappingCapacity(memoryMiB int64, sliceCount int) error {
	if memoryMiB <= 0 || sliceCount <= 0 {
		return fmt.Errorf("dra: mapping capacity must have positive memory_mib and slice_count")
	}
	if memoryMiB > maxMemoryMiBValue {
		return fmt.Errorf("dra: mapping memory_mib %d exceeds the supported quantity range", memoryMiB)
	}
	return nil
}

// ValidateCardMappings validates every mapping entry and rejects duplicate
// device mappings, duplicate or conflicting canonical card identities, and
// cross-node mappings. Identity conflicts reuse model.ValidateCardIdentities:
// duplicate card IDs and UUIDs are global, while PCI uniqueness is per node.
func ValidateCardMappings(mappings []CardMapping) error {
	if len(mappings) == 0 {
		return fmt.Errorf("dra: device mapping has no devices")
	}
	seenDevices := make(map[string]struct{}, len(mappings))
	devices := make([]Device, 0, len(mappings))
	for _, mapping := range mappings {
		if err := validateDRAIdentifier("mapping pool", mapping.Pool, false, maxNameBytes); err != nil {
			return err
		}
		if err := validateDRAIdentifier("mapping device", mapping.Device, false, maxNameBytes); err != nil {
			return err
		}
		if mapping.PartitionID != "" {
			if err := validateDRAIdentifier("mapping partition_id", mapping.PartitionID, true, maxNameBytes); err != nil {
				return err
			}
		}
		if err := validateDRAIdentifier("mapping node", mapping.Node, false, maxNameBytes); err != nil {
			return err
		}
		if mapping.Node != mapping.Pool {
			return fmt.Errorf("dra: mapping for device %q maps pool %q to node %q; cross-node mapping is not allowed", mapping.Device, mapping.Pool, mapping.Node)
		}
		if err := validateDRAIdentifier("mapping card_id", mapping.CardID, true, maxCardIDBytes); err != nil {
			return err
		}
		if err := validateMappingCapacity(mapping.MemoryMiB, mapping.SliceCount); err != nil {
			return fmt.Errorf("dra: mapping for pool %q device %q: %w", mapping.Pool, mapping.Device, err)
		}
		if err := validateCardForm(mapping.Form); err != nil {
			return fmt.Errorf("dra: mapping for pool %q device %q: %w", mapping.Pool, mapping.Device, err)
		}
		key := mapping.Pool + "\x00" + mapping.Device
		if _, duplicate := seenDevices[key]; duplicate {
			return fmt.Errorf("dra: duplicate mapping for pool %q device %q", mapping.Pool, mapping.Device)
		}
		seenDevices[key] = struct{}{}
		devices = append(devices, Device{
			ID: mapping.Device, PartitionID: mapping.PartitionID,
			Card: model.Card{ID: mapping.CardID, Node: mapping.Node, UUID: mapping.UUID, PCIAddress: mapping.PCIAddress},
		})
	}
	if err := validateDeviceCardIdentities(devices); err != nil {
		return fmt.Errorf("dra: device mapping: %w", err)
	}
	byCardMem := make(map[string]int64)
	byCardSlices := make(map[string]int)
	declaredMem := make(map[string]int64)
	declaredSlices := make(map[string]int)
	for _, mapping := range mappings {
		if mapping.PartitionID == "" {
			continue
		}
		byCardMem[mapping.CardID] += mapping.MemoryMiB
		byCardSlices[mapping.CardID] += mapping.SliceCount
		if mapping.CardMemoryMiB > 0 {
			if mapping.CardMemoryMiB < mapping.MemoryMiB {
				return fmt.Errorf("dra: mapping for pool %q device %q: card_memory_mib %d is below partition memory_mib %d", mapping.Pool, mapping.Device, mapping.CardMemoryMiB, mapping.MemoryMiB)
			}
			if existing := declaredMem[mapping.CardID]; existing != 0 && existing != mapping.CardMemoryMiB {
				return fmt.Errorf("dra: card %q has conflicting card_memory_mib values %d and %d", mapping.CardID, existing, mapping.CardMemoryMiB)
			}
			declaredMem[mapping.CardID] = mapping.CardMemoryMiB
		}
		if mapping.CardSliceCount > 0 {
			if mapping.CardSliceCount < mapping.SliceCount {
				return fmt.Errorf("dra: mapping for pool %q device %q: card_slice_count %d is below partition slice_count %d", mapping.Pool, mapping.Device, mapping.CardSliceCount, mapping.SliceCount)
			}
			if existing := declaredSlices[mapping.CardID]; existing != 0 && existing != mapping.CardSliceCount {
				return fmt.Errorf("dra: card %q has conflicting card_slice_count values %d and %d", mapping.CardID, existing, mapping.CardSliceCount)
			}
			declaredSlices[mapping.CardID] = mapping.CardSliceCount
		}
	}
	for cardID, total := range declaredMem {
		if byCardMem[cardID] > total {
			return fmt.Errorf("dra: card %q partition memory %d exceeds card_memory_mib %d", cardID, byCardMem[cardID], total)
		}
	}
	for cardID, total := range declaredSlices {
		if byCardSlices[cardID] > total {
			return fmt.Errorf("dra: card %q partition slices %d exceeds card_slice_count %d", cardID, byCardSlices[cardID], total)
		}
	}
	return nil
}

// Devices builds allocator devices for one pool from the mapping. Every
// mapping for the pool must name the requested node. A mapping file may carry
// entries for other nodes; they are ignored for this pool. Missing entries
// for the requested pool fail closed so a driver never silently falls back to
// unmapped devices.
func (s *CardMappingSet) Devices(poolID, node string) ([]Device, error) {
	if s == nil {
		return nil, fmt.Errorf("dra: device mapping is nil")
	}
	if err := validateDRAIdentifier("pool", poolID, false, maxNameBytes); err != nil {
		return nil, err
	}
	if err := validateDRAIdentifier("node", node, false, maxNameBytes); err != nil {
		return nil, err
	}
	devices := make([]Device, 0)
	for _, mapping := range s.mappings {
		if mapping.Pool != poolID {
			continue
		}
		if mapping.Node != node {
			return nil, fmt.Errorf("dra: mapping for pool %q device %q is on node %q, not %q", mapping.Pool, mapping.Device, mapping.Node, node)
		}
		devices = append(devices, Device{
			ID:          mapping.Device,
			PartitionID: mapping.PartitionID,
			Healthy:     true,
			Card: model.Card{
				ID:         mapping.CardID,
				Node:       mapping.Node,
				UUID:       mapping.UUID,
				PCIAddress: mapping.PCIAddress,
				Form:       mapping.Form,
				MemoryMiB:  mapping.MemoryMiB,
				SliceCount: mapping.SliceCount,
			},
		})
	}
	if len(devices) == 0 {
		return nil, fmt.Errorf("dra: device mapping has no devices for pool %q on node %q", poolID, node)
	}
	sort.Slice(devices, func(i, j int) bool { return devices[i].ID < devices[j].ID })
	return devices, nil
}
