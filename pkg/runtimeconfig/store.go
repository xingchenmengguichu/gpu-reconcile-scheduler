// Package runtimeconfig stores the small set of settings an operator may
// change without restarting the decision service. Every update is validated,
// revisioned, and audited.
package runtimeconfig

import (
	"encoding/json"
	"fmt"
	"sync"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
)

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
	Interference  float64 `json:"interference"`
	Accounting    float64 `json:"accounting"`
	Fragmentation float64 `json:"fragmentation"`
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
			Interference:  s.Weights.Interference,
			Accounting:    s.Weights.Accounting,
			Fragmentation: s.Weights.Fragmentation,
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
		Interference:  value.Weights.Interference,
		Accounting:    value.Weights.Accounting,
		Fragmentation: value.Weights.Fragmentation,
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

// AuditEntry records one accepted update.
type AuditEntry struct {
	AtMillis int64    `json:"at_ms"`
	Actor    string   `json:"actor"`
	Revision int64    `json:"revision"`
	Fields   []string `json:"fields"`
}

// Store is a concurrency-safe runtime configuration store.
type Store struct {
	mu       sync.RWMutex
	state    State
	audit    []AuditEntry
	maxAudit int
}

// New creates a store at revision 1.
func New(initial State) *Store {
	initial.Revision = 1
	return &Store{state: initial, maxAudit: 100}
}

// Snapshot returns a copy of the current state.
func (s *Store) Snapshot() State {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.state
}

// Update validates and applies a patch, then records an audit entry.
func (s *Store) Update(patch Patch, actor string, nowMillis int64) (State, error) {
	if actor == "" {
		actor = "unknown"
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	next := s.state
	fields := make([]string, 0, 4)
	if patch.ReconcileEnabled != nil {
		next.ReconcileEnabled = *patch.ReconcileEnabled
		fields = append(fields, "reconcile_enabled")
	}
	if patch.MarginMiB != nil {
		next.MarginMiB = *patch.MarginMiB
		fields = append(fields, "margin_mib")
	}
	if patch.MaxAgeMillis != nil {
		next.MaxAgeMillis = *patch.MaxAgeMillis
		fields = append(fields, "max_age_ms")
	}
	if patch.Weights != nil {
		next.Weights = scoring.Weights{
			Interference:  patch.Weights.Interference,
			Accounting:    patch.Weights.Accounting,
			Fragmentation: patch.Weights.Fragmentation,
		}
		fields = append(fields, "weights")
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
	if next.Weights.Interference < 0 || next.Weights.Accounting < 0 || next.Weights.Fragmentation < 0 {
		return s.state, fmt.Errorf("runtimeconfig: weights must be >= 0")
	}
	if next.Weights.Interference+next.Weights.Accounting+next.Weights.Fragmentation <= 0 {
		return s.state, fmt.Errorf("runtimeconfig: at least one weight must be > 0")
	}

	next.Revision = s.state.Revision + 1
	s.state = next
	s.audit = append(s.audit, AuditEntry{
		AtMillis: nowMillis,
		Actor:    actor,
		Revision: next.Revision,
		Fields:   fields,
	})
	if len(s.audit) > s.maxAudit {
		s.audit = s.audit[len(s.audit)-s.maxAudit:]
	}
	return next, nil
}

// Audit returns a copy of the audit ring, oldest first.
func (s *Store) Audit() []AuditEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]AuditEntry, len(s.audit))
	for i, entry := range s.audit {
		out[i] = entry
		out[i].Fields = append([]string(nil), entry.Fields...)
	}
	return out
}
