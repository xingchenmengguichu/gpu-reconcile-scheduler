package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

var resultHeader = []string{
	"seed",
	"trial",
	"workers",
	"operations_per_trial",
	"cards",
	"contention_winners",
	"contention_conflicts",
	"workload_completed",
	"workload_aborted",
	"conflicts",
	"retries",
	"errors",
	"lost_capacity",
	"duplicate_capacity",
	"compaction_removed",
	"expected_compaction_removed",
	"leases_before_compaction",
	"terminal_before_compaction",
	"leases_after_compaction",
	"live_after_compaction",
	"terminal_after_compaction",
	"journal_bytes_before_compaction",
	"journal_bytes_after_compaction",
	"journal_bytes_final",
	"journal_files",
	"temporary_files",
	"lease_id_max_length",
	"lease_id_max_numeric_suffix",
	"lease_ids_bounded",
	"lease_ids_unique",
	"lease_ids_complete",
	"restart_live_recovered",
	"restart_policy_recovered",
	"restart_capacity_rejected",
	"restart_release_accepted",
	"restart_capacity_reusable",
	"restart_sequence_continued",
	"final_live_leases",
	"final_terminal_leases",
	"elapsed_ms",
	"throughput_operations_per_second",
	"p50_ms",
	"p99_ms",
	"memory_alloc_bytes",
	"open_file_descriptors",
	"file_descriptors_available",
	"criteria",
}

func renderCSV(results []trialResult) ([]byte, error) {
	var buffer bytes.Buffer
	writer := csv.NewWriter(&buffer)
	if err := writer.Write(resultHeader); err != nil {
		return nil, fmt.Errorf("write CSV header: %w", err)
	}
	for _, result := range results {
		record := []string{
			strconv.FormatInt(result.Seed, 10),
			strconv.Itoa(result.Trial),
			strconv.Itoa(result.Workers),
			strconv.Itoa(result.Operations),
			strconv.Itoa(result.Cards),
			strconv.Itoa(result.ContentionWinners),
			strconv.Itoa(result.ContentionConflicts),
			strconv.Itoa(result.WorkloadCompleted),
			strconv.Itoa(result.WorkloadAborted),
			strconv.Itoa(result.Conflicts),
			strconv.Itoa(result.Retries),
			strconv.Itoa(result.Errors),
			strconv.Itoa(result.LostCapacity),
			strconv.Itoa(result.DuplicateCapacity),
			strconv.Itoa(result.CompactionRemoved),
			strconv.Itoa(result.ExpectedCompactionRemoved),
			strconv.Itoa(result.LeasesBeforeCompaction),
			strconv.Itoa(result.TerminalBeforeCompaction),
			strconv.Itoa(result.LeasesAfterCompaction),
			strconv.Itoa(result.LiveAfterCompaction),
			strconv.Itoa(result.TerminalAfterCompaction),
			strconv.FormatInt(result.JournalBytesBeforeCompaction, 10),
			strconv.FormatInt(result.JournalBytesAfterCompaction, 10),
			strconv.FormatInt(result.JournalBytesFinal, 10),
			strconv.Itoa(result.JournalFiles),
			strconv.Itoa(result.TemporaryFiles),
			strconv.Itoa(result.LeaseIDMaxLength),
			strconv.Itoa(result.LeaseIDMaxNumericSuffix),
			strconv.FormatBool(result.LeaseIDsBounded),
			strconv.FormatBool(result.LeaseIDsUnique),
			strconv.FormatBool(result.LeaseIDsComplete),
			strconv.Itoa(result.RestartLiveRecovered),
			strconv.Itoa(result.RestartPolicyRecovered),
			strconv.Itoa(result.RestartCapacityRejected),
			strconv.Itoa(result.RestartReleaseAccepted),
			strconv.Itoa(result.RestartCapacityReusable),
			strconv.Itoa(result.RestartSequenceContinued),
			strconv.Itoa(result.FinalLiveLeases),
			strconv.Itoa(result.FinalTerminalLeases),
			formatMillis(result.ElapsedMillis),
			strconv.FormatFloat(result.ThroughputOperationsPerSecond, 'f', 3, 64),
			formatMillis(result.P50Millis),
			formatMillis(result.P99Millis),
			strconv.FormatUint(result.MemoryAllocBytes, 10),
			strconv.Itoa(result.OpenFileDescriptors),
			strconv.FormatBool(result.FileDescriptorsAvailable),
			criteriaPass,
		}
		if err := writer.Write(record); err != nil {
			return nil, fmt.Errorf("write CSV row: %w", err)
		}
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		return nil, fmt.Errorf("flush CSV: %w", err)
	}
	return buffer.Bytes(), nil
}

