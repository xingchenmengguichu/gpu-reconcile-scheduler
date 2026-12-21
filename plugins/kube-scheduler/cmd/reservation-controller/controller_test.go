package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	admissionclient "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission/client"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/notify"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reservation"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/telemetry"
)

type staticCards struct{ cards []model.Card }

func (s staticCards) Cards(int64) ([]model.Card, error) {
	return append([]model.Card(nil), s.cards...), nil
}

func writeSnapshot(t *testing.T, path string, cards ...telemetry.Card) {
	t.Helper()
	data, err := json.Marshal(telemetry.Snapshot{SampledAtMillis: 3900, Cards: cards})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func loopbackSMTPServer(t *testing.T) (string, chan string, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	messages := make(chan string, 32)
	var wg sync.WaitGroup
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer func() { _ = conn.Close() }()
				reader := bufio.NewReader(conn)
				writer := bufio.NewWriter(conn)
				write := func(line string) {
					_, _ = writer.WriteString(line + "\r\n")
					_ = writer.Flush()
				}
				write("220 localhost ESMTP")
				inData := false
				var data strings.Builder
				for {
					line, err := reader.ReadString('\n')
					if err != nil {
						return
					}
					line = strings.TrimRight(line, "\r\n")
					if inData {
						if line == "." {
							inData = false
							messages <- data.String()
							write("250 OK")
							continue
						}
						data.WriteString(line)
						data.WriteByte('\n')
						continue
					}
					upper := strings.ToUpper(line)
					switch {
					case strings.HasPrefix(upper, "EHLO"), strings.HasPrefix(upper, "HELO"):
						write("250 localhost")
					case strings.HasPrefix(upper, "MAIL FROM"), strings.HasPrefix(upper, "RCPT TO"):
						write("250 OK")
					case strings.HasPrefix(upper, "DATA"):
						inData = true
						write("354 End data with <CR><LF>.<CR><LF>")
					case strings.HasPrefix(upper, "QUIT"):
						write("221 Bye")
						return
					default:
						write("250 OK")
					}
				}
			}()
		}
	}()
	return ln.Addr().String(), messages, func() {
		_ = ln.Close()
		wg.Wait()
	}
}

func readSMTP(t *testing.T, ch chan string) string {
	t.Helper()
	select {
	case msg := <-ch:
		return msg
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for SMTP message")
		return ""
	}
}

func TestControllerReadinessTracksLastSuccessfulReconcile(t *testing.T) {
	c := &Controller{ReadyMaxAgeMillis: 1000}
	if err := c.Ready(1000); err == nil {
		t.Fatal("ready before any successful reconcile")
	}
	c.lastSuccessMillis.Store(5000)
	if err := c.Ready(5500); err != nil {
		t.Fatalf("fresh readiness: %v", err)
	}
	if err := c.Ready(6001); err == nil {
		t.Fatal("stale readiness accepted")
	}
}

