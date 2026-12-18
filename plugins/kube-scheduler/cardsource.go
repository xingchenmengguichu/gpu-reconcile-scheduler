//go:build k8s

package kubescheduler

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/nodemap"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/telemetry"
)

// SnapshotCardSource reads the collector's JSON telemetry snapshots from one
// file or a directory of *.json files. It re-reads on every call so an updated
// snapshot is visible without restarting the scheduler. It is a file-backed
// source, not a DCGM/Prometheus client or a Kubernetes informer.
type SnapshotCardSource struct {
	// Path is a single snapshot file. Set exactly one of Path or Dir.
	Path string
	// Dir is a directory of *.json snapshot files, one per node.
	Dir string
	// MaxAgeMillis marks cards older than this as stale when positive. Zero
	// disables the age check; missing or future timestamps are still stale.
	MaxAgeMillis int64
	// Now overrides the wall clock for tests and fixture runs.
	Now func() time.Time
	// NodeMap optionally resolves node aliases to canonical names while
	// loading. Card IDs are never rewritten. A nil map keeps exact node names.
	NodeMap *nodemap.Map
}

// NodeCards implements CardSource.
func (s SnapshotCardSource) NodeCards(nodeName string) ([]model.Card, error) {
	if nodeName == "" {
		return nil, fmt.Errorf("kubescheduler: node name is empty")
	}
	all, err := s.loadAllCards()
	if err != nil {
		return nil, err
	}
	targetNode := nodeName
	if s.NodeMap != nil {
		resolved, err := s.NodeMap.Canonical(nodeName)
		if err != nil {
			return nil, fmt.Errorf("kubescheduler: node %q: %w", nodeName, err)
		}
		targetNode = resolved
	}
	cards := make([]model.Card, 0)
	for _, card := range all {
		if card.Node == targetNode {
			cards = append(cards, card)
		}
	}
	if len(cards) == 0 {
		return nil, fmt.Errorf("kubescheduler: no cards for node %q", nodeName)
	}
	sort.Slice(cards, func(i, j int) bool { return cards[i].ID < cards[j].ID })
	return cards, nil
}

// AllCards implements ClusterCardSource. It returns every validated card in
// the configured snapshot source sorted by node then card id so topology
// analysis sees a complete deterministic inventory.
func (s SnapshotCardSource) AllCards() ([]model.Card, error) {
	all, err := s.loadAllCards()
	if err != nil {
		return nil, err
	}
	if len(all) == 0 {
		return nil, fmt.Errorf("kubescheduler: snapshot source has no cards")
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].Node != all[j].Node {
			return all[i].Node < all[j].Node
		}
		return all[i].ID < all[j].ID
	})
	return all, nil
}

func (s SnapshotCardSource) loadAllCards() ([]model.Card, error) {
	if (s.Path == "") == (s.Dir == "") {
		return nil, fmt.Errorf("kubescheduler: exactly one of snapshot path or directory must be set")
	}
	if s.MaxAgeMillis < 0 {
		return nil, fmt.Errorf("kubescheduler: max age must be >= 0")
	}
	paths, err := s.snapshotPaths()
	if err != nil {
		return nil, err
	}
	now := time.Now()
	if s.Now != nil {
		now = s.Now()
	}
	all := make([]model.Card, 0)
	seen := make(map[string]struct{})
	for _, path := range paths {
		loaded, _, err := telemetry.Load(path, now.UnixMilli(), s.MaxAgeMillis)
		if err != nil {
			return nil, fmt.Errorf("kubescheduler: snapshot %s: %w", path, err)
		}
		for _, card := range loaded {
			if _, duplicate := seen[card.ID]; duplicate {
				return nil, fmt.Errorf("kubescheduler: duplicate card id %q across snapshots", card.ID)
			}
			seen[card.ID] = struct{}{}
			if s.NodeMap != nil {
				resolved, err := s.NodeMap.Canonical(card.Node)
				if err != nil {
					return nil, fmt.Errorf("kubescheduler: card %q node: %w", card.ID, err)
				}
				card.Node = resolved
			}
			all = append(all, card)
		}
	}
	if len(all) == 0 {
		return nil, fmt.Errorf("kubescheduler: snapshot source has no cards")
	}
	if err := model.ValidateCardIdentities(all); err != nil {
		return nil, fmt.Errorf("kubescheduler: %w", err)
	}
	return all, nil
}

func (s SnapshotCardSource) snapshotPaths() ([]string, error) {
	if s.Path != "" {
		if _, err := os.Stat(s.Path); err != nil {
			return nil, fmt.Errorf("kubescheduler: snapshot %s: %w", s.Path, err)
		}
		return []string{s.Path}, nil
	}
	paths, err := filepath.Glob(filepath.Join(s.Dir, "*.json"))
	if err != nil {
		return nil, fmt.Errorf("kubescheduler: snapshot directory %s: %w", s.Dir, err)
	}
	if len(paths) == 0 {
		return nil, fmt.Errorf("kubescheduler: no snapshot files in %s", s.Dir)
	}
	sort.Strings(paths)
	return paths, nil
}
