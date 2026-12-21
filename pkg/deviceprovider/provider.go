// Package deviceprovider defines the provider-neutral GPU/partition inventory
// contract, offline nvidia-smi parsers (CSV queries and -L listings with
// MIG-style partitions), and a provider-neutral attribute mapping helper used
// to prepare real-device integration. It does not talk to NVML, create MIG
// instances, or replace a DRA driver; synthetic providers remain the CI default.
package deviceprovider

import (
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"strconv"
	"strings"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

// Device is one assignable physical GPU or MIG-style partition discovered from
// a provider. It is deliberately independent of a specific DRA driver class.
type Device struct {
	PoolID        string
	Node          string
	DeviceID      string
	CardID        string
	PartitionID   string
	UUID          string
	PCIAddress    string
	Model         string
	Form          model.Form
	MemoryMiB     int64
	SliceCount    int
	Healthy       bool
	ReadyAtMillis int64
	Attributes    map[string]string
}

// Snapshot is one bounded provider observation. ObservedAtMillis is the
// provider sample time used for freshness checks.
type Snapshot struct {
	Devices          []Device
	ObservedAtMillis int64
}

// Provider reads the current device inventory at a clock.
type Provider interface {
	Snapshot(ctx context.Context, nowMillis int64) (Snapshot, error)
}

// StaticProvider returns a fixed snapshot; production providers should refresh
// from NVML/sysfs or a DRA ResourceSlice observer.
type StaticProvider []Device

// Snapshot implements Provider.
func (s StaticProvider) Snapshot(_ context.Context, nowMillis int64) (Snapshot, error) {
	return Snapshot{Devices: append([]Device(nil), s...), ObservedAtMillis: nowMillis}, nil
}

// ParseNVIDIASMI parses the output of:
//
//	nvidia-smi --query-gpu=index,uuid,pci.bus_id,name,memory.total --format=csv,noheader,nounits
//
// Each physical GPU becomes one whole-card device for the given node. MIG,
// topology, and real CDI identity still require a real provider/driver.
func ParseNVIDIASMI(node string, data []byte, observedAtMillis int64) (Snapshot, error) {
	if strings.TrimSpace(node) == "" {
		return Snapshot{}, fmt.Errorf("deviceprovider: node is required")
	}
	if observedAtMillis < 0 {
		return Snapshot{}, fmt.Errorf("deviceprovider: observedAtMillis must be >= 0")
	}
	reader := csv.NewReader(bytes.NewReader(data))
	reader.TrimLeadingSpace = true
	reader.FieldsPerRecord = -1
	records, err := reader.ReadAll()
	if err != nil {
		return Snapshot{}, fmt.Errorf("deviceprovider: parse nvidia-smi CSV: %w", err)
	}
	devices := make([]Device, 0, len(records))
	seenUUID := make(map[string]struct{}, len(records))
	seenPCI := make(map[string]struct{}, len(records))
	for lineNo, fields := range records {
		if len(fields) == 0 || (len(fields) == 1 && strings.TrimSpace(fields[0]) == "") {
			continue
		}
		if len(fields) == 1 && strings.Contains(strings.ToLower(fields[0]), "index") {
			continue // tolerate an explicit header
		}
		if len(fields) != 5 {
			return Snapshot{}, fmt.Errorf("deviceprovider: line %d has %d fields, want 5", lineNo+1, len(fields))
		}
		index := strings.TrimSpace(fields[0])
		uuid := strings.TrimSpace(fields[1])
		pci := strings.TrimSpace(fields[2])
		modelName := strings.TrimSpace(fields[3])
		memoryTotal, err := strconv.ParseInt(strings.TrimSpace(fields[4]), 10, 64)
		if err != nil || index == "" || uuid == "" || pci == "" || modelName == "" || memoryTotal <= 0 {
			return Snapshot{}, fmt.Errorf("deviceprovider: line %d has invalid GPU fields", lineNo+1)
		}
		if _, err := strconv.Atoi(index); err != nil {
			return Snapshot{}, fmt.Errorf("deviceprovider: line %d has invalid GPU index %q", lineNo+1, index)
		}
		if _, duplicate := seenUUID[uuid]; duplicate {
			return Snapshot{}, fmt.Errorf("deviceprovider: duplicate GPU UUID %q", uuid)
		}
		if _, duplicate := seenPCI[pci]; duplicate {
			return Snapshot{}, fmt.Errorf("deviceprovider: duplicate GPU PCI address %q", pci)
		}
		seenUUID[uuid] = struct{}{}
		seenPCI[pci] = struct{}{}
		devices = append(devices, Device{
			PoolID: node, Node: node,
			DeviceID: "gpu-" + index, CardID: node + "/card-" + index,
			UUID: uuid, PCIAddress: pci, Model: modelName,
			Form: model.FormWhole, MemoryMiB: memoryTotal, SliceCount: 1,
			Healthy: true, ReadyAtMillis: observedAtMillis,
			Attributes: map[string]string{
				"uuid": uuid, "pci_address": pci, "model": modelName,
			},
		})
	}
	if len(devices) == 0 {
		return Snapshot{}, fmt.Errorf("deviceprovider: nvidia-smi output has no GPUs")
	}
	return Snapshot{Devices: devices, ObservedAtMillis: observedAtMillis}, nil
}
