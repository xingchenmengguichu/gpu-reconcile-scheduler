// Package cardownership implements the strict static card ownership manifest
// shared by lease consumers (admission, extender, the kube-scheduler adapter)
// and the DRA driver. It validates that every canonical card is assigned to
// one static owner path, dra or lease, and provides a compiled lookup/filter
// policy for card decisions.
//
// The manifest is a deployment-time mutual-exclusion contract. It binds each
// card's node, canonical card ID, and optional UUID/PCI identity; it does not
// bind form or capacity. It is not a shared atomic occupancy authority: both
// processes must be configured with disjoint ownership, and a stale or
// misconfigured manifest can still allow double-booking.
package cardownership

import (
	"fmt"
	"strings"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

const (
	maxNameBytes   = 253
	maxCardIDBytes = 512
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

// CardOwnership declares one canonical card and its owning path. The manifest
// binds node, card_id, UUID, and PCI address only; form and capacity are not
// part of the ownership contract and are rejected as unknown JSON fields.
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
		return fmt.Errorf("cardownership: ownership owner %q must be %q or %q", owner, CardOwnerDRA, CardOwnerLease)
	}
}

func validateIdentifier(kind, value string, allowSlash bool, maxBytes int) error {
	if value == "" {
		return fmt.Errorf("cardownership: %s is empty", kind)
	}
	if len(value) > maxBytes {
		return fmt.Errorf("cardownership: %s %q exceeds %d bytes", kind, value, maxBytes)
	}
	if value != strings.TrimSpace(value) {
		return fmt.Errorf("cardownership: %s %q has leading or trailing whitespace", kind, value)
	}
	for i := 0; i < len(value); i++ {
		ch := value[i]
		if ch <= 0x20 || ch >= 0x7f {
			return fmt.Errorf("cardownership: %s %q must contain only printable non-space ASCII characters", kind, value)
		}
		if ch == '/' && !allowSlash {
			return fmt.Errorf("cardownership: %s %q must not contain '/'", kind, value)
		}
	}
	return nil
}

