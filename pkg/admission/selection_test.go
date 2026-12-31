package admission

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/cardownership"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func selectionCard(id string, freeMiB int64) model.Card {
	return model.Card{
		ID: id, Node: "node-a", Form: model.FormTimeSlice,
		SliceCount: 4, MemoryMiB: 8192,
		DeclaredFreeMiB: 8192, MeasuredFreeMiB: freeMiB, MeasuredUsedMiB: 8192 - freeMiB,
		MeasuredAtMillis: 1000,
	}
}

func selectionDevice(pool, device, card string) DeviceBinding {
	return DeviceBinding{PoolID: pool, DeviceID: device, CardID: card}
}

func selectionRequest(podID, claimID, allocationID, requestID string) SelectionRequest {
	return SelectionRequest{
		Pod:          protocolPod(podID),
		ClaimID:      claimID,
		AllocationID: allocationID,
		RequestID:    requestID,
		Source:       "multicard-dra",
	}
}

func protocolPod(id string) protocol.Pod {
	return protocol.Pod{ID: id, Slices: 1, MemoryMiB: 1024}
}

type failingDeviceSource struct {
	err error
}

func (s failingDeviceSource) Devices(int64) ([]DeviceBinding, error) {
	return nil, s.err
}

func newSelectionHandler(t *testing.T, cards []model.Card, devices DeviceSource, mutate func(*Config)) (*Handler, *lease.Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := lease.OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{
		Store:                store,
		Gate:                 reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		Cards:                &mutableCardSource{cards: cards},
		Devices:              devices,
		MaxLiveLeasesPerCard: 1,
		Now:                  func() int64 { return 1500 },
	}
	if mutate != nil {
		mutate(&cfg)
	}
	handler, err := NewHandler(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return handler, store, path
}

func decodeLeaseResponse(t *testing.T, rec *httptest.ResponseRecorder) LeaseResponse {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s, want 200", rec.Code, rec.Body.String())
	}
	var response LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	return response
}

func TestReserveSelectionPicksCardAndExactDeviceAndRejectsThird(t *testing.T) {
	devices := StaticDeviceSource{
		selectionDevice("node-a", "gpu-0", "card-a"),
		selectionDevice("node-a", "gpu-1", "card-b"),
	}
	handler, store, _ := newSelectionHandler(t, []model.Card{
		selectionCard("card-a", 8192),
		selectionCard("card-b", 8192),
	}, devices, nil)
	mux := handler.Mux()

	first := decodeLeaseResponse(t, doJSON(t, mux, http.MethodPost, "/reserve-selection",
		selectionRequest("ns/pod-a", "ns/claim-a", "allocation-a", "request-a"), ""))
	if first.Replayed || first.Lease.State != string(model.LeasePending) ||
		first.Lease.Node != "node-a" || first.Lease.CardID != "card-a" ||
		first.Lease.DeviceID != "node-a/gpu-0" || first.Lease.ClaimID != "ns/claim-a" ||
		first.Lease.AllocationID != "allocation-a" || first.Lease.Source != "multicard-dra" ||
		len(first.Lease.TransitionHistory) != 1 ||
		first.Lease.TransitionHistory[0].Operation != "reserve" {
		t.Fatalf("first selection = %+v", first)
	}
	revision := store.Revision()

	replayRequest := selectionRequest("ns/pod-a", "ns/claim-a", "allocation-a", "request-a")
	replay := decodeLeaseResponse(t, doJSON(t, mux, http.MethodPost, "/reserve-selection", replayRequest, ""))
	if !replay.Replayed || replay.Lease.ID != first.Lease.ID || store.Revision() != revision {
		t.Fatalf("replay = %+v revision=%d want id=%q revision=%d", replay, store.Revision(), first.Lease.ID, revision)
	}

	second := decodeLeaseResponse(t, doJSON(t, mux, http.MethodPost, "/reserve-selection",
		selectionRequest("ns/pod-b", "ns/claim-b", "allocation-b", "request-b"), ""))
	if second.Lease.CardID != "card-b" || second.Lease.DeviceID != "node-a/gpu-1" {
		t.Fatalf("second selection = %+v, want card-b and node-a/gpu-1", second.Lease)
	}
	revision = store.Revision()

	third := doJSON(t, mux, http.MethodPost, "/reserve-selection",
		selectionRequest("ns/pod-c", "ns/claim-c", "allocation-c", "request-c"), "")
	if third.Code != http.StatusConflict {
		t.Fatalf("third selection = %d %s, want 409", third.Code, third.Body.String())
	}
	errorBody := decodeErrorResponse(t, third.Body.Bytes())
	if errorBody.Code != ErrorCodeCardOccupied || !strings.Contains(errorBody.Error, ErrorCodeCardOccupied) {
		t.Fatalf("third selection error = %+v, want card_occupied", errorBody)
	}
	snapshot, err := store.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Leases) != 2 || store.Revision() != revision {
		t.Fatalf("after third selection leases=%d revision=%d want 2/%d", len(snapshot.Leases), store.Revision(), revision)
	}
}

