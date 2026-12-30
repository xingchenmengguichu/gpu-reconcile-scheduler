package admission

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func newMaxLiveLeasesHandler(t *testing.T, maxLive int) (*Handler, *lease.Store) {
	t.Helper()
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	source := &mutableCardSource{cards: []model.Card{activationCard()}}
	handler, err := NewHandler(Config{
		Store:                store,
		Gate:                 reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		Cards:                source,
		MaxLiveLeasesPerCard: maxLive,
		Now:                  func() int64 { return 1500 },
	})
	if err != nil {
		t.Fatal(err)
	}
	return handler, store
}

func maxLiveRequest(method, podID, requestID string) AdmitRequest {
	return AdmitRequest{
		Pod:       protocol.Pod{ID: podID, Slices: 1, MemoryMiB: 1024},
		CardID:    "card-a",
		Node:      "node-a",
		RequestID: requestID,
	}
}

func TestMaxLiveLeasesPerCardRejectsSecondCreateAndPreservesReplay(t *testing.T) {
	handler, store := newMaxLiveLeasesHandler(t, 1)
	mux := handler.Mux()
	first := maxLiveRequest(http.MethodPost, "pod-a", "request-a")
	rec := doJSON(t, mux, http.MethodPost, "/reserve", first, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("first reserve = %d %s", rec.Code, rec.Body.String())
	}
	var reserved LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &reserved); err != nil {
		t.Fatal(err)
	}
	revision := store.Revision()

	second := maxLiveRequest(http.MethodPost, "pod-b", "request-b")
	rec = doJSON(t, mux, http.MethodPost, "/admit", second, "")
	if rec.Code != http.StatusConflict {
		t.Fatalf("second create = %d %s, want 409 card_occupied", rec.Code, rec.Body.String())
	}
	body := decodeErrorResponse(t, rec.Body.Bytes())
	if body.Code != ErrorCodeCardOccupied || !strings.Contains(body.Error, "card_occupied") || !strings.Contains(body.Error, "card-a") {
		t.Fatalf("second create error = %+v, want card_occupied for card-a", body)
	}
	if store.Revision() != revision {
		t.Fatalf("rejected create changed revision to %d, want %d", store.Revision(), revision)
	}

	// The original request_id remains an idempotent replay even though the card
	// is occupied by its own lease.
	rec = doJSON(t, mux, http.MethodPost, "/reserve", first, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("replay reserve = %d %s", rec.Code, rec.Body.String())
	}
	var replayed LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &replayed); err != nil {
		t.Fatal(err)
	}
	if !replayed.Replayed || replayed.Lease.ID != reserved.Lease.ID {
		t.Fatalf("replay response = %+v, want replayed lease %q", replayed, reserved.Lease.ID)
	}
	if store.Revision() != revision {
		t.Fatalf("replay changed revision to %d, want %d", store.Revision(), revision)
	}

	rec = doJSON(t, mux, http.MethodPost, "/unreserve", LeaseIDRequest{LeaseID: reserved.Lease.ID}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("unreserve = %d %s", rec.Code, rec.Body.String())
	}
	rec = doJSON(t, mux, http.MethodPost, "/admit", second, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("admit after release = %d %s", rec.Code, rec.Body.String())
	}
}

func TestMaxLiveLeasesPerCardZeroKeepsUnlimitedBehavior(t *testing.T) {
	handler, _ := newMaxLiveLeasesHandler(t, 0)
	mux := handler.Mux()
	for index, request := range []AdmitRequest{
		maxLiveRequest(http.MethodPost, "pod-a", "request-a"),
		maxLiveRequest(http.MethodPost, "pod-b", "request-b"),
	} {
		if rec := doJSON(t, mux, http.MethodPost, "/reserve", request, ""); rec.Code != http.StatusOK {
			t.Fatalf("reserve %d = %d %s, want 200", index, rec.Code, rec.Body.String())
		}
	}
}

func TestMaxLiveLeasesPerCardRejectsNegativeConfiguration(t *testing.T) {
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewHandler(Config{
		Store:                store,
		Gate:                 reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		Cards:                &mutableCardSource{cards: []model.Card{activationCard()}},
		MaxLiveLeasesPerCard: -1,
	}); err == nil || !strings.Contains(err.Error(), "MaxLiveLeasesPerCard") {
		t.Fatalf("negative max live leases error = %v, want MaxLiveLeasesPerCard rejection", err)
	}
}

func TestMaxLiveLeasesPerCardConcurrentSingleWinner(t *testing.T) {
	handler, store := newMaxLiveLeasesHandler(t, 1)
	requests := make([]barrierRequest, 0, 16)
	for index := 0; index < 16; index++ {
		method := "/reserve"
		if index%2 == 1 {
			method = "/admit"
		}
		requests = append(requests, barrierRequest{
			method: http.MethodPost,
			path:   method,
			body:   maxLiveRequest(method, "pod-"+string(rune('a'+index)), "request-"+string(rune('a'+index))),
		})
	}
	results := runBarrierRequests(t, handler.Mux(), requests)
	winners := 0
	var winner barrierRequest
	for index, result := range results {
		if result.err != nil {
			t.Fatalf("request %d error = %v", index, result.err)
		}
		switch result.status {
		case http.StatusOK:
			winners++
			winner = requests[index]
		case http.StatusConflict:
			var response ErrorResponse
			if err := json.Unmarshal(result.body, &response); err != nil {
				t.Fatalf("decode request %d error: %v", index, err)
			}
			if response.Code != ErrorCodeCardOccupied {
				t.Fatalf("request %d code = %q, want %q", index, response.Code, ErrorCodeCardOccupied)
			}
		default:
			t.Fatalf("request %d status = %d body = %s, want 200 or 409", index, result.status, result.body)
		}
	}
	if winners != 1 {
		t.Fatalf("concurrent winners = %d, want exactly one", winners)
	}
	snapshot, err := store.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	live := 0
	for _, item := range snapshot.Leases {
		if item.State == model.LeasePending || item.State == model.LeaseActive {
			live++
		}
	}
	if live != 1 || len(snapshot.Leases) != 1 {
		t.Fatalf("leases after concurrent creates = %+v, want exactly one live lease", snapshot.Leases)
	}

	// The winner still replays idempotently without creating a second lease.
	rec := doJSON(t, handler.Mux(), http.MethodPost, winner.path, winner.body, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("winner replay = %d %s", rec.Code, rec.Body.String())
	}
	var replay LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &replay); err != nil {
		t.Fatal(err)
	}
	if !replay.Replayed {
		t.Fatalf("winner retry was not replayed: %+v", replay)
	}
	snapshot, err = store.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Leases) != 1 {
		t.Fatalf("replay created a lease: %+v", snapshot.Leases)
	}
}
