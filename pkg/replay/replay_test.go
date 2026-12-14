package replay

import (
	"fmt"
	"testing"
)

func TestRunDeterministic(t *testing.T) {
	first := Run()
	second := Run()

	if first.Declared != second.Declared || first.Gate != second.Gate || first.Scored != second.Scored {
		t.Fatalf("trace results are not deterministic:\nfirst=%+v\nsecond=%+v", first, second)
	}
	if first.Fairness != second.Fairness {
		t.Fatalf("fairness results are not deterministic: %+v vs %+v", first.Fairness, second.Fairness)
	}
	if first.Declared.StartupFailures == 0 {
		t.Fatal("the declared-only path should hit at least one startup failure during the hidden hold")
	}
	if first.Gate.StartupFailures != 0 {
		t.Fatalf("the gate should not bind a startup failure, got %d", first.Gate.StartupFailures)
	}
	if first.Gate.Started == 0 || first.Scored.Started == 0 {
		t.Fatalf("expected placements, got gate=%d scored=%d", first.Gate.Started, first.Scored.Started)
	}
}

// TestRunExactValues pins the published trace numbers. evidence/README.md
// claims the trace lines are pinned by tests; these assertions are that pin.
func TestRunExactValues(t *testing.T) {
	results := Run()

	if results.Declared.StartupFailures != 1150 {
		t.Fatalf("declared startup failures = %d, want 1150", results.Declared.StartupFailures)
	}
	for name, path := range map[string]PathResult{
		"gate":   results.Gate,
		"scored": results.Scored,
	} {
		if path.Started != 1000 || path.StartupFailures != 0 {
			t.Fatalf("%s = %+v, want started 1000 and 0 startup failures", name, path)
		}
	}
	if results.Declared.Started != 1000 {
		t.Fatalf("declared started = %d, want 1000", results.Declared.Started)
	}
	if got := fmt.Sprintf("%.2f", results.Fairness.StalePP); got != "0.00" {
		t.Fatalf("stale fairness = %s pp, want 0.00", got)
	}
	if got := fmt.Sprintf("%.2f", results.Fairness.CumulativePP); got != "2.95" {
		t.Fatalf("cumulative fairness = %s pp, want 2.95", got)
	}
}
