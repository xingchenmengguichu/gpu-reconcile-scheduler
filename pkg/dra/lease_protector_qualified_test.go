package dra

import (
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestLeaseProtectorMatchesQualifiedDriverLease(t *testing.T) {
	protector := LeaseProtector{
		DeviceCards:      map[string]string{"gpu-0": "node-a/card-0"},
		DevicePartitions: map[string]string{"gpu-0": "part-0"},
		QualifiedIDs:     map[string]string{"gpu-0": "node-a/gpu-0"},
		Leases: []model.Lease{{
			ID: "lease-1", Placement: model.Placement{Node: "node-a", CardID: "node-a/card-0"},
			State: model.LeaseActive, DeviceID: "node-a/gpu-0",
		}},
	}
	if !protector.InUse("gpu-0") {
		t.Fatal("qualified driver lease did not protect raw allocator device id")
	}
	protector.QualifiedIDs["gpu-0"] = "node-b/gpu-0"
	if protector.InUse("gpu-0") {
		t.Fatal("lease from another pool protected this device")
	}
}
