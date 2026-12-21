package main

import "fmt"

const (
	gateNowMinimum       int8  = 1
	gateNowMaximum       int8  = 3
	gateMaxAgeTicks      int8  = 1
	gateDeclaredMaxAge   int8  = 1
	gateRequestSlices    int   = 1
	gateCardSlices       int   = 2
	gateRequestMemoryMiB int64 = 1536
	gateCardMemoryMiB    int64 = 2048
	gateMarginMiB        int64 = 128
	gateErrorBoundMiB    int64 = 128
)

type gateProfile struct {
	TrueFreeMiB     int64
	MeasuredFreeMiB int64
	DeclaredFreeMiB int64
	AllowFresh      bool
}

var gateProfiles = []gateProfile{
	{TrueFreeMiB: 1536, MeasuredFreeMiB: 1664, DeclaredFreeMiB: 2048, AllowFresh: true},
	{TrueFreeMiB: 2048, MeasuredFreeMiB: 2048, DeclaredFreeMiB: 2048, AllowFresh: true},
	{TrueFreeMiB: 1536, MeasuredFreeMiB: 1536, DeclaredFreeMiB: 2048, AllowFresh: true},
	{TrueFreeMiB: 1536, MeasuredFreeMiB: 1664, DeclaredFreeMiB: 1024, AllowFresh: true},
	{TrueFreeMiB: 1024, MeasuredFreeMiB: 1664, DeclaredFreeMiB: 2048, AllowFresh: false},
}

type gateMeasuredMode uint8

const (
	gateMeasuredModeFresh gateMeasuredMode = iota
	gateMeasuredModeStaleFlag
	gateMeasuredModeOld
	gateMeasuredModeFuture
	gateMeasuredModeMissing
	gateMeasuredModeCount
)

type gateDeclaredMode uint8

const (
	gateDeclaredModeFresh gateDeclaredMode = iota
	gateDeclaredModeOld
	gateDeclaredModeFuture
	gateDeclaredModeMissing
	gateDeclaredModeCount
)

type GateSnapshot struct {
	TrueFreeMiB     int64
	MeasuredFreeMiB int64
	MeasuredAtTick  int8
	StaleFlag       bool
	DeclaredFreeMiB int64
	DeclaredAtTick  int8
}

type GateState struct {
	Now      int8
	Snapshot GateSnapshot
	Admitted bool
}

type gateActionKind uint8

const (
	gateActionUpdate gateActionKind = iota
	gateActionAdvance
	gateActionAdmit
)

type gateAction struct {
	Kind     gateActionKind
	Snapshot GateSnapshot
}

func gateInitialState() GateState {
	return GateState{
		Now: gateNowMinimum,
		Snapshot: GateSnapshot{
			TrueFreeMiB:     1536,
			MeasuredFreeMiB: 1664,
			MeasuredAtTick:  gateNowMinimum,
			DeclaredFreeMiB: 2048,
			DeclaredAtTick:  gateNowMinimum,
		},
	}
}

func gateOldTick(now int8) int8 {
	if now-2 < 1 {
		return 0
	}
	return now - 2
}

func gateSnapshotsForTick(now int8) []GateSnapshot {
	catalog := make([]GateSnapshot, 0, 80)
	seen := make(map[GateSnapshot]struct{})
	add := func(snapshot GateSnapshot) {
		if _, exists := seen[snapshot]; exists {
			return
		}
		seen[snapshot] = struct{}{}
		catalog = append(catalog, snapshot)
	}
	for _, profile := range gateProfiles {
		for measuredMode := gateMeasuredMode(0); measuredMode < gateMeasuredModeCount; measuredMode++ {
			if !profile.AllowFresh && (measuredMode == gateMeasuredModeFresh || measuredMode == gateMeasuredModeFuture) {
				continue
			}
			if profile.AllowFresh && measuredMode == gateMeasuredModeFresh &&
				(profile.MeasuredFreeMiB-profile.TrueFreeMiB > gateErrorBoundMiB ||
					profile.TrueFreeMiB-profile.MeasuredFreeMiB > gateErrorBoundMiB) {
				continue
			}
			var measuredAt int8
			staleFlag := false
			switch measuredMode {
			case gateMeasuredModeFresh:
				measuredAt = now
			case gateMeasuredModeStaleFlag:
				measuredAt = now
				staleFlag = true
			case gateMeasuredModeOld:
				measuredAt = gateOldTick(now)
			case gateMeasuredModeFuture:
				measuredAt = now + 1
			case gateMeasuredModeMissing:
				measuredAt = 0
			}
			for declaredMode := gateDeclaredMode(0); declaredMode < gateDeclaredModeCount; declaredMode++ {
				var declaredAt int8
				switch declaredMode {
				case gateDeclaredModeFresh:
					declaredAt = now
				case gateDeclaredModeOld:
					declaredAt = gateOldTick(now)
				case gateDeclaredModeFuture:
					declaredAt = now + 1
				case gateDeclaredModeMissing:
					declaredAt = 0
				}
				add(GateSnapshot{
					TrueFreeMiB:     profile.TrueFreeMiB,
					MeasuredFreeMiB: profile.MeasuredFreeMiB,
					MeasuredAtTick:  measuredAt,
					StaleFlag:       staleFlag,
					DeclaredFreeMiB: profile.DeclaredFreeMiB,
					DeclaredAtTick:  declaredAt,
				})
			}
		}
	}
	return catalog
}

