// Command contract-model-v3 explores bounded strict-refinement transition
// models and constructed negative-control mutants.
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
	armContract = "contract"
	armPolicy   = "mutant_drop_policy_on_reopen"
	armEvidence = "mutant_accept_prestart_evidence"
	armSlice    = "mutant_ignore_slice_accounting"
	armWindow   = "mutant_ignore_activation_window"
	maxStates   = 200000
	maxDepth    = 64
)

type result struct {
	Model       string
	Arm         string
	States      int
	Transitions int
	MaxDepth    int
	Violations  int
	Verdict     string
}

var header = []string{"model", "arm", "reachable_states", "transitions", "max_depth", "violations", "verdict"}

func explore[S comparable](start S, expand func(S) []S, violation func(S) bool) (int, int, int, int, error) {
	type item struct {
		state S
		depth int
	}
	visited := map[S]struct{}{start: {}}
	queue := []item{{state: start}}
	transitions, maxDepthSeen, violations := 0, 0, 0
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		if len(visited) > maxStates || current.depth > maxDepth {
			return 0, 0, 0, 0, fmt.Errorf("model bounds exceeded (states=%d depth=%d)", len(visited), current.depth)
		}
		if violation(current.state) {
			violations++
		}
		nextStates := expand(current.state)
		for _, next := range nextStates {
			if current.depth >= maxDepth {
				return 0, 0, 0, 0, fmt.Errorf("model depth bound reached")
			}
			transitions++
			if current.depth+1 > maxDepthSeen {
				maxDepthSeen = current.depth + 1
			}
			if _, ok := visited[next]; ok {
				continue
			}
			visited[next] = struct{}{}
			queue = append(queue, item{state: next, depth: current.depth + 1})
		}
	}
	return len(visited), transitions, maxDepthSeen, violations, nil
}

type policyState struct {
	Policy, EverStrict, Reopened, Active, Done bool
}

func explorePolicy(mutant bool) (int, int, int, int, error) {
	return explore(policyState{},
		func(s policyState) []policyState {
			var next []policyState
			if !s.EverStrict {
				n := s
				n.Policy, n.EverStrict = true, true
				next = append(next, n)
			}
			if !s.Active && !s.Done {
				n := s
				n.Active = true
				next = append(next, n)
			}
			if !s.Reopened {
				n := s
				n.Reopened = true
				if mutant {
					n.Policy = false
				}
				next = append(next, n)
			}
			if s.Active && !s.Done && !s.Policy {
				n := s
				n.Active, n.Done = false, true
				next = append(next, n)
			}
			return next
		},
		func(s policyState) bool { return s.EverStrict && s.Reopened && !s.Policy },
	)
}

type evidenceState struct {
	Observed int // 0 none, 1 pre-start, 2 valid
	Released bool
}

func exploreEvidence(mutant bool) (int, int, int, int, error) {
	return explore(evidenceState{},
		func(s evidenceState) []evidenceState {
			var next []evidenceState
			if s.Observed == 0 {
				pre := s
				pre.Observed = 1
				valid := s
				valid.Observed = 2
				next = append(next, pre, valid)
			}
			if s.Observed != 0 && !s.Released {
				if mutant || s.Observed == 2 {
					n := s
					n.Released = true
					next = append(next, n)
				}
			}
			return next
		},
		func(s evidenceState) bool { return s.Released && s.Observed != 2 },
	)
}

type sliceState struct {
	Known    bool
	Measured int
	Pod      int
	Admitted bool
}

func exploreSlice(mutant bool) (int, int, int, int, error) {
	return explore(sliceState{},
		func(s sliceState) []sliceState {
			if s.Admitted {
				return nil
			}
			var next []sliceState
			if !s.Known {
				n := s
				n.Known = true
				next = append(next, n)
			}
			n := s
			n.Measured = (n.Measured + 1) % 3
			next = append(next, n)
			n = s
			n.Pod = (n.Pod + 1) % 3
			next = append(next, n)
			safe := s.Known && s.Measured+s.Pod <= 2
			if mutant || safe {
				n := s
				n.Admitted = true
				next = append(next, n)
			}
			return next
		},
		func(s sliceState) bool { return s.Admitted && (!s.Known || s.Measured+s.Pod > 2) },
	)
}

