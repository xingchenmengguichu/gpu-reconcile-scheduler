package notify

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/filelock"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/fsutil"
)

const (
	// MaxSuppressionStates bounds persisted cooldown state keys.
	MaxSuppressionStates = 2048
	maxSuppressorBytes   = 1 << 20
)

var (
	ErrInvalidSuppressionConfig = errors.New("notify: invalid alert suppression config")
	ErrSuppressionStore         = errors.New("notify: alert suppression state error")
)

// AlertSuppressionRule silences matching alerts until UntilMillis (Unix
// milliseconds). Empty match fields are wildcards; all empty matches every
// alert while the rule is active.
type AlertSuppressionRule struct {
	AlertType   string `json:"alert_type,omitempty"`
	Source      string `json:"source,omitempty"`
	Cluster     string `json:"cluster,omitempty"`
	Region      string `json:"region,omitempty"`
	Zone        string `json:"zone,omitempty"`
	Node        string `json:"node,omitempty"`
	CardID      string `json:"card_id,omitempty"`
	LeaseID     string `json:"lease_id,omitempty"`
	UntilMillis int64  `json:"until_millis"`
}

// AlertDecision is the result of one alert-policy evaluation.
type AlertDecision struct {
	Allowed        bool   `json:"allowed"`
	Reason         string `json:"reason"`
	SuppressionKey string `json:"suppression_key"`
	RetryAtMillis  int64  `json:"retry_at_millis,omitempty"`
}

// AlertQueueResult reports whether an alert policy allowed an alert and
// whether the local outbox accepted a new message.
type AlertQueueResult struct {
	Decision  AlertDecision `json:"decision"`
	Enqueued  bool          `json:"enqueued"`
	Duplicate bool          `json:"duplicate"`
	MessageID string        `json:"message_id"`
}

type suppressionState struct {
	LastAllowedMillis int64  `json:"last_allowed_millis"`
	Severity          string `json:"severity"`
}

type alertSuppressorFile struct {
	Version int                         `json:"version"`
	States  map[string]suppressionState `json:"states"`
}

// AlertSuppressor applies local alert cooldown, resolved-state reset, severity
// escalation bypass, and explicit silence rules. State is bounded and may be
// persisted to a JSON file; it is single-host local state, not a shared queue.
type AlertSuppressor struct {
	mu             sync.Mutex
	path           string
	cooldownMillis int64
	rules          []AlertSuppressionRule
	states         map[string]suppressionState
}

// NewAlertSuppressor validates config and loads optional persisted state.
func NewAlertSuppressor(path string, cooldown time.Duration, rules []AlertSuppressionRule) (*AlertSuppressor, error) {
	if cooldown <= 0 || cooldown.Milliseconds() <= 0 {
		return nil, fmt.Errorf("%w: cooldown must be positive", ErrInvalidSuppressionConfig)
	}
	normalizedRules := make([]AlertSuppressionRule, 0, len(rules))
	for index, rule := range rules {
		normalized, err := normalizeSuppressionRule(rule)
		if err != nil {
			return nil, fmt.Errorf("rule %d: %w", index, err)
		}
		normalizedRules = append(normalizedRules, normalized)
	}
	suppressor := &AlertSuppressor{
		path:           strings.TrimSpace(path),
		cooldownMillis: cooldown.Milliseconds(),
		rules:          normalizedRules,
		states:         make(map[string]suppressionState),
	}
	if suppressor.path == "" {
		return suppressor, nil
	}
	states, err := loadSuppressionStates(suppressor.path)
	if err != nil {
		return nil, err
	}
	suppressor.states = states
	return suppressor, nil
}

func loadSuppressionStates(path string) (map[string]suppressionState, error) {
	states := make(map[string]suppressionState)
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return states, nil
		}
		return nil, fmt.Errorf("%w: read state: %w", ErrSuppressionStore, err)
	}
	if len(data) > maxSuppressorBytes {
		return nil, fmt.Errorf("%w: state exceeds %d bytes", ErrSuppressionStore, maxSuppressorBytes)
	}
	var file alertSuppressorFile
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, fmt.Errorf("%w: decode state: %w", ErrSuppressionStore, err)
	}
	if file.Version != 1 {
		return nil, fmt.Errorf("%w: unsupported state version %d", ErrSuppressionStore, file.Version)
	}
	if len(file.States) > MaxSuppressionStates {
		return nil, fmt.Errorf("%w: state has more than %d keys", ErrSuppressionStore, MaxSuppressionStates)
	}
	for key, state := range file.States {
		if err := validateSuppressionState(key, state); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrSuppressionStore, err)
		}
		states[key] = state
	}
	return states, nil
}

