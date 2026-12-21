package main

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/placement"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reservation"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scheduling"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/topology"
)

func runGrid(fixed scenario) []runRow {
	rows := make([]runRow, 0, len(backfillArms)*len(holdBeforeLevelsMillis)*len(durationLevelsMillis)*len(loadLevels)*len(seeds))
	for _, arm := range backfillArms {
		for _, holdBefore := range holdBeforeLevelsMillis {
			for _, duration := range durationLevelsMillis {
				for _, load := range loadLevels {
					for _, seed := range seeds {
						rows = append(rows, runOnce(arm, holdBefore, duration, load, seed, fixed))
					}
				}
			}
		}
	}
	return rows
}

func planOptions(arm backfillArm, holdBeforeMillis int64, fixed scenario) reservation.Options {
	policy := &scheduling.Policy{
		Base: scoring.Scorer{Weights: scoring.Weights{Interference: 1, Gap: 1, Packing: 0.5}},
	}
	return reservation.Options{
		NowMillis:           nowMillis,
		HoldBeforeMillis:    holdBeforeMillis,
		SearchHorizonMillis: horizonMillis,
		Gate:                reconcile.Gate{MarginMiB: gateMarginMiB, MaxAgeMillis: maxSampleAgeMillis},
		Checker:             feasibility.Checker{},
		Policy:              policy,
		Topology:            fixed.topology,
		Inventory:           fixed.cards,
		Leases:              fixed.leases,
		Commitments:         fixed.commitments,
		Devices:             fixed.devices,
		DisableBackfill:     arm.disable,
	}
}

func runOnce(arm backfillArm, holdBeforeMillis, durationMillis int64, load int, seed int64, fixed scenario) runRow {
	requests := buildRequests(seed, durationMillis)[:load]
	options := planOptions(arm, holdBeforeMillis, fixed)
	bookings, errs := reservation.Plan(requests, options)
	overlapViolations, activeNoHardEndViolations := checkOccupancyAndOverlap(fixed, options, bookings)
	consistencyViolations := checkConsistency(requests, bookings, errs, options, fixed)
	utilizationPercent, commitmentCoveragePercent := computeUtilization(
		fixed, bookings, options.NowMillis, options.NowMillis+options.SearchHorizonMillis,
	)

	placed := len(bookings)
	var scheduledWaitSum, requestedLeadSum, idleGapSum int64
	backfillUsedCount := 0
	for _, booking := range bookings {
		scheduledWaitSum += booking.ScheduledWaitMillis
		requestedLeadSum += booking.RequestedLeadMillis
		idleGapSum += booking.IdleGapMillis
		if booking.IdleGapMillis > 0 {
			backfillUsedCount++
		}
	}
	bookingByRequest := make(map[string]reservation.Booking, placed)
	for _, booking := range bookings {
		bookingByRequest[booking.RequestID] = booking
	}
	deadlineMisses := 0
	for _, request := range requests {
		if request.Pod.DeadlineMillis <= 0 {
			continue
		}
		booking, ok := bookingByRequest[request.ID]
		if !ok || booking.EndMillis > request.Pod.DeadlineMillis {
			deadlineMisses++
		}
	}
	mean := func(sum int64) float64 {
		if placed == 0 {
			return 0
		}
		return float64(sum) / float64(placed)
	}
	return runRow{
		backfill:                  arm.name,
		holdBeforeMillis:          holdBeforeMillis,
		durationMillis:            durationMillis,
		loadRequests:              load,
		seed:                      seed,
		requests:                  len(requests),
		placed:                    placed,
		rejected:                  len(requests) - placed,
		deadlineMisses:            deadlineMisses,
		scheduledWaitMeanMillis:   mean(scheduledWaitSum),
		requestedLeadMeanMillis:   mean(requestedLeadSum),
		idleGapMeanMillis:         mean(idleGapSum),
		backfillUsedCount:         backfillUsedCount,
		utilizationPercent:        utilizationPercent,
		commitmentCoveragePercent: commitmentCoveragePercent,
		overlapViolations:         overlapViolations,
		consistencyViolations:     consistencyViolations,
		activeNoHardEndViolations: activeNoHardEndViolations,
	}
}

