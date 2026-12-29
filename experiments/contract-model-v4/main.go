// Command contract-model-v4 explores bounded refinement models for strict
// reconciliation-contract rules and constructed negative controls. It is a
// deterministic finite-state check over explicit local abstractions, not a
// machine-checked proof and not model checking of production code.
package main

import (
	"bytes"
	"encoding/csv"
	"flag"
	"fmt"
	"os"
	"strconv"
)

const (
	maximumStates      = 200000
	maximumTransitions = 4000000
	maximumSearchDepth = 48
)

type searchLimits struct {
	MaxStates      int
	MaxTransitions int
	MaxDepth       int
}

var defaultSearchLimits = searchLimits{
	MaxStates:      maximumStates,
	MaxTransitions: maximumTransitions,
	MaxDepth:       maximumSearchDepth,
}

type searchStats struct {
	States      int
	Transitions int
	MaxDepth    int
	Violations  int
}

// explore performs deterministic breadth-first exploration under the global
// fail-closed bounds.
func explore[S comparable](start S, expand func(S) []S, violation func(S) bool) (searchStats, error) {
	return exploreWithLimits(start, expand, violation, defaultSearchLimits)
}

func exploreWithLimits[S comparable](start S, expand func(S) []S, violation func(S) bool, limits searchLimits) (searchStats, error) {
	if limits.MaxStates <= 0 || limits.MaxTransitions <= 0 || limits.MaxDepth <= 0 {
		return searchStats{}, fmt.Errorf("invalid search limits: %+v", limits)
	}
	type item struct {
		state S
		depth int
	}
	visited := map[S]struct{}{start: {}}
	queue := []item{{state: start}}
	stats := searchStats{States: 1}
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		if violation != nil && violation(current.state) {
			stats.Violations++
		}
		nextStates := expand(current.state)
		if len(nextStates) > 0 && current.depth >= limits.MaxDepth {
			return searchStats{}, fmt.Errorf("search depth cap %d exceeded", limits.MaxDepth)
		}
		for _, next := range nextStates {
			stats.Transitions++
			if stats.Transitions > limits.MaxTransitions {
				return searchStats{}, fmt.Errorf("transition cap %d exceeded", limits.MaxTransitions)
			}
			if _, seen := visited[next]; seen {
				continue
			}
			if len(visited) >= limits.MaxStates {
				return searchStats{}, fmt.Errorf("state cap %d exceeded", limits.MaxStates)
			}
			visited[next] = struct{}{}
			depth := current.depth + 1
			if depth > stats.MaxDepth {
				stats.MaxDepth = depth
			}
			queue = append(queue, item{state: next, depth: depth})
		}
	}
	stats.States = len(visited)
	return stats, nil
}

const (
	verdictPass              = "pass"
	verdictViolationDetected = "violation_detected"
	verdictContractFailed    = "contract_failed"
	verdictMutantMissed      = "mutant_missed"
)

// Result is one (model, arm) row. Counters holds every CSV violation counter,
// including zero values, and TotalViolations is their sum.
type Result struct {
	Model           string
	Arm             string
	ReachableStates int
	Transitions     int
	MaxDepth        int
	Counters        map[string]int
	TotalViolations int
	Verdict         string
}

func totalViolations(result Result) int {
	total := 0
	for _, name := range counterNames {
		total += result.Counters[name]
	}
	return total
}

