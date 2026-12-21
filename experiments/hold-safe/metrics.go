package main

import (
	"errors"
	"fmt"
	"math"
	"sort"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reservation"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scheduling"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/topology"
)

type runRow struct {
	arm                       string
	backfill                  string
	holdBeforeMillis          int64
	durationMillis            int64
	loadRequests              int
	seed                      int64
	requests                  int
	placed                    int
	rejected                  int
	deadlineMisses            int
	completed                 int
	scheduledWaitMeanMillis   float64
	requestedLeadMeanMillis   float64
	idleGapMeanMillis         float64
	backfillUsedCount         int
	utilizationPercent        float64
	commitmentCoveragePercent float64
	holdConflictCount         int
	acquisitionConflictCount  int
	overlapViolations         int
	activeNoHardEndViolations int
	duplicateReplanConflicts  int
	phantomReplanConflicts    int
	replanConflictCount       int
	replanRejectionCount      int
	consistencyViolations     int
}

type cellRow struct {
	arm                       string
	backfill                  string
	holdBeforeMillis          int64
	durationMillis            int64
	loadRequests              int
	seeds                     int
	placedMean                float64
	rejectedMean              float64
	deadlineMissesMean        float64
	completedMean             float64
	scheduledWaitMeanMillis   float64
	requestedLeadMeanMillis   float64
	idleGapMeanMillis         float64
	backfillUsedMean          float64
	utilizationPercent        float64
	commitmentCoveragePercent float64
	holdConflictCount         int
	holdConflictRuns          int
	acquisitionConflictCount  int
	overlapViolations         int
	duplicateReplanConflicts  int
	phantomReplanConflicts    int
	replanConflictCount       int
	replanRejectionCount      int
	consistencyViolations     int
	activeNoHardEndViolations int
	waitPairedVsCurrent       string
	waitCostMillis            float64
	deadlineMissCost          float64
	completionCost            float64
	idleGapCostMillis         float64
	costVerdict               string
	holdVerdict               string
	replanVerdict             string
	invariantVerdict          string
}

type cellKey struct {
	arm          string
	backfill     string
	holdBefore   int64
	duration     int64
	loadRequests int
}

func runGrid(fixed scenario) []runRow {
	total := len(arms) * len(backfillArms) * len(holdBeforeLevelsMillis) *
		len(durationLevelsMillis) * len(loadLevels) * len(seeds)
	rows := make([]runRow, 0, total)
	for _, arm := range arms {
		for _, backfill := range backfillArms {
			for _, holdBefore := range holdBeforeLevelsMillis {
				for _, duration := range durationLevelsMillis {
					for _, load := range loadLevels {
						for _, seed := range seeds {
							rows = append(rows, runOnce(arm, backfill, holdBefore, duration, load, seed, fixed))
						}
					}
				}
			}
		}
	}
	return rows
}

func planOptions(arm armSpec, backfill backfillArm, holdBeforeMillis int64, fixed scenario) reservation.Options {
	policy := &scheduling.Policy{
		Base: scoring.Scorer{Weights: scoring.Weights{Interference: 1, Gap: 1, Packing: 0.5}},
	}
	return reservation.Options{
		NowMillis:            nowMillis,
		HoldBeforeMillis:     holdBeforeMillis,
		SearchHorizonMillis:  horizonMillis,
		Gate:                 reconcile.Gate{MarginMiB: gateMarginMiB, MaxAgeMillis: maxSampleAgeMillis},
		Checker:              feasibility.Checker{},
		Policy:               policy,
		Topology:             fixed.topology,
		Inventory:            fixed.cards,
		Leases:               fixed.leases,
		Commitments:          fixed.commitments,
		Devices:              fixed.devices,
		DisableBackfill:      backfill.disable,
		RespectHoldIntervals: arm.holdSafe,
		StrictHardEnd:        false,
	}
}

