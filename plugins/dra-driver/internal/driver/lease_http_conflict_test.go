package driver

import (
	"context"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	admissionclient "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission/client"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/dra"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	resourceapi "k8s.io/api/resource/v1"
	"k8s.io/apimachinery/pkg/types"
	drapb "k8s.io/kubelet/pkg/apis/dra/v1"
)

// leaseHTTPFixture wires a real admission handler over loopback HTTP, a file
// journal, a synthetic DRA allocator, and a driver server that adopts
// preallocated placement leases from that admission service.
type leaseHTTPFixture struct {
	t         *testing.T
	strict    bool
	store     *lease.Store
	client    *admissionclient.Client
	allocator *dra.Allocator
	writer    *CDIWriter
	state     *StateStore
	server    *Server
	claims    map[string]*resourceapi.ResourceClaim
}

func newLeaseHTTPFixture(t *testing.T, strict bool) *leaseHTTPFixture {
	t.Helper()
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	handler, err := admission.NewHandler(admission.Config{
		Store: store,
		Gate:  reconcile.Gate{Disabled: true},
		Cards: driverTestCards{
			{ID: "gpu-0", Node: testNode, SliceCount: 1, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192},
			{ID: "gpu-1", Node: testNode, SliceCount: 1, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192},
		},
		Devices: admission.StaticDeviceSource{
			{PoolID: testNode, DeviceID: "gpu-0", CardID: "gpu-0"},
			{PoolID: testNode, DeviceID: "gpu-1", CardID: "gpu-1"},
		},
		RequireTerminalEvidence: strict,
		Now:                     func() int64 { return time.Now().UnixMilli() },
	})
	if err != nil {
		t.Fatal(err)
	}
	httpServer := httptest.NewServer(handler.Mux())
	t.Cleanup(httpServer.Close)
	client, err := admissionclient.New(httpServer.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	f := &leaseHTTPFixture{
		t:         t,
		strict:    strict,
		store:     store,
		client:    client,
		allocator: testAllocator(t),
		writer:    &CDIWriter{Dir: t.TempDir(), DriverName: testDriver, DeviceNodePrefix: "/dev/gpu-reconcile-fake-"},
		state:     &StateStore{Path: filepath.Join(t.TempDir(), "state.json")},
		claims:    map[string]*resourceapi.ResourceClaim{},
	}
	server, err := NewServer(testDriver, testNode, f.allocator, f.writer, f.state,
		func(_ context.Context, namespace, name string) (*resourceapi.ResourceClaim, error) {
			claim, ok := f.claims[namespace+"/"+name]
			if !ok {
				return nil, fmt.Errorf("claim %s/%s is not configured", namespace, name)
			}
			return claim, nil
		}, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	server.SetLeaseClient(client, "")
	if strict {
		server.SetRequireTerminalEvidence(true)
	}
	f.server = server
	return f
}

func (f *leaseHTTPFixture) addClaim(name, uid, podUID, allocationID, device string) {
	f.t.Helper()
	claim := allocatedClaim(uid, driverResult(device))
	claim.Name = name
	claim.Annotations = map[string]string{annotationAllocationID: allocationID}
	claim.Status.ReservedFor = []resourceapi.ResourceClaimConsumerReference{{
		Resource: "pods", Name: "pod-" + name, UID: types.UID(podUID),
	}}
	f.claims[claim.Namespace+"/"+claim.Name] = claim
}

// reserve creates a pending placement lease for the exact canonical device
// identity node-a/<device> mapped to canonical card <cardID>.
func (f *leaseHTTPFixture) reserve(device, cardID, podID, podUID, claimID, allocationID, requestID string) admission.LeaseResponse {
	f.t.Helper()
	resp, err := f.client.Reserve(context.Background(), admission.AdmitRequest{
		Pod:  protocol.Pod{ID: podID, PodUID: podUID, Slices: 1, MemoryMiB: 8192},
		Node: testNode, CardID: cardID, DeviceID: testNode + "/" + device,
		ClaimID: claimID, AllocationID: allocationID, Source: "placement",
		RequestID: requestID,
	})
	if err != nil {
		f.t.Fatalf("reserve %s: %v", requestID, err)
	}
	return resp
}

func (f *leaseHTTPFixture) bind(leaseID, claimID, claimUID, podUID, requestID string) {
	f.t.Helper()
	if _, err := f.client.BindWithRequestID(context.Background(), admission.BindRequest{
		LeaseID: leaseID, ClaimID: claimID, ClaimUID: claimUID, PodUID: podUID, RequestID: requestID,
	}); err != nil {
		f.t.Fatalf("bind %s: %v", requestID, err)
	}
}

func (f *leaseHTTPFixture) prepare(name, uid string) *drapb.NodePrepareResourceResponse {
	f.t.Helper()
	resp, err := f.server.NodePrepareResources(context.Background(), &drapb.NodePrepareResourcesRequest{
		Claims: []*drapb.Claim{{Namespace: "default", Name: name, Uid: uid}},
	})
	if err != nil {
		f.t.Fatalf("NodePrepareResources %s: %v", name, err)
	}
	return resp.Claims[uid]
}

func (f *leaseHTTPFixture) unprepare(name, uid string) *drapb.NodeUnprepareResourceResponse {
	f.t.Helper()
	resp, err := f.server.NodeUnprepareResources(context.Background(), &drapb.NodeUnprepareResourcesRequest{
		Claims: []*drapb.Claim{{Namespace: "default", Name: name, Uid: uid}},
	})
	if err != nil {
		f.t.Fatalf("NodeUnprepareResources %s: %v", name, err)
	}
	return resp.Claims[uid]
}

func (f *leaseHTTPFixture) leases() []model.Lease {
	f.t.Helper()
	leases, err := f.client.StatusLeases(context.Background())
	if err != nil {
		f.t.Fatalf("StatusLeases: %v", err)
	}
	sort.Slice(leases, func(i, j int) bool { return leases[i].ID < leases[j].ID })
	return leases
}

func (f *leaseHTTPFixture) cdiFiles() []string {
	f.t.Helper()
	entries, err := os.ReadDir(f.writer.Dir)
	if err != nil {
		f.t.Fatalf("read CDI dir: %v", err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func (f *leaseHTTPFixture) stateEntries() []StateEntry {
	f.t.Helper()
	entries, err := f.state.Load()
	if err != nil {
		f.t.Fatalf("load state: %v", err)
	}
	return entries
}

func leaseByID(t *testing.T, leases []model.Lease, id string) model.Lease {
	t.Helper()
	for _, item := range leases {
		if item.ID == id {
			return item
		}
	}
	t.Fatalf("lease %q not found in %+v", id, leases)
	return model.Lease{}
}

// TestPrepareConflictsWithLivePendingAdmissionLeaseAndRecoversAfterAbort
// creates a live pending placement lease on exact device node-a/gpu-1 through
// the admission HTTP API, then drives the DRA driver to prepare a different
// claim allocated the same device. The prepare must fail closed without
// writing CDI, retaining an allocator claim, or mutating the admission lease.
// After the conflicting lease is aborted through admission HTTP, a fresh
// preallocated lease lets the second claim prepare and bind successfully.
func TestPrepareConflictsWithLivePendingAdmissionLeaseAndRecoversAfterAbort(t *testing.T) {
	f := newLeaseHTTPFixture(t, false)
	other := f.reserve("gpu-1", "gpu-1", "pod-1", "pod-uid-1", "default/claim-1", "alloc-1", "reserve-claim-1")
	f.bind(other.Lease.ID, "default/claim-1", "claim-uid-1", "", "bind-claim-1-claim")
	f.bind(other.Lease.ID, "", "", "pod-uid-1", "bind-claim-1-pod")

	f.addClaim("claim-2", "claim-uid-2", "pod-uid-2", "alloc-2", "gpu-1")

	leasesBefore := f.leases()
	cdiBefore := f.cdiFiles()
	claimsBefore := f.allocator.Claims()
	stateBefore := f.stateEntries()

	prepared := f.prepare("claim-2", "claim-uid-2")
	if prepared == nil || prepared.Error == "" {
		t.Fatalf("prepare claim-2 = %+v, want fail-closed conflict error", prepared)
	}
	if !strings.Contains(prepared.Error, "protected by an external holder") {
		t.Fatalf("prepare claim-2 error = %q, want external-holder protection", prepared.Error)
	}
	if got := f.cdiFiles(); !slices.Equal(got, cdiBefore) {
		t.Fatalf("CDI files changed on conflict: got %v, want %v", got, cdiBefore)
	}
	if _, err := os.Stat(f.writer.specPath("claim-uid-2")); !os.IsNotExist(err) {
		t.Fatalf("claim-2 CDI spec exists after conflict: %v", err)
	}
	if got := f.allocator.Claims(); !slices.Equal(got, claimsBefore) {
		t.Fatalf("allocator claims changed on conflict: got %+v, want %+v", got, claimsBefore)
	}
	if got := f.stateEntries(); !slices.Equal(got, stateBefore) {
		t.Fatalf("prepared state changed on conflict: got %+v, want %+v", got, stateBefore)
	}
	if got := f.leases(); !reflect.DeepEqual(got, leasesBefore) {
		t.Fatalf("admission leases changed on conflict: got %+v, want %+v", got, leasesBefore)
	}
	if leasesBefore[0].State != model.LeasePending || leasesBefore[0].DeviceID != testNode+"/gpu-1" ||
		leasesBefore[0].Placement.CardID != "gpu-1" || leasesBefore[0].ClaimUID != "claim-uid-1" ||
		leasesBefore[0].PodUID != "pod-uid-1" {
		t.Fatalf("conflicting lease = %+v, want bound pending exact-device lease", leasesBefore[0])
	}

	// Releasing the conflicting pending lease through admission HTTP frees the
	// device; claim-2 then reserves its own preallocated lease and prepares.
	if _, err := f.client.AbortWithRequestID(context.Background(), other.Lease.ID, "abort-claim-1"); err != nil {
		t.Fatalf("abort conflicting lease: %v", err)
	}
	leases := f.leases()
	if len(leases) != 1 || leases[0].State != model.LeaseFailed {
		t.Fatalf("leases after abort = %+v, want one failed lease", leases)
	}

	own := f.reserve("gpu-1", "gpu-1", "pod-2", "pod-uid-2", "default/claim-2", "alloc-2", "reserve-claim-2")
	f.bind(own.Lease.ID, "default/claim-2", "claim-uid-2", "", "bind-claim-2-claim")
	f.bind(own.Lease.ID, "", "", "pod-uid-2", "bind-claim-2-pod")
	prepared = f.prepare("claim-2", "claim-uid-2")
	if prepared == nil || prepared.Error != "" {
		t.Fatalf("prepare claim-2 after lease release = %+v, want success", prepared)
	}
	leases = f.leases()
	active := leaseByID(t, leases, own.Lease.ID)
	if active.State != model.LeaseActive || active.DeviceID != testNode+"/gpu-1" ||
		active.Placement.CardID != "gpu-1" || active.ClaimID != "default/claim-2" ||
		active.ClaimUID != "claim-uid-2" || active.PodUID != "pod-uid-2" {
		t.Fatalf("claim-2 lease after prepare = %+v, want bound active exact-device lease", active)
	}
	if _, err := os.Stat(f.writer.specPath("claim-uid-2")); err != nil {
		t.Fatalf("claim-2 CDI spec missing after prepare: %v", err)
	}
	entries := f.stateEntries()
	if len(entries) != 1 || entries[0].ClaimUID != "claim-uid-2" || entries[0].Device != "gpu-1" ||
		entries[0].LeaseID != own.Lease.ID {
		t.Fatalf("prepared state after claim-2 prepare = %+v, want lease %s", entries, own.Lease.ID)
	}
	allocated, ok := f.allocator.Get("claim-uid-2/gpu-1")
	if !ok || allocated.State != dra.ClaimAllocated || allocated.DeviceID != "gpu-1" {
		t.Fatalf("allocator claim after claim-2 prepare = %+v ok=%v, want allocated gpu-1", allocated, ok)
	}
}

// TestPrepareConflictsWithActiveLeaseAndStrictUnprepareAllowsNewPrepare runs
// claim-1 through the driver so its placement lease becomes active and its CDI
// and prepared state are committed. A second claim allocated the same device
// must fail closed. Strict unprepare then supplies terminal evidence (accepted
// by the strict admission handler and persisted for the active lease),
// releases the device, and lets the second claim prepare with a new lease.
func TestPrepareConflictsWithActiveLeaseAndStrictUnprepareAllowsNewPrepare(t *testing.T) {
	f := newLeaseHTTPFixture(t, true)
	first := f.reserve("gpu-1", "gpu-1", "pod-1", "pod-uid-1", "default/claim-1", "alloc-1", "reserve-claim-1")
	f.bind(first.Lease.ID, "default/claim-1", "claim-uid-1", "", "bind-claim-1-claim")
	f.bind(first.Lease.ID, "", "", "pod-uid-1", "bind-claim-1-pod")
	f.addClaim("claim-1", "claim-uid-1", "pod-uid-1", "alloc-1", "gpu-1")

	prepared := f.prepare("claim-1", "claim-uid-1")
	if prepared == nil || prepared.Error != "" {
		t.Fatalf("prepare claim-1 = %+v, want success", prepared)
	}
	active := leaseByID(t, f.leases(), first.Lease.ID)
	if active.State != model.LeaseActive || active.DeviceID != testNode+"/gpu-1" {
		t.Fatalf("claim-1 lease = %+v, want active exact-device lease", active)
	}
	cdiBefore := f.cdiFiles()
	stateBefore := f.stateEntries()
	leasesBefore := f.leases()
	claimsBefore := f.allocator.Claims()
	if len(cdiBefore) != 1 || len(stateBefore) != 1 || stateBefore[0].LeaseID != first.Lease.ID {
		t.Fatalf("claim-1 prepare did not commit CDI/state: cdi=%v state=%+v", cdiBefore, stateBefore)
	}

	f.addClaim("claim-2", "claim-uid-2", "pod-uid-2", "alloc-2", "gpu-1")
	conflict := f.prepare("claim-2", "claim-uid-2")
	if conflict == nil || conflict.Error == "" ||
		(!strings.Contains(conflict.Error, "already claimed") && !strings.Contains(conflict.Error, "protected by an external holder")) {
		t.Fatalf("prepare claim-2 = %+v, want fail-closed conflict error", conflict)
	}
	if got := f.cdiFiles(); !slices.Equal(got, cdiBefore) {
		t.Fatalf("CDI files changed on conflict: got %v, want %v", got, cdiBefore)
	}
	if _, err := os.Stat(f.writer.specPath("claim-uid-2")); !os.IsNotExist(err) {
		t.Fatalf("claim-2 CDI spec exists after conflict: %v", err)
	}
	if got := f.allocator.Claims(); !slices.Equal(got, claimsBefore) {
		t.Fatalf("allocator claims changed on conflict: got %+v, want %+v", got, claimsBefore)
	}
	if got := f.stateEntries(); !slices.Equal(got, stateBefore) {
		t.Fatalf("prepared state changed on conflict: got %+v, want %+v", got, stateBefore)
	}
	if got := f.leases(); !reflect.DeepEqual(got, leasesBefore) {
		t.Fatalf("admission leases changed on conflict: got %+v, want %+v", got, leasesBefore)
	}

	unprepared := f.unprepare("claim-1", "claim-uid-1")
	if unprepared == nil || unprepared.Error != "" {
		t.Fatalf("strict unprepare claim-1 = %+v, want success", unprepared)
	}
	released := leaseByID(t, f.leases(), first.Lease.ID)
	if released.State != model.LeaseReleased || released.EndMillis <= 0 {
		t.Fatalf("claim-1 lease after strict unprepare = %+v, want released with end time", released)
	}
	evidence, ok := f.store.TerminalEvidenceFor(first.Lease.ID)
	if !ok || !evidence.PodGone || !evidence.DeviceReleased || evidence.ObservedAtMillis <= 0 {
		t.Fatalf("terminal evidence for %s = %+v ok=%v, want full PodGone+DeviceReleased evidence", first.Lease.ID, evidence, ok)
	}
	if files := f.cdiFiles(); len(files) != 0 {
		t.Fatalf("CDI files after strict unprepare = %v, want none", files)
	}
	if entries := f.stateEntries(); len(entries) != 0 {
		t.Fatalf("prepared state after strict unprepare = %+v, want none", entries)
	}
	if claim, ok := f.allocator.Get("claim-uid-1/gpu-1"); !ok || claim.State != dra.ClaimReleased {
		t.Fatalf("allocator claim after strict unprepare = %+v ok=%v, want released", claim, ok)
	}

	second := f.reserve("gpu-1", "gpu-1", "pod-2", "pod-uid-2", "default/claim-2", "alloc-2", "reserve-claim-2")
	f.bind(second.Lease.ID, "default/claim-2", "claim-uid-2", "", "bind-claim-2-claim")
	f.bind(second.Lease.ID, "", "", "pod-uid-2", "bind-claim-2-pod")
	prepared = f.prepare("claim-2", "claim-uid-2")
	if prepared == nil || prepared.Error != "" {
		t.Fatalf("prepare claim-2 after strict unprepare = %+v, want success", prepared)
	}
	bound := leaseByID(t, f.leases(), second.Lease.ID)
	if bound.State != model.LeaseActive || bound.DeviceID != testNode+"/gpu-1" ||
		bound.Placement.CardID != "gpu-1" || bound.ClaimID != "default/claim-2" ||
		bound.ClaimUID != "claim-uid-2" || bound.PodUID != "pod-uid-2" {
		t.Fatalf("claim-2 lease after prepare = %+v, want bound active exact-device lease", bound)
	}
	entries := f.stateEntries()
	if len(entries) != 1 || entries[0].ClaimUID != "claim-uid-2" || entries[0].LeaseID != second.Lease.ID {
		t.Fatalf("prepared state after claim-2 prepare = %+v, want lease %s", entries, second.Lease.ID)
	}
	if _, err := os.Stat(f.writer.specPath("claim-uid-2")); err != nil {
		t.Fatalf("claim-2 CDI spec missing after prepare: %v", err)
	}
	allocated, ok := f.allocator.Get("claim-uid-2/gpu-1")
	if !ok || allocated.State != dra.ClaimAllocated || allocated.DeviceID != "gpu-1" {
		t.Fatalf("allocator claim after claim-2 prepare = %+v ok=%v, want allocated gpu-1", allocated, ok)
	}
}

// TestPrepareRejectsMismatchedPreallocatedLeaseAgainstAdmissionHTTP covers
// live leases that name the same claim/allocation/device but carry a stale
// claim UID or a different Pod UID. Because the protector excludes leases for
// the same claim intent, these conflicts must be caught at the lease-binding
// step and rolled back without CDI, state, or an allocated device.
func TestPrepareRejectsMismatchedPreallocatedLeaseAgainstAdmissionHTTP(t *testing.T) {
	for _, tc := range []struct {
		name          string
		leaseClaimUID string
		leasePodUID   string
		wantError     string
	}{
		{name: "claim UID mismatch", leaseClaimUID: "claim-uid-stale", leasePodUID: "pod-uid-2", wantError: "belongs to claim UID"},
		{name: "pod UID mismatch", leaseClaimUID: "claim-uid-2", leasePodUID: "pod-uid-other", wantError: "belongs to pod UID"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newLeaseHTTPFixture(t, false)
			f.addClaim("claim-2", "claim-uid-2", "pod-uid-2", "alloc-2", "gpu-1")
			live := f.reserve("gpu-1", "gpu-1", "pod-2", tc.leasePodUID, "default/claim-2", "alloc-2", "reserve-mismatch")
			f.bind(live.Lease.ID, "default/claim-2", tc.leaseClaimUID, tc.leasePodUID, "bind-mismatch")

			leasesBefore := f.leases()
			cdiBefore := f.cdiFiles()
			stateBefore := f.stateEntries()

			prepared := f.prepare("claim-2", "claim-uid-2")
			if prepared == nil || !strings.Contains(prepared.Error, tc.wantError) {
				t.Fatalf("prepare claim-2 = %+v, want error containing %q", prepared, tc.wantError)
			}
			if got := f.cdiFiles(); !slices.Equal(got, cdiBefore) {
				t.Fatalf("CDI files changed on mismatch: got %v, want %v", got, cdiBefore)
			}
			if got := f.stateEntries(); !slices.Equal(got, stateBefore) {
				t.Fatalf("prepared state changed on mismatch: got %+v, want %+v", got, stateBefore)
			}
			for _, claim := range f.allocator.Claims() {
				if claim.State == dra.ClaimAllocated {
					t.Fatalf("allocator retained allocated claim after mismatch: %+v", claim)
				}
			}
			pool, ok := f.allocator.Pool(testNode)
			if !ok {
				t.Fatal("allocator pool missing")
			}
			for _, device := range pool.Devices {
				if device.ID == "gpu-1" && device.ClaimUID != "" {
					t.Fatalf("device gpu-1 retained claim %q after mismatch", device.ClaimUID)
				}
			}
			if got := f.leases(); !reflect.DeepEqual(got, leasesBefore) {
				t.Fatalf("admission leases changed on mismatch: got %+v, want %+v", got, leasesBefore)
			}
		})
	}
}

// TestStrictUnprepareTerminalizesPendingLeaseAgainstAdmissionHTTP exercises the
// pending-lease strict unprepare path against the real admission HTTP service:
// NodeUnprepareResources must abort the pending lease (with evidence supplied by
// the driver) and drop its prepared-state entry.
func TestStrictUnprepareTerminalizesPendingLeaseAgainstAdmissionHTTP(t *testing.T) {
	f := newLeaseHTTPFixture(t, true)
	pending := f.reserve("gpu-1", "gpu-1", "pod-1", "pod-uid-1", "default/claim-1", "alloc-1", "reserve-pending")
	f.bind(pending.Lease.ID, "default/claim-1", "claim-uid-1", "", "bind-pending-claim")
	f.bind(pending.Lease.ID, "", "", "pod-uid-1", "bind-pending-pod")
	if err := f.state.Add(StateEntry{
		ClaimUID: "claim-uid-1", PodUID: "pod-uid-1", Pool: testNode, Device: "gpu-1", Generation: 1,
		LeaseID: pending.Lease.ID,
	}); err != nil {
		t.Fatal(err)
	}

	unprepared := f.unprepare("claim-1", "claim-uid-1")
	if unprepared == nil || unprepared.Error != "" {
		t.Fatalf("strict unprepare pending lease = %+v, want success", unprepared)
	}
	leases := f.leases()
	if len(leases) != 1 || leases[0].ID != pending.Lease.ID || leases[0].State != model.LeaseFailed || leases[0].EndMillis <= 0 {
		t.Fatalf("leases after pending strict unprepare = %+v, want one failed lease", leases)
	}
	if entries := f.stateEntries(); len(entries) != 0 {
		t.Fatalf("prepared state after pending strict unprepare = %+v, want none", entries)
	}
}
