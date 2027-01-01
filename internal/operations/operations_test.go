package operations

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func sampleRecord(identifier, source, action string, started int64) Record {
	exit := 0
	return Record{
		ID: identifier, Source: source, Action: action, Actor: "tester", Role: "operator",
		Scope: "catalog", Target: "node-a", StartedAtMS: started, EndedAtMS: started + 10,
		Status: "ok", ExitStatus: &exit, Output: []string{"line one"},
	}
}

func TestSanitizeRedactsAndBounds(t *testing.T) {
	record := sampleRecord(" id with spaces ", "cli", "catalog.query", 1000)
	record.Command = "catalog -token-env SECRET X"
	record.Error = "failed https://example.invalid/hook/secret Bearer abc123 token=topsecret"
	record.Output = []string{
		"Bearer abc123 " + strings.Repeat("A", 1000),
		"secret=value", "third line",
	}
	record.Sanitize("explicit-secret")
	record.Error = Redact(record.Error, "explicit-secret")
	if record.ID != "id with spaces" {
		t.Fatalf("id = %q", record.ID)
	}
	if strings.Contains(record.Error, "abc123") || strings.Contains(record.Error, "topsecret") ||
		strings.Contains(record.Error, "https://") {
		t.Fatalf("error was not redacted: %q", record.Error)
	}
	if len(record.Output) > MaxOutputLines {
		t.Fatalf("output lines = %d", len(record.Output))
	}
	for _, line := range record.Output {
		if strings.Contains(line, "abc123") || strings.Contains(line, "secret=value") {
			t.Fatalf("output line was not redacted: %q", line)
		}
		if len(line) > MaxOutputLineBytes {
			t.Fatalf("output line length = %d", len(line))
		}
	}
	if err := record.Validate(); err != nil {
		t.Fatalf("valid record rejected: %v", err)
	}
	bad := sampleRecord("", "cli", "catalog", 1)
	if err := bad.Validate(); !errors.Is(err, ErrInvalidRecord) {
		t.Fatalf("empty id error = %v", err)
	}
	bad = sampleRecord("id", "other", "catalog", 1)
	if err := bad.Validate(); !errors.Is(err, ErrInvalidRecord) {
		t.Fatalf("source error = %v", err)
	}
}

func TestAppendReadAndSelection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "operations.jsonl")
	first := sampleRecord("op-1", "cli", "catalog.query", 1000)
	if err := Append(path, first, DefaultMaxLogBytes, "token-secret"); err != nil {
		t.Fatal(err)
	}
	second := sampleRecord("op-2", "api", "POST reserve", 2000)
	second.Status = "error"
	if err := Append(path, second, DefaultMaxLogBytes); err != nil {
		t.Fatal(err)
	}
	records, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 2 || records[0].ID != "op-1" || records[1].ID != "op-2" {
		t.Fatalf("records = %+v", records)
	}
	apiPage, apiTotal := FilterRecords(records, Filter{Source: "api", Limit: 1, Offset: 0})
	if apiTotal != 1 || len(apiPage) != 1 || apiPage[0].ID != "op-2" {
		t.Fatalf("filtered selection = %+v total=%d", apiPage, apiTotal)
	}
	errorPage, errorTotal := FilterRecords(records, Filter{Status: "error"})
	if errorTotal != 1 || len(errorPage) != 1 || errorPage[0].ID != "op-2" {
		t.Fatalf("status selection = %+v total=%d", errorPage, errorTotal)
	}
	pagePage, pageTotal := FilterRecords(records, Filter{Limit: 1, Offset: 1})
	if pageTotal != 2 || len(pagePage) != 1 || pagePage[0].ID != "op-1" {
		t.Fatalf("paged selection = %+v total=%d", pagePage, pageTotal)
	}
	outPage, outTotal := FilterRecords(records, Filter{Limit: 1, Offset: 5})
	if outTotal != 2 || len(outPage) != 0 {
		t.Fatalf("out-of-range selection = %+v total=%d", outPage, outTotal)
	}
	if _, err := Read(filepath.Join(t.TempDir(), "missing.jsonl")); err != nil {
		t.Fatalf("missing log should be empty: %v", err)
	}
	if err := Append(filepath.Join(t.TempDir(), "missing", "operations.jsonl"), first, DefaultMaxLogBytes); err == nil {
		t.Fatal("append to missing directory succeeded")
	}
	if err := Append(path, first, 64); !errors.Is(err, ErrLogLimit) {
		t.Fatalf("size limit error = %v", err)
	}
}

func TestMalformedLogFailsClosed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bad.jsonl")
	if err := os.WriteFile(path, []byte("{not-json}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(path); err == nil {
		t.Fatal("malformed log read succeeded")
	}
	oversized := filepath.Join(t.TempDir(), "large.jsonl")
	if err := os.WriteFile(oversized, make([]byte, DefaultMaxLogBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(oversized); !errors.Is(err, ErrLogLimit) {
		t.Fatalf("oversized log error = %v", err)
	}
}