func runOnce(arm armSpec, backfill backfillArm, holdBeforeMillis, durationMillis int64, load int, seed int64, fixed scenario) runRow {
	requests := buildRequests(seed, durationMillis)[:load]
	options := planOptions(arm, backfill, holdBeforeMillis, fixed)

	var (
		finalBookings    []reservation.Booking
		finalErrs        []error
		heldBookings     []reservation.Booking
		replanBookings   []reservation.Booking
		pendingRequests  []reservation.Request
		replanOptions    reservation.Options
		priorLeases      []model.Lease
		priorCommitments []reservation.Commitment
		consistencyCount int
	)

	if !arm.replan {
		finalBookings, finalErrs = reservation.Plan(requests, options)
		consistencyCount += checkPhaseConsistency(requests, finalBookings, finalErrs, options, fixed)
		priorLeases = fixed.leases
		priorCommitments = fixed.commitments
	} else {
		initialBookings, initialErrs := reservation.Plan(requests, options)
		consistencyCount += checkPhaseConsistency(requests, initialBookings, initialErrs, options, fixed)

		heldCount := len(initialBookings)
		if heldCount > 2 {
			heldCount = 2
		}
		heldBookings = append([]reservation.Booking(nil), initialBookings[:heldCount]...)
		heldIDs := make(map[string]bool, heldCount)
		for _, booking := range heldBookings {
			heldIDs[booking.RequestID] = true
		}
		for _, request := range requests {
			if !heldIDs[request.ID] {
				pendingRequests = append(pendingRequests, request)
			}
		}

		replanOptions = options
		replanOptions.Leases = cloneLeases(fixed.leases)
		replanOptions.Commitments = cloneCommitments(fixed.commitments)
		if arm.carry && heldCount >= 1 {
			replanOptions.Leases = append(replanOptions.Leases, buildHeldLease(heldBookings[0]))
		}
		if arm.carry && heldCount >= 2 {
			replanOptions.Commitments = append(replanOptions.Commitments, buildHeldCommitment(heldBookings[1]))
		}

		replanBookings, finalErrs = reservation.Plan(pendingRequests, replanOptions)
		consistencyCount += checkPhaseConsistency(pendingRequests, replanBookings, finalErrs, replanOptions, fixed)
		finalBookings = append(append([]reservation.Booking(nil), heldBookings...), replanBookings...)
		consistencyCount += checkCombinedFinal(requests, finalBookings, finalErrs, heldIDs, replanBookings)
		priorLeases = replanOptions.Leases
		priorCommitments = replanOptions.Commitments
	}

	holdConflicts, acquisitionConflicts := checkHoldConflicts(
		fixed, finalBookings, priorLeases, priorCommitments,
		nowMillis, nowMillis+horizonMillis, gateMarginMiB,
	)
	overlapViolations, activeNoHardEndViolations := checkOccupancyAndOverlap(
		fixed, finalBookings, nowMillis, nowMillis+horizonMillis, gateMarginMiB,
	)
	duplicateReplan, phantomReplan := checkReplanConflicts(
		fixed, arm, heldBookings, replanBookings, replanOptions, pendingRequests, gateMarginMiB,
	)
	replanConflictCount := duplicateReplan + phantomReplan
	replanRejectionCount := 0
	if arm.replan {
		replanRejectionCount = len(finalErrs)
	}

	placed := len(finalBookings)
	rejected := len(requests) - placed
	deadlineMisses := 0
	completed := 0
	requestByID := make(map[string]reservation.Request, len(requests))
	for _, request := range requests {
		requestByID[request.ID] = request
	}
	bookingByRequest := make(map[string]reservation.Booking, placed)
	for _, booking := range finalBookings {
		bookingByRequest[booking.RequestID] = booking
	}
	for _, request := range requests {
		booking, booked := bookingByRequest[request.ID]
		if request.Pod.DeadlineMillis > 0 {
			if !booked || booking.EndMillis > request.Pod.DeadlineMillis {
				deadlineMisses++
			}
		}
	}
	for _, booking := range finalBookings {
		request, known := requestByID[booking.RequestID]
		onTime := request.Pod.DeadlineMillis == 0 || booking.EndMillis <= request.Pod.DeadlineMillis
		if known && booking.EndMillis <= nowMillis+horizonMillis && onTime {
			completed++
		}
	}

	var scheduledWaitSum, requestedLeadSum, idleGapSum int64
	backfillUsedCount := 0
	for _, booking := range finalBookings {
		scheduledWaitSum += booking.ScheduledWaitMillis
		requestedLeadSum += booking.RequestedLeadMillis
		idleGapSum += booking.IdleGapMillis
		if booking.IdleGapMillis > 0 {
			backfillUsedCount++
		}
	}
	mean := func(sum int64) float64 {
		if placed == 0 {
			return 0
		}
		return float64(sum) / float64(placed)
	}
	utilizationPercent, commitmentCoveragePercent := computeUtilization(
		fixed, finalBookings, nowMillis, nowMillis+horizonMillis,
	)

	return runRow{
		arm:                       arm.name,
		backfill:                  backfill.name,
		holdBeforeMillis:          holdBeforeMillis,
		durationMillis:            durationMillis,
		loadRequests:              load,
		seed:                      seed,
		requests:                  len(requests),
		placed:                    placed,
		rejected:                  rejected,
		deadlineMisses:            deadlineMisses,
		completed:                 completed,
		scheduledWaitMeanMillis:   mean(scheduledWaitSum),
		requestedLeadMeanMillis:   mean(requestedLeadSum),
		idleGapMeanMillis:         mean(idleGapSum),
		backfillUsedCount:         backfillUsedCount,
		utilizationPercent:        utilizationPercent,
		commitmentCoveragePercent: commitmentCoveragePercent,
		holdConflictCount:         holdConflicts,
		acquisitionConflictCount:  acquisitionConflicts,
		overlapViolations:         overlapViolations,
		activeNoHardEndViolations: activeNoHardEndViolations,
		duplicateReplanConflicts:  duplicateReplan,
		phantomReplanConflicts:    phantomReplan,
		replanConflictCount:       replanConflictCount,
		replanRejectionCount:      replanRejectionCount,
		consistencyViolations:     consistencyCount,
	}
}

