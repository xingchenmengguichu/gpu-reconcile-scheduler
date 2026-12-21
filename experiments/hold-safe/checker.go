package main

import (
	"sort"
	"strings"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/placement"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reservation"
)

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
	ownerRequestID  string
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

func carryOwnerFromID(id string) string {
	switch {
	case strings.HasPrefix(id, "held-lease-"):
		return strings.TrimPrefix(id, "held-lease-")
	case strings.HasPrefix(id, "held:"):
		return strings.TrimPrefix(id, "held:")
	default:
		return ""
	}
}

func leaseIntervals(lease model.Lease, now, horizonEnd int64) []occupancyInterval {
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
		} else if lease.HardEndMillis > now && lease.HardEndMillis < horizonEnd {
			end = lease.HardEndMillis
		}
	case model.LeasePending:
		if lease.ScheduledEndMillis > 0 {
			if lease.StartMillis > 0 {
				start = lease.StartMillis
			}
			if lease.ScheduledEndMillis > now && lease.ScheduledEndMillis < horizonEnd {
				end = lease.ScheduledEndMillis
			}
		} else if lease.DurationMillis > 0 {
			if start <= 0 {
				start = now
			}
			calculatedEnd := start + lease.DurationMillis
			if calculatedEnd > now && calculatedEnd < horizonEnd {
				end = calculatedEnd
			}
		} else if start <= 0 {
			start = now
		}
	}
	if start < now {
		start = now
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
		kind:      "live", id: lease.ID, ownerRequestID: carryOwnerFromID(lease.ID),
		activeUnbounded: activeUnbounded,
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
		kind:      "commitment", id: commitment.ID, ownerRequestID: carryOwnerFromID(commitment.ID),
	}, true
}

func bookingExecutionInterval(booking reservation.Booking) occupancyInterval {
	return occupancyInterval{
		cardID: booking.Placement.CardID, startMillis: booking.StartMillis, endMillis: booking.EndMillis,
		slices: booking.Pod.Slices, memoryMiB: booking.Pod.MemoryMiB,
		deviceKey: bookingDeviceKey(booking), partitionKey: partitionKey(booking.PartitionID),
		cardLevel: booking.DeviceID == "" && booking.PartitionID == "",
		kind:      "booking", id: booking.RequestID,
	}
}

func bookingPlannedInterval(booking reservation.Booking) occupancyInterval {
	start := booking.HoldStartMillis
	if start <= 0 || start > booking.StartMillis {
		start = booking.StartMillis
	}
	return occupancyInterval{
		cardID: booking.Placement.CardID, startMillis: start, endMillis: booking.EndMillis,
		slices: booking.Pod.Slices, memoryMiB: booking.Pod.MemoryMiB,
		deviceKey: bookingDeviceKey(booking), partitionKey: partitionKey(booking.PartitionID),
		cardLevel: booking.DeviceID == "" && booking.PartitionID == "",
		kind:      "booking", id: booking.RequestID,
	}
}