func normalizeSuppressionRule(rule AlertSuppressionRule) (AlertSuppressionRule, error) {
	if rule.UntilMillis <= 0 {
		return AlertSuppressionRule{}, fmt.Errorf("%w: until_millis must be positive", ErrInvalidSuppressionConfig)
	}
	for name, value := range map[string]*string{
		"alert type": &rule.AlertType, "source": &rule.Source, "cluster": &rule.Cluster,
		"region": &rule.Region, "zone": &rule.Zone, "node": &rule.Node,
		"card id": &rule.CardID, "lease id": &rule.LeaseID,
	} {
		*value = strings.Join(strings.Fields(strings.TrimSpace(*value)), " ")
		if len(*value) > maxAlertFieldBytes {
			return AlertSuppressionRule{}, fmt.Errorf("%w: %s is too long", ErrInvalidSuppressionConfig, name)
		}
		if strings.ContainsAny(*value, "\x00\r\n") {
			return AlertSuppressionRule{}, fmt.Errorf("%w: %s contains a control character", ErrInvalidSuppressionConfig, name)
		}
	}
	return rule, nil
}

func validateSuppressionState(key string, state suppressionState) error {
	if key == "" || len(key) > 512 || strings.ContainsAny(key, "\x00\r\n") {
		return errors.New("invalid suppression key")
	}
	if state.LastAllowedMillis <= 0 {
		return errors.New("invalid last allowed timestamp")
	}
	if severityRank(state.Severity) == 0 {
		return errors.New("invalid severity")
	}
	return nil
}

func severityRank(severity string) int {
	switch severity {
	case "info":
		return 1
	case "warning":
		return 2
	case "critical":
		return 3
	default:
		return 0
	}
}

// SuppressionKey returns the scope key used for cooldown suppression. An
// explicit DedupeKey wins; otherwise the key excludes the event ID so repeated
// firing observations for the same alert scope share one cooldown window.
func (a Alert) SuppressionKey() string {
	if dedupe := strings.TrimSpace(a.DedupeKey); dedupe != "" {
		return "dedupe:" + dedupe
	}
	return fmt.Sprintf("scope:%q|%q|%q|%q|%q|%q|%q|%q",
		a.Type, a.Source, a.Cluster, a.Region, a.Zone, a.Node, a.CardID, a.LeaseID)
}

func (r AlertSuppressionRule) matches(alert Alert, nowMillis int64) bool {
	if r.UntilMillis <= nowMillis {
		return false
	}
	for _, pair := range []struct{ rule, value string }{
		{r.AlertType, alert.Type}, {r.Source, alert.Source}, {r.Cluster, alert.Cluster},
		{r.Region, alert.Region}, {r.Zone, alert.Zone}, {r.Node, alert.Node},
		{r.CardID, alert.CardID}, {r.LeaseID, alert.LeaseID},
	} {
		if pair.rule != "" && pair.rule != pair.value {
			return false
		}
	}
	return true
}

func cloneSuppressionStates(states map[string]suppressionState) map[string]suppressionState {
	cloned := make(map[string]suppressionState, len(states))
	for key, state := range states {
		cloned[key] = state
	}
	return cloned
}

func pruneSuppressionStates(states map[string]suppressionState, nowMillis, cooldownMillis int64) map[string]suppressionState {
	pruned := make(map[string]suppressionState, len(states))
	for key, state := range states {
		if nowMillis-state.LastAllowedMillis < cooldownMillis {
			pruned[key] = state
		}
	}
	if len(pruned) < MaxSuppressionStates {
		return pruned
	}
	type entry struct {
		key   string
		state suppressionState
	}
	entries := make([]entry, 0, len(pruned))
	for key, state := range pruned {
		entries = append(entries, entry{key: key, state: state})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].state.LastAllowedMillis != entries[j].state.LastAllowedMillis {
			return entries[i].state.LastAllowedMillis < entries[j].state.LastAllowedMillis
		}
		return entries[i].key < entries[j].key
	})
	limit := MaxSuppressionStates - 1
	next := make(map[string]suppressionState, limit)
	for _, item := range entries[:limit] {
		next[item.key] = item.state
	}
	return next
}

func (s *AlertSuppressor) saveStatesLocked(states map[string]suppressionState) error {
	if s.path == "" {
		s.states = states
		return nil
	}
	data, err := json.MarshalIndent(alertSuppressorFile{Version: 1, States: states}, "", "  ")
	if err != nil {
		return fmt.Errorf("%w: encode state: %v", ErrSuppressionStore, err)
	}
	data = append(data, '\n')
	if len(data) > maxSuppressorBytes {
		return fmt.Errorf("%w: encoded state exceeds %d bytes", ErrSuppressionStore, maxSuppressorBytes)
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("%w: create state directory: %v", ErrSuppressionStore, err)
	}
	temp, err := os.CreateTemp(dir, "suppression-*.json.tmp")
	if err != nil {
		return fmt.Errorf("%w: create state temp: %v", ErrSuppressionStore, err)
	}
	tempName := temp.Name()
	cleanup := func() {
		_ = temp.Close()
		_ = os.Remove(tempName)
	}
	if err := temp.Chmod(0o600); err != nil {
		cleanup()
		return fmt.Errorf("%w: chmod state temp: %v", ErrSuppressionStore, err)
	}
	if _, err := temp.Write(data); err != nil {
		cleanup()
		return fmt.Errorf("%w: write state: %v", ErrSuppressionStore, err)
	}
	if err := temp.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("%w: sync state: %v", ErrSuppressionStore, err)
	}
	if err := temp.Close(); err != nil {
		cleanup()
		return fmt.Errorf("%w: close state: %v", ErrSuppressionStore, err)
	}
	if err := os.Rename(tempName, s.path); err != nil {
		cleanup()
		return fmt.Errorf("%w: replace state: %v", ErrSuppressionStore, err)
	}
	if err := fsutil.SyncDir(dir); err != nil {
		return fmt.Errorf("%w: sync state directory: %v", ErrSuppressionStore, err)
	}
	s.states = states
	return nil
}

