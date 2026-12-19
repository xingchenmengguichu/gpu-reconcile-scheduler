package driver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/dra"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

// DeviceLeaseClient is the optional admission lease surface used by the DRA
// driver. The HTTP client implements it. A nil client keeps the driver in its
// original synthetic fixture mode with no lease coupling.
type DeviceLeaseClient interface {
	Reserve(ctx context.Context, req admission.AdmitRequest) (admission.LeaseResponse, error)
	ActivateWithRequestID(ctx context.Context, leaseID, requestID string) (admission.LeaseResponse, error)
	CompleteWithRequestID(ctx context.Context, leaseID, requestID string) (admission.LeaseResponse, error)
	AbortWithRequestID(ctx context.Context, leaseID, requestID string) (admission.LeaseResponse, error)
	StatusLeases(ctx context.Context) ([]model.Lease, error)
}

type leaseRef struct {
	LeaseID string
	Pool    string
	Device  string
}

func deviceKey(pool, device string) string { return pool + "\x00" + device }

func qualifiedDevice(pool, device string) string { return pool + "/" + device }

func leaseRequestID(prefix, claimUID, pool, device string) string {
	sum := sha256.Sum256([]byte(prefix + "\x00" + claimUID + "\x00" + pool + "\x00" + device))
	return "dra-" + prefix + "-" + hex.EncodeToString(sum[:16])
}

func (s *Server) SetLeaseClient(client DeviceLeaseClient, tenant string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.leaseClient = client
	s.leaseTenant = tenant
	if s.claimLeases == nil {
		s.claimLeases = make(map[string][]leaseRef)
	}
}

func (s *Server) deviceOf(poolID, deviceID string) (dra.Device, bool) {
	for _, pool := range s.allocator.Pools() {
		if pool.ID != poolID {
			continue
		}
		for _, device := range pool.Devices {
			if device.ID == deviceID {
				return device, true
			}
		}
	}
	return dra.Device{}, false
}

// bindClaimLeases creates and activates one exact-device lease for every
// prepared device. It must run while the allocator lifecycle lock is held and
// before the CDI spec is written; a conflict fails the prepare closed.
func (s *Server) bindClaimLeases(ctx context.Context, claimUID, podUID string, prepared []PreparedDevice, fresh bool) (map[string]leaseRef, error) {
	if s.leaseClient == nil {
		return nil, nil
	}
	out := make(map[string]leaseRef, len(prepared))
	rollback := func() {
		if fresh {
			s.abortBoundLeases(ctx, claimUID, out)
		}
	}
	for _, item := range prepared {
		device, ok := s.deviceOf(item.PoolName, item.DeviceName)
		if !ok {
			rollback()
			return nil, fmt.Errorf("device %s/%s is not published by this driver", item.PoolName, item.DeviceName)
		}
		card := device.Card
		if card.ID == "" || card.SliceCount <= 0 || card.MemoryMiB <= 0 {
			rollback()
			return nil, fmt.Errorf("device %s/%s has invalid card identity or capacity", item.PoolName, item.DeviceName)
		}
		req := admission.AdmitRequest{
			Pod: protocol.Pod{
				ID: podUID, PodUID: podUID, Slices: card.SliceCount, MemoryMiB: card.MemoryMiB,
				Tenant: s.leaseTenant,
			},
			Node: s.nodeName, CardID: card.ID,
			DeviceID: qualifiedDevice(item.PoolName, item.DeviceName), PartitionID: device.PartitionID,
			RequestID: leaseRequestID("reserve", claimUID, item.PoolName, item.DeviceName),
		}
		resp, err := s.leaseClient.Reserve(ctx, req)
		if err != nil {
			rollback()
			return nil, fmt.Errorf("reserve lease for device %s/%s: %w", item.PoolName, item.DeviceName, err)
		}
		if resp.Lease.ID == "" ||
			(resp.Lease.State != string(model.LeasePending) && resp.Lease.State != string(model.LeaseActive)) {
			rollback()
			return nil, fmt.Errorf("reserve lease for device %s/%s returned invalid state", item.PoolName, item.DeviceName)
		}
		if resp.Lease.DeviceID != "" && resp.Lease.DeviceID != req.DeviceID {
			rollback()
			return nil, fmt.Errorf("reserve lease for device %s/%s returned device %q", item.PoolName, item.DeviceName, resp.Lease.DeviceID)
		}
		leaseID := resp.Lease.ID
		if resp.Lease.State == string(model.LeasePending) {
			activateID := leaseRequestID("activate", claimUID, item.PoolName, item.DeviceName)
			act, err := s.leaseClient.ActivateWithRequestID(ctx, leaseID, activateID)
			if err != nil {
				active, checkErr := s.leaseIsActive(ctx, leaseID)
				if checkErr != nil || !active {
					if fresh {
						_ = s.abortOneLease(ctx, claimUID, item.PoolName, item.DeviceName, leaseID)
					}
					rollback()
					if checkErr != nil {
						return nil, fmt.Errorf("activate lease %s: %v (status check: %v)", leaseID, err, checkErr)
					}
					return nil, fmt.Errorf("activate lease %s: %w", leaseID, err)
				}
			} else if act.Lease.State != string(model.LeaseActive) {
				if fresh {
					_ = s.abortOneLease(ctx, claimUID, item.PoolName, item.DeviceName, leaseID)
				}
				rollback()
				return nil, fmt.Errorf("activate lease %s returned state %q", leaseID, act.Lease.State)
			}
		}
		out[deviceKey(item.PoolName, item.DeviceName)] = leaseRef{LeaseID: leaseID, Pool: item.PoolName, Device: item.DeviceName}
	}
	return out, nil
}

