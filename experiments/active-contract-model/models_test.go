package main

import "testing"

func TestGateModelRules(t *testing.T) {
	now := gateClockMinimum
	safe := gateSnapshot{
		TrueFreeMiB:        1536,
		MeasuredFreeMiB:    1664,
		MeasuredAtTick:     now,
		DeclaredFreeMiB:    2048,
		DeclaredFreeSlices: 2,
		DeclaredKnown:      true,
	}
	cases := []struct {
		name        string
		arm         string
		snapshot    gateSnapshot
		useScore    bool
		wantApplied bool
		wantCounter string
	}{
		{name: "contract rejects future sample", arm: armContract, snapshot: func() gateSnapshot { s := safe; s.MeasuredAtTick = now + 1; return s }()},
		{name: "contract rejects missing sample", arm: armContract, snapshot: func() gateSnapshot { s := safe; s.MeasuredAtTick = 0; return s }()},
		{name: "contract rejects stale flag", arm: armContract, snapshot: func() gateSnapshot { s := safe; s.StaleFlag = true; return s }()},
		{name: "contract rejects margin shortfall", arm: armContract, snapshot: func() gateSnapshot { s := safe; s.MeasuredFreeMiB = 1536; return s }()},
		{name: "contract rejects feasibility shortfall", arm: armContract, snapshot: func() gateSnapshot { s := safe; s.DeclaredFreeMiB = 1024; return s }()},
		{name: "contract accepts safe snapshot", arm: armContract, snapshot: safe, wantApplied: true},
		{name: "ignore freshness admits future sample", arm: armGateIgnoreFreshness, snapshot: func() gateSnapshot { s := safe; s.MeasuredAtTick = now + 1; return s }(), wantApplied: true, wantCounter: counterGateFutureMeasured},
		{name: "ignore margin admits shortfall", arm: armGateIgnoreMargin, snapshot: func() gateSnapshot { s := safe; s.MeasuredFreeMiB = 1536; return s }(), wantApplied: true, wantCounter: counterGateMarginShortfall},
		{name: "ignore feasibility admits declared shortfall", arm: armGateIgnoreFeasibility, snapshot: func() gateSnapshot { s := safe; s.DeclaredFreeSlices = 0; return s }(), wantApplied: true, wantCounter: counterGateFeasibilityShortfall},
		{name: "score override admits rejected snapshot", arm: armGateScoreOverride, snapshot: func() gateSnapshot { s := safe; s.MeasuredFreeMiB = 1536; return s }(), useScore: true, wantApplied: true, wantCounter: counterGateScoreOverride},
		{name: "normal path still rejects in score override arm", arm: armGateScoreOverride, snapshot: func() gateSnapshot { s := safe; s.MeasuredFreeMiB = 1536; return s }()},
		{name: "disabled gate admits stale sample", arm: armGateDisableGate, snapshot: func() gateSnapshot { s := safe; s.StaleFlag = true; return s }(), wantApplied: true, wantCounter: counterGateDisabledOverride},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			state := gateState{Now: now, Snapshot: testCase.snapshot}
			next, applied, delta := applyGateAction(testCase.arm, state, gateAction{Kind: gateActionAdmit, UseScore: testCase.useScore})
			if applied != testCase.wantApplied {
				t.Fatalf("applied = %v, want %v", applied, testCase.wantApplied)
			}
			if !applied {
				if next != state {
					t.Fatal("rejected admit mutated state")
				}
				return
			}
			if !next.Admitted {
				t.Fatal("admitted action did not mark state admitted")
			}
			if testCase.wantCounter != "" && delta[testCase.wantCounter] == 0 {
				t.Fatalf("counter %s = 0, want > 0 (delta=%v)", testCase.wantCounter, delta)
			}
		})
	}
}