func cloneLeases(input []model.Lease) []model.Lease {
	return append([]model.Lease(nil), input...)
}

func cloneCommitments(input []reservation.Commitment) []reservation.Commitment {
	return append([]reservation.Commitment(nil), input...)
}

func buildHeldLease(booking reservation.Booking) model.Lease {
	return model.Lease{
		ID:                   "held-lease-" + booking.RequestID,
		PodID:                booking.Pod.ID,
		PodUID:               "uid-held-" + booking.RequestID,
		Placement:            booking.Placement,
		State:                model.LeasePending,
		StartMillis:          nowMillis,
		DurationMillis:       booking.EndMillis - booking.StartMillis,
		DeviceID:             bookingDeviceKey(booking),
		PartitionID:          booking.PartitionID,
		ClaimID:              "default/claim-" + booking.RequestID,
		AllocationID:         booking.RequestID,
		ClaimUID:             "uid-claim-" + booking.RequestID,
		Source:               "reservation",
		ScheduledStartMillis: booking.StartMillis,
		ScheduledEndMillis:   booking.EndMillis,
		Slices:               booking.Pod.Slices,
		MemoryMiB:            booking.Pod.MemoryMiB,
		LastActiveMillis:     nowMillis,
	}
}

func buildHeldCommitment(booking reservation.Booking) reservation.Commitment {
	start := booking.HoldStartMillis
	if start <= 0 || start > booking.StartMillis {
		start = booking.StartMillis
	}
	return reservation.Commitment{
		ID:          "held:" + booking.RequestID,
		CardID:      booking.Placement.CardID,
		DeviceID:    bookingDeviceKey(booking),
		PartitionID: booking.PartitionID,
		StartMillis: start,
		EndMillis:   booking.EndMillis,
		Slices:      booking.Pod.Slices,
		MemoryMiB:   booking.Pod.MemoryMiB,
	}
}

