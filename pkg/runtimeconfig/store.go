// Package runtimeconfig stores the small set of settings an operator may
// change without restarting the decision service. Every update is validated,
// revisioned, and audited.
package runtimeconfig

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
)

// ErrRevisionConflict is returned when an update's expected revision does not
// match the current revision. No state or audit entry changes on conflict.
var ErrRevisionConflict = errors.New("runtimeconfig: revision conflict")

// maxAuditReasonBytes bounds the optional operator note stored per audit entry.
const maxAuditReasonBytes = 200

// maxAuditActorBytes bounds the authenticated actor name stored per audit entry.
const maxAuditActorBytes = 64

// State is the runtime configuration visible to the service.
type State struct {
	ReconcileEnabled bool            `json:"reconcile_enabled"`
	MarginMiB        int64           `json:"margin_mib"`
	MaxAgeMillis     int64           `json:"max_age_ms"`
	Weights          scoring.Weights `json:"-"`
	Revision         int64           `json:"revision"`
}

// WeightsJSON is the JSON form of the scoring weights.
type WeightsJSON struct {
	Interference float64 `json:"interference"`
	Gap          float64 `json:"gap"`
	Packing      float64 `json:"packing"`
}

// MarshalJSON flattens the scoring weights into the public shape.
func (s State) MarshalJSON() ([]byte, error) {
	type state struct {
		ReconcileEnabled bool        `json:"reconcile_enabled"`
		MarginMiB        int64       `json:"margin_mib"`
		MaxAgeMillis     int64       `json:"max_age_ms"`
		Weights          WeightsJSON `json:"weights"`
		Revision         int64       `json:"revision"`
	}
	return json.Marshal(state{
		ReconcileEnabled: s.ReconcileEnabled,
		MarginMiB:        s.MarginMiB,
		MaxAgeMillis:     s.MaxAgeMillis,
		Weights: WeightsJSON{
			Interference: s.Weights.Interference,
			Gap:          s.Weights.Gap,
			Packing:      s.Weights.Packing,
		},
		Revision: s.Revision,
	})
}

// UnmarshalJSON reads the public state shape, including the flattened weights.
func (s *State) UnmarshalJSON(data []byte) error {
	var value struct {
		ReconcileEnabled bool        `json:"reconcile_enabled"`
		MarginMiB        int64       `json:"margin_mib"`
		MaxAgeMillis     int64       `json:"max_age_ms"`
		Weights          WeightsJSON `json:"weights"`
		Revision         int64       `json:"revision"`
	}
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	s.ReconcileEnabled = value.ReconcileEnabled
	s.MarginMiB = value.MarginMiB
	s.MaxAgeMillis = value.MaxAgeMillis
	s.Weights = scoring.Weights{
		Interference: value.Weights.Interference,
		Gap:          value.Weights.Gap,
		Packing:      value.Weights.Packing,
	}
	s.Revision = value.Revision
	return nil
}

// Patch is a partial update. A nil field is unchanged.
type Patch struct {
	ReconcileEnabled *bool        `json:"reconcile_enabled"`
	MarginMiB        *int64       `json:"margin_mib"`
	MaxAgeMillis     *int64       `json:"max_age_ms"`
	Weights          *WeightsJSON `json:"weights"`
}

// AuditChange records the old and new value of one setting that changed.
// Old and New are safe configuration values only: booleans, integers, or a
// WeightsJSON copy. They never contain tokens or credentials.
type AuditChange struct {
	Field string `json:"field"`
	Old   any    `json:"old"`
	New   any    `json:"new"`
}

// AuditEntry records one accepted update.
type AuditEntry struct {
	AtMillis int64         `json:"at_ms"`
	Actor    string        `json:"actor"`
	Reason   string        `json:"reason,omitempty"`
	Revision int64         `json:"revision"`
	Fields   []string      `json:"fields"`
	Changes  []AuditChange `json:"changes,omitempty"`
}

// UpdateOptions carries optional optimistic-concurrency and audit context.
// ExpectedRevision nil keeps the unconditional behavior of Update.
type UpdateOptions struct {
	ExpectedRevision *int64
	Reason           string
}

// Store is a concurrency-safe runtime configuration store.
type Store struct {
	mu       sync.RWMutex
	state    State
	audit    []AuditEntry
	maxAudit int
	path     string
	loaded   bool
}

// New validates initial and creates an in-memory store at revision 1. Invalid
// initial state (negative margin or max age, non-finite/negative/zero-sum
// weights) fails closed with an error, matching Open's validation of a newly
// created persisted file.
func New(initial State) (*Store, error) {
	initial.Revision = 1
	if err := validateState(initial); err != nil {
		return nil, err
	}
	return &Store{state: initial, maxAudit: 100}, nil
}

