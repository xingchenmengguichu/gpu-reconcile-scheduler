package main

import "fmt"

const (
	gateClockMinimum        int8 = 1
	gateClockMaximum        int8 = 3
	gateMaximumAgeTicks     int8 = 1
	gateRequestSlices       int8 = 1
	gateRequestMemoryMiB         = 1536
	gateCardSlices          int8 = 2
	gateCardMemoryMiB            = 2048
	gateMarginMiB                = 128
	gateMeasurementErrorMiB      = 128
)

type gateProfile struct {
	TrueFreeMiB        int
	MeasuredFreeMiB    int
	DeclaredFreeMiB    int
	DeclaredFreeSlices int8
	DeclaredKnown      bool
	AllowFresh         bool
}

var gateProfiles = []gateProfile{
	// True free memory is above the request while the measured sample
	// under-reports it within the 128 MiB error bound.
	{TrueFreeMiB: 1792, MeasuredFreeMiB: 1664, DeclaredFreeMiB: 2048, DeclaredFreeSlices: 2, DeclaredKnown: true, AllowFresh: true},
	// Measurement-error-bounded boundary: the measured sample over-reports
	// true free by exactly 128 MiB. The 128 MiB gate margin leaves true free
	// at the request, so this profile is the tightest fresh admission.
	{TrueFreeMiB: 1536, MeasuredFreeMiB: 1664, DeclaredFreeMiB: 2048, DeclaredFreeSlices: 2, DeclaredKnown: true, AllowFresh: true},
	{TrueFreeMiB: 2048, MeasuredFreeMiB: 2048, DeclaredFreeMiB: 2048, DeclaredFreeSlices: 2, DeclaredKnown: true, AllowFresh: true},
	{TrueFreeMiB: 1536, MeasuredFreeMiB: 1536, DeclaredFreeMiB: 2048, DeclaredFreeSlices: 2, DeclaredKnown: true, AllowFresh: true},
	{TrueFreeMiB: 1536, MeasuredFreeMiB: 1664, DeclaredFreeMiB: 1024, DeclaredFreeSlices: 2, DeclaredKnown: true, AllowFresh: true},
	{TrueFreeMiB: 1536, MeasuredFreeMiB: 1664, DeclaredFreeMiB: 2048, DeclaredFreeSlices: 0, DeclaredKnown: true, AllowFresh: true},
	{TrueFreeMiB: 1024, MeasuredFreeMiB: 1152, DeclaredFreeMiB: 2048, DeclaredFreeSlices: 2, DeclaredKnown: true, AllowFresh: true},
	// Declared provenance is absent: production cannot observe a declared-free
	// sample or declared timestamp on this snapshot.
	{TrueFreeMiB: 1536, MeasuredFreeMiB: 1664, DeclaredFreeMiB: 0, DeclaredFreeSlices: 0, DeclaredKnown: false, AllowFresh: true},
	// A stale sample may no longer satisfy the fresh measurement-error bound.
	{TrueFreeMiB: 1024, MeasuredFreeMiB: 1664, DeclaredFreeMiB: 2048, DeclaredFreeSlices: 2, DeclaredKnown: true, AllowFresh: false},
}

type gateMeasuredMode uint8

const (
	gateMeasuredFresh gateMeasuredMode = iota
	gateMeasuredStaleFlag
	gateMeasuredOld
	gateMeasuredFuture
	gateMeasuredMissing
	gateMeasuredModeCount
)

type gateSnapshot struct {
	TrueFreeMiB        int
	MeasuredFreeMiB    int
	MeasuredAtTick     int8
	StaleFlag          bool
	DeclaredFreeMiB    int
	DeclaredFreeSlices int8
	DeclaredKnown      bool
}

type gateState struct {
	Now      int8
	Snapshot gateSnapshot
	Admitted bool
}

type gateActionKind uint8

const (
	gateActionSnapshotUpdate gateActionKind = iota
	gateActionAdvanceClock
	gateActionAdmit
)

type gateAction struct {
	Kind     gateActionKind
	Snapshot gateSnapshot
	UseScore bool
}

func gateInitialState() gateState {
	return gateState{
		Now: gateClockMinimum,
		Snapshot: gateSnapshot{
			TrueFreeMiB:        1536,
			MeasuredFreeMiB:    1664,
			MeasuredAtTick:     gateClockMinimum,
			StaleFlag:          false,
			DeclaredFreeMiB:    2048,
			DeclaredFreeSlices: 2,
			DeclaredKnown:      true,
		},
	}
}

