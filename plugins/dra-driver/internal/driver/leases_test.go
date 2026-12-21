package driver

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/dra"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	resourceapi "k8s.io/api/resource/v1"
	drapb "k8s.io/kubelet/pkg/apis/dra/v1"
)

type fakeLeaseClient struct {
	mu          sync.Mutex
	leases      map[string]model.Lease
	requestIDs  map[string]string
	next        int
	failReserve error
	operations  []string
	evidence    map[string]lease.TerminalEvidence
}

func newFakeLeaseClient() *fakeLeaseClient {
	return &fakeLeaseClient{
		leases: map[string]model.Lease{}, requestIDs: map[string]string{},
		evidence: map[string]lease.TerminalEvidence{},
	}
}

func leaseViewOf(l model.Lease) admission.LeaseView {
	return admission.LeaseView{
		ID: l.ID, PodID: l.PodID, PodUID: l.PodUID, CardID: l.Placement.CardID, Node: l.Placement.Node,
		DeviceID: l.DeviceID, PartitionID: l.PartitionID, ClaimID: l.ClaimID, AllocationID: l.AllocationID,
		ClaimUID: l.ClaimUID, Source: l.Source, State: string(l.State),
		ScheduledStartMillis: l.ScheduledStartMillis, ScheduledEndMillis: l.ScheduledEndMillis,
		HardEndMillis: l.HardEndMillis, DurationMillis: l.DurationMillis,
		StartMillis: l.StartMillis, ActivationMillis: l.ActivationMillis,
		EndMillis: l.EndMillis, LastActiveMillis: l.LastActiveMillis, MemoryMiB: l.MemoryMiB, Slices: l.Slices,
		Tenant: l.Tenant, Sensitive: l.Sensitive,
	}
}

func (f *fakeLeaseClient) Reserve(_ context.Context, req admission.AdmitRequest) (admission.LeaseResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failReserve != nil {
		return admission.LeaseResponse{}, f.failReserve
	}
	if id, ok := f.requestIDs[req.RequestID]; ok {
		return admission.LeaseResponse{Lease: leaseViewOf(f.leases[id]), Replayed: true}, nil
	}
	f.next++
	id := "lease-" + string(rune('0'+f.next))
	l := model.Lease{
		ID: id, PodID: req.Pod.ID, PodUID: req.Pod.PodUID,
		Placement: model.Placement{Node: req.Node, CardID: req.CardID},
		State:     model.LeasePending, StartMillis: 1000, LastActiveMillis: 1000,
		MemoryMiB: req.Pod.MemoryMiB, Slices: req.Pod.Slices, Tenant: req.Pod.Tenant,
		DeviceID: req.DeviceID, PartitionID: req.PartitionID, ClaimID: req.ClaimID, AllocationID: req.AllocationID,
		ClaimUID: req.ClaimUID, Source: req.Source, ScheduledStartMillis: req.ScheduledStartMillis,
		ScheduledEndMillis: req.ScheduledEndMillis, HardEndMillis: req.HardEndMillis,
		DurationMillis: req.Pod.DurationMillis, RequestID: req.RequestID,
	}
	f.leases[id] = l
	f.requestIDs[req.RequestID] = id
	return admission.LeaseResponse{Lease: leaseViewOf(l)}, nil
}

func (f *fakeLeaseClient) ActivateWithRequestID(_ context.Context, leaseID, _ string) (admission.LeaseResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	l, ok := f.leases[leaseID]
	if !ok {
		return admission.LeaseResponse{}, errors.New("not found")
	}
	if l.State == model.LeasePending {
		l.State = model.LeaseActive
		l.ActivationMillis = 1000
		f.leases[leaseID] = l
	}
	return admission.LeaseResponse{Lease: leaseViewOf(l)}, nil
}

