// Package dra implements the allocation core a Dynamic Resource Allocation
// (DRA) driver can call. It models ResourceSlices, devices, claims, pool
// generations, in-use protection, ready delay, and deterministic placement.
//
// It is not a kubelet DRA driver: it does not register with kubelet, publish
// ResourceSlices through the Kubernetes API, prepare CDI devices, or run in a
// cluster. A real driver would wrap this core and add those integration layers.
// The package is dependency-free and the fake Driver is for tests.
package dra

import (
	"fmt"
	"sort"
	"sync"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

// ClaimState is the lifecycle of a claim in this core.
type ClaimState string

const (
	// ClaimAllocated means a device is reserved for the claim.
	ClaimAllocated ClaimState = "allocated"
	// ClaimReleased means the claim released its device.
	ClaimReleased ClaimState = "released"
	// ClaimStale means the pool generation changed under the claim.
	ClaimStale ClaimState = "stale"
)

// Device is one allocatable DRA device (a card or a partition). Card carries
// the node and capacity; ID is the device identity and must be globally unique.
// A device published without a PartitionID owns its whole card; repeated
// Card.ID entries are accepted only for distinct partitioned devices with
// matching card identity.
type Device struct {
	ID string
	// PartitionID optionally names a partition or MIG-style instance within the
	// card identified by Card.ID. It is metadata for exact leasing and CDI
	// attributes; the synthetic allocator still enforces device exclusivity by
	// device ID.
	PartitionID   string
	Card          model.Card
	Healthy       bool
	ReadyAtMillis int64
	ClaimUID      string
}

// Pool is one ResourceSlice publication. A generation change invalidates the
// claims that were allocated against the previous generation.
type Pool struct {
	ID         string
	Node       string
	Generation int64
	Devices    []Device
}

// Claim is a request for one device. Node is the scheduler's node choice; this
// core does not choose a node. DeviceID is the allocator-local device ID and
// PoolID its pool; Generation pins the pool generation for exact allocations.
// A pinned Allocate requires all three pin fields and the current generation.
type Claim struct {
	UID        string
	PodUID     string
	Node       string
	Slices     int
	MemoryMiB  int64
	DeviceID   string
	PoolID     string
	Generation int64
	State      ClaimState
}

// Protector reports whether an external ledger already holds a device. The
// allocator treats a device as in use when either the device has a claim UID or
// the protector reports it. A nil protector is a no-op.
type Protector interface {
	InUse(deviceID string) bool
}

// NopProtector reports every device as free.
type NopProtector struct{}

// InUse implements Protector.
func (NopProtector) InUse(string) bool { return false }

// Allocator is a concurrency-safe in-memory DRA allocation core.
type Allocator struct {
	mu        sync.Mutex
	lifecycle sync.Mutex
	pools     map[string]Pool
	claims    map[string]Claim
	protector Protector
}

// LockLifecycle acquires the allocator's node-lifecycle mutex and returns the
// unlock function. Multi-step prepare/release flows hold it across capacity
// lookup, Allocate, CDI generation, and prepared-state persistence, while
// Publisher.Publish/Refresh hold it across configuration/state checks and any
// pool generation bump. This prevents a prepare from allocating at generation
// N and a concurrent refresh from replacing the pool at N+1 and making the
// device reusable before the prepared state is recorded. It is independent of
// the short-lived a.mu that protects individual allocator operations.
func (a *Allocator) LockLifecycle() func() {
	a.lifecycle.Lock()
	return a.lifecycle.Unlock
}

// TryLockLifecycle attempts to acquire the lifecycle mutex without blocking.
// On success it returns the unlock function and true.
func (a *Allocator) TryLockLifecycle() (func(), bool) {
	if !a.lifecycle.TryLock() {
		return nil, false
	}
	return a.lifecycle.Unlock, true
}

// New creates an allocator from initial pools. Pools, devices, and claim
// ownership are validated before the allocator is returned.
func New(pools []Pool, protector Protector) (*Allocator, error) {
	if protector == nil {
		protector = NopProtector{}
	}
	a := &Allocator{
		pools:     make(map[string]Pool, len(pools)),
		claims:    make(map[string]Claim),
		protector: protector,
	}
	for _, pool := range pools {
		if err := a.addPool(pool); err != nil {
			return nil, err
		}
	}
	return a, nil
}

// SetProtector replaces the external in-use view used by subsequent
// allocations. A nil protector restores the no-op protector. It is intended for
// controllers that refresh a live-lease snapshot before allocation.
func (a *Allocator) SetProtector(protector Protector) {
	if protector == nil {
		protector = NopProtector{}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.protector = protector
}

func (a *Allocator) addPool(pool Pool) error {
	if pool.ID == "" {
		return fmt.Errorf("dra: pool has no ID")
	}
	if pool.Node == "" {
		return fmt.Errorf("dra: pool %q has no node", pool.ID)
	}
	if pool.Generation < 0 {
		return fmt.Errorf("dra: pool %q has a negative generation", pool.ID)
	}
	if _, exists := a.pools[pool.ID]; exists {
		return fmt.Errorf("dra: duplicate pool %q", pool.ID)
	}
	normalized, err := normalizePool(pool, a.pools)
	if err != nil {
		return err
	}
	a.pools[pool.ID] = normalized
	return nil
}

func normalizePool(pool Pool, existing map[string]Pool) (Pool, error) {
	seen := make(map[string]struct{}, len(pool.Devices))
	normalized := Pool{ID: pool.ID, Node: pool.Node, Generation: pool.Generation, Devices: make([]Device, len(pool.Devices))}
	for i, device := range pool.Devices {
		if device.ID == "" {
			return Pool{}, fmt.Errorf("dra: pool %q has a device without an ID", pool.ID)
		}
		if _, duplicate := seen[device.ID]; duplicate {
			return Pool{}, fmt.Errorf("dra: pool %q has duplicate device %q", pool.ID, device.ID)
		}
		seen[device.ID] = struct{}{}
		for _, other := range existing {
			for _, otherDevice := range other.Devices {
				if otherDevice.ID == device.ID {
					return Pool{}, fmt.Errorf("dra: device %q appears in pools %q and %q", device.ID, other.ID, pool.ID)
				}
			}
		}
		if device.ClaimUID != "" {
			return Pool{}, fmt.Errorf("dra: device %q is published with a claim", device.ID)
		}
		if device.Card.MemoryMiB <= 0 || device.Card.SliceCount < 0 {
			return Pool{}, fmt.Errorf("dra: device %q has an invalid capacity", device.ID)
		}
		if device.Card.Node != "" && device.Card.Node != pool.Node {
			return Pool{}, fmt.Errorf("dra: device %q card node %q does not match pool %q node %q", device.ID, device.Card.Node, pool.ID, pool.Node)
		}
		device.Card.Node = pool.Node
		if device.Card.ID == "" {
			device.Card.ID = pool.ID + "/" + device.ID
		}
		if err := validateCardForm(device.Card.Form); err != nil {
			return Pool{}, fmt.Errorf("dra: device %q: %w", device.ID, err)
		}
		if err := model.ValidateCardIdentity(device.Card); err != nil {
			return Pool{}, fmt.Errorf("dra: device %q: %w", device.ID, err)
		}
		normalized.Devices[i] = device
	}
	sort.Slice(normalized.Devices, func(i, j int) bool { return normalized.Devices[i].ID < normalized.Devices[j].ID })
	// Card identity is shared across pools: canonical card IDs and UUIDs are
	// globally unique, while PCI addresses are unique per node. Validate the
	// new pool together with existing pools so a replacement cannot introduce
	// an alias or a conflicting identity.
	existingIDs := make([]string, 0, len(existing))
	for id := range existing {
		existingIDs = append(existingIDs, id)
	}
	sort.Strings(existingIDs)
	devices := make([]Device, 0)
	for _, id := range existingIDs {
		devices = append(devices, existing[id].Devices...)
	}
	devices = append(devices, normalized.Devices...)
	if err := validateDeviceCardIdentities(devices); err != nil {
		return Pool{}, fmt.Errorf("dra: pool %q: %w", pool.ID, err)
	}
	return normalized, nil
}

// Allocate reserves one device for the claim. It is idempotent for an
// identical allocated claim. A released claim UID may be allocated again
// (re-prepare after unprepare), overwriting the released record. A stale
// claim can be released with Release and then reallocated, or replaced
// directly by a complete pinned allocation at a newer generation; a stale
// claim otherwise keeps returning a stale error instead of silently moving
// devices, and continues to block its device ID from other claims until it is
// released or replaced.
//
// A claim that pins DeviceID, PoolID, and Generation — the shape a driver
// receives from the scheduler's AllocationResult — is validated against that
// exact device instead of running deterministic selection. The pin must name
// an existing pool at that generation, and the device must be healthy, ready,
// unclaimed, and unprotected.
func (a *Allocator) Allocate(claim Claim, nowMillis int64) (Claim, error) {
	if claim.UID == "" {
		return Claim{}, fmt.Errorf("dra: claim has no UID")
	}
	if claim.Node == "" {
		return Claim{}, fmt.Errorf("dra: claim %q has no node", claim.UID)
	}
	if claim.Slices < 0 || claim.MemoryMiB < 0 {
		return Claim{}, fmt.Errorf("dra: claim %q has a negative request", claim.UID)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if existing, ok := a.claims[claim.UID]; ok {
		switch existing.State {
		case ClaimAllocated:
			if existing.Node != claim.Node || existing.Slices != claim.Slices || existing.MemoryMiB != claim.MemoryMiB {
				return Claim{}, fmt.Errorf("dra: claim %q was allocated with a different request", claim.UID)
			}
			if existing.PodUID != claim.PodUID {
				return Claim{}, fmt.Errorf("dra: claim %q was allocated for pod %q, not %q", claim.UID, existing.PodUID, claim.PodUID)
			}
			if (claim.DeviceID != "" || claim.PoolID != "") && (existing.DeviceID != claim.DeviceID || existing.PoolID != claim.PoolID) {
				return Claim{}, fmt.Errorf("dra: claim %q was allocated on device %q in pool %q", claim.UID, existing.DeviceID, existing.PoolID)
			}
			if claim.Generation != 0 && existing.Generation != claim.Generation {
				return Claim{}, fmt.Errorf("dra: claim %q was allocated at generation %d, not %d", claim.UID, existing.Generation, claim.Generation)
			}
			return existing, nil
		case ClaimStale:
			// A fresh complete pin at a newer generation may replace a stale
			// claim after a pool replacement; the pinned path still validates
			// the active generation, health, readiness, exclusivity, and
			// external protection before overwriting the record.
			if claim.DeviceID != "" && claim.PoolID != "" && claim.Generation > existing.Generation {
				return a.allocatePinned(claim, nowMillis)
			}
			return Claim{}, fmt.Errorf("dra: claim %q is already %s", claim.UID, existing.State)
		case ClaimReleased:
			// Released claims are terminal records but may be overwritten by a
			// fresh re-prepare for the same claim UID. Fall through to a new
			// allocation below; the old device was already returned to its pool.
		default:
			return Claim{}, fmt.Errorf("dra: claim %q is already %s", claim.UID, existing.State)
		}
	}
	if claim.DeviceID != "" || claim.PoolID != "" || claim.Generation != 0 {
		return a.allocatePinned(claim, nowMillis)
	}

	staleOwners := a.staleDeviceOwners(claim.UID)
	type candidate struct {
		pool   string
		device Device
	}
	var candidates []candidate
	for poolID, pool := range a.pools {
		if pool.Node != claim.Node {
			continue
		}
		for _, device := range pool.Devices {
			if !device.Healthy || device.ClaimUID != "" || device.ReadyAtMillis > nowMillis {
				continue
			}
			if _, blocked := staleOwners[device.ID]; blocked {
				continue
			}
			if a.protector.InUse(device.ID) {
				continue
			}
			if device.Card.MemoryMiB < claim.MemoryMiB || device.Card.SliceCount < claim.Slices {
				continue
			}
			candidates = append(candidates, candidate{pool: poolID, device: device})
		}
	}
	if len(candidates) == 0 {
		return Claim{}, fmt.Errorf("dra: no device on node %q satisfies %d slices and %d MiB", claim.Node, claim.Slices, claim.MemoryMiB)
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].device.ID != candidates[j].device.ID {
			return candidates[i].device.ID < candidates[j].device.ID
		}
		return candidates[i].pool < candidates[j].pool
	})
	chosen := candidates[0]
	pool := a.pools[chosen.pool]
	for i := range pool.Devices {
		if pool.Devices[i].ID == chosen.device.ID {
			pool.Devices[i].ClaimUID = claim.UID
			break
		}
	}
	a.pools[chosen.pool] = pool
	claim.DeviceID = chosen.device.ID
	claim.PoolID = chosen.pool
	claim.Generation = pool.Generation
	claim.State = ClaimAllocated
	a.claims[claim.UID] = claim
	return claim, nil
}

// allocatePinned validates the caller's device choice. Every condition that
// deterministic selection checks applies: identity, health, readiness, claim
// exclusivity, external protection, and capacity.
func (a *Allocator) allocatePinned(claim Claim, nowMillis int64) (Claim, error) {
	if claim.DeviceID == "" || claim.PoolID == "" || claim.Generation <= 0 {
		return Claim{}, fmt.Errorf("dra: claim %q pins an allocation with an incomplete identity: device %q pool %q generation %d", claim.UID, claim.DeviceID, claim.PoolID, claim.Generation)
	}
	pool, ok := a.pools[claim.PoolID]
	if !ok {
		return Claim{}, fmt.Errorf("dra: claim %q pins unknown pool %q", claim.UID, claim.PoolID)
	}
	if pool.Node != claim.Node {
		return Claim{}, fmt.Errorf("dra: claim %q pins pool %q on node %q, not %q", claim.UID, claim.PoolID, pool.Node, claim.Node)
	}
	if pool.Generation != claim.Generation {
		return Claim{}, fmt.Errorf("dra: claim %q pins pool %q generation %d, which is stale at generation %d", claim.UID, claim.PoolID, claim.Generation, pool.Generation)
	}
	index := -1
	for i := range pool.Devices {
		if pool.Devices[i].ID == claim.DeviceID {
			index = i
			break
		}
	}
	if index < 0 {
		return Claim{}, fmt.Errorf("dra: pool %q has no device %q", claim.PoolID, claim.DeviceID)
	}
	device := pool.Devices[index]
	if !device.Healthy {
		return Claim{}, fmt.Errorf("dra: device %q is unhealthy", device.ID)
	}
	if device.ReadyAtMillis > nowMillis {
		return Claim{}, fmt.Errorf("dra: device %q is not ready until %d", device.ID, device.ReadyAtMillis)
	}
	if device.ClaimUID != "" {
		return Claim{}, fmt.Errorf("dra: device %q is already claimed by %q", device.ID, device.ClaimUID)
	}
	if owner, blocked := a.staleDeviceOwners(claim.UID)[claim.DeviceID]; blocked {
		return Claim{}, fmt.Errorf("dra: device %q is already claimed by stale claim %q", device.ID, owner)
	}
	if a.protector.InUse(device.ID) {
		return Claim{}, fmt.Errorf("dra: device %q is protected by an external holder", device.ID)
	}
	if device.Card.SliceCount < claim.Slices || device.Card.MemoryMiB < claim.MemoryMiB {
		return Claim{}, fmt.Errorf("dra: device %q cannot satisfy %d slices and %d MiB", device.ID, claim.Slices, claim.MemoryMiB)
	}
	pool.Devices[index].ClaimUID = claim.UID
	a.pools[claim.PoolID] = pool
	claim.State = ClaimAllocated
	a.claims[claim.UID] = claim
	return claim, nil
}

// staleDeviceOwners maps each device ID still occupied by a stale claim to its
// lexicographically smallest owner UID, ignoring exceptUID. ReplacePool
// normalizes the new pool without claim ownership markers, so stale claims
// keep blocking the device they were allocated on until Release or a same-claim
// re-prepare replaces the record. Device IDs are globally unique device
// identities in this core, so occupancy is keyed by DeviceID. The caller must
// hold a.mu.
func (a *Allocator) staleDeviceOwners(exceptUID string) map[string]string {
	owners := make(map[string]string)
	for uid, claim := range a.claims {
		if uid == exceptUID || claim.State != ClaimStale || claim.DeviceID == "" {
			continue
		}
		if owner, exists := owners[claim.DeviceID]; !exists || uid < owner {
			owners[claim.DeviceID] = uid
		}
	}
	return owners
}

// Release frees the claim's device. Allocated and stale claims are released;
// a stale claim has no live device in the active pool after its pool was
// replaced, but it still blocks reuse of its device ID until released.
// Release clears that stale reservation, returns the device to allocation, and
// allows the claim UID to be cleaned up or re-prepared. It returns false for an
// unknown or already-released claim; the state is left unchanged.
func (a *Allocator) Release(claimUID string) (Claim, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	claim, ok := a.claims[claimUID]
	if !ok || (claim.State != ClaimAllocated && claim.State != ClaimStale) {
		return claim, false
	}
	if pool, ok := a.pools[claim.PoolID]; ok {
		for i := range pool.Devices {
			if pool.Devices[i].ID == claim.DeviceID && pool.Devices[i].ClaimUID == claim.UID {
				pool.Devices[i].ClaimUID = ""
				a.pools[claim.PoolID] = pool
				break
			}
		}
	}
	claim.State = ClaimReleased
	a.claims[claimUID] = claim
	return claim, true
}

// ReplacePool publishes a new generation for an existing pool and returns the
// claims that referenced the old generation. Those claims become stale and must
// be unprepared by the caller; they continue to block their device IDs from
// other allocations until released or replaced by a same-claim re-pin.
func (a *Allocator) ReplacePool(poolID string, pool Pool) ([]Claim, error) {
	if pool.ID != "" && pool.ID != poolID {
		return nil, fmt.Errorf("dra: pool ID %q does not match %q", pool.ID, poolID)
	}
	pool.ID = poolID
	if poolID == "" {
		return nil, fmt.Errorf("dra: pool has no ID")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	current, ok := a.pools[poolID]
	if !ok {
		return nil, fmt.Errorf("dra: unknown pool %q", poolID)
	}
	if pool.Node == "" {
		pool.Node = current.Node
	}
	if pool.Node != current.Node {
		return nil, fmt.Errorf("dra: pool %q belongs to node %q, not %q", poolID, current.Node, pool.Node)
	}
	if pool.Generation <= current.Generation {
		return nil, fmt.Errorf("dra: pool %q generation %d is not newer than %d", poolID, pool.Generation, current.Generation)
	}
	others := make(map[string]Pool, len(a.pools)-1)
	for id, other := range a.pools {
		if id != poolID {
			others[id] = other
		}
	}
	normalized, err := normalizePool(pool, others)
	if err != nil {
		return nil, err
	}
	var stale []Claim
	for uid, claim := range a.claims {
		if claim.State != ClaimAllocated || claim.PoolID != poolID {
			continue
		}
		claim.State = ClaimStale
		a.claims[uid] = claim
		stale = append(stale, claim)
	}
	sort.Slice(stale, func(i, j int) bool { return stale[i].UID < stale[j].UID })
	a.pools[poolID] = normalized
	return stale, nil
}

// Get returns a claim by UID.
func (a *Allocator) Get(claimUID string) (Claim, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	claim, ok := a.claims[claimUID]
	return claim, ok
}

// Pool returns a copy of one pool by ID.
func (a *Allocator) Pool(poolID string) (Pool, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	pool, ok := a.pools[poolID]
	if !ok {
		return Pool{}, false
	}
	copied := pool
	copied.Devices = append([]Device(nil), pool.Devices...)
	return copied, true
}

// Pools returns a sorted copy of the published pools.
func (a *Allocator) Pools() []Pool {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]Pool, 0, len(a.pools))
	for _, pool := range a.pools {
		copied := pool
		copied.Devices = append([]Device(nil), pool.Devices...)
		out = append(out, copied)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Claims returns a sorted copy of the claims.
func (a *Allocator) Claims() []Claim {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]Claim, 0, len(a.claims))
	for _, claim := range a.claims {
		out = append(out, claim)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UID < out[j].UID })
	return out
}

