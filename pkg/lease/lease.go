// Package lease owns the lifecycle of occupancy contracts.
package lease

import (
	"fmt"
	"sort"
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

// Acquire creates an active lease for a pod. The caller must already have
// reserved the placement in the directory.
func (m *Manager) Acquire(pod model.Pod, placement model.Placement, nowMillis int64) model.Lease {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.seq++
	id := fmt.Sprintf("lease-%d", m.seq)
	l := model.Lease{
		ID:               id,
		PodID:            pod.ID,
		Placement:        placement,
		State:            model.LeaseActive,
		StartMillis:      nowMillis,
		LastActiveMillis: nowMillis,
		MemoryMiB:        pod.MemoryMiB,
		Slices:           pod.Slices,
		Tenant:           pod.Tenant,
	}
	m.leases[id] = l
	return l
}

// Release moves an active or pending lease to a terminal state. It returns
// false for an unknown lease or a lease that is already terminal. It does not
// return capacity to the directory; the executor does that on completion,
// eviction, and reclaim.
func (m *Manager) Release(id string, state model.LeaseState, nowMillis int64) (model.Lease, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.leases[id]
	if !ok {
		return model.Lease{}, false
	}
	if l.State != model.LeaseActive && l.State != model.LeasePending {
		return l, false
	}
	l.State = state
	l.EndMillis = nowMillis
	m.leases[id] = l
	return l, true
}

// MarkActive records activity on a lease, which postpones idle reclaim.
func (m *Manager) MarkActive(id string, nowMillis int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if l, ok := m.leases[id]; ok {
		l.LastActiveMillis = nowMillis
		m.leases[id] = l
	}
}

// Reclaim returns active leases idle for at least idleAfterMillis and moves
// them to the expired state. The caller must return their capacity; the
// reference executor does this in Executor.Reclaim.
func (m *Manager) Reclaim(nowMillis, idleAfterMillis int64) []model.Lease {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []model.Lease
	for id, l := range m.leases {
		if l.State != model.LeaseActive {
			continue
		}
		if nowMillis-l.LastActiveMillis < idleAfterMillis {
			continue
		}
		l.State = model.LeaseExpired
		l.EndMillis = nowMillis
		m.leases[id] = l
		out = append(out, l)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Get returns a lease by ID.
func (m *Manager) Get(id string) (model.Lease, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.leases[id]
	return l, ok
}

// List returns all leases in unspecified order.
func (m *Manager) List() []model.Lease {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]model.Lease, 0, len(m.leases))
	for _, l := range m.leases {
		out = append(out, l)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}
