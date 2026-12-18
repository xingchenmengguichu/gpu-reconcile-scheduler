package dra

import (
	"fmt"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

// CardOwner is the component allowed to allocate a canonical card. The
// ownership manifest is a static mutual-exclusion deployment contract: both
// paths must be configured with disjoint ownership, and startup checks fail
// closed on overlaps. It is not a shared atomic occupancy authority.
type CardOwner string

const (
	// CardOwnerDRA assigns a card to the DRA driver path.
	CardOwnerDRA CardOwner = "dra"
	// CardOwnerLease assigns a card to the admission/lease path.
	CardOwnerLease CardOwner = "lease"
)

// CardOwnership declares one canonical card and its owning path.
type CardOwnership struct {
	Node       string    `json:"node"`
	CardID     string    `json:"card_id"`
	UUID       string    `json:"uuid,omitempty"`
	PCIAddress string    `json:"pci_address,omitempty"`
	Owner      CardOwner `json:"owner"`
}

// OwnershipManifest is the strict JSON ownership file shape:
//
//	{"cards":[{"node":"node-a","card_id":"node-a/card-0",
//	  "uuid":"GPU-...","pci_address":"0000:01:00.0","owner":"dra"}]}
type OwnershipManifest struct {
	Cards []CardOwnership `json:"cards"`
}

func validateCardOwner(owner CardOwner) error {
	switch owner {
	case CardOwnerDRA, CardOwnerLease:
		return nil
	default:
		return fmt.Errorf("dra: ownership owner %q must be %q or %q", owner, CardOwnerDRA, CardOwnerLease)
	}
}

// ValidateOwnershipManifest validates owner values, canonical card identity
// fields, duplicate entries, and overlap between owners. Duplicate card IDs
// and UUIDs are global; PCI uniqueness is per node; identity rules are shared
// with model.ValidateCardIdentities.
func ValidateOwnershipManifest(manifest *OwnershipManifest) error {
	if manifest == nil {
		return fmt.Errorf("dra: ownership manifest is nil")
	}
	if len(manifest.Cards) == 0 {
		return fmt.Errorf("dra: ownership manifest has no cards")
	}
	cards := make([]model.Card, 0, len(manifest.Cards))
	for _, entry := range manifest.Cards {
		if err := validateDRAIdentifier("ownership node", entry.Node, false, maxNameBytes); err != nil {
			return err
		}
		if err := validateDRAIdentifier("ownership card_id", entry.CardID, true, maxCardIDBytes); err != nil {
			return err
		}
		if err := validateCardOwner(entry.Owner); err != nil {
			return err
		}
		card := model.Card{ID: entry.CardID, Node: entry.Node, UUID: entry.UUID, PCIAddress: entry.PCIAddress}
		if err := model.ValidateCardIdentity(card); err != nil {
			return fmt.Errorf("dra: ownership: %w", err)
		}
		cards = append(cards, card)
	}
	type ownershipRef struct {
		owner CardOwner
	}
	checkOverlap := func(kind, key string, owners map[string]ownershipRef, owner CardOwner) error {
		previous, seen := owners[key]
		if !seen {
			owners[key] = ownershipRef{owner: owner}
			return nil
		}
		if previous.owner != owner {
			return fmt.Errorf("dra: ownership overlap for %s %q between %q and %q", kind, key, previous.owner, owner)
		}
		return nil
	}
	cardOwners := make(map[string]ownershipRef, len(manifest.Cards))
	uuidOwners := make(map[string]ownershipRef, len(manifest.Cards))
	pciOwners := make(map[string]ownershipRef, len(manifest.Cards))
	for _, entry := range manifest.Cards {
		if err := checkOverlap("card id", entry.CardID, cardOwners, entry.Owner); err != nil {
			return err
		}
		if entry.UUID != "" {
			if err := checkOverlap("uuid", entry.UUID, uuidOwners, entry.Owner); err != nil {
				return err
			}
		}
		if entry.PCIAddress != "" {
			if err := checkOverlap("pci address", entry.Node+"\x00"+entry.PCIAddress, pciOwners, entry.Owner); err != nil {
				return err
			}
		}
	}
	if err := model.ValidateCardIdentities(cards); err != nil {
		return fmt.Errorf("dra: ownership: %w", err)
	}
	return nil
}

// Validate validates the manifest.
func (m *OwnershipManifest) Validate() error {
	return ValidateOwnershipManifest(m)
}

// ParseOwnershipManifest strictly decodes and validates an ownership manifest.
func ParseOwnershipManifest(data []byte) (*OwnershipManifest, error) {
	var manifest OwnershipManifest
	if err := decodeStrictJSON(data, &manifest, "ownership manifest"); err != nil {
		return nil, err
	}
	if err := ValidateOwnershipManifest(&manifest); err != nil {
		return nil, err
	}
	return &manifest, nil
}

// LoadOwnershipManifest reads, strictly decodes, and validates an ownership
// manifest file.
func LoadOwnershipManifest(path string) (*OwnershipManifest, error) {
	data, err := readConfigFile(path, "ownership manifest")
	if err != nil {
		return nil, err
	}
	return ParseOwnershipManifest(data)
}

// CheckCardOwnership fails closed unless every published card has a manifest
// entry for the expected owner whose node, canonical card ID, UUID, and PCI
// address exactly match the card. A missing entry, another owner's entry, or a
// conflicting identity is an error. The manifest may also describe cards on
// other nodes or owned by the other path; those entries are not required to
// appear in this card set.
func CheckCardOwnership(manifest *OwnershipManifest, cards []model.Card, owner CardOwner) error {
	if err := validateCardOwner(owner); err != nil {
		return err
	}
	if err := ValidateOwnershipManifest(manifest); err != nil {
		return err
	}
	if err := model.ValidateCardIdentities(cards); err != nil {
		return fmt.Errorf("dra: ownership check: %w", err)
	}
	byCardID := make(map[string]CardOwnership, len(manifest.Cards))
	for _, entry := range manifest.Cards {
		byCardID[entry.CardID] = entry
	}
	for _, card := range cards {
		if card.ID == "" || card.Node == "" {
			return fmt.Errorf("dra: ownership check card is missing an id or node")
		}
		entry, ok := byCardID[card.ID]
		if !ok {
			return fmt.Errorf("dra: card %q on node %q is missing from the ownership manifest", card.ID, card.Node)
		}
		if entry.Owner != owner {
			return fmt.Errorf("dra: card %q on node %q is owned by %q, not %q", card.ID, card.Node, entry.Owner, owner)
		}
		if entry.Node != card.Node || entry.UUID != card.UUID || entry.PCIAddress != card.PCIAddress {
			return fmt.Errorf("dra: ownership entry for card %q conflicts with published identity: manifest node/card/uuid/pci %q/%q/%q/%q, published %q/%q/%q/%q",
				card.ID, entry.Node, entry.CardID, entry.UUID, entry.PCIAddress, card.Node, card.ID, card.UUID, card.PCIAddress)
		}
	}
	return nil
}
