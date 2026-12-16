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
	"strings"
	"sync"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/dra"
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

	driverName string
	nodeName   string
	allocator  *dra.Allocator
	cdi        *CDIWriter
	state      *StateStore
	getClaim   ClaimGetter
	log        *slog.Logger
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
		driverName: driverName,
		nodeName:   nodeName,
		allocator:  allocator,
		cdi:        cdi,
		state:      state,
		getClaim:   getClaim,
		log:        log,
	}, nil
}

// NodePrepareResources implements the kubelet DRA plugin API. Failures are
// reported per claim in the response; kubelet retries claims with an error.
func (s *Server) NodePrepareResources(ctx context.Context, req *drapb.NodePrepareResourcesRequest) (*drapb.NodePrepareResourcesResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	resp := &drapb.NodePrepareResourcesResponse{Claims: map[string]*drapb.NodePrepareResourceResponse{}}
	if req == nil {
		return resp, nil
	}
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
		// Remove the spec before releasing the device. If the removal fails,
		// the claim stays allocated and a retry can still remove the spec; the
		// opposite order would free the device while a stale spec remains.
		if err := s.cdi.Remove(claim.Uid); err != nil {
			resp.Claims[claim.Uid] = &drapb.NodeUnprepareResourceResponse{Error: fmt.Sprintf("remove CDI spec: %v", err)}
			continue
		}
		if s.state != nil {
			if err := s.state.RemoveClaim(claim.Uid); err != nil {
				resp.Claims[claim.Uid] = &drapb.NodeUnprepareResourceResponse{Error: fmt.Sprintf("remove prepared-claim state: %v", err)}
				continue
			}
		}
		for _, held := range s.allocator.Claims() {
			if strings.HasPrefix(held.UID, claim.Uid+"/") {
				s.allocator.Release(held.UID)
			}
		}
		resp.Claims[claim.Uid] = &drapb.NodeUnprepareResourceResponse{}
	}
	return resp, nil
}

