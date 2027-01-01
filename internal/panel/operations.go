package panel

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/internal/operations"
)

const (
	defaultOperationsLimit = 50
	maxOperationsLimit     = 200
	maxOperationsFetch     = 200
)

type operationsFilter struct {
	Source string `json:"source,omitempty"`
	Status string `json:"status,omitempty"`
	Role   string `json:"role,omitempty"`
	Actor  string `json:"actor,omitempty"`
	Scope  string `json:"scope,omitempty"`
	Action string `json:"action,omitempty"`
	Target string `json:"target,omitempty"`
	Limit  int    `json:"limit"`
	Offset int    `json:"offset"`
}

type operationsResponse struct {
	Available         bool                `json:"available"`
	State             string              `json:"state,omitempty"`
	Message           string              `json:"message,omitempty"`
	GeneratedAtMillis int64               `json:"generated_at_millis"`
	Filters           operationsFilter    `json:"filters"`
	Total             int                 `json:"total"`
	Matched           int                 `json:"matched"`
	Limit             int                 `json:"limit"`
	Offset            int                 `json:"offset"`
	Records           []operations.Record `json:"records"`
}

type operationDetailResponse struct {
	Record operations.Record `json:"record"`
}

func (s *Server) handleOperations(w http.ResponseWriter, r *http.Request) {
	values, err := parseQuery(r, "source", "status", "role", "actor", "scope", "action", "target", "limit", "offset")
	if err != nil {
		writeJSONError(w, r, http.StatusBadRequest, "invalid_query", err.Error())
		return
	}
	filter := operationsFilter{
		Source: strings.TrimSpace(queryValue(values, "source")),
		Status: strings.TrimSpace(queryValue(values, "status")),
		Role:   strings.TrimSpace(queryValue(values, "role")),
		Actor:  strings.TrimSpace(queryValue(values, "actor")),
		Scope:  strings.TrimSpace(queryValue(values, "scope")),
		Action: strings.TrimSpace(queryValue(values, "action")),
		Target: strings.TrimSpace(queryValue(values, "target")),
		Limit:  defaultOperationsLimit,
	}
	if filter.Source != "" && filter.Source != "cli" && filter.Source != "api" {
		writeJSONError(w, r, http.StatusBadRequest, "invalid_source", "source must be cli or api")
		return
	}
	for label, value := range map[string]string{
		"status": filter.Status, "role": filter.Role, "actor": filter.Actor,
		"scope": filter.Scope, "action": filter.Action, "target": filter.Target,
	} {
		if len(value) > maxFilterBytes || strings.ContainsAny(value, "\x00\r\n") {
			writeJSONError(w, r, http.StatusBadRequest, "invalid_filter", fmt.Sprintf("%s is invalid", label))
			return
		}
	}
	if raw := queryValue(values, "limit"); raw != "" {
		parsed, parseErr := strconv.Atoi(raw)
		if parseErr != nil || parsed < 1 || parsed > maxOperationsLimit {
			writeJSONError(w, r, http.StatusBadRequest, "invalid_limit", fmt.Sprintf("limit must be an integer between 1 and %d", maxOperationsLimit))
			return
		}
		filter.Limit = parsed
	}
	if raw := queryValue(values, "offset"); raw != "" {
		parsed, parseErr := strconv.Atoi(raw)
		if parseErr != nil || parsed < 0 {
			writeJSONError(w, r, http.StatusBadRequest, "invalid_offset", "offset must be a non-negative integer")
			return
		}
		filter.Offset = parsed
	}
	identity := requestIdentity(r)
	records, unavailableMessage, apiFailure := s.collectOperationRecords(r.Context(), identity)
	if apiFailure != nil && len(records) == 0 && s.operationsLogPath == "" {
		writeUpstreamFailure(w, r, *apiFailure)
		return
	}
	if unavailableMessage != "" && len(records) == 0 {
		writeJSON(w, r, http.StatusOK, operationsResponse{
			Available:         false,
			State:             "unavailable",
			Message:           unavailableMessage,
			GeneratedAtMillis: s.nowMillis(),
			Filters:           filter,
			Limit:             filter.Limit,
			Offset:            filter.Offset,
			Records:           []operations.Record{},
		})
		return
	}
	visible := make([]operations.Record, 0, len(records))
	for _, record := range records {
		filtered, ok := identity.filterOperationRecord(record, false)
		if !ok {
			continue
		}
		visible = append(visible, filtered)
	}
	page, total := operations.FilterRecords(visible, operations.Filter{
		Source: filter.Source, Status: filter.Status, Role: filter.Role,
		Actor: filter.Actor, Scope: filter.Scope, Action: filter.Action,
		Target: filter.Target, Limit: filter.Limit, Offset: filter.Offset,
	})
	writeJSON(w, r, http.StatusOK, operationsResponse{
		Available:         true,
		GeneratedAtMillis: s.nowMillis(),
		Filters:           filter,
		Total:             len(visible),
		Matched:           total,
		Limit:             filter.Limit,
		Offset:            filter.Offset,
		Records:           page,
	})
}

