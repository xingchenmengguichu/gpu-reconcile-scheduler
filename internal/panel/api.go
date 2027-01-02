package panel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/catalog"
)

const (
	defaultEventsLimit = 50
	maxEventsPageSize  = 200
	maxEventsFetch     = 500
	maxFilterBytes     = 256
	maxComponentBody   = 4 << 10
)

var (
	errUpstreamTimeout          = errors.New("upstream request timed out")
	errUpstreamUnreachable      = errors.New("upstream request failed")
	errUpstreamResponseTooLarge = errors.New("upstream response exceeds size limit")
)

type upstreamResponse struct {
	statusCode int
	status     string
	body       []byte
}

type upstreamFailure struct {
	status  int
	code    string
	message string
}

type leaseTransition struct {
	Sequence  int    `json:"sequence"`
	FromState string `json:"from_state,omitempty"`
	ToState   string `json:"to_state"`
	Operation string `json:"operation"`
	AtMillis  int64  `json:"at_millis"`
	RequestID string `json:"request_id,omitempty"`
}

type leaseView struct {
	ID                   string            `json:"id"`
	PodID                string            `json:"pod_id"`
	PodUID               string            `json:"pod_uid,omitempty"`
	PodBoundMillis       int64             `json:"pod_bound_millis,omitempty"`
	CardID               string            `json:"card_id"`
	Node                 string            `json:"node"`
	DeviceID             string            `json:"device_id,omitempty"`
	PartitionID          string            `json:"partition_id,omitempty"`
	ClaimID              string            `json:"claim_id,omitempty"`
	AllocationID         string            `json:"allocation_id,omitempty"`
	ClaimUID             string            `json:"claim_uid,omitempty"`
	Source               string            `json:"source,omitempty"`
	ScheduledStartMillis int64             `json:"scheduled_start_millis,omitempty"`
	ScheduledEndMillis   int64             `json:"scheduled_end_millis,omitempty"`
	HardEndMillis        int64             `json:"hard_end_millis,omitempty"`
	State                string            `json:"state"`
	DurationMillis       int64             `json:"duration_millis,omitempty"`
	StartMillis          int64             `json:"start_millis"`
	ActivationMillis     int64             `json:"activation_millis,omitempty"`
	EndMillis            int64             `json:"end_millis"`
	LastActiveMillis     int64             `json:"last_active_millis"`
	MemoryMiB            int64             `json:"memory_mib"`
	Slices               int               `json:"slices"`
	Tenant               string            `json:"tenant"`
	Sensitive            bool              `json:"sensitive"`
	RequestID            string            `json:"request_id,omitempty"`
	Caller               string            `json:"caller,omitempty"`
	TransitionHistory    []leaseTransition `json:"transition_history,omitempty"`
}

type statusWire struct {
	Epoch         uint64       `json:"epoch"`
	Revision      uint64       `json:"revision"`
	Holder        string       `json:"holder,omitempty"`
	AuditSequence uint64       `json:"audit_sequence,omitempty"`
	Leases        *[]leaseView `json:"leases"`
}

type leaseCounts struct {
	Total    int `json:"total"`
	Live     int `json:"live"`
	Terminal int `json:"terminal"`
	Pending  int `json:"pending"`
	Active   int `json:"active"`
	Released int `json:"released"`
	Expired  int `json:"expired"`
	Failed   int `json:"failed"`
}

type leaseFilters struct {
	State string `json:"state"`
	Card  string `json:"card"`
	Node  string `json:"node"`
}

type leaseListResponse struct {
	Leases  []leaseView  `json:"leases"`
	Total   int          `json:"total"`
	Matched int          `json:"matched"`
	Counts  leaseCounts  `json:"counts"`
	Filters leaseFilters `json:"filters"`
}

type leaseDetailResponse struct {
	Lease leaseView `json:"lease"`
}

type cardView struct {
	ID                      string `json:"id"`
	Node                    string `json:"node"`
	Zone                    string `json:"zone,omitempty"`
	UUID                    string `json:"uuid"`
	PCIAddress              string `json:"pci_address"`
	Form                    string `json:"form"`
	SliceCount              int    `json:"slice_count"`
	UsedSlices              int    `json:"used_slices"`
	MemoryMiB               int64  `json:"memory_mib"`
	DeclaredFreeMiB         int64  `json:"declared_free_mib"`
	MeasuredFreeMiB         int64  `json:"measured_free_mib"`
	MeasuredUsedMiB         int64  `json:"measured_used_mib"`
	MeasuredAtMillis        int64  `json:"measured_at_millis"`
	Stale                   bool   `json:"stale"`
	DeclaredSource          string `json:"declared_source"`
	DeclaredSampledAtMillis int64  `json:"declared_sampled_at_millis"`
	LiveLeases              int    `json:"live_leases"`
	GapMiB                  int64  `json:"gap_mib"`
	FreshnessAgeMillis      *int64 `json:"freshness_age_millis"`
}

type cardsWire struct {
	Cards *[]cardView `json:"cards"`
}

type cardsSummary struct {
	Total       int   `json:"total"`
	Nodes       int   `json:"nodes"`
	Zones       int   `json:"zones"`
	Stale       int   `json:"stale"`
	GapPositive int   `json:"gap_positive"`
	GapTotalMiB int64 `json:"gap_total_mib"`
	LiveLeases  int   `json:"live_leases"`
}

type topologyNode struct {
	Node            string `json:"node"`
	Zone            string `json:"zone,omitempty"`
	Cards           int    `json:"cards"`
	Stale           int    `json:"stale"`
	GapPositive     int    `json:"gap_positive"`
	GapTotalMiB     int64  `json:"gap_total_mib"`
	DeclaredFreeMiB int64  `json:"declared_free_mib"`
	MeasuredFreeMiB int64  `json:"measured_free_mib"`
	LiveLeases      int    `json:"live_leases"`
}