func (f *fakeLeaseClient) CompleteWithRequestID(_ context.Context, leaseID, _ string) (admission.LeaseResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.operations = append(f.operations, "complete_request")
	l, ok := f.leases[leaseID]
	if !ok {
		return admission.LeaseResponse{}, errors.New("not found")
	}
	if l.State == model.LeaseActive {
		l.State = model.LeaseReleased
		l.EndMillis = 2000
		f.leases[leaseID] = l
	}
	return admission.LeaseResponse{Lease: leaseViewOf(l)}, nil
}

func (f *fakeLeaseClient) AbortWithRequestID(_ context.Context, leaseID, _ string) (admission.LeaseResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.operations = append(f.operations, "abort_request")
	l, ok := f.leases[leaseID]
	if !ok {
		return admission.LeaseResponse{}, errors.New("not found")
	}
	if l.State == model.LeaseActive || l.State == model.LeasePending {
		l.State = model.LeaseFailed
		l.EndMillis = 2000
		f.leases[leaseID] = l
	}
	return admission.LeaseResponse{Lease: leaseViewOf(l)}, nil
}

func (f *fakeLeaseClient) CompleteWithEvidence(_ context.Context, leaseID, _ string, evidence lease.TerminalEvidence) (admission.LeaseResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.operations = append(f.operations, "complete_evidence")
	f.evidence[leaseID] = evidence
	l, ok := f.leases[leaseID]
	if !ok {
		return admission.LeaseResponse{}, errors.New("not found")
	}
	if l.State == model.LeaseActive {
		l.State = model.LeaseReleased
		l.EndMillis = 2000
		f.leases[leaseID] = l
	}
	return admission.LeaseResponse{Lease: leaseViewOf(l)}, nil
}

func (f *fakeLeaseClient) AbortWithEvidence(_ context.Context, leaseID, _ string, evidence lease.TerminalEvidence) (admission.LeaseResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.operations = append(f.operations, "abort_evidence")
	f.evidence[leaseID] = evidence
	l, ok := f.leases[leaseID]
	if !ok {
		return admission.LeaseResponse{}, errors.New("not found")
	}
	if l.State == model.LeaseActive || l.State == model.LeasePending {
		l.State = model.LeaseFailed
		l.EndMillis = 2000
		f.leases[leaseID] = l
	}
	return admission.LeaseResponse{Lease: leaseViewOf(l)}, nil
}

func (f *fakeLeaseClient) StatusLeases(context.Context) ([]model.Lease, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]model.Lease, 0, len(f.leases))
	for _, l := range f.leases {
		out = append(out, l)
	}
	return out, nil
}

func (f *fakeLeaseClient) snapshot(leaseID string) model.Lease {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.leases[leaseID]
}

