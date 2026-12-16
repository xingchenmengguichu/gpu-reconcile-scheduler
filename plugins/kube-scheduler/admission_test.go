//go:build k8s

package kubescheduler

import (
	"context"
	"errors"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	admissionclient "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission/client"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/plugin"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

type staticAdmissionCards []model.Card

func (s staticAdmissionCards) Cards(int64) ([]model.Card, error) {
	return append([]model.Card(nil), s...), nil
}

func newRemoteScheduler(t *testing.T, bind plugin.BindFunc) (*Plugin, *admissionclient.Client, *lease.Store) {
	t.Helper()
	dir := t.TempDir()
	journal := filepath.Join(dir, "leases.json")
	store, err := lease.OpenStore(journal)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := admission.NewHandler(admission.Config{
		Store: store,
		Gate:  reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		Cards: staticAdmissionCards{freshCard()},
		Token: "secret",
		Now:   func() int64 { return 1500 },
	})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler.Mux())
	t.Cleanup(server.Close)
	c, err := admissionclient.New(server.URL, "secret")
	if err != nil {
		t.Fatal(err)
	}
	p := NewWithConfig(Config{
		MarginMiB:    0,
		MaxAgeMillis: 1000,
		Cards:        StaticCardSource{"node-a": {freshCard()}},
		Now:          fixedNow(1500),
		BindFunc:     bind,
		Admission:    c,
	})
	return p, c, store
}

func TestAdapterUsesRemoteAdmissionLifecycle(t *testing.T) {
	ctx := context.Background()
	var bound model.Placement
	p, c, store := newRemoteScheduler(t, func(_ model.Pod, placement model.Placement) error {
		bound = placement
		return nil
	})
	node := fakeNode("node-a")
	state := newFakeState()
	pod := gpuPod("remote-pod", 1, 1024)
	if _, status := p.PreFilter(ctx, state, pod, nil); !status.IsSuccess() {
		t.Fatalf("prefilter = %v: %s", status.Code(), status.Message())
	}
	if status := p.Filter(ctx, state, pod, node); !status.IsSuccess() {
		t.Fatalf("filter = %v: %s", status.Code(), status.Message())
	}
	if status := p.Reserve(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("reserve = %v: %s", status.Code(), status.Message())
	}
	data := readCycleData(state)
	if data == nil || data.LeaseID == "" || data.Placement.CardID != "card-a" {
		t.Fatalf("cycle data = %+v, want remote lease on card-a", data)
	}
	statusResp, err := c.Status(ctx)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if statusResp.Live != 1 || statusResp.Leases[0].State != string(model.LeasePending) ||
		statusResp.Leases[0].PodID != "default/remote-pod" || statusResp.Leases[0].RequestID == "" {
		t.Fatalf("status after reserve = %+v", statusResp)
	}
	if status := p.PreBind(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("prebind = %v: %s", status.Code(), status.Message())
	}
	if statusResp, err = c.Status(ctx); err != nil || statusResp.Leases[0].State != string(model.LeaseActive) {
		t.Fatalf("status after prebind = %+v, err=%v", statusResp, err)
	}
	if status := p.Bind(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("bind = %v: %s", status.Code(), status.Message())
	}
	if bound.Node != "node-a" || bound.CardID != "card-a" {
		t.Fatalf("bound placement = %+v", bound)
	}
	completed, err := c.CompleteLease(ctx, data.LeaseID)
	if err != nil {
		t.Fatalf("complete remote lease: %v", err)
	}
	if completed.State != model.LeaseReleased {
		t.Fatalf("completed = %+v", completed)
	}
	snap, err := store.Snapshot()
	if err != nil {
		t.Fatalf("snapshot journal: %v", err)
	}
	if len(snap.Leases) != 1 || snap.Leases[0].State != model.LeaseReleased || snap.Leases[0].RequestID == "" {
		t.Fatalf("persisted lease = %+v", snap.Leases)
	}
	if statusResp, err = c.Status(ctx); err != nil || statusResp.Live != 0 || statusResp.Terminal != 1 {
		t.Fatalf("final status = %+v, err=%v", statusResp, err)
	}
}

