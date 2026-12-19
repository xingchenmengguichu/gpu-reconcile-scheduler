// Package flow runs one deterministic local closure scenario across the real
// packages: topology placement, admission leases, exact DRA device allocation,
// reservation estimation/holds/reminders, lifecycle actions, notifications, and
// the read-only console overview. It uses loopback HTTP, a fake clock, and
// synthetic devices; it is not a real-cluster or SMTP-delivery proof.
package flow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	admissionclient "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission/client"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/dra"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/extender"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/leaseagent"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/notify"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/placement"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reservation"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scheduling"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/topology"
)

// Result is the deterministic transcript of one flow run.
type Result struct {
	Lines []string
}

// WriteTo writes the transcript lines to w.
func (r Result) WriteTo(w io.Writer) (int64, error) {
	var total int64
	for _, line := range r.Lines {
		n, err := fmt.Fprintln(w, line)
		total += int64(n)
		if err != nil {
			return total, err
		}
	}
	return total, nil
}

type cardSource struct {
	mu    sync.RWMutex
	cards []model.Card
}

func (c *cardSource) Cards(int64) ([]model.Card, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return append([]model.Card(nil), c.cards...), nil
}

type captureSender struct {
	mu       sync.Mutex
	messages []notify.Message
}

func (s *captureSender) Send(_ context.Context, msg notify.Message) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.messages = append(s.messages, msg)
	return nil
}

func (s *captureSender) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.messages)
}

