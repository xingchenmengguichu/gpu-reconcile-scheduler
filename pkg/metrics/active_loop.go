package metrics

// Active-loop controller and observer metrics are registered through these
// helpers so the metric-name contract is visible to the repository's metric
// scanner and documentation tests.
func SetLeaseControllerReady(r *Registry, value float64) {
	if r != nil {
		r.Set("lease_controller_ready", nil, value)
	}
}

func AddLeaseControllerReconcile(r *Registry, outcome string) {
	if r != nil {
		r.Add("lease_controller_reconcile_total", Labels{"outcome": outcome}, 1)
	}
}

func AddLeaseControllerAction(r *Registry, action, outcome string) {
	if r != nil {
		r.Add("lease_controller_actions_total", Labels{"action": action, "outcome": outcome}, 1)
	}
}

func AddLeaseControllerError(r *Registry, operation string) {
	if r != nil {
		r.Add("lease_controller_errors_total", Labels{"operation": operation}, 1)
	}
}

func AddLeaseControllerEvidenceBlocked(r *Registry, action, reason string) {
	if r != nil {
		r.Add("lease_controller_evidence_blocked_total", Labels{"action": action, "reason": reason}, 1)
	}
}

func SetLeaseGateControllerReady(r *Registry, value float64) {
	if r != nil {
		r.Set("lease_gate_controller_ready", nil, value)
	}
}

func AddLeaseGateControllerReconcile(r *Registry, outcome string) {
	if r != nil {
		r.Add("lease_gate_controller_reconcile_total", Labels{"outcome": outcome}, 1)
	}
}

func AddLeaseGateControllerWebhookRequest(r *Registry, outcome string) {
	if r != nil {
		r.Add("lease_gate_controller_webhook_requests_total", Labels{"outcome": outcome}, 1)
	}
}

func AddLeaseGateControllerUnscheduledTimeout(r *Registry, leaseState string) {
	if r != nil {
		r.Add("lease_gate_controller_unscheduled_timeout_total", Labels{"lease_state": leaseState}, 1)
	}
}

func AddLeaseGateControllerTerminalCreateReplay(r *Registry, outcome string) {
	if r != nil {
		r.Add("lease_gate_controller_terminal_create_replays_total", Labels{"outcome": outcome}, 1)
	}
}
