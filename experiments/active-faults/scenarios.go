package main

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func runReadOnlyJournalDirectoryScenario() ([]metricRow, error) {
	scenario := scenarioReadOnlyJournalDirectory
	caseName := "readonly_directory"
	rows := make([]metricRow, 0)
	clock := newFakeClock(logicalStartMillis)
	source := newStaticCardSource(primaryCardID, secondaryCardID)
	environment, err := newAdmissionEnvironment(clock, source)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", scenario, err)
	}
	defer func() { _ = os.RemoveAll(environment.directory) }()

	leaseID, err := createActiveLease(environment, "readonly-active", "readonly-uid", primaryCardID, "")
	if err != nil {
		return nil, fmt.Errorf("%s: %w", scenario, err)
	}
	revisionBefore := environment.store.Revision()
	journalBefore, err := os.ReadFile(environment.journalPath)
	if err != nil {
		return nil, fmt.Errorf("%s: read journal: %w", scenario, err)
	}
	restore, err := restrictDirectoryWrite(environment.directory)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", scenario, err)
	}
	restoreDeferred := true
	defer func() {
		if restoreDeferred {
			_ = restore()
		}
	}()

	addBooleanMetric(&rows, scenario, caseName, "writable_check_rejected", environment.store.CheckWritable() != nil)
	readyResponse, err := sendAdmissionRequest(environment.mux, http.MethodGet, "/readyz", nil, "")
	if err != nil {
		return nil, fmt.Errorf("%s: readyz: %w", scenario, err)
	}
	addMetric(&rows, scenario, caseName, "readyz_rejected", int64(readyResponse.statusCode), int64(http.StatusServiceUnavailable))

	reserveResponse, err := sendAdmissionRequest(environment.mux, http.MethodPost, "/reserve", admission.AdmitRequest{
		Pod:    modelPod("readonly-reserve"),
		CardID: secondaryCardID,
		Node:   nodeID,
	}, ownerCallerToken)
	if err != nil {
		return nil, fmt.Errorf("%s: reserve: %w", scenario, err)
	}
	addMetric(&rows, scenario, caseName, "reserve_rejected", int64(reserveResponse.statusCode), int64(http.StatusInternalServerError))
	addBooleanMetric(&rows, scenario, caseName, "revision_unchanged", environment.store.Revision() == revisionBefore)
	journalAfter, err := os.ReadFile(environment.journalPath)
	if err != nil {
		return nil, fmt.Errorf("%s: read journal after rejection: %w", scenario, err)
	}
	addBooleanMetric(&rows, scenario, caseName, "journal_unchanged", bytes.Equal(journalBefore, journalAfter))
	statusResponse, err := fetchStatus(environment, readerCallerToken)
	if err != nil {
		return nil, fmt.Errorf("%s: status while read-only: %w", scenario, err)
	}
	addBooleanMetric(&rows, scenario, caseName, "live_lease_preserved", statusResponse.Live == 1 && statusResponse.Terminal == 0 && len(statusResponse.Leases) == 1)

	if err := restore(); err != nil {
		return nil, fmt.Errorf("%s: restore directory permissions: %w", scenario, err)
	}
	restoreDeferred = false
	addBooleanMetric(&rows, scenario, caseName, "writable_check_recovered", environment.store.CheckWritable() == nil)

	completeResponse, err := terminalizeLease(environment, leaseID, "readonly-uid", primaryCardID, "/complete", clock.Now())
	if err != nil {
		return nil, fmt.Errorf("%s: recovery complete: %w", scenario, err)
	}
	addBooleanMetric(&rows, scenario, caseName, "recovery_complete_accepted", completeResponse.statusCode == http.StatusOK)
	if completeResponse.statusCode == http.StatusOK {
		completed, decodeErr := decodeLeaseResponse(completeResponse)
		if decodeErr != nil {
			return nil, fmt.Errorf("%s: decode recovery complete: %w", scenario, decodeErr)
		}
		addBooleanMetric(&rows, scenario, caseName, "recovery_state_released", completed.Lease.State == string(model.LeaseReleased))
	} else {
		addBooleanMetric(&rows, scenario, caseName, "recovery_state_released", false)
	}
	duplicateResponse, err := terminalizeLease(environment, leaseID, "readonly-uid", primaryCardID, "/complete", clock.Now())
	if err != nil {
		return nil, fmt.Errorf("%s: duplicate complete: %w", scenario, err)
	}
	addMetric(&rows, scenario, caseName, "duplicate_complete_rejected", int64(duplicateResponse.statusCode), int64(http.StatusConflict))
	finalStatus, err := fetchStatus(environment, readerCallerToken)
	if err != nil {
		return nil, fmt.Errorf("%s: final status: %w", scenario, err)
	}
	addBooleanMetric(&rows, scenario, caseName, "capacity_returned_once", finalStatus.Live == 0 && finalStatus.Terminal == 1)
	reuseResponse, err := sendAdmissionRequest(environment.mux, http.MethodPost, "/reserve", admission.AdmitRequest{
		Pod:    modelPod("readonly-reuse"),
		CardID: primaryCardID,
		Node:   nodeID,
	}, ownerCallerToken)
	if err != nil {
		return nil, fmt.Errorf("%s: reuse after recovery: %w", scenario, err)
	}
	addBooleanMetric(&rows, scenario, caseName, "capacity_reusable_after_recovery", reuseResponse.statusCode == http.StatusOK)
	return rows, nil
}

