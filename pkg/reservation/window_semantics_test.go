package reservation

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/placement"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scheduling"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/topology"
)

func TestPlanHonorsScheduledEndOverDuration(t *testing.T) {
	opts := baseOptions(10_600)
	opts.Inventory = opts.Inventory[:1]
	opts.Leases = []model.Lease{{
		ID: "lease-hold", Placement: model.Placement{Node: "node-a", CardID: "card-a"},
		State: model.LeasePending, Slices: 1, MemoryMiB: 4096,
		StartMillis: 10_000, ScheduledStartMillis: 11_000, ScheduledEndMillis: 15_000,
		DurationMillis: 4_000,
	}}
	bookings, errs := Plan([]Request{testRequest("r1", 10_600, 1_000)}, opts)
	if len(errs) != 0 || len(bookings) != 1 || bookings[0].StartMillis != 15_000 {
		t.Fatalf("bookings=%+v errs=%v", bookings, errs)
	}
}

func TestQueueHeldAndLiveLeaseAreNotDoubleCounted(t *testing.T) {
	q, err := NewQueue("")
	if err != nil {
		t.Fatal(err)
	}
	card := model.Card{
		ID: "card-a", Node: "node-a", Form: model.FormWhole,
		SliceCount: 2, MemoryMiB: 8192, DeclaredFreeMiB: 8192,
		MeasuredFreeMiB: 8192, MeasuredAtMillis: 10_000,
	}
	opts := baseOptions(10_000)
	opts.Inventory = []model.Card{card}
	r1 := testRequest("r1", 11_000, 4_000)
	r1.Pod.MemoryMiB = 4096
	if err := q.AddRequest(r1); err != nil {
		t.Fatal(err)
	}
	bookings, events := q.Replan(opts)
	if len(bookings) != 1 || bookings[0].StartMillis != 11_000 || bookings[0].HoldStartMillis != 10_500 {
		t.Fatalf("bookings=%+v events=%+v", bookings, events)
	}
	client := &fakeHoldClient{}
	events = q.HoldDue(context.Background(), 10_500, client)
	if len(events) != 1 || events[0].Kind != EventHoldOK {
		t.Fatalf("hold events=%+v", events)
	}
	if len(client.reqs) != 1 || client.reqs[0].Source != "reservation" ||
		client.reqs[0].ScheduledStartMillis != 11_000 || client.reqs[0].ScheduledEndMillis != 15_000 {
		t.Fatalf("hold request=%+v", client.reqs)
	}
	r2 := testRequest("r2", 10_600, 1_000)
	r2.Pod.MemoryMiB = 2048
	if err := q.AddRequest(r2); err != nil {
		t.Fatal(err)
	}
	replan := baseOptions(10_600)
	replan.Inventory = []model.Card{card}
	replan.Leases = append([]model.Lease(nil), client.leases...)
	bookings, events, err = q.ReplanSafe(replan)
	if err != nil {
		t.Fatal(err)
	}
	var got Booking
	for _, b := range bookings {
		if b.RequestID == "r2" {
			got = b
		}
	}
	if got.StartMillis != 10_600 || got.WaitMillis != 0 {
		t.Fatalf("r2 double-counted held booking and live lease: %+v events=%+v", got, events)
	}
}