func TestStrictUnprepareSendsTerminalEvidenceForActiveAndPendingLeases(t *testing.T) {
	for _, tc := range []struct {
		name       string
		strict     bool
		wantOps    []string
		wantEvents bool
	}{
		{name: "legacy default keeps request-only path", strict: false, wantOps: []string{"complete_request", "abort_request"}},
		{name: "strict sends caller-attested evidence", strict: true, wantOps: []string{"complete_evidence", "abort_evidence"}, wantEvents: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			allocator := testAllocator(t)
			writer := &CDIWriter{Dir: t.TempDir(), DriverName: testDriver, DeviceNodePrefix: "/dev/gpu-reconcile-fake-"}
			server, err := NewServer(testDriver, testNode, allocator, writer, nil, nil, slog.Default())
			if err != nil {
				t.Fatal(err)
			}
			leases := newFakeLeaseClient()
			leases.leases["lease-active"] = model.Lease{
				ID: "lease-active", PodUID: "pod-active", PodID: "pod-1",
				Placement: model.Placement{Node: testNode, CardID: "gpu-0"},
				State:     model.LeaseActive, DeviceID: testNode + "/gpu-0", StartMillis: 1000,
			}
			leases.leases["lease-pending"] = model.Lease{
				ID: "lease-pending", PodUID: "pod-pending", PodID: "pod-2",
				Placement: model.Placement{Node: testNode, CardID: "gpu-1"},
				State:     model.LeasePending, DeviceID: testNode + "/gpu-1", StartMillis: 1000,
			}
			server.SetLeaseClient(leases, "")
			server.SetRequireTerminalEvidence(tc.strict)
			entries := []StateEntry{
				{ClaimUID: "claim-uid", PodUID: "pod-active", Pool: testNode, Device: "gpu-0", Generation: 1, LeaseID: "lease-active"},
				{ClaimUID: "claim-uid", PodUID: "pod-pending", Pool: testNode, Device: "gpu-1", Generation: 1, LeaseID: "lease-pending"},
			}
			if err := server.releaseClaimLeases(context.Background(), "claim-uid", entries); err != nil {
				t.Fatalf("releaseClaimLeases: %v", err)
			}
			if len(leases.operations) != len(tc.wantOps) {
				t.Fatalf("operations = %v, want %v", leases.operations, tc.wantOps)
			}
			for i, want := range tc.wantOps {
				if leases.operations[i] != want {
					t.Fatalf("operations = %v, want %v", leases.operations, tc.wantOps)
				}
			}
			if leases.snapshot("lease-active").State != model.LeaseReleased {
				t.Fatalf("active lease after release = %+v", leases.snapshot("lease-active"))
			}
			if leases.snapshot("lease-pending").State != model.LeaseFailed {
				t.Fatalf("pending lease after release = %+v", leases.snapshot("lease-pending"))
			}
			if !tc.wantEvents {
				if len(leases.evidence) != 0 {
					t.Fatalf("legacy release recorded evidence: %+v", leases.evidence)
				}
				return
			}
			for _, leaseID := range []string{"lease-active", "lease-pending"} {
				got, ok := leases.evidence[leaseID]
				if !ok || !got.PodGone || !got.DeviceReleased || got.ObservedAtMillis <= 0 {
					t.Fatalf("evidence[%s] = %+v ok=%v, want PodGone+DeviceReleased with positive timestamp", leaseID, got, ok)
				}
			}
		})
	}
}

