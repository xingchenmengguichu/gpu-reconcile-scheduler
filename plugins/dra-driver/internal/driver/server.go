// Package driver implements a kubelet Dynamic Resource Allocation plugin
// over the repository's allocation core (pkg/dra): it registers with the
// kubelet plugin manager, validates scheduler allocations against the local
// core, publishes one ResourceSlice for its node, and prepares per-claim CDI
// spec files.
//
// The gRPC surface is exactly the two kubelet-facing services a DRA driver
// serves: dra.v1.DRAPlugin (NodePrepareResources,
// NodeUnprepareResources) and pluginregistration.Registration (GetInfo,
// NotifyRegistrationStatus). Both are served on one socket; kubelet reuses
// the registration socket for the plugin API when PluginInfo.Endpoint is
// empty, which is the layout this driver uses.
package driver

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/dra"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	resourceapi "k8s.io/api/resource/v1"
	drapb "k8s.io/kubelet/pkg/apis/dra/v1"
)

// ClaimGetter fetches a ResourceClaim by namespace and name. It is the only
// API-server access the prepare path needs.
type ClaimGetter func(ctx context.Context, namespace, name string) (*resourceapi.ResourceClaim, error)

// Server is the kubelet-facing DRA plugin. It wraps one allocation core, one
// CDI writer, and one optional state store, and is safe for concurrent gRPC
// calls.
type Server struct {
	drapb.UnimplementedDRAPluginServer

	// mu serializes prepare, unprepare, and recovery. Kubelet can retry the
	// same claim concurrently; without serialization two callers can both see
	// an unclaimed device or write partial state and CDI files in different
	// orders.
	mu sync.Mutex

	driverName              string
	nodeName                string
	allocator               *dra.Allocator
	cdi                     *CDIWriter
	state                   *StateStore
	getClaim                ClaimGetter
	leaseClient             DeviceLeaseClient
	leaseTenant             string
	requireTerminalEvidence bool
	leaseAttempt            uint64
	claimLeases             map[string][]leaseRef
	// quarantine blocks new prepare work on devices whose old prepared state
	// could not be verified. A device is only released after kubelet calls
	// unprepare for the quarantined claim or an operator resolves state.
	quarantinedClaims  map[string]string
	quarantinedDevices map[string]string
	log                *slog.Logger
	// testAfterAllocate, when non-nil, runs after the per-claim allocations
	// succeed and before CDI/state persistence while the lifecycle lock is
	// held. Tests use it to coordinate deterministic Refresh interleavings.
	testAfterAllocate func()
}

// NewServer creates a plugin server over an allocator. The state store may be
// nil, which disables persistence.
func NewServer(driverName, nodeName string, allocator *dra.Allocator, cdi *CDIWriter, state *StateStore, getClaim ClaimGetter, log *slog.Logger) (*Server, error) {
	if driverName == "" || nodeName == "" {
		return nil, fmt.Errorf("driver: driver name and node name are required")
	}
	if allocator == nil || cdi == nil {
		return nil, fmt.Errorf("driver: allocator and CDI writer are required")
	}
	if log == nil {
		log = slog.Default()
	}
	return &Server{
		driverName:         driverName,
		nodeName:           nodeName,
		allocator:          allocator,
		cdi:                cdi,
		state:              state,
		getClaim:           getClaim,
		claimLeases:        make(map[string][]leaseRef),
		quarantinedClaims:  make(map[string]string),
		quarantinedDevices: make(map[string]string),
		log:                log,
	}, nil
}

// NodePrepareResources implements the kubelet DRA plugin API. Failures are
// reported per claim in the response; kubelet retries claims with an error.
func (s *Server) NodePrepareResources(ctx context.Context, req *drapb.NodePrepareResourcesRequest) (*drapb.NodePrepareResourcesResponse, error) {
	unlock := s.allocator.LockLifecycle()
	defer unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	resp := &drapb.NodePrepareResourcesResponse{Claims: map[string]*drapb.NodePrepareResourceResponse{}}
	if req == nil {
		return resp, nil
	}
	s.refreshProtector(ctx)
	for _, claim := range req.Claims {
		if claim == nil {
			continue
		}
		resp.Claims[claim.Uid] = s.prepareClaim(ctx, claim)
	}
	return resp, nil
}

