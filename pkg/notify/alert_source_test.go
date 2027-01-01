package notify

import (
	"sort"
	"strings"
	"testing"
	"time"
)

func TestAlertFromEventDefaultsAndRedaction(t *testing.T) {
	types := SupportedAlertEventTypes()
	if len(types) == 0 {
		t.Fatal("no supported alert event types")
	}
	if !sort.StringsAreSorted(types) {
		t.Fatalf("supported alert event types are not sorted: %v", types)
	}
	for _, eventType := range types {
		t.Run(eventType, func(t *testing.T) {
			alert, err := AlertFromEvent(AlertEvent{
				ID:               "event-1",
				Type:             eventType,
				ObservedAtMillis: 1700000000000,
				Detail:           "webhook https://example.invalid/hook token=secretvalue",
			})
			if err != nil {
				t.Fatalf("AlertFromEvent: %v", err)
			}
			if alert.ID != "event-1" || alert.Type == "" || alert.Severity == "" || alert.Status != "firing" ||
				alert.Source == "" || alert.Summary == "" || alert.RunbookRef == "" || alert.TemplateVersion != FeishuTemplateVersion {
				t.Fatalf("unexpected alert defaults: %+v", alert)
			}
			if strings.Contains(alert.Detail, "secretvalue") || strings.Contains(alert.Detail, "example.invalid") {
				t.Fatalf("alert detail was not redacted: %q", alert.Detail)
			}
			if err := alert.Validate(); err != nil {
				t.Fatalf("normalized alert invalid: %v", err)
			}
		})
	}
	explicit, err := AlertFromEvent(AlertEvent{
		ID:               "event-explicit",
		Type:             "admission_failure",
		Severity:         "info",
		Status:           "resolved",
		DedupeKey:        "admission:node-a",
		Source:           "custom",
		Cluster:          "cluster-a",
		Region:           "region-a",
		Zone:             "zone-a",
		Node:             "node-a",
		CardID:           "card-a",
		LeaseID:          "lease-a",
		ObservedAtMillis: 1700000000000,
		Summary:          "Explicit summary",
		Detail:           "detail",
		RunbookRef:       "runbook",
	})
	if err != nil {
		t.Fatal(err)
	}
	if explicit.Type != "admission_failure" || explicit.Severity != "info" || explicit.Status != "resolved" ||
		explicit.DedupeKey != "admission:node-a" || explicit.Source != "custom" ||
		explicit.Summary != "Explicit summary" || explicit.RunbookRef != "runbook" {
		t.Fatalf("explicit fields not preserved: %+v", explicit)
	}
	for name, event := range map[string]AlertEvent{
		"missing id":       {Type: "lease_stale", ObservedAtMillis: 1700000000000},
		"missing type":     {ID: "event-1", ObservedAtMillis: 1700000000000},
		"unknown type":     {ID: "event-1", Type: "unknown", ObservedAtMillis: 1700000000000},
		"missing observed": {ID: "event-1", Type: "lease_stale"},
	} {
		if _, err := AlertFromEvent(event); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestDispatchAlertEventAppliesPolicyBeforeOutbox(t *testing.T) {
	dir := t.TempDir()
	outbox, err := NewOutbox(dir+"/outbox.json", nil)
	if err != nil {
		t.Fatal(err)
	}
	suppressor, err := NewAlertSuppressor(dir+"/suppressor.json", time.Minute, []AlertSuppressionRule{
		{AlertType: "operation_failure", Source: "operations", Node: "node-silenced", UntilMillis: 4102444800000},
	})
	if err != nil {
		t.Fatal(err)
	}
	nowMillis := int64(1700000000000)
	event := AlertEvent{
		ID:               "event-dispatch",
		Type:             "catalog_conflict",
		ObservedAtMillis: nowMillis,
		Cluster:          "local",
		Node:             "node-a",
		CardID:           "card-a",
	}
	first, err := DispatchAlertEvent(outbox, suppressor, event, nowMillis)
	if err != nil {
		t.Fatal(err)
	}
	if !first.Decision.Allowed || !first.Enqueued || first.Duplicate || first.MessageID == "" {
		t.Fatalf("first dispatch = %+v", first)
	}
	second, err := DispatchAlertEvent(outbox, suppressor, event, nowMillis+1000)
	if err != nil {
		t.Fatal(err)
	}
	if second.Decision.Allowed || second.Decision.Reason != "cooldown" || second.Enqueued {
		t.Fatalf("second dispatch = %+v", second)
	}
	escalated := event
	escalated.Severity = "critical"
	third, err := DispatchAlertEvent(outbox, suppressor, escalated, nowMillis+2000)
	if err != nil {
		t.Fatal(err)
	}
	if !third.Decision.Allowed || third.Decision.Reason != "severity_escalation" {
		t.Fatalf("escalated dispatch = %+v", third)
	}
	silencedEvent := AlertEvent{
		ID:               "event-silenced",
		Type:             "operation_failure",
		ObservedAtMillis: nowMillis,
		Node:             "node-silenced",
		Summary:          "Operation failure",
	}
	silenced, err := DispatchAlertEvent(outbox, suppressor, silencedEvent, nowMillis)
	if err != nil {
		t.Fatal(err)
	}
	if silenced.Decision.Allowed || silenced.Decision.Reason != "silenced" || silenced.Enqueued {
		t.Fatalf("silenced dispatch = %+v", silenced)
	}
	if len(outbox.Messages()) != 1 {
		t.Fatalf("outbox messages = %d, want 1", len(outbox.Messages()))
	}
}
