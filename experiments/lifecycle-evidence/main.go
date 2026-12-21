// Command lifecycle-evidence runs the pre-registered deterministic experiment
// over the evidence-gated lifecycle APIs. It exercises production admission
// HTTP, lease store/manager, executor, and two-phase eviction paths with a fake
// clock and synthetic observations, and writes a deterministic CSV.
package main

import (
	"encoding/csv"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
)

const (
	logicalClockStepMillis int64 = 1000
	cardSlices                   = 4
	cardMemoryMiB          int64 = 4096
)

const (
	armLegacy        = "legacy"
	armEvidenceGated = "evidence_gated"
	armTwoPhaseEvict = "two_phase_evict"
)

const (
	expectedPendingUnchanged = 4
	expectedDefaultParity    = 4
	minimumStrictRejections  = 25

	expectedRestartLegacy        = 3
	expectedRestartEvidenceGated = 5
	expectedRestartTwoPhase      = 9
)

type profile struct {
	Name               string
	CardCount          int
	PodCount           int
	ArrivalTicks       int
	HorizonTicks       int
	EvidenceDelayTicks int
	LateExtraTicks     int
}

var profiles = []profile{
	{Name: "prompt", CardCount: 2, PodCount: 10, ArrivalTicks: 8, HorizonTicks: 20, EvidenceDelayTicks: 1, LateExtraTicks: 2},
	{Name: "delayed", CardCount: 2, PodCount: 12, ArrivalTicks: 8, HorizonTicks: 22, EvidenceDelayTicks: 2, LateExtraTicks: 2},
	{Name: "lossy", CardCount: 2, PodCount: 14, ArrivalTicks: 10, HorizonTicks: 24, EvidenceDelayTicks: 4, LateExtraTicks: 2},
}

var armNames = []string{armLegacy, armEvidenceGated, armTwoPhaseEvict}

var seedList = []int64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20}

type rawRow struct {
	Profile                 string
	Seed                    int64
	Arm                     string
	PrematureRelease        int
	DuplicateRebind         int
	RejectedMissingEvidence int
	PendingUnchanged        int
	CapacityHeldTicks       int
	EvidenceDelayTicks      int
	WaitTicks               int
	Completed               int
	RestartFailClosed       int
	DefaultParity           int
}

var csvHeader = []string{
	"profile", "seed", "arm",
	"premature_release_violations", "duplicate_rebind_violations",
	"rejected_missing_evidence", "pending_unchanged",
	"capacity_held_ticks", "evidence_delay_ticks", "wait_ticks",
	"completed", "restart_fail_closed", "default_parity",
}

type hypothesisVerdict struct {
	Name      string
	Supported bool
}