func runTruncatedCorruptJournalTailScenario() ([]metricRow, error) {
	scenario := scenarioTruncatedCorruptJournalTail
	rows := make([]metricRow, 0)
	clock := newFakeClock(logicalStartMillis)
	source := newStaticCardSource(primaryCardID, secondaryCardID)
	environment, err := newAdmissionEnvironment(clock, source)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", scenario, err)
	}
	defer func() { _ = os.RemoveAll(environment.directory) }()
	if _, err := createActiveLease(environment, "tail-active", "tail-uid", primaryCardID, ""); err != nil {
		return nil, fmt.Errorf("%s: %w", scenario, err)
	}
	journalData, err := os.ReadFile(environment.journalPath)
	if err != nil {
		return nil, fmt.Errorf("%s: read journal: %w", scenario, err)
	}
	trimmed := bytes.TrimSpace(journalData)
	if len(trimmed) < 4 {
		return nil, fmt.Errorf("%s: journal is unexpectedly short", scenario)
	}
	truncatedData := append([]byte(nil), trimmed[:len(trimmed)-3]...)
	corruptData := append([]byte(nil), trimmed...)
	corruptData[len(corruptData)-1] = 'x'

	cases := []struct {
		name string
		data []byte
	}{
		{name: "truncated_tail", data: truncatedData},
		{name: "corrupt_tail", data: corruptData},
	}
	for _, testCase := range cases {
		directory, err := os.MkdirTemp("", "active-faults-tail-")
		if err != nil {
			return nil, fmt.Errorf("%s/%s: %w", scenario, testCase.name, err)
		}
		defer func() { _ = os.RemoveAll(directory) }()
		path := filepath.Join(directory, "leases.json")
		if err := os.WriteFile(path, testCase.data, 0o600); err != nil {
			return nil, fmt.Errorf("%s/%s: write journal: %w", scenario, testCase.name, err)
		}
		opened, openErr := lease.OpenActiveStore(path)
		addBooleanMetric(&rows, scenario, testCase.name, "open_rejected", openErr != nil && opened == nil)
		afterData, readErr := os.ReadFile(path)
		if readErr != nil {
			return nil, fmt.Errorf("%s/%s: read journal after rejection: %w", scenario, testCase.name, readErr)
		}
		addBooleanMetric(&rows, scenario, testCase.name, "journal_unchanged", bytes.Equal(testCase.data, afterData))
	}
	statusResponse, err := fetchStatus(environment, readerCallerToken)
	if err != nil {
		return nil, fmt.Errorf("%s: original status: %w", scenario, err)
	}
	addBooleanMetric(&rows, scenario, "original_active", "original_active_preserved",
		statusResponse.Live == 1 && len(statusResponse.Leases) == 1 && statusResponse.Leases[0].State == string(model.LeaseActive))
	return rows, nil
}

