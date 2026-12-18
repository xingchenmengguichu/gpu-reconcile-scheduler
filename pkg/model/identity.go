package model

import (
	"fmt"
	"strings"
)

// MaxCardIdentityBytes bounds optional stable identity values (UUID and PCI
// address). Real device identities are far shorter; the bound keeps malformed
// input from bloating logs, journals, or metric labels.
const MaxCardIdentityBytes = 128

// ValidateCardIdentityValue validates an optional card identity value. Empty
// means the identity was not reported and is valid for legacy cards. A
// non-empty value must already be trimmed, bounded, and printable ASCII
// without whitespace or control characters.
func ValidateCardIdentityValue(kind, value string) error {
	if value == "" {
		return nil
	}
	if len(value) > MaxCardIdentityBytes {
		return fmt.Errorf("%s must be at most %d bytes", kind, MaxCardIdentityBytes)
	}
	if value != strings.TrimSpace(value) {
		return fmt.Errorf("%s must not have leading or trailing whitespace", kind)
	}
	for i := 0; i < len(value); i++ {
		ch := value[i]
		if ch <= 0x20 || ch >= 0x7f {
			return fmt.Errorf("%s must contain only printable non-space ASCII characters", kind)
		}
	}
	return nil
}

// ValidateCardUUID validates an optional stable device UUID. The value is not
// required to be RFC 4122 shaped because GPU vendors report prefixed UUIDs
// such as GPU-... or MIG-....
func ValidateCardUUID(value string) error {
	return ValidateCardIdentityValue("card uuid", value)
}

// ValidateCardPCIAddress validates an optional PCI address such as
// 0000:01:00.0.
func ValidateCardPCIAddress(value string) error {
	return ValidateCardIdentityValue("card pci address", value)
}

// ValidateCardIdentity validates the optional identity fields of one card.
func ValidateCardIdentity(card Card) error {
	if err := ValidateCardUUID(card.UUID); err != nil {
		return fmt.Errorf("card %q: %w", card.ID, err)
	}
	if err := ValidateCardPCIAddress(card.PCIAddress); err != nil {
		return fmt.Errorf("card %q: %w", card.ID, err)
	}
	return nil
}

type cardIdentityRef struct {
	index int
	id    string
	node  string
}

func (r cardIdentityRef) String() string {
	if r.node == "" {
		return fmt.Sprintf("card %q", r.id)
	}
	return fmt.Sprintf("card %q on node %q", r.id, r.node)
}

// ValidateCardIdentities validates optional identity fields across a card
// collection and rejects duplicates or conflicts fail-closed. Empty identity
// values are ignored so legacy snapshots remain valid. UUIDs are globally
// unique across the collection. PCI addresses are node-local (for example
// 0000:01:00.0 can repeat on different hosts), so PCI uniqueness is enforced
// per node. A repeated card ID with a different identity is also a conflict.
func ValidateCardIdentities(cards []Card) error {
	uuidSeen := make(map[string]cardIdentityRef, len(cards))
	pciSeen := make(map[string]map[string]cardIdentityRef, len(cards))
	idSeen := make(map[string]Card, len(cards))
	for i, card := range cards {
		if err := ValidateCardIdentity(card); err != nil {
			return err
		}
		ref := cardIdentityRef{index: i, id: card.ID, node: card.Node}
		if card.ID != "" {
			if previous, duplicate := idSeen[card.ID]; duplicate {
				if previous.UUID != card.UUID || previous.PCIAddress != card.PCIAddress {
					return fmt.Errorf("card %q has conflicting identity: %q/%q vs %q/%q",
						card.ID, previous.UUID, previous.PCIAddress, card.UUID, card.PCIAddress)
				}
				return fmt.Errorf("duplicate card id %q", card.ID)
			}
			idSeen[card.ID] = card
		}
		if card.UUID != "" {
			if previous, duplicate := uuidSeen[card.UUID]; duplicate {
				return fmt.Errorf("duplicate card uuid %q on %s and %s",
					card.UUID, previous.String(), ref.String())
			}
			uuidSeen[card.UUID] = ref
		}
		if card.PCIAddress != "" {
			byNode := pciSeen[card.Node]
			if byNode == nil {
				byNode = make(map[string]cardIdentityRef)
				pciSeen[card.Node] = byNode
			}
			if previous, duplicate := byNode[card.PCIAddress]; duplicate {
				return fmt.Errorf("duplicate card pci address %q on node %q: %s and %s",
					card.PCIAddress, card.Node, previous.String(), ref.String())
			}
			byNode[card.PCIAddress] = ref
		}
	}
	return nil
}
