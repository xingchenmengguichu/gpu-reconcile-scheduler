package main

import (
	"context"
	"fmt"

	admissionclient "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission/client"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reservation"
)

const defaultPodStartTimeoutMillis = 120_000

// reconcileRuntimeLifecycle advances held/starting/resetting/active/cancelling
// bookings against observed Pod and admission lease state. It never releases
// an active lease until admission reports a terminal state.
func (c *Controller) reconcileRuntimeLifecycle(ctx context.Context, q *reservation.Queue, client AdmissionClient, nowMillis int64) (int, []reservation.Event, error) {
	leases, err := client.StatusLeases(ctx)
	if err != nil {
		return 0, nil, fmt.Errorf("lifecycle: list leases: %w", err)
	}
	byID := make(map[string]model.Lease, len(leases))
	for _, lease := range leases {
		byID[lease.ID] = lease
	}
	timeout := c.PodStartTimeoutMillis
	if timeout <= 0 {
		timeout = defaultPodStartTimeoutMillis
	}
	activations := 0
	var events []reservation.Event
	for _, booking := range q.Bookings() {
		if ctx.Err() != nil {
			break
		}
		b, ok := refreshBooking(q, booking.RequestID)
		if !ok {
			continue
		}
		switch b.State {
		case "held", "starting":
			n, evs, err := c.reconcileStartingBooking(ctx, q, client, b, byID[b.LeaseID], nowMillis, timeout)
			activations += n
			events = append(events, evs...)
			if err != nil {
				return activations, events, err
			}
		case "resetting":
			evs, err := c.resetPreActivationHold(ctx, q, client, b, byID[b.LeaseID], nowMillis, "reset_retry")
			events = append(events, evs...)
			if err != nil {
				return activations, events, err
			}
		case "active":
			if err := c.reconcileActiveBooking(ctx, q, b, byID[b.LeaseID], nowMillis); err != nil {
				return activations, events, err
			}
		case "cancelling":
			evs, err := c.reconcileCancellingBooking(ctx, q, client, b, byID[b.LeaseID], nowMillis)
			events = append(events, evs...)
			if err != nil {
				return activations, events, err
			}
		}
	}
	return activations, events, nil
}

func refreshBooking(q *reservation.Queue, requestID string) (reservation.Booking, bool) {
	for _, booking := range q.Bookings() {
		if booking.RequestID == requestID {
			return booking, true
		}
	}
	return reservation.Booking{}, false
}

