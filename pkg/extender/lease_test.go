package extender

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	admissionclient "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission/client"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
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

func legacyTestCard(id, node string, free int64) protocol.Card {
	return protocol.Card{
		ID: id, Node: node, SliceCount: 4, UsedSlices: 0,
		MemoryMiB: 10240, DeclaredFreeMiB: free, MeasuredFreeMiB: free,
		MeasuredUsedMiB: 10240 - free, MeasuredAtMillis: standardStamp,
		DeclaredSource: model.DeclaredSourceStaticCapacity,
	}
}

func TestLegacyFilterRequireLeaseUsesOverlayAndPresence(t *testing.T) {
	handler := NewHandler(reconcile.Gate{MarginMiB: 0}, metrics.New())
	reader := &staticLiveLeases{leases: []model.Lease{
		liveLease("lease-own-a", "pod-uid-train", "node-a", "card-a", model.LeasePending, 1, 1024),
		liveLease("lease-other-a", "pod-uid-other-a", "node-a", "card-a", model.LeasePending, 1, 4096),
		liveLease("lease-own-b", "pod-uid-train", "node-b", "card-b", model.LeasePending, 1, 1024),
	}}
	if err := handler.ConfigureLease(reader, true); err != nil {
		t.Fatalf("ConfigureLease: %v", err)
	}
	response := post(t, handler.filter, protocol.FilterRequest{
		Pod: protocol.Pod{ID: "default/train", PodUID: "pod-uid-train", Slices: 1, MemoryMiB: 4096},
		Cards: []protocol.Card{
			legacyTestCard("card-a", "node-a", 4096),
			legacyTestCard("card-b", "node-b", 8192),
			legacyTestCard("card-c", "node-c", 8192),
		},
	})
	if response.Code != http.StatusOK {
		t.Fatalf("legacy filter status = %d, body = %s", response.Code, response.Body.String())
	}
	var result protocol.FilterResponse
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Cards) != 1 || result.Cards[0] != "card-b" || result.Reason != "" {
		t.Fatalf("legacy strict filter = %+v, want only card-b", result)
	}

	missing := post(t, handler.filter, protocol.FilterRequest{
		Pod: protocol.Pod{ID: "default/other", PodUID: "pod-uid-missing", Slices: 1, MemoryMiB: 1024},
		Cards: []protocol.Card{
			legacyTestCard("card-b", "node-b", 8192),
		},
	})
	var missingResult protocol.FilterResponse
	if err := json.Unmarshal(missing.Body.Bytes(), &missingResult); err != nil {
		t.Fatal(err)
	}
	if len(missingResult.Cards) != 0 || missingResult.Reason != ReasonLeaseMissing {
		t.Fatalf("legacy filter missing lease = %+v, want %q", missingResult, ReasonLeaseMissing)
	}
}

func TestLegacyPrioritizeRequireLeaseUsesOverlayAndPresence(t *testing.T) {
	handler := NewHandler(reconcile.Gate{MarginMiB: 0}, metrics.New())
	reader := &staticLiveLeases{leases: []model.Lease{
		liveLease("lease-own-a", "pod-uid-train", "node-a", "card-a", model.LeasePending, 1, 1024),
		liveLease("lease-other-a", "pod-uid-other-a", "node-a", "card-a", model.LeasePending, 1, 4096),
		liveLease("lease-own-b", "pod-uid-train", "node-b", "card-b", model.LeasePending, 1, 1024),
	}}
	if err := handler.ConfigureLease(reader, true); err != nil {
		t.Fatalf("ConfigureLease: %v", err)
	}
	response := post(t, handler.prioritize, protocol.PrioritizeRequest{
		Pod: protocol.Pod{ID: "default/train", PodUID: "pod-uid-train", Slices: 1, MemoryMiB: 4096},
		Cards: []protocol.Card{
			legacyTestCard("card-a", "node-a", 4096),
			legacyTestCard("card-b", "node-b", 8192),
			legacyTestCard("card-c", "node-c", 8192),
		},
	})
	if response.Code != http.StatusOK {
		t.Fatalf("legacy prioritize status = %d, body = %s", response.Code, response.Body.String())
	}
	var result protocol.PrioritizeResponse
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Scores) != 1 || result.Scores[0].CardID != "card-b" {
		t.Fatalf("legacy strict prioritize = %+v, want only card-b", result)
	}
}