func TestReserveSelectionSkipsStaleAndInfeasibleCards(t *testing.T) {
	stale := selectionCard("card-a", 8192)
	stale.Stale = true
	devices := StaticDeviceSource{
		selectionDevice("node-a", "gpu-0", "card-a"),
		selectionDevice("node-a", "gpu-1", "card-b"),
	}
	handler, _, _ := newSelectionHandler(t, []model.Card{stale, selectionCard("card-b", 4096)}, devices, nil)
	selected := decodeLeaseResponse(t, doJSON(t, handler.Mux(), http.MethodPost, "/reserve-selection",
		selectionRequest("ns/pod-stale", "ns/claim-stale", "allocation-stale", "request-stale"), ""))
	if selected.Lease.CardID != "card-b" || selected.Lease.DeviceID != "node-a/gpu-1" {
		t.Fatalf("selection with stale card-a = %+v, want card-b", selected.Lease)
	}

	blocked := []model.Card{stale, selectionCard("card-b", 512)}
	handler, store, _ := newSelectionHandler(t, blocked, devices, nil)
	rec := doJSON(t, handler.Mux(), http.MethodPost, "/reserve-selection",
		selectionRequest("ns/pod-blocked", "ns/claim-blocked", "allocation-blocked", "request-blocked"), "")
	if rec.Code != http.StatusConflict {
		t.Fatalf("no feasible card selection = %d %s, want 409", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "no feasible card") || !strings.Contains(rec.Body.String(), "stale_telemetry") {
		t.Fatalf("no feasible card body = %s, want gate rejection detail", rec.Body.String())
	}
	if snapshot, err := store.Snapshot(); err != nil || len(snapshot.Leases) != 0 || store.Revision() != 0 {
		t.Fatalf("rejected selection leases=%+v err=%v revision=%d", snapshot.Leases, err, store.Revision())
	}
}

func TestReserveSelectionConcurrentSingleWinnerAndFreeCardSelectable(t *testing.T) {
	devices := StaticDeviceSource{
		selectionDevice("node-a", "gpu-0", "card-a"),
		selectionDevice("node-a", "gpu-1", "card-b"),
	}
	handler, store, _ := newSelectionHandler(t, []model.Card{
		selectionCard("card-a", 8192),
		selectionCard("card-b", 8192),
	}, devices, nil)
	mux := handler.Mux()

	requests := make([]barrierRequest, 0, 8)
	for index := 0; index < 8; index++ {
		suffix := string(rune('a' + index))
		requests = append(requests, barrierRequest{
			method: http.MethodPost,
			path:   "/reserve-selection",
			body:   selectionRequest("ns/pod-"+suffix, "ns/claim-"+suffix, "allocation-"+suffix, "request-"+suffix),
		})
	}
	results := runBarrierRequests(t, mux, requests)
	winners := make(map[string]struct{})
	occupied := 0
	for index, result := range results {
		if result.err != nil {
			t.Fatalf("request %d error = %v", index, result.err)
		}
		switch result.status {
		case http.StatusOK:
			var response LeaseResponse
			if err := json.Unmarshal(result.body, &response); err != nil {
				t.Fatalf("decode winner %d: %v", index, err)
			}
			winners[response.Lease.CardID] = struct{}{}
		case http.StatusConflict:
			var response ErrorResponse
			if err := json.Unmarshal(result.body, &response); err != nil {
				t.Fatalf("decode conflict %d: %v", index, err)
			}
			if response.Code != ErrorCodeCardOccupied {
				t.Fatalf("conflict %d code = %q, want %q", index, response.Code, ErrorCodeCardOccupied)
			}
			occupied++
		default:
			t.Fatalf("request %d status = %d body = %s", index, result.status, result.body)
		}
	}
	if len(winners) != 2 || occupied != 6 {
		t.Fatalf("concurrent winners=%v occupied=%d, want two distinct cards and six rejections", winners, occupied)
	}
	if _, ok := winners["card-a"]; !ok {
		t.Fatalf("winners = %v, want card-a selected", winners)
	}
	if _, ok := winners["card-b"]; !ok {
		t.Fatalf("winners = %v, want card-b selected", winners)
	}
	snapshot, err := store.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Leases) != 2 {
		t.Fatalf("leases after concurrent two-card selection = %+v, want two", snapshot.Leases)
	}

	// Same identity retries concurrently must converge on one lease.
	identical := make([]barrierRequest, 0, 8)
	for index := 0; index < 8; index++ {
		identical = append(identical, barrierRequest{
			method: http.MethodPost,
			path:   "/reserve-selection",
			body:   selectionRequest("ns/pod-retry", "ns/claim-retry", "allocation-retry", "request-retry"),
		})
	}
	handlerRetry, storeRetry, _ := newSelectionHandler(t, []model.Card{selectionCard("card-a", 8192)}, StaticDeviceSource{
		selectionDevice("node-a", "gpu-0", "card-a"),
	}, nil)
	results = runBarrierRequests(t, handlerRetry.Mux(), identical)
	leaseIDs := make(map[string]struct{})
	for index, result := range results {
		if result.err != nil || result.status != http.StatusOK {
			t.Fatalf("identical retry %d status=%d err=%v body=%s", index, result.status, result.err, result.body)
		}
		var response LeaseResponse
		if err := json.Unmarshal(result.body, &response); err != nil {
			t.Fatalf("decode identical retry %d: %v", index, err)
		}
		leaseIDs[response.Lease.ID] = struct{}{}
	}
	if len(leaseIDs) != 1 {
		t.Fatalf("identical concurrent retries returned leases %v, want one", leaseIDs)
	}
	snapshot, err = storeRetry.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Leases) != 1 {
		t.Fatalf("identical concurrent retries leases = %+v, want one", snapshot.Leases)
	}
}

