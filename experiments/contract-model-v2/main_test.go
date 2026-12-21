package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

const frozenCSVSHA256 = "8954a71c66a6a584ec0af7190770e3ee59d2ebb4a83fdb4826bebff5638afd21"

type pinnedRow struct {
	model                      string
	arm                        string
	reachableStates            int
	transitions                int
	maxDepth                   int
	c1UnsafeAdmit              int
	c1TrueShortfall            int
	c1StaleMeasured            int
	c1StaleDeclared            int
	c1MeasuredShortfall        int
	c2NonReinterpretation      int
	c2TerminalResurrection     int
	c2AuthorityOverlap         int
	c2StaleGeneration          int
	c2IdentityReinterpretation int
	c3PrematureRelease         int
	c5WindowViolation          int
	progressDeadlock           int
	progressFailClosed         int
	totalViolations            int
	verdict                    string
}

var pinnedRows = []pinnedRow{
	{
		model: "safety_gate", arm: "contract",
		reachableStates: 313, transitions: 21630, maxDepth: 4,
		c1UnsafeAdmit: 0, c1TrueShortfall: 0, c1StaleMeasured: 0, c1StaleDeclared: 0, c1MeasuredShortfall: 0,
		c2NonReinterpretation: 0, c2TerminalResurrection: 0, c2AuthorityOverlap: 0, c2StaleGeneration: 0, c2IdentityReinterpretation: 0,
		c3PrematureRelease: 0, c5WindowViolation: 0, progressDeadlock: 0, progressFailClosed: 0, totalViolations: 0,
		verdict: "pass",
	},
	{
		model: "safety_gate", arm: "mutant_ignore_age",
		reachableStates: 363, transitions: 21680, maxDepth: 4,
		c1UnsafeAdmit: 50, c1TrueShortfall: 14, c1StaleMeasured: 50, c1StaleDeclared: 0, c1MeasuredShortfall: 0,
		c2NonReinterpretation: 0, c2TerminalResurrection: 0, c2AuthorityOverlap: 0, c2StaleGeneration: 0, c2IdentityReinterpretation: 0,
		c3PrematureRelease: 0, c5WindowViolation: 0, progressDeadlock: 0, progressFailClosed: 0, totalViolations: 50,
		verdict: "violation_detected",
	},
	{
		model: "safety_gate", arm: "mutant_ignore_declared_age",
		reachableStates: 333, transitions: 21650, maxDepth: 4,
		c1UnsafeAdmit: 20, c1TrueShortfall: 0, c1StaleMeasured: 0, c1StaleDeclared: 20, c1MeasuredShortfall: 0,
		c2NonReinterpretation: 0, c2TerminalResurrection: 0, c2AuthorityOverlap: 0, c2StaleGeneration: 0, c2IdentityReinterpretation: 0,
		c3PrematureRelease: 0, c5WindowViolation: 0, progressDeadlock: 0, progressFailClosed: 0, totalViolations: 20,
		verdict: "violation_detected",
	},
	{
		model: "safety_window", arm: "contract",
		reachableStates: 92, transitions: 134, maxDepth: 12,
		c1UnsafeAdmit: 0, c1TrueShortfall: 0, c1StaleMeasured: 0, c1StaleDeclared: 0, c1MeasuredShortfall: 0,
		c2NonReinterpretation: 0, c2TerminalResurrection: 0, c2AuthorityOverlap: 0, c2StaleGeneration: 0, c2IdentityReinterpretation: 0,
		c3PrematureRelease: 0, c5WindowViolation: 0, progressDeadlock: 0, progressFailClosed: 0, totalViolations: 0,
		verdict: "pass",
	},
	{
		model: "safety_window", arm: "mutant_ignore_hold",
		reachableStates: 310, transitions: 626, maxDepth: 12,
		c1UnsafeAdmit: 0, c1TrueShortfall: 0, c1StaleMeasured: 0, c1StaleDeclared: 0, c1MeasuredShortfall: 0,
		c2NonReinterpretation: 0, c2TerminalResurrection: 0, c2AuthorityOverlap: 0, c2StaleGeneration: 0, c2IdentityReinterpretation: 0,
		c3PrematureRelease: 0, c5WindowViolation: 10, progressDeadlock: 0, progressFailClosed: 0, totalViolations: 10,
		verdict: "violation_detected",
	},
	{
		model: "safety_window", arm: "mutant_free_at_planned_end",
		reachableStates: 106, transitions: 166, maxDepth: 12,
		c1UnsafeAdmit: 0, c1TrueShortfall: 0, c1StaleMeasured: 0, c1StaleDeclared: 0, c1MeasuredShortfall: 0,
		c2NonReinterpretation: 0, c2TerminalResurrection: 0, c2AuthorityOverlap: 0, c2StaleGeneration: 0, c2IdentityReinterpretation: 0,
		c3PrematureRelease: 0, c5WindowViolation: 14, progressDeadlock: 0, progressFailClosed: 0, totalViolations: 14,
		verdict: "violation_detected",
	},
	{
		model: "safety_window", arm: "mutant_ignore_hard_end_evidence",
		reachableStates: 98, transitions: 148, maxDepth: 12,
		c1UnsafeAdmit: 0, c1TrueShortfall: 0, c1StaleMeasured: 0, c1StaleDeclared: 0, c1MeasuredShortfall: 0,
		c2NonReinterpretation: 0, c2TerminalResurrection: 0, c2AuthorityOverlap: 0, c2StaleGeneration: 0, c2IdentityReinterpretation: 0,
		c3PrematureRelease: 0, c5WindowViolation: 6, progressDeadlock: 0, progressFailClosed: 0, totalViolations: 6,
		verdict: "violation_detected",
	},
	{
		model: "safety_evidence", arm: "contract",
		reachableStates: 56, transitions: 96, maxDepth: 6,
		c1UnsafeAdmit: 0, c1TrueShortfall: 0, c1StaleMeasured: 0, c1StaleDeclared: 0, c1MeasuredShortfall: 0,
		c2NonReinterpretation: 0, c2TerminalResurrection: 0, c2AuthorityOverlap: 0, c2StaleGeneration: 0, c2IdentityReinterpretation: 0,
		c3PrematureRelease: 0, c5WindowViolation: 0, progressDeadlock: 0, progressFailClosed: 0, totalViolations: 0,
		verdict: "pass",
	},
	{
		model: "safety_evidence", arm: "mutant_release_without_unprepare",
		reachableStates: 56, transitions: 168, maxDepth: 6,
		c1UnsafeAdmit: 0, c1TrueShortfall: 0, c1StaleMeasured: 0, c1StaleDeclared: 0, c1MeasuredShortfall: 0,
		c2NonReinterpretation: 0, c2TerminalResurrection: 0, c2AuthorityOverlap: 0, c2StaleGeneration: 0, c2IdentityReinterpretation: 0,
		c3PrematureRelease: 72, c5WindowViolation: 0, progressDeadlock: 0, progressFailClosed: 0, totalViolations: 72,
		verdict: "violation_detected",
	},
	{
		model: "safety_recovery", arm: "contract",
		reachableStates: 138, transitions: 342, maxDepth: 8,
		c1UnsafeAdmit: 0, c1TrueShortfall: 0, c1StaleMeasured: 0, c1StaleDeclared: 0, c1MeasuredShortfall: 0,
		c2NonReinterpretation: 0, c2TerminalResurrection: 0, c2AuthorityOverlap: 0, c2StaleGeneration: 0, c2IdentityReinterpretation: 0,
		c3PrematureRelease: 0, c5WindowViolation: 0, progressDeadlock: 0, progressFailClosed: 0, totalViolations: 0,
		verdict: "pass",
	},
	{
		model: "safety_recovery", arm: "mutant_resurrect_terminal_on_restore",
		reachableStates: 210, transitions: 546, maxDepth: 8,
		c1UnsafeAdmit: 0, c1TrueShortfall: 0, c1StaleMeasured: 0, c1StaleDeclared: 0, c1MeasuredShortfall: 0,
		c2NonReinterpretation: 48, c2TerminalResurrection: 48, c2AuthorityOverlap: 0, c2StaleGeneration: 0, c2IdentityReinterpretation: 0,
		c3PrematureRelease: 0, c5WindowViolation: 0, progressDeadlock: 0, progressFailClosed: 0, totalViolations: 48,
		verdict: "violation_detected",
	},
	{
		model: "safety_recovery", arm: "mutant_ignore_replay_identity",
		reachableStates: 138, transitions: 422, maxDepth: 8,
		c1UnsafeAdmit: 0, c1TrueShortfall: 0, c1StaleMeasured: 0, c1StaleDeclared: 0, c1MeasuredShortfall: 0,
		c2NonReinterpretation: 80, c2TerminalResurrection: 0, c2AuthorityOverlap: 0, c2StaleGeneration: 0, c2IdentityReinterpretation: 80,
		c3PrematureRelease: 0, c5WindowViolation: 0, progressDeadlock: 0, progressFailClosed: 0, totalViolations: 80,
		verdict: "violation_detected",
	},
	{
		model: "safety_device", arm: "contract",
		reachableStates: 204, transitions: 1012, maxDepth: 5,
		c1UnsafeAdmit: 0, c1TrueShortfall: 0, c1StaleMeasured: 0, c1StaleDeclared: 0, c1MeasuredShortfall: 0,
		c2NonReinterpretation: 0, c2TerminalResurrection: 0, c2AuthorityOverlap: 0, c2StaleGeneration: 0, c2IdentityReinterpretation: 0,
		c3PrematureRelease: 0, c5WindowViolation: 0, progressDeadlock: 0, progressFailClosed: 0, totalViolations: 0,
		verdict: "pass",
	},
	{
		model: "safety_device", arm: "mutant_ignore_device_conflict",
		reachableStates: 400, transitions: 2304, maxDepth: 5,
		c1UnsafeAdmit: 0, c1TrueShortfall: 0, c1StaleMeasured: 0, c1StaleDeclared: 0, c1MeasuredShortfall: 0,
		c2NonReinterpretation: 320, c2TerminalResurrection: 0, c2AuthorityOverlap: 0, c2StaleGeneration: 0, c2IdentityReinterpretation: 0,
		c3PrematureRelease: 0, c5WindowViolation: 0, progressDeadlock: 0, progressFailClosed: 0, totalViolations: 320,
		verdict: "violation_detected",
	},
	{
		model: "safety_device", arm: "mutant_ignore_ownership",
		reachableStates: 600, transitions: 3336, maxDepth: 5,
		c1UnsafeAdmit: 0, c1TrueShortfall: 0, c1StaleMeasured: 0, c1StaleDeclared: 0, c1MeasuredShortfall: 0,
		c2NonReinterpretation: 400, c2TerminalResurrection: 0, c2AuthorityOverlap: 400, c2StaleGeneration: 0, c2IdentityReinterpretation: 0,
		c3PrematureRelease: 0, c5WindowViolation: 0, progressDeadlock: 0, progressFailClosed: 0, totalViolations: 400,
		verdict: "violation_detected",
	},
	{
		model: "safety_device", arm: "mutant_adopt_stale_generation",
		reachableStates: 204, transitions: 1068, maxDepth: 5,
		c1UnsafeAdmit: 0, c1TrueShortfall: 0, c1StaleMeasured: 0, c1StaleDeclared: 0, c1MeasuredShortfall: 0,
		c2NonReinterpretation: 56, c2TerminalResurrection: 0, c2AuthorityOverlap: 0, c2StaleGeneration: 56, c2IdentityReinterpretation: 0,
		c3PrematureRelease: 0, c5WindowViolation: 0, progressDeadlock: 0, progressFailClosed: 0, totalViolations: 56,
		verdict: "violation_detected",
	},
	{
		model: "progress_queue", arm: "contract",
		reachableStates: 519, transitions: 954, maxDepth: 12,
		c1UnsafeAdmit: 0, c1TrueShortfall: 0, c1StaleMeasured: 0, c1StaleDeclared: 0, c1MeasuredShortfall: 0,
		c2NonReinterpretation: 0, c2TerminalResurrection: 0, c2AuthorityOverlap: 0, c2StaleGeneration: 0, c2IdentityReinterpretation: 0,
		c3PrematureRelease: 0, c5WindowViolation: 0, progressDeadlock: 0, progressFailClosed: 0, totalViolations: 0,
		verdict: "pass",
	},
	{
		model: "progress_queue", arm: "mutant_no_timeout",
		reachableStates: 519, transitions: 942, maxDepth: 13,
		c1UnsafeAdmit: 0, c1TrueShortfall: 0, c1StaleMeasured: 0, c1StaleDeclared: 0, c1MeasuredShortfall: 0,
		c2NonReinterpretation: 0, c2TerminalResurrection: 0, c2AuthorityOverlap: 0, c2StaleGeneration: 0, c2IdentityReinterpretation: 0,
		c3PrematureRelease: 0, c5WindowViolation: 0, progressDeadlock: 6, progressFailClosed: 0, totalViolations: 6,
		verdict: "violation_detected",
	},
	{
		model: "progress_queue", arm: "mutant_ignore_terminal_live_pod",
		reachableStates: 529, transitions: 1014, maxDepth: 12,
		c1UnsafeAdmit: 0, c1TrueShortfall: 0, c1StaleMeasured: 0, c1StaleDeclared: 0, c1MeasuredShortfall: 0,
		c2NonReinterpretation: 0, c2TerminalResurrection: 0, c2AuthorityOverlap: 0, c2StaleGeneration: 0, c2IdentityReinterpretation: 0,
		c3PrematureRelease: 0, c5WindowViolation: 0, progressDeadlock: 0, progressFailClosed: 60, totalViolations: 60,
		verdict: "violation_detected",
	},
}

