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
	if len(overview.SourceFreshness) != 5 {
		t.Fatalf("source_freshness = %+v, want 5 bounded entries", overview.SourceFreshness)
	}
	freshness := make(map[string]flowSourceFreshness, len(overview.SourceFreshness))
	for _, item := range overview.SourceFreshness {
		freshness[item.Source] = item
	}
	if item := freshness["telemetry"]; item.State != "ok" || item.UpdatedAtMillis != now-100 {
		t.Fatalf("telemetry freshness = %+v, want ok at %d", item, now-100)
	}
	if item := freshness["topology"]; item.State != "disabled" || item.UpdatedAtMillis != 0 {
		t.Fatalf("topology freshness = %+v, want disabled", item)
	}
	if item := freshness["leases"]; item.State != "ok" || item.UpdatedAtMillis != 398 {
		t.Fatalf("leases freshness = %+v, want ok at newest lease start 398", item)
	}
	for _, source := range []string{"reservations", "notifications"} {
		if item := freshness[source]; item.State != "ok" || item.UpdatedAtMillis <= 0 {
			t.Fatalf("%s freshness = %+v, want ok with file timestamp", source, item)
		}
	}
	if overview.UpdatedAtMilli <= 0 {
		t.Fatalf("updated_at_millis = %d, want source timestamp", overview.UpdatedAtMilli)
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
	freshness := make(map[string]flowSourceFreshness, len(overview.SourceFreshness))
	for _, item := range overview.SourceFreshness {
		freshness[item.Source] = item
	}
	for _, source := range []string{"topology", "reservations"} {
		if item := freshness[source]; item.State != "error" || item.UpdatedAtMillis != 0 {
			t.Fatalf("%s freshness = %+v, want error without timestamp", source, item)
		}
	}
	for _, source := range []string{"telemetry", "leases", "notifications"} {
		if item := freshness[source]; item.State != "disabled" || item.UpdatedAtMillis != 0 {
			t.Fatalf("%s freshness = %+v, want disabled", source, item)
		}
	}
	if h.flow == nil || h.flow.Timeout != time.Second {
		t.Fatalf("timeout not configured: %+v", h.flow)
	}
}

func TestFlowOverviewRedactsNotificationAndLongPathErrorsBeforeTruncation(t *testing.T) {
	dir := t.TempDir()
	secretDir := filepath.Join(dir, strings.Repeat("a", 180)+"-private")
	if err := os.MkdirAll(secretDir, 0o700); err != nil {
		t.Fatal(err)
	}
	longPath := filepath.Join(secretDir, strings.Repeat("b", 400)+".json")
	notificationPath := filepath.Join(dir, "notifications.json")
	payload := map[string]any{
		"messages": []map[string]any{
			{
				"id": "msg-paths", "kind": "reservation_planned", "recipient": "user@example.invalid",
				"subject": "s", "body": "b", "state": "failed",
				"last_error": "open /srv/internal/secret/outbox.json: permission denied; retry C:\\ProgramData\\internal\\private\\queue.json failed",
			},
			{
				"id": "msg-long", "kind": "reservation_planned", "recipient": "user@example.invalid",
				"subject": "s", "body": "b", "state": "failed",
				"last_error": "delivery failed: " + longPath + ": permission denied",
			},
		},
	}
	data, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(notificationPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	h := NewHandler(reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000}, metrics.New())
	h.ConfigureFlow(&FlowConfig{ReservationFile: longPath, NotificationFile: notificationPath, Timeout: time.Second})
	overview := h.flowOverview(context.Background(), nil, 5000)
	if overview.State != "degraded" || overview.LastError == "" {
		t.Fatalf("overview = %+v, want degraded", overview)
	}
	if strings.Contains(overview.LastError, secretDir) || strings.Contains(overview.LastError, "private-operations-dir") ||
		strings.Contains(overview.LastError, "-private") {
		t.Fatalf("flow error leaked the long path: %q", overview.LastError)
	}
	if len(overview.LastError) > maxFlowErrorBytes {
		t.Fatalf("flow error length = %d, want <= %d", len(overview.LastError), maxFlowErrorBytes)
	}
	messages := make(map[string]flowNotification, len(overview.Notifications))
	for _, message := range overview.Notifications {
		messages[message.ID] = message
	}
	pathMessage, ok := messages["msg-paths"]
	if !ok {
		t.Fatalf("notifications = %+v, missing msg-paths", overview.Notifications)
	}
	for _, forbidden := range []string{"/srv/internal", "ProgramData", "private", "internal"} {
		if strings.Contains(pathMessage.LastError, forbidden) {
			t.Fatalf("notification error leaked %q: %q", forbidden, pathMessage.LastError)
		}
	}
	for _, want := range []string{"outbox.json", "queue.json"} {
		if !strings.Contains(pathMessage.LastError, want) {
			t.Fatalf("notification error missing basename %q: %q", want, pathMessage.LastError)
		}
	}
	longMessage, ok := messages["msg-long"]
	if !ok {
		t.Fatalf("notifications = %+v, missing msg-long", overview.Notifications)
	}
	if strings.Contains(longMessage.LastError, secretDir) || strings.Contains(longMessage.LastError, "-private") {
		t.Fatalf("long notification error leaked the path: %q", longMessage.LastError)
	}
	if len(longMessage.LastError) > maxFlowErrorBytes {
		t.Fatalf("long notification error length = %d, want <= %d", len(longMessage.LastError), maxFlowErrorBytes)
	}
}

