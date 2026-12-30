package main

import (
	"fmt"
	"math/rand"
	"strconv"
	"strings"
	"time"
)

const (
	evidenceClassTimingLoopback = "timing_loopback"
	criteriaPass                = "pass"

	defaultWorkers                  = 8
	defaultOperationsPerTrial       = 64
	defaultTrials                   = 2
	defaultCards                    = 4
	defaultSeed               int64 = 20261230

	logicalStartMillis           int64 = 1_000_000
	compactionLiveOffsetMillis   int64 = 10_000
	compactionCutoffOffsetMillis int64 = 5_000
	compactionRetentionMillis    int64 = 1_000

	cardSliceCount              = 1
	cardMemoryMiB         int64 = 1_024
	cardMeasuredFreeMiB         = 1_024
	podSliceCount               = 1
	podMemoryMiB          int64 = 512
	gateMarginMiB         int64 = 128
	telemetryMaxAgeMillis int64 = 1_000

	ownerCallerName     = "owner"
	observerCallerName  = "observer"
	readerCallerName    = "reader"
	ownerCallerToken    = "load-owner"
	observerCallerToken = "load-observer"
	readerCallerToken   = "load-reader"
)

type experimentOptions struct {
	Workers    int
	Operations int
	Trials     int
	Seed       int64
	Cards      int
}

func (o experimentOptions) validate() error {
	if o.Workers < 1 || o.Workers > 1_024 {
		return fmt.Errorf("workers must be between 1 and 1024")
	}
	if o.Operations < 1 || o.Operations > 1_000_000 {
		return fmt.Errorf("operations must be between 1 and 1000000")
	}
	if o.Trials < 1 || o.Trials > 1_000 {
		return fmt.Errorf("trials must be between 1 and 1000")
	}
	if o.Cards < 1 || o.Cards > 1_024 {
		return fmt.Errorf("cards must be between 1 and 1024")
	}
	if o.Seed < 0 {
		return fmt.Errorf("seed must be >= 0")
	}
	return nil
}

type trialResult struct {
	Trial      int
	Seed       int64
	Workers    int
	Operations int
	Cards      int

	ContentionWinners   int
	ContentionConflicts int
	WorkloadCompleted   int
	WorkloadAborted     int
	Conflicts           int
	Retries             int
	Errors              int
	LostCapacity        int
	DuplicateCapacity   int

	CompactionRemoved            int
	ExpectedCompactionRemoved    int
	LeasesBeforeCompaction       int
	TerminalBeforeCompaction     int
	LeasesAfterCompaction        int
	LiveAfterCompaction          int
	TerminalAfterCompaction      int
	JournalBytesBeforeCompaction int64
	JournalBytesAfterCompaction  int64
	JournalBytesFinal            int64
	JournalFiles                 int
	TemporaryFiles               int

	LeaseIDMaxLength        int
	LeaseIDMaxNumericSuffix int
	LeaseIDsBounded         bool
	LeaseIDsUnique          bool
	LeaseIDsComplete        bool

	RestartLiveRecovered     int
	RestartPolicyRecovered   int
	RestartCapacityRejected  int
	RestartReleaseAccepted   int
	RestartCapacityReusable  int
	RestartSequenceContinued int
	FinalLiveLeases          int
	FinalTerminalLeases      int

	ElapsedMillis                 float64
	ThroughputOperationsPerSecond float64
	P50Millis                     float64
	P99Millis                     float64
	MemoryAllocBytes              uint64
	OpenFileDescriptors           int
	FileDescriptorsAvailable      bool

	Latencies []time.Duration
}

