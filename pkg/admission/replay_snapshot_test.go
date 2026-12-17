package admission

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func TestAdmissionCreateReplaySurvivesSnapshotOutage(t *testing.T) {
	snapshot := filepath.Join(t.TempDir(), "snapshot.json")
	writeSnapshot(t, snapshot, 1000, snapshotCard("card-a", "node-a"))
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(Config{
		Store: store,
		Gate:  reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		Cards: SnapshotCardSource{Path: snapshot},
		Now:   func() int64 { return 1500 },
	})
	if err != nil {
		t.Fatal(err)
	}
	mux := handler.Mux()
	req := AdmitRequest{
		Pod:       protocol.Pod{ID: "pod-replay", Slices: 1, MemoryMiB: 1024},
		CardID:    "card-a",
		Node:      "node-a",
		RequestID: "admit-replay-1",
	}
	first := doJSON(t, mux, http.MethodPost, "/admit", req, "")
	if first.Code != http.StatusOK {
		t.Fatalf("first admit code = %d, body = %s", first.Code, first.Body.String())
	}
	var admitted LeaseResponse
	if err := json.Unmarshal(first.Body.Bytes(), &admitted); err != nil {
		t.Fatal(err)
	}

	if err := os.Remove(snapshot); err != nil {
		t.Fatal(err)
	}
	replay := doJSON(t, mux, http.MethodPost, "/admit", req, "")
	if replay.Code != http.StatusOK {
		t.Fatalf("replay during outage code = %d, body = %s", replay.Code, replay.Body.String())
	}
	var replayed LeaseResponse
	if err := json.Unmarshal(replay.Body.Bytes(), &replayed); err != nil {
		t.Fatal(err)
	}
	if !replayed.Replayed || replayed.Lease.ID != admitted.Lease.ID {
		t.Fatalf("replay response = %+v, want same lease as %+v", replayed, admitted)
	}

	conflict := req
	conflict.Pod.ID = "pod-different"
	if rec := doJSON(t, mux, http.MethodPost, "/admit", conflict, ""); rec.Code != http.StatusConflict {
		t.Fatalf("changed replay payload code = %d, want 409, body = %s", rec.Code, rec.Body.String())
	}
	unknown := req
	unknown.RequestID = "admit-unknown"
	if rec := doJSON(t, mux, http.MethodPost, "/admit", unknown, ""); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unknown request during outage code = %d, want 503, body = %s", rec.Code, rec.Body.String())
	}

	writeSnapshot(t, snapshot, 1000, snapshotCard("card-a", "node-a"))
	reserveReq := AdmitRequest{
		Pod:       protocol.Pod{ID: "pod-reserve", Slices: 1, MemoryMiB: 1024},
		CardID:    "card-a",
		Node:      "node-a",
		RequestID: "reserve-replay-1",
	}
	firstReserve := doJSON(t, mux, http.MethodPost, "/reserve", reserveReq, "")
	if firstReserve.Code != http.StatusOK {
		t.Fatalf("first reserve code = %d, body = %s", firstReserve.Code, firstReserve.Body.String())
	}
	var reserved LeaseResponse
	if err := json.Unmarshal(firstReserve.Body.Bytes(), &reserved); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(snapshot); err != nil {
		t.Fatal(err)
	}
	reserveReplay := doJSON(t, mux, http.MethodPost, "/reserve", reserveReq, "")
	if reserveReplay.Code != http.StatusOK {
		t.Fatalf("reserve replay during outage code = %d, body = %s", reserveReplay.Code, reserveReplay.Body.String())
	}
	var replayReserved LeaseResponse
	if err := json.Unmarshal(reserveReplay.Body.Bytes(), &replayReserved); err != nil {
		t.Fatal(err)
	}
	if !replayReserved.Replayed || replayReserved.Lease.ID != reserved.Lease.ID {
		t.Fatalf("reserve replay response = %+v, want same lease as %+v", replayReserved, reserved)
	}
	if rec := doJSON(t, mux, http.MethodPost, "/admit", reserveReq, ""); rec.Code != http.StatusConflict {
		t.Fatalf("cross-kind replay code = %d, want 409, body = %s", rec.Code, rec.Body.String())
	}
}