func enumerateGateActions(state GateState) []gateAction {
	if state.Admitted {
		return nil
	}
	catalog := gateSnapshotsForTick(state.Now)
	actions := make([]gateAction, 0, len(catalog)+2)
	for _, snapshot := range catalog {
		if snapshot == state.Snapshot {
			continue
		}
		actions = append(actions, gateAction{Kind: gateActionUpdate, Snapshot: snapshot})
	}
	if state.Now < gateNowMaximum {
		actions = append(actions, gateAction{Kind: gateActionAdvance})
	}
	actions = append(actions, gateAction{Kind: gateActionAdmit})
	return actions
}

func gateMeasuredFresh(snapshot GateSnapshot, now int8) bool {
	if snapshot.StaleFlag {
		return false
	}
	if snapshot.MeasuredAtTick <= 0 || snapshot.MeasuredAtTick > now {
		return false
	}
	return now-snapshot.MeasuredAtTick <= gateMaxAgeTicks
}

func gateDeclaredFresh(snapshot GateSnapshot, now int8) bool {
	if snapshot.DeclaredAtTick <= 0 || snapshot.DeclaredAtTick > now {
		return false
	}
	return now-snapshot.DeclaredAtTick <= gateDeclaredMaxAge
}

func gateMeasuredEnough(snapshot GateSnapshot) bool {
	return snapshot.MeasuredFreeMiB-gateMarginMiB >= gateRequestMemoryMiB
}

func gateDeclaredEnough(snapshot GateSnapshot) bool {
	return gateCardMemoryMiB >= gateRequestMemoryMiB &&
		gateCardSlices >= gateRequestSlices && snapshot.DeclaredFreeMiB >= gateRequestMemoryMiB
}

func gateArmAdmits(arm string, snapshot GateSnapshot, now int8) bool {
	measuredFresh := gateMeasuredFresh(snapshot, now)
	declaredFresh := gateDeclaredFresh(snapshot, now)
	measuredEnough := gateMeasuredEnough(snapshot)
	declaredEnough := gateDeclaredEnough(snapshot)
	switch arm {
	case armContract:
		return measuredFresh && declaredFresh && measuredEnough && declaredEnough
	case armIgnoreAge:
		return declaredFresh && measuredEnough && declaredEnough
	case armIgnoreDeclaredAge:
		return measuredFresh && measuredEnough && declaredEnough
	default:
		return false
	}
}

func gateStrictViolations(snapshot GateSnapshot, now int8) violationDelta {
	measuredFresh := gateMeasuredFresh(snapshot, now)
	declaredFresh := gateDeclaredFresh(snapshot, now)
	measuredEnough := gateMeasuredEnough(snapshot)
	declaredEnough := gateDeclaredEnough(snapshot)
	var delta violationDelta
	if !measuredFresh || !declaredFresh || !measuredEnough || !declaredEnough {
		delta.c1UnsafeAdmit = 1
	}
	if !measuredFresh {
		delta.c1StaleMeasured = 1
	}
	if !declaredFresh {
		delta.c1StaleDeclared = 1
	}
	if !measuredEnough || !declaredEnough {
		delta.c1MeasuredShortfall = 1
	}
	if snapshot.TrueFreeMiB < gateRequestMemoryMiB {
		delta.c1TrueShortfall = 1
	}
	return delta
}

func applyGateAction(arm string, state GateState, action gateAction) (GateState, bool, violationDelta) {
	switch action.Kind {
	case gateActionUpdate:
		if state.Admitted || state.Snapshot == action.Snapshot {
			return state, false, violationDelta{}
		}
		state.Snapshot = action.Snapshot
		return state, true, violationDelta{}
	case gateActionAdvance:
		if state.Admitted || state.Now >= gateNowMaximum {
			return state, false, violationDelta{}
		}
		state.Now++
		return state, true, violationDelta{}
	case gateActionAdmit:
		if state.Admitted || !gateArmAdmits(arm, state.Snapshot, state.Now) {
			return state, false, violationDelta{}
		}
		delta := gateStrictViolations(state.Snapshot, state.Now)
		state.Admitted = true
		return state, true, delta
	default:
		return state, false, violationDelta{}
	}
}

func runGateArm(arm string, result *Result) error {
	switch arm {
	case armContract, armIgnoreAge, armIgnoreDeclaredAge:
	default:
		return fmt.Errorf("unknown safety_gate arm %q", arm)
	}
	start := gateInitialState()
	return explore(
		start,
		enumerateGateActions,
		func(state GateState, action gateAction) (GateState, bool, violationDelta) {
			return applyGateAction(arm, state, action)
		},
		nil,
		result,
	)
}
