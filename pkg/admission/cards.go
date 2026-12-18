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

// EffectiveCard is the exported form of effectiveCard for direct
// store-backed admission clients that must apply the same commit-time capacity
// accounting outside the HTTP handler.
func EffectiveCard(card model.Card, leases []model.Lease) model.Card {
	return effectiveCard(card, leases)
}

// effectiveCard subtracts live reservations admitted after the card sample from
// the snapshot free values. A sample cannot include leases that did not exist
// when it was taken; subtracting those conservatively prevents sequential
// requests from reusing the same free capacity while the snapshot is unchanged.
func effectiveCard(card model.Card, leases []model.Lease) model.Card {
	remaining := card.SliceCount - card.UsedSlices
	if remaining < 0 {
		remaining = 0
	}
	maxFree := card.DeclaredFreeMiB
	if card.MeasuredFreeMiB > maxFree {
		maxFree = card.MeasuredFreeMiB
	}
	if maxFree < 0 {
		maxFree = 0
	}
	postSlices := 0
	var postMemory int64
	for _, l := range leases {
		if l.State != model.LeaseActive && l.State != model.LeasePending {
			continue
		}
		if l.Placement.CardID != card.ID || !lease.OverlaysCardSnapshot(l, card.MeasuredAtMillis) {
			continue
		}
		if l.Slices > 0 && postSlices < remaining {
			if l.Slices >= remaining-postSlices {
				postSlices = remaining
			} else {
				postSlices += l.Slices
			}
		}
		if l.MemoryMiB > 0 && postMemory < maxFree {
			if l.MemoryMiB >= maxFree-postMemory {
				postMemory = maxFree
			} else {
				postMemory += l.MemoryMiB
			}
		}
	}
	if postSlices > 0 {
		if postSlices >= remaining {
			card.UsedSlices = card.SliceCount
		} else {
			card.UsedSlices += postSlices
		}
	}
	if postMemory > 0 {
		card.DeclaredFreeMiB = subtractFloorZero(card.DeclaredFreeMiB, postMemory)
		card.MeasuredFreeMiB = subtractFloorZero(card.MeasuredFreeMiB, postMemory)
	}
	return card
}

func subtractFloorZero(value, amount int64) int64 {
	if amount >= value {
		return 0
	}
	return value - amount
}