func TestModelCSVHashRowsCriteriaAndPins(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("data", "contract-model-v2.csv"))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	if got := hex.EncodeToString(sum[:]); got != frozenCSVSHA256 {
		t.Fatalf("CSV SHA-256 = %s, want %s; rerun the model before editing this test", got, frozenCSVSHA256)
	}
	records, err := csv.NewReader(bytes.NewReader(data)).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != len(pinnedRows)+1 {
		t.Fatalf("CSV rows = %d, want header plus %d arm rows", len(records), len(pinnedRows))
	}
	if len(records[0]) != len(resultHeader) {
		t.Fatalf("header columns = %d, want %d", len(records[0]), len(resultHeader))
	}
	for index, name := range resultHeader {
		if records[0][index] != name {
			t.Fatalf("header column %d = %q, want %q", index, records[0][index], name)
		}
	}
	for rowIndex, want := range pinnedRows {
		record := records[rowIndex+1]
		if len(record) != len(resultHeader) {
			t.Fatalf("row %d columns = %d, want %d", rowIndex+1, len(record), len(resultHeader))
		}
		got := parsePinnedRow(t, record)
		if got != want {
			t.Fatalf("row %d = %+v, want %+v", rowIndex+1, got, want)
		}
		if got.totalViolations != got.c1UnsafeAdmit+got.c2NonReinterpretation+
			got.c3PrematureRelease+got.c5WindowViolation+got.progressDeadlock+got.progressFailClosed {
			t.Fatalf("%s/%s total %d does not equal main counters", got.model, got.arm, got.totalViolations)
		}
		if got.reachableStates <= 0 || got.transitions <= 0 || got.maxDepth <= 0 {
			t.Fatalf("%s/%s has non-positive exploration counts: %+v", got.model, got.arm, got)
		}
		if got.reachableStates > maximumStates || got.transitions > maximumTransitions || got.maxDepth > maximumSearchDepth {
			t.Fatalf("%s/%s exceeds guards: %+v", got.model, got.arm, got)
		}
		if got.arm == armContract {
			if got.totalViolations != 0 || got.verdict != statusPass {
				t.Fatalf("%s/%s contract failed: %+v", got.model, got.arm, got)
			}
		} else if got.totalViolations == 0 || got.verdict != statusViolationDetected {
			t.Fatalf("%s/%s mutant not detected: %+v", got.model, got.arm, got)
		}
	}

	results, err := runAll()
	if err != nil {
		t.Fatal(err)
	}
	if err := validateCriteria(results); err != nil {
		t.Fatalf("criteria failed: %v", err)
	}
	rendered, err := renderResults(results)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(rendered, data) {
		t.Fatal("in-process results differ from data/contract-model-v2.csv")
	}
}