func main() {
	outPath := flag.String("out", "experiments/lifecycle-evidence/data/lifecycle-evidence.csv", "CSV output path")
	flag.Parse()

	rows, err := runExperiment()
	if err != nil {
		fmt.Fprintf(os.Stderr, "lifecycle-evidence: %v\n", err)
		os.Exit(1)
	}
	if err := writeCSV(*outPath, rows); err != nil {
		fmt.Fprintf(os.Stderr, "lifecycle-evidence: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("wrote %d rows to %s\n", len(rows), *outPath)
}

func runExperiment() ([]rawRow, error) {
	rows := make([]rawRow, 0, len(profiles)*len(seedList)*len(armNames))
	for _, profile := range profiles {
		for _, seed := range seedList {
			for _, arm := range armNames {
				row, err := runCell(profile, seed, arm)
				if err != nil {
					return nil, fmt.Errorf("%s/%d/%s: %w", profile.Name, seed, arm, err)
				}
				rows = append(rows, row)
			}
		}
	}
	return rows, nil
}

func strictArm(arm string) bool {
	return arm == armEvidenceGated || arm == armTwoPhaseEvict
}

func evaluateHypotheses(rows []rawRow) []hypothesisVerdict {
	h1StrictZero := true
	legacyPremature := 0
	legacyDuplicate := 0

	evidenceRejections := true
	pendingOK := true
	legacyNoRejections := true

	twoPhaseOrdering := true
	restartCountsOK := true

	for _, row := range rows {
		if row.PendingUnchanged != expectedPendingUnchanged {
			pendingOK = false
		}
		if row.Arm == armLegacy {
			legacyPremature += row.PrematureRelease
			legacyDuplicate += row.DuplicateRebind
			if row.RejectedMissingEvidence != 0 {
				legacyNoRejections = false
			}
			if row.RestartFailClosed != expectedRestartLegacy {
				restartCountsOK = false
			}
			continue
		}
		if row.PrematureRelease != 0 || row.DuplicateRebind != 0 {
			h1StrictZero = false
		}
		if row.RejectedMissingEvidence < minimumStrictRejections || row.CapacityHeldTicks <= 0 {
			evidenceRejections = false
		}
		if row.Arm == armEvidenceGated {
			if row.RestartFailClosed != expectedRestartEvidenceGated {
				restartCountsOK = false
			}
			continue
		}
		if row.Arm == armTwoPhaseEvict {
			if row.RestartFailClosed != expectedRestartTwoPhase {
				restartCountsOK = false
			}
			if row.PrematureRelease != 0 || row.DuplicateRebind != 0 ||
				row.RestartFailClosed != expectedRestartTwoPhase ||
				row.CapacityHeldTicks <= 0 || row.EvidenceDelayTicks <= 0 || row.WaitTicks <= 0 {
				twoPhaseOrdering = false
			}
		}
	}
	h1 := h1StrictZero && legacyPremature > 0 && legacyDuplicate > 0
	h2 := evidenceRejections && pendingOK && legacyNoRejections
	h3 := twoPhaseOrdering && restartCountsOK

	costOK := true
	for _, profile := range profiles {
		for _, strict := range []string{armEvidenceGated, armTwoPhaseEvict} {
			if sumMetric(rows, profile.Name, strict, func(row rawRow) int { return row.CapacityHeldTicks }) <=
				sumMetric(rows, profile.Name, armLegacy, func(row rawRow) int { return row.CapacityHeldTicks }) {
				costOK = false
			}
			if sumMetric(rows, profile.Name, strict, func(row rawRow) int { return row.EvidenceDelayTicks }) <=
				sumMetric(rows, profile.Name, armLegacy, func(row rawRow) int { return row.EvidenceDelayTicks }) {
				costOK = false
			}
			if sumMetric(rows, profile.Name, strict, func(row rawRow) int { return row.WaitTicks }) <=
				sumMetric(rows, profile.Name, armLegacy, func(row rawRow) int { return row.WaitTicks }) {
				costOK = false
			}
			if sumMetric(rows, profile.Name, strict, func(row rawRow) int { return row.Completed }) >=
				sumMetric(rows, profile.Name, armLegacy, func(row rawRow) int { return row.Completed }) {
				costOK = false
			}
		}
	}

	parityOK := true
	for _, row := range rows {
		if row.DefaultParity != expectedDefaultParity {
			parityOK = false
		}
	}
	h5 := parityOK && len(rows) == len(profiles)*len(seedList)*len(armNames)

	return []hypothesisVerdict{
		{Name: "H1", Supported: h1},
		{Name: "H2", Supported: h2},
		{Name: "H3", Supported: h3},
		{Name: "H4", Supported: costOK},
		{Name: "H5", Supported: h5},
	}
}

func sumMetric(rows []rawRow, profileName, arm string, value func(rawRow) int) int {
	total := 0
	for _, row := range rows {
		if row.Profile == profileName && row.Arm == arm {
			total += value(row)
		}
	}
	return total
}

func profileByName(name string) (profile, bool) {
	for _, candidate := range profiles {
		if candidate.Name == name {
			return candidate, true
		}
	}
	return profile{}, false
}

func writeCSV(path string, rows []rawRow) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	defer file.Close()
	writer := csv.NewWriter(file)
	if err := writer.Write(csvHeader); err != nil {
		return err
	}
	for _, row := range rows {
		record := []string{
			row.Profile,
			strconv.FormatInt(row.Seed, 10),
			row.Arm,
			strconv.Itoa(row.PrematureRelease),
			strconv.Itoa(row.DuplicateRebind),
			strconv.Itoa(row.RejectedMissingEvidence),
			strconv.Itoa(row.PendingUnchanged),
			strconv.Itoa(row.CapacityHeldTicks),
			strconv.Itoa(row.EvidenceDelayTicks),
			strconv.Itoa(row.WaitTicks),
			strconv.Itoa(row.Completed),
			strconv.Itoa(row.RestartFailClosed),
			strconv.Itoa(row.DefaultParity),
		}
		if err := writer.Write(record); err != nil {
			return err
		}
	}
	writer.Flush()
	return writer.Error()
}
