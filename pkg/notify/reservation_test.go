package notify

import (
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reservation"
)

func testBooking() reservation.Booking {
	return reservation.Booking{
		RequestID: "r1", Contact: "user@example.invalid",
		Placement: model.Placement{Node: "node-a", CardID: "card-a"},
		DeviceID:  "node-a/gpu-0", PartitionID: "part-0",
		StartMillis: 11_000, EndMillis: 15_000,
		RequestedLeadMillis: 10_000, ScheduledWaitMillis: 2_000, IdleGapMillis: 1_000,
		HoldStartMillis: 10_500, LeaseID: "lease-1",
		Pod: model.Pod{ID: "ns/r1"},
	}
}

func TestReservationPlannedMessageSeparatesLeadAndWait(t *testing.T) {
	msg, ok := ReservationEventMessage(reservation.Event{
		Kind: reservation.EventPlanned, RequestID: "r1", Booking: testBooking(),
	})
	if !ok {
		t.Fatal("planned message not generated")
	}
	for _, want := range []string{"requested lead 10s", "scheduling wait 2s", "backfilled gap 1s", "device node-a/gpu-0", "partition part-0"} {
		if !strings.Contains(msg.Body, want) {
			t.Fatalf("body %q missing %q", msg.Body, want)
		}
	}
}

func TestReservationHoldFailureIDIsStableAcrossCycles(t *testing.T) {
	event := reservation.Event{
		Kind: reservation.EventHoldFail, RequestID: "r1", Booking: testBooking(),
		Reason: "admission conflict", AtMillis: 10_500,
	}
	first, ok := ReservationEventMessage(event)
	if !ok {
		t.Fatal("hold failure message not generated")
	}
	event.AtMillis = 11_500
	second, _ := ReservationEventMessage(event)
	if first.ID != second.ID {
		t.Fatalf("hold failure id changed across cycles: %q != %q", first.ID, second.ID)
	}
	event.Reason = "gate rejected"
	third, _ := ReservationEventMessage(event)
	if third.ID == first.ID {
		t.Fatalf("hold failure id ignored changed reason: %q", third.ID)
	}
}

func TestReservationRejectedMessage(t *testing.T) {
	msg, ok := ReservationEventMessage(reservation.Event{
		Kind: reservation.EventRejected, RequestID: "r1", Booking: testBooking(),
		Reason: "no capacity",
	})
	if !ok || msg.Kind != string(reservation.EventRejected) || !strings.Contains(msg.Body, "no capacity") {
		t.Fatalf("rejected msg=%+v ok=%v", msg, ok)
	}
}