func TestLegacyLeaseFeedFailureFailsClosed(t *testing.T) {
	handler := NewHandler(reconcile.Gate{MarginMiB: 0}, metrics.New())
	if err := handler.ConfigureLease(&staticLiveLeases{err: errors.New("connection refused")}, true); err != nil {
		t.Fatalf("ConfigureLease: %v", err)
	}
	request := protocol.FilterRequest{
		Pod:   protocol.Pod{ID: "default/train", PodUID: "pod-uid-train", Slices: 1, MemoryMiB: 1024},
		Cards: []protocol.Card{legacyTestCard("card-a", "node-a", 8192)},
	}
	filterResponse := post(t, handler.filter, request)
	if filterResponse.Code != http.StatusOK {
		t.Fatalf("legacy filter feed failure status = %d, body = %s", filterResponse.Code, filterResponse.Body.String())
	}
	var result protocol.FilterResponse
	if err := json.Unmarshal(filterResponse.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Cards) != 0 || result.Reason != ReasonLeaseUnavailable {
		t.Fatalf("legacy filter feed failure = %+v, want %q", result, ReasonLeaseUnavailable)
	}
	prioritizeResponse := post(t, handler.prioritize, protocol.PrioritizeRequest(request))
	if prioritizeResponse.Code != http.StatusServiceUnavailable {
		t.Fatalf("legacy prioritize feed failure status = %d, want 503", prioritizeResponse.Code)
	}
}

func TestLegacyFilterRejectsMissingDeclaredProvenanceInStrictMode(t *testing.T) {
	handler := NewHandler(reconcile.Gate{MarginMiB: 0}, metrics.New())
	reader := &staticLiveLeases{leases: []model.Lease{
		liveLease("lease-a", "pod-uid-train", "node-a", "card-a", model.LeasePending, 1, 1024),
	}}
	if err := handler.ConfigureLease(reader, true); err != nil {
		t.Fatalf("ConfigureLease: %v", err)
	}
	card := legacyTestCard("card-a", "node-a", 8192)
	card.DeclaredSource = ""
	response := post(t, handler.filter, protocol.FilterRequest{
		Pod:   protocol.Pod{ID: "default/train", PodUID: "pod-uid-train", Slices: 1, MemoryMiB: 1024},
		Cards: []protocol.Card{card},
	})
	var result protocol.FilterResponse
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Cards) != 0 || result.Reason != ReasonDeclaredUnavailable {
		t.Fatalf("legacy strict missing declared timestamp = %+v, want %q", result, ReasonDeclaredUnavailable)
	}
}

