package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/notify"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/placement"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reservation"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/telemetry"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/topology"
)

// AdmissionClient is the admission API surface used by the reservation
// controller. *admissionclient.Client satisfies it.
type AdmissionClient interface {
	Reserve(ctx context.Context, req admission.AdmitRequest) (admission.LeaseResponse, error)
	UnreserveWithRequestID(ctx context.Context, leaseID, requestID string) (admission.LeaseResponse, error)
	ActivateLeaseWithRequestID(ctx context.Context, leaseID, requestID string) (model.Lease, error)
	StatusLeases(ctx context.Context) ([]model.Lease, error)
}

// Controller owns the reservation queue lifecycle on one host: it reloads
// telemetry, replans queued requests, holds due windows, activates due leases,
// sends pre-start reminders through the outbox, and synchronizes terminal
// leases back into the queue.
type Controller struct {
	QueueFile        string
	NotificationFile string
	SnapshotPath     string
	Topology         *topology.Topology
	Devices          []placement.Device
	Gate             reconcile.Gate
	Scorer           scoring.Scorer
	HoldBeforeMillis int64
	ReminderLead     int64
	SearchHorizon    int64
	Sender           notify.Sender
	Registry         *metrics.Registry
	KeepTerminal     int
	// Runtime, when set, turns holds into exact ResourceClaims and creates the
	// Pod at the scheduled start. Nil keeps the legacy admission-only path.
	Runtime WorkloadRuntime
	// PodStartTimeoutMillis bounds how long a managed Pod may stay missing or
	// unscheduled before the controller safely releases a pending hold and
	// replans. Zero uses the default (120s).
	PodStartTimeoutMillis int64
	// RespectHoldIntervals requires planned windows to fit across the full hold
	// and execution interval. Default false preserves the legacy planner.
	RespectHoldIntervals bool
	// StrictHardEnd keeps active leases blocking past HardEndMillis, rejects
	// activation after the scheduled/hard end, and stops active managed Pods at
	// hard end while waiting for terminal evidence. Default false preserves the
	// legacy lifecycle.
	StrictHardEnd bool
	// ReadyMaxAgeMillis bounds the age of the last successful reconcile for
	// /readyz. Zero uses five minutes.
	ReadyMaxAgeMillis int64
	// mu serializes reconcile passes with control-plane submit/cancel calls
	// sharing the single-writer queue and outbox files.
	mu sync.Mutex
	// lastSuccessMillis is the wall-clock completion time of the last
	// successful reconcile pass, exposed to /readyz.
	lastSuccessMillis atomic.Int64
}

// Ready reports whether at least one reconcile succeeded recently. A live
// process with a wedged or failing reconcile loop is not ready.
func (c *Controller) Ready(nowMillis int64) error {
	if c == nil {
		return errors.New("reservation-controller: controller is nil")
	}
	last := c.lastSuccessMillis.Load()
	if last <= 0 {
		return errors.New("reservation-controller: no successful reconcile yet")
	}
	maxAge := c.ReadyMaxAgeMillis
	if maxAge <= 0 {
		maxAge = 5 * 60_000
	}
	if nowMillis < last {
		return nil
	}
	if nowMillis-last > maxAge {
		return fmt.Errorf("reservation-controller: last successful reconcile was %d ms ago", nowMillis-last)
	}
	return nil
}

// Summary reports one reconcile pass for tests and logs.
type Summary struct {
	Requests    int
	Bookings    int
	Events      int
	Delivered   int
	Failed      int
	Activations int
	Reminders   int
}

