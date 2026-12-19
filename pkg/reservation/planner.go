// Package reservation plans future GPU start windows from reconciliation,
// feasibility, scoring, topology constraints, live leases, and locked
// commitments. A plan is an estimate until a caller creates a pending lease in
// the hold window; it does not reserve capacity by itself.
package reservation

import (
	"errors"
	"fmt"
	"math"
	"sort"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/placement"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/topology"
)

var (
	ErrInvalidRequest = errors.New("reservation: invalid request")
	ErrNoCapacity     = errors.New("reservation: no capacity within the search horizon")
)

// Request is one queued reservation request. DurationMillis must be positive.
// Contact is optional user-supplied notification data and is never logged by
// this package.
type Request struct {
	ID                  string
	Pod                 model.Pod
	EarliestStartMillis int64
	DurationMillis      int64
	Contact             string
	TopologyConstraint  topology.Constraint
}

// Commitment is already locked occupancy not represented by a live lease (for
// example a held future window). Interval is half-open [StartMillis, EndMillis).
type Commitment struct {
	ID          string
	CardID      string
	DeviceID    string
	PartitionID string
	StartMillis int64
	EndMillis   int64
	Slices      int
	MemoryMiB   int64
}

// Booking is the earliest feasible planned window for a request. State is
// "planned"; a controller changes it to "held" or "active" after creating a
// pending/active lease.
type Booking struct {
	RequestID       string
	Pod             model.Pod
	Placement       model.Placement
	PoolID          string
	DeviceID        string
	PartitionID     string
	StartMillis     int64
	EndMillis       int64
	WaitMillis      int64
	HoldStartMillis int64
	Score           float64
	State           string
	LeaseID         string
	Contact         string
	CreatedAtMillis int64
}

// Options configures one planner pass.
type Options struct {
	NowMillis           int64
	HoldBeforeMillis    int64
	SearchHorizonMillis int64
	MarginMiB           int64
	Gate                reconcile.Gate
	Checker             feasibility.Checker
	Scorer              scoring.Scorer
	Topology            *topology.Topology
	Inventory           []model.Card
	Leases              []model.Lease
	Commitments         []Commitment
	Devices             []placement.Device
}

const (
	defaultHorizonMillis = 24 * 60 * 60 * 1000
	defaultHoldBefore    = 5 * 60 * 1000
)

// Plan computes one booking for every request in priority/deadline/arrival
// order. Accepted bookings are added to the in-memory calendar so later
// requests can backfill earlier idle gaps but cannot overlap a planned window.
// Errors are returned per request; successful bookings are still returned.
func Plan(requests []Request, opts Options) ([]Booking, []error) {
	if opts.NowMillis < 0 || opts.HoldBeforeMillis < 0 || opts.SearchHorizonMillis < 0 || opts.MarginMiB < 0 {
		return nil, []error{fmt.Errorf("%w: options must be non-negative", ErrInvalidRequest)}
	}
	if opts.HoldBeforeMillis == 0 {
		opts.HoldBeforeMillis = defaultHoldBefore
	}
	if opts.SearchHorizonMillis == 0 {
		opts.SearchHorizonMillis = defaultHorizonMillis
	}
	if opts.Gate.MaxAgeMillis < 0 {
		return nil, []error{fmt.Errorf("%w: negative gate max age", ErrInvalidRequest)}
	}
	if opts.Scorer.Weights.Interference < 0 || opts.Scorer.Weights.Gap < 0 || opts.Scorer.Weights.Packing < 0 ||
		math.IsNaN(opts.Scorer.Weights.Interference) || math.IsNaN(opts.Scorer.Weights.Gap) || math.IsNaN(opts.Scorer.Weights.Packing) {
		return nil, []error{fmt.Errorf("%w: invalid scorer weights", ErrInvalidRequest)}
	}
	ordered := append([]Request(nil), requests...)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].Pod.Priority != ordered[j].Pod.Priority {
			return ordered[i].Pod.Priority > ordered[j].Pod.Priority
		}
		di, dj := ordered[i].Pod.DeadlineMillis, ordered[j].Pod.DeadlineMillis
		if di != 0 || dj != 0 {
			if di == 0 {
				return false
			}
			if dj == 0 {
				return true
			}
			if di != dj {
				return di < dj
			}
		}
		if ordered[i].EarliestStartMillis != ordered[j].EarliestStartMillis {
			return ordered[i].EarliestStartMillis < ordered[j].EarliestStartMillis
		}
		return ordered[i].ID < ordered[j].ID
	})
	commitments := append([]Commitment(nil), opts.Commitments...)
	bookings := make([]Booking, 0, len(ordered))
	errs := make([]error, 0)
	for _, req := range ordered {
		booking, err := planOne(req, opts, commitments)
		if err != nil {
			errs = append(errs, fmt.Errorf("reservation %q: %w", req.ID, err))
			continue
		}
		bookings = append(bookings, booking)
		commitments = append(commitments, Commitment{
			ID: "booking:" + booking.RequestID, CardID: booking.Placement.CardID,
			DeviceID: booking.DeviceID, PartitionID: booking.PartitionID,
			StartMillis: booking.StartMillis, EndMillis: booking.EndMillis,
			Slices: booking.Pod.Slices, MemoryMiB: booking.Pod.MemoryMiB,
		})
	}
	return bookings, errs
}

