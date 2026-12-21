package extender

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/notify"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reservation"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
)

func TestFlowOverviewSortsCurrentReservationsAndNewestNotifications(t *testing.T) {
	dir := t.TempDir()
	queuePath := filepath.Join(dir, "reservations.json")
	q, err := reservation.NewQueue(queuePath)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"old", "current"} {
		if err := q.AddRequest(reservation.Request{
			ID: id, Pod: model.Pod{ID: "ns/" + id, Slices: 1, MemoryMiB: 4096, DurationMillis: 1000},
			EarliestStartMillis: 1000, DurationMillis: 1000,
		}); err != nil {
			t.Fatal(err)
		}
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
	if ok, err := q.SetStateSafe("old", "completed"); err != nil || !ok {
		t.Fatalf("complete old: ok=%v err=%v", ok, err)
	}
	notificationsPath := filepath.Join(dir, "notifications.json")
	outbox, err := notify.NewOutbox(notificationsPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, msg := range []notify.Message{
		{ID: "old-msg", Kind: "reservation_planned", Recipient: "user@example.invalid", Subject: "s", Body: "b", CreatedAtMillis: 100},
		{ID: "new-msg", Kind: "reservation_planned", Recipient: "user@example.invalid", Subject: "s", Body: "b", CreatedAtMillis: 200},
	} {
		if _, err := outbox.Enqueue(msg); err != nil {
			t.Fatal(err)
		}
	}
	h := NewHandler(reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000}, metrics.New())
	h.ConfigureFlow(&FlowConfig{
		ReservationFile: queuePath, NotificationFile: notificationsPath,
		Cards: []model.Card{card}, Timeout: time.Second,
	})
	now := int64(5_000_000)
	overview := h.flowOverview(context.Background(), []model.Card{card}, now)
	if len(overview.Reservations) != 2 || overview.Reservations[0].RequestID != "current" ||
		overview.Reservations[0].State != "planned" {
		t.Fatalf("reservation order = %+v, want current planned first", overview.Reservations)
	}
	if len(overview.Notifications) != 2 || overview.Notifications[0].ID != "new-msg" {
		t.Fatalf("notification order = %+v, want newest first", overview.Notifications)
	}
	if overview.UpdatedAtMilli == 0 || overview.UpdatedAtMilli == now {
		t.Fatalf("updated_at = %d, want source mtime rather than request time %d", overview.UpdatedAtMilli, now)
	}
}