// NodeUnprepareResources releases every device of the claim and removes its
// CDI spec file. Unknown claims are a no-op, which matches the kubelet's
// retry behavior.
func (s *Server) NodeUnprepareResources(ctx context.Context, req *drapb.NodeUnprepareResourcesRequest) (*drapb.NodeUnprepareResourcesResponse, error) {
	unlock := s.allocator.LockLifecycle()
	defer unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	resp := &drapb.NodeUnprepareResourcesResponse{Claims: map[string]*drapb.NodeUnprepareResourceResponse{}}
	if req == nil {
		return resp, nil
	}
	for _, claim := range req.Claims {
		if claim == nil {
			continue
		}
		var entries []StateEntry
		if s.state != nil {
			loaded, err := s.state.Load()
			if err != nil {
				resp.Claims[claim.Uid] = &drapb.NodeUnprepareResourceResponse{Error: fmt.Sprintf("load prepared-claim state: %v", err)}
				continue
			}
			for _, entry := range loaded {
				if entry.ClaimUID == claim.Uid {
					entries = append(entries, entry)
				}
			}
		}
		// Remove the spec before releasing the device. If the removal fails,
		// the claim stays allocated and a retry can still remove the spec; the
		// opposite order would free the device while a stale spec remains.
		if err := s.cdi.Remove(claim.Uid); err != nil {
			resp.Claims[claim.Uid] = &drapb.NodeUnprepareResourceResponse{Error: fmt.Sprintf("remove CDI spec: %v", err)}
			continue
		}
		// Complete/abort the exact-device lease before dropping the state that
		// maps this claim to it. A failed lease call leaves the claim mapped so a
		// kubelet retry can finish the transition.
		if err := s.releaseClaimLeases(ctx, claim.Uid, entries); err != nil {
			resp.Claims[claim.Uid] = &drapb.NodeUnprepareResourceResponse{Error: fmt.Sprintf("release device lease: %v", err)}
			continue
		}
		if s.state != nil {
			if err := s.state.RemoveClaim(claim.Uid); err != nil {
				resp.Claims[claim.Uid] = &drapb.NodeUnprepareResourceResponse{Error: fmt.Sprintf("remove prepared-claim state: %v", err)}
				continue
			}
		}
		if err := s.clearQuarantine(claim.Uid); err != nil {
			resp.Claims[claim.Uid] = &drapb.NodeUnprepareResourceResponse{Error: fmt.Sprintf("clear quarantined claim: %v", err)}
			continue
		}
		for _, held := range s.allocator.Claims() {
			if strings.HasPrefix(held.UID, claim.Uid+"/") {
				s.allocator.Release(held.UID)
			}
		}
		delete(s.claimLeases, claim.Uid)
		resp.Claims[claim.Uid] = &drapb.NodeUnprepareResourceResponse{}
	}
	return resp, nil
}

