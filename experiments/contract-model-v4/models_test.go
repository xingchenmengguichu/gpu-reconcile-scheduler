package main

import "testing"

func recoveryStep(t *testing.T, arm string, state recoveryState, action recoveryAction, wantApplied bool) recoveryState {
	t.Helper()
	next, applied := applyRecoveryAction(arm, state, action)
	if applied != wantApplied {
		t.Fatalf("%s %+v on %+v applied=%v, want %v", arm, action, state, applied, wantApplied)
	}
	if applied {
		return next
	}
	return state
}

func TestRecoveryCapacityResurrectionSequence(t *testing.T) {
	start := recoveryInitialState()
	contract := start
	contract = recoveryStep(t, armContract, contract, recoveryAction{Kind: recoveryActionCreatePending}, true)
	contract = recoveryStep(t, armContract, contract, recoveryAction{Kind: recoveryActionPersist}, true)
	contract = recoveryStep(t, armContract, contract, recoveryAction{Kind: recoveryActionActivate}, true)
	contract = recoveryStep(t, armContract, contract, recoveryAction{Kind: recoveryActionPersist}, true)
	contract = recoveryStep(t, armContract, contract, recoveryAction{Kind: recoveryActionRelease, Target: recoveryReleased}, true)
	// Terminal live state alone is not enough to return capacity before the
	// terminal state is durable.
	contract = recoveryStep(t, armContract, contract, recoveryAction{Kind: recoveryActionReturnCapacity}, false)
	contract = recoveryStep(t, armContract, contract, recoveryAction{Kind: recoveryActionPersist}, true)
	contract = recoveryStep(t, armContract, contract, recoveryAction{Kind: recoveryActionReturnCapacity}, true)
	contract = recoveryStep(t, armContract, contract, recoveryAction{Kind: recoveryActionCrash}, true)
	contract = recoveryStep(t, armContract, contract, recoveryAction{Kind: recoveryActionRestore}, true)
	if contract.Live != recoveryReleased || contract.Durable != recoveryReleased || !contract.Returned || contract.Crashed {
		t.Fatalf("contract terminal restore state = %+v", contract)
	}
	if recoveryViolates(contract) {
		t.Fatalf("contract state violates live+returned invariant: %+v", contract)
	}

	beforePersist := start
	for _, action := range []recoveryAction{
		{Kind: recoveryActionCreatePending},
		{Kind: recoveryActionPersist},
		{Kind: recoveryActionActivate},
		{Kind: recoveryActionPersist},
		{Kind: recoveryActionRelease, Target: recoveryReleased},
	} {
		beforePersist = recoveryStep(t, armReturnWithoutDurableTerminal, beforePersist, action, true)
	}
	beforePersist = recoveryStep(t, armReturnWithoutDurableTerminal, beforePersist, recoveryAction{Kind: recoveryActionReturnCapacity}, true)
	beforePersist = recoveryStep(t, armReturnWithoutDurableTerminal, beforePersist, recoveryAction{Kind: recoveryActionCrash}, true)
	beforePersist = recoveryStep(t, armReturnWithoutDurableTerminal, beforePersist, recoveryAction{Kind: recoveryActionRestore}, true)
	if beforePersist.Live != recoveryActive || beforePersist.Durable != recoveryActive || !beforePersist.Returned {
		t.Fatalf("mutant return+restore state = %+v, want live returned active lease", beforePersist)
	}
	if !recoveryViolates(beforePersist) {
		t.Fatalf("mutant return-before-persist was not a live+returned violation: %+v", beforePersist)
	}

	resurrect := recoveryStep(t, armRecoveryResurrectTerminal, contract, recoveryAction{Kind: recoveryActionCrash}, true)
	resurrect = recoveryStep(t, armRecoveryResurrectTerminal, resurrect, recoveryAction{Kind: recoveryActionRestore}, true)
	if resurrect.Live != recoveryActive || resurrect.Durable != recoveryReleased || !resurrect.Returned {
		t.Fatalf("resurrect mutant restore state = %+v, want terminal durable resurrected live", resurrect)
	}
	if !recoveryViolates(resurrect) {
		t.Fatalf("resurrected terminal became live with returned capacity: %+v", resurrect)
	}
}

