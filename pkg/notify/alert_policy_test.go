package notify

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func policyTestAlert(id string) Alert {
	alert := sampleAlert()
	alert.ID = id
	alert.DedupeKey = ""
	alert.ObservedAtMillis = 10_000
	return alert
}

func TestAlertSuppressorCooldownEscalationResolvedAndPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "suppressor.json")
	suppressor, err := NewAlertSuppressor(path, time.Minute, nil)
	if err != nil {
		t.Fatal(err)
	}
	first := policyTestAlert("event-1")
	decision, err := suppressor.Evaluate(first, 10_000)
	if err != nil || !decision.Allowed || decision.Reason != "allowed" {
		t.Fatalf("first decision = %+v, %v", decision, err)
	}
	second := policyTestAlert("event-2")
	decision, err = suppressor.Evaluate(second, 10_500)
	if err != nil || decision.Allowed || decision.Reason != "cooldown" || decision.RetryAtMillis != 70_000 {
		t.Fatalf("cooldown decision = %+v, %v", decision, err)
	}
	decision, err = suppressor.Evaluate(second, 70_000)
	if err != nil || !decision.Allowed || decision.Reason != "allowed" {
		t.Fatalf("cooldown elapsed decision = %+v, %v", decision, err)
	}

	// Higher severity bypasses the active cooldown and refreshes the window.
	info := policyTestAlert("event-info")
	info.Severity = "info"
	if decision, err = suppressor.Evaluate(info, 130_000); err != nil || !decision.Allowed {
		t.Fatalf("info decision = %+v, %v", decision, err)
	}
	critical := policyTestAlert("event-critical")
	critical.Severity = "critical"
	decision, err = suppressor.Evaluate(critical, 130_100)
	if err != nil || !decision.Allowed || decision.Reason != "severity_escalation" {
		t.Fatalf("escalation decision = %+v, %v", decision, err)
	}
	warning := policyTestAlert("event-warning")
	warning.Severity = "warning"
	decision, err = suppressor.Evaluate(warning, 130_200)
	if err != nil || decision.Allowed || decision.Reason != "cooldown" {
		t.Fatalf("post-escalation warning decision = %+v, %v", decision, err)
	}

	// Resolved notifications always pass and clear cooldown state.
	resolved := policyTestAlert("event-resolved")
	resolved.Status = "resolved"
	decision, err = suppressor.Evaluate(resolved, 130_300)
	if err != nil || !decision.Allowed || decision.Reason != "resolved" {
		t.Fatalf("resolved decision = %+v, %v", decision, err)
	}
	if decision, err = suppressor.Evaluate(warning, 130_400); err != nil || !decision.Allowed || decision.Reason != "allowed" {
		t.Fatalf("post-resolved decision = %+v, %v", decision, err)
	}

	// Persisted cooldown state survives a new suppressor instance.
	reopened, err := NewAlertSuppressor(path, time.Minute, nil)
	if err != nil {
		t.Fatal(err)
	}
	reopenAlert := policyTestAlert("event-after-reopen")
	reopenAlert.Severity = "warning"
	decision, err = reopened.Evaluate(reopenAlert, 130_500)
	if err != nil || decision.Allowed || decision.Reason != "cooldown" {
		t.Fatalf("reopened cooldown decision = %+v, %v", decision, err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "event-1") || strings.Contains(string(raw), "topsecret") {
		t.Fatalf("suppression state persisted alert details: %s", raw)
	}

	if _, err := NewAlertSuppressor(path, 0, nil); err == nil {
		t.Fatal("zero cooldown accepted")
	}
	if _, err := suppressor.Evaluate(first, 0); err == nil {
		t.Fatal("zero observation time accepted")
	}
}

