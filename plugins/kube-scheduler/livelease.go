//go:build k8s

package kubescheduler

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

const defaultLeaseRefresh = time.Second

// LiveLeaseSource is the optional read-only visibility contract a remote
// AdmissionClient may implement so an adapter can hydrate pending/active leases
// created by another replica or before a restart. The admission client
// implementation serves it from GET /live-leases.
type LiveLeaseSource interface {
	LiveLeases(ctx context.Context, node string) ([]model.Lease, error)
}

type liveLeaseFetch struct {
	done        chan struct{}
	cancel      context.CancelFunc
	invalidated bool
	err         error
}

type liveLeaseCacheEntry struct {
	leases    []model.Lease
	fetchedAt time.Time
	valid     bool
	inFlight  *liveLeaseFetch
}

func cloneLeases(in []model.Lease) []model.Lease {
	if in == nil {
		return nil
	}
	out := make([]model.Lease, len(in))
	copy(out, in)
	return out
}

func validHydratedLease(l model.Lease, nodeName string) bool {
	if l.ID == "" || l.Placement.Node != nodeName || l.Placement.CardID == "" {
		return false
	}
	if l.State != model.LeasePending && l.State != model.LeaseActive {
		return false
	}
	if l.StartMillis < 0 || l.ActivationMillis < 0 || l.Slices < 0 || l.MemoryMiB < 0 {
		return false
	}
	if l.ActivationMillis > 0 && l.ActivationMillis < l.StartMillis {
		return false
	}
	return true
}

func sanitizeLiveLeases(in []model.Lease, nodeName string) []model.Lease {
	out := make([]model.Lease, 0, len(in))
	for _, l := range in {
		if validHydratedLease(l, nodeName) {
			out = append(out, l)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// invalidateHydration drops a node's cached live-lease view and bumps its
// generation so an in-flight refresh that started before a local transition
// cannot repopulate stale pending capacity.
func (p *Plugin) invalidateHydration(nodeName string) {
	if p == nil || !p.hydrateLeases || nodeName == "" {
		return
	}
	p.hydrationMu.Lock()
	if p.hydrationGeneration == nil {
		p.hydrationGeneration = make(map[string]uint64)
	}
	p.hydrationGeneration[nodeName]++
	var cancel context.CancelFunc
	if entry, ok := p.hydrationEntries[nodeName]; ok {
		if entry.inFlight != nil {
			entry.inFlight.invalidated = true
			cancel = entry.inFlight.cancel
		}
		delete(p.hydrationEntries, nodeName)
	}
	p.hydrationMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (p *Plugin) hydrationFresh(entry *liveLeaseCacheEntry, now time.Time, ttl time.Duration) bool {
	if entry == nil || !entry.valid {
		return false
	}
	if ttl <= 0 {
		ttl = defaultLeaseRefresh
	}
	if now.Before(entry.fetchedAt) {
		return false
	}
	return now.Sub(entry.fetchedAt) < ttl
}

func (p *Plugin) hydratedLeases(ctx context.Context, nodeName string) ([]model.Lease, error) {
	if !p.hydrateLeases {
		return nil, nil
	}
	ttl := p.leaseRefresh
	if ttl <= 0 {
		ttl = defaultLeaseRefresh
	}
	for {
		now := p.now()
		p.hydrationMu.Lock()
		if p.hydrationEntries == nil {
			p.hydrationEntries = make(map[string]*liveLeaseCacheEntry)
		}
		if p.hydrationGeneration == nil {
			p.hydrationGeneration = make(map[string]uint64)
		}
		entry := p.hydrationEntries[nodeName]
		if p.hydrationFresh(entry, now, ttl) {
			leases := cloneLeases(entry.leases)
			p.hydrationMu.Unlock()
			return leases, nil
		}
		if entry != nil && entry.inFlight != nil {
			call := entry.inFlight
			p.hydrationMu.Unlock()
			<-call.done
			if call.err != nil {
				if call.invalidated {
					// The refresh was canceled by a local lifecycle
					// invalidation, not by the source; retry against the
					// current generation instead of failing this call.
					continue
				}
				return nil, call.err
			}
			continue
		}
		if entry == nil {
			entry = &liveLeaseCacheEntry{}
			p.hydrationEntries[nodeName] = entry
		}
		parent := ctx
		if parent == nil {
			parent = context.Background()
		}
		timeout := p.remoteTimeout
		if timeout <= 0 {
			timeout = defaultRemoteLifecycleTimeout
		}
		fetchCtx, cancel := context.WithTimeout(parent, timeout)
		generation := p.hydrationGeneration[nodeName]
		call := &liveLeaseFetch{done: make(chan struct{}), cancel: cancel}
		entry.inFlight = call
		p.hydrationMu.Unlock()

		fetched, err := p.fetchLiveLeases(fetchCtx, nodeName)
		cancel()

		stored := false
		invalidated := false
		p.hydrationMu.Lock()
		if p.hydrationGeneration[nodeName] != generation || call.invalidated {
			invalidated = true
		}
		if err == nil && !invalidated {
			current := p.hydrationEntries[nodeName]
			if current == nil {
				current = &liveLeaseCacheEntry{}
				p.hydrationEntries[nodeName] = current
			}
			if current == entry {
				current.leases = cloneLeases(fetched)
				current.fetchedAt = p.now()
				current.valid = true
				stored = true
			}
		}
		call.err = err
		if entry.inFlight == call {
			entry.inFlight = nil
		}
		close(call.done)
		p.hydrationMu.Unlock()

		if err != nil {
			if invalidated {
				continue
			}
			return nil, err
		}
		if stored {
			return cloneLeases(fetched), nil
		}
		// The cache was invalidated or replaced while the refresh was in
		// flight; loop to consult the current generation instead of returning
		// a stale pre-transition snapshot.
	}
}

func (p *Plugin) fetchLiveLeases(ctx context.Context, nodeName string) ([]model.Lease, error) {
	switch {
	case p.admission != nil:
		source, ok := p.admission.(LiveLeaseSource)
		if !ok {
			return nil, fmt.Errorf("kubescheduler: admission client does not implement live lease hydration")
		}
		leases, err := source.LiveLeases(ctx, nodeName)
		if err != nil {
			return nil, fmt.Errorf("kubescheduler: refresh live leases for node %q: %w", nodeName, err)
		}
		return sanitizeLiveLeases(leases, nodeName), nil
	case p.direct != nil:
		snap, err := p.direct.store.Snapshot()
		if err != nil {
			p.direct.noteError(err)
			return nil, fmt.Errorf("kubescheduler: snapshot direct leases for node %q: %w", nodeName, err)
		}
		return sanitizeLiveLeases(snap.Leases, nodeName), nil
	default:
		return nil, fmt.Errorf("kubescheduler: live lease hydration requires admission or direct mode")
	}
}

type leaseSourceRank int

const (
	leaseSourceHydrated leaseSourceRank = iota + 1
	leaseSourceRemotePending
	leaseSourceLocal
)

type rankedLease struct {
	lease  model.Lease
	source leaseSourceRank
}

func leaseStateProgress(state model.LeaseState) int {
	switch state {
	case model.LeasePending:
		return 1
	case model.LeaseActive:
		return 2
	case model.LeaseReleased, model.LeaseExpired, model.LeaseFailed:
		return 3
	default:
		return 0
	}
}

func compareStrings(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	default:
		return 0
	}
}

func compareInt64s(a, b int64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	default:
		return 0
	}
}

func compareInts(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	default:
		return 0
	}
}

func compareBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case !a:
		return -1
	default:
		return 1
	}
}