func TestIdentityModelRules(t *testing.T) {
	initial := identityInitialState()
	reserve := identityAction{Kind: identityActionReserve, Slot: 0, Identity: identityTuples[0]}
	reserved, applied, delta := applyIdentityAction(armContract, initial, reserve)
	if !applied || len(delta) != 0 {
		t.Fatalf("reserve applied=%v delta=%v", applied, delta)
	}
	duplicate := identityAction{Kind: identityActionReserve, Slot: 1, Identity: identityTuples[0]}
	if _, applied, _ := applyIdentityAction(armContract, reserved, duplicate); applied {
		t.Fatal("contract accepted duplicate live occupancy")
	}
	if _, applied, delta := applyIdentityAction(armIdentityDuplicateLive, reserved, duplicate); !applied || delta[counterIdentityDuplicateLive] == 0 {
		t.Fatalf("duplicate mutant applied=%v delta=%v", applied, delta)
	}

	withSnapshotZero := reserved
	withSnapshotZero.SnapshotFree = 0
	snapshot := identityAction{Kind: identityActionSnapshotUpdate, RequestedFree: identityCardCapacityUnits}
	clamped, applied, delta := applyIdentityAction(armContract, withSnapshotZero, snapshot)
	if !applied || clamped.SnapshotFree != 1 || len(delta) != 0 {
		t.Fatalf("contract snapshot free = %d applied=%v delta=%v, want 1", clamped.SnapshotFree, applied, delta)
	}
	freed, applied, delta := applyIdentityAction(armIdentitySnapshotFreeLive, withSnapshotZero, snapshot)
	if !applied || freed.SnapshotFree != identityCardCapacityUnits || delta[counterIdentitySnapshotFreeLive] == 0 {
		t.Fatalf("snapshot mutant free=%d applied=%v delta=%v", freed.SnapshotFree, applied, delta)
	}

	replay := identityAction{Kind: identityActionReplay, Slot: 0, Identity: identityTuples[1]}
	if _, applied, _ := applyIdentityAction(armContract, reserved, replay); applied {
		t.Fatal("contract reinterpreted live identity on replay")
	}
	reinterpreted, applied, delta := applyIdentityAction(armIdentityReinterpretation, reserved, replay)
	if !applied || reinterpreted.Slots[0].Identity != identityTuples[1] || delta[counterIdentityReinterpretation] == 0 {
		t.Fatalf("reinterpret mutant applied=%v identity=%+v delta=%v", applied, reinterpreted.Slots[0].Identity, delta)
	}

	terminalSlots := [identitySlotCount]identitySlot{
		{Phase: identityPhaseTerminal, Identity: identityTuples[0]},
	}
	crashed := identityState{
		Slots:        terminalSlots,
		Durable:      terminalSlots,
		SnapshotFree: 1,
		Crashed:      true,
	}
	restored, applied, delta := applyIdentityAction(armContract, crashed, identityAction{Kind: identityActionRestore})
	if !applied || restored.Slots[0].Phase != identityPhaseTerminal || len(delta) != 0 {
		t.Fatalf("contract restore applied=%v slots=%+v delta=%v", applied, restored.Slots, delta)
	}
	resurrected, applied, delta := applyIdentityAction(armIdentityTerminalResurrect, crashed, identityAction{Kind: identityActionRestore})
	if !applied || resurrected.Slots[0].Phase != identityPhaseActive || delta[counterIdentityTerminalResurrect] == 0 {
		t.Fatalf("resurrection mutant applied=%v slots=%+v delta=%v", applied, resurrected.Slots, delta)
	}
}

func evidenceTestState(t *testing.T, now int8, bound bool, active bool) evidenceState {
	t.Helper()
	state := evidenceInitialState()
	var applied bool
	state, applied, _ = applyEvidenceAction(armContract, state, evidenceAction{Kind: evidenceActionCreatePending, DeviceID: evidenceDeviceFirst})
	if !applied {
		t.Fatal("create pending not applied")
	}
	for state.Now < now {
		state, applied, _ = applyEvidenceAction(armContract, state, evidenceAction{Kind: evidenceActionAdvanceClock})
		if !applied {
			t.Fatal("advance clock not applied")
		}
	}
	if bound {
		state, applied, _ = applyEvidenceAction(armContract, state, evidenceAction{Kind: evidenceActionBindPod})
		if !applied {
			t.Fatal("bind pod not applied")
		}
	}
	if active {
		state, applied, _ = applyEvidenceAction(armContract, state, evidenceAction{Kind: evidenceActionActivate})
		if !applied {
			t.Fatal("activate not applied")
		}
	}
	return state
}