func summarizeGrid(runs []runRow) []cellRow {
	type cellKey struct {
		backfill     string
		holdBefore   int64
		duration     int64
		loadRequests int
	}
	grouped := make(map[cellKey][]runRow)
	byKeySeed := make(map[cellKey]map[int64]runRow)
	for _, run := range runs {
		key := cellKey{run.backfill, run.holdBeforeMillis, run.durationMillis, run.loadRequests}
		grouped[key] = append(grouped[key], run)
		if byKeySeed[key] == nil {
			byKeySeed[key] = make(map[int64]runRow)
		}
		byKeySeed[key][run.seed] = run
	}
	cells := make([]cellRow, 0, len(backfillArms)*len(holdBeforeLevelsMillis)*len(durationLevelsMillis)*len(loadLevels))
	for _, arm := range backfillArms {
		for _, holdBefore := range holdBeforeLevelsMillis {
			for _, duration := range durationLevelsMillis {
				for _, load := range loadLevels {
					key := cellKey{arm.name, holdBefore, duration, load}
					group := grouped[key]
					row := summarizeCell(key.backfill, key.holdBefore, key.duration, key.loadRequests, group)
					if arm.name == "on" {
						offKey := cellKey{"off", holdBefore, duration, load}
						offGroup := grouped[offKey]
						better, ties, worse := 0, 0, 0
						offBySeed := byKeySeed[offKey]
						for _, onRun := range group {
							offRun, ok := offBySeed[onRun.seed]
							if !ok {
								continue
							}
							difference := onRun.scheduledWaitMeanMillis - offRun.scheduledWaitMeanMillis
							switch {
							case math.Abs(difference) < 1e-9:
								ties++
							case difference < 0:
								better++
							default:
								worse++
							}
						}
						row.waitPairedVsNoBackfill = fmt.Sprintf("%d/%d/%d", better, ties, worse)
						offWait := meanRunField(offGroup, func(run runRow) float64 { return run.scheduledWaitMeanMillis })
						if row.scheduledWaitMeanMillis <= offWait+1e-9 {
							row.h1WaitVerdict = "pass"
						} else {
							row.h1WaitVerdict = "fail"
						}
					}
					cells = append(cells, row)
				}
			}
		}
	}
	return cells
}

func summarizeCell(backfill string, holdBeforeMillis, durationMillis int64, loadRequests int, group []runRow) cellRow {
	row := cellRow{
		backfill: backfill, holdBeforeMillis: holdBeforeMillis, durationMillis: durationMillis,
		loadRequests: loadRequests, seeds: len(group),
		placedMean:                meanRunField(group, func(run runRow) float64 { return float64(run.placed) }),
		rejectedMean:              meanRunField(group, func(run runRow) float64 { return float64(run.rejected) }),
		deadlineMissesMean:        meanRunField(group, func(run runRow) float64 { return float64(run.deadlineMisses) }),
		scheduledWaitMeanMillis:   meanRunField(group, func(run runRow) float64 { return run.scheduledWaitMeanMillis }),
		requestedLeadMeanMillis:   meanRunField(group, func(run runRow) float64 { return run.requestedLeadMeanMillis }),
		idleGapMeanMillis:         meanRunField(group, func(run runRow) float64 { return run.idleGapMeanMillis }),
		backfillUsedMean:          meanRunField(group, func(run runRow) float64 { return float64(run.backfillUsedCount) }),
		utilizationPercent:        meanRunField(group, func(run runRow) float64 { return run.utilizationPercent }),
		commitmentCoveragePercent: meanRunField(group, func(run runRow) float64 { return run.commitmentCoveragePercent }),
		waitPairedVsNoBackfill:    "-",
		h1WaitVerdict:             "-",
	}
	for _, run := range group {
		row.overlapViolations += run.overlapViolations
		row.consistencyViolations += run.consistencyViolations
		row.activeNoHardEndViolations += run.activeNoHardEndViolations
	}
	if row.overlapViolations+row.consistencyViolations+row.activeNoHardEndViolations == 0 {
		row.invariantVerdict = "pass"
	} else {
		row.invariantVerdict = "fail"
	}
	return row
}

func meanRunField(group []runRow, field func(runRow) float64) float64 {
	if len(group) == 0 {
		return 0
	}
	sum := 0.0
	for _, run := range group {
		sum += field(run)
	}
	return sum / float64(len(group))
}