func validateRequest(req Request, opts Options) (int64, error) {
	if req.ID == "" {
		return 0, fmt.Errorf("%w: request id is required", ErrInvalidRequest)
	}
	if req.Pod.ID == "" {
		return 0, fmt.Errorf("%w: pod id is required", ErrInvalidRequest)
	}
	if req.Pod.Slices <= 0 || req.Pod.MemoryMiB <= 0 {
		return 0, fmt.Errorf("%w: pod resources must be positive", ErrInvalidRequest)
	}
	duration := req.DurationMillis
	if duration == 0 {
		duration = req.Pod.DurationMillis
	}
	if duration <= 0 {
		return 0, fmt.Errorf("%w: duration must be positive", ErrInvalidRequest)
	}
	if req.EarliestStartMillis < 0 || req.Pod.DeadlineMillis < 0 {
		return 0, fmt.Errorf("%w: negative time", ErrInvalidRequest)
	}
	if req.EarliestStartMillis > opts.NowMillis+opts.SearchHorizonMillis {
		return 0, fmt.Errorf("%w: earliest start is beyond the search horizon", ErrInvalidRequest)
	}
	if req.Pod.DeadlineMillis > 0 && req.EarliestStartMillis+duration > req.Pod.DeadlineMillis && req.EarliestStartMillis > opts.NowMillis {
		return 0, fmt.Errorf("%w: request cannot finish before its deadline", ErrInvalidRequest)
	}
	if len(opts.Inventory) == 0 {
		return 0, fmt.Errorf("%w: inventory is empty", ErrInvalidRequest)
	}
	return duration, nil
}

