package admission

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// maxAuditTailBytes bounds how much of the newest audit segment GET /events
// reads from disk. A tail larger than the bound still returns the newest
// complete records within it; an older partial line is dropped.
const maxAuditTailBytes = 4 << 20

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
	// Compress stores newly rotated backup segments as gzip files named
	// <path>.N.gz. Already-rotated plain segments remain readable and are
	// shifted without recompression, so compression can be enabled on an
	// existing log; a corrupt gzip segment still fails closed.
	Compress bool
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
	compress bool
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

// auditSyncDir is a test seam for verifying directory-fsync ordering during
// rotation and compressed-segment installation.
var auditSyncDir = syncAuditDir

func validateAuditLogPath(path string) error {
	if strings.TrimSpace(path) == "" {
		return fmt.Errorf("admission: audit log path is empty")
	}
	if strings.HasSuffix(strings.ToLower(path), ".gz") {
		return fmt.Errorf("admission: audit log path %q must not end in .gz; use a plain .jsonl file and enable compression for rotated segments", path)
	}
	return nil
}

// auditBackupIndexForName returns the backup index encoded in a directory
// entry name, using canonical path folding so Windows case differences match
// the same segment that os.Stat resolves.
func auditBackupIndexForName(path, name string) (int, bool) {
	candidate := filepath.Join(filepath.Dir(path), name)
	prefix := canonicalRestorePath(path) + "."
	canonical := canonicalRestorePath(candidate)
	if !strings.HasPrefix(canonical, prefix) {
		return 0, false
	}
	suffix := strings.TrimPrefix(canonical, prefix)
	suffix = strings.TrimSuffix(suffix, ".gz")
	index, err := strconv.Atoi(suffix)
	if err != nil || index < 1 || strconv.Itoa(index) != suffix {
		return 0, false
	}
	return index, true
}

func healDuplicateAuditBackup(plain, gzPath string, index int) error {
	gzFile, err := os.Open(gzPath)
	if err != nil {
		return fmt.Errorf("admission: audit backup segment %d exists in both plain and gzip form: %w", index, err)
	}
	gzReader, err := gzip.NewReader(gzFile)
	if err != nil {
		_ = gzFile.Close()
		return fmt.Errorf("admission: audit backup segment %d exists in both plain and gzip form: %w", index, err)
	}
	decompressed, readErr := io.ReadAll(gzReader)
	closeErr := gzReader.Close()
	fileCloseErr := gzFile.Close()
	if readErr != nil {
		return fmt.Errorf("admission: audit backup segment %d exists in both plain and gzip form: %w", index, readErr)
	}
	if closeErr != nil {
		return fmt.Errorf("admission: audit backup segment %d exists in both plain and gzip form: %w", index, closeErr)
	}
	if fileCloseErr != nil {
		return fmt.Errorf("admission: audit backup segment %d exists in both plain and gzip form: %w", index, fileCloseErr)
	}
	plainData, err := os.ReadFile(plain)
	if err != nil {
		return fmt.Errorf("admission: audit backup segment %d exists in both plain and gzip form: %w", index, err)
	}
	if !bytes.Equal(plainData, decompressed) {
		return fmt.Errorf("admission: audit backup segment %d exists in both plain and gzip form with different contents", index)
	}
	if err := os.Remove(plain); err != nil {
		return fmt.Errorf("admission: remove healed plain audit backup segment %d: %w", index, err)
	}
	if err := auditSyncDir(filepath.Dir(plain)); err != nil {
		return fmt.Errorf("admission: sync healed audit backup dir: %w", err)
	}
	return nil
}