func TestLegacyPreemptFailsClosedForStrictGPUPods(t *testing.T) {
	registry := metrics.New()
	handler := NewHandler(reconcile.Gate{MarginMiB: 0}, registry)
	if err := handler.ConfigureLease(&staticLiveLeases{}, true); err != nil {
		t.Fatalf("ConfigureLease: %v", err)
	}
	request := protocol.PreemptRequest{
		Pod:  protocol.Pod{ID: "default/train", PodUID: "pod-uid-train", Slices: 1, MemoryMiB: 1024},
		Card: legacyTestCard("card-a", "node-a", 4096),
		Victims: []protocol.Victim{
			{LeaseID: "lease-victim", PodID: "victim", CardID: "card-a", Priority: 1, MemoryMiB: 1024, Slices: 1},
		},
	}
	response := post(t, handler.preempt, request)
	if response.Code != http.StatusOK {
		t.Fatalf("legacy preempt status = %d, body = %s", response.Code, response.Body.String())
	}
	var result protocol.PreemptResponse
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Feasible || result.Reason != ReasonLeasePreemptUnsupported || len(result.Order) != 0 {
		t.Fatalf("legacy strict preempt = %+v, want fail closed with %q", result, ReasonLeasePreemptUnsupported)
	}
	var metricOut strings.Builder
	if err := registry.WritePrometheus(&metricOut); err != nil {
		t.Fatal(err)
	}
	wantMetric := `extender_preemption_rejections_total{method="preempt",reason="lease_preempt_unsupported"} 1`
	if !strings.Contains(metricOut.String(), wantMetric) {
		t.Fatalf("metrics missing %q:\n%s", wantMetric, metricOut.String())
	}

	// A CPU-only request keeps the existing planning path.
	cpuRequest := request
	cpuRequest.Pod = protocol.Pod{ID: "default/web", PodUID: "pod-uid-web"}
	cpuResponse := post(t, handler.preempt, cpuRequest)
	if cpuResponse.Code != http.StatusOK {
		t.Fatalf("legacy CPU preempt status = %d, body = %s", cpuResponse.Code, cpuResponse.Body.String())
	}
	var cpuResult protocol.PreemptResponse
	if err := json.Unmarshal(cpuResponse.Body.Bytes(), &cpuResult); err != nil {
		t.Fatal(err)
	}
	if !cpuResult.Feasible || cpuResult.Reason == ReasonLeasePreemptUnsupported {
		t.Fatalf("legacy CPU preempt = %+v, want existing feasible plan", cpuResult)
	}
}

func TestStandardPreemptFailsClosedForStrictGPUPods(t *testing.T) {
	path := standardSnapshot(t, []map[string]any{
		standardCard("card-a", "node-a", 2, 10240, 8192, 2048),
	})
	registry := metrics.New()
	handler := NewHandler(reconcile.Gate{MarginMiB: 0}, registry)
	handler.snapshotPath = path
	if err := handler.ConfigureLease(&staticLiveLeases{}, true); err != nil {
		t.Fatalf("ConfigureLease: %v", err)
	}
	gpuResponse := postPath(t, handler.Mux(), "/extender/preempt", map[string]any{
		"Pod": gpuPodWithUID("train", "pod-uid-train", 1, 1024),
		"NodeNameToMetaVictims": map[string]any{
			"node-a": map[string]any{"Pods": []map[string]any{{"UID": "victim-1"}}},
		},
	})
	if gpuResponse.Code != http.StatusOK {
		t.Fatalf("standard strict preempt status = %d, body = %s", gpuResponse.Code, gpuResponse.Body.String())
	}
	var result ExtenderPreemptionResult
	if err := json.Unmarshal(gpuResponse.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.NodeNameToMetaVictims) != 0 || result.Reason != ReasonLeasePreemptUnsupported {
		t.Fatalf("standard strict preempt = %+v, want fail closed with %q", result, ReasonLeasePreemptUnsupported)
	}
	var metricOut strings.Builder
	if err := registry.WritePrometheus(&metricOut); err != nil {
		t.Fatal(err)
	}
	wantMetric := `extender_preemption_rejections_total{method="standard_preempt",reason="lease_preempt_unsupported"} 1`
	if !strings.Contains(metricOut.String(), wantMetric) {
		t.Fatalf("metrics missing %q:\n%s", wantMetric, metricOut.String())
	}

	cpuResponse := postPath(t, handler.Mux(), "/extender/preempt", map[string]any{
		"Pod": map[string]any{
			"metadata": map[string]any{"name": "web", "namespace": "default", "uid": "pod-uid-web"},
			"spec":     map[string]any{"containers": []map[string]any{{}}},
		},
		"NodeNameToMetaVictims": map[string]any{
			"node-a": map[string]any{"Pods": []map[string]any{{"UID": "victim-1"}}},
		},
	})
	var cpuResult ExtenderPreemptionResult
	if err := json.Unmarshal(cpuResponse.Body.Bytes(), &cpuResult); err != nil {
		t.Fatal(err)
	}
	if _, ok := cpuResult.NodeNameToMetaVictims["node-a"]; !ok {
		t.Fatalf("standard CPU preempt = %+v, want existing pass-through", cpuResult)
	}
	draResponse := postPath(t, handler.Mux(), "/extender/preempt", map[string]any{
		"Pod": map[string]any{
			"metadata": map[string]any{"name": "dra", "namespace": "default", "uid": "pod-uid-dra"},
			"spec": map[string]any{
				"resourceClaims": []map[string]any{{"name": "gpu"}},
				"containers":     []map[string]any{{}},
			},
		},
		"NodeNameToMetaVictims": map[string]any{
			"node-a": map[string]any{"Pods": []map[string]any{{"UID": "victim-1"}}},
		},
	})
	var draResult ExtenderPreemptionResult
	if err := json.Unmarshal(draResponse.Body.Bytes(), &draResult); err != nil {
		t.Fatal(err)
	}
	if _, ok := draResult.NodeNameToMetaVictims["node-a"]; !ok {
		t.Fatalf("standard DRA preempt = %+v, want existing pass-through", draResult)
	}
}