func planOne(req Request, opts Options, commitments []Commitment) (Booking, error) {
	duration, err := validateRequest(req, opts)
	if err != nil {
		return Booking{}, err
	}
	now := opts.NowMillis
	earliest := now
	if req.EarliestStartMillis > earliest {
		earliest = req.EarliestStartMillis
	}
	horizonEnd := now + opts.SearchHorizonMillis
	if earliest > horizonEnd {
		return Booking{}, ErrNoCapacity
	}
	cards := append([]model.Card(nil), opts.Inventory...)
	sort.Slice(cards, func(i, j int) bool { return cards[i].ID < cards[j].ID })
	allowed := make(map[string]struct{})
	if opts.Topology != nil {
		if !opts.Topology.Valid() {
			return Booking{}, fmt.Errorf("%w: invalid topology", ErrInvalidRequest)
		}
		for _, card := range cards {
			if !opts.Topology.Has(card.ID) {
				return Booking{}, fmt.Errorf("%w: topology is missing card %q", ErrInvalidRequest, card.ID)
			}
		}
		if req.TopologyConstraint != (topology.Constraint{}) {
			filtered, err := opts.Topology.Filter(cardIDs(cards), req.TopologyConstraint)
			if err != nil {
				return Booking{}, fmt.Errorf("%w: topology filter: %v", ErrInvalidRequest, err)
			}
			for _, id := range filtered {
				allowed[id] = struct{}{}
			}
		}
	}
	devicesByCard := make(map[string][]placement.Device, len(opts.Devices))
	for _, device := range opts.Devices {
		if device.CardID == "" || device.DeviceID == "" {
			return Booking{}, fmt.Errorf("%w: device requires card and device id", ErrInvalidRequest)
		}
		devicesByCard[device.CardID] = append(devicesByCard[device.CardID], device)
	}
	for id := range devicesByCard {
		sort.Slice(devicesByCard[id], func(i, j int) bool {
			a, b := devicesByCard[id][i], devicesByCard[id][j]
			if a.PoolID != b.PoolID {
				return a.PoolID < b.PoolID
			}
			return a.DeviceID < b.DeviceID
		})
	}

	type candidate struct {
		booking Booking
		cardID  string
	}
	var best *candidate
	for _, card := range cards {
		if len(allowed) > 0 {
			if _, ok := allowed[card.ID]; !ok {
				continue
			}
		}
		effective := lease.EffectiveCard(card, opts.Leases)
		capacityCard := card
		capacityCard.UsedSlices = 0
		capacityCard.DeclaredFreeMiB = card.MemoryMiB
		capacityCard.MeasuredFreeMiB = card.MemoryMiB
		gate := opts.Gate
		gate.NowMillis = now
		if decision := gate.Check(req.Pod, capacityCard); !decision.Admit {
			continue
		}
		if decision := opts.Checker.Check(req.Pod, capacityCard); !decision.Admit {
			continue
		}
		timeline := newTimeline(effective, opts.Leases, commitments, card.ID, now, opts.MarginMiB)
		deviceTimeline := newDeviceTimeline(opts.Leases, commitments, card.ID, now)
		start, ok := timeline.earliest(earliest, duration, horizonEnd, req.Pod.Slices, req.Pod.MemoryMiB)
		if !ok {
			continue
		}
		var chosen placement.Device
		if len(opts.Devices) > 0 {
			start, chosen, ok = earliestWithDevice(timeline, deviceTimeline, devicesByCard[card.ID], earliest, duration, horizonEnd, req.Pod.Slices, req.Pod.MemoryMiB)
			if !ok {
				continue
			}
		}
		if req.Pod.DeadlineMillis > 0 && start+duration > req.Pod.DeadlineMillis {
			continue
		}
		if start > horizonEnd || start+duration > horizonEnd {
			continue
		}
		score := opts.Scorer.Score(req.Pod, effective)
		holdStart := start - opts.HoldBeforeMillis
		if holdStart < now {
			holdStart = now
		}
		booking := Booking{
			RequestID: req.ID, Pod: req.Pod,
			Placement:   model.Placement{Node: card.Node, CardID: card.ID},
			StartMillis: start, EndMillis: start + duration,
			WaitMillis: start - now, HoldStartMillis: holdStart,
			Score: score, State: "planned", Contact: req.Contact, CreatedAtMillis: now,
		}
		if len(opts.Devices) > 0 {
			booking.PoolID = chosen.PoolID
			booking.DeviceID = chosen.DeviceID
			booking.PartitionID = chosen.PartitionID
		}
		if best == nil || start < best.booking.StartMillis ||
			(start == best.booking.StartMillis && score > best.booking.Score) ||
			(start == best.booking.StartMillis && score == best.booking.Score && card.ID < best.cardID) {
			best = &candidate{booking: booking, cardID: card.ID}
		}
	}
	if best == nil {
		return Booking{}, ErrNoCapacity
	}
	return best.booking, nil
}

