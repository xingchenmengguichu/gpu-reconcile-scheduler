package notify

import (
	"errors"
	"fmt"
	"strings"
)

// AlertEvent is a bounded, credential-free input record produced by an
// admission, lease, catalog, observer, telemetry, or operation component. It
// is converted deterministically into an Alert before policy and outbox
// processing.
type AlertEvent struct {
	ID               string `json:"id"`
	Type             string `json:"type"`
	Severity         string `json:"severity,omitempty"`
	Status           string `json:"status,omitempty"`
	DedupeKey        string `json:"dedupe_key,omitempty"`
	Source           string `json:"source,omitempty"`
	Cluster          string `json:"cluster,omitempty"`
	Region           string `json:"region,omitempty"`
	Zone             string `json:"zone,omitempty"`
	Node             string `json:"node,omitempty"`
	CardID           string `json:"card_id,omitempty"`
	LeaseID          string `json:"lease_id,omitempty"`
	ObservedAtMillis int64  `json:"observed_at_millis"`
	Summary          string `json:"summary,omitempty"`
	Detail           string `json:"detail,omitempty"`
	RunbookRef       string `json:"runbook_ref,omitempty"`
}

type alertEventDefaults struct {
	alertType    string
	severity     string
	source       string
	summary      string
	runbookRef   string
	detailPrefix string
}

var supportedAlertEvents = map[string]alertEventDefaults{
	"admission_failure": {
		alertType:  "admission_failure",
		severity:   "critical",
		source:     "admission",
		summary:    "Admission request failed",
		runbookRef: "docs/operations/runbook.md#admission-failure",
	},
	"lease_stale": {
		alertType:  "lease_stale",
		severity:   "warning",
		source:     "lease",
		summary:    "Lease is stale or stuck",
		runbookRef: "docs/operations/runbook.md#lease-stale",
	},
	"catalog_conflict": {
		alertType:  "catalog_conflict",
		severity:   "warning",
		source:     "catalog",
		summary:    "Catalog declared and measured views conflict",
		runbookRef: "docs/operations/runbook.md#catalog-conflict",
	},
	"catalog_capacity_gap": {
		alertType:  "capacity_gap",
		severity:   "warning",
		source:     "catalog",
		summary:    "Catalog capacity gap detected",
		runbookRef: "docs/operations/runbook.md#capacity-gap",
	},
	"observer_stale_telemetry": {
		alertType:  "stale_telemetry",
		severity:   "warning",
		source:     "observer",
		summary:    "Card telemetry is stale",
		runbookRef: "docs/operations/runbook.md#stale-card",
	},
	"operation_failure": {
		alertType:  "operation_failure",
		severity:   "warning",
		source:     "operations",
		summary:    "Operation failed",
		runbookRef: "docs/operations/runbook.md#operation-failure",
	},
}

// SupportedAlertEventTypes returns the canonical event types accepted by
// AlertFromEvent in deterministic sorted order.
func SupportedAlertEventTypes() []string {
	return []string{
		"admission_failure",
		"catalog_capacity_gap",
		"catalog_conflict",
		"lease_stale",
		"observer_stale_telemetry",
		"operation_failure",
	}
}

// AlertFromEvent converts a bounded event record into the normalized Alert
// contract. Type-specific defaults apply only when the event leaves severity,
// source, summary, or runbook reference empty; explicit values remain subject
// to Alert validation and redaction.
func AlertFromEvent(event AlertEvent) (Alert, error) {
	event.ID = strings.TrimSpace(event.ID)
	event.Type = strings.ToLower(strings.TrimSpace(event.Type))
	if event.ID == "" {
		return Alert{}, errors.New("notify: alert event id is required")
	}
	defaults, ok := supportedAlertEvents[event.Type]
	if !ok {
		return Alert{}, fmt.Errorf("notify: unsupported alert event type %q", event.Type)
	}
	if event.ObservedAtMillis <= 0 {
		return Alert{}, errors.New("notify: alert event observed_at_millis must be positive")
	}
	severity := strings.TrimSpace(event.Severity)
	if severity == "" {
		severity = defaults.severity
	}
	source := strings.TrimSpace(event.Source)
	if source == "" {
		source = defaults.source
	}
	summary := strings.TrimSpace(event.Summary)
	if summary == "" {
		summary = defaults.summary
	}
	runbook := strings.TrimSpace(event.RunbookRef)
	if runbook == "" {
		runbook = defaults.runbookRef
	}
	alert := Alert{
		ID:               event.ID,
		Type:             defaults.alertType,
		Severity:         severity,
		Status:           strings.TrimSpace(event.Status),
		DedupeKey:        event.DedupeKey,
		Source:           source,
		Cluster:          event.Cluster,
		Region:           event.Region,
		Zone:             event.Zone,
		Node:             event.Node,
		CardID:           event.CardID,
		LeaseID:          event.LeaseID,
		ObservedAtMillis: event.ObservedAtMillis,
		Summary:          summary,
		Detail:           event.Detail,
		RunbookRef:       runbook,
	}
	alert.Normalize()
	if err := alert.Validate(); err != nil {
		return Alert{}, err
	}
	return alert, nil
}

// DispatchAlertEvent converts an event into an alert and applies the
// suppressor policy before the local outbox dedupe/retry path. It performs no
// network delivery; callers flush the outbox with a dry-run, fake, or
// owner-configured sender.
func DispatchAlertEvent(outbox *Outbox, suppressor *AlertSuppressor, event AlertEvent, nowMillis int64) (AlertQueueResult, error) {
	if outbox == nil {
		return AlertQueueResult{}, errors.New("notify: outbox is required")
	}
	if suppressor == nil {
		return AlertQueueResult{}, fmt.Errorf("%w: suppressor is required", ErrInvalidSuppressionConfig)
	}
	alert, err := AlertFromEvent(event)
	if err != nil {
		return AlertQueueResult{}, err
	}
	return QueueFeishuAlertWithPolicy(outbox, suppressor, alert, nowMillis)
}