func TestWindowTerminalActiveOccupancyBlocksUntilTerminal(t *testing.T) {
	state := windowTerminalInitialState()
	var ok bool
	state, ok = applyWindowTerminalAction(armContract, state, windowTerminalAction{Kind: windowTerminalActionHold})
	if !ok || state.Phase != windowTerminalPending {
		t.Fatalf("hold = %+v ok=%v", state, ok)
	}
	state, ok = applyWindowTerminalAction(armContract, state, windowTerminalAction{Kind: windowTerminalActionActivate, HardEnd: true})
	if !ok || state.Phase != windowTerminalActive {
		t.Fatalf("activate = %+v ok=%v", state, ok)
	}
	state, ok = applyWindowTerminalAction(armContract, state, windowTerminalAction{Kind: windowTerminalActionAdvance})
	if !ok || state.Now != state.End {
		t.Fatalf("advance to hard end = %+v ok=%v", state, ok)
	}
	if !windowTerminalOccupied(armContract, state) || windowTerminalViolates(armContract, state) {
		t.Fatalf("contract active lease at hard end must stay occupied: %+v", state)
	}
	if windowTerminalOccupied(armFreeAtHardEnd, state) || !windowTerminalViolates(armFreeAtHardEnd, state) {
		t.Fatalf("mutant_free_at_hard_end did not release at hard end: %+v", state)
	}
	if !windowTerminalOccupied(armFreeWithEvidenceBeforeTerminal, state) || windowTerminalViolates(armFreeWithEvidenceBeforeTerminal, state) {
		t.Fatalf("evidence mutant released before both evidence bits: %+v", state)
	}
	for _, kind := range []windowTerminalActionKind{windowTerminalActionObservePodGone, windowTerminalActionObserveDeviceReleased} {
		state, ok = applyWindowTerminalAction(armContract, state, windowTerminalAction{Kind: kind})
		if !ok {
			t.Fatalf("observe action %v rejected on %+v", kind, state)
		}
	}
	if !windowTerminalOccupied(armContract, state) {
		t.Fatalf("contract active lease with complete evidence but no terminal state must occupy: %+v", state)
	}
	if windowTerminalOccupied(armFreeWithEvidenceBeforeTerminal, state) || !windowTerminalViolates(armFreeWithEvidenceBeforeTerminal, state) {
		t.Fatalf("evidence mutant did not release nonterminal active lease: %+v", state)
	}
	state, ok = applyWindowTerminalAction(armContract, state, windowTerminalAction{Kind: windowTerminalActionComplete})
	if !ok || state.Phase != windowTerminalDone {
		t.Fatalf("complete = %+v ok=%v", state, ok)
	}
	if windowTerminalOccupied(armContract, state) || windowTerminalViolates(armContract, state) {
		t.Fatalf("terminal lease still occupied: %+v", state)
	}
}

func TestActivationWindowBoundariesAndMutants(t *testing.T) {
	validCases := []struct {
		name    string
		profile activationProfile
		now     int8
	}{
		{name: "at start scheduled-only", profile: activationProfileScheduledOnly, now: 1},
		{name: "before hard earlier", profile: activationProfileHardEarlier, now: 1},
		{name: "before hard equal", profile: activationProfileHardEqual, now: 1},
		{name: "before both ends", profile: activationProfileHardLater, now: 2},
	}
	for _, tc := range validCases {
		t.Run(tc.name, func(t *testing.T) {
			if !activationContractAllows(tc.profile, tc.now) {
				t.Fatalf("contract unexpectedly rejects %+v at %d", tc.profile, tc.now)
			}
			state := activationWindowState{Configured: true, Profile: tc.profile, Now: tc.now}
			applied, ok := applyActivationWindowAction(armContract, state, activationWindowAction{Kind: activationWindowActionActivate})
			if !ok || !applied.Activated || activationWindowViolates(applied) {
				t.Fatalf("contract activation = %+v ok=%v", applied, ok)
			}
		})
	}

	invalidCases := []struct {
		name      string
		profile   activationProfile
		now       int8
		leakArm   string
		checkLeak bool
	}{
		{name: "early before start", profile: activationProfileScheduledOnly, now: 0, leakArm: armIgnoreActivationStart, checkLeak: true},
		{name: "at scheduled end", profile: activationProfileScheduledOnly, now: 2, leakArm: armIgnoreScheduledEnd, checkLeak: true},
		{name: "after scheduled end", profile: activationProfileScheduledOnly, now: 3, leakArm: armIgnoreScheduledEnd, checkLeak: true},
		{name: "at earlier hard end", profile: activationProfileHardEarlier, now: 2, leakArm: armIgnoreHardEnd, checkLeak: true},
		{name: "at equal hard and scheduled end", profile: activationProfileHardEqual, now: 2},
		{name: "at scheduled end with later hard end", profile: activationProfileHardLater, now: 3, leakArm: armIgnoreScheduledEnd, checkLeak: true},
		{name: "at later hard end past scheduled end", profile: activationProfileHardLater, now: 4},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			if activationContractAllows(tc.profile, tc.now) {
				t.Fatalf("contract unexpectedly allows %+v at %d", tc.profile, tc.now)
			}
			state := activationWindowState{Configured: true, Profile: tc.profile, Now: tc.now}
			if applied, ok := applyActivationWindowAction(armContract, state, activationWindowAction{Kind: activationWindowActionActivate}); ok || applied.Activated {
				t.Fatalf("contract activation accepted invalid boundary: %+v", applied)
			}
			if !tc.checkLeak {
				return
			}
			applied, ok := applyActivationWindowAction(tc.leakArm, state, activationWindowAction{Kind: activationWindowActionActivate})
			if !ok || !applied.Activated || !activationWindowViolates(applied) {
				t.Fatalf("%s did not leak invalid activation: state=%+v ok=%v applied=%+v", tc.leakArm, state, ok, applied)
			}
		})
	}
}

