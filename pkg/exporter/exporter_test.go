package exporter

import (
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
)

func TestRunOnce(t *testing.T) {
	registry := metrics.New()
	New(registry).RunOnce(1_000_000)

	var b strings.Builder
	if err := registry.WritePrometheus(&b); err != nil {
		t.Fatal(err)
	}
	out := b.String()

	want := []string{
		`execute_bind_total{card="card-0",node="node-0"} 2`,
		`execute_bind_failures_total{reason="measured_shortfall"} 8`,
		`evaluate_completed_total{tenant="a"} 4`,
		`evaluate_startup_failures_total 0`,
		`lease_reclaimed_total{reason="idle"} 1`,
		`lease_terminal_total{state="released"} 8`,
		`lease_terminal_total{state="expired"} 1`,
		`lease_active_total{tenant="a"} 0`,
		"governance_share_deviation_pp ",
		`governance_tenant_share_deviation_pp{tenant="a"}`,
		`governance_ledger_entries_total{tenant="a"}`,
	}
	for _, line := range want {
		if !strings.Contains(out, line) {
			t.Fatalf("metrics output is missing %q:\n%s", line, out)
		}
	}
}
