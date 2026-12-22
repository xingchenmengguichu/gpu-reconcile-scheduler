package placement

import (
	"errors"
	"fmt"
	"math"
	"sort"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scheduling"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/topology"
)

var (
	ErrInvalidWindow = errors.New("placement: invalid reservation request")
	ErrNoWindow      = errors.New("placement: no capacity within the search horizon")
)

// WindowRequest is one reservation request evaluated over a future time window.
type WindowRequest struct {
	ID                  string
	Pod                 model.Pod
	EarliestStartMillis int64
	DurationMillis      int64
	Constraint          topology.Constraint
}

// WindowCommitment is locked occupancy not represented by a live lease. Its
// interval is half-open [StartMillis, EndMillis): capacity is occupied at
// StartMillis and released at EndMillis. Empty DeviceID/PartitionID covers the
// whole card; otherwise the commitment blocks the exact device or partition.
type WindowCommitment struct {
	ID          string
	CardID      string
	DeviceID    string
	PartitionID string
	StartMillis int64
	EndMillis   int64
	Slices      int
	MemoryMiB   int64
}

// WindowOptions configures one time-window planning pass. Gate, Checker,
// Policy, Topology, and LinkWeight are the same decision inputs used by
// Planner.Decide; reservation adds capacity/device timelines and earliest-start
// search on top.
type WindowOptions struct {
	NowMillis           int64
	HoldBeforeMillis    int64
	SearchHorizonMillis int64
	Gate                reconcile.Gate
	Checker             feasibility.Checker
	Policy              scheduling.Policy
	Topology            *topology.Topology
	Peers               []string
	LinkWeights         topology.Weights
	LinkWeight          float64
	Inventory           []model.Card
	Leases              []model.Lease
	Commitments         []WindowCommitment
	Devices             []Device
	// DisableBackfill schedules after existing commitments/leases instead of
	// filling earlier idle gaps. It exists for deterministic baseline
	// comparisons, not as a recommended scheduling policy.
	DisableBackfill bool
	// RespectHoldIntervals validates a candidate across the full hold and
	// execution interval [max(now, start-holdBefore), start+duration) instead
	// of only [start, end). Default false preserves the legacy projection.
	RespectHoldIntervals bool
	// StrictHardEnd keeps active leases blocking past HardEndMillis until
	// terminal occupancy evidence is observed. Default false preserves the
	// legacy hard-end projection.
	StrictHardEnd bool
}

// WindowBooking is one deterministic planned reservation window. StartMillis
// and EndMillis form the half-open execution interval [StartMillis, EndMillis);
// HoldStartMillis is the start of the capacity hold that must remain free until
// EndMillis.
type WindowBooking struct {
	RequestID           string
	Pod                 model.Pod
	Placement           model.Placement
	PoolID              string
	DeviceID            string
	PartitionID         string
	StartMillis         int64
	EndMillis           int64
	WaitMillis          int64
	RequestedLeadMillis int64
	ScheduledWaitMillis int64
	IdleGapMillis       int64
	HoldStartMillis     int64
	Score               float64
}

const (
	defaultWinHorizon = 24 * 60 * 60 * 1000
	defaultHoldBefore = 5 * 60 * 1000
)

