package main

import "testing"

func TestRestoreConflictsRejectEachDuplicate(t *testing.T) {
	arms := []struct {
		name string
		arm  string
	}{
		{"contract", armContract},
		{"allocation", armIgnoreAllocationConflict},
		{"claim", armIgnoreClaimConflict},
		{"device", armIgnoreDeviceConflict},
		{"partition", armIgnorePartitionConflict},
	}
	conflicts := []struct {
		name string
		kind restoreConflictKind
		arm  string
	}{
		{"allocation", restoreConflictAllocation, armIgnoreAllocationConflict},
		{"claim", restoreConflictClaim, armIgnoreClaimConflict},
		{"device", restoreConflictDevice, armIgnoreDeviceConflict},
		{"partition", restoreConflictPartition, armIgnorePartitionConflict},
	}
	initial := restoreConflictInitialState()
	oneLease, ok := applyRestoreConflictAction(armContract, initial, restoreConflictAction{Kind: restoreConflictActionAddFirst})
	if !ok || oneLease.Stage != restoreConflictOneLiveLease {
		t.Fatalf("add first live lease = %+v ok=%v", oneLease, ok)
	}
	clean, ok := applyRestoreConflictAction(armContract, oneLease, restoreConflictAction{Kind: restoreConflictActionRestoreSecond, Conflict: restoreConflictNone})
	if !ok || clean.Stage != restoreConflictRestored || restoreConflictViolates(clean) {
		t.Fatalf("clean restore = %+v ok=%v", clean, ok)
	}
	for _, tc := range conflicts {
		t.Run(tc.name, func(t *testing.T) {
			for _, arm := range arms {
				action := restoreConflictAction{Kind: restoreConflictActionRestoreSecond, Conflict: tc.kind}
				next, applied := applyRestoreConflictAction(arm.arm, oneLease, action)
				wantApplied := arm.arm == tc.arm
				if applied != wantApplied {
					t.Fatalf("%s applied=%v, want %v", arm.name, applied, wantApplied)
				}
				if applied {
					if next.Stage != restoreConflictRestored || next.Conflict != tc.kind || !restoreConflictViolates(next) {
						t.Fatalf("%s accepted duplicate conflict state = %+v", arm.name, next)
					}
				}
			}
		})
	}
}

func TestActivationRevalidationRejectsSnapshotAndDeviceChanges(t *testing.T) {
	initial := activationRevalidationInitialState()
	clean, ok := applyActivationRevalidationAction(armContract, initial, activationRevalidationAction{Kind: activationRevalidationActionActivate})
	if !ok || !clean.Activated || activationRevalidationViolates(clean) {
		t.Fatalf("clean activation = %+v ok=%v", clean, ok)
	}
	snapshotChanged, ok := applyActivationRevalidationAction(armContract, initial, activationRevalidationAction{Kind: activationRevalidationActionChangeSnapshot})
	if !ok || snapshotChanged.SnapshotGen != activationRevalidationChangedSnapshotGen {
		t.Fatalf("snapshot change = %+v ok=%v", snapshotChanged, ok)
	}
	if next, applied := applyActivationRevalidationAction(armContract, snapshotChanged, activationRevalidationAction{Kind: activationRevalidationActionActivate}); applied || next.Activated {
		t.Fatalf("contract activated after snapshot change: %+v", next)
	}
	if next, applied := applyActivationRevalidationAction(armIgnoreDeviceChange, snapshotChanged, activationRevalidationAction{Kind: activationRevalidationActionActivate}); applied || next.Activated {
		t.Fatalf("device-only mutant ignored snapshot change: %+v", next)
	}
	snapshotMutant, applied := applyActivationRevalidationAction(armIgnoreSnapshotChange, snapshotChanged, activationRevalidationAction{Kind: activationRevalidationActionActivate})
	if !applied || !snapshotMutant.Activated || !activationRevalidationViolates(snapshotMutant) {
		t.Fatalf("snapshot mutant did not activate stale snapshot: %+v applied=%v", snapshotMutant, applied)
	}

	deviceChanged, ok := applyActivationRevalidationAction(armContract, initial, activationRevalidationAction{Kind: activationRevalidationActionChangeDevice})
	if !ok || deviceChanged.DeviceGen != activationRevalidationChangedDeviceGen {
		t.Fatalf("device change = %+v ok=%v", deviceChanged, ok)
	}
	if next, applied := applyActivationRevalidationAction(armContract, deviceChanged, activationRevalidationAction{Kind: activationRevalidationActionActivate}); applied || next.Activated {
		t.Fatalf("contract activated after device change: %+v", next)
	}
	if next, applied := applyActivationRevalidationAction(armIgnoreSnapshotChange, deviceChanged, activationRevalidationAction{Kind: activationRevalidationActionActivate}); applied || next.Activated {
		t.Fatalf("snapshot-only mutant ignored device change: %+v", next)
	}
	deviceMutant, applied := applyActivationRevalidationAction(armIgnoreDeviceChange, deviceChanged, activationRevalidationAction{Kind: activationRevalidationActionActivate})
	if !applied || !deviceMutant.Activated || !activationRevalidationViolates(deviceMutant) {
		t.Fatalf("device mutant did not activate stale device: %+v applied=%v", deviceMutant, applied)
	}
}

