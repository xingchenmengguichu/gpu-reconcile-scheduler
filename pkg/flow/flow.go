// Package flow runs one deterministic local closure scenario across the real
// packages: multi-node topology placement with link ranking, admission leases,
// exact DRA device allocation, reservation estimation/holds/reminders,
// stale/gap replan and backfill baseline, lifecycle actions, loopback SMTP
// notifications, and the read-only console overview. It uses loopback HTTP, a
// fake clock, and synthetic devices; it is not a real-cluster proof.
package flow

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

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

// Options configures optional local flow scenarios. The zero value keeps the
// default closure scenario and its transcript unchanged.
type Options struct {
	// TwoPhaseEviction appends the opt-in local two-phase eviction adapter
	// scenario. It drives pkg/preempt against the in-memory executor and a
	// temporary snapshot file; it is not a cluster controller.
	TwoPhaseEviction bool
}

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

type failingReserveClient struct {
	failed bool
}

func (f *failingReserveClient) Reserve(context.Context, admission.AdmitRequest) (admission.LeaseResponse, error) {
	if !f.failed {
		f.failed = true
		return admission.LeaseResponse{}, errors.New("admission conflict")
	}
	return admission.LeaseResponse{}, errors.New("unexpected second reserve")
}

type loopbackSMTP struct {
	listener net.Listener
	wg       sync.WaitGroup
	mu       sync.Mutex
	messages []string
}

func startLoopbackSMTP() (*loopbackSMTP, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	s := &loopbackSMTP{listener: ln}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			s.wg.Add(1)
			go func() {
				defer s.wg.Done()
				s.serve(conn)
			}()
		}
	}()
	return s, nil
}

func (s *loopbackSMTP) serve(conn net.Conn) {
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
				s.mu.Lock()
				s.messages = append(s.messages, data.String())
				s.mu.Unlock()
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
}

func (s *loopbackSMTP) Addr() string { return s.listener.Addr().String() }

func (s *loopbackSMTP) Count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.messages)
}

func (s *loopbackSMTP) Close() {
	_ = s.listener.Close()
	s.wg.Wait()
}

// Run executes the default local closure scenario.
func Run(ctx context.Context) (Result, error) {
	return RunWithOptions(ctx, Options{})
}