func (s *Server) handleOperationDetail(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/operations/")
	if id == "" || strings.Contains(id, "/") || strings.TrimSpace(id) != id || len(id) > maxFilterBytes {
		writeJSONError(w, r, http.StatusNotFound, "not_found", "operation record not found")
		return
	}
	if _, err := parseQuery(r); err != nil {
		writeJSONError(w, r, http.StatusBadRequest, "invalid_query", err.Error())
		return
	}
	identity := requestIdentity(r)
	if !identity.canReadOperationDetail() {
		writeJSONError(w, r, http.StatusForbidden, "forbidden", "the authenticated role cannot read operation detail")
		return
	}
	records, unavailableMessage, apiFailure := s.collectOperationRecords(r.Context(), identity)
	if apiFailure != nil && len(records) == 0 && s.operationsLogPath == "" {
		writeUpstreamFailure(w, r, *apiFailure)
		return
	}
	if unavailableMessage != "" && len(records) == 0 {
		writeJSONError(w, r, http.StatusServiceUnavailable, "operations_unavailable", unavailableMessage)
		return
	}
	for _, record := range records {
		if record.ID != id {
			continue
		}
		filtered, ok := identity.filterOperationRecord(record, true)
		if !ok {
			writeJSONError(w, r, http.StatusNotFound, "not_found", "operation record not found")
			return
		}
		writeJSON(w, r, http.StatusOK, operationDetailResponse{Record: filtered})
		return
	}
	writeJSONError(w, r, http.StatusNotFound, "not_found", "operation record not found")
}

func (s *Server) collectOperationRecords(ctx context.Context, identity Identity) ([]operations.Record, string, *upstreamFailure) {
	records := make([]operations.Record, 0)
	cliAvailable := s.operationsLogPath != ""
	cliError := ""
	if s.operationsLogPath != "" {
		localRecords, err := operations.Read(s.operationsLogPath)
		if err != nil {
			cliError = s.redact(err.Error())
		} else {
			for _, record := range localRecords {
				record.Sanitize(s.token)
				records = append(records, record)
			}
		}
	}
	apiAvailable := false
	apiMessage := ""
	var apiFailure *upstreamFailure
	fetchCtx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	response, err := s.getAdmission(fetchCtx, "/events", url.Values{"limit": {strconv.Itoa(maxOperationsFetch)}})
	if err != nil {
		failure := s.upstreamFailureFor("/events", response, err)
		apiFailure = &failure
	} else if state, message, ok := s.optionalUnavailable("/events", response); ok {
		apiMessage = message
		_ = state
	} else if response.statusCode < 200 || response.statusCode >= 300 {
		failure := s.upstreamFailureFor("/events", response, nil)
		apiFailure = &failure
	} else {
		var wire eventsWire
		if decodeErr := json.Unmarshal(response.body, &wire); decodeErr != nil || wire.Events == nil {
			failure := upstreamFailure{status: http.StatusBadGateway, code: "upstream_invalid_response", message: "admission GET /events returned an invalid JSON event list"}
			apiFailure = &failure
		} else {
			for index, event := range *wire.Events {
				record := operationRecordFromAudit(event, index)
				record.Sanitize(s.token)
				records = append(records, record)
			}
			apiAvailable = true
		}
	}
	if len(records) > 0 {
		return records, "", nil
	}
	if apiAvailable {
		return records, "", nil
	}
	if cliAvailable && cliError == "" {
		return records, "", nil
	}
	message := "operation records are not available"
	if cliError != "" {
		message = "local operation log is unavailable: " + cliError
	} else if apiMessage != "" {
		message = apiMessage
	} else if apiFailure != nil {
		message = apiFailure.message
	}
	_ = identity
	return records, message, apiFailure
}

func operationRecordFromAudit(event auditEvent, index int) operations.Record {
	id := fmt.Sprintf("api-audit-%d", event.Sequence)
	if event.Sequence == 0 {
		id = fmt.Sprintf("api-event-%d", index+1)
	}
	action := strings.TrimSpace(event.Kind)
	if event.Method != "" && action != "" {
		action = strings.TrimSpace(event.Method + " " + action)
	}
	if action == "" {
		action = "api.request"
	}
	target := strings.TrimSpace(event.LeaseID)
	if target == "" {
		target = strings.TrimSpace(event.CardID)
	}
	if target == "" {
		target = strings.TrimSpace(event.Node)
	}
	if target == "" {
		target = strings.TrimSpace(event.PodID)
	}
	output := make([]string, 0, 5)
	if event.State != "" {
		output = append(output, "state: "+event.State)
	}
	if event.Reason != "" {
		output = append(output, "reason: "+event.Reason)
	}
	if event.Detail != "" {
		output = append(output, "detail: "+event.Detail)
	}
	if event.CardID != "" {
		output = append(output, "card: "+event.CardID)
	}
	if event.Node != "" {
		output = append(output, "node: "+event.Node)
	}
	record := operations.Record{
		ID:            id,
		Source:        "api",
		RequestID:     event.RequestID,
		Actor:         event.Caller,
		Role:          "api",
		Scope:         event.Node,
		Action:        action,
		Target:        target,
		StartedAtMS:   event.AtMillis,
		EndedAtMS:     event.AtMillis,
		Status:        operationStatusFromOutcome(event.Outcome),
		Output:        output,
		AuditSequence: event.Sequence,
	}
	if record.StartedAtMS <= 0 {
		record.StartedAtMS = 1
	}
	return record
}

func operationStatusFromOutcome(outcome string) string {
	switch strings.ToLower(strings.TrimSpace(outcome)) {
	case "", "ok", "success", "allowed", "accepted", "completed":
		return "ok"
	case "denied", "forbidden", "unauthorized":
		return "denied"
	case "unavailable":
		return "unavailable"
	default:
		return "error"
	}
}