func buildPhysicalOccupancy(fixed scenario, bookings []reservation.Booking, now, horizonEnd int64) map[string][]occupancyInterval {
	occupancy := make(map[string][]occupancyInterval)
	for _, lease := range fixed.leases {
		for _, interval := range leaseIntervals(lease, now, horizonEnd) {
			occupancy[interval.cardID] = append(occupancy[interval.cardID], interval)
		}
	}
	for _, commitment := range fixed.commitments {
		if interval, ok := commitmentInterval(commitment, now, horizonEnd); ok {
			occupancy[interval.cardID] = append(occupancy[interval.cardID], interval)
		}
	}
	for _, booking := range bookings {
		interval := bookingExecutionInterval(booking)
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

func buildPriorIntervals(priorLeases []model.Lease, priorCommitments []reservation.Commitment, now, horizonEnd int64) []occupancyInterval {
	intervals := make([]occupancyInterval, 0, len(priorLeases)+len(priorCommitments))
	for _, lease := range priorLeases {
		intervals = append(intervals, leaseIntervals(lease, now, horizonEnd)...)
	}
	for _, commitment := range priorCommitments {
		if interval, ok := commitmentInterval(commitment, now, horizonEnd); ok {
			intervals = append(intervals, interval)
		}
	}
	return intervals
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

func usableMemory(card model.Card, marginMiB int64) int64 {
	usable := card.MemoryMiB - marginMiB
	if usable < 0 {
		return 0
	}
	return usable
}

func checkOccupancyAndOverlap(fixed scenario, bookings []reservation.Booking, now, horizonEnd, marginMiB int64) (overlapViolations, activeNoHardEndViolations int) {
	occupancy := buildPhysicalOccupancy(fixed, bookings, now, horizonEnd)
	cardByID := make(map[string]model.Card, len(fixed.cards))
	for _, card := range fixed.cards {
		cardByID[card.ID] = card
	}
	devicesByCard := make(map[string][]placement.Device)
	for _, device := range fixed.devices {
		devicesByCard[device.CardID] = append(devicesByCard[device.CardID], device)
	}
	for _, booking := range bookings {
		card, cardKnown := cardByID[booking.Placement.CardID]
		if !cardKnown {
			continue
		}
		subject := bookingExecutionInterval(booking)
		violated := false
		activeUnboundedViolated := false
		if booking.DeviceID != "" {
			matched := false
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
				matched = true
				if device.CapacitySlices > 0 && booking.Pod.Slices > device.CapacitySlices {
					violated = true
				}
				if device.CapacityMemoryMiB > 0 && booking.Pod.MemoryMiB > device.CapacityMemoryMiB {
					violated = true
				}
				break
			}
			if !matched {
				violated = true
			}
		}
		usable := usableMemory(card, marginMiB)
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
			if totalSlices > card.SliceCount || totalMemory > usable {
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

func holdWindowConflicts(subject occupancyInterval, candidates []occupancyInterval, card model.Card, marginMiB int64) bool {
	if subject.endMillis <= subject.startMillis {
		return false
	}
	relevant := make([]occupancyInterval, 0, len(candidates))
	for _, candidate := range candidates {
		if candidate.cardID != subject.cardID {
			continue
		}
		if !intervalsOverlap(subject.startMillis, subject.endMillis, candidate.startMillis, candidate.endMillis) {
			continue
		}
		if deviceConflict(subject, candidate) {
			return true
		}
		relevant = append(relevant, candidate)
	}
	usable := usableMemory(card, marginMiB)
	points := []int64{subject.startMillis, subject.endMillis}
	for _, candidate := range relevant {
		start := candidate.startMillis
		if start < subject.startMillis {
			start = subject.startMillis
		}
		end := candidate.endMillis
		if end > subject.endMillis {
			end = subject.endMillis
		}
		if start < end {
			points = append(points, start, end)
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
		totalSlices := subject.slices
		totalMemory := subject.memoryMiB
		for _, candidate := range relevant {
			if intervalsOverlap(left, right, candidate.startMillis, candidate.endMillis) {
				totalSlices += candidate.slices
				totalMemory += candidate.memoryMiB
			}
		}
		if totalSlices > card.SliceCount || totalMemory > usable {
			return true
		}
	}
	return false
}

func checkHoldConflicts(
	fixed scenario,
	bookings []reservation.Booking,
	priorLeases []model.Lease,
	priorCommitments []reservation.Commitment,
	now, horizonEnd, marginMiB int64,
) (holdConflicts, acquisitionConflicts int) {
	cardByID := make(map[string]model.Card, len(fixed.cards))
	for _, card := range fixed.cards {
		cardByID[card.ID] = card
	}
	priorIntervals := buildPriorIntervals(priorLeases, priorCommitments, now, horizonEnd)
	bookingIntervals := make([]occupancyInterval, len(bookings))
	for index, booking := range bookings {
		bookingIntervals[index] = bookingExecutionInterval(booking)
	}
	for index, booking := range bookings {
		card, cardKnown := cardByID[booking.Placement.CardID]
		if !cardKnown {
			continue
		}
		holdStart := booking.HoldStartMillis
		if holdStart <= 0 || holdStart > booking.StartMillis {
			holdStart = booking.StartMillis
		}
		if holdStart < now {
			holdStart = now
		}
		if holdStart >= booking.StartMillis {
			continue
		}
		subject := occupancyInterval{
			cardID: booking.Placement.CardID, startMillis: holdStart, endMillis: booking.StartMillis,
			slices: booking.Pod.Slices, memoryMiB: booking.Pod.MemoryMiB,
			deviceKey: bookingDeviceKey(booking), partitionKey: partitionKey(booking.PartitionID),
			cardLevel: booking.DeviceID == "" && booking.PartitionID == "",
			kind:      "hold", id: booking.RequestID,
		}
		priorCandidates := make([]occupancyInterval, 0, len(priorIntervals))
		for _, prior := range priorIntervals {
			if prior.ownerRequestID != "" && prior.ownerRequestID == booking.RequestID {
				continue
			}
			priorCandidates = append(priorCandidates, prior)
		}
		priorConflict := holdWindowConflicts(subject, priorCandidates, card, marginMiB)
		otherCandidates := make([]occupancyInterval, 0, len(bookingIntervals))
		for otherIndex := range bookingIntervals {
			if otherIndex == index {
				continue
			}
			if bookings[otherIndex].RequestID == booking.RequestID {
				continue
			}
			otherCandidates = append(otherCandidates, bookingIntervals[otherIndex])
		}
		otherConflict := holdWindowConflicts(subject, otherCandidates, card, marginMiB)
		if priorConflict || otherConflict {
			holdConflicts++
		}
		if priorConflict {
			acquisitionConflicts++
		}
	}
	return holdConflicts, acquisitionConflicts
}

func plannedIntervalConflict(subject, other occupancyInterval, card model.Card, marginMiB int64) bool {
	if subject.cardID != other.cardID ||
		!intervalsOverlap(subject.startMillis, subject.endMillis, other.startMillis, other.endMillis) {
		return false
	}
	if deviceConflict(subject, other) {
		return true
	}
	if subject.slices+other.slices > card.SliceCount {
		return true
	}
	return subject.memoryMiB+other.memoryMiB > usableMemory(card, marginMiB)
}

func checkReplanConflicts(
	fixed scenario,
	arm armSpec,
	heldBookings, replanBookings []reservation.Booking,
	replanOptions reservation.Options,
	pendingRequests []reservation.Request,
	marginMiB int64,
) (duplicateReplanConflicts, phantomReplanConflicts int) {
	if !arm.replan {
		return 0, 0
	}
	cardByID := make(map[string]model.Card, len(fixed.cards))
	for _, card := range fixed.cards {
		cardByID[card.ID] = card
	}
	heldByID := make(map[string]reservation.Booking, len(heldBookings))
	for _, booking := range heldBookings {
		heldByID[booking.RequestID] = booking
	}
	for _, booking := range replanBookings {
		violated := false
		if _, isHeld := heldByID[booking.RequestID]; isHeld {
			violated = true
		}
		card, cardKnown := cardByID[booking.Placement.CardID]
		if cardKnown {
			subject := bookingExecutionInterval(booking)
			for _, held := range heldBookings {
				if held.RequestID == booking.RequestID {
					continue
				}
				if plannedIntervalConflict(subject, bookingPlannedInterval(held), card, marginMiB) {
					violated = true
				}
			}
		}
		if violated {
			duplicateReplanConflicts++
		}
	}
	heldIDs := make(map[string]bool, len(heldBookings))
	for _, booking := range heldBookings {
		heldIDs[booking.RequestID] = true
	}
	carryCount := make(map[string]int)
	for _, lease := range replanOptions.Leases {
		if owner := carryOwnerFromID(lease.ID); heldIDs[owner] {
			carryCount[owner]++
		}
	}
	for _, commitment := range replanOptions.Commitments {
		if owner := carryOwnerFromID(commitment.ID); heldIDs[owner] {
			carryCount[owner]++
		}
	}
	pendingHeld := make(map[string]bool)
	for _, request := range pendingRequests {
		if heldIDs[request.ID] {
			pendingHeld[request.ID] = true
		}
	}
	for id := range heldIDs {
		if carryCount[id] > 1 || pendingHeld[id] {
			phantomReplanConflicts++
		}
	}
	return duplicateReplanConflicts, phantomReplanConflicts
}