func runExperiment() ([]Result, error) {
	if len(armSpecs) == 0 {
		return nil, fmt.Errorf("no arm specs registered")
	}
	rows := make([]Result, 0, len(armSpecs))
	seen := make(map[string]struct{}, len(armSpecs))
	for _, spec := range armSpecs {
		key := spec.Model + "/" + spec.Arm
		if _, duplicate := seen[key]; duplicate {
			return nil, fmt.Errorf("duplicate arm spec %s", key)
		}
		seen[key] = struct{}{}
		if (spec.Arm == armContract) == spec.ExpectsViolation {
			return nil, fmt.Errorf("invalid contract classification for %s", key)
		}
		primaryCounter, ok := modelCounters[spec.Model]
		if !ok {
			return nil, fmt.Errorf("model %q has no registered counter", spec.Model)
		}
		if !knownCounter(primaryCounter) {
			return nil, fmt.Errorf("model %q has unknown counter %q", spec.Model, primaryCounter)
		}
		if spec.Run == nil {
			return nil, fmt.Errorf("%s has no runner", key)
		}
		stats, err := spec.Run(spec.Arm)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", key, err)
		}
		counters := make(map[string]int, len(counterNames))
		for _, name := range counterNames {
			counters[name] = 0
		}
		counters[primaryCounter] = stats.Violations
		row := Result{
			Model:           spec.Model,
			Arm:             spec.Arm,
			ReachableStates: stats.States,
			Transitions:     stats.Transitions,
			MaxDepth:        stats.MaxDepth,
			Counters:        counters,
		}
		row.TotalViolations = totalViolations(row)
		switch {
		case !spec.ExpectsViolation && row.TotalViolations == 0:
			row.Verdict = verdictPass
		case !spec.ExpectsViolation:
			row.Verdict = verdictContractFailed
		case row.TotalViolations > 0:
			row.Verdict = verdictViolationDetected
		default:
			row.Verdict = verdictMutantMissed
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func validateCriteria(rows []Result) error {
	if len(rows) != len(armSpecs) {
		return fmt.Errorf("got %d rows, want %d", len(rows), len(armSpecs))
	}
	contractsByModel := make(map[string]int, len(modelCounters))
	for index, row := range rows {
		spec := armSpecs[index]
		if row.Model != spec.Model || row.Arm != spec.Arm {
			return fmt.Errorf("row %d is %s/%s, want %s/%s", index+1, row.Model, row.Arm, spec.Model, spec.Arm)
		}
		primaryCounter, ok := modelCounters[row.Model]
		if !ok {
			return fmt.Errorf("row %d model %q has no registered counter", index+1, row.Model)
		}
		if len(row.Counters) != len(counterNames) {
			return fmt.Errorf("%s/%s has %d counters, want %d", row.Model, row.Arm, len(row.Counters), len(counterNames))
		}
		sum := 0
		for _, name := range counterNames {
			value, exists := row.Counters[name]
			if !exists {
				return fmt.Errorf("%s/%s missing counter %q", row.Model, row.Arm, name)
			}
			if value < 0 {
				return fmt.Errorf("%s/%s counter %q is negative: %d", row.Model, row.Arm, name, value)
			}
			sum += value
		}
		if row.TotalViolations != sum {
			return fmt.Errorf("%s/%s total_violations=%d, want sum %d", row.Model, row.Arm, row.TotalViolations, sum)
		}
		if row.ReachableStates <= 0 || row.Transitions <= 0 || row.MaxDepth <= 0 {
			return fmt.Errorf("%s/%s has non-positive exploration counts: states=%d transitions=%d depth=%d",
				row.Model, row.Arm, row.ReachableStates, row.Transitions, row.MaxDepth)
		}
		if row.ReachableStates > maximumStates || row.Transitions > maximumTransitions || row.MaxDepth > maximumSearchDepth {
			return fmt.Errorf("%s/%s exceeds search bounds: states=%d transitions=%d depth=%d",
				row.Model, row.Arm, row.ReachableStates, row.Transitions, row.MaxDepth)
		}
		primary := row.Counters[primaryCounter]
		if !spec.ExpectsViolation {
			contractsByModel[row.Model]++
			if primary != 0 || row.TotalViolations != 0 || row.Verdict != verdictPass {
				return fmt.Errorf("%s/%s contract failed: %+v", row.Model, row.Arm, row)
			}
			continue
		}
		if primary <= 0 || row.TotalViolations <= 0 || row.Verdict != verdictViolationDetected {
			return fmt.Errorf("%s/%s negative control missed: primary=%d total=%d verdict=%s",
				row.Model, row.Arm, primary, row.TotalViolations, row.Verdict)
		}
	}
	if len(contractsByModel) != len(modelCounters) {
		return fmt.Errorf("got %d models with contract arms, want %d", len(contractsByModel), len(modelCounters))
	}
	for model := range modelCounters {
		if contractsByModel[model] != 1 {
			return fmt.Errorf("model %q has %d contract arms, want 1", model, contractsByModel[model])
		}
	}
	return nil
}

func csvHeader() []string {
	header := []string{"model", "arm", "reachable_states", "transitions", "max_depth"}
	header = append(header, counterNames...)
	header = append(header, "total_violations", "verdict")
	return header
}

func renderCSV(rows []Result) ([]byte, error) {
	if len(rows) == 0 {
		return nil, fmt.Errorf("no rows to render")
	}
	var buffer bytes.Buffer
	writer := csv.NewWriter(&buffer)
	if err := writer.Write(csvHeader()); err != nil {
		return nil, err
	}
	for _, row := range rows {
		record := make([]string, 0, len(csvHeader()))
		record = append(record,
			row.Model,
			row.Arm,
			strconv.Itoa(row.ReachableStates),
			strconv.Itoa(row.Transitions),
			strconv.Itoa(row.MaxDepth),
		)
		for _, name := range counterNames {
			value, ok := row.Counters[name]
			if !ok {
				return nil, fmt.Errorf("%s/%s missing counter %q", row.Model, row.Arm, name)
			}
			record = append(record, strconv.Itoa(value))
		}
		record = append(record, strconv.Itoa(row.TotalViolations), row.Verdict)
		if err := writer.Write(record); err != nil {
			return nil, err
		}
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

func writeCSV(path string, rows []Result) error {
	data, err := renderCSV(rows)
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

func main() {
	out := flag.String("out", "experiments/contract-model-v4/data/contract-model-v4.csv", "CSV output path")
	flag.Parse()
	rows, err := runExperiment()
	if err != nil {
		fmt.Fprintf(os.Stderr, "contract-model-v4: %v\n", err)
		os.Exit(1)
	}
	if err := validateCriteria(rows); err != nil {
		fmt.Fprintf(os.Stderr, "contract-model-v4: %v\n", err)
		os.Exit(1)
	}
	if err := writeCSV(*out, rows); err != nil {
		fmt.Fprintf(os.Stderr, "contract-model-v4: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("wrote %d rows to %s\n", len(rows), *out)
}
