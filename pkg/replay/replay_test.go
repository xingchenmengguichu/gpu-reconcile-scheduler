package replay

import "testing"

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
