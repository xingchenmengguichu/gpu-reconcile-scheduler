package main

import (
	"bytes"
	"encoding/csv"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func shortLoadOptions() experimentOptions {
	return experimentOptions{
		Workers:    4,
		Operations: 12,
		Trials:     1,
		Seed:       defaultSeed,
		Cards:      2,
	}
}

func TestActiveLoadShortRunStructuralInvariants(t *testing.T) {
	options := shortLoadOptions()
	firstResults, err := runExperiment(options)
	if err != nil {
		t.Fatalf("first run: %v", err)
	}
	secondResults, err := runExperiment(options)
	if err != nil {
		t.Fatalf("second run: %v", err)
	}
	if len(firstResults) != options.Trials || len(secondResults) != options.Trials {
		t.Fatalf("trial counts = %d/%d, want %d", len(firstResults), len(secondResults), options.Trials)
	}
	for index := range firstResults {
		first := firstResults[index]
		second := secondResults[index]
		if first.structuralSignature() != second.structuralSignature() {
			t.Fatalf("trial %d structural metrics differ:\nfirst:  %s\nsecond: %s", first.Trial, first.structuralSignature(), second.structuralSignature())
		}
		if first.Errors != 0 || first.LostCapacity != 0 || first.DuplicateCapacity != 0 {
			t.Fatalf("trial %d errors=%d lost=%d duplicate=%d", first.Trial, first.Errors, first.LostCapacity, first.DuplicateCapacity)
		}
		if first.WorkloadCompleted+first.WorkloadAborted != options.Operations {
			t.Fatalf("trial %d workload outcomes=%d, want %d", first.Trial, first.WorkloadCompleted+first.WorkloadAborted, options.Operations)
		}
		if first.WorkloadCompleted == 0 || first.WorkloadAborted == 0 {
			t.Fatalf("trial %d completed=%d aborted=%d, want both outcomes exercised", first.Trial, first.WorkloadCompleted, first.WorkloadAborted)
		}
		if first.ContentionWinners != 1 || first.ContentionConflicts != options.Workers-1 {
			t.Fatalf("trial %d contention winners=%d conflicts=%d", first.Trial, first.ContentionWinners, first.ContentionConflicts)
		}
		if first.CompactionRemoved != first.ExpectedCompactionRemoved || first.CompactionRemoved != options.Operations+1 {
			t.Fatalf("trial %d compaction removed=%d want=%d", first.Trial, first.CompactionRemoved, first.ExpectedCompactionRemoved)
		}
		if first.LeasesAfterCompaction != 1 || first.LiveAfterCompaction != 1 || first.TerminalAfterCompaction != 0 {
			t.Fatalf("trial %d post-compaction leases=%d live=%d terminal=%d", first.Trial, first.LeasesAfterCompaction, first.LiveAfterCompaction, first.TerminalAfterCompaction)
		}
		if first.JournalBytesAfterCompaction >= first.JournalBytesBeforeCompaction {
			t.Fatalf("trial %d journal bytes before=%d after=%d, want shrink", first.Trial, first.JournalBytesBeforeCompaction, first.JournalBytesAfterCompaction)
		}
		if first.JournalFiles != 2 || first.TemporaryFiles != 0 {
			t.Fatalf("trial %d journal files=%d temporary=%d, want 2 and 0", first.Trial, first.JournalFiles, first.TemporaryFiles)
		}
		if !first.LeaseIDsBounded || !first.LeaseIDsUnique || !first.LeaseIDsComplete {
			t.Fatalf("trial %d lease id checks bounded=%t unique=%t complete=%t", first.Trial, first.LeaseIDsBounded, first.LeaseIDsUnique, first.LeaseIDsComplete)
		}
		expectedLeaseIDLengthLimit := len("lease-") + len(strconv.Itoa(options.Operations+3))
		if first.LeaseIDMaxNumericSuffix != options.Operations+3 || first.LeaseIDMaxLength != expectedLeaseIDLengthLimit {
			t.Fatalf("trial %d lease id max suffix=%d max length=%d, want %d and %d", first.Trial, first.LeaseIDMaxNumericSuffix, first.LeaseIDMaxLength, options.Operations+3, expectedLeaseIDLengthLimit)
		}
		if first.RestartLiveRecovered != 1 || first.RestartPolicyRecovered != 1 || first.RestartCapacityRejected != 1 || first.RestartReleaseAccepted != 1 || first.RestartCapacityReusable != 1 || first.RestartSequenceContinued != 1 {
			t.Fatalf("trial %d restart checks recovered=%d policy=%d rejected=%d release=%d reusable=%d sequence=%d",
				first.Trial, first.RestartLiveRecovered, first.RestartPolicyRecovered, first.RestartCapacityRejected,
				first.RestartReleaseAccepted, first.RestartCapacityReusable, first.RestartSequenceContinued)
		}
		if first.FinalLiveLeases != 0 || first.FinalTerminalLeases != 2 {
			t.Fatalf("trial %d final leases live=%d terminal=%d", first.Trial, first.FinalLiveLeases, first.FinalTerminalLeases)
		}
		if len(first.Latencies) == 0 || first.ElapsedMillis <= 0 || first.ThroughputOperationsPerSecond <= 0 {
			t.Fatalf("trial %d latency samples=%d elapsed=%f throughput=%f", first.Trial, len(first.Latencies), first.ElapsedMillis, first.ThroughputOperationsPerSecond)
		}
		if first.P50Millis < 0 || first.P99Millis < first.P50Millis {
			t.Fatalf("trial %d p50=%f p99=%f", first.Trial, first.P50Millis, first.P99Millis)
		}
		if first.MemoryAllocBytes == 0 {
			t.Fatalf("trial %d memory_alloc_bytes is zero", first.Trial)
		}
		if first.FileDescriptorsAvailable && first.OpenFileDescriptors <= 0 {
			t.Fatalf("trial %d open file descriptors = %d while available", first.Trial, first.OpenFileDescriptors)
		}
	}
}

func TestActiveLoadRepeatedDeterminism(t *testing.T) {
	options := experimentOptions{Workers: 3, Operations: 6, Trials: 1, Seed: 77, Cards: 2}
	var baseline []string
	for attempt := 0; attempt < 2; attempt++ {
		results, err := runExperiment(options)
		if err != nil {
			t.Fatalf("attempt %d: %v", attempt, err)
		}
		signatures := make([]string, 0, len(results))
		for _, result := range results {
			signatures = append(signatures, result.structuralSignature())
		}
		if attempt == 0 {
			baseline = signatures
			continue
		}
		if strings.Join(signatures, "\n") != strings.Join(baseline, "\n") {
			t.Fatalf("attempt %d structural metrics differ\nwant: %s\ngot:  %s", attempt, strings.Join(baseline, "\n"), strings.Join(signatures, "\n"))
		}
	}
}

func TestActiveLoadOptionsValidation(t *testing.T) {
	cases := []experimentOptions{
		{Workers: 0, Operations: 1, Trials: 1, Seed: 1, Cards: 1},
		{Workers: 1, Operations: 0, Trials: 1, Seed: 1, Cards: 1},
		{Workers: 1, Operations: 1, Trials: 0, Seed: 1, Cards: 1},
		{Workers: 1, Operations: 1, Trials: 1, Seed: -1, Cards: 1},
		{Workers: 1, Operations: 1, Trials: 1, Seed: 1, Cards: 0},
	}
	for _, options := range cases {
		if _, err := runExperiment(options); err == nil {
			t.Fatalf("options %+v were accepted", options)
		}
	}
}

func TestActiveLoadArtifactsAndBoundary(t *testing.T) {
	options := experimentOptions{Workers: 3, Operations: 6, Trials: 1, Seed: 99, Cards: 2}
	results, err := runExperiment(options)
	if err != nil {
		t.Fatal(err)
	}
	csvData, err := renderCSV(results)
	if err != nil {
		t.Fatal(err)
	}
	summary := string(renderSummary(options, results, csvData))
	for _, want := range []string{
		"runner=experiments/active-load\n",
		"evidence_class=timing_loopback\n",
		"claim_grade=false\n",
		"seed=99\n",
		"workers=3\n",
		"operations_per_trial=6\n",
		"trials=1\n",
		"cards=2\n",
		"errors_total=0\n",
		"lost_capacity_total=0\n",
		"duplicate_capacity_total=0\n",
		"no_absolute_latency_threshold=true\n",
		"criteria=pass\n",
	} {
		if !strings.Contains(summary, want) {
			t.Fatalf("summary missing %q:\n%s", want, summary)
		}
	}
	for _, field := range []string{"p50_ms=", "p99_ms=", "throughput_operations_per_second=", "journal_bytes_before_compaction_total=", "journal_bytes_after_compaction_total=", "csv_sha256="} {
		if !strings.Contains(summary, field) {
			t.Fatalf("summary missing %q", field)
		}
	}
	records, err := csv.NewReader(bytes.NewReader(csvData)).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != len(results)+1 {
		t.Fatalf("CSV records = %d, want %d", len(records), len(results)+1)
	}
	if len(records[0]) != len(resultHeader) {
		t.Fatalf("CSV columns = %d, want %d", len(records[0]), len(resultHeader))
	}
	for index, name := range resultHeader {
		if records[0][index] != name {
			t.Fatalf("header column %d = %q, want %q", index, records[0][index], name)
		}
	}
	for rowIndex, record := range records[1:] {
		if len(record) != len(resultHeader) {
			t.Fatalf("row %d columns = %d, want %d", rowIndex+1, len(record), len(resultHeader))
		}
		if record[len(record)-1] != criteriaPass {
			t.Fatalf("row %d criteria = %q", rowIndex+1, record[len(record)-1])
		}
	}

	directory := t.TempDir()
	csvPath := filepath.Join(directory, "nested", "active-load.csv")
	summaryPath := filepath.Join(directory, "nested", "summary.txt")
	if err := writeOutput(csvPath, csvData); err != nil {
		t.Fatal(err)
	}
	if err := writeOutput(summaryPath, []byte(summary)); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string][]byte{csvPath: csvData, summaryPath: []byte(summary)} {
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("%s bytes differ", path)
		}
	}
}

func TestPercentileMillis(t *testing.T) {
	latencies := []time.Duration{1 * time.Millisecond, 2 * time.Millisecond, 100 * time.Millisecond}
	if got := percentileMillis(latencies, 0.50); got != 2 {
		t.Fatalf("p50 = %f, want 2", got)
	}
	if got := percentileMillis(latencies, 0.99); got != 100 {
		t.Fatalf("p99 = %f, want 100", got)
	}
	if got := percentileMillis(nil, 0.50); got != 0 {
		t.Fatalf("empty p50 = %f, want 0", got)
	}
}