func (c *Controller) validate() error {
	if c == nil {
		return errors.New("reservation-controller: controller is nil")
	}
	if c.QueueFile == "" || c.NotificationFile == "" || c.SnapshotPath == "" {
		return errors.New("reservation-controller: queue file, notification file, and telemetry snapshot are required")
	}
	if c.QueueFile == c.NotificationFile {
		return errors.New("reservation-controller: queue file and notification file must differ")
	}
	if c.HoldBeforeMillis <= 0 || c.SearchHorizon <= 0 || c.ReminderLead <= 0 {
		return errors.New("reservation-controller: hold-before, reminder-lead, and search horizon must be > 0")
	}
	if c.ReminderLead <= c.HoldBeforeMillis {
		return errors.New("reservation-controller: reminder-lead must be greater than hold-before so reminders precede the hold window")
	}
	if c.Gate.MarginMiB < 0 || c.Gate.MaxAgeMillis < 0 {
		return errors.New("reservation-controller: gate margin and max age must be >= 0")
	}
	if c.KeepTerminal < 0 {
		return errors.New("reservation-controller: keep-terminal must be >= 0")
	}
	if c.PodStartTimeoutMillis < 0 {
		return errors.New("reservation-controller: pod-start-timeout must be >= 0")
	}
	if c.ReadyMaxAgeMillis < 0 {
		return errors.New("reservation-controller: ready-max-age must be >= 0")
	}
	return nil
}