func summarizeGrid(runs []runRow) []cellRow {
	grouped := make(map[cellKey][]runRow)
	byKeySeed := make(map[cellKey]map[int64]runRow)
	for _, run := range runs {
		key := cellKey{run.arm, run.backfill, run.holdBeforeMillis, run.durationMillis, run.loadRequests}
		grouped[key] = append(grouped[key], run)
		if byKeySeed[key] == nil {
			byKeySeed[key] = make(map[int64]runRow)
		}
		byKeySeed[key][run.seed] = run
	}
	cells := make([]cellRow, 0, len(grouped))
	cellsByKey := make(map[cellKey]cellRow, len(grouped))
	for _, arm := range arms {
		for _, backfill := range backfillArms {
			for _, holdBefore := range holdBeforeLevelsMillis {
				for _, duration := range durationLevelsMillis {
					for _, load := range loadLevels {
						key := cellKey{arm.name, backfill.name, holdBefore, duration, load}
						group := grouped[key]
						row := summarizeCellBase(key, group)
						if arm.name == "current" {
							row.waitPairedVsCurrent = "0/20/0"
							row.costVerdict = "-"
						} else {
							currentKey := cellKey{"current", backfill.name, holdBefore, duration, load}
							currentRow := cellsByKey[currentKey]
							better, ties, worse := 0, 0, 0
							currentBySeed := byKeySeed[currentKey]
							for _, run := range group {
								currentRun, ok := currentBySeed[run.seed]
								if !ok {
									continue
								}
								difference := run.scheduledWaitMeanMillis - currentRun.scheduledWaitMeanMillis
								switch {
								case math.Abs(difference) < 1e-9:
									ties++
								case difference < 0:
									better++
								default:
									worse++
								}
							}
							row.waitPairedVsCurrent = fmt.Sprintf("%d/%d/%d", better, ties, worse)
							row.waitCostMillis = row.scheduledWaitMeanMillis - currentRow.scheduledWaitMeanMillis
							row.deadlineMissCost = row.deadlineMissesMean - currentRow.deadlineMissesMean
							row.completionCost = currentRow.completedMean - row.completedMean
							row.idleGapCostMillis = currentRow.idleGapMeanMillis - row.idleGapMeanMillis
							tolerance := float64(holdBefore) + 1e-9
							if row.waitCostMillis <= tolerance &&
								row.deadlineMissCost <= 1e-9 &&
								row.completionCost <= 1e-9 &&
								row.idleGapCostMillis <= tolerance {
								row.costVerdict = "pass"
							} else {
								row.costVerdict = "fail"
							}
						}
						cells = append(cells, row)
						cellsByKey[key] = row
					}
				}
			}
		}
	}
	return cells
}