func TestReserveSelectionRejectsSecondOnSingleCard(t *testing.T) {
	handler, store, _ := newSelectionHandler(t, []model.Card{selectionCard("card-a", 8192)},
		StaticDeviceSource{selectionDevice("node-a", "gpu-0", "card-a")}, nil)
	mux := handler.Mux()
	decodeLeaseResponse(t, doJSON(t, mux, http.MethodPost, "/reserve-selection",
		selectionRequest("ns/pod-one", "ns/claim-one", "allocation-one", "request-one"), ""))
	second := doJSON(t, mux, http.MethodPost, "/reserve-selection",
		selectionRequest("ns/pod-two", "ns/claim-two", "allocation-two", "request-two"), "")
	if second.Code != http.StatusConflict {
		t.Fatalf("second selection on single card = %d %s, want 409", second.Code, second.Body.String())
	}
	if body := decodeErrorResponse(t, second.Body.Bytes()); body.Code != ErrorCodeCardOccupied {
		t.Fatalf("second selection error = %+v, want card_occupied", body)
	}
	if snapshot, err := store.Snapshot(); err != nil || len(snapshot.Leases) != 1 {
		t.Fatalf("leases after rejected second selection = %+v err=%v", snapshot.Leases, err)
	}
}

func TestReserveSelectionConcurrentSingleCardSingleWinner(t *testing.T) {
	handler, store, _ := newSelectionHandler(t, []model.Card{selectionCard("card-a", 8192)},
		StaticDeviceSource{selectionDevice("node-a", "gpu-0", "card-a")}, nil)
	requests := make([]barrierRequest, 0, 8)
	for index := 0; index < 8; index++ {
		suffix := string(rune('a' + index))
		requests = append(requests, barrierRequest{
			method: http.MethodPost,
			path:   "/reserve-selection",
			body:   selectionRequest("ns/pod-"+suffix, "ns/claim-"+suffix, "allocation-"+suffix, "request-"+suffix),
		})
	}
	results := runBarrierRequests(t, handler.Mux(), requests)
	winners := 0
	occupied := 0
	for index, result := range results {
		if result.err != nil {
			t.Fatalf("request %d error = %v", index, result.err)
		}
		switch result.status {
		case http.StatusOK:
			winners++
		case http.StatusConflict:
			if body := decodeErrorResponse(t, result.body); body.Code != ErrorCodeCardOccupied {
				t.Fatalf("request %d conflict code = %q, want %q", index, body.Code, ErrorCodeCardOccupied)
			}
			occupied++
		default:
			t.Fatalf("request %d status = %d body = %s", index, result.status, result.body)
		}
	}
	if winners != 1 || occupied != 7 {
		t.Fatalf("single-card concurrency winners=%d occupied=%d, want 1 and 7", winners, occupied)
	}
	if snapshot, err := store.Snapshot(); err != nil || len(snapshot.Leases) != 1 {
		t.Fatalf("leases after single-card concurrency = %+v err=%v", snapshot.Leases, err)
	}
}