func cardIDs(cards []model.Card) []string {
	out := make([]string, len(cards))
	for i, card := range cards {
		out[i] = card.ID
	}
	return out
}

type delta struct {
	slices int
	mem    int64
}

type timeline struct {
	baseSlices int
	baseMem    int64
	events     map[int64]delta
	times      []int64
}

func newTimeline(effective model.Card, leases []model.Lease, commitments []Commitment, cardID string, now int64, margin int64) *timeline {
	baseSlices := effective.SliceCount - effective.UsedSlices
	if baseSlices < 0 {
		baseSlices = 0
	}
	baseMem := effective.DeclaredFreeMiB
	if effective.MeasuredFreeMiB < baseMem {
		baseMem = effective.MeasuredFreeMiB
	}
	baseMem -= margin
	if baseMem < 0 {
		baseMem = 0
	}
	t := &timeline{baseSlices: baseSlices, baseMem: baseMem, events: make(map[int64]delta)}
	addEvent := func(at int64, d delta) {
		if at <= now {
			return
		}
		current := t.events[at]
		current.slices += d.slices
		current.mem += d.mem
		t.events[at] = current
	}
	for _, l := range leases {
		if l.State != model.LeasePending && l.State != model.LeaseActive {
			continue
		}
		if l.Placement.CardID != cardID || l.DurationMillis <= 0 {
			continue
		}
		start := l.ActivationMillis
		if start <= 0 {
			start = l.StartMillis
		}
		end := start + l.DurationMillis
		if end > now {
			addEvent(end, delta{slices: l.Slices, mem: l.MemoryMiB})
		}
	}
	for _, c := range commitments {
		if c.CardID != cardID || c.EndMillis <= now {
			continue
		}
		if c.StartMillis <= now {
			t.baseSlices -= c.Slices
			t.baseMem -= c.MemoryMiB
		} else {
			addEvent(c.StartMillis, delta{slices: -c.Slices, mem: -c.MemoryMiB})
		}
		addEvent(c.EndMillis, delta{slices: c.Slices, mem: c.MemoryMiB})
	}
	t.times = sortedTimes(t.events)
	return t
}

func sortedTimes(events map[int64]delta) []int64 {
	times := make([]int64, 0, len(events))
	for at := range events {
		times = append(times, at)
	}
	sort.Slice(times, func(i, j int) bool { return times[i] < times[j] })
	return times
}

func (t *timeline) availableAt(at int64) (int, int64) {
	slices, mem := t.baseSlices, t.baseMem
	for _, eventAt := range t.times {
		if eventAt > at {
			break
		}
		d := t.events[eventAt]
		slices += d.slices
		mem += d.mem
	}
	if slices < 0 {
		slices = 0
	}
	if mem < 0 {
		mem = 0
	}
	return slices, mem
}

func (t *timeline) fits(at, duration int64, slices int, mem int64) bool {
	if availSlices, availMem := t.availableAt(at); availSlices < slices || availMem < mem {
		return false
	}
	for _, eventAt := range t.times {
		if eventAt <= at {
			continue
		}
		if eventAt >= at+duration {
			break
		}
		if availSlices, availMem := t.availableAt(eventAt); availSlices < slices || availMem < mem {
			return false
		}
	}
	return true
}

func (t *timeline) earliest(earliest, duration, horizonEnd int64, slices int, mem int64) (int64, bool) {
	candidates := []int64{earliest}
	for _, at := range t.times {
		if at > earliest && at <= horizonEnd-duration {
			candidates = append(candidates, at)
		}
	}
	for _, at := range candidates {
		if at+duration > horizonEnd {
			continue
		}
		if t.fits(at, duration, slices, mem) {
			return at, true
		}
	}
	return 0, false
}

