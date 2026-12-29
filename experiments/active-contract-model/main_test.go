package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/experiments/internal/artifactmeta"
)

const (
	frozenCSVSHA256     = "7524d44bf47a05fe3a4cd381c39f6d6c51fbf21f3198c0004e454222cd4a16f8"
	frozenSummarySHA256 = "5d192c05d8fe2c64057c866bc6526a6f760ed2a4fc81bfeba7816ba40fbf9de3"
)

var smallTestLimits = searchLimits{
	MaximumStates:      20000,
	MaximumTransitions: 100000,
	MaximumSearchDepth: 24,
}

func TestModelCriteriaRepeatAndPins(t *testing.T) {
	first, err := runAllWithLimits(smallTestLimits)
	if err != nil {
		t.Fatal(err)
	}
	if err := validateCriteria(first, smallTestLimits); err != nil {
		t.Fatalf("criteria failed: %v", err)
	}
	firstBytes, err := renderResults(first)
	if err != nil {
		t.Fatal(err)
	}
	second, err := runAllWithLimits(smallTestLimits)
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
	sum := sha256.Sum256(firstBytes)
	if got := hex.EncodeToString(sum[:]); got != frozenCSVSHA256 {
		t.Fatalf("CSV SHA-256 = %s, want %s; regenerate data before editing this test", got, frozenCSVSHA256)
	}

	baseData, err := os.ReadFile(filepath.Join("data", "active-contract-model.csv"))
	if err != nil {
		t.Fatal(err)
	}
	repeatData, err := os.ReadFile(filepath.Join("data", "active-contract-model-repeat.csv"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(baseData, repeatData) {
		t.Fatal("checked-in repeat CSV differs from base CSV")
	}
	if !bytes.Equal(firstBytes, baseData) {
		t.Fatal("in-process results differ from checked-in base CSV")
	}

	summaryData := renderSummary(first, firstBytes)
	summarySum := sha256.Sum256(summaryData)
	if got := hex.EncodeToString(summarySum[:]); got != frozenSummarySHA256 {
		t.Fatalf("summary SHA-256 = %s, want %s", got, frozenSummarySHA256)
	}
	committedSummary, err := os.ReadFile(filepath.Join("data", "summary.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(summaryData, committedSummary) {
		t.Fatal("rendered summary differs from checked-in summary")
	}

	records, err := csv.NewReader(bytes.NewReader(baseData)).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != len(armSpecs)+1 {
		t.Fatalf("CSV rows = %d, want header plus %d arm rows", len(records), len(armSpecs))
	}
	if len(records[0]) != len(resultHeader) {
		t.Fatalf("header columns = %d, want %d", len(records[0]), len(resultHeader))
	}
	for index, name := range resultHeader {
		if records[0][index] != name {
			t.Fatalf("header column %d = %q, want %q", index, records[0][index], name)
		}
	}
	column := make(map[string]int, len(resultHeader))
	for index, name := range resultHeader {
		column[name] = index
	}
	for rowIndex, spec := range armSpecs {
		record := records[rowIndex+1]
		if len(record) != len(resultHeader) {
			t.Fatalf("row %d columns = %d, want %d", rowIndex+1, len(record), len(resultHeader))
		}
		if record[column["model"]] != spec.Model || record[column["arm"]] != spec.Arm {
			t.Fatalf("row %d is %s/%s, want %s/%s", rowIndex+1, record[column["model"]], record[column["arm"]], spec.Model, spec.Arm)
		}
		for _, name := range []string{"reachable_states", "transitions", "max_depth"} {
			value, err := strconv.Atoi(record[column[name]])
			if err != nil || value <= 0 {
				t.Fatalf("%s/%s %s = %q, want positive integer", spec.Model, spec.Arm, name, record[column[name]])
			}
		}
		for _, name := range counterNames {
			value, err := strconv.Atoi(record[column[name]])
			if err != nil || value < 0 {
				t.Fatalf("%s/%s %s = %q, want non-negative integer", spec.Model, spec.Arm, name, record[column[name]])
			}
		}
		total, err := strconv.Atoi(record[column["total_violations"]])
		if err != nil {
			t.Fatalf("%s/%s total_violations = %q: %v", spec.Model, spec.Arm, record[column["total_violations"]], err)
		}
		verdict := record[column["verdict"]]
		if spec.Arm == armContract {
			if total != 0 || verdict != statusPass {
				t.Fatalf("%s/%s contract row total=%d verdict=%s", spec.Model, spec.Arm, total, verdict)
			}
			continue
		}
		if total <= 0 || verdict != statusViolationDetected {
			t.Fatalf("%s/%s mutant row total=%d verdict=%s", spec.Model, spec.Arm, total, verdict)
		}
		for _, name := range spec.ExpectedCounters {
			value, err := strconv.Atoi(record[column[name]])
			if err != nil || value <= 0 {
				t.Fatalf("%s/%s expected counter %s = %q", spec.Model, spec.Arm, name, record[column[name]])
			}
		}
		mainName, ok := modelMainCounter(spec.Model)
		if !ok {
			t.Fatalf("model %s has no main counter", spec.Model)
		}
		mainValue, err := strconv.Atoi(record[column[mainName]])
		if err != nil || mainValue <= 0 {
			t.Fatalf("%s/%s main counter %s = %q", spec.Model, spec.Arm, mainName, record[column[mainName]])
		}
	}
}

func TestSidecarsVerify(t *testing.T) {
	for _, name := range []string{"active-contract-model.csv", "active-contract-model-repeat.csv"} {
		sidecarPath := filepath.Join("data", name+".meta.json")
		if err := artifactmeta.Verify(sidecarPath, "../.."); err != nil {
			t.Fatalf("sidecar %s: %v", sidecarPath, err)
		}
		metadata, err := artifactmeta.Read(sidecarPath)
		if err != nil {
			t.Fatalf("read sidecar %s: %v", sidecarPath, err)
		}
		wantPath := "experiments/active-contract-model/data/" + name
		if metadata.ArtifactPath != wantPath {
			t.Fatalf("%s artifact_path = %q, want %q", sidecarPath, metadata.ArtifactPath, wantPath)
		}
		if metadata.ArtifactSHA256 != frozenCSVSHA256 {
			t.Fatalf("%s artifact_sha256 = %s, want %s", sidecarPath, metadata.ArtifactSHA256, frozenCSVSHA256)
		}
		if metadata.Runner != "experiments/active-contract-model" {
			t.Fatalf("%s runner = %q", sidecarPath, metadata.Runner)
		}
		if !strings.Contains(metadata.Command, "--output") {
			t.Fatalf("%s command = %q, want --output command", sidecarPath, metadata.Command)
		}
	}
}

func TestCapFailureModes(t *testing.T) {
	cases := []struct {
		name   string
		limits searchLimits
		want   string
	}{
		{
			name:   "state cap",
			limits: searchLimits{MaximumStates: 1, MaximumTransitions: 1000, MaximumSearchDepth: 10},
			want:   "state cap",
		},
		{
			name:   "transition cap",
			limits: searchLimits{MaximumStates: 1000, MaximumTransitions: 1, MaximumSearchDepth: 10},
			want:   "transition cap",
		},
		{
			name:   "depth cap",
			limits: searchLimits{MaximumStates: 10000, MaximumTransitions: 100000, MaximumSearchDepth: 1},
			want:   "search depth cap",
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			result := newResult(modelGateAdmission, armContract)
			err := runGateArm(armContract, testCase.limits, &result)
			if err == nil {
				t.Fatal("expected cap failure")
			}
			if !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("error %q does not mention %q", err, testCase.want)
			}
		})
	}
	if _, err := runAllWithLimits(searchLimits{MaximumStates: 0, MaximumTransitions: 1, MaximumSearchDepth: 1}); err == nil {
		t.Fatal("invalid limits accepted")
	}
}

func TestWriteArtifacts(t *testing.T) {
	results, err := runAllWithLimits(smallTestLimits)
	if err != nil {
		t.Fatal(err)
	}
	csvData, err := renderResults(results)
	if err != nil {
		t.Fatal(err)
	}
	summaryData := renderSummary(results, csvData)
	directory := t.TempDir()
	command := "go run ./experiments/active-contract-model --output " + directory
	now := time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)
	if err := writeArtifacts(directory, csvData, append([]byte(nil), csvData...), summaryData, command, now); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string][]byte{
		"active-contract-model.csv":        csvData,
		"active-contract-model-repeat.csv": csvData,
		"summary.txt":                      summaryData,
	} {
		got, err := os.ReadFile(filepath.Join(directory, name))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("%s bytes differ", name)
		}
	}
	for _, name := range []string{"active-contract-model.csv", "active-contract-model-repeat.csv"} {
		sidecarPath := artifactmeta.SidecarPath(filepath.Join(directory, name))
		if err := artifactmeta.Verify(sidecarPath, directory); err != nil {
			t.Fatalf("verify %s: %v", sidecarPath, err)
		}
		metadata, err := artifactmeta.Read(sidecarPath)
		if err != nil {
			t.Fatal(err)
		}
		if metadata.ArtifactPath != name {
			t.Fatalf("%s artifact_path = %q, want %q", sidecarPath, metadata.ArtifactPath, name)
		}
		if metadata.Command != command || metadata.Runner != "experiments/active-contract-model" {
			t.Fatalf("%s metadata = %+v", sidecarPath, metadata)
		}
		if metadata.GeneratedAt != "2026-12-29T00:00:00Z" {
			t.Fatalf("%s generated_at = %q", sidecarPath, metadata.GeneratedAt)
		}
	}
	if err := writeArtifacts(directory, csvData, []byte("different"), summaryData, command, now); err == nil {
		t.Fatal("writeArtifacts accepted different repeat bytes")
	}
}