func TestReservationAndImmediatePlacementAgreeOnTopology(t *testing.T) {
	topo, err := topology.New(topology.Spec{
		Endpoints: []topology.Endpoint{
			{ID: "card-a", Node: "node-a", Switch: "sw-a", Rack: "rack-a", Domain: "domain-a"},
			{ID: "card-b", Node: "node-b", Switch: "sw-b", Rack: "rack-a", Domain: "domain-a"},
			{ID: "card-c", Node: "node-b", Switch: "sw-b", Rack: "rack-a", Domain: "domain-a"},
		},
		Links: []topology.Link{{A: "card-b", B: "card-c", Class: topology.LinkNVLink}},
	})
	if err != nil {
		t.Fatal(err)
	}
	inventory := []model.Card{
		{
			ID: "card-a", Node: "node-a", Form: model.FormWhole,
			SliceCount: 1, MemoryMiB: 4096, DeclaredFreeMiB: 4096,
			MeasuredFreeMiB: 4096, MeasuredAtMillis: 1_000,
		},
		{
			ID: "card-b", Node: "node-b", Form: model.FormWhole,
			SliceCount: 1, MemoryMiB: 4096, DeclaredFreeMiB: 4096,
			MeasuredFreeMiB: 4096, MeasuredAtMillis: 1_000,
		},
		{
			ID: "card-c", Node: "node-b", Form: model.FormWhole,
			SliceCount: 1, MemoryMiB: 4096, DeclaredFreeMiB: 4096,
			MeasuredFreeMiB: 4096, MeasuredAtMillis: 1_000,
		},
	}
	opts := baseOptions(1_000)
	opts.Inventory = inventory
	opts.Topology = topo
	opts.TopologyPeers = []string{"card-c"}
	opts.LinkWeights = topology.Weights{Bandwidth: 1}
	opts.LinkWeight = 1
	req := testRequest("r1", 1_000, 1_000)
	bookings, errs := Plan([]Request{req}, opts)
	if len(errs) != 0 || len(bookings) != 1 || bookings[0].Placement.CardID != "card-b" {
		t.Fatalf("bookings=%+v errs=%v", bookings, errs)
	}
	policy := scheduling.Policy{Base: opts.Scorer}
	if opts.Policy != nil {
		policy = *opts.Policy
	}
	plan, err := (placement.Planner{
		Gate: opts.Gate, Checker: opts.Checker, Policy: policy,
		Topology: topo, Peers: opts.TopologyPeers, LinkWeights: opts.LinkWeights, LinkWeight: opts.LinkWeight,
	}).Decide(1_000, req.Pod, inventory, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Placement.CardID != bookings[0].Placement.CardID {
		t.Fatalf("placement=%q reservation=%q", plan.Placement.CardID, bookings[0].Placement.CardID)
	}
}

func TestPlanBackfillImprovesWaitAndIdleGap(t *testing.T) {
	opts := baseOptions(1_000)
	opts.Inventory = opts.Inventory[:1]
	opts.Commitments = []Commitment{{
		ID: "locked", CardID: "card-a", StartMillis: 2_000, EndMillis: 20_000,
		Slices: 1, MemoryMiB: 4096,
	}}
	req := testRequest("short", 1_000, 900)
	fill, errs := Plan([]Request{req}, opts)
	if len(errs) != 0 || len(fill) != 1 || fill[0].StartMillis != 1_000 ||
		fill[0].WaitMillis != 0 || fill[0].IdleGapMillis != 900 {
		t.Fatalf("backfill=%+v errs=%v", fill, errs)
	}
	baselineOpts := opts
	baselineOpts.DisableBackfill = true
	base, errs := Plan([]Request{req}, baselineOpts)
	if len(errs) != 0 || len(base) != 1 || base[0].StartMillis != 20_000 ||
		base[0].WaitMillis != 19_000 || base[0].IdleGapMillis != 0 {
		t.Fatalf("baseline=%+v errs=%v", base, errs)
	}
}

func TestQueueRejectsUnschedulableRequestWithEvent(t *testing.T) {
	q, _ := NewQueue("")
	opts := baseOptions(1_000)
	opts.Inventory = opts.Inventory[:1]
	req := testRequest("too-large", 1_000, 1_000)
	req.Pod.MemoryMiB = 8192
	if err := q.AddRequest(req); err != nil {
		t.Fatal(err)
	}
	bookings, events := q.Replan(opts)
	if len(bookings) != 0 || len(events) != 1 || events[0].Kind != EventRejected || events[0].RequestID != "too-large" {
		t.Fatalf("bookings=%+v events=%+v", bookings, events)
	}
	if len(q.Requests()) != 1 {
		t.Fatalf("rejected request was dropped: %+v", q.Requests())
	}
}

func TestQueueHoldFailureThenReplanMovesBooking(t *testing.T) {
	q, _ := NewQueue("")
	opts := baseOptions(1_000)
	if err := q.AddRequest(testRequest("r1", 1_000, 1_000)); err != nil {
		t.Fatal(err)
	}
	bookings, _ := q.Replan(opts)
	if len(bookings) != 1 || bookings[0].Placement.CardID != "card-a" {
		t.Fatalf("bookings=%+v", bookings)
	}
	client := &fakeHoldClient{fail: errors.New("admission conflict")}
	next := baseOptions(1_000)
	next.Inventory[0].Stale = true
	events, err := q.HoldDueAndReplan(context.Background(), 1_000, client, next)
	if err != nil {
		t.Fatal(err)
	}
	sawFail, sawChanged := false, false
	for _, event := range events {
		if event.Kind == EventHoldFail {
			sawFail = true
		}
		if event.Kind == EventChanged {
			sawChanged = true
		}
	}
	if !sawFail || !sawChanged {
		t.Fatalf("hold failure did not trigger replan: events=%+v", events)
	}
	bookings = q.Bookings()
	if len(bookings) != 1 || bookings[0].Placement.CardID != "card-b" {
		t.Fatalf("bookings=%+v", bookings)
	}
	client.fail = nil
	events, err = q.HoldDueAndReplan(context.Background(), 1_000, client, baseOptions(1_000))
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].Kind != EventHoldOK || events[0].Booking.Placement.CardID != "card-b" {
		t.Fatalf("events=%+v", events)
	}
}