// Reconcile runs one deterministic pass at nowMillis.
func (c *Controller) Reconcile(ctx context.Context, nowMillis int64, client AdmissionClient) (Summary, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if ctx == nil {
		ctx = context.Background()
	}
	if err := c.validate(); err != nil {
		return Summary{}, err
	}
	if client == nil {
		c.countError("client")
		return Summary{}, errors.New("reservation-controller: admission client is required")
	}
	if nowMillis <= 0 {
		c.countError("clock")
		return Summary{}, errors.New("reservation-controller: nowMillis must be > 0")
	}
	var summary Summary
	cards, _, err := telemetry.Load(c.SnapshotPath, nowMillis, c.Gate.MaxAgeMillis)
	if err != nil {
		c.countError("load_snapshot")
		return summary, fmt.Errorf("reservation-controller: load snapshot: %w", err)
	}
	q, err := reservation.NewQueue(c.QueueFile)
	if err != nil {
		c.countError("load_queue")
		return summary, fmt.Errorf("reservation-controller: load queue: %w", err)
	}
	outbox, err := notify.NewOutbox(c.NotificationFile, c.Sender)
	if err != nil {
		c.countError("load_outbox")
		return summary, fmt.Errorf("reservation-controller: load outbox: %w", err)
	}
	outbox.SetClock(func() int64 { return nowMillis })
	leases, err := client.StatusLeases(ctx)
	if err != nil {
		c.countError("status_leases")
		return summary, fmt.Errorf("reservation-controller: list leases: %w", err)
	}

	if err := c.adoptLiveLeases(q, leases); err != nil {
		c.countError("adopt_leases")
		return summary, fmt.Errorf("reservation-controller: adopt live leases: %w", err)
	}
	var allEvents []reservation.Event
	// Synchronize terminal/missing leases for held/active bookings.
	terminalEvents, err := c.syncTerminalBookings(ctx, q, outbox, leases, nowMillis)
	if err != nil {
		c.countError("sync_terminal")
		return summary, err
	}
	allEvents = append(allEvents, terminalEvents...)

	planOpts := reservation.Options{
		NowMillis: nowMillis, HoldBeforeMillis: c.HoldBeforeMillis,
		SearchHorizonMillis: c.SearchHorizon,
		Gate: reconcile.Gate{
			MarginMiB: c.Gate.MarginMiB, MaxAgeMillis: c.Gate.MaxAgeMillis,
		},
		Checker: feasibility.Checker{}, Scorer: c.Scorer,
		Inventory: cards, Leases: leases, Devices: c.Devices, Topology: c.Topology,
		RespectHoldIntervals: c.RespectHoldIntervals, StrictHardEnd: c.StrictHardEnd,
	}
	_, replanEvents, err := q.ReplanSafe(planOpts)
	if err != nil {
		c.countError("replan")
		return summary, fmt.Errorf("reservation-controller: replan: %w", err)
	}
	if err := c.cancelChangedReminders(outbox, replanEvents, c.ReminderLead); err != nil {
		c.countError("cancel_reminders")
		return summary, err
	}
	if err := c.enqueueEvents(outbox, terminalEvents); err != nil {
		c.countError("enqueue_events")
		return summary, err
	}
	if err := c.enqueueEvents(outbox, replanEvents); err != nil {
		c.countError("enqueue_events")
		return summary, err
	}
	allEvents = append(allEvents, replanEvents...)

	// Reminders are queued before hold events in the outbox so a catch-up tick
	// still delivers the reminder first. A second pass runs after hold failure
	// replanning.
	summary.Reminders, err = c.enqueueReminders(q, outbox, nowMillis)
	if err != nil {
		c.countError("enqueue_reminders")
		return summary, err
	}
	// Deliver due reminders before opening any hold window in this tick. SMTP
	// failures remain visible in the outbox and metrics; a persistence error
	// aborts the pass before capacity is committed.
	preDelivered, preFailed, preFlushErr := outbox.FlushSafe(ctx)
	summary.Delivered += preDelivered
	summary.Failed += preFailed
	if preFlushErr != nil {
		c.countError("flush_reminders")
		return summary, fmt.Errorf("reservation-controller: flush reminders before hold: %w", preFlushErr)
	}

	var holdEvents []reservation.Event
	if c.Runtime != nil {
		holdEvents, err = q.HoldDueWith(ctx, nowMillis, func(ctx context.Context, booking reservation.Booking) (reservation.HoldOutcome, error) {
			ready, readyErr := c.Runtime.NodeReady(ctx, booking.Placement.Node)
			if readyErr != nil {
				return reservation.HoldOutcome{}, readyErr
			}
			if !ready {
				return reservation.HoldOutcome{}, errors.New("node_not_ready")
			}
			return c.Runtime.AcquireHold(ctx, booking, nowMillis)
		})
	} else {
		holdEvents, err = q.HoldDueSafe(ctx, nowMillis, client)
	}
	if err != nil {
		c.countError("hold")
		return summary, fmt.Errorf("reservation-controller: hold: %w", err)
	}
	if hasEventKind(holdEvents, reservation.EventHoldFail) {
		freshLeases, listErr := client.StatusLeases(ctx)
		if listErr != nil {
			c.countError("status_leases")
		} else {
			planOpts.Leases = freshLeases
		}
		_, afterFailure, replanErr := q.ReplanSafe(planOpts)
		if replanErr != nil {
			c.countError("replan_after_hold_failure")
			return summary, fmt.Errorf("reservation-controller: replan after hold failure: %w", replanErr)
		}
		holdEvents = append(holdEvents, afterFailure...)
		if err := c.cancelChangedReminders(outbox, afterFailure, c.ReminderLead); err != nil {
			c.countError("cancel_reminders")
			return summary, err
		}
		moreReminders, reminderErr := c.enqueueReminders(q, outbox, nowMillis)
		if reminderErr != nil {
			c.countError("enqueue_reminders")
			return summary, reminderErr
		}
		summary.Reminders += moreReminders
	}
	// Only hold events (and replan changes caused by a failure) are enqueued
	// here; cancellation/sync events were already enqueued above.
	if err := c.enqueueEvents(outbox, holdEvents); err != nil {
		c.countError("enqueue_events")
		return summary, err
	}
	allEvents = append(allEvents, holdEvents...)

	activations := 0
	var lifecycleEvents []reservation.Event
	if c.Runtime != nil {
		activations, lifecycleEvents, err = c.reconcileRuntimeLifecycle(ctx, q, client, nowMillis)
		if err != nil {
			c.countError("lifecycle")
			return summary, fmt.Errorf("reservation-controller: lifecycle: %w", err)
		}
	} else {
		activations, lifecycleEvents, err = c.activateDueBookings(ctx, q, client, nowMillis)
		if err != nil {
			c.countError("activate")
			return summary, err
		}
	}
	summary.Activations = activations
	if err := c.cancelChangedReminders(outbox, lifecycleEvents, c.ReminderLead); err != nil {
		c.countError("cancel_reminders")
		return summary, err
	}
	if err := c.enqueueEvents(outbox, lifecycleEvents); err != nil {
		c.countError("enqueue_events")
		return summary, err
	}
	allEvents = append(allEvents, lifecycleEvents...)
	if err := c.cancelExpiredReminders(q, outbox, nowMillis); err != nil {
		c.countError("cancel_reminders")
		return summary, err
	}

	delayOutcomes := map[string]int{}
	for _, event := range holdEvents {
		switch event.Kind {
		case reservation.EventHoldOK:
			delayOutcomes["ok"]++
		case reservation.EventHoldFail:
			delayOutcomes["failed"]++
		}
	}
	for outcome, count := range delayOutcomes {
		metrics.AddReservationHold(c.Registry, outcome, count)
	}
	for _, event := range allEvents {
		metrics.AddReservationEvent(c.Registry, string(event.Kind), 1)
	}

	delivered, failed, flushErr := outbox.FlushSafe(ctx)
	summary.Delivered += delivered
	summary.Failed += failed
	deliveryOutcome := "sent"
	if c.Sender == nil {
		deliveryOutcome = "dry_run"
	}
	metrics.AddNotificationDelivery(c.Registry, deliveryOutcome, summary.Delivered)
	metrics.AddNotificationDelivery(c.Registry, "failed", summary.Failed)
	if flushErr != nil {
		c.countError("flush_outbox")
		return summary, fmt.Errorf("reservation-controller: flush outbox: %w", flushErr)
	}
	if c.KeepTerminal >= 0 {
		if _, err := outbox.Prune(c.KeepTerminal); err != nil {
			c.countError("prune_outbox")
			return summary, fmt.Errorf("reservation-controller: prune outbox: %w", err)
		}
	}
	summary.Requests = len(q.Requests())
	summary.Bookings = len(q.Bookings())
	summary.Events = len(allEvents)
	c.publishMetrics(q, outbox)
	metrics.AddReservationControllerReconcile(c.Registry, "ok", 1)
	c.lastSuccessMillis.Store(time.Now().UnixMilli())
	return summary, nil
}

