package main

import "fmt"

const (
	modelActivationCommitClock     = "activation_commit_clock"
	modelActivationSliceAccounting = "activation_slice_accounting"
	modelReservationResetIdentity  = "reservation_reset_identity"
)

const (
	counterActivationCommitClock     = "activation_commit_clock_violation"
	counterActivationSliceAccounting = "activation_slice_accounting_violation"
	counterReservationResetIdentity  = "reservation_reset_identity_violation"
)

var counterNames = []string{
	counterActivationCommitClock,
	counterActivationSliceAccounting,
	counterReservationResetIdentity,
}

var modelCounters = map[string]string{
	modelActivationCommitClock:     counterActivationCommitClock,
	modelActivationSliceAccounting: counterActivationSliceAccounting,
	modelReservationResetIdentity:  counterReservationResetIdentity,
}

func knownCounter(name string) bool {
	for _, known := range counterNames {
		if known == name {
			return true
		}
	}
	return false
}

const (
	armContract = "contract"

	// activation_commit_clock
	armEntryClockFreshness = "mutant_entry_clock_freshness"
	armEntryClockWindow    = "mutant_entry_clock_window"
	armSkipFreshness       = "mutant_skip_freshness"
	armSkipWindow          = "mutant_skip_window"

	// activation_slice_accounting
	armAcceptUnknownSlice      = "mutant_accept_unknown"
	armAcceptNegativeSlice     = "mutant_accept_negative"
	armIgnoreSliceShortfall    = "mutant_ignore_shortfall"
	armLegacyIgnoreSliceFields = "legacy_ignore_slice_accounting"

	// reservation_reset_identity
	armDeletePodByName      = "mutant_delete_pod_by_name"
	armDeleteAllocatedClaim = "mutant_delete_allocated_claim"
	armDropRequestOnReset   = "mutant_drop_request_on_reset"
)

type modelRun func(arm string) (searchStats, error)

type armSpec struct {
	Model            string
	Arm              string
	ExpectsViolation bool
	Run              modelRun
}

func contractArm(model string, run modelRun) armSpec {
	return armSpec{Model: model, Arm: armContract, Run: run}
}

func expectedViolationArm(model, arm string, run modelRun) armSpec {
	return armSpec{Model: model, Arm: arm, ExpectsViolation: true, Run: run}
}

var armSpecs = []armSpec{
	contractArm(modelActivationCommitClock, runActivationCommitClock),
	expectedViolationArm(modelActivationCommitClock, armEntryClockFreshness, runActivationCommitClock),
	expectedViolationArm(modelActivationCommitClock, armEntryClockWindow, runActivationCommitClock),
	expectedViolationArm(modelActivationCommitClock, armSkipFreshness, runActivationCommitClock),
	expectedViolationArm(modelActivationCommitClock, armSkipWindow, runActivationCommitClock),

	contractArm(modelActivationSliceAccounting, runActivationSliceAccounting),
	expectedViolationArm(modelActivationSliceAccounting, armAcceptUnknownSlice, runActivationSliceAccounting),
	expectedViolationArm(modelActivationSliceAccounting, armAcceptNegativeSlice, runActivationSliceAccounting),
	expectedViolationArm(modelActivationSliceAccounting, armIgnoreSliceShortfall, runActivationSliceAccounting),
	expectedViolationArm(modelActivationSliceAccounting, armLegacyIgnoreSliceFields, runActivationSliceAccounting),

	contractArm(modelReservationResetIdentity, runReservationResetIdentity),
	expectedViolationArm(modelReservationResetIdentity, armDeletePodByName, runReservationResetIdentity),
	expectedViolationArm(modelReservationResetIdentity, armDeleteAllocatedClaim, runReservationResetIdentity),
	expectedViolationArm(modelReservationResetIdentity, armDropRequestOnReset, runReservationResetIdentity),
}

func checkArmName(model, arm string) error {
	switch model {
	case modelActivationCommitClock:
		switch arm {
		case armContract, armEntryClockFreshness, armEntryClockWindow, armSkipFreshness, armSkipWindow:
			return nil
		}
	case modelActivationSliceAccounting:
		switch arm {
		case armContract, armAcceptUnknownSlice, armAcceptNegativeSlice, armIgnoreSliceShortfall, armLegacyIgnoreSliceFields:
			return nil
		}
	case modelReservationResetIdentity:
		switch arm {
		case armContract, armDeletePodByName, armDeleteAllocatedClaim, armDropRequestOnReset:
			return nil
		}
	}
	return fmt.Errorf("unknown %s arm %q", model, arm)
}