func runWriterLockBusyScenario() ([]metricRow, error) {
	scenario := scenarioWriterLockBusy
	caseName := "writer_lock_busy"
	rows := make([]metricRow, 0)
	clock := newFakeClock(logicalStartMillis)
	source := newStaticCardSource(primaryCardID, secondaryCardID)
	environment, err := newAdmissionEnvironment(clock, source)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", scenario, err)
	}
	defer func() { _ = os.RemoveAll(environment.directory) }()
	if _, err := createActiveLease(environment, "lock-active", "lock-uid", primaryCardID, ""); err != nil {
		return nil, fmt.Errorf("%s: %w", scenario, err)
	}
	if err := environment.store.SetOperationTimeout(20 * time.Millisecond); err != nil {
		return nil, fmt.Errorf("%s: set operation timeout: %w", scenario, err)
	}
	journalBefore, err := os.ReadFile(environment.journalPath)
	if err != nil {
		return nil, fmt.Errorf("%s: read journal: %w", scenario, err)
	}
	release, err := lease.TryLockWriter(environment.journalPath)
	if err != nil {
		return nil, fmt.Errorf("%s: hold writer lock: %w", scenario, err)
	}
	released := false
	defer func() {
		if !released {
			_ = release()
		}
	}()

	busyErr := environment.store.CheckWritableWithin(10 * time.Millisecond)
	addBooleanMetric(&rows, scenario, caseName, "writable_check_busy", errors.Is(busyErr, lease.ErrWriterBusy))
	readyResponse, err := sendAdmissionRequest(environment.mux, http.MethodGet, "/readyz", nil, "")
	if err != nil {
		return nil, fmt.Errorf("%s: readyz: %w", scenario, err)
	}
	addMetric(&rows, scenario, caseName, "readyz_busy_rejected", int64(readyResponse.statusCode), int64(http.StatusServiceUnavailable))

	revisionBefore := environment.store.Revision()
	reserveResponse, err := sendAdmissionRequest(environment.mux, http.MethodPost, "/reserve", admission.AdmitRequest{
		Pod:    modelPod("lock-reserve"),
		CardID: secondaryCardID,
		Node:   nodeID,
	}, ownerCallerToken)
	if err != nil {
		return nil, fmt.Errorf("%s: reserve under lock: %w", scenario, err)
	}
	addMetric(&rows, scenario, caseName, "reserve_busy_rejected", int64(reserveResponse.statusCode), int64(http.StatusServiceUnavailable))
	addBooleanMetric(&rows, scenario, caseName, "revision_unchanged", environment.store.Revision() == revisionBefore)
	journalAfter, err := os.ReadFile(environment.journalPath)
	if err != nil {
		return nil, fmt.Errorf("%s: read journal after rejection: %w", scenario, err)
	}
	addBooleanMetric(&rows, scenario, caseName, "journal_unchanged", bytes.Equal(journalBefore, journalAfter))

	backupDirectory, err := os.MkdirTemp("", "active-faults-busy-backup-")
	if err != nil {
		return nil, fmt.Errorf("%s: create backup directory: %w", scenario, err)
	}
	defer func() { _ = os.RemoveAll(backupDirectory) }()
	_, backupErr := admission.CreateBackup(admission.BackupOptions{
		JournalPath: environment.journalPath,
		OutputDir:   backupDirectory,
		NowMillis:   logicalStartMillis + 2_000,
	})
	addBooleanMetric(&rows, scenario, caseName, "backup_busy_rejected", errors.Is(backupErr, lease.ErrWriterBusy))

	if err := release(); err != nil {
		return nil, fmt.Errorf("%s: release writer lock: %w", scenario, err)
	}
	released = true
	addBooleanMetric(&rows, scenario, caseName, "writable_check_recovered", environment.store.CheckWritable() == nil)

	retryResponse, err := sendAdmissionRequest(environment.mux, http.MethodPost, "/reserve", admission.AdmitRequest{
		Pod:    modelPod("lock-reserve"),
		CardID: secondaryCardID,
		Node:   nodeID,
	}, ownerCallerToken)
	if err != nil {
		return nil, fmt.Errorf("%s: retry after release: %w", scenario, err)
	}
	addBooleanMetric(&rows, scenario, caseName, "retry_after_release_accepted", retryResponse.statusCode == http.StatusOK)
	finalStatus, err := fetchStatus(environment, readerCallerToken)
	if err != nil {
		return nil, fmt.Errorf("%s: final status: %w", scenario, err)
	}
	addBooleanMetric(&rows, scenario, caseName, "no_duplicate_lease_after_retry",
		finalStatus.Live == 2 && finalStatus.Terminal == 0 && len(finalStatus.Leases) == 2)
	return rows, nil
}