func TestDurablePolicyReopenBlocksEvidenceFreeTerminal(t *testing.T) {
	start := durablePolicyInitialState()
	contract := start
	for _, action := range []durablePolicyAction{
		{Kind: durablePolicyActionEnable},
		{Kind: durablePolicyActionReopen},
	} {
		next, ok := applyDurablePolicyAction(armContract, contract, action)
		if !ok {
			t.Fatalf("contract action %+v rejected from %+v", action, contract)
		}
		contract = next
	}
	if !contract.Reopened || !contract.Enabled || !contract.EverEnabled {
		t.Fatalf("contract reopen lost durable policy: %+v", contract)
	}
	if next, ok := applyDurablePolicyAction(armContract, contract, durablePolicyAction{Kind: durablePolicyActionTerminalize}); ok || next.Done {
		t.Fatalf("contract allowed evidence-free terminal after reopen: %+v", next)
	}
	contract, ok := applyDurablePolicyAction(armContract, contract, durablePolicyAction{Kind: durablePolicyActionObserveEvidence})
	if !ok {
		t.Fatal("contract rejected evidence observation")
	}
	contract, ok = applyDurablePolicyAction(armContract, contract, durablePolicyAction{Kind: durablePolicyActionTerminalize})
	if !ok || !contract.Done || !contract.TerminalEvidence || durablePolicyViolates(contract) {
		t.Fatalf("contract evidenced terminal = %+v ok=%v", contract, ok)
	}

	drop := start
	for _, action := range []durablePolicyAction{
		{Kind: durablePolicyActionEnable},
		{Kind: durablePolicyActionReopen},
	} {
		drop, _ = applyDurablePolicyAction(armDropPolicyOnReopen, drop, action)
	}
	if drop.Enabled || !durablePolicyViolates(drop) {
		t.Fatalf("drop-policy mutant did not lose policy on reopen: %+v", drop)
	}
	drop, ok = applyDurablePolicyAction(armDropPolicyOnReopen, drop, durablePolicyAction{Kind: durablePolicyActionTerminalize})
	if !ok || !drop.Done || !durablePolicyViolates(drop) {
		t.Fatalf("drop-policy mutant did not accept evidence-free terminal: %+v ok=%v", drop, ok)
	}

	bypass := start
	for _, action := range []durablePolicyAction{
		{Kind: durablePolicyActionEnable},
		{Kind: durablePolicyActionReopen},
	} {
		bypass, _ = applyDurablePolicyAction(armAllowEvidenceFreeTerminal, bypass, action)
	}
	bypass, ok = applyDurablePolicyAction(armAllowEvidenceFreeTerminal, bypass, durablePolicyAction{Kind: durablePolicyActionTerminalize})
	if !ok || !bypass.Done || bypass.TerminalEvidence || !durablePolicyViolates(bypass) {
		t.Fatalf("evidence-free-terminal mutant not detected: %+v ok=%v", bypass, ok)
	}
}

