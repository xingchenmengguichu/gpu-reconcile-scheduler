package runtimeconfig

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/filelock"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/strictjson"
)

const (
	persistenceSchemaVersion = 1
	maxPersistedFileBytes    = 1 << 20
	defaultMaxAuditEntries   = 100
)

var (
	// ErrPersistence reports a failed read, encode, write, or save of the
	// file-backed runtime configuration. A failure before the target file is
	// replaced leaves the in-memory state and audit ring unchanged. A failure
	// after replacement (directory fsync) also wraps ErrCommitUncertain and
	// leaves memory and audit at the committed revision.
	ErrPersistence = errors.New("runtimeconfig: persistence failed")
	// ErrCommitUncertain reports an update whose atomic rename already replaced
	// the configuration file but whose parent-directory fsync failed. The new
	// state and audit entry are committed in memory and on disk; durability of
	// the rename is uncertain, so callers must not retry blindly as if the
	// update had failed.
	ErrCommitUncertain = errors.New("runtimeconfig: configuration committed but directory sync failed")
	// ErrInvalidFile reports a persisted configuration file that is corrupt,
	// truncated, has an unknown field, duplicate key, or invalid schema/value.
	ErrInvalidFile = errors.New("runtimeconfig: invalid persisted configuration")
)

type persistedWeightsOut struct {
	Interference float64 `json:"interference"`
	Gap          float64 `json:"gap"`
	Packing      float64 `json:"packing"`
}

type persistedStateOut struct {
	ReconcileEnabled bool                `json:"reconcile_enabled"`
	MarginMiB        int64               `json:"margin_mib"`
	MaxAgeMillis     int64               `json:"max_age_ms"`
	Weights          persistedWeightsOut `json:"weights"`
	Revision         int64               `json:"revision"`
}

type persistedChangeOut struct {
	Field string `json:"field"`
	Old   any    `json:"old"`
	New   any    `json:"new"`
}

type persistedAuditEntryOut struct {
	AtMillis int64                `json:"at_ms"`
	Actor    string               `json:"actor"`
	Reason   string               `json:"reason,omitempty"`
	Revision int64                `json:"revision"`
	Fields   []string             `json:"fields"`
	Changes  []persistedChangeOut `json:"changes,omitempty"`
}

type persistedDocumentOut struct {
	SchemaVersion int                      `json:"schema_version"`
	State         persistedStateOut        `json:"state"`
	Audit         []persistedAuditEntryOut `json:"audit"`
}

type persistedWeightsIn struct {
	Interference *float64 `json:"interference"`
	Gap          *float64 `json:"gap"`
	Packing      *float64 `json:"packing"`
}

type persistedStateIn struct {
	ReconcileEnabled *bool               `json:"reconcile_enabled"`
	MarginMiB        *int64              `json:"margin_mib"`
	MaxAgeMillis     *int64              `json:"max_age_ms"`
	Weights          *persistedWeightsIn `json:"weights"`
	Revision         *int64              `json:"revision"`
}

type persistedChangeIn struct {
	Field *string         `json:"field"`
	Old   json.RawMessage `json:"old"`
	New   json.RawMessage `json:"new"`
}

type persistedAuditEntryIn struct {
	AtMillis *int64               `json:"at_ms"`
	Actor    *string              `json:"actor"`
	Reason   *string              `json:"reason"`
	Revision *int64               `json:"revision"`
	Fields   *[]string            `json:"fields"`
	Changes  *[]persistedChangeIn `json:"changes"`
}

type persistedDocumentIn struct {
	SchemaVersion *int                    `json:"schema_version"`
	State         *persistedStateIn       `json:"state"`
	Audit         []persistedAuditEntryIn `json:"audit"`
}

