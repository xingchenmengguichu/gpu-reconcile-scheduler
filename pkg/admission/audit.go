package admission

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// AuditEvent is one durable append-only admission audit record. Sequence is
// assigned by AuditLog and strictly increases across restarts and rotations.
// The log records decisions and lifecycle outcomes; the lease journal remains
// the authoritative occupancy state.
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

// AuditLogOptions configures bounded rotation for an audit log. MaxBytes=0
// disables rotation. When MaxBytes>0, Backups must be at least 1; older
// segments are named <path>.1 (newest) through <path>.N (oldest).
type AuditLogOptions struct {
	MaxBytes int64
	Backups  int
}

// AuditLog appends JSON lines to a file with an fsync per record. Open and
// Append fail closed on a corrupt or out-of-order existing log; a crash can
// leave at most one incomplete trailing line, which is rejected on reopen.
// Optional size rotation preserves sequence continuity across segments.
type AuditLog struct {
	path     string
	mu       sync.Mutex
	file     *os.File
	seq      uint64
	size     int64
	maxBytes int64
	backups  int
	broken   error
	lastErr  error
}

type auditSegment struct {
	First uint64
	Last  uint64
	Count int
	Size  int64
}

func auditBackupPath(path string, index int) string {
	return fmt.Sprintf("%s.%d", path, index)
}

// OpenAuditLog opens or creates path without rotation. It is kept for callers
// that do not opt into bounded audit-log storage.
func OpenAuditLog(path string) (*AuditLog, error) {
	return OpenAuditLogWithOptions(path, AuditLogOptions{})
}

// OpenAuditLogWithOptions opens or creates path, validates existing current
// and retained backup segments, recovers the sequence from the newest segment
// when current is missing or empty, and returns an append-only log. The file
// is mode 0600 because it may include pod, card, and caller identifiers.
func OpenAuditLogWithOptions(path string, opts AuditLogOptions) (*AuditLog, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("admission: audit log path is empty")
	}
	if opts.MaxBytes < 0 {
		return nil, fmt.Errorf("admission: audit max bytes must be >= 0")
	}
	if opts.Backups < 0 {
		return nil, fmt.Errorf("admission: audit backups must be >= 0")
	}
	if opts.MaxBytes > 0 && opts.Backups < 1 {
		return nil, fmt.Errorf("admission: audit backups must be >= 1 when rotation is enabled")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return nil, fmt.Errorf("admission: create audit log dir: %w", err)
	}

	current, currentExists, err := loadAuditSegment(path)
	if err != nil {
		return nil, fmt.Errorf("admission: audit log %s: %w", path, err)
	}
	backupLimit := opts.Backups
	if backupLimit < 1 {
		backupLimit = 1
	}
	var segments []auditSegment
	anyBackup := false
	for index := backupLimit; index >= 1; index-- {
		backupPath := auditBackupPath(path, index)
		segment, exists, err := loadAuditSegment(backupPath)
		if err != nil {
			return nil, fmt.Errorf("admission: audit log backup %s: %w", backupPath, err)
		}
		if !exists {
			continue
		}
		anyBackup = true
		if segment.Count == 0 {
			return nil, fmt.Errorf("admission: audit log backup %s is empty", backupPath)
		}
		segments = append(segments, segment)
	}
	if anyBackup {
		if _, err := os.Stat(auditBackupPath(path, 1)); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil, fmt.Errorf("admission: audit log backup %s is missing while newer backups exist", auditBackupPath(path, 1))
			}
			return nil, fmt.Errorf("admission: stat audit log backup: %w", err)
		}
	}
	var previousLast uint64
	for index, segment := range segments {
		if index > 0 && segment.First != previousLast+1 {
			return nil, fmt.Errorf("admission: audit log backup segments are not sequence-contiguous (expected %d, found %d)", previousLast+1, segment.First)
		}
		previousLast = segment.Last
	}
	var seq uint64
	switch {
	case current.Count > 0:
		if previousLast > 0 && current.First != previousLast+1 {
			return nil, fmt.Errorf("admission: audit log current segment is not sequence-contiguous (expected %d, found %d)", previousLast+1, current.First)
		}
		seq = current.Last
	case previousLast > 0:
		seq = previousLast
	}

	file, err := openAuditFile(path)
	if err != nil {
		return nil, err
	}
	size := int64(0)
	if currentExists {
		size = current.Size
	}
	return &AuditLog{
		path:     path,
		file:     file,
		seq:      seq,
		size:     size,
		maxBytes: opts.MaxBytes,
		backups:  opts.Backups,
	}, nil
}