func TestReplacePoolStaleClaimBlocksUntilRelease(t *testing.T) {
	initial := replacePoolInitialState()
	replaced, ok := applyReplacePoolAction(armContract, initial, replacePoolAction{Kind: replacePoolActionReplace})
	if !ok || !replaced.PoolReplaced {
		t.Fatalf("replace pool = %+v ok=%v", replaced, ok)
	}
	if next, applied := applyReplacePoolAction(armContract, replaced, replacePoolAction{Kind: replacePoolActionAllocateNew}); applied || next.NewDeviceClaim {
		t.Fatalf("contract allocated before stale claim release: %+v", next)
	}
	mutantAllocated, applied := applyReplacePoolAction(armIgnoreStaleClaim, replaced, replacePoolAction{Kind: replacePoolActionAllocateNew})
	if !applied || !mutantAllocated.NewDeviceClaim || !replacePoolViolates(mutantAllocated) {
		t.Fatalf("stale-claim mutant did not allocate: %+v applied=%v", mutantAllocated, applied)
	}
	released, ok := applyReplacePoolAction(armContract, replaced, replacePoolAction{Kind: replacePoolActionReleaseOld})
	if !ok || released.OldClaimLive {
		t.Fatalf("release old claim = %+v ok=%v", released, ok)
	}
	allocated, ok := applyReplacePoolAction(armContract, released, replacePoolAction{Kind: replacePoolActionAllocateNew})
	if !ok || !allocated.NewDeviceClaim || replacePoolViolates(allocated) {
		t.Fatalf("contract allocation after release = %+v ok=%v", allocated, ok)
	}
}

func TestReplayEvidenceRejectsMismatchAndMutants(t *testing.T) {
	offers := []struct {
		name      string
		acceptArm string
	}{
		{"matching", ""},
		{"pod bit mismatch", armReplayBitMismatch},
		{"device bit mismatch", armReplayBitMismatch},
		{"timestamp mismatch", armReplayTimestampMismatch},
		{"missing evidence", armReplayMissingEvidence},
	}
	arms := []string{armContract, armReplayBitMismatch, armReplayTimestampMismatch, armReplayMissingEvidence}
	for offerIndex, tc := range offers {
		t.Run(tc.name, func(t *testing.T) {
			for _, arm := range arms {
				next, applied := applyReplayEvidenceAction(arm, replayEvidenceInitialState(), replayEvidenceAction{Offer: uint8(offerIndex)})
				wantApplied := tc.acceptArm == "" || arm == tc.acceptArm
				if applied != wantApplied {
					t.Fatalf("%s offer applied=%v, want %v", arm, applied, wantApplied)
				}
				if !applied {
					continue
				}
				if replayEvidenceViolates(next) != (offerIndex != 0) {
					t.Fatalf("%s offer accepted state violation=%v, want %v: %+v",
						arm, replayEvidenceViolates(next), offerIndex != 0, next)
				}
			}
		})
	}
}