func (s *Store) encodePersistedLocked(state State, audit []AuditEntry) ([]byte, error) {
	doc := persistedDocumentOut{
		SchemaVersion: persistenceSchemaVersion,
		State: persistedStateOut{
			ReconcileEnabled: state.ReconcileEnabled,
			MarginMiB:        state.MarginMiB,
			MaxAgeMillis:     state.MaxAgeMillis,
			Weights: persistedWeightsOut{
				Interference: state.Weights.Interference,
				Gap:          state.Weights.Gap,
				Packing:      state.Weights.Packing,
			},
			Revision: state.Revision,
		},
		Audit: make([]persistedAuditEntryOut, 0, len(audit)),
	}
	for _, entry := range audit {
		out := persistedAuditEntryOut{
			AtMillis: entry.AtMillis,
			Actor:    entry.Actor,
			Reason:   entry.Reason,
			Revision: entry.Revision,
			Fields:   append([]string(nil), entry.Fields...),
			Changes:  make([]persistedChangeOut, 0, len(entry.Changes)),
		}
		for _, change := range entry.Changes {
			out.Changes = append(out.Changes, persistedChangeOut(change))
		}
		doc.Audit = append(doc.Audit, out)
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

func decodePersistedDocument(data []byte) (State, []AuditEntry, error) {
	var zero State
	if len(data) > maxPersistedFileBytes {
		return zero, nil, fmt.Errorf("file is larger than %d bytes", maxPersistedFileBytes)
	}
	var doc persistedDocumentIn
	if err := strictjson.Decode(data, &doc); err != nil {
		return zero, nil, fmt.Errorf("decode: %w", err)
	}
	if doc.SchemaVersion == nil {
		return zero, nil, fmt.Errorf("schema_version is required")
	}
	if *doc.SchemaVersion != persistenceSchemaVersion {
		return zero, nil, fmt.Errorf("unsupported schema_version %d", *doc.SchemaVersion)
	}
	if doc.State == nil {
		return zero, nil, fmt.Errorf("state is required")
	}
	state, err := stateFromPersisted(*doc.State)
	if err != nil {
		return zero, nil, err
	}
	if doc.Audit == nil {
		return zero, nil, fmt.Errorf("audit array is required")
	}
	if len(doc.Audit) > defaultMaxAuditEntries {
		return zero, nil, fmt.Errorf("audit has %d entries, maximum is %d", len(doc.Audit), defaultMaxAuditEntries)
	}
	audit, err := auditFromPersisted(doc.Audit, state.Revision)
	if err != nil {
		return zero, nil, err
	}
	return state, audit, nil
}

func stateFromPersisted(in persistedStateIn) (State, error) {
	var zero State
	if in.ReconcileEnabled == nil {
		return zero, fmt.Errorf("state.reconcile_enabled is required")
	}
	if in.MarginMiB == nil {
		return zero, fmt.Errorf("state.margin_mib is required")
	}
	if in.MaxAgeMillis == nil {
		return zero, fmt.Errorf("state.max_age_ms is required")
	}
	if in.Weights == nil {
		return zero, fmt.Errorf("state.weights is required")
	}
	if in.Revision == nil {
		return zero, fmt.Errorf("state.revision is required")
	}
	weights, err := weightsFromPersisted(*in.Weights)
	if err != nil {
		return zero, err
	}
	state := State{
		ReconcileEnabled: *in.ReconcileEnabled,
		MarginMiB:        *in.MarginMiB,
		MaxAgeMillis:     *in.MaxAgeMillis,
		Weights: scoring.Weights{
			Interference: weights.Interference,
			Gap:          weights.Gap,
			Packing:      weights.Packing,
		},
		Revision: *in.Revision,
	}
	if err := validateState(state); err != nil {
		return zero, err
	}
	return state, nil
}

func weightsFromPersisted(in persistedWeightsIn) (WeightsJSON, error) {
	var zero WeightsJSON
	if in.Interference == nil {
		return zero, fmt.Errorf("weights.interference is required")
	}
	if in.Gap == nil {
		return zero, fmt.Errorf("weights.gap is required")
	}
	if in.Packing == nil {
		return zero, fmt.Errorf("weights.packing is required")
	}
	weights := WeightsJSON{
		Interference: *in.Interference,
		Gap:          *in.Gap,
		Packing:      *in.Packing,
	}
	if err := validateWeights(scoring.Weights{
		Interference: weights.Interference,
		Gap:          weights.Gap,
		Packing:      weights.Packing,
	}); err != nil {
		return zero, err
	}
	return weights, nil
}

func auditFromPersisted(entries []persistedAuditEntryIn, stateRevision int64) ([]AuditEntry, error) {
	out := make([]AuditEntry, 0, len(entries))
	var previousRevision int64
	for i, in := range entries {
		if in.AtMillis == nil {
			return nil, fmt.Errorf("audit[%d].at_ms is required", i)
		}
		if in.Actor == nil {
			return nil, fmt.Errorf("audit[%d].actor is required", i)
		}
		if err := validateActor(*in.Actor); err != nil {
			return nil, fmt.Errorf("audit[%d].actor: %w", i, err)
		}
		if in.Revision == nil {
			return nil, fmt.Errorf("audit[%d].revision is required", i)
		}
		revision := *in.Revision
		if revision < 2 {
			return nil, fmt.Errorf("audit[%d].revision must be >= 2", i)
		}
		if revision <= previousRevision {
			return nil, fmt.Errorf("audit revisions must strictly increase")
		}
		if i > 0 && revision != previousRevision+1 {
			return nil, fmt.Errorf("audit revisions must be contiguous")
		}
		if revision > stateRevision {
			return nil, fmt.Errorf("audit[%d].revision %d exceeds state revision %d", i, revision, stateRevision)
		}
		if in.Fields == nil || len(*in.Fields) == 0 {
			return nil, fmt.Errorf("audit[%d].fields must not be empty", i)
		}
		fields := append([]string(nil), (*in.Fields)...)
		fieldSet := make(map[string]struct{}, len(fields))
		for _, field := range fields {
			if !validAuditField(field) {
				return nil, fmt.Errorf("audit[%d] has unknown field %q", i, field)
			}
			if _, duplicate := fieldSet[field]; duplicate {
				return nil, fmt.Errorf("audit[%d] lists field %q twice", i, field)
			}
			fieldSet[field] = struct{}{}
		}
		entry := AuditEntry{
			AtMillis: *in.AtMillis,
			Actor:    *in.Actor,
			Revision: revision,
			Fields:   fields,
		}
		if in.Reason != nil {
			reason := *in.Reason
			if !utf8.ValidString(reason) || len(reason) > maxAuditReasonBytes {
				return nil, fmt.Errorf("audit[%d].reason is invalid", i)
			}
			for _, r := range reason {
				if unicode.IsControl(r) {
					return nil, fmt.Errorf("audit[%d].reason contains a control character", i)
				}
			}
			entry.Reason = reason
		}
		if in.Changes != nil && len(*in.Changes) > 0 {
			seenChanges := make(map[string]struct{}, len(*in.Changes))
			entry.Changes = make([]AuditChange, 0, len(*in.Changes))
			for j, change := range *in.Changes {
				if change.Field == nil {
					return nil, fmt.Errorf("audit[%d].changes[%d].field is required", i, j)
				}
				field := *change.Field
				if !validAuditField(field) {
					return nil, fmt.Errorf("audit[%d].changes[%d] has unknown field %q", i, j, field)
				}
				if _, present := fieldSet[field]; !present {
					return nil, fmt.Errorf("audit[%d].changes[%d] field %q is not listed in fields", i, j, field)
				}
				if _, duplicate := seenChanges[field]; duplicate {
					return nil, fmt.Errorf("audit[%d] has duplicate change for field %q", i, field)
				}
				seenChanges[field] = struct{}{}
				oldValue, err := decodeChangeValue(field, change.Old)
				if err != nil {
					return nil, fmt.Errorf("audit[%d].changes[%d].old: %w", i, j, err)
				}
				newValue, err := decodeChangeValue(field, change.New)
				if err != nil {
					return nil, fmt.Errorf("audit[%d].changes[%d].new: %w", i, j, err)
				}
				entry.Changes = append(entry.Changes, AuditChange{
					Field: field,
					Old:   oldValue,
					New:   newValue,
				})
			}
		}
		out = append(out, entry)
		previousRevision = revision
	}
	if len(out) == 0 {
		if stateRevision != 1 {
			return nil, fmt.Errorf("audit is empty for state revision %d", stateRevision)
		}
		return out, nil
	}
	if out[len(out)-1].Revision != stateRevision {
		return nil, fmt.Errorf("last audit revision %d does not match state revision %d", out[len(out)-1].Revision, stateRevision)
	}
	return out, nil
}

func validAuditField(field string) bool {
	switch field {
	case "reconcile_enabled", "margin_mib", "max_age_ms", "weights":
		return true
	default:
		return false
	}
}

func decodeChangeValue(field string, raw json.RawMessage) (any, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, fmt.Errorf("value is required")
	}
	switch field {
	case "reconcile_enabled":
		var value bool
		if err := json.Unmarshal(trimmed, &value); err != nil {
			return nil, fmt.Errorf("expected a boolean")
		}
		return value, nil
	case "margin_mib", "max_age_ms":
		var value int64
		if err := json.Unmarshal(trimmed, &value); err != nil {
			return nil, fmt.Errorf("expected an integer")
		}
		return value, nil
	case "weights":
		return decodePersistedWeights(trimmed)
	default:
		return nil, fmt.Errorf("unknown field")
	}
}

func decodePersistedWeights(raw []byte) (WeightsJSON, error) {
	var in persistedWeightsIn
	if err := strictjson.Decode(raw, &in); err != nil {
		return WeightsJSON{}, fmt.Errorf("expected a weights object: %w", err)
	}
	return weightsFromPersisted(in)
}

// Open opens a file-backed store at path. An existing file is strictly decoded
// and validated; corrupt, truncated, unknown-field, or invalid content fails
// closed and returns ErrInvalidFile without modifying the file. If path does
// not exist, initial state is written atomically with revision 1.
//
// All file-backed operations take a same-host advisory exclusive lock on the
// sibling lock file "<path>.lock" in addition to the in-process path mutex.
// This serializes cooperating processes or stores that share path on one host
// (or a filesystem that honors advisory locks); it is not distributed fencing
// or multi-replica consensus. A writer whose in-memory state is behind the
// persisted revision fails with ErrRevisionConflict instead of overwriting it.
func Open(path string, initial State) (*Store, error) {
	if path == "" {
		return nil, fmt.Errorf("runtimeconfig: persistence path is empty")
	}
	lock, err := acquirePersistencePathLock(path)
	if err != nil {
		return nil, fmt.Errorf("%w: acquire lock %s: %v", ErrPersistence, path, err)
	}
	defer func() { _ = lock.release() }()
	state, audit, exists, err := loadPersistedDocumentLocked(path)
	if err != nil {
		return nil, err
	}
	if exists {
		return &Store{
			state:    state,
			audit:    audit,
			maxAudit: defaultMaxAuditEntries,
			path:     path,
			loaded:   true,
		}, nil
	}
	initial.Revision = 1
	if err := validateState(initial); err != nil {
		return nil, err
	}
	store := &Store{
		state:    initial,
		maxAudit: defaultMaxAuditEntries,
		path:     path,
	}
	serialized, err := store.encodePersistedLocked(initial, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: encode: %v", ErrPersistence, err)
	}
	if err := writeAtomicFileLocked(path, serialized); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrPersistence, err)
	}
	return store, nil
}

