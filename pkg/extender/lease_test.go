package extender

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	admissionclient "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission/client"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

type staticLiveLeases struct {
	mu     sync.Mutex
	leases []model.Lease
	err    error
	calls  int
}

func (r *staticLiveLeases) LiveLeases(context.Context, string) ([]model.Lease, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	if r.err != nil {
		return nil, r.err
	}
	return append([]model.Lease(nil), r.leases...), nil
}

func (r *staticLiveLeases) callCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

func gpuPodWithUID(name, uid string, slices, memoryMiB int64) map[string]any {
	pod := gpuPod(name, slices, memoryMiB)
	pod["metadata"].(map[string]any)["uid"] = uid
	return pod
}

func liveLease(id, podUID, node, card string, state model.LeaseState, slices int, memoryMiB int64) model.Lease {
	return model.Lease{
		ID:          id,
		PodUID:      podUID,
		Placement:   model.Placement{Node: node, CardID: card},
		State:       state,
		StartMillis: standardStamp,
		Slices:      slices,
		MemoryMiB:   memoryMiB,
	}
}

func decodeFilterResult(t *testing.T, rec *httptest.ResponseRecorder) ExtenderFilterResult {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("filter status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var result ExtenderFilterResult
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestStandardFilterLiveLeaseOverlayReducesCapacity(t *testing.T) {
	path := standardSnapshot(t, []map[string]any{
		standardCard("card-a", "node-a", 0, 10240, 8192, 2048),
		standardCard("card-b", "node-b", 0, 10240, 8192, 2048),
	})
	handler := standardHandler(t, path)
	mux := handler.Mux()
	pod := gpuPodWithUID("train", "pod-uid-train", 1, 4096)
	body := map[string]any{"Pod": pod, "NodeNames": []string{"node-a", "node-b"}}

	baseline := decodeFilterResult(t, postPath(t, mux, "/extender/filter", body))
	if baseline.NodeNames == nil || len(*baseline.NodeNames) != 2 {
		t.Fatalf("baseline filter = %+v, want both nodes", baseline)
	}

	reader := &staticLiveLeases{leases: []model.Lease{
		liveLease("lease-b", "pod-uid-other", "node-b", "card-b", model.LeasePending, 1, 5120),
	}}
	if err := handler.ConfigureLease(reader, false); err != nil {
		t.Fatalf("ConfigureLease: %v", err)
	}
	overlaid := decodeFilterResult(t, postPath(t, mux, "/extender/filter", body))
	if overlaid.NodeNames == nil || len(*overlaid.NodeNames) != 1 || (*overlaid.NodeNames)[0] != "node-a" {
		t.Fatalf("overlaid filter nodes = %v, want only node-a", overlaid.NodeNames)
	}
	if overlaid.FailedNodes["node-b"] != reconcile.ReasonMeasuredShortfall {
		t.Fatalf("node-b reason = %q, want measured shortfall", overlaid.FailedNodes["node-b"])
	}

	// The cached catalog must remain raw so removing the feed restores the
	// gate-only decision.
	if err := handler.ConfigureLease(nil, false); err != nil {
		t.Fatalf("ConfigureLease(nil): %v", err)
	}
	restored := decodeFilterResult(t, postPath(t, mux, "/extender/filter", body))
	if restored.NodeNames == nil || len(*restored.NodeNames) != 2 {
		t.Fatalf("restored filter = %+v, want both nodes", restored)
	}
}

func TestStandardFilterOwnLiveLeaseIsNotDoubleCounted(t *testing.T) {
	path := standardSnapshot(t, []map[string]any{
		standardCard("card-a", "node-a", 0, 10240, 8192, 2048),
	})
	handler := standardHandler(t, path)
	reader := &staticLiveLeases{leases: []model.Lease{
		liveLease("lease-self", "pod-uid-self", "node-a", "card-a", model.LeaseActive, 2, 5120),
	}}
	if err := handler.ConfigureLease(reader, true); err != nil {
		t.Fatalf("ConfigureLease: %v", err)
	}
	result := decodeFilterResult(t, postPath(t, handler.Mux(), "/extender/filter", map[string]any{
		"Pod":       gpuPodWithUID("train", "pod-uid-self", 2, 5120),
		"NodeNames": []string{"node-a"},
	}))
	if result.NodeNames == nil || len(*result.NodeNames) != 1 || (*result.NodeNames)[0] != "node-a" {
		t.Fatalf("own-lease filter = %+v, want node-a admitted", result)
	}
	if len(result.FailedNodes) != 0 {
		t.Fatalf("own-lease failed nodes = %+v, want none", result.FailedNodes)
	}
}

func TestStandardFilterRequireLeaseRejectsMissingLease(t *testing.T) {
	path := standardSnapshot(t, []map[string]any{
		standardCard("card-a", "node-a", 0, 10240, 8192, 2048),
		standardCard("card-b", "node-b", 0, 10240, 8192, 2048),
	})
	handler := standardHandler(t, path)
	reader := &staticLiveLeases{leases: []model.Lease{
		liveLease("lease-b", "pod-uid-train", "node-b", "card-b", model.LeasePending, 1, 1024),
	}}
	if err := handler.ConfigureLease(reader, true); err != nil {
		t.Fatalf("ConfigureLease: %v", err)
	}
	mux := handler.Mux()
	pod := gpuPodWithUID("train", "pod-uid-train", 1, 1024)
	result := decodeFilterResult(t, postPath(t, mux, "/extender/filter", map[string]any{
		"Pod":       pod,
		"NodeNames": []string{"node-a", "node-b"},
	}))
	if result.NodeNames == nil || len(*result.NodeNames) != 1 || (*result.NodeNames)[0] != "node-b" {
		t.Fatalf("strict filter nodes = %v, want only node-b", result.NodeNames)
	}
	if result.FailedNodes["node-a"] != ReasonLeaseMissing {
		t.Fatalf("node-a reason = %q, want %q", result.FailedNodes["node-a"], ReasonLeaseMissing)
	}

	noUID := gpuPod("train-no-uid", 1, 1024)
	missing := decodeFilterResult(t, postPath(t, mux, "/extender/filter", map[string]any{
		"Pod":       noUID,
		"NodeNames": []string{"node-b"},
	}))
	if missing.NodeNames == nil || len(*missing.NodeNames) != 0 {
		t.Fatalf("pod without UID nodes = %v, want none", missing.NodeNames)
	}
	if missing.FailedNodes["node-b"] != ReasonLeaseMissing {
		t.Fatalf("pod without UID reason = %q, want %q", missing.FailedNodes["node-b"], ReasonLeaseMissing)
	}

	prioritize := postPath(t, mux, "/extender/prioritize", map[string]any{
		"Pod":       pod,
		"NodeNames": []string{"node-a", "node-b"},
	})
	if prioritize.Code != http.StatusOK {
		t.Fatalf("prioritize status = %d, body = %s", prioritize.Code, prioritize.Body.String())
	}
	var scores HostPriorityList
	if err := json.Unmarshal(prioritize.Body.Bytes(), &scores); err != nil {
		t.Fatal(err)
	}
	if len(scores) != 1 || scores[0].Host != "node-b" {
		t.Fatalf("strict prioritize = %+v, want only node-b", scores)
	}
	emptyPrioritize := postPath(t, mux, "/extender/prioritize", map[string]any{
		"Pod":       noUID,
		"NodeNames": []string{"node-a", "node-b"},
	})
	if emptyPrioritize.Code != http.StatusOK {
		t.Fatalf("prioritize without UID status = %d, body = %s", emptyPrioritize.Code, emptyPrioritize.Body.String())
	}
	var emptyScores HostPriorityList
	if err := json.Unmarshal(emptyPrioritize.Body.Bytes(), &emptyScores); err != nil {
		t.Fatal(err)
	}
	if len(emptyScores) != 0 {
		t.Fatalf("prioritize without UID = %+v, want none", emptyScores)
	}
}

func TestStandardFilterLeaseFeedFailureFailsClosed(t *testing.T) {
	path := standardSnapshot(t, []map[string]any{
		standardCard("card-a", "node-a", 0, 10240, 8192, 2048),
		standardCard("card-b", "node-b", 0, 10240, 8192, 2048),
	})
	gpuBody := map[string]any{
		"Pod":       gpuPodWithUID("train", "pod-uid-train", 1, 1024),
		"NodeNames": []string{"node-a", "node-b"},
	}
	cases := []struct {
		name         string
		requireLease bool
		readerErr    error
		leases       []model.Lease
	}{
		{name: "overlay feed unreachable", readerErr: errors.New("connection refused")},
		{name: "strict feed unreachable", requireLease: true, readerErr: errors.New("connection refused")},
		{name: "strict feed timeout", requireLease: true, readerErr: context.DeadlineExceeded},
		{name: "invalid live state", leases: []model.Lease{
			liveLease("lease-terminal", "pod-uid-train", "node-a", "card-a", model.LeaseReleased, 1, 1024),
		}},
		{name: "missing placement", leases: []model.Lease{
			{ID: "lease-broken", PodUID: "pod-uid-train", State: model.LeasePending, Slices: 1, MemoryMiB: 1024},
		}},
		{name: "duplicate lease id", leases: []model.Lease{
			liveLease("lease-dup", "pod-uid-other", "node-a", "card-a", model.LeasePending, 1, 1024),
			liveLease("lease-dup", "pod-uid-other", "node-b", "card-b", model.LeasePending, 1, 1024),
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			handler := standardHandler(t, path)
			reader := &staticLiveLeases{leases: tc.leases, err: tc.readerErr}
			if err := handler.ConfigureLease(reader, tc.requireLease); err != nil {
				t.Fatalf("ConfigureLease: %v", err)
			}
			result := decodeFilterResult(t, postPath(t, handler.Mux(), "/extender/filter", gpuBody))
			if result.NodeNames == nil || len(*result.NodeNames) != 0 {
				t.Fatalf("failed feed nodes = %v, want none", result.NodeNames)
			}
			for _, node := range []string{"node-a", "node-b"} {
				if result.FailedNodes[node] != ReasonLeaseUnavailable {
					t.Fatalf("%s reason = %q, want %q", node, result.FailedNodes[node], ReasonLeaseUnavailable)
				}
			}
			prioritize := postPath(t, handler.Mux(), "/extender/prioritize", gpuBody)
			if prioritize.Code != http.StatusServiceUnavailable {
				t.Fatalf("prioritize status = %d, want 503", prioritize.Code)
			}
		})
	}
}

func TestStandardFilterLeaseFeedFailureLeavesCPUAndUnmanagedPods(t *testing.T) {
	path := standardSnapshot(t, []map[string]any{
		standardCard("card-a", "node-a", 0, 10240, 8192, 2048),
		standardCard("card-b", "node-b", 0, 10240, 8192, 2048),
	})
	handler := standardHandler(t, path)
	reader := &staticLiveLeases{err: errors.New("connection refused")}
	if err := handler.ConfigureLease(reader, true); err != nil {
		t.Fatalf("ConfigureLease: %v", err)
	}
	mux := handler.Mux()
	cpu := postPath(t, mux, "/extender/filter", map[string]any{
		"Pod": map[string]any{
			"metadata": map[string]any{"name": "web", "namespace": "default"},
			"spec":     map[string]any{"containers": []map[string]any{{}}},
		},
		"NodeNames": []string{"node-a", "node-b"},
	})
	cpuResult := decodeFilterResult(t, cpu)
	if cpuResult.NodeNames == nil || len(*cpuResult.NodeNames) != 2 || len(cpuResult.FailedNodes) != 0 {
		t.Fatalf("CPU filter = %+v, want both nodes admitted", cpuResult)
	}
	unmanaged := postPath(t, mux, "/extender/filter", map[string]any{
		"Pod": map[string]any{
			"metadata": map[string]any{"name": "dra", "namespace": "default"},
			"spec": map[string]any{
				"resourceClaims": []map[string]any{{"name": "gpu"}},
				"containers":     []map[string]any{{}},
			},
		},
		"NodeNames": []string{"node-a", "node-b"},
	})
	unmanagedResult := decodeFilterResult(t, unmanaged)
	if unmanagedResult.NodeNames == nil || len(*unmanagedResult.NodeNames) != 2 || len(unmanagedResult.FailedNodes) != 0 {
		t.Fatalf("unmanaged filter = %+v, want both nodes passed through", unmanagedResult)
	}
	cpuPrioritize := postPath(t, mux, "/extender/prioritize", map[string]any{
		"Pod": map[string]any{
			"metadata": map[string]any{"name": "web", "namespace": "default"},
			"spec":     map[string]any{"containers": []map[string]any{{}}},
		},
		"NodeNames": []string{"node-a", "node-b"},
	})
	if cpuPrioritize.Code != http.StatusOK {
		t.Fatalf("CPU prioritize status = %d, body = %s", cpuPrioritize.Code, cpuPrioritize.Body.String())
	}
	if reader.callCount() != 0 {
		t.Fatalf("lease feed called %d times for CPU/unmanaged pods, want 0", reader.callCount())
	}
}

func TestStandardFilterLeaseFeedRealClientFailures(t *testing.T) {
	path := standardSnapshot(t, []map[string]any{
		standardCard("card-a", "node-a", 0, 10240, 8192, 2048),
	})
	closed := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	closedURL := closed.URL
	closed.Close()
	invalid := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"leases":null}`))
	}))
	t.Cleanup(invalid.Close)
	cases := []struct {
		name string
		url  string
	}{
		{name: "unreachable", url: closedURL},
		{name: "invalid response", url: invalid.URL},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client, err := admissionclient.New(tc.url, "readonly-token")
			if err != nil {
				t.Fatal(err)
			}
			handler := standardHandler(t, path)
			if err := handler.ConfigureLease(client, true); err != nil {
				t.Fatalf("ConfigureLease: %v", err)
			}
			result := decodeFilterResult(t, postPath(t, handler.Mux(), "/extender/filter", map[string]any{
				"Pod":       gpuPodWithUID("train", "pod-uid-train", 1, 1024),
				"NodeNames": []string{"node-a"},
			}))
			if result.FailedNodes["node-a"] != ReasonLeaseUnavailable {
				t.Fatalf("node-a reason = %q, want %q", result.FailedNodes["node-a"], ReasonLeaseUnavailable)
			}
		})
	}
}

type staticAdmissionCards []model.Card

func (s staticAdmissionCards) Cards(int64) ([]model.Card, error) { return s, nil }

func TestStandardFilterLeaseAwareRealAdmissionClosedLoop(t *testing.T) {
	now := standardStamp
	card := model.Card{
		ID: "card-a", Node: "node-a", Form: model.FormTimeSlice,
		SliceCount: 8, MemoryMiB: 10240,
		DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192, MeasuredUsedMiB: 2048,
		MeasuredAtMillis: standardStamp,
	}
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	admissionHandler, err := admission.NewActiveHandler(admission.Config{
		Store: store,
		Gate:  reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		Cards: staticAdmissionCards{card},
		Callers: []admission.Caller{
			{Name: "owner", Token: "owner-token"},
			{Name: "observer", Token: "observer-token", EvidenceObserver: true},
			{Name: "extender", Token: "readonly-token", ReadOnly: true},
		},
		EvidenceMaxAgeMillis: 1000,
		Now:                  func() int64 { return now },
	})
	if err != nil {
		t.Fatalf("NewActiveHandler: %v", err)
	}
	server := httptest.NewServer(admissionHandler.Mux())
	t.Cleanup(server.Close)

	ctx := context.Background()
	owner, err := admissionclient.New(server.URL, "owner-token")
	if err != nil {
		t.Fatal(err)
	}
	reserved, err := owner.Reserve(ctx, admission.AdmitRequest{
		Pod:       protocol.Pod{ID: "default/train", Slices: 2, MemoryMiB: 5120},
		CardID:    "card-a",
		Node:      "node-a",
		RequestID: "reserve-train",
	})
	if err != nil {
		t.Fatalf("Reserve: %v", err)
	}
	if _, err := owner.BindWithRequestID(ctx, admission.BindRequest{
		LeaseID: reserved.Lease.ID, PodUID: "pod-uid-train", RequestID: "bind-train",
	}); err != nil {
		t.Fatalf("BindWithRequestID: %v", err)
	}
	if _, err := owner.ActivateWithRequestID(ctx, reserved.Lease.ID, "activate-train"); err != nil {
		t.Fatalf("ActivateWithRequestID: %v", err)
	}
	reader, err := admissionclient.New(server.URL, "readonly-token")
	if err != nil {
		t.Fatal(err)
	}
	live, err := reader.LiveLeases(ctx, "")
	if err != nil || len(live) != 1 || live[0].PodUID != "pod-uid-train" {
		t.Fatalf("read-only LiveLeases = %+v err=%v, want bound pod UID", live, err)
	}

	path := standardSnapshot(t, []map[string]any{
		standardCard("card-a", "node-a", 0, 10240, 8192, 2048),
	})
	strict := standardHandler(t, path)
	if err := strict.ConfigureLease(reader, true); err != nil {
		t.Fatalf("ConfigureLease strict: %v", err)
	}
	admitted := decodeFilterResult(t, postPath(t, strict.Mux(), "/extender/filter", map[string]any{
		"Pod":       gpuPodWithUID("train", "pod-uid-train", 2, 5120),
		"NodeNames": []string{"node-a"},
	}))
	if admitted.NodeNames == nil || len(*admitted.NodeNames) != 1 || (*admitted.NodeNames)[0] != "node-a" {
		t.Fatalf("matching lease filter = %+v, want node-a admitted", admitted)
	}
	missing := decodeFilterResult(t, postPath(t, strict.Mux(), "/extender/filter", map[string]any{
		"Pod":       gpuPodWithUID("other", "pod-uid-other", 1, 1024),
		"NodeNames": []string{"node-a"},
	}))
	if missing.FailedNodes["node-a"] != ReasonLeaseMissing {
		t.Fatalf("unmatched pod reason = %q, want %q", missing.FailedNodes["node-a"], ReasonLeaseMissing)
	}

	overlay := standardHandler(t, path)
	if err := overlay.ConfigureLease(reader, false); err != nil {
		t.Fatalf("ConfigureLease overlay: %v", err)
	}
	reduced := decodeFilterResult(t, postPath(t, overlay.Mux(), "/extender/filter", map[string]any{
		"Pod":       gpuPodWithUID("other", "pod-uid-other", 1, 4096),
		"NodeNames": []string{"node-a"},
	}))
	if reduced.FailedNodes["node-a"] != reconcile.ReasonMeasuredShortfall {
		t.Fatalf("overlay pod reason = %q, want measured shortfall", reduced.FailedNodes["node-a"])
	}
}

func TestStandardFilterLeaseAwareConcurrent(t *testing.T) {
	path := standardSnapshot(t, []map[string]any{
		standardCard("card-a", "node-a", 0, 10240, 8192, 2048),
		standardCard("card-b", "node-b", 0, 10240, 8192, 2048),
	})
	handler := standardHandler(t, path)
	reader := &staticLiveLeases{leases: []model.Lease{
		liveLease("lease-self", "pod-uid-train", "node-a", "card-a", model.LeasePending, 2, 4096),
		liveLease("lease-other", "pod-uid-other", "node-b", "card-b", model.LeasePending, 1, 5120),
	}}
	if err := handler.ConfigureLease(reader, true); err != nil {
		t.Fatalf("ConfigureLease: %v", err)
	}
	mux := handler.Mux()
	body := map[string]any{
		"Pod":       gpuPodWithUID("train", "pod-uid-train", 2, 4096),
		"NodeNames": []string{"node-a", "node-b"},
	}
	var wg sync.WaitGroup
	failures := make(chan string, 64)
	for worker := 0; worker < 8; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for iteration := 0; iteration < 8; iteration++ {
				rec := postPath(t, mux, "/extender/filter", body)
				if rec.Code != http.StatusOK {
					failures <- "non-200 filter status"
					return
				}
				var result ExtenderFilterResult
				if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
					failures <- "decode filter response: " + err.Error()
					return
				}
				if result.NodeNames == nil || len(*result.NodeNames) != 1 || (*result.NodeNames)[0] != "node-a" {
					failures <- "unexpected filter node set"
					return
				}
				if result.FailedNodes["node-b"] != ReasonLeaseMissing && result.FailedNodes["node-b"] != reconcile.ReasonMeasuredShortfall {
					failures <- "unexpected node-b reason: " + result.FailedNodes["node-b"]
					return
				}
			}
		}()
	}
	wg.Wait()
	close(failures)
	for failure := range failures {
		t.Error(failure)
	}
}

func TestConfigureLeaseRequiresReaderForStrictMode(t *testing.T) {
	handler := standardHandler(t, standardSnapshot(t, []map[string]any{
		standardCard("card-a", "node-a", 0, 10240, 8192, 2048),
	}))
	if err := handler.ConfigureLease(nil, true); err == nil {
		t.Fatal("ConfigureLease(nil, true) succeeded, want error")
	}
}