func TestExplicitReserveStillWorksWithSelectionPresent(t *testing.T) {
	devices := StaticDeviceSource{
		selectionDevice("node-a", "gpu-0", "card-a"),
		selectionDevice("node-a", "gpu-1", "card-b"),
	}
	handler, _, _ := newSelectionHandler(t, []model.Card{
		selectionCard("card-a", 8192),
		selectionCard("card-b", 8192),
	}, devices, nil)
	mux := handler.Mux()
	explicit := doJSON(t, mux, http.MethodPost, "/reserve", AdmitRequest{
		Pod:       protocolPod("ns/pod-explicit"),
		CardID:    "card-a",
		Node:      "node-a",
		RequestID: "explicit-request",
	}, "")
	explicitLease := decodeLeaseResponse(t, explicit)
	if explicitLease.Lease.CardID != "card-a" || explicitLease.Lease.State != string(model.LeasePending) {
		t.Fatalf("explicit reserve = %+v", explicitLease)
	}
	selected := decodeLeaseResponse(t, doJSON(t, mux, http.MethodPost, "/reserve-selection",
		selectionRequest("ns/pod-select", "ns/claim-select", "allocation-select", "request-select"), ""))
	if selected.Lease.CardID != "card-b" || selected.Lease.DeviceID != "node-a/gpu-1" {
		t.Fatalf("selection after explicit reserve = %+v, want card-b", selected.Lease)
	}
	secondExplicit := doJSON(t, mux, http.MethodPost, "/reserve", AdmitRequest{
		Pod:       protocolPod("ns/pod-explicit-two"),
		CardID:    "card-a",
		Node:      "node-a",
		RequestID: "explicit-request-two",
	}, "")
	if secondExplicit.Code != http.StatusConflict {
		t.Fatalf("explicit reserve on occupied card = %d %s, want 409", secondExplicit.Code, secondExplicit.Body.String())
	}
	if body := decodeErrorResponse(t, secondExplicit.Body.Bytes()); body.Code != ErrorCodeCardOccupied {
		t.Fatalf("explicit occupied error = %+v, want card_occupied", body)
	}
}