func TestEvidenceModelRules(t *testing.T) {
	unbound := evidenceTestState(t, 1, false, false)
	if _, applied, _ := applyEvidenceAction(armContract, unbound, evidenceAction{
		Kind:     evidenceActionObserveEvidence,
		Evidence: evidenceRecord{Present: true},
	}); applied {
		t.Fatal("contract accepted evidence for an unbound pending lease")
	}
	expired, applied, delta := applyEvidenceAction(armContract, unbound, evidenceAction{Kind: evidenceActionTimerReclaim})
	if !applied || expired.Lease.Phase != evidencePhaseExpired || len(delta) != 0 {
		t.Fatalf("unbound pending expiry applied=%v phase=%v delta=%v", applied, expired.Lease.Phase, delta)
	}
	if _, applied, delta := applyEvidenceAction(armEvidenceUnboundActive, unbound, evidenceAction{Kind: evidenceActionActivate}); !applied || delta[counterEvidenceUnboundActive] == 0 {
		t.Fatalf("unbound active mutant applied=%v delta=%v", applied, delta)
	}
	if _, applied, _ := applyEvidenceAction(armContract, unbound, evidenceAction{Kind: evidenceActionActivate}); applied {
		t.Fatal("contract activated unbound pending lease")
	}

	boundPending := evidenceTestState(t, 2, true, false)
	if _, applied, _ := applyEvidenceAction(armContract, boundPending, evidenceAction{Kind: evidenceActionTimerReclaim}); applied {
		t.Fatal("contract timer-reclaimed bound pending lease")
	}
	if _, applied, delta := applyEvidenceAction(armEvidenceTimerBoundPending, boundPending, evidenceAction{Kind: evidenceActionTimerReclaim}); !applied || delta[counterEvidenceTimerBoundPending] == 0 {
		t.Fatalf("bound pending timer mutant applied=%v delta=%v", applied, delta)
	}

	active := evidenceTestState(t, 2, true, true)
	if _, applied, _ := applyEvidenceAction(armContract, active, evidenceAction{Kind: evidenceActionTimerReclaim}); applied {
		t.Fatal("contract timer-reclaimed active lease")
	}
	if _, applied, delta := applyEvidenceAction(armEvidenceTimerActive, active, evidenceAction{Kind: evidenceActionTimerReclaim}); !applied || delta[counterEvidenceTimerActive] == 0 {
		t.Fatalf("active timer mutant applied=%v delta=%v", applied, delta)
	}

	validRecord := evidenceRecord{
		Present:            true,
		PodGone:            true,
		DeviceReleased:     true,
		TargetPodUID:       active.Lease.PodUID,
		TargetDeviceID:     active.Lease.DeviceID,
		ObservedAt:         active.Now,
		RecordedAt:         active.Now,
		ObserverAuthorized: true,
	}
	if _, applied, _ := applyEvidenceAction(armContract, active, evidenceAction{Kind: evidenceActionTerminalize, Target: evidencePhaseReleased}); applied {
		t.Fatal("contract terminalized without evidence")
	}
	if _, applied, delta := applyEvidenceAction(armEvidenceIncomplete, active, evidenceAction{Kind: evidenceActionTerminalize, Target: evidencePhaseReleased}); !applied || delta[counterEvidenceMissing] == 0 {
		t.Fatalf("missing evidence mutant applied=%v delta=%v", applied, delta)
	}

	invalidCases := []struct {
		name        string
		arm         string
		record      evidenceRecord
		wantCounter string
	}{
		{
			name:        "incomplete",
			arm:         armEvidenceIncomplete,
			record:      func() evidenceRecord { r := validRecord; r.DeviceReleased = false; return r }(),
			wantCounter: counterEvidenceIncomplete,
		},
		{
			name:        "wrong pod identity",
			arm:         armEvidenceWrongIdentity,
			record:      func() evidenceRecord { r := validRecord; r.TargetPodUID = 2; return r }(),
			wantCounter: counterEvidenceWrongIdentity,
		},
		{
			name:        "wrong device identity",
			arm:         armEvidenceWrongIdentity,
			record:      func() evidenceRecord { r := validRecord; r.TargetDeviceID = 2; return r }(),
			wantCounter: counterEvidenceWrongIdentity,
		},
		{
			name:        "unauthorized observer",
			arm:         armEvidenceUnauthorized,
			record:      func() evidenceRecord { r := validRecord; r.ObserverAuthorized = false; return r }(),
			wantCounter: counterEvidenceUnauthorized,
		},
		{
			name:        "timestamp before activation",
			arm:         armEvidenceInvalidTimestamp,
			record:      func() evidenceRecord { r := validRecord; r.ObservedAt = 1; r.RecordedAt = 1; return r }(),
			wantCounter: counterEvidenceInvalidTimestamp,
		},
		{
			name:        "future timestamp",
			arm:         armEvidenceInvalidTimestamp,
			record:      func() evidenceRecord { r := validRecord; r.ObservedAt = active.Now + 1; return r }(),
			wantCounter: counterEvidenceInvalidTimestamp,
		},
		{
			name:        "zero timestamp",
			arm:         armEvidenceInvalidTimestamp,
			record:      func() evidenceRecord { r := validRecord; r.ObservedAt = 0; return r }(),
			wantCounter: counterEvidenceInvalidTimestamp,
		},
	}
	for _, testCase := range invalidCases {
		t.Run(testCase.name, func(t *testing.T) {
			withEvidence := active
			withEvidence.Evidence = testCase.record
			if _, applied, _ := applyEvidenceAction(armContract, withEvidence, evidenceAction{Kind: evidenceActionTerminalize, Target: evidencePhaseReleased}); applied {
				t.Fatal("contract accepted invalid evidence")
			}
			if _, applied, delta := applyEvidenceAction(testCase.arm, withEvidence, evidenceAction{Kind: evidenceActionTerminalize, Target: evidencePhaseReleased}); !applied || delta[testCase.wantCounter] == 0 {
				t.Fatalf("mutant applied=%v delta=%v, want %s", applied, delta, testCase.wantCounter)
			}
		})
	}

	withValid := active
	withValid.Evidence = validRecord
	terminal, applied, delta := applyEvidenceAction(armContract, withValid, evidenceAction{Kind: evidenceActionTerminalize, Target: evidencePhaseReleased})
	if !applied || terminal.Lease.Phase != evidencePhaseReleased || len(delta) != 0 {
		t.Fatalf("contract valid terminalize applied=%v phase=%v delta=%v", applied, terminal.Lease.Phase, delta)
	}
	for _, action := range []evidenceAction{
		{Kind: evidenceActionActivate},
		{Kind: evidenceActionTimerReclaim},
		{Kind: evidenceActionTerminalize, Target: evidencePhaseFailed},
	} {
		if _, applied, _ := applyEvidenceAction(armContract, terminal, action); applied {
			t.Fatalf("terminal lease accepted action %+v", action)
		}
	}
	returned, applied, _ := applyEvidenceAction(armContract, terminal, evidenceAction{Kind: evidenceActionReturnCapacity})
	if !applied || !returned.CapacityReturned {
		t.Fatalf("first capacity return applied=%v returned=%v", applied, returned.CapacityReturned)
	}
	if _, applied, _ := applyEvidenceAction(armContract, returned, evidenceAction{Kind: evidenceActionReturnCapacity}); applied {
		t.Fatal("contract returned capacity twice")
	}
	if _, applied, delta := applyEvidenceAction(armEvidenceDoubleReturn, returned, evidenceAction{Kind: evidenceActionReturnCapacity}); !applied || delta[counterEvidenceDoubleReturn] == 0 {
		t.Fatalf("double return mutant applied=%v delta=%v", applied, delta)
	}

	terminalSlots := evidenceLease{Phase: evidencePhaseReleased, PodUID: 1, DeviceID: 1}
	crashed := evidenceState{
		Now:     active.Now,
		Lease:   terminalSlots,
		Durable: terminalSlots,
		Crashed: true,
	}
	restored, applied, delta := applyEvidenceAction(armContract, crashed, evidenceAction{Kind: evidenceActionRestore})
	if !applied || restored.Lease.Phase != evidencePhaseReleased || len(delta) != 0 {
		t.Fatalf("contract restore applied=%v phase=%v delta=%v", applied, restored.Lease.Phase, delta)
	}
	resurrected, applied, delta := applyEvidenceAction(armEvidenceTerminalResurrect, crashed, evidenceAction{Kind: evidenceActionRestore})
	if !applied || resurrected.Lease.Phase != evidencePhaseActive || delta[counterEvidenceTerminalResurrect] == 0 {
		t.Fatalf("evidence resurrection mutant applied=%v phase=%v delta=%v", applied, resurrected.Lease.Phase, delta)
	}
}