// Run executes the local closure scenario.
func Run(ctx context.Context) (Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	dir, err := os.MkdirTemp("", "gpu-flow-*")
	if err != nil {
		return Result{}, fmt.Errorf("flow: create temp dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	var lines []string
	add := func(format string, args ...any) {
		lines = append(lines, fmt.Sprintf(format, args...))
	}

	now := int64(1_000)
	cardA := model.Card{
		ID: "card-a", Node: "node-a", Form: model.FormWhole,
		SliceCount: 1, MemoryMiB: 4096, DeclaredFreeMiB: 4096,
		MeasuredFreeMiB: 4096, MeasuredAtMillis: now,
	}
	cardB := model.Card{
		ID: "card-b", Node: "node-a", Form: model.FormWhole,
		SliceCount: 1, MemoryMiB: 4096, DeclaredFreeMiB: 4096,
		MeasuredFreeMiB: 4096, MeasuredAtMillis: now,
	}
	cards := []model.Card{cardA, cardB}
	topoSpec := topology.Spec{
		Endpoints: []topology.Endpoint{
			{ID: "card-a", Node: "node-a", Switch: "sw-a", Rack: "rack-a", Domain: "domain-a"},
			{ID: "card-b", Node: "node-a", Switch: "sw-a", Rack: "rack-a", Domain: "domain-a"},
		},
		Links: []topology.Link{{A: "card-a", B: "card-b", Class: topology.LinkNVLink}},
	}
	topo, err := topology.New(topoSpec)
	if err != nil {
		return Result{}, fmt.Errorf("flow: topology: %w", err)
	}
	topoPath := filepath.Join(dir, "topology.json")
	topoData, err := json.Marshal(topoSpec)
	if err != nil {
		return Result{}, err
	}
	if err := os.WriteFile(topoPath, topoData, 0o600); err != nil {
		return Result{}, err
	}
	devices := []placement.Device{
		{PoolID: "node-a", DeviceID: "gpu-0", CardID: "card-a", Healthy: true},
		{PoolID: "node-a", DeviceID: "gpu-1", CardID: "card-b", Healthy: true},
	}

	gate := reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 3_600_000}
	scorer := scoring.Scorer{Weights: scoring.Weights{Interference: 1, Gap: 1, Packing: 0.5}}
	checker := feasibility.Checker{}

	// Real admission service over loopback HTTP with a journal store.
	store, err := lease.OpenStore(filepath.Join(dir, "leases.json"))
	if err != nil {
		return Result{}, fmt.Errorf("flow: open lease store: %w", err)
	}
	source := &cardSource{cards: cards}
	handler, err := admission.NewHandler(admission.Config{
		Store: store, Gate: gate, Checker: checker, Cards: source,
		Devices: admission.StaticDeviceSource{
			{PoolID: "node-a", DeviceID: "gpu-0", CardID: "card-a"},
			{PoolID: "node-a", DeviceID: "gpu-1", CardID: "card-b"},
		},
		Now: func() int64 { return now },
	})
	if err != nil {
		return Result{}, fmt.Errorf("flow: admission handler: %w", err)
	}
	admissionServer := httptest.NewServer(handler.Mux())
	defer admissionServer.Close()
	client, err := admissionclient.New(admissionServer.URL, "")
	if err != nil {
		return Result{}, fmt.Errorf("flow: admission client: %w", err)
	}

	// Placement decision via topology constraint, gate, feasibility, and score.
	planner := placement.Planner{
		Gate: gate, Checker: checker,
		Policy:   scheduling.Policy{Base: scorer},
		Topology: topo, Constraint: topology.Constraint{Node: "node-a"},
	}
	immediatePod := model.Pod{
		ID: "ns/immediate", PodUID: "uid-immediate", Slices: 1, MemoryMiB: 4096,
		DurationMillis: 5_000, Tenant: "tenant-a",
	}
	decision, err := planner.Decide(now, immediatePod, cards, nil, devices)
	if err != nil {
		return Result{}, fmt.Errorf("flow: placement: %w", err)
	}
	if decision.Placement.CardID == "" || decision.DeviceID == "" {
		return Result{}, errors.New("flow: placement returned no exact device")
	}
	add("flow step=placement card=%s device=%s pool=%s score=%.2f",
		decision.Placement.CardID, decision.DeviceID, decision.PoolID, decision.Score)

	// Reservation queue with estimated starts, reminders, and pre-start holds.
	qPath := filepath.Join(dir, "reservations.json")
	queue, err := reservation.NewQueue(qPath)
	if err != nil {
		return Result{}, err
	}
	if err := queue.AddRequest(reservation.Request{
		ID: "immediate", Pod: immediatePod, EarliestStartMillis: now, DurationMillis: 5_000,
		Contact: "immediate@example.invalid",
	}); err != nil {
		return Result{}, err
	}
	futurePod := model.Pod{
		ID: "ns/future", PodUID: "uid-future", Slices: 1, MemoryMiB: 4096,
		DurationMillis: 4_000, Tenant: "tenant-a",
	}
	if err := queue.AddRequest(reservation.Request{
		ID: "future", Pod: futurePod, EarliestStartMillis: now + 10_000, DurationMillis: 4_000,
		Contact: "future@example.invalid",
	}); err != nil {
		return Result{}, err
	}
	resOpts := reservation.Options{
		NowMillis: now, HoldBeforeMillis: 500, SearchHorizonMillis: 100_000,
		Gate: gate, Checker: checker, Scorer: scorer,
		Topology: topo, Inventory: cards, Devices: devices,
	}
	_, events := queue.Replan(resOpts)
	// The placement planner must agree with the queue's card/device plan.
	if _, err := planner.Decide(now, immediatePod, cards, nil, devices); err != nil {
		return Result{}, err
	}

	outboxPath := filepath.Join(dir, "notifications.json")
	sender := &captureSender{}
	outbox, err := notify.NewOutbox(outboxPath, sender)
	if err != nil {
		return Result{}, err
	}
	enqueueEvents := func(events []reservation.Event) error {
		for _, event := range events {
			if msg, ok := notify.ReservationEventMessage(event); ok {
				if _, err := outbox.Enqueue(msg); err != nil {
					return err
				}
			}
		}
		delivered, _ := outbox.Flush(ctx)
		if delivered > 0 {
			add("flow step=notify kind=%s delivered=%d", eventKindSummary(events), delivered)
		}
		return nil
	}
	if err := enqueueEvents(events); err != nil {
		return Result{}, err
	}
	for _, booking := range queue.Bookings() {
		add("flow step=reservation request=%s card=%s device=%s start=%d end=%d lead=%d wait=%d gap=%d hold=%d",
			booking.RequestID, booking.Placement.CardID, booking.DeviceID, booking.StartMillis, booking.EndMillis,
			booking.RequestedLeadMillis, booking.ScheduledWaitMillis, booking.IdleGapMillis, booking.HoldStartMillis)
	}

	// Hold the immediate booking at t=1000, then activate at t=1100.
	holdEvents := queue.HoldDue(ctx, now, client)
	if err := enqueueEvents(holdEvents); err != nil {
		return Result{}, err
	}
	immediate := findBooking(queue.Bookings(), "immediate")
	if immediate.State != "held" || immediate.LeaseID == "" {
		return Result{}, fmt.Errorf("flow: immediate booking not held: %+v", immediate)
	}
	if immediate.Placement.CardID != decision.Placement.CardID || immediate.DeviceID != decision.DeviceID {
		return Result{}, fmt.Errorf("flow: placement/booking mismatch: placement=%s/%s booking=%s/%s",
			decision.Placement.CardID, decision.DeviceID, immediate.Placement.CardID, immediate.DeviceID)
	}
	now = 1_100
	activated, err := client.ActivateLeaseWithRequestID(ctx, immediate.LeaseID, "flow-activate-immediate")
	if err != nil {
		return Result{}, fmt.Errorf("flow: activate immediate: %w", err)
	}
	if activated.State != model.LeaseActive || activated.DeviceID != "node-a/gpu-0" {
		return Result{}, fmt.Errorf("flow: unexpected immediate lease: %+v", activated)
	}
	queue.SetState("immediate", "active")
	add("flow step=lease lease=%s state=%s pod_uid=%s device=%s", immediate.LeaseID, activated.State, activated.PodUID, activated.DeviceID)

	// Exact DRA allocation for the same device identity.
	allocator, err := dra.New([]dra.Pool{{
		ID: "node-a", Node: "node-a", Generation: 1,
		Devices: []dra.Device{
			{ID: "gpu-0", Healthy: true, Card: cardA},
			{ID: "gpu-1", Healthy: true, Card: cardB},
		},
	}}, nil)
	if err != nil {
		return Result{}, err
	}
	claimed, err := allocator.Allocate(dra.Claim{
		UID: "claim-immediate", PodUID: "uid-immediate", Node: "node-a",
		Slices: 1, MemoryMiB: 4096, DeviceID: "gpu-0", PoolID: "node-a", Generation: 1,
	}, now)
	if err != nil {
		return Result{}, fmt.Errorf("flow: allocate DRA device: %w", err)
	}
	if claimed.DeviceID != "gpu-0" || claimed.State != dra.ClaimAllocated {
		return Result{}, fmt.Errorf("flow: DRA allocation = %+v", claimed)
	}
	add("flow step=device allocator=dra claim=%s device=%s generation=%d", claimed.UID, claimed.DeviceID, claimed.Generation)

	// Lifecycle: heartbeat at t=2000, complete at t=3000.
	agent, err := leaseagent.New(leaseagent.Policy{HeartbeatIntervalMillis: 500, MissingGraceMillis: 5_000})
	if err != nil {
		return Result{}, err
	}
	runAction := func(at int64, uid string, phase leaseagent.PodPhase) (leaseagent.Action, error) {
		now = at
		leases, err := client.StatusLeases(ctx)
		if err != nil {
			return leaseagent.Action{}, err
		}
		actions := agent.Plan(at, leases, []leaseagent.PodObservation{{Namespace: "ns", Name: strings.TrimPrefix(uid, "uid-"), UID: uid, Phase: phase}})
		if len(actions) == 0 {
			return leaseagent.Action{}, fmt.Errorf("flow: no lifecycle action for %s at %d (%s)", uid, at, phase)
		}
		action := actions[0]
		var actionErr error
		switch action.Kind {
		case leaseagent.ActionHeartbeat:
			_, actionErr = client.HeartbeatLeaseWithRequestID(ctx, action.LeaseID, action.RequestID)
		case leaseagent.ActionComplete:
			_, actionErr = client.CompleteLeaseWithRequestID(ctx, action.LeaseID, action.RequestID)
		case leaseagent.ActionAbort:
			_, actionErr = client.AbortLeaseWithRequestID(ctx, action.LeaseID, action.RequestID)
		}
		agent.Resolve(at, action, actionErr)
		if actionErr != nil {
			return action, actionErr
		}
		add("flow step=lifecycle action=%s lease=%s at=%d", action.Kind, action.LeaseID, at)
		return action, nil
	}
	if _, err := runAction(2_000, "uid-immediate", leaseagent.PodRunning); err != nil {
		return Result{}, fmt.Errorf("flow: immediate heartbeat: %w", err)
	}
	if _, err := runAction(3_000, "uid-immediate", leaseagent.PodSucceeded); err != nil {
		return Result{}, fmt.Errorf("flow: immediate complete: %w", err)
	}
	queue.SetState("immediate", "completed")
	_, _ = allocator.Release("claim-immediate")
	released, err := client.StatusLeases(ctx)
	if err != nil {
		return Result{}, err
	}
	if stateOf(released, immediate.LeaseID) != model.LeaseReleased {
		return Result{}, fmt.Errorf("flow: immediate lease not released: %+v", released)
	}

	// Reminder at t=10000 for the future booking, then hold at t=10500.
	now = 10_000
	future := findBooking(queue.Bookings(), "future")
	reminder, ok := notify.ReservationReminderMessage(future, 1_000)
	if !ok {
		return Result{}, errors.New("flow: future reminder not generated")
	}
	if _, err := outbox.Enqueue(reminder); err != nil {
		return Result{}, err
	}
	if delivered, _ := outbox.Flush(ctx); delivered == 0 {
		return Result{}, errors.New("flow: reminder was not delivered to local sender")
	}
	add("flow step=reminder request=future lead_ms=1000 at=%d", now)

	now = 10_500
	holdEvents = queue.HoldDue(ctx, now, client)
	if err := enqueueEvents(holdEvents); err != nil {
		return Result{}, err
	}
	future = findBooking(queue.Bookings(), "future")
	if future.State != "held" || future.LeaseID == "" {
		return Result{}, fmt.Errorf("flow: future booking not held: %+v", future)
	}
	if future.RequestedLeadMillis != 10_000 || future.ScheduledWaitMillis != 0 || future.WaitMillis != 0 || future.IdleGapMillis != 0 {
		return Result{}, fmt.Errorf("flow: future timing = %+v", future)
	}
	add("flow step=hold request=future lease=%s state=held at=%d", future.LeaseID, now)
	now = 11_000
	activatedFuture, err := client.ActivateLeaseWithRequestID(ctx, future.LeaseID, "flow-activate-future")
	if err != nil {
		return Result{}, fmt.Errorf("flow: activate future: %w", err)
	}
	if activatedFuture.State != model.LeaseActive || activatedFuture.ScheduledStartMillis != 11_000 ||
		activatedFuture.ScheduledEndMillis != 15_000 || activatedFuture.Source != "reservation" {
		return Result{}, fmt.Errorf("flow: future lease window = %+v", activatedFuture)
	}
	queue.SetState("future", "active")
	futureClaim, err := allocator.Allocate(dra.Claim{
		UID: "claim-future", PodUID: "uid-future", Node: "node-a",
		Slices: 1, MemoryMiB: 4096, DeviceID: "gpu-0", PoolID: "node-a", Generation: 1,
	}, now)
	if err != nil {
		return Result{}, fmt.Errorf("flow: allocate future DRA device: %w", err)
	}
	if futureClaim.DeviceID != "gpu-0" || futureClaim.State != dra.ClaimAllocated {
		return Result{}, fmt.Errorf("flow: future DRA allocation = %+v", futureClaim)
	}
	if _, err := runAction(12_000, "uid-future", leaseagent.PodRunning); err != nil {
		return Result{}, fmt.Errorf("flow: future heartbeat: %w", err)
	}

	// Read-only console overview sees the same lease, booking, and outbox state.
	now = 12_500
	extHandler := extender.NewHandler(gate, nil)
	extHandler.ConfigureFlow(&extender.FlowConfig{
		Leases: client, ReservationFile: qPath, NotificationFile: outboxPath, TopologyFile: topoPath,
		Cards: cards,
	})
	panel := httptest.NewServer(extHandler.AdminMux("flow-token"))
	defer panel.Close()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, panel.URL+"/admin/overview", nil)
	if err != nil {
		return Result{}, err
	}
	req.Header.Set("Authorization", "Bearer flow-token")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return Result{}, fmt.Errorf("flow: panel request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return Result{}, fmt.Errorf("flow: panel status %d: %s", resp.StatusCode, string(body))
	}
	var panelResp struct {
		Flow *struct {
			State     string `json:"state"`
			LastError string `json:"last_error"`
			Counts    struct {
				Cards         int `json:"cards"`
				Leases        int `json:"leases"`
				ActiveLeases  int `json:"active_leases"`
				Reservations  int `json:"reservations"`
				Notifications int `json:"notifications"`
			} `json:"counts"`
			Leases []struct {
				ID       string `json:"id"`
				DeviceID string `json:"device_id"`
				State    string `json:"state"`
			} `json:"leases"`
		} `json:"flow"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&panelResp); err != nil {
		return Result{}, fmt.Errorf("flow: decode panel: %w", err)
	}
	if panelResp.Flow == nil || panelResp.Flow.State != "ok" {
		return Result{}, fmt.Errorf("flow: panel flow = %+v", panelResp.Flow)
	}
	if panelResp.Flow.Counts.Leases < 2 || panelResp.Flow.Counts.ActiveLeases < 1 ||
		panelResp.Flow.Counts.Reservations != 2 || panelResp.Flow.Counts.Notifications < 2 {
		return Result{}, fmt.Errorf("flow: panel counts = %+v", panelResp.Flow.Counts)
	}
	matchedDevice := false
	for _, lease := range panelResp.Flow.Leases {
		if lease.ID == future.LeaseID && lease.DeviceID == "node-a/gpu-0" && lease.State == string(model.LeaseActive) {
			matchedDevice = true
		}
	}
	if !matchedDevice {
		return Result{}, fmt.Errorf("flow: panel did not show future lease/device: %+v", panelResp.Flow.Leases)
	}
	add("flow step=panel leases=%d active=%d reservations=%d notifications=%d",
		panelResp.Flow.Counts.Leases, panelResp.Flow.Counts.ActiveLeases,
		panelResp.Flow.Counts.Reservations, panelResp.Flow.Counts.Notifications)

	// Complete the future job and confirm terminal state.
	if _, err := runAction(13_000, "uid-future", leaseagent.PodSucceeded); err != nil {
		return Result{}, fmt.Errorf("flow: future complete: %w", err)
	}
	queue.SetState("future", "completed")
	_, _ = allocator.Release("claim-future")
	finalLeases, err := client.StatusLeases(ctx)
	if err != nil {
		return Result{}, err
	}
	if stateOf(finalLeases, future.LeaseID) != model.LeaseReleased {
		return Result{}, fmt.Errorf("flow: future lease not released: %+v", finalLeases)
	}
	if violations := allocator.Validate(); len(violations) != 0 {
		return Result{}, fmt.Errorf("flow: allocator invariants violated: %v", violations)
	}
	if sender.count() < 3 {
		return Result{}, fmt.Errorf("flow: only %d local notifications delivered", sender.count())
	}
	add("flow step=final leases=%d state=ok notifications=%d", len(finalLeases), sender.count())
	add("flow ok")
	return Result{Lines: lines}, nil
}

func findBooking(bookings []reservation.Booking, id string) reservation.Booking {
	for _, booking := range bookings {
		if booking.RequestID == id {
			return booking
		}
	}
	return reservation.Booking{}
}

func stateOf(leases []model.Lease, id string) model.LeaseState {
	for _, lease := range leases {
		if lease.ID == id {
			return lease.State
		}
	}
	return ""
}

func eventKindSummary(events []reservation.Event) string {
	if len(events) == 0 {
		return "none"
	}
	set := make(map[string]struct{})
	for _, event := range events {
		set[string(event.Kind)] = struct{}{}
	}
	out := make([]string, 0, len(set))
	for kind := range set {
		out = append(out, kind)
	}
	// Deterministic order for the transcript.
	for i := 0; i < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			if out[j] < out[i] {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return strings.Join(out, ",")
}