func TestReserveSelectionReplayIdentityConflictAndRestart(t *testing.T) {
	handler, store, path := newSelectionHandler(t, []model.Card{selectionCard("card-a", 8192)},
		StaticDeviceSource{selectionDevice("node-a", "gpu-0", "card-a")},
		func(cfg *Config) {
			cfg.Callers = []Caller{
				{Name: "controller", Token: "controller-token"},
				{Name: "other", Token: "other-token"},
			}
			cfg.Now = func() int64 { return 1500 }
		})
	firstRequest := selectionRequest("ns/pod-replay", "ns/claim-replay", "allocation-replay", "request-replay")
	first := decodeLeaseResponse(t, doJSON(t, handler.Mux(), http.MethodPost, "/reserve-selection", firstRequest, "controller-token"))
	revision := store.Revision()

	allocationRetry := firstRequest
	allocationRetry.RequestID = "request-replay-retry"
	replay := decodeLeaseResponse(t, doJSON(t, handler.Mux(), http.MethodPost, "/reserve-selection", allocationRetry, "controller-token"))
	if !replay.Replayed || replay.Lease.ID != first.Lease.ID || replay.Lease.RequestID != "request-replay" {
		t.Fatalf("allocation replay = %+v, want original %q", replay, first.Lease.ID)
	}
	foreign := doJSON(t, handler.Mux(), http.MethodPost, "/reserve-selection", firstRequest, "other-token")
	if foreign.Code != http.StatusForbidden {
		t.Fatalf("foreign caller replay = %d %s, want 403", foreign.Code, foreign.Body.String())
	}
	conflict := firstRequest
	conflict.Pod.Slices = 2
	if rec := doJSON(t, handler.Mux(), http.MethodPost, "/reserve-selection", conflict, "controller-token"); rec.Code != http.StatusConflict {
		t.Fatalf("payload conflict = %d %s, want 409", rec.Code, rec.Body.String())
	}
	conflictClaim := firstRequest
	conflictClaim.ClaimID = "ns/claim-other"
	if rec := doJSON(t, handler.Mux(), http.MethodPost, "/reserve-selection", conflictClaim, "controller-token"); rec.Code != http.StatusConflict {
		t.Fatalf("claim conflict = %d %s, want 409", rec.Code, rec.Body.String())
	}
	conflictSource := firstRequest
	conflictSource.Source = "other-source"
	if rec := doJSON(t, handler.Mux(), http.MethodPost, "/reserve-selection", conflictSource, "controller-token"); rec.Code != http.StatusConflict {
		t.Fatalf("source conflict = %d %s, want 409", rec.Code, rec.Body.String())
	}
	if store.Revision() != revision {
		t.Fatalf("rejected replays changed revision from %d to %d", revision, store.Revision())
	}

	reopened, err := lease.OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	restarted, err := NewHandler(Config{
		Store:             reopened,
		Gate:              reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		AllowRequestCards: true,
		Callers: []Caller{
			{Name: "controller", Token: "controller-token"},
			{Name: "other", Token: "other-token"},
		},
		Now: func() int64 { return 2500 },
	})
	if err != nil {
		t.Fatal(err)
	}
	restartedRevision := reopened.Revision()
	restartedReplay := decodeLeaseResponse(t, doJSON(t, restarted.Mux(), http.MethodPost, "/reserve-selection", firstRequest, "controller-token"))
	if !restartedReplay.Replayed || restartedReplay.Lease.ID != first.Lease.ID {
		t.Fatalf("restarted replay = %+v, want original %q", restartedReplay, first.Lease.ID)
	}
	if reopened.Revision() != restartedRevision {
		t.Fatalf("restarted replay changed revision from %d to %d", restartedRevision, reopened.Revision())
	}
	fresh := doJSON(t, restarted.Mux(), http.MethodPost, "/reserve-selection",
		selectionRequest("ns/pod-new", "ns/claim-new", "allocation-new", "request-new"), "controller-token")
	if fresh.Code != http.StatusServiceUnavailable {
		t.Fatalf("fresh selection without card source = %d %s, want 503", fresh.Code, fresh.Body.String())
	}
}

