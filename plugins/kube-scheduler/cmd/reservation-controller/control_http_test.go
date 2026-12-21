package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reservation"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
)

func TestControlAPISubmitAndCancel(t *testing.T) {
	dir := t.TempDir()
	queuePath := filepath.Join(dir, "reservations.json")
	ctrl := &Controller{
		QueueFile: queuePath, NotificationFile: filepath.Join(dir, "notifications.json"),
		SnapshotPath:     filepath.Join(dir, "snapshot.json"),
		HoldBeforeMillis: 500, ReminderLead: 1000, SearchHorizon: 100_000,
	}
	handler := newControlHandler(ctrl, &fakeAdmissionClient{}, "secret-token")
	if handler == nil {
		t.Fatal("control handler disabled with token")
	}
	submit := `{"id":"sub-1","contact":"user@example.invalid","namespace":"default","pod_image":"img","duration_millis":2000,"earliest_start_millis":1000,"pod":{"id":"ns/sub-1","slices":1,"memory_mib":1024,"duration_millis":2000}}`
	req := httptest.NewRequest(http.MethodPost, "/v1/submit", strings.NewReader(submit))
	req.Header.Set("Authorization", "Bearer secret-token")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("submit status=%d body=%s", rec.Code, rec.Body.String())
	}
	reloaded := qOrFatal(t, queuePath)
	if len(reloaded.Requests()) != 1 || reloaded.Requests()[0].ID != "sub-1" {
		t.Fatalf("requests after submit = %+v", reloaded.Requests())
	}

	// Unauthorized requests are rejected.
	bad := httptest.NewRequest(http.MethodPost, "/v1/submit", strings.NewReader(submit))
	bad.Header.Set("Authorization", "Bearer wrong")
	badRec := httptest.NewRecorder()
	handler.ServeHTTP(badRec, bad)
	if badRec.Code != http.StatusUnauthorized {
		t.Fatalf("bad token status=%d", badRec.Code)
	}

	// Plan a second request, then cancel it through the API.
	q, err := reservation.NewQueue(queuePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := q.AddRequest(reservation.Request{
		ID: "cancel-1", Contact: "user@example.invalid",
		Pod:                 model.Pod{ID: "ns/cancel-1", Slices: 1, MemoryMiB: 1024, DurationMillis: 2000},
		EarliestStartMillis: 1000, DurationMillis: 2000,
	}); err != nil {
		t.Fatal(err)
	}
	card := model.Card{
		ID: "card-a", Node: "node-a", Form: model.FormWhole, SliceCount: 1, MemoryMiB: 4096,
		DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096, MeasuredAtMillis: 1000,
	}
	q.Replan(reservation.Options{
		NowMillis: 1000, HoldBeforeMillis: 500, SearchHorizonMillis: 100_000,
		Gate:      reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 10_000},
		Scorer:    scoring.Scorer{Weights: scoring.Weights{Gap: 1, Packing: 1}},
		Inventory: []model.Card{card},
	})
	cancel := httptest.NewRequest(http.MethodPost, "/v1/cancel", strings.NewReader(`{"request_id":"cancel-1"}`))
	cancel.Header.Set("Authorization", "Bearer secret-token")
	cancelRec := httptest.NewRecorder()
	handler.ServeHTTP(cancelRec, cancel)
	body, _ := io.ReadAll(cancelRec.Body)
	if cancelRec.Code != http.StatusOK {
		t.Fatalf("cancel status=%d body=%s", cancelRec.Code, body)
	}
	reloaded = qOrFatal(t, queuePath)
	for _, request := range reloaded.Requests() {
		if request.ID == "cancel-1" {
			t.Fatal("cancelled request remains in queue")
		}
	}
	var cancelled bool
	for _, booking := range reloaded.Bookings() {
		if booking.RequestID == "cancel-1" && booking.State == "cancelled" {
			cancelled = true
		}
	}
	if !cancelled {
		t.Fatalf("booking not cancelled: %+v", reloaded.Bookings())
	}
}