func checkConsistency(requests []reservation.Request, bookings []reservation.Booking, errs []error, options reservation.Options, fixed scenario) int {
	violations := 0
	add := func() { violations++ }
	requestByID := make(map[string]reservation.Request, len(requests))
	for _, request := range requests {
		requestByID[request.ID] = request
	}
	if len(bookings)+len(errs) != len(requests) {
		add()
	}
	rejected := len(requests) - len(bookings)
	if len(errs) != rejected {
		add()
	}
	for _, err := range errs {
		if !errors.Is(err, reservation.ErrNoCapacity) {
			add()
		}
	}
	seenBookingIDs := make(map[string]bool, len(bookings))
	for _, booking := range bookings {
		if seenBookingIDs[booking.RequestID] {
			add()
		}
		seenBookingIDs[booking.RequestID] = true
		if _, ok := requestByID[booking.RequestID]; !ok {
			add()
		}
	}
	cardByID := make(map[string]model.Card, len(fixed.cards))
	for _, card := range fixed.cards {
		cardByID[card.ID] = card
	}
	effectiveHoldBefore := options.HoldBeforeMillis
	if effectiveHoldBefore == 0 {
		effectiveHoldBefore = 5 * 60 * 1000
	}
	commitments := append([]reservation.Commitment(nil), fixed.commitments...)
	processed := make(map[string]bool, len(bookings))
	for _, booking := range bookings {
		request, requestKnown := requestByID[booking.RequestID]
		if requestKnown && !processed[booking.RequestID] {
			expectedEarliest := options.NowMillis
			if request.EarliestStartMillis > expectedEarliest {
				expectedEarliest = request.EarliestStartMillis
			}
			expectedLead := int64(0)
			if request.EarliestStartMillis > options.NowMillis {
				expectedLead = request.EarliestStartMillis - options.NowMillis
			}
			expectedWait := booking.StartMillis - expectedEarliest
			if expectedWait < 0 {
				expectedWait = 0
			}
			expectedHoldStart := booking.StartMillis - effectiveHoldBefore
			if expectedHoldStart < options.NowMillis {
				expectedHoldStart = options.NowMillis
			}
			expectedIdleGap := idleGapUsed(booking.StartMillis, request.DurationMillis, booking.Placement.CardID, commitments)
			if booking.Pod.ID != request.Pod.ID ||
				booking.Pod.Slices != request.Pod.Slices ||
				booking.Pod.MemoryMiB != request.Pod.MemoryMiB ||
				booking.Pod.DurationMillis != request.Pod.DurationMillis {
				add()
			}
			if booking.StartMillis < expectedEarliest {
				add()
			}
			if booking.EndMillis != booking.StartMillis+request.DurationMillis {
				add()
			}
			if booking.StartMillis < options.NowMillis || booking.EndMillis > options.NowMillis+options.SearchHorizonMillis {
				add()
			}
			if request.Pod.DeadlineMillis > 0 && booking.EndMillis > request.Pod.DeadlineMillis {
				add()
			}
			if booking.RequestedLeadMillis != expectedLead {
				add()
			}
			if booking.ScheduledWaitMillis != expectedWait {
				add()
			}
			if booking.WaitMillis != booking.ScheduledWaitMillis {
				add()
			}
			if booking.HoldStartMillis != expectedHoldStart {
				add()
			}
			if booking.IdleGapMillis != expectedIdleGap {
				add()
			}
			if math.IsNaN(booking.Score) || math.IsInf(booking.Score, 0) {
				add()
			}
			card, cardKnown := cardByID[booking.Placement.CardID]
			if !cardKnown || card.Node != booking.Placement.Node {
				add()
			}
			if request.TopologyConstraint != (topology.Constraint{}) {
				if fixed.topology == nil || !cardKnown {
					add()
				} else {
					filtered, err := fixed.topology.Filter([]string{booking.Placement.CardID}, request.TopologyConstraint)
					if err != nil || len(filtered) != 1 || filtered[0] != booking.Placement.CardID {
						add()
					}
				}
			}
			if len(options.Devices) > 0 {
				matched := false
				for _, device := range options.Devices {
					if device.CardID != booking.Placement.CardID || device.DeviceID != booking.DeviceID {
						continue
					}
					if booking.PoolID != "" && device.PoolID != "" && booking.PoolID != device.PoolID {
						continue
					}
					if booking.PartitionID != device.PartitionID {
						continue
					}
					matched = true
					break
				}
				if !matched {
					add()
				}
			}
		}
		if requestKnown && !processed[booking.RequestID] {
			commitmentStart := booking.HoldStartMillis
			if commitmentStart <= 0 || commitmentStart > booking.StartMillis {
				commitmentStart = booking.StartMillis
			}
			commitments = append(commitments, reservation.Commitment{
				ID: "booking:" + booking.RequestID, CardID: booking.Placement.CardID,
				DeviceID: bookingDeviceKey(booking), PartitionID: booking.PartitionID,
				StartMillis: commitmentStart, EndMillis: booking.EndMillis,
				Slices: booking.Pod.Slices, MemoryMiB: booking.Pod.MemoryMiB,
			})
			processed[booking.RequestID] = true
		}
	}
	return violations
}

