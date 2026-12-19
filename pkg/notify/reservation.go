package notify

import (
	"fmt"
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
	var kind, subject, body string
	switch event.Kind {
	case reservation.EventPlanned:
		kind = string(event.Kind)
		subject = "GPU reservation planned: " + reqID
		body = fmt.Sprintf("Reservation %s is planned from %s to %s (wait %s). Placement: node %s, card %s",
			reqID, formatMillisUTC(booking.StartMillis), formatMillisUTC(booking.EndMillis),
			time.Duration(booking.WaitMillis)*time.Millisecond, booking.Placement.Node, booking.Placement.CardID)
		if booking.DeviceID != "" {
			body += ", device " + booking.DeviceID
		}
	case reservation.EventChanged:
		kind = string(event.Kind)
		subject = "GPU reservation updated: " + reqID
		body = fmt.Sprintf("Reservation %s was replanned: %s to %s (wait %s). Placement: node %s, card %s",
			reqID, formatMillisUTC(booking.StartMillis), formatMillisUTC(booking.EndMillis),
			time.Duration(booking.WaitMillis)*time.Millisecond, booking.Placement.Node, booking.Placement.CardID)
		if event.Reason != "" {
			body += " (" + event.Reason + ")"
		}
	case reservation.EventHoldOK:
		kind = string(event.Kind)
		subject = "GPU reservation held: " + reqID
		body = fmt.Sprintf("Reservation %s now holds a pending lease (%s) for %s.",
			reqID, booking.LeaseID, formatMillisUTC(booking.StartMillis))
	case reservation.EventHoldFail:
		kind = string(event.Kind)
		subject = "GPU reservation hold failed: " + reqID
		body = fmt.Sprintf("Reservation %s could not hold capacity at %s and will be replanned. Reason: %s",
			reqID, formatMillisUTC(booking.StartMillis), event.Reason)
	case reservation.EventCancelled:
		kind = string(event.Kind)
		subject = "GPU reservation cancelled: " + reqID
		body = fmt.Sprintf("Reservation %s was cancelled.", reqID)
	default:
		return Message{}, false
	}
	id := kind + ":" + reqID + ":" + fmt.Sprintf("%d", booking.StartMillis)
	if event.Kind == reservation.EventChanged || event.Kind == reservation.EventHoldFail {
		id += ":" + fmt.Sprintf("%d", event.AtMillis)
	}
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
	return Message{
		ID:        fmt.Sprintf("reminder:%s:%d:%d", booking.RequestID, booking.StartMillis, leadMillis),
		Kind:      "reservation_reminder",
		Recipient: contact,
		Subject:   subject,
		Body:      body,
	}, true
}