func TestGateDeclaredUnknownAndMeasurementBoundRules(t *testing.T) {
	now := gateClockMinimum
	bounded := gateSnapshot{
		TrueFreeMiB: 1536, MeasuredFreeMiB: 1664, MeasuredAtTick: now,
		DeclaredFreeMiB: 2048, DeclaredFreeSlices: 2, DeclaredKnown: true,
	}
	if _, applied, delta := applyGateAction(armContract, gateState{Now: now, Snapshot: bounded}, gateAction{Kind: gateActionAdmit}); !applied || len(delta) != 0 {
		t.Fatalf("contract bounded-error admit applied=%v delta=%v, want applied without violations", applied, delta)
	}
	unknown := bounded
	unknown.DeclaredFreeMiB = 0
	unknown.DeclaredFreeSlices = 0
	unknown.DeclaredKnown = false
	if _, applied, _ := applyGateAction(armContract, gateState{Now: now, Snapshot: unknown}, gateAction{Kind: gateActionAdmit}); applied {
		t.Fatal("contract admitted declared-unknown snapshot")
	}
	next, applied, delta := applyGateAction(armGateDeclaredFallback, gateState{Now: now, Snapshot: unknown}, gateAction{Kind: gateActionAdmit})
	if !applied || !next.Admitted || delta[counterGateDeclaredUnavailable] == 0 {
		t.Fatalf("declared fallback arm applied=%v delta=%v, want declared_unavailable", applied, delta)
	}
	if _, applied, delta := applyGateAction(armGateDeclaredFallback, gateState{Now: now, Snapshot: bounded}, gateAction{Kind: gateActionAdmit}); !applied || len(delta) != 0 {
		t.Fatalf("declared fallback arm rejected known bounded snapshot: applied=%v delta=%v", applied, delta)
	}
}

