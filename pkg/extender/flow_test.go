package extender

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/notify"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reservation"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
)

type flowLeases []model.Lease

func (f flowLeases) StatusLeases(context.Context) ([]model.Lease, error) {
	return append([]model.Lease(nil), f...), nil
}

func TestFlowOverviewStaleCountsTruncationAndLiveWait(t *testing.T) {
	dir := t.TempDir()
	queuePath := filepath.Join(dir, "reservations.json")
	q, err := reservation.NewQueue(queuePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := q.AddRequest(reservation.Request{
		ID: "r1", Pod: model.Pod{ID: "ns/r1", Slices: 1, MemoryMiB: 4096, DurationMillis: 1000},
		EarliestStartMillis: 1000, DurationMillis: 1000,
	}); err != nil {
		t.Fatal(err)
	}
	card := model.Card{
		ID: "card-a", Node: "node-a", Form: model.FormWhole,
		SliceCount: 1, MemoryMiB: 4096, DeclaredFreeMiB: 4096,
		MeasuredFreeMiB: 4096, MeasuredAtMillis: 1000,
	}
	q.Replan(reservation.Options{
		NowMillis: 1000, HoldBeforeMillis: 500, SearchHorizonMillis: 100_000,
		Gate:      reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 10_000},
		Scorer:    scoring.Scorer{Weights: scoring.Weights{Gap: 1, Packing: 1}},
		Inventory: []model.Card{card},
	})
	notificationPath := filepath.Join(dir, "notifications.json")
	outbox, err := notify.NewOutbox(notificationPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 120; i++ {
		if _, err := outbox.Enqueue(notify.Message{
			ID: "msg-" + strconv.Itoa(i), Kind: "reservation_planned",
			Recipient: "user@example.invalid", Subject: "s", Body: "b",
		}); err != nil {
			t.Fatal(err)
		}
	}

	leases := make(flowLeases, 0, 300)
	for i := 0; i < 299; i++ {
		leases = append(leases, model.Lease{
			ID: "lease-" + strconv.Itoa(i), State: model.LeasePending,
			Placement: model.Placement{Node: "node-a", CardID: "card-a"}, StartMillis: int64(100 + i),
		})
	}
	leases = append(leases, model.Lease{
		ID: "zz-active", State: model.LeaseActive,
		Placement: model.Placement{Node: "node-a", CardID: "card-a"}, StartMillis: 1,
	})
	now := int64(5000)
	cards := []model.Card{
		{
			ID: "card-a", Node: "node-a", Form: model.FormWhole, SliceCount: 1, MemoryMiB: 4096,
			DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096, MeasuredAtMillis: now - 100,
		},
		{
			ID: "card-b", Node: "node-a", Form: model.FormWhole, SliceCount: 1, MemoryMiB: 4096,
			DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096, MeasuredAtMillis: 1000,
		},
	}
	h := NewHandler(reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000}, metrics.New())
	h.ConfigureFlow(&FlowConfig{
		Leases: leases, ReservationFile: queuePath, NotificationFile: notificationPath,
		Cards: cards, Timeout: time.Second,
	})
	overview := h.flowOverview(context.Background(), cards, now)
	if overview == nil || overview.State != "ok" {
		t.Fatalf("overview=%+v", overview)
	}
	if overview.Cards[0].Stale || !overview.Cards[1].Stale {
		t.Fatalf("stale flags = %+v", overview.Cards)
	}
	if overview.Counts.Leases != 300 || overview.Counts.ActiveLeases != 1 || !overview.Truncated.Leases {
		t.Fatalf("lease counts=%+v truncated=%+v", overview.Counts, overview.Truncated)
	}
	if len(overview.Leases) != 256 || overview.Leases[0].ID != "zz-active" {
		t.Fatalf("leases not prioritized/truncated: len=%d first=%+v", len(overview.Leases), overview.Leases[0])
	}
	if overview.Counts.Notifications != 120 || !overview.Truncated.Notifications || len(overview.Notifications) != 100 {
		t.Fatalf("notification counts=%+v truncated=%+v len=%d",
			overview.Counts, overview.Truncated, len(overview.Notifications))
	}
	if len(overview.Reservations) != 1 || overview.Reservations[0].WaitMillis != 4000 ||
		overview.Reservations[0].ScheduledWaitMillis != 0 {
		t.Fatalf("live wait not computed: %+v", overview.Reservations)
	}
}

func TestFlowOverviewRedactsPathsAndDegrades(t *testing.T) {
	dir := t.TempDir()
	secretDir := filepath.Join(dir, "private-operations-dir")
	if err := os.MkdirAll(secretDir, 0o700); err != nil {
		t.Fatal(err)
	}
	badQueue := filepath.Join(secretDir, "reservations.json")
	badTopology := filepath.Join(secretDir, "topology.json")
	h := NewHandler(reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000}, metrics.New())
	h.ConfigureFlow(&FlowConfig{ReservationFile: badQueue, TopologyFile: badTopology, Timeout: time.Second})
	overview := h.flowOverview(context.Background(), nil, 5000)
	if overview.State != "degraded" || overview.LastError == "" {
		t.Fatalf("overview=%+v", overview)
	}
	if strings.Contains(overview.LastError, secretDir) || strings.Contains(overview.LastError, "private-operations-dir") {
		t.Fatalf("error leaked the full path: %q", overview.LastError)
	}
	for _, want := range []string{"reservations.json", "topology.json"} {
		if !strings.Contains(overview.LastError, want) {
			t.Fatalf("error missing redacted basename %q: %q", want, overview.LastError)
		}
	}
	if h.flow == nil || h.flow.Timeout != time.Second {
		t.Fatalf("timeout not configured: %+v", h.flow)
	}
}

func TestFlowOverviewViewerIsReadOnlyAndGetsFlow(t *testing.T) {
	h := NewHandler(reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000}, metrics.New())
	cards := []model.Card{{
		ID: "card-a", Node: "node-a", Form: model.FormWhole, SliceCount: 1,
		MemoryMiB: 4096, DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096,
		MeasuredAtMillis: time.Now().UnixMilli(),
	}}
	h.ConfigureFlow(&FlowConfig{Cards: cards, Timeout: time.Second})
	mux, err := h.AdminMuxWithAuthConfig(namedAdminAuthConfig(), "", "")
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/admin/overview", nil)
	req.Header.Set("Authorization", "Bearer viewer-tok-1")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Access overviewAccess `json:"access"`
		Flow   *flowOverview  `json:"flow"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Access.Role != "viewer" || resp.Access.CanWrite {
		t.Fatalf("access=%+v", resp.Access)
	}
	if resp.Flow == nil || resp.Flow.Counts.Cards != 1 {
		t.Fatalf("flow=%+v", resp.Flow)
	}
}