// RunWithOptions executes the local closure scenario plus any explicitly
// enabled opt-in scenarios. Default Options produce byte-identical output to
// Run.
func RunWithOptions(ctx context.Context, opts Options) (Result, error) {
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
	cardC := model.Card{
		ID: "card-c", Node: "node-b", Form: model.FormWhole,
		SliceCount: 1, MemoryMiB: 4096, DeclaredFreeMiB: 4096,
		MeasuredFreeMiB: 4096, MeasuredAtMillis: now,
	}
	cardD := model.Card{
		ID: "card-d", Node: "node-b", Form: model.FormWhole,
		SliceCount: 1, MemoryMiB: 4096, DeclaredFreeMiB: 4096,
		MeasuredFreeMiB: 4096, MeasuredAtMillis: now,
	}
	cards := []model.Card{cardA, cardB, cardC, cardD}
	topoSpec := topology.Spec{
		Endpoints: []topology.Endpoint{
			{ID: "card-a", Node: "node-a", Switch: "sw-a", Rack: "rack-a", Domain: "domain-a"},
			{ID: "card-b", Node: "node-a", Switch: "sw-a", Rack: "rack-a", Domain: "domain-a"},
			{ID: "card-c", Node: "node-b", Switch: "sw-b", Rack: "rack-a", Domain: "domain-a"},
			{ID: "card-d", Node: "node-b", Switch: "sw-b", Rack: "rack-a", Domain: "domain-a"},
		},
		Links: []topology.Link{
			{A: "card-a", B: "card-b", Class: topology.LinkPCIe},
			{A: "card-c", B: "card-d", Class: topology.LinkNVLink},
		},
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
		{PoolID: "node-b", DeviceID: "gpu-2", CardID: "card-c", Healthy: true},
		{PoolID: "node-b", DeviceID: "gpu-3", CardID: "card-d", Healthy: true},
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
			{PoolID: "node-b", DeviceID: "gpu-2", CardID: "card-c"},
			{PoolID: "node-b", DeviceID: "gpu-3", CardID: "card-d"},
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

	// Placement decision across two nodes: without a link signal the card-ID
	// tie-break picks card-a; explicit NVLink bandwidth ranking to peer card-d
	// moves the decision to node-b/card-c. The baseline call proves the link
	// ranking actually changes placement.
	baselinePlanner := placement.Planner{
		Gate: gate, Checker: checker, Policy: scheduling.Policy{Base: scorer},
		Topology: topo,
	}
	planner := placement.Planner{
		Gate: gate, Checker: checker, Policy: scheduling.Policy{Base: scorer},
		Topology: topo, Peers: []string{"card-d"},
		LinkWeights: topology.Weights{Bandwidth: 1}, LinkWeight: 1,
	}
	immediatePod := model.Pod{
		ID: "ns/immediate", PodUID: "uid-immediate", Slices: 1, MemoryMiB: 4096,
		DurationMillis: 5_000, Tenant: "tenant-a",
	}
	baselinePlan, err := baselinePlanner.Decide(now, immediatePod, cards, nil, devices)
	if err != nil {
		return Result{}, fmt.Errorf("flow: baseline placement: %w", err)
	}
	decision, err := planner.Decide(now, immediatePod, cards, nil, devices)
	if err != nil {
		return Result{}, fmt.Errorf("flow: placement: %w", err)
	}
	if decision.Placement.CardID != "card-c" || decision.DeviceID != "gpu-2" || decision.PoolID != "node-b" {
		return Result{}, fmt.Errorf("flow: link ranking did not choose node-b/card-c/gpu-2: %+v", decision)
	}
	if baselinePlan.Placement.CardID == decision.Placement.CardID {
		return Result{}, fmt.Errorf("flow: baseline and link-ranked placements are identical: %+v", decision)
	}
	add("flow step=placement baseline_card=%s card=%s device=%s pool=%s link_score=%d score=%.2f",
		baselinePlan.Placement.CardID, decision.Placement.CardID, decision.DeviceID, decision.PoolID,
		decision.TopologyScore, decision.Score)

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
		Topology: topo, TopologyPeers: []string{"card-d"},
		LinkWeights: topology.Weights{Bandwidth: 1}, LinkWeight: 1,
		Inventory: cards, Devices: devices,
	}
	_, events := queue.Replan(resOpts)
	// The placement planner must agree with the queue's card/device plan.
	if _, err := planner.Decide(now, immediatePod, cards, nil, devices); err != nil {
		return Result{}, err
	}

	outboxPath := filepath.Join(dir, "notifications.json")
	smtpSink, err := startLoopbackSMTP()
	if err != nil {
		return Result{}, fmt.Errorf("flow: start loopback SMTP: %w", err)
	}
	defer smtpSink.Close()
	sender, err := notify.BuildSMTPSender(notify.SMTPOptions{
		Addr: smtpSink.Addr(), Host: "127.0.0.1", From: "gpu@example.invalid",
		RequireTLS: false, Timeout: 3 * time.Second,
	})
	if err != nil {
		return Result{}, fmt.Errorf("flow: build SMTP sender: %w", err)
	}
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
	if activated.State != model.LeaseActive || activated.DeviceID != "node-b/gpu-2" || activated.Placement.CardID != "card-c" {
		return Result{}, fmt.Errorf("flow: unexpected immediate lease: %+v", activated)
	}
	queue.SetState("immediate", "active")
	add("flow step=lease lease=%s state=%s pod_uid=%s device=%s", immediate.LeaseID, activated.State, activated.PodUID, activated.DeviceID)

	// Exact DRA allocation for the same device identity.
	allocator, err := dra.New([]dra.Pool{
		{
			ID: "node-a", Node: "node-a", Generation: 1,
			Devices: []dra.Device{
				{ID: "gpu-0", Healthy: true, Card: cardA},
				{ID: "gpu-1", Healthy: true, Card: cardB},
			},
		},
		{
			ID: "node-b", Node: "node-b", Generation: 1,
			Devices: []dra.Device{
				{ID: "gpu-2", Healthy: true, Card: cardC},
				{ID: "gpu-3", Healthy: true, Card: cardD},
			},
		},
	}, nil)
	if err != nil {
		return Result{}, err
	}
	claimed, err := allocator.Allocate(dra.Claim{
		UID: "claim-immediate", PodUID: "uid-immediate", Node: "node-b",
		Slices: 1, MemoryMiB: 4096, DeviceID: "gpu-2", PoolID: "node-b", Generation: 1,
	}, now)
	if err != nil {
		return Result{}, fmt.Errorf("flow: allocate DRA device: %w", err)
	}
	if claimed.DeviceID != "gpu-2" || claimed.State != dra.ClaimAllocated {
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
		UID: "claim-future", PodUID: "uid-future", Node: "node-b",
		Slices: 1, MemoryMiB: 4096, DeviceID: "gpu-2", PoolID: "node-b", Generation: 1,
	}, now)
	if err != nil {
		return Result{}, fmt.Errorf("flow: allocate future DRA device: %w", err)
	}
	if futureClaim.DeviceID != "gpu-2" || futureClaim.State != dra.ClaimAllocated {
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
			Truncated struct {
				Cards         bool `json:"cards"`
				Leases        bool `json:"leases"`
				Reservations  bool `json:"reservations"`
				Notifications bool `json:"notifications"`
			} `json:"truncated"`
			Leases []struct {
				ID       string `json:"id"`
				DeviceID string `json:"device_id"`
				State    string `json:"state"`
			} `json:"leases"`
			Reservations []struct {
				RequestID           string `json:"request_id"`
				WaitMillis          int64  `json:"wait_millis"`
				ScheduledWaitMillis int64  `json:"scheduled_wait_millis"`
				State               string `json:"state"`
			} `json:"reservations"`
		} `json:"flow"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&panelResp); err != nil {
		return Result{}, fmt.Errorf("flow: decode panel: %w", err)
	}
	if panelResp.Flow == nil || panelResp.Flow.State != "ok" {
		return Result{}, fmt.Errorf("flow: panel flow = %+v", panelResp.Flow)
	}
	if panelResp.Flow.Counts.Cards != 4 || panelResp.Flow.Counts.Leases != 2 ||
		panelResp.Flow.Counts.ActiveLeases != 1 || panelResp.Flow.Counts.Reservations != 2 ||
		panelResp.Flow.Counts.Notifications != 5 {
		return Result{}, fmt.Errorf("flow: panel counts = %+v", panelResp.Flow.Counts)
	}
	if panelResp.Flow.Truncated.Cards || panelResp.Flow.Truncated.Leases ||
		panelResp.Flow.Truncated.Reservations || panelResp.Flow.Truncated.Notifications {
		return Result{}, fmt.Errorf("flow: panel unexpectedly truncated: %+v", panelResp.Flow.Truncated)
	}
	matchedDevice := false
	for _, lease := range panelResp.Flow.Leases {
		if lease.ID == future.LeaseID && lease.DeviceID == "node-b/gpu-2" && lease.State == string(model.LeaseActive) {
			matchedDevice = true
		}
	}
	if !matchedDevice {
		return Result{}, fmt.Errorf("flow: panel did not show future lease/device: %+v", panelResp.Flow.Leases)
	}
	matchedFutureTiming := false
	for _, item := range panelResp.Flow.Reservations {
		if item.RequestID == "future" {
			if item.State != "active" || item.WaitMillis != 0 || item.ScheduledWaitMillis != 0 {
				return Result{}, fmt.Errorf("flow: panel future reservation timing = %+v", item)
			}
			matchedFutureTiming = true
		}
	}
	if !matchedFutureTiming {
		return Result{}, fmt.Errorf("flow: panel missing future reservation: %+v", panelResp.Flow.Reservations)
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

	// Deterministic no-backfill baseline vs backfill on a card with a future
	// locked commitment. The short request fits in the idle gap only with
	// backfill.
	backfillCard := model.Card{
		ID: "card-a", Node: "node-a", Form: model.FormWhole,
		SliceCount: 1, MemoryMiB: 4096, DeclaredFreeMiB: 4096,
		MeasuredFreeMiB: 4096, MeasuredAtMillis: now,
	}
	backfillRequest := reservation.Request{
		ID: "backfill", Pod: model.Pod{ID: "ns/backfill", Slices: 1, MemoryMiB: 4096, DurationMillis: 900},
		EarliestStartMillis: now, DurationMillis: 900,
	}
	backfillOpts := reservation.Options{
		NowMillis: now, HoldBeforeMillis: 500, SearchHorizonMillis: 100_000,
		Gate: gate, Checker: checker, Scorer: scorer,
		Inventory: []model.Card{backfillCard},
		Commitments: []reservation.Commitment{{
			ID: "locked", CardID: "card-a", StartMillis: now + 1_000, EndMillis: now + 20_000,
			Slices: 1, MemoryMiB: 4096,
		}},
	}
	filled, fillErrs := reservation.Plan([]reservation.Request{backfillRequest}, backfillOpts)
	if len(fillErrs) != 0 || len(filled) != 1 {
		return Result{}, fmt.Errorf("flow: backfill planning failed: %v", fillErrs)
	}
	baselineOpts := backfillOpts
	baselineOpts.DisableBackfill = true
	baseline, baseErrs := reservation.Plan([]reservation.Request{backfillRequest}, baselineOpts)
	if len(baseErrs) != 0 || len(baseline) != 1 {
		return Result{}, fmt.Errorf("flow: baseline planning failed: %v", baseErrs)
	}
	if filled[0].StartMillis != now || filled[0].WaitMillis != 0 || filled[0].IdleGapMillis != 900 ||
		baseline[0].StartMillis != now+20_000 || baseline[0].WaitMillis != 20_000 || baseline[0].IdleGapMillis != 0 {
		return Result{}, fmt.Errorf("flow: backfill baseline mismatch: filled=%+v baseline=%+v", filled[0], baseline[0])
	}
	add("flow step=backfill baseline_wait_ms=%d baseline_idle_gap_ms=%d backfill_wait_ms=%d backfill_idle_gap_ms=%d wait_saved_ms=%d idle_gap_used_ms=%d",
		baseline[0].WaitMillis, baseline[0].IdleGapMillis, filled[0].WaitMillis, filled[0].IdleGapMillis,
		baseline[0].WaitMillis-filled[0].WaitMillis, filled[0].IdleGapMillis)

	// Stale telemetry rejection and hold failure auto-replan on a separate
	// queue: the request starts on the link-ranked card-c, then card-c becomes
	// stale and the first hold fails, so HoldDueAndReplan moves it to card-a.
	anomalyPath := filepath.Join(dir, "anomaly-reservations.json")
	anomalyQueue, err := reservation.NewQueue(anomalyPath)
	if err != nil {
		return Result{}, err
	}
	stalePod := model.Pod{
		ID: "ns/stale", PodUID: "uid-stale", Slices: 1, MemoryMiB: 4096,
		DurationMillis: 1_000, Tenant: "tenant-a",
	}
	if err := anomalyQueue.AddRequest(reservation.Request{
		ID: "stale", Pod: stalePod, EarliestStartMillis: now + 1_000, DurationMillis: 1_000,
	}); err != nil {
		return Result{}, err
	}
	anomalyCards := append([]model.Card(nil), cards...)
	anomalyOpts := reservation.Options{
		NowMillis: now, HoldBeforeMillis: 500, SearchHorizonMillis: 100_000,
		Gate: gate, Checker: checker, Scorer: scorer,
		Topology: topo, TopologyPeers: []string{"card-d"},
		LinkWeights: topology.Weights{Bandwidth: 1}, LinkWeight: 1,
		Inventory: anomalyCards, Devices: devices,
	}
	anomalyBookings, _ := anomalyQueue.Replan(anomalyOpts)
	if len(anomalyBookings) != 1 || anomalyBookings[0].Placement.CardID != "card-c" {
		return Result{}, fmt.Errorf("flow: anomaly initial booking = %+v", anomalyBookings)
	}
	staleNow := now + 500
	staleCards := append([]model.Card(nil), cards...)
	for i := range staleCards {
		if staleCards[i].ID == "card-c" {
			staleCards[i].Stale = true
		}
	}
	stalePlan, err := planner.Decide(staleNow, stalePod, staleCards, nil, devices)
	if err != nil {
		return Result{}, fmt.Errorf("flow: stale placement: %w", err)
	}
	if stalePlan.Placement.CardID != "card-a" || !strings.Contains(stalePlan.Rejected["card-c"], "gate:") {
		return Result{}, fmt.Errorf("flow: stale rejection/replan = card %s rejected %+v", stalePlan.Placement.CardID, stalePlan.Rejected)
	}
	replanOpts := anomalyOpts
	replanOpts.NowMillis = staleNow
	replanOpts.Inventory = staleCards
	replanOpts.Leases = nil
	failClient := &failingReserveClient{}
	holdFailureEvents, err := anomalyQueue.HoldDueAndReplan(ctx, staleNow, failClient, replanOpts)
	if err != nil {
		return Result{}, err
	}
	sawHoldFail, sawChanged := false, false
	for _, event := range holdFailureEvents {
		if event.Kind == reservation.EventHoldFail {
			sawHoldFail = true
		}
		if event.Kind == reservation.EventChanged {
			sawChanged = true
		}
	}
	if !sawHoldFail || !sawChanged {
		return Result{}, fmt.Errorf("flow: hold failure events = %+v", holdFailureEvents)
	}
	replanned := findBooking(anomalyQueue.Bookings(), "stale")
	if replanned.Placement.CardID != "card-a" || replanned.State != "planned" {
		return Result{}, fmt.Errorf("flow: hold failure replan booking = %+v", replanned)
	}
	add("flow step=stale_replan stale_card=card-c rejected=%s selected_card=%s at=%d",
		stalePlan.Rejected["card-c"], stalePlan.Placement.CardID, staleNow)
	add("flow step=holdfail request=stale failed=true replanned_card=%s events=%s at=%d",
		replanned.Placement.CardID, eventKindSummary(holdFailureEvents), staleNow)

	if violations := allocator.Validate(); len(violations) != 0 {
		return Result{}, fmt.Errorf("flow: allocator invariants violated: %v", violations)
	}
	if smtpSink.Count() < 3 {
		return Result{}, fmt.Errorf("flow: only %d loopback SMTP notifications delivered", smtpSink.Count())
	}
	if opts.TwoPhaseEviction {
		if err := runTwoPhaseEvictionScenario(dir, add); err != nil {
			return Result{}, err
		}
	}
	add("flow step=final leases=%d state=ok notifications=%d transport=smtp-loopback", len(finalLeases), smtpSink.Count())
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