// auditBackupLocation resolves one logical backup index to its path. Both the
// legacy plain <path>.N and the compressed <path>.N.gz form are accepted. A
// plain/gzip pair with identical contents is the recoverable crash state after
// installing a compressed rotation segment but before removing its plain
// source; the plain duplicate is removed. A pair with differing or invalid
// content is rejected. compressed reports whether the resolved path is
// gzip-compressed.
func auditBackupLocation(path string, index int) (segmentPath string, compressed bool, exists bool, err error) {
	plain := auditBackupPath(path, index)
	plainInfo, plainErr := os.Stat(plain)
	if plainErr != nil && !errors.Is(plainErr, os.ErrNotExist) {
		return "", false, false, fmt.Errorf("admission: stat audit backup %s: %w", plain, plainErr)
	}
	gz := plain + ".gz"
	gzInfo, gzErr := os.Stat(gz)
	if gzErr != nil && !errors.Is(gzErr, os.ErrNotExist) {
		return "", false, false, fmt.Errorf("admission: stat audit backup %s: %w", gz, gzErr)
	}
	if plainErr == nil && gzErr == nil {
		if plainInfo.IsDir() || gzInfo.IsDir() {
			return "", false, false, fmt.Errorf("admission: audit backup segment %d exists in both plain and gzip form", index)
		}
		if err := healDuplicateAuditBackup(plain, gz, index); err != nil {
			return "", false, false, err
		}
		return gz, true, true, nil
	}
	if plainErr == nil {
		if plainInfo.IsDir() {
			return "", false, false, fmt.Errorf("admission: audit backup %s is a directory", plain)
		}
		return plain, false, true, nil
	}
	if gzErr == nil {
		if gzInfo.IsDir() {
			return "", false, false, fmt.Errorf("admission: audit backup %s is a directory", gz)
		}
		return gz, true, true, nil
	}
	return "", false, false, nil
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
	if err := validateAuditLogPath(path); err != nil {
		return nil, err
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
	indices, err := discoverAuditBackups(path)
	if err != nil {
		return nil, fmt.Errorf("admission: audit log open: %w", err)
	}
	var segments []auditSegment
	for _, index := range indices {
		backupPath, _, exists, err := auditBackupLocation(path, index)
		if err != nil {
			return nil, fmt.Errorf("admission: audit log open: %w", err)
		}
		if !exists {
			continue
		}
		segment, exists, err := loadAuditSegment(backupPath)
		if err != nil {
			return nil, fmt.Errorf("admission: audit log backup %s: %w", backupPath, err)
		}
		if !exists {
			continue
		}
		if segment.Count == 0 {
			return nil, fmt.Errorf("admission: audit log backup %s is empty", backupPath)
		}
		segments = append(segments, segment)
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
		compress: opts.Compress,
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
	const maxAuditEventBytes = 1 << 20
	if len(data) > maxAuditEventBytes {
		return fmt.Errorf("admission: audit event is %d bytes, limit %d", len(data), maxAuditEventBytes)
	}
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
	dir := filepath.Dir(l.path)
	indices, err := discoverAuditBackups(l.path)
	if err != nil {
		return err
	}
	// Remove every segment that would fall outside the configured retention
	// window, including leftovers from an earlier, larger Backups setting.
	for _, index := range indices {
		if index < l.backups {
			continue
		}
		oldest, _, exists, err := auditBackupLocation(l.path, index)
		if err != nil {
			return err
		}
		if !exists {
			continue
		}
		if err := os.Remove(oldest); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove oldest audit backup: %w", err)
		}
	}
	for index := l.backups - 1; index >= 1; index-- {
		src, compressed, exists, err := auditBackupLocation(l.path, index)
		if err != nil {
			return err
		}
		if !exists {
			continue
		}
		dst := auditBackupPath(l.path, index+1)
		if compressed {
			dst += ".gz"
		}
		if err := os.Rename(src, dst); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("shift audit backup %d: %w", index, err)
		}
	}
	if err := auditSyncDir(dir); err != nil {
		return fmt.Errorf("sync audit log dir after shifting backups: %w", err)
	}
	backupOne := auditBackupPath(l.path, 1)
	if err := os.Rename(l.path, backupOne); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("rotate audit log: %w", err)
	}
	// Make the new backup name durable before compression can remove its
	// source; otherwise a crash can lose both copies.
	if err := auditSyncDir(dir); err != nil {
		return fmt.Errorf("sync audit log dir after rename: %w", err)
	}
	if l.compress {
		if err := compressAuditSegment(backupOne, backupOne+".gz"); err != nil {
			return err
		}
		if err := os.Remove(backupOne); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove rotated audit log after compression: %w", err)
		}
		if err := auditSyncDir(dir); err != nil {
			return fmt.Errorf("sync audit log dir after compression: %w", err)
		}
	}
	file, err := openAuditFile(l.path)
	if err != nil {
		return err
	}
	if err := auditSyncDir(dir); err != nil {
		_ = file.Close()
		return fmt.Errorf("sync audit log dir after open: %w", err)
	}
	l.file = file
	l.size = 0
	return nil
}