// reconcileStartingBooking advances a held/starting booking whose start time
// has arrived. It waits for node readiness, adopts or creates the exact claim
// and Pod with deterministic identities, requires a live scheduled Pod with
// matching UID, then activates the pending lease with a deterministic request
// ID. Strict hard-end enforcement and activation rejections reset the
// pre-activation hold instead of releasing an active lease.
func (c *Controller) reconcileStartingBooking(ctx context.Context, q *reservation.Queue, client AdmissionClient, booking reservation.Booking, lease model.Lease, nowMillis, timeout int64) (int, []reservation.Event, error) {
	if booking.LeaseID == "" {
		return 0, nil, nil
	}
	if booking.StartMillis > nowMillis {
		return 0, nil, nil
	}
	if c.StrictHardEnd && activationWindowElapsed(booking, lease, nowMillis) {
		if lease.ID != "" && lease.State == model.LeaseActive {
			// The lease is already active; reflect that state, request the Pod
			// stop, and wait for unprepare evidence without releasing early.
			if c.Runtime != nil && booking.PodName != "" {
				if err := c.Runtime.StopPod(ctx, booking); err != nil {
					return 0, nil, err
				}
			}
			if _, err := q.SetStateSafe(booking.RequestID, "active"); err != nil {
				return 0, nil, err
			}
			return 0, nil, nil
		}
		events, err := c.resetPreActivationHold(ctx, q, client, booking, lease, nowMillis, "hard_end_before_activation")
		return 0, events, err
	}
	if booking.ClaimUID == "" {
		// Crash recovery: the lease/claim may have been created before the
		// controller persisted their UIDs. AcquireHold uses deterministic
		// request IDs to adopt the existing lease and bind its claim UID.
		outcome, err := c.Runtime.AcquireHold(ctx, booking, nowMillis)
		if err != nil {
			return 0, nil, err
		}
		if _, err := q.RecordHoldOutcome(booking.RequestID, outcome); err != nil {
			return 0, nil, err
		}
		if outcome.ClaimName != "" {
			booking.ClaimName = outcome.ClaimName
		}
		if outcome.ClaimUID != "" {
			booking.ClaimUID = outcome.ClaimUID
		}
		if outcome.PodName != "" {
			booking.PodName = outcome.PodName
		}
		if outcome.LeaseID != "" {
			booking.LeaseID = outcome.LeaseID
		}
	}
	ready, err := c.Runtime.NodeReady(ctx, booking.Placement.Node)
	if err != nil {
		return 0, nil, err
	}
	if !ready {
		metrics.AddReservationActivation(c.Registry, "node_not_ready", 1)
		return 0, nil, nil
	}
	if booking.PodUID == "" || booking.PodName == "" {
		podUID, err := c.Runtime.EnsurePod(ctx, booking, nowMillis)
		if err != nil {
			metrics.AddReservationActivation(c.Registry, "pod_error", 1)
			return 0, nil, err
		}
		if _, err := q.UpdatePodBinding(booking.RequestID, podUID); err != nil {
			return 0, nil, err
		}
		booking.PodUID = podUID
		if booking.State == "held" {
			if _, err := q.SetStateSafe(booking.RequestID, "starting"); err != nil {
				return 0, nil, err
			}
			booking.State = "starting"
		}
	}
	obs, err := c.Runtime.ObservePod(ctx, booking)
	if err != nil {
		return 0, nil, err
	}
	if !obs.Exists {
		if nowMillis-booking.StartMillis >= timeout {
			events, err := c.resetPreActivationHold(ctx, q, client, booking, lease, nowMillis, "pod_missing_before_start")
			return 0, events, err
		}
		return 0, nil, nil
	}
	if booking.PodUID != "" && obs.UID != booking.PodUID {
		return 0, nil, fmt.Errorf("lifecycle: pod %s UID %s does not match booking UID %s", booking.PodName, obs.UID, booking.PodUID)
	}
	if lease.ID == "" {
		return 0, nil, nil
	}
	if lease.State == model.LeaseActive {
		if _, err := q.SetStateSafe(booking.RequestID, "active"); err != nil {
			return 0, nil, err
		}
		return 0, nil, nil
	}
	if lease.State != model.LeasePending {
		if !obs.Deleting && isPodLivePhase(obs.Phase) {
			c.countError("lease_terminal_while_pod_live")
			return 0, nil, nil
		}
		events, err := c.resetPreActivationHold(ctx, q, client, booking, lease, nowMillis, "lease_terminal_before_activation")
		return 0, events, err
	}
	if obs.Deleting || !isPodLivePhase(obs.Phase) {
		events, err := c.resetPreActivationHold(ctx, q, client, booking, lease, nowMillis, "pod_terminated_before_activation")
		return 0, events, err
	}
	if obs.NodeName == "" {
		if nowMillis-booking.StartMillis >= timeout {
			if err := c.Runtime.StopPod(ctx, booking); err != nil {
				return 0, nil, err
			}
			events, err := c.resetPreActivationHold(ctx, q, client, booking, lease, nowMillis, "pod_unscheduled_timeout")
			return 0, events, err
		}
		return 0, nil, nil
	}
	if err := c.activateLease(ctx, client, booking); err != nil {
		if reason := activationRejectionReason(err); reason != "" {
			events, resetErr := c.handleActivationRejection(ctx, q, client, booking, lease, nowMillis, reason)
			return 0, events, resetErr
		}
		// The driver may have activated the same lease during prepare.
		active, checkErr := leaseIsActive(ctx, client, booking.LeaseID)
		if checkErr != nil || !active {
			metrics.AddReservationActivation(c.Registry, "error", 1)
			c.countError("activate_lease")
			return 0, nil, nil
		}
	} else {
		metrics.AddReservationActivation(c.Registry, "ok", 1)
	}
	if _, err := q.SetStateSafe(booking.RequestID, "active"); err != nil {
		return 0, nil, err
	}
	return 1, nil, nil
}

// activationRejectionReason classifies strict activation rejections from the
// admission service. Rejections leave the pending lease unchanged; the
// controller resets the hold so the request can be replanned instead of
// remaining stuck or being dropped.
func activationRejectionReason(err error) string {
	switch {
	case admissionclient.IsActivationRejected(err):
		return "activation_rejected"
	case admissionclient.IsActivationCardSourceUnavailable(err):
		return "activation_card_source_unavailable"
	case admissionclient.IsActivationWindowElapsed(err):
		return "activation_window_elapsed"
	default:
		return ""
	}
}

// handleActivationRejection records the rejection reason and resets the
// pre-activation hold, refreshing the lease snapshot when the caller had none.
func (c *Controller) handleActivationRejection(ctx context.Context, q *reservation.Queue, client AdmissionClient, booking reservation.Booking, lease model.Lease, nowMillis int64, reason string) ([]reservation.Event, error) {
	metrics.AddReservationActivation(c.Registry, reason, 1)
	c.countError(reason)
	if lease.ID == "" && booking.LeaseID != "" {
		lease = model.Lease{ID: booking.LeaseID, State: model.LeasePending}
		if statuses, err := client.StatusLeases(ctx); err == nil {
			for _, item := range statuses {
				if item.ID == booking.LeaseID {
					lease = item
					break
				}
			}
		}
	}
	return c.resetPreActivationHold(ctx, q, client, booking, lease, nowMillis, reason)
}