func earliestWithDevice(timeline *timeline, devices *deviceTimeline, candidates []placement.Device,
	earliest, duration, horizonEnd int64, slices int, mem int64) (int64, placement.Device, bool) {
	if len(candidates) == 0 {
		return 0, placement.Device{}, false
	}
	times := []int64{earliest}
	for _, at := range timeline.times {
		if at > earliest && at <= horizonEnd-duration {
			times = append(times, at)
		}
	}
	for _, busy := range devices.busy {
		if busy.end > earliest && busy.end <= horizonEnd-duration {
			times = append(times, busy.end)
		}
	}
	for _, device := range candidates {
		if device.ReadyAtMillis > earliest && device.ReadyAtMillis <= horizonEnd-duration {
			times = append(times, device.ReadyAtMillis)
		}
	}
	sort.Slice(times, func(i, j int) bool { return times[i] < times[j] })
	last := int64(-1)
	for _, at := range times {
		if at == last || at+duration > horizonEnd {
			continue
		}
		last = at
		if !timeline.fits(at, duration, slices, mem) {
			continue
		}
		for _, device := range candidates {
			if !device.Healthy || device.ReadyAtMillis > at || device.ClaimUID != "" {
				continue
			}
			if devices.deviceFree(device, at, duration) {
				return at, device, true
			}
		}
	}
	return 0, placement.Device{}, false
}

type deviceTimeline struct {
	busy []deviceBusy
}

type deviceBusy struct {
	deviceKey    string
	partitionKey string
	cardLevel    bool
	start        int64
	end          int64
}

func newDeviceTimeline(leases []model.Lease, commitments []Commitment, cardID string, now int64) *deviceTimeline {
	t := &deviceTimeline{}
	for _, l := range leases {
		if l.State != model.LeasePending && l.State != model.LeaseActive {
			continue
		}
		if l.Placement.CardID != cardID {
			continue
		}
		start := l.ActivationMillis
		if start <= 0 {
			start = l.StartMillis
		}
		end := int64(math.MaxInt64)
		if l.DurationMillis > 0 {
			end = start + l.DurationMillis
		}
		if end <= now {
			continue
		}
		busy := deviceBusy{start: start, end: end}
		if l.DeviceID == "" && l.PartitionID == "" {
			busy.cardLevel = true
		} else {
			busy.deviceKey = l.DeviceID
			if l.PartitionID != "" {
				busy.partitionKey = "partition:" + l.PartitionID
			}
		}
		t.busy = append(t.busy, busy)
	}
	for _, c := range commitments {
		if c.CardID != cardID || c.EndMillis <= now {
			continue
		}
		busy := deviceBusy{start: c.StartMillis, end: c.EndMillis}
		if c.DeviceID == "" && c.PartitionID == "" {
			busy.cardLevel = true
		} else {
			busy.deviceKey = c.DeviceID
			if c.PartitionID != "" {
				busy.partitionKey = "partition:" + c.PartitionID
			}
		}
		t.busy = append(t.busy, busy)
	}
	return t
}

func (t *deviceTimeline) deviceFree(device placement.Device, start, duration int64) bool {
	end := start + duration
	identity := device.DeviceID
	if device.PoolID != "" {
		identity = device.PoolID + "/" + device.DeviceID
	}
	partition := ""
	if device.PartitionID != "" {
		partition = "partition:" + device.PartitionID
	}
	for _, busy := range t.busy {
		if busy.start >= end || busy.end <= start {
			continue
		}
		if busy.cardLevel {
			return false
		}
		if busy.deviceKey != "" && (busy.deviceKey == identity || busy.deviceKey == device.DeviceID) {
			return false
		}
		if partition != "" && busy.partitionKey == partition {
			return false
		}
	}
	return true
}
