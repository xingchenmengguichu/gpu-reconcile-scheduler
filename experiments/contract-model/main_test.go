package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"os"
	"strconv"
	"testing"
)

const frozenCSVSHA256 = "c7c68ada56cd44449ba255789ccb91855972fd6d97206fc787e749e5e4c2400b"

type pinnedArm struct {
	arm                    string
	reachableStates        int
	transitions            int
	maximumDepth           int
	unsafeAdmit            int
	duplicateOrResurrected int
	prematureRelease       int
	windowViolation        int
	totalViolations        int
	verdict                string
}

var pinnedArms = []pinnedArm{
	{
		arm: "contract", reachableStates: 18792, transitions: 254352, maximumDepth: 11,
		unsafeAdmit: 0, duplicateOrResurrected: 0, prematureRelease: 0, windowViolation: 0,
		totalViolations: 0, verdict: statusPass,
	},
	{
		arm: "mutant_ignore_gate", reachableStates: 18792, transitions: 256560, maximumDepth: 11,
		unsafeAdmit: 2208, duplicateOrResurrected: 0, prematureRelease: 0, windowViolation: 0,
		totalViolations: 2208, verdict: statusViolationDetected,
	},
	{
		arm: "mutant_ignore_commitments", reachableStates: 27792, transitions: 387552, maximumDepth: 11,
		unsafeAdmit: 0, duplicateOrResurrected: 360, prematureRelease: 0, windowViolation: 360,
		totalViolations: 720, verdict: statusViolationDetected,
	},
	{
		arm: "mutant_release_without_unprepare", reachableStates: 18792, transitions: 310368, maximumDepth: 11,
		unsafeAdmit: 0, duplicateOrResurrected: 0, prematureRelease: 54000, windowViolation: 8064,
		totalViolations: 62064, verdict: statusViolationDetected,
	},
}

func TestModelCriteria(t *testing.T) {
	data, err := os.ReadFile("data/contract-model.csv")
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
	if len(records) != len(pinnedArms)+1 {
		t.Fatalf("CSV rows = %d, want header plus %d arms", len(records), len(pinnedArms))
	}
	if len(records[0]) != len(resultHeader) {
		t.Fatalf("header columns = %d, want %d", len(records[0]), len(resultHeader))
	}
	for index, name := range resultHeader {
		if records[0][index] != name {
			t.Fatalf("header column %d = %q, want %q", index, records[0][index], name)
		}
	}
	for rowIndex, want := range pinnedArms {
		record := records[rowIndex+1]
		if len(record) != len(resultHeader) {
			t.Fatalf("row %d columns = %d, want %d", rowIndex+1, len(record), len(resultHeader))
		}
		got := parsePinnedArm(t, record)
		if got != want {
			t.Fatalf("row %d = %+v, want %+v", rowIndex+1, got, want)
		}
	}
	for _, arm := range pinnedArms {
		if arm.totalViolations != arm.unsafeAdmit+arm.duplicateOrResurrected+arm.prematureRelease+arm.windowViolation {
			t.Fatalf("%s total %d does not equal counter sum", arm.arm, arm.totalViolations)
		}
		if arm.reachableStates <= 0 || arm.transitions <= 0 || arm.maximumDepth <= 0 {
			t.Fatalf("%s has non-positive exploration counts: %+v", arm.arm, arm)
		}
		if arm.reachableStates > maximumStates || arm.transitions > maximumTransitions || arm.maximumDepth > maximumSearchDepth {
			t.Fatalf("%s exceeds model guard: %+v", arm.arm, arm)
		}
	}
	if contract := pinnedArms[0]; contract.totalViolations != 0 || contract.verdict != statusPass {
		t.Fatalf("contract arm failed: %+v", contract)
	}
	if arm := pinnedArms[1]; arm.unsafeAdmit == 0 || arm.verdict != statusViolationDetected {
		t.Fatalf("ignore-gate mutant not detected: %+v", arm)
	}
	if arm := pinnedArms[2]; arm.duplicateOrResurrected == 0 || arm.verdict != statusViolationDetected {
		t.Fatalf("ignore-commitments mutant not detected: %+v", arm)
	}
	if arm := pinnedArms[3]; arm.prematureRelease == 0 || arm.verdict != statusViolationDetected {
		t.Fatalf("release mutant not detected: %+v", arm)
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
	committed, err := os.ReadFile("data/contract-model.csv")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(firstBytes, committed) {
		t.Fatal("in-process CSV differs from data/contract-model.csv")
	}
}

func parsePinnedArm(t *testing.T, record []string) pinnedArm {
	t.Helper()
	parseInt := func(index int) int {
		t.Helper()
		value, err := strconv.Atoi(record[index])
		if err != nil {
			t.Fatalf("column %s value %q: %v", resultHeader[index], record[index], err)
		}
		return value
	}
	return pinnedArm{
		arm:                    record[0],
		reachableStates:        parseInt(1),
		transitions:            parseInt(2),
		maximumDepth:           parseInt(3),
		unsafeAdmit:            parseInt(4),
		duplicateOrResurrected: parseInt(5),
		prematureRelease:       parseInt(6),
		windowViolation:        parseInt(7),
		totalViolations:        parseInt(8),
		verdict:                record[9],
	}
}
