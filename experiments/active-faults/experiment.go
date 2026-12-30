package main

const (
	evidenceClassDeterministicFault       = "deterministic_fault"
	experimentSeed                  int64 = 20261230

	scenarioReadOnlyJournalDirectory    = "readonly_journal_directory"
	scenarioTruncatedCorruptJournalTail = "truncated_corrupt_journal_tail"
	scenarioWriterLockBusy              = "writer_lock_busy"
	scenarioClockRollback               = "clock_rollback"
	scenarioBackupRestore               = "backup_restore"
	scenarioCompaction                  = "compaction"
	scenarioRestartRecovery             = "restart_recovery"
)

type metricRow struct {
	Scenario      string
	Case          string
	EvidenceClass string
	Metric        string
	Observed      int64
	Expected      int64
	Pass          bool
}

type scenarioRunner struct {
	Name string
	Run  func() ([]metricRow, error)
}

func scenarioRunners() []scenarioRunner {
	return []scenarioRunner{
		{Name: scenarioReadOnlyJournalDirectory, Run: runReadOnlyJournalDirectoryScenario},
		{Name: scenarioTruncatedCorruptJournalTail, Run: runTruncatedCorruptJournalTailScenario},
		{Name: scenarioWriterLockBusy, Run: runWriterLockBusyScenario},
		{Name: scenarioClockRollback, Run: runClockRollbackScenario},
		{Name: scenarioBackupRestore, Run: runBackupRestoreScenario},
		{Name: scenarioCompaction, Run: runCompactionScenario},
		{Name: scenarioRestartRecovery, Run: runRestartRecoveryScenario},
	}
}

func runExperiment() ([]metricRow, error) {
	rows := make([]metricRow, 0)
	for _, runner := range scenarioRunners() {
		scenarioRows, err := runner.Run()
		if err != nil {
			return nil, err
		}
		rows = append(rows, scenarioRows...)
	}
	return rows, nil
}

func addMetric(rows *[]metricRow, scenario, caseName, metric string, observed, expected int64) {
	*rows = append(*rows, metricRow{
		Scenario:      scenario,
		Case:          caseName,
		EvidenceClass: evidenceClassDeterministicFault,
		Metric:        metric,
		Observed:      observed,
		Expected:      expected,
		Pass:          observed == expected,
	})
}

func addBooleanMetric(rows *[]metricRow, scenario, caseName, metric string, observed bool) {
	addMetric(rows, scenario, caseName, metric, booleanValue(observed), 1)
}

func booleanValue(value bool) int64 {
	if value {
		return 1
	}
	return 0
}

func failedCheckCount(rows []metricRow) int {
	failed := 0
	for _, row := range rows {
		if !row.Pass {
			failed++
		}
	}
	return failed
}
