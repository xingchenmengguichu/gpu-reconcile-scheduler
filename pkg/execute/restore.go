package execute

import (
	"fmt"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/directory"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/evaluate"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

// RestoreFromJournal rebuilds an executor from a saved lease journal and a
// fresh card snapshot, then runs reclaim before the process serves. It is the
// single-writer restart path documented in docs/architecture/persistence-ha.md:
//
//  1. open and validate the journal;
//  2. rebuild directory occupancy from every restored active/pending lease;
//  3. fail closed if a lease names a missing card or does not fit the fresh view;
//  4. expire leases idle for at least idleAfterMillis and return their capacity;
//  5. persist the post-reclaim journal so the next admission sees it.
//
// It does not provide leader election, distributed fencing, or a background
// reclaim controller. The caller must still run the measured gate for new
// admissions.
func RestoreFromJournal(journalPath string, cards []model.Card, nowMillis, idleAfterMillis int64) (*Executor, *lease.Store, []model.Lease, error) {
	if idleAfterMillis < 0 {
		return nil, nil, nil, fmt.Errorf("execute: idleAfterMillis must be >= 0")
	}
	store, err := lease.OpenStore(journalPath)
	if err != nil {
		return nil, nil, nil, err
	}
	dir, err := directory.NewChecked(cards)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("execute: invalid card snapshot: %w", err)
	}
	for _, l := range store.Manager().List() {
		if l.State != model.LeaseActive && l.State != model.LeasePending {
			continue
		}
		card, ok := dir.Card(l.Placement.CardID)
		if !ok {
			return nil, nil, nil, fmt.Errorf(
				"execute: restored lease %q references missing card %q",
				l.ID, l.Placement.CardID,
			)
		}
		if l.Placement.Node != "" && card.Node != "" && l.Placement.Node != card.Node {
			return nil, nil, nil, fmt.Errorf(
				"execute: restored lease %q node %q does not match card %q node %q",
				l.ID, l.Placement.Node, card.ID, card.Node,
			)
		}
		if l.Slices > card.SliceCount || l.MemoryMiB > card.MemoryMiB {
			return nil, nil, nil, fmt.Errorf(
				"execute: restored lease %q does not fit card %q (%d slices, %d MiB)",
				l.ID, card.ID, card.SliceCount, card.MemoryMiB,
			)
		}
		if !lease.OverlaysCardSnapshot(l, card.MeasuredAtMillis) {
			// The fresh snapshot already reflects an active lease that started
			// before the sample. Only verify its card exists and its request can
			// fit the card at all; subtracting it again would double-count.
			continue
		}
		pod := model.Pod{
			ID: l.PodID, Slices: l.Slices, MemoryMiB: l.MemoryMiB,
			Tenant: l.Tenant, Sensitive: l.Sensitive,
		}
		if _, ok := dir.TryBind(l.Placement.CardID, pod); !ok {
			return nil, nil, nil, fmt.Errorf(
				"execute: restored lease %q does not fit card %q (%d slices, %d MiB)",
				l.ID, card.ID, card.SliceCount, card.MemoryMiB,
			)
		}
	}
	exec := &Executor{
		Directory: dir,
		Leases:    store.Manager(),
		Recorder:  &evaluate.Recorder{},
	}
	var reclaimed []model.Lease
	if idleAfterMillis > 0 {
		reclaimed = exec.Reclaim(nowMillis, idleAfterMillis)
	}
	if err := store.Save(); err != nil {
		return nil, nil, nil, fmt.Errorf("execute: save post-reclaim journal: %w", err)
	}
	return exec, store, reclaimed, nil
}