func TestRepeatability(t *testing.T) {
	first, err := runAll()
	if err != nil {
		t.Fatal(err)
	}
	firstBytes, err := renderResults(first)
	if err != nil {
		t.Fatal(err)
	}
	second, err := runAll()
	if err != nil {
		t.Fatal(err)
	}
	secondBytes, err := renderResults(second)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(firstBytes, secondBytes) {
		t.Fatal("two in-process runs produced different CSV bytes")
	}
	committed, err := os.ReadFile(filepath.Join("data", "contract-model-v2.csv"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(firstBytes, committed) {
		t.Fatal("in-process CSV differs from data/contract-model-v2.csv")
	}
}

func parsePinnedRow(t *testing.T, record []string) pinnedRow {
	t.Helper()
	parseInt := func(index int) int {
		t.Helper()
		value, err := strconv.Atoi(record[index])
		if err != nil {
			t.Fatalf("column %s value %q: %v", resultHeader[index], record[index], err)
		}
		return value
	}
	return pinnedRow{
		model:                      record[0],
		arm:                        record[1],
		reachableStates:            parseInt(2),
		transitions:                parseInt(3),
		maxDepth:                   parseInt(4),
		c1UnsafeAdmit:              parseInt(5),
		c1TrueShortfall:            parseInt(6),
		c1StaleMeasured:            parseInt(7),
		c1StaleDeclared:            parseInt(8),
		c1MeasuredShortfall:        parseInt(9),
		c2NonReinterpretation:      parseInt(10),
		c2TerminalResurrection:     parseInt(11),
		c2AuthorityOverlap:         parseInt(12),
		c2StaleGeneration:          parseInt(13),
		c2IdentityReinterpretation: parseInt(14),
		c3PrematureRelease:         parseInt(15),
		c5WindowViolation:          parseInt(16),
		progressDeadlock:           parseInt(17),
		progressFailClosed:         parseInt(18),
		totalViolations:            parseInt(19),
		verdict:                    record[20],
	}
}
