package notify

import (
	"bufio"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fakeSender struct {
	failCount int
	calls     int
	sent      []Message
}

func (f *fakeSender) Send(_ context.Context, msg Message) error {
	f.calls++
	if f.calls <= f.failCount {
		return errors.New("transient smtp failure")
	}
	f.sent = append(f.sent, msg)
	return nil
}

func testMessage(id string) Message {
	return Message{
		ID: id, Kind: "reservation_planned", Recipient: "user@example.invalid",
		Subject: "GPU reservation planned", Body: "Your reservation is planned.",
	}
}

func TestOutboxDedupeDryRunAndPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "outbox.json")
	o, err := NewOutbox(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	added, err := o.Enqueue(Message{ID: "m1", Kind: "k", Recipient: "u@example.invalid", Subject: "s", Body: "b"})
	if err != nil || !added {
		t.Fatalf("enqueue added=%v err=%v", added, err)
	}
	again, err := o.Enqueue(Message{ID: "m1", Kind: "k", Recipient: "u@example.invalid", Subject: "s", Body: "b"})
	if err != nil || again {
		t.Fatalf("duplicate enqueue added=%v err=%v", again, err)
	}
	if delivered, failed := o.Flush(context.Background()); delivered != 1 || failed != 0 {
		t.Fatalf("dry-run flush delivered=%d failed=%d", delivered, failed)
	}
	msgs := o.Messages()
	if len(msgs) != 1 || msgs[0].State != "dry_run" {
		t.Fatalf("messages = %+v", msgs)
	}
	reopened, err := NewOutbox(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if msgs := reopened.Messages(); len(msgs) != 1 || msgs[0].ID != "m1" || msgs[0].State != "dry_run" {
		t.Fatalf("reopened messages = %+v", msgs)
	}
}

func TestOutboxRetryBackoff(t *testing.T) {
	sender := &fakeSender{failCount: 2}
	o, err := NewOutbox("", sender)
	if err != nil {
		t.Fatal(err)
	}
	now := int64(1_000)
	o.SetClock(func() int64 { return now })
	o.SetRetryPolicy(5, 100*time.Millisecond, time.Second)
	if _, err := o.Enqueue(testMessage("m1")); err != nil {
		t.Fatal(err)
	}
	if delivered, failed := o.Flush(context.Background()); delivered != 0 || failed != 1 {
		t.Fatalf("first flush delivered=%d failed=%d", delivered, failed)
	}
	if delivered, failed := o.Flush(context.Background()); delivered != 0 || failed != 0 {
		t.Fatalf("flush during backoff delivered=%d failed=%d", delivered, failed)
	}
	now += 100
	if delivered, failed := o.Flush(context.Background()); delivered != 0 || failed != 1 {
		t.Fatalf("second flush delivered=%d failed=%d", delivered, failed)
	}
	now += 200
	if delivered, failed := o.Flush(context.Background()); delivered != 1 || failed != 0 {
		t.Fatalf("third flush delivered=%d failed=%d", delivered, failed)
	}
	msgs := o.Messages()
	if len(msgs) != 1 || msgs[0].State != "sent" || len(sender.sent) != 1 || msgs[0].Attempts != 2 {
		t.Fatalf("final messages=%+v sent=%+v", msgs, sender.sent)
	}
}

func TestOutboxFailMatchingAndRequeueFailed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "outbox.json")
	sender := &fakeSender{failCount: 1}
	o, err := NewOutbox(path, sender)
	if err != nil {
		t.Fatal(err)
	}
	now := int64(1000)
	o.SetClock(func() int64 { return now })
	o.SetRetryPolicy(5, time.Second, time.Second)
	if _, err := o.Enqueue(testMessage("m1")); err != nil {
		t.Fatal(err)
	}
	if delivered, failed := o.Flush(context.Background()); delivered != 0 || failed != 1 {
		t.Fatalf("first flush delivered=%d failed=%d", delivered, failed)
	}
	failed, err := o.FailMatching(func(msg Message) bool { return msg.ID == "m1" }, "expired before delivery")
	if err != nil || failed != 1 {
		t.Fatalf("FailMatching failed=%d err=%v", failed, err)
	}
	reopened, err := NewOutbox(path, sender)
	if err != nil {
		t.Fatal(err)
	}
	if msgs := reopened.Messages(); len(msgs) != 1 || msgs[0].State != "failed" || msgs[0].LastError == "" {
		t.Fatalf("persisted failed message = %+v", msgs)
	}
	requeued, err := reopened.RequeueFailed()
	if err != nil || requeued != 1 {
		t.Fatalf("RequeueFailed=%d err=%v", requeued, err)
	}
	now += 1000
	reopened.SetClock(func() int64 { return now })
	if delivered, failure := reopened.Flush(context.Background()); delivered != 1 || failure != 0 {
		t.Fatalf("post-requeue flush delivered=%d failed=%d", delivered, failure)
	}
}