func TestPendingReclaimStructuralProtection(t *testing.T) {
	for index, profile := range pendingReclaimProfiles {
		state := pendingReclaimState{
			Selected: true,
			Profile:  pendingReclaimProfileIndex(index),
			Idle:     true,
		}
		action := pendingReclaimAction{Kind: pendingReclaimActionReclaim}
		sourceOnlyAllows := !profile.Exact ||
			profile.Source == pendingReclaimSourceEmpty || profile.Source == pendingReclaimSourceUnknown
		cases := []struct {
			name      string
			arm       string
			wantAllow bool
		}{
			{"contract", armContract, !profile.Exact},
			{"source_only", armSourceOnlyReclaimGuard, sourceOnlyAllows},
			{"ignore_exact_pending", armIgnoreExactDevicePendingGuard, true},
		}
		for _, tc := range cases {
			next, applied := applyPendingReclaimAction(tc.arm, state, action)
			if applied != tc.wantAllow {
				t.Fatalf("profile %d (%+v) %s applied=%v, want %v", index, profile, tc.name, applied, tc.wantAllow)
			}
			if !applied {
				if next.Reclaimed {
					t.Fatalf("profile %d %s rejected action mutated state: %+v", index, tc.name, next)
				}
				continue
			}
			if !next.Reclaimed {
				t.Fatalf("profile %d %s allowed action did not mark reclaimed: %+v", index, tc.name, next)
			}
			if pendingReclaimViolates(next) != profile.Exact {
				t.Fatalf("profile %d %s violation=%v, want exact=%v", index, tc.name, pendingReclaimViolates(next), profile.Exact)
			}
		}
	}
}

func TestStrictConfigDisabledCombinationsRejected(t *testing.T) {
	arms := []struct {
		name string
		arm  string
	}{
		{"contract", armContract},
		{"activation", armAllowDisabledStrictActivation},
		{"freshness", armAllowDisabledStrictFreshness},
		{"slice", armAllowDisabledStrictSlice},
	}
	for mask := uint8(0); mask < strictConfigMaskCount; mask++ {
		valid := strictConfigContractValid(mask)
		if strictConfigAdmits(armContract, mask) != valid {
			t.Fatalf("contract admission mismatch for mask %04b", mask)
		}
		for _, tc := range arms {
			state := strictConfigState{Stage: strictConfigStageSelected, Mask: mask}
			next, applied := applyStrictConfigAction(tc.arm, state, strictConfigAction{Kind: strictConfigActionValidate})
			if applied {
				if next.Stage != strictConfigStageAccepted || strictConfigViolates(next) != !valid {
					t.Fatalf("mask %04b %s accepted state = %+v, valid=%v", mask, tc.name, next, valid)
				}
				if tc.arm == armContract && !valid {
					t.Fatalf("contract accepted invalid mask %04b", mask)
				}
			}
			if valid && !applied {
				t.Fatalf("mask %04b %s rejected valid config", mask, tc.name)
			}
		}
	}
	strictCases := []struct {
		name string
		bit  uint8
		arm  string
	}{
		{"activation", strictConfigActivationBit, armAllowDisabledStrictActivation},
		{"freshness", strictConfigFreshnessBit, armAllowDisabledStrictFreshness},
		{"slice", strictConfigSliceBit, armAllowDisabledStrictSlice},
	}
	for _, tc := range strictCases {
		mask := strictConfigDisabledBit | tc.bit
		if strictConfigContractValid(mask) || strictConfigAdmits(armContract, mask) {
			t.Fatalf("contract accepted disabled+%s mask %04b", tc.name, mask)
		}
		state := strictConfigState{Stage: strictConfigStageSelected, Mask: mask}
		for _, arm := range arms {
			next, applied := applyStrictConfigAction(arm.arm, state, strictConfigAction{Kind: strictConfigActionValidate})
			wantApplied := arm.arm == tc.arm
			if applied != wantApplied {
				t.Fatalf("disabled+%s %s applied=%v, want %v", tc.name, arm.name, applied, wantApplied)
			}
			if applied && (!strictConfigViolates(next) || next.Mask != mask) {
				t.Fatalf("disabled+%s %s accepted state not violating: %+v", tc.name, arm.name, next)
			}
		}
	}
	disabledOnly := strictConfigDisabledBit
	if !strictConfigContractValid(disabledOnly) || !strictConfigAdmits(armContract, disabledOnly) {
		t.Fatalf("disabled-only legacy override should be accepted")
	}
	strictWithoutDisabled := uint8(strictConfigActivationBit | strictConfigFreshnessBit | strictConfigSliceBit)
	if !strictConfigContractValid(strictWithoutDisabled) || !strictConfigAdmits(armContract, strictWithoutDisabled) {
		t.Fatalf("strict flags with gate enabled should be accepted")
	}
}

