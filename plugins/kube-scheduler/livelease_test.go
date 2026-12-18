//go:build k8s

package kubescheduler

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"k8s.io/kube-scheduler/framework"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	admissionclient "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission/client"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

type liveTestClock struct {
	millis atomic.Int64
}

func newLiveTestClock(start int64) *liveTestClock {
	clock := &liveTestClock{}
	clock.millis.Store(start)
	return clock
}

func (c *liveTestClock) Now() time.Time {
	return time.UnixMilli(c.millis.Load())
}

func (c *liveTestClock) Advance(duration time.Duration) {
	c.millis.Add(duration.Milliseconds())
}

func (c *liveTestClock) Set(millis int64) {
	c.millis.Store(millis)
}

type liveAdmissionServer struct {
	server    *httptest.Server
	store     *lease.Store
	failLive  atomic.Bool
	liveCalls atomic.Int64
}

func newLiveAdmissionServer(t *testing.T) *liveAdmissionServer {
	t.Helper()
	store, err := lease.OpenStore(t.TempDir() + "/leases.json")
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
	live := &liveAdmissionServer{store: store}
	mux := handler.Mux()
	live.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/live-leases" {
			live.liveCalls.Add(1)
			if live.failLive.Load() {
				http.Error(w, "live leases unavailable", http.StatusServiceUnavailable)
				return
			}
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(live.server.Close)
	return live
}

func newHydratedRemotePlugin(t *testing.T, serverURL string, clock *liveTestClock, ttl time.Duration) (*Plugin, *admissionclient.Client) {
	t.Helper()
	c, err := admissionclient.New(serverURL, "secret")
	if err != nil {
		t.Fatal(err)
	}
	p := NewWithConfig(Config{
		MarginMiB:     0,
		MaxAgeMillis:  1000,
		Cards:         StaticCardSource{"node-a": {freshCard()}},
		Now:           clock.Now,
		Admission:     c,
		HydrateLeases: true,
		LeaseRefresh:  ttl,
	})
	if p.initErr != nil {
		t.Fatalf("NewWithConfig hydrated remote: %v", p.initErr)
	}
	return p, c
}

func newHydratedDirectPlugin(t *testing.T, backend LeadershipBackend, clock *liveTestClock, ttl time.Duration) *Plugin {
	t.Helper()
	p, err := NewWithDirectConfig(Config{
		MarginMiB:     0,
		MaxAgeMillis:  1000,
		Cards:         StaticCardSource{"node-a": {freshCard()}},
		Now:           clock.Now,
		Direct:        &DirectConfig{Backend: backend, Caller: "adapter-a"},
		HydrateLeases: true,
		LeaseRefresh:  ttl,
	})
	if err != nil {
		t.Fatalf("NewWithDirectConfig hydrated: %v", err)
	}
	return p
}

func TestRemoteHydrationCrossReplicaFilterScoreAndRestart(t *testing.T) {
	ctx := context.Background()
	live := newLiveAdmissionServer(t)
	clock := newLiveTestClock(1500)
	p1, c := newHydratedRemotePlugin(t, live.server.URL, clock, time.Minute)
	p2, _ := newHydratedRemotePlugin(t, live.server.URL, clock, time.Minute)

	state1 := newFakeState()
	pod1 := gpuPod("hydrate-first", 3, 2048)
	if status := p1.Reserve(ctx, state1, pod1, "node-a"); !status.IsSuccess() {
		t.Fatalf("p1 reserve = %v: %s", status.Code(), status.Message())
	}
	pod2 := gpuPod("hydrate-second", 2, 1024)
	if status := p2.Filter(ctx, newFakeState(), pod2, fakeNode("node-a")); status.IsSuccess() {
		t.Fatal("p2 Filter did not see p1 pending lease")
	}
	if score, status := p2.Score(ctx, newFakeState(), pod2, fakeNode("node-a")); status.IsSuccess() {
		t.Fatalf("p2 Score = %d/%v, did not see p1 pending lease", score, status)
	}

	restarted, _ := newHydratedRemotePlugin(t, live.server.URL, clock, time.Minute)
	if status := restarted.Filter(ctx, newFakeState(), pod2, fakeNode("node-a")); status.IsSuccess() {
		t.Fatal("restarted adapter Filter did not hydrate p1 pending lease")
	}
	if status := restarted.Filter(ctx, newFakeState(), gpuPod("hydrate-fit", 1, 1024), fakeNode("node-a")); !status.IsSuccess() {
		t.Fatalf("restarted adapter over-subtracted hydrated lease: %v: %s", status.Code(), status.Message())
	}

	// p1 holds the same lease in remotePending and in the hydrated snapshot;
	// deduplication must subtract it exactly once.
	if status := p1.Filter(ctx, newFakeState(), gpuPod("hydrate-dedupe", 1, 1024), fakeNode("node-a")); !status.IsSuccess() {
		t.Fatalf("p1 double-subtracted remotePending/hydrated lease: %v: %s", status.Code(), status.Message())
	}
	leases, err := c.LiveLeases(ctx, "node-a")
	if err != nil || len(leases) != 1 || leases[0].State != model.LeasePending {
		t.Fatalf("server live leases = %+v err=%v, want one pending", leases, err)
	}
}