func TestRequiredMutantCoverage(t *testing.T) {
	required := []string{
		armGateIgnoreFreshness,
		armGateIgnoreMargin,
		armGateScoreOverride,
		armGateDeclaredFallback,
		armIdentityReinterpretation,
		armIdentityTerminalResurrect,
		armEvidenceTimerActive,
		armEvidenceTimerBoundPending,
		armEvidenceIncomplete,
		armEvidenceWrongIdentity,
		armEvidenceUnauthorized,
		armEvidenceUnboundActive,
		armEvidenceDoubleReturn,
		armClosedLoopObserverAnnotationsOnly,
		armClosedLoopAnnotationConflict,
		armClosedLoopEvidenceOrdering,
		armClosedLoopEvidenceFreshness,
		armClosedLoopStrictPathBypass,
		armClosedLoopPreemptBypass,
		armClosedLoopCapacityDoubleReturn,
		armClosedLoopCapacityEarlyReturn,
	}
	registered := make(map[string]bool, len(armSpecs))
	contracts := 0
	mutants := 0
	for _, spec := range armSpecs {
		registered[spec.Arm] = true
		if spec.Arm == armContract {
			contracts++
		} else {
			mutants++
		}
	}
	if contracts != 4 {
		t.Fatalf("contract arms = %d, want 4", contracts)
	}
	if mutants != 27 {
		t.Fatalf("mutant arms = %d, want 27", mutants)
	}
	for _, arm := range required {
		if !registered[arm] {
			t.Fatalf("required mutant arm %s is not registered", arm)
		}
	}
}