func TestReserveSelectionRequiresTrustedSourcesAndValidatesRequest(t *testing.T) {
	devices := StaticDeviceSource{selectionDevice("node-a", "gpu-0", "card-a")}
	cards := []model.Card{selectionCard("card-a", 8192)}

	t.Run("missing card source", func(t *testing.T) {
		handler, store, _ := newSelectionHandler(t, cards, devices, func(cfg *Config) {
			cfg.Cards = nil
			cfg.AllowRequestCards = true
		})
		rec := doJSON(t, handler.Mux(), http.MethodPost, "/reserve-selection",
			selectionRequest("ns/pod-no-card-source", "ns/claim-nc", "allocation-nc", "request-nc"), "")
		if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "card source") {
			t.Fatalf("missing card source = %d %s, want 503", rec.Code, rec.Body.String())
		}
		if snapshot, err := store.Snapshot(); err != nil || len(snapshot.Leases) != 0 {
			t.Fatalf("missing source created leases = %+v err=%v", snapshot.Leases, err)
		}
	})
	t.Run("missing device source", func(t *testing.T) {
		handler, _, _ := newSelectionHandler(t, cards, nil, nil)
		rec := doJSON(t, handler.Mux(), http.MethodPost, "/reserve-selection",
			selectionRequest("ns/pod-no-device-source", "ns/claim-nd", "allocation-nd", "request-nd"), "")
		if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "device") {
			t.Fatalf("missing device source = %d %s, want 503", rec.Code, rec.Body.String())
		}
	})
	t.Run("card source error", func(t *testing.T) {
		handler, _, _ := newSelectionHandler(t, cards, devices, func(cfg *Config) {
			cfg.Cards = &mutableCardSource{err: errors.New("card feed down")}
		})
		rec := doJSON(t, handler.Mux(), http.MethodPost, "/reserve-selection",
			selectionRequest("ns/pod-card-err", "ns/claim-ce", "allocation-ce", "request-ce"), "")
		if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "card feed down") {
			t.Fatalf("card source error = %d %s, want 503", rec.Code, rec.Body.String())
		}
	})
	t.Run("device source error", func(t *testing.T) {
		handler, _, _ := newSelectionHandler(t, cards, failingDeviceSource{err: errors.New("device feed down")}, nil)
		rec := doJSON(t, handler.Mux(), http.MethodPost, "/reserve-selection",
			selectionRequest("ns/pod-device-err", "ns/claim-de", "allocation-de", "request-de"), "")
		if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "device feed down") {
			t.Fatalf("device source error = %d %s, want 503", rec.Code, rec.Body.String())
		}
	})
	t.Run("empty card source", func(t *testing.T) {
		handler, _, _ := newSelectionHandler(t, nil, devices, nil)
		rec := doJSON(t, handler.Mux(), http.MethodPost, "/reserve-selection",
			selectionRequest("ns/pod-empty-cards", "ns/claim-ec", "allocation-ec", "request-ec"), "")
		if rec.Code != http.StatusNotFound {
			t.Fatalf("empty card source = %d %s, want 404", rec.Code, rec.Body.String())
		}
	})
	t.Run("empty device source", func(t *testing.T) {
		handler, _, _ := newSelectionHandler(t, cards, StaticDeviceSource{}, nil)
		rec := doJSON(t, handler.Mux(), http.MethodPost, "/reserve-selection",
			selectionRequest("ns/pod-empty-devices", "ns/claim-ed", "allocation-ed", "request-ed"), "")
		if rec.Code != http.StatusConflict {
			t.Fatalf("empty device source = %d %s, want 409", rec.Code, rec.Body.String())
		}
	})
	t.Run("caller-supplied placement rejected", func(t *testing.T) {
		handler, store, _ := newSelectionHandler(t, cards, devices, nil)
		for name, body := range map[string]string{
			"card_id":     `{"pod":{"id":"ns/pod-forged","slices":1,"memory_mib":1024},"claim_id":"ns/claim-f","allocation_id":"allocation-f","request_id":"request-f","source":"multicard-dra","card_id":"card-a"}`,
			"node":        `{"pod":{"id":"ns/pod-forged","slices":1,"memory_mib":1024},"claim_id":"ns/claim-f","allocation_id":"allocation-f","request_id":"request-f","source":"multicard-dra","node":"node-a"}`,
			"device_id":   `{"pod":{"id":"ns/pod-forged","slices":1,"memory_mib":1024},"claim_id":"ns/claim-f","allocation_id":"allocation-f","request_id":"request-f","source":"multicard-dra","device_id":"node-a/gpu-0"}`,
			"card object": `{"pod":{"id":"ns/pod-forged","slices":1,"memory_mib":1024},"claim_id":"ns/claim-f","allocation_id":"allocation-f","request_id":"request-f","source":"multicard-dra","card":{"id":"card-a"}}`,
		} {
			req := httptest.NewRequest(http.MethodPost, "/reserve-selection", strings.NewReader(body))
			rec := httptest.NewRecorder()
			handler.Mux().ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("forged %s request = %d %s, want 400", name, rec.Code, rec.Body.String())
			}
		}
		if snapshot, err := store.Snapshot(); err != nil || len(snapshot.Leases) != 0 {
			t.Fatalf("forged requests created leases = %+v err=%v", snapshot.Leases, err)
		}
	})
	t.Run("invalid request fields", func(t *testing.T) {
		handler, store, _ := newSelectionHandler(t, cards, devices, nil)
		mux := handler.Mux()
		if rec := doJSON(t, mux, http.MethodPost, "/reserve-selection", SelectionRequest{
			Pod: protocolPod("ns/pod-missing"), AllocationID: "allocation-m", RequestID: "request-m", Source: "multicard-dra",
		}, ""); rec.Code != http.StatusBadRequest {
			t.Fatalf("missing claim_id = %d %s, want 400", rec.Code, rec.Body.String())
		}
		if rec := doJSON(t, mux, http.MethodPost, "/reserve-selection", SelectionRequest{
			Pod: protocolPod("ns/pod-missing"), ClaimID: "ns/claim-m", RequestID: "request-m", Source: "multicard-dra",
		}, ""); rec.Code != http.StatusBadRequest {
			t.Fatalf("missing allocation_id = %d %s, want 400", rec.Code, rec.Body.String())
		}
		if rec := doJSON(t, mux, http.MethodPost, "/reserve-selection", SelectionRequest{
			Pod: protocolPod("ns/pod-missing"), ClaimID: "ns/claim-m", AllocationID: "allocation-m", RequestID: "request-m",
		}, ""); rec.Code != http.StatusBadRequest {
			t.Fatalf("missing source = %d %s, want 400", rec.Code, rec.Body.String())
		}
		if rec := doJSON(t, mux, http.MethodGet, "/reserve-selection", nil, ""); rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != http.MethodPost {
			t.Fatalf("GET reserve-selection = %d Allow=%q, want 405 POST", rec.Code, rec.Header().Get("Allow"))
		}
		if snapshot, err := store.Snapshot(); err != nil || len(snapshot.Leases) != 0 || store.Revision() != 0 {
			t.Fatalf("invalid requests mutated store: leases=%+v err=%v revision=%d", snapshot.Leases, err, store.Revision())
		}
	})
}