func TestControllerLoopWithRealAdmissionAndLoopbackSMTP(t *testing.T) {
	dir := t.TempDir()
	snapshotPath := filepath.Join(dir, "snapshot.json")
	writeSnapshot(t, snapshotPath, telemetry.Card{
		ID: "card-a", Node: "node-a", Form: "whole", SliceCount: 1,
		MemoryMiB: 4096, FreeMiB: 4096, UsedMiB: 0, SampledAtMillis: 1000,
	})
	var nowValue atomic.Int64
	nowValue.Store(1000)
	card := model.Card{
		ID: "card-a", Node: "node-a", Form: model.FormWhole,
		SliceCount: 1, MemoryMiB: 4096, DeclaredFreeMiB: 4096,
		MeasuredFreeMiB: 4096, MeasuredAtMillis: 1000,
	}
	store, err := lease.OpenStore(filepath.Join(dir, "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	handler, err := admission.NewHandler(admission.Config{
		Store: store, Gate: reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 100_000},
		Checker: feasibility.Checker{}, Cards: staticCards{cards: []model.Card{card}},
		Now: func() int64 { return nowValue.Load() },
	})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler.Mux())
	defer server.Close()
	client, err := admissionclient.New(server.URL, "")
	if err != nil {
		t.Fatal(err)
	}

	queuePath := filepath.Join(dir, "reservations.json")
	q, err := reservation.NewQueue(queuePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := q.AddRequest(reservation.Request{
		ID: "r1", Pod: model.Pod{
			ID: "ns/r1", PodUID: "uid-r1", Slices: 1, MemoryMiB: 4096,
			DurationMillis: 3000, Tenant: "tenant-a",
		},
		EarliestStartMillis: 2000, DurationMillis: 3000, Contact: "user@example.invalid",
	}); err != nil {
		t.Fatal(err)
	}

	smtpAddr, smtpMessages, closeSMTP := loopbackSMTPServer(t)
	defer closeSMTP()
	sender, err := notify.BuildSMTPSender(notify.SMTPOptions{
		Addr: smtpAddr, Host: "127.0.0.1", From: "gpu@example.invalid",
		RequireTLS: false, Timeout: 3 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	notificationPath := filepath.Join(dir, "notifications.json")
	registry := metrics.New()
	ctrl := &Controller{
		QueueFile: queuePath, NotificationFile: notificationPath, SnapshotPath: snapshotPath,
		Gate:             reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 10_000},
		Scorer:           scoring.Scorer{Weights: scoring.Weights{Gap: 1, Packing: 1}},
		HoldBeforeMillis: 500, ReminderLead: 1000, SearchHorizon: 100_000,
		Sender: sender, Registry: registry, KeepTerminal: 20,
	}
	ctx := context.Background()

	// Tick 1: plan + pre-start reminder before the hold window opens.
	nowValue.Store(1000)
	summary, err := ctrl.Reconcile(ctx, 1000, client)
	if err != nil {
		t.Fatal(err)
	}
	if summary.Reminders != 1 || summary.Delivered != 2 {
		t.Fatalf("tick 1000 summary=%+v", summary)
	}
	booking := qOrFatal(t, queuePath).Bookings()[0]
	if booking.State != "planned" || booking.StartMillis != 2000 || booking.HoldStartMillis != 1500 ||
		booking.RequestedLeadMillis != 1000 || booking.ScheduledWaitMillis != 0 {
		t.Fatalf("planned booking=%+v", booking)
	}
	first := readSMTP(t, smtpMessages)
	second := readSMTP(t, smtpMessages)
	if !strings.Contains(first, "GPU reservation planned") || !strings.Contains(second, "starts in") {
		t.Fatalf("unexpected initial SMTP order: %q / %q", first, second)
	}

	// Tick 2: hold window opens; reminder was already delivered before hold.
	nowValue.Store(1500)
	summary, err = ctrl.Reconcile(ctx, 1500, client)
	if err != nil {
		t.Fatal(err)
	}
	if summary.Delivered != 1 || summary.Activations != 0 {
		t.Fatalf("tick 1500 summary=%+v", summary)
	}
	booking = qOrFatal(t, queuePath).Bookings()[0]
	if booking.State != "held" || booking.LeaseID == "" {
		t.Fatalf("held booking=%+v", booking)
	}
	leases, err := client.StatusLeases(ctx)
	if err != nil || len(leases) != 1 || leases[0].State != model.LeasePending ||
		leases[0].ScheduledStartMillis != 2000 || leases[0].ScheduledEndMillis != 5000 {
		t.Fatalf("pending leases=%+v err=%v", leases, err)
	}
	third := readSMTP(t, smtpMessages)
	if !strings.Contains(third, "GPU reservation held") {
		t.Fatalf("hold SMTP = %q", third)
	}

	// Tick 3: scheduled start activates the held pending lease.
	nowValue.Store(2000)
	summary, err = ctrl.Reconcile(ctx, 2000, client)
	if err != nil {
		t.Fatal(err)
	}
	if summary.Activations != 1 {
		t.Fatalf("tick 2000 summary=%+v", summary)
	}
	booking = qOrFatal(t, queuePath).Bookings()[0]
	if booking.State != "active" {
		t.Fatalf("active booking=%+v", booking)
	}
	leases, err = client.StatusLeases(ctx)
	if err != nil || leases[0].State != model.LeaseActive || leases[0].Source != "reservation" {
		t.Fatalf("active leases=%+v err=%v", leases, err)
	}

	// Tick 4: an externally completed lease syncs the booking to completed.
	nowValue.Store(2100)
	if _, err := client.CompleteLeaseWithRequestID(ctx, booking.LeaseID, "test-complete"); err != nil {
		t.Fatal(err)
	}
	if _, err := ctrl.Reconcile(ctx, 2100, client); err != nil {
		t.Fatal(err)
	}
	reloaded := qOrFatal(t, queuePath)
	if len(reloaded.Requests()) != 0 || len(reloaded.Bookings()) != 1 || reloaded.Bookings()[0].State != "completed" {
		t.Fatalf("terminal queue requests=%+v bookings=%+v", reloaded.Requests(), reloaded.Bookings())
	}
	fourth := readSMTP(t, smtpMessages)
	if !strings.Contains(fourth, "GPU reservation completed") {
		t.Fatalf("completion SMTP = %q", fourth)
	}
	var prometheus strings.Builder
	if err := registry.WritePrometheus(&prometheus); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`reservation_hold_total{outcome="ok"} 1`,
		`reservation_activation_total{outcome="ok"} 1`,
		`reservation_events_total{kind="reservation_completed"} 1`,
		`notification_delivery_total{outcome="sent"}`,
		`notification_outbox_messages{state="sent"}`,
	} {
		if !strings.Contains(prometheus.String(), want) {
			t.Fatalf("metrics missing %q:\n%s", want, prometheus.String())
		}
	}
}

