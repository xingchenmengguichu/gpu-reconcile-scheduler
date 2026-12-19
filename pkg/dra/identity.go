package dra

import (
	"fmt"
	"sort"
	"strings"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

// validateDeviceCardIdentities validates the device set's canonical card
// identities while allowing multiple devices to represent distinct partitions
// of one physical card. A repeated card ID is valid only when every device in
// the group has a non-empty, distinct PartitionID and the card identity fields
// agree. UUIDs remain globally unique across card IDs; PCI addresses remain
// node-local across card IDs.
func validateDeviceCardIdentities(devices []Device) error {
	byCard := make(map[string][]Device, len(devices))
	uuidCard := make(map[string]string, len(devices))
	pciCard := make(map[string]string, len(devices))
	for _, device := range devices {
		card := device.Card
		if err := model.ValidateCardIdentity(card); err != nil {
			return err
		}
		if card.ID != "" {
			group := byCard[card.ID]
			if len(group) > 0 {
				previous := group[0]
				if previous.Card.Node != card.Node || previous.Card.UUID != card.UUID || previous.Card.PCIAddress != card.PCIAddress {
					return fmt.Errorf("card %q has conflicting identity: %q/%q/%q vs %q/%q/%q",
						card.ID, previous.Card.Node, previous.Card.UUID, previous.Card.PCIAddress,
						card.Node, card.UUID, card.PCIAddress)
				}
				if device.PartitionID == "" {
					return fmt.Errorf("duplicate card id %q", card.ID)
				}
				for _, previous := range group {
					if previous.PartitionID == "" {
						return fmt.Errorf("card %q mixes a partitionless device with partitioned devices", card.ID)
					}
					if previous.PartitionID == device.PartitionID {
						return fmt.Errorf("card %q has duplicate partition_id %q", card.ID, device.PartitionID)
					}
				}
			}
			byCard[card.ID] = append(group, device)
		}
		if card.UUID != "" {
			if owner, exists := uuidCard[card.UUID]; exists && owner != card.ID {
				return fmt.Errorf("duplicate card uuid %q on cards %q and %q", card.UUID, owner, card.ID)
			}
			uuidCard[card.UUID] = card.ID
		}
		if card.PCIAddress != "" {
			key := card.Node + "\x00" + card.PCIAddress
			if owner, exists := pciCard[key]; exists && owner != card.ID {
				return fmt.Errorf("duplicate card pci address %q on node %q: cards %q and %q", card.PCIAddress, card.Node, owner, card.ID)
			}
			pciCard[key] = card.ID
		}
	}
	// Deterministic error order for repeated cards if callers rely on it.
	cardIDs := make([]string, 0, len(byCard))
	for id := range byCard {
		cardIDs = append(cardIDs, id)
	}
	sort.Strings(cardIDs)
	for _, id := range cardIDs {
		if len(byCard[id]) > 1 {
			partitions := make(map[string]struct{}, len(byCard[id]))
			for _, device := range byCard[id] {
				if device.PartitionID == "" {
					return fmt.Errorf("card %q has multiple devices without partition_id", id)
				}
				if _, duplicate := partitions[device.PartitionID]; duplicate {
					return fmt.Errorf("card %q has duplicate partition_id %q", id, device.PartitionID)
				}
				partitions[device.PartitionID] = struct{}{}
			}
		}
	}
	// Reject partition IDs containing the reserved separator.
	for _, device := range devices {
		if strings.Contains(device.PartitionID, "\x00") {
			return fmt.Errorf("device %q partition_id contains a reserved byte", device.ID)
		}
	}
	return nil
}