// adoptLiveLeases reconnects planned bookings to live reservation leases
// created before a crash or lost queue save. A live lease's allocation id is
// the stable request identity; ambiguity fails closed instead of replanning
// onto a second target.
func (c *Controller) adoptLiveLeases(q *reservation.Queue, leases []model.Lease) error {
	byAllocation := make(map[string][]model.Lease)
	for _, lease := range leases {
		if lease.State != model.LeasePending && lease.State != model.LeaseActive {
			continue
		}
		if lease.Source != "reservation" || lease.AllocationID == "" {
			continue
		}
		byAllocation[lease.AllocationID] = append(byAllocation[lease.AllocationID], lease)
	}
	byRequest := make(map[string]reservation.Booking)
	for _, booking := range q.Bookings() {
		byRequest[booking.RequestID] = booking
	}
	seen := make(map[string]struct{})
	adopt := func(requestID string) error {
		if requestID == "" {
			return nil
		}
		if _, duplicate := seen[requestID]; duplicate {
			return nil
		}
		seen[requestID] = struct{}{}
		if existing, ok := byRequest[requestID]; ok {
			// Only a planned booking with no persisted lease is recoverable
			// here; active/cancelling/held records must not be rewritten by a
			// live lease observation.
			if existing.State != "planned" || existing.LeaseID != "" {
				return nil
			}
		}
		matches := byAllocation[requestID]
		if len(matches) == 0 {
			return nil
		}
		if len(matches) > 1 {
			return fmt.Errorf("request %q has %d live reservation leases", requestID, len(matches))
		}
		_, err := q.AdoptLease(requestID, matches[0])
		return err
	}
	// A crash may leave a queue request with no persisted booking, or a
	// planned booking whose external lease was created. Cover both.
	for _, request := range q.Requests() {
		if err := adopt(request.ID); err != nil {
			return err
		}
	}
	for _, booking := range q.Bookings() {
		if booking.LeaseID != "" || booking.State != "planned" {
			continue
		}
		if err := adopt(booking.RequestID); err != nil {
			return err
		}
	}
	return nil
}

