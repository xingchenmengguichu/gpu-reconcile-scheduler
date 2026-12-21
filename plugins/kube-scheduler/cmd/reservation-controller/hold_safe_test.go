package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reservation"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/telemetry"
)

func TestControllerRespectHoldIntervalsPlansAroundHoldConflict(t *testing.T) {
	for _, tc := range []struct {
		name       string
		holdSafe   bool
		wantStart  int64
		wantHoldAt int64
	}{
		{name: "legacy default", holdSafe: false, wantStart: 8_000, wantHoldAt: 7_500},
		{name: "hold-safe enabled", holdSafe: true, wantStart: 8_500, wantHoldAt: 8_000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			snapshotPath := filepath.Join(dir, "snapshot.json")
			writeSnapshot(t, snapshotPath, telemetry.Card{
				ID: "card-a", Node: "node-a", Form: "whole", SliceCount: 1,
				MemoryMiB: 4096, FreeMiB: 4096, UsedMiB: 0, SampledAtMillis: 1000,
			})
			queuePath := filepath.Join(dir, "reservations.json")
			q, err := reservation.NewQueue(queuePath)
			if err != nil {
				t.Fatal(err)
			}
			if err := q.AddRequest(reservation.Request{
				ID: "r1",
				Pod: model.Pod{
					ID: "ns/r1", PodUID: "uid-r1", Slices: 1, MemoryMiB: 4096, DurationMillis: 6000,
				},
				EarliestStartMillis: 1000, DurationMillis: 6000, Contact: "user@example.invalid",
			}); err != nil {
				t.Fatal(err)
			}
			client := &fakeAdmissionClient{leases: []model.Lease{{
				ID: "busy", Placement: model.Placement{Node: "node-a", CardID: "card-a"},
				State: model.LeasePending, Slices: 1, MemoryMiB: 4096,
				StartMillis: 1000, ScheduledStartMillis: 1000, ScheduledEndMillis: 8000,
				Source: "other",
			}}}
			ctrl := &Controller{
				QueueFile: queuePath, NotificationFile: filepath.Join(dir, "notifications.json"),
				SnapshotPath:         snapshotPath,
				Gate:                 reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 10_000},
				Scorer:               scoring.Scorer{Weights: scoring.Weights{Gap: 1, Packing: 1}},
				HoldBeforeMillis:     500,
				ReminderLead:         1000,
				SearchHorizon:        100_000,
				Registry:             metrics.New(),
				KeepTerminal:         20,
				RespectHoldIntervals: tc.holdSafe,
			}
			if _, err := ctrl.Reconcile(context.Background(), 1000, client); err != nil {
				t.Fatal(err)
			}
			bookings := qOrFatal(t, queuePath).Bookings()
			if len(bookings) != 1 {
				t.Fatalf("bookings=%+v", bookings)
			}
			if bookings[0].StartMillis != tc.wantStart || bookings[0].HoldStartMillis != tc.wantHoldAt {
				t.Fatalf("booking=%+v, want start %d hold %d", bookings[0], tc.wantStart, tc.wantHoldAt)
			}
		})
	}
}

