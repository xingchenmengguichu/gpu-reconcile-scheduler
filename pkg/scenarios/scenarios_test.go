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
		"scenario=reconcile-gate stock_placed=4/8 stock_unplaced=4 reconcile_placed=8/8 reconcile_unplaced=0",
		"scenario=interference stock_sensitive=0/8 aware_sensitive=8/8",
		"scenario=reclaim active_before=1 reclaimed=1 free_mib=6144->8192",
		"scenario=ledger instantaneous=8.33pp cumulative=1.67pp",
		"scenario=real-gap H=0..6144 gap=1088+H spearman=1.0",
		"scenario=preempt feasible=true victims=1 order=lease-2",
		"scenario=gang placed=4 rolled_back=0",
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
	if len(Names()) != 7 {
		t.Fatalf("names = %v", Names())
	}
}
