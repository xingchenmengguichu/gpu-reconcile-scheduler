// Package operations defines the bounded, append-only read model for API and
// CLI operation records. It stores no lease or admission state; the local
// operation log is an operator diagnostic record and never an authority.
package operations

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/filelock"
)

const (
	DefaultMaxLogBytes = 16 << 20
	MaxRecordLineBytes = 32 << 10
	MaxOutputLines     = 80
	MaxOutputLineBytes = 512
	MaxOutputBytes     = 8 << 10
	MaxErrorBytes      = 1024
	MaxFieldBytes      = 256
	MaxRecordsPerRead  = 2000
	DefaultListLimit   = 50
	MaxListLimit       = 200
)

var (
	ErrInvalidRecord = errors.New("operations: invalid record")
	ErrLogLimit      = errors.New("operations: log size limit exceeded")

	appendMu    sync.Mutex
	secretURL   = regexp.MustCompile(`(?i)https?://[^\s"']+`)
	bearerValue = regexp.MustCompile(`(?i)bearer\s+[A-Za-z0-9._~+/=-]+`)
	secretPair  = regexp.MustCompile(`(?i)((?:authorization|token|password|passwd|secret|webhook)(?:\s*[:=]\s*))([^\s,"']+)`)
)

// Record is one sanitized operational record shown by the CLI and panel.
type Record struct {
	ID             string   `json:"id"`
	Source         string   `json:"source"`
	RequestID      string   `json:"request_id,omitempty"`
	IdempotencyKey string   `json:"idempotency_key,omitempty"`
	Actor          string   `json:"actor,omitempty"`
	Role           string   `json:"role,omitempty"`
	Scope          string   `json:"scope,omitempty"`
	Action         string   `json:"action"`
	Command        string   `json:"command,omitempty"`
	Target         string   `json:"target,omitempty"`
	StartedAtMS    int64    `json:"started_at_millis"`
	EndedAtMS      int64    `json:"ended_at_millis,omitempty"`
	Status         string   `json:"status"`
	ExitStatus     *int     `json:"exit_status,omitempty"`
	Output         []string `json:"output,omitempty"`
	Error          string   `json:"error,omitempty"`
	AuditSequence  uint64   `json:"audit_sequence,omitempty"`
}

// Filter selects operation records for a read-only query.
type Filter struct {
	Source string
	Status string
	Role   string
	Actor  string
	Scope  string
	Action string
	Target string
	Limit  int
	Offset int
}

// Sanitize trims and bounds a record and removes explicit or pattern-shaped
// credentials from every text field. It mutates and returns the record.
func (r *Record) Sanitize(secrets ...string) *Record {
	if r == nil {
		return nil
	}
	r.ID = CleanField(r.ID, MaxFieldBytes)
	r.Source = CleanField(r.Source, 16)
	r.RequestID = CleanField(r.RequestID, MaxFieldBytes)
	r.IdempotencyKey = CleanField(r.IdempotencyKey, MaxFieldBytes)
	r.Actor = CleanField(r.Actor, MaxFieldBytes)
	r.Role = CleanField(r.Role, 32)
	r.Scope = CleanField(r.Scope, MaxFieldBytes)
	r.Action = CleanField(r.Action, MaxFieldBytes)
	r.Command = TruncateText(Redact(CleanField(r.Command, MaxOutputLineBytes), secrets...), MaxOutputLineBytes)
	r.Target = CleanField(r.Target, MaxFieldBytes)
	r.Status = CleanField(r.Status, 32)
	r.Error = TruncateText(Redact(TruncateText(strings.TrimSpace(r.Error), MaxErrorBytes), secrets...), MaxErrorBytes)
	lines := make([]string, 0, len(r.Output))
	used := 0
	for _, line := range r.Output {
		if len(lines) >= MaxOutputLines {
			break
		}
		cleaned := TruncateText(Redact(CleanField(line, MaxOutputLineBytes), secrets...), MaxOutputLineBytes)
		if used+len(cleaned) > MaxOutputBytes {
			break
		}
		lines = append(lines, cleaned)
		used += len(cleaned)
	}
	r.Output = lines
	if r.StartedAtMS < 0 {
		r.StartedAtMS = 0
	}
	if r.EndedAtMS < 0 {
		r.EndedAtMS = 0
	}
	return r
}

// Validate checks the bounded record contract.
func (r Record) Validate() error {
	if strings.TrimSpace(r.ID) == "" {
		return fmt.Errorf("%w: id is required", ErrInvalidRecord)
	}
	if r.Source != "cli" && r.Source != "api" {
		return fmt.Errorf("%w: source must be cli or api", ErrInvalidRecord)
	}
	if strings.TrimSpace(r.Action) == "" {
		return fmt.Errorf("%w: action is required", ErrInvalidRecord)
	}
	if r.StartedAtMS <= 0 {
		return fmt.Errorf("%w: started_at_millis must be positive", ErrInvalidRecord)
	}
	if len(r.Output) > MaxOutputLines {
		return fmt.Errorf("%w: output has too many lines", ErrInvalidRecord)
	}
	if len(r.Error) > MaxErrorBytes {
		return fmt.Errorf("%w: error is too long", ErrInvalidRecord)
	}
	line, err := json.Marshal(r)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidRecord, err)
	}
	if len(line) > MaxRecordLineBytes {
		return fmt.Errorf("%w: record exceeds %d bytes", ErrInvalidRecord, MaxRecordLineBytes)
	}
	return nil
}

// CleanField collapses whitespace and bounds a text field.
func CleanField(value string, limit int) string {
	value = strings.Join(strings.Fields(strings.TrimSpace(value)), " ")
	if limit > 0 {
		value = TruncateText(value, limit)
	}
	return value
}