func TestControllerStrictHardEndPlannerPassThrough(t *testing.T) {
	for _, tc := range []struct {
		name       string
		strict     bool
		wantStart  int64
		wantBooked bool
	}{
		{name: "legacy default", strict: false, wantStart: 5_000, wantBooked: true},
		{name: "strict enabled", strict: true, wantBooked: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			snapshotPath := filepath.Join(dir, "snapshot.json")
			writeSnapshot(t, snapshotPath, telemetry.Card{
				ID: "card-a", Node: "node-a", Form: "whole", SliceCount: 1,
				MemoryMiB: 4096, FreeMiB: 4096, UsedMiB: 0, SampledAtMillis: 1000,
			})
			queuePath := filepath.Join(dir, "reservations.json")
			q, err := reservation.NewQueue(queuePath)
			if err != nil {
				t.Fatal(err)
			}
			if err := q.AddRequest(reservation.Request{
				ID: "r1",
				Pod: model.Pod{
					ID: "ns/r1", PodUID: "uid-r1", Slices: 1, MemoryMiB: 4096, DurationMillis: 1000,
				},
				EarliestStartMillis: 1000, DurationMillis: 1000, Contact: "user@example.invalid",
			}); err != nil {
				t.Fatal(err)
			}
			client := &fakeAdmissionClient{leases: []model.Lease{{
				ID: "active", Placement: model.Placement{Node: "node-a", CardID: "card-a"},
				State: model.LeaseActive, Slices: 1, MemoryMiB: 4096,
				StartMillis: 1000, ActivationMillis: 1000, HardEndMillis: 5000,
				Source: "other",
			}}}
			ctrl := &Controller{
				QueueFile: queuePath, NotificationFile: filepath.Join(dir, "notifications.json"),
				SnapshotPath:     snapshotPath,
				Gate:             reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 10_000},
				Scorer:           scoring.Scorer{Weights: scoring.Weights{Gap: 1, Packing: 1}},
				HoldBeforeMillis: 500, ReminderLead: 1000, SearchHorizon: 100_000,
				Registry: metrics.New(), KeepTerminal: 20,
				StrictHardEnd: tc.strict,
			}
			summary, err := ctrl.Reconcile(context.Background(), 1000, client)
			if err != nil {
				t.Fatal(err)
			}
			bookings := qOrFatal(t, queuePath).Bookings()
			if tc.wantBooked {
				if len(bookings) != 1 || bookings[0].StartMillis != tc.wantStart {
					t.Fatalf("bookings=%+v, want start %d", bookings, tc.wantStart)
				}
				return
			}
			if len(bookings) != 0 {
				t.Fatalf("strict hard end projected active lease free: %+v", bookings)
			}
			if summary.Events == 0 || len(qOrFatal(t, queuePath).Requests()) != 1 {
				t.Fatalf("strict hard end rejection summary=%+v requests=%+v", summary, qOrFatal(t, queuePath).Requests())
			}
		})
	}
}

func TestControllerStrictHardEndRejectsActivationAfterScheduledEnd(t *testing.T) {
	for _, tc := range []struct {
		name      string
		strict    bool
		atMillis  int64
		wantState string
	}{
		{name: "legacy default activates at end", strict: false, atMillis: 5000, wantState: "active"},
		{name: "strict activates before end", strict: true, atMillis: 4999, wantState: "active"},
		{name: "strict rejects at end", strict: true, atMillis: 5000, wantState: "planned"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			snapshotPath := filepath.Join(dir, "snapshot.json")
			writeSnapshot(t, snapshotPath, telemetry.Card{
				ID: "card-a", Node: "node-a", Form: "whole", SliceCount: 1,
				MemoryMiB: 4096, FreeMiB: 4096, UsedMiB: 0, SampledAtMillis: 1000,
			})
			queuePath := filepath.Join(dir, "reservations.json")
			q, err := reservation.NewQueue(queuePath)
			if err != nil {
				t.Fatal(err)
			}
			if err := q.AddRequest(reservation.Request{
				ID: "r1",
				Pod: model.Pod{
					ID: "ns/r1", PodUID: "uid-r1", Slices: 1, MemoryMiB: 4096, DurationMillis: 3000,
				},
				EarliestStartMillis: 2000, DurationMillis: 3000, Contact: "user@example.invalid",
			}); err != nil {
				t.Fatal(err)
			}
			client := &fakeAdmissionClient{}
			ctrl := &Controller{
				QueueFile: queuePath, NotificationFile: filepath.Join(dir, "notifications.json"),
				SnapshotPath:     snapshotPath,
				Gate:             reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 10_000},
				Scorer:           scoring.Scorer{Weights: scoring.Weights{Gap: 1, Packing: 1}},
				HoldBeforeMillis: 500, ReminderLead: 1000, SearchHorizon: 100_000,
				Registry: metrics.New(), KeepTerminal: 20,
				StrictHardEnd: tc.strict,
			}
			ctx := context.Background()
			for _, now := range []int64{1000, 1500} {
				if _, err := ctrl.Reconcile(ctx, now, client); err != nil {
					t.Fatalf("reconcile %d: %v", now, err)
				}
			}
			held := qOrFatal(t, queuePath).Bookings()[0]
			if held.State != "held" || held.LeaseID == "" {
				t.Fatalf("precondition held=%+v", held)
			}
			if _, err := ctrl.Reconcile(ctx, tc.atMillis, client); err != nil {
				t.Fatalf("reconcile %d: %v", tc.atMillis, err)
			}
			booking := qOrFatal(t, queuePath).Bookings()[0]
			if booking.State != tc.wantState {
				t.Fatalf("state=%q want %q booking=%+v", booking.State, tc.wantState, booking)
			}
			if tc.wantState != "planned" {
				return
			}
			if booking.LeaseID != "" || booking.ClaimName != "" || booking.ClaimUID != "" ||
				booking.PodName != "" || booking.PodUID != "" {
				t.Fatalf("rejected booking still bound: %+v", booking)
			}
			if len(qOrFatal(t, queuePath).Requests()) != 1 {
				t.Fatalf("rejected request was dropped: %+v", qOrFatal(t, queuePath).Requests())
			}
			leases, err := client.StatusLeases(ctx)
			if err != nil || len(leases) != 1 || leases[0].State == model.LeasePending || leases[0].State == model.LeaseActive {
				t.Fatalf("late activation lease=%+v err=%v", leases, err)
			}
			seenRejected := false
			for _, msg := range outboxMessages(t, ctrl.NotificationFile) {
				if msg.Kind == "reservation_rejected" && strings.Contains(msg.Body, "hard_end_before_activation") {
					seenRejected = true
					break
				}
			}
			if !seenRejected {
				t.Fatalf("missing rejection event: %+v", outboxMessages(t, ctrl.NotificationFile))
			}
		})
	}
}