func evidenceTestState(profile evidenceBoundsProfile, now, podTimestamp, deviceTimestamp int8, podSeen, deviceSeen bool) evidenceBoundsState {
	start, activation := evidenceProfileBounds(profile)
	return evidenceBoundsState{
		Phase:           evidenceBoundsActive,
		Profile:         profile,
		Now:             now,
		Start:           start,
		Activation:      activation,
		PodSeen:         podSeen,
		PodTimestamp:    podTimestamp,
		DeviceSeen:      deviceSeen,
		DeviceTimestamp: deviceTimestamp,
	}
}

func TestEvidenceBoundsValidationAndMutants(t *testing.T) {
	validStates := []struct {
		name  string
		state evidenceBoundsState
	}{
		{name: "equal start and activation", state: evidenceTestState(evidenceProfileEqual, 2, 2, 2, true, true)},
		{name: "start before activation", state: evidenceTestState(evidenceProfileStartBeforeActivation, 3, 3, 3, true, true)},
		{name: "later activation", state: evidenceTestState(evidenceProfileLaterActivation, 4, 4, 4, true, true)},
		{name: "activation before start", state: evidenceTestState(evidenceProfileActivationBeforeStart, 3, 3, 3, true, true)},
	}
	for _, tc := range validStates {
		t.Run("valid "+tc.name, func(t *testing.T) {
			if !evidenceBoundsContractEvidenceValid(tc.state) {
				t.Fatalf("fixture should satisfy contract evidence bounds: %+v", tc.state)
			}
			next, ok := applyEvidenceBoundsAction(armContract, tc.state, evidenceBoundsAction{Kind: evidenceBoundsActionComplete})
			if !ok || next.Phase != evidenceBoundsTerminal || evidenceBoundsViolates(next) {
				t.Fatalf("contract complete = %+v ok=%v", next, ok)
			}
		})
	}

	invalidCases := []struct {
		name    string
		state   evidenceBoundsState
		leakArm string
	}{
		{name: "zero timestamp", state: evidenceTestState(evidenceProfileEqual, 2, 0, 2, true, true), leakArm: armAcceptZeroEvidenceTimestamp},
		{name: "pre-start timestamp", state: evidenceTestState(evidenceProfileActivationBeforeStart, 2, 2, 2, true, true), leakArm: armAcceptPrestartEvidence},
		{name: "before-activation timestamp", state: evidenceTestState(evidenceProfileStartBeforeActivation, 2, 2, 2, true, true), leakArm: armAcceptBeforeActivationEvidence},
		{name: "future timestamp", state: evidenceTestState(evidenceProfileEqual, 2, 3, 2, true, true), leakArm: armAcceptFutureEvidence},
		{name: "missing pod-gone bit", state: evidenceTestState(evidenceProfileEqual, 2, 0, 2, false, true), leakArm: armIgnorePodGoneBit},
		{name: "missing device-released bit", state: evidenceTestState(evidenceProfileEqual, 2, 2, 0, true, false), leakArm: armIgnoreDeviceReleasedBit},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			if evidenceBoundsContractEvidenceValid(tc.state) {
				t.Fatalf("fixture should be invalid for contract: %+v", tc.state)
			}
			if next, ok := applyEvidenceBoundsAction(armContract, tc.state, evidenceBoundsAction{Kind: evidenceBoundsActionComplete}); ok || next.Phase == evidenceBoundsTerminal {
				t.Fatalf("contract accepted invalid evidence: %+v", next)
			}
			next, ok := applyEvidenceBoundsAction(tc.leakArm, tc.state, evidenceBoundsAction{Kind: evidenceBoundsActionComplete})
			if !ok || next.Phase != evidenceBoundsTerminal || !evidenceBoundsViolates(next) {
				t.Fatalf("%s did not leak invalid evidence: state=%+v next=%+v ok=%v", tc.leakArm, tc.state, next, ok)
			}
		})
	}
}