// ValidateOwnershipManifest validates owner values, canonical card identity
// fields, duplicate entries, and overlap between owners. Duplicate card IDs
// and UUIDs are global; PCI uniqueness is per node; identity rules are shared
// with model.ValidateCardIdentities.
func ValidateOwnershipManifest(manifest *OwnershipManifest) error {
	if manifest == nil {
		return fmt.Errorf("cardownership: ownership manifest is nil")
	}
	if len(manifest.Cards) == 0 {
		return fmt.Errorf("cardownership: ownership manifest has no cards")
	}
	cards := make([]model.Card, 0, len(manifest.Cards))
	for _, entry := range manifest.Cards {
		if err := validateIdentifier("ownership node", entry.Node, false, maxNameBytes); err != nil {
			return err
		}
		if err := validateIdentifier("ownership card_id", entry.CardID, true, maxCardIDBytes); err != nil {
			return err
		}
		if err := validateCardOwner(entry.Owner); err != nil {
			return err
		}
		card := model.Card{ID: entry.CardID, Node: entry.Node, UUID: entry.UUID, PCIAddress: entry.PCIAddress}
		if err := model.ValidateCardIdentity(card); err != nil {
			return fmt.Errorf("cardownership: ownership: %w", err)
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
			return fmt.Errorf("cardownership: ownership overlap for %s %q between %q and %q", kind, key, previous.owner, owner)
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
		return fmt.Errorf("cardownership: ownership: %w", err)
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
		return fmt.Errorf("cardownership: ownership check: %w", err)
	}
	policy, err := NewPolicy(manifest)
	if err != nil {
		return err
	}
	for _, card := range cards {
		if card.ID == "" || card.Node == "" {
			return fmt.Errorf("cardownership: ownership check card is missing an id or node")
		}
		if err := policy.Check(card, owner); err != nil {
			return err
		}
	}
	return nil
}

// Policy is a validated, immutable compiled ownership manifest. A non-nil
// Policy is the active lease-consumer guard; nil means no ownership policy is
// configured. The policy is a static configuration agreement, not a shared
// occupancy authority or failover token.
type Policy struct {
	manifest *OwnershipManifest
	byCardID map[string]CardOwnership
}

// NewPolicy validates and compiles an ownership manifest. The manifest is
// copied so later caller mutations cannot bypass the compiled lookup.
func NewPolicy(manifest *OwnershipManifest) (*Policy, error) {
	if err := ValidateOwnershipManifest(manifest); err != nil {
		return nil, err
	}
	copied := OwnershipManifest{Cards: append([]CardOwnership(nil), manifest.Cards...)}
	byCardID := make(map[string]CardOwnership, len(copied.Cards))
	for _, entry := range copied.Cards {
		byCardID[entry.CardID] = entry
	}
	return &Policy{manifest: &copied, byCardID: byCardID}, nil
}

// CompilePolicy is an alias for NewPolicy for callers that describe the
// manifest as compiled into a Policy.
func CompilePolicy(manifest *OwnershipManifest) (*Policy, error) {
	return NewPolicy(manifest)
}

// ParsePolicy strictly decodes, validates, and compiles an ownership manifest.
func ParsePolicy(data []byte) (*Policy, error) {
	manifest, err := ParseOwnershipManifest(data)
	if err != nil {
		return nil, err
	}
	return NewPolicy(manifest)
}

// LoadPolicy reads, strictly decodes, validates, and compiles an ownership
// manifest file. A missing, malformed, conflicting, or overlapping manifest
// fails closed.
func LoadPolicy(path string) (*Policy, error) {
	manifest, err := LoadOwnershipManifest(path)
	if err != nil {
		return nil, err
	}
	return NewPolicy(manifest)
}

// Validate reports whether the policy is compiled and still passes full
// manifest validation. Nil is not a valid active policy.
func (p *Policy) Validate() error {
	if p == nil {
		return fmt.Errorf("cardownership: policy is nil")
	}
	if p.manifest == nil || p.byCardID == nil {
		return fmt.Errorf("cardownership: policy is not compiled")
	}
	if err := ValidateOwnershipManifest(p.manifest); err != nil {
		return err
	}
	if len(p.byCardID) != len(p.manifest.Cards) {
		return fmt.Errorf("cardownership: policy lookup is incomplete")
	}
	for _, entry := range p.manifest.Cards {
		if _, ok := p.byCardID[entry.CardID]; !ok {
			return fmt.Errorf("cardownership: policy lookup is missing card %q", entry.CardID)
		}
	}
	return nil
}

// Manifest returns a copy of the validated manifest backing the policy.
func (p *Policy) Manifest() *OwnershipManifest {
	if p == nil || p.manifest == nil {
		return nil
	}
	return &OwnershipManifest{Cards: append([]CardOwnership(nil), p.manifest.Cards...)}
}

// Check requires card to have a manifest entry owned exactly by owner with
// matching node, canonical card ID, UUID, and PCI address. Missing entries,
// entries owned by another path, and conflicting identities fail closed.
func (p *Policy) Check(card model.Card, owner CardOwner) error {
	if err := validateCardOwner(owner); err != nil {
		return err
	}
	if p == nil || p.manifest == nil || p.byCardID == nil {
		return fmt.Errorf("cardownership: policy is nil")
	}
	if err := model.ValidateCardIdentity(card); err != nil {
		return fmt.Errorf("cardownership: %w", err)
	}
	if card.ID == "" || card.Node == "" {
		return fmt.Errorf("cardownership: card is missing an id or node")
	}
	entry, ok := p.byCardID[card.ID]
	if !ok {
		return fmt.Errorf("cardownership: card %q on node %q is missing from the ownership manifest", card.ID, card.Node)
	}
	if entry.Owner != owner {
		return fmt.Errorf("cardownership: card %q on node %q is owned by %q, not %q", card.ID, card.Node, entry.Owner, owner)
	}
	if entry.Node != card.Node || entry.UUID != card.UUID || entry.PCIAddress != card.PCIAddress {
		return fmt.Errorf("cardownership: ownership entry for card %q conflicts with published identity: manifest node/card/uuid/pci %q/%q/%q/%q, published %q/%q/%q/%q",
			card.ID, entry.Node, entry.CardID, entry.UUID, entry.PCIAddress, card.Node, card.ID, card.UUID, card.PCIAddress)
	}
	return nil
}

// Classify returns the manifest owner of card after matching its node,
// canonical card ID, UUID, and PCI address. Missing entries and conflicting
// identities return an error.
func (p *Policy) Classify(card model.Card) (CardOwner, error) {
	if p == nil || p.manifest == nil || p.byCardID == nil {
		return "", fmt.Errorf("cardownership: policy is nil")
	}
	if err := model.ValidateCardIdentity(card); err != nil {
		return "", fmt.Errorf("cardownership: %w", err)
	}
	if card.ID == "" || card.Node == "" {
		return "", fmt.Errorf("cardownership: card is missing an id or node")
	}
	entry, ok := p.byCardID[card.ID]
	if !ok {
		return "", fmt.Errorf("cardownership: card %q on node %q is missing from the ownership manifest", card.ID, card.Node)
	}
	if entry.Node != card.Node || entry.UUID != card.UUID || entry.PCIAddress != card.PCIAddress {
		return "", fmt.Errorf("cardownership: ownership entry for card %q conflicts with published identity: manifest node/card/uuid/pci %q/%q/%q/%q, published %q/%q/%q/%q",
			card.ID, entry.Node, entry.CardID, entry.UUID, entry.PCIAddress, card.Node, card.ID, card.UUID, card.PCIAddress)
	}
	return entry.Owner, nil
}

// OwnedBy reports whether Check(card, owner) succeeds.
func (p *Policy) OwnedBy(card model.Card, owner CardOwner) bool {
	return p.Check(card, owner) == nil
}

// Filter returns the input cards owned by owner with matching identity, in
// input order. It fails closed and returns nil when the policy is nil, the
// owner is invalid, or the input itself has invalid, duplicate, or conflicting
// card identities.
func (p *Policy) Filter(cards []model.Card, owner CardOwner) []model.Card {
	if p == nil {
		return nil
	}
	if err := validateCardOwner(owner); err != nil {
		return nil
	}
	if err := model.ValidateCardIdentities(cards); err != nil {
		return nil
	}
	out := make([]model.Card, 0, len(cards))
	for _, card := range cards {
		if p.Check(card, owner) == nil {
			out = append(out, card)
		}
	}
	return out
}