func openAuditFile(path string) (*os.File, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, fmt.Errorf("admission: open audit log %s: %w", path, err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		file.Close()
		return nil, fmt.Errorf("admission: chmod audit log %s: %w", path, err)
	}
	return file, nil
}

// Append assigns the next sequence, rotates first when this record would
// exceed MaxBytes, writes one JSON line, and fsyncs it. A partial write is
// truncated back to the previous record boundary; if that repair fails the log
// latches broken and refuses further appends.
func (l *AuditLog) Append(event AuditEvent) error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.broken != nil {
		return l.broken
	}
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
	if l.maxBytes > 0 && l.size > 0 && l.size+int64(len(data)) > l.maxBytes {
		if err := l.rotateLocked(); err != nil {
			l.broken = fmt.Errorf("admission: audit log rotation failed: %w", err)
			l.lastErr = l.broken
			return l.broken
		}
	}
	previousSize := l.size
	written, err := l.file.Write(data)
	if err != nil || written != len(data) {
		if written > 0 || err != nil {
			if truncErr := l.file.Truncate(previousSize); truncErr != nil {
				l.broken = fmt.Errorf("admission: audit log partial write could not be repaired: %w", truncErr)
				l.lastErr = l.broken
				return l.broken
			}
			_ = l.file.Sync()
		}
		if err != nil {
			l.lastErr = fmt.Errorf("admission: write audit event: %w", err)
			return l.lastErr
		}
		l.lastErr = fmt.Errorf("admission: short write to audit log: wrote %d of %d bytes", written, len(data))
		return l.lastErr
	}
	l.seq = event.Sequence
	l.size = previousSize + int64(len(data))
	if err := l.file.Sync(); err != nil {
		l.lastErr = fmt.Errorf("admission: sync audit event: %w", err)
		return l.lastErr
	}
	l.lastErr = nil
	return nil
}

func (l *AuditLog) rotateLocked() error {
	if l.maxBytes <= 0 || l.backups < 1 {
		return nil
	}
	if l.file != nil {
		if err := l.file.Sync(); err != nil {
			return fmt.Errorf("sync audit log before rotation: %w", err)
		}
		if err := l.file.Close(); err != nil {
			l.file = nil
			return fmt.Errorf("close audit log before rotation: %w", err)
		}
		l.file = nil
	}
	oldest := auditBackupPath(l.path, l.backups)
	if err := os.Remove(oldest); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove oldest audit backup: %w", err)
	}
	for index := l.backups - 1; index >= 1; index-- {
		src := auditBackupPath(l.path, index)
		dst := auditBackupPath(l.path, index+1)
		if err := os.Rename(src, dst); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("shift audit backup %d: %w", index, err)
		}
	}
	if err := os.Rename(l.path, auditBackupPath(l.path, 1)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("rotate audit log: %w", err)
	}
	if err := syncAuditDir(filepath.Dir(l.path)); err != nil {
		return fmt.Errorf("sync audit log dir: %w", err)
	}
	file, err := openAuditFile(l.path)
	if err != nil {
		return err
	}
	l.file = file
	l.size = 0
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

// Health reports whether the audit log can currently accept appends. A broken
// rotation or partial-write latch stays failed; a transient write/sync error
// clears after a later successful append.
func (l *AuditLog) Health() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.broken != nil {
		return l.broken
	}
	if l.lastErr != nil {
		return fmt.Errorf("admission: last audit write failed: %w", l.lastErr)
	}
	if l.file == nil {
		return fmt.Errorf("admission: audit log is closed")
	}
	return nil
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

