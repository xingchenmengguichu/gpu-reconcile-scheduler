package telemetry

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

const maxDeclaredBytes = 4 << 20

// DeclaredView is an optional allocator-supplied view keyed by card ID. The
// nvidia-smi collector cannot produce the declared channel or the slice
// occupancy; a component that knows the allocator state can write this file
// and pass it with -declared-file.
type DeclaredView struct {
	Cards map[string]DeclaredCard `json:"cards"`
}

// DeclaredCard overrides one card's declared view. A nil field is unchanged.
type DeclaredCard struct {
	DeclaredFreeMiB  *int64  `json:"declared_free_mib,omitempty"`
	UsedSlices       *int    `json:"used_slices,omitempty"`
	SensitiveUsedMiB *int64  `json:"sensitive_used_mib,omitempty"`
	UUID             *string `json:"uuid,omitempty"`
	PCIAddress       *string `json:"pci_address,omitempty"`
}

// LoadDeclared reads the optional declared view. Unknown fields and an empty
// card map are rejected so a typo cannot silently become a no-op.
func LoadDeclared(path string) (DeclaredView, error) {
	var view DeclaredView
	file, err := os.Open(path)
	if err != nil {
		return view, err
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, maxDeclaredBytes+1))
	if err != nil {
		return view, err
	}
	if len(data) > maxDeclaredBytes {
		return view, fmt.Errorf("telemetry: declared view exceeds %d bytes", maxDeclaredBytes)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&view); err != nil {
		return view, fmt.Errorf("telemetry: declared view: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return view, fmt.Errorf("telemetry: declared view must contain one JSON object")
		}
		return view, fmt.Errorf("telemetry: declared view: %w", err)
	}
	if len(view.Cards) == 0 {
		return view, fmt.Errorf("telemetry: declared view has no cards")
	}
	return view, nil
}

// ApplyDeclared merges the allocator view into a parsed snapshot. Every ID must
// exist in the snapshot; an unknown ID is an error, not a silent skip.
func ApplyDeclared(snapshot *Snapshot, view DeclaredView) error {
	if snapshot == nil {
		return fmt.Errorf("telemetry: no snapshot")
	}
	index := make(map[string]*Card, len(snapshot.Cards))
	for i := range snapshot.Cards {
		index[snapshot.Cards[i].ID] = &snapshot.Cards[i]
	}
	for id, entry := range view.Cards {
		card, ok := index[id]
		if !ok {
			return fmt.Errorf("telemetry: declared view references unknown card %q", id)
		}
		if entry.DeclaredFreeMiB != nil {
			value := *entry.DeclaredFreeMiB
			if value < 0 || value > card.MemoryMiB {
				return fmt.Errorf("telemetry: card %q declared free %d outside 0..%d", id, value, card.MemoryMiB)
			}
			card.DeclaredFreeMiB = &value
		}
		if entry.UsedSlices != nil {
			value := *entry.UsedSlices
			if value < 0 || value > card.SliceCount {
				return fmt.Errorf("telemetry: card %q used slices %d outside 0..%d", id, value, card.SliceCount)
			}
			card.UsedSlices = value
		}
		if entry.SensitiveUsedMiB != nil {
			value := *entry.SensitiveUsedMiB
			if value < 0 || value > card.UsedMiB || value > card.MemoryMiB {
				return fmt.Errorf("telemetry: card %q sensitive used %d outside 0..%d", id, value, card.UsedMiB)
			}
			card.SensitiveUsedMiB = value
		}
		if entry.UUID != nil {
			value := *entry.UUID
			if value == "" {
				return fmt.Errorf("telemetry: card %q declared uuid is empty", id)
			}
			if err := model.ValidateCardUUID(value); err != nil {
				return fmt.Errorf("telemetry: card %q: %w", id, err)
			}
			if card.UUID != "" && card.UUID != value {
				return fmt.Errorf("telemetry: card %q declared uuid %q conflicts with snapshot uuid %q", id, value, card.UUID)
			}
			card.UUID = value
		}
		if entry.PCIAddress != nil {
			value := *entry.PCIAddress
			if value == "" {
				return fmt.Errorf("telemetry: card %q declared pci address is empty", id)
			}
			if err := model.ValidateCardPCIAddress(value); err != nil {
				return fmt.Errorf("telemetry: card %q: %w", id, err)
			}
			if card.PCIAddress != "" && card.PCIAddress != value {
				return fmt.Errorf("telemetry: card %q declared pci address %q conflicts with snapshot pci address %q", id, value, card.PCIAddress)
			}
			card.PCIAddress = value
		}
	}
	if err := validateSnapshotCardIdentities(snapshot.Cards); err != nil {
		return err
	}
	return nil
}
