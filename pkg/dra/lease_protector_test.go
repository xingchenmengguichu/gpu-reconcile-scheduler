package dra

import (
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestLeaseProtectorExactCardAndPartition(t *testing.T) {
	protector := LeaseProtector{
		DeviceCards:      map[string]string{"gpu-0": "card-0", "gpu-1": "card-0", "gpu-2": "card-1"},
		DevicePartitions: map[string]string{"gpu-0": "part-0", "gpu-1": "part-1"},
		Leases: []model.Lease{
			{
				ID: "lease-legacy", Placement: model.Placement{CardID: "card-0"},
				State: model.LeaseActive,
			},
		},
	}
	if !protector.InUse("gpu-0") || !protector.InUse("gpu-1") || protector.InUse("gpu-2") {
		t.Fatal("legacy card-level lease did not block all devices on its card")
	}
	protector.Leases = []model.Lease{
		{
			ID: "lease-device", Placement: model.Placement{CardID: "card-0"},
			State: model.LeasePending, DeviceID: "gpu-0",
		},
	}
	if !protector.InUse("gpu-0") || protector.InUse("gpu-1") {
		t.Fatal("exact-device lease blocked the wrong device")
	}
	protector.Leases = []model.Lease{
		{
			ID: "lease-partition", Placement: model.Placement{CardID: "card-0"},
			State: model.LeaseActive, DeviceID: "other-device", PartitionID: "part-1",
		},
	}
	if protector.InUse("gpu-0") || !protector.InUse("gpu-1") {
		t.Fatal("partition lease blocked the wrong device")
	}
	protector.Leases[0].State = model.LeaseReleased
	if protector.InUse("gpu-1") {
		t.Fatal("terminal lease blocked a device")
	}
}