type toggleSender struct {
	mu   sync.Mutex
	fail bool
	sent []notify.Message
}

func (s *toggleSender) Send(_ context.Context, msg notify.Message) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail {
		return errors.New("smtp unavailable")
	}
	s.sent = append(s.sent, msg)
	return nil
}

type fakeAdmissionClient struct {
	mu          sync.Mutex
	leases      []model.Lease
	next        int
	activateErr error
}

func (c *fakeAdmissionClient) Reserve(_ context.Context, req admission.AdmitRequest) (admission.LeaseResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, lease := range c.leases {
		if lease.State == model.LeasePending || lease.State == model.LeaseActive {
			if lease.PodUID == req.Pod.PodUID && lease.Placement.CardID == req.CardID {
				return admission.LeaseResponse{}, errors.New("admission conflict")
			}
		}
	}
	c.next++
	lease := model.Lease{
		ID: fmt.Sprintf("lease-%d", c.next), PodID: req.Pod.ID, PodUID: req.Pod.PodUID,
		Placement: model.Placement{Node: req.Node, CardID: req.CardID}, State: model.LeasePending,
		DeviceID: req.DeviceID, PartitionID: req.PartitionID, Source: req.Source,
		ScheduledStartMillis: req.ScheduledStartMillis, ScheduledEndMillis: req.ScheduledEndMillis,
		Slices: req.Pod.Slices, MemoryMiB: req.Pod.MemoryMiB, DurationMillis: req.Pod.DurationMillis,
		StartMillis: req.ScheduledStartMillis,
	}
	c.leases = append(c.leases, lease)
	return admission.LeaseResponse{Lease: leaseView(lease)}, nil
}

func (c *fakeAdmissionClient) UnreserveWithRequestID(_ context.Context, leaseID, _ string) (admission.LeaseResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := range c.leases {
		if c.leases[i].ID == leaseID {
			c.leases[i].State = model.LeaseFailed
			return admission.LeaseResponse{Lease: leaseView(c.leases[i])}, nil
		}
	}
	return admission.LeaseResponse{}, errors.New("not found")
}

func (c *fakeAdmissionClient) ActivateLeaseWithRequestID(_ context.Context, leaseID, _ string) (model.Lease, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.activateErr != nil {
		return model.Lease{}, c.activateErr
	}
	for i := range c.leases {
		if c.leases[i].ID == leaseID {
			c.leases[i].State = model.LeaseActive
			return c.leases[i], nil
		}
	}
	return model.Lease{}, errors.New("not found")
}

