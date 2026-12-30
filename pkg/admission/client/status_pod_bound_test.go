package client

import (
	"context"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func TestClientStatusPreservesPodBoundMillis(t *testing.T) {
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	var now atomic.Int64
	now.Store(1500)
	handler, err := admission.NewHandler(admission.Config{
		Store:             store,
		Gate:              reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		AllowRequestCards: true,
		Now:               func() int64 { return now.Load() },
	})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler.Mux())
	t.Cleanup(server.Close)
	c, err := New(server.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	reserved, err := c.Reserve(ctx, admission.AdmitRequest{
		Pod:       protocol.Pod{ID: "pod-bound-status", Slices: 1, MemoryMiB: 1024},
		Card:      testCard(),
		RequestID: "status-pod-bound",
	})
	if err != nil {
		t.Fatalf("Reserve: %v", err)
	}
	if reserved.Lease.PodBoundMillis != 0 {
		t.Fatalf("unbound reservation pod_bound_millis = %d, want 0", reserved.Lease.PodBoundMillis)
	}
	now.Store(1700)
	bound, err := c.BindWithRequestID(ctx, admission.BindRequest{
		LeaseID: reserved.Lease.ID, PodUID: "pod-uid-status", RequestID: "bind-status-pod-bound",
	})
	if err != nil {
		t.Fatalf("BindWithRequestID: %v", err)
	}
	if bound.Lease.PodBoundMillis != 1700 || bound.Lease.PodUID != "pod-uid-status" {
		t.Fatalf("bind response lease = %+v, want pod_bound_millis 1700", bound.Lease)
	}
	status, err := c.Status(ctx)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if len(status.Leases) != 1 || status.Leases[0].PodBoundMillis != 1700 ||
		status.Leases[0].PodUID != "pod-uid-status" {
		t.Fatalf("status leases = %+v, want pod_bound_millis 1700", status.Leases)
	}
	leases, err := c.StatusLeases(ctx)
	if err != nil {
		t.Fatalf("StatusLeases: %v", err)
	}
	if len(leases) != 1 || leases[0].PodBoundMillis != 1700 || leases[0].PodUID != "pod-uid-status" {
		t.Fatalf("status leases model = %+v, want pod_bound_millis 1700", leases)
	}
}