func evictionStep(t *testing.T, arm string, state evictionSnapshotState, action evictionSnapshotAction, wantApplied bool) evictionSnapshotState {
	t.Helper()
	next, applied := applyEvictionSnapshotAction(arm, state, action)
	if applied != wantApplied {
		t.Fatalf("%s %+v on %+v applied=%v, want %v", arm, action, state, applied, wantApplied)
	}
	if applied {
		return next
	}
	return state
}

func TestEvictionSnapshotReturnRestoreFailClosedAndResurrection(t *testing.T) {
	unpersistedTerminal := evictionSnapshotInitialState()
	unpersistedTerminal = evictionStep(t, armContract, unpersistedTerminal, evictionSnapshotAction{Kind: evictionSnapshotActionBeginEvict}, true)
	unpersistedTerminal = evictionStep(t, armContract, unpersistedTerminal, evictionSnapshotAction{Kind: evictionSnapshotActionTerminalize}, true)
	if unpersistedTerminal.Durable == evictionTerminal {
		t.Fatalf("fixture unexpectedly persisted terminal: %+v", unpersistedTerminal)
	}
	unpersistedTerminal = evictionStep(t, armContract, unpersistedTerminal, evictionSnapshotAction{Kind: evictionSnapshotActionReturnCapacity}, false)
	mutantReturn := evictionStep(t, armReturnBeforeTerminalPersisted, unpersistedTerminal, evictionSnapshotAction{Kind: evictionSnapshotActionReturnCapacity}, true)
	if !mutantReturn.Returned || !evictionSnapshotViolates(mutantReturn) {
		t.Fatalf("mutant returned capacity before terminal persisted: %+v", mutantReturn)
	}

	persisted := evictionSnapshotInitialState()
	persisted = evictionStep(t, armContract, persisted, evictionSnapshotAction{Kind: evictionSnapshotActionBeginEvict}, true)
	persisted = evictionStep(t, armContract, persisted, evictionSnapshotAction{Kind: evictionSnapshotActionPersistEvicting}, true)
	persisted = evictionStep(t, armContract, persisted, evictionSnapshotAction{Kind: evictionSnapshotActionTerminalize}, true)
	persisted = evictionStep(t, armContract, persisted, evictionSnapshotAction{Kind: evictionSnapshotActionPersistTerminal}, true)
	persisted = evictionStep(t, armContract, persisted, evictionSnapshotAction{Kind: evictionSnapshotActionReturnCapacity}, true)
	if !persisted.Returned || evictionSnapshotViolates(persisted) {
		t.Fatalf("contract return after persisted terminal = %+v", persisted)
	}

	stale := evictionSnapshotInitialState()
	stale = evictionStep(t, armContract, stale, evictionSnapshotAction{Kind: evictionSnapshotActionSaveSnapshot}, true)
	stale = evictionStep(t, armContract, stale, evictionSnapshotAction{Kind: evictionSnapshotActionBeginEvict}, true)
	stale = evictionStep(t, armContract, stale, evictionSnapshotAction{Kind: evictionSnapshotActionPersistEvicting}, true)
	stale = evictionStep(t, armContract, stale, evictionSnapshotAction{Kind: evictionSnapshotActionTerminalize}, true)
	stale = evictionStep(t, armContract, stale, evictionSnapshotAction{Kind: evictionSnapshotActionPersistTerminal}, true)
	stale = evictionStep(t, armContract, stale, evictionSnapshotAction{Kind: evictionSnapshotActionCrash}, true)
	staleClosed := evictionStep(t, armContract, stale, evictionSnapshotAction{Kind: evictionSnapshotActionRestore}, true)
	if !staleClosed.Closed || staleClosed.Crashed || staleClosed.Live != evictionNone || evictionSnapshotViolates(staleClosed) {
		t.Fatalf("contract stale snapshot did not fail closed: %+v", staleClosed)
	}
	if actions := enumerateEvictionSnapshotActions(staleClosed); len(actions) != 0 {
		t.Fatalf("failed-closed stale restore has outgoing actions: %+v", actions)
	}
	staleMutant := evictionStep(t, armAcceptStaleSnapshot, stale, evictionSnapshotAction{Kind: evictionSnapshotActionRestore}, true)
	if staleMutant.Closed || !staleMutant.UnsafeRestore || !evictionSnapshotViolates(staleMutant) {
		t.Fatalf("stale snapshot mutant not detected: %+v", staleMutant)
	}

	corrupt := evictionSnapshotInitialState()
	corrupt = evictionStep(t, armContract, corrupt, evictionSnapshotAction{Kind: evictionSnapshotActionSaveSnapshot}, true)
	corrupt = evictionStep(t, armContract, corrupt, evictionSnapshotAction{Kind: evictionSnapshotActionCorruptSnapshot}, true)
	corrupt = evictionStep(t, armContract, corrupt, evictionSnapshotAction{Kind: evictionSnapshotActionCrash}, true)
	corruptClosed := evictionStep(t, armContract, corrupt, evictionSnapshotAction{Kind: evictionSnapshotActionRestore}, true)
	if !corruptClosed.Closed || corruptClosed.Crashed || corruptClosed.Live != evictionNone || evictionSnapshotViolates(corruptClosed) {
		t.Fatalf("contract corrupt snapshot did not fail closed: %+v", corruptClosed)
	}
	corruptMutant := evictionStep(t, armAcceptCorruptSnapshot, corrupt, evictionSnapshotAction{Kind: evictionSnapshotActionRestore}, true)
	if corruptMutant.Closed || !corruptMutant.UnsafeRestore || !evictionSnapshotViolates(corruptMutant) {
		t.Fatalf("corrupt snapshot mutant not detected: %+v", corruptMutant)
	}

	missing := evictionSnapshotInitialState()
	missing = evictionStep(t, armContract, missing, evictionSnapshotAction{Kind: evictionSnapshotActionCrash}, true)
	missingClosed := evictionStep(t, armContract, missing, evictionSnapshotAction{Kind: evictionSnapshotActionRestore}, true)
	if !missingClosed.Closed || missingClosed.Live != evictionNone || evictionSnapshotViolates(missingClosed) {
		t.Fatalf("missing snapshot did not fail closed: %+v", missingClosed)
	}

	validTerminal := evictionSnapshotInitialState()
	validTerminal = evictionStep(t, armContract, validTerminal, evictionSnapshotAction{Kind: evictionSnapshotActionBeginEvict}, true)
	validTerminal = evictionStep(t, armContract, validTerminal, evictionSnapshotAction{Kind: evictionSnapshotActionPersistEvicting}, true)
	validTerminal = evictionStep(t, armContract, validTerminal, evictionSnapshotAction{Kind: evictionSnapshotActionTerminalize}, true)
	validTerminal = evictionStep(t, armContract, validTerminal, evictionSnapshotAction{Kind: evictionSnapshotActionPersistTerminal}, true)
	validTerminal = evictionStep(t, armContract, validTerminal, evictionSnapshotAction{Kind: evictionSnapshotActionSaveSnapshot}, true)
	validTerminal = evictionStep(t, armContract, validTerminal, evictionSnapshotAction{Kind: evictionSnapshotActionCrash}, true)
	restored := evictionStep(t, armContract, validTerminal, evictionSnapshotAction{Kind: evictionSnapshotActionRestore}, true)
	if restored.Closed || restored.Live != evictionTerminal || restored.Durable != evictionTerminal ||
		restored.UnsafeRestore || evictionSnapshotViolates(restored) {
		t.Fatalf("contract valid terminal restore = %+v", restored)
	}
	resurrected := evictionStep(t, armEvictionResurrectTerminal, validTerminal, evictionSnapshotAction{Kind: evictionSnapshotActionRestore}, true)
	if resurrected.Closed || resurrected.Live != evictionActive || resurrected.Durable != evictionTerminal ||
		!evictionSnapshotViolates(resurrected) {
		t.Fatalf("resurrect mutant restore = %+v", resurrected)
	}
}