func (c *Controller) syncTerminalBookings(ctx context.Context, q *reservation.Queue, outbox *notify.Outbox, leases []model.Lease, nowMillis int64) ([]reservation.Event, error) {
	byID := make(map[string]model.Lease, len(leases))
	for _, lease := range leases {
		byID[lease.ID] = lease
	}
	var events []reservation.Event
	for _, booking := range q.Bookings() {
		switch booking.State {
		case "held", "starting", "active", "cancelling":
		default:
			continue
		}
		if booking.LeaseID == "" {
			continue
		}
		lease, exists := byID[booking.LeaseID]
		if exists && (lease.State == model.LeasePending || lease.State == model.LeaseActive) {
			continue
		}
		if c.Runtime != nil {
			obs, obsErr := c.Runtime.ObservePod(ctx, booking)
			if obsErr != nil {
				return nil, fmt.Errorf("reservation-controller: observe booking %s: %w", booking.RequestID, obsErr)
			}
			// A running Pod must never lose its claim because a lease was
			// externally terminalized. Surface the mismatch and wait for
			// operator/unprepare evidence.
			if obs.Exists && !obs.Deleting && isPodLivePhase(obs.Phase) {
				c.countError("lease_terminal_while_pod_live")
				continue
			}
			if err := c.Runtime.DeleteClaim(ctx, booking); err != nil {
				return nil, fmt.Errorf("reservation-controller: cleanup claim for %s: %w", booking.RequestID, err)
			}
		}
		reason := "lease_missing"
		stateLabel := "missing"
		if exists {
			reason = "lease_" + string(lease.State)
			stateLabel = string(lease.State)
		}
		kind := reservation.EventCancelled
		target := "cancelled"
		if booking.State == "active" {
			kind = reservation.EventCompleted
			target = "completed"
		}
		booking.State = target
		changed, err := q.SetStateSafe(booking.RequestID, target)
		if err != nil {
			return nil, fmt.Errorf("reservation-controller: sync booking %s: %w", booking.RequestID, err)
		}
		if !changed {
			continue
		}
		if _, err := outbox.CancelMatching(func(msg notify.Message) bool {
			return msg.Kind == "reservation_reminder" && strings.HasPrefix(msg.ID, "reminder:"+booking.RequestID+":")
		}); err != nil {
			return nil, fmt.Errorf("reservation-controller: cancel reminders: %w", err)
		}
		events = append(events, reservation.Event{
			Kind: kind, RequestID: booking.RequestID, Booking: booking,
			AtMillis: nowMillis, Reason: reason,
		})
		metrics.AddReservationLeaseTerminal(c.Registry, stateLabel, 1)
	}
	return events, nil
}

func (c *Controller) cancelChangedReminders(outbox *notify.Outbox, events []reservation.Event, lead int64) error {
	for _, event := range events {
		keepID := ""
		switch event.Kind {
		case reservation.EventChanged:
			if msg, ok := notify.ReservationReminderMessage(event.Booking, lead); ok {
				keepID = msg.ID
			}
		case reservation.EventRejected, reservation.EventCancelled, reservation.EventCompleted:
		default:
			continue
		}
		if _, err := outbox.CancelMatching(func(msg notify.Message) bool {
			return msg.Kind == "reservation_reminder" &&
				strings.HasPrefix(msg.ID, "reminder:"+event.RequestID+":") && msg.ID != keepID
		}); err != nil {
			return fmt.Errorf("reservation-controller: cancel changed reminders: %w", err)
		}
	}
	return nil
}

