package admission

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// AuditEvent is one durable append-only admission audit record. Sequence is
// assigned by AuditLog and strictly increases across restarts. The log records
// decisions and lifecycle outcomes; the lease journal remains the authoritative
// occupancy state.
type AuditEvent struct {
	Sequence  uint64 `json:"sequence"`
	AtMillis  int64  `json:"at_millis"`
	Kind      string `json:"kind"`
	Outcome   string `json:"outcome,omitempty"`
	Method    string `json:"method,omitempty"`
	Caller    string `json:"caller,omitempty"`
	RequestID string `json:"request_id,omitempty"`
	PodID     string `json:"pod_id,omitempty"`
	CardID    string `json:"card_id,omitempty"`
	Node      string `json:"node,omitempty"`
	LeaseID   string `json:"lease_id,omitempty"`
	State     string `json:"state,omitempty"`
	Reason    string `json:"reason,omitempty"`
	Detail    string `json:"detail,omitempty"`
}

// AuditLog appends JSON lines to a file with an fsync per record. Open and
// Append fail closed on a corrupt or out-of-order existing log; a crash can
// leave at most one incomplete trailing line, which is rejected on reopen.
type AuditLog struct {
	path string
	mu   sync.Mutex
	file *os.File
	seq  uint64
}

// OpenAuditLog opens or creates path, validates existing records, and returns
// an append-only log. The file is mode 0600 because it may include pod, card,
// and caller identifiers.
func OpenAuditLog(path string) (*AuditLog, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("admission: audit log path is empty")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return nil, fmt.Errorf("admission: create audit log dir: %w", err)
	}
	var seq uint64
	if _, err := os.Stat(path); err == nil {
		events, loadErr := ReadAuditLog(path)
		if loadErr != nil {
			return nil, loadErr
		}
		if len(events) > 0 {
			seq = events[len(events)-1].Sequence
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("admission: stat audit log %s: %w", path, err)
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, fmt.Errorf("admission: open audit log %s: %w", path, err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		file.Close()
		return nil, fmt.Errorf("admission: chmod audit log %s: %w", path, err)
	}
	return &AuditLog{path: path, file: file, seq: seq}, nil
}

// Append assigns the next sequence, writes one JSON line, and fsyncs it.
func (l *AuditLog) Append(event AuditEvent) error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return fmt.Errorf("admission: audit log is closed")
	}
	if event.Kind == "" {
		return fmt.Errorf("admission: audit event has no kind")
	}
	if event.AtMillis < 0 {
		return fmt.Errorf("admission: audit event has a negative timestamp")
	}
	event.Sequence = l.seq + 1
	data, err := json.Marshal(event)
	if err != nil {
		return fmt.Errorf("admission: encode audit event: %w", err)
	}
	data = append(data, '\n')
	if _, err := l.file.Write(data); err != nil {
		return fmt.Errorf("admission: write audit event: %w", err)
	}
	l.seq = event.Sequence
	if err := l.file.Sync(); err != nil {
		return fmt.Errorf("admission: sync audit event: %w", err)
	}
	return nil
}

// LastSequence returns the last sequence assigned or loaded.
func (l *AuditLog) LastSequence() uint64 {
	if l == nil {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.seq
}

// Path returns the configured audit log path.
func (l *AuditLog) Path() string {
	if l == nil {
		return ""
	}
	return l.path
}

// Close flushes and closes the file.
func (l *AuditLog) Close() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return nil
	}
	syncErr := l.file.Sync()
	closeErr := l.file.Close()
	l.file = nil
	if syncErr != nil {
		return fmt.Errorf("admission: sync audit log: %w", syncErr)
	}
	if closeErr != nil {
		return fmt.Errorf("admission: close audit log: %w", closeErr)
	}
	return nil
}

// ReadAuditLog reads and validates an append-only audit log file.
func ReadAuditLog(path string) ([]AuditEvent, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("admission: audit log path is empty")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("admission: read audit log %s: %w", path, err)
	}
	var events []AuditEvent
	var previous uint64
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	line := 0
	for scanner.Scan() {
		line++
		raw := bytes.TrimSpace(scanner.Bytes())
		if len(raw) == 0 {
			return nil, fmt.Errorf("admission: audit log %s has an empty line %d", path, line)
		}
		var event AuditEvent
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&event); err != nil {
			return nil, fmt.Errorf("admission: audit log %s line %d: %w", path, line, err)
		}
		if event.Kind == "" {
			return nil, fmt.Errorf("admission: audit log %s line %d has no kind", path, line)
		}
		if event.Sequence == 0 || event.Sequence <= previous {
			return nil, fmt.Errorf("admission: audit log %s line %d has sequence %d after %d", path, line, event.Sequence, previous)
		}
		if event.AtMillis < 0 {
			return nil, fmt.Errorf("admission: audit log %s line %d has a negative timestamp", path, line)
		}
		previous = event.Sequence
		events = append(events, event)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("admission: read audit log %s: %w", path, err)
	}
	if len(data) > 0 && data[len(data)-1] != '\n' {
		return nil, fmt.Errorf("admission: audit log %s has a truncated trailing line", path)
	}
	return events, nil
}