type topologyZone struct {
	Zone            string `json:"zone,omitempty"`
	Nodes           int    `json:"nodes"`
	Cards           int    `json:"cards"`
	Stale           int    `json:"stale"`
	GapPositive     int    `json:"gap_positive"`
	GapTotalMiB     int64  `json:"gap_total_mib"`
	DeclaredFreeMiB int64  `json:"declared_free_mib"`
	MeasuredFreeMiB int64  `json:"measured_free_mib"`
	LiveLeases      int    `json:"live_leases"`
}

type topologyResponse struct {
	Available         bool           `json:"available"`
	State             string         `json:"state,omitempty"`
	Message           string         `json:"message,omitempty"`
	GeneratedAtMillis int64          `json:"generated_at_millis"`
	Nodes             []topologyNode `json:"nodes"`
	Zones             []topologyZone `json:"zones"`
	NodeCount         int            `json:"node_count"`
	ZoneCount         int            `json:"zone_count"`
}

type cardsResponse struct {
	Available         bool          `json:"available"`
	State             string        `json:"state,omitempty"`
	Message           string        `json:"message,omitempty"`
	GeneratedAtMillis int64         `json:"generated_at_millis"`
	Cards             []cardView    `json:"cards"`
	Summary           *cardsSummary `json:"summary,omitempty"`
}

type catalogWire struct {
	Catalog *catalog.Snapshot `json:"catalog"`
}

type catalogFilter struct {
	Node   string `json:"node,omitempty"`
	Zone   string `json:"zone,omitempty"`
	Status string `json:"status,omitempty"`
	Kind   string `json:"kind,omitempty"`
	Limit  int    `json:"limit"`
	Offset int    `json:"offset"`
}

type catalogResponse struct {
	Available          bool                 `json:"available"`
	State              string               `json:"state,omitempty"`
	Message            string               `json:"message,omitempty"`
	GeneratedAtMillis  int64                `json:"generated_at_millis"`
	Filters            catalogFilter        `json:"filters"`
	TotalEntries       int                  `json:"total_entries"`
	MatchedEntries     int                  `json:"matched_entries"`
	Entries            []catalog.Entry      `json:"entries"`
	TotalDifferences   int                  `json:"total_differences"`
	MatchedDifferences int                  `json:"matched_differences"`
	Differences        []catalog.Difference `json:"differences"`
	Summary            *catalog.Summary     `json:"summary,omitempty"`
}

type auditEvent struct {
	Sequence  uint64 `json:"sequence"`
	AtMillis  int64  `json:"at_millis"`
	Kind      string `json:"kind,omitempty"`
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

type eventsWire struct {
	Events *[]auditEvent `json:"events"`
}

type eventsResponse struct {
	Available         bool         `json:"available"`
	State             string       `json:"state,omitempty"`
	Message           string       `json:"message,omitempty"`
	Events            []auditEvent `json:"events"`
	Limit             int          `json:"limit"`
	Offset            int          `json:"offset"`
	HasMore           bool         `json:"has_more"`
	Returned          int          `json:"returned"`
	GeneratedAtMillis int64        `json:"generated_at_millis"`
}

type componentStatus struct {
	Name          string `json:"name"`
	Ready         bool   `json:"ready"`
	StatusCode    int    `json:"status_code"`
	LatencyMillis int64  `json:"latency_millis"`
	Error         string `json:"error"`
}

type componentsResponse struct {
	Components        []componentStatus `json:"components"`
	Total             int               `json:"total"`
	Ready             int               `json:"ready"`
	AllReady          bool              `json:"all_ready"`
	GeneratedAtMillis int64             `json:"generated_at_millis"`
}

type overviewAdmission struct {
	Ready         bool   `json:"ready"`
	StatusCode    int    `json:"status_code"`
	Detail        string `json:"detail,omitempty"`
	Epoch         uint64 `json:"epoch"`
	Revision      uint64 `json:"revision"`
	Holder        string `json:"holder,omitempty"`
	AuditSequence uint64 `json:"audit_sequence,omitempty"`
}

type overviewCards struct {
	Available bool          `json:"available"`
	State     string        `json:"state,omitempty"`
	Message   string        `json:"message,omitempty"`
	Summary   *cardsSummary `json:"summary,omitempty"`
}

type overviewResponse struct {
	GeneratedAtMillis int64             `json:"generated_at_millis"`
	Degraded          bool              `json:"degraded"`
	DegradedReasons   []string          `json:"degraded_reasons"`
	Admission         overviewAdmission `json:"admission"`
	LeaseCounts       leaseCounts       `json:"lease_counts"`
	Cards             overviewCards     `json:"cards"`
}

func (s *Server) serveAPI(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	switch {
	case path == "/api/overview":
		s.handleOverview(w, r)
	case path == "/api/leases":
		s.handleLeases(w, r)
	case strings.HasPrefix(path, "/api/leases/"):
		s.handleLeaseDetail(w, r)
	case path == "/api/cards":
		s.handleCards(w, r)
	case path == "/api/catalog":
		s.handleCatalog(w, r)
	case path == "/api/topology":
		s.handleTopology(w, r)
	case path == "/api/events":
		s.handleEvents(w, r)
	case path == "/api/components":
		s.handleComponents(w, r)
	case path == "/api/operations":
		s.handleOperations(w, r)
	case strings.HasPrefix(path, "/api/operations/"):
		s.handleOperationDetail(w, r)
	case path == "/api/alerts/confirmation":
		s.handleAlertConfirmationPreview(w, r)
	case path == "/api/notify/webhook":
		s.handleNotifyWebhookStatus(w, r)
	default:
		writeJSONError(w, r, http.StatusNotFound, "not_found", "unknown API path")
	}
}

func parseQuery(r *http.Request, allowed ...string) (url.Values, error) {
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return nil, fmt.Errorf("invalid query string")
	}
	permitted := make(map[string]struct{}, len(allowed))
	for _, name := range allowed {
		permitted[name] = struct{}{}
	}
	for name, entries := range values {
		if _, ok := permitted[name]; !ok {
			return nil, fmt.Errorf("unknown query parameter %q", name)
		}
		if len(entries) != 1 {
			return nil, fmt.Errorf("query parameter %q must be specified once", name)
		}
	}
	return values, nil
}