type blockingFlowLeases struct {
	deadline chan time.Duration
}

func (b *blockingFlowLeases) StatusLeases(ctx context.Context) ([]model.Lease, error) {
	if deadline, ok := ctx.Deadline(); ok {
		b.deadline <- time.Until(deadline)
	} else {
		b.deadline <- -1
	}
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestFlowTimeoutLeavesAdminWriteMargin(t *testing.T) {
	server := newAdminServer("127.0.0.1:0", http.NewServeMux())
	if server.WriteTimeout != adminWriteTimeout {
		t.Fatalf("admin WriteTimeout = %v, want %v", server.WriteTimeout, adminWriteTimeout)
	}
	if maxFlowTimeout >= server.WriteTimeout {
		t.Fatalf("maxFlowTimeout = %v, want strictly below admin WriteTimeout %v", maxFlowTimeout, server.WriteTimeout)
	}
	if maxFlowTimeout+flowResponseMargin > server.WriteTimeout {
		t.Fatalf("maxFlowTimeout %v + margin %v exceeds admin WriteTimeout %v",
			maxFlowTimeout, flowResponseMargin, server.WriteTimeout)
	}
	if defaultFlowTimeout+flowResponseMargin > server.WriteTimeout {
		t.Fatalf("defaultFlowTimeout %v + margin %v exceeds admin WriteTimeout %v",
			defaultFlowTimeout, flowResponseMargin, server.WriteTimeout)
	}
}

func TestFlowOverviewClampsReadTimeout(t *testing.T) {
	parent, cancel := context.WithCancel(context.Background())
	defer cancel()
	reader := &blockingFlowLeases{deadline: make(chan time.Duration, 1)}
	h := NewHandler(reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000}, metrics.New())
	h.ConfigureFlow(&FlowConfig{Leases: reader, Timeout: time.Minute})
	done := make(chan *flowOverview, 1)
	go func() { done <- h.flowOverview(parent, nil, 5000) }()
	var observed time.Duration
	select {
	case observed = <-reader.deadline:
	case <-time.After(time.Second):
		t.Fatal("flow lease read did not start")
	}
	cancel()
	var overview *flowOverview
	select {
	case overview = <-done:
	case <-time.After(time.Second):
		t.Fatal("flow overview did not return after cancellation")
	}
	if observed <= 0 || observed > maxFlowTimeout {
		t.Fatalf("flow read deadline = %v, want > 0 and <= %v", observed, maxFlowTimeout)
	}
	if overview.State != "degraded" || overview.SourceFreshness[flowFreshnessLeases].State != "error" {
		t.Fatalf("overview = %+v, want degraded with lease error", overview)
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
