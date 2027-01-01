package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/internal/operations"
)

type alertRequestPayload struct {
	AlertID         string `json:"alert_id"`
	RequiredRole    string `json:"required_role"`
	Handle          string `json:"handle"`
	ConfirmationURL string `json:"confirmation_url"`
	QRPath          string `json:"qr_path"`
	QRFormat        string `json:"qr_format"`
	QRSHA256        string `json:"qr_sha256"`
	QRVersion       int    `json:"qr_version"`
	QRModules       int    `json:"qr_modules"`
	QRMask          int    `json:"qr_mask"`
	QRScale         int    `json:"qr_scale"`
	QRQuietZone     int    `json:"qr_quiet_zone"`
	QRErrorLevel    string `json:"qr_error_correction"`
}

func runAlertCLI(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := Run(args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestAlertsRequestQROutSVGPNGMetadataAndAudit(t *testing.T) {
	alertPath := writeAlertTestFile(t, testAlertData())
	dir := t.TempDir()
	confirmationPath := filepath.Join(dir, "confirmations.json")
	operationsPath := filepath.Join(dir, "operations.jsonl")
	handles := make([]string, 0, 2)

	for _, format := range []string{"svg", "png"} {
		outputPath := filepath.Join(dir, "confirmation."+format)
		code, stdout, stderr := runAlertCLI(t, "alerts", "request", "-file", alertPath,
			"-confirmation-file", confirmationPath,
			"-confirm-base", "https://panel.example",
			"-qr-out", outputPath,
			"-operations-log", operationsPath,
			"-actor", "cli-operator", "-role", "operator")
		if code != 0 {
			t.Fatalf("request %s code = %d stderr = %s", format, code, stderr)
		}
		var payload alertRequestPayload
		if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
			t.Fatalf("decode request output: %v\n%s", err, stdout)
		}
		if payload.AlertID != "alert-test-1" || payload.Handle == "" ||
			!strings.HasPrefix(payload.ConfirmationURL, "https://panel.example/alerts/confirm?action=") ||
			payload.QRFormat != format || payload.QRPath != outputPath ||
			payload.QRScale != 8 || payload.QRQuietZone != 4 || payload.QRErrorLevel != "M" ||
			payload.QRVersion < 1 || payload.QRModules != 17+4*payload.QRVersion {
			t.Fatalf("request payload = %+v", payload)
		}
		data, err := os.ReadFile(outputPath)
		if err != nil {
			t.Fatal(err)
		}
		digest := sha256.Sum256(data)
		if hex.EncodeToString(digest[:]) != payload.QRSHA256 {
			t.Fatalf("qr_sha256 does not match file for %s", format)
		}
		if runtime.GOOS != "windows" {
			info, err := os.Stat(outputPath)
			if err != nil {
				t.Fatal(err)
			}
			if info.Mode().Perm()&0o077 != 0 {
				t.Fatalf("qr output permissions = %o, want no group/other access", info.Mode().Perm())
			}
		}
		switch format {
		case "svg":
			text := string(data)
			if !strings.HasPrefix(text, "<?xml version=\"1.0\"") || !strings.Contains(text, "<svg ") ||
				!strings.Contains(text, "<path fill=\"#000000\"") {
				t.Fatalf("unexpected svg output prefix: %s", text[:min(len(text), 200)])
			}
			if strings.Contains(text, payload.Handle) || strings.Contains(text, "topsecret") {
				t.Fatal("svg leaked the handle or alert secret as text")
			}
		case "png":
			decoded, err := png.Decode(bytes.NewReader(data))
			if err != nil {
				t.Fatalf("decode generated png: %v", err)
			}
			wantPixels := (payload.QRModules + 2*payload.QRQuietZone) * payload.QRScale
			if decoded.Bounds().Dx() != wantPixels || decoded.Bounds().Dy() != wantPixels {
				t.Fatalf("png dimensions = %dx%d, want %d", decoded.Bounds().Dx(), decoded.Bounds().Dy(), wantPixels)
			}
		}
		if payload.QRMask < 0 || payload.QRMask > 7 {
			t.Fatalf("qr mask = %d, want 0..7", payload.QRMask)
		}
		// The generated confirmation must be usable and only contain the
		// handle in the action query parameter.
		if !strings.HasSuffix(payload.ConfirmationURL, payload.Handle) {
			t.Fatal("confirmation URL does not end with the opaque handle")
		}
		rawConfirmations, err := os.ReadFile(confirmationPath)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(rawConfirmations), payload.Handle) {
			t.Fatal("confirmation store leaked the raw handle")
		}
		handles = append(handles, payload.Handle)
	}
	records, err := operations.Read(operationsPath)
	if err != nil {
		t.Fatal(err)
	}
	requestRecords := 0
	for _, record := range records {
		if record.Action != "alert.request" {
			continue
		}
		requestRecords++
		if record.Source != "cli" || record.Scope != "alert-confirmation" ||
			record.Actor != "cli-operator" || record.Role != "operator" ||
			record.Status != "ok" || record.Target != "alert-test-1" {
			t.Fatalf("unexpected request audit record: %+v", record)
		}
		foundFormat := false
		foundDigest := false
		for _, line := range record.Output {
			if strings.HasPrefix(line, "qr_format=") {
				foundFormat = true
			}
			if strings.HasPrefix(line, "qr_sha256=") {
				foundDigest = true
			}
		}
		if !foundFormat || !foundDigest {
			t.Fatalf("request audit output missing qr metadata: %+v", record.Output)
		}
	}
	if requestRecords != 2 {
		t.Fatalf("request audit records = %d, want 2", requestRecords)
	}
	rawLog, err := os.ReadFile(operationsPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, payload := range []string{strings.TrimSpace("topsecret"), "https://panel.example", "action="} {
		if strings.Contains(string(rawLog), payload) {
			t.Fatalf("operations log leaked %q", payload)
		}
	}
	for _, handle := range handles {
		if strings.Contains(string(rawLog), handle) {
			t.Fatal("operations log leaked a raw handle")
		}
	}
}

func TestAlertsRequestQRValidationRejectsUnsafeInputs(t *testing.T) {
	alertPath := writeAlertTestFile(t, testAlertData())
	dir := t.TempDir()
	confirmationPath := filepath.Join(dir, "confirmations.json")
	oversizeBase := "https://panel.example/" + strings.Repeat("p", 420)
	cases := []struct {
		name string
		args []string
		want string
	}{
		{
			name: "qr without base",
			args: []string{"alerts", "request", "-file", alertPath, "-confirmation-file", confirmationPath, "-qr-out", filepath.Join(dir, "a.svg")},
			want: "-qr-out requires -confirm-base",
		},
		{
			name: "unsupported extension",
			args: []string{"alerts", "request", "-file", alertPath, "-confirmation-file", confirmationPath, "-confirm-base", "https://panel.example", "-qr-out", filepath.Join(dir, "a.txt")},
			want: "must end in .svg or .png",
		},
		{
			name: "parent traversal",
			args: []string{"alerts", "request", "-file", alertPath, "-confirmation-file", confirmationPath, "-confirm-base", "https://panel.example", "-qr-out", dir + string(os.PathSeparator) + ".." + string(os.PathSeparator) + "a.svg"},
			want: "parent directory",
		},
		{
			name: "missing parent",
			args: []string{"alerts", "request", "-file", alertPath, "-confirmation-file", confirmationPath, "-confirm-base", "https://panel.example", "-qr-out", filepath.Join(dir, "missing", "a.svg")},
			want: "parent directory is unavailable",
		},
		{
			name: "oversize payload",
			args: []string{"alerts", "request", "-file", alertPath, "-confirmation-file", confirmationPath, "-confirm-base", oversizeBase, "-qr-out", filepath.Join(dir, "a.svg")},
			want: "payload exceeds",
		},
		{
			name: "invalid actor",
			args: []string{"alerts", "request", "-file", alertPath, "-confirmation-file", confirmationPath, "-actor", "bad\nactor"},
			want: "single-line name",
		},
		{
			name: "invalid role",
			args: []string{"alerts", "request", "-file", alertPath, "-confirmation-file", confirmationPath, "-role", "superuser"},
			want: "-role must be viewer, operator, or admin",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, _, stderr := runAlertCLI(t, tc.args...)
			if code != 2 {
				t.Fatalf("code = %d, want 2; stderr=%s", code, stderr)
			}
			if !strings.Contains(stderr, tc.want) {
				t.Fatalf("stderr = %q, want substring %q", stderr, tc.want)
			}
		})
	}
	if _, err := os.Stat(confirmationPath); !os.IsNotExist(err) {
		t.Fatalf("invalid QR request created a confirmation store: %v", err)
	}
}