func TestReserveSelectionWorksOnActiveHandlerAndBinds(t *testing.T) {
	now := int64(1500)
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewActiveHandler(Config{
		Store: store,
		Gate:  reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		Cards: &mutableCardSource{cards: []model.Card{activationCard()}},
		Devices: StaticDeviceSource{
			selectionDevice("node-a", "gpu-0", "card-a"),
		},
		Callers: []Caller{
			{Name: "controller", Token: "controller-token"},
			{Name: "observer", Token: "observer-token", EvidenceObserver: true},
		},
		MaxLiveLeasesPerCard: 1,
		EvidenceMaxAgeMillis: 1000,
		Now:                  func() int64 { return now },
	})
	if err != nil {
		t.Fatalf("NewActiveHandler: %v", err)
	}
	rec := doJSON(t, handler.Mux(), http.MethodPost, "/reserve-selection",
		selectionRequest("ns/pod-active", "ns/claim-active", "allocation-active", "request-active"), "controller-token")
	selected := decodeLeaseResponse(t, rec)
	if selected.Lease.State != string(model.LeasePending) || selected.Lease.CardID != "card-a" ||
		selected.Lease.DeviceID != "node-a/gpu-0" || selected.Lease.Caller != "controller" {
		t.Fatalf("active selection = %+v", selected.Lease)
	}
	if rec := doJSON(t, handler.Mux(), http.MethodPost, "/bind", BindRequest{
		LeaseID: selected.Lease.ID, PodUID: "pod-uid-active", RequestID: "bind-active",
	}, "controller-token"); rec.Code != http.StatusOK {
		t.Fatalf("bind selected lease = %d %s", rec.Code, rec.Body.String())
	}
	if rec := doJSON(t, handler.Mux(), http.MethodPost, "/activate", LeaseIDRequest{
		LeaseID: selected.Lease.ID, RequestID: "activate-active",
	}, "controller-token"); rec.Code != http.StatusOK {
		t.Fatalf("activate selected lease = %d %s", rec.Code, rec.Body.String())
	}
	current, ok := store.Manager().Get(selected.Lease.ID)
	if !ok || current.State != model.LeaseActive || current.PodUID != "pod-uid-active" {
		t.Fatalf("activated selected lease = %+v ok=%v", current, ok)
	}
}