// Snapshot returns a copy of the current state.
func (s *Store) Snapshot() State {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.state
}

// Update validates and applies a patch, then records an audit entry.
func (s *Store) Update(patch Patch, actor string, nowMillis int64) (State, error) {
	return s.UpdateWithOptions(patch, actor, nowMillis, UpdateOptions{})
}

// UpdateWithOptions validates and applies a patch with optional revision
// precondition and audit note. A non-nil ExpectedRevision that differs from the
// current revision returns an error wrapping ErrRevisionConflict before any
// validation or mutation. The actor must be 1..maxAuditActorBytes printable
// ASCII bytes without whitespace; invalid actors are rejected before any
// mutation or audit append so callers cannot pollute audit attribution.
// UpdateWithOptions is concurrency-safe: the revision check, mutation, and
// audit append happen under one store lock.
//
// For a file-backed store, the update holds the same-host advisory path lock
// while reading the persisted document, checking revision CAS, encoding, and
// atomically replacing the file. If the persisted revision differs from this
// store's in-memory revision (another store or process committed first), the
// update fails with ErrRevisionConflict without writing; call Reload before
// retrying with a fresh ExpectedRevision. If the persisted file is missing,
// the update uses the in-memory base so a store can recover after external
// cleanup, as before. A corrupt or unreadable persisted file fails closed.
//
// A persistence failure before the atomic rename returns the previous state
// and leaves memory/audit unchanged. If the rename completed but the
// parent-directory fsync failed, the new state and audit entry are committed
// in memory and on disk and the returned error wraps both ErrPersistence and
// ErrCommitUncertain; the returned State is the committed next state.
func (s *Store) UpdateWithOptions(patch Patch, actor string, nowMillis int64, opts UpdateOptions) (State, error) {
	reason := sanitizeReason(opts.Reason)
	s.mu.Lock()
	defer s.mu.Unlock()

	baseState := s.state
	baseAudit := s.audit
	if s.path != "" {
		lock, err := acquirePersistencePathLock(s.path)
		if err != nil {
			return s.state, fmt.Errorf("%w: acquire lock %s: %v", ErrPersistence, s.path, err)
		}
		defer func() { _ = lock.release() }()
		diskState, diskAudit, exists, err := loadPersistedDocumentLocked(s.path)
		if err != nil {
			return s.state, err
		}
		if exists {
			if diskState.Revision != s.state.Revision {
				return s.state, fmt.Errorf("%w: persisted revision %d, in-memory revision %d", ErrRevisionConflict, diskState.Revision, s.state.Revision)
			}
			if diskState != s.state {
				return s.state, fmt.Errorf("%w: persisted state at revision %d does not match in-memory state", ErrRevisionConflict, s.state.Revision)
			}
			baseState = diskState
			baseAudit = diskAudit
		}
	}
	if opts.ExpectedRevision != nil && *opts.ExpectedRevision != baseState.Revision {
		return s.state, fmt.Errorf("%w: expected revision %d, current %d", ErrRevisionConflict, *opts.ExpectedRevision, baseState.Revision)
	}
	if err := validateActor(actor); err != nil {
		return s.state, err
	}

	previous := baseState
	next := baseState
	fields := make([]string, 0, 4)
	changes := make([]AuditChange, 0, 4)
	if patch.ReconcileEnabled != nil {
		next.ReconcileEnabled = *patch.ReconcileEnabled
		fields = append(fields, "reconcile_enabled")
		if next.ReconcileEnabled != previous.ReconcileEnabled {
			changes = append(changes, AuditChange{Field: "reconcile_enabled", Old: previous.ReconcileEnabled, New: next.ReconcileEnabled})
		}
	}
	if patch.MarginMiB != nil {
		next.MarginMiB = *patch.MarginMiB
		fields = append(fields, "margin_mib")
		if next.MarginMiB != previous.MarginMiB {
			changes = append(changes, AuditChange{Field: "margin_mib", Old: previous.MarginMiB, New: next.MarginMiB})
		}
	}
	if patch.MaxAgeMillis != nil {
		next.MaxAgeMillis = *patch.MaxAgeMillis
		fields = append(fields, "max_age_ms")
		if next.MaxAgeMillis != previous.MaxAgeMillis {
			changes = append(changes, AuditChange{Field: "max_age_ms", Old: previous.MaxAgeMillis, New: next.MaxAgeMillis})
		}
	}
	if patch.Weights != nil {
		next.Weights = scoring.Weights{
			Interference: patch.Weights.Interference,
			Gap:          patch.Weights.Gap,
			Packing:      patch.Weights.Packing,
		}
		fields = append(fields, "weights")
		oldWeights := WeightsJSON{
			Interference: previous.Weights.Interference,
			Gap:          previous.Weights.Gap,
			Packing:      previous.Weights.Packing,
		}
		newWeights := *patch.Weights
		if newWeights != oldWeights {
			changes = append(changes, AuditChange{Field: "weights", Old: oldWeights, New: newWeights})
		}
	}
	if len(fields) == 0 {
		return s.state, fmt.Errorf("runtimeconfig: empty patch")
	}
	if next.MarginMiB < 0 {
		return s.state, fmt.Errorf("runtimeconfig: margin_mib must be >= 0")
	}
	if next.MaxAgeMillis < 0 {
		return s.state, fmt.Errorf("runtimeconfig: max_age_ms must be >= 0")
	}
	if !finiteWeight(next.Weights.Interference) || !finiteWeight(next.Weights.Gap) || !finiteWeight(next.Weights.Packing) {
		return s.state, fmt.Errorf("runtimeconfig: weights must be finite and >= 0")
	}
	total := next.Weights.Interference + next.Weights.Gap + next.Weights.Packing
	if total <= 0 || math.IsInf(total, 0) {
		return s.state, fmt.Errorf("runtimeconfig: at least one weight must be > 0 and the sum must be finite")
	}
	if previous.Revision == math.MaxInt64 {
		return s.state, fmt.Errorf("%w: revision overflow", ErrPersistence)
	}

	next.Revision = previous.Revision + 1
	entry := AuditEntry{
		AtMillis: nowMillis,
		Actor:    actor,
		Reason:   reason,
		Revision: next.Revision,
		Fields:   fields,
		Changes:  changes,
	}
	start := 0
	if len(baseAudit)+1 > s.maxAudit {
		start = len(baseAudit) + 1 - s.maxAudit
	}
	nextAudit := make([]AuditEntry, 0, s.maxAudit)
	nextAudit = append(nextAudit, baseAudit[start:]...)
	nextAudit = append(nextAudit, entry)
	if s.path != "" {
		data, err := s.encodePersistedLocked(next, nextAudit)
		if err != nil {
			return s.state, fmt.Errorf("%w: encode: %v", ErrPersistence, err)
		}
		if err := writeAtomicFileLocked(s.path, data); err != nil {
			wrapped := fmt.Errorf("%w: %w", ErrPersistence, err)
			if errors.Is(err, ErrCommitUncertain) {
				// The target was already replaced. Keep memory and audit aligned
				// with the committed file and surface the durability uncertainty.
				s.state = next
				s.audit = nextAudit
				return next, wrapped
			}
			return s.state, wrapped
		}
	}
	s.state = next
	s.audit = nextAudit
	return next, nil
}

