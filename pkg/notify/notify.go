// Package notify provides an application-level outbox for reservation and
// lease notifications. Delivery is disabled by default: a nil sender records
// dry-run messages, and tests use a loopback SMTP sink. Credentials are never
// included in logs, errors, or message bodies.
package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/filelock"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/fsutil"
)

const (
	MaxRecipientBytes = 320
	MaxSubjectBytes   = 200
	MaxBodyBytes      = 16 << 10
	// MaxOutboxMessages bounds persisted history. Callers prune terminal
	// messages to keep active queues moving.
	MaxOutboxMessages = 2048
	maxOutboxBytes    = 4 << 20
)

// Message is one queued notification. ID is an idempotency/dedupe key chosen
// by the caller (for example "reminder:booking-1:300000").
type Message struct {
	ID               string `json:"id"`
	Kind             string `json:"kind"`
	Recipient        string `json:"recipient"`
	Subject          string `json:"subject"`
	Body             string `json:"body"`
	CreatedAtMillis  int64  `json:"created_at_millis"`
	SentAtMillis     int64  `json:"sent_at_millis,omitempty"`
	NextAttemptMilli int64  `json:"next_attempt_millis,omitempty"`
	Attempts         int    `json:"attempts,omitempty"`
	State            string `json:"state"`
	LastError        string `json:"last_error,omitempty"`
}

// Sender performs one delivery attempt. Implementations must not log or return
// credentials.
type Sender interface {
	Send(ctx context.Context, msg Message) error
}

// Outbox persists queued messages in an optional JSON file and retries failed
// sends with bounded attempts and exponential backoff. It is single-host local
// state, not a durable distributed notification service.
type Outbox struct {
	mu          sync.Mutex
	path        string
	sender      Sender
	now         func() int64
	messages    map[string]Message
	order       []string
	maxAttempts int
	retryBase   time.Duration
	retryMax    time.Duration
}

// NewOutbox loads an existing outbox when path is non-empty. A nil sender
// keeps delivery in dry-run mode.
func NewOutbox(path string, sender Sender) (*Outbox, error) {
	o := &Outbox{
		path: path, sender: sender, now: func() int64 { return time.Now().UnixMilli() },
		messages: make(map[string]Message), maxAttempts: 5,
		retryBase: time.Second, retryMax: time.Minute,
	}
	if path != "" {
		messages, order, err := readOutboxFile(path)
		if err != nil {
			return nil, err
		}
		o.messages = messages
		o.order = order
	}
	return o, nil
}

