package notify

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type cancelingSender struct {
	calls  int
	cancel context.CancelFunc
}

func (s *cancelingSender) Send(ctx context.Context, _ Message) error {
	s.calls++
	if s.cancel != nil {
		s.cancel()
	}
	return ctx.Err()
}

func TestOutboxCancellationDoesNotConsumeRetry(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	sender := &cancelingSender{cancel: cancel}
	o, err := NewOutbox("", sender)
	if err != nil {
		t.Fatal(err)
	}
	o.SetRetryPolicy(2, time.Second, time.Second)
	for _, id := range []string{"m1", "m2"} {
		if _, err := o.Enqueue(testMessage(id)); err != nil {
			t.Fatal(err)
		}
	}
	delivered, failed, err := o.FlushSafe(ctx)
	if err != nil || delivered != 0 || failed != 0 || sender.calls != 1 {
		t.Fatalf("flush delivered=%d failed=%d calls=%d err=%v", delivered, failed, sender.calls, err)
	}
	for _, msg := range o.Messages() {
		if msg.State != "queued" || msg.Attempts != 0 {
			t.Fatalf("cancellation consumed retry: %+v", msg)
		}
	}

	// A pre-canceled context sends nothing at all.
	preCanceled, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	delivered, failed, err = o.FlushSafe(preCanceled)
	if err != nil || delivered != 0 || failed != 0 || sender.calls != 1 {
		t.Fatalf("pre-canceled flush delivered=%d failed=%d calls=%d err=%v", delivered, failed, sender.calls, err)
	}
}

func TestOutboxFlushSafeReturnsPersistenceError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "outbox.json")
	o, err := NewOutbox(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := o.Enqueue(testMessage("m1")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := o.FlushSafe(context.Background()); err == nil {
		t.Fatal("FlushSafe succeeded despite persistence failure")
	}
}

func TestOutboxCancelMatchingAndPrune(t *testing.T) {
	o, _ := NewOutbox("", nil)
	for _, id := range []string{"reminder:r1:100", "reminder:r1:200", "other"} {
		if _, err := o.Enqueue(testMessage(id)); err != nil {
			t.Fatal(err)
		}
	}
	cancelled, err := o.CancelMatching(func(msg Message) bool {
		return strings.HasPrefix(msg.ID, "reminder:r1:")
	})
	if err != nil || cancelled != 2 {
		t.Fatalf("cancelled=%d err=%v", cancelled, err)
	}
	delivered, failed := o.Flush(context.Background())
	if delivered != 1 || failed != 0 {
		t.Fatalf("delivered=%d failed=%d", delivered, failed)
	}
	removed, err := o.Prune(1)
	if err != nil || removed != 2 {
		t.Fatalf("removed=%d err=%v messages=%+v", removed, err, o.Messages())
	}
	msgs := o.Messages()
	if len(msgs) != 1 || msgs[0].State != "dry_run" {
		t.Fatalf("pruned messages=%+v", msgs)
	}
	if _, err := o.Prune(-1); err == nil {
		t.Fatal("negative keepTerminal accepted")
	}
}

func TestBuildSMTPSenderDisabledByDefaultAndSecretHandling(t *testing.T) {
	sender, err := BuildSMTPSender(SMTPOptions{})
	if err != nil || sender != nil {
		t.Fatalf("disabled sender=%v err=%v", sender, err)
	}
	if _, err := BuildSMTPSender(SMTPOptions{Addr: "127.0.0.1:25"}); err == nil {
		t.Fatal("missing from address accepted")
	}
	passwordFile := filepath.Join(t.TempDir(), "password")
	if err := os.WriteFile(passwordFile, []byte("super-secret-value\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = BuildSMTPSender(SMTPOptions{
		Addr: "127.0.0.1:2525", From: "gpu@example.invalid",
		UsernameEnv: "SMTP_USER", PasswordFile: passwordFile,
		Getenv: func(string) string { return "" },
	})
	if err == nil || !strings.Contains(err.Error(), "username is required") {
		t.Fatalf("missing username error=%v", err)
	}
	_, err = BuildSMTPSender(SMTPOptions{
		Addr: "127.0.0.1:2525", From: "gpu@example.invalid",
		UsernameEnv: "SMTP_USER", PasswordEnv: "SMTP_PASS",
		Getenv: func(key string) string {
			if key == "SMTP_USER" {
				return "user"
			}
			return ""
		},
	})
	if err == nil || !strings.Contains(err.Error(), "password is required") {
		t.Fatalf("missing password error=%v", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedAddr := ln.Addr().String()
	_ = ln.Close()
	sender, err = BuildSMTPSender(SMTPOptions{
		Addr: closedAddr, From: "gpu@example.invalid", RequireTLS: true,
		UsernameEnv: "SMTP_USER", PasswordEnv: "SMTP_PASS",
		Getenv: func(key string) string {
			if key == "SMTP_USER" {
				return "user"
			}
			return "secret-pass"
		},
	})
	if err != nil || sender == nil {
		t.Fatalf("sender=%v err=%v", sender, err)
	}
	if sender.cfg.Password != "secret-pass" || sender.cfg.RequireTLS != true {
		t.Fatalf("sender config was not populated")
	}
	err = sender.Send(context.Background(), testMessage("m1"))
	if err == nil {
		t.Fatal("Send succeeded without a listening SMTP server")
	}
	if strings.Contains(err.Error(), "secret-pass") {
		t.Fatalf("SMTP error leaked the password: %v", err)
	}
}