func gateOldTick(now int8) int8 {
	if now-2 < gateClockMinimum {
		return 0
	}
	return now - 2
}

func gateSnapshotsForTick(now int8) []gateSnapshot {
	catalog := make([]gateSnapshot, 0, 80)
	seen := make(map[gateSnapshot]struct{})
	add := func(snapshot gateSnapshot) {
		if _, exists := seen[snapshot]; exists {
			return
		}
		seen[snapshot] = struct{}{}
		catalog = append(catalog, snapshot)
	}
	for _, profile := range gateProfiles {
		for measuredMode := gateMeasuredMode(0); measuredMode < gateMeasuredModeCount; measuredMode++ {
			if !profile.AllowFresh && (measuredMode == gateMeasuredFresh || measuredMode == gateMeasuredFuture) {
				continue
			}
			if profile.AllowFresh && measuredMode == gateMeasuredFresh &&
				(profile.MeasuredFreeMiB-profile.TrueFreeMiB > gateMeasurementErrorMiB ||
					profile.TrueFreeMiB-profile.MeasuredFreeMiB > gateMeasurementErrorMiB) {
				continue
			}
			var measuredAt int8
			staleFlag := false
			switch measuredMode {
			case gateMeasuredFresh:
				measuredAt = now
			case gateMeasuredStaleFlag:
				measuredAt = now
				staleFlag = true
			case gateMeasuredOld:
				measuredAt = gateOldTick(now)
			case gateMeasuredFuture:
				measuredAt = now + 1
			case gateMeasuredMissing:
				measuredAt = 0
			}
			add(gateSnapshot{
				TrueFreeMiB:        profile.TrueFreeMiB,
				MeasuredFreeMiB:    profile.MeasuredFreeMiB,
				MeasuredAtTick:     measuredAt,
				StaleFlag:          staleFlag,
				DeclaredFreeMiB:    profile.DeclaredFreeMiB,
				DeclaredFreeSlices: profile.DeclaredFreeSlices,
				DeclaredKnown:      profile.DeclaredKnown,
			})
		}
	}
	return catalog
}

func enumerateGateActions(state gateState) []gateAction {
	if state.Admitted {
		return nil
	}
	catalog := gateSnapshotsForTick(state.Now)
	actions := make([]gateAction, 0, len(catalog)+3)
	for _, snapshot := range catalog {
		if snapshot == state.Snapshot {
			continue
		}
		actions = append(actions, gateAction{Kind: gateActionSnapshotUpdate, Snapshot: snapshot})
	}
	if state.Now < gateClockMaximum {
		actions = append(actions, gateAction{Kind: gateActionAdvanceClock})
	}
	actions = append(actions,
		gateAction{Kind: gateActionAdmit, UseScore: false},
		gateAction{Kind: gateActionAdmit, UseScore: true},
	)
	return actions
}

func gateIsMeasuredFresh(snapshot gateSnapshot, now int8) bool {
	if snapshot.StaleFlag {
		return false
	}
	if snapshot.MeasuredAtTick <= 0 || snapshot.MeasuredAtTick > now {
		return false
	}
	return now-snapshot.MeasuredAtTick <= gateMaximumAgeTicks
}

func gateIsMeasuredFuture(snapshot gateSnapshot, now int8) bool {
	return snapshot.MeasuredAtTick > now
}

func gateIsMeasuredMissing(snapshot gateSnapshot) bool {
	return snapshot.MeasuredAtTick <= 0
}

func gateIsMeasuredStale(snapshot gateSnapshot, now int8) bool {
	if snapshot.StaleFlag {
		return true
	}
	return snapshot.MeasuredAtTick > 0 && snapshot.MeasuredAtTick <= now &&
		now-snapshot.MeasuredAtTick > gateMaximumAgeTicks
}

func gateMarginEnough(snapshot gateSnapshot) bool {
	return snapshot.MeasuredFreeMiB-gateMarginMiB >= gateRequestMemoryMiB
}

func gateFeasible(snapshot gateSnapshot) bool {
	return snapshot.DeclaredKnown &&
		gateCardSlices >= gateRequestSlices &&
		gateCardMemoryMiB >= gateRequestMemoryMiB &&
		snapshot.DeclaredFreeSlices >= gateRequestSlices &&
		snapshot.DeclaredFreeMiB >= gateRequestMemoryMiB
}

