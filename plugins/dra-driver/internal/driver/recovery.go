package driver

import (
	"context"
	"fmt"
	"sort"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func (s *Server) loadQuarantinedState() error {
	if s.state == nil {
		return nil
	}
	entries, err := s.state.LoadQuarantined()
	if err != nil {
		return fmt.Errorf("driver: load quarantined state: %w", err)
	}
	if s.quarantinedClaims == nil {
		s.quarantinedClaims = make(map[string]string)
	}
	if s.quarantinedDevices == nil {
		s.quarantinedDevices = make(map[string]string)
	}
	for _, entry := range entries {
		if _, exists := s.quarantinedClaims[entry.ClaimUID]; !exists {
			s.quarantinedClaims[entry.ClaimUID] = "previously quarantined prepared claim"
		}
		s.quarantinedDevices[entry.Pool+"\x00"+entry.Device] = entry.ClaimUID
	}
	return nil
}

func (s *Server) quarantinedDevice(claimUID, pool, device string) (string, bool) {
	if reason, ok := s.quarantinedClaims[claimUID]; ok {
		return reason, true
	}
	if owner, ok := s.quarantinedDevices[pool+"\x00"+device]; ok && owner != claimUID {
		return "device quarantined for claim " + owner, true
	}
	return "", false
}

func (s *Server) clearQuarantine(claimUID string) error {
	delete(s.quarantinedClaims, claimUID)
	for key, owner := range s.quarantinedDevices {
		if owner == claimUID {
			delete(s.quarantinedDevices, key)
		}
	}
	if s.state != nil {
		return s.state.RemoveQuarantinedClaim(claimUID)
	}
	return nil
}

// filterRecoverableEntries isolates prepared claims whose lease or device
// identity cannot be verified. A bad claim is moved to the persisted
// quarantine list and its CDI spec is removed, while every healthy claim is
// still recovered. Quarantine is never silent deletion.
func (s *Server) filterRecoverableEntries(entries []StateEntry) ([]StateEntry, error) {
	if len(entries) == 0 {
		return entries, nil
	}
	if s.quarantinedClaims == nil {
		s.quarantinedClaims = make(map[string]string)
	}
	if s.quarantinedDevices == nil {
		s.quarantinedDevices = make(map[string]string)
	}
	bad := make(map[string]string)
	if s.leaseClient != nil {
		statuses, err := s.leaseClient.StatusLeases(context.Background())
		if err != nil {
			return nil, fmt.Errorf("driver: verify prepared claim leases: %w", err)
		}
		byID := make(map[string]model.Lease, len(statuses))
		for _, lease := range statuses {
			byID[lease.ID] = lease
		}
		for _, entry := range entries {
			if entry.LeaseID == "" {
				bad[entry.ClaimUID] = "prepared entry has no lease id"
				continue
			}
			lease, ok := byID[entry.LeaseID]
			if !ok {
				bad[entry.ClaimUID] = fmt.Sprintf("lease %s is missing", entry.LeaseID)
				continue
			}
			if lease.State != model.LeasePending && lease.State != model.LeaseActive {
				bad[entry.ClaimUID] = fmt.Sprintf("lease %s is %s, not live", entry.LeaseID, lease.State)
			}
		}
	}
	for _, entry := range entries {
		if _, _, generation, ok := s.capacityOf(entry.Pool, entry.Device); !ok {
			bad[entry.ClaimUID] = fmt.Sprintf("device %s/%s is not published", entry.Pool, entry.Device)
			continue
		} else if generation != entry.Generation {
			bad[entry.ClaimUID] = fmt.Sprintf("device %s/%s generation %d does not match active generation %d", entry.Pool, entry.Device, entry.Generation, generation)
		}
	}
	seenDevices := make(map[string]string, len(entries))
	for _, entry := range entries {
		key := entry.Pool + "\x00" + entry.Device
		if owner, duplicate := seenDevices[key]; duplicate && owner != entry.ClaimUID {
			bad[owner] = fmt.Sprintf("device %s/%s is referenced by both %s and %s", entry.Pool, entry.Device, owner, entry.ClaimUID)
			bad[entry.ClaimUID] = fmt.Sprintf("device %s/%s is referenced by both %s and %s", entry.Pool, entry.Device, owner, entry.ClaimUID)
			continue
		}
		seenDevices[key] = entry.ClaimUID
	}
	if len(bad) == 0 {
		return entries, nil
	}
	claims := make([]string, 0, len(bad))
	for claimUID := range bad {
		claims = append(claims, claimUID)
	}
	sort.Strings(claims)
	for _, claimUID := range claims {
		s.log.Error("quarantining prepared claim", "claim_uid", claimUID, "reason", bad[claimUID])
		if err := s.state.QuarantineClaim(claimUID); err != nil {
			return nil, fmt.Errorf("driver: quarantine prepared claim %s: %w", claimUID, err)
		}
		if err := s.cdi.Remove(claimUID); err != nil {
			s.log.Warn("could not remove quarantined CDI spec", "claim_uid", claimUID, "error", err)
		}
		s.quarantinedClaims[claimUID] = bad[claimUID]
		for _, entry := range entries {
			if entry.ClaimUID == claimUID {
				s.quarantinedDevices[entry.Pool+"\x00"+entry.Device] = claimUID
			}
		}
	}
	kept := make([]StateEntry, 0, len(entries))
	for _, entry := range entries {
		if _, isBad := bad[entry.ClaimUID]; !isBad {
			kept = append(kept, entry)
		}
	}
	return kept, nil
}
