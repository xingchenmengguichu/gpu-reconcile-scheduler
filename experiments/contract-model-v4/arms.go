package main

const (
	modelRecoveryCapacity       = "recovery_capacity"
	modelWindowTerminal         = "window_terminal"
	modelActivationWindow       = "activation_window"
	modelDurablePolicy          = "durable_policy"
	modelEvidenceBounds         = "evidence_bounds"
	modelSliceAccounting        = "slice_accounting"
	modelDualChannel            = "dual_channel"
	modelRestoreConflict        = "restore_conflict"
	modelActivationRevalidation = "activation_revalidation"
	modelReplacePool            = "replacepool_stale"
	modelReplayEvidence         = "replay_evidence"
	modelPendingReclaim         = "pending_reclaim"
	modelStrictConfig           = "strict_config"
	modelEvictionSnapshot       = "eviction_snapshot"
	modelEtcdFencing            = "etcd_fencing"
	modelFairProgress           = "fair_progress"
)

const (
	counterCapacityResurrection   = "capacity_resurrection_violation"
	counterWindowTerminal         = "preterminal_window_release_violation"
	counterActivationWindow       = "activation_window_violation"
	counterDurablePolicy          = "durable_policy_violation"
	counterEvidenceBounds         = "evidence_bounds_violation"
	counterSliceAccounting        = "slice_accounting_violation"
	counterDualChannel            = "dual_channel_violation"
	counterRestoreConflict        = "restore_conflict_violation"
	counterActivationRevalidation = "activation_revalidation_violation"
	counterReplacePool            = "replacepool_stale_violation"
	counterReplayEvidence         = "replay_evidence_violation"
	counterPendingReclaim         = "pending_reclaim_violation"
	counterStrictConfig           = "strict_config_violation"
	counterEvictionSnapshot       = "eviction_snapshot_violation"
	counterEtcdFencing            = "etcd_fencing_violation"
	counterFairProgress           = "fair_progress_violation"
)

var counterNames = []string{
	counterCapacityResurrection,
	counterWindowTerminal,
	counterActivationWindow,
	counterDurablePolicy,
	counterEvidenceBounds,
	counterSliceAccounting,
	counterDualChannel,
	counterRestoreConflict,
	counterActivationRevalidation,
	counterReplacePool,
	counterReplayEvidence,
	counterPendingReclaim,
	counterStrictConfig,
	counterEvictionSnapshot,
	counterEtcdFencing,
	counterFairProgress,
}

