package main

import (
	"bytes"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func validLine() string {
	return `{"request_id":"req-1","now_millis":1000,"pod":{"id":"pod-1","slices":1,"memory_mib":4096},"cards":[{"id":"card-0","node":"node-0","slice_count":4,"memory_mib":8192,"declared_free_mib":8192,"measured_free_mib":8192,"measured_used_mib":0,"measured_at_millis":1000}],"victims":[]}`
}

func runOutput(t *testing.T, args []string, input string) ([]byte, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run(args, strings.NewReader(input), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("run %v exit = %d, stderr = %q", args, code, stderr.String())
	}
	return stdout.Bytes(), stderr.String()
}

func decodeOne(t *testing.T, data []byte) outputRecord {
	t.Helper()
	lines := bytes.Split(bytes.TrimSpace(data), []byte("\n"))
	if len(lines) != 1 {
		t.Fatalf("output lines = %d, want 1: %q", len(lines), data)
	}
	var record outputRecord
	if err := json.Unmarshal(lines[0], &record); err != nil {
		t.Fatalf("decode output: %v: %s", err, data)
	}
	return record
}

func TestIdenticalConfigHasZeroDiff(t *testing.T) {
	output, stderr := runOutput(t, nil, validLine())
	if stderr != "" {
		t.Fatalf("stderr = %q, want empty", stderr)
	}
	record := decodeOne(t, output)
	if record.RequestID != "req-1" {
		t.Fatalf("request_id = %q", record.RequestID)
	}
	if record.Baseline.ChosenCard != "card-0" || record.Baseline.GateReason != "ok" ||
		record.Candidate.ChosenCard != "card-0" || record.Candidate.GateReason != "ok" {
		t.Fatalf("unexpected chosen results: base=%+v candidate=%+v", record.Baseline, record.Candidate)
	}
	if record.Baseline.Score != record.Candidate.Score || record.Baseline.Score <= 0 {
		t.Fatalf("scores = %f/%f, want equal positive", record.Baseline.Score, record.Candidate.Score)
	}
	if record.Diff.Changed || record.Diff.ChosenCardChanged || record.Diff.GateReasonChanged ||
		record.Diff.ScoreDelta != 0 || record.Diff.CardsChanged || record.Diff.PreemptChanged {
		t.Fatalf("identical config diff = %+v, want zero diff", record.Diff)
	}
}

func TestThresholdPolicyDiff(t *testing.T) {
	output, _ := runOutput(t, []string{"-candidate-margin-mib", "5000"}, validLine())
	record := decodeOne(t, output)
	if record.Baseline.ChosenCard != "card-0" || record.Baseline.GateReason != "ok" || record.Baseline.Score <= 0 {
		t.Fatalf("baseline = %+v, want admitted card-0", record.Baseline)
	}
	if record.Candidate.ChosenCard != "" || record.Candidate.GateReason != "no_eligible_card" || record.Candidate.Score != 0 {
		t.Fatalf("candidate = %+v, want rejected/no eligible card", record.Candidate)
	}
	if !record.Diff.Changed || !record.Diff.ChosenCardChanged || !record.Diff.GateReasonChanged {
		t.Fatalf("threshold diff = %+v, want changed/chosen/gate reason", record.Diff)
	}
	if record.Diff.ScoreDelta >= 0 {
		t.Fatalf("score delta = %f, want negative", record.Diff.ScoreDelta)
	}
	if len(record.Candidate.Cards) != 1 || record.Candidate.Cards[0].GateReason != "measured_shortfall" {
		t.Fatalf("candidate card reasons = %+v, want measured_shortfall", record.Candidate.Cards)
	}
	if record.Candidate.Cards[0].Preempt == nil || record.Candidate.Cards[0].Preempt.Feasible {
		t.Fatalf("candidate preempt = %+v, want infeasible without victims", record.Candidate.Cards[0].Preempt)
	}
}

func TestWeightPolicyDiff(t *testing.T) {
	output, _ := runOutput(t, []string{"-candidate-packing-weight", "2"}, validLine())
	record := decodeOne(t, output)
	if record.Baseline.ChosenCard != "card-0" || record.Candidate.ChosenCard != "card-0" {
		t.Fatalf("chosen cards = %q/%q, want both card-0", record.Baseline.ChosenCard, record.Candidate.ChosenCard)
	}
	if record.Baseline.GateReason != "ok" || record.Candidate.GateReason != "ok" {
		t.Fatalf("gate reasons = %q/%q, want both ok", record.Baseline.GateReason, record.Candidate.GateReason)
	}
	if math.Abs(record.Baseline.Score-85.0) > 1e-9 || math.Abs(record.Candidate.Score-62.5) > 1e-9 {
		t.Fatalf("scores = %f/%f, want 85/62.5", record.Baseline.Score, record.Candidate.Score)
	}
	if !record.Diff.Changed || record.Diff.ChosenCardChanged || record.Diff.GateReasonChanged {
		t.Fatalf("weight diff flags = %+v, want changed without chosen/gate change", record.Diff)
	}
	if math.Abs(record.Diff.ScoreDelta-(-22.5)) > 1e-9 {
		t.Fatalf("score delta = %f, want -22.5", record.Diff.ScoreDelta)
	}
}

func TestDeterministicOrderingAndBytes(t *testing.T) {
	recordTwo := `{"request_id":"req-2","now_millis":1000,"pod":{"id":"pod-2","slices":1,"memory_mib":2048},"cards":[{"id":"card-b","node":"node-0","slice_count":4,"memory_mib":8192,"declared_free_mib":8192,"measured_free_mib":1024,"measured_used_mib":7168,"measured_at_millis":1000},{"id":"card-a","node":"node-0","slice_count":4,"memory_mib":8192,"declared_free_mib":8192,"measured_free_mib":0,"measured_used_mib":8192,"measured_at_millis":1000}],"victims":[{"lease_id":"lease-v","pod_id":"old","card_id":"card-a","priority":1,"restart_cost":1,"memory_mib":4096,"slices":1}]}`
	input := validLine() + "\n" + recordTwo + "\n"
	first, _ := runOutput(t, nil, input)
	second, _ := runOutput(t, nil, input)
	if !bytes.Equal(first, second) {
		t.Fatalf("output bytes differ across identical runs:\nfirst: %s\nsecond: %s", first, second)
	}
	lines := bytes.Split(bytes.TrimSpace(first), []byte("\n"))
	if len(lines) != 2 {
		t.Fatalf("output lines = %d, want 2", len(lines))
	}
	var firstRecord, secondRecord outputRecord
	if err := json.Unmarshal(lines[0], &firstRecord); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(lines[1], &secondRecord); err != nil {
		t.Fatal(err)
	}
	if firstRecord.RequestID != "req-1" || secondRecord.RequestID != "req-2" {
		t.Fatalf("record order = %q,%q", firstRecord.RequestID, secondRecord.RequestID)
	}
	if len(secondRecord.Baseline.Cards) != 2 ||
		secondRecord.Baseline.Cards[0].CardID != "card-a" ||
		secondRecord.Baseline.Cards[1].CardID != "card-b" {
		t.Fatalf("cards not sorted by id: %+v", secondRecord.Baseline.Cards)
	}
	// card-a is rejected by the gate but preemption is feasible, so it is
	// chosen as the deterministic preemption fallback.
	if secondRecord.Baseline.ChosenCard != "card-a" || secondRecord.Baseline.GateReason != "measured_shortfall" {
		t.Fatalf("fallback choice = %+v, want card-a/measured_shortfall", secondRecord.Baseline)
	}
	preempt := secondRecord.Baseline.Cards[0].Preempt
	if preempt == nil || !preempt.Feasible || len(preempt.Order) != 1 || preempt.Order[0] != "lease-v" {
		t.Fatalf("preempt result = %+v, want feasible [lease-v]", preempt)
	}

	// Card input order does not change output bytes.
	reordered := strings.Replace(recordTwo,
		`{"id":"card-b","node":"node-0","slice_count":4,"memory_mib":8192,"declared_free_mib":8192,"measured_free_mib":1024,"measured_used_mib":7168,"measured_at_millis":1000},{"id":"card-a","node":"node-0","slice_count":4,"memory_mib":8192,"declared_free_mib":8192,"measured_free_mib":0,"measured_used_mib":8192,"measured_at_millis":1000}`,
		`{"id":"card-a","node":"node-0","slice_count":4,"memory_mib":8192,"declared_free_mib":8192,"measured_free_mib":0,"measured_used_mib":8192,"measured_at_millis":1000},{"id":"card-b","node":"node-0","slice_count":4,"memory_mib":8192,"declared_free_mib":8192,"measured_free_mib":1024,"measured_used_mib":7168,"measured_at_millis":1000}`,
		1)
	if reordered == recordTwo {
		t.Fatal("test setup: card reorder replacement did not apply")
	}
	reorderedOut, _ := runOutput(t, nil, validLine()+"\n"+reordered+"\n")
	if !bytes.Equal(first, reorderedOut) {
		t.Fatalf("input card order changed output:\nfirst: %s\nreordered: %s", first, reorderedOut)
	}
}

func TestRunReadsInputFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "requests.jsonl")
	if err := os.WriteFile(path, []byte(validLine()+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fromFile, _ := runOutput(t, []string{"-in", path}, "")
	fromStdin, _ := runOutput(t, nil, validLine())
	if !bytes.Equal(fromFile, fromStdin) {
		t.Fatalf("file output differs from stdin output:\n%s\n%s", fromFile, fromStdin)
	}
}

func TestMalformedInputRejected(t *testing.T) {
	valid := validLine()
	cases := []struct {
		name string
		body string
		want string
	}{
		{"empty input", "", "no records"},
		{"blank line", "\n", "empty record"},
		{"malformed json", `{"request_id":`, "decode record"},
		{"trailing value", valid + " {}", "one JSON object"},
		{"trailing garbage", valid + " tail", "decode record"},
		{"unknown field", strings.Replace(valid, `"request_id":"req-1"`, `"request_id":"req-1","extra":1`, 1), "unknown field"},
		{"unknown card field", strings.Replace(valid, `"node":"node-0"`, `"node":"node-0","bogus":1`, 1), "unknown field"},
		{"missing request id", strings.Replace(valid, `"request_id":"req-1",`, ``, 1), "request_id is required"},
		{"duplicate request id", valid + "\n" + valid, "duplicate request_id"},
		{"negative now", strings.Replace(valid, `"now_millis":1000`, `"now_millis":-1`, 1), "now_millis"},
		{"missing pod id", strings.Replace(valid, `"pod":{"id":"pod-1"`, `"pod":{"id":""`, 1), "pod id is required"},
		{"negative pod memory", strings.Replace(valid, `"memory_mib":4096`, `"memory_mib":-1`, 1), "pod has a negative field"},
		{"no cards", strings.Replace(valid, `"cards":[{"id":"card-0","node":"node-0","slice_count":4,"memory_mib":8192,"declared_free_mib":8192,"measured_free_mib":8192,"measured_used_mib":0,"measured_at_millis":1000}]`, `"cards":[]`, 1), "cards is required"},
		{"duplicate card", strings.Replace(valid, `"cards":[{"id":"card-0","node":"node-0","slice_count":4,"memory_mib":8192,"declared_free_mib":8192,"measured_free_mib":8192,"measured_used_mib":0,"measured_at_millis":1000}]`, `"cards":[{"id":"card-0","node":"node-0","slice_count":4,"memory_mib":8192,"declared_free_mib":8192,"measured_free_mib":8192,"measured_used_mib":0,"measured_at_millis":1000},{"id":"card-0","node":"node-0","slice_count":4,"memory_mib":8192,"declared_free_mib":8192,"measured_free_mib":8192,"measured_used_mib":0,"measured_at_millis":1000}]`, 1), "duplicate card id"},
		{"invalid card capacity", strings.Replace(valid, `"memory_mib":8192,"declared_free_mib":8192`, `"memory_mib":0,"declared_free_mib":0`, 1), "capacity must be positive"},
		{"card over capacity", strings.Replace(valid, `"measured_free_mib":8192,"measured_used_mib":0`, `"measured_free_mib":8192,"measured_used_mib":1024`, 1), "measured memory exceeds capacity"},
		// Replace the now-empty victims array with an invalid victim.
		{"victim negative memory", strings.Replace(valid, `"victims":[]`, `"victims":[{"lease_id":"lease-1","pod_id":"old","card_id":"card-0","priority":1,"memory_mib":-1,"slices":1}]`, 1), "negative resource"},
		{"victim unknown card", strings.Replace(valid, `"victims":[]`, `"victims":[{"lease_id":"lease-1","pod_id":"old","card_id":"card-x","priority":1,"memory_mib":1,"slices":1}]`, 1), "unknown card"},
		{"duplicate victim", strings.Replace(valid, `"victims":[]`, `"victims":[{"lease_id":"lease-1","pod_id":"old","card_id":"card-0","priority":1,"memory_mib":1,"slices":1},{"lease_id":"lease-1","pod_id":"old","card_id":"card-0","priority":1,"memory_mib":1,"slices":1}]`, 1), "duplicate victim"},
		{"missing victim lease id", strings.Replace(valid, `"victims":[]`, `"victims":[{"lease_id":"","pod_id":"old","card_id":"card-0","priority":1,"memory_mib":1,"slices":1}]`, 1), "victim lease_id is required"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := run(nil, strings.NewReader(tc.body), &stdout, &stderr)
			if code != 1 {
				t.Fatalf("exit = %d, want 1; stderr = %q", code, stderr.String())
			}
			if stdout.Len() != 0 {
				t.Fatalf("stdout = %q, want empty", stdout.String())
			}
			if !strings.Contains(stderr.String(), tc.want) {
				t.Fatalf("stderr = %q, want substring %q", stderr.String(), tc.want)
			}
		})
	}
}