func (c *fakeAdmissionClient) StatusLeases(context.Context) ([]model.Lease, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]model.Lease(nil), c.leases...), nil
}

func leaseView(lease model.Lease) admission.LeaseView {
	return admission.LeaseView{
		ID: lease.ID, PodID: lease.PodID, PodUID: lease.PodUID,
		CardID: lease.Placement.CardID, Node: lease.Placement.Node,
		DeviceID: lease.DeviceID, PartitionID: lease.PartitionID, Source: lease.Source,
		ScheduledStartMillis: lease.ScheduledStartMillis, ScheduledEndMillis: lease.ScheduledEndMillis,
		State: string(lease.State), DurationMillis: lease.DurationMillis,
		Slices: lease.Slices, MemoryMiB: lease.MemoryMiB,
	}
}

func outboxMessages(t *testing.T, path string) []notify.Message {
	t.Helper()
	outbox, err := notify.NewOutbox(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	return outbox.Messages()
}

func qOrFatal(t *testing.T, path string) *reservation.Queue {
	t.Helper()
	q, err := reservation.NewQueue(path)
	if err != nil {
		t.Fatal(err)
	}
	return q
}

func TestControllerStaleReplanCancelsReminderAndDedupes(t *testing.T) {
	dir := t.TempDir()
	snapshotPath := filepath.Join(dir, "snapshot.json")
	writeSnapshot(t, snapshotPath,
		telemetry.Card{ID: "card-a", Node: "node-a", Form: "whole", SliceCount: 1, MemoryMiB: 4096, FreeMiB: 4096, SampledAtMillis: 3900},
		telemetry.Card{ID: "card-b", Node: "node-a", Form: "whole", SliceCount: 1, MemoryMiB: 4096, FreeMiB: 4096, SampledAtMillis: 3900},
	)
	queuePath := filepath.Join(dir, "reservations.json")
	q, _ := reservation.NewQueue(queuePath)
	if err := q.AddRequest(reservation.Request{
		ID: "r1", Pod: model.Pod{ID: "ns/r1", PodUID: "uid-r1", Slices: 1, MemoryMiB: 4096, DurationMillis: 1000},
		EarliestStartMillis: 5000, DurationMillis: 1000, Contact: "user@example.invalid",
	}); err != nil {
		t.Fatal(err)
	}
	notificationPath := filepath.Join(dir, "notifications.json")
	sender := &toggleSender{fail: true}
	ctrl := &Controller{
		QueueFile: queuePath, NotificationFile: notificationPath, SnapshotPath: snapshotPath,
		Gate:             reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		Scorer:           scoring.Scorer{Weights: scoring.Weights{Gap: 1, Packing: 1}},
		HoldBeforeMillis: 500, ReminderLead: 1000, SearchHorizon: 100_000,
		Sender: sender, KeepTerminal: 20,
	}
	client := &fakeAdmissionClient{}
	ctx := context.Background()
	if _, err := ctrl.Reconcile(ctx, 4000, client); err != nil {
		t.Fatal(err)
	}
	msgs := outboxMessages(t, notificationPath)
	if len(msgs) != 2 {
		t.Fatalf("initial messages=%+v", msgs)
	}
	var oldReminderID string
	for _, msg := range msgs {
		if msg.Kind == "reservation_reminder" {
			oldReminderID = msg.ID
		}
	}
	if oldReminderID == "" || !strings.Contains(oldReminderID, ":card-a:") {
		t.Fatalf("old reminder id=%q", oldReminderID)
	}

	// Card-a becomes stale; replan moves to card-b, cancels card-a reminder,
	// and queues a card-b replacement without duplicating unchanged events.
	writeSnapshot(t, snapshotPath,
		telemetry.Card{ID: "card-a", Node: "node-a", Form: "whole", SliceCount: 1, MemoryMiB: 4096, FreeMiB: 4096, SampledAtMillis: 1000},
		telemetry.Card{ID: "card-b", Node: "node-a", Form: "whole", SliceCount: 1, MemoryMiB: 4096, FreeMiB: 4096, SampledAtMillis: 4000},
	)
	if _, err := ctrl.Reconcile(ctx, 4100, client); err != nil {
		t.Fatal(err)
	}
	booking := qOrFatal(t, queuePath).Bookings()[0]
	if booking.Placement.CardID != "card-b" {
		t.Fatalf("replanned booking=%+v", booking)
	}
	seenChanged := 0
	seenCancelled, seenReplacement := false, false
	for _, msg := range outboxMessages(t, notificationPath) {
		if msg.Kind == "reservation_changed" {
			seenChanged++
		}
		if msg.ID == oldReminderID && msg.State == "cancelled" {
			seenCancelled = true
		}
		if msg.Kind == "reservation_reminder" && strings.Contains(msg.ID, ":card-b:") && msg.State == "queued" {
			seenReplacement = true
		}
	}
	if !seenCancelled || !seenReplacement || seenChanged != 1 {
		t.Fatalf("replan reminders cancelled=%v replacement=%v changed=%d messages=%+v",
			seenCancelled, seenReplacement, seenChanged, outboxMessages(t, notificationPath))
	}
	// Repeating the same tick does not add a duplicate changed event.
	if _, err := ctrl.Reconcile(ctx, 4100, client); err != nil {
		t.Fatal(err)
	}
	changedCount := 0
	for _, msg := range outboxMessages(t, notificationPath) {
		if msg.Kind == "reservation_changed" {
			changedCount++
		}
	}
	if changedCount != 1 {
		t.Fatalf("changed event was duplicated: %d", changedCount)
	}

	// Past start: fresh telemetry keeps card-b feasible, hold+activate runs,
	// and any still-queued reminder is cancelled rather than sent late.
	writeSnapshot(t, snapshotPath,
		telemetry.Card{ID: "card-a", Node: "node-a", Form: "whole", SliceCount: 1, MemoryMiB: 4096, FreeMiB: 4096, SampledAtMillis: 1000},
		telemetry.Card{ID: "card-b", Node: "node-a", Form: "whole", SliceCount: 1, MemoryMiB: 4096, FreeMiB: 4096, SampledAtMillis: 5100},
	)
	sender.mu.Lock()
	sender.fail = false
	sender.mu.Unlock()
	summary, err := ctrl.Reconcile(ctx, 5200, client)
	if err != nil {
		t.Fatal(err)
	}
	if summary.Activations != 1 {
		t.Fatalf("summary=%+v", summary)
	}
	finalBooking := qOrFatal(t, queuePath).Bookings()[0]
	if finalBooking.State != "active" {
		t.Fatalf("final booking=%+v", finalBooking)
	}
	for _, msg := range outboxMessages(t, notificationPath) {
		if msg.Kind == "reservation_reminder" && msg.State != "cancelled" {
			t.Fatalf("late reminder was not cancelled: %+v", msg)
		}
	}
	sender.mu.Lock()
	for _, sent := range sender.sent {
		if sent.Kind == "reservation_reminder" {
			sender.mu.Unlock()
			t.Fatalf("late reminder was sent: %+v", sent)
		}
	}
	sender.mu.Unlock()
}

func TestAcquireWriterLocksRejectsSecondWriter(t *testing.T) {
	dir := t.TempDir()
	queuePath := filepath.Join(dir, "queue.json")
	outboxPath := filepath.Join(dir, "outbox.json")
	locks, err := acquireWriterLocks(queuePath, outboxPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := acquireWriterLocks(queuePath, outboxPath); err == nil {
		t.Fatal("second controller writer acquired the same locks")
	}
	releaseLocks(locks)
	again, err := acquireWriterLocks(queuePath, outboxPath)
	if err != nil {
		t.Fatalf("locks not released: %v", err)
	}
	releaseLocks(again)
}

func TestRunRejectsMissingRequiredFlags(t *testing.T) {
	err := run([]string{})
	if err == nil || !strings.Contains(err.Error(), "-admission-url") {
		t.Fatalf("err=%v", err)
	}
}