// PlanWindows computes one booking per requested job in priority/deadline/
// arrival order. Accepted bookings are added as commitments so later jobs can
// backfill earlier idle gaps without overlapping planned windows.
func PlanWindows(requests []WindowRequest, opts WindowOptions) ([]WindowBooking, []error) {
	if opts.NowMillis < 0 || opts.HoldBeforeMillis < 0 || opts.SearchHorizonMillis < 0 {
		return nil, []error{fmt.Errorf("%w: options must be non-negative", ErrInvalidWindow)}
	}
	if opts.HoldBeforeMillis == 0 {
		opts.HoldBeforeMillis = defaultHoldBefore
	}
	if opts.SearchHorizonMillis == 0 {
		opts.SearchHorizonMillis = defaultWinHorizon
	}
	if opts.Gate.MarginMiB < 0 || opts.Gate.MaxAgeMillis < 0 ||
		opts.Gate.DeclaredMaxAgeMillis < 0 || opts.Gate.NowMillis < 0 {
		return nil, []error{fmt.Errorf("%w: gate values must be non-negative", ErrInvalidWindow)}
	}
	planner := Planner{
		Gate: opts.Gate, Checker: opts.Checker, Policy: opts.Policy,
		Topology: opts.Topology, Peers: opts.Peers, LinkWeights: opts.LinkWeights, LinkWeight: opts.LinkWeight,
	}
	if err := planner.Validate(); err != nil {
		return nil, []error{err}
	}
	ordered := append([]WindowRequest(nil), requests...)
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
	commitments := append([]WindowCommitment(nil), opts.Commitments...)
	bookings := make([]WindowBooking, 0, len(ordered))
	errs := make([]error, 0)
	for _, req := range ordered {
		booking, err := planWindowOne(req, opts, commitments, planner)
		if err != nil {
			errs = append(errs, fmt.Errorf("reservation %q: %w", req.ID, err))
			continue
		}
		bookings = append(bookings, booking)
		// A later request must not be planned into the hold window that locks
		// capacity before this booking starts. The commitment therefore begins
		// at HoldStartMillis, not at StartMillis.
		commitmentStart := booking.HoldStartMillis
		if commitmentStart <= 0 || commitmentStart > booking.StartMillis {
			commitmentStart = booking.StartMillis
		}
		commitments = append(commitments, WindowCommitment{
			ID: "booking:" + booking.RequestID, CardID: booking.Placement.CardID,
			DeviceID: booking.DeviceID, PartitionID: booking.PartitionID,
			StartMillis: commitmentStart, EndMillis: booking.EndMillis,
			Slices: booking.Pod.Slices, MemoryMiB: booking.Pod.MemoryMiB,
		})
	}
	return bookings, errs
}

func validateWindowRequest(req WindowRequest, opts WindowOptions) (int64, error) {
	if req.ID == "" || req.Pod.ID == "" {
		return 0, fmt.Errorf("%w: request and pod ids are required", ErrInvalidWindow)
	}
	if req.Pod.Slices <= 0 || req.Pod.MemoryMiB <= 0 {
		return 0, fmt.Errorf("%w: pod resources must be positive", ErrInvalidWindow)
	}
	duration := req.DurationMillis
	if duration == 0 {
		duration = req.Pod.DurationMillis
	}
	if duration <= 0 {
		return 0, fmt.Errorf("%w: duration must be positive", ErrInvalidWindow)
	}
	if req.EarliestStartMillis < 0 || req.Pod.DeadlineMillis < 0 {
		return 0, fmt.Errorf("%w: negative time", ErrInvalidWindow)
	}
	if req.EarliestStartMillis > opts.NowMillis+opts.SearchHorizonMillis {
		return 0, fmt.Errorf("%w: earliest start is beyond the search horizon", ErrInvalidWindow)
	}
	if len(opts.Inventory) == 0 {
		return 0, fmt.Errorf("%w: inventory is empty", ErrInvalidWindow)
	}
	return duration, nil
}