func TestStandardStrictDeclaredProvenanceAndFreshness(t *testing.T) {
	path := standardSnapshot(t, []map[string]any{
		{
			"id": "legacy-card", "node": "node-a", "slice_count": 8, "used_slices": 0,
			"memory_mib": 10240, "free_mib": 8192, "used_mib": 2048,
			"sampled_at_millis": standardStamp,
		},
		{
			"id": "missing-source", "node": "node-b", "slice_count": 8, "used_slices": 0,
			"memory_mib": 10240, "free_mib": 8192, "used_mib": 2048,
			"declared_free_mib": 8192, "declared_sampled_at_millis": standardStamp,
			"sampled_at_millis": standardStamp,
		},
		{
			"id": "stale-declared", "node": "node-c", "slice_count": 8, "used_slices": 0,
			"memory_mib": 10240, "free_mib": 8192, "used_mib": 2048,
			"declared_free_mib": 8192, "declared_source": "allocator",
			"allocator_id": "allocator-a", "allocator_epoch": 1, "allocator_sequence": 2,
			"declared_sampled_at_millis": standardStamp - 5000,
			"sampled_at_millis":          standardStamp,
		},
	})
	handler := NewHandler(reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000, DeclaredMaxAgeMillis: 1000}, metrics.New())
	handler.now = func() int64 { return standardStamp }
	handler.snapshotPath = path
	reader := &staticLiveLeases{leases: []model.Lease{
		liveLease("lease-a", "pod-uid-train", "node-a", "legacy-card", model.LeasePending, 1, 1024),
		liveLease("lease-b", "pod-uid-train", "node-b", "missing-timestamp", model.LeasePending, 1, 1024),
		liveLease("lease-c", "pod-uid-train", "node-c", "stale-declared", model.LeasePending, 1, 1024),
	}}
	if err := handler.ConfigureLease(reader, true); err != nil {
		t.Fatalf("ConfigureLease: %v", err)
	}
	response := postPath(t, handler.Mux(), "/extender/filter", map[string]any{
		"Pod":       gpuPodWithUID("train", "pod-uid-train", 1, 1024),
		"NodeNames": []string{"node-a", "node-b", "node-c"},
	})
	var result ExtenderFilterResult
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.FailedNodes["node-a"] != ReasonDeclaredUnavailable ||
		result.FailedNodes["node-b"] != ReasonDeclaredUnavailable ||
		result.FailedNodes["node-c"] != reconcile.ReasonDeclaredStale {
		t.Fatalf("strict declared failures = %+v", result.FailedNodes)
	}
	prioritize := postPath(t, handler.Mux(), "/extender/prioritize", map[string]any{
		"Pod":       gpuPodWithUID("train", "pod-uid-train", 1, 1024),
		"NodeNames": []string{"node-a", "node-b", "node-c"},
	})
	var scores HostPriorityList
	if err := json.Unmarshal(prioritize.Body.Bytes(), &scores); err != nil {
		t.Fatal(err)
	}
	if len(scores) != 0 {
		t.Fatalf("strict declared prioritize = %+v, want no nodes", scores)
	}
}

