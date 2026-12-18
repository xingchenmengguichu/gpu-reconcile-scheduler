//go:build k8s

package kubescheduler

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	v1 "k8s.io/api/core/v1"
	"k8s.io/kube-scheduler/framework"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	admissionclient "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission/client"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/cardownership"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scheduling"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/telemetry"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/topology"
)

func telemetrySnapshot(sampledAt int64, cardID, node string) telemetry.Snapshot {
	return telemetry.Snapshot{
		SampledAtMillis: sampledAt,
		Cards: []telemetry.Card{{
			ID: cardID, Node: node, SliceCount: 4, MemoryMiB: 4096, FreeMiB: 4096, UsedMiB: 0,
		}},
	}
}

type stubAdmissionClient struct {
	reserve  func(ctx context.Context, pod model.Pod, node, cardID, requestID string) (model.Lease, error)
	activate func(ctx context.Context, leaseID, requestID string) (model.Lease, error)
	abort    func(ctx context.Context, leaseID, requestID string) (model.Lease, error)
}

func (s *stubAdmissionClient) ReservePod(ctx context.Context, pod model.Pod, node, cardID, requestID string) (model.Lease, error) {
	if s.reserve == nil {
		return model.Lease{}, errors.New("reserve not configured")
	}
	return s.reserve(ctx, pod, node, cardID, requestID)
}

func (s *stubAdmissionClient) ActivateLeaseWithRequestID(ctx context.Context, leaseID, requestID string) (model.Lease, error) {
	if s.activate == nil {
		return model.Lease{}, errors.New("activate not configured")
	}
	return s.activate(ctx, leaseID, requestID)
}

func (s *stubAdmissionClient) AbortLeaseWithRequestID(ctx context.Context, leaseID, requestID string) (model.Lease, error) {
	if s.abort == nil {
		return model.Lease{}, errors.New("abort not configured")
	}
	return s.abort(ctx, leaseID, requestID)
}

type liveStubAdmissionClient struct {
	*stubAdmissionClient
	live func(ctx context.Context, node string) ([]model.Lease, error)
}

