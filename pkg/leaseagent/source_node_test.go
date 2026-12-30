package leaseagent

import (
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestAgentIgnoresNodeMismatchAndDRATerminalTransitions(t *testing.T) {
	a := newAgent(t, Policy{HeartbeatIntervalMillis: 10_000, MissingGraceMillis: 100})
	lease := activeLease("lease-dra", "uid-dra")
	lease.Source = "dra"
	lease.Placement.Node = "node-a"

	// Same UID observed on another node must not heartbeat or terminate it.
	mismatch := PodObservation{UID: "uid-dra", NodeName: "node-b", Phase: PodRunning}
	if got := a.Plan(20_000, []model.Lease{lease}, []PodObservation{mismatch}); len(got) != 0 {
		t.Fatalf("node mismatch actions = %+v, want none", got)
	}
	// Running pod on the right node may be heartbeated.
	got := a.Plan(20_000, []model.Lease{lease}, []PodObservation{{UID: "uid-dra", NodeName: "node-a", Phase: PodRunning}})
	if len(got) != 1 || got[0].Kind != ActionHeartbeat {
		t.Fatalf("running DRA heartbeat = %+v", got)
	}
	a.Resolve(20_000, got[0], nil)

	// Terminal pod state is owned by the DRA driver's unprepare path, not the
	// generic pod lifecycle controller.
	for _, obs := range []PodObservation{
		{UID: "uid-dra", NodeName: "node-a", Phase: PodSucceeded},
		{UID: "uid-dra", NodeName: "node-a", Phase: PodFailed},
		{UID: "uid-dra", NodeName: "node-a", Phase: PodRunning, Deleting: true},
	} {
		if got := a.Plan(21_000, []model.Lease{lease}, []PodObservation{obs}); len(got) != 0 {
			t.Fatalf("DRA terminal observation %+v produced %+v", obs, got)
		}
	}
	// Placement-preallocated device leases are also terminalized by driver
	// unprepare, not the generic pod lifecycle controller.
	placementLease := activeLease("lease-placement", "uid-placement")
	placementLease.Source = "placement"
	placementLease.Placement.Node = "node-a"
	if got := a.Plan(21_500, []model.Lease{placementLease}, []PodObservation{{UID: "uid-placement", NodeName: "node-a", Phase: PodSucceeded}}); len(got) != 0 {
		t.Fatalf("placement terminal actions = %+v, want none", got)
	}
	// A controller-owned (non-DRA) lease still completes normally.
	normal := activeLease("lease-normal", "uid-normal")
	normal.Placement.Node = "node-a"
	got = a.Plan(22_000, []model.Lease{normal}, []PodObservation{{UID: "uid-normal", NodeName: "node-a", Phase: PodSucceeded}})
	if len(got) != 1 || got[0].Kind != ActionComplete {
		t.Fatalf("normal terminal actions = %+v", got)
	}
}

func TestPreallocatedLeasesIgnoreDeletingPod(t *testing.T) {
	a := newAgent(t, Policy{HeartbeatIntervalMillis: 1_000})
	deleting := PodObservation{UID: "uid-preallocated", NodeName: "node-a", Phase: PodRunning, Deleting: true}
	driverLease := activeLease("lease-dra", "uid-preallocated")
	driverLease.Source = "dra"
	placementLease := activeLease("lease-placement", "uid-preallocated")
	placementLease.Source = "placement"
	reservationLease := activeLease("lease-reservation", "uid-preallocated")
	reservationLease.Source = "reservation"
	reservationLease.ClaimUID = "claim-uid"
	for _, testCase := range []struct {
		name  string
		lease model.Lease
	}{
		{"driver-created device lease", driverLease},
		{"placement-preallocated lease", placementLease},
		{"reservation-preallocated lease", reservationLease},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			if got := a.Plan(10_000, []model.Lease{testCase.lease}, []PodObservation{deleting}); len(got) != 0 {
				t.Fatalf("preallocated deleting pod plan = %+v, want none", got)
			}
		})
	}
}