func TestAlertsAuditAndRoleRejections(t *testing.T) {
	alertPath := writeAlertTestFile(t, testAlertData())
	dir := t.TempDir()
	confirmationPath := filepath.Join(dir, "confirmations.json")
	outboxPath := filepath.Join(dir, "outbox.json")
	operationsPath := filepath.Join(dir, "operations.jsonl")

	code, stdout, stderr := runAlertCLI(t, "alerts", "request", "-file", alertPath,
		"-confirmation-file", confirmationPath, "-confirm-base", "https://panel.example",
		"-operations-log", operationsPath, "-actor", "requester", "-role", "operator")
	if code != 0 {
		t.Fatalf("request code = %d stderr = %s", code, stderr)
	}
	var payload alertRequestPayload
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatal(err)
	}

	// Viewer preview is denied and audited.
	code, _, stderr = runAlertCLI(t, "alerts", "preview", "-confirmation-file", confirmationPath,
		"-handle", payload.Handle, "-role", "viewer", "-actor", "viewer-cli",
		"-operations-log", operationsPath)
	if code != 1 || !strings.Contains(stderr, "role cannot view this alert confirmation") {
		t.Fatalf("viewer preview code=%d stderr=%s", code, stderr)
	}
	// Operator preview succeeds and is audited.
	code, stdout, stderr = runAlertCLI(t, "alerts", "preview", "-confirmation-file", confirmationPath,
		"-handle", payload.Handle, "-role", "operator", "-actor", "previewer",
		"-operations-log", operationsPath)
	if code != 0 || !strings.Contains(stdout, "alert_id: alert-test-1") {
		t.Fatalf("operator preview code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	// Viewer confirm is rejected and audited.
	code, _, stderr = runAlertCLI(t, "alerts", "confirm", "-confirmation-file", confirmationPath,
		"-handle", payload.Handle, "-actor", "viewer-user", "-role", "viewer",
		"-outbox", outboxPath, "-operations-log", operationsPath)
	if code != 1 || !strings.Contains(stderr, "role cannot confirm") {
		t.Fatalf("viewer confirm code=%d stderr=%s", code, stderr)
	}
	// Operator confirm succeeds and is audited.
	code, stdout, stderr = runAlertCLI(t, "alerts", "confirm", "-confirmation-file", confirmationPath,
		"-handle", payload.Handle, "-actor", "operator-user", "-role", "operator",
		"-outbox", outboxPath, "-flush-dry-run", "-operations-log", operationsPath)
	if code != 0 || !strings.Contains(stdout, "outbox_enqueued: true") {
		t.Fatalf("operator confirm code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	// Replay and unknown handles are rejected and audited.
	code, _, stderr = runAlertCLI(t, "alerts", "confirm", "-confirmation-file", confirmationPath,
		"-handle", payload.Handle, "-actor", "operator-user", "-role", "operator",
		"-outbox", outboxPath, "-operations-log", operationsPath)
	if code != 1 || !strings.Contains(stderr, "already used") {
		t.Fatalf("replay confirm code=%d stderr=%s", code, stderr)
	}
	code, _, stderr = runAlertCLI(t, "alerts", "preview", "-confirmation-file", confirmationPath,
		"-handle", "unknown-handle", "-operations-log", operationsPath)
	if code != 1 || !strings.Contains(stderr, "not found") {
		t.Fatalf("unknown preview code=%d stderr=%s", code, stderr)
	}
	// Invalid role flag is a usage error.
	code, _, stderr = runAlertCLI(t, "alerts", "preview", "-confirmation-file", confirmationPath,
		"-handle", payload.Handle, "-role", "superuser")
	if code != 2 || !strings.Contains(stderr, "-role must be") {
		t.Fatalf("invalid role preview code=%d stderr=%s", code, stderr)
	}

	records, err := operations.Read(operationsPath)
	if err != nil {
		t.Fatal(err)
	}
	type expectation struct {
		action string
		actor  string
		role   string
		status string
	}
	expected := []expectation{
		{"alert.request", "requester", "operator", "ok"},
		{"alert.preview", "viewer-cli", "viewer", "denied"},
		{"alert.preview", "previewer", "operator", "ok"},
		{"alert.confirm", "viewer-user", "viewer", "denied"},
		{"alert.confirm", "operator-user", "operator", "ok"},
		{"alert.confirm", "operator-user", "operator", "denied"},
		{"alert.preview", "local-cli", "operator", "denied"},
	}
	if len(records) != len(expected) {
		t.Fatalf("audit record count = %d, want %d: %+v", len(records), len(expected), records)
	}
	for index, want := range expected {
		record := records[index]
		if record.Action != want.action || record.Actor != want.actor || record.Role != want.role || record.Status != want.status {
			t.Fatalf("record %d = %+v, want %+v", index, record, want)
		}
		if record.Scope != "alert-confirmation" || record.Source != "cli" {
			t.Fatalf("record %d scope/source = %+v", index, record)
		}
	}
	rawLog, err := os.ReadFile(operationsPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{payload.Handle, "topsecret", "https://panel.example", "action="} {
		if strings.Contains(string(rawLog), forbidden) {
			t.Fatalf("operations log leaked %q", forbidden)
		}
	}
}

func writeAlertJSONFile(t *testing.T, dir, name string, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestAlertsDispatchDryRunPolicyAndAudit(t *testing.T) {
	dir := t.TempDir()
	event := map[string]any{
		"id":                 "event-dispatch-1",
		"type":               "catalog_capacity_gap",
		"observed_at_millis": 1700000000000,
		"cluster":            "local",
		"zone":               "zone-a",
		"node":               "node-a",
		"card_id":            "node-a/card-a",
		"detail":             "gap 1024 MiB; token=dispatchsecret",
		"observed_by":        "catalog-observer",
		"summary":            "Capacity gap detected",
		"runbook_ref":        "docs/operations/runbook.md#capacity-gap",
		"dedupe_key":         "catalog-gap:node-a:card-a",
		"status":             "firing",
		"severity":           "warning",
		"source":             "catalog",
	}
	// Remove the unsupported field to keep strict decoding happy while still
	// exercising explicit optional fields.
	delete(event, "observed_by")
	eventPath := writeAlertJSONFile(t, dir, "event.json", event)
	outboxPath := filepath.Join(dir, "outbox.json")
	statePath := filepath.Join(dir, "suppressor.json")
	operationsPath := filepath.Join(dir, "operations.jsonl")

	dispatch := func(eventFile, extraStatePath string, extraArgs ...string) (int, map[string]any, string) {
		args := []string{"alerts", "dispatch", "-event-file", eventFile,
			"-outbox", outboxPath, "-suppressor-state", extraStatePath,
			"-cooldown", "5m", "-operations-log", operationsPath,
			"-actor", "dispatch-cli", "-role", "operator"}
		args = append(args, extraArgs...)
		code, stdout, stderr := runAlertCLI(t, args...)
		var parsed map[string]any
		if code == 0 {
			if err := json.Unmarshal([]byte(stdout), &parsed); err != nil {
				t.Fatalf("decode dispatch output: %v\n%s", err, stdout)
			}
		}
		return code, parsed, stderr
	}

	code, result, stderr := dispatch(eventPath, statePath, "-flush-dry-run")
	if code != 0 {
		t.Fatalf("first dispatch code=%d stderr=%s", code, stderr)
	}
	if result["allowed"] != true || result["reason"] != "allowed" || result["enqueued"] != true ||
		result["duplicate"] != false || result["outbox_state"] != "dry_run" || result["dry_run_flushed"] != float64(1) {
		t.Fatalf("first dispatch result = %+v", result)
	}
	// Same event within cooldown is suppressed.
	code, result, stderr = dispatch(eventPath, statePath)
	if code != 0 || result["allowed"] != false || result["reason"] != "cooldown" {
		t.Fatalf("second dispatch code=%d result=%+v stderr=%s", code, result, stderr)
	}
	// Severity escalation bypasses cooldown but the outbox dedupe key keeps
	// the message count at one.
	escalated := map[string]any{}
	for key, value := range event {
		escalated[key] = value
	}
	escalated["severity"] = "critical"
	escalatedPath := writeAlertJSONFile(t, dir, "event-critical.json", escalated)
	code, result, stderr = dispatch(escalatedPath, statePath)
	if code != 0 || result["allowed"] != true || result["reason"] != "severity_escalation" ||
		result["enqueued"] != false || result["duplicate"] != true {
		t.Fatalf("escalated dispatch code=%d result=%+v stderr=%s", code, result, stderr)
	}
	// Resolved clears cooldown state.
	resolved := map[string]any{}
	for key, value := range event {
		resolved[key] = value
	}
	resolved["status"] = "resolved"
	resolved["severity"] = "info"
	resolvedPath := writeAlertJSONFile(t, dir, "event-resolved.json", resolved)
	code, result, stderr = dispatch(resolvedPath, statePath)
	if code != 0 || result["allowed"] != true || result["reason"] != "resolved" {
		t.Fatalf("resolved dispatch code=%d result=%+v stderr=%s", code, result, stderr)
	}
	// Silence rules block a fresh event without touching the outbox.
	silencePath := writeAlertJSONFile(t, dir, "silence.json", []map[string]any{
		{"alert_type": "capacity_gap", "source": "catalog", "until_millis": int64(4102444800000)},
	})
	freshEvent := map[string]any{}
	for key, value := range event {
		freshEvent[key] = value
	}
	freshEvent["id"] = "event-dispatch-2"
	freshEvent["dedupe_key"] = "catalog-gap:node-a:card-a:fresh"
	freshPath := writeAlertJSONFile(t, dir, "event-fresh.json", freshEvent)
	code, result, stderr = dispatch(freshPath, filepath.Join(dir, "suppressor-fresh.json"), "-silence-file", silencePath)
	if code != 0 || result["allowed"] != false || result["reason"] != "silenced" || result["retry_at_millis"] != float64(4102444800000) {
		t.Fatalf("silenced dispatch code=%d result=%+v stderr=%s", code, result, stderr)
	}
	// Invalid event type fails closed.
	invalidEvent := map[string]any{"id": "event-bad", "type": "unknown_type", "observed_at_millis": 1700000000000}
	invalidPath := writeAlertJSONFile(t, dir, "event-invalid.json", invalidEvent)
	code, _, stderr = dispatch(invalidPath, statePath)
	if code != 1 || !strings.Contains(stderr, "unsupported alert event type") {
		t.Fatalf("invalid dispatch code=%d stderr=%s", code, stderr)
	}
	// Corrupt suppressor state fails closed.
	corruptStatePath := filepath.Join(dir, "corrupt-state.json")
	if err := os.WriteFile(corruptStatePath, []byte(`{"version":99,"states":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, stderr = dispatch(eventPath, corruptStatePath)
	if code != 1 || !strings.Contains(stderr, "unsupported state version") {
		t.Fatalf("corrupt state dispatch code=%d stderr=%s", code, stderr)
	}

	rawOutbox, err := os.ReadFile(outboxPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawOutbox), "dispatchsecret") || strings.Contains(string(rawOutbox), "token=dispatchsecret") {
		t.Fatal("dispatch outbox leaked the alert secret")
	}
	if count := strings.Count(string(rawOutbox), `"kind":"feishu_alert"`); count != 1 {
		t.Fatalf("outbox feishu message count = %d, want 1", count)
	}
	records, err := operations.Read(operationsPath)
	if err != nil {
		t.Fatal(err)
	}
	sawSuppressed := false
	for _, record := range records {
		if record.Action == "alert.dispatch" && record.Status == "suppressed" {
			sawSuppressed = true
		}
		if record.Actor != "dispatch-cli" || record.Role != "operator" || record.Scope != "alert-confirmation" {
			t.Fatalf("unexpected dispatch audit record: %+v", record)
		}
	}
	if !sawSuppressed {
		t.Fatal("dispatch audit log has no suppressed record")
	}
	if strings.Contains(string(mustReadFileBytes(t, operationsPath)), "dispatchsecret") {
		t.Fatal("dispatch audit log leaked the alert secret")
	}
}

func mustReadFileBytes(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
