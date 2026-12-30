package metrics

import (
	"strings"
	"testing"
)

func TestActiveLoopMetricHelpers(t *testing.T) {
	registry := New()
	SetLeaseControllerReady(registry, 1)
	AddLeaseControllerReconcile(registry, "ok")
	AddLeaseControllerAction(registry, "complete", "ok")
	AddLeaseControllerError(registry, "live_leases")
	AddLeaseControllerEvidenceBlocked(registry, "observe", "pod_replaced")
	SetLeaseGateControllerReady(registry, 1)
	AddLeaseGateControllerReconcile(registry, "ok")
	AddLeaseGateControllerWebhookRequest(registry, "allowed")
	AddLeaseGateControllerUnscheduledTimeout(registry, "active")
	AddLeaseGateControllerTerminalCreateReplay(registry, "recovered")

	var out strings.Builder
	if err := registry.WritePrometheus(&out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"lease_controller_ready 1",
		`lease_controller_reconcile_total{outcome="ok"} 1`,
		`lease_controller_actions_total{action="complete",outcome="ok"} 1`,
		`lease_controller_errors_total{operation="live_leases"} 1`,
		`lease_controller_evidence_blocked_total{action="observe",reason="pod_replaced"} 1`,
		"lease_gate_controller_ready 1",
		`lease_gate_controller_reconcile_total{outcome="ok"} 1`,
		`lease_gate_controller_webhook_requests_total{outcome="allowed"} 1`,
		`lease_gate_controller_unscheduled_timeout_total{lease_state="active"} 1`,
		`lease_gate_controller_terminal_create_replays_total{outcome="recovered"} 1`,
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("metrics output is missing %q:\n%s", want, out.String())
		}
	}
}
