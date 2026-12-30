package client

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sort"
	"sync/atomic"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func TestReserveIdleReclaimTerminalReplayAndFreshRetry(t *testing.T) {
	journal := filepath.Join(t.TempDir(), "leases.json")
	store, err := lease.OpenStore(journal)
	if err != nil {
		t.Fatal(err)
	}
	var now atomic.Int64
	now.Store(10_000)
	handler, err := admission.NewHandler(admission.Config{
		Store:             store,
		Gate:              reconcile.Gate{Disabled: true},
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
	request := admission.AdmitRequest{
		Pod:       protocol.Pod{ID: "pod-idle-reclaim", Slices: 1, MemoryMiB: 1024},
		Card:      testCard(),
		RequestID: "idle-reclaim-1",
	}
	reserved, err := c.Reserve(ctx, request)
	if err != nil {
		t.Fatalf("Reserve: %v", err)
	}
	if reserved.Lease.State != string(model.LeasePending) || reserved.Lease.PodBoundMillis != 0 {
		t.Fatalf("reserved lease = %+v, want unbound pending", reserved.Lease)
	}
	now.Store(11_000)
	expired, err := store.Reclaim(now.Load(), 1_000)
	if err != nil {
		t.Fatalf("Reclaim: %v", err)
	}
	if len(expired) != 1 || expired[0].ID != reserved.Lease.ID || expired[0].State != model.LeaseExpired {
		t.Fatalf("reclaimed leases = %+v, want lease %s expired", expired, reserved.Lease.ID)
	}
	revision := store.Revision()
	var replayResponse admission.LeaseResponse
	if err := c.do(ctx, http.MethodPost, "/reserve", request, &replayResponse); err != nil {
		t.Fatalf("raw reserve replay: %v", err)
	}
	if !replayResponse.Replayed || replayResponse.Lease.ID != reserved.Lease.ID ||
		replayResponse.Lease.State != string(model.LeaseExpired) {
		t.Fatalf("replay response = %+v, want replayed terminal lease %s", replayResponse, reserved.Lease.ID)
	}
	_, err = c.Reserve(ctx, request)
	var terminal *admission.TerminalLeaseError
	if !errors.As(err, &terminal) {
		t.Fatalf("Reserve terminal replay error = %v, want *admission.TerminalLeaseError", err)
	}
	if errors.Is(err, ErrInvalidResponse) {
		t.Fatalf("Reserve terminal replay error also matched ErrInvalidResponse")
	}
	if terminal.Lease.ID != reserved.Lease.ID || terminal.Lease.State != string(model.LeaseExpired) {
		t.Fatalf("terminal replay lease = %+v, want %s expired", terminal.Lease, reserved.Lease.ID)
	}
	if store.Revision() != revision {
		t.Fatalf("terminal replay advanced revision to %d, want %d", store.Revision(), revision)
	}
	freshRequest := request
	freshRequest.RequestID = "idle-reclaim-2"
	fresh, err := c.Reserve(ctx, freshRequest)
	if err != nil {
		t.Fatalf("fresh Reserve: %v", err)
	}
	if fresh.Replayed || fresh.Lease.ID == reserved.Lease.ID ||
		fresh.Lease.State != string(model.LeasePending) {
		t.Fatalf("fresh lease = %+v, want new pending lease", fresh)
	}
	if store.Revision() != revision+1 {
		t.Fatalf("fresh create revision = %d, want %d", store.Revision(), revision+1)
	}
	reopened, err := lease.OpenStore(journal)
	if err != nil {
		t.Fatalf("reopen journal: %v", err)
	}
	leases := reopened.Manager().List()
	if len(leases) != 2 {
		t.Fatalf("reopened leases = %+v, want expired and fresh pending leases", leases)
	}
	sort.Slice(leases, func(i, j int) bool { return leases[i].ID < leases[j].ID })
	if leases[0].ID != reserved.Lease.ID || leases[0].State != model.LeaseExpired ||
		leases[1].ID != fresh.Lease.ID || leases[1].State != model.LeasePending {
		t.Fatalf("reopened leases = %+v, want expired %s then pending %s", leases, reserved.Lease.ID, fresh.Lease.ID)
	}
	if reopened.Revision() != store.Revision() {
		t.Fatalf("reopened revision = %d, want %d", reopened.Revision(), store.Revision())
	}
}