func TestRemoteHydrationStaleCacheCommitAuthoritativeAndRefresh(t *testing.T) {
	ctx := context.Background()
	live := newLiveAdmissionServer(t)
	clock := newLiveTestClock(1500)
	ttl := 100 * time.Millisecond
	p1, c := newHydratedRemotePlugin(t, live.server.URL, clock, ttl)
	stale, _ := newHydratedRemotePlugin(t, live.server.URL, clock, ttl)

	if status := stale.Filter(ctx, newFakeState(), gpuPod("stale-warm", 1, 1024), fakeNode("node-a")); !status.IsSuccess() {
		t.Fatalf("stale adapter warm filter = %v: %s", status.Code(), status.Message())
	}
	if status := p1.Reserve(ctx, newFakeState(), gpuPod("stale-first", 3, 2048), "node-a"); !status.IsSuccess() {
		t.Fatalf("p1 reserve = %v: %s", status.Code(), status.Message())
	}
	warmedCalls := live.liveCalls.Load()

	pod2 := gpuPod("stale-second", 2, 1024)
	if status := stale.Filter(ctx, newFakeState(), pod2, fakeNode("node-a")); !status.IsSuccess() {
		t.Fatalf("stale cached Filter = %v: %s", status.Code(), status.Message())
	}
	if live.liveCalls.Load() != warmedCalls {
		t.Fatalf("fresh cache triggered refresh: calls %d -> %d", warmedCalls, live.liveCalls.Load())
	}
	state2 := newFakeState()
	if status := stale.Reserve(ctx, state2, pod2, "node-a"); status.IsSuccess() || status.Code() != framework.Unschedulable {
		t.Fatalf("stale adapter Reserve overcommit = %v: %s, want Unschedulable", status.Code(), status.Message())
	}
	leases, err := c.LiveLeases(ctx, "")
	if err != nil || len(leases) != 1 || leases[0].State != model.LeasePending {
		t.Fatalf("server leases after authoritative reject = %+v err=%v", leases, err)
	}

	beforeExpiry := live.liveCalls.Load()
	clock.Advance(ttl + time.Millisecond)
	if status := stale.Filter(ctx, newFakeState(), pod2, fakeNode("node-a")); status.IsSuccess() {
		t.Fatal("expired cache refresh did not observe p1 pending lease")
	}
	if live.liveCalls.Load() <= beforeExpiry {
		t.Fatal("expired cache did not refresh live leases")
	}
}