// Validate checks the invariants a driver should assert after a restore or a
// pool replacement: capacity bounds, device/claim ownership consistency, and
// allocated claims matching their pool generation and backing device. It
// returns sorted violation strings; an empty result is clean.
func (a *Allocator) Validate() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	var violations []string
	deviceOwner := make(map[string]string)
	for poolID, pool := range a.pools {
		for _, device := range pool.Devices {
			if device.Card.MemoryMiB <= 0 || device.Card.SliceCount < 0 {
				violations = append(violations, fmt.Sprintf("device %q has an invalid capacity", device.ID))
			}
			if device.ClaimUID == "" {
				continue
			}
			if owner, duplicate := deviceOwner[device.ID]; duplicate {
				violations = append(violations, fmt.Sprintf("device %q is claimed by %q and %q", device.ID, owner, device.ClaimUID))
			}
			deviceOwner[device.ID] = device.ClaimUID
			claim, ok := a.claims[device.ClaimUID]
			if !ok {
				violations = append(violations, fmt.Sprintf("device %q references unknown claim %q", device.ID, device.ClaimUID))
				continue
			}
			if claim.State != ClaimAllocated {
				violations = append(violations, fmt.Sprintf("device %q is held by non-allocated claim %q", device.ID, claim.UID))
			}
			if claim.PoolID != poolID || claim.DeviceID != device.ID || claim.Generation != pool.Generation {
				violations = append(violations, fmt.Sprintf("claim %q does not match device %q generation %d", claim.UID, device.ID, pool.Generation))
			}
		}
	}
	for uid, claim := range a.claims {
		if claim.State != ClaimAllocated {
			continue
		}
		pool, ok := a.pools[claim.PoolID]
		if !ok {
			violations = append(violations, fmt.Sprintf("claim %q references unknown pool %q", uid, claim.PoolID))
			continue
		}
		if pool.Generation != claim.Generation {
			violations = append(violations, fmt.Sprintf("claim %q generation %d is stale for pool %q generation %d", uid, claim.Generation, claim.PoolID, pool.Generation))
		}
		found := false
		for _, device := range pool.Devices {
			if device.ID == claim.DeviceID && device.ClaimUID == uid {
				found = true
				break
			}
		}
		if !found {
			violations = append(violations, fmt.Sprintf("claim %q is not backed by device %q", uid, claim.DeviceID))
		}
	}
	sort.Strings(violations)
	return violations
}