// sanitizeReason normalizes an optional audit note, removes control characters
// through whitespace collapsing, and bounds it to maxAuditReasonBytes bytes
// without splitting a UTF-8 rune.
func sanitizeReason(reason string) string {
	reason = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, reason)
	reason = strings.Join(strings.Fields(reason), " ")
	if len(reason) <= maxAuditReasonBytes {
		return reason
	}
	cut := 0
	for i, r := range reason {
		size := utf8.RuneLen(r)
		if size < 0 {
			size = 1
		}
		if i+size > maxAuditReasonBytes {
			break
		}
		cut = i + size
	}
	return strings.TrimSpace(reason[:cut])
}

// validateActor validates the audit actor name: non-empty printable ASCII
// without whitespace or control characters, bounded to maxAuditActorBytes.
// Invalid values fail closed instead of being stored or defaulted.
func validateActor(actor string) error {
	if len(actor) == 0 || len(actor) > maxAuditActorBytes {
		return fmt.Errorf("runtimeconfig: actor must be 1..%d printable ASCII bytes without whitespace", maxAuditActorBytes)
	}
	for i := 0; i < len(actor); i++ {
		if actor[i] < 0x21 || actor[i] > 0x7e {
			return fmt.Errorf("runtimeconfig: actor must contain only printable ASCII characters without whitespace")
		}
	}
	return nil
}

func finiteWeight(v float64) bool {
	return v >= 0 && !math.IsNaN(v) && !math.IsInf(v, 0)
}

// Audit returns a copy of the audit ring, oldest first.
func (s *Store) Audit() []AuditEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]AuditEntry, len(s.audit))
	for i, entry := range s.audit {
		out[i] = entry
		out[i].Fields = append([]string(nil), entry.Fields...)
		out[i].Changes = append([]AuditChange(nil), entry.Changes...)
	}
	return out
}