func TestRemoteHydrationActivationTerminalAndLocalInvalidation(t *testing.T) {
	t.Run("activation and newer telemetry", func(t *testing.T) {
		ctx := context.Background()
		live := newLiveAdmissionServer(t)
		clock := newLiveTestClock(1500)
		p, _ := newHydratedRemotePlugin(t, live.server.URL, clock, time.Hour)
		state := newFakeState()
		pod := gpuPod("activate-first", 3, 2048)
		if status := p.Reserve(ctx, state, pod, "node-a"); !status.IsSuccess() {
			t.Fatalf("reserve = %v: %s", status.Code(), status.Message())
		}
		next := gpuPod("activate-second", 2, 1024)
		if status := p.Filter(ctx, newFakeState(), next, fakeNode("node-a")); status.IsSuccess() {
			t.Fatal("Filter ignored pending lease before activation")
		}
		if status := p.PreBind(ctx, state, pod, "node-a"); !status.IsSuccess() {
			t.Fatalf("prebind = %v: %s", status.Code(), status.Message())
		}
		if status := p.Filter(ctx, newFakeState(), next, fakeNode("node-a")); status.IsSuccess() {
			t.Fatal("Filter ignored active lease started after telemetry sample")
		}
		updated := freshCard()
		updated.MeasuredAtMillis = 2000
		p.cards = StaticCardSource{"node-a": {updated}}
		clock.Set(3000)
		if status := p.Filter(ctx, newFakeState(), next, fakeNode("node-a")); !status.IsSuccess() {
			t.Fatalf("Filter after telemetry reflected active lease = %v: %s", status.Code(), status.Message())
		}
	})

	t.Run("terminal lease removed after ttl", func(t *testing.T) {
		ctx := context.Background()
		live := newLiveAdmissionServer(t)
		clock := newLiveTestClock(1500)
		ttl := 100 * time.Millisecond
		p1, c := newHydratedRemotePlugin(t, live.server.URL, clock, ttl)
		observer, _ := newHydratedRemotePlugin(t, live.server.URL, clock, ttl)
		state := newFakeState()
		if status := p1.Reserve(ctx, state, gpuPod("terminal-first", 3, 2048), "node-a"); !status.IsSuccess() {
			t.Fatalf("reserve = %v: %s", status.Code(), status.Message())
		}
		next := gpuPod("terminal-second", 2, 1024)
		if status := observer.Filter(ctx, newFakeState(), next, fakeNode("node-a")); status.IsSuccess() {
			t.Fatal("observer Filter ignored pending lease before terminal transition")
		}
		data := readCycleData(state)
		if data == nil || data.LeaseID == "" {
			t.Fatalf("cycle data = %+v, want lease id", data)
		}
		if _, err := c.AbortLease(ctx, data.LeaseID); err != nil {
			t.Fatalf("abort lease: %v", err)
		}
		if status := observer.Filter(ctx, newFakeState(), next, fakeNode("node-a")); status.IsSuccess() {
			t.Fatal("observer used expired/missing cache instead of cached pending within ttl")
		}
		clock.Advance(ttl + time.Millisecond)
		if status := observer.Filter(ctx, newFakeState(), next, fakeNode("node-a")); !status.IsSuccess() {
			t.Fatalf("Filter after terminal lease removed from live source = %v: %s", status.Code(), status.Message())
		}
	})

	t.Run("local unreserve invalidates cache", func(t *testing.T) {
		ctx := context.Background()
		live := newLiveAdmissionServer(t)
		clock := newLiveTestClock(1500)
		p, _ := newHydratedRemotePlugin(t, live.server.URL, clock, time.Hour)
		state := newFakeState()
		pod := gpuPod("invalidate-first", 3, 2048)
		if status := p.Reserve(ctx, state, pod, "node-a"); !status.IsSuccess() {
			t.Fatalf("reserve = %v: %s", status.Code(), status.Message())
		}
		next := gpuPod("invalidate-second", 2, 1024)
		if status := p.Filter(ctx, newFakeState(), next, fakeNode("node-a")); status.IsSuccess() {
			t.Fatal("Filter ignored pending lease before unreserve")
		}
		p.Unreserve(ctx, state, pod, "node-a")
		if status := p.Filter(ctx, newFakeState(), next, fakeNode("node-a")); !status.IsSuccess() {
			t.Fatalf("Filter retained stale hydrated pending lease after local unreserve: %v: %s", status.Code(), status.Message())
		}
	})
}