// Driver is a fake DRA node lifecycle over the allocator. A real driver would
// call the same core from NodePrepareResources and NodeUnprepareResources.
type Driver struct {
	mu        sync.Mutex
	allocator *Allocator
	prepared  map[string]Claim
}

// NewDriver creates a fake driver over an allocator.
func NewDriver(allocator *Allocator) *Driver {
	return &Driver{allocator: allocator, prepared: make(map[string]Claim)}
}

// NodePrepareResources allocates the claim once and records it as prepared.
func (d *Driver) NodePrepareResources(claim Claim, nowMillis int64) (Claim, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, ok := d.prepared[claim.UID]; ok {
		// Revalidate replays against the allocator so changed identity, pins,
		// generation, or pool replacement cannot silently reuse prepared state.
		allocated, err := d.allocator.Allocate(claim, nowMillis)
		if err != nil {
			return Claim{}, err
		}
		d.prepared[claim.UID] = allocated
		return allocated, nil
	}
	allocated, err := d.allocator.Allocate(claim, nowMillis)
	if err != nil {
		return Claim{}, err
	}
	d.prepared[claim.UID] = allocated
	return allocated, nil
}

// NodeUnprepareResources releases the claim. An unknown claim is a no-op, which
// matches the kubelet's retry behavior.
func (d *Driver) NodeUnprepareResources(claimUID string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, ok := d.prepared[claimUID]; !ok {
		return nil
	}
	delete(d.prepared, claimUID)
	d.allocator.Release(claimUID)
	return nil
}

// Prepared returns a prepared claim.
func (d *Driver) Prepared(claimUID string) (Claim, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	claim, ok := d.prepared[claimUID]
	return claim, ok
}