func gateDeclaredFallbackFeasible(snapshot gateSnapshot) bool {
	return gateCardSlices >= gateRequestSlices &&
		gateCardMemoryMiB >= gateRequestMemoryMiB &&
		snapshot.MeasuredFreeMiB >= gateRequestMemoryMiB
}

func gateAdmitAllowed(arm string, action gateAction, snapshot gateSnapshot, now int8) bool {
	fresh := gateIsMeasuredFresh(snapshot, now)
	margin := gateMarginEnough(snapshot)
	feasible := gateFeasible(snapshot)
	strict := fresh && margin && feasible
	switch arm {
	case armContract:
		return strict
	case armGateIgnoreFreshness:
		return margin && feasible
	case armGateIgnoreMargin:
		return fresh && feasible
	case armGateIgnoreFeasibility:
		return fresh && margin
	case armGateScoreOverride:
		return strict || action.UseScore
	case armGateDisableGate:
		return feasible
	case armGateDeclaredFallback:
		if !snapshot.DeclaredKnown {
			return fresh && margin && gateDeclaredFallbackFeasible(snapshot)
		}
		return strict
	default:
		return false
	}
}

func gateAdmitViolations(arm string, action gateAction, snapshot gateSnapshot, now int8) violationDelta {
	fresh := gateIsMeasuredFresh(snapshot, now)
	margin := gateMarginEnough(snapshot)
	feasible := gateFeasible(snapshot)
	strict := fresh && margin && feasible
	unsafe := !strict
	delta := violationDelta{}
	if arm == armGateDisableGate {
		unsafe = true
		delta[counterGateDisabledOverride]++
	}
	if arm == armGateScoreOverride && action.UseScore && !strict {
		unsafe = true
		delta[counterGateScoreOverride]++
	}
	if !unsafe {
		return delta
	}
	delta[counterGateUnsafeAdmit]++
	if !fresh {
		if gateIsMeasuredFuture(snapshot, now) {
			delta[counterGateFutureMeasured]++
		}
		if gateIsMeasuredMissing(snapshot) {
			delta[counterGateMissingMeasured]++
		}
		if gateIsMeasuredStale(snapshot, now) {
			delta[counterGateStaleMeasured]++
		}
	}
	if !margin {
		delta[counterGateMarginShortfall]++
	}
	if !snapshot.DeclaredKnown {
		delta[counterGateDeclaredUnavailable]++
	} else if !feasible {
		delta[counterGateFeasibilityShortfall]++
	}
	if snapshot.TrueFreeMiB < gateRequestMemoryMiB {
		delta[counterGateTrueShortfall]++
	}
	return delta
}

func applyGateAction(arm string, state gateState, action gateAction) (gateState, bool, violationDelta) {
	switch action.Kind {
	case gateActionSnapshotUpdate:
		if state.Admitted || state.Snapshot == action.Snapshot {
			return state, false, violationDelta{}
		}
		state.Snapshot = action.Snapshot
		return state, true, violationDelta{}
	case gateActionAdvanceClock:
		if state.Admitted || state.Now >= gateClockMaximum {
			return state, false, violationDelta{}
		}
		state.Now++
		return state, true, violationDelta{}
	case gateActionAdmit:
		if state.Admitted || !gateAdmitAllowed(arm, action, state.Snapshot, state.Now) {
			return state, false, violationDelta{}
		}
		delta := gateAdmitViolations(arm, action, state.Snapshot, state.Now)
		state.Admitted = true
		return state, true, delta
	default:
		return state, false, violationDelta{}
	}
}

func runGateArm(arm string, limits searchLimits, result *Result) error {
	switch arm {
	case armContract, armGateIgnoreFreshness, armGateIgnoreMargin,
		armGateIgnoreFeasibility, armGateScoreOverride, armGateDisableGate,
		armGateDeclaredFallback:
	default:
		return fmt.Errorf("unknown %s arm %q", modelGateAdmission, arm)
	}
	start := gateInitialState()
	return explore(
		start,
		enumerateGateActions,
		func(state gateState, action gateAction) (gateState, bool, violationDelta) {
			return applyGateAction(arm, state, action)
		},
		limits,
		result,
	)
}