// compareLeaseContent provides a total order for duplicate lease IDs so the
// merge result never depends on map iteration order.
func compareLeaseContent(a, b model.Lease) int {
	if c := compareStrings(a.Placement.CardID, b.Placement.CardID); c != 0 {
		return c
	}
	if c := compareStrings(a.Placement.Node, b.Placement.Node); c != 0 {
		return c
	}
	if c := compareInt64s(a.StartMillis, b.StartMillis); c != 0 {
		return c
	}
	if c := compareInt64s(a.LastActiveMillis, b.LastActiveMillis); c != 0 {
		return c
	}
	if c := compareInt64s(a.EndMillis, b.EndMillis); c != 0 {
		return c
	}
	if c := compareInts(a.Slices, b.Slices); c != 0 {
		return c
	}
	if c := compareInt64s(a.MemoryMiB, b.MemoryMiB); c != 0 {
		return c
	}
	if c := compareInts(a.Priority, b.Priority); c != 0 {
		return c
	}
	if c := compareInt64s(a.DeadlineMillis, b.DeadlineMillis); c != 0 {
		return c
	}
	if c := compareBool(a.Sensitive, b.Sensitive); c != 0 {
		return c
	}
	if c := compareStrings(a.PodID, b.PodID); c != 0 {
		return c
	}
	if c := compareStrings(a.Tenant, b.Tenant); c != 0 {
		return c
	}
	if c := compareStrings(a.CreateKind, b.CreateKind); c != 0 {
		return c
	}
	if c := compareStrings(a.RequestID, b.RequestID); c != 0 {
		return c
	}
	if c := compareStrings(a.Caller, b.Caller); c != 0 {
		return c
	}
	if c := compareStrings(a.LastTransition, b.LastTransition); c != 0 {
		return c
	}
	return compareStrings(a.LastTransitionRequestID, b.LastTransitionRequestID)
}

func preferRankedLease(candidate, existing rankedLease) bool {
	candidateProgress := leaseStateProgress(candidate.lease.State)
	existingProgress := leaseStateProgress(existing.lease.State)
	if candidateProgress != existingProgress {
		return candidateProgress > existingProgress
	}
	if candidate.source != existing.source {
		return candidate.source > existing.source
	}
	return compareLeaseContent(candidate.lease, existing.lease) > 0
}

// mergedLiveLeases combines process-local leases, this process's remote
// pending/active leases, and hydrated server/store leases into one deduplicated
// list keyed by lease ID. A more progressed state wins (terminal over active
// over pending), then process-local state over remotePending over hydrated, so
// the same lease is never subtracted twice and a stale hydrated pending entry
// cannot override a local activation or terminal transition.
func (p *Plugin) mergedLiveLeases(nodeName string, cardByID map[string]model.Card, hydrated []model.Lease) []model.Lease {
	merged := make(map[string]rankedLease)
	add := func(l model.Lease, source leaseSourceRank) {
		if l.ID == "" || l.Placement.Node != nodeName {
			return
		}
		candidate := rankedLease{lease: l, source: source}
		if existing, ok := merged[l.ID]; !ok || preferRankedLease(candidate, existing) {
			merged[l.ID] = candidate
		}
	}
	for _, l := range p.leases.List() {
		add(l, leaseSourceLocal)
	}
	for _, l := range p.remotePendingLeases() {
		add(l, leaseSourceRemotePending)
	}
	for _, l := range hydrated {
		if !validHydratedLease(l, nodeName) {
			continue
		}
		if _, ok := cardByID[l.Placement.CardID]; !ok {
			// Unknown-card hydrated entries are remote noise for this node's
			// current card view; ignore them instead of failing the node.
			continue
		}
		add(l, leaseSourceHydrated)
	}
	out := make([]model.Lease, 0, len(merged))
	for _, entry := range merged {
		out = append(out, entry.lease)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}
