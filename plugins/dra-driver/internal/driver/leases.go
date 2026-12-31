package driver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/dra"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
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
	CompleteWithEvidence(ctx context.Context, leaseID, requestID string, evidence lease.TerminalEvidence) (admission.LeaseResponse, error)
	AbortWithEvidence(ctx context.Context, leaseID, requestID string, evidence lease.TerminalEvidence) (admission.LeaseResponse, error)
	StatusLeases(ctx context.Context) ([]model.Lease, error)
}

const (
	annotationAllocationID       = "gpu-reconcile.io/allocation-id"
	annotationRequestedSlices    = "gpu-reconcile.io/requested-slices"
	annotationRequestedMemoryMiB = "gpu-reconcile.io/requested-memory-mib"
)

type leaseRef struct {
	LeaseID string
	Pool    string
	Device  string
}

func deviceKey(pool, device string) string { return pool + "\x00" + device }

func qualifiedDevice(pool, device string) string { return pool + "/" + device }

func leaseRequestID(prefix, claimUID, pool, device, attempt string) string {
	sum := sha256.Sum256([]byte(prefix + "\x00" + claimUID + "\x00" + pool + "\x00" + device + "\x00" + attempt))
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

// SetRequireTerminalEvidence opts unprepare lease release into sending
// caller-attested PodGone/DeviceReleased evidence after CDI removal has
// succeeded. The zero value keeps the legacy request-only release path.
func (s *Server) SetRequireTerminalEvidence(require bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requireTerminalEvidence = require
}

// refreshProtector loads a live lease snapshot and installs a LeaseProtector
// using the same qualified device identities admission stores. Admission
// remains the commit-time authority; this keeps allocator selection from
// offering a device that a live lease already holds.
func (s *Server) refreshProtector(ctx context.Context) {
	s.refreshProtectorExcluding(ctx, "", "", "")
}

// refreshProtectorExcluding refreshes the live-lease view while ignoring the
// pending/active preallocated lease that belongs to claimID. The placement
// controller holds that lease before scheduling; prepare must still be able to
// pin and allocate the exact device for that claim, while any other live lease
// remains protected.
func (s *Server) refreshProtectorExcluding(ctx context.Context, claimID, claimUID, allocationID string) {
	if s.leaseClient == nil {
		return
	}
	leases, err := s.leaseClient.StatusLeases(ctx)
	if err != nil {
		s.log.Warn("could not refresh live-lease protector", "error", err)
		return
	}
	filtered := leases[:0]
	for _, lease := range leases {
		if claimID != "" && lease.ClaimID == claimID && isPreallocatedLeaseSource(lease.Source) &&
			((claimUID != "" && lease.ClaimUID == claimUID) || (allocationID != "" && lease.AllocationID == allocationID)) {
			continue
		}
		filtered = append(filtered, lease)
	}
	leases = filtered
	cards := make(map[string]string)
	partitions := make(map[string]string)
	qualified := make(map[string]string)
	for _, pool := range s.allocator.Pools() {
		for _, device := range pool.Devices {
			cards[device.ID] = device.Card.ID
			if device.PartitionID != "" {
				partitions[device.ID] = device.PartitionID
			}
			qualified[device.ID] = qualifiedDevice(pool.ID, device.ID)
		}
	}
	s.allocator.SetProtector(dra.LeaseProtector{
		DeviceCards: cards, DevicePartitions: partitions, QualifiedIDs: qualified, Leases: leases,
	})
}

// isPreallocatedLeaseSource reports whether source identifies a lease created
// ahead of Pod scheduling for one exact claim: placement/reservation controllers
// or the multi-card DRA selection path.
func isPreallocatedLeaseSource(source string) bool {
	return source == "placement" || source == "reservation" || source == model.LeaseSourceMultiCardDRA
}

// matchPreallocatedLease finds the pending/active lease created by the
// placement/claim controller for one ResourceClaim before scheduling. It fails
// closed if the claim's lease is terminal, ambiguous, or names a different
// node/card/device/partition so prepare never silently creates a conflicting
// lease.
func matchPreallocatedLease(leases []model.Lease, claimID, claimUID, allocationID, podUID, node, pool, deviceID, cardID, partitionID string) (model.Lease, bool, error) {
	if claimID == "" {
		return model.Lease{}, false, nil
	}
	var matched []model.Lease
	for _, lease := range leases {
		if lease.ClaimID != claimID || !isPreallocatedLeaseSource(lease.Source) {
			continue
		}
		identityMatches := (claimUID != "" && lease.ClaimUID == claimUID) ||
			(claimUID != "" && lease.ClaimUID == "" && allocationID != "" && lease.AllocationID == allocationID)
		if lease.ClaimUID != "" && claimUID != "" && lease.ClaimUID != claimUID {
			// A terminal lease from an older ResourceClaim with the same name
			// must not block the new claim. A live lease with a different UID
			// is ambiguous and fails closed.
			if lease.State == model.LeasePending || lease.State == model.LeaseActive {
				return model.Lease{}, false, fmt.Errorf("live preallocated lease %s belongs to claim UID %s, not %s", lease.ID, lease.ClaimUID, claimUID)
			}
			continue
		}
		if allocationID != "" && lease.AllocationID != "" && lease.AllocationID != allocationID {
			if lease.State == model.LeasePending || lease.State == model.LeaseActive {
				return model.Lease{}, false, fmt.Errorf("live preallocated lease %s belongs to allocation %s, not %s", lease.ID, lease.AllocationID, allocationID)
			}
			continue
		}
		if lease.State != model.LeasePending && lease.State != model.LeaseActive {
			if identityMatches {
				return model.Lease{}, false, fmt.Errorf("preallocated lease %s for claim %s is %s, not live", lease.ID, claimID, lease.State)
			}
			continue
		}
		if !identityMatches {
			continue
		}
		if allocationID == "" || lease.AllocationID == "" || lease.AllocationID != allocationID {
			return model.Lease{}, false, fmt.Errorf("preallocated lease %s allocation %q does not match claim allocation %q", lease.ID, lease.AllocationID, allocationID)
		}
		if lease.ClaimUID == "" {
			return model.Lease{}, false, fmt.Errorf("preallocated lease %s is not bound to a claim UID", lease.ID)
		}
		if lease.PodUID == "" {
			return model.Lease{}, false, fmt.Errorf("preallocated lease %s is not bound to a Pod UID", lease.ID)
		}
		if podUID == "" || lease.PodUID != podUID {
			return model.Lease{}, false, fmt.Errorf("preallocated lease %s belongs to pod UID %s, not %s", lease.ID, lease.PodUID, podUID)
		}
		matched = append(matched, lease)
	}
	if len(matched) == 0 {
		return model.Lease{}, false, nil
	}
	if len(matched) > 1 {
		return model.Lease{}, false, fmt.Errorf("claim %s has %d live preallocated leases", claimID, len(matched))
	}
	lease := matched[0]
	qualified := qualifiedDevice(pool, deviceID)
	if lease.Placement.Node != node || lease.Placement.CardID != cardID ||
		(lease.DeviceID != qualified && lease.DeviceID != deviceID) ||
		lease.PartitionID != partitionID {
		return model.Lease{}, false, fmt.Errorf("preallocated lease %s (%s/%s/%s/%s) does not match allocated device %s/%s/%s/%s",
			lease.ID, lease.Placement.Node, lease.Placement.CardID, lease.DeviceID, lease.PartitionID,
			node, cardID, qualified, partitionID)
	}
	return lease, true, nil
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
func (s *Server) bindClaimLeases(ctx context.Context, claimUID, claimID, allocationID, podUID string, prepared []PreparedDevice, fresh bool) (map[string]leaseRef, error) {
	if s.leaseClient == nil {
		return nil, nil
	}
	out := make(map[string]leaseRef, len(prepared))
	rollback := func() {
		if fresh {
			s.abortBoundLeases(ctx, claimUID, out)
		}
	}
	if !fresh {
		// A retry after CDI/state was already committed must reuse the lease
		// recorded in prepared state instead of reserving the device again.
		var entries []StateEntry
		if s.state != nil {
			loaded, err := s.state.Load()
			if err != nil {
				return nil, fmt.Errorf("load prepared-claim state for lease retry: %w", err)
			}
			for _, entry := range loaded {
				if entry.ClaimUID == claimUID {
					entries = append(entries, entry)
				}
			}
		}
		refs := s.refsForClaim(claimUID, entries)
		if len(refs) > 0 {
			statuses, err := s.leaseClient.StatusLeases(ctx)
			if err != nil {
				return nil, fmt.Errorf("verify prepared-claim leases: %w", err)
			}
			byID := make(map[string]model.Lease, len(statuses))
			for _, l := range statuses {
				byID[l.ID] = l
			}
			for _, ref := range refs {
				l, ok := byID[ref.LeaseID]
				if !ok {
					return nil, fmt.Errorf("prepared claim %s lease %s is missing", claimUID, ref.LeaseID)
				}
				if l.State != model.LeaseActive && l.State != model.LeasePending {
					return nil, fmt.Errorf("prepared claim %s lease %s is %s, not live", claimUID, ref.LeaseID, l.State)
				}
				if l.State == model.LeasePending {
					activateID := leaseRequestID("activate", claimUID, ref.Pool, ref.Device, "recover")
					act, err := s.leaseClient.ActivateWithRequestID(ctx, ref.LeaseID, activateID)
					if err != nil || act.Lease.State != string(model.LeaseActive) {
						if err != nil {
							return nil, fmt.Errorf("activate prepared lease %s: %w", ref.LeaseID, err)
						}
						return nil, fmt.Errorf("activate prepared lease %s returned state %q", ref.LeaseID, act.Lease.State)
					}
				}
				out[deviceKey(ref.Pool, ref.Device)] = ref
			}
			return out, nil
		}
	}
	statuses, statusErr := s.leaseClient.StatusLeases(ctx)
	if statusErr != nil {
		return nil, fmt.Errorf("list leases for preallocation: %w", statusErr)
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
		if prealloc, found, matchErr := matchPreallocatedLease(statuses, claimID, claimUID, allocationID, podUID, s.nodeName, item.PoolName, item.DeviceName, card.ID, device.PartitionID); matchErr != nil {
			rollback()
			return nil, matchErr
		} else if found {
			if prealloc.State == model.LeasePending {
				activateID := leaseRequestID("activate-preallocated", claimUID, item.PoolName, item.DeviceName, prealloc.ID)
				act, err := s.leaseClient.ActivateWithRequestID(ctx, prealloc.ID, activateID)
				if err != nil {
					return nil, fmt.Errorf("activate preallocated lease %s: %w", prealloc.ID, err)
				}
				if act.Lease.State != string(model.LeaseActive) {
					return nil, fmt.Errorf("activate preallocated lease %s returned state %q", prealloc.ID, act.Lease.State)
				}
			}
			out[deviceKey(item.PoolName, item.DeviceName)] = leaseRef{LeaseID: prealloc.ID, Pool: item.PoolName, Device: item.DeviceName}
			continue
		} else if allocationID != "" {
			rollback()
			return nil, fmt.Errorf("no live preallocated lease for allocation %s claim %s", allocationID, claimID)
		}
		var (
			leaseID   string
			attemptID string
		)
		for attempt := 0; attempt < 4; attempt++ {
			s.leaseAttempt++
			attemptID = strconv.FormatUint(s.leaseAttempt, 10)
			req := admission.AdmitRequest{
				Pod: protocol.Pod{
					ID: podUID, PodUID: podUID, Slices: card.SliceCount, MemoryMiB: card.MemoryMiB,
					Tenant: s.leaseTenant,
				},
				Node: s.nodeName, CardID: card.ID,
				DeviceID: qualifiedDevice(item.PoolName, item.DeviceName), PartitionID: device.PartitionID,
				ClaimID: claimID,
				Source:  "dra", RequestID: leaseRequestID("reserve", claimUID, item.PoolName, item.DeviceName, attemptID),
			}
			resp, err := s.leaseClient.Reserve(ctx, req)
			if err != nil {
				rollback()
				return nil, fmt.Errorf("reserve lease for device %s/%s: %w", item.PoolName, item.DeviceName, err)
			}
			if resp.Lease.ID == "" {
				rollback()
				return nil, fmt.Errorf("reserve lease for device %s/%s returned no lease id", item.PoolName, item.DeviceName)
			}
			if resp.Lease.State == string(model.LeaseReleased) || resp.Lease.State == string(model.LeaseExpired) || resp.Lease.State == string(model.LeaseFailed) {
				// A previous rolled-back attempt left a terminal lease for the
				// deterministic id; retry with a fresh attempt id.
				continue
			}
			if resp.Lease.State != string(model.LeasePending) && resp.Lease.State != string(model.LeaseActive) {
				rollback()
				return nil, fmt.Errorf("reserve lease for device %s/%s returned invalid state %q", item.PoolName, item.DeviceName, resp.Lease.State)
			}
			if resp.Lease.DeviceID != "" && resp.Lease.DeviceID != req.DeviceID {
				rollback()
				return nil, fmt.Errorf("reserve lease for device %s/%s returned device %q", item.PoolName, item.DeviceName, resp.Lease.DeviceID)
			}
			leaseID = resp.Lease.ID
			if resp.Lease.State == string(model.LeasePending) {
				activateID := leaseRequestID("activate", claimUID, item.PoolName, item.DeviceName, attemptID)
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
			break
		}
		if leaseID == "" {
			rollback()
			return nil, fmt.Errorf("reserve lease for device %s/%s exhausted attempts", item.PoolName, item.DeviceName)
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
	_, err := s.leaseClient.AbortWithRequestID(ctx, leaseID, leaseRequestID("abort", claimUID, pool, device, "rollback"))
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
	observedAtMillis := time.Now().UnixMilli()
	evidence := lease.TerminalEvidence{
		PodGone: true, DeviceReleased: true,
		ObservedAtMillis: observedAtMillis, PodGoneAtMillis: observedAtMillis, DeviceReleasedAtMillis: observedAtMillis,
	}
	for _, ref := range refs {
		lease, ok := byID[ref.LeaseID]
		if !ok {
			continue
		}
		switch lease.State {
		case model.LeaseActive:
			requestID := leaseRequestID("complete", claimUID, ref.Pool, ref.Device, "release")
			var err error
			if s.requireTerminalEvidence {
				_, err = s.leaseClient.CompleteWithEvidence(ctx, ref.LeaseID, requestID, evidence)
			} else {
				_, err = s.leaseClient.CompleteWithRequestID(ctx, ref.LeaseID, requestID)
			}
			if err != nil {
				return fmt.Errorf("complete lease %s: %w", ref.LeaseID, err)
			}
		case model.LeasePending:
			requestID := leaseRequestID("abort", claimUID, ref.Pool, ref.Device, "release")
			var err error
			if s.requireTerminalEvidence {
				_, err = s.leaseClient.AbortWithEvidence(ctx, ref.LeaseID, requestID, evidence)
			} else {
				_, err = s.leaseClient.AbortWithRequestID(ctx, ref.LeaseID, requestID)
			}
			if err != nil {
				return fmt.Errorf("abort pending lease %s: %w", ref.LeaseID, err)
			}
		}
	}
	return nil
}