// Evaluate applies silence and cooldown policy and records an allowed firing
// or resolved observation. A resolved alert always passes and clears cooldown
// state for its key. A higher severity firing alert passes inside cooldown and
// refreshes the window.
func (s *AlertSuppressor) Evaluate(alert Alert, nowMillis int64) (AlertDecision, error) {
	if s == nil {
		return AlertDecision{}, fmt.Errorf("%w: suppressor is required", ErrInvalidSuppressionConfig)
	}
	if nowMillis <= 0 {
		return AlertDecision{}, fmt.Errorf("%w: observation time must be positive", ErrInvalidSuppressionConfig)
	}
	alert.Normalize()
	if err := alert.Validate(); err != nil {
		return AlertDecision{}, err
	}
	key := alert.SuppressionKey()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.path != "" {
		lock, err := filelock.Acquire(s.path + ".lock")
		if err != nil {
			return AlertDecision{}, fmt.Errorf("%w: lock state: %v", ErrSuppressionStore, err)
		}
		defer func() { _ = lock.Release() }()
		states, err := loadSuppressionStates(s.path)
		if err != nil {
			return AlertDecision{}, err
		}
		s.states = states
	}
	if alert.Status == "resolved" {
		next := cloneSuppressionStates(s.states)
		delete(next, key)
		if err := s.saveStatesLocked(next); err != nil {
			return AlertDecision{}, err
		}
		return AlertDecision{Allowed: true, Reason: "resolved", SuppressionKey: key}, nil
	}
	for _, rule := range s.rules {
		if rule.matches(alert, nowMillis) {
			return AlertDecision{
				Allowed: false, Reason: "silenced", SuppressionKey: key, RetryAtMillis: rule.UntilMillis,
			}, nil
		}
	}
	current, exists := s.states[key]
	if exists {
		elapsed := nowMillis - current.LastAllowedMillis
		if elapsed < s.cooldownMillis && severityRank(alert.Severity) <= severityRank(current.Severity) {
			retryAt := current.LastAllowedMillis + s.cooldownMillis
			if retryAt < nowMillis {
				retryAt = nowMillis
			}
			return AlertDecision{
				Allowed: false, Reason: "cooldown", SuppressionKey: key, RetryAtMillis: retryAt,
			}, nil
		}
	}
	reason := "allowed"
	if exists && nowMillis-current.LastAllowedMillis < s.cooldownMillis &&
		severityRank(alert.Severity) > severityRank(current.Severity) {
		reason = "severity_escalation"
	}
	next := pruneSuppressionStates(s.states, nowMillis, s.cooldownMillis)
	next[key] = suppressionState{LastAllowedMillis: nowMillis, Severity: alert.Severity}
	if err := s.saveStatesLocked(next); err != nil {
		return AlertDecision{}, err
	}
	return AlertDecision{Allowed: true, Reason: reason, SuppressionKey: key}, nil
}

// QueueFeishuAlertWithPolicy evaluates cooldown/silence policy and queues the
// alert only when allowed. Outbox dedupe still prevents duplicate message IDs.
func QueueFeishuAlertWithPolicy(outbox *Outbox, suppressor *AlertSuppressor, alert Alert, nowMillis int64) (AlertQueueResult, error) {
	if outbox == nil {
		return AlertQueueResult{}, errors.New("notify: outbox is required")
	}
	if suppressor == nil {
		return AlertQueueResult{}, fmt.Errorf("%w: suppressor is required", ErrInvalidSuppressionConfig)
	}
	alert.Normalize()
	decision, err := suppressor.Evaluate(alert, nowMillis)
	if err != nil {
		return AlertQueueResult{}, err
	}
	result := AlertQueueResult{Decision: decision, MessageID: alert.EffectiveDedupeKey()}
	if !decision.Allowed {
		return result, nil
	}
	enqueued, err := QueueFeishuAlert(outbox, alert)
	if err != nil {
		return result, err
	}
	result.Enqueued = enqueued
	result.Duplicate = !enqueued
	return result, nil
}