func idleGapUsed(startMillis, durationMillis int64, cardID string, commitments []reservation.Commitment) int64 {
	endMillis := startMillis + durationMillis
	for _, commitment := range commitments {
		if commitment.CardID != cardID || commitment.StartMillis <= startMillis {
			continue
		}
		if endMillis <= commitment.StartMillis {
			return durationMillis
		}
	}
	return 0
}

type occupancyInterval struct {
	cardID          string
	startMillis     int64
	endMillis       int64
	slices          int
	memoryMiB       int64
	deviceKey       string
	partitionKey    string
	cardLevel       bool
	kind            string
	id              string
	activeUnbounded bool
}

func bookingDeviceKey(booking reservation.Booking) string {
	if booking.DeviceID == "" {
		return ""
	}
	if booking.PoolID != "" {
		return booking.PoolID + "/" + booking.DeviceID
	}
	return booking.DeviceID
}

func partitionKey(partitionID string) string {
	if partitionID == "" {
		return ""
	}
	return "partition:" + partitionID
}

func liveLeaseIntervals(lease model.Lease, horizonEnd int64) []occupancyInterval {
	if lease.State != model.LeasePending && lease.State != model.LeaseActive {
		return nil
	}
	start := lease.StartMillis
	end := horizonEnd
	activeUnbounded := false
	switch lease.State {
	case model.LeaseActive:
		if lease.ActivationMillis > 0 {
			start = lease.ActivationMillis
		}
		if lease.HardEndMillis == 0 {
			activeUnbounded = true
		} else if lease.HardEndMillis > nowMillis && lease.HardEndMillis < horizonEnd {
			end = lease.HardEndMillis
		}
	case model.LeasePending:
		if lease.ScheduledEndMillis > 0 {
			if lease.StartMillis > 0 {
				start = lease.StartMillis
			}
			if lease.ScheduledEndMillis > nowMillis && lease.ScheduledEndMillis < horizonEnd {
				end = lease.ScheduledEndMillis
			}
		} else if lease.DurationMillis > 0 {
			if start <= 0 {
				start = nowMillis
			}
			calculatedEnd := start + lease.DurationMillis
			if calculatedEnd > nowMillis && calculatedEnd < horizonEnd {
				end = calculatedEnd
			}
		}
	}
	if start < nowMillis {
		start = nowMillis
	}
	if end > horizonEnd {
		end = horizonEnd
	}
	if end <= start {
		return nil
	}
	deviceKey := lease.DeviceID
	return []occupancyInterval{{
		cardID: lease.Placement.CardID, startMillis: start, endMillis: end,
		slices: lease.Slices, memoryMiB: lease.MemoryMiB,
		deviceKey: deviceKey, partitionKey: partitionKey(lease.PartitionID),
		cardLevel: lease.DeviceID == "" && lease.PartitionID == "",
		kind:      "live", id: lease.ID, activeUnbounded: activeUnbounded,
	}}
}

func commitmentInterval(commitment reservation.Commitment, now, horizonEnd int64) (occupancyInterval, bool) {
	if commitment.EndMillis <= now || commitment.StartMillis >= horizonEnd {
		return occupancyInterval{}, false
	}
	start := commitment.StartMillis
	if start < now {
		start = now
	}
	end := commitment.EndMillis
	if end > horizonEnd {
		end = horizonEnd
	}
	if end <= start {
		return occupancyInterval{}, false
	}
	return occupancyInterval{
		cardID: commitment.CardID, startMillis: start, endMillis: end,
		slices: commitment.Slices, memoryMiB: commitment.MemoryMiB,
		deviceKey: commitment.DeviceID, partitionKey: partitionKey(commitment.PartitionID),
		cardLevel: commitment.DeviceID == "" && commitment.PartitionID == "",
		kind:      "commitment", id: commitment.ID,
	}, true
}

