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
	DeclaredFreeMiB *int64 `json:"declared_free_mib,omitempty"`
	UsedSlices      *int   `json:"used_slices,omitempty"`
	// MeasuredUsedSlices and MeasuredSliceKnown optionally override measured
	// slice occupancy. Nil leaves the existing measured slice fields unchanged.
	MeasuredUsedSlices *int    `json:"measured_used_slices,omitempty"`
	MeasuredSliceKnown *bool   `json:"measured_slice_known,omitempty"`
	SensitiveUsedMiB   *int64  `json:"sensitive_used_mib,omitempty"`
	UUID               *string `json:"uuid,omitempty"`
	PCIAddress         *string `json:"pci_address,omitempty"`
	// DeclaredSampledAtMillis optionally timestamps the declared view in Unix
	// milliseconds. Nil leaves the existing timestamp unchanged; zero clears
	// it to unspecified; a negative value is rejected.
	DeclaredSampledAtMillis *int64 `json:"declared_sampled_at_millis,omitempty"`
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
	for id, entry := range view.Cards {
		if err := validateDeclaredEntry(id, entry); err != nil {
			return view, err
		}
	}
	return view, nil
}

func validateDeclaredEntry(id string, entry DeclaredCard) error {
	if entry.DeclaredFreeMiB != nil && *entry.DeclaredFreeMiB < 0 {
		return fmt.Errorf("telemetry: declared view card %q declared free %d must be >= 0", id, *entry.DeclaredFreeMiB)
	}
	if entry.UsedSlices != nil && *entry.UsedSlices < 0 {
		return fmt.Errorf("telemetry: declared view card %q used slices %d must be >= 0", id, *entry.UsedSlices)
	}
	if entry.MeasuredUsedSlices != nil && *entry.MeasuredUsedSlices < 0 {
		return fmt.Errorf("telemetry: declared view card %q measured used slices %d must be >= 0", id, *entry.MeasuredUsedSlices)
	}
	if entry.MeasuredSliceKnown != nil && !*entry.MeasuredSliceKnown &&
		entry.MeasuredUsedSlices != nil && *entry.MeasuredUsedSlices != 0 {
		return fmt.Errorf("telemetry: declared view card %q measured used slices %d conflict with measured_slice_known=false", id, *entry.MeasuredUsedSlices)
	}
	if entry.SensitiveUsedMiB != nil && *entry.SensitiveUsedMiB < 0 {
		return fmt.Errorf("telemetry: declared view card %q sensitive used %d must be >= 0", id, *entry.SensitiveUsedMiB)
	}
	if entry.DeclaredSampledAtMillis != nil && *entry.DeclaredSampledAtMillis < 0 {
		return fmt.Errorf("telemetry: declared view card %q declared sample timestamp %d must be >= 0", id, *entry.DeclaredSampledAtMillis)
	}
	return nil
}

// validateDeclaredConservation enforces declared-channel conservation on a
// snapshot card when declared data is explicitly present. A legacy card has
// neither declared free nor a declared timestamp and returns nil, keeping its
// measured fallback behavior unchanged. When declared data is present:
//
//   - the declared timestamp must be non-negative;
//   - declared free must lie within 0..MemoryMiB;
//   - measured free and used must form a valid split of MemoryMiB;
//   - sensitive used must be a non-negative subset of measured used.
//
// Declared free and measured free are intentionally not required to agree;
// the signed gap between them is the evidence reconciliation observes.
func validateDeclaredConservation(card Card) error {
	if card.DeclaredFreeMiB == nil && card.DeclaredSampledAtMillis == 0 {
		return nil
	}
	if card.DeclaredSampledAtMillis < 0 {
		return fmt.Errorf("declared sample timestamp %d must be >= 0", card.DeclaredSampledAtMillis)
	}
	if card.DeclaredFreeMiB != nil && (*card.DeclaredFreeMiB < 0 || *card.DeclaredFreeMiB > card.MemoryMiB) {
		return fmt.Errorf("declared free %d outside 0..%d", *card.DeclaredFreeMiB, card.MemoryMiB)
	}
	if !model.ValidMemorySplit(card.MemoryMiB, card.FreeMiB, card.UsedMiB) {
		return fmt.Errorf("measured free %d and used %d are inconsistent with memory %d", card.FreeMiB, card.UsedMiB, card.MemoryMiB)
	}
	if card.SensitiveUsedMiB < 0 || card.SensitiveUsedMiB > card.UsedMiB || card.SensitiveUsedMiB > card.MemoryMiB {
		return fmt.Errorf("sensitive used %d outside measured used %d", card.SensitiveUsedMiB, card.UsedMiB)
	}
	return nil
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
		if entry.MeasuredUsedSlices != nil {
			value := *entry.MeasuredUsedSlices
			if value < 0 || value > card.SliceCount {
				return fmt.Errorf("telemetry: card %q measured used slices %d outside 0..%d", id, value, card.SliceCount)
			}
			card.MeasuredUsedSlices = value
		}
		if entry.MeasuredSliceKnown != nil {
			card.MeasuredSliceKnown = *entry.MeasuredSliceKnown
		}
		if !card.MeasuredSliceKnown && card.MeasuredUsedSlices != 0 {
			return fmt.Errorf("telemetry: card %q measured used slices %d conflicts with measured_slice_known=false", id, card.MeasuredUsedSlices)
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
		if entry.DeclaredSampledAtMillis != nil {
			value := *entry.DeclaredSampledAtMillis
			if value < 0 {
				return fmt.Errorf("telemetry: card %q declared sample timestamp %d must be >= 0", id, value)
			}
			card.DeclaredSampledAtMillis = value
		}
		if err := validateDeclaredConservation(*card); err != nil {
			return fmt.Errorf("telemetry: card %q: %w", id, err)
		}
	}
	if err := validateSnapshotCardIdentities(snapshot.Cards); err != nil {
		return err
	}
	return nil
}