func TestControllerStrictHardEndRejectsLateRuntimeActivation(t *testing.T) {
	for _, tc := range []struct {
		name      string
		strict    bool
		atMillis  int64
		wantState string
	}{
		{name: "legacy default activates", strict: false, atMillis: 5000, wantState: "active"},
		{name: "strict activates before end", strict: true, atMillis: 4999, wantState: "active"},
		{name: "strict rejects at end", strict: true, atMillis: 5000, wantState: "planned"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newRuntimeTestEnv(t, runtimeTestRequest())
			env.ctrl.StrictHardEnd = tc.strict
			ctx := context.Background()
			for _, now := range []int64{1000, 1500} {
				*env.now = now
				if _, err := env.ctrl.Reconcile(ctx, now, env.client); err != nil {
					t.Fatalf("reconcile %d: %v", now, err)
				}
			}
			held := qOrFatal(t, env.queuePath).Bookings()[0]
			if held.State != "held" || held.ClaimName == "" || len(env.claims.claims) != 1 {
				t.Fatalf("precondition held=%+v claims=%d", held, len(env.claims.claims))
			}
			*env.now = tc.atMillis
			if _, err := env.ctrl.Reconcile(ctx, tc.atMillis, env.client); err != nil {
				t.Fatalf("reconcile %d: %v", tc.atMillis, err)
			}
			booking := qOrFatal(t, env.queuePath).Bookings()[0]
			if booking.State != tc.wantState {
				t.Fatalf("state=%q want %q booking=%+v", booking.State, tc.wantState, booking)
			}
			if tc.wantState == "active" {
				if len(env.pods.pods) != 1 || len(env.claims.claims) != 1 {
					t.Fatalf("activation resources pods=%d claims=%d", len(env.pods.pods), len(env.claims.claims))
				}
				return
			}
			if booking.LeaseID != "" || booking.ClaimName != "" || booking.ClaimUID != "" ||
				booking.PodName != "" || booking.PodUID != "" {
				t.Fatalf("rejected runtime booking still bound: %+v", booking)
			}
			if len(env.pods.pods) != 0 || len(env.claims.claims) != 0 {
				t.Fatalf("late runtime activation leaked resources pods=%d claims=%d", len(env.pods.pods), len(env.claims.claims))
			}
			leases, err := env.client.StatusLeases(ctx)
			if err != nil || len(leases) != 1 || leases[0].State == model.LeasePending || leases[0].State == model.LeaseActive {
				t.Fatalf("late runtime lease=%+v err=%v", leases, err)
			}
			seenRejected := false
			for _, msg := range outboxMessages(t, env.notificationPath) {
				if msg.Kind == "reservation_rejected" && strings.Contains(msg.Body, "hard_end_before_activation") {
					seenRejected = true
					break
				}
			}
			if !seenRejected {
				t.Fatalf("missing rejection event: %+v", outboxMessages(t, env.notificationPath))
			}
		})
	}
}