func closedLoopTestActiveState(t *testing.T, now int8) closedLoopState {
	t.Helper()
	state := closedLoopInitialState()
	steps := []closedLoopAction{
		{Kind: closedLoopActionReserve},
		{Kind: closedLoopActionBind},
		{Kind: closedLoopActionActivate},
	}
	for _, action := range steps {
		var applied bool
		state, applied, _ = applyClosedLoopAction(armContract, state, action)
		if !applied {
			t.Fatalf("setup action %+v not applied", action)
		}
	}
	for state.Now < now {
		var applied bool
		state, applied, _ = applyClosedLoopAction(armContract, state, closedLoopAction{Kind: closedLoopActionAdvanceClock})
		if !applied {
			t.Fatal("setup advance clock not applied")
		}
	}
	return state
}

func TestClosedLoopModelRules(t *testing.T) {
	active := closedLoopTestActiveState(t, closedLoopClockMaximum)
	active, applied, _ := applyClosedLoopAction(armContract, active, closedLoopAction{Kind: closedLoopActionAnnotate})
	if !applied {
		t.Fatal("annotate not applied")
	}
	observerState, applied, _ := applyClosedLoopAction(armContract, active, closedLoopAction{Kind: closedLoopActionObserverDiscover})
	if !applied || !observerState.ObserverTracked {
		t.Fatalf("observer discover applied=%v tracked=%v", applied, observerState.ObserverTracked)
	}
	gone, applied, _ := applyClosedLoopAction(armContract, observerState, closedLoopAction{Kind: closedLoopActionObservePodGone})
	if !applied {
		t.Fatal("observe pod gone not applied")
	}
	released, applied, _ := applyClosedLoopAction(armContract, gone, closedLoopAction{Kind: closedLoopActionObserveDeviceRelease})
	if !applied {
		t.Fatal("observe device release not applied")
	}
	if _, applied, _ := applyClosedLoopAction(armContract, released, closedLoopAction{Kind: closedLoopActionAdvanceClock}); applied {
		t.Fatal("clock advanced after maximum tick")
	}

	missingOrdered := closedLoopAction{Kind: closedLoopActionSubmitEvidence, EvidenceMode: closedLoopEvidenceMissingOrdered}
	if _, applied, _ := applyClosedLoopAction(armContract, released, missingOrdered); applied {
		t.Fatal("contract accepted evidence without ordered timestamps")
	}
	ordered := closedLoopAction{Kind: closedLoopActionSubmitEvidence, EvidenceMode: closedLoopEvidenceOrdered}
	terminal, applied, delta := applyClosedLoopAction(armContract, released, ordered)
	if !applied || terminal.Phase != closedLoopPhaseReleased || len(delta) != 0 {
		t.Fatalf("contract ordered evidence applied=%v phase=%v delta=%v", applied, terminal.Phase, delta)
	}

	stale := closedLoopTestActiveState(t, 1)
	stale, _, _ = applyClosedLoopAction(armContract, stale, closedLoopAction{Kind: closedLoopActionObserverDiscover})
	stale, _, _ = applyClosedLoopAction(armContract, stale, closedLoopAction{Kind: closedLoopActionObservePodGone})
	stale, _, _ = applyClosedLoopAction(armContract, stale, closedLoopAction{Kind: closedLoopActionObserveDeviceRelease})
	stale, _, _ = applyClosedLoopAction(armContract, stale, closedLoopAction{Kind: closedLoopActionAdvanceClock})
	stale, _, _ = applyClosedLoopAction(armContract, stale, closedLoopAction{Kind: closedLoopActionAdvanceClock})
	if _, applied, _ := applyClosedLoopAction(armContract, stale, ordered); applied {
		t.Fatal("contract accepted stale evidence")
	}
	if _, applied, delta := applyClosedLoopAction(armClosedLoopEvidenceFreshness, stale, ordered); !applied || delta[counterClosedLoopEvidenceFreshness] == 0 {
		t.Fatalf("freshness mutant applied=%v delta=%v", applied, delta)
	}
	if _, applied, delta := applyClosedLoopAction(armClosedLoopEvidenceOrdering, released, missingOrdered); !applied || delta[counterClosedLoopEvidenceOrdering] == 0 {
		t.Fatalf("ordering mutant applied=%v delta=%v", applied, delta)
	}

	annotationLost := active
	annotationLost, _, _ = applyClosedLoopAction(armContract, annotationLost, closedLoopAction{Kind: closedLoopActionLoseAnnotation})
	annotationLost, _, _ = applyClosedLoopAction(armContract, annotationLost, closedLoopAction{Kind: closedLoopActionObserverRestart})
	annotationLost, _, _ = applyClosedLoopAction(armContract, annotationLost, closedLoopAction{Kind: closedLoopActionObservePodGone})
	if discovered, applied, delta := applyClosedLoopAction(armContract, annotationLost, closedLoopAction{Kind: closedLoopActionObserverDiscover}); !applied || !discovered.ObserverTracked || len(delta) != 0 {
		t.Fatalf("contract annotation-loss discovery applied=%v tracked=%v delta=%v", applied, discovered.ObserverTracked, delta)
	}
	if _, applied, delta := applyClosedLoopAction(armClosedLoopObserverAnnotationsOnly, annotationLost, closedLoopAction{Kind: closedLoopActionObserverDiscover}); !applied || delta[counterClosedLoopObserverAnnotationLoss] == 0 {
		t.Fatalf("annotations-only mutant applied=%v delta=%v", applied, delta)
	}

	conflicting := released
	conflicting, _, _ = applyClosedLoopAction(armContract, conflicting, closedLoopAction{Kind: closedLoopActionConflictAnnotation})
	if _, applied, _ := applyClosedLoopAction(armContract, conflicting, ordered); applied {
		t.Fatal("contract accepted evidence with conflicting annotation")
	}
	if _, applied, delta := applyClosedLoopAction(armClosedLoopAnnotationConflict, conflicting, ordered); !applied || delta[counterClosedLoopAnnotationConflict] == 0 {
		t.Fatalf("annotation conflict mutant applied=%v delta=%v", applied, delta)
	}

	empty := closedLoopInitialState()
	strictFilter := closedLoopAction{Kind: closedLoopActionSchedulerFilter, UseLegacyPath: false}
	legacyFilter := closedLoopAction{Kind: closedLoopActionSchedulerFilter, UseLegacyPath: true}
	if _, applied, _ := applyClosedLoopAction(armContract, empty, strictFilter); applied {
		t.Fatal("contract strict filter admitted pod without live lease")
	}
	if _, applied, delta := applyClosedLoopAction(armClosedLoopStrictPathBypass, empty, legacyFilter); !applied || delta[counterClosedLoopStrictPathBypass] == 0 {
		t.Fatalf("strict path bypass mutant applied=%v delta=%v", applied, delta)
	}
	if _, applied, _ := applyClosedLoopAction(armContract, empty, closedLoopAction{Kind: closedLoopActionSchedulerPreempt}); applied {
		t.Fatal("contract allowed strict preemption")
	}
	if _, applied, delta := applyClosedLoopAction(armClosedLoopPreemptBypass, empty, closedLoopAction{Kind: closedLoopActionSchedulerPreempt}); !applied || delta[counterClosedLoopPreemptBypass] == 0 {
		t.Fatalf("preempt bypass mutant applied=%v delta=%v", applied, delta)
	}

	if _, applied, _ := applyClosedLoopAction(armContract, active, closedLoopAction{Kind: closedLoopActionReturnCapacity}); applied {
		t.Fatal("contract returned capacity for a live lease")
	}
	if _, applied, delta := applyClosedLoopAction(armClosedLoopCapacityEarlyReturn, active, closedLoopAction{Kind: closedLoopActionReturnCapacity}); !applied || delta[counterClosedLoopCapacityEarlyReturn] == 0 {
		t.Fatalf("early return mutant applied=%v delta=%v", applied, delta)
	}
	returned, applied, _ := applyClosedLoopAction(armContract, terminal, closedLoopAction{Kind: closedLoopActionReturnCapacity})
	if !applied || !returned.CapacityReturned {
		t.Fatalf("contract return capacity applied=%v returned=%v", applied, returned.CapacityReturned)
	}
	if _, applied, delta := applyClosedLoopAction(armClosedLoopCapacityDoubleReturn, returned, closedLoopAction{Kind: closedLoopActionReturnCapacity}); !applied || delta[counterClosedLoopCapacityDoubleReturn] == 0 {
		t.Fatalf("double return mutant applied=%v delta=%v", applied, delta)
	}
}