func (s *liveStubAdmissionClient) LiveLeases(ctx context.Context, node string) ([]model.Lease, error) {
	if s.live == nil {
		return nil, errors.New("live not configured")
	}
	return s.live(ctx, node)
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func newPlainRemotePlugin(t *testing.T, cards CardSource, client AdmissionClient, bindFunc func(model.Pod, model.Placement) error) *Plugin {
	t.Helper()
	return NewWithConfig(Config{
		MarginMiB:    0,
		MaxAgeMillis: 1000,
		Cards:        cards,
		Now:          fixedNow(1500),
		BindFunc:     bindFunc,
		Admission:    client,
	})
}

func TestRemoteReserveErrorClassification(t *testing.T) {
	ctx := context.Background()
	pod := gpuPod("remote-classify", 1, 1024)

	t.Run("capacity conflict is unschedulable", func(t *testing.T) {
		dir := t.TempDir()
		store, err := lease.OpenStore(filepath.Join(dir, "leases.json"))
		if err != nil {
			t.Fatal(err)
		}
		serverCard := model.Card{
			ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096,
			DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096, MeasuredAtMillis: 1000,
		}
		handler, err := admission.NewHandler(admission.Config{
			Store: store,
			Gate:  reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
			Cards: staticAdmissionCards{serverCard},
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
		if _, err := c.ReservePod(ctx, model.Pod{ID: "occupant", Slices: 4, MemoryMiB: 4096}, "node-a", "card-a", "occ-1"); err != nil {
			t.Fatalf("occupy card: %v", err)
		}
		p := newPlainRemotePlugin(t, StaticCardSource{"node-a": {freshCard()}}, c, nil)
		state := newFakeState()
		status := p.Reserve(ctx, state, pod, "node-a")
		if status.Code() != framework.Unschedulable || status.IsSuccess() {
			t.Fatalf("Reserve capacity status = %v: %s, want Unschedulable", status.Code(), status.Message())
		}
		data := readCycleData(state)
		if data == nil || data.LeaseID != "" || data.RequestID == "" {
			t.Fatalf("cycle state after rejection = %+v, want retryable request id", data)
		}
	})

	t.Run("auth 401 is error", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":"unauthorized"}`)
		}))
		t.Cleanup(server.Close)
		c, err := admissionclient.New(server.URL, "wrong-token")
		if err != nil {
			t.Fatal(err)
		}
		p := newPlainRemotePlugin(t, StaticCardSource{"node-a": {freshCard()}}, c, nil)
		state := newFakeState()
		status := p.Reserve(ctx, state, pod, "node-a")
		if status.Code() != framework.Error || status.IsSuccess() {
			t.Fatalf("Reserve auth status = %v: %s, want Error", status.Code(), status.Message())
		}
	})

	t.Run("transport error is error", func(t *testing.T) {
		c, err := admissionclient.NewWithConfig(admissionclient.Config{
			BaseURL: "http://admission.invalid",
			HTTPClient: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				return nil, errors.New("connection refused")
			})},
		})
		if err != nil {
			t.Fatal(err)
		}
		p := newPlainRemotePlugin(t, StaticCardSource{"node-a": {freshCard()}}, c, nil)
		state := newFakeState()
		status := p.Reserve(ctx, state, pod, "node-a")
		if status.Code() != framework.Error || status.IsSuccess() {
			t.Fatalf("Reserve transport status = %v: %s, want Error", status.Code(), status.Message())
		}
	})

	t.Run("commit uncertain is error and keeps request id", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, `{"error":"journal committed but fsync failed","code":"commit_uncertain"}`)
		}))
		t.Cleanup(server.Close)
		c, err := admissionclient.New(server.URL, "")
		if err != nil {
			t.Fatal(err)
		}
		p := newPlainRemotePlugin(t, StaticCardSource{"node-a": {freshCard()}}, c, nil)
		state := newFakeState()
		status := p.Reserve(ctx, state, pod, "node-a")
		if status.Code() != framework.Error || status.IsSuccess() {
			t.Fatalf("Reserve commit_uncertain status = %v: %s, want Error", status.Code(), status.Message())
		}
		data := readCycleData(state)
		if data == nil || data.RequestID == "" || data.LeaseID != "" {
			t.Fatalf("cycle state after commit_uncertain = %+v, want retryable request id", data)
		}
	})

	t.Run("protocol error is error", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{}`)
		}))
		t.Cleanup(server.Close)
		c, err := admissionclient.New(server.URL, "")
		if err != nil {
			t.Fatal(err)
		}
		p := newPlainRemotePlugin(t, StaticCardSource{"node-a": {freshCard()}}, c, nil)
		state := newFakeState()
		status := p.Reserve(ctx, state, pod, "node-a")
		if status.Code() != framework.Error || status.IsSuccess() {
			t.Fatalf("Reserve protocol status = %v: %s, want Error", status.Code(), status.Message())
		}
		if !strings.Contains(status.Message(), "invalid response") {
			t.Fatalf("protocol error message = %q, want invalid response", status.Message())
		}
	})
}

func TestRemoteReserveRejectsInconsistentLeaseResponses(t *testing.T) {
	ctx := context.Background()
	pod := gpuPod("remote-inconsistent", 1, 1024)
	valid := model.Lease{
		ID: "lease-1", PodID: "default/remote-inconsistent",
		Placement: model.Placement{Node: "node-a", CardID: "card-a"},
		State:     model.LeasePending, Slices: 1, MemoryMiB: 1024,
	}
	cases := map[string]model.Lease{
		"empty":             {},
		"missing id":        func() model.Lease { l := valid; l.ID = ""; return l }(),
		"wrong pod":         func() model.Lease { l := valid; l.PodID = "default/other"; return l }(),
		"wrong node":        func() model.Lease { l := valid; l.Placement.Node = "node-b"; return l }(),
		"wrong card":        func() model.Lease { l := valid; l.Placement.CardID = "card-b"; return l }(),
		"released state":    func() model.Lease { l := valid; l.State = model.LeaseReleased; return l }(),
		"negative resource": func() model.Lease { l := valid; l.Slices = -1; return l }(),
	}
	for name, response := range cases {
		t.Run(name, func(t *testing.T) {
			client := &stubAdmissionClient{reserve: func(context.Context, model.Pod, string, string, string) (model.Lease, error) {
				return response, nil
			}}
			p := newPlainRemotePlugin(t, StaticCardSource{"node-a": {freshCard()}}, client, nil)
			state := newFakeState()
			status := p.Reserve(ctx, state, pod, "node-a")
			if status.Code() != framework.Error || status.IsSuccess() {
				t.Fatalf("Reserve inconsistent status = %v: %s, want Error", status.Code(), status.Message())
			}
			data := readCycleData(state)
			if data == nil || data.LeaseID != "" || data.RequestID == "" {
				t.Fatalf("cycle state after inconsistent response = %+v, want no lease and retained request id", data)
			}
			if pending := p.remotePendingLeases(); len(pending) != 0 {
				t.Fatalf("inconsistent response populated remote pending: %+v", pending)
			}
		})
	}
}

func TestRemotePreBindValidatesActivationResponse(t *testing.T) {
	ctx := context.Background()
	pod := gpuPod("remote-prebind-invalid", 1, 1024)
	baseLease := model.Lease{
		ID: "lease-1", PodID: "default/remote-prebind-invalid",
		Placement: model.Placement{Node: "node-a", CardID: "card-a"},
		State:     model.LeasePending, Slices: 1, MemoryMiB: 1024,
	}
	cases := map[string]func(ctx context.Context, leaseID, requestID string) (model.Lease, error){
		"empty response": func(context.Context, string, string) (model.Lease, error) {
			return model.Lease{}, nil
		},
		"wrong id": func(context.Context, string, string) (model.Lease, error) {
			l := baseLease
			l.ID = "lease-other"
			l.State = model.LeaseActive
			return l, nil
		},
		"pending state": func(context.Context, string, string) (model.Lease, error) {
			return baseLease, nil
		},
		"mismatched placement": func(context.Context, string, string) (model.Lease, error) {
			l := baseLease
			l.State = model.LeaseActive
			l.Placement.CardID = "card-b"
			return l, nil
		},
	}
	for name, activate := range cases {
		t.Run(name, func(t *testing.T) {
			client := &stubAdmissionClient{
				reserve: func(context.Context, model.Pod, string, string, string) (model.Lease, error) {
					return baseLease, nil
				},
				activate: activate,
			}
			p := newPlainRemotePlugin(t, StaticCardSource{"node-a": {freshCard()}}, client, nil)
			state := newFakeState()
			if status := p.Reserve(ctx, state, pod, "node-a"); !status.IsSuccess() {
				t.Fatalf("reserve = %v: %s", status.Code(), status.Message())
			}
			status := p.PreBind(ctx, state, pod, "node-a")
			if status.Code() != framework.Error || status.IsSuccess() {
				t.Fatalf("PreBind invalid activation = %v: %s, want Error", status.Code(), status.Message())
			}
			pending := p.remotePendingLeases()
			if len(pending) != 1 || pending[0].State != model.LeasePending {
				t.Fatalf("remote pending after invalid PreBind = %+v, want pending preserved", pending)
			}
		})
	}

	t.Run("valid short response with id and state succeeds", func(t *testing.T) {
		client := &stubAdmissionClient{
			reserve: func(context.Context, model.Pod, string, string, string) (model.Lease, error) {
				return baseLease, nil
			},
			activate: func(_ context.Context, leaseID, _ string) (model.Lease, error) {
				l := baseLease
				l.ID = leaseID
				l.State = model.LeaseActive
				return l, nil
			},
		}
		p := newPlainRemotePlugin(t, StaticCardSource{"node-a": {freshCard()}}, client, nil)
		state := newFakeState()
		if status := p.Reserve(ctx, state, pod, "node-a"); !status.IsSuccess() {
			t.Fatalf("reserve = %v: %s", status.Code(), status.Message())
		}
		if status := p.PreBind(ctx, state, pod, "node-a"); !status.IsSuccess() {
			t.Fatalf("PreBind valid activation = %v: %s", status.Code(), status.Message())
		}
		pending := p.remotePendingLeases()
		if len(pending) != 1 || pending[0].State != model.LeaseActive || pending[0].Placement.Node != "node-a" {
			t.Fatalf("remote pending after valid PreBind = %+v", pending)
		}
	})

	t.Run("http empty lease response is error", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Path == "/activate" {
				_, _ = io.WriteString(w, `{"lease":{}}`)
				return
			}
			_, _ = io.WriteString(w, `{"error":"unexpected"}`)
		}))
		t.Cleanup(server.Close)
		c, err := admissionclient.New(server.URL, "")
		if err != nil {
			t.Fatal(err)
		}
		p := newPlainRemotePlugin(t, StaticCardSource{"node-a": {freshCard()}}, c, nil)
		state := newFakeState()
		state.Write(stateKey, &cycleData{
			LeaseID: "lease-1", Placement: model.Placement{Node: "node-a", CardID: "card-a"},
			RequestID: "req-1",
		})
		status := p.PreBind(ctx, state, pod, "node-a")
		if status.Code() != framework.Error || status.IsSuccess() {
			t.Fatalf("PreBind empty HTTP response = %v: %s, want Error", status.Code(), status.Message())
		}
	})
}

func TestRemoteBindVerifiesActiveLeaseAndCycleState(t *testing.T) {
	ctx := context.Background()
	pod := gpuPod("remote-bind-verify", 1, 1024)
	baseLease := model.Lease{
		ID: "lease-1", PodID: "default/remote-bind-verify",
		Placement: model.Placement{Node: "node-a", CardID: "card-a"},
		State:     model.LeasePending, Slices: 1, MemoryMiB: 1024,
	}
	t.Run("pending lease rejects bind", func(t *testing.T) {
		bindCalls := 0
		client := &liveStubAdmissionClient{
			stubAdmissionClient: &stubAdmissionClient{
				reserve: func(context.Context, model.Pod, string, string, string) (model.Lease, error) {
					return baseLease, nil
				},
			},
			live: func(context.Context, string) ([]model.Lease, error) {
				return []model.Lease{baseLease}, nil
			},
		}
		p := newPlainRemotePlugin(t, StaticCardSource{"node-a": {freshCard()}}, client, func(model.Pod, model.Placement) error {
			bindCalls++
			return nil
		})
		state := newFakeState()
		if status := p.Reserve(ctx, state, pod, "node-a"); !status.IsSuccess() {
			t.Fatalf("reserve = %v: %s", status.Code(), status.Message())
		}
		status := p.Bind(ctx, state, pod, "node-a")
		if status.Code() != framework.Error || status.IsSuccess() {
			t.Fatalf("Bind pending lease = %v: %s, want Error", status.Code(), status.Message())
		}
		if bindCalls != 0 {
			t.Fatalf("bind called %d times for non-active lease", bindCalls)
		}
	})

	t.Run("missing live lease rejects bind", func(t *testing.T) {
		client := &liveStubAdmissionClient{
			stubAdmissionClient: &stubAdmissionClient{},
			live: func(context.Context, string) ([]model.Lease, error) {
				return []model.Lease{}, nil
			},
		}
		p := newPlainRemotePlugin(t, StaticCardSource{"node-a": {freshCard()}}, client, func(model.Pod, model.Placement) error {
			return nil
		})
		state := newFakeState()
		state.Write(stateKey, &cycleData{LeaseID: "lease-1", Placement: model.Placement{Node: "node-a", CardID: "card-a"}})
		status := p.Bind(ctx, state, pod, "node-a")
		if status.Code() != framework.Error || status.IsSuccess() {
			t.Fatalf("Bind missing live lease = %v: %s, want Error", status.Code(), status.Message())
		}
	})

	t.Run("active live lease allows bind", func(t *testing.T) {
		active := baseLease
		active.State = model.LeaseActive
		bindCalls := 0
		client := &liveStubAdmissionClient{
			stubAdmissionClient: &stubAdmissionClient{},
			live: func(context.Context, string) ([]model.Lease, error) {
				return []model.Lease{active}, nil
			},
		}
		p := newPlainRemotePlugin(t, StaticCardSource{"node-a": {freshCard()}}, client, func(model.Pod, model.Placement) error {
			bindCalls++
			return nil
		})
		state := newFakeState()
		state.Write(stateKey, &cycleData{LeaseID: "lease-1", Placement: model.Placement{Node: "node-a", CardID: "card-a"}})
		if status := p.Bind(ctx, state, pod, "node-a"); !status.IsSuccess() {
			t.Fatalf("Bind active lease = %v: %s", status.Code(), status.Message())
		}
		if bindCalls != 1 {
			t.Fatalf("bind calls = %d, want 1", bindCalls)
		}
	})

	t.Run("wire bind without prebind rejects pending lease", func(t *testing.T) {
		bindCalls := 0
		p, c, _ := newRemoteScheduler(t, func(model.Pod, model.Placement) error {
			bindCalls++
			return nil
		})
		state := newFakeState()
		if status := p.Reserve(ctx, state, pod, "node-a"); !status.IsSuccess() {
			t.Fatalf("reserve = %v: %s", status.Code(), status.Message())
		}
		if status := p.Bind(ctx, state, pod, "node-a"); status.IsSuccess() || status.Code() != framework.Error {
			t.Fatalf("Bind before PreBind = %v: %s, want Error", status.Code(), status.Message())
		}
		if bindCalls != 0 {
			t.Fatalf("bind calls = %d, want 0", bindCalls)
		}
		statusResp, err := c.Status(ctx)
		if err != nil || statusResp.Live != 1 || statusResp.Leases[0].State != string(model.LeasePending) {
			t.Fatalf("status after rejected bind = %+v, err=%v", statusResp, err)
		}
	})

	t.Run("cycle state placement mismatch rejects bind", func(t *testing.T) {
		p := newPlainRemotePlugin(t, StaticCardSource{"node-a": {freshCard()}}, &stubAdmissionClient{}, func(model.Pod, model.Placement) error {
			return nil
		})
		state := newFakeState()
		state.Write(stateKey, &cycleData{LeaseID: "lease-1", Placement: model.Placement{Node: "node-b", CardID: "card-a"}})
		if status := p.Bind(ctx, state, pod, "node-a"); status.IsSuccess() || status.Code() != framework.Error {
			t.Fatalf("Bind placement mismatch = %v: %s, want Error", status.Code(), status.Message())
		}
		state.Write(stateKey, &cycleData{LeaseID: "lease-1", Placement: model.Placement{Node: "node-a"}})
		if status := p.Bind(ctx, state, pod, "node-a"); status.IsSuccess() || status.Code() != framework.Error {
			t.Fatalf("Bind incomplete placement = %v: %s, want Error", status.Code(), status.Message())
		}
	})

	t.Run("live lease verification is bounded", func(t *testing.T) {
		var hadDeadline bool
		client := &liveStubAdmissionClient{
			stubAdmissionClient: &stubAdmissionClient{},
			live: func(ctx context.Context, _ string) ([]model.Lease, error) {
				_, hadDeadline = ctx.Deadline()
				<-ctx.Done()
				return nil, ctx.Err()
			},
		}
		p := newPlainRemotePlugin(t, StaticCardSource{"node-a": {freshCard()}}, client, func(model.Pod, model.Placement) error {
			return nil
		})
		p.remoteTimeout = 20 * time.Millisecond
		state := newFakeState()
		state.Write(stateKey, &cycleData{LeaseID: "lease-1", Placement: model.Placement{Node: "node-a", CardID: "card-a"}})
		start := time.Now()
		status := p.Bind(ctx, state, pod, "node-a")
		if status.IsSuccess() || status.Code() != framework.Error {
			t.Fatalf("Bind timed out verification = %v: %s, want Error", status.Code(), status.Message())
		}
		if !hadDeadline || time.Since(start) > 2*time.Second {
			t.Fatalf("Bind verification deadline=%v elapsed=%v, want bounded", hadDeadline, time.Since(start))
		}
	})
}

func TestDRAPodsPassThroughLeaseAdapterUnmanaged(t *testing.T) {
	ctx := context.Background()
	draPods := map[string]*v1.Pod{
		"spec resource claims": func() *v1.Pod {
			p := gpuPod("dra-spec", 1, 1024)
			p.Spec.ResourceClaims = []v1.PodResourceClaim{{Name: "gpu"}}
			return p
		}(),
		"container claims": func() *v1.Pod {
			p := gpuPod("dra-container", 1, 1024)
			p.Spec.Containers[0].Resources.Claims = []v1.ResourceClaim{{Name: "gpu"}}
			return p
		}(),
	}
	for name, pod := range draPods {
		t.Run("local "+name, func(t *testing.T) {
			bindCalls := 0
			plugin := NewWithConfig(Config{
				MarginMiB: 0, MaxAgeMillis: 1000,
				Cards: StaticCardSource{"node-a": {freshCard()}},
				Now:   fixedNow(1000),
				BindFunc: func(model.Pod, model.Placement) error {
					bindCalls++
					return nil
				},
			})
			node := fakeNode("node-a")
			state := newFakeState()
			if _, status := plugin.PreFilter(ctx, state, pod, []framework.NodeInfo{node}); !status.IsSuccess() {
				t.Fatalf("PreFilter = %v: %s", status.Code(), status.Message())
			}
			if status := plugin.Filter(ctx, state, pod, node); !status.IsSuccess() {
				t.Fatalf("Filter = %v: %s", status.Code(), status.Message())
			}
			if score, status := plugin.Score(ctx, state, pod, node); !status.IsSuccess() || score != 0 {
				t.Fatalf("Score = %d/%v: %s", score, status.Code(), status.Message())
			}
			if status := plugin.Reserve(ctx, state, pod, "node-a"); !status.IsSuccess() {
				t.Fatalf("Reserve = %v: %s", status.Code(), status.Message())
			}
			if status := plugin.PreBindPreFlight(ctx, state, pod, "node-a"); status.Code() != framework.Skip {
				t.Fatalf("PreBindPreFlight = %v, want Skip", status.Code())
			}
			if status := plugin.PreBind(ctx, state, pod, "node-a"); status.Code() != framework.Skip {
				t.Fatalf("PreBind = %v, want Skip", status.Code())
			}
			if status := plugin.Bind(ctx, state, pod, "node-a"); status.Code() != framework.Skip {
				t.Fatalf("Bind = %v, want Skip", status.Code())
			}
			plugin.Unreserve(ctx, state, pod, "node-a")
			if leases := plugin.LocalLeases(); len(leases) != 0 {
				t.Fatalf("DRA pod created local leases: %+v", leases)
			}
			if data := readCycleData(state); data != nil {
				t.Fatalf("DRA pod wrote cycle lease data: %+v", data)
			}
			if bindCalls != 0 {
				t.Fatalf("DRA pod called BindFunc %d times", bindCalls)
			}
		})

		t.Run("remote "+name, func(t *testing.T) {
			bindCalls := 0
			plugin, client, _ := newRemoteScheduler(t, func(model.Pod, model.Placement) error {
				bindCalls++
				return nil
			})
			node := fakeNode("node-a")
			state := newFakeState()
			if _, status := plugin.PreFilter(ctx, state, pod, []framework.NodeInfo{node}); !status.IsSuccess() {
				t.Fatalf("PreFilter = %v: %s", status.Code(), status.Message())
			}
			if status := plugin.Filter(ctx, state, pod, node); !status.IsSuccess() {
				t.Fatalf("Filter = %v: %s", status.Code(), status.Message())
			}
			if score, status := plugin.Score(ctx, state, pod, node); !status.IsSuccess() || score != 0 {
				t.Fatalf("Score = %d/%v: %s", score, status.Code(), status.Message())
			}
			if status := plugin.Reserve(ctx, state, pod, "node-a"); !status.IsSuccess() {
				t.Fatalf("Reserve = %v: %s", status.Code(), status.Message())
			}
			if status := plugin.PreBind(ctx, state, pod, "node-a"); status.Code() != framework.Skip {
				t.Fatalf("PreBind = %v, want Skip", status.Code())
			}
			if status := plugin.Bind(ctx, state, pod, "node-a"); status.Code() != framework.Skip {
				t.Fatalf("Bind = %v, want Skip", status.Code())
			}
			plugin.Unreserve(ctx, state, pod, "node-a")
			statusResp, err := client.Status(ctx)
			if err != nil || statusResp.Live != 0 || len(statusResp.Leases) != 0 {
				t.Fatalf("remote status after DRA pod = %+v, err=%v", statusResp, err)
			}
			if bindCalls != 0 {
				t.Fatalf("DRA pod called BindFunc %d times", bindCalls)
			}
		})
	}
}

func policyClusterCard(id, node string, usedSlices int, freeMiB int64) model.Card {
	totalMiB := int64(8192)
	return model.Card{
		ID: id, Node: node, SliceCount: 4, UsedSlices: usedSlices,
		MemoryMiB: totalMiB, DeclaredFreeMiB: freeMiB, MeasuredFreeMiB: freeMiB,
		MeasuredUsedMiB: totalMiB - freeMiB, MeasuredAtMillis: 1000,
	}
}

func TestPluginPolicyUsesFullClusterInventory(t *testing.T) {
	ctx := context.Background()
	cardA := policyClusterCard("card-a", "node-a", 1, 6144)
	cardBRoomy := policyClusterCard("card-b", "node-b", 0, 8192)
	cardBPacked := policyClusterCard("card-b", "node-b", 3, 2048)
	topo := policyTestTopology(t,
		topology.Endpoint{ID: "card-a", Node: "node-a", Switch: "switch-0", Rack: "rack-0", Domain: "domain-0"},
		topology.Endpoint{ID: "card-b", Node: "node-b", Switch: "switch-0", Rack: "rack-0", Domain: "domain-0"},
	)
	pod := gpuPod("cluster-policy", 1, 1024)
	modelPod := model.Pod{ID: "default/cluster-policy", Slices: 1, MemoryMiB: 1024}

	expectedScore := func(t *testing.T, p *Plugin, inventory []model.Card) int64 {
		t.Helper()
		ranked, err := p.scoringPolicy().Score(scheduling.Request{
			Pod:          modelPod,
			Inventory:    inventory,
			CandidateIDs: []string{"card-a"},
		})
		if err != nil {
			t.Fatalf("expected policy score: %v", err)
		}
		score := int64(math.Round(ranked[0].Score))
		if score < 0 {
			score = 0
		}
		if score > framework.MaxNodeScore {
			score = framework.MaxNodeScore
		}
		return score
	}

	for name, cardB := range map[string]model.Card{"roomy": cardBRoomy, "packed": cardBPacked} {
		t.Run("other node "+name, func(t *testing.T) {
			plugin := NewWithConfig(Config{
				MarginMiB: 0, MaxAgeMillis: 1000, Now: fixedNow(1000),
				Cards:               StaticCardSource{"node-a": {cardA}, "node-b": {cardB}},
				Topology:            topo,
				TopologyWeight:      100,
				FragmentationWeight: 1,
			})
			score, status := plugin.Score(ctx, newFakeState(), pod, fakeNode("node-a"))
			if !status.IsSuccess() {
				t.Fatalf("Score = %v: %s", status.Code(), status.Message())
			}
			want := expectedScore(t, plugin, []model.Card{cardA, cardB})
			if score != want {
				t.Fatalf("adapter Score(node-a) = %d, want full-inventory score %d", score, want)
			}
		})
	}

	// Changing the other node's card state changes node-a's score; a node-local
	// inventory would ignore node-b entirely.
	roomyPlugin := NewWithConfig(Config{
		MarginMiB: 0, MaxAgeMillis: 1000, Now: fixedNow(1000),
		Cards:               StaticCardSource{"node-a": {cardA}, "node-b": {cardBRoomy}},
		Topology:            topo,
		TopologyWeight:      100,
		FragmentationWeight: 1,
	})
	packedPlugin := NewWithConfig(Config{
		MarginMiB: 0, MaxAgeMillis: 1000, Now: fixedNow(1000),
		Cards:               StaticCardSource{"node-a": {cardA}, "node-b": {cardBPacked}},
		Topology:            topo,
		TopologyWeight:      100,
		FragmentationWeight: 1,
	})
	roomyScore, statusA := roomyPlugin.Score(ctx, newFakeState(), pod, fakeNode("node-a"))
	packedScore, statusB := packedPlugin.Score(ctx, newFakeState(), pod, fakeNode("node-a"))
	if !statusA.IsSuccess() || !statusB.IsSuccess() {
		t.Fatalf("scores status = %v/%v: %s / %s", statusA.Code(), statusB.Code(), statusA.Message(), statusB.Message())
	}
	if roomyScore == packedScore {
		t.Fatalf("node-a score did not depend on node-b inventory: roomy=%d packed=%d", roomyScore, packedScore)
	}

	// Reserve uses the same full inventory to choose the card on node-a.
	packedA := policyClusterCard("card-packed", "node-a", 3, 2048)
	roomyA := policyClusterCard("card-roomy", "node-a", 1, 6144)
	sameNodeTopo := policyTestTopology(t,
		topology.Endpoint{ID: "card-packed", Node: "node-a", Switch: "switch-0", Rack: "rack-0", Domain: "domain-0"},
		topology.Endpoint{ID: "card-roomy", Node: "node-a", Switch: "switch-0", Rack: "rack-0", Domain: "domain-0"},
		topology.Endpoint{ID: "card-b", Node: "node-b", Switch: "switch-0", Rack: "rack-0", Domain: "domain-0"},
	)
	reservePlugin := NewWithConfig(Config{
		MarginMiB: 0, MaxAgeMillis: 1000, Now: fixedNow(1000),
		Cards:               StaticCardSource{"node-a": {packedA, roomyA}, "node-b": {cardBPacked}},
		Topology:            sameNodeTopo,
		TopologyWeight:      100,
		FragmentationWeight: 100,
	})
	state := newFakeState()
	if status := reservePlugin.Reserve(ctx, state, pod, "node-a"); !status.IsSuccess() {
		t.Fatalf("Reserve full inventory = %v: %s", status.Code(), status.Message())
	}
	data := readCycleData(state)
	if data == nil || data.Placement.Node != "node-a" {
		t.Fatalf("reserve cycle data = %+v", data)
	}
	ranked, err := reservePlugin.scoringPolicy().Score(scheduling.Request{
		Pod:          modelPod,
		Inventory:    []model.Card{packedA, roomyA, cardBPacked},
		CandidateIDs: []string{packedA.ID, roomyA.ID},
	})
	if err != nil {
		t.Fatal(err)
	}
	if data.Placement.CardID != ranked[0].CardID {
		t.Fatalf("Reserve selected %q, want full-inventory top candidate %q", data.Placement.CardID, ranked[0].CardID)
	}
}

func TestPluginPolicyClusterInventoryOverlayOwnershipAndFailure(t *testing.T) {
	ctx := context.Background()
	cardA := policyClusterCard("card-a", "node-a", 1, 6144)
	cardB := policyClusterCard("card-b", "node-b", 0, 8192)
	topo := policyTestTopology(t,
		topology.Endpoint{ID: "card-a", Node: "node-a", Switch: "switch-0", Rack: "rack-0", Domain: "domain-0"},
		topology.Endpoint{ID: "card-b", Node: "node-b", Switch: "switch-0", Rack: "rack-0", Domain: "domain-0"},
	)
	pod := gpuPod("cluster-overlay", 1, 1024)
	modelPod := model.Pod{ID: "default/cluster-overlay", Slices: 1, MemoryMiB: 1024}

	t.Run("effective overlay replaces current node cards", func(t *testing.T) {
		client := &stubAdmissionClient{}
		plugin := NewWithConfig(Config{
			MarginMiB: 0, MaxAgeMillis: 1000, Now: fixedNow(1000),
			Cards:               StaticCardSource{"node-a": {cardA}, "node-b": {cardB}},
			Topology:            topo,
			TopologyWeight:      100,
			FragmentationWeight: 1,
			Admission:           client,
		})
		plugin.trackRemotePending(model.Lease{
			ID: "pending-1", PodID: "default/other", Placement: model.Placement{Node: "node-a", CardID: "card-a"},
			State: model.LeasePending, Slices: 2, MemoryMiB: 2048, StartMillis: 1000,
		})
		effective, err := plugin.effectiveCardsContext(ctx, "node-a", []model.Card{cardA})
		if err != nil {
			t.Fatal(err)
		}
		expectedInventory := []model.Card{effective[0], cardB}
		ranked, err := plugin.scoringPolicy().Score(scheduling.Request{
			Pod: modelPod, Inventory: expectedInventory, CandidateIDs: []string{"card-a"},
		})
		if err != nil {
			t.Fatal(err)
		}
		want := int64(math.Round(ranked[0].Score))
		got, status := plugin.Score(ctx, newFakeState(), pod, fakeNode("node-a"))
		if !status.IsSuccess() || got != want {
			t.Fatalf("overlay Score = %d/%v: %s, want %d", got, status.Code(), status.Message(), want)
		}
	})

	t.Run("ownership filters cluster inventory before topology", func(t *testing.T) {
		manifest := cardownership.OwnershipManifest{Cards: []cardownership.CardOwnership{
			{Node: "node-a", CardID: "card-a", UUID: "GPU-A", PCIAddress: "0000:01:00.0", Owner: cardownership.CardOwnerLease},
			{Node: "node-b", CardID: "card-b", UUID: "GPU-B", PCIAddress: "0000:02:00.0", Owner: cardownership.CardOwnerDRA},
		}}
		policy, err := cardownership.NewPolicy(&manifest)
		if err != nil {
			t.Fatal(err)
		}
		leaseCard := cardA
		leaseCard.UUID, leaseCard.PCIAddress = "GPU-A", "0000:01:00.0"
		draCard := cardB
		draCard.UUID, draCard.PCIAddress = "GPU-B", "0000:02:00.0"
		leaseOnlyTopo := policyTestTopology(t,
			topology.Endpoint{ID: "card-a", Node: "node-a", Switch: "switch-0", Rack: "rack-0", Domain: "domain-0"},
		)
		plugin := NewWithConfig(Config{
			MarginMiB: 0, MaxAgeMillis: 1000, Now: fixedNow(1000),
			Cards:          StaticCardSource{"node-a": {leaseCard}, "node-b": {draCard}},
			Topology:       leaseOnlyTopo,
			TopologyWeight: 100,
			Ownership:      policy,
		})
		ranked, err := plugin.scoringPolicy().Score(scheduling.Request{
			Pod: modelPod, Inventory: []model.Card{leaseCard}, CandidateIDs: []string{"card-a"},
		})
		if err != nil {
			t.Fatal(err)
		}
		want := int64(math.Round(ranked[0].Score))
		got, status := plugin.Score(ctx, newFakeState(), pod, fakeNode("node-a"))
		if !status.IsSuccess() || got != want {
			t.Fatalf("ownership cluster Score = %d/%v: %s, want %d", got, status.Code(), status.Message(), want)
		}
	})

	t.Run("card source without AllCards fails closed only when policy enabled", func(t *testing.T) {
		source := &nodeOnlyCardSource{cards: []model.Card{cardA, cardB}}
		legacy := NewWithConfig(Config{MarginMiB: 0, MaxAgeMillis: 1000, Now: fixedNow(1000), Cards: source})
		if score, status := legacy.Score(ctx, newFakeState(), pod, fakeNode("node-a")); !status.IsSuccess() || score < 0 {
			t.Fatalf("legacy node-only score = %d/%v: %s", score, status.Code(), status.Message())
		}
		legacyState := newFakeState()
		if status := legacy.Reserve(ctx, legacyState, pod, "node-a"); !status.IsSuccess() {
			t.Fatalf("legacy node-only reserve = %v: %s", status.Code(), status.Message())
		}

		policyPlugin := NewWithConfig(Config{
			MarginMiB: 0, MaxAgeMillis: 1000, Now: fixedNow(1000), Cards: source,
			Topology: topo, TopologyWeight: 1,
		})
		if _, status := policyPlugin.Score(ctx, newFakeState(), pod, fakeNode("node-a")); status.Code() != framework.Error || !strings.Contains(status.Message(), "AllCards") {
			t.Fatalf("policy Score without AllCards = %v: %s, want Error mentioning AllCards", status.Code(), status.Message())
		}
		if status := policyPlugin.Reserve(ctx, newFakeState(), pod, "node-a"); status.Code() != framework.Error || !strings.Contains(status.Message(), "AllCards") {
			t.Fatalf("policy Reserve without AllCards = %v: %s, want Error mentioning AllCards", status.Code(), status.Message())
		}
	})
}

type nodeOnlyCardSource struct {
	cards []model.Card
}

func (s *nodeOnlyCardSource) NodeCards(nodeName string) ([]model.Card, error) {
	out := make([]model.Card, 0)
	for _, card := range s.cards {
		if card.Node == nodeName {
			out = append(out, card)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no cards for node %q", nodeName)
	}
	return out, nil
}

func TestDefaultStaticAndSnapshotSourcesSupportAllCards(t *testing.T) {
	a := model.Card{ID: "card-a", Node: "node-a"}
	b := model.Card{ID: "card-b", Node: "node-b"}
	all, err := StaticCardSource{"node-b": {b}, "node-a": {a}}.AllCards()
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 || all[0].ID != "card-a" || all[1].ID != "card-b" {
		t.Fatalf("StaticCardSource.AllCards = %+v", all)
	}
	if _, err := (StaticCardSource{}).AllCards(); err == nil {
		t.Fatal("empty StaticCardSource.AllCards succeeded")
	}
	dup := StaticCardSource{"node-a": {{ID: "card-a", Node: "node-a"}}, "node-b": {{ID: "card-a", Node: "node-b"}}}
	if _, err := dup.AllCards(); err == nil || !strings.Contains(err.Error(), "duplicate card id") {
		t.Fatalf("duplicate AllCards error = %v", err)
	}

	dir := t.TempDir()
	writeTelemetrySnapshot(t, filepath.Join(dir, "node-a.json"), telemetrySnapshot(9000, "card-a", "node-a"))
	writeTelemetrySnapshot(t, filepath.Join(dir, "node-b.json"), telemetrySnapshot(9000, "card-b", "node-b"))
	source := SnapshotCardSource{Dir: dir, MaxAgeMillis: 5000, Now: fixedNow(10000)}
	snapshotAll, err := source.AllCards()
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshotAll) != 2 || snapshotAll[0].Node != "node-a" || snapshotAll[1].Node != "node-b" {
		t.Fatalf("SnapshotCardSource.AllCards = %+v", snapshotAll)
	}
}

func TestPluginConfigFreshnessValidation(t *testing.T) {
	ctx := context.Background()
	pod := gpuPod("freshness-config", 1, 1024)
	node := fakeNode("node-a")

	for name, cfg := range map[string]Config{
		"zero max age":     {MarginMiB: 0, Cards: StaticCardSource{"node-a": {freshCard()}}, Now: fixedNow(1000)},
		"negative max age": {MarginMiB: 0, MaxAgeMillis: -1, Cards: StaticCardSource{"node-a": {freshCard()}}, Now: fixedNow(1000)},
		"negative margin":  {MarginMiB: -1, MaxAgeMillis: 1000, Cards: StaticCardSource{"node-a": {freshCard()}}, Now: fixedNow(1000)},
	} {
		t.Run(name, func(t *testing.T) {
			p := NewWithConfig(cfg)
			if p.initErr == nil {
				t.Fatalf("NewWithConfig accepted %s", name)
			}
			if _, status := p.PreFilter(ctx, newFakeState(), pod, nil); status.Code() != framework.UnschedulableAndUnresolvable {
				t.Fatalf("PreFilter = %v: %s, want UnschedulableAndUnresolvable", status.Code(), status.Message())
			}
			if status := p.Filter(ctx, newFakeState(), pod, node); status.Code() != framework.Error {
				t.Fatalf("Filter = %v: %s, want Error", status.Code(), status.Message())
			}
			if status := p.Reserve(ctx, newFakeState(), pod, "node-a"); status.Code() != framework.Error {
				t.Fatalf("Reserve = %v: %s, want Error", status.Code(), status.Message())
			}
		})
	}

	disabled := NewWithConfig(Config{
		MarginMiB: 0, MaxAgeMillis: 0, DisableFreshnessCheck: true,
		Cards: StaticCardSource{"node-a": {freshCard()}}, Now: fixedNow(1000),
	})
	if disabled.initErr != nil {
		t.Fatalf("DisableFreshnessCheck config error: %v", disabled.initErr)
	}
	if status := disabled.Filter(ctx, newFakeState(), pod, node); !status.IsSuccess() {
		t.Fatalf("explicit disabled freshness filter = %v: %s", status.Code(), status.Message())
	}
	stale := freshCard()
	stale.Stale = true
	disabledStale := NewWithConfig(Config{
		MarginMiB: 0, DisableFreshnessCheck: true,
		Cards: StaticCardSource{"node-a": {stale}}, Now: fixedNow(1000),
	})
	if status := disabledStale.Filter(ctx, newFakeState(), pod, node); status.IsSuccess() || !strings.Contains(status.Message(), "stale_telemetry") {
		t.Fatalf("explicit disabled freshness stale filter = %v: %s, want stale_telemetry", status.Code(), status.Message())
	}
}