func TestControllerStrictHardEndStopsActivePodAndWaitsForUnprepare(t *testing.T) {
	env := newRuntimeTestEnv(t, runtimeTestRequest())
	env.ctrl.StrictHardEnd = true
	booking := activeRuntimeBooking(t, env)
	ctx := context.Background()

	reconcileRuntimeEnv(t, env.ctrl, env, 5000)
	if len(env.pods.pods) != 0 {
		t.Fatalf("strict hard end did not stop active Pod: %+v", env.pods.pods)
	}
	reloaded := qOrFatal(t, env.queuePath).Bookings()[0]
	if reloaded.State != "active" || reloaded.LeaseID != booking.LeaseID || reloaded.ClaimUID != booking.ClaimUID ||
		reloaded.PodUID != booking.PodUID {
		t.Fatalf("active booking changed before unprepare: %+v", reloaded)
	}
	if len(env.claims.claims) != 1 {
		t.Fatalf("claim released before unprepare: %+v", env.claims.claims)
	}
	leases, err := env.client.StatusLeases(ctx)
	if err != nil || len(leases) != 1 || leases[0].ID != booking.LeaseID || leases[0].State != model.LeaseActive {
		t.Fatalf("active lease released before unprepare: %+v err=%v", leases, err)
	}
	metricsText := prometheusText(t, env.registry)
	if !strings.Contains(metricsText, `reservation_controller_errors_total{operation="await_unprepare"}`) {
		t.Fatalf("await_unprepare metric missing:\n%s", metricsText)
	}
	for _, msg := range outboxMessages(t, env.notificationPath) {
		if msg.Kind == "reservation_completed" || msg.Kind == "reservation_cancelled" {
			t.Fatalf("terminal event emitted before unprepare: %+v", msg)
		}
	}

	if _, err := env.client.CompleteWithRequestID(ctx, booking.LeaseID, "test-unprepare"); err != nil {
		t.Fatalf("complete lease: %v", err)
	}
	reconcileRuntimeEnv(t, env.ctrl, env, 5010)
	reloaded = qOrFatal(t, env.queuePath).Bookings()[0]
	if reloaded.State != "completed" {
		t.Fatalf("booking after unprepare=%+v, want completed", reloaded)
	}
	if len(env.claims.claims) != 0 || len(env.pods.pods) != 0 {
		t.Fatalf("resources after unprepare claims=%d pods=%d", len(env.claims.claims), len(env.pods.pods))
	}
	leases, err = env.client.StatusLeases(ctx)
	if err != nil || len(leases) != 1 || leases[0].State == model.LeaseActive || leases[0].State == model.LeasePending {
		t.Fatalf("lease after unprepare=%+v err=%v", leases, err)
	}
	seenCompleted := false
	for _, msg := range outboxMessages(t, env.notificationPath) {
		if msg.Kind == "reservation_completed" {
			seenCompleted = true
			break
		}
	}
	if !seenCompleted {
		t.Fatalf("missing completion event after unprepare: %+v", outboxMessages(t, env.notificationPath))
	}
}

func TestControllerDefaultHardEndLeavesActivePodRunning(t *testing.T) {
	env := newRuntimeTestEnv(t, runtimeTestRequest())
	booking := activeRuntimeBooking(t, env)
	reconcileRuntimeEnv(t, env.ctrl, env, 5000)
	if len(env.pods.pods) != 1 {
		t.Fatalf("default behavior stopped active Pod: %+v", env.pods.pods)
	}
	reloaded := qOrFatal(t, env.queuePath).Bookings()[0]
	if reloaded.State != "active" || reloaded.LeaseID != booking.LeaseID {
		t.Fatalf("default behavior changed active booking: %+v", reloaded)
	}
	leases, err := env.client.StatusLeases(context.Background())
	if err != nil || len(leases) != 1 || leases[0].State != model.LeaseActive {
		t.Fatalf("default behavior changed active lease: %+v err=%v", leases, err)
	}
	if len(env.claims.claims) != 1 {
		t.Fatalf("default behavior removed claim: %+v", env.claims.claims)
	}
}

func TestRunRecognizesHoldSafeAndStrictHardEndFlags(t *testing.T) {
	for _, args := range [][]string{
		{"-hold-safe-planning"},
		{"-strict-hard-end"},
		{"-hold-safe-planning", "-strict-hard-end"},
	} {
		err := run(args)
		if err == nil || !strings.Contains(err.Error(), "-admission-url") {
			t.Fatalf("run(%v) err=%v, want missing admission-url after flag parsing", args, err)
		}
	}
	for _, args := range [][]string{
		{"-hold-safe-planning=not-a-bool"},
		{"-strict-hard-end=not-a-bool"},
	} {
		err := run(args)
		if err == nil || !strings.Contains(err.Error(), "invalid boolean value") {
			t.Fatalf("run(%v) err=%v, want invalid boolean value", args, err)
		}
	}
}