func compressAuditSegment(src, dst string) error {
	input, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("open audit log for compression: %w", err)
	}
	defer input.Close()
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".audit-compress-*.tmp")
	if err != nil {
		return fmt.Errorf("create compressed audit temp: %w", err)
	}
	tmpName := tmp.Name()
	cleaned := false
	defer func() {
		if !cleaned {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return fmt.Errorf("chmod compressed audit temp: %w", err)
	}
	writer := gzip.NewWriter(tmp)
	if _, err := io.Copy(writer, input); err != nil {
		_ = writer.Close()
		_ = tmp.Close()
		return fmt.Errorf("compress audit log: %w", err)
	}
	if err := writer.Close(); err != nil {
		tmp.Close()
		return fmt.Errorf("finish compressed audit log: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("sync compressed audit log: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close compressed audit log: %w", err)
	}
	if err := os.Rename(tmpName, dst); err != nil {
		return fmt.Errorf("install compressed audit log: %w", err)
	}
	cleaned = true
	if err := auditSyncDir(filepath.Dir(dst)); err != nil {
		return fmt.Errorf("sync compressed audit log dir: %w", err)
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

// Tail returns up to limit recent audit events in ascending sequence order.
// It reads from the current segment and, when fewer events are available,
// from rotated backups newest first. A nil or disabled log returns an empty
// slice. Reads are bounded by maxAuditTailBytes per segment and fail closed on
// a corrupt or truncated segment.
func (l *AuditLog) Tail(limit int) ([]AuditEvent, error) {
	if l == nil || limit <= 0 {
		return []AuditEvent{}, nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.broken != nil {
		return nil, l.broken
	}
	if l.file == nil {
		return nil, fmt.Errorf("admission: audit log is closed")
	}
	events, err := readAuditTailEvents(l.path, limit)
	if err != nil {
		return nil, err
	}
	if len(events) < limit {
		indices, err := discoverAuditBackups(l.path)
		if err != nil {
			return nil, err
		}
		for _, index := range indices {
			if len(events) >= limit {
				break
			}
			segmentPath, _, exists, err := auditBackupLocation(l.path, index)
			if err != nil {
				return nil, err
			}
			if !exists {
				continue
			}
			older, err := readAuditTailEvents(segmentPath, limit-len(events))
			if err != nil {
				return nil, err
			}
			events = append(older, events...)
		}
	}
	sort.SliceStable(events, func(i, j int) bool { return events[i].Sequence < events[j].Sequence })
	if len(events) > limit {
		events = events[len(events)-limit:]
	}
	if events == nil {
		events = []AuditEvent{}
	}
	return events, nil
}

func readAuditTailEvents(path string, limit int) ([]AuditEvent, error) {
	if limit <= 0 {
		return nil, nil
	}
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("admission: stat audit log %s: %w", path, err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("admission: audit log %s is a directory", path)
	}
	var data []byte
	truncated := false
	if strings.HasSuffix(strings.ToLower(path), ".gz") {
		file, err := os.Open(path)
		if err != nil {
			return nil, fmt.Errorf("admission: read audit log %s: %w", path, err)
		}
		defer func() { _ = file.Close() }()
		gz, err := gzip.NewReader(file)
		if err != nil {
			return nil, fmt.Errorf("admission: open gzip audit log %s: %w", path, err)
		}
		data, truncated, err = tailBytes(gz, maxAuditTailBytes)
		closeErr := gz.Close()
		if err != nil {
			return nil, fmt.Errorf("admission: read gzip audit log %s: %w", path, err)
		}
		if closeErr != nil {
			return nil, fmt.Errorf("admission: close gzip audit log %s: %w", path, closeErr)
		}
	} else {
		file, err := os.Open(path)
		if err != nil {
			return nil, fmt.Errorf("admission: read audit log %s: %w", path, err)
		}
		defer func() { _ = file.Close() }()
		start := int64(0)
		if info.Size() > maxAuditTailBytes {
			start = info.Size() - maxAuditTailBytes
			truncated = true
		}
		if _, err := file.Seek(start, io.SeekStart); err != nil {
			return nil, fmt.Errorf("admission: seek audit log %s: %w", path, err)
		}
		data, err = io.ReadAll(io.LimitReader(file, maxAuditTailBytes))
		if err != nil {
			return nil, fmt.Errorf("admission: read audit log %s: %w", path, err)
		}
	}
	if truncated {
		index := bytes.IndexByte(data, '\n')
		if index < 0 {
			return nil, nil
		}
		data = data[index+1:]
	}
	if len(data) == 0 {
		return nil, nil
	}
	if data[len(data)-1] != '\n' {
		return nil, fmt.Errorf("admission: audit log %s has a truncated trailing line", path)
	}
	events := make([]AuditEvent, 0, limit)
	var previous uint64
	lines := bytes.Split(data[:len(data)-1], []byte{'\n'})
	for index, raw := range lines {
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 {
			return nil, fmt.Errorf("admission: audit log %s has an empty line in tail", path)
		}
		event, err := decodeAuditEventLine(path, index+1, trimmed)
		if err != nil {
			return nil, err
		}
		if previous != 0 && event.Sequence != previous+1 {
			return nil, fmt.Errorf("admission: audit log %s tail has sequence %d after %d", path, event.Sequence, previous)
		}
		previous = event.Sequence
		events = append(events, event)
	}
	if len(events) > limit {
		events = events[len(events)-limit:]
	}
	return events, nil
}

func tailBytes(reader io.Reader, limit int) ([]byte, bool, error) {
	if limit <= 0 {
		return nil, false, nil
	}
	var chunks [][]byte
	total := 0
	truncated := false
	buffer := make([]byte, 32*1024)
	for {
		read, err := reader.Read(buffer)
		if read > 0 {
			chunk := make([]byte, read)
			copy(chunk, buffer[:read])
			chunks = append(chunks, chunk)
			total += read
			for len(chunks) > 0 && total-len(chunks[0]) >= limit {
				total -= len(chunks[0])
				chunks = chunks[1:]
				truncated = true
			}
			if total > limit {
				drop := total - limit
				chunks[0] = chunks[0][drop:]
				total = limit
				truncated = true
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, false, err
		}
	}
	out := make([]byte, 0, total)
	for _, chunk := range chunks {
		out = append(out, chunk...)
	}
	return out, truncated, nil
}

func decodeAuditEventLine(path string, line int, raw []byte) (AuditEvent, error) {
	var event AuditEvent
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&event); err != nil {
		return AuditEvent{}, fmt.Errorf("admission: audit log %s line %d: %w", path, line, err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return AuditEvent{}, fmt.Errorf("admission: audit log %s line %d has multiple JSON values", path, line)
		}
		return AuditEvent{}, fmt.Errorf("admission: audit log %s line %d: %w", path, line, err)
	}
	if event.Kind == "" {
		return AuditEvent{}, fmt.Errorf("admission: audit log %s line %d has no kind", path, line)
	}
	if event.Sequence == 0 {
		return AuditEvent{}, fmt.Errorf("admission: audit log %s line %d has sequence 0", path, line)
	}
	if event.AtMillis < 0 {
		return AuditEvent{}, fmt.Errorf("admission: audit log %s line %d has a negative timestamp", path, line)
	}
	return event, nil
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

type trailingNewlineReader struct {
	reader io.Reader
	last   byte
	saw    bool
}

func (r *trailingNewlineReader) Read(p []byte) (int, error) {
	n, err := r.reader.Read(p)
	if n > 0 {
		r.last = p[n-1]
		r.saw = true
	}
	return n, err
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
	if info.IsDir() {
		return auditSegment{}, fmt.Errorf("admission: audit log %s is a directory", path)
	}
	var reader io.Reader = file
	if strings.HasSuffix(strings.ToLower(path), ".gz") {
		gz, err := gzip.NewReader(file)
		if err != nil {
			return auditSegment{}, fmt.Errorf("admission: open gzip audit log %s: %w", path, err)
		}
		defer func() { _ = gz.Close() }()
		reader = gz
	}
	tracked := &trailingNewlineReader{reader: reader}
	segment, err := scanAuditReader(path, tracked, collect, events)
	if err != nil {
		return auditSegment{}, err
	}
	if tracked.saw && tracked.last != '\n' {
		return auditSegment{}, fmt.Errorf("admission: audit log %s has a truncated trailing line", path)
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
		event, err := decodeAuditEventLine(path, line, raw)
		if err != nil {
			return auditSegment{}, err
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