func planWindowOne(req WindowRequest, opts WindowOptions, commitments []WindowCommitment, planner Planner) (WindowBooking, error) {
	duration, err := validateWindowRequest(req, opts)
	if err != nil {
		return WindowBooking{}, err
	}
	now := opts.NowMillis
	earliest := now
	if req.EarliestStartMillis > earliest {
		earliest = req.EarliestStartMillis
	}
	horizonEnd := now + opts.SearchHorizonMillis
	if earliest > horizonEnd {
		return WindowBooking{}, ErrNoWindow
	}
	cards := append([]model.Card(nil), opts.Inventory...)
	sort.Slice(cards, func(i, j int) bool { return cards[i].ID < cards[j].ID })
	allowed := make(map[string]struct{})
	if opts.Topology != nil {
		if !opts.Topology.Valid() {
			return WindowBooking{}, fmt.Errorf("%w: invalid topology", ErrInvalidWindow)
		}
		for _, card := range cards {
			if !opts.Topology.Has(card.ID) {
				return WindowBooking{}, fmt.Errorf("%w: topology is missing card %q", ErrInvalidWindow, card.ID)
			}
		}
		if req.Constraint != (topology.Constraint{}) {
			filtered, err := opts.Topology.Filter(cardIDs(cards), req.Constraint)
			if err != nil {
				return WindowBooking{}, fmt.Errorf("%w: topology filter: %v", ErrInvalidWindow, err)
			}
			for _, id := range filtered {
				allowed[id] = struct{}{}
			}
		}
	} else if req.Constraint != (topology.Constraint{}) {
		return WindowBooking{}, fmt.Errorf("%w: topology constraint requires a topology", ErrInvalidWindow)
	}
	devicesByCard := make(map[string][]Device, len(opts.Devices))
	for _, device := range opts.Devices {
		if device.CardID == "" || device.DeviceID == "" {
			return WindowBooking{}, fmt.Errorf("%w: device requires card and device id", ErrInvalidWindow)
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
		booking WindowBooking
		cardID  string
	}
	var best *candidate
	var scoreErr error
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
		timeline := newWindowTimeline(effective, opts.Leases, commitments, card.ID, now, opts.Gate.MarginMiB, opts.StrictHardEnd)
		deviceTimeline := newWindowDeviceTimeline(opts.Leases, commitments, card.ID, now, opts.StrictHardEnd)
		searchStart := earliest
		if opts.DisableBackfill {
			blocked := false
			for _, c := range commitments {
				if c.CardID == card.ID && c.EndMillis > searchStart {
					searchStart = c.EndMillis
				}
			}
			for _, l := range opts.Leases {
				if l.State != model.LeasePending && l.State != model.LeaseActive {
					continue
				}
				if l.Placement.CardID != card.ID {
					continue
				}
				_, end, known := leaseWindow(l, now, opts.StrictHardEnd)
				if !known {
					blocked = true
					break
				}
				if end > searchStart {
					searchStart = end
				}
			}
			if blocked || searchStart > horizonEnd-duration {
				continue
			}
		}
		var start int64
		var ok bool
		var chosen Device
		if opts.RespectHoldIntervals {
			start, ok = timeline.earliestHoldSafe(searchStart, duration, horizonEnd, req.Pod.Slices, req.Pod.MemoryMiB, now, opts.HoldBeforeMillis)
			if !ok {
				continue
			}
			if len(opts.Devices) > 0 {
				devices := devicesByCard[card.ID]
				start, chosen, ok = earliestWithWindowDeviceHoldSafe(timeline, deviceTimeline, devices, searchStart, duration, horizonEnd, req.Pod.Slices, req.Pod.MemoryMiB, now, opts.HoldBeforeMillis)
				if !ok {
					continue
				}
			}
		} else {
			start, ok = timeline.earliest(searchStart, duration, horizonEnd, req.Pod.Slices, req.Pod.MemoryMiB)
			if !ok {
				continue
			}
			if len(opts.Devices) > 0 {
				devices := devicesByCard[card.ID]
				start, chosen, ok = earliestWithWindowDevice(timeline, deviceTimeline, devices, searchStart, duration, horizonEnd, req.Pod.Slices, req.Pod.MemoryMiB)
				if !ok {
					continue
				}
			}
		}
		if req.Pod.DeadlineMillis > 0 && start+duration > req.Pod.DeadlineMillis {
			continue
		}
		score, err := scoreWindowCard(planner, req, card, effective, timeline, start, opts)
		if err != nil {
			scoreErr = err
			continue
		}
		requestedLead := int64(0)
		if req.EarliestStartMillis > now {
			requestedLead = req.EarliestStartMillis - now
		}
		scheduledWait := start - earliest
		if scheduledWait < 0 {
			scheduledWait = 0
		}
		holdStart := start - opts.HoldBeforeMillis
		if holdStart < now {
			holdStart = now
		}
		booking := WindowBooking{
			RequestID: req.ID, Pod: req.Pod,
			Placement:   model.Placement{Node: card.Node, CardID: card.ID},
			StartMillis: start, EndMillis: start + duration,
			WaitMillis: scheduledWait, RequestedLeadMillis: requestedLead, ScheduledWaitMillis: scheduledWait,
			IdleGapMillis:   idleGapUsed(start, duration, card.ID, commitments),
			HoldStartMillis: holdStart, Score: score,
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
		if scoreErr != nil {
			return WindowBooking{}, fmt.Errorf("reservation score: %w", scoreErr)
		}
		return WindowBooking{}, ErrNoWindow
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

func scoreWindowCard(planner Planner, req WindowRequest, card model.Card, effective model.Card, timeline *windowTimeline, start int64, opts WindowOptions) (float64, error) {
	freeSlices, _ := timeline.availableAt(start)
	atStart := card
	atStart.UsedSlices = card.SliceCount - freeSlices
	if atStart.UsedSlices < 0 {
		atStart.UsedSlices = 0
	}
	if atStart.UsedSlices > card.SliceCount {
		atStart.UsedSlices = card.SliceCount
	}
	// Preserve the declared/measured gap while projecting known release/hold
	// events to the target start. Overwriting both fields with the minimum
	// capacity made the gap score term structurally zero in reservations.
	deltaMem := timeline.memDeltaAt(start)
	atStart.DeclaredFreeMiB = clampFree(effective.DeclaredFreeMiB+deltaMem, card.MemoryMiB)
	atStart.MeasuredFreeMiB = clampFree(effective.MeasuredFreeMiB+deltaMem, card.MemoryMiB)
	atStart.MeasuredUsedMiB = card.MemoryMiB - atStart.MeasuredFreeMiB
	if atStart.MeasuredUsedMiB < 0 {
		atStart.MeasuredUsedMiB = 0
	}
	inventory := make([]model.Card, len(opts.Inventory))
	for i, c := range opts.Inventory {
		if c.ID == card.ID {
			inventory[i] = atStart
		} else {
			inventory[i] = lease.EffectiveCard(c, opts.Leases)
		}
	}
	policy := planner.Policy
	if policy.Topology == nil {
		policy.Topology = planner.Topology
	}
	scores, err := policy.Score(scheduling.Request{Pod: req.Pod, Inventory: inventory, CandidateIDs: []string{card.ID}})
	if err != nil {
		return 0, err
	}
	base := 0.0
	if len(scores) == 1 {
		base = scores[0].Score
	}
	link := 0
	if planner.LinkWeight > 0 {
		ranked, err := planner.Topology.Rank(topology.Request{
			Candidates: []string{card.ID}, Peers: planner.Peers, Constraint: req.Constraint, Weights: planner.LinkWeights,
		})
		if err != nil {
			return 0, err
		}
		if len(ranked) == 1 {
			link = ranked[0].Score
		}
	}
	linkNormalized := float64(link) * 100 / float64(topology.ScoreMax)
	return (1-planner.LinkWeight)*base + planner.LinkWeight*linkNormalized, nil
}

func idleGapUsed(start, duration int64, cardID string, commitments []WindowCommitment) int64 {
	end := start + duration
	for _, c := range commitments {
		if c.CardID != cardID || c.StartMillis <= start {
			continue
		}
		if end <= c.StartMillis {
			return duration
		}
	}
	return 0
}

type windowDelta struct {
	slices int
	mem    int64
}

type windowTimeline struct {
	baseSlices int
	baseMem    int64
	events     map[int64]windowDelta
	times      []int64
}

// newWindowTimeline projects card free capacity over time around now. Event
// times are applied inclusively when querying capacity at that instant, so
// occupancy intervals are half-open: a lease/commitment ending at t frees its
// capacity at t. A live lease with an unknown end contributes no release event
// and keeps its committed capacity reserved conservatively.
func newWindowTimeline(effective model.Card, leases []model.Lease, commitments []WindowCommitment, cardID string, now int64, margin int64, strictHardEnd bool) *windowTimeline {
	baseSlices := effective.SliceCount - effective.UsedSlices
	if baseSlices < 0 {
		baseSlices = 0
	}
	// Match Planner.Decide exactly: margin protects the measured reading, while
	// declared free is checked without subtracting the same margin twice.
	baseMem := effective.DeclaredFreeMiB
	measuredAfterMargin := effective.MeasuredFreeMiB - margin
	if measuredAfterMargin < 0 {
		measuredAfterMargin = 0
	}
	if measuredAfterMargin < baseMem {
		baseMem = measuredAfterMargin
	}
	t := &windowTimeline{baseSlices: baseSlices, baseMem: baseMem, events: make(map[int64]windowDelta)}
	addEvent := func(at int64, d windowDelta) {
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
		if l.Placement.CardID != cardID {
			continue
		}
		start, end, known := leaseWindow(l, now, strictHardEnd)
		if !known || end <= now {
			// A live lease whose end is unknown or already passed still owns
			// the device until an explicit release is observed.
			continue
		}
		_ = start
		addEvent(end, windowDelta{slices: l.Slices, mem: l.MemoryMiB})
	}
	for _, c := range commitments {
		if c.CardID != cardID || c.EndMillis <= now {
			continue
		}
		if c.StartMillis <= now {
			t.baseSlices -= c.Slices
			t.baseMem -= c.MemoryMiB
		} else {
			addEvent(c.StartMillis, windowDelta{slices: -c.Slices, mem: -c.MemoryMiB})
		}
		addEvent(c.EndMillis, windowDelta{slices: c.Slices, mem: c.MemoryMiB})
	}
	t.times = sortedWindowTimes(t.events)
	return t
}

// leaseWindow returns the occupancy interval known for a live lease. A
// reservation hold carries ScheduledStartMillis/ScheduledEndMillis and holds
// capacity from its creation (StartMillis) through ScheduledEndMillis. Legacy
// leases estimate the end from activation/start plus DurationMillis, and
// unknown-duration leases have no release event. With strictHardEnd an active
// lease has no projected release at HardEndMillis and blocks conservatively
// until a terminal state is observed.
func leaseWindow(l model.Lease, now int64, strictHardEnd bool) (start, end int64, known bool) {
	start = l.ActivationMillis
	if start <= 0 {
		start = l.StartMillis
	}
	if l.State == model.LeaseActive {
		if strictHardEnd {
			if start <= 0 {
				start = now
			}
			return start, math.MaxInt64, false
		}
		// Active occupancy is never released merely because a planned end was
		// reached. Only an explicitly enforceable hard end may bound the
		// projection; after that end the live lease still blocks until it is
		// actually completed or aborted.
		if l.HardEndMillis > 0 && l.HardEndMillis > now {
			if start <= 0 {
				start = now
			}
			return start, l.HardEndMillis, l.HardEndMillis >= start
		}
		return start, math.MaxInt64, false
	}
	if l.ScheduledEndMillis > 0 {
		if l.StartMillis > 0 {
			start = l.StartMillis
		}
		if start <= 0 {
			start = now
		}
		return start, l.ScheduledEndMillis, l.ScheduledEndMillis >= start
	}
	if l.DurationMillis <= 0 {
		return 0, math.MaxInt64, false
	}
	if start <= 0 {
		start = now
	}
	return start, start + l.DurationMillis, true
}

func sortedWindowTimes(events map[int64]windowDelta) []int64 {
	times := make([]int64, 0, len(events))
	for at := range events {
		times = append(times, at)
	}
	sort.Slice(times, func(i, j int) bool { return times[i] < times[j] })
	return times
}

func (t *windowTimeline) memDeltaAt(at int64) int64 {
	var delta int64
	for _, eventAt := range t.times {
		if eventAt > at {
			break
		}
		delta += t.events[eventAt].mem
	}
	return delta
}

func clampFree(value, total int64) int64 {
	if value < 0 {
		return 0
	}
	if total > 0 && value > total {
		return total
	}
	return value
}

// availableAt returns free slices and memory at instant at, applying every
// event whose time is <= at; an occupancy ending at at is therefore already
// released.
func (t *windowTimeline) availableAt(at int64) (int, int64) {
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

// fits checks that a pod of slices/memory fits across the half-open interval
// [at, at+duration), sampling every capacity event inside that interval.
func (t *windowTimeline) fits(at, duration int64, slices int, mem int64) bool {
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

// fitsInterval checks capacity across the half-open interval [start, end).
func (t *windowTimeline) fitsInterval(start, end int64, slices int, mem int64) bool {
	if availSlices, availMem := t.availableAt(start); availSlices < slices || availMem < mem {
		return false
	}
	for _, eventAt := range t.times {
		if eventAt <= start {
			continue
		}
		if eventAt >= end {
			break
		}
		if availSlices, availMem := t.availableAt(eventAt); availSlices < slices || availMem < mem {
			return false
		}
	}
	return true
}

func holdWindowStart(start, now, holdBefore int64) int64 {
	holdStart := start - holdBefore
	if holdStart < now {
		holdStart = now
	}
	return holdStart
}

func (t *windowTimeline) fitsHoldSafe(start, duration, now, holdBefore int64, slices int, mem int64) bool {
	return t.fitsInterval(holdWindowStart(start, now, holdBefore), start+duration, slices, mem)
}

func (t *windowTimeline) earliest(earliest, duration, horizonEnd int64, slices int, mem int64) (int64, bool) {
	candidates := []int64{earliest}
	for _, at := range t.times {
		if at > earliest && at <= horizonEnd-duration {
			candidates = append(candidates, at)
		}
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i] < candidates[j] })
	last := int64(-1)
	for _, at := range candidates {
		if at == last || at+duration > horizonEnd {
			continue
		}
		last = at
		if t.fits(at, duration, slices, mem) {
			return at, true
		}
	}
	return 0, false
}

// earliestHoldSafe finds the earliest start whose hold and execution interval
// fits. Candidates include capacity release/commitment events and the start
// that places the hold boundary exactly at each event.
func (t *windowTimeline) earliestHoldSafe(earliest, duration, horizonEnd int64, slices int, mem int64, now, holdBefore int64) (int64, bool) {
	candidates := []int64{earliest}
	latest := horizonEnd - duration
	addCandidate := func(at int64) {
		if at > earliest && at <= latest {
			candidates = append(candidates, at)
		}
	}
	for _, at := range t.times {
		addCandidate(at)
		addCandidate(at + holdBefore)
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i] < candidates[j] })
	last := int64(-1)
	for _, at := range candidates {
		if at == last || at+duration > horizonEnd {
			continue
		}
		last = at
		if t.fitsHoldSafe(at, duration, now, holdBefore, slices, mem) {
			return at, true
		}
	}
	return 0, false
}

type windowDeviceBusy struct {
	deviceKey    string
	partitionKey string
	cardLevel    bool
	start        int64
	end          int64
}

type windowDeviceTimeline struct {
	busy []windowDeviceBusy
}

func newWindowDeviceTimeline(leases []model.Lease, commitments []WindowCommitment, cardID string, now int64, strictHardEnd bool) *windowDeviceTimeline {
	t := &windowDeviceTimeline{}
	for _, l := range leases {
		if l.State != model.LeasePending && l.State != model.LeaseActive {
			continue
		}
		if l.Placement.CardID != cardID {
			continue
		}
		start, end, known := leaseWindow(l, now, strictHardEnd)
		if !known || end <= now {
			// A live lease whose end is unknown or already passed still owns
			// the device until an explicit release is observed.
			end = math.MaxInt64
		}
		if start <= 0 {
			start = now
		}
		busy := windowDeviceBusy{start: start, end: end}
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
		busy := windowDeviceBusy{start: c.StartMillis, end: c.EndMillis}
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

func (t *windowDeviceTimeline) deviceFree(device Device, start, duration int64) bool {
	return t.deviceFreeInterval(device, start, start+duration)
}

func (t *windowDeviceTimeline) deviceFreeInterval(device Device, start, end int64) bool {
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

func earliestWithWindowDevice(timeline *windowTimeline, deviceTimeline *windowDeviceTimeline, candidates []Device,
	earliest, duration, horizonEnd int64, slices int, mem int64) (int64, Device, bool) {
	if len(candidates) == 0 {
		return 0, Device{}, false
	}
	times := []int64{earliest}
	for _, at := range timeline.times {
		if at > earliest && at <= horizonEnd-duration {
			times = append(times, at)
		}
	}
	for _, busy := range deviceTimeline.busy {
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
			if !device.Healthy || !device.fits(slices, mem) || device.ReadyAtMillis > at || device.ClaimUID != "" {
				continue
			}
			if deviceTimeline.deviceFree(device, at, duration) {
				return at, device, true
			}
		}
	}
	return 0, Device{}, false
}

func earliestWithWindowDeviceHoldSafe(timeline *windowTimeline, deviceTimeline *windowDeviceTimeline, candidates []Device,
	earliest, duration, horizonEnd int64, slices int, mem int64, now, holdBefore int64) (int64, Device, bool) {
	if len(candidates) == 0 {
		return 0, Device{}, false
	}
	latest := horizonEnd - duration
	times := []int64{earliest}
	addTime := func(at int64) {
		if at > earliest && at <= latest {
			times = append(times, at)
		}
	}
	for _, at := range timeline.times {
		addTime(at)
		addTime(at + holdBefore)
	}
	for _, busy := range deviceTimeline.busy {
		addTime(busy.end)
		addTime(busy.end + holdBefore)
	}
	for _, device := range candidates {
		addTime(device.ReadyAtMillis)
	}
	sort.Slice(times, func(i, j int) bool { return times[i] < times[j] })
	last := int64(-1)
	for _, at := range times {
		if at == last || at+duration > horizonEnd {
			continue
		}
		last = at
		holdStart := holdWindowStart(at, now, holdBefore)
		if !timeline.fitsInterval(holdStart, at+duration, slices, mem) {
			continue
		}
		for _, device := range candidates {
			if !device.Healthy || !device.fits(slices, mem) || device.ReadyAtMillis > at || device.ClaimUID != "" {
				continue
			}
			if deviceTimeline.deviceFreeInterval(device, holdStart, at+duration) {
				return at, device, true
			}
		}
	}
	return 0, Device{}, false
}
