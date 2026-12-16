//go:build k8s

package kubescheduler

import (
	"context"
	"errors"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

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

type failingReserveClient struct {
	AdmissionClient
	failAfterCommit bool
	calls           int
	ids             []string
}

func (f *failingReserveClient) ReservePod(ctx context.Context, pod model.Pod, node, cardID, requestID string) (model.Lease, error) {
	f.calls++
	f.ids = append(f.ids, requestID)
	lease, err := f.AdmissionClient.ReservePod(ctx, pod, node, cardID, requestID)
	if err != nil {
		return model.Lease{}, err
	}
	if f.failAfterCommit && f.calls == 1 {
		return model.Lease{}, errors.New("response lost after commit")
	}
	return lease, nil
}

func TestAdapterRemoteReserveRetriesTransportFailureWithSameKey(t *testing.T) {
	ctx := context.Background()
	p, c, store := newRemoteScheduler(t, nil)
	wrapper := &failingReserveClient{AdmissionClient: c, failAfterCommit: true}
	p.admission = wrapper
	now := int64(1500)
	p.now = func() time.Time { return time.UnixMilli(now) }
	state := newFakeState()
	pod := gpuPod("remote-transport", 1, 1024)
	if status := p.Reserve(ctx, state, pod, "node-a"); status.IsSuccess() {
		t.Fatal("first reserve succeeded despite lost response")
	}
	data := readCycleData(state)
	if data == nil || data.RequestID == "" || data.LeaseID != "" {
		t.Fatalf("cycle state after transport failure = %+v, want pending request id without lease", data)
	}
	now += 50
	if status := p.Reserve(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("same-cycle retry = %v: %s", status.Code(), status.Message())
	}
	if wrapper.calls != 2 || wrapper.ids[0] != wrapper.ids[1] {
		t.Fatalf("reserve attempts = calls %d ids %v, want two attempts with one id", wrapper.calls, wrapper.ids)
	}
	data = readCycleData(state)
	if data == nil || data.LeaseID == "" || data.RequestID != wrapper.ids[0] {
		t.Fatalf("cycle state after retry = %+v", data)
	}
	snapshot, err := store.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Leases) != 1 || snapshot.Leases[0].State != model.LeasePending || snapshot.Leases[0].ID != data.LeaseID {
		t.Fatalf("journal after transport retry = %+v", snapshot.Leases)
	}
}

type failingAbortClient struct {
	AdmissionClient
	fail bool
}

func (f *failingAbortClient) AbortLease(ctx context.Context, leaseID string) (model.Lease, error) {
	if f.fail {
		return model.Lease{}, errors.New("abort unavailable")
	}
	return f.AdmissionClient.AbortLease(ctx, leaseID)
}

func TestAdapterFailedAbortRetainsCycleStateAndRetries(t *testing.T) {
	ctx := context.Background()
	p, c, _ := newRemoteScheduler(t, nil)
	wrapper := &failingAbortClient{AdmissionClient: c, fail: true}
	p.admission = wrapper
	state := newFakeState()
	pod := gpuPod("remote-abort-retry", 1, 1024)
	if status := p.Reserve(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("reserve = %v: %s", status.Code(), status.Message())
	}
	leaseID := readCycleData(state).LeaseID
	p.Unreserve(ctx, state, pod, "node-a")
	data := readCycleData(state)
	if data == nil || data.LeaseID != leaseID {
		t.Fatalf("cycle state after failed abort = %+v, want lease %s retained", data, leaseID)
	}
	statusResp, err := c.Status(ctx)
	if err != nil || statusResp.Live != 1 || statusResp.Terminal != 0 {
		t.Fatalf("status after failed abort = %+v, err=%v", statusResp, err)
	}
	wrapper.fail = false
	p.Unreserve(ctx, state, pod, "node-a")
	if data := readCycleData(state); data != nil {
		t.Fatalf("cycle state after successful abort = %+v, want deleted", data)
	}
	statusResp, err = c.Status(ctx)
	if err != nil || statusResp.Live != 0 || statusResp.Terminal != 1 || statusResp.Leases[0].State != string(model.LeaseFailed) {
		t.Fatalf("status after abort retry = %+v, err=%v", statusResp, err)
	}
}