// ReadAuditLog reads and validates one append-only audit log segment.
func ReadAuditLog(path string) ([]AuditEvent, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("admission: audit log path is empty")
	}
	var events []AuditEvent
	_, err := scanAuditLog(path, true, &events)
	if err != nil {
		return nil, err
	}
	return events, nil
}

func loadAuditSegment(path string) (auditSegment, bool, error) {
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return auditSegment{}, false, nil
		}
		return auditSegment{}, false, fmt.Errorf("stat audit log %s: %w", path, err)
	}
	segment, err := scanAuditLog(path, false, nil)
	if err != nil {
		return auditSegment{}, true, err
	}
	return segment, true, nil
}

func scanAuditLog(path string, collect bool, events *[]AuditEvent) (auditSegment, error) {
	file, err := os.Open(path)
	if err != nil {
		return auditSegment{}, fmt.Errorf("admission: read audit log %s: %w", path, err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return auditSegment{}, fmt.Errorf("admission: stat audit log %s: %w", path, err)
	}
	if info.Size() > 0 {
		last := make([]byte, 1)
		if _, err := file.ReadAt(last, info.Size()-1); err != nil {
			return auditSegment{}, fmt.Errorf("admission: audit log %s: %w", path, err)
		}
		if last[0] != '\n' {
			return auditSegment{}, fmt.Errorf("admission: audit log %s has a truncated trailing line", path)
		}
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return auditSegment{}, fmt.Errorf("admission: audit log %s: %w", path, err)
	}
	segment, err := scanAuditReader(path, file, collect, events)
	if err != nil {
		return auditSegment{}, err
	}
	segment.Size = info.Size()
	return segment, nil
}

func scanAuditBytes(path string, data []byte, collect bool, events *[]AuditEvent) (auditSegment, error) {
	if len(data) > 0 && data[len(data)-1] != '\n' {
		return auditSegment{}, fmt.Errorf("admission: audit log %s has a truncated trailing line", path)
	}
	segment, err := scanAuditReader(path, bytes.NewReader(data), collect, events)
	if err != nil {
		return auditSegment{}, err
	}
	segment.Size = int64(len(data))
	return segment, nil
}

func scanAuditReader(path string, reader io.Reader, collect bool, events *[]AuditEvent) (auditSegment, error) {
	var segment auditSegment
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	line := 0
	for scanner.Scan() {
		line++
		raw := bytes.TrimSpace(scanner.Bytes())
		if len(raw) == 0 {
			return auditSegment{}, fmt.Errorf("admission: audit log %s has an empty line %d", path, line)
		}
		var event AuditEvent
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&event); err != nil {
			return auditSegment{}, fmt.Errorf("admission: audit log %s line %d: %w", path, line, err)
		}
		var extra any
		if err := dec.Decode(&extra); err != io.EOF {
			if err == nil {
				return auditSegment{}, fmt.Errorf("admission: audit log %s line %d has multiple JSON values", path, line)
			}
			return auditSegment{}, fmt.Errorf("admission: audit log %s line %d: %w", path, line, err)
		}
		if event.Kind == "" {
			return auditSegment{}, fmt.Errorf("admission: audit log %s line %d has no kind", path, line)
		}
		if event.Sequence == 0 {
			return auditSegment{}, fmt.Errorf("admission: audit log %s line %d has sequence 0", path, line)
		}
		if event.AtMillis < 0 {
			return auditSegment{}, fmt.Errorf("admission: audit log %s line %d has a negative timestamp", path, line)
		}
		if segment.Count == 0 {
			segment.First = event.Sequence
		} else if event.Sequence != segment.Last+1 {
			return auditSegment{}, fmt.Errorf("admission: audit log %s line %d has sequence %d after %d", path, line, event.Sequence, segment.Last)
		}
		segment.Last = event.Sequence
		segment.Count++
		if collect && events != nil {
			*events = append(*events, event)
		}
	}
	if err := scanner.Err(); err != nil {
		return auditSegment{}, fmt.Errorf("admission: read audit log %s: %w", path, err)
	}
	return segment, nil
}