func readOutboxFile(path string) (map[string]Message, []string, error) {
	messages := make(map[string]Message)
	order := make([]string, 0)
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return messages, order, nil
		}
		return nil, nil, fmt.Errorf("notify: read outbox: %w", err)
	}
	if len(data) > maxOutboxBytes {
		return nil, nil, fmt.Errorf("notify: outbox exceeds %d bytes", maxOutboxBytes)
	}
	var file struct {
		Messages []Message `json:"messages"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, nil, fmt.Errorf("notify: decode outbox: %w", err)
	}
	for _, msg := range file.Messages {
		if msg.ID == "" {
			continue
		}
		if _, duplicate := messages[msg.ID]; duplicate {
			continue
		}
		messages[msg.ID] = msg
		order = append(order, msg.ID)
	}
	return messages, order, nil
}

// lockFileStateLocked serializes file-backed state changes across processes
// and reloads the authoritative on-disk replacement before mutation. The
// caller must hold o.mu. A nil path keeps in-memory behavior and returns a nil
// lock.
func (o *Outbox) lockFileStateLocked() (*filelock.Lock, error) {
	if o.path == "" {
		return nil, nil
	}
	lock, err := filelock.Acquire(o.path + ".lock")
	if err != nil {
		return nil, fmt.Errorf("notify: lock outbox: %w", err)
	}
	messages, order, err := readOutboxFile(o.path)
	if err != nil {
		_ = lock.Release()
		return nil, err
	}
	o.messages = messages
	o.order = order
	return lock, nil
}

// SetClock overrides the clock for tests.
func (o *Outbox) SetClock(now func() int64) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if now != nil {
		o.now = now
	}
}

// SetRetryPolicy adjusts retry attempts/backoff for tests. Zero values keep
// the current setting.
func (o *Outbox) SetRetryPolicy(maxAttempts int, base, max time.Duration) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if maxAttempts > 0 {
		o.maxAttempts = maxAttempts
	}
	if base > 0 {
		o.retryBase = base
	}
	if max > 0 {
		o.retryMax = max
	}
}

// SetSender replaces the delivery sender under the outbox lock so that a
// sender configured after construction takes effect for the next flush. A nil
// sender returns the outbox to dry-run delivery.
func (o *Outbox) SetSender(sender Sender) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.sender = sender
}

// Enqueue validates and stores a message. It returns false when the ID was
// already queued or delivered.
func (o *Outbox) Enqueue(msg Message) (bool, error) {
	if err := validateMessage(msg); err != nil {
		return false, err
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	lock, err := o.lockFileStateLocked()
	if err != nil {
		return false, err
	}
	if lock != nil {
		defer func() { _ = lock.Release() }()
	}
	if _, exists := o.messages[msg.ID]; exists {
		return false, nil
	}
	if len(o.messages) >= MaxOutboxMessages {
		return false, fmt.Errorf("notify: outbox has reached %d messages; prune terminal messages first", MaxOutboxMessages)
	}
	if msg.CreatedAtMillis == 0 {
		msg.CreatedAtMillis = o.now()
	}
	msg.State = "queued"
	o.messages[msg.ID] = msg
	o.order = append(o.order, msg.ID)
	if err := o.saveLocked(); err != nil {
		delete(o.messages, msg.ID)
		o.order = o.order[:len(o.order)-1]
		return false, err
	}
	return true, nil
}

// Flush delivers due messages. With a nil sender messages become dry_run. It
// returns the number of delivered/dry-run messages and the number of failed
// attempts; individual failures stay queued for retry until maxAttempts.
func (o *Outbox) Flush(ctx context.Context) (delivered int, failed int) {
	delivered, failed, _ = o.FlushSafe(ctx)
	return delivered, failed
}

// FlushSafe is Flush with persistence errors returned. A canceled context
// stops before sending the next message and does not consume a retry attempt
// for an in-flight send aborted by that cancellation.
func (o *Outbox) FlushSafe(ctx context.Context) (delivered int, failed int, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	lock, err := o.lockFileStateLocked()
	if err != nil {
		return 0, 0, err
	}
	if lock != nil {
		defer func() { _ = lock.Release() }()
	}
	now := o.now()
	for _, id := range append([]string(nil), o.order...) {
		if ctx.Err() != nil {
			break
		}
		msg, ok := o.messages[id]
		if !ok {
			continue
		}
		if msg.State != "queued" {
			continue
		}
		if msg.NextAttemptMilli > now {
			continue
		}
		if o.sender == nil {
			msg.State = "dry_run"
			msg.SentAtMillis = now
			msg.LastError = ""
			o.messages[id] = msg
			delivered++
			continue
		}
		sendErr := o.sender.Send(ctx, cloneMessage(msg))
		if sendErr == nil {
			msg.State = "sent"
			msg.SentAtMillis = now
			msg.LastError = ""
			o.messages[id] = msg
			delivered++
			continue
		}
		if ctx.Err() != nil {
			break
		}
		failed++
		msg.Attempts++
		msg.LastError = boundedError(sendErr)
		var permanent PermanentError
		if errors.As(sendErr, &permanent) && permanent.PermanentFailure() {
			// Retrying a configuration rejection cannot change the outcome.
			msg.State = "failed"
		} else if msg.Attempts >= o.maxAttempts {
			msg.State = "failed"
		} else {
			msg.State = "queued"
			delay := o.retryBase
			for i := 1; i < msg.Attempts; i++ {
				if delay >= o.retryMax {
					break
				}
				delay *= 2
			}
			if delay > o.retryMax {
				delay = o.retryMax
			}
			msg.NextAttemptMilli = now + delay.Milliseconds()
		}
		o.messages[id] = msg
	}
	if saveErr := o.saveLocked(); saveErr != nil {
		return delivered, failed, saveErr
	}
	return delivered, failed, nil
}

// CancelMatching marks queued messages selected by match as cancelled without
// deleting history. It returns the number cancelled. Already terminal
// messages are left unchanged.
func (o *Outbox) CancelMatching(match func(Message) bool) (int, error) {
	if match == nil {
		return 0, nil
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	lock, err := o.lockFileStateLocked()
	if err != nil {
		return 0, err
	}
	if lock != nil {
		defer func() { _ = lock.Release() }()
	}
	cancelled := 0
	previous := make(map[string]Message, len(o.messages))
	for id, msg := range o.messages {
		previous[id] = msg
	}
	for _, id := range o.order {
		msg, ok := o.messages[id]
		if !ok || msg.State != "queued" || !match(msg) {
			continue
		}
		msg.State = "cancelled"
		o.messages[id] = msg
		cancelled++
	}
	if cancelled == 0 {
		return 0, nil
	}
	if err := o.saveLocked(); err != nil {
		o.messages = previous
		return 0, err
	}
	return cancelled, nil
}

// FailMatching marks queued messages selected by match as failed without
// deleting history. It is used when a notification can no longer be delivered
// in time, so operators see a dead-letter instead of a silent cancellation.
func (o *Outbox) FailMatching(match func(Message) bool, reason string) (int, error) {
	if match == nil {
		return 0, nil
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	lock, err := o.lockFileStateLocked()
	if err != nil {
		return 0, err
	}
	if lock != nil {
		defer func() { _ = lock.Release() }()
	}
	failed := 0
	previous := make(map[string]Message, len(o.messages))
	for id, msg := range o.messages {
		previous[id] = msg
	}
	for _, id := range o.order {
		msg, ok := o.messages[id]
		if !ok || msg.State != "queued" || !match(msg) {
			continue
		}
		msg.State = "failed"
		if reason != "" {
			msg.LastError = reason
		}
		o.messages[id] = msg
		failed++
	}
	if failed == 0 {
		return 0, nil
	}
	if err := o.saveLocked(); err != nil {
		o.messages = previous
		return 0, err
	}
	return failed, nil
}

// RequeueFailed moves dead-letter messages back to queued with a fresh retry
// budget. It is an explicit operator action after fixing SMTP configuration.
func (o *Outbox) RequeueFailed() (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	lock, err := o.lockFileStateLocked()
	if err != nil {
		return 0, err
	}
	if lock != nil {
		defer func() { _ = lock.Release() }()
	}
	requeued := 0
	previous := make(map[string]Message, len(o.messages))
	for id, msg := range o.messages {
		previous[id] = msg
	}
	for _, id := range o.order {
		msg, ok := o.messages[id]
		if !ok || msg.State != "failed" {
			continue
		}
		msg.State = "queued"
		msg.Attempts = 0
		msg.NextAttemptMilli = 0
		msg.LastError = ""
		o.messages[id] = msg
		requeued++
	}
	if requeued == 0 {
		return 0, nil
	}
	if err := o.saveLocked(); err != nil {
		o.messages = previous
		return 0, err
	}
	return requeued, nil
}

// Prune removes the oldest terminal messages while keeping the newest
// keepTerminal terminal records plus all active (queued) messages.
func (o *Outbox) Prune(keepTerminal int) (int, error) {
	if keepTerminal < 0 {
		return 0, errors.New("notify: keepTerminal must be >= 0")
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	lock, err := o.lockFileStateLocked()
	if err != nil {
		return 0, err
	}
	if lock != nil {
		defer func() { _ = lock.Release() }()
	}
	terminal := 0
	for _, id := range o.order {
		if msg, ok := o.messages[id]; ok && msg.State != "queued" {
			terminal++
		}
	}
	if terminal <= keepTerminal {
		return 0, nil
	}
	removeCount := terminal - keepTerminal
	drop := make(map[string]struct{}, removeCount)
	keep := make(map[string]struct{}, keepTerminal)
	// Walk newest-first so the retained records are the most recent terminal
	// messages in insertion/update order.
	for i := len(o.order) - 1; i >= 0 && len(keep) < keepTerminal; i-- {
		id := o.order[i]
		if msg, ok := o.messages[id]; ok && msg.State != "queued" {
			keep[id] = struct{}{}
		}
	}
	for _, id := range o.order {
		msg, ok := o.messages[id]
		if !ok || msg.State == "queued" {
			continue
		}
		if _, retained := keep[id]; !retained {
			drop[id] = struct{}{}
		}
	}
	if len(drop) == 0 {
		return 0, nil
	}
	previousMessages := make(map[string]Message, len(o.messages))
	for id, msg := range o.messages {
		previousMessages[id] = msg
	}
	previousOrder := append([]string(nil), o.order...)
	nextOrder := make([]string, 0, len(o.order)-len(drop))
	for _, id := range o.order {
		if _, removed := drop[id]; removed {
			continue
		}
		nextOrder = append(nextOrder, id)
	}
	for id := range drop {
		delete(o.messages, id)
	}
	o.order = nextOrder
	if err := o.saveLocked(); err != nil {
		o.messages = previousMessages
		o.order = previousOrder
		return 0, err
	}
	return len(drop), nil
}

// Messages returns a copy of queued messages in insertion order.
func (o *Outbox) Messages() []Message {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := make([]Message, 0, len(o.order))
	for _, id := range o.order {
		if msg, ok := o.messages[id]; ok {
			out = append(out, msg)
		}
	}
	return out
}

func validateMessage(msg Message) error {
	if strings.TrimSpace(msg.ID) == "" {
		return errors.New("notify: message id is required")
	}
	if len(msg.ID) > 256 {
		return errors.New("notify: message id exceeds 256 bytes")
	}
	if strings.TrimSpace(msg.Kind) == "" {
		return errors.New("notify: message kind is required")
	}
	if strings.TrimSpace(msg.Recipient) == "" {
		return errors.New("notify: recipient is required")
	}
	if len(msg.Recipient) > MaxRecipientBytes || strings.ContainsAny(msg.Recipient, "\r\n") {
		return errors.New("notify: recipient is invalid")
	}
	if strings.ContainsAny(msg.Subject, "\r\n") || len(msg.Subject) > MaxSubjectBytes {
		return errors.New("notify: subject is invalid")
	}
	if len(msg.Body) > MaxBodyBytes {
		return errors.New("notify: body exceeds limit")
	}
	return nil
}

func cloneMessage(msg Message) Message { return msg }

func boundedError(err error) string {
	if err == nil {
		return ""
	}
	text := err.Error()
	if len(text) > 512 {
		text = text[:512]
	}
	return text
}

func (o *Outbox) saveLocked() error {
	if o.path == "" {
		return nil
	}
	messages := make([]Message, 0, len(o.order))
	for _, id := range o.order {
		if msg, ok := o.messages[id]; ok {
			messages = append(messages, msg)
		}
	}
	data, err := json.Marshal(struct {
		Messages []Message `json:"messages"`
	}{Messages: messages})
	if err != nil {
		return fmt.Errorf("notify: encode outbox: %w", err)
	}
	if len(data) > maxOutboxBytes {
		return fmt.Errorf("notify: outbox exceeds %d bytes", maxOutboxBytes)
	}
	dir := filepath.Dir(o.path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("notify: create outbox dir: %w", err)
	}
	temp, err := os.CreateTemp(dir, "outbox-*.json.tmp")
	if err != nil {
		return fmt.Errorf("notify: create outbox temp: %w", err)
	}
	name := temp.Name()
	cleanup := func() {
		_ = temp.Close()
		_ = os.Remove(name)
	}
	if err := temp.Chmod(0o600); err != nil {
		cleanup()
		return fmt.Errorf("notify: chmod outbox temp: %w", err)
	}
	if _, err := temp.Write(data); err != nil {
		cleanup()
		return fmt.Errorf("notify: write outbox temp: %w", err)
	}
	if err := temp.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("notify: sync outbox temp: %w", err)
	}
	if err := temp.Close(); err != nil {
		cleanup()
		return fmt.Errorf("notify: close outbox temp: %w", err)
	}
	if err := os.Rename(name, o.path); err != nil {
		cleanup()
		return fmt.Errorf("notify: replace outbox: %w", err)
	}
	if err := fsutil.SyncDir(dir); err != nil {
		return fmt.Errorf("notify: sync outbox directory: %w", err)
	}
	return nil
}