func TestAdapterBindFailureRetainsStateUntilAbortSucceeds(t *testing.T) {
	ctx := context.Background()
	p, c, _ := newRemoteScheduler(t, func(model.Pod, model.Placement) error {
		return errors.New("bind rejected")
	})
	wrapper := &failingAbortClient{AdmissionClient: c, fail: true}
	p.admission = wrapper
	state := newFakeState()
	pod := gpuPod("remote-bind-abort", 1, 1024)
	if status := p.Reserve(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("reserve = %v: %s", status.Code(), status.Message())
	}
	if status := p.PreBind(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("prebind = %v: %s", status.Code(), status.Message())
	}
	if status := p.Bind(ctx, state, pod, "node-a"); status.IsSuccess() {
		t.Fatal("bind succeeded despite BindFunc failure")
	}
	data := readCycleData(state)
	if data == nil || data.LeaseID == "" {
		t.Fatalf("cycle state after failed bind+abort = %+v, want lease retained", data)
	}
	wrapper.fail = false
	p.Unreserve(ctx, state, pod, "node-a")
	if data := readCycleData(state); data != nil {
		t.Fatalf("cycle state after abort retry = %+v, want deleted", data)
	}
	statusResp, err := c.Status(ctx)
	if err != nil || statusResp.Live != 0 || statusResp.Terminal != 1 || statusResp.Leases[0].State != string(model.LeaseFailed) {
		t.Fatalf("status after abort retry = %+v, err=%v", statusResp, err)
	}
}

func TestAdapterRemotePendingLeaseOverlaysFilter(t *testing.T) {
	ctx := context.Background()
	p, _, _ := newRemoteScheduler(t, nil)
	firstState := newFakeState()
	firstPod := gpuPod("remote-pending-pod", 3, 2048)
	if status := p.Reserve(ctx, firstState, firstPod, "node-a"); !status.IsSuccess() {
		t.Fatalf("first reserve = %v: %s", status.Code(), status.Message())
	}
	secondPod := gpuPod("remote-next-pod", 2, 1024)
	if status := p.Filter(ctx, newFakeState(), secondPod, fakeNode("node-a")); status.IsSuccess() {
		t.Fatal("Filter treated card as free despite remote pending reservation")
	}
	if status := p.PreBind(ctx, firstState, firstPod, "node-a"); !status.IsSuccess() {
		t.Fatalf("prebind = %v: %s", status.Code(), status.Message())
	}
	if status := p.Filter(ctx, newFakeState(), secondPod, fakeNode("node-a")); status.IsSuccess() {
		t.Fatal("Filter ignored an active lease started after the card sample")
	}
	// Once a newer sample reflects the active lease, the overlay is released.
	updated := freshCard()
	updated.MeasuredAtMillis = 2000
	p.cards = StaticCardSource{"node-a": {updated}}
	p.now = fixedNow(3000)
	if status := p.Filter(ctx, newFakeState(), secondPod, fakeNode("node-a")); !status.IsSuccess() {
		t.Fatalf("Filter after newer sample = %v: %s", status.Code(), status.Message())
	}
}

type replayGateClient struct {
	AdmissionClient
	fail bool
}

func (c *replayGateClient) ReservePod(ctx context.Context, pod model.Pod, node, cardID, requestID string) (model.Lease, error) {
	if c.fail {
		return model.Lease{}, errors.New("replay unavailable")
	}
	return c.AdmissionClient.ReservePod(ctx, pod, node, cardID, requestID)
}

func TestAdapterUnreserveReplaysLostResponseReserveAndAborts(t *testing.T) {
	ctx := context.Background()
	p, c, _ := newRemoteScheduler(t, nil)
	initial := &failingReserveClient{AdmissionClient: c, failAfterCommit: true}
	p.admission = initial
	state := newFakeState()
	pod := gpuPod("remote-lost-unreserve", 1, 1024)
	if status := p.Reserve(ctx, state, pod, "node-a"); status.IsSuccess() {
		t.Fatal("first reserve succeeded despite lost response")
	}
	data := readCycleData(state)
	if data == nil || data.RequestID == "" || data.LeaseID != "" {
		t.Fatalf("cycle state after lost response = %+v, want request id without lease", data)
	}
	replay := &replayGateClient{AdmissionClient: c, fail: true}
	p.admission = replay
	p.Unreserve(ctx, state, pod, "node-a")
	if data := readCycleData(state); data == nil || data.RequestID == "" || data.LeaseID != "" {
		t.Fatalf("cycle state after failed replay = %+v, want original pending request", data)
	}
	statusResp, err := c.Status(ctx)
	if err != nil || statusResp.Live != 1 || statusResp.Terminal != 0 {
		t.Fatalf("status after failed replay = %+v, err=%v", statusResp, err)
	}
	replay.fail = false
	p.Unreserve(ctx, state, pod, "node-a")
	if data := readCycleData(state); data != nil {
		t.Fatalf("cycle state after recovered unreserve = %+v, want deleted", data)
	}
	statusResp, err = c.Status(ctx)
	if err != nil || statusResp.Live != 0 || statusResp.Terminal != 1 || statusResp.Leases[0].State != string(model.LeaseFailed) {
		t.Fatalf("status after recovered unreserve = %+v, err=%v", statusResp, err)
	}
	if leases := p.remotePendingLeases(); len(leases) != 0 {
		t.Fatalf("remote pending after unreserve = %+v, want empty", leases)
	}
}
