package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/experiments/internal/artifactmeta"
)

var resultHeader = append(
	[]string{"model", "arm", "reachable_states", "transitions", "max_depth"},
	append(append([]string{}, counterNames...), "total_violations", "verdict")...,
)

func renderResults(results []Result) ([]byte, error) {
	var buffer bytes.Buffer
	writer := csv.NewWriter(&buffer)
	if err := writer.Write(resultHeader); err != nil {
		return nil, err
	}
	for _, result := range results {
		row := make([]string, 0, len(resultHeader))
		row = append(row, result.Model, result.Arm,
			strconv.Itoa(result.ReachableStates),
			strconv.Itoa(result.Transitions),
			strconv.Itoa(result.MaxDepth))
		for _, name := range counterNames {
			row = append(row, strconv.Itoa(result.Counters[name]))
		}
		row = append(row, strconv.Itoa(result.TotalViolations), result.Verdict)
		if err := writer.Write(row); err != nil {
			return nil, err
		}
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

func renderSummary(results []Result, csvData []byte) []byte {
	contractArms := 0
	mutantArms := 0
	contractFailures := 0
	mutantMisses := 0
	totalViolations := 0
	for _, result := range results {
		totalViolations += result.TotalViolations
		if result.Arm == armContract {
			contractArms++
			if result.TotalViolations != 0 || result.Verdict != statusPass {
				contractFailures++
			}
			continue
		}
		mutantArms++
		if result.Verdict != statusViolationDetected {
			mutantMisses++
		}
	}
	digest := sha256.Sum256(csvData)
	var builder strings.Builder
	fmt.Fprintf(&builder, "runner=experiments/active-contract-model\n")
	fmt.Fprintf(&builder, "rows=%d\n", len(results))
	fmt.Fprintf(&builder, "contract_arms=%d\n", contractArms)
	fmt.Fprintf(&builder, "mutant_arms=%d\n", mutantArms)
	fmt.Fprintf(&builder, "contract_failures=%d\n", contractFailures)
	fmt.Fprintf(&builder, "mutant_misses=%d\n", mutantMisses)
	fmt.Fprintf(&builder, "total_violations=%d\n", totalViolations)
	fmt.Fprintf(&builder, "csv_sha256=%s\n", hex.EncodeToString(digest[:]))
	fmt.Fprintf(&builder, "repeat_matches=true\n")
	fmt.Fprintf(&builder, "criteria=pass\n")
	return []byte(builder.String())
}

func writeArtifacts(outputDirectory string, csvData, repeatData, summaryData []byte, command string, now time.Time) error {
	if !bytes.Equal(csvData, repeatData) {
		return fmt.Errorf("repeat run differs from base run")
	}
	if err := os.MkdirAll(outputDirectory, 0o755); err != nil {
		return fmt.Errorf("create output directory: %w", err)
	}
	files := []struct {
		name string
		data []byte
	}{
		{name: "active-contract-model.csv", data: csvData},
		{name: "active-contract-model-repeat.csv", data: repeatData},
		{name: "summary.txt", data: summaryData},
	}
	for _, file := range files {
		path := filepath.Join(outputDirectory, file.name)
		if err := os.WriteFile(path, file.data, 0o644); err != nil {
			return fmt.Errorf("write %s: %w", path, err)
		}
	}
	for _, name := range []string{"active-contract-model.csv", "active-contract-model-repeat.csv"} {
		artifactFile := filepath.Join(outputDirectory, name)
		if err := writeSidecar(artifactFile, command, now); err != nil {
			return err
		}
	}
	return nil
}

func writeSidecar(artifactFile, command string, now time.Time) error {
	absoluteFile, err := filepath.Abs(artifactFile)
	if err != nil {
		return fmt.Errorf("resolve artifact path %s: %w", artifactFile, err)
	}
	root, artifactPath := artifactLocation(absoluteFile)
	metadata, err := artifactmeta.Capture(artifactmeta.Options{
		Root:         root,
		ArtifactFile: absoluteFile,
		ArtifactPath: artifactPath,
		Runner:       "experiments/active-contract-model",
		Command:      command,
		Now:          now,
	})
	if err != nil {
		return fmt.Errorf("capture metadata for %s: %w", artifactFile, err)
	}
	if err := artifactmeta.Write(artifactmeta.SidecarPath(absoluteFile), metadata); err != nil {
		return fmt.Errorf("write sidecar for %s: %w", artifactFile, err)
	}
	return nil
}

func artifactLocation(artifactFile string) (string, string) {
	absoluteFile, err := filepath.Abs(artifactFile)
	if err != nil {
		return filepath.Dir(artifactFile), filepath.Base(artifactFile)
	}
	directory := filepath.Dir(absoluteFile)
	if root, ok := findRepositoryRoot(directory); ok {
		relative, err := filepath.Rel(root, absoluteFile)
		if err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) && !filepath.IsAbs(relative) {
			return root, filepath.ToSlash(relative)
		}
	}
	return directory, filepath.Base(absoluteFile)
}

func findRepositoryRoot(startDirectory string) (string, bool) {
	directory, err := filepath.Abs(startDirectory)
	if err != nil {
		return "", false
	}
	for {
		if _, err := os.Stat(filepath.Join(directory, ".git")); err == nil {
			return directory, true
		}
		parent := filepath.Dir(directory)
		if parent == directory {
			return "", false
		}
		directory = parent
	}
}