type windowState struct {
	Now, End int
	Active   bool
	Late     bool
}

func exploreWindow(mutant bool) (int, int, int, int, error) {
	return explore(windowState{Now: 0, End: 1},
		func(s windowState) []windowState {
			var next []windowState
			if s.Now < 2 {
				n := s
				n.Now++
				next = append(next, n)
			}
			if !s.Active {
				if mutant || s.Now < s.End {
					n := s
					n.Active = true
					n.Late = s.Now >= s.End
					next = append(next, n)
				}
			}
			return next
		},
		func(s windowState) bool { return s.Active && s.Late },
	)
}

func runExperiment() ([]result, error) {
	specs := []struct {
		model, arm, mutant string
		run                func(bool) (int, int, int, int, error)
	}{
		{"durable_policy", armContract, "", func(m bool) (int, int, int, int, error) { return explorePolicy(false) }},
		{"durable_policy", armPolicy, armPolicy, explorePolicy},
		{"evidence_bounds", armContract, "", func(m bool) (int, int, int, int, error) { return exploreEvidence(false) }},
		{"evidence_bounds", armEvidence, armEvidence, exploreEvidence},
		{"slice_accounting", armContract, "", func(m bool) (int, int, int, int, error) { return exploreSlice(false) }},
		{"slice_accounting", armSlice, armSlice, exploreSlice},
		{"activation_window", armContract, "", func(m bool) (int, int, int, int, error) { return exploreWindow(false) }},
		{"activation_window", armWindow, armWindow, exploreWindow},
	}
	rows := make([]result, 0, len(specs))
	for _, spec := range specs {
		states, transitions, depth, violations, err := spec.run(spec.mutant != "")
		if err != nil {
			return nil, fmt.Errorf("%s/%s: %w", spec.model, spec.arm, err)
		}
		verdict := "pass"
		if spec.mutant == "" && violations != 0 {
			verdict = "contract_failed"
		} else if spec.mutant != "" {
			if violations > 0 {
				verdict = "violation_detected"
			} else {
				verdict = "mutant_missed"
			}
		}
		rows = append(rows, result{
			Model: spec.model, Arm: spec.arm, States: states,
			Transitions: transitions, MaxDepth: depth, Violations: violations, Verdict: verdict,
		})
	}
	return rows, nil
}

func validateCriteria(rows []result) error {
	if len(rows) != 8 {
		return fmt.Errorf("got %d rows, want 8", len(rows))
	}
	for _, r := range rows {
		if r.States <= 0 || r.Transitions <= 0 || r.MaxDepth <= 0 {
			return fmt.Errorf("empty model exploration: %+v", r)
		}
		if r.Arm == armContract {
			if r.Violations != 0 || r.Verdict != "pass" {
				return fmt.Errorf("contract arm violations: %+v", r)
			}
		} else if r.Violations == 0 || r.Verdict != "violation_detected" {
			return fmt.Errorf("mutant missed: %+v", r)
		}
	}
	return nil
}

func renderCSV(rows []result) ([]byte, error) {
	var buffer bytes.Buffer
	writer := csv.NewWriter(&buffer)
	if err := writer.Write(header); err != nil {
		return nil, err
	}
	for _, r := range rows {
		record := []string{
			r.Model, r.Arm, strconv.Itoa(r.States), strconv.Itoa(r.Transitions),
			strconv.Itoa(r.MaxDepth), strconv.Itoa(r.Violations), r.Verdict,
		}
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

func writeCSV(path string, rows []result) error {
	data, err := renderCSV(rows)
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

func main() {
	out := flag.String("out", "experiments/contract-model-v3/data/contract-model-v3.csv", "CSV output path")
	flag.Parse()
	rows, err := runExperiment()
	if err != nil {
		fmt.Fprintf(os.Stderr, "contract-model-v3: %v\n", err)
		os.Exit(1)
	}
	if err := validateCriteria(rows); err != nil {
		fmt.Fprintf(os.Stderr, "contract-model-v3: %v\n", err)
		os.Exit(1)
	}
	if err := writeCSV(*out, rows); err != nil {
		fmt.Fprintf(os.Stderr, "contract-model-v3: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("wrote %d rows to %s\n", len(rows), *out)
}