func TestQueueCancelAndReleaseUnreservesHeldLease(t *testing.T) {
	q, _ := NewQueue("")
	if err := q.AddRequest(testRequest("r1", 1_000, 1_000)); err != nil {
		t.Fatal(err)
	}
	q.Replan(baseOptions(1_000))
	client := &fakeHoldClient{}
	q.HoldDue(context.Background(), 1_000, client)
	ok, events, err := q.CancelAndRelease(context.Background(), "r1", 1_100, client)
	if err != nil || !ok || len(events) != 1 || events[0].Kind != EventCancelled {
		t.Fatalf("ok=%v events=%+v err=%v", ok, events, err)
	}
	if len(client.released) != 1 || !strings.HasPrefix(client.released[0], "lease-held-1:reservation-cancel-") {
		t.Fatalf("released=%v", client.released)
	}
	if len(q.Requests()) != 0 {
		t.Fatalf("requests=%+v", q.Requests())
	}
	ok, _, err = q.CancelAndRelease(context.Background(), "r1", 1_200, client)
	if err != nil || ok || len(client.released) != 1 {
		t.Fatalf("second cancel ok=%v released=%v err=%v", ok, client.released, err)
	}
	// Active bookings must complete through lifecycle, not cancel.
	if err := q.AddRequest(testRequest("r2", 1_100, 1_000)); err != nil {
		t.Fatal(err)
	}
	q.Replan(baseOptions(1_100))
	client2 := &fakeHoldClient{}
	q.HoldDue(context.Background(), 1_100, client2)
	if _, err := q.SetStateSafe("r2", "active"); err != nil {
		t.Fatal(err)
	}
	ok, _, err = q.CancelAndRelease(context.Background(), "r2", 1_200, client2)
	if err != nil || ok || len(client2.released) != 0 {
		t.Fatalf("active cancel ok=%v released=%v err=%v", ok, client2.released, err)
	}
}

func TestQueueReplanReturnsPersistenceError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "reservations.json")
	q, err := NewQueue(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := q.AddRequest(testRequest("r1", 1_000, 1_000)); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	_, _, err = q.ReplanSafe(baseOptions(1_000))
	if err == nil {
		t.Fatal("ReplanSafe succeeded despite persistence failure")
	}
}