// Recover replays the persisted prepared claims after a restart: every entry
// must still name a device in the active pool at the recorded generation; each
// is re-bound through the allocation core's pinned path and its CDI spec file
// is rewritten, so a restart neither frees a device a running container still
// uses nor loses a prepared claim. If any entry no longer matches the active
// generation or device set, Recover fails closed before allocating or
// rewriting anything, preserving old-generation state and CDI specs until an
// operator resolves the claims. It never drops entries to make a device-set
// change succeed.
func (s *Server) Recover() error {
	if s.state == nil {
		return nil
	}
	unlock := s.allocator.LockLifecycle()
	defer unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.loadQuarantinedState(); err != nil {
		return err
	}
	entries, err := s.state.Load()
	if err != nil {
		return fmt.Errorf("driver: load state: %w", err)
	}
	if len(entries) == 0 {
		return nil
	}
	entries, err = s.filterRecoverableEntries(entries)
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		return nil
	}
	if s.leaseClient != nil {
		hasLease := false
		for _, entry := range entries {
			if entry.LeaseID != "" {
				hasLease = true
				break
			}
		}
		if hasLease {
			statuses, err := s.leaseClient.StatusLeases(context.Background())
			if err != nil {
				return fmt.Errorf("driver: verify prepared claim leases: %w", err)
			}
			byID := make(map[string]model.Lease, len(statuses))
			for _, lease := range statuses {
				byID[lease.ID] = lease
			}
			for _, entry := range entries {
				if entry.LeaseID == "" {
					continue
				}
				lease, ok := byID[entry.LeaseID]
				if !ok || (lease.State != model.LeasePending && lease.State != model.LeaseActive) {
					state := "missing"
					if ok {
						state = string(lease.State)
					}
					return fmt.Errorf("driver: prepared claim %s lease %s is %s; refusing to restore device without a live lease", entry.ClaimUID, entry.LeaseID, state)
				}
			}
		}
	}
	now := nowMillis()
	type recoveryGroup struct {
		claimUID string
		prepared []PreparedDevice
	}
	type plannedClaim struct {
		group *recoveryGroup
		core  dra.Claim
		entry StateEntry
	}
	groups := make(map[string]*recoveryGroup)
	order := make([]string, 0)
	seenDevices := make(map[string]string, len(entries))
	planned := make([]plannedClaim, 0, len(entries))
	for _, entry := range entries {
		slices, memoryMiB, generation, ok := s.capacityOf(entry.Pool, entry.Device)
		if !ok {
			return fmt.Errorf("driver: prepared claim %s references unknown device %s/%s; refusing to drop state", entry.ClaimUID, entry.Pool, entry.Device)
		}
		if generation != entry.Generation {
			return fmt.Errorf("driver: prepared claim %s device %s/%s is recorded at generation %d but the active pool generation is %d; refusing to drop old-generation state", entry.ClaimUID, entry.Pool, entry.Device, entry.Generation, generation)
		}
		key := entry.Pool + "\x00" + entry.Device
		if owner, duplicate := seenDevices[key]; duplicate {
			return fmt.Errorf("driver: prepared claims %s and %s both reference device %s/%s; refusing to distribute one device twice", owner, entry.ClaimUID, entry.Pool, entry.Device)
		}
		seenDevices[key] = entry.ClaimUID
		group, ok := groups[entry.ClaimUID]
		if !ok {
			group = &recoveryGroup{claimUID: entry.ClaimUID}
			groups[entry.ClaimUID] = group
			order = append(order, entry.ClaimUID)
		}
		coreClaim := dra.Claim{
			UID:        entry.ClaimUID + "/" + entry.Device,
			PodUID:     entry.PodUID,
			Node:       s.nodeName,
			Slices:     slices,
			MemoryMiB:  memoryMiB,
			DeviceID:   entry.Device,
			PoolID:     entry.Pool,
			Generation: entry.Generation,
		}
		planned = append(planned, plannedClaim{group: group, core: coreClaim, entry: entry})
	}
	fresh := make([]string, 0, len(planned))
	rollback := func() {
		for _, uid := range fresh {
			s.allocator.Release(uid)
		}
	}
	for _, item := range planned {
		freshAllocation, err := s.allocatePrepared(item.core, now)
		if err != nil {
			rollback()
			return fmt.Errorf("driver: recover prepared claim %s: %w", item.core.UID, err)
		}
		if freshAllocation {
			fresh = append(fresh, item.core.UID)
		}
		item.group.prepared = append(item.group.prepared, PreparedDevice{
			PoolName: item.entry.Pool, DeviceName: item.entry.Device, Generation: item.entry.Generation,
		})
	}
	recovered := 0
	for _, claimUID := range order {
		group := groups[claimUID]
		sort.Slice(group.prepared, func(i, j int) bool {
			if group.prepared[i].PoolName != group.prepared[j].PoolName {
				return group.prepared[i].PoolName < group.prepared[j].PoolName
			}
			return group.prepared[i].DeviceName < group.prepared[j].DeviceName
		})
		// One claim can own several devices; write one complete CDI spec
		// rather than overwriting it once per device.
		if err := s.cdi.Write(claimUID, group.prepared); err != nil {
			rollback()
			return fmt.Errorf("driver: rewrite CDI spec for claim %s: %w", claimUID, err)
		}
		recovered += len(group.prepared)
	}
	for _, entry := range entries {
		if entry.LeaseID != "" {
			s.claimLeases[entry.ClaimUID] = append(s.claimLeases[entry.ClaimUID], leaseRef{
				LeaseID: entry.LeaseID, Pool: entry.Pool, Device: entry.Device,
			})
		}
	}
	s.log.Info("recovered prepared claims", "recovered", recovered)
	return nil
}