func etcdAttempt(term, session, revision uint8) etcdFencingAction {
	return etcdFencingAction{
		Kind:     etcdFencingActionAttempt,
		Term:     term,
		Session:  session,
		Revision: revision,
	}
}

func TestEtcdFencingFailoverAndStaleWriters(t *testing.T) {
	start := etcdFencingInitialState()
	afterFailover, ok := applyEtcdFencingAction(armContract, start, etcdFencingAction{Kind: etcdFencingActionFailover})
	if !ok || afterFailover.Term != 2 || afterFailover.Session != 2 || afterFailover.Revision != 2 {
		t.Fatalf("failover = %+v ok=%v", afterFailover, ok)
	}
	for _, arm := range []string{armContract, armIgnoreTerm, armIgnoreSession, armIgnoreRevision} {
		if _, applied := applyEtcdFencingAction(arm, afterFailover, etcdAttempt(1, 1, 1)); applied {
			t.Fatalf("%s accepted the full stale writer triple after failover", arm)
		}
	}
	// A matching new writer mutates under the contract.
	afterWrite, ok := applyEtcdFencingAction(armContract, afterFailover, etcdAttempt(2, 2, 2))
	if !ok || afterWrite.Revision != 3 || afterWrite.Unsafe || etcdFencingViolates(afterWrite) {
		t.Fatalf("new writer mutation = %+v ok=%v", afterWrite, ok)
	}
	cases := []struct {
		name    string
		arm     string
		attempt etcdFencingAction
	}{
		{"stale term", armIgnoreTerm, etcdAttempt(1, 2, 2)},
		{"stale session", armIgnoreSession, etcdAttempt(2, 1, 2)},
		{"stale revision", armIgnoreRevision, etcdAttempt(2, 2, 1)},
	}
	allArms := []string{armContract, armIgnoreTerm, armIgnoreSession, armIgnoreRevision}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, arm := range allArms {
				next, applied := applyEtcdFencingAction(arm, afterFailover, tc.attempt)
				wantApplied := arm == tc.arm
				if applied != wantApplied {
					t.Fatalf("%s applied=%v, want %v for %+v", arm, applied, wantApplied, tc.attempt)
				}
				if applied && (!next.Unsafe || !etcdFencingViolates(next)) {
					t.Fatalf("%s accepted stale writer without violation: %+v", arm, next)
				}
			}
		})
	}
}