func renderSummary(options experimentOptions, results []trialResult, csvData []byte) []byte {
	digest := sha256.Sum256(csvData)
	operationsTotal := sumTrialInt(results, func(result trialResult) int { return result.WorkloadCompleted + result.WorkloadAborted })
	completedTotal := sumTrialInt(results, func(result trialResult) int { return result.WorkloadCompleted })
	abortedTotal := sumTrialInt(results, func(result trialResult) int { return result.WorkloadAborted })
	contentionWinnersTotal := sumTrialInt(results, func(result trialResult) int { return result.ContentionWinners })
	contentionConflictsTotal := sumTrialInt(results, func(result trialResult) int { return result.ContentionConflicts })
	conflictsTotal := sumTrialInt(results, func(result trialResult) int { return result.Conflicts })
	retriesTotal := sumTrialInt(results, func(result trialResult) int { return result.Retries })
	errorsTotal := sumTrialInt(results, func(result trialResult) int { return result.Errors })
	lostCapacityTotal := sumTrialInt(results, func(result trialResult) int { return result.LostCapacity })
	duplicateCapacityTotal := sumTrialInt(results, func(result trialResult) int { return result.DuplicateCapacity })
	compactionRemovedTotal := sumTrialInt(results, func(result trialResult) int { return result.CompactionRemoved })
	leasesBeforeTotal := sumTrialInt(results, func(result trialResult) int { return result.LeasesBeforeCompaction })
	terminalBeforeTotal := sumTrialInt(results, func(result trialResult) int { return result.TerminalBeforeCompaction })
	leasesAfterTotal := sumTrialInt(results, func(result trialResult) int { return result.LeasesAfterCompaction })
	liveAfterTotal := sumTrialInt(results, func(result trialResult) int { return result.LiveAfterCompaction })
	terminalAfterTotal := sumTrialInt(results, func(result trialResult) int { return result.TerminalAfterCompaction })
	journalBytesBeforeTotal := sumTrialInt64(results, func(result trialResult) int64 { return result.JournalBytesBeforeCompaction })
	journalBytesAfterTotal := sumTrialInt64(results, func(result trialResult) int64 { return result.JournalBytesAfterCompaction })
	journalBytesFinalTotal := sumTrialInt64(results, func(result trialResult) int64 { return result.JournalBytesFinal })
	journalFilesTotal := sumTrialInt(results, func(result trialResult) int { return result.JournalFiles })
	temporaryFilesTotal := sumTrialInt(results, func(result trialResult) int { return result.TemporaryFiles })
	restartLiveRecoveredTotal := sumTrialInt(results, func(result trialResult) int { return result.RestartLiveRecovered })
	restartPolicyRecoveredTotal := sumTrialInt(results, func(result trialResult) int { return result.RestartPolicyRecovered })
	restartCapacityRejectedTotal := sumTrialInt(results, func(result trialResult) int { return result.RestartCapacityRejected })
	restartReleaseAcceptedTotal := sumTrialInt(results, func(result trialResult) int { return result.RestartReleaseAccepted })
	restartCapacityReusableTotal := sumTrialInt(results, func(result trialResult) int { return result.RestartCapacityReusable })
	restartSequenceContinuedTotal := sumTrialInt(results, func(result trialResult) int { return result.RestartSequenceContinued })
	finalLiveTotal := sumTrialInt(results, func(result trialResult) int { return result.FinalLiveLeases })
	finalTerminalTotal := sumTrialInt(results, func(result trialResult) int { return result.FinalTerminalLeases })
	leaseIDMaxLength := maxTrialInt(results, func(result trialResult) int { return result.LeaseIDMaxLength })
	leaseIDMaxNumericSuffix := maxTrialInt(results, func(result trialResult) int { return result.LeaseIDMaxNumericSuffix })
	leaseIDsBounded := allTrue(results, func(result trialResult) bool { return result.LeaseIDsBounded })
	leaseIDsUnique := allTrue(results, func(result trialResult) bool { return result.LeaseIDsUnique })
	leaseIDsComplete := allTrue(results, func(result trialResult) bool { return result.LeaseIDsComplete })
	memoryAllocBytesMax := maxTrialMemoryAllocBytes(results)
	openFileDescriptorsMax := maxTrialInt(results, func(result trialResult) int { return result.OpenFileDescriptors })
	fileDescriptorsAvailable := allTrue(results, func(result trialResult) bool { return result.FileDescriptorsAvailable })

	var latencies []time.Duration
	elapsedMillisTotal := 0.0
	for _, result := range results {
		latencies = append(latencies, result.Latencies...)
		elapsedMillisTotal += result.ElapsedMillis
	}
	p50 := percentileMillis(latencies, 0.50)
	p99 := percentileMillis(latencies, 0.99)
	throughput := 0.0
	if elapsedMillisTotal > 0 {
		throughput = float64(operationsTotal) / (elapsedMillisTotal / 1000.0)
	}
	criteria := criteriaPass
	if errorsTotal != 0 || lostCapacityTotal != 0 || duplicateCapacityTotal != 0 || !leaseIDsBounded || !leaseIDsUnique || !leaseIDsComplete {
		criteria = "fail"
	}

	var builder strings.Builder
	fmt.Fprintf(&builder, "runner=experiments/active-load\n")
	fmt.Fprintf(&builder, "evidence_class=%s\n", evidenceClassTimingLoopback)
	fmt.Fprintf(&builder, "claim_grade=false\n")
	fmt.Fprintf(&builder, "seed=%d\n", options.Seed)
	fmt.Fprintf(&builder, "workers=%d\n", options.Workers)
	fmt.Fprintf(&builder, "operations_per_trial=%d\n", options.Operations)
	fmt.Fprintf(&builder, "trials=%d\n", options.Trials)
	fmt.Fprintf(&builder, "cards=%d\n", options.Cards)
	fmt.Fprintf(&builder, "operations_total=%d\n", operationsTotal)
	fmt.Fprintf(&builder, "workload_completed_total=%d\n", completedTotal)
	fmt.Fprintf(&builder, "workload_aborted_total=%d\n", abortedTotal)
	fmt.Fprintf(&builder, "errors_total=%d\n", errorsTotal)
	fmt.Fprintf(&builder, "lost_capacity_total=%d\n", lostCapacityTotal)
	fmt.Fprintf(&builder, "duplicate_capacity_total=%d\n", duplicateCapacityTotal)
	fmt.Fprintf(&builder, "contention_winners_total=%d\n", contentionWinnersTotal)
	fmt.Fprintf(&builder, "contention_conflicts_total=%d\n", contentionConflictsTotal)
	fmt.Fprintf(&builder, "conflicts_total=%d\n", conflictsTotal)
	fmt.Fprintf(&builder, "retries_total=%d\n", retriesTotal)
	fmt.Fprintf(&builder, "compaction_removed_total=%d\n", compactionRemovedTotal)
	fmt.Fprintf(&builder, "leases_before_compaction_total=%d\n", leasesBeforeTotal)
	fmt.Fprintf(&builder, "terminal_before_compaction_total=%d\n", terminalBeforeTotal)
	fmt.Fprintf(&builder, "leases_after_compaction_total=%d\n", leasesAfterTotal)
	fmt.Fprintf(&builder, "live_after_compaction_total=%d\n", liveAfterTotal)
	fmt.Fprintf(&builder, "terminal_after_compaction_total=%d\n", terminalAfterTotal)
	fmt.Fprintf(&builder, "journal_bytes_before_compaction_total=%d\n", journalBytesBeforeTotal)
	fmt.Fprintf(&builder, "journal_bytes_after_compaction_total=%d\n", journalBytesAfterTotal)
	fmt.Fprintf(&builder, "journal_bytes_final_total=%d\n", journalBytesFinalTotal)
	fmt.Fprintf(&builder, "journal_files_total=%d\n", journalFilesTotal)
	fmt.Fprintf(&builder, "temporary_files_total=%d\n", temporaryFilesTotal)
	fmt.Fprintf(&builder, "lease_id_max_length=%d\n", leaseIDMaxLength)
	fmt.Fprintf(&builder, "lease_id_max_numeric_suffix=%d\n", leaseIDMaxNumericSuffix)
	fmt.Fprintf(&builder, "lease_ids_bounded=%t\n", leaseIDsBounded)
	fmt.Fprintf(&builder, "lease_ids_unique=%t\n", leaseIDsUnique)
	fmt.Fprintf(&builder, "lease_ids_complete=%t\n", leaseIDsComplete)
	fmt.Fprintf(&builder, "restart_live_recovered_total=%d\n", restartLiveRecoveredTotal)
	fmt.Fprintf(&builder, "restart_policy_recovered_total=%d\n", restartPolicyRecoveredTotal)
	fmt.Fprintf(&builder, "restart_capacity_rejected_total=%d\n", restartCapacityRejectedTotal)
	fmt.Fprintf(&builder, "restart_release_accepted_total=%d\n", restartReleaseAcceptedTotal)
	fmt.Fprintf(&builder, "restart_capacity_reusable_total=%d\n", restartCapacityReusableTotal)
	fmt.Fprintf(&builder, "restart_sequence_continued_total=%d\n", restartSequenceContinuedTotal)
	fmt.Fprintf(&builder, "final_live_leases_total=%d\n", finalLiveTotal)
	fmt.Fprintf(&builder, "final_terminal_leases_total=%d\n", finalTerminalTotal)
	fmt.Fprintf(&builder, "elapsed_ms_total=%.3f\n", elapsedMillisTotal)
	fmt.Fprintf(&builder, "throughput_operations_per_second=%.3f\n", throughput)
	fmt.Fprintf(&builder, "p50_ms=%.3f\n", p50)
	fmt.Fprintf(&builder, "p99_ms=%.3f\n", p99)
	fmt.Fprintf(&builder, "memory_alloc_bytes_max=%d\n", memoryAllocBytesMax)
	fmt.Fprintf(&builder, "open_file_descriptors_max=%d\n", openFileDescriptorsMax)
	fmt.Fprintf(&builder, "file_descriptors_available=%t\n", fileDescriptorsAvailable)
	fmt.Fprintf(&builder, "no_absolute_latency_threshold=true\n")
	fmt.Fprintf(&builder, "csv_sha256=%s\n", hex.EncodeToString(digest[:]))
	fmt.Fprintf(&builder, "criteria=%s\n", criteria)
	return []byte(builder.String())
}

func formatMillis(value float64) string {
	return strconv.FormatFloat(value, 'f', 3, 64)
}

func sumTrialInt64(results []trialResult, value func(trialResult) int64) int64 {
	var total int64
	for _, result := range results {
		total += value(result)
	}
	return total
}

func maxTrialMemoryAllocBytes(results []trialResult) int64 {
	var maximum int64
	for _, result := range results {
		candidate := int64(result.MemoryAllocBytes)
		if candidate > maximum {
			maximum = candidate
		}
	}
	return maximum
}

func parentDirectory(path string) string {
	return filepath.Dir(path)
}