// TruncateText bounds a string without slicing a UTF-8 sequence.
func TruncateText(value string, limit int) string {
	if limit <= 0 || len(value) <= limit {
		return value
	}
	if limit <= 3 {
		return value[:limit]
	}
	cut := limit - 3
	for cut > 0 && !utf8Start(value[cut]) {
		cut--
	}
	return value[:cut] + "..."
}

func utf8Start(b byte) bool { return b&0xc0 != 0x80 }

// Redact removes explicit secrets and common credential patterns from text.
func Redact(value string, secrets ...string) string {
	for _, secret := range secrets {
		if secret != "" {
			value = strings.ReplaceAll(value, secret, "[redacted]")
		}
	}
	value = bearerValue.ReplaceAllString(value, "Bearer [redacted]")
	value = secretPair.ReplaceAllString(value, "${1}[redacted]")
	value = secretURL.ReplaceAllString(value, "[redacted-url]")
	return value
}

// Append writes one sanitized record as a JSON line to an append-only file.
// The file is created with mode 0600. The log is bounded to maxBytes; callers
// retain and rotate it as local diagnostic state.
func Append(path string, record Record, maxBytes int64, secrets ...string) error {
	if strings.TrimSpace(path) == "" {
		return fmt.Errorf("%w: log path is required", ErrInvalidRecord)
	}
	if maxBytes <= 0 {
		maxBytes = DefaultMaxLogBytes
	}
	record.Sanitize(secrets...)
	if err := record.Validate(); err != nil {
		return err
	}
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	data = append(data, '\n')

	appendMu.Lock()
	defer appendMu.Unlock()
	parent := filepath.Dir(path)
	if info, err := os.Stat(parent); err != nil {
		return fmt.Errorf("operations: stat %s: %w", filepath.Base(path), err)
	} else if !info.IsDir() {
		return fmt.Errorf("operations: stat %s: parent is not a directory", filepath.Base(path))
	}
	lock, err := filelock.Acquire(path + ".lock")
	if err != nil {
		return fmt.Errorf("operations: lock %s: %w", filepath.Base(path), err)
	}
	defer func() { _ = lock.Release() }()
	if info, err := os.Stat(path); err == nil {
		if info.Size()+int64(len(data)) > maxBytes {
			return fmt.Errorf("%w: %s would exceed %d bytes", ErrLogLimit, path, maxBytes)
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("operations: stat %s: %w", filepath.Base(path), err)
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("operations: open %s: %w", filepath.Base(path), err)
	}
	defer func() { _ = file.Close() }()
	if _, err := file.Write(data); err != nil {
		return fmt.Errorf("operations: append %s: %w", filepath.Base(path), err)
	}
	return nil
}

// Read loads bounded records from the append-only file. A missing file is an
// empty log. Malformed lines fail closed.
func Read(path string) ([]Record, error) {
	if strings.TrimSpace(path) == "" {
		return []Record{}, nil
	}
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return []Record{}, nil
		}
		return nil, fmt.Errorf("operations: stat log: %w", err)
	}
	if info.Size() > DefaultMaxLogBytes {
		return nil, fmt.Errorf("%w: log exceeds %d bytes", ErrLogLimit, DefaultMaxLogBytes)
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("operations: open log: %w", err)
	}
	defer func() { _ = file.Close() }()
	records := make([]Record, 0)
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), MaxRecordLineBytes+1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var record Record
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			return nil, fmt.Errorf("operations: decode line %d: %w", len(records)+1, err)
		}
		if err := record.Validate(); err != nil {
			return nil, fmt.Errorf("operations: invalid line %d: %w", len(records)+1, err)
		}
		records = append(records, record)
		if len(records) > MaxRecordsPerRead {
			records = records[len(records)-MaxRecordsPerRead:]
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("operations: read log: %w", err)
	}
	return records, nil
}

// FilterRecords filters and sorts records newest first with deterministic
// tie-breaks.
func FilterRecords(records []Record, filter Filter) ([]Record, int) {
	limit := filter.Limit
	if limit <= 0 {
		limit = DefaultListLimit
	}
	if limit > MaxListLimit {
		limit = MaxListLimit
	}
	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}
	matched := make([]Record, 0, len(records))
	for _, record := range records {
		if filter.Source != "" && record.Source != filter.Source {
			continue
		}
		if filter.Status != "" && record.Status != filter.Status {
			continue
		}
		if filter.Role != "" && record.Role != filter.Role {
			continue
		}
		if filter.Actor != "" && record.Actor != filter.Actor {
			continue
		}
		if filter.Scope != "" && record.Scope != filter.Scope {
			continue
		}
		if filter.Action != "" && record.Action != filter.Action {
			continue
		}
		if filter.Target != "" && record.Target != filter.Target {
			continue
		}
		matched = append(matched, record)
	}
	sort.SliceStable(matched, func(left, right int) bool {
		if matched[left].StartedAtMS != matched[right].StartedAtMS {
			return matched[left].StartedAtMS > matched[right].StartedAtMS
		}
		if matched[left].Source != matched[right].Source {
			return matched[left].Source < matched[right].Source
		}
		return matched[left].ID < matched[right].ID
	})
	total := len(matched)
	if offset >= total {
		return []Record{}, total
	}
	end := offset + limit
	if end > total {
		end = total
	}
	return append([]Record(nil), matched[offset:end]...), total
}

// NewRecordID returns a deterministic-prefix identifier for a local CLI
// operation. The operation log remains bounded diagnostic state, not a lease
// identity authority.
func NewRecordID(prefix string, now time.Time) string {
	prefix = strings.TrimSpace(prefix)
	if prefix == "" {
		prefix = "operation"
	}
	return fmt.Sprintf("%s-%d", CleanField(prefix, 32), now.UTC().UnixNano())
}