func fairStep(t *testing.T, arm string, state fairProgressState, request int, nextPhase fairPhase, stutter bool) fairProgressState {
	t.Helper()
	for _, action := range enumerateFairProgressActions(arm, state) {
		if action.Request == request && action.Next == nextPhase && action.Stutter == stutter {
			next, applied := applyFairProgressAction(arm, state, action)
			if !applied {
				t.Fatalf("enumerated action %+v was rejected from %+v", action, state)
			}
			return next
		}
	}
	t.Fatalf("no action request=%d next=%v stutter=%v from %+v", request, nextPhase, stutter, state)
	return state
}

func TestFairProgressFairnessAssumptionsAndMutants(t *testing.T) {
	initial := fairProgressInitialState()
	if !fairProgressGuaranteed(armContract, initial, make(map[fairProgressState]bool)) {
		t.Fatal("contract initial state is not guaranteed to terminate under round-robin fairness")
	}
	if fairProgressGuaranteed(armNoTimeout, initial, make(map[fairProgressState]bool)) {
		t.Fatal("mutant_no_timeout unexpectedly guaranteed terminal progress")
	}
	if fairProgressGuaranteed(armUnfairEnvironment, initial, make(map[fairProgressState]bool)) {
		t.Fatal("mutant_unfair_environment unexpectedly guaranteed terminal progress")
	}

	// Every reachable nonterminal contract state must reach terminal under the
	// bounded round-robin environment.
	memo := make(map[fairProgressState]bool)
	visited := map[fairProgressState]bool{initial: true}
	queue := []fairProgressState{initial}
	nonterminal := 0
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		if !fairAllTerminal(current) {
			nonterminal++
			if !fairProgressGuaranteed(armContract, current, memo) {
				t.Fatalf("reachable nonterminal contract state is not fair-progress guaranteed: %+v", current)
			}
		}
		for _, next := range fairProgressNextStates(armContract, current) {
			if !visited[next] {
				visited[next] = true
				queue = append(queue, next)
			}
		}
	}
	if nonterminal == 0 {
		t.Fatal("contract model has no reachable nonterminal states")
	}

	state := initial
	state = fairStep(t, armContract, state, 0, fairHeld, false)
	state = fairStep(t, armContract, state, 1, fairHeld, false)
	state = fairStep(t, armContract, state, 0, fairActive, false)
	state = fairStep(t, armContract, state, 1, fairWaiting, false)
	state = fairStep(t, armContract, state, 0, fairTerminal, false)
	state = fairStep(t, armContract, state, 1, fairTerminal, false)
	if !fairAllTerminal(state) || state.Steps != 6 {
		t.Fatalf("terminal fair path = %+v, want both terminal at step 6", state)
	}
	if !fairProgressGuaranteed(armContract, state, make(map[fairProgressState]bool)) {
		t.Fatalf("terminal state should be guaranteed: %+v", state)
	}
}
