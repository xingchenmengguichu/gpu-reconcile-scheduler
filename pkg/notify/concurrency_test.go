package notify

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/filelock"
)

func concurrencyAlert(id string, nowMillis int64) Alert {
	return Alert{
		ID:               id,
		Type:             "lease_stale",
		Severity:         "warning",
		Status:           "firing",
		DedupeKey:        "test-dedupe-" + id,
		Source:           "lease",
		Cluster:          "cluster-test",
		Region:           "region-test",
		Zone:             "zone-test",
		Node:             "node-test",
		CardID:           "card-test",
		LeaseID:          "lease-test",
		ObservedAtMillis: nowMillis,
		Summary:          "Lease convergence is stale",
	}
}

func TestConfirmationConcurrentCreatesDoNotLoseRecords(t *testing.T) {
	path := filepath.Join(t.TempDir(), "confirmations.json")
	const total = 24
	var waitGroup sync.WaitGroup
	failures := make(chan error, total)
	for index := 0; index < total; index++ {
		waitGroup.Add(1)
		go func(worker int) {
			defer waitGroup.Done()
			alert := concurrencyAlert(fmt.Sprintf("alert-%d", worker), 1700000000000)
			if _, _, err := CreateConfirmation(path, alert, "operator", 60_000, 1700000000000); err != nil {
				failures <- err
			}
		}(index)
	}
	waitGroup.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("concurrent create: %v", err)
	}
	records, err := loadConfirmations(path)
	if err != nil {
		t.Fatalf("load confirmations: %v", err)
	}
	if len(records) != total {
		t.Fatalf("record count = %d, want %d", len(records), total)
	}
	seen := make(map[string]struct{}, len(records))
	for _, record := range records {
		if _, duplicate := seen[record.HandleHash]; duplicate {
			t.Fatalf("duplicate confirmation handle hash %s", record.HandleHash)
		}
		seen[record.HandleHash] = struct{}{}
	}
}

func TestConfirmationLockContentionWaitsAndFailsClosed(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "confirmations.json")
	lock, err := filelock.Acquire(path + ".lock")
	if err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() {
		_, _, createErr := CreateConfirmation(path, concurrencyAlert("locked-alert", 1700000000000), "operator", 60_000, 1700000000000)
		result <- createErr
	}()
	select {
	case err := <-result:
		_ = lock.Release()
		t.Fatalf("confirmation proceeded while lock was held: %v", err)
	case <-time.After(60 * time.Millisecond):
	}
	if err := lock.Release(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("confirmation after release: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("confirmation did not proceed after lock release")
	}
	blocker := filepath.Join(dir, "not-a-directory")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := CreateConfirmation(filepath.Join(blocker, "confirmations.json"), concurrencyAlert("bad-path", 1700000000000), "operator", 60_000, 1700000000000); err == nil {
		t.Fatal("confirmation accepted an unusable store path")
	}
}

