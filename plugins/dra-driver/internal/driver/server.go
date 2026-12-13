// Package driver implements a kubelet Dynamic Resource Allocation plugin
// over the repository's allocation core (pkg/dra): it registers with the
// kubelet plugin manager, validates scheduler allocations against the local
// core, publishes one ResourceSlice for its node, and prepares per-claim CDI
// spec files.
//
// The gRPC surface is exactly the two kubelet-facing services a DRA driver
// serves: dra.v1beta1.DRAPlugin (NodePrepareResources,
// NodeUnprepareResources) and pluginregistration.Registration (GetInfo,
// NotifyRegistrationStatus). Both are served on one socket; kubelet reuses
// the registration socket for the plugin API when PluginInfo.Endpoint is
// empty, which is the layout this driver uses.
package driver

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/dra"
	resourceapi "k8s.io/api/resource/v1beta1"
	drapb "k8s.io/kubelet/pkg/apis/dra/v1beta1"
)

// ClaimGetter fetches a ResourceClaim by namespace and name. It is the only
// API-server access the prepare path needs.
type ClaimGetter func(ctx context.Context, namespace, name string) (*resourceapi.ResourceClaim, error)

// Server is the kubelet-facing DRA plugin. It wraps one allocation core and
// one CDI writer and is safe for concurrent gRPC calls.
type Server struct {
	drapb.UnimplementedDRAPluginServer

	driverName string
	nodeName   string
	allocator  *dra.Allocator
	cdi        *CDIWriter
	getClaim   ClaimGetter
	log        *slog.Logger
}

// NewServer creates a plugin server over an allocator.
func NewServer(driverName, nodeName string, allocator *dra.Allocator, cdi *CDIWriter, getClaim ClaimGetter, log *slog.Logger) (*Server, error) {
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
		getClaim:   getClaim,
		log:        log,
	}, nil
}

// NodePrepareResources implements the kubelet DRA plugin API. Failures are
// reported per claim in the response; kubelet retries claims with an error.
func (s *Server) NodePrepareResources(ctx context.Context, req *drapb.NodePrepareResourcesRequest) (*drapb.NodePrepareResourcesResponse, error) {
	resp := &drapb.NodePrepareResourcesResponse{Claims: map[string]*drapb.NodePrepareResourceResponse{}}
	for _, claim := range req.Claims {
		resp.Claims[claim.UID] = s.prepareClaim(ctx, claim)
	}
	return resp, nil
}

// NodeUnprepareResources releases every device of the claim and removes its
// CDI spec file. Unknown claims are a no-op, which matches the kubelet's
// retry behavior.
func (s *Server) NodeUnprepareResources(ctx context.Context, req *drapb.NodeUnprepareResourcesRequest) (*drapb.NodeUnprepareResourcesResponse, error) {
	resp := &drapb.NodeUnprepareResourcesResponse{Claims: map[string]*drapb.NodeUnprepareResourceResponse{}}
	for _, claim := range req.Claims {
		for _, held := range s.allocator.Claims() {
			if strings.HasPrefix(held.UID, claim.UID+"/") {
				s.allocator.Release(held.UID)
			}
		}
		if err := s.cdi.Remove(claim.UID); err != nil {
			resp.Claims[claim.UID] = &drapb.NodeUnprepareResourceResponse{Error: fmt.Sprintf("remove CDI spec: %v", err)}
			continue
		}
		resp.Claims[claim.UID] = &drapb.NodeUnprepareResourceResponse{}
	}
	return resp, nil
}

// prepareClaim fetches the claim, reads the scheduler's AllocationResult, and
// prepares one device per result that names this driver. Each device becomes
// one allocation-core claim with UID "<claimUID>/<device>" so exclusivity,
// health, readiness, and pool generation are all enforced by the core.
func (s *Server) prepareClaim(ctx context.Context, kubeClaim *drapb.Claim) *drapb.NodePrepareResourceResponse {
	if kubeClaim.UID == "" {
		return &drapb.NodePrepareResourceResponse{Error: "claim has no UID"}
	}
	claim, err := s.getClaim(ctx, kubeClaim.Namespace, kubeClaim.Name)
	if err != nil {
		return &drapb.NodePrepareResourceResponse{Error: fmt.Sprintf("fetch claim %s/%s: %v", kubeClaim.Namespace, kubeClaim.Name, err)}
	}
	if string(claim.UID) != kubeClaim.UID {
		return &drapb.NodePrepareResourceResponse{Error: fmt.Sprintf("claim %s/%s has UID %s, not %s", kubeClaim.Namespace, kubeClaim.Name, claim.UID, kubeClaim.UID)}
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
	podUID := kubeClaim.UID
	for _, consumer := range claim.Status.ReservedFor {
		if consumer.Resource == "pods" && consumer.UID != "" {
			podUID = string(consumer.UID)
			break
		}
	}
	now := nowMillis()
	prepared := make([]PreparedDevice, 0, len(results))
	for _, result := range results {
		slices, memoryMiB, generation, ok := s.capacityOf(result.Pool, result.Device)
		if !ok {
			return &drapb.NodePrepareResourceResponse{Error: fmt.Sprintf("device %s/%s is not published by this driver", result.Pool, result.Device)}
		}
		coreClaim := dra.Claim{
			UID:       kubeClaim.UID + "/" + result.Device,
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
		if _, err := s.allocator.Allocate(coreClaim, now); err != nil {
			return &drapb.NodePrepareResourceResponse{Error: fmt.Sprintf("prepare device %s: %v", result.Device, err)}
		}
		prepared = append(prepared, PreparedDevice{PoolName: result.Pool, DeviceName: result.Device, RequestName: result.Request})
	}
	if err := s.cdi.Write(kubeClaim.UID, prepared); err != nil {
		return &drapb.NodePrepareResourceResponse{Error: fmt.Sprintf("write CDI spec: %v", err)}
	}
	devices := make([]*drapb.Device, 0, len(prepared))
	for _, device := range prepared {
		devices = append(devices, &drapb.Device{
			RequestNames: []string{device.RequestName},
			PoolName:     device.PoolName,
			DeviceName:   device.DeviceName,
			CDIDeviceIDs: []string{s.cdi.QualifiedName(device.DeviceName)},
		})
	}
	s.log.Info("prepared claim", "claim", kubeClaim.Name, "uid", kubeClaim.UID, "devices", len(devices))
	return &drapb.NodePrepareResourceResponse{Devices: devices}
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