func TestStrictUnprepareDoesNotSendEvidenceWhenCDIRemoveFails(t *testing.T) {
	allocator := testAllocator(t)
	dir := t.TempDir()
	writer := &CDIWriter{Dir: dir, DriverName: testDriver, DeviceNodePrefix: "/dev/gpu-reconcile-fake-"}
	state := &StateStore{Path: filepath.Join(t.TempDir(), "state.json")}
	if err := state.Add(StateEntry{ClaimUID: "claim-uid", PodUID: "pod-1", Pool: testNode, Device: "gpu-0", Generation: 1, LeaseID: "lease-active"}); err != nil {
		t.Fatal(err)
	}
	// Make CDI removal fail by placing a non-empty directory at the spec path.
	specPath := writer.specPath("claim-uid")
	if err := os.MkdirAll(specPath, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(specPath, "keep"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	server, err := NewServer(testDriver, testNode, allocator, writer, state, nil, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	leases := newFakeLeaseClient()
	leases.leases["lease-active"] = model.Lease{
		ID: "lease-active", PodUID: "pod-1", PodID: "pod-1",
		Placement: model.Placement{Node: testNode, CardID: "gpu-0"},
		State:     model.LeaseActive, DeviceID: testNode + "/gpu-0", StartMillis: 1000,
	}
	server.SetLeaseClient(leases, "")
	server.SetRequireTerminalEvidence(true)
	resp, err := server.NodeUnprepareResources(context.Background(), &drapb.NodeUnprepareResourcesRequest{
		Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-1", Uid: "claim-uid"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Claims["claim-uid"].Error == "" {
		t.Fatal("unprepare succeeded despite CDI removal failure")
	}
	if len(leases.operations) != 0 || len(leases.evidence) != 0 {
		t.Fatalf("lease operations=%v evidence=%v before CDI release", leases.operations, leases.evidence)
	}
	if leases.snapshot("lease-active").State != model.LeaseActive {
		t.Fatalf("lease changed after failed CDI removal: %+v", leases.snapshot("lease-active"))
	}
}

func TestPrepareAndUnprepareBindExactDeviceLease(t *testing.T) {
	allocator := testAllocator(t)
	statePath := filepath.Join(t.TempDir(), "state.json")
	state := &StateStore{Path: statePath}
	dir := t.TempDir()
	writer := &CDIWriter{Dir: dir, DriverName: testDriver, DeviceNodePrefix: "/dev/gpu-reconcile-fake-"}
	claim := allocatedClaim("claim-uid-1", driverResult("gpu-1"))
	claim.Annotations = map[string]string{annotationAllocationID: "alloc-1"}
	getClaim := func(context.Context, string, string) (*resourceapi.ResourceClaim, error) { return claim, nil }
	server, err := NewServer(testDriver, testNode, allocator, writer, state, getClaim, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	leases := newFakeLeaseClient()
	leases.leases["lease-pre"] = model.Lease{
		ID: "lease-pre", PodID: "pod-1", PodUID: "pod-uid-1",
		Placement: model.Placement{Node: testNode, CardID: "gpu-1"},
		State:     model.LeasePending, DeviceID: testNode + "/gpu-1", ClaimID: "default/claim-1",
		AllocationID: "alloc-1", ClaimUID: "claim-uid-1", Source: "placement",
		Slices: 1, MemoryMiB: 8192, Tenant: "tenant-a", StartMillis: 1000, LastActiveMillis: 1000,
	}
	server.SetLeaseClient(leases, "tenant-a")
	ctx := context.Background()
	resp, err := server.NodePrepareResources(ctx, &drapb.NodePrepareResourcesRequest{
		Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-1", Uid: "claim-uid-1"}},
	})
	if err != nil || resp.Claims["claim-uid-1"].Error != "" {
		t.Fatalf("prepare resp=%+v err=%v", resp, err)
	}
	if len(leases.leases) != 1 {
		t.Fatalf("leases = %+v, want 1", leases.leases)
	}
	var lease model.Lease
	for _, l := range leases.leases {
		lease = l
	}
	if lease.State != model.LeaseActive || lease.PodUID != "pod-uid-1" || lease.Placement.CardID != "gpu-1" ||
		lease.Placement.Node != testNode || lease.DeviceID != testNode+"/gpu-1" || lease.Tenant != "tenant-a" {
		t.Fatalf("lease = %+v", lease)
	}
	entries, err := state.Load()
	if err != nil || len(entries) != 1 || entries[0].LeaseID != lease.ID {
		t.Fatalf("state = %+v err=%v", entries, err)
	}
	if _, err := os.Stat(writer.specPath("claim-uid-1")); err != nil {
		t.Fatalf("CDI spec missing: %v", err)
	}
	// Re-prepare must replay the same lease and keep one state entry.
	resp, err = server.NodePrepareResources(ctx, &drapb.NodePrepareResourcesRequest{
		Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-1", Uid: "claim-uid-1"}},
	})
	if err != nil || resp.Claims["claim-uid-1"].Error != "" {
		t.Fatalf("re-prepare resp=%+v err=%v", resp, err)
	}
	if len(leases.leases) != 1 {
		t.Fatalf("re-prepare created duplicate leases: %+v", leases.leases)
	}
	// Unprepare completes the active lease and removes state/CDI.
	unprepareResp, err := server.NodeUnprepareResources(ctx, &drapb.NodeUnprepareResourcesRequest{
		Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-1", Uid: "claim-uid-1"}},
	})
	if err != nil || unprepareResp.Claims["claim-uid-1"].Error != "" {
		t.Fatalf("unprepare resp=%+v err=%v", unprepareResp, err)
	}
	if got := leases.snapshot(lease.ID); got.State != model.LeaseReleased {
		t.Fatalf("lease after unprepare = %+v", got)
	}
	if _, err := os.Stat(writer.specPath("claim-uid-1")); !os.IsNotExist(err) {
		t.Fatalf("CDI spec still exists: %v", err)
	}
	if entries, _ := state.Load(); len(entries) != 0 {
		t.Fatalf("state after unprepare = %+v", entries)
	}
}

func TestPrepareLeaseConflictFailsClosedWithoutCDI(t *testing.T) {
	allocator := testAllocator(t)
	dir := t.TempDir()
	writer := &CDIWriter{Dir: dir, DriverName: testDriver, DeviceNodePrefix: "/dev/gpu-reconcile-fake-"}
	claim := allocatedClaim("claim-uid-1", driverResult("gpu-0"))
	getClaim := func(context.Context, string, string) (*resourceapi.ResourceClaim, error) { return claim, nil }
	server, err := NewServer(testDriver, testNode, allocator, writer, nil, getClaim, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	leases := newFakeLeaseClient()
	leases.failReserve = errors.New("gate: measured_shortfall")
	server.SetLeaseClient(leases, "")
	resp, err := server.NodePrepareResources(context.Background(), &drapb.NodePrepareResourcesRequest{
		Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-1", Uid: "claim-uid-1"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Claims["claim-uid-1"].Error == "" {
		t.Fatal("prepare succeeded despite lease conflict")
	}
	if _, err := os.Stat(writer.specPath("claim-uid-1")); !os.IsNotExist(err) {
		t.Fatalf("CDI spec exists after lease conflict: %v", err)
	}
	for _, claim := range allocator.Claims() {
		if claim.State == dra.ClaimAllocated {
			t.Fatalf("allocator retained allocated claim after lease conflict: %+v", claim)
		}
	}
}

func TestMappedPartitionLeaseCarriesPartitionIdentity(t *testing.T) {
	mappings, err := dra.ParseCardMappings([]byte(`{"devices":[{"pool":"node-a","device":"gpu-0","partition_id":"part-0","node":"node-a","card_id":"node-a/card-0","form":"whole","memory_mib":4096,"slice_count":1}]}`))
	if err != nil {
		t.Fatal(err)
	}
	devices, err := mappings.Devices(testNode, testNode)
	if err != nil {
		t.Fatal(err)
	}
	allocator, err := dra.New([]dra.Pool{{ID: testNode, Node: testNode, Generation: 1, Devices: devices}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	writer := &CDIWriter{Dir: t.TempDir(), DriverName: testDriver, DeviceNodePrefix: "/dev/gpu-reconcile-fake-"}
	claim := allocatedClaim("claim-uid-1", driverResult("gpu-0"))
	claim.Annotations = map[string]string{annotationAllocationID: "alloc-part"}
	getClaim := func(context.Context, string, string) (*resourceapi.ResourceClaim, error) { return claim, nil }
	server, err := NewServer(testDriver, testNode, allocator, writer, nil, getClaim, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	leases := newFakeLeaseClient()
	leases.leases["lease-part"] = model.Lease{
		ID: "lease-part", PodID: "pod-1", PodUID: "pod-uid-1",
		Placement: model.Placement{Node: testNode, CardID: "node-a/card-0"},
		State:     model.LeasePending, DeviceID: testNode + "/gpu-0", PartitionID: "part-0",
		ClaimID: "default/claim-1", AllocationID: "alloc-part", ClaimUID: "claim-uid-1",
		Source: "placement", Slices: 1, MemoryMiB: 4096, StartMillis: 1000, LastActiveMillis: 1000,
	}
	server.SetLeaseClient(leases, "")
	resp, err := server.NodePrepareResources(context.Background(), &drapb.NodePrepareResourcesRequest{
		Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-1", Uid: "claim-uid-1"}},
	})
	if err != nil || resp.Claims["claim-uid-1"].Error != "" {
		t.Fatalf("prepare resp=%+v err=%v", resp, err)
	}
	for _, l := range leases.leases {
		if l.Placement.CardID != "node-a/card-0" || l.PartitionID != "part-0" || l.DeviceID != testNode+"/gpu-0" {
			t.Fatalf("partition lease = %+v", l)
		}
	}
}