func TestSliceAccountingGridAndMutants(t *testing.T) {
	wantStrict := []bool{
		false, // unknown_zero
		false, // unknown_nonzero
		false, // negative_measured
		false, // out_of_range_measured
		false, // hidden_measured_occupancy
		true,  // capacity_fit
		false, // slice_overflow
		false, // memory_shortfall_slices_fit
		true,  // memory_fit
		true,  // full_card_zero_request
	}
	if len(wantStrict) != len(sliceAccountingProfiles) {
		t.Fatalf("profile table length = %d, want %d", len(sliceAccountingProfiles), len(wantStrict))
	}
	for index, profile := range sliceAccountingProfiles {
		if got := sliceAccountingStrictAdmits(profile); got != wantStrict[index] {
			t.Fatalf("%s strict admit=%v, want %v", profile.Name, got, wantStrict[index])
		}
		memoryFit := profile.MeasuredFreeMiB >= profile.RequestMemoryMiB
		for _, arm := range []string{armIgnoreSliceAccounting, armLegacyIgnoreSliceAccounting} {
			if got := sliceAccountingAdmits(arm, profile); got != memoryFit {
				t.Fatalf("%s/%s admit=%v, want memory fit %v", profile.Name, arm, got, memoryFit)
			}
			state := sliceAccountingState{Stage: sliceAccountingSelected, Profile: sliceAccountingProfileIndex(index)}
			next, ok := applySliceAccountingAction(arm, state, sliceAccountingAction{Kind: sliceAccountingActionAdmit})
			if ok != memoryFit {
				t.Fatalf("%s/%s apply ok=%v, want %v", profile.Name, arm, ok, memoryFit)
			}
			if ok && sliceAccountingViolates(next) != !wantStrict[index] {
				t.Fatalf("%s/%s admitted violation=%v, want %v", profile.Name, arm, sliceAccountingViolates(next), !wantStrict[index])
			}
		}
		if got := sliceAccountingAdmits(armContract, profile); got != wantStrict[index] {
			t.Fatalf("%s contract admit=%v, want %v", profile.Name, got, wantStrict[index])
		}
	}
	// The memory-shortfall control stays rejected even by the mutants.
	shortfall := sliceAccountingProfiles[sliceProfileMemoryShortfall]
	for _, arm := range []string{armContract, armIgnoreSliceAccounting, armLegacyIgnoreSliceAccounting} {
		if sliceAccountingAdmits(arm, shortfall) {
			t.Fatalf("%s admitted memory-shortfall profile %+v", arm, shortfall)
		}
	}
}

func TestDualChannelOverlayNoConflation(t *testing.T) {
	want := []struct {
		declared bool
		measured bool
	}{
		{true, true},   // pending overlays both
		{true, false},  // declared older, measured newer
		{false, true},  // measured older, declared newer
		{true, true},   // both at activation
		{false, false}, // both newer than activation
		{true, true},   // legacy fallback to measured at 1
		{false, false}, // legacy fallback to measured at 3
		{true, true},   // equal timestamp boundary
		{false, false}, // terminal
		{true, true},   // zero activation falls back to start
	}
	if len(want) != len(dualChannelProfiles) {
		t.Fatalf("profiles=%d want=%d", len(dualChannelProfiles), len(want))
	}
	for index, profile := range dualChannelProfiles {
		declared, measured := dualChannelFlags(armContract, profile)
		if declared != want[index].declared || measured != want[index].measured {
			t.Fatalf("profile %d contract flags=(%v,%v), want (%v,%v)", index, declared, measured, want[index].declared, want[index].measured)
		}
		for _, arm := range []string{
			armDeclaredUsesMeasuredTime, armMeasuredUsesDeclaredTime,
			armIgnoreActivationTimestamp, armIgnorePendingOverlay, armMissingDeclaredFallback,
		} {
			gotDeclared, gotMeasured := dualChannelFlags(arm, profile)
			state := dualChannelState{
				Evaluated: true, Profile: dualChannelProfile(index),
				DeclaredOverlay: gotDeclared, MeasuredOverlay: gotMeasured,
			}
			mismatch := gotDeclared != want[index].declared || gotMeasured != want[index].measured
			if dualChannelViolates(state) != mismatch {
				t.Fatalf("profile %d %s violation mismatch: got flags (%v,%v)", index, arm, gotDeclared, gotMeasured)
			}
		}
	}
	for _, arm := range []string{
		armDeclaredUsesMeasuredTime, armMeasuredUsesDeclaredTime,
		armIgnoreActivationTimestamp, armIgnorePendingOverlay, armMissingDeclaredFallback,
	} {
		mismatches := 0
		for index, profile := range dualChannelProfiles {
			declared, measured := dualChannelFlags(arm, profile)
			if declared != want[index].declared || measured != want[index].measured {
				mismatches++
			}
		}
		if mismatches == 0 {
			t.Fatalf("%s never diverged from the contract flags", arm)
		}
	}
}