func TestOutboxConcurrentInstancesPreserveMessagesAndSerialize(t *testing.T) {
	path := filepath.Join(t.TempDir(), "outbox.json")
	first, err := NewOutbox(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	second, err := NewOutbox(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	var waitGroup sync.WaitGroup
	for index := 0; index < 2; index++ {
		waitGroup.Add(1)
		go func(instance int) {
			defer waitGroup.Done()
			target := first
			if instance == 1 {
				target = second
			}
			for item := 0; item < 10; item++ {
				msg := Message{
					ID:        fmt.Sprintf("instance-%d-%d", instance, item),
					Kind:      "test",
					Recipient: "recipient@example.invalid",
					Subject:   "test",
					Body:      "test",
				}
				if _, err := target.Enqueue(msg); err != nil {
					t.Errorf("enqueue: %v", err)
				}
			}
		}(index)
	}
	waitGroup.Wait()
	reloaded, err := NewOutbox(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(reloaded.Messages()); got != 20 {
		t.Fatalf("outbox message count = %d, want 20", got)
	}
	duplicate := Message{ID: "instance-0-0", Kind: "test", Recipient: "recipient@example.invalid", Subject: "test", Body: "test"}
	if enqueued, err := second.Enqueue(duplicate); err != nil || enqueued {
		t.Fatalf("duplicate enqueue = %t, %v; want false, nil", enqueued, err)
	}
	// Holding the file lock must block a mutation until release; this is the
	// same advisory lock a cooperating process takes.
	lock, err := filelock.Acquire(path + ".lock")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, enqueueErr := first.Enqueue(Message{ID: "after-lock", Kind: "test", Recipient: "recipient@example.invalid", Subject: "test", Body: "test"})
		done <- enqueueErr
	}()
	select {
	case err := <-done:
		_ = lock.Release()
		t.Fatalf("outbox mutation proceeded while lock was held: %v", err)
	case <-time.After(60 * time.Millisecond):
	}
	if err := lock.Release(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("outbox mutation after release: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("outbox mutation did not proceed after lock release")
	}
}

func TestOutboxConcurrentFlushDoesNotResendMessages(t *testing.T) {
	path := filepath.Join(t.TempDir(), "outbox.json")
	seeded, err := NewOutbox(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	for index := 0; index < 8; index++ {
		if _, err := seeded.Enqueue(Message{
			ID:        fmt.Sprintf("flush-%d", index),
			Kind:      "test",
			Recipient: "recipient@example.invalid",
			Subject:   "test",
			Body:      "test",
		}); err != nil {
			t.Fatal(err)
		}
	}
	first, err := NewOutbox(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	second, err := NewOutbox(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	var waitGroup sync.WaitGroup
	var mu sync.Mutex
	totalDelivered := 0
	for _, instance := range []*Outbox{first, second} {
		waitGroup.Add(1)
		go func(outbox *Outbox) {
			defer waitGroup.Done()
			delivered, failed, flushErr := outbox.FlushSafe(context.Background())
			if flushErr != nil || failed != 0 {
				t.Errorf("flush delivered=%d failed=%d err=%v", delivered, failed, flushErr)
			}
			mu.Lock()
			totalDelivered += delivered
			mu.Unlock()
		}(instance)
	}
	waitGroup.Wait()
	if totalDelivered != 8 {
		t.Fatalf("total delivered = %d, want 8 (no duplicates)", totalDelivered)
	}
	final, err := NewOutbox(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, message := range final.Messages() {
		if message.State != "dry_run" {
			t.Fatalf("message %s state = %q, want dry_run", message.ID, message.State)
		}
	}
}

func TestOutboxCorruptFileFailsClosedOnMutation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "outbox.json")
	outbox, err := NewOutbox(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := outbox.Enqueue(Message{ID: "seed", Kind: "test", Recipient: "recipient@example.invalid", Subject: "test", Body: "test"}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := outbox.Enqueue(Message{ID: "next", Kind: "test", Recipient: "recipient@example.invalid", Subject: "test", Body: "test"}); err == nil {
		t.Fatal("outbox mutation succeeded with corrupt persisted state")
	}
	if err := os.WriteFile(path, []byte(`{"messages":[{"id":"x","kind":"test","recipient":"ok","subject":"s","state":"failed"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := outbox.Enqueue(Message{ID: "next", Kind: "test", Recipient: "recipient@example.invalid", Subject: "test", Body: "test"}); err != nil {
		t.Fatalf("outbox did not reload valid disk state: %v", err)
	}
}

func TestSuppressorSharedStateReloadsAndSerializes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "suppressor.json")
	nowMillis := int64(1700000000000)
	first, err := NewAlertSuppressor(path, time.Minute, nil)
	if err != nil {
		t.Fatal(err)
	}
	second, err := NewAlertSuppressor(path, time.Minute, nil)
	if err != nil {
		t.Fatal(err)
	}
	decision, err := first.Evaluate(concurrencyAlert("helper-alert", nowMillis), nowMillis)
	if err != nil || !decision.Allowed {
		t.Fatalf("first decision = %+v, %v", decision, err)
	}
	reloadedDecision, err := second.Evaluate(concurrencyAlert("helper-alert", nowMillis), nowMillis+1000)
	if err != nil {
		t.Fatal(err)
	}
	if reloadedDecision.Allowed || reloadedDecision.Reason != "cooldown" {
		t.Fatalf("second instance decision = %+v, want cooldown", reloadedDecision)
	}
	// Concurrent evaluations for distinct keys must all persist.
	const keys = 12
	var waitGroup sync.WaitGroup
	failures := make(chan error, keys)
	for index := 0; index < keys; index++ {
		waitGroup.Add(1)
		go func(worker int) {
			defer waitGroup.Done()
			alert := concurrencyAlert(fmt.Sprintf("worker-%d", worker), nowMillis+int64(worker))
			if _, err := second.Evaluate(alert, nowMillis+int64(worker)); err != nil {
				failures <- err
			}
		}(index)
	}
	waitGroup.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("concurrent evaluate: %v", err)
	}
	reloaded, err := NewAlertSuppressor(path, time.Minute, nil)
	if err != nil {
		t.Fatal(err)
	}
	for index := 0; index < keys; index++ {
		alert := concurrencyAlert(fmt.Sprintf("worker-%d", index), nowMillis+int64(index))
		decision, err := reloaded.Evaluate(alert, nowMillis+int64(index)+100)
		if err != nil {
			t.Fatal(err)
		}
		if decision.Allowed || decision.Reason != "cooldown" {
			t.Fatalf("worker %d state not persisted: %+v", index, decision)
		}
	}
	// Holding the file lock blocks evaluation until release.
	lock, err := filelock.Acquire(path + ".lock")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, evaluateErr := reloaded.Evaluate(concurrencyAlert("locked", nowMillis+100), nowMillis+100)
		done <- evaluateErr
	}()
	select {
	case err := <-done:
		_ = lock.Release()
		t.Fatalf("suppressor evaluation proceeded while lock was held: %v", err)
	case <-time.After(60 * time.Millisecond):
	}
	if err := lock.Release(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("suppressor evaluation after release: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("suppressor evaluation did not proceed after lock release")
	}
	if err := os.WriteFile(path, []byte(`{"version":99,"states":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := reloaded.Evaluate(concurrencyAlert("helper-alert", nowMillis), nowMillis+2000); err == nil {
		t.Fatal("suppressor accepted corrupt persisted state")
	}
}

func TestExplicitConfirmationBypassesAutomaticCooldown(t *testing.T) {
	dir := t.TempDir()
	confirmationPath := filepath.Join(dir, "confirmations.json")
	outboxPath := filepath.Join(dir, "outbox.json")
	suppressorPath := filepath.Join(dir, "suppressor.json")
	outbox, err := NewOutbox(outboxPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	suppressor, err := NewAlertSuppressor(suppressorPath, time.Hour, nil)
	if err != nil {
		t.Fatal(err)
	}
	nowMillis := int64(1700000000000)
	alert := concurrencyAlert("explicit-alert", nowMillis)
	firstDecision, err := suppressor.Evaluate(alert, nowMillis)
	if err != nil || !firstDecision.Allowed {
		t.Fatalf("initial policy decision = %+v, %v", firstDecision, err)
	}
	if _, _, err := CreateConfirmation(confirmationPath, alert, "operator", 60_000, nowMillis); err != nil {
		t.Fatal(err)
	}
	_, handle, err := CreateConfirmation(confirmationPath, alert, "operator", 60_000, nowMillis+1)
	if err != nil {
		t.Fatal(err)
	}
	confirmed, err := ConfirmAlert(confirmationPath, handle, "operator-user", "operator", nowMillis+2, outbox)
	if err != nil || !confirmed.OutboxEnqueued {
		t.Fatalf("explicit confirm = %+v, %v; want enqueued", confirmed, err)
	}
	secondAlert := concurrencyAlert("explicit-alert-2", nowMillis+3)
	secondAlert.DedupeKey = alert.DedupeKey
	secondDecision, err := suppressor.Evaluate(secondAlert, nowMillis+3)
	if err != nil || secondDecision.Allowed || secondDecision.Reason != "cooldown" {
		t.Fatalf("automatic policy decision = %+v, %v; want cooldown", secondDecision, err)
	}
}