func summarizeCellBase(key cellKey, group []runRow) cellRow {
	row := cellRow{
		arm:                       key.arm,
		backfill:                  key.backfill,
		holdBeforeMillis:          key.holdBefore,
		durationMillis:            key.duration,
		loadRequests:              key.loadRequests,
		seeds:                     len(group),
		placedMean:                meanRunField(group, func(run runRow) float64 { return float64(run.placed) }),
		rejectedMean:              meanRunField(group, func(run runRow) float64 { return float64(run.rejected) }),
		deadlineMissesMean:        meanRunField(group, func(run runRow) float64 { return float64(run.deadlineMisses) }),
		completedMean:             meanRunField(group, func(run runRow) float64 { return float64(run.completed) }),
		scheduledWaitMeanMillis:   meanRunField(group, func(run runRow) float64 { return run.scheduledWaitMeanMillis }),
		requestedLeadMeanMillis:   meanRunField(group, func(run runRow) float64 { return run.requestedLeadMeanMillis }),
		idleGapMeanMillis:         meanRunField(group, func(run runRow) float64 { return run.idleGapMeanMillis }),
		backfillUsedMean:          meanRunField(group, func(run runRow) float64 { return float64(run.backfillUsedCount) }),
		utilizationPercent:        meanRunField(group, func(run runRow) float64 { return run.utilizationPercent }),
		commitmentCoveragePercent: meanRunField(group, func(run runRow) float64 { return run.commitmentCoveragePercent }),
		holdConflictRuns:          0,
	}
	for _, run := range group {
		row.overlapViolations += run.overlapViolations
		row.acquisitionConflictCount += run.acquisitionConflictCount
		row.holdConflictCount += run.holdConflictCount
		if run.holdConflictCount > 0 {
			row.holdConflictRuns++
		}
		row.duplicateReplanConflicts += run.duplicateReplanConflicts
		row.phantomReplanConflicts += run.phantomReplanConflicts
		row.replanConflictCount += run.replanConflictCount
		row.replanRejectionCount += run.replanRejectionCount
		row.consistencyViolations += run.consistencyViolations
		row.activeNoHardEndViolations += run.activeNoHardEndViolations
	}
	arm, known := armByName(row.arm)
	if known && arm.holdSafe {
		if row.holdConflictCount == 0 && row.acquisitionConflictCount == 0 && row.overlapViolations == 0 {
			row.holdVerdict = "pass"
		} else {
			row.holdVerdict = "fail"
		}
	} else {
		row.holdVerdict = "-"
	}
	if known && arm.replan {
		if row.duplicateReplanConflicts == 0 && row.phantomReplanConflicts == 0 && row.replanConflictCount == 0 {
			row.replanVerdict = "pass"
		} else {
			row.replanVerdict = "fail"
		}
	} else {
		row.replanVerdict = "-"
	}
	if row.consistencyViolations == 0 && row.overlapViolations == 0 && row.activeNoHardEndViolations == 0 {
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

func checkPhaseConsistency(
	requests []reservation.Request,
	bookings []reservation.Booking,
	errs []error,
	options reservation.Options,
	fixed scenario,
) int {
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
	cardByID := make(map[string]model.Card, len(options.Inventory))
	for _, card := range options.Inventory {
		cardByID[card.ID] = card
	}
	effectiveHoldBefore := options.HoldBeforeMillis
	if effectiveHoldBefore == 0 {
		effectiveHoldBefore = 5 * 60 * 1000
	}
	commitments := append([]reservation.Commitment(nil), options.Commitments...)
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

func checkCombinedFinal(
	requests []reservation.Request,
	finalBookings []reservation.Booking,
	finalErrs []error,
	heldIDs map[string]bool,
	replanBookings []reservation.Booking,
) int {
	violations := 0
	add := func() { violations++ }
	requestByID := make(map[string]reservation.Request, len(requests))
	for _, request := range requests {
		requestByID[request.ID] = request
	}
	seen := make(map[string]bool, len(finalBookings))
	for _, booking := range finalBookings {
		if seen[booking.RequestID] {
			add()
		}
		seen[booking.RequestID] = true
		if _, ok := requestByID[booking.RequestID]; !ok {
			add()
		}
	}
	for _, booking := range replanBookings {
		if heldIDs[booking.RequestID] {
			add()
		}
	}
	if len(finalBookings)+len(finalErrs) != len(requests) {
		add()
	}
	rejected := len(requests) - len(finalBookings)
	if len(finalErrs) != rejected {
		add()
	}
	for _, err := range finalErrs {
		if !errors.Is(err, reservation.ErrNoCapacity) {
			add()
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

type hypothesisSummary struct {
	H1Supported                    bool
	H1CurrentCells                 int
	H1CurrentHoldConflicts         int
	H1CurrentPositiveCells         int
	H1CurrentPositiveRuns          int
	H2Supported                    bool
	H2HoldSafeCells                int
	H2HoldSafeHoldConflicts        int
	H2HoldSafeAcquisitionConflicts int
	H2HoldSafeOverlapViolations    int
	H2HoldSafeConsistencyFailures  int
	H3Supported                    bool
	H3CarryCells                   int
	H3CarryDuplicateConflicts      int
	H3CarryPhantomConflicts        int
	H3NoCarryDuplicateConflicts    int
	H3NoCarryOverlapViolations     int
	H3NoCarryReplanRejections      int
	H4Supported                    bool
	H4HoldSafeCells                int
	H4HoldSafeCostPassCells        int
}

func evaluateHypotheses(cells []cellRow) hypothesisSummary {
	summary := hypothesisSummary{}
	for _, row := range cells {
		arm, known := armByName(row.arm)
		if !known {
			continue
		}
		if row.arm == "current" {
			summary.H1CurrentCells++
			summary.H1CurrentHoldConflicts += row.holdConflictCount
			summary.H1CurrentPositiveRuns += row.holdConflictRuns
			if row.holdConflictCount > 0 {
				summary.H1CurrentPositiveCells++
			}
		}
		if arm.holdSafe {
			summary.H2HoldSafeCells++
			summary.H2HoldSafeHoldConflicts += row.holdConflictCount
			summary.H2HoldSafeAcquisitionConflicts += row.acquisitionConflictCount
			summary.H2HoldSafeOverlapViolations += row.overlapViolations
			summary.H2HoldSafeConsistencyFailures += row.consistencyViolations
			summary.H4HoldSafeCells++
			if row.costVerdict == "pass" {
				summary.H4HoldSafeCostPassCells++
			}
		}
		if arm.replan && arm.carry {
			summary.H3CarryCells++
			summary.H3CarryDuplicateConflicts += row.duplicateReplanConflicts
			summary.H3CarryPhantomConflicts += row.phantomReplanConflicts
		}
		if row.arm == "current_replan_nocarry" {
			summary.H3NoCarryDuplicateConflicts += row.duplicateReplanConflicts
			summary.H3NoCarryOverlapViolations += row.overlapViolations
			summary.H3NoCarryReplanRejections += row.replanRejectionCount
		}
	}
	summary.H1Supported = summary.H1CurrentHoldConflicts > 0 && summary.H1CurrentPositiveCells > 0
	summary.H2Supported = summary.H2HoldSafeCells > 0 &&
		summary.H2HoldSafeHoldConflicts == 0 &&
		summary.H2HoldSafeAcquisitionConflicts == 0 &&
		summary.H2HoldSafeOverlapViolations == 0 &&
		summary.H2HoldSafeConsistencyFailures == 0 &&
		summary.H2HoldSafeActiveViolations(cells) == 0
	summary.H3Supported = summary.H3CarryCells > 0 &&
		summary.H3CarryDuplicateConflicts == 0 &&
		summary.H3CarryPhantomConflicts == 0 &&
		summary.H3NoCarryDuplicateConflicts > 0
	summary.H4Supported = summary.H4HoldSafeCells > 0 &&
		summary.H4HoldSafeCostPassCells == summary.H4HoldSafeCells
	return summary
}

func (summary hypothesisSummary) H2HoldSafeActiveViolations(cells []cellRow) int {
	total := 0
	for _, row := range cells {
		arm, known := armByName(row.arm)
		if known && arm.holdSafe {
			total += row.activeNoHardEndViolations
		}
	}
	return total
}

func computeUtilization(fixed scenario, bookings []reservation.Booking, now, horizonEnd int64) (float64, float64) {
	occupancy := buildPhysicalOccupancy(fixed, bookings, now, horizonEnd)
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
