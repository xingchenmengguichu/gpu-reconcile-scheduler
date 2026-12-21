package dra

import "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"

// LeaseProtector treats devices as in use when a live admission lease already
// holds the exact device, a partition on the same card, or the whole card
// through a legacy card-level lease. It is a pure snapshot helper: callers
// refresh the lease slice when they construct a new protector. The admission
// service remains the authoritative commit-time conflict check; this helper
// keeps the DRA allocator's candidate selection from offering leased devices.
type LeaseProtector struct {
	// DeviceCards maps device ID (and optionally pool/device) to canonical card
	// ID. A card-level lease with an empty DeviceID blocks every device mapped
	// to that card.
	DeviceCards map[string]string
	// DevicePartitions maps device ID (and optionally pool/device) to partition
	// ID for partition-level lease matching.
	DevicePartitions map[string]string
	// QualifiedIDs maps allocator device IDs (for example "gpu-0") to their
	// canonical lease identity ("node-a/gpu-0"). Admission leases store the
	// qualified form; the allocator queries with the unqualified device ID.
	QualifiedIDs map[string]string
	Leases       []model.Lease
}

// InUse reports whether the device is blocked by a pending or active lease.
func (p LeaseProtector) InUse(deviceID string) bool {
	cardID := p.DeviceCards[deviceID]
	partitionID := p.DevicePartitions[deviceID]
	qualified := deviceID
	if p.QualifiedIDs != nil && p.QualifiedIDs[deviceID] != "" {
		qualified = p.QualifiedIDs[deviceID]
	}
	for _, lease := range p.Leases {
		if lease.State != model.LeasePending && lease.State != model.LeaseActive {
			continue
		}
		if lease.DeviceID != "" {
			if lease.DeviceID == deviceID || lease.DeviceID == qualified {
				return true
			}
			if lease.PartitionID != "" && partitionID != "" && lease.PartitionID == partitionID &&
				(cardID == "" || lease.Placement.CardID == cardID) {
				return true
			}
			continue
		}
		if lease.PartitionID != "" {
			if partitionID != "" && lease.PartitionID == partitionID &&
				(cardID == "" || lease.Placement.CardID == cardID) {
				return true
			}
			continue
		}
		if cardID != "" && lease.Placement.CardID == cardID {
			return true
		}
	}
	return false
}
