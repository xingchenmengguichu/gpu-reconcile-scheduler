package dra

import (
	"errors"
	"strings"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/cardownership"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

// CardOwner is the component allowed to allocate a canonical card. The
// ownership manifest is a static mutual-exclusion deployment contract: both
// paths must be configured with disjoint ownership, and startup checks fail
// closed on overlaps. It is not a shared atomic occupancy authority.
//
// The manifest types and validation live in pkg/cardownership so every lease
// consumer shares the same strict rules. The aliases and wrappers here keep
// the original DRA package surface and error prefix compatible.
type CardOwner = cardownership.CardOwner

const (
	// CardOwnerDRA assigns a card to the DRA driver path.
	CardOwnerDRA = cardownership.CardOwnerDRA
	// CardOwnerLease assigns a card to the admission/lease path.
	CardOwnerLease = cardownership.CardOwnerLease
)

// CardOwnership declares one canonical card and its owning path.
type CardOwnership = cardownership.CardOwnership

// OwnershipManifest is the strict JSON ownership file shape:
//
//	{"cards":[{"node":"node-a","card_id":"node-a/card-0",
//	  "uuid":"GPU-...","pci_address":"0000:01:00.0","owner":"dra"}]}
type OwnershipManifest = cardownership.OwnershipManifest

// draOwnershipError translates shared validation errors back to the historical
// "dra:" prefix without changing the underlying message.
func draOwnershipError(err error) error {
	if err == nil {
		return nil
	}
	message := strings.TrimPrefix(err.Error(), "cardownership: ")
	return errors.New("dra: " + message)
}

// ValidateOwnershipManifest validates owner values, canonical card identity
// fields, duplicate entries, and overlap between owners. Duplicate card IDs
// and UUIDs are global; PCI uniqueness is per node; identity rules are shared
// with model.ValidateCardIdentities.
func ValidateOwnershipManifest(manifest *OwnershipManifest) error {
	return draOwnershipError(cardownership.ValidateOwnershipManifest(manifest))
}

// ParseOwnershipManifest strictly decodes and validates an ownership manifest.
func ParseOwnershipManifest(data []byte) (*OwnershipManifest, error) {
	manifest, err := cardownership.ParseOwnershipManifest(data)
	if err != nil {
		return nil, draOwnershipError(err)
	}
	return manifest, nil
}

// LoadOwnershipManifest reads, strictly decodes, and validates an ownership
// manifest file.
func LoadOwnershipManifest(path string) (*OwnershipManifest, error) {
	manifest, err := cardownership.LoadOwnershipManifest(path)
	if err != nil {
		return nil, draOwnershipError(err)
	}
	return manifest, nil
}

// CheckCardOwnership fails closed unless every published card has a manifest
// entry for the expected owner whose node, canonical card ID, UUID, and PCI
// address exactly match the card. A missing entry, another owner's entry, or a
// conflicting identity is an error. The manifest may also describe cards on
// other nodes or owned by the other path; those entries are not required to
// appear in this card set.
func CheckCardOwnership(manifest *OwnershipManifest, cards []model.Card, owner CardOwner) error {
	return draOwnershipError(cardownership.CheckCardOwnership(manifest, cards, owner))
}