func runClockRollbackScenario() ([]metricRow, error) {
	scenario := scenarioClockRollback
	caseName := "clock_rollback"
	rows := make([]metricRow, 0)
	clock := newFakeClock(logicalStartMillis)
	source := newStaticCardSource(primaryCardID, secondaryCardID)
	environment, err := newAdmissionEnvironment(clock, source)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", scenario, err)
	}
	defer func() { _ = os.RemoveAll(environment.directory) }()
	leaseID, err := createActiveLease(environment, "clock-active", "clock-uid", primaryCardID, "")
	if err != nil {
		return nil, fmt.Errorf("%s: %w", scenario, err)
	}
	revisionBefore := environment.store.Revision()
	clock.set(logicalStartMillis - 1_000)

	rollbackComplete, err := terminalizeLease(environment, leaseID, "clock-uid", primaryCardID, "/complete", logicalStartMillis)
	if err != nil {
		return nil, fmt.Errorf("%s: rollback complete: %w", scenario, err)
	}
	addMetric(&rows, scenario, caseName, "complete_rollback_rejected", int64(rollbackComplete.statusCode), int64(http.StatusConflict))
	addBooleanMetric(&rows, scenario, caseName, "complete_rollback_reason", bytes.Contains(rollbackComplete.body, []byte("timestamp moved backwards")))
	addBooleanMetric(&rows, scenario, caseName, "revision_unchanged_after_complete", environment.store.Revision() == revisionBefore)
	statusAfterComplete, err := fetchStatus(environment, readerCallerToken)
	if err != nil {
		return nil, fmt.Errorf("%s: status after rollback complete: %w", scenario, err)
	}
	addBooleanMetric(&rows, scenario, caseName, "capacity_not_returned", statusAfterComplete.Live == 1 && statusAfterComplete.Terminal == 0)

	heartbeatResponse, err := sendAdmissionRequest(environment.mux, http.MethodPost, "/heartbeat", admission.LeaseIDRequest{LeaseID: leaseID}, ownerCallerToken)
	if err != nil {
		return nil, fmt.Errorf("%s: rollback heartbeat: %w", scenario, err)
	}
	addMetric(&rows, scenario, caseName, "heartbeat_rollback_rejected", int64(heartbeatResponse.statusCode), int64(http.StatusConflict))
	addBooleanMetric(&rows, scenario, caseName, "revision_unchanged_after_heartbeat", environment.store.Revision() == revisionBefore)

	clock.set(logicalStartMillis + 1_000)
	recoveryResponse, err := terminalizeLease(environment, leaseID, "clock-uid", primaryCardID, "/complete", clock.Now())
	if err != nil {
		return nil, fmt.Errorf("%s: recovery complete: %w", scenario, err)
	}
	addBooleanMetric(&rows, scenario, caseName, "recovery_complete_accepted", recoveryResponse.statusCode == http.StatusOK)
	duplicateResponse, err := terminalizeLease(environment, leaseID, "clock-uid", primaryCardID, "/complete", clock.Now())
	if err != nil {
		return nil, fmt.Errorf("%s: duplicate complete: %w", scenario, err)
	}
	addMetric(&rows, scenario, caseName, "duplicate_complete_rejected", int64(duplicateResponse.statusCode), int64(http.StatusConflict))
	finalStatus, err := fetchStatus(environment, readerCallerToken)
	if err != nil {
		return nil, fmt.Errorf("%s: final status: %w", scenario, err)
	}
	addBooleanMetric(&rows, scenario, caseName, "capacity_returned_once", finalStatus.Live == 0 && finalStatus.Terminal == 1)
	reuseResponse, err := sendAdmissionRequest(environment.mux, http.MethodPost, "/reserve", admission.AdmitRequest{
		Pod:    modelPod("clock-reuse"),
		CardID: primaryCardID,
		Node:   nodeID,
	}, ownerCallerToken)
	if err != nil {
		return nil, fmt.Errorf("%s: reuse capacity: %w", scenario, err)
	}
	addBooleanMetric(&rows, scenario, caseName, "capacity_reusable", reuseResponse.statusCode == http.StatusOK)
	return rows, nil
}

