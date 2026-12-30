package contract

import (
	"strings"
	"testing"
)

// TestActiveLoopObservabilityTemplatesAndScript guards observer readiness,
// ServiceMonitor metrics endpoints, active-loop PrometheusRule branches, and
// the render verification script.
func TestActiveLoopObservabilityTemplatesAndScript(t *testing.T) {
	base := "deploy/helm/gpu-reconcile-scheduler/templates/"
	observer := readFixtureFile(t, base+"active-loop-observer.yaml")
	for _, want := range []string{
		"readinessProbe:\n            httpGet:\n              path: /readyz\n              port: metrics",
		"livenessProbe:\n            httpGet:\n              path: /healthz\n              port: metrics",
		"prometheus.io/scrape: \"true\"",
		"prometheus.io/port: \"{{ $metricsPort }}\"",
		"prometheus.io/path: \"/metrics\"",
		"- name: metrics",
		"-metrics-addr=0.0.0.0:{{ $metricsPort }}",
	} {
		if !strings.Contains(observer, want) {
			t.Errorf("active-loop-observer.yaml is missing %q", want)
		}
	}

	monitor := readFixtureFile(t, base+"servicemonitor.yaml")
	for _, want := range []string{
		"jobLabel: app.kubernetes.io/component",
		"selector:",
		"{{- include \"gpu-reconcile-scheduler.selectorLabels\" . | nindent 6 }}",
		"- port: http",
		"- port: metrics",
		"path: /metrics",
		"interval: {{ .Values.observability.serviceMonitor.interval }}",
		"scheme: https",
		"tlsConfig:",
		"{{- toYaml .Values.observability.serviceMonitor.tlsConfig | nindent 8 }}",
	} {
		if !strings.Contains(monitor, want) {
			t.Errorf("servicemonitor.yaml is missing %q", want)
		}
	}
	if strings.Count(monitor, "path: /metrics") < 2 {
		t.Error("servicemonitor.yaml must configure /metrics for both http and metrics endpoints")
	}

	rule := readFixtureFile(t, base+"prometheusrule.yaml")
	for _, want := range []string{
		"or .Values.admission.enabled .Values.activeLoop.enabled",
		"or (not .Values.admission.enabled) .Values.activeLoop.enabled",
		"gpu-reconcile-scheduler-active-loop",
		"alert: LeaseGateControllerDown",
		"alert: LeaseGateControllerNotReady",
		"alert: ObserverDown",
		"alert: ObserverNotReady",
		`up{job="lease-gate-controller"} == 0`,
		"lease_gate_controller_ready == 0",
		`up{job="observer"} == 0`,
		"lease_controller_ready == 0",
		"runbook.md#leasegatecontrollerdown",
		"runbook.md#leasegatecontrollernotready",
		"runbook.md#observerdown",
		"runbook.md#observernotready",
	} {
		if !strings.Contains(rule, want) {
			t.Errorf("prometheusrule.yaml is missing %q", want)
		}
	}

	script := readFixtureFile(t, "hack/verify-active-loop-observability.sh")
	for _, want := range []string{
		"helm template",
		"observability.serviceMonitor.enabled=true",
		"observability.prometheusRule.enabled=true",
		"port: metrics",
		`assert readiness == {"path": "/readyz", "port": "metrics"}`,
		"tlsConfig",
		"LeaseGateControllerDown",
		"ObserverNotReady",
		"prometheus.io/port",
		"gpu-reconcile-scheduler-active-loop",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("hack/verify-active-loop-observability.sh is missing %q", want)
		}
	}
}

// TestActiveLoopObservabilityDocsRulesAndDashboard guards the documented
// metrics, runbook anchors, static rule parity, and Operations dashboard row.
func TestActiveLoopObservabilityDocsRulesAndDashboard(t *testing.T) {
	metricsDoc := readFixtureFile(t, "docs/operations/metrics.md")
	for _, want := range []string{
		"`lease_controller_ready`",
		"`lease_controller_reconcile_total`",
		"`lease_controller_actions_total`",
		"`lease_controller_errors_total`",
		"`lease_controller_evidence_blocked_total`",
		"`lease_gate_controller_ready`",
		"`lease_gate_controller_reconcile_total`",
		"`lease_gate_controller_webhook_requests_total`",
		"`lease_gate_controller_unscheduled_timeout_total`",
		"`lease_gate_controller_terminal_create_replays_total`",
		"9093",
		"9094",
		"port: metrics",
		"/readyz",
		"leaseGateController.metricsPort",
		"leaseController.metricsPort",
	} {
		if !strings.Contains(metricsDoc, want) {
			t.Errorf("docs/operations/metrics.md is missing %q", want)
		}
	}

	observabilityDoc := readFixtureFile(t, "docs/operations/observability.md")
	for _, want := range []string{
		"Active loop discovery and alerting",
		"lease-gate-controller",
		"observer",
		"lease_controller_ready",
		"lease_gate_controller_ready",
		"port: metrics",
		"LeaseGateControllerDown",
		"LeaseGateControllerNotReady",
		"ObserverDown",
		"ObserverNotReady",
		"hack/verify-active-loop-observability.sh",
	} {
		if !strings.Contains(observabilityDoc, want) {
			t.Errorf("docs/operations/observability.md is missing %q", want)
		}
	}

	runbook := readFixtureFile(t, "docs/operations/runbook.md")
	for _, heading := range []string{
		"## LeaseGateControllerDown",
		"## LeaseGateControllerNotReady",
		"## ObserverDown",
		"## ObserverNotReady",
	} {
		if !strings.Contains(runbook, heading) {
			t.Errorf("docs/operations/runbook.md is missing %q", heading)
		}
	}

	rules := readFixtureFile(t, "deploy/prometheus/rules.yaml")
	for _, want := range []string{
		"name: gpu-reconcile-scheduler-active-loop",
		"alert: LeaseGateControllerDown",
		"alert: LeaseGateControllerNotReady",
		"alert: ObserverDown",
		"alert: ObserverNotReady",
		`up{job="lease-gate-controller"} == 0`,
		"lease_gate_controller_ready == 0",
		`up{job="observer"} == 0`,
		"lease_controller_ready == 0",
	} {
		if !strings.Contains(rules, want) {
			t.Errorf("deploy/prometheus/rules.yaml is missing %q", want)
		}
	}

	dashboard := readFixtureFile(t, "deploy/dashboards/operations.json")
	for _, want := range []string{
		`lease_gate_controller_ready`,
		`lease_gate_controller_webhook_requests_total`,
		`lease_gate_controller_reconcile_total`,
		`lease_controller_ready`,
		`lease_controller_actions_total`,
		`lease_controller_evidence_blocked_total`,
		`lease_controller_errors_total`,
		`Active loop`,
	} {
		if !strings.Contains(dashboard, want) {
			t.Errorf("deploy/dashboards/operations.json is missing %q", want)
		}
	}
}
