package reservation

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

type fakeHoldClient struct {
	fail     error
	reqs     []admission.AdmitRequest
	leases   []model.Lease
	released []string
}

func (f *fakeHoldClient) Reserve(_ context.Context, req admission.AdmitRequest) (admission.LeaseResponse, error) {
	f.reqs = append(f.reqs, req)
	if f.fail != nil {
		return admission.LeaseResponse{}, f.fail
	}
	l := model.Lease{
		ID: "lease-held-1", PodID: req.Pod.ID, PodUID: req.Pod.PodUID,
		Placement: model.Placement{Node: req.Node, CardID: req.CardID},
		State:     model.LeasePending, DeviceID: req.DeviceID, PartitionID: req.PartitionID,
		Source: req.Source, ScheduledStartMillis: req.ScheduledStartMillis, ScheduledEndMillis: req.ScheduledEndMillis,
		Slices: req.Pod.Slices, MemoryMiB: req.Pod.MemoryMiB, DurationMillis: req.Pod.DurationMillis,
	}
	f.leases = append(f.leases, l)
	return admission.LeaseResponse{Lease: admission.LeaseView{
		ID: l.ID, PodID: l.PodID, PodUID: l.PodUID, CardID: l.Placement.CardID, Node: l.Placement.Node,
		DeviceID: l.DeviceID, PartitionID: l.PartitionID, State: string(l.State), Source: l.Source,
		ScheduledStartMillis: l.ScheduledStartMillis, ScheduledEndMillis: l.ScheduledEndMillis,
		Slices: l.Slices, MemoryMiB: l.MemoryMiB, DurationMillis: l.DurationMillis,
	}}, nil
}

func (f *fakeHoldClient) UnreserveWithRequestID(_ context.Context, leaseID, requestID string) (admission.LeaseResponse, error) {
	f.released = append(f.released, leaseID+":"+requestID)
	return admission.LeaseResponse{Lease: admission.LeaseView{ID: leaseID, State: string(model.LeaseFailed)}}, nil
}

func TestQueuePlanPersistAndHold(t *testing.T) {
	path := filepath.Join(t.TempDir(), "reservations.json")
	q, err := NewQueue(path)
	if err != nil {
		t.Fatal(err)
	}
	opts := baseOptions(1_000)
	if err := q.AddRequest(testRequest("r1", 1_000, 5_000)); err != nil {
		t.Fatal(err)
	}
	bookings, events := q.Replan(opts)
	if len(bookings) != 1 || len(events) != 1 || events[0].Kind != EventPlanned {
		t.Fatalf("bookings=%+v events=%+v", bookings, events)
	}
	if bookings[0].HoldStartMillis != 1_000 {
		t.Fatalf("hold start = %d", bookings[0].HoldStartMillis)
	}
	reopened, err := NewQueue(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(reopened.Requests()) != 1 || len(reopened.Bookings()) != 1 {
		t.Fatalf("reopened requests=%+v bookings=%+v", reopened.Requests(), reopened.Bookings())
	}
	client := &fakeHoldClient{}
	events = reopened.HoldDue(context.Background(), 1_000, client)
	if len(events) != 1 || events[0].Kind != EventHoldOK || events[0].Booking.State != "held" {
		t.Fatalf("hold events=%+v", events)
	}
	if len(client.reqs) != 1 || client.reqs[0].RequestID == "" || client.reqs[0].Pod.DurationMillis != 5_000 {
		t.Fatalf("hold requests=%+v", client.reqs)
	}
	if bookings := reopened.Bookings(); len(bookings) != 1 || bookings[0].LeaseID != "lease-held-1" || bookings[0].State != "held" {
		t.Fatalf("held bookings=%+v", bookings)
	}
	// A second request must not overlap the held booking during replan.
	if err := reopened.AddRequest(testRequest("r2", 1_000, 5_000)); err != nil {
		t.Fatal(err)
	}
	opts.Inventory = opts.Inventory[:1]
	bookings, events = reopened.Replan(opts)
	if len(bookings) != 2 || len(events) != 1 || events[0].Kind != EventPlanned || events[0].RequestID != "r2" {
		t.Fatalf("replan bookings=%+v events=%+v", bookings, events)
	}
	var r2 Booking
	for _, b := range bookings {
		if b.RequestID == "r2" {
			r2 = b
		}
	}
	if r2.StartMillis < 6_000 {
		t.Fatalf("r2 overlaps held booking: %+v", r2)
	}
}

func TestQueueHoldFailureAndRetry(t *testing.T) {
	q, _ := NewQueue("")
	if err := q.AddRequest(testRequest("r1", 1_000, 1_000)); err != nil {
		t.Fatal(err)
	}
	q.Replan(baseOptions(1_000))
	client := &fakeHoldClient{fail: errors.New("gate: measured_shortfall")}
	events := q.HoldDue(context.Background(), 1_000, client)
	if len(events) != 1 || events[0].Kind != EventHoldFail || events[0].Reason == "" {
		t.Fatalf("failure events=%+v", events)
	}
	if bookings := q.Bookings(); len(bookings) != 1 || bookings[0].State != "planned" {
		t.Fatalf("failed hold changed state: %+v", bookings)
	}
	client.fail = nil
	events = q.HoldDue(context.Background(), 1_000, client)
	if len(events) != 1 || events[0].Kind != EventHoldOK {
		t.Fatalf("retry events=%+v", events)
	}
	events = q.HoldDue(context.Background(), 1_100, client)
	if len(events) != 0 {
		t.Fatalf("held booking was held twice: %+v", events)
	}
}