func TestRemoteHydrationTTLRefreshFailureFailsClosed(t *testing.T) {
	ctx := context.Background()
	live := newLiveAdmissionServer(t)
	clock := newLiveTestClock(1500)
	ttl := 100 * time.Millisecond
	p, _ := newHydratedRemotePlugin(t, live.server.URL, clock, ttl)
	pod := gpuPod("refresh-pod", 1, 1024)

	live.failLive.Store(true)
	if status := p.Filter(ctx, newFakeState(), pod, fakeNode("node-a")); status.IsSuccess() {
		t.Fatal("missing cache with refresh failure succeeded")
	}
	live.failLive.Store(false)
	if status := p.Filter(ctx, newFakeState(), pod, fakeNode("node-a")); !status.IsSuccess() {
		t.Fatalf("Filter after source recovery = %v: %s", status.Code(), status.Message())
	}
	warmCalls := live.liveCalls.Load()
	live.failLive.Store(true)
	if status := p.Filter(ctx, newFakeState(), pod, fakeNode("node-a")); !status.IsSuccess() {
		t.Fatalf("fresh cache should be reused without refresh: %v: %s", status.Code(), status.Message())
	}
	if live.liveCalls.Load() != warmCalls {
		t.Fatalf("fresh cache triggered refresh: %d -> %d", warmCalls, live.liveCalls.Load())
	}
	clock.Advance(ttl + time.Millisecond)
	status := p.Filter(ctx, newFakeState(), pod, fakeNode("node-a"))
	if status.IsSuccess() {
		t.Fatal("expired cache with refresh failure succeeded")
	}
	if !strings.Contains(status.Message(), "refresh live leases") {
		t.Fatalf("fail-closed message = %q, want refresh error", status.Message())
	}
	if live.liveCalls.Load() == warmCalls {
		t.Fatal("expired cache did not attempt refresh")
	}
}

func TestRemoteHydrationActiveStateBeatsStalePending(t *testing.T) {
	ctx := context.Background()
	live := newLiveAdmissionServer(t)
	clock := newLiveTestClock(1500)
	p, _ := newHydratedRemotePlugin(t, live.server.URL, clock, time.Hour)
	state := newFakeState()
	if status := p.Reserve(ctx, state, gpuPod("precedence-first", 3, 2048), "node-a"); !status.IsSuccess() {
		t.Fatalf("reserve = %v: %s", status.Code(), status.Message())
	}
	if status := p.Filter(ctx, newFakeState(), gpuPod("precedence-fit", 1, 1024), fakeNode("node-a")); !status.IsSuccess() {
		t.Fatalf("warm hydrated filter = %v: %s", status.Code(), status.Message())
	}
	data := readCycleData(state)
	if data == nil || data.LeaseID == "" {
		t.Fatalf("cycle data = %+v, want lease id", data)
	}
	// Simulate a stale hydrated pending entry alongside a newer process-local
	// active state for the same lease.
	p.remotePendingMu.Lock()
	active := p.remotePending[data.LeaseID]
	active.State = model.LeaseActive
	p.remotePending[data.LeaseID] = active
	p.remotePendingMu.Unlock()
	updated := freshCard()
	updated.MeasuredAtMillis = 2000
	p.cards = StaticCardSource{"node-a": {updated}}
	clock.Set(3000)
	if status := p.Filter(ctx, newFakeState(), gpuPod("precedence-full", 4, 4096), fakeNode("node-a")); !status.IsSuccess() {
		t.Fatalf("active state did not override stale pending overlay: %v: %s", status.Code(), status.Message())
	}
}

type stubLiveAdmissionClient struct {
	live  []model.Lease
	err   error
	calls atomic.Int64
}

func (s *stubLiveAdmissionClient) ReservePod(context.Context, model.Pod, string, string, string) (model.Lease, error) {
	return model.Lease{}, errors.New("not used")
}

func (s *stubLiveAdmissionClient) ActivateLeaseWithRequestID(context.Context, string, string) (model.Lease, error) {
	return model.Lease{}, errors.New("not used")
}

func (s *stubLiveAdmissionClient) AbortLeaseWithRequestID(context.Context, string, string) (model.Lease, error) {
	return model.Lease{}, errors.New("not used")
}

func (s *stubLiveAdmissionClient) LiveLeases(_ context.Context, node string) ([]model.Lease, error) {
	s.calls.Add(1)
	if s.err != nil {
		return nil, s.err
	}
	out := make([]model.Lease, 0, len(s.live))
	for _, l := range s.live {
		if l.Placement.Node == node {
			out = append(out, l)
		}
	}
	return out, nil
}