func TestAdapterRemoteBindFailureAbortsLease(t *testing.T) {
	ctx := context.Background()
	p, c, _ := newRemoteScheduler(t, func(model.Pod, model.Placement) error {
		return errors.New("bind rejected")
	})
	state := newFakeState()
	pod := gpuPod("remote-fail", 1, 1024)
	if status := p.Reserve(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("reserve = %v: %s", status.Code(), status.Message())
	}
	if status := p.PreBind(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("prebind = %v: %s", status.Code(), status.Message())
	}
	if status := p.Bind(ctx, state, pod, "node-a"); status.IsSuccess() {
		t.Fatal("Bind succeeded despite BindFunc failure")
	}
	statusResp, err := c.Status(ctx)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if statusResp.Live != 0 || statusResp.Terminal != 1 || statusResp.Leases[0].State != string(model.LeaseFailed) {
		t.Fatalf("status after bind failure = %+v", statusResp)
	}
}

func TestAdapterRemoteUnreserveAbortsLease(t *testing.T) {
	ctx := context.Background()
	p, c, _ := newRemoteScheduler(t, nil)
	state := newFakeState()
	pod := gpuPod("remote-unreserve", 1, 1024)
	if status := p.Reserve(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("reserve = %v: %s", status.Code(), status.Message())
	}
	p.Unreserve(ctx, state, pod, "node-a")
	statusResp, err := c.Status(ctx)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if statusResp.Live != 0 || statusResp.Terminal != 1 || statusResp.Leases[0].State != string(model.LeaseFailed) {
		t.Fatalf("status after unreserve = %+v", statusResp)
	}
}

func TestAdapterRemoteReserveIsIdempotentWithinCycle(t *testing.T) {
	ctx := context.Background()
	p, c, _ := newRemoteScheduler(t, nil)
	state := newFakeState()
	pod := gpuPod("remote-retry", 1, 1024)
	if status := p.Reserve(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("first reserve = %v: %s", status.Code(), status.Message())
	}
	first := readCycleData(state)
	if status := p.Reserve(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("second reserve = %v: %s", status.Code(), status.Message())
	}
	second := readCycleData(state)
	if first == nil || second == nil || first.LeaseID != second.LeaseID {
		t.Fatalf("retry lease ids = %+v / %+v, want the same lease", first, second)
	}
	statusResp, err := c.Status(ctx)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if len(statusResp.Leases) != 1 {
		t.Fatalf("journal has %d leases, want 1: %+v", len(statusResp.Leases), statusResp.Leases)
	}
}

func TestLocalLeaseHelpersRejectRemoteAdmission(t *testing.T) {
	ctx := context.Background()
	p, _, _ := newRemoteScheduler(t, nil)
	if leases := p.LocalLeases(); leases != nil {
		t.Fatalf("LocalLeases in remote mode = %+v, want nil", leases)
	}
	if err := p.CompleteLocalLease("lease-1", 1500); !errors.Is(err, ErrRemoteAdmissionLeases) {
		t.Fatalf("CompleteLocalLease in remote mode err = %v, want ErrRemoteAdmissionLeases", err)
	}
	if _, err := p.ReclaimLocalLeases(1500, 1000); !errors.Is(err, ErrRemoteAdmissionLeases) {
		t.Fatalf("ReclaimLocalLeases in remote mode err = %v, want ErrRemoteAdmissionLeases", err)
	}
	state := newFakeState()
	pod := gpuPod("remote-cycle-reuse", 1, 1024)
	if status := p.Reserve(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("reserve = %v: %s", status.Code(), status.Message())
	}
	first := readCycleData(state)
	if status := p.Reserve(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("retry reserve = %v: %s", status.Code(), status.Message())
	}
	second := readCycleData(state)
	if first == nil || second == nil || first.LeaseID != second.LeaseID {
		t.Fatalf("cycle reuse = %+v / %+v, want the same lease", first, second)
	}
}