var modelCounters = map[string]string{
	modelRecoveryCapacity:       counterCapacityResurrection,
	modelWindowTerminal:         counterWindowTerminal,
	modelActivationWindow:       counterActivationWindow,
	modelDurablePolicy:          counterDurablePolicy,
	modelEvidenceBounds:         counterEvidenceBounds,
	modelSliceAccounting:        counterSliceAccounting,
	modelDualChannel:            counterDualChannel,
	modelRestoreConflict:        counterRestoreConflict,
	modelActivationRevalidation: counterActivationRevalidation,
	modelReplacePool:            counterReplacePool,
	modelReplayEvidence:         counterReplayEvidence,
	modelPendingReclaim:         counterPendingReclaim,
	modelStrictConfig:           counterStrictConfig,
	modelEvictionSnapshot:       counterEvictionSnapshot,
	modelEtcdFencing:            counterEtcdFencing,
	modelFairProgress:           counterFairProgress,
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

	// recovery_capacity
	armReturnWithoutDurableTerminal = "mutant_return_without_durable_terminal"
	armRecoveryResurrectTerminal    = "mutant_resurrect_terminal_on_restore"

	// window_terminal
	armFreeAtHardEnd                  = "mutant_free_at_hard_end"
	armFreeWithEvidenceBeforeTerminal = "mutant_free_with_evidence_before_terminal"

	// activation_window
	armIgnoreActivationStart = "mutant_ignore_activation_start"
	armIgnoreScheduledEnd    = "mutant_ignore_scheduled_end"
	armIgnoreHardEnd         = "mutant_ignore_hard_end"

	// durable_policy
	armDropPolicyOnReopen        = "mutant_drop_policy_on_reopen"
	armAllowEvidenceFreeTerminal = "mutant_allow_evidence_free_terminal"

	// evidence_bounds
	armAcceptZeroEvidenceTimestamp    = "mutant_accept_zero_evidence_timestamp"
	armAcceptPrestartEvidence         = "mutant_accept_prestart_evidence"
	armAcceptBeforeActivationEvidence = "mutant_accept_before_activation_evidence"
	armAcceptFutureEvidence           = "mutant_accept_future_evidence"
	armIgnorePodGoneBit               = "mutant_ignore_pod_gone_bit"
	armIgnoreDeviceReleasedBit        = "mutant_ignore_device_released_bit"

	// slice_accounting
	armIgnoreSliceAccounting       = "mutant_ignore_slice_accounting"
	armLegacyIgnoreSliceAccounting = "legacy_ignore_slice_accounting"

	// dual_channel
	armDeclaredUsesMeasuredTime  = "mutant_declared_uses_measured_time"
	armMeasuredUsesDeclaredTime  = "mutant_measured_uses_declared_time"
	armIgnoreActivationTimestamp = "mutant_ignore_activation_timestamp"
	armIgnorePendingOverlay      = "mutant_ignore_pending_overlay"
	armMissingDeclaredFallback   = "mutant_missing_declared_fallback"

	// restore_conflict
	armIgnoreAllocationConflict = "mutant_ignore_allocation_conflict"
	armIgnoreClaimConflict      = "mutant_ignore_claim_conflict"
	armIgnoreDeviceConflict     = "mutant_ignore_device_conflict"
	armIgnorePartitionConflict  = "mutant_ignore_partition_conflict"

	// activation_revalidation
	armIgnoreSnapshotChange = "mutant_ignore_snapshot_change"
	armIgnoreDeviceChange   = "mutant_ignore_device_change"

	// replacepool_stale
	armIgnoreStaleClaim = "mutant_ignore_stale_claim"

	// replay_evidence
	armReplayBitMismatch       = "mutant_accept_bit_mismatch"
	armReplayTimestampMismatch = "mutant_accept_timestamp_mismatch"
	armReplayMissingEvidence   = "mutant_accept_missing_evidence"

	// pending_reclaim
	armSourceOnlyReclaimGuard        = "mutant_source_only_guard"
	armIgnoreExactDevicePendingGuard = "mutant_ignore_exact_device_pending"

	// strict_config
	armAllowDisabledStrictActivation = "mutant_allow_disabled_strict_activation"
	armAllowDisabledStrictFreshness  = "mutant_allow_disabled_strict_freshness"
	armAllowDisabledStrictSlice      = "mutant_allow_disabled_strict_slice"

	// eviction_snapshot
	armReturnBeforeTerminalPersisted = "mutant_return_before_terminal_persisted"
	armAcceptStaleSnapshot           = "mutant_accept_stale_snapshot"
	armAcceptCorruptSnapshot         = "mutant_accept_corrupt_snapshot"
	armEvictionResurrectTerminal     = "mutant_resurrect_terminal_on_restore"

	// etcd_fencing
	armIgnoreTerm     = "mutant_ignore_term"
	armIgnoreSession  = "mutant_ignore_session"
	armIgnoreRevision = "mutant_ignore_revision"

	// fair_progress
	armNoTimeout         = "mutant_no_timeout"
	armUnfairEnvironment = "mutant_unfair_environment"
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
	contractArm(modelRecoveryCapacity, runRecoveryCapacity),
	expectedViolationArm(modelRecoveryCapacity, armReturnWithoutDurableTerminal, runRecoveryCapacity),
	expectedViolationArm(modelRecoveryCapacity, armRecoveryResurrectTerminal, runRecoveryCapacity),

	contractArm(modelWindowTerminal, runWindowTerminal),
	expectedViolationArm(modelWindowTerminal, armFreeAtHardEnd, runWindowTerminal),
	expectedViolationArm(modelWindowTerminal, armFreeWithEvidenceBeforeTerminal, runWindowTerminal),

	contractArm(modelActivationWindow, runActivationWindow),
	expectedViolationArm(modelActivationWindow, armIgnoreActivationStart, runActivationWindow),
	expectedViolationArm(modelActivationWindow, armIgnoreScheduledEnd, runActivationWindow),
	expectedViolationArm(modelActivationWindow, armIgnoreHardEnd, runActivationWindow),

	contractArm(modelDurablePolicy, runDurablePolicy),
	expectedViolationArm(modelDurablePolicy, armDropPolicyOnReopen, runDurablePolicy),
	expectedViolationArm(modelDurablePolicy, armAllowEvidenceFreeTerminal, runDurablePolicy),

	contractArm(modelEvidenceBounds, runEvidenceBounds),
	expectedViolationArm(modelEvidenceBounds, armAcceptZeroEvidenceTimestamp, runEvidenceBounds),
	expectedViolationArm(modelEvidenceBounds, armAcceptPrestartEvidence, runEvidenceBounds),
	expectedViolationArm(modelEvidenceBounds, armAcceptBeforeActivationEvidence, runEvidenceBounds),
	expectedViolationArm(modelEvidenceBounds, armAcceptFutureEvidence, runEvidenceBounds),
	expectedViolationArm(modelEvidenceBounds, armIgnorePodGoneBit, runEvidenceBounds),
	expectedViolationArm(modelEvidenceBounds, armIgnoreDeviceReleasedBit, runEvidenceBounds),

	contractArm(modelSliceAccounting, runSliceAccounting),
	expectedViolationArm(modelSliceAccounting, armIgnoreSliceAccounting, runSliceAccounting),
	expectedViolationArm(modelSliceAccounting, armLegacyIgnoreSliceAccounting, runSliceAccounting),

	contractArm(modelDualChannel, runDualChannel),
	expectedViolationArm(modelDualChannel, armDeclaredUsesMeasuredTime, runDualChannel),
	expectedViolationArm(modelDualChannel, armMeasuredUsesDeclaredTime, runDualChannel),
	expectedViolationArm(modelDualChannel, armIgnoreActivationTimestamp, runDualChannel),
	expectedViolationArm(modelDualChannel, armIgnorePendingOverlay, runDualChannel),
	expectedViolationArm(modelDualChannel, armMissingDeclaredFallback, runDualChannel),

	contractArm(modelRestoreConflict, runRestoreConflict),
	expectedViolationArm(modelRestoreConflict, armIgnoreAllocationConflict, runRestoreConflict),
	expectedViolationArm(modelRestoreConflict, armIgnoreClaimConflict, runRestoreConflict),
	expectedViolationArm(modelRestoreConflict, armIgnoreDeviceConflict, runRestoreConflict),
	expectedViolationArm(modelRestoreConflict, armIgnorePartitionConflict, runRestoreConflict),

	contractArm(modelActivationRevalidation, runActivationRevalidation),
	expectedViolationArm(modelActivationRevalidation, armIgnoreSnapshotChange, runActivationRevalidation),
	expectedViolationArm(modelActivationRevalidation, armIgnoreDeviceChange, runActivationRevalidation),

	contractArm(modelReplacePool, runReplacePool),
	expectedViolationArm(modelReplacePool, armIgnoreStaleClaim, runReplacePool),

	contractArm(modelReplayEvidence, runReplayEvidence),
	expectedViolationArm(modelReplayEvidence, armReplayBitMismatch, runReplayEvidence),
	expectedViolationArm(modelReplayEvidence, armReplayTimestampMismatch, runReplayEvidence),
	expectedViolationArm(modelReplayEvidence, armReplayMissingEvidence, runReplayEvidence),

	contractArm(modelPendingReclaim, runPendingReclaim),
	expectedViolationArm(modelPendingReclaim, armSourceOnlyReclaimGuard, runPendingReclaim),
	expectedViolationArm(modelPendingReclaim, armIgnoreExactDevicePendingGuard, runPendingReclaim),

	contractArm(modelStrictConfig, runStrictConfig),
	expectedViolationArm(modelStrictConfig, armAllowDisabledStrictActivation, runStrictConfig),
	expectedViolationArm(modelStrictConfig, armAllowDisabledStrictFreshness, runStrictConfig),
	expectedViolationArm(modelStrictConfig, armAllowDisabledStrictSlice, runStrictConfig),

	contractArm(modelEvictionSnapshot, runEvictionSnapshot),
	expectedViolationArm(modelEvictionSnapshot, armReturnBeforeTerminalPersisted, runEvictionSnapshot),
	expectedViolationArm(modelEvictionSnapshot, armAcceptStaleSnapshot, runEvictionSnapshot),
	expectedViolationArm(modelEvictionSnapshot, armAcceptCorruptSnapshot, runEvictionSnapshot),
	expectedViolationArm(modelEvictionSnapshot, armEvictionResurrectTerminal, runEvictionSnapshot),

	contractArm(modelEtcdFencing, runEtcdFencing),
	expectedViolationArm(modelEtcdFencing, armIgnoreTerm, runEtcdFencing),
	expectedViolationArm(modelEtcdFencing, armIgnoreSession, runEtcdFencing),
	expectedViolationArm(modelEtcdFencing, armIgnoreRevision, runEtcdFencing),

	contractArm(modelFairProgress, runFairProgress),
	expectedViolationArm(modelFairProgress, armNoTimeout, runFairProgress),
	expectedViolationArm(modelFairProgress, armUnfairEnvironment, runFairProgress),
}