func TestInvalidFlagsAndPolicyRejected(t *testing.T) {
	cases := []struct {
		name string
		args []string
		code int
		want string
	}{
		{"negative margin", []string{"-candidate-margin-mib", "-1"}, 2, "margin_mib"},
		{"negative age", []string{"-baseline-max-age-millis", "-1"}, 2, "max_age_millis"},
		{"NaN weight", []string{"-candidate-gap-weight", "NaN"}, 2, "finite"},
		{"infinite weight", []string{"-baseline-interference-weight", "Inf"}, 2, "finite"},
		{"negative weight", []string{"-candidate-packing-weight", "-0.5"}, 2, "finite"},
		{"unknown flag", []string{"-bogus"}, 2, "flag provided but not defined"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := run(tc.args, strings.NewReader(validLine()), &stdout, &stderr)
			if code != tc.code {
				t.Fatalf("exit = %d, want %d; stderr = %q", code, tc.code, stderr.String())
			}
			if stdout.Len() != 0 {
				t.Fatalf("stdout = %q, want empty", stdout.String())
			}
			if !strings.Contains(stderr.String(), tc.want) {
				t.Fatalf("stderr = %q, want substring %q", stderr.String(), tc.want)
			}
		})
	}
	var stdout, stderr bytes.Buffer
	if code := run([]string{"-h"}, strings.NewReader(""), &stdout, &stderr); code != 0 {
		t.Fatalf("help exit = %d, want 0; stderr = %q", code, stderr.String())
	}
}