func TestReserveSelectionRespectsOwnershipAndCallerRole(t *testing.T) {
	policy, err := cardownership.NewPolicy(&cardownership.OwnershipManifest{Cards: []cardownership.CardOwnership{
		{Node: "node-a", CardID: "card-a", Owner: cardownership.CardOwnerLease},
		{Node: "node-a", CardID: "card-b", Owner: cardownership.CardOwnerDRA},
	}})
	if err != nil {
		t.Fatal(err)
	}
	devices := StaticDeviceSource{
		selectionDevice("node-a", "gpu-0", "card-a"),
		selectionDevice("node-a", "gpu-1", "card-b"),
	}
	handler, _, _ := newSelectionHandler(t, []model.Card{
		selectionCard("card-a", 8192),
		selectionCard("card-b", 8192),
	}, devices, func(cfg *Config) {
		cfg.Ownership = policy
		cfg.Callers = []Caller{
			{Name: "dra-controller", Token: "dra-token", Owner: "dra"},
			{Name: "lease-controller", Token: "lease-token"},
			{Name: "reader", Token: "readonly-token", ReadOnly: true},
			{Name: "observer", Token: "observer-token", EvidenceObserver: true},
		}
		cfg.Now = func() int64 { return 1500 }
	})
	draSelection := decodeLeaseResponse(t, doJSON(t, handler.Mux(), http.MethodPost, "/reserve-selection",
		selectionRequest("ns/pod-dra", "ns/claim-dra", "allocation-dra", "request-dra"), "dra-token"))
	if draSelection.Lease.CardID != "card-b" || draSelection.Lease.DeviceID != "node-a/gpu-1" {
		t.Fatalf("dra-owned selection = %+v, want card-b", draSelection.Lease)
	}
	leaseSelection := decodeLeaseResponse(t, doJSON(t, handler.Mux(), http.MethodPost, "/reserve-selection",
		selectionRequest("ns/pod-lease", "ns/claim-lease", "allocation-lease", "request-lease"), "lease-token"))
	if leaseSelection.Lease.CardID != "card-a" || leaseSelection.Lease.DeviceID != "node-a/gpu-0" {
		t.Fatalf("lease-owned selection = %+v, want card-a", leaseSelection.Lease)
	}
	for _, token := range []string{"readonly-token", "observer-token"} {
		rec := doJSON(t, handler.Mux(), http.MethodPost, "/reserve-selection",
			selectionRequest("ns/pod-denied", "ns/claim-denied", "allocation-denied", "request-denied"), token)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("role token %q selection = %d %s, want 403", token, rec.Code, rec.Body.String())
		}
	}

	noOwned, err := cardownership.NewPolicy(&cardownership.OwnershipManifest{Cards: []cardownership.CardOwnership{
		{Node: "node-a", CardID: "card-a", Owner: cardownership.CardOwnerLease},
	}})
	if err != nil {
		t.Fatal(err)
	}
	handler, store, _ := newSelectionHandler(t, []model.Card{selectionCard("card-a", 8192)}, devices, func(cfg *Config) {
		cfg.Ownership = noOwned
		cfg.Callers = []Caller{{Name: "dra-controller", Token: "dra-token", Owner: "dra"}}
		cfg.Now = func() int64 { return 1500 }
	})
	rec := doJSON(t, handler.Mux(), http.MethodPost, "/reserve-selection",
		selectionRequest("ns/pod-unowned", "ns/claim-unowned", "allocation-unowned", "request-unowned"), "dra-token")
	if rec.Code != http.StatusConflict {
		t.Fatalf("unowned selection = %d %s, want 409", rec.Code, rec.Body.String())
	}
	if body := decodeErrorResponse(t, rec.Body.Bytes()); body.Code != ErrorCodeCardOwnership {
		t.Fatalf("unowned selection error = %+v, want card_ownership", body)
	}
	if snapshot, err := store.Snapshot(); err != nil || len(snapshot.Leases) != 0 {
		t.Fatalf("unowned selection created leases = %+v err=%v", snapshot.Leases, err)
	}
}