// Recover replays the persisted prepared claims after a restart: each entry
// whose device still exists at the recorded generation is re-bound through
// the allocation core's pinned path and its CDI spec file is rewritten, so a
// restart neither frees a device a running container still uses nor loses a
// prepared claim. Entries that no longer match the published pool are dropped
// with a warning; kubelet re-requests preparation for those claims and the
// scheduler allocates against the new generation.
func (s *Server) Recover() error {
	if s.state == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := s.state.Load()
	if err != nil {
		return fmt.Errorf("driver: load state: %w", err)
	}
	now := nowMillis()
	type recoveryGroup struct {
		claimUID string
		prepared []PreparedDevice
		dropped  []StateEntry
	}
	groups := make(map[string]*recoveryGroup)
	order := make([]string, 0)
	for _, entry := range entries {
		group, ok := groups[entry.ClaimUID]
		if !ok {
			group = &recoveryGroup{claimUID: entry.ClaimUID}
			groups[entry.ClaimUID] = group
			order = append(order, entry.ClaimUID)
		}
		slices, memoryMiB, generation, ok := s.capacityOf(entry.Pool, entry.Device)
		if ok && generation == entry.Generation {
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
			if _, err := s.allocator.Allocate(coreClaim, now); err == nil {
				group.prepared = append(group.prepared, PreparedDevice{
					PoolName: entry.Pool, DeviceName: entry.Device, Generation: entry.Generation,
				})
				continue
			}
		}
		group.dropped = append(group.dropped, entry)
	}
	recovered, dropped := 0, 0
	for _, claimUID := range order {
		group := groups[claimUID]
		sort.Slice(group.prepared, func(i, j int) bool {
			if group.prepared[i].PoolName != group.prepared[j].PoolName {
				return group.prepared[i].PoolName < group.prepared[j].PoolName
			}
			return group.prepared[i].DeviceName < group.prepared[j].DeviceName
		})
		if len(group.prepared) > 0 {
			// One claim can own several devices; write one complete CDI spec
			// rather than overwriting it once per device.
			if err := s.cdi.Write(claimUID, group.prepared); err != nil {
				return fmt.Errorf("driver: rewrite CDI spec for claim %s: %w", claimUID, err)
			}
			recovered += len(group.prepared)
		} else if err := s.cdi.Remove(claimUID); err != nil {
			return fmt.Errorf("driver: remove stale CDI spec for claim %s: %w", claimUID, err)
		}
		for _, entry := range group.dropped {
			dropped++
			if err := s.state.RemoveDropped(entry); err != nil {
				return fmt.Errorf("driver: prune state: %w", err)
			}
			s.log.Warn("dropped stale prepared claim from state", "claim", entry.ClaimUID, "device", entry.Device, "generation", entry.Generation)
		}
	}
	if recovered+dropped > 0 {
		s.log.Info("recovered prepared claims", "recovered", recovered, "dropped", dropped)
	}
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
	allocation := claim.Status.Allocation
	if allocation == nil {
		return &drapb.NodePrepareResourceResponse{Error: fmt.Sprintf("claim %s/%s is not allocated yet", kubeClaim.Namespace, kubeClaim.Name)}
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
	for _, consumer := range claim.Status.ReservedFor {
		if consumer.Resource == "pods" && consumer.UID != "" {
			podUID = string(consumer.UID)
			break
		}
	}
	now := nowMillis()
	prepared := make([]PreparedDevice, 0, len(results))
	allocated := make([]string, 0, len(results))
	// A retry may re-prepare a claim that already has a spec and allocations.
	// Rollback must not delete that committed state; it only removes what this
	// call created.
	_, statErr := os.Stat(s.cdi.specPath(kubeClaim.Uid))
	fresh := os.IsNotExist(statErr)
	for _, result := range results {
		slices, memoryMiB, generation, ok := s.capacityOf(result.Pool, result.Device)
		if !ok {
			s.rollbackPrepare(kubeClaim.Uid, allocated, fresh)
			return &drapb.NodePrepareResourceResponse{Error: fmt.Sprintf("device %s/%s is not published by this driver", result.Pool, result.Device)}
		}
		coreClaim := dra.Claim{
			UID:       kubeClaim.Uid + "/" + result.Device,
			PodUID:    podUID,
			Node:      s.nodeName,
			Slices:    slices,
			MemoryMiB: memoryMiB,
			// The allocation result names the pool and device but carries no
			// generation, so the pin uses this process's active generation.
			// A restart that changed the device set publishes a new slice and
			// the scheduler re-allocates; prepared claims keep the old
			// generation until kubelet calls unprepare and prepare again.
			DeviceID:   result.Device,
			PoolID:     result.Pool,
			Generation: generation,
		}
		_, existed := s.allocator.Get(coreClaim.UID)
		if _, err := s.allocator.Allocate(coreClaim, now); err != nil {
			s.rollbackPrepare(kubeClaim.Uid, allocated, fresh)
			return &drapb.NodePrepareResourceResponse{Error: fmt.Sprintf("prepare device %s: %v", result.Device, err)}
		}
		if !existed {
			allocated = append(allocated, coreClaim.UID)
		}
		prepared = append(prepared, PreparedDevice{PoolName: result.Pool, DeviceName: result.Device, RequestName: result.Request, Generation: generation})
	}
	if err := s.cdi.Write(kubeClaim.Uid, prepared); err != nil {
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
			if err := s.state.Add(entry); err != nil {
				// A prepare must not report success when its recovery record is
				// incomplete: roll the devices and the spec back so a retry
				// starts from a clean state.
				s.rollbackPrepare(kubeClaim.Uid, allocated, fresh)
				return &drapb.NodePrepareResourceResponse{Error: fmt.Sprintf("persist prepared claim for device %s: %v", device.DeviceName, err)}
			}
		}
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