func TestRemoteHydrationIgnoresNoiseAndDisabledMakesNoCalls(t *testing.T) {
	clock := newLiveTestClock(1500)
	valid := model.Lease{
		ID: "lease-hydrated", Placement: model.Placement{Node: "node-a", CardID: "card-a"},
		State: model.LeasePending, StartMillis: 1500, Slices: 2, MemoryMiB: 1024,
	}
	source := &stubLiveAdmissionClient{live: []model.Lease{
		valid,
		valid,
		{ID: "lease-unknown-card", Placement: model.Placement{Node: "node-a", CardID: "card-z"}, State: model.LeasePending, StartMillis: 1500, Slices: 1, MemoryMiB: 1024},
		{ID: "lease-wrong-node", Placement: model.Placement{Node: "node-b", CardID: "card-a"}, State: model.LeasePending, StartMillis: 1500, Slices: 1, MemoryMiB: 1024},
		{ID: "lease-terminal", Placement: model.Placement{Node: "node-a", CardID: "card-a"}, State: model.LeaseReleased, StartMillis: 1500, Slices: 1, MemoryMiB: 1024},
		{ID: "", Placement: model.Placement{Node: "node-a", CardID: "card-a"}, State: model.LeasePending, StartMillis: 1500, Slices: 1, MemoryMiB: 1024},
		{ID: "lease-negative", Placement: model.Placement{Node: "node-a", CardID: "card-a"}, State: model.LeasePending, StartMillis: 1500, Slices: -1, MemoryMiB: 1024},
	}}
	p := NewWithConfig(Config{
		MarginMiB:     0,
		MaxAgeMillis:  1000,
		Cards:         StaticCardSource{"node-a": {freshCard()}},
		Now:           clock.Now,
		Admission:     source,
		HydrateLeases: true,
		LeaseRefresh:  time.Minute,
	})
	if p.initErr != nil {
		t.Fatalf("hydrated noise plugin: %v", p.initErr)
	}
	if status := p.Filter(context.Background(), newFakeState(), gpuPod("noise-fit", 1, 1024), fakeNode("node-a")); !status.IsSuccess() {
		t.Fatalf("Filter failed on remote noise: %v: %s", status.Code(), status.Message())
	}
	if status := p.Filter(context.Background(), newFakeState(), gpuPod("noise-too-big", 3, 1024), fakeNode("node-a")); status.IsSuccess() {
		t.Fatal("Filter ignored valid hydrated pending lease")
	}
	if source.calls.Load() != 1 {
		t.Fatalf("hydrated source calls = %d, want 1 with fresh cache", source.calls.Load())
	}

	disabled := &stubLiveAdmissionClient{live: []model.Lease{{
		ID: "lease-disabled-source", Placement: model.Placement{Node: "node-a", CardID: "card-a"},
		State: model.LeasePending, StartMillis: 1500, Slices: 4, MemoryMiB: 4096,
	}}}
	off := NewWithConfig(Config{
		MarginMiB:    0,
		MaxAgeMillis: 1000,
		Cards:        StaticCardSource{"node-a": {freshCard()}},
		Now:          clock.Now,
		Admission:    disabled,
	})
	if off.initErr != nil {
		t.Fatalf("disabled plugin: %v", off.initErr)
	}
	if status := off.Filter(context.Background(), newFakeState(), gpuPod("disabled-full", 4, 4096), fakeNode("node-a")); !status.IsSuccess() {
		t.Fatalf("disabled Filter = %v: %s", status.Code(), status.Message())
	}
	if disabled.calls.Load() != 0 {
		t.Fatalf("HydrateLeases=false made %d live lease calls, want 0", disabled.calls.Load())
	}
}

type lifecycleOnlyClient struct{}

func (lifecycleOnlyClient) ReservePod(context.Context, model.Pod, string, string, string) (model.Lease, error) {
	return model.Lease{}, errors.New("not used")
}

func (lifecycleOnlyClient) ActivateLeaseWithRequestID(context.Context, string, string) (model.Lease, error) {
	return model.Lease{}, errors.New("not used")
}

func (lifecycleOnlyClient) AbortLeaseWithRequestID(context.Context, string, string) (model.Lease, error) {
	return model.Lease{}, errors.New("not used")
}