// Reload re-reads the configured file and replaces the in-memory state and
// audit ring under the store lock and the path's cross-process lock. It fails
// closed on a missing, corrupt, or invalid file and leaves the previous
// in-memory state unchanged.
func (s *Store) Reload() (State, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.path == "" {
		return s.state, fmt.Errorf("runtimeconfig: store is not file-backed")
	}
	lock, err := acquirePersistencePathLock(s.path)
	if err != nil {
		return s.state, fmt.Errorf("%w: acquire lock %s: %v", ErrPersistence, s.path, err)
	}
	defer func() { _ = lock.release() }()
	state, audit, exists, err := loadPersistedDocumentLocked(s.path)
	if err != nil {
		return s.state, err
	}
	if !exists {
		return s.state, fmt.Errorf("%w: read %s: %v", ErrPersistence, s.path, os.ErrNotExist)
	}
	s.state = state
	s.audit = audit
	s.loaded = true
	return state, nil
}

// loadPersistedDocumentLocked reads and decodes one persisted document while
// the caller holds the path lock. A missing file returns exists=false rather
// than an error so callers can distinguish creation/recovery from I/O failure.
func loadPersistedDocumentLocked(path string) (State, []AuditEntry, bool, error) {
	data, err := readPersistedFileLocked(path)
	if errors.Is(err, os.ErrNotExist) {
		return State{}, nil, false, nil
	}
	if err != nil {
		return State{}, nil, false, fmt.Errorf("%w: read %s: %v", ErrPersistence, path, err)
	}
	if len(data) > maxPersistedFileBytes {
		return State{}, nil, false, fmt.Errorf("%w: %s is larger than %d bytes", ErrInvalidFile, path, maxPersistedFileBytes)
	}
	state, audit, err := decodePersistedDocument(data)
	if err != nil {
		return State{}, nil, false, fmt.Errorf("%w: %s: %v", ErrInvalidFile, path, err)
	}
	return state, audit, true, nil
}