// activateLease activates a booking's lease with a deterministic request ID
// and requires the admission response to report the active state.
func (c *Controller) activateLease(ctx context.Context, client AdmissionClient, booking reservation.Booking) error {
	lease, err := client.ActivateLeaseWithRequestID(ctx, booking.LeaseID, activationRequestID(booking.RequestID, booking.LeaseID))
	if err != nil {
		return err
	}
	if lease.State != model.LeaseActive {
		return fmt.Errorf("activate lease %s returned state %s", booking.LeaseID, lease.State)
	}
	return nil
}

// leaseIsActive reports whether the current admission status shows the lease
// in the active state; a missing lease is not active.
func leaseIsActive(ctx context.Context, client AdmissionClient, leaseID string) (bool, error) {
	leases, err := client.StatusLeases(ctx)
	if err != nil {
		return false, err
	}
	for _, lease := range leases {
		if lease.ID == leaseID {
			return lease.State == model.LeaseActive, nil
		}
	}
	return false, nil
}

// reconcileActiveBooking enforces the strict hard end by requesting Pod stop
// and otherwise only verifies the live Pod's UID. When the Pod disappears or
// starts terminating it never clears the lease: kubelet unprepare must
// terminalize the active lease first.
func (c *Controller) reconcileActiveBooking(ctx context.Context, q *reservation.Queue, booking reservation.Booking, lease model.Lease, nowMillis int64) error {
	if booking.PodName == "" || c.Runtime == nil {
		return nil
	}
	if c.StrictHardEnd && activeHardEndReached(booking, lease, nowMillis) {
		if err := c.Runtime.StopPod(ctx, booking); err != nil {
			return err
		}
	}
	obs, err := c.Runtime.ObservePod(ctx, booking)
	if err != nil {
		return err
	}
	if !obs.Exists || obs.Deleting || !isPodLivePhase(obs.Phase) {
		// Wait for kubelet unprepare to terminalize the lease. Never clear a
		// live lease just because the Pod disappeared from the API.
		if lease.ID == "" || lease.State != model.LeaseActive && lease.State != model.LeasePending {
			return nil
		}
		c.countError("await_unprepare")
		return nil
	}
	if booking.PodUID != "" && obs.UID != booking.PodUID {
		return fmt.Errorf("lifecycle: active pod %s UID %s does not match booking UID %s", booking.PodName, obs.UID, booking.PodUID)
	}
	return nil
}

// reconcileCancellingBooking drives a cancelling booking to a terminal state.
// It requests Pod deletion and waits while the Pod is deleting or still live;
// an active lease waits for kubelet unprepare, a pending lease with no running
// Pod deletes its claim and unreserves, and a missing/terminal lease is treated
// as already released before the booking becomes cancelled.
func (c *Controller) reconcileCancellingBooking(ctx context.Context, q *reservation.Queue, client AdmissionClient, booking reservation.Booking, lease model.Lease, nowMillis int64) ([]reservation.Event, error) {
	if err := c.Runtime.StopPod(ctx, booking); err != nil {
		return nil, err
	}
	obs, err := c.Runtime.ObservePod(ctx, booking)
	if err != nil {
		return nil, err
	}
	if obs.Exists && obs.Deleting {
		return nil, nil
	}
	if obs.Exists && isPodLivePhase(obs.Phase) {
		return nil, nil
	}
	switch lease.State {
	case model.LeaseActive, model.LeasePending:
		if lease.State == model.LeaseActive {
			// Wait for kubelet unprepare to complete the active lease.
			c.countError("cancel_awaiting_unprepare")
			return nil, nil
		}
		// Pending lease with no running Pod: remove the claim, abort the
		// pending lease, and finalize the cancellation.
		if err := c.Runtime.DeleteClaim(ctx, booking); err != nil {
			return nil, err
		}
		if _, err := client.UnreserveWithRequestID(ctx, booking.LeaseID, "reservation-cancel-"+shortHash(booking.RequestID+"\x00"+booking.LeaseID)); err != nil {
			return nil, fmt.Errorf("unreserve cancelled lease %s: %w", booking.LeaseID, err)
		}
	case "":
		// Missing lease is treated as terminal; no active occupancy remains.
	default:
		if err := c.Runtime.DeleteClaim(ctx, booking); err != nil {
			return nil, err
		}
	}
	if _, err := q.SetStateSafe(booking.RequestID, "cancelled"); err != nil {
		return nil, err
	}
	return []reservation.Event{{
		Kind: reservation.EventCancelled, RequestID: booking.RequestID, Booking: booking,
		AtMillis: nowMillis, Reason: "cancelled_after_pod_gone",
	}}, nil
}