func TestHydrationConfigRequiresSupportedSourceAndMode(t *testing.T) {
	cards := StaticCardSource{"node-a": {freshCard()}}
	for name, cfg := range map[string]Config{
		"remote without live source": {
			Cards: cards, Admission: lifecycleOnlyClient{}, HydrateLeases: true,
		},
		"local mode": {
			Cards: cards, HydrateLeases: true,
		},
		"negative refresh": {
			Cards: cards, HydrateLeases: false, LeaseRefresh: -time.Second,
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := NewWithConfig(cfg)
			if p.initErr == nil {
				t.Fatal("NewWithConfig accepted unsupported hydration config")
			}
			if status := p.Filter(context.Background(), newFakeState(), gpuPod("cfg-pod", 1, 1024), fakeNode("node-a")); status.IsSuccess() {
				t.Fatal("invalid hydration config did not fail closed")
			}
		})
	}
	backend := newFakeDirectBackend()
	if _, err := NewWithDirectConfig(Config{
		Cards: cards, Now: fixedNow(1500),
		Direct:        &DirectConfig{Backend: backend, Caller: "adapter-a"},
		HydrateLeases: true, LeaseRefresh: -time.Second,
	}); err == nil {
		t.Fatal("NewWithDirectConfig accepted negative LeaseRefresh")
	}
	p, err := NewWithDirectConfig(Config{
		MaxAgeMillis: 1000,
		Cards:        cards, Now: fixedNow(1500),
		Direct:        &DirectConfig{Backend: backend, Caller: "adapter-a"},
		HydrateLeases: true,
	})
	if err != nil || p.leaseRefresh != defaultLeaseRefresh {
		t.Fatalf("direct zero LeaseRefresh = %+v err=%v, want default TTL", p, err)
	}
}

func TestDirectHydrationCrossInstanceFilterScoreAndRestart(t *testing.T) {
	ctx := context.Background()
	backend := newFakeDirectBackend()
	clock := newLiveTestClock(1500)
	p1 := newHydratedDirectPlugin(t, backend, clock, time.Minute)
	p2 := newHydratedDirectPlugin(t, backend, clock, time.Minute)
	stale := newHydratedDirectPlugin(t, backend, clock, time.Minute)

	if status := stale.Filter(ctx, newFakeState(), gpuPod("direct-warm", 1, 1024), fakeNode("node-a")); !status.IsSuccess() {
		t.Fatalf("stale direct warm filter = %v: %s", status.Code(), status.Message())
	}
	clock.Advance(0)
	if status := p1.Reserve(ctx, newFakeState(), gpuPod("direct-first", 3, 2048), "node-a"); !status.IsSuccess() {
		t.Fatalf("p1 direct reserve = %v: %s", status.Code(), status.Message())
	}
	pod2 := gpuPod("direct-second", 2, 1024)
	if status := p2.Filter(ctx, newFakeState(), pod2, fakeNode("node-a")); status.IsSuccess() {
		t.Fatal("p2 direct Filter did not see p1 pending lease from store snapshot")
	}
	if score, status := p2.Score(ctx, newFakeState(), pod2, fakeNode("node-a")); status.IsSuccess() {
		t.Fatalf("p2 direct Score = %d/%v, did not see p1 pending lease", score, status)
	}
	restarted := newHydratedDirectPlugin(t, backend, clock, time.Minute)
	if status := restarted.Filter(ctx, newFakeState(), pod2, fakeNode("node-a")); status.IsSuccess() {
		t.Fatal("restarted direct adapter Filter did not hydrate p1 pending lease")
	}
	if status := p1.Filter(ctx, newFakeState(), gpuPod("direct-fit", 1, 1024), fakeNode("node-a")); !status.IsSuccess() {
		t.Fatalf("p1 direct Filter double-subtracted pending lease: %v: %s", status.Code(), status.Message())
	}

	if status := stale.Filter(ctx, newFakeState(), pod2, fakeNode("node-a")); !status.IsSuccess() {
		t.Fatalf("stale direct cached Filter = %v: %s", status.Code(), status.Message())
	}
	if status := stale.Reserve(ctx, newFakeState(), pod2, "node-a"); status.IsSuccess() || status.Code() != framework.Unschedulable {
		t.Fatalf("stale direct Reserve = %v: %s, want Unschedulable", status.Code(), status.Message())
	}
	if leases := directSnapshot(t, p1); len(leases) != 1 || leases[0].State != model.LeasePending {
		t.Fatalf("direct leases after authoritative reject = %+v", leases)
	}

	clock.Advance(time.Minute + time.Millisecond)
	if status := stale.Filter(ctx, newFakeState(), pod2, fakeNode("node-a")); status.IsSuccess() {
		t.Fatal("expired direct cache did not refresh store snapshot")
	}
}

