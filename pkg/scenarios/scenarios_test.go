package scenarios

import (
	"bytes"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func TestReconcileUsesMeasuredShortfall(t *testing.T) {
	cards := fourCards()
	if cards[0].MeasuredAtMillis <= 0 {
		t.Fatalf("scenario card has no sample timestamp: %+v", cards[0])
	}
	gate := reconcile.Gate{MarginMiB: 512, MaxAgeMillis: 10_000, NowMillis: 1000}
	decision := gate.Check(eightPods()[0], cards[0])
	if decision.Admit {
		t.Fatal("expected the first pass to reject")
	}
	if decision.Reason != reconcile.ReasonMeasuredShortfall {
		t.Fatalf("reason = %q, want %q", decision.Reason, reconcile.ReasonMeasuredShortfall)
	}
}

func TestRunAll(t *testing.T) {
	var out bytes.Buffer
	if err := Run("all", &out); err != nil {
		t.Fatal(err)
	}
	lines := []string{
		"scenario=reconcile-gate stock_started=8/8 stock_startup_failures=4 gate_started=8/8 gate_startup_failures=0",
		"scenario=interference stock_sensitive=0/8 aware_sensitive=8/8",
		"scenario=reclaim active_before=1 reclaimed=1 free_mib=6144->8192",
		"scenario=ledger instantaneous=8.33pp cumulative=1.67pp",
		"scenario=real-gap H=0..6144 gap=1088+H spearman=1.0",
	}
	for _, line := range lines {
		if !strings.Contains(out.String(), line) {
			t.Fatalf("output is missing %q:\n%s", line, out.String())
		}
	}
}

func TestRunUnknown(t *testing.T) {
	var out bytes.Buffer
	if err := Run("missing", &out); err == nil {
		t.Fatal("expected an error for an unknown scenario")
	}
}

func TestNames(t *testing.T) {
	if len(Names()) != 9 {
		t.Fatalf("names = %v", Names())
	}
}

// TestDenseExactValues pins the published dense-scenario numbers. The line is
// also in hack/expected-demo.txt; these assertions make a silent drift fail
// the unit tests before the docs check.
func TestDenseExactValues(t *testing.T) {
	var buffer bytes.Buffer
	if err := Run("dense", &buffer); err != nil {
		t.Fatal(err)
	}
	output := buffer.String()
	for _, want := range []string{
		"scenario=dense pods=5000 cards=80 declared_started=5000 declared_startup_failures=8690 gate_started=5000 gate_startup_failures=0 scored_started=5000 scored_startup_failures=0",
		"dense-fill packing=off slice_peak=90.9% mem_peak=93.3% cards_peak=80 pods_per_card=7.3",
		"dense-fill packing=on slice_peak=91.1% mem_peak=93.5% cards_peak=80 pods_per_card=7.3",
		"dense-fairness packing=off stale=n/a cumulative=0.05pp",
		"dense-fairness packing=on stale=n/a cumulative=0.05pp",
	} {
		if !strings.Contains(output, want) {
			t.Fatalf("dense output misses %q:\n%s", want, output)
		}
	}
}
