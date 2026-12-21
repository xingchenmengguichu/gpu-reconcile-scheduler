package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/notify"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reservation"
)

// Submit validates and appends a reservation request under the single-writer
// controller lock. The next reconcile pass plans it and emits notifications.
func (c *Controller) Submit(req reservation.Request, nowMillis int64) error {
	if c == nil {
		return errors.New("reservation-controller: controller is nil")
	}
	if err := c.validate(); err != nil {
		return err
	}
	if nowMillis <= 0 {
		return errors.New("reservation-controller: nowMillis must be > 0")
	}
	if strings.TrimSpace(req.ID) == "" || strings.TrimSpace(req.Pod.ID) == "" {
		return errors.New("reservation-controller: request id and pod id are required")
	}
	if req.Contact == "" {
		return errors.New("reservation-controller: contact is required for notification")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	q, err := reservation.NewQueue(c.QueueFile)
	if err != nil {
		return err
	}
	if err := q.AddRequest(req); err != nil {
		return err
	}
	return nil
}

// Cancel cancels a planned or held booking, removes an unallocated claim,
// unreserves its pending lease, cancels old reminders, and enqueues the
// cancellation event. Active bookings must be deleted/unprepared through the
// runtime path and are refused here.
func (c *Controller) Cancel(ctx context.Context, requestID string, nowMillis int64, client AdmissionClient) error {
	if c == nil {
		return errors.New("reservation-controller: controller is nil")
	}
	if err := c.validate(); err != nil {
		return err
	}
	if client == nil {
		return errors.New("reservation-controller: admission client is required")
	}
	if strings.TrimSpace(requestID) == "" {
		return errors.New("reservation-controller: request id is required")
	}
	if nowMillis <= 0 {
		return errors.New("reservation-controller: nowMillis must be > 0")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	q, err := reservation.NewQueue(c.QueueFile)
	if err != nil {
		return err
	}
	outbox, err := notify.NewOutbox(c.NotificationFile, c.Sender)
	if err != nil {
		return err
	}
	outbox.SetClock(func() int64 { return nowMillis })
	booking, found := findBooking(q.Bookings(), requestID)
	if !found {
		return fmt.Errorf("reservation-controller: booking %q not found", requestID)
	}
	switch booking.State {
	case "cancelled", "cancelling":
		return nil
	case "completed", "failed":
		return fmt.Errorf("reservation-controller: booking %q is already %s", requestID, booking.State)
	}
	podExists := false
	if c.Runtime != nil && booking.PodName != "" {
		obs, err := c.Runtime.ObservePod(ctx, booking)
		if err != nil {
			return err
		}
		podExists = obs.Exists
	}
	// An active/starting booking, or a held booking whose Pod was already
	// created, must stop through Pod deletion and kubelet unprepare before its
	// active lease can be released.
	if booking.State == "active" || booking.State == "starting" || (booking.State == "held" && podExists) {
		if c.Runtime == nil {
			return errors.New("reservation-controller: active cancellation requires the Kubernetes runtime")
		}
		if err := c.Runtime.StopPod(ctx, booking); err != nil {
			return err
		}
		if _, err := q.SetStateSafe(requestID, "cancelling"); err != nil {
			return err
		}
		_, _ = outbox.CancelMatching(func(msg notify.Message) bool {
			return msg.Kind == "reservation_reminder" && strings.HasPrefix(msg.ID, "reminder:"+requestID+":")
		})
		return nil
	}
	if booking.State == "held" && c.Runtime != nil {
		if err := c.Runtime.CancelHold(ctx, booking); err != nil {
			return err
		}
	}
	changed, events, err := q.CancelAndRelease(ctx, requestID, nowMillis, client)
	if err != nil {
		return err
	}
	if !changed {
		return fmt.Errorf("reservation-controller: booking %q could not be cancelled", requestID)
	}
	if err := c.cancelChangedReminders(outbox, events, c.ReminderLead); err != nil {
		return err
	}
	if err := c.enqueueEvents(outbox, events); err != nil {
		return err
	}
	_, _, err = outbox.FlushSafe(ctx)
	return err
}

func findBooking(bookings []reservation.Booking, requestID string) (reservation.Booking, bool) {
	for _, booking := range bookings {
		if booking.RequestID == requestID {
			return booking, true
		}
	}
	return reservation.Booking{}, false
}