func (c *Controller) cancelExpiredReminders(q *reservation.Queue, outbox *notify.Outbox, nowMillis int64) error {
	for _, booking := range q.Bookings() {
		if nowMillis < booking.StartMillis {
			continue
		}
		if _, err := outbox.FailMatching(func(msg notify.Message) bool {
			return msg.Kind == "reservation_reminder" &&
				strings.HasPrefix(msg.ID, "reminder:"+booking.RequestID+":")
		}, "reminder expired before delivery"); err != nil {
			return fmt.Errorf("reservation-controller: fail expired reminders: %w", err)
		}
	}
	return nil
}

func (c *Controller) enqueueReminders(q *reservation.Queue, outbox *notify.Outbox, nowMillis int64) (int, error) {
	queued := 0
	for _, booking := range q.Bookings() {
		if booking.State != "planned" && booking.State != "held" && booking.State != "active" {
			continue
		}
		if nowMillis < booking.StartMillis-c.ReminderLead || nowMillis >= booking.StartMillis {
			continue
		}
		msg, ok := notify.ReservationReminderMessage(booking, c.ReminderLead)
		if !ok {
			continue
		}
		added, err := outbox.Enqueue(msg)
		if err != nil {
			return queued, fmt.Errorf("reservation-controller: enqueue reminder: %w", err)
		}
		if added {
			queued++
			metrics.AddReservationReminder(c.Registry, "queued", 1)
		}
	}
	return queued, nil
}

func (c *Controller) activateDueBookings(ctx context.Context, q *reservation.Queue, client AdmissionClient, nowMillis int64) (int, []reservation.Event, error) {
	var leaseByID map[string]model.Lease
	if c.StrictHardEnd {
		leases, err := client.StatusLeases(ctx)
		if err != nil {
			return 0, nil, fmt.Errorf("reservation-controller: list leases: %w", err)
		}
		leaseByID = make(map[string]model.Lease, len(leases))
		for _, lease := range leases {
			leaseByID[lease.ID] = lease
		}
	}
	activations := 0
	var events []reservation.Event
	for _, booking := range q.Bookings() {
		if ctx.Err() != nil {
			break
		}
		if booking.State != "held" || booking.LeaseID == "" || nowMillis < booking.StartMillis {
			continue
		}
		if c.StrictHardEnd {
			lease := leaseByID[booking.LeaseID]
			if activationWindowElapsed(booking, lease, nowMillis) {
				if lease.ID != "" && lease.State == model.LeaseActive {
					if _, err := q.SetStateSafe(booking.RequestID, "active"); err != nil {
						return activations, events, fmt.Errorf("reservation-controller: mark active: %w", err)
					}
					continue
				}
				resetEvents, err := c.resetPreActivationHold(ctx, q, client, booking, lease, nowMillis, "hard_end_before_activation")
				events = append(events, resetEvents...)
				if err != nil {
					return activations, events, err
				}
				continue
			}
		}
		if c.Runtime != nil && booking.PodUID == "" {
			podUID, err := c.Runtime.EnsurePod(ctx, booking, nowMillis)
			if err != nil {
				metrics.AddReservationActivation(c.Registry, "pod_error", 1)
				c.countError("ensure_pod")
				continue
			}
			if _, err := q.UpdatePodBinding(booking.RequestID, podUID); err != nil {
				return activations, events, fmt.Errorf("reservation-controller: persist pod binding: %w", err)
			}
			booking.PodUID = podUID
		}
		lease, err := client.ActivateLeaseWithRequestID(ctx, booking.LeaseID, activationRequestID(booking.RequestID, booking.LeaseID))
		if err != nil {
			if reason := activationRejectionReason(err); reason != "" {
				eventsToAppend, resetErr := c.handleActivationRejection(ctx, q, client, booking, lease, nowMillis, reason)
				events = append(events, eventsToAppend...)
				if resetErr != nil {
					return activations, events, resetErr
				}
				continue
			}
			// The DRA driver may have activated the same pending lease during
			// prepare. Treat an observed active lease as success.
			if statuses, listErr := client.StatusLeases(ctx); listErr == nil {
				for _, item := range statuses {
					if item.ID == booking.LeaseID && item.State == model.LeaseActive {
						lease, err = item, nil
						break
					}
				}
			}
		}
		if err != nil {
			metrics.AddReservationActivation(c.Registry, "error", 1)
			c.countError("activate_lease")
			continue
		}
		if lease.State != model.LeaseActive {
			metrics.AddReservationActivation(c.Registry, "unexpected_state", 1)
			continue
		}
		booking.State = "active"
		if _, err := q.SetStateSafe(booking.RequestID, "active"); err != nil {
			return activations, events, fmt.Errorf("reservation-controller: mark active: %w", err)
		}
		metrics.AddReservationActivation(c.Registry, "ok", 1)
		activations++
	}
	return activations, events, nil
}