func (r trialResult) structuralSignature() string {
	parts := []string{
		fmt.Sprintf("trial=%d", r.Trial),
		fmt.Sprintf("seed=%d", r.Seed),
		fmt.Sprintf("workers=%d", r.Workers),
		fmt.Sprintf("operations=%d", r.Operations),
		fmt.Sprintf("cards=%d", r.Cards),
		fmt.Sprintf("contention_winners=%d", r.ContentionWinners),
		fmt.Sprintf("contention_conflicts=%d", r.ContentionConflicts),
		fmt.Sprintf("workload_completed=%d", r.WorkloadCompleted),
		fmt.Sprintf("workload_aborted=%d", r.WorkloadAborted),
		fmt.Sprintf("errors=%d", r.Errors),
		fmt.Sprintf("lost_capacity=%d", r.LostCapacity),
		fmt.Sprintf("duplicate_capacity=%d", r.DuplicateCapacity),
		fmt.Sprintf("compaction_removed=%d", r.CompactionRemoved),
		fmt.Sprintf("leases_before_compaction=%d", r.LeasesBeforeCompaction),
		fmt.Sprintf("terminal_before_compaction=%d", r.TerminalBeforeCompaction),
		fmt.Sprintf("leases_after_compaction=%d", r.LeasesAfterCompaction),
		fmt.Sprintf("live_after_compaction=%d", r.LiveAfterCompaction),
		fmt.Sprintf("terminal_after_compaction=%d", r.TerminalAfterCompaction),
		fmt.Sprintf("temporary_files=%d", r.TemporaryFiles),
		fmt.Sprintf("lease_id_max_length=%d", r.LeaseIDMaxLength),
		fmt.Sprintf("lease_id_max_numeric_suffix=%d", r.LeaseIDMaxNumericSuffix),
		fmt.Sprintf("lease_ids_bounded=%t", r.LeaseIDsBounded),
		fmt.Sprintf("lease_ids_unique=%t", r.LeaseIDsUnique),
		fmt.Sprintf("lease_ids_complete=%t", r.LeaseIDsComplete),
		fmt.Sprintf("restart_live_recovered=%d", r.RestartLiveRecovered),
		fmt.Sprintf("restart_policy_recovered=%d", r.RestartPolicyRecovered),
		fmt.Sprintf("restart_capacity_rejected=%d", r.RestartCapacityRejected),
		fmt.Sprintf("restart_release_accepted=%d", r.RestartReleaseAccepted),
		fmt.Sprintf("restart_capacity_reusable=%d", r.RestartCapacityReusable),
		fmt.Sprintf("restart_sequence_continued=%d", r.RestartSequenceContinued),
		fmt.Sprintf("final_live_leases=%d", r.FinalLiveLeases),
		fmt.Sprintf("final_terminal_leases=%d", r.FinalTerminalLeases),
	}
	return strings.Join(parts, "|")
}

type lifecycleTask struct {
	CardID  string
	Aborted bool
}

func buildLifecycleTasks(options experimentOptions, trial int) []lifecycleTask {
	generator := rand.New(rand.NewSource(options.Seed + int64(trial)*1_000_003))
	tasks := make([]lifecycleTask, options.Operations)
	abortCount := 0
	for index := range tasks {
		cardIndex := generator.Intn(options.Cards)
		aborted := generator.Intn(4) == 0
		if aborted {
			abortCount++
		}
		tasks[index] = lifecycleTask{
			CardID:  fmt.Sprintf("card-%d", cardIndex),
			Aborted: aborted,
		}
	}
	if len(tasks) >= 2 {
		if abortCount == 0 {
			tasks[generator.Intn(len(tasks))].Aborted = true
		} else if abortCount == len(tasks) {
			tasks[generator.Intn(len(tasks))].Aborted = false
		}
	}
	return tasks
}

func runExperiment(options experimentOptions) ([]trialResult, error) {
	if err := options.validate(); err != nil {
		return nil, fmt.Errorf("active-load: %w", err)
	}
	results := make([]trialResult, 0, options.Trials)
	for trial := 1; trial <= options.Trials; trial++ {
		result, err := runTrial(options, trial)
		if err != nil {
			return nil, fmt.Errorf("trial %d: %w", trial, err)
		}
		results = append(results, result)
	}
	return results, nil
}

func sumTrialInt(results []trialResult, value func(trialResult) int) int {
	total := 0
	for _, result := range results {
		total += value(result)
	}
	return total
}

func allTrue(results []trialResult, value func(trialResult) bool) bool {
	for _, result := range results {
		if !value(result) {
			return false
		}
	}
	return true
}

func maxTrialInt(results []trialResult, value func(trialResult) int) int {
	maximum := 0
	for _, result := range results {
		if candidate := value(result); candidate > maximum {
			maximum = candidate
		}
	}
	return maximum
}

func leaseIDNumber(id string) (int, bool) {
	const prefix = "lease-"
	if !strings.HasPrefix(id, prefix) {
		return 0, false
	}
	suffix := strings.TrimPrefix(id, prefix)
	if suffix == "" {
		return 0, false
	}
	for _, character := range suffix {
		if character < '0' || character > '9' {
			return 0, false
		}
	}
	value, err := strconv.Atoi(suffix)
	if err != nil || value < 1 {
		return 0, false
	}
	return value, true
}