func TestStrictLeaseDeclaredSourceContract(t *testing.T) {
	handler := NewHandler(reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000, DeclaredMaxAgeMillis: 1000}, metrics.New())
	handler.now = func() int64 { return standardStamp }
	reader := &staticLiveLeases{leases: []model.Lease{
		liveLease("lease-a", "pod-uid-train", "node-a", "card-a", model.LeasePending, 1, 1024),
	}}
	if err := handler.ConfigureLease(reader, true); err != nil {
		t.Fatalf("ConfigureLease: %v", err)
	}
	base := protocol.Card{
		ID: "card-a", Node: "node-a", SliceCount: 4, UsedSlices: 0,
		MemoryMiB: 10240, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192,
		MeasuredUsedMiB: 2048, MeasuredAtMillis: standardStamp,
	}
	filter := func(card protocol.Card) (*httptest.ResponseRecorder, protocol.FilterResponse) {
		rec := post(t, handler.filter, protocol.FilterRequest{
			Pod:   protocol.Pod{ID: "default/train", PodUID: "pod-uid-train", Slices: 1, MemoryMiB: 1024},
			Cards: []protocol.Card{card},
		})
		var response protocol.FilterResponse
		if rec.Code == http.StatusOK {
			if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
				t.Fatal(err)
			}
		}
		return rec, response
	}

	static := base
	static.DeclaredSource = model.DeclaredSourceStaticCapacity
	if rec, response := filter(static); rec.Code != http.StatusOK || len(response.Cards) != 1 || response.Reason != "" {
		t.Fatalf("strict static filter = %d %+v, want card-a admitted", rec.Code, response)
	}

	allocator := base
	allocator.DeclaredSource = model.DeclaredSourceAllocator
	allocator.AllocatorID = "alloc-a"
	allocator.AllocatorEpoch = 2
	allocator.AllocatorSequence = 7
	allocator.DeclaredSampledAtMillis = standardStamp
	if rec, response := filter(allocator); rec.Code != http.StatusOK || len(response.Cards) != 1 || response.Reason != "" {
		t.Fatalf("strict fresh allocator filter = %d %+v, want card-a admitted", rec.Code, response)
	}

	stale := allocator
	stale.DeclaredSampledAtMillis = standardStamp - 5000
	if rec, response := filter(stale); rec.Code != http.StatusOK || len(response.Cards) != 0 || response.Reason != reconcile.ReasonDeclaredStale {
		t.Fatalf("strict stale allocator filter = %d %+v, want declared_stale", rec.Code, response)
	}

	legacy := base
	legacy.DeclaredSampledAtMillis = standardStamp
	if rec, response := filter(legacy); rec.Code != http.StatusOK || len(response.Cards) != 0 || response.Reason != ReasonDeclaredUnavailable {
		t.Fatalf("strict legacy fallback filter = %d %+v, want declared_unavailable", rec.Code, response)
	}

	malformed := []struct {
		name string
		card protocol.Card
	}{
		{name: "static timestamp", card: func() protocol.Card {
			card := static
			card.DeclaredSampledAtMillis = standardStamp
			return card
		}()},
		{name: "static allocator metadata", card: func() protocol.Card {
			card := static
			card.AllocatorID = "alloc-a"
			return card
		}()},
		{name: "allocator missing id", card: func() protocol.Card {
			card := allocator
			card.AllocatorID = ""
			return card
		}()},
		{name: "allocator missing epoch", card: func() protocol.Card {
			card := allocator
			card.AllocatorEpoch = 0
			return card
		}()},
		{name: "allocator missing sequence", card: func() protocol.Card {
			card := allocator
			card.AllocatorSequence = 0
			return card
		}()},
		{name: "unknown source", card: func() protocol.Card {
			card := base
			card.DeclaredSource = "bogus"
			return card
		}()},
	}
	for _, tc := range malformed {
		t.Run(tc.name, func(t *testing.T) {
			if rec, _ := filter(tc.card); rec.Code != http.StatusBadRequest {
				t.Fatalf("malformed declared card status = %d body = %s, want 400", rec.Code, rec.Body.String())
			}
		})
	}
}