func runBackupRestoreScenario() ([]metricRow, error) {
	scenario := scenarioBackupRestore
	rows := make([]metricRow, 0)
	clock := newFakeClock(logicalStartMillis)
	source := newStaticCardSource(primaryCardID, secondaryCardID)
	environment, err := newAdmissionEnvironment(clock, source)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", scenario, err)
	}
	defer func() { _ = os.RemoveAll(environment.directory) }()
	backupLeaseID, err := createActiveLease(environment, "backup-active", "backup-uid", primaryCardID, "")
	if err != nil {
		return nil, fmt.Errorf("%s: %w", scenario, err)
	}

	backupDirectory, err := os.MkdirTemp("", "active-faults-backup-")
	if err != nil {
		return nil, fmt.Errorf("%s: create backup directory: %w", scenario, err)
	}
	defer func() { _ = os.RemoveAll(backupDirectory) }()
	manifest, err := admission.CreateBackup(admission.BackupOptions{
		JournalPath: environment.journalPath,
		OutputDir:   backupDirectory,
		NowMillis:   logicalStartMillis + 2_000,
	})
	if err != nil {
		return nil, fmt.Errorf("%s: create backup: %w", scenario, err)
	}
	addBooleanMetric(&rows, scenario, "backup", "backup_created", true)
	addBooleanMetric(&rows, scenario, "backup", "backup_epoch_revision_match",
		manifest.JournalEpoch == environment.store.Epoch() && manifest.JournalRevision == environment.store.Revision())
	verifiedManifest, verifyErr := admission.VerifyBackup(backupDirectory)
	addBooleanMetric(&rows, scenario, "backup", "backup_verified",
		verifyErr == nil && verifiedManifest.JournalEpoch == manifest.JournalEpoch && verifiedManifest.JournalRevision == manifest.JournalRevision)

	clock.set(logicalStartMillis + 1_000)
	releaseResponse, err := terminalizeLease(environment, backupLeaseID, "backup-uid", primaryCardID, "/complete", clock.Now())
	if err != nil {
		return nil, fmt.Errorf("%s: post-backup release: %w", scenario, err)
	}
	addBooleanMetric(&rows, scenario, "backup", "post_backup_release_accepted", releaseResponse.statusCode == http.StatusOK)
	clock.set(logicalStartMillis + 2_000)
	postBackupLeaseID, err := createActiveLease(environment, "backup-post", "backup-post-uid", primaryCardID, "")
	if err != nil {
		return nil, fmt.Errorf("%s: post-backup lease: %w", scenario, err)
	}

	targetBefore, err := os.ReadFile(environment.journalPath)
	if err != nil {
		return nil, fmt.Errorf("%s: read target journal: %w", scenario, err)
	}
	_, restoreWithoutForceErr := admission.RestoreBackup(admission.RestoreOptions{
		InputDir:    backupDirectory,
		JournalPath: environment.journalPath,
	})
	addBooleanMetric(&rows, scenario, "backup", "restore_without_force_rejected", restoreWithoutForceErr != nil)
	targetAfterRejection, err := os.ReadFile(environment.journalPath)
	if err != nil {
		return nil, fmt.Errorf("%s: read target journal after rejection: %w", scenario, err)
	}
	addBooleanMetric(&rows, scenario, "backup", "target_unchanged_after_rejection", bytes.Equal(targetBefore, targetAfterRejection))

	tamperedDirectory, err := os.MkdirTemp("", "active-faults-tampered-backup-")
	if err != nil {
		return nil, fmt.Errorf("%s: create tampered backup directory: %w", scenario, err)
	}
	defer func() { _ = os.RemoveAll(tamperedDirectory) }()
	if err := copyRegularFiles(backupDirectory, tamperedDirectory); err != nil {
		return nil, fmt.Errorf("%s: copy backup: %w", scenario, err)
	}
	tamperedJournalPath := filepath.Join(tamperedDirectory, "journal.json")
	tamperedData, err := os.ReadFile(tamperedJournalPath)
	if err != nil {
		return nil, fmt.Errorf("%s: read tampered journal: %w", scenario, err)
	}
	tamperedData = append(tamperedData, []byte("corrupt")...)
	if err := os.WriteFile(tamperedJournalPath, tamperedData, 0o644); err != nil {
		return nil, fmt.Errorf("%s: write tampered journal: %w", scenario, err)
	}
	_, tamperedVerifyErr := admission.VerifyBackup(tamperedDirectory)
	addBooleanMetric(&rows, scenario, "backup", "tampered_backup_verify_rejected", tamperedVerifyErr != nil)
	_, tamperedRestoreErr := admission.RestoreBackup(admission.RestoreOptions{
		InputDir:    tamperedDirectory,
		JournalPath: environment.journalPath,
		Force:       true,
	})
	addBooleanMetric(&rows, scenario, "backup", "tampered_restore_rejected", tamperedRestoreErr != nil)
	targetAfterTampered, err := os.ReadFile(environment.journalPath)
	if err != nil {
		return nil, fmt.Errorf("%s: read target journal after tampered restore: %w", scenario, err)
	}
	addBooleanMetric(&rows, scenario, "backup", "target_unchanged_after_tampered_restore", bytes.Equal(targetBefore, targetAfterTampered))

	restoredManifest, err := admission.RestoreBackup(admission.RestoreOptions{
		InputDir:    backupDirectory,
		JournalPath: environment.journalPath,
		Force:       true,
	})
	if err != nil {
		return nil, fmt.Errorf("%s: forced restore: %w", scenario, err)
	}
	addBooleanMetric(&rows, scenario, "backup", "restore_forced_accepted", true)
	addBooleanMetric(&rows, scenario, "backup", "restore_manifest_matches",
		restoredManifest.JournalEpoch == manifest.JournalEpoch && restoredManifest.JournalRevision == manifest.JournalRevision)

	reopened, err := openAdmissionEnvironment(clock, source, environment.directory, environment.journalPath)
	if err != nil {
		return nil, fmt.Errorf("%s: reopen restored journal: %w", scenario, err)
	}
	environment = reopened
	restoredStatus, err := fetchStatus(environment, readerCallerToken)
	if err != nil {
		return nil, fmt.Errorf("%s: status after restore: %w", scenario, err)
	}
	restoredActive := false
	postBackupPresent := false
	for _, view := range restoredStatus.Leases {
		if view.ID == backupLeaseID && view.State == string(model.LeaseActive) && view.PodUID == "backup-uid" {
			restoredActive = true
		}
		if view.ID == postBackupLeaseID {
			postBackupPresent = true
		}
	}
	addBooleanMetric(&rows, scenario, "backup", "backup_active_lease_restored", restoredActive)
	addBooleanMetric(&rows, scenario, "backup", "post_backup_lease_removed", !postBackupPresent)
	addBooleanMetric(&rows, scenario, "backup", "restored_live_count_one", restoredStatus.Live == 1 && restoredStatus.Terminal == 0)

	occupiedResponse, err := sendAdmissionRequest(environment.mux, http.MethodPost, "/reserve", admission.AdmitRequest{
		Pod:    modelPod("backup-occupied"),
		CardID: primaryCardID,
		Node:   nodeID,
	}, ownerCallerToken)
	if err != nil {
		return nil, fmt.Errorf("%s: capacity check after restore: %w", scenario, err)
	}
	addMetric(&rows, scenario, "backup", "capacity_occupied_after_restore", int64(occupiedResponse.statusCode), int64(http.StatusConflict))
	completeRestored, err := terminalizeLease(environment, backupLeaseID, "backup-uid", primaryCardID, "/complete", clock.Now())
	if err != nil {
		return nil, fmt.Errorf("%s: complete restored lease: %w", scenario, err)
	}
	addBooleanMetric(&rows, scenario, "backup", "restored_lease_complete_accepted", completeRestored.statusCode == http.StatusOK)
	finalStatus, err := fetchStatus(environment, readerCallerToken)
	if err != nil {
		return nil, fmt.Errorf("%s: final status: %w", scenario, err)
	}
	addBooleanMetric(&rows, scenario, "backup", "capacity_returned_once", finalStatus.Live == 0 && finalStatus.Terminal == 1)
	reuseResponse, err := sendAdmissionRequest(environment.mux, http.MethodPost, "/reserve", admission.AdmitRequest{
		Pod:    modelPod("backup-reuse"),
		CardID: primaryCardID,
		Node:   nodeID,
	}, ownerCallerToken)
	if err != nil {
		return nil, fmt.Errorf("%s: reuse capacity after restore: %w", scenario, err)
	}
	addBooleanMetric(&rows, scenario, "backup", "capacity_reusable_after_restore", reuseResponse.statusCode == http.StatusOK)
	return rows, nil
}