func bookingInterval(booking reservation.Booking) occupancyInterval {
	return occupancyInterval{
		cardID: booking.Placement.CardID, startMillis: booking.StartMillis, endMillis: booking.EndMillis,
		slices: booking.Pod.Slices, memoryMiB: booking.Pod.MemoryMiB,
		deviceKey: bookingDeviceKey(booking), partitionKey: partitionKey(booking.PartitionID),
		cardLevel: booking.DeviceID == "" && booking.PartitionID == "",
		kind:      "booking", id: booking.RequestID,
	}
}

func buildOccupancyIntervals(fixed scenario, bookings []reservation.Booking, now, horizonEnd int64) map[string][]occupancyInterval {
	occupancy := make(map[string][]occupancyInterval)
	for _, lease := range fixed.leases {
		for _, interval := range liveLeaseIntervals(lease, horizonEnd) {
			occupancy[interval.cardID] = append(occupancy[interval.cardID], interval)
		}
	}
	for _, commitment := range fixed.commitments {
		if interval, ok := commitmentInterval(commitment, now, horizonEnd); ok {
			occupancy[interval.cardID] = append(occupancy[interval.cardID], interval)
		}
	}
	for _, booking := range bookings {
		interval := bookingInterval(booking)
		if interval.startMillis < now {
			interval.startMillis = now
		}
		if interval.endMillis > horizonEnd {
			interval.endMillis = horizonEnd
		}
		if interval.endMillis <= interval.startMillis {
			continue
		}
		occupancy[interval.cardID] = append(occupancy[interval.cardID], interval)
	}
	return occupancy
}

func deviceIdentityMatch(left, right string) bool {
	if left == right {
		return true
	}
	leftHasSlash := strings.Contains(left, "/")
	rightHasSlash := strings.Contains(right, "/")
	if leftHasSlash && rightHasSlash {
		return false
	}
	leftTail := left
	if index := strings.LastIndex(left, "/"); index >= 0 {
		leftTail = left[index+1:]
	}
	rightTail := right
	if index := strings.LastIndex(right, "/"); index >= 0 {
		rightTail = right[index+1:]
	}
	return leftTail == rightTail
}

func intervalsOverlap(leftStart, leftEnd, rightStart, rightEnd int64) bool {
	return leftStart < rightEnd && rightStart < leftEnd
}

func deviceConflict(subject, other occupancyInterval) bool {
	if subject.cardID != other.cardID || !intervalsOverlap(subject.startMillis, subject.endMillis, other.startMillis, other.endMillis) {
		return false
	}
	if subject.cardLevel || other.cardLevel {
		return true
	}
	if subject.deviceKey != "" && other.deviceKey != "" && deviceIdentityMatch(subject.deviceKey, other.deviceKey) {
		return true
	}
	if subject.partitionKey != "" && other.partitionKey != "" && subject.partitionKey == other.partitionKey {
		return true
	}
	return false
}