// writeAtomicFileLocked replaces path while the caller holds the path lock.
func writeAtomicFileLocked(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("create directory: %v", err)
	}
	file, err := os.CreateTemp(dir, ".runtime-config-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp file: %v", err)
	}
	name := file.Name()
	defer func() { _ = os.Remove(name) }()
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return fmt.Errorf("write temp file: %v", err)
	}
	if err := file.Chmod(0o600); err != nil {
		_ = file.Close()
		return fmt.Errorf("chmod temp file: %v", err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return fmt.Errorf("sync temp file: %v", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close temp file: %v", err)
	}
	if err := os.Rename(name, path); err != nil {
		return fmt.Errorf("replace configuration file: %v", err)
	}
	if err := syncDirectory(dir); err != nil {
		// The rename already replaced the target, so the new file is visible
		// even though directory durability is uncertain. Callers must commit
		// the matching in-memory state and expose this distinctly from a
		// failure that happened before the rename.
		return fmt.Errorf("%w: %v", ErrCommitUncertain, err)
	}
	return nil
}

// persistenceLocks serializes operations on one canonical path within this
// process before the cross-process advisory lock is acquired. Lock ordering is
// always store mutex, then this in-process path mutex, then the sibling file
// lock, so operations sharing a path cannot deadlock each other.
var persistenceLocks sync.Map // map[string]*sync.RWMutex

func canonicalPersistencePath(path string) string {
	key := filepath.Clean(path)
	if absolute, err := filepath.Abs(key); err == nil {
		key = absolute
	}
	return key
}

func persistenceLock(path string) *sync.RWMutex {
	value, _ := persistenceLocks.LoadOrStore(canonicalPersistencePath(path), &sync.RWMutex{})
	return value.(*sync.RWMutex)
}

type persistencePathLock struct {
	local *sync.RWMutex
	cross *filelock.Lock
}

func acquirePersistencePathLock(path string) (*persistencePathLock, error) {
	key := canonicalPersistencePath(path)
	local := persistenceLock(key)
	local.Lock()
	cross, err := filelock.Acquire(key + ".lock")
	if err != nil {
		local.Unlock()
		return nil, err
	}
	return &persistencePathLock{local: local, cross: cross}, nil
}

func (l *persistencePathLock) release() error {
	if l == nil {
		return nil
	}
	err := l.cross.Release()
	l.local.Unlock()
	return err
}

func readPersistedFileLocked(path string) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	// Bound the read before decoding. The extra byte distinguishes an
	// oversized file from one exactly at the limit without reading the rest.
	return io.ReadAll(io.LimitReader(file, maxPersistedFileBytes+1))
}