func (c *Controller) enqueueEvents(outbox *notify.Outbox, events []reservation.Event) error {
	for _, event := range events {
		msg, ok := notify.ReservationEventMessage(event)
		if !ok {
			continue
		}
		if _, err := outbox.Enqueue(msg); err != nil {
			return fmt.Errorf("reservation-controller: enqueue event %s: %w", event.Kind, err)
		}
	}
	return nil
}

func (c *Controller) publishMetrics(q *reservation.Queue, outbox *notify.Outbox) {
	if c.Registry == nil {
		return
	}
	metrics.SetReservationQueueRequests(c.Registry, float64(len(q.Requests())))
	bookings := q.Bookings()
	stateCounts := map[string]int{}
	maxWait := int64(0)
	maxGap := int64(0)
	for _, booking := range bookings {
		stateCounts[booking.State]++
		// Completed/cancelled history must not keep current wait alerts firing.
		if booking.State == "completed" || booking.State == "cancelled" {
			continue
		}
		if booking.ScheduledWaitMillis > maxWait {
			maxWait = booking.ScheduledWaitMillis
		}
		if booking.IdleGapMillis > maxGap {
			maxGap = booking.IdleGapMillis
		}
	}
	states := make([]string, 0, len(stateCounts))
	for state := range stateCounts {
		states = append(states, state)
	}
	sortStrings(states)
	series := make([]metrics.Series, 0, len(states))
	for _, state := range states {
		series = append(series, metrics.Series{Labels: metrics.Labels{"state": state}, Value: float64(stateCounts[state])})
	}
	metrics.ReplaceReservationBookings(c.Registry, series)
	metrics.SetReservationMaxWaitMillis(c.Registry, float64(maxWait))
	metrics.SetReservationMaxIdleGapMillis(c.Registry, float64(maxGap))

	outboxStates := map[string]int{}
	for _, msg := range outbox.Messages() {
		outboxStates[msg.State]++
	}
	states = states[:0]
	for state := range outboxStates {
		states = append(states, state)
	}
	sortStrings(states)
	series = series[:0]
	for _, state := range states {
		series = append(series, metrics.Series{Labels: metrics.Labels{"state": state}, Value: float64(outboxStates[state])})
	}
	metrics.ReplaceNotificationOutbox(c.Registry, series)
}

func (c *Controller) countError(operation string) {
	metrics.AddReservationControllerError(c.Registry, operation, 1)
}

func hasEventKind(events []reservation.Event, kind reservation.EventKind) bool {
	for _, event := range events {
		if event.Kind == kind {
			return true
		}
	}
	return false
}

func shortHash(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:8])
}

func activationRequestID(requestID, leaseID string) string {
	return "reservation-activate-" + shortHash(requestID+"\x00"+leaseID)
}

func sortStrings(values []string) {
	for i := 1; i < len(values); i++ {
		for j := i; j > 0 && values[j] < values[j-1]; j-- {
			values[j], values[j-1] = values[j-1], values[j]
		}
	}
}
