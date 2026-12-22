package admission

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/nodemap"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/telemetry"
)

// CardSource supplies the authoritative card snapshots used for admission.
// Callers must not take card capacity or measured values from the request body
// when a CardSource is configured.
type CardSource interface {
	Cards(nowMillis int64) ([]model.Card, error)
}

// SnapshotCardSource loads one telemetry snapshot file or merges every *.json
// file in a directory. It refreshes on every call and rejects duplicate card
// IDs, missing nodes, and empty sources. The gate still enforces sample age.
type SnapshotCardSource struct {
	Path string
	Dir  string
	// NodeMap optionally resolves node aliases to canonical names while
	// loading. Card IDs are never rewritten. A nil map keeps exact node names.
	NodeMap *nodemap.Map
}

// Cards loads and validates the configured snapshot source.
func (s SnapshotCardSource) Cards(nowMillis int64) ([]model.Card, error) {
	if (s.Path == "") == (s.Dir == "") {
		return nil, fmt.Errorf("admission: set exactly one of snapshot path or directory")
	}
	var paths []string
	switch {
	case s.Path != "":
		paths = []string{s.Path}
	default:
		matches, err := filepath.Glob(filepath.Join(s.Dir, "*.json"))
		if err != nil {
			return nil, fmt.Errorf("admission: telemetry directory: %w", err)
		}
		if len(matches) == 0 {
			return nil, fmt.Errorf("admission: telemetry directory %q has no *.json snapshots", s.Dir)
		}
		sort.Strings(matches)
		paths = matches
	}
	seen := make(map[string]string, len(paths))
	cards := make([]model.Card, 0, len(paths))
	for _, path := range paths {
		loaded, _, err := telemetry.Load(path, nowMillis, 0)
		if err != nil {
			return nil, fmt.Errorf("admission: load snapshot %s: %w", path, err)
		}
		for _, card := range loaded {
			if strings.TrimSpace(card.Node) == "" {
				return nil, fmt.Errorf("admission: card %q has no node", card.ID)
			}
			if s.NodeMap != nil {
				canonical, err := s.NodeMap.Canonical(card.Node)
				if err != nil {
					return nil, fmt.Errorf("admission: card %q node: %w", card.ID, err)
				}
				card.Node = canonical
			}
			if previous, duplicate := seen[card.ID]; duplicate {
				return nil, fmt.Errorf("admission: card %q appears in both %s and %s", card.ID, previous, path)
			}
			seen[card.ID] = path
			cards = append(cards, card)
		}
	}
	if len(cards) == 0 {
		return nil, fmt.Errorf("admission: snapshot source has no cards")
	}
	if err := model.ValidateCardIdentities(cards); err != nil {
		return nil, fmt.Errorf("admission: %w", err)
	}
	return cards, nil
}

func findCard(cards []model.Card, node, cardID string) (model.Card, bool) {
	for _, card := range cards {
		if card.ID == cardID && card.Node == node {
			return card, true
		}
	}
	return model.Card{}, false
}

// EffectiveCard applies the same lease overlay as admission's commit-time
// capacity check, letting direct store-backed callers reuse the accounting
// outside the HTTP handler; it does not mutate card or leases.
func EffectiveCard(card model.Card, leases []model.Lease) model.Card {
	return effectiveCard(card, leases)
}

// effectiveCard subtracts live reservations admitted after the card sample from
// the snapshot free values and bounds the result by the committed requests of
// live leases on the card. A sample cannot include leases that did not exist
// when it was taken; subtracting those conservatively prevents sequential
// requests from reusing the same free capacity while the snapshot is unchanged.
//
// The snapshot/overlay bound and the lease-commitment bound are combined with
// the conservative minimum rather than subtracting an already-reflected lease
// again, so a pre-sample active lease is not double-counted. The commitment
// bound also closes the underused-active-lease gap: when measured usage is
// below an active lease request, remaining capacity cannot exceed card capacity
// minus the sum of live lease requests. Actual per-lease usage is not part of
// model.Lease, so the full committed request remains reserved here.
func effectiveCard(card model.Card, leases []model.Lease) model.Card {
	return lease.EffectiveCard(card, leases)
}