func TestDirectHydrationActivationTerminalAndLocalInvalidation(t *testing.T) {
	ctx := context.Background()
	backend := newFakeDirectBackend()
	clock := newLiveTestClock(1500)
	p := newHydratedDirectPlugin(t, backend, clock, time.Hour)
	state := newFakeState()
	pod := gpuPod("direct-activate-first", 3, 2048)
	if status := p.Reserve(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("direct reserve = %v: %s", status.Code(), status.Message())
	}
	data := readCycleData(state)
	if data == nil || data.LeaseID == "" {
		t.Fatalf("direct cycle data = %+v", data)
	}
	next := gpuPod("direct-activate-second", 2, 1024)
	if status := p.Filter(ctx, newFakeState(), next, fakeNode("node-a")); status.IsSuccess() {
		t.Fatal("direct Filter ignored pending lease")
	}
	if status := p.PreBind(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("direct prebind = %v: %s", status.Code(), status.Message())
	}
	if status := p.Filter(ctx, newFakeState(), next, fakeNode("node-a")); status.IsSuccess() {
		t.Fatal("direct Filter ignored active lease started after telemetry sample")
	}
	updated := freshCard()
	updated.MeasuredAtMillis = 2000
	p.cards = StaticCardSource{"node-a": {updated}}
	clock.Set(3000)
	if status := p.Filter(ctx, newFakeState(), next, fakeNode("node-a")); !status.IsSuccess() {
		t.Fatalf("direct Filter after telemetry reflected active lease = %v: %s", status.Code(), status.Message())
	}
	completed, err := p.CompleteDirectLease(data.LeaseID, "", 3000)
	if err != nil || completed.State != model.LeaseReleased {
		t.Fatalf("CompleteDirectLease = %+v err=%v", completed, err)
	}
	p.cards = StaticCardSource{"node-a": {freshCard()}}
	clock.Set(1500)
	if status := p.Filter(ctx, newFakeState(), next, fakeNode("node-a")); !status.IsSuccess() {
		t.Fatalf("direct Filter retained terminal lease after invalidation: %v: %s", status.Code(), status.Message())
	}

	backend2 := newFakeDirectBackend()
	clock2 := newLiveTestClock(1500)
	p2 := newHydratedDirectPlugin(t, backend2, clock2, time.Hour)
	state2 := newFakeState()
	pod2 := gpuPod("direct-unreserve-first", 3, 2048)
	if status := p2.Reserve(ctx, state2, pod2, "node-a"); !status.IsSuccess() {
		t.Fatalf("direct reserve 2 = %v: %s", status.Code(), status.Message())
	}
	if status := p2.Filter(ctx, newFakeState(), next, fakeNode("node-a")); status.IsSuccess() {
		t.Fatal("direct Filter ignored pending lease before unreserve")
	}
	p2.Unreserve(ctx, state2, pod2, "node-a")
	if status := p2.Filter(ctx, newFakeState(), next, fakeNode("node-a")); !status.IsSuccess() {
		t.Fatalf("direct Filter retained stale hydrated lease after local unreserve: %v: %s", status.Code(), status.Message())
	}
}

func TestRemoteHydrationCacheConcurrency(t *testing.T) {
	ctx := context.Background()
	live := newLiveAdmissionServer(t)
	clock := newLiveTestClock(1500)
	ttl := 10 * time.Millisecond
	p1, _ := newHydratedRemotePlugin(t, live.server.URL, clock, ttl)
	p2, _ := newHydratedRemotePlugin(t, live.server.URL, clock, ttl)
	if status := p1.Reserve(ctx, newFakeState(), gpuPod("race-first", 3, 2048), "node-a"); !status.IsSuccess() {
		t.Fatalf("race reserve = %v: %s", status.Code(), status.Message())
	}
	const workers = 12
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for iteration := 0; iteration < 10; iteration++ {
				pod := gpuPod(fmt.Sprintf("race-%d-%d", worker, iteration), 2, 1024)
				if status := p2.Filter(ctx, newFakeState(), pod, fakeNode("node-a")); status.IsSuccess() {
					errs <- fmt.Errorf("worker %d observed stale free capacity", worker)
					return
				}
				clock.Advance(time.Millisecond)
			}
		}(worker)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	if live.liveCalls.Load() < 1 {
		t.Fatal("concurrent hydration never queried live leases")
	}
}