func checkOccupancyAndOverlap(fixed scenario, options reservation.Options, bookings []reservation.Booking) (overlapViolations, activeNoHardEndViolations int) {
	now := options.NowMillis
	horizonEnd := now + options.SearchHorizonMillis
	occupancy := buildOccupancyIntervals(fixed, bookings, now, horizonEnd)
	cardByID := make(map[string]model.Card, len(options.Inventory))
	for _, card := range options.Inventory {
		cardByID[card.ID] = card
	}
	devicesByCard := make(map[string][]placement.Device)
	for _, device := range options.Devices {
		devicesByCard[device.CardID] = append(devicesByCard[device.CardID], device)
	}
	for _, booking := range bookings {
		card, cardKnown := cardByID[booking.Placement.CardID]
		if !cardKnown {
			continue
		}
		subject := bookingInterval(booking)
		violated := false
		activeUnboundedViolated := false
		if booking.DeviceID != "" {
			for _, device := range devicesByCard[card.ID] {
				if device.DeviceID != booking.DeviceID {
					continue
				}
				if booking.PoolID != "" && device.PoolID != "" && booking.PoolID != device.PoolID {
					continue
				}
				if booking.PartitionID != device.PartitionID {
					continue
				}
				if device.CapacitySlices > 0 && booking.Pod.Slices > device.CapacitySlices {
					violated = true
				}
				if device.CapacityMemoryMiB > 0 && booking.Pod.MemoryMiB > device.CapacityMemoryMiB {
					violated = true
				}
				break
			}
		}
		usableMemory := card.MemoryMiB - gateMarginMiB
		if usableMemory < 0 {
			usableMemory = 0
		}
		others := occupancy[card.ID]
		points := []int64{booking.StartMillis, booking.EndMillis}
		for _, other := range others {
			if other.kind == "booking" && other.id == booking.RequestID {
				continue
			}
			if !intervalsOverlap(booking.StartMillis, booking.EndMillis, other.startMillis, other.endMillis) {
				continue
			}
			if other.startMillis > booking.StartMillis && other.startMillis < booking.EndMillis {
				points = append(points, other.startMillis)
			}
			if other.endMillis > booking.StartMillis && other.endMillis < booking.EndMillis {
				points = append(points, other.endMillis)
			}
		}
		sort.Slice(points, func(left, right int) bool { return points[left] < points[right] })
		uniquePoints := points[:0]
		for _, point := range points {
			if len(uniquePoints) == 0 || uniquePoints[len(uniquePoints)-1] != point {
				uniquePoints = append(uniquePoints, point)
			}
		}
		for index := 0; index+1 < len(uniquePoints); index++ {
			left, right := uniquePoints[index], uniquePoints[index+1]
			if right <= left {
				continue
			}
			totalSlices := booking.Pod.Slices
			totalMemory := booking.Pod.MemoryMiB
			hasActiveUnbounded := false
			for _, other := range others {
				if other.kind == "booking" && other.id == booking.RequestID {
					continue
				}
				if !intervalsOverlap(left, right, other.startMillis, other.endMillis) {
					continue
				}
				totalSlices += other.slices
				totalMemory += other.memoryMiB
				if deviceConflict(subject, other) {
					violated = true
					if other.activeUnbounded {
						activeUnboundedViolated = true
					}
				}
				if other.activeUnbounded {
					hasActiveUnbounded = true
				}
			}
			if totalSlices > card.SliceCount || totalMemory > usableMemory {
				violated = true
				if hasActiveUnbounded {
					activeUnboundedViolated = true
				}
			}
		}
		if violated {
			overlapViolations++
		}
		if activeUnboundedViolated {
			activeNoHardEndViolations++
		}
	}
	return overlapViolations, activeNoHardEndViolations
}

func computeUtilization(fixed scenario, bookings []reservation.Booking, now, horizonEnd int64) (float64, float64) {
	occupancy := buildOccupancyIntervals(fixed, bookings, now, horizonEnd)
	totalCapacitySliceMillis := 0.0
	occupiedSliceMillis := 0.0
	plannedSliceMillis := 0.0
	overlayFreeSliceMillis := 0.0
	for _, card := range fixed.cards {
		totalCapacitySliceMillis += float64(card.SliceCount) * float64(horizonEnd-now)
		intervals := occupancy[card.ID]
		points := []int64{now, horizonEnd}
		for _, interval := range intervals {
			if interval.startMillis > now && interval.startMillis < horizonEnd {
				points = append(points, interval.startMillis)
			}
			if interval.endMillis > now && interval.endMillis < horizonEnd {
				points = append(points, interval.endMillis)
			}
		}
		sort.Slice(points, func(left, right int) bool { return points[left] < points[right] })
		for index := 0; index+1 < len(points); index++ {
			left, right := points[index], points[index+1]
			if right <= left {
				continue
			}
			liveSlices, commitmentSlices, plannedSlices := 0, 0, 0
			for _, interval := range intervals {
				if !intervalsOverlap(left, right, interval.startMillis, interval.endMillis) {
					continue
				}
				switch interval.kind {
				case "live":
					liveSlices += interval.slices
				case "commitment":
					commitmentSlices += interval.slices
				case "booking":
					plannedSlices += interval.slices
				}
			}
			duration := float64(right - left)
			occupiedSliceMillis += float64(liveSlices+commitmentSlices+plannedSlices) * duration
			plannedSliceMillis += float64(plannedSlices) * duration
			available := card.SliceCount - liveSlices - commitmentSlices
			if available < 0 {
				available = 0
			}
			overlayFreeSliceMillis += float64(available) * duration
		}
	}
	utilization := 0.0
	if totalCapacitySliceMillis > 0 {
		utilization = 100 * occupiedSliceMillis / totalCapacitySliceMillis
	}
	coverage := 0.0
	if overlayFreeSliceMillis > 0 {
		coverage = 100 * plannedSliceMillis / overlayFreeSliceMillis
	}
	return utilization, coverage
}