// prepareClaim fetches the claim, reads the scheduler's AllocationResult, and
// prepares one device per result that names this driver. Each device becomes
// one allocation-core claim with UID "<claimUID>/<device>" so exclusivity,
// health, readiness, and pool generation are all enforced by the core.
func (s *Server) prepareClaim(ctx context.Context, kubeClaim *drapb.Claim) *drapb.NodePrepareResourceResponse {
	if kubeClaim.Uid == "" {
		return &drapb.NodePrepareResourceResponse{Error: "claim has no UID"}
	}
	if s.getClaim == nil {
		return &drapb.NodePrepareResourceResponse{Error: "claim getter is not configured"}
	}
	claim, err := s.getClaim(ctx, kubeClaim.Namespace, kubeClaim.Name)
	if err != nil {
		return &drapb.NodePrepareResourceResponse{Error: fmt.Sprintf("fetch claim %s/%s: %v", kubeClaim.Namespace, kubeClaim.Name, err)}
	}
	if claim == nil {
		return &drapb.NodePrepareResourceResponse{Error: fmt.Sprintf("fetch claim %s/%s: getter returned no claim", kubeClaim.Namespace, kubeClaim.Name)}
	}
	if string(claim.UID) != kubeClaim.Uid {
		return &drapb.NodePrepareResourceResponse{Error: fmt.Sprintf("claim %s/%s has UID %s, not %s", kubeClaim.Namespace, kubeClaim.Name, claim.UID, kubeClaim.Uid)}
	}
	if reason, blocked := s.quarantinedDevice(kubeClaim.Uid, "", ""); blocked {
		return &drapb.NodePrepareResourceResponse{Error: fmt.Sprintf("claim %s/%s is quarantined: %s", kubeClaim.Namespace, kubeClaim.Name, reason)}
	}
	allocation := claim.Status.Allocation
	if allocation == nil {
		return &drapb.NodePrepareResourceResponse{Error: fmt.Sprintf("claim %s/%s is not allocated yet", kubeClaim.Namespace, kubeClaim.Name)}
	}
	allocationID := ""
	if s.leaseClient != nil {
		allocationID = claim.Annotations[annotationAllocationID]
		if allocationID == "" {
			return &drapb.NodePrepareResourceResponse{Error: fmt.Sprintf("claim %s/%s is not preallocated by an allocation controller", kubeClaim.Namespace, kubeClaim.Name)}
		}
	}
	requestedSlices, requestedMemory, err := requestedClaimCapacity(claim)
	if err != nil {
		return &drapb.NodePrepareResourceResponse{Error: err.Error()}
	}
	var results []resourceapi.DeviceRequestAllocationResult
	for _, result := range allocation.Devices.Results {
		if result.Driver == s.driverName {
			results = append(results, result)
		}
	}
	if len(results) == 0 {
		return &drapb.NodePrepareResourceResponse{Error: fmt.Sprintf("claim %s/%s allocates no device from driver %s", kubeClaim.Namespace, kubeClaim.Name, s.driverName)}
	}
	seenResult := make(map[string]struct{}, len(results))
	for _, result := range results {
		key := result.Pool + "\x00" + result.Device
		if _, duplicate := seenResult[key]; duplicate {
			return &drapb.NodePrepareResourceResponse{Error: fmt.Sprintf("claim %s/%s repeats allocated device %s/%s", kubeClaim.Namespace, kubeClaim.Name, result.Pool, result.Device)}
		}
		seenResult[key] = struct{}{}
	}
	podUID := kubeClaim.Uid
	reservedPods := 0
	for _, consumer := range claim.Status.ReservedFor {
		if consumer.Resource == "pods" && consumer.UID != "" {
			reservedPods++
			podUID = string(consumer.UID)
		}
	}
	if s.leaseClient != nil && reservedPods != 1 {
		return &drapb.NodePrepareResourceResponse{Error: fmt.Sprintf("claim %s/%s must be reserved for exactly one pod, found %d", kubeClaim.Namespace, kubeClaim.Name, reservedPods)}
	}
	s.refreshProtectorExcluding(ctx, claim.Namespace+"/"+claim.Name, kubeClaim.Uid, allocationID)
	now := nowMillis()
	prepared := make([]PreparedDevice, 0, len(results))
	allocated := make([]string, 0, len(results))
	// A retry may re-prepare a claim that already has a spec and allocations.
	// Rollback must not delete that committed state; it only removes what this
	// call created.
	_, statErr := os.Stat(s.cdi.specPath(kubeClaim.Uid))
	fresh := os.IsNotExist(statErr)
	for _, result := range results {
		if reason, blocked := s.quarantinedDevice(kubeClaim.Uid, result.Pool, result.Device); blocked {
			s.rollbackPrepare(kubeClaim.Uid, allocated, fresh)
			return &drapb.NodePrepareResourceResponse{Error: fmt.Sprintf("device %s/%s is unavailable: %s", result.Pool, result.Device, reason)}
		}
		slices, memoryMiB, generation, ok := s.capacityOf(result.Pool, result.Device)
		if !ok {
			s.rollbackPrepare(kubeClaim.Uid, allocated, fresh)
			return &drapb.NodePrepareResourceResponse{Error: fmt.Sprintf("device %s/%s is not published by this driver", result.Pool, result.Device)}
		}
		if requestedSlices > slices || requestedMemory > memoryMiB {
			s.rollbackPrepare(kubeClaim.Uid, allocated, fresh)
			return &drapb.NodePrepareResourceResponse{Error: fmt.Sprintf("claim %s/%s requests %d slices/%d MiB but device %s/%s has %d/%d", kubeClaim.Namespace, kubeClaim.Name, requestedSlices, requestedMemory, result.Pool, result.Device, slices, memoryMiB)}
		}
		coreClaim := dra.Claim{
			UID:       kubeClaim.Uid + "/" + result.Device,
			PodUID:    podUID,
			Node:      s.nodeName,
			Slices:    slices,
			MemoryMiB: memoryMiB,
			// Kubernetes DeviceRequestAllocationResult names only the pool
			// and device; it carries no generation or mapped card identity.
			// The pin therefore uses this process's active published
			// generation and identity. Prepared claims are protected by the
			// published slice generation and persisted state/digest; an
			// allocated-but-unprepared claim cannot be distinguished locally
			// from one allocated against a changed mapping, so Publisher
			// refuses a mapping change when the persisted digest differs.
			// With -publish=false there is no published slice generation
			// baseline at all; that mode relies on the operator never changing
			// the mapping under live scheduler allocations.
			DeviceID:   result.Device,
			PoolID:     result.Pool,
			Generation: generation,
		}
		freshAllocation, err := s.allocatePrepared(coreClaim, now)
		if err != nil {
			s.rollbackPrepare(kubeClaim.Uid, allocated, fresh)
			return &drapb.NodePrepareResourceResponse{Error: fmt.Sprintf("prepare device %s: %v", result.Device, err)}
		}
		if freshAllocation {
			allocated = append(allocated, coreClaim.UID)
		}
		prepared = append(prepared, PreparedDevice{PoolName: result.Pool, DeviceName: result.Device, RequestName: result.Request, Generation: generation})
	}
	if s.testAfterAllocate != nil {
		s.testAfterAllocate()
	}
	claimID := claim.Namespace + "/" + claim.Name
	leaseRefs, err := s.bindClaimLeases(ctx, kubeClaim.Uid, claimID, allocationID, podUID, prepared, fresh)
	if err != nil {
		s.rollbackPrepare(kubeClaim.Uid, allocated, fresh)
		return &drapb.NodePrepareResourceResponse{Error: err.Error()}
	}
	rollbackLeases := func() {
		if fresh {
			s.abortBoundLeases(ctx, kubeClaim.Uid, leaseRefs)
		}
	}
	if err := s.cdi.Write(kubeClaim.Uid, prepared); err != nil {
		rollbackLeases()
		s.rollbackPrepare(kubeClaim.Uid, allocated, fresh)
		return &drapb.NodePrepareResourceResponse{Error: fmt.Sprintf("write CDI spec: %v", err)}
	}
	if s.state != nil {
		for _, device := range prepared {
			entry := StateEntry{
				ClaimUID:   kubeClaim.Uid,
				PodUID:     podUID,
				Pool:       device.PoolName,
				Device:     device.DeviceName,
				Generation: device.Generation,
			}
			if ref, ok := leaseRefs[deviceKey(device.PoolName, device.DeviceName)]; ok {
				entry.LeaseID = ref.LeaseID
			}
			if err := s.state.Add(entry); err != nil {
				// A prepare must not report success when its recovery record is
				// incomplete: roll the devices and the spec back so a retry
				// starts from a clean state.
				rollbackLeases()
				s.rollbackPrepare(kubeClaim.Uid, allocated, fresh)
				return &drapb.NodePrepareResourceResponse{Error: fmt.Sprintf("persist prepared claim for device %s: %v", device.DeviceName, err)}
			}
		}
	}
	if len(leaseRefs) > 0 {
		keys := make([]string, 0, len(leaseRefs))
		for key := range leaseRefs {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		refs := make([]leaseRef, 0, len(keys))
		for _, key := range keys {
			refs = append(refs, leaseRefs[key])
		}
		s.claimLeases[kubeClaim.Uid] = refs
	}
	devices := make([]*drapb.Device, 0, len(prepared))
	for _, device := range prepared {
		devices = append(devices, &drapb.Device{
			RequestNames: []string{device.RequestName},
			PoolName:     device.PoolName,
			DeviceName:   device.DeviceName,
			CdiDeviceIds: []string{s.cdi.QualifiedName(device.DeviceName)},
		})
	}
	s.log.Info("prepared claim", "claim", kubeClaim.Name, "uid", kubeClaim.Uid, "devices", len(devices))
	return &drapb.NodePrepareResourceResponse{Devices: devices}
}

// allocatePrepared allocates one core claim after clearing stale or released
// records so a kubelet retry can re-prepare after a pool replacement or
// unprepare instead of failing permanently with "already stale". It returns
// fresh=true when the record was created or overwritten by this call and must
// therefore be released if the prepare later rolls back.
func (s *Server) allocatePrepared(coreClaim dra.Claim, now int64) (bool, error) {
	existing, existed := s.allocator.Get(coreClaim.UID)
	committed := existed && existing.State == dra.ClaimAllocated
	if existed && existing.State == dra.ClaimStale {
		// A stale record has no live device in the active pool; release it
		// (marking it released) before allocating the fresh active-generation
		// claim. Allocate would also overwrite stale via a pinned newer
		// generation, but releasing keeps cleanup explicit for unpinned retries.
		_, _ = s.allocator.Release(coreClaim.UID)
	}
	if _, err := s.allocator.Allocate(coreClaim, now); err != nil {
		return false, err
	}
	return !committed, nil
}

// rollbackPrepare releases the allocations a failed prepare made. For a fresh
// claim it also removes the partial CDI spec and state entries; a re-prepare
// of an existing claim keeps the committed spec and journal so a failed retry
// does not tear down successful work.
func (s *Server) rollbackPrepare(claimUID string, allocated []string, fresh bool) {
	for _, uid := range allocated {
		s.allocator.Release(uid)
	}
	if !fresh {
		return
	}
	if err := s.cdi.Remove(claimUID); err != nil {
		s.log.Warn("could not remove partial CDI spec", "claim", claimUID, "error", err)
	}
	if s.state != nil {
		if err := s.state.RemoveClaim(claimUID); err != nil {
			s.log.Warn("could not remove partial state entries", "claim", claimUID, "error", err)
		}
	}
}

// capacityOf looks up the capacity and active generation this driver has
// published for a device. The allocation request is then the full device, so
// the core's capacity check reduces to identity and exclusivity.
func requestedClaimCapacity(claim *resourceapi.ResourceClaim) (int, int64, error) {
	if claim == nil || claim.Annotations == nil {
		return 0, 0, nil
	}
	slicesRaw := claim.Annotations[annotationRequestedSlices]
	memRaw := claim.Annotations[annotationRequestedMemoryMiB]
	if slicesRaw == "" && memRaw == "" {
		return 0, 0, nil
	}
	if slicesRaw == "" || memRaw == "" {
		return 0, 0, fmt.Errorf("claim %s/%s has incomplete requested capacity annotations", claim.Namespace, claim.Name)
	}
	slices, err := strconv.Atoi(slicesRaw)
	if err != nil || slices < 0 {
		return 0, 0, fmt.Errorf("claim %s/%s has invalid requested slices %q", claim.Namespace, claim.Name, slicesRaw)
	}
	memory, err := strconv.ParseInt(memRaw, 10, 64)
	if err != nil || memory < 0 {
		return 0, 0, fmt.Errorf("claim %s/%s has invalid requested memory %q", claim.Namespace, claim.Name, memRaw)
	}
	return slices, memory, nil
}

func (s *Server) capacityOf(poolID, deviceID string) (int, int64, int64, bool) {
	for _, pool := range s.allocator.Pools() {
		if pool.ID != poolID {
			continue
		}
		for _, device := range pool.Devices {
			if device.ID == deviceID {
				return device.Card.SliceCount, device.Card.MemoryMiB, pool.Generation, true
			}
		}
	}
	return 0, 0, 0, false
}

// nowMillis is a variable so tests can pin time.
var nowMillis = func() int64 {
	return time.Now().UnixMilli()
}