func TestAlertSuppressorSilenceRules(t *testing.T) {
	suppressor, err := NewAlertSuppressor("", time.Minute, []AlertSuppressionRule{
		{AlertType: "catalog_conflict", Node: "node-a", UntilMillis: 20_000},
		{Source: "catalog", UntilMillis: 15_000},
	})
	if err != nil {
		t.Fatal(err)
	}
	alert := policyTestAlert("event-silenced")
	decision, err := suppressor.Evaluate(alert, 10_000)
	if err != nil || decision.Allowed || decision.Reason != "silenced" || decision.RetryAtMillis != 20_000 {
		t.Fatalf("silenced decision = %+v, %v", decision, err)
	}
	// Both matching rules are active until the later expiry timestamp.
	decision, err = suppressor.Evaluate(alert, 16_000)
	if err != nil || decision.Allowed || decision.Reason != "silenced" || decision.RetryAtMillis != 20_000 {
		t.Fatalf("partially expired silence decision = %+v, %v", decision, err)
	}
	decision, err = suppressor.Evaluate(alert, 20_000)
	if err != nil || !decision.Allowed {
		t.Fatalf("post-silence decision = %+v, %v", decision, err)
	}

	nonMatching := policyTestAlert("event-other")
	nonMatching.Type = "lease_failure"
	nonMatching.Source = "lease"
	nonMatching.Node = "node-b"
	if decision, err = suppressor.Evaluate(nonMatching, 10_000); err != nil || !decision.Allowed {
		t.Fatalf("non-matching silence decision = %+v, %v", decision, err)
	}
	if _, err := NewAlertSuppressor("", time.Minute, []AlertSuppressionRule{{UntilMillis: 0}}); err == nil {
		t.Fatal("invalid suppression rule accepted")
	}
}

func TestQueueFeishuAlertWithPolicyCooldownAndDedupe(t *testing.T) {
	outboxPath := filepath.Join(t.TempDir(), "outbox.json")
	outbox, err := NewOutbox(outboxPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	suppressor, err := NewAlertSuppressor("", time.Minute, nil)
	if err != nil {
		t.Fatal(err)
	}
	first := policyTestAlert("policy-event-1")
	result, err := QueueFeishuAlertWithPolicy(outbox, suppressor, first, 10_000)
	if err != nil || !result.Decision.Allowed || !result.Enqueued || result.Duplicate {
		t.Fatalf("first policy queue = %+v, %v", result, err)
	}
	second := policyTestAlert("policy-event-2")
	result, err = QueueFeishuAlertWithPolicy(outbox, suppressor, second, 10_100)
	if err != nil || result.Decision.Allowed || result.Enqueued || result.Decision.Reason != "cooldown" {
		t.Fatalf("suppressed policy queue = %+v, %v", result, err)
	}
	if messages := outbox.Messages(); len(messages) != 1 {
		t.Fatalf("outbox messages after suppression = %d, want 1", len(messages))
	}
	third := policyTestAlert("policy-event-3")
	result, err = QueueFeishuAlertWithPolicy(outbox, suppressor, third, 70_000)
	if err != nil || !result.Decision.Allowed || !result.Enqueued {
		t.Fatalf("post-cooldown policy queue = %+v, %v", result, err)
	}
	if messages := outbox.Messages(); len(messages) != 2 {
		t.Fatalf("outbox messages after cooldown = %d, want 2", len(messages))
	}
	// Outbox dedupe still prevents a second message with the same idempotency key.
	duplicate := first
	duplicate.DedupeKey = first.EffectiveDedupeKey()
	result, err = QueueFeishuAlertWithPolicy(outbox, suppressor, duplicate, 200_000)
	if err != nil || !result.Decision.Allowed || result.Enqueued || !result.Duplicate {
		t.Fatalf("duplicate policy queue = %+v, %v", result, err)
	}
	if messages := outbox.Messages(); len(messages) != 2 {
		t.Fatalf("outbox messages after duplicate = %d, want 2", len(messages))
	}
	delivered, failed := outbox.Flush(context.Background())
	if delivered != 2 || failed != 0 {
		t.Fatalf("dry-run flush = %d/%d", delivered, failed)
	}
	if _, err := QueueFeishuAlertWithPolicy(nil, suppressor, first, 300_000); err == nil {
		t.Fatal("nil outbox accepted")
	}
	if _, err := QueueFeishuAlertWithPolicy(outbox, nil, first, 300_000); err == nil {
		t.Fatal("nil suppressor accepted")
	}
}

func TestAlertSuppressorCorruptStateFailsClosed(t *testing.T) {
	dir := t.TempDir()
	cases := map[string]string{
		"corrupt":        "{",
		"wrong version":  `{"version":2,"states":{}}`,
		"negative state": `{"version":1,"states":{"k":{"last_allowed_millis":0,"severity":"warning"}}}`,
		"bad severity":   `{"version":1,"states":{"k":{"last_allowed_millis":10,"severity":"bad"}}}`,
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(dir, strings.ReplaceAll(name, " ", "-")+".json")
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := NewAlertSuppressor(path, time.Minute, nil); err == nil {
				t.Fatalf("accepted corrupt suppression state %s", name)
			}
		})
	}
}
