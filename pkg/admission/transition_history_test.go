package admission

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func TestStatusTransitionHistoryAcrossRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := lease.OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	now := int64(1000)
	newHandler := func(store *lease.Store) *Handler {
		handler, err := NewHandler(Config{
			Store:             store,
			Gate:              reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
			AllowRequestCards: true,
			Now:               func() int64 { return now },
		})
		if err != nil {
			t.Fatal(err)
		}
		return handler
	}
	mux := newHandler(store).Mux()

	rec := doJSON(t, mux, http.MethodPost, "/reserve", AdmitRequest{
		Pod:       protocol.Pod{ID: "pod-history", Slices: 1, MemoryMiB: 1024},
		Card:      testCard(),
		RequestID: "reserve-history",
	}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("reserve code = %d, body = %s", rec.Code, rec.Body.String())
	}
	var reserved LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &reserved); err != nil {
		t.Fatal(err)
	}
	if reserved.Lease.State != string(model.LeasePending) || len(reserved.Lease.TransitionHistory) != 1 {
		t.Fatalf("reserved lease = %+v, want pending with creation history", reserved.Lease)
	}
	leaseID := reserved.Lease.ID

	live := doJSON(t, mux, http.MethodGet, "/live-leases", nil, "")
	if live.Code != http.StatusOK {
		t.Fatalf("live-leases code = %d, body = %s", live.Code, live.Body.String())
	}
	if strings.Contains(live.Body.String(), "transition_history") {
		t.Fatalf("/live-leases leaked transition history: %s", live.Body.String())
	}
	var liveRaw map[string]any
	if err := json.Unmarshal(live.Body.Bytes(), &liveRaw); err != nil {
		t.Fatal(err)
	}
	entries, ok := liveRaw["leases"].([]any)
	if !ok || len(entries) != 1 {
		t.Fatalf("live-leases entries = %#v, want one live lease", liveRaw["leases"])
	}
	entry, ok := entries[0].(map[string]any)
	if !ok {
		t.Fatalf("live lease = %#v, want object", entries[0])
	}
	if _, present := entry["transition_history"]; present {
		t.Fatalf("live lease object contains transition_history: %#v", entry)
	}

	now = 1100
	rec = doJSON(t, mux, http.MethodPost, "/bind", BindRequest{
		LeaseID: leaseID, PodUID: "uid-history", RequestID: "bind-history",
	}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("bind code = %d, body = %s", rec.Code, rec.Body.String())
	}
	var bound LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &bound); err != nil {
		t.Fatal(err)
	}
	if bound.Lease.State != string(model.LeasePending) || len(bound.Lease.TransitionHistory) != 1 {
		t.Fatalf("bound lease = %+v, want pending with unchanged history", bound.Lease)
	}

	now = 1200
	rec = doJSON(t, mux, http.MethodPost, "/activate", LeaseIDRequest{
		LeaseID: leaseID, RequestID: "activate-history",
	}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("activate code = %d, body = %s", rec.Code, rec.Body.String())
	}
	var activated LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &activated); err != nil {
		t.Fatal(err)
	}
	if activated.Lease.State != string(model.LeaseActive) || len(activated.Lease.TransitionHistory) != 2 {
		t.Fatalf("activated lease = %+v, want active with two history records", activated.Lease)
	}

	now = 1300
	rec = doJSON(t, mux, http.MethodPost, "/complete", LeaseIDRequest{
		LeaseID: leaseID, RequestID: "complete-history",
	}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("complete code = %d, body = %s", rec.Code, rec.Body.String())
	}
	var completed LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &completed); err != nil {
		t.Fatal(err)
	}
	expected := []model.LeaseTransition{
		{Sequence: 1, ToState: model.LeasePending, Operation: "reserve", AtMillis: 1000, RequestID: "reserve-history"},
		{Sequence: 2, FromState: model.LeasePending, ToState: model.LeaseActive, Operation: "activate", AtMillis: 1200, RequestID: "activate-history"},
		{Sequence: 3, FromState: model.LeaseActive, ToState: model.LeaseReleased, Operation: "complete", AtMillis: 1300, RequestID: "complete-history"},
	}
	if completed.Lease.State != string(model.LeaseReleased) || !reflect.DeepEqual(completed.Lease.TransitionHistory, expected) {
		t.Fatalf("completed lease = %+v, want history %+v", completed.Lease, expected)
	}

	now = 1400
	rec = doJSON(t, mux, http.MethodPost, "/reserve", AdmitRequest{
		Pod:       protocol.Pod{ID: "pod-history-live", Slices: 1, MemoryMiB: 1024},
		Card:      testCard(),
		RequestID: "reserve-live-history",
	}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("second reserve code = %d, body = %s", rec.Code, rec.Body.String())
	}
	var liveReserved LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &liveReserved); err != nil {
		t.Fatal(err)
	}

	rec = doJSON(t, mux, http.MethodGet, "/status", nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status code = %d, body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"transition_history"`) {
		t.Fatalf("/status response omitted transition_history: %s", rec.Body.String())
	}
	var status StatusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, view := range status.Leases {
		if view.ID == leaseID {
			found = true
			if !reflect.DeepEqual(view.TransitionHistory, expected) {
				t.Fatalf("status history = %+v, want %+v", view.TransitionHistory, expected)
			}
		}
	}
	if !found {
		t.Fatalf("terminal lease %s missing from /status", leaseID)
	}

	reopenedStore, err := lease.OpenStore(path)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	reopenedMux := newHandler(reopenedStore).Mux()
	rec = doJSON(t, reopenedMux, http.MethodGet, "/status", nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("reopened status code = %d, body = %s", rec.Code, rec.Body.String())
	}
	var reopenedStatus StatusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &reopenedStatus); err != nil {
		t.Fatal(err)
	}
	byID := make(map[string]LeaseView, len(reopenedStatus.Leases))
	for _, view := range reopenedStatus.Leases {
		byID[view.ID] = view
	}
	if !reflect.DeepEqual(byID[leaseID].TransitionHistory, expected) {
		t.Fatalf("reopened history = %+v, want %+v", byID[leaseID].TransitionHistory, expected)
	}
	liveView, ok := byID[liveReserved.Lease.ID]
	if !ok || len(liveView.TransitionHistory) != 1 || liveView.TransitionHistory[0].Operation != "reserve" {
		t.Fatalf("reopened live lease = %+v ok=%v, want creation history", liveView, ok)
	}

	rec = doJSON(t, reopenedMux, http.MethodGet, "/live-leases", nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("reopened live-leases code = %d, body = %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "transition_history") {
		t.Fatalf("reopened /live-leases leaked transition history: %s", rec.Body.String())
	}
	var reopenedLive LiveLeasesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &reopenedLive); err != nil {
		t.Fatal(err)
	}
	if len(reopenedLive.Leases) != 1 || reopenedLive.Leases[0].ID != liveReserved.Lease.ID {
		t.Fatalf("reopened live leases = %+v, want only %s", reopenedLive.Leases, liveReserved.Lease.ID)
	}
}