func (s *Server) leaseIsActive(ctx context.Context, leaseID string) (bool, error) {
	leases, err := s.leaseClient.StatusLeases(ctx)
	if err != nil {
		return false, err
	}
	for _, l := range leases {
		if l.ID == leaseID {
			return l.State == model.LeaseActive, nil
		}
	}
	return false, nil
}

func (s *Server) abortOneLease(ctx context.Context, claimUID, pool, device, leaseID string) error {
	if s.leaseClient == nil || leaseID == "" {
		return nil
	}
	_, err := s.leaseClient.AbortWithRequestID(ctx, leaseID, leaseRequestID("abort", claimUID, pool, device))
	return err
}

func (s *Server) abortBoundLeases(ctx context.Context, claimUID string, bound map[string]leaseRef) {
	keys := make([]string, 0, len(bound))
	for key := range bound {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		ref := bound[key]
		if err := s.abortOneLease(ctx, claimUID, ref.Pool, ref.Device, ref.LeaseID); err != nil {
			s.log.Warn("could not roll back device lease", "lease", ref.LeaseID, "error", err)
		}
	}
}

func (s *Server) refsForClaim(claimUID string, entries []StateEntry) []leaseRef {
	seen := make(map[string]struct{})
	refs := make([]leaseRef, 0, len(entries))
	add := func(ref leaseRef) {
		if ref.LeaseID == "" {
			return
		}
		key := ref.LeaseID + "\x00" + ref.Pool + "\x00" + ref.Device
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		refs = append(refs, ref)
	}
	for _, ref := range s.claimLeases[claimUID] {
		add(ref)
	}
	for _, entry := range entries {
		add(leaseRef{LeaseID: entry.LeaseID, Pool: entry.Pool, Device: entry.Device})
	}
	sort.Slice(refs, func(i, j int) bool {
		if refs[i].Pool != refs[j].Pool {
			return refs[i].Pool < refs[j].Pool
		}
		if refs[i].Device != refs[j].Device {
			return refs[i].Device < refs[j].Device
		}
		return refs[i].LeaseID < refs[j].LeaseID
	})
	return refs
}

// releaseClaimLeases completes or aborts the exact-device leases of an
// unprepared claim. It runs after CDI removal and before prepared-state removal
// so a failed admission call can be retried by kubelet without losing the
// lease-to-claim mapping.
func (s *Server) releaseClaimLeases(ctx context.Context, claimUID string, entries []StateEntry) error {
	if s.leaseClient == nil {
		return nil
	}
	refs := s.refsForClaim(claimUID, entries)
	// A legacy state file without LeaseID is reconciled through the admission
	// snapshot by pod UID + qualified device.
	needLookup := false
	for _, entry := range entries {
		if entry.LeaseID == "" {
			needLookup = true
			break
		}
	}
	var statuses []model.Lease
	var byID map[string]model.Lease
	if len(refs) > 0 || needLookup {
		var err error
		statuses, err = s.leaseClient.StatusLeases(ctx)
		if err != nil {
			return fmt.Errorf("list leases for unprepare: %w", err)
		}
		byID = make(map[string]model.Lease, len(statuses))
		for _, l := range statuses {
			byID[l.ID] = l
		}
		if needLookup {
			for _, entry := range entries {
				if entry.LeaseID != "" {
					continue
				}
				for _, l := range statuses {
					if l.PodUID == entry.PodUID &&
						(l.DeviceID == qualifiedDevice(entry.Pool, entry.Device) || l.DeviceID == entry.Device) {
						refs = append(refs, leaseRef{LeaseID: l.ID, Pool: entry.Pool, Device: entry.Device})
						break
					}
				}
			}
		}
	}
	for _, ref := range refs {
		lease, ok := byID[ref.LeaseID]
		if !ok {
			continue
		}
		switch lease.State {
		case model.LeaseActive:
			if _, err := s.leaseClient.CompleteWithRequestID(ctx, ref.LeaseID, leaseRequestID("complete", claimUID, ref.Pool, ref.Device)); err != nil {
				return fmt.Errorf("complete lease %s: %w", ref.LeaseID, err)
			}
		case model.LeasePending:
			if _, err := s.leaseClient.AbortWithRequestID(ctx, ref.LeaseID, leaseRequestID("abort", claimUID, ref.Pool, ref.Device)); err != nil {
				return fmt.Errorf("abort pending lease %s: %w", ref.LeaseID, err)
			}
		}
	}
	return nil
}
