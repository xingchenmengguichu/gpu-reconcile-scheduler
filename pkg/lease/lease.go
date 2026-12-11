// Package lease owns the lifecycle of occupancy contracts.
package lease

import (
	"fmt"
	"sync"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

// Manager is an in-memory lease store.
type Manager struct {
	mu     sync.Mutex
	leases map[string]model.Lease
	seq    int
}

// New creates an empty lease manager.
func New() *Manager {
	return &Manager{leases: make(map[string]model.Lease)}
}

// Acquire creates an active lease for a pod.
func (m *Manager) Acquire(pod model.Pod, placement model.Placement, nowMS int64) model.Lease {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.seq++
	id := fmt.Sprintf("lease-%d", m.seq)
	l := model.Lease{
		ID:           id,
		PodID:        pod.ID,
		Placement:    placement,
		State:        model.LeaseActive,
		StartMS:      nowMS,
		LastActiveMS: nowMS,
		MemoryMiB:    pod.MemoryMiB,
		Slices:       pod.Slices,
		Tenant:       pod.Tenant,
	}
	m.leases[id] = l
	return l
}

// Release moves a lease to a terminal state.
func (m *Manager) Release(id string, state model.LeaseState, nowMS int64) (model.Lease, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.leases[id]
	if !ok {
		return model.Lease{}, false
	}
	l.State = state
	l.EndMS = nowMS
	m.leases[id] = l
	return l, true
}

// MarkActive records activity on a lease.
func (m *Manager) MarkActive(id string, nowMS int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if l, ok := m.leases[id]; ok {
		l.LastActiveMS = nowMS
		m.leases[id] = l
	}
}

// Reclaim returns active leases idle for at least idleAfterMS and moves them
// to the expired state.
func (m *Manager) Reclaim(nowMS, idleAfterMS int64) []model.Lease {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []model.Lease
	for id, l := range m.leases {
		if l.State != model.LeaseActive {
			continue
		}
		if nowMS-l.LastActiveMS < idleAfterMS {
			continue
		}
		l.State = model.LeaseExpired
		l.EndMS = nowMS
		m.leases[id] = l
		out = append(out, l)
	}
	return out
}

// Get returns a lease by ID.
func (m *Manager) Get(id string) (model.Lease, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.leases[id]
	return l, ok
}

// List returns all leases.
func (m *Manager) List() []model.Lease {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]model.Lease, 0, len(m.leases))
	for _, l := range m.leases {
		out = append(out, l)
	}
	return out
}