func runCompactionScenario() ([]metricRow, error) {
	scenario := scenarioCompaction
	caseName := "compaction"
	rows := make([]metricRow, 0)
	clock := newFakeClock(logicalStartMillis)
	source := newStaticCardSource(primaryCardID, secondaryCardID)
	environment, err := newAdmissionEnvironment(clock, source)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", scenario, err)
	}
	defer func() { _ = os.RemoveAll(environment.directory) }()

	for index := 1; index <= 3; index++ {
		podID := fmt.Sprintf("compact-pod-%d", index)
		podUID := fmt.Sprintf("compact-uid-%d", index)
		requestID := fmt.Sprintf("compact-request-%d", index)
		leaseID, err := createActiveLease(environment, podID, podUID, primaryCardID, requestID)
		if err != nil {
			return nil, fmt.Errorf("%s: create terminal lease %d: %w", scenario, index, err)
		}
		method := "/complete"
		if index == 2 {
			method = "/abort"
		}
		response, err := terminalizeLease(environment, leaseID, podUID, primaryCardID, method, clock.Now())
		if err != nil {
			return nil, fmt.Errorf("%s: terminalize lease %d: %w", scenario, index, err)
		}
		if response.statusCode != http.StatusOK {
			return nil, fmt.Errorf("%s: terminal lease %d returned %d: %s", scenario, index, response.statusCode, string(response.body))
		}
	}

	clock.set(logicalStartMillis + 5_000)
	liveLeaseID, err := createActiveLease(environment, "compact-live", "compact-live-uid", primaryCardID, "")
	if err != nil {
		return nil, fmt.Errorf("%s: create live lease: %w", scenario, err)
	}
	liveNumber, liveOK := leaseIDNumber(liveLeaseID)
	if !liveOK {
		return nil, fmt.Errorf("%s: live lease id %q is not numeric", scenario, liveLeaseID)
	}

	beforeSnapshot, err := environment.store.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("%s: snapshot before compaction: %w", scenario, err)
	}
	journalBefore, err := os.Stat(environment.journalPath)
	if err != nil {
		return nil, fmt.Errorf("%s: stat journal before compaction: %w", scenario, err)
	}
	removed, err := environment.store.CompactWithOptions(logicalStartMillis+1_000, lease.CompactOptions{
		NowMillis:                logicalStartMillis + 6_000,
		TombstoneRetentionMillis: 30_000,
	})
	if err != nil {
		return nil, fmt.Errorf("%s: compact: %w", scenario, err)
	}
	afterSnapshot, err := environment.store.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("%s: snapshot after compaction: %w", scenario, err)
	}
	journalAfter, err := os.Stat(environment.journalPath)
	if err != nil {
		return nil, fmt.Errorf("%s: stat journal after compaction: %w", scenario, err)
	}
	liveAfter := 0
	terminalAfter := 0
	livePreserved := false
	for _, storedLease := range afterSnapshot.Leases {
		if storedLease.State == model.LeaseActive || storedLease.State == model.LeasePending {
			liveAfter++
			if storedLease.ID == liveLeaseID {
				livePreserved = true
			}
		} else {
			terminalAfter++
		}
	}
	files, temporaryFiles, err := inspectJournalDirectory(environment.directory)
	if err != nil {
		return nil, fmt.Errorf("%s: inspect journal directory: %w", scenario, err)
	}
	addMetric(&rows, scenario, caseName, "compaction_removed", int64(removed), 3)
	addMetric(&rows, scenario, caseName, "leases_before_compaction", int64(len(beforeSnapshot.Leases)), 4)
	addMetric(&rows, scenario, caseName, "leases_after_compaction", int64(len(afterSnapshot.Leases)), 1)
	addMetric(&rows, scenario, caseName, "live_after_compaction", int64(liveAfter), 1)
	addMetric(&rows, scenario, caseName, "terminal_after_compaction", int64(terminalAfter), 0)
	addBooleanMetric(&rows, scenario, caseName, "live_lease_preserved", livePreserved)
	addBooleanMetric(&rows, scenario, caseName, "journal_shrunk", journalAfter.Size() < journalBefore.Size())
	addMetric(&rows, scenario, caseName, "temporary_files", int64(temporaryFiles), 0)
	addBooleanMetric(&rows, scenario, caseName, "journal_files_bounded", files == 2)

	revisionBeforeRetry := environment.store.Revision()
	tombstoneResponse, err := sendAdmissionRequest(environment.mux, http.MethodPost, "/reserve", admission.AdmitRequest{
		Pod:       modelPod("compact-pod-1"),
		CardID:    primaryCardID,
		Node:      nodeID,
		RequestID: "compact-request-1",
	}, ownerCallerToken)
	if err != nil {
		return nil, fmt.Errorf("%s: compacted replay: %w", scenario, err)
	}
	addMetric(&rows, scenario, caseName, "compacted_request_rejected", int64(tombstoneResponse.statusCode), int64(http.StatusConflict))
	addBooleanMetric(&rows, scenario, caseName, "compacted_request_reason", bytes.Contains(tombstoneResponse.body, []byte("compacted")))
	addBooleanMetric(&rows, scenario, caseName, "revision_unchanged_after_compacted_replay", environment.store.Revision() == revisionBeforeRetry)

	newLeaseID, err := createActiveLease(environment, "compact-next", "compact-next-uid", secondaryCardID, "")
	if err != nil {
		return nil, fmt.Errorf("%s: create post-compaction lease: %w", scenario, err)
	}
	newNumber, newOK := leaseIDNumber(newLeaseID)
	addBooleanMetric(&rows, scenario, caseName, "lease_id_sequence_preserved", newOK && newNumber > liveNumber && newNumber == liveNumber+1)
	addMetric(&rows, scenario, caseName, "lease_id_max_numeric_suffix", int64(newNumber), int64(5))
	return rows, nil
}

