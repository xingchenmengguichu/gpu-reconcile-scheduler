package main

const (
	modelActivationInterleaving = "activation_interleaving"
	modelPreemptTwoPhaseCrash   = "preempt_two_phase_crash"
	modelCommitUncertainRetry   = "commit_uncertain_retry"
	modelHoldIntervalPlanning   = "hold_interval_planning"
)

const (
	counterActivationInterleaving = "activation_interleaving_violation"
	counterPreemptTwoPhaseCrash   = "preempt_two_phase_crash_violation"
	counterCommitUncertainRetry   = "commit_uncertain_retry_violation"
	counterHoldIntervalPlanning   = "hold_interval_planning_violation"
)

var counterNames = []string{
	counterActivationInterleaving,
	counterPreemptTwoPhaseCrash,
	counterCommitUncertainRetry,
	counterHoldIntervalPlanning,
}

var modelCounters = map[string]string{
	modelActivationInterleaving: counterActivationInterleaving,
	modelPreemptTwoPhaseCrash:   counterPreemptTwoPhaseCrash,
	modelCommitUncertainRetry:   counterCommitUncertainRetry,
	modelHoldIntervalPlanning:   counterHoldIntervalPlanning,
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

	// activation_interleaving
	armIgnoreActivationChange   = "mutant_commit_after_change"
	armIgnoreActivationDevice   = "mutant_ignore_device_change"
	armIgnoreActivationSnapshot = "mutant_ignore_snapshot_change"

	// preempt_two_phase_crash
	armFreeOnPodGoneOnly         = "mutant_free_on_pod_gone_only"
	armFreeBeforeTerminalDurable = "mutant_free_before_terminal_durable"
	armEvictionResurrect         = "mutant_resurrect_terminal_on_restore"

	// commit_uncertain_retry
	armDuplicateOnRetry       = "mutant_duplicate_on_retry"
	armDropDurableOnUncertain = "mutant_drop_durable_on_uncertain"

	// hold_interval_planning
	armIgnoreHoldInterval       = "mutant_ignore_hold_interval"
	armLegacyIgnoreHoldInterval = "legacy_ignore_hold_interval"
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
	contractArm(modelActivationInterleaving, runActivationInterleaving),
	expectedViolationArm(modelActivationInterleaving, armIgnoreActivationChange, runActivationInterleaving),
	expectedViolationArm(modelActivationInterleaving, armIgnoreActivationDevice, runActivationInterleaving),
	expectedViolationArm(modelActivationInterleaving, armIgnoreActivationSnapshot, runActivationInterleaving),

	contractArm(modelPreemptTwoPhaseCrash, runPreemptTwoPhaseCrash),
	expectedViolationArm(modelPreemptTwoPhaseCrash, armFreeOnPodGoneOnly, runPreemptTwoPhaseCrash),
	expectedViolationArm(modelPreemptTwoPhaseCrash, armFreeBeforeTerminalDurable, runPreemptTwoPhaseCrash),
	expectedViolationArm(modelPreemptTwoPhaseCrash, armEvictionResurrect, runPreemptTwoPhaseCrash),

	contractArm(modelCommitUncertainRetry, runCommitUncertainRetry),
	expectedViolationArm(modelCommitUncertainRetry, armDuplicateOnRetry, runCommitUncertainRetry),
	expectedViolationArm(modelCommitUncertainRetry, armDropDurableOnUncertain, runCommitUncertainRetry),

	contractArm(modelHoldIntervalPlanning, runHoldIntervalPlanning),
	expectedViolationArm(modelHoldIntervalPlanning, armIgnoreHoldInterval, runHoldIntervalPlanning),
	expectedViolationArm(modelHoldIntervalPlanning, armLegacyIgnoreHoldInterval, runHoldIntervalPlanning),
}
