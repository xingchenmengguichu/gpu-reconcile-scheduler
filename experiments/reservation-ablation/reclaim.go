package main

import (
	"fmt"
	"sort"
	"sync"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

type memoryBackend struct {
	mu       sync.Mutex
	data     []byte
	revision int64
	exists   bool
}

func (backend *memoryBackend) Load() ([]byte, int64, bool, error) {
	backend.mu.Lock()
	defer backend.mu.Unlock()
	if !backend.exists {
		return nil, 0, false, nil
	}
	return append([]byte(nil), backend.data...), backend.revision, true, nil
}

func (backend *memoryBackend) CompareAndSwap(expectedModRevision int64, data []byte) (int64, error) {
	backend.mu.Lock()
	defer backend.mu.Unlock()
	if backend.exists && expectedModRevision != backend.revision {
		return 0, fmt.Errorf("reservation-ablation: backend revision %d, expected %d", backend.revision, expectedModRevision)
	}
	backend.data = append([]byte(nil), data...)
	backend.exists = true
	backend.revision++
	return backend.revision, nil
}

func (backend *memoryBackend) CheckWritable() error { return nil }

func (backend *memoryBackend) Term() uint64 { return 0 }

func runReclaimGrid() ([]reclaimRow, error) {
	rows := make([]reclaimRow, 0, len(reclaimIdleAfterMillis)*len(reclaimHeartbeatDelayLevelsMillis))
	for _, idleAfter := range reclaimIdleAfterMillis {
		for _, heartbeatDelay := range reclaimHeartbeatDelayLevelsMillis {
			row, err := runReclaimCell(idleAfter, heartbeatDelay)
			if err != nil {
				return nil, fmt.Errorf("reservation-ablation: reclaim cell idle=%d heartbeat=%d: %w", idleAfter, heartbeatDelay, err)
			}
			rows = append(rows, row)
		}
	}
	return rows, nil
}

func runReclaimCell(idleAfterMillis, heartbeatDelayMillis int64) (reclaimRow, error) {
	startMillis := int64(1_000_000)
	backend := &memoryBackend{}
	store, err := lease.OpenStoreWithBackend(backend)
	if err != nil {
		return reclaimRow{}, err
	}
	newCard := func(id string) model.Card {
		return model.Card{ID: id, Node: "node-a", SliceCount: 4, MemoryMiB: 8_192}
	}
	legacyCard := newCard("card-legacy")
	legacyPod := model.Pod{ID: "ns/legacy", Slices: 1, MemoryMiB: 1_024, DurationMillis: 10_000}
	legacyLease, _, err := store.AdmitWithOptions(legacyPod, model.Placement{Node: "node-a", CardID: "card-legacy"}, legacyCard, startMillis, lease.CreateOptions{RequestID: "legacy"})
	if err != nil {
		return reclaimRow{}, fmt.Errorf("create legacy lease: %w", err)
	}
	exactCard := newCard("card-exact")
	exactPod := model.Pod{ID: "ns/exact", Slices: 1, MemoryMiB: 1_024, DurationMillis: 10_000}
	exactLease, _, err := store.AdmitWithOptions(exactPod, model.Placement{Node: "node-a", CardID: "card-exact"}, exactCard, startMillis, lease.CreateOptions{
		RequestID: "exact", DeviceID: "node-a/gpu-0", Source: "dra",
		ClaimID: "default/claim-exact", AllocationID: "alloc-exact",
	})
	if err != nil {
		return reclaimRow{}, fmt.Errorf("create exact-device lease: %w", err)
	}
	if _, _, err := store.BindWithOptions(exactLease.ID, startMillis, lease.BindOptions{ClaimUID: "uid-claim-exact", RequestID: "bind-exact"}); err != nil {
		return reclaimRow{}, fmt.Errorf("bind exact-device lease: %w", err)
	}
	reservedCard := newCard("card-reserved")
	reservedPod := model.Pod{ID: "ns/reserved", Slices: 1, MemoryMiB: 1_024, DurationMillis: 60_000}
	reservedLease, _, err := store.ReserveWithOptions(reservedPod, model.Placement{Node: "node-a", CardID: "card-reserved"}, reservedCard, startMillis, lease.CreateOptions{
		RequestID: "reserved", DeviceID: "node-a/gpu-1", Source: "reservation",
		ClaimID: "default/claim-reserved", AllocationID: "alloc-reserved",
		ScheduledStartMillis: startMillis + 60_000, ScheduledEndMillis: startMillis + 120_000,
	})
	if err != nil {
		return reclaimRow{}, fmt.Errorf("create pending preallocated lease: %w", err)
	}
	if _, _, err := store.BindWithOptions(reservedLease.ID, startMillis, lease.BindOptions{ClaimUID: "uid-claim-reserved", RequestID: "bind-reserved"}); err != nil {
		return reclaimRow{}, fmt.Errorf("bind pending preallocated lease: %w", err)
	}

	type reclaimEvent struct {
		atMillis  int64
		order     int
		kind      string
		probeName string
	}
	heartbeatAt := startMillis + heartbeatDelayMillis
	firstProbeAt := startMillis + idleAfterMillis
	secondProbeAt := heartbeatAt + idleAfterMillis
	events := []reclaimEvent{
		{atMillis: heartbeatAt, order: 0, kind: "heartbeat"},
		{atMillis: firstProbeAt, order: 1, kind: "probe", probeName: "first"},
	}
	if secondProbeAt != firstProbeAt {
		events = append(events, reclaimEvent{atMillis: secondProbeAt, order: 1, kind: "probe", probeName: "second"})
	}
	sort.SliceStable(events, func(left, right int) bool {
		if events[left].atMillis != events[right].atMillis {
			return events[left].atMillis < events[right].atMillis
		}
		return events[left].order < events[right].order
	})

	leaseIDs := []string{legacyLease.ID, exactLease.ID, reservedLease.ID}
	isLive := func(id string) bool {
		current, ok := store.Manager().Get(id)
		return ok && (current.State == model.LeasePending || current.State == model.LeaseActive)
	}
	result := reclaimRow{
		idleAfterMillis: idleAfterMillis, heartbeatDelayMillis: heartbeatDelayMillis,
		legacyReclaimProbe: "never",
	}
	lastHeartbeatAt := startMillis
	for _, event := range events {
		switch event.kind {
		case "heartbeat":
			for _, id := range leaseIDs {
				if !isLive(id) {
					continue
				}
				if _, err := store.MarkActive(id, event.atMillis); err != nil {
					return reclaimRow{}, fmt.Errorf("heartbeat %q at %d: %w", id, event.atMillis, err)
				}
			}
			lastHeartbeatAt = event.atMillis
		case "probe":
			expired, err := store.Reclaim(event.atMillis, idleAfterMillis)
			if err != nil {
				return reclaimRow{}, fmt.Errorf("reclaim probe at %d: %w", event.atMillis, err)
			}
			for _, expiredLease := range expired {
				switch expiredLease.ID {
				case legacyLease.ID:
					if result.legacyReclaimed == 0 {
						result.legacyReclaimed = 1
						result.legacyReclaimProbe = event.probeName
						result.legacyReclaimElapsedMillis = event.atMillis - startMillis
						result.legacyReclaimLatencyMillis = event.atMillis - lastHeartbeatAt
					}
				case exactLease.ID:
					result.exactDevicePrematureReclaims++
				case reservedLease.ID:
					result.preallocatedPrematureReclaims++
				}
			}
		}
	}
	if !isLive(exactLease.ID) && result.exactDevicePrematureReclaims == 0 {
		result.exactDevicePrematureReclaims++
	}
	if !isLive(reservedLease.ID) && result.preallocatedPrematureReclaims == 0 {
		result.preallocatedPrematureReclaims++
	}
	result.protectedPrematureReclaims = result.exactDevicePrematureReclaims + result.preallocatedPrematureReclaims
	if result.protectedPrematureReclaims == 0 {
		result.verdict = "pass"
	} else {
		result.verdict = "fail"
	}
	return result, nil
}
