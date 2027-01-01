package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeAlertTestFile(t *testing.T, alertData map[string]any) string {
	t.Helper()
	data, err := json.Marshal(alertData)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "alert.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func testAlertData() map[string]any {
	return map[string]any{
		"id": "alert-test-1", "type": "catalog_conflict", "severity": "warning", "status": "firing",
		"dedupe_key": "catalog:local:node-a:card-a", "source": "catalog", "cluster": "local",
		"zone": "zone-a", "node": "node-a", "card_id": "node-a/card-a",
		"observed_at_millis": 1700000000000, "summary": "Declared and measured disagree",
		"detail": "gap is 1024 MiB; token=topsecret", "runbook_ref": "runbooks/catalog-conflict",
	}
}

func TestAlertsRenderRequestPreviewConfirmDryRun(t *testing.T) {
	alertPath := writeAlertTestFile(t, testAlertData())
	dir := t.TempDir()
	confirmationPath := filepath.Join(dir, "confirmations.json")
	outboxPath := filepath.Join(dir, "outbox.json")

	var stdout, stderr bytes.Buffer
	if code := Run([]string{"alerts", "render", "-file", alertPath}, &stdout, &stderr); code != 0 {
		t.Fatalf("render code = %d, stderr = %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), `"msg_type":"interactive"`) || !strings.Contains(stdout.String(), "catalog_conflict") {
		t.Fatalf("render output = %s", stdout.String())
	}
	if strings.Contains(stdout.String(), "topsecret") {
		t.Fatalf("render leaked secret: %s", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	code := Run([]string{
		"alerts", "request", "-file", alertPath,
		"-confirmation-file", confirmationPath,
		"-confirm-base", "https://panel.example", "-ttl", "10m",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("request code = %d, stderr = %s", code, stderr.String())
	}
	var requestPayload struct {
		AlertID         string `json:"alert_id"`
		RequiredRole    string `json:"required_role"`
		ExpiresAtMillis int64  `json:"expires_at_millis"`
		Handle          string `json:"handle"`
		ConfirmationURL string `json:"confirmation_url"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &requestPayload); err != nil {
		t.Fatalf("decode request output: %v\n%s", err, stdout.String())
	}
	if requestPayload.AlertID != "alert-test-1" || requestPayload.RequiredRole != "operator" ||
		requestPayload.Handle == "" || !strings.Contains(requestPayload.ConfirmationURL, "https://panel.example/alerts/confirm?action=") {
		t.Fatalf("request payload = %+v", requestPayload)
	}
	raw, err := os.ReadFile(confirmationPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), requestPayload.Handle) {
		t.Fatal("confirmation file contains raw handle")
	}

	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{"alerts", "preview", "-confirmation-file", confirmationPath, "-handle", requestPayload.Handle}, &stdout, &stderr); code != 0 {
		t.Fatalf("preview code = %d, stderr = %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "alert_id: alert-test-1") || strings.Contains(stdout.String(), "topsecret") {
		t.Fatalf("preview output = %s", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{
		"alerts", "confirm", "-confirmation-file", confirmationPath,
		"-handle", requestPayload.Handle, "-actor", "viewer-user", "-role", "viewer", "-outbox", outboxPath,
	}, &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), "role cannot confirm") {
		t.Fatalf("viewer confirm code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{
		"alerts", "confirm", "-confirmation-file", confirmationPath,
		"-handle", requestPayload.Handle, "-actor", "operator-user", "-role", "operator",
		"-outbox", outboxPath, "-flush-dry-run",
	}, &stdout, &stderr); code != 0 {
		t.Fatalf("operator confirm code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "alert_id: alert-test-1") ||
		!strings.Contains(stdout.String(), "outbox_enqueued: true") ||
		!strings.Contains(stdout.String(), "dry_run_flushed: 1") {
		t.Fatalf("confirm output = %s", stdout.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{
		"alerts", "confirm", "-confirmation-file", confirmationPath,
		"-handle", requestPayload.Handle, "-actor", "operator-user", "-role", "operator", "-outbox", outboxPath,
	}, &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), "already used") {
		t.Fatalf("duplicate confirm code = %d stderr=%s", code, stderr.String())
	}
}

func TestAlertsValidationAndNoNetworkFlags(t *testing.T) {
	alertPath := writeAlertTestFile(t, testAlertData())
	var stdout, stderr bytes.Buffer
	for _, args := range [][]string{
		{"alerts"},
		{"alerts", "unknown"},
		{"alerts", "render"},
		{"alerts", "render", "-file", alertPath, "extra"},
		{"alerts", "request", "-file", alertPath},
		{"alerts", "request", "-file", alertPath, "-confirmation-file", "x", "-ttl", "0s"},
		{"alerts", "request", "-file", alertPath, "-confirmation-file", "x", "-required-role", "superuser"},
		{"alerts", "preview", "-confirmation-file", "x"},
		{"alerts", "confirm", "-confirmation-file", "x", "-handle", "h", "-actor", "a", "-role", "operator", "-outbox", "o", "-webhook-url", "https://example.invalid"},
	} {
		stdout.Reset()
		stderr.Reset()
		code := Run(args, &stdout, &stderr)
		if code != 2 {
			t.Errorf("Run(%v) code = %d, want 2; stderr=%s", args, code, stderr.String())
		}
	}
	if code := Run([]string{"alerts", "-h"}, &stdout, &stderr); code != 0 {
		t.Fatalf("alerts -h code = %d", code)
	}
}