func runRestartRecoveryScenario() ([]metricRow, error) {
	scenario := scenarioRestartRecovery
	caseName := "restart_recovery"
	rows := make([]metricRow, 0)
	clock := newFakeClock(logicalStartMillis)
	source := newStaticCardSource(primaryCardID, secondaryCardID)
	environment, err := newAdmissionEnvironment(clock, source)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", scenario, err)
	}
	defer func() { _ = os.RemoveAll(environment.directory) }()
	leaseID, err := createActiveLease(environment, "restart-active", "restart-uid", primaryCardID, "")
	if err != nil {
		return nil, fmt.Errorf("%s: %w", scenario, err)
	}
	originalNumber, originalOK := leaseIDNumber(leaseID)
	if !originalOK {
		return nil, fmt.Errorf("%s: lease id %q is not numeric", scenario, leaseID)
	}

	reopened, err := openAdmissionEnvironment(clock, source, environment.directory, environment.journalPath)
	if err != nil {
		return nil, fmt.Errorf("%s: reopen journal: %w", scenario, err)
	}
	environment = reopened
	restartedSnapshot, err := environment.store.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("%s: snapshot after restart: %w", scenario, err)
	}
	recovered := false
	liveCount := 0
	for _, storedLease := range restartedSnapshot.Leases {
		if storedLease.State == model.LeaseActive || storedLease.State == model.LeasePending {
			liveCount++
		}
		if storedLease.ID == leaseID && storedLease.State == model.LeaseActive && storedLease.PodUID == "restart-uid" {
			recovered = true
		}
	}
	addBooleanMetric(&rows, scenario, caseName, "active_lease_recovered", recovered)
	addMetric(&rows, scenario, caseName, "live_count_recovered", int64(liveCount), 1)
	addBooleanMetric(&rows, scenario, caseName, "policy_recovered", environment.store.ActivePolicy() && environment.store.RequireTerminalEvidence())

	revisionBefore := environment.store.Revision()
	occupiedResponse, err := sendAdmissionRequest(environment.mux, http.MethodPost, "/reserve", admission.AdmitRequest{
		Pod:    modelPod("restart-occupied"),
		CardID: primaryCardID,
		Node:   nodeID,
	}, ownerCallerToken)
	if err != nil {
		return nil, fmt.Errorf("%s: capacity check: %w", scenario, err)
	}
	addMetric(&rows, scenario, caseName, "capacity_occupied_after_restart", int64(occupiedResponse.statusCode), int64(http.StatusConflict))
	addBooleanMetric(&rows, scenario, caseName, "revision_unchanged_after_rejection", environment.store.Revision() == revisionBefore)

	missingEvidenceResponse, err := sendAdmissionRequest(environment.mux, http.MethodPost, "/complete", admission.LeaseIDRequest{LeaseID: leaseID}, ownerCallerToken)
	if err != nil {
		return nil, fmt.Errorf("%s: missing evidence complete: %w", scenario, err)
	}
	addMetric(&rows, scenario, caseName, "missing_evidence_rejected", int64(missingEvidenceResponse.statusCode), int64(http.StatusConflict))
	errorResponse, err := decodeErrorResponse(missingEvidenceResponse)
	addBooleanMetric(&rows, scenario, caseName, "missing_evidence_code",
		err == nil && errorResponse.Code == admission.ErrorCodeTerminalEvidenceRequired)
	stillLive, err := fetchStatus(environment, readerCallerToken)
	if err != nil {
		return nil, fmt.Errorf("%s: status after missing evidence: %w", scenario, err)
	}
	addBooleanMetric(&rows, scenario, caseName, "capacity_not_returned_before_evidence", stillLive.Live == 1 && stillLive.Terminal == 0)

	releaseResponse, err := terminalizeLease(environment, leaseID, "restart-uid", primaryCardID, "/complete", clock.Now())
	if err != nil {
		return nil, fmt.Errorf("%s: release after restart: %w", scenario, err)
	}
	addBooleanMetric(&rows, scenario, caseName, "release_accepted_after_restart", releaseResponse.statusCode == http.StatusOK)
	duplicateResponse, err := terminalizeLease(environment, leaseID, "restart-uid", primaryCardID, "/complete", clock.Now())
	if err != nil {
		return nil, fmt.Errorf("%s: duplicate release: %w", scenario, err)
	}
	addMetric(&rows, scenario, caseName, "duplicate_release_rejected", int64(duplicateResponse.statusCode), int64(http.StatusConflict))

	reopenedAgain, err := openAdmissionEnvironment(clock, source, environment.directory, environment.journalPath)
	if err != nil {
		return nil, fmt.Errorf("%s: reopen after terminal: %w", scenario, err)
	}
	environment = reopenedAgain
	terminalSnapshot, err := environment.store.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("%s: snapshot after terminal restart: %w", scenario, err)
	}
	terminalPersisted := false
	liveAfterTerminal := 0
	for _, storedLease := range terminalSnapshot.Leases {
		if storedLease.State == model.LeaseActive || storedLease.State == model.LeasePending {
			liveAfterTerminal++
		}
		if storedLease.ID == leaseID && storedLease.State == model.LeaseReleased {
			terminalPersisted = true
		}
	}
	addBooleanMetric(&rows, scenario, caseName, "terminal_state_persisted_after_restart", terminalPersisted)
	addMetric(&rows, scenario, caseName, "live_count_after_terminal_restart", int64(liveAfterTerminal), 0)

	reuseResponse, err := sendAdmissionRequest(environment.mux, http.MethodPost, "/reserve", admission.AdmitRequest{
		Pod:    modelPod("restart-reuse"),
		CardID: primaryCardID,
		Node:   nodeID,
	}, ownerCallerToken)
	if err != nil {
		return nil, fmt.Errorf("%s: reuse capacity: %w", scenario, err)
	}
	addBooleanMetric(&rows, scenario, caseName, "capacity_reusable_after_restart", reuseResponse.statusCode == http.StatusOK)
	if reuseResponse.statusCode == http.StatusOK {
		reused, decodeErr := decodeLeaseResponse(reuseResponse)
		if decodeErr != nil {
			return nil, fmt.Errorf("%s: decode reuse response: %w", scenario, decodeErr)
		}
		reusedNumber, reusedOK := leaseIDNumber(reused.Lease.ID)
		addBooleanMetric(&rows, scenario, caseName, "lease_id_sequence_preserved", reusedOK && reusedNumber > originalNumber)
		addMetric(&rows, scenario, caseName, "lease_id_max_numeric_suffix", int64(reusedNumber), int64(2))
	} else {
		addBooleanMetric(&rows, scenario, caseName, "lease_id_sequence_preserved", false)
		addMetric(&rows, scenario, caseName, "lease_id_max_numeric_suffix", 0, 2)
	}
	duplicateReuseResponse, err := sendAdmissionRequest(environment.mux, http.MethodPost, "/reserve", admission.AdmitRequest{
		Pod:    modelPod("restart-reuse-second"),
		CardID: primaryCardID,
		Node:   nodeID,
	}, ownerCallerToken)
	if err != nil {
		return nil, fmt.Errorf("%s: duplicate capacity check: %w", scenario, err)
	}
	addMetric(&rows, scenario, caseName, "duplicate_capacity_rejected", int64(duplicateReuseResponse.statusCode), int64(http.StatusConflict))
	return rows, nil
}

func modelPod(id string) protocol.Pod {
	return protocol.Pod{ID: id, Slices: podSliceCount, MemoryMiB: podMemoryMiB}
}

func inspectJournalDirectory(directory string) (int, int, error) {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return 0, 0, fmt.Errorf("inspect journal directory: %w", err)
	}
	files := 0
	temporary := 0
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		files++
		name := entry.Name()
		if name == "leases.json.restore-in-progress" ||
			strings.HasPrefix(name, ".lease-journal-") ||
			strings.HasPrefix(name, ".lease-probe-") ||
			strings.HasPrefix(name, ".restore-old-") ||
			strings.HasSuffix(name, ".tmp") {
			temporary++
		}
	}
	return files, temporary, nil
}
