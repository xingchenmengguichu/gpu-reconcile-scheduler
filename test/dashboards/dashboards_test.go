// Package dashboards validates the Grafana dashboard JSON that ships with the
// deployment skeletons.
package dashboards

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

type target struct {
	Expr string `json:"expr"`
}

type panel struct {
	ID          int      `json:"id"`
	Type        string   `json:"type"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Targets     []target `json:"targets"`
	GridPos     struct {
		H int `json:"h"`
		W int `json:"w"`
		X int `json:"x"`
		Y int `json:"y"`
	} `json:"gridPos"`
}

type variable struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

type link struct {
	Type string   `json:"type"`
	Tags []string `json:"tags"`
}

type dashboard struct {
	Title       string  `json:"title"`
	UID         string  `json:"uid"`
	Description string  `json:"description"`
	Panels      []panel `json:"panels"`
	Templating  struct {
		List []variable `json:"list"`
	} `json:"templating"`
	Links []link `json:"links"`
}

// metricLabels is the label contract for every metric a dashboard may query.
// It mirrors docs/operations/metrics.md; a new metric or label must be added
// here before a panel can use it.
var metricLabels = map[string]map[string]bool{
	"extender_requests_total":                             {"method": true},
	"extender_errors_total":                               {"method": true},
	"extender_request_duration_seconds_bucket":            {"method": true, "le": true},
	"reconcile_decisions_total":                           {"decision": true, "reason": true, "node": true, "card": true},
	"reconcile_gap_mib":                                   {"node": true, "card": true},
	"directory_stale_cards":                               {"node": true, "card": true},
	"feasibility_rejections_total":                        {"reason": true, "node": true, "card": true},
	"execute_bind_total":                                  {"node": true, "card": true},
	"execute_bind_failures_total":                         {"reason": true},
	"evaluate_completed_total":                            {"tenant": true},
	"evaluate_startup_failures_total":                     {},
	"lease_active_total":                                  {"tenant": true},
	"lease_reclaimed_total":                               {"reason": true},
	"lease_terminal_total":                                {"state": true},
	"governance_share_deviation_pp":                       {},
	"governance_tenant_share_deviation_pp":                {"tenant": true},
	"governance_ledger_entries_total":                     {"tenant": true},
	"config_revision":                                     {},
	"feature_enabled":                                     {"feature": true},
	"telemetry_free_mib":                                  {"node": true, "card": true},
	"telemetry_used_mib":                                  {"node": true, "card": true},
	"telemetry_stale_cards":                               {"node": true, "card": true},
	"telemetry_sample_age_seconds":                        {"node": true, "card": true},
	"telemetry_cards":                                     {"node": true},
	"telemetry_snapshot_timestamp_seconds":                {},
	"telemetry_load_errors_total":                         {},
	"inventory_load_errors_total":                         {},
	"up":                                                  {"job": true, "instance": true},
	"admission_requests_total":                            {"method": true},
	"admission_errors_total":                              {"method": true, "code": true},
	"admission_request_duration_seconds_bucket":           {"method": true, "le": true},
	"admission_leases":                                    {"state": true},
	"admission_journal_epoch":                             {},
	"admission_journal_revision":                          {},
	"admission_ready":                                     {},
	"reservation_queue_requests":                          {},
	"reservation_bookings":                                {"state": true},
	"reservation_queue_max_wait_millis":                   {},
	"reservation_queue_max_idle_gap_millis":               {},
	"reservation_hold_total":                              {"outcome": true},
	"reservation_events_total":                            {"kind": true},
	"reservation_activation_total":                        {"outcome": true},
	"reservation_reminders_total":                         {"outcome": true},
	"reservation_lease_terminal_total":                    {"state": true},
	"notification_outbox_messages":                        {"state": true},
	"notification_delivery_total":                         {"outcome": true},
	"reservation_controller_errors_total":                 {"operation": true},
	"reservation_controller_reconcile_total":              {"outcome": true},
	"lease_gate_controller_ready":                         {},
	"lease_gate_controller_reconcile_total":               {"outcome": true},
	"lease_gate_controller_webhook_requests_total":        {"outcome": true},
	"lease_gate_controller_unscheduled_timeout_total":     {"lease_state": true},
	"lease_gate_controller_terminal_create_replays_total": {"outcome": true},
	"lease_controller_ready":                              {},
	"lease_controller_reconcile_total":                    {"outcome": true},
	"lease_controller_actions_total":                      {"action": true, "outcome": true},
	"lease_controller_errors_total":                       {"operation": true},
	"lease_controller_evidence_blocked_total":             {"action": true, "reason": true},
	"scheduler:extender_error_ratio:5m":                   {},
	"scheduler:extender_request_rate:5m":                  {},
	"scheduler:reconcile_reject_ratio:5m":                 {},
	"scheduler:admission_error_ratio:5m":                  {},
	"scheduler:admission_request_rate:5m":                 {},
}

var labelPattern = regexp.MustCompile(`([a-zA-Z_][a-zA-Z0-9_]*)\s*=~?\s*"`)

// checkExpression verifies that every metric selector in a PromQL expression
// names a known metric and uses only labels declared for that metric.
func checkExpression(expr string) string {
	found := false
	for metric, allowed := range metricLabels {
		index := strings.Index(expr, metric)
		if index < 0 {
			continue
		}
		found = true
		rest := expr[index+len(metric):]
		if !strings.HasPrefix(strings.TrimSpace(rest), "{") {
			continue
		}
		open := strings.Index(rest, "{")
		close := strings.Index(rest, "}")
		if open < 0 || close < open {
			continue
		}
		for _, match := range labelPattern.FindAllStringSubmatch(rest[open:close], -1) {
			if !allowed[match[1]] {
				return "metric " + metric + " has no label " + match[1]
			}
		}
	}
	if !found {
		return "expression does not reference a known metric"
	}
	return ""
}

// TestOperationsDashboardUsesAdmissionLeaseMetrics guards the active-loop
// truth boundary: the lease panel uses admission_leases, and reference
// exporter metrics may only appear in panels that label them as reference or
// simulator data.
func TestOperationsDashboardUsesAdmissionLeaseMetrics(t *testing.T) {
	path := filepath.Join("..", "..", "deploy", "dashboards", "operations.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "sum by (state) (admission_leases)") {
		t.Fatal("operations.json does not query admission_leases by state")
	}
	if !strings.Contains(string(data), `"title": "Active leases by state"`) {
		t.Fatal("operations.json has no Active leases by state panel")
	}
	var d dashboard
	if err := json.Unmarshal(data, &d); err != nil {
		t.Fatal(err)
	}
	for _, p := range d.Panels {
		for _, target := range p.Targets {
			if !strings.Contains(target.Expr, "lease_active_total") &&
				!strings.Contains(target.Expr, "lease_reclaimed_total") {
				continue
			}
			description := strings.ToLower(p.Description)
			if !strings.Contains(description, "reference") && !strings.Contains(description, "simulator") {
				t.Errorf("panel %q uses reference exporter metrics without a reference/simulator label: %s", p.Title, target.Expr)
			}
		}
	}
}

func TestDashboards(t *testing.T) {
	paths, err := filepath.Glob(filepath.Join("..", "..", "deploy", "dashboards", "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != 4 {
		t.Fatalf("dashboard count = %d, want 4", len(paths))
	}

	uids := make(map[string]bool)
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var d dashboard
		if err := json.Unmarshal(data, &d); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		if d.Title == "" || d.UID == "" || d.Description == "" {
			t.Fatalf("%s: missing title, uid, or description", path)
		}
		if uids[d.UID] {
			t.Fatalf("%s: duplicate uid %q", path, d.UID)
		}
		uids[d.UID] = true

		ids := make(map[int]bool)
		hasDatasource := false
		for _, v := range d.Templating.List {
			if v.Type == "datasource" {
				hasDatasource = true
			}
		}
		if !hasDatasource {
			t.Fatalf("%s: no datasource variable", path)
		}

		for _, p := range d.Panels {
			if ids[p.ID] {
				t.Fatalf("%s: duplicate panel id %d", path, p.ID)
			}
			ids[p.ID] = true
			if p.GridPos.W <= 0 || p.GridPos.H <= 0 || p.GridPos.X+p.GridPos.W > 24 {
				t.Fatalf("%s: panel %q has invalid grid %+v", path, p.Title, p.GridPos)
			}
			if p.Type != "row" && p.Type != "text" && p.Description == "" {
				t.Fatalf("%s: panel %q has no description", path, p.Title)
			}
			for _, target := range p.Targets {
				if target.Expr == "" {
					continue
				}
				if problem := checkExpression(target.Expr); problem != "" {
					t.Fatalf("%s: panel %q: %s: %s", path, p.Title, problem, target.Expr)
				}
			}
		}

		hasDropdown := false
		for _, l := range d.Links {
			if l.Type == "dashboards" && len(l.Tags) > 0 {
				hasDropdown = true
			}
		}
		if !hasDropdown {
			t.Fatalf("%s: no dashboard dropdown link", path)
		}
	}
}
