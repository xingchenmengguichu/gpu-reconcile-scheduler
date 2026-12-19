package notify

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reservation"
)

func formatMillisUTC(millis int64) string {
	if millis <= 0 {
		return "unknown"
	}
	return time.UnixMilli(millis).UTC().Format(time.RFC3339)
}

// ReservationEventMessage converts a reservation lifecycle event into an
// outbound message when the booking has a contact. Message IDs are stable so a
// replayed event does not send a duplicate.
func ReservationEventMessage(event reservation.Event) (Message, bool) {
	booking := event.Booking
	contact := strings.TrimSpace(booking.Contact)
	if contact == "" {
		return Message{}, false
	}
	reqID := event.RequestID
	if reqID == "" {
		reqID = booking.RequestID
	}
	timing := fmt.Sprintf("requested lead %s, scheduling wait %s, backfilled gap %s",
		time.Duration(booking.RequestedLeadMillis)*time.Millisecond,
		time.Duration(booking.ScheduledWaitMillis)*time.Millisecond,
		time.Duration(booking.IdleGapMillis)*time.Millisecond)
	placement := fmt.Sprintf("node %s, card %s", booking.Placement.Node, booking.Placement.CardID)
	if booking.DeviceID != "" {
		placement += ", device " + booking.DeviceID
	}
	if booking.PartitionID != "" {
		placement += ", partition " + booking.PartitionID
	}
	var kind, subject, body, idSuffix string
	switch event.Kind {
	case reservation.EventPlanned:
		kind = string(event.Kind)
		subject = "GPU reservation planned: " + reqID
		body = fmt.Sprintf("Reservation %s is planned from %s to %s (%s). Placement: %s",
			reqID, formatMillisUTC(booking.StartMillis), formatMillisUTC(booking.EndMillis), timing, placement)
		idSuffix = fmt.Sprintf("%d:%d:%s:%s:%s", booking.StartMillis, booking.EndMillis, booking.Placement.CardID, booking.DeviceID, booking.PartitionID)
	case reservation.EventChanged:
		kind = string(event.Kind)
		subject = "GPU reservation updated: " + reqID
		body = fmt.Sprintf("Reservation %s was replanned: %s to %s (%s). Placement: %s",
			reqID, formatMillisUTC(booking.StartMillis), formatMillisUTC(booking.EndMillis), timing, placement)
		if event.Reason != "" {
			body += " (" + event.Reason + ")"
		}
		idSuffix = fmt.Sprintf("%d:%d:%s:%s:%s:%s", booking.StartMillis, booking.EndMillis, booking.Placement.CardID, booking.DeviceID, booking.PartitionID, event.Reason)
	case reservation.EventHoldOK:
		kind = string(event.Kind)
		subject = "GPU reservation held: " + reqID
		body = fmt.Sprintf("Reservation %s now holds a pending lease (%s) for %s to %s on %s.",
			reqID, booking.LeaseID, formatMillisUTC(booking.StartMillis), formatMillisUTC(booking.EndMillis), placement)
		idSuffix = fmt.Sprintf("%s:%d:%d", booking.LeaseID, booking.StartMillis, booking.EndMillis)
	case reservation.EventHoldFail:
		kind = string(event.Kind)
		subject = "GPU reservation hold failed: " + reqID
		body = fmt.Sprintf("Reservation %s could not hold capacity at %s and will be replanned. Reason: %s",
			reqID, formatMillisUTC(booking.StartMillis), event.Reason)
		idSuffix = fmt.Sprintf("%d:%d:%s", booking.StartMillis, booking.EndMillis, event.Reason)
	case reservation.EventRejected:
		kind = string(event.Kind)
		subject = "GPU reservation rejected: " + reqID
		body = fmt.Sprintf("Reservation %s could not be scheduled and remains queued for replanning. Reason: %s",
			reqID, event.Reason)
		idSuffix = event.Reason
	case reservation.EventCancelled:
		kind = string(event.Kind)
		subject = "GPU reservation cancelled: " + reqID
		body = fmt.Sprintf("Reservation %s was cancelled.", reqID)
		if event.Reason != "" {
			body += " Reason: " + event.Reason
		}
		idSuffix = strconv.FormatInt(booking.StartMillis, 10) + ":" + event.Reason
	case reservation.EventCompleted:
		kind = string(event.Kind)
		subject = "GPU reservation completed: " + reqID
		body = fmt.Sprintf("Reservation %s completed and released its placement.", reqID)
		idSuffix = fmt.Sprintf("%d:%s", booking.StartMillis, booking.LeaseID)
	default:
		return Message{}, false
	}
	id := kind + ":" + reqID + ":" + idSuffix
	return Message{ID: id, Kind: kind, Recipient: contact, Subject: subject, Body: body}, true
}

// ReservationReminderMessage builds a pre-start reminder at leadMillis before
// the planned start. The deterministic ID prevents duplicate reminders across
// controller restarts.
func ReservationReminderMessage(booking reservation.Booking, leadMillis int64) (Message, bool) {
	contact := strings.TrimSpace(booking.Contact)
	if contact == "" || leadMillis < 0 {
		return Message{}, false
	}
	subject := fmt.Sprintf("GPU reservation starts in %s: %s",
		time.Duration(leadMillis)*time.Millisecond, booking.RequestID)
	body := fmt.Sprintf("Reservation %s starts at %s on node %s, card %s",
		booking.RequestID, formatMillisUTC(booking.StartMillis), booking.Placement.Node, booking.Placement.CardID)
	if booking.DeviceID != "" {
		body += ", device " + booking.DeviceID
	}
	body += fmt.Sprintf(" (hold window opened at %s).", formatMillisUTC(booking.HoldStartMillis))
	placementKey := booking.Placement.CardID + ":" + booking.DeviceID + ":" + booking.PartitionID
	return Message{
		ID:        fmt.Sprintf("reminder:%s:%d:%d:%s", booking.RequestID, booking.StartMillis, leadMillis, placementKey),
		Kind:      "reservation_reminder",
		Recipient: contact,
		Subject:   subject,
		Body:      body,
	}, true
}