// readPersistedFile is a locked convenience wrapper retained for tests.
func readPersistedFile(path string) ([]byte, error) {
	lock, err := acquirePersistencePathLock(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = lock.release() }()
	return readPersistedFileLocked(path)
}

// syncDirectoryHook guards the injectable directory-sync function used by
// fault-injection tests. Production code reads the default unless a test
// installs an override through setSyncDirectoryForTest.
var syncDirectoryHook struct {
	mu sync.RWMutex
	fn func(string) error
}

// syncDirectory fsyncs the parent directory after an atomic rename. Windows
// does not support directory fsync; Linux deployments get the durability step.
func syncDirectory(path string) error {
	syncDirectoryHook.mu.RLock()
	fn := syncDirectoryHook.fn
	syncDirectoryHook.mu.RUnlock()
	if fn != nil {
		return fn(path)
	}
	return syncDirectoryDefault(path)
}

func syncDirectoryDefault(path string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

// setSyncDirectoryForTest installs fn as the directory-sync implementation
// until the returned restore function is called. Tests must not run in
// parallel while the hook is active.
func setSyncDirectoryForTest(fn func(string) error) (restore func()) {
	syncDirectoryHook.mu.Lock()
	previous := syncDirectoryHook.fn
	syncDirectoryHook.fn = fn
	syncDirectoryHook.mu.Unlock()
	return func() {
		syncDirectoryHook.mu.Lock()
		syncDirectoryHook.fn = previous
		syncDirectoryHook.mu.Unlock()
	}
}

func validateState(state State) error {
	if state.Revision < 1 {
		return fmt.Errorf("runtimeconfig: revision must be >= 1")
	}
	if state.MarginMiB < 0 {
		return fmt.Errorf("runtimeconfig: margin_mib must be >= 0")
	}
	if state.MaxAgeMillis < 0 {
		return fmt.Errorf("runtimeconfig: max_age_ms must be >= 0")
	}
	return validateWeights(state.Weights)
}

func validateWeights(weights scoring.Weights) error {
	if !finiteWeight(weights.Interference) || !finiteWeight(weights.Gap) || !finiteWeight(weights.Packing) {
		return fmt.Errorf("runtimeconfig: weights must be finite and >= 0")
	}
	total := weights.Interference + weights.Gap + weights.Packing
	if total <= 0 || math.IsInf(total, 0) {
		return fmt.Errorf("runtimeconfig: at least one weight must be > 0 and the sum must be finite")
	}
	return nil
}

// FileBacked reports whether this store persists updates to a file.
func (s *Store) FileBacked() bool {
	return s.path != ""
}

// LoadedFromFile reports whether Open restored the store from an existing
// persisted file rather than creating a new one.
func (s *Store) LoadedFromFile() bool {
	return s.loaded
}
