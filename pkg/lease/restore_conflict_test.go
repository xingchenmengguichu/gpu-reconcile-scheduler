package lease

import (
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func restoreLiveFixture(id, podID string) model.Lease {
	return model.Lease{
		ID: id, PodID: podID, PodUID: "uid-" + id,
		Placement: model.Placement{Node: "node-a", CardID: "card-a"},
		State:     model.LeasePending, StartMillis: 1, LastActiveMillis: 1,
		Slices: 1, MemoryMiB: 1024,
	}
}

func TestRestoreRejectsDuplicateLiveIdentityAndDeviceConflicts(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(a, b *model.Lease)
	}{
		{
			name: "allocation",
			mutate: func(a, b *model.Lease) {
				a.AllocationID = "alloc-1"
				b.AllocationID = "alloc-1"
			},
		},
		{
			name: "claim id",
			mutate: func(a, b *model.Lease) {
				a.ClaimID, b.ClaimID = "default/claim-1", "default/claim-1"
			},
		},
		{
			name: "claim uid",
			mutate: func(a, b *model.Lease) {
				a.ClaimID, b.ClaimID = "default/claim-a", "default/claim-b"
				a.ClaimUID, b.ClaimUID = "claim-uid-1", "claim-uid-1"
			},
		},
		{
			name: "device",
			mutate: func(a, b *model.Lease) {
				a.DeviceID, b.DeviceID = "node-a/gpu-0", "node-a/gpu-0"
			},
		},
		{
			name: "partition on same card",
			mutate: func(a, b *model.Lease) {
				a.DeviceID, b.DeviceID = "node-a/gpu-0", "node-a/gpu-1"
				a.PartitionID, b.PartitionID = "mig-0", "mig-0"
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			first := restoreLiveFixture("lease-1", "pod-1")
			second := restoreLiveFixture("lease-2", "pod-2")
			tc.mutate(&first, &second)
			err := New().Restore([]model.Lease{first, second})
			if err == nil {
				t.Fatalf("duplicate live %s accepted: %+v %+v", tc.name, first, second)
			}
		})
	}
}

func TestRestoreAllowsTerminalHistoryWithRepeatedIdentity(t *testing.T) {
	a := restoreLiveFixture("lease-1", "pod-1")
	b := restoreLiveFixture("lease-2", "pod-2")
	for _, lease := range []*model.Lease{&a, &b} {
		lease.State = model.LeaseReleased
		lease.EndMillis = 2
		lease.DeviceID = "node-a/gpu-0"
		lease.AllocationID = "alloc-1"
	}
	if err := New().Restore([]model.Lease{a, b}); err != nil {
		t.Fatalf("terminal history rejected: %v", err)
	}
}

func TestRestoreRejectsPartitionWithoutDevice(t *testing.T) {
	lease := restoreLiveFixture("lease-1", "pod-1")
	lease.PartitionID = "mig-0"
	if err := New().Restore([]model.Lease{lease}); err == nil {
		t.Fatal("partition without device accepted")
	}
}