// resetPreActivationHold safely returns a pre-activation booking to planned.
// It refuses to touch an active lease; when a runtime is configured it requests
// deletion of any known Pod, waits for it to disappear, and deletes the
// unallocated exact claim. Before unreserving the pending lease it persists the
// "resetting" marker so a crash or save failure cannot leave a held booking
// beside a terminal lease; after unreserve it clears runtime bindings with
// ResetToPlanned and emits a rejected event with reason.
func (c *Controller) resetPreActivationHold(ctx context.Context, q *reservation.Queue, client AdmissionClient, booking reservation.Booking, lease model.Lease, nowMillis int64, reason string) ([]reservation.Event, error) {
	if lease.ID != "" && lease.State == model.LeaseActive {
		// Never delete the claim or stop the Pod while the admission lease is
		// active; kubelet unprepare owns release from active occupancy.
		return nil, fmt.Errorf("cannot reset booking %s while lease %s is active", booking.RequestID, booking.LeaseID)
	}
	if c.Runtime != nil {
		if booking.PodName != "" || booking.PodUID != "" {
			// Request deletion whenever a Pod name or UID is known, including a
			// crash recovery booking whose Pod UID was never persisted. StopPod
			// verifies identity and fails closed before deleting.
			if err := c.Runtime.StopPod(ctx, booking); err != nil {
				return nil, err
			}
			obs, err := c.Runtime.ObservePod(ctx, booking)
			if err != nil {
				return nil, err
			}
			if obs.Exists {
				if booking.PodUID != "" && obs.UID != booking.PodUID {
					return nil, fmt.Errorf("lifecycle: pod %s UID %s does not match booking UID %s", booking.PodName, obs.UID, booking.PodUID)
				}
				// Keep the claim, pending lease, and booking intact until the Pod
				// has actually disappeared. Kubelet unprepare still owns any
				// device allocation attached to this Pod.
				return nil, nil
			}
		}
		if err := c.Runtime.DeleteClaim(ctx, booking); err != nil {
			return nil, err
		}
		if booking.State != "resetting" {
			// Persist the reset marker before unreserving the pending lease so
			// a crash or queue-save failure after Unreserve cannot leave a
			// held/starting booking next to a terminal lease, which terminal
			// sync would otherwise cancel and drop the request for.
			if _, err := q.SetStateSafe(booking.RequestID, "resetting"); err != nil {
				return nil, err
			}
		}
	}
	if lease.ID != "" && lease.State == model.LeasePending {
		if _, err := client.UnreserveWithRequestID(ctx, booking.LeaseID, "reservation-reset-"+shortHash(booking.RequestID+"\x00"+booking.LeaseID)); err != nil {
			return nil, fmt.Errorf("unreserve reset lease %s: %w", booking.LeaseID, err)
		}
	}
	if _, err := q.ResetToPlanned(booking.RequestID); err != nil {
		return nil, err
	}
	return []reservation.Event{{
		Kind: reservation.EventRejected, RequestID: booking.RequestID, Booking: booking,
		AtMillis: nowMillis, Reason: reason,
	}}, nil
}

// activationWindowElapsed reports whether a scheduled start is too late to
// activate safely. StrictHardEnd treats the scheduled end as an activation
// boundary even when a later hard end is present.
func activationWindowElapsed(booking reservation.Booking, lease model.Lease, nowMillis int64) bool {
	if booking.EndMillis > 0 && nowMillis >= booking.EndMillis {
		return true
	}
	if lease.ScheduledEndMillis > 0 && nowMillis >= lease.ScheduledEndMillis {
		return true
	}
	return lease.HardEndMillis > 0 && nowMillis >= lease.HardEndMillis
}

// activeHardEndReached returns true at or after the enforceable hard end of an
// active booking, falling back to the scheduled end when no hard end is set.
func activeHardEndReached(booking reservation.Booking, lease model.Lease, nowMillis int64) bool {
	hardEnd := lease.HardEndMillis
	if hardEnd <= 0 {
		hardEnd = lease.ScheduledEndMillis
	}
	if hardEnd <= 0 {
		hardEnd = booking.EndMillis
	}
	return hardEnd > 0 && nowMillis >= hardEnd
}

// isPodLivePhase reports whether a Pod phase may still hold capacity. An
// empty phase is treated as live because status may not be populated yet.
func isPodLivePhase(phase string) bool {
	switch phase {
	case "", "Pending", "Running", "Unknown":
		return true
	default:
		return false
	}
}