func queryValue(values url.Values, name string) string {
	entries := values[name]
	if len(entries) == 0 {
		return ""
	}
	return entries[0]
}

func validateFilterValue(name, value string) error {
	if len(value) > maxFilterBytes {
		return fmt.Errorf("%s must be at most %d bytes", name, maxFilterBytes)
	}
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("%s contains a control character", name)
		}
	}
	return nil
}

func isTimeoutError(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

func elapsedMillis(start time.Time) int64 {
	elapsed := time.Since(start).Milliseconds()
	if elapsed < 0 {
		return 0
	}
	return elapsed
}

func readUpstreamBody(body io.ReadCloser) ([]byte, error) {
	if body == nil {
		return nil, nil
	}
	defer func() { _ = body.Close() }()
	data, err := io.ReadAll(io.LimitReader(body, maxUpstreamResponseBytes+1))
	if err != nil {
		if isTimeoutError(err) {
			return nil, errUpstreamTimeout
		}
		return nil, errUpstreamUnreachable
	}
	if len(data) > maxUpstreamResponseBytes {
		return nil, errUpstreamResponseTooLarge
	}
	return data, nil
}

func (s *Server) getAdmission(ctx context.Context, endpoint string, query url.Values) (upstreamResponse, error) {
	target := joinEndpoint(s.admissionBase, endpoint)
	if len(query) > 0 {
		target.RawQuery = query.Encode()
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return upstreamResponse{}, errUpstreamUnreachable
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("User-Agent", "gpu-reconcile-panel")
	if s.token != "" {
		request.Header.Set("Authorization", "Bearer "+s.token)
	}
	response, err := s.client.Do(request)
	if err != nil {
		if isTimeoutError(err) {
			return upstreamResponse{}, errUpstreamTimeout
		}
		return upstreamResponse{}, errUpstreamUnreachable
	}
	body, readErr := readUpstreamBody(response.Body)
	if readErr != nil {
		return upstreamResponse{}, readErr
	}
	return upstreamResponse{statusCode: response.StatusCode, status: response.Status, body: body}, nil
}

func (s *Server) safeStatus(response upstreamResponse) string {
	status := s.redact(sanitizeDetail(response.status, 80))
	if status == "" {
		status = fmt.Sprintf("HTTP %d", response.statusCode)
	}
	return status
}

func (s *Server) optionalUnavailable(endpoint string, response upstreamResponse) (string, string, bool) {
	status := s.safeStatus(response)
	switch response.statusCode {
	case http.StatusNotFound:
		return "unavailable", fmt.Sprintf("admission does not expose GET %s (%s); this view is not enabled on the configured admission server", endpoint, status), true
	case http.StatusForbidden:
		return "unavailable", fmt.Sprintf("admission denied GET %s for the panel credential (%s); this view is not enabled. Use a read_only caller with access to %s", endpoint, status, endpoint), true
	default:
		return "", "", false
	}
}

func (s *Server) upstreamFailureFor(endpoint string, response upstreamResponse, err error) upstreamFailure {
	if err != nil {
		switch {
		case errors.Is(err, errUpstreamTimeout):
			return upstreamFailure{status: http.StatusGatewayTimeout, code: "upstream_timeout", message: fmt.Sprintf("admission GET %s timed out", endpoint)}
		case errors.Is(err, errUpstreamResponseTooLarge):
			return upstreamFailure{status: http.StatusBadGateway, code: "upstream_response_too_large", message: fmt.Sprintf("admission GET %s response exceeds %d bytes", endpoint, maxUpstreamResponseBytes)}
		default:
			return upstreamFailure{status: http.StatusBadGateway, code: "upstream_unreachable", message: fmt.Sprintf("admission GET %s failed", endpoint)}
		}
	}
	statusText := s.safeStatus(response)
	if response.statusCode >= 300 && response.statusCode < 400 {
		return upstreamFailure{status: http.StatusBadGateway, code: "upstream_error", message: fmt.Sprintf("admission GET %s returned redirect %s (redirects are not followed)", endpoint, statusText)}
	}
	detail := s.redact(sanitizeDetail(string(response.body), maxDetailBytes))
	switch response.statusCode {
	case http.StatusUnauthorized:
		return upstreamFailure{status: http.StatusBadGateway, code: "upstream_unauthorized", message: fmt.Sprintf("admission rejected the panel credential for GET %s (%s); configure a read_only admission caller token", endpoint, statusText)}
	case http.StatusForbidden:
		return upstreamFailure{status: http.StatusBadGateway, code: "upstream_forbidden", message: fmt.Sprintf("admission denied GET %s for the panel credential (%s); use a read_only caller with access to this view", endpoint, statusText)}
	case http.StatusServiceUnavailable:
		message := fmt.Sprintf("admission GET %s returned %s", endpoint, statusText)
		if detail != "" {
			message += ": " + detail
		}
		return upstreamFailure{status: http.StatusServiceUnavailable, code: "upstream_unavailable", message: message}
	default:
		message := fmt.Sprintf("admission GET %s returned %s", endpoint, statusText)
		if detail != "" {
			message += ": " + detail
		}
		return upstreamFailure{status: http.StatusBadGateway, code: "upstream_error", message: message}
	}
}

func writeUpstreamFailure(w http.ResponseWriter, r *http.Request, failure upstreamFailure) {
	writeJSONError(w, r, failure.status, failure.code, failure.message)
}

func normalizeLeaseView(lease leaseView) leaseView {
	if len(lease.TransitionHistory) > 0 {
		history := append([]leaseTransition(nil), lease.TransitionHistory...)
		sort.SliceStable(history, func(i, j int) bool {
			return history[i].Sequence < history[j].Sequence
		})
		lease.TransitionHistory = history
	}
	return lease
}

func (s *Server) fetchLeases(ctx context.Context) ([]leaseView, *upstreamFailure) {
	response, err := s.getAdmission(ctx, "/status", nil)
	if err != nil {
		failure := s.upstreamFailureFor("/status", response, err)
		return nil, &failure
	}
	if response.statusCode < 200 || response.statusCode >= 300 {
		failure := s.upstreamFailureFor("/status", response, nil)
		return nil, &failure
	}
	var wire statusWire
	if err := json.Unmarshal(response.body, &wire); err != nil || wire.Leases == nil {
		return nil, &upstreamFailure{status: http.StatusBadGateway, code: "upstream_invalid_response", message: "admission GET /status returned an invalid JSON lease view"}
	}
	leases := make([]leaseView, 0, len(*wire.Leases))
	for _, lease := range *wire.Leases {
		leases = append(leases, normalizeLeaseView(lease))
	}
	sort.SliceStable(leases, func(i, j int) bool { return leases[i].ID < leases[j].ID })
	return leases, nil
}

func countLeases(leases []leaseView) leaseCounts {
	counts := leaseCounts{Total: len(leases)}
	for _, lease := range leases {
		switch lease.State {
		case "pending":
			counts.Pending++
		case "active":
			counts.Active++
		case "released":
			counts.Released++
		case "expired":
			counts.Expired++
		case "failed":
			counts.Failed++
		}
	}
	counts.Live = counts.Pending + counts.Active
	counts.Terminal = counts.Total - counts.Live
	return counts
}

func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request) {
	if _, err := parseQuery(r); err != nil {
		writeJSONError(w, r, http.StatusBadRequest, "invalid_query", err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), s.timeout)
	defer cancel()

	type result struct {
		response upstreamResponse
		err      error
	}
	readyCh := make(chan result, 1)
	statusCh := make(chan result, 1)
	cardsCh := make(chan result, 1)
	go func() {
		response, err := s.getAdmission(ctx, "/readyz", nil)
		readyCh <- result{response: response, err: err}
	}()
	go func() {
		response, err := s.getAdmission(ctx, "/status", nil)
		statusCh <- result{response: response, err: err}
	}()
	go func() {
		response, err := s.getAdmission(ctx, "/cards", nil)
		cardsCh <- result{response: response, err: err}
	}()
	ready := <-readyCh
	status := <-statusCh
	cards := <-cardsCh

	if status.err != nil {
		failure := s.upstreamFailureFor("/status", status.response, status.err)
		writeUpstreamFailure(w, r, failure)
		return
	}
	if status.response.statusCode < 200 || status.response.statusCode >= 300 {
		failure := s.upstreamFailureFor("/status", status.response, nil)
		writeUpstreamFailure(w, r, failure)
		return
	}
	var wire statusWire
	if err := json.Unmarshal(status.response.body, &wire); err != nil || wire.Leases == nil {
		writeJSONError(w, r, http.StatusBadGateway, "upstream_invalid_response", "admission GET /status returned an invalid JSON lease view")
		return
	}
	nowMillis := s.nowMillis()
	overview := overviewResponse{
		GeneratedAtMillis: nowMillis,
		DegradedReasons:   make([]string, 0, 3),
		LeaseCounts:       countLeases(*wire.Leases),
		Admission: overviewAdmission{
			Epoch:         wire.Epoch,
			Revision:      wire.Revision,
			Holder:        wire.Holder,
			AuditSequence: wire.AuditSequence,
		},
	}
	if ready.err != nil {
		detail := "readiness probe failed"
		if errors.Is(ready.err, errUpstreamTimeout) {
			detail = "readiness probe timed out"
		}
		overview.Admission.Ready = false
		overview.Admission.Detail = detail
		overview.Degraded = true
		overview.DegradedReasons = append(overview.DegradedReasons, "admission readiness probe failed: "+detail)
	} else if ready.response.statusCode >= 200 && ready.response.statusCode < 300 {
		overview.Admission.Ready = true
		overview.Admission.StatusCode = ready.response.statusCode
	} else {
		overview.Admission.Ready = false
		overview.Admission.StatusCode = ready.response.statusCode
		detail := s.redact(sanitizeDetail(string(ready.response.body), maxDetailBytes))
		if detail == "" {
			detail = s.safeStatus(ready.response)
		}
		overview.Admission.Detail = detail
		overview.Degraded = true
		overview.DegradedReasons = append(overview.DegradedReasons, fmt.Sprintf("admission is not ready (%s): %s", s.safeStatus(ready.response), detail))
	}
	cardsInfo, cardReasons := s.overviewCards(cards.response, cards.err, nowMillis)
	overview.Cards = cardsInfo
	if len(cardReasons) > 0 {
		overview.Degraded = true
		overview.DegradedReasons = append(overview.DegradedReasons, cardReasons...)
	}
	writeJSON(w, r, http.StatusOK, overview)
}

func (s *Server) overviewCards(response upstreamResponse, err error, nowMillis int64) (overviewCards, []string) {
	if err != nil {
		detail := "request failed"
		switch {
		case errors.Is(err, errUpstreamTimeout):
			detail = "request timed out"
		case errors.Is(err, errUpstreamResponseTooLarge):
			detail = "response exceeds size limit"
		}
		message := "admission GET /cards " + detail
		return overviewCards{Available: false, State: "error", Message: message}, []string{message}
	}
	if response.statusCode >= 200 && response.statusCode < 300 {
		var wire cardsWire
		if err := json.Unmarshal(response.body, &wire); err != nil || wire.Cards == nil {
			message := "admission GET /cards returned an invalid JSON card list"
			return overviewCards{Available: false, State: "error", Message: message}, []string{message}
		}
		cards := make([]cardView, 0, len(*wire.Cards))
		for _, raw := range *wire.Cards {
			cards = append(cards, deriveCardView(raw, nowMillis))
		}
		summary := summarizeCards(cards)
		var reasons []string
		if summary.Stale > 0 {
			reasons = append(reasons, fmt.Sprintf("%d of %d cards report stale telemetry", summary.Stale, summary.Total))
		}
		return overviewCards{Available: true, Summary: &summary}, reasons
	}
	if state, message, ok := s.optionalUnavailable("/cards", response); ok {
		return overviewCards{Available: false, State: state, Message: message}, []string{message}
	}
	failure := s.upstreamFailureFor("/cards", response, nil)
	return overviewCards{Available: false, State: "error", Message: failure.message}, []string{failure.message}
}

func deriveCardView(raw cardView, nowMillis int64) cardView {
	view := raw
	view.GapMiB = raw.DeclaredFreeMiB - raw.MeasuredFreeMiB
	if raw.MeasuredAtMillis > 0 {
		age := nowMillis - raw.MeasuredAtMillis
		view.FreshnessAgeMillis = &age
	} else {
		view.FreshnessAgeMillis = nil
	}
	return view
}

func summarizeCards(cards []cardView) cardsSummary {
	summary := cardsSummary{Total: len(cards)}
	nodes := make(map[string]struct{})
	zones := make(map[string]struct{})
	for _, card := range cards {
		if card.Node != "" {
			nodes[card.Node] = struct{}{}
		}
		if card.Zone != "" {
			zones[card.Zone] = struct{}{}
		}
		if card.Stale {
			summary.Stale++
		}
		if card.GapMiB > 0 {
			summary.GapPositive++
		}
		summary.GapTotalMiB += card.GapMiB
		summary.LiveLeases += card.LiveLeases
	}
	summary.Nodes = len(nodes)
	summary.Zones = len(zones)
	return summary
}

func (s *Server) handleLeases(w http.ResponseWriter, r *http.Request) {
	values, err := parseQuery(r, "state", "card", "node")
	if err != nil {
		writeJSONError(w, r, http.StatusBadRequest, "invalid_query", err.Error())
		return
	}
	filters := leaseFilters{
		State: strings.ToLower(strings.TrimSpace(queryValue(values, "state"))),
		Card:  strings.TrimSpace(queryValue(values, "card")),
		Node:  strings.TrimSpace(queryValue(values, "node")),
	}
	if filters.State != "" {
		switch filters.State {
		case "pending", "active", "released", "expired", "failed":
		default:
			writeJSONError(w, r, http.StatusBadRequest, "invalid_state", "state must be one of pending, active, released, expired, or failed")
			return
		}
	}
	if filters.Card != "" {
		if err := validateFilterValue("card", filters.Card); err != nil {
			writeJSONError(w, r, http.StatusBadRequest, "invalid_filter", err.Error())
			return
		}
	}
	if filters.Node != "" {
		if err := validateFilterValue("node", filters.Node); err != nil {
			writeJSONError(w, r, http.StatusBadRequest, "invalid_filter", err.Error())
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), s.timeout)
	defer cancel()
	leases, failure := s.fetchLeases(ctx)
	if failure != nil {
		writeUpstreamFailure(w, r, *failure)
		return
	}
	counts := countLeases(leases)
	matched := make([]leaseView, 0, len(leases))
	for _, lease := range leases {
		if filters.State != "" && lease.State != filters.State {
			continue
		}
		if filters.Card != "" && lease.CardID != filters.Card {
			continue
		}
		if filters.Node != "" && lease.Node != filters.Node {
			continue
		}
		matched = append(matched, lease)
	}
	writeJSON(w, r, http.StatusOK, leaseListResponse{
		Leases:  matched,
		Total:   len(leases),
		Matched: len(matched),
		Counts:  counts,
		Filters: filters,
	})
}

func (s *Server) handleLeaseDetail(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/leases/")
	if id == "" || strings.Contains(id, "/") {
		writeJSONError(w, r, http.StatusNotFound, "not_found", "lease not found")
		return
	}
	if len(id) > maxFilterBytes || strings.TrimSpace(id) != id {
		writeJSONError(w, r, http.StatusBadRequest, "invalid_lease_id", "lease id must be non-empty, trimmed, and at most 256 bytes")
		return
	}
	if err := validateFilterValue("lease id", id); err != nil {
		writeJSONError(w, r, http.StatusBadRequest, "invalid_lease_id", err.Error())
		return
	}
	if _, err := parseQuery(r); err != nil {
		writeJSONError(w, r, http.StatusBadRequest, "invalid_query", err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), s.timeout)
	defer cancel()
	leases, failure := s.fetchLeases(ctx)
	if failure != nil {
		writeUpstreamFailure(w, r, *failure)
		return
	}
	for _, lease := range leases {
		if lease.ID == id {
			writeJSON(w, r, http.StatusOK, leaseDetailResponse{Lease: lease})
			return
		}
	}
	writeJSONError(w, r, http.StatusNotFound, "not_found", fmt.Sprintf("lease %q was not found", id))
}

func (s *Server) handleCards(w http.ResponseWriter, r *http.Request) {
	if _, err := parseQuery(r); err != nil {
		writeJSONError(w, r, http.StatusBadRequest, "invalid_query", err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), s.timeout)
	defer cancel()
	nowMillis := s.nowMillis()
	response, err := s.getAdmission(ctx, "/cards", nil)
	if err != nil {
		writeUpstreamFailure(w, r, s.upstreamFailureFor("/cards", response, err))
		return
	}
	if state, message, ok := s.optionalUnavailable("/cards", response); ok {
		writeJSON(w, r, http.StatusOK, cardsResponse{
			Available:         false,
			State:             state,
			Message:           message,
			GeneratedAtMillis: nowMillis,
		})
		return
	}
	if response.statusCode < 200 || response.statusCode >= 300 {
		writeUpstreamFailure(w, r, s.upstreamFailureFor("/cards", response, nil))
		return
	}
	var wire cardsWire
	if err := json.Unmarshal(response.body, &wire); err != nil || wire.Cards == nil {
		writeJSONError(w, r, http.StatusBadGateway, "upstream_invalid_response", "admission GET /cards returned an invalid JSON card list")
		return
	}
	cards := make([]cardView, 0, len(*wire.Cards))
	for _, raw := range *wire.Cards {
		cards = append(cards, deriveCardView(raw, nowMillis))
	}
	summary := summarizeCards(cards)
	writeJSON(w, r, http.StatusOK, cardsResponse{
		Available:         true,
		GeneratedAtMillis: nowMillis,
		Cards:             cards,
		Summary:           &summary,
	})
}

func (s *Server) handleCatalog(w http.ResponseWriter, r *http.Request) {
	values, err := parseQuery(r, "node", "zone", "status", "kind", "limit", "offset")
	if err != nil {
		writeJSONError(w, r, http.StatusBadRequest, "invalid_query", err.Error())
		return
	}
	filter := catalogFilter{
		Node:   strings.TrimSpace(queryValue(values, "node")),
		Zone:   strings.TrimSpace(queryValue(values, "zone")),
		Status: strings.TrimSpace(queryValue(values, "status")),
		Kind:   strings.TrimSpace(queryValue(values, "kind")),
		Limit:  100,
	}
	if filter.Limit <= 0 {
		filter.Limit = 100
	}
	if filter.Limit > 500 {
		filter.Limit = 500
	}
	if raw := queryValue(values, "limit"); raw != "" {
		parsed, parseErr := strconv.Atoi(raw)
		if parseErr != nil || parsed < 1 || parsed > 500 {
			writeJSONError(w, r, http.StatusBadRequest, "invalid_limit", "limit must be an integer between 1 and 500")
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
	for label, value := range map[string]string{"node": filter.Node, "zone": filter.Zone, "status": filter.Status, "kind": filter.Kind} {
		if len(value) > maxFilterBytes || strings.ContainsAny(value, "\x00\r\n") {
			writeJSONError(w, r, http.StatusBadRequest, "invalid_filter", fmt.Sprintf("%s is invalid", label))
			return
		}
	}
	switch filter.Status {
	case "", catalog.StatusOK, catalog.StatusStale, catalog.StatusMissingDeclared, catalog.StatusMissingMeasured, catalog.StatusConflict:
	default:
		writeJSONError(w, r, http.StatusBadRequest, "invalid_status", "status must be ok, stale, missing_declared, missing_measured, or conflict")
		return
	}
	switch filter.Kind {
	case "", catalog.DifferenceConflictingSample, catalog.DifferenceUUIDMismatch, catalog.DifferencePCIMismatch,
		catalog.DifferenceOwnerMismatch, catalog.DifferenceZoneMismatch, catalog.DifferenceDuplicateUUID,
		catalog.DifferenceDuplicatePCI, catalog.DifferenceStaleDeclared, catalog.DifferenceStaleMeasured,
		catalog.DifferenceMissingDeclared, catalog.DifferenceMissingMeasured,
		catalog.DifferenceMeasuredExceedsLease, catalog.DifferenceLeaseExceedsMeasured, catalog.DifferenceOrphanLease:
	default:
		writeJSONError(w, r, http.StatusBadRequest, "invalid_kind", "kind is not a known catalog difference kind")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), s.timeout)
	defer cancel()
	nowMillis := s.nowMillis()
	response, err := s.getAdmission(ctx, "/catalog", nil)
	if err != nil {
		writeUpstreamFailure(w, r, s.upstreamFailureFor("/catalog", response, err))
		return
	}
	if state, message, ok := s.optionalUnavailable("/catalog", response); ok {
		writeJSON(w, r, http.StatusOK, catalogResponse{
			Available:         false,
			State:             state,
			Message:           message,
			GeneratedAtMillis: nowMillis,
			Filters:           filter,
			Entries:           []catalog.Entry{},
			Differences:       []catalog.Difference{},
		})
		return
	}
	if response.statusCode < 200 || response.statusCode >= 300 {
		writeUpstreamFailure(w, r, s.upstreamFailureFor("/catalog", response, nil))
		return
	}
	var wire catalogWire
	if err := json.Unmarshal(response.body, &wire); err != nil || wire.Catalog == nil {
		writeJSONError(w, r, http.StatusBadGateway, "upstream_invalid_response", "admission GET /catalog returned an invalid JSON catalog snapshot")
		return
	}
	snapshot := *wire.Catalog
	entries := snapshot.Entries
	if entries == nil {
		entries = []catalog.Entry{}
	}
	differences := snapshot.Differences
	if differences == nil {
		differences = []catalog.Difference{}
	}
	generatedAt := snapshot.GeneratedAtMillis
	if generatedAt <= 0 {
		generatedAt = nowMillis
	}
	matchedEntries := make([]catalog.Entry, 0, len(entries))
	for _, entry := range entries {
		if filter.Node != "" && entry.Node != filter.Node {
			continue
		}
		if filter.Zone != "" && entry.Zone != filter.Zone {
			continue
		}
		if filter.Status != "" && entry.Status != filter.Status {
			continue
		}
		matchedEntries = append(matchedEntries, entry)
	}
	allowedCards := make(map[string]struct{}, len(matchedEntries))
	for _, entry := range matchedEntries {
		allowedCards[entry.Cluster+"\x00"+entry.Node+"\x00"+entry.CardID] = struct{}{}
	}
	matchedDifferences := make([]catalog.Difference, 0, len(differences))
	for _, difference := range differences {
		if filter.Node != "" && difference.Node != filter.Node {
			continue
		}
		if filter.Zone != "" {
			if difference.CardID == "" {
				continue
			}
			if _, present := allowedCards[difference.Cluster+"\x00"+difference.Node+"\x00"+difference.CardID]; !present {
				continue
			}
		}
		if filter.Kind != "" && difference.Kind != filter.Kind {
			continue
		}
		matchedDifferences = append(matchedDifferences, difference)
	}
	offset := filter.Offset
	if offset > len(matchedEntries) {
		offset = len(matchedEntries)
	}
	end := offset + filter.Limit
	if end > len(matchedEntries) {
		end = len(matchedEntries)
	}
	pagedEntries := append([]catalog.Entry{}, matchedEntries[offset:end]...)
	summary := snapshot.Summary
	writeJSON(w, r, http.StatusOK, catalogResponse{
		Available:          true,
		GeneratedAtMillis:  generatedAt,
		Filters:            filter,
		TotalEntries:       len(entries),
		MatchedEntries:     len(matchedEntries),
		Entries:            pagedEntries,
		TotalDifferences:   len(differences),
		MatchedDifferences: len(matchedDifferences),
		Differences:        matchedDifferences,
		Summary:            &summary,
	})
}

func (s *Server) handleTopology(w http.ResponseWriter, r *http.Request) {
	if _, err := parseQuery(r); err != nil {
		writeJSONError(w, r, http.StatusBadRequest, "invalid_query", err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), s.timeout)
	defer cancel()
	nowMillis := s.nowMillis()
	response, err := s.getAdmission(ctx, "/cards", nil)
	if err != nil {
		writeUpstreamFailure(w, r, s.upstreamFailureFor("/cards", response, err))
		return
	}
	if state, message, ok := s.optionalUnavailable("/cards", response); ok {
		writeJSON(w, r, http.StatusOK, topologyResponse{
			Available: false, State: state, Message: message, GeneratedAtMillis: nowMillis,
		})
		return
	}
	if response.statusCode < 200 || response.statusCode >= 300 {
		writeUpstreamFailure(w, r, s.upstreamFailureFor("/cards", response, nil))
		return
	}
	var wire cardsWire
	if err := json.Unmarshal(response.body, &wire); err != nil || wire.Cards == nil {
		writeJSONError(w, r, http.StatusBadGateway, "upstream_invalid_response", "admission GET /cards returned an invalid JSON card list")
		return
	}
	nodes := make(map[string]*topologyNode)
	zones := make(map[string]*topologyZone)
	for _, raw := range *wire.Cards {
		card := deriveCardView(raw, nowMillis)
		node := nodes[card.Node]
		if node == nil {
			node = &topologyNode{Node: card.Node, Zone: card.Zone}
			nodes[card.Node] = node
		} else if node.Zone == "" && card.Zone != "" {
			node.Zone = card.Zone
		}
		node.Cards++
		if card.Stale {
			node.Stale++
		}
		if card.GapMiB > 0 {
			node.GapPositive++
		}
		node.GapTotalMiB += card.GapMiB
		node.DeclaredFreeMiB += card.DeclaredFreeMiB
		node.MeasuredFreeMiB += card.MeasuredFreeMiB
		node.LiveLeases += card.LiveLeases

		zone := zones[card.Zone]
		if zone == nil {
			zone = &topologyZone{Zone: card.Zone}
			zones[card.Zone] = zone
		}
		zone.Cards++
		if card.Stale {
			zone.Stale++
		}
		if card.GapMiB > 0 {
			zone.GapPositive++
		}
		zone.GapTotalMiB += card.GapMiB
		zone.DeclaredFreeMiB += card.DeclaredFreeMiB
		zone.MeasuredFreeMiB += card.MeasuredFreeMiB
		zone.LiveLeases += card.LiveLeases
	}
	nodeNames := make([]string, 0, len(nodes))
	for name := range nodes {
		nodeNames = append(nodeNames, name)
	}
	sort.Strings(nodeNames)
	nodeList := make([]topologyNode, 0, len(nodeNames))
	for _, name := range nodeNames {
		nodeList = append(nodeList, *nodes[name])
	}
	zoneNames := make([]string, 0, len(zones))
	for zone := range zones {
		zoneNames = append(zoneNames, zone)
	}
	sort.Strings(zoneNames)
	zoneList := make([]topologyZone, 0, len(zoneNames))
	for _, zoneName := range zoneNames {
		zone := *zones[zoneName]
		zone.Nodes = 0
		for _, node := range nodeList {
			if node.Zone == zoneName {
				zone.Nodes++
			}
		}
		zoneList = append(zoneList, zone)
	}
	writeJSON(w, r, http.StatusOK, topologyResponse{
		Available: true, GeneratedAtMillis: nowMillis,
		Nodes: nodeList, Zones: zoneList,
		NodeCount: len(nodeList), ZoneCount: len(zoneList),
	})
}

func sortEventsNewestFirst(events []auditEvent) {
	sort.SliceStable(events, func(i, j int) bool {
		if events[i].Sequence != events[j].Sequence {
			return events[i].Sequence > events[j].Sequence
		}
		if events[i].AtMillis != events[j].AtMillis {
			return events[i].AtMillis > events[j].AtMillis
		}
		return false
	})
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	values, err := parseQuery(r, "limit", "offset")
	if err != nil {
		writeJSONError(w, r, http.StatusBadRequest, "invalid_query", err.Error())
		return
	}
	limit := defaultEventsLimit
	if raw := queryValue(values, "limit"); raw != "" {
		parsed, parseErr := strconv.Atoi(raw)
		if parseErr != nil || parsed < 1 || parsed > maxEventsPageSize {
			writeJSONError(w, r, http.StatusBadRequest, "invalid_limit", fmt.Sprintf("limit must be an integer between 1 and %d", maxEventsPageSize))
			return
		}
		limit = parsed
	}
	offset := 0
	if raw := queryValue(values, "offset"); raw != "" {
		parsed, parseErr := strconv.Atoi(raw)
		if parseErr != nil || parsed < 0 {
			writeJSONError(w, r, http.StatusBadRequest, "invalid_offset", "offset must be a non-negative integer")
			return
		}
		offset = parsed
	}
	if offset+limit > maxEventsFetch {
		writeJSONError(w, r, http.StatusBadRequest, "invalid_page", fmt.Sprintf("offset + limit must be at most %d", maxEventsFetch))
		return
	}
	fetchLimit := offset + limit + 1
	if fetchLimit > maxEventsFetch {
		fetchLimit = maxEventsFetch
	}
	ctx, cancel := context.WithTimeout(r.Context(), s.timeout)
	defer cancel()
	nowMillis := s.nowMillis()
	response, err := s.getAdmission(ctx, "/events", url.Values{"limit": {strconv.Itoa(fetchLimit)}})
	if err != nil {
		writeUpstreamFailure(w, r, s.upstreamFailureFor("/events", response, err))
		return
	}
	if state, message, ok := s.optionalUnavailable("/events", response); ok {
		writeJSON(w, r, http.StatusOK, eventsResponse{
			Available:         false,
			State:             state,
			Message:           message,
			Limit:             limit,
			Offset:            offset,
			GeneratedAtMillis: nowMillis,
		})
		return
	}
	if response.statusCode < 200 || response.statusCode >= 300 {
		writeUpstreamFailure(w, r, s.upstreamFailureFor("/events", response, nil))
		return
	}
	var wire eventsWire
	if err := json.Unmarshal(response.body, &wire); err != nil || wire.Events == nil {
		writeJSONError(w, r, http.StatusBadGateway, "upstream_invalid_response", "admission GET /events returned an invalid JSON event list")
		return
	}
	events := append([]auditEvent(nil), (*wire.Events)...)
	sortEventsNewestFirst(events)
	hasMore := len(events) > offset+limit && offset+limit < maxEventsFetch
	page := make([]auditEvent, 0, limit)
	if offset < len(events) {
		end := offset + limit
		if end > len(events) {
			end = len(events)
		}
		page = append(page, events[offset:end]...)
	}
	writeJSON(w, r, http.StatusOK, eventsResponse{
		Available:         true,
		Events:            page,
		Limit:             limit,
		Offset:            offset,
		HasMore:           hasMore,
		Returned:          len(page),
		GeneratedAtMillis: nowMillis,
	})
}

func (s *Server) handleComponents(w http.ResponseWriter, r *http.Request) {
	if _, err := parseQuery(r); err != nil {
		writeJSONError(w, r, http.StatusBadRequest, "invalid_query", err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), s.timeout)
	defer cancel()
	results := make([]componentStatus, len(s.components))
	var wait sync.WaitGroup
	for index, target := range s.components {
		wait.Add(1)
		go func(index int, target componentTarget) {
			defer wait.Done()
			results[index] = s.probeComponent(ctx, target)
		}(index, target)
	}
	wait.Wait()
	readyCount := 0
	redactErrors := requestIdentity(r).redactComponentError()
	for index := range results {
		if results[index].Ready {
			readyCount++
		}
		if redactErrors {
			results[index].Error = ""
		}
	}
	writeJSON(w, r, http.StatusOK, componentsResponse{
		Components:        results,
		Total:             len(results),
		Ready:             readyCount,
		AllReady:          readyCount == len(results),
		GeneratedAtMillis: s.nowMillis(),
	})
}

func (s *Server) probeComponent(ctx context.Context, target componentTarget) componentStatus {
	status := componentStatus{Name: target.name}
	start := time.Now()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target.readyURL.String(), nil)
	if err != nil {
		status.Error = "request failed"
		return status
	}
	request.Header.Set("Accept", "application/json, text/plain, */*")
	request.Header.Set("User-Agent", "gpu-reconcile-panel")
	response, err := s.client.Do(request)
	if err != nil {
		status.LatencyMillis = elapsedMillis(start)
		if isTimeoutError(err) {
			status.Error = fmt.Sprintf("timed out after %s", s.timeout)
		} else {
			status.Error = "request failed"
		}
		return status
	}
	var body []byte
	if response.Body != nil {
		body, _ = io.ReadAll(io.LimitReader(response.Body, maxComponentBody))
		_ = response.Body.Close()
	}
	status.StatusCode = response.StatusCode
	status.LatencyMillis = elapsedMillis(start)
	if response.StatusCode >= 200 && response.StatusCode < 300 {
		status.Ready = true
		return status
	}
	detail := s.redact(sanitizeDetail(string(body), maxDetailBytes))
	statusText := s.redact(sanitizeDetail(response.Status, 80))
	if statusText == "" {
		statusText = fmt.Sprintf("HTTP %d", response.StatusCode)
	}
	if detail != "" {
		status.Error = statusText + ": " + detail
	} else {
		status.Error = statusText
	}
	return status
}