func TestOutboxValidation(t *testing.T) {
	o, _ := NewOutbox("", nil)
	if _, err := o.Enqueue(Message{ID: "", Kind: "k", Recipient: "a@b", Subject: "s"}); err == nil {
		t.Fatal("empty id accepted")
	}
	if _, err := o.Enqueue(Message{ID: "m", Kind: "k", Recipient: "a@b\r\nBcc: evil@example.invalid", Subject: "s"}); err == nil {
		t.Fatal("header injection recipient accepted")
	}
	if _, err := o.Enqueue(Message{ID: "m", Kind: "k", Recipient: "a@b", Subject: "line\r\nbreak"}); err == nil {
		t.Fatal("header injection subject accepted")
	}
}

func TestSMTPSenderLoopback(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	received := make(chan string, 1)
	go serveFakeSMTP(ln, received)
	sender, err := NewSMTPSender(SMTPConfig{
		Addr: ln.Addr().String(), Host: "127.0.0.1", From: "gpu@example.invalid",
		Timeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	msg := testMessage("m1")
	msg.Body = "line one\nline two"
	if err := sender.Send(context.Background(), msg); err != nil {
		t.Fatalf("Send: %v", err)
	}
	select {
	case data := <-received:
		for _, want := range []string{"To: user@example.invalid", "Subject: GPU reservation planned", "line one", "line two"} {
			if !strings.Contains(data, want) {
				t.Fatalf("SMTP data misses %q:\n%s", want, data)
			}
		}
	case <-time.After(2 * time.Second):
		t.Fatal("SMTP server received no message")
	}
}

func TestSMTPSenderRequiresTLSWhenConfigured(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	go serveFakeSMTP(ln, make(chan string, 1))
	sender, err := NewSMTPSender(SMTPConfig{
		Addr: ln.Addr().String(), Host: "127.0.0.1", From: "gpu@example.invalid",
		RequireTLS: true, Timeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	err = sender.Send(context.Background(), testMessage("m1"))
	if err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Fatalf("error = %v, want STARTTLS rejection", err)
	}
}

func serveFakeSMTP(ln net.Listener, received chan<- string) {
	conn, err := ln.Accept()
	if err != nil {
		return
	}
	defer func() { _ = conn.Close() }()
	reader := bufio.NewReader(conn)
	writer := bufio.NewWriter(conn)
	write := func(line string) {
		_, _ = writer.WriteString(line + "\r\n")
		_ = writer.Flush()
	}
	write("220 localhost ESMTP")
	inData := false
	var data strings.Builder
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		if inData {
			if line == "." {
				inData = false
				select {
				case received <- data.String():
				default:
				}
				write("250 OK")
				continue
			}
			data.WriteString(line)
			data.WriteByte('\n')
			continue
		}
		upper := strings.ToUpper(line)
		switch {
		case strings.HasPrefix(upper, "EHLO"), strings.HasPrefix(upper, "HELO"):
			write("250-localhost")
			write("250 OK")
		case strings.HasPrefix(upper, "MAIL FROM"), strings.HasPrefix(upper, "RCPT TO"):
			write("250 OK")
		case strings.HasPrefix(upper, "DATA"):
			inData = true
			write("354 End data with <CR><LF>.<CR><LF>")
		case strings.HasPrefix(upper, "QUIT"):
			write("221 Bye")
			return
		default:
			write("250 OK")
		}
	}
}

func TestOutboxFilePermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "outbox.json")
	o, err := NewOutbox(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := o.Enqueue(testMessage("m1")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}
