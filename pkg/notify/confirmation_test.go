package notify

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfirmationSingleUseRoleAndOutbox(t *testing.T) {
	path := filepath.Join(t.TempDir(), "confirmations.json")
	outboxPath := filepath.Join(t.TempDir(), "outbox.json")
	outbox, err := NewOutbox(outboxPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	now := int64(1_000_000)
	alert := sampleAlert()
	record, handle, err := CreateConfirmation(path, alert, "operator", 60_000, now)
	if err != nil {
		t.Fatal(err)
	}
	if record.Status != "pending" || record.HandleHash == "" || handle == "" {
		t.Fatalf("confirmation = %+v handle=%q", record, handle)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), handle) {
		t.Fatal("confirmation file stored the raw handle")
	}
	if strings.Contains(string(raw), "topsecret") {
		t.Fatalf("confirmation file leaked alert secret: %s", raw)
	}
	preview, err := PreviewConfirmation(path, handle, now+1000)
	if err != nil || preview.ID != alert.ID || preview.Summary != alert.Summary {
		t.Fatalf("preview = %+v, %v", preview, err)
	}
	if _, err := ConfirmAlert(path, handle, "viewer-user", "viewer", now+1000, outbox); !errors.Is(err, ErrConfirmationRole) {
		t.Fatalf("viewer confirm error = %v, want ErrConfirmationRole", err)
	}
	confirmed, err := ConfirmAlert(path, handle, "operator-user", "operator", now+2000, outbox)
	if err != nil {
		t.Fatal(err)
	}
	if confirmed.Status != "confirmed" || confirmed.ConfirmedBy != "operator-user" ||
		confirmed.ConfirmedAtMillis != now+2000 || !confirmed.OutboxEnqueued {
		t.Fatalf("confirmed record = %+v", confirmed)
	}
	if _, err := ConfirmAlert(path, handle, "operator-user", "operator", now+2100, outbox); !errors.Is(err, ErrConfirmationUsed) {
		t.Fatalf("replayed confirm error = %v, want ErrConfirmationUsed", err)
	}
	if _, err := PreviewConfirmation(path, handle, now+2100); !errors.Is(err, ErrConfirmationUsed) {
		t.Fatalf("used preview error = %v, want ErrConfirmationUsed", err)
	}
	delivered, failed := outbox.Flush(context.Background())
	if delivered != 1 || failed != 0 || len(outbox.Messages()) != 1 ||
		outbox.Messages()[0].Kind != "feishu_alert" || outbox.Messages()[0].State != "dry_run" {
		t.Fatalf("outbox = delivered %d failed %d messages %+v", delivered, failed, outbox.Messages())
	}

	// A second confirmation for the same alert still requires explicit use of
	// its own handle, but the outbox dedupe key prevents a second message.
	_, secondHandle, err := CreateConfirmation(path, alert, "operator", 60_000, now+3000)
	if err != nil {
		t.Fatal(err)
	}
	second, err := ConfirmAlert(path, secondHandle, "admin-user", "admin", now+4000, outbox)
	if err != nil {
		t.Fatal(err)
	}
	if second.OutboxEnqueued {
		t.Fatal("duplicate alert enqueued a second outbox message")
	}
	if len(outbox.Messages()) != 1 {
		t.Fatalf("outbox messages = %+v", outbox.Messages())
	}
}

func TestConfirmationExpiryAndValidation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "confirmations.json")
	outbox, err := NewOutbox("", nil)
	if err != nil {
		t.Fatal(err)
	}
	_, handle, err := CreateConfirmation(path, sampleAlert(), "admin", 1000, 10_000)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := PreviewConfirmation(path, handle, 11_000); !errors.Is(err, ErrConfirmationExpired) {
		t.Fatalf("expired preview error = %v", err)
	}
	if _, err := ConfirmAlert(path, handle, "admin-user", "admin", 11_000, outbox); !errors.Is(err, ErrConfirmationExpired) {
		t.Fatalf("expired confirm error = %v", err)
	}
	if _, err := PreviewConfirmation(path, "unknown-handle", 10_500); !errors.Is(err, ErrConfirmationNotFound) {
		t.Fatalf("unknown preview error = %v", err)
	}
	if _, _, err := CreateConfirmation(path, sampleAlert(), "superuser", 1000, 10_000); err == nil {
		t.Fatal("invalid role accepted")
	}
	if _, _, err := CreateConfirmation(path, sampleAlert(), "operator", 0, 0); err == nil {
		t.Fatal("zero confirmation time accepted")
	}
	if _, err := ConfirmationURL("ftp://panel.invalid", handle); err == nil {
		t.Fatal("non-http confirmation base accepted")
	}
	if _, err := ConfirmationURL("https://panel.invalid/?token=secret", handle); err == nil {
		t.Fatal("confirmation base with query accepted")
	}
	url, err := ConfirmationQRPayload("https://panel.invalid/base", handle)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(url, "https://panel.invalid/base/alerts/confirm?action=") ||
		strings.Contains(url, "token") || strings.Contains(url, "secret") ||
		!strings.Contains(url, handle) {
		t.Fatalf("confirmation url = %q", url)
	}
	if _, err := ConfirmationURL("http://127.0.0.1:9999", handle); err != nil {
		// ConfirmationURL validates syntax only; the panel listener is local.
		t.Fatalf("local confirmation base rejected: %v", err)
	}
}
