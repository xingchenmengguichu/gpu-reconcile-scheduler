package panel

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestOverviewReadyWithLeasesAndCards(t *testing.T) {
	admission := newFakeAdmission(t, standardHandlers(testBearer))
	server := newTestServer(t, admission.server.URL)
	rec := serve(server.Handler(), http.MethodGet, "/api/overview")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/overview = %d %s", rec.Code, rec.Body.String())
	}
	got := decodeBody[overviewResponse](t, rec)
	if !got.Admission.Ready || got.Admission.StatusCode != http.StatusOK {
		t.Fatalf("admission = %+v, want ready 200", got.Admission)
	}
	if got.Admission.Epoch != 4 || got.Admission.Revision != 9 || got.Admission.Holder != "node-a" || got.Admission.AuditSequence != 12 {
		t.Fatalf("admission metadata = %+v", got.Admission)
	}
	wantCounts := leaseCounts{Total: 3, Live: 2, Terminal: 1, Pending: 1, Active: 1, Released: 1}
	if got.LeaseCounts != wantCounts {
		t.Fatalf("lease counts = %+v, want %+v", got.LeaseCounts, wantCounts)
	}
	if !got.Degraded || len(got.DegradedReasons) != 1 || !strings.Contains(got.DegradedReasons[0], "stale telemetry") {
		t.Fatalf("degraded = %v, reasons = %v; want stale card degradation", got.Degraded, got.DegradedReasons)
	}
	if got.GeneratedAtMillis != testNowMS {
		t.Fatalf("generated_at_millis = %d, want %d", got.GeneratedAtMillis, testNowMS)
	}
	if !got.Cards.Available || got.Cards.Summary == nil {
		t.Fatalf("cards = %+v, want available summary", got.Cards)
	}
	wantSummary := cardsSummary{Total: 2, Nodes: 1, Zones: 1, Stale: 1, GapPositive: 1, GapTotalMiB: 2048, LiveLeases: 1}
	if *got.Cards.Summary != wantSummary {
		t.Fatalf("card summary = %+v, want %+v", *got.Cards.Summary, wantSummary)
	}
	requests := admission.recorded()
	if len(requests) != 3 {
		t.Fatalf("admission requests = %+v, want readyz, status, cards", requests)
	}
	seen := map[string]bool{}
	for _, request := range requests {
		if request.method != http.MethodGet {
			t.Errorf("upstream method = %s, want GET", request.method)
		}
		if request.auth != "Bearer "+testBearer {
			t.Errorf("upstream %s auth = %q, want panel bearer", request.path, request.auth)
		}
		seen[request.path] = true
	}
	for _, path := range []string{"/readyz", "/status", "/cards"} {
		if !seen[path] {
			t.Errorf("missing upstream request %s", path)
		}
	}
}

func TestOverviewNotReadyAndOptionalCardsDegraded(t *testing.T) {
	cases := []struct {
		name           string
		readyzCode     int
		readyzBody     string
		cardsCode      int
		cardState      string
		wantCardReason string
	}{
		{name: "not ready stale telemetry", readyzCode: http.StatusServiceUnavailable, readyzBody: "telemetry snapshot is stale", cardsCode: http.StatusNotFound, cardState: "unavailable", wantCardReason: "404"},
		{name: "cards forbidden", readyzCode: http.StatusOK, cardsCode: http.StatusForbidden, cardState: "unavailable", wantCardReason: "403"},
		{name: "cards server error", readyzCode: http.StatusOK, cardsCode: http.StatusInternalServerError, cardState: "error", wantCardReason: "500"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			handlers := standardHandlers(testBearer)
			handlers["/readyz"] = func(w http.ResponseWriter, r *http.Request) {
				if tc.readyzBody != "" {
					http.Error(w, tc.readyzBody, tc.readyzCode)
					return
				}
				w.WriteHeader(tc.readyzCode)
			}
			handlers["/cards"] = requireBearer(testBearer, func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, "cards message", tc.cardsCode)
			})
			admission := newFakeAdmission(t, handlers)
			server := newTestServer(t, admission.server.URL)
			rec := serve(server.Handler(), http.MethodGet, "/api/overview")
			if rec.Code != http.StatusOK {
				t.Fatalf("GET /api/overview = %d %s", rec.Code, rec.Body.String())
			}
			got := decodeBody[overviewResponse](t, rec)
			if tc.readyzCode != http.StatusOK {
				if got.Admission.Ready || got.Admission.StatusCode != tc.readyzCode || !strings.Contains(got.Admission.Detail, tc.readyzBody) {
					t.Fatalf("admission = %+v, want not ready with detail", got.Admission)
				}
			}
			if !got.Degraded || len(got.DegradedReasons) == 0 {
				t.Fatalf("degraded = false, cards = %+v", got.Cards)
			}
			if got.Cards.Available || got.Cards.State != tc.cardState || got.Cards.Summary != nil {
				t.Fatalf("cards = %+v, want %s unavailable/error without summary", got.Cards, tc.cardState)
			}
			if !strings.Contains(got.Cards.Message, tc.wantCardReason) {
				t.Fatalf("cards message = %q, want %q", got.Cards.Message, tc.wantCardReason)
			}
			if tc.readyzCode != http.StatusOK && !strings.Contains(got.Admission.Detail, "stale") {
				t.Fatalf("admission detail = %q, want stale telemetry detail", got.Admission.Detail)
			}
			if got.LeaseCounts.Total != 3 {
				t.Fatalf("lease total = %d, want 3 even when cards degrade", got.LeaseCounts.Total)
			}
			if strings.Contains(rec.Body.String(), testBearer) {
				t.Fatal("overview response leaked token")
			}
		})
	}
}

func TestOverviewRedactsReadyzDetail(t *testing.T) {
	handlers := standardHandlers(testBearer)
	handlers["/readyz"] = func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "bad credential "+testBearer, http.StatusServiceUnavailable)
	}
	admission := newFakeAdmission(t, handlers)
	server := newTestServer(t, admission.server.URL)
	rec := serve(server.Handler(), http.MethodGet, "/api/overview")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/overview = %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), testBearer) {
		t.Fatal("readyz detail leaked token")
	}
	if !strings.Contains(rec.Body.String(), "[redacted]") {
		t.Fatalf("readyz detail not redacted: %s", rec.Body.String())
	}
}

func TestOverviewStatusFailures(t *testing.T) {
	cases := []struct {
		name       string
		timeout    time.Duration
		handler    http.HandlerFunc
		wantStatus int
		wantCode   string
		wantParts  []string
		forbid     string
	}{
		{
			name: "unauthorized",
			handler: func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, "credential rejected "+testBearer, http.StatusUnauthorized)
			},
			wantStatus: http.StatusBadGateway,
			wantCode:   "upstream_unauthorized",
			wantParts:  []string{"401", "read_only"},
			forbid:     testBearer,
		},
		{
			name: "forbidden",
			handler: func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, "forbidden", http.StatusForbidden)
			},
			wantStatus: http.StatusBadGateway,
			wantCode:   "upstream_forbidden",
			wantParts:  []string{"403", "denied"},
		},
		{
			name: "service unavailable",
			handler: func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, "journal unavailable "+testBearer, http.StatusServiceUnavailable)
			},
			wantStatus: http.StatusServiceUnavailable,
			wantCode:   "upstream_unavailable",
			wantParts:  []string{"503", "journal unavailable", "[redacted]"},
			forbid:     testBearer,
		},
		{
			name: "server error",
			handler: func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, "boom", http.StatusInternalServerError)
			},
			wantStatus: http.StatusBadGateway,
			wantCode:   "upstream_error",
			wantParts:  []string{"500", "boom"},
		},
		{
			name:       "invalid json",
			handler:    jsonHandler(`{"leases":`),
			wantStatus: http.StatusBadGateway,
			wantCode:   "upstream_invalid_response",
			wantParts:  []string{"invalid JSON"},
		},
		{
			name:       "missing leases",
			handler:    jsonHandler(`{}`),
			wantStatus: http.StatusBadGateway,
			wantCode:   "upstream_invalid_response",
			wantParts:  []string{"invalid JSON"},
		},
		{
			name:       "null leases",
			handler:    jsonHandler(`{"leases":null}`),
			wantStatus: http.StatusBadGateway,
			wantCode:   "upstream_invalid_response",
			wantParts:  []string{"invalid JSON"},
		},
		{
			name:    "timeout",
			timeout: 30 * time.Millisecond,
			handler: func(w http.ResponseWriter, r *http.Request) {
				select {
				case <-r.Context().Done():
				case <-time.After(300 * time.Millisecond):
				}
			},
			wantStatus: http.StatusGatewayTimeout,
			wantCode:   "upstream_timeout",
			wantParts:  []string{"timed out"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			handlers := standardHandlers(testBearer)
			handlers["/status"] = requireBearer(testBearer, tc.handler)
			admission := newFakeAdmission(t, handlers)
			timeout := 2 * time.Second
			if tc.timeout > 0 {
				timeout = tc.timeout
			}
			server := newTestServer(t, admission.server.URL, func(cfg *Config) { cfg.Timeout = timeout })
			rec := serve(server.Handler(), http.MethodGet, "/api/overview")
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d; body = %s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			decoded := decodeBody[errorResponse](t, rec)
			if decoded.Error != tc.wantCode {
				t.Fatalf("error code = %q, want %q", decoded.Error, tc.wantCode)
			}
			for _, part := range tc.wantParts {
				if !strings.Contains(decoded.Message, part) {
					t.Errorf("message %q is missing %q", decoded.Message, part)
				}
			}
			if tc.forbid != "" && strings.Contains(rec.Body.String(), tc.forbid) {
				t.Fatalf("response leaked %q: %s", tc.forbid, rec.Body.String())
			}
		})
	}

	admission := newFakeAdmission(t, standardHandlers(testBearer))
	server := newTestServer(t, admission.server.URL)
	rec := serve(server.Handler(), http.MethodGet, "/api/overview?debug=1")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown query status = %d, want 400", rec.Code)
	}
	if decoded := decodeBody[errorResponse](t, rec); decoded.Error != "invalid_query" {
		t.Fatalf("unknown query error = %q", decoded.Error)
	}
}

func TestLeasesFiltersAndDetail(t *testing.T) {
	admission := newFakeAdmission(t, standardHandlers(testBearer))
	server := newTestServer(t, admission.server.URL)
	handler := server.Handler()

	rec := serve(handler, http.MethodGet, "/api/leases")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/leases = %d %s", rec.Code, rec.Body.String())
	}
	got := decodeBody[leaseListResponse](t, rec)
	if got.Total != 3 || got.Matched != 3 || len(got.Leases) != 3 {
		t.Fatalf("lease list = %+v", got)
	}
	if got.Leases[0].ID != "lease-a" || got.Leases[1].ID != "lease-b" || got.Leases[2].ID != "lease-c" {
		t.Fatalf("lease order = %s, %s, %s", got.Leases[0].ID, got.Leases[1].ID, got.Leases[2].ID)
	}
	if len(got.Leases[1].TransitionHistory) != 2 {
		t.Fatalf("lease-b history = %+v", got.Leases[1].TransitionHistory)
	}
	if got.Leases[1].TransitionHistory[0].Sequence != 1 || got.Leases[1].TransitionHistory[1].Sequence != 2 {
		t.Fatalf("lease-b history not ordered by sequence: %+v", got.Leases[1].TransitionHistory)
	}
	if got.Leases[1].TransitionHistory[0].RequestID != "req-reserve" || got.Leases[1].TransitionHistory[1].RequestID != "req-activate" {
		t.Fatalf("lease-b history request ids = %+v", got.Leases[1].TransitionHistory)
	}
	if got.Counts != (leaseCounts{Total: 3, Live: 2, Terminal: 1, Pending: 1, Active: 1, Released: 1}) {
		t.Fatalf("lease counts = %+v", got.Counts)
	}

	filterCases := []struct {
		name      string
		query     url.Values
		wantIDs   []string
		wantState string
	}{
		{name: "state", query: url.Values{"state": {"active"}}, wantIDs: []string{"lease-b"}, wantState: "active"},
		{name: "state uppercase", query: url.Values{"state": {"ACTIVE"}}, wantIDs: []string{"lease-b"}, wantState: "active"},
		{name: "card", query: url.Values{"card": {"node-a/card-c"}}, wantIDs: []string{"lease-c"}},
		{name: "node and state", query: url.Values{"node": {"node-b"}, "state": {"released"}}, wantIDs: []string{"lease-a"}, wantState: "released"},
		{name: "no match", query: url.Values{"state": {"pending"}, "node": {"node-b"}}, wantIDs: nil, wantState: "pending"},
	}
	for _, tc := range filterCases {
		t.Run(tc.name, func(t *testing.T) {
			rec := serve(handler, http.MethodGet, "/api/leases?"+tc.query.Encode())
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
			}
			list := decodeBody[leaseListResponse](t, rec)
			if list.Matched != len(tc.wantIDs) || len(list.Leases) != len(tc.wantIDs) {
				t.Fatalf("matched = %d leases = %d, want %d", list.Matched, len(list.Leases), len(tc.wantIDs))
			}
			for index, id := range tc.wantIDs {
				if list.Leases[index].ID != id {
					t.Errorf("lease[%d] = %q, want %q", index, list.Leases[index].ID, id)
				}
			}
			if tc.wantState != "" && list.Filters.State != tc.wantState {
				t.Errorf("filters.state = %q, want %q", list.Filters.State, tc.wantState)
			}
			if len(tc.wantIDs) == 0 && !strings.Contains(rec.Body.String(), `"leases":[]`) {
				t.Errorf("empty filter result is not an empty array: %s", rec.Body.String())
			}
		})
	}

	invalidQueries := []struct {
		query   string
		wantErr string
	}{
		{"state=unknown", "invalid_state"},
		{"unknown=1", "invalid_query"},
		{"state=active&state=pending", "invalid_query"},
		{"card=%00bad", "invalid_filter"},
		{"card=" + url.QueryEscape(strings.Repeat("x", maxFilterBytes+1)), "invalid_filter"},
	}
	for _, tc := range invalidQueries {
		rec := serve(handler, http.MethodGet, "/api/leases?"+tc.query)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("query %q status = %d, want 400", tc.query, rec.Code)
			continue
		}
		if decoded := decodeBody[errorResponse](t, rec); decoded.Error != tc.wantErr {
			t.Errorf("query %q error = %q, want %q", tc.query, decoded.Error, tc.wantErr)
		}
	}

	detailRec := serve(handler, http.MethodGet, "/api/leases/lease-b")
	if detailRec.Code != http.StatusOK {
		t.Fatalf("GET detail = %d %s", detailRec.Code, detailRec.Body.String())
	}
	detail := decodeBody[leaseDetailResponse](t, detailRec)
	if detail.Lease.ID != "lease-b" || detail.Lease.PodID != "pod-b" || len(detail.Lease.TransitionHistory) != 2 {
		t.Fatalf("detail = %+v", detail.Lease)
	}
	if detail.Lease.TransitionHistory[0].Sequence != 1 {
		t.Fatalf("detail history order = %+v", detail.Lease.TransitionHistory)
	}

	for _, tc := range []struct {
		path       string
		wantStatus int
		wantErr    string
	}{
		{"/api/leases/missing", http.StatusNotFound, "not_found"},
		{"/api/leases/lease%2Fb", http.StatusNotFound, "not_found"},
		{"/api/leases/", http.StatusNotFound, "not_found"},
		{"/api/leases/%20lease-b", http.StatusBadRequest, "invalid_lease_id"},
		{"/api/leases/" + strings.Repeat("x", maxFilterBytes+1), http.StatusBadRequest, "invalid_lease_id"},
		{"/api/leases/lease-b?extra=1", http.StatusBadRequest, "invalid_query"},
	} {
		rec := serve(handler, http.MethodGet, tc.path)
		if rec.Code != tc.wantStatus {
			t.Errorf("GET %s status = %d, want %d", tc.path, rec.Code, tc.wantStatus)
			continue
		}
		if decoded := decodeBody[errorResponse](t, rec); decoded.Error != tc.wantErr {
			t.Errorf("GET %s error = %q, want %q", tc.path, decoded.Error, tc.wantErr)
		}
	}
}

func TestLeasesUpstreamErrors(t *testing.T) {
	cases := []struct {
		name       string
		statusCode int
		body       string
		wantStatus int
		wantCode   string
	}{
		{"unauthorized", http.StatusUnauthorized, "bad " + testBearer, http.StatusBadGateway, "upstream_unauthorized"},
		{"forbidden", http.StatusForbidden, "no access", http.StatusBadGateway, "upstream_forbidden"},
		{"unavailable", http.StatusServiceUnavailable, "busy " + testBearer, http.StatusServiceUnavailable, "upstream_unavailable"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			handlers := standardHandlers(testBearer)
			handlers["/status"] = requireBearer(testBearer, func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, tc.body, tc.statusCode)
			})
			admission := newFakeAdmission(t, handlers)
			server := newTestServer(t, admission.server.URL)
			for _, path := range []string{"/api/leases", "/api/leases/lease-b"} {
				rec := serve(server.Handler(), http.MethodGet, path)
				if rec.Code != tc.wantStatus {
					t.Fatalf("GET %s status = %d, want %d", path, rec.Code, tc.wantStatus)
				}
				decoded := decodeBody[errorResponse](t, rec)
				if decoded.Error != tc.wantCode {
					t.Fatalf("GET %s code = %q, want %q", path, decoded.Error, tc.wantCode)
				}
				if strings.Contains(rec.Body.String(), testBearer) {
					t.Fatalf("GET %s leaked token", path)
				}
			}
		})
	}
}

func TestCardsComputationAndDegradedStates(t *testing.T) {
	admission := newFakeAdmission(t, standardHandlers(testBearer))
	server := newTestServer(t, admission.server.URL)
	rec := serve(server.Handler(), http.MethodGet, "/api/cards")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/cards = %d %s", rec.Code, rec.Body.String())
	}
	got := decodeBody[cardsResponse](t, rec)
	if !got.Available || got.State != "" || got.Message != "" {
		t.Fatalf("cards envelope = %+v", got)
	}
	if len(got.Cards) != 2 || got.Summary == nil {
		t.Fatalf("cards = %+v", got)
	}
	first := got.Cards[0]
	if first.ID != "node-a/card-a" || first.Node != "node-a" || first.Zone != "zone-a" || first.UUID != "GPU-AAAA" || first.PCIAddress != "0000:01:00.0" ||
		first.Form != "timeslice" || first.SliceCount != 4 || first.UsedSlices != 1 || first.MemoryMiB != 8192 ||
		first.DeclaredFreeMiB != 6144 || first.MeasuredFreeMiB != 4096 || first.MeasuredUsedMiB != 4096 ||
		first.MeasuredAtMillis != 999000 || first.Stale || first.DeclaredSource != "static-capacity" ||
		first.DeclaredSampledAtMillis != 998000 || first.LiveLeases != 1 || first.GapMiB != 2048 {
		t.Fatalf("card[0] = %+v", first)
	}
	if first.FreshnessAgeMillis == nil || *first.FreshnessAgeMillis != 1000 {
		t.Fatalf("card[0] freshness age = %v, want 1000", first.FreshnessAgeMillis)
	}
	second := got.Cards[1]
	if !second.Stale || second.GapMiB != 0 || second.FreshnessAgeMillis == nil || *second.FreshnessAgeMillis != 100000 {
		t.Fatalf("card[1] = %+v", second)
	}
	wantSummary := cardsSummary{Total: 2, Nodes: 1, Zones: 1, Stale: 1, GapPositive: 1, GapTotalMiB: 2048, LiveLeases: 1}
	if *got.Summary != wantSummary {
		t.Fatalf("summary = %+v, want %+v", *got.Summary, wantSummary)
	}

	t.Run("negative gap and unknown freshness", func(t *testing.T) {
		handlers := standardHandlers(testBearer)
		handlers["/cards"] = requireBearer(testBearer, jsonHandler(`{"cards":[{"id":"c","node":"n","declared_free_mib":1000,"measured_free_mib":2000,"measured_at_millis":0}]}`))
		admission := newFakeAdmission(t, handlers)
		server := newTestServer(t, admission.server.URL)
		rec := serve(server.Handler(), http.MethodGet, "/api/cards")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), `"freshness_age_millis":null`) {
			t.Fatalf("unknown freshness not null: %s", rec.Body.String())
		}
		body := decodeBody[cardsResponse](t, rec)
		if body.Cards[0].GapMiB != -1000 || body.Cards[0].FreshnessAgeMillis != nil {
			t.Fatalf("card = %+v", body.Cards[0])
		}
		if body.Summary.GapPositive != 0 || body.Summary.GapTotalMiB != -1000 {
			t.Fatalf("summary = %+v", body.Summary)
		}
	})

	t.Run("empty cards", func(t *testing.T) {
		handlers := standardHandlers(testBearer)
		handlers["/cards"] = requireBearer(testBearer, jsonHandler(`{"cards":[]}`))
		admission := newFakeAdmission(t, handlers)
		server := newTestServer(t, admission.server.URL)
		rec := serve(server.Handler(), http.MethodGet, "/api/cards")
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"cards":[]`) {
			t.Fatalf("empty cards = %d %s", rec.Code, rec.Body.String())
		}
		body := decodeBody[cardsResponse](t, rec)
		if !body.Available || body.Cards == nil || len(body.Cards) != 0 || body.Summary == nil || body.Summary.Total != 0 {
			t.Fatalf("empty cards decoded = %+v", body)
		}
	})

	for _, tc := range []struct {
		name       string
		statusCode int
		wantStatus int
		wantCode   string
		wantState  string
	}{
		{"not found", http.StatusNotFound, http.StatusOK, "", "unavailable"},
		{"forbidden", http.StatusForbidden, http.StatusOK, "", "unavailable"},
		{"unavailable", http.StatusServiceUnavailable, http.StatusServiceUnavailable, "upstream_unavailable", ""},
		{"unauthorized", http.StatusUnauthorized, http.StatusBadGateway, "upstream_unauthorized", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handlers := standardHandlers(testBearer)
			handlers["/cards"] = requireBearer(testBearer, func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, "cards error "+testBearer, tc.statusCode)
			})
			admission := newFakeAdmission(t, handlers)
			server := newTestServer(t, admission.server.URL)
			rec := serve(server.Handler(), http.MethodGet, "/api/cards")
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tc.wantStatus)
			}
			if strings.Contains(rec.Body.String(), testBearer) {
				t.Fatal("cards response leaked token")
			}
			if tc.wantState != "" {
				body := decodeBody[cardsResponse](t, rec)
				if body.Available || body.State != tc.wantState || !strings.Contains(body.Message, "/cards") || !strings.Contains(body.Message, fmt.Sprintf("%d", tc.statusCode)) {
					t.Fatalf("degraded body = %+v", body)
				}
				if !strings.Contains(rec.Body.String(), `"cards":null`) {
					t.Fatalf("degraded cards not null: %s", rec.Body.String())
				}
			} else {
				body := decodeBody[errorResponse](t, rec)
				if body.Error != tc.wantCode {
					t.Fatalf("code = %q, want %q", body.Error, tc.wantCode)
				}
			}
		})
	}

	t.Run("invalid payloads", func(t *testing.T) {
		for _, payload := range []string{`{}`, `{"cards":null}`, `not json`} {
			handlers := standardHandlers(testBearer)
			handlers["/cards"] = requireBearer(testBearer, jsonHandler(payload))
			admission := newFakeAdmission(t, handlers)
			server := newTestServer(t, admission.server.URL)
			rec := serve(server.Handler(), http.MethodGet, "/api/cards")
			if rec.Code != http.StatusBadGateway {
				t.Errorf("payload %q status = %d, want 502", payload, rec.Code)
				continue
			}
			if decoded := decodeBody[errorResponse](t, rec); decoded.Error != "upstream_invalid_response" {
				t.Errorf("payload %q error = %q", payload, decoded.Error)
			}
		}
	})
}

func TestEventsTailOrderPaginationAndDegraded(t *testing.T) {
	admission := newFakeAdmission(t, standardHandlers(testBearer))
	server := newTestServer(t, admission.server.URL)
	handler := server.Handler()

	rec := serve(handler, http.MethodGet, "/api/events")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/events = %d %s", rec.Code, rec.Body.String())
	}
	got := decodeBody[eventsResponse](t, rec)
	if !got.Available || got.Limit != 50 || got.Offset != 0 || got.Returned != 6 || got.HasMore || len(got.Events) != 6 {
		t.Fatalf("default events = %+v", got)
	}
	if got.Events[0].Sequence != 6 || got.Events[5].Sequence != 1 {
		t.Fatalf("events order = %d..%d, want newest first", got.Events[0].Sequence, got.Events[5].Sequence)
	}
	if got.GeneratedAtMillis != testNowMS {
		t.Fatalf("generated_at_millis = %d", got.GeneratedAtMillis)
	}

	pages := []struct {
		query         string
		wantSequences []uint64
		wantHasMore   bool
		wantUpLimit   string
	}{
		{"?limit=2", []uint64{6, 5}, true, "3"},
		{"?limit=2&offset=2", []uint64{4, 3}, true, "5"},
		{"?limit=2&offset=4", []uint64{2, 1}, false, "7"},
		{"?limit=2&offset=5", []uint64{1}, false, "8"},
		{"?limit=2&offset=6", nil, false, "9"},
		{"?limit=200&offset=300", nil, false, "500"},
	}
	for _, tc := range pages {
		before := len(admission.recorded())
		rec := serve(handler, http.MethodGet, "/api/events"+tc.query)
		if rec.Code != http.StatusOK {
			t.Fatalf("query %q status = %d, body = %s", tc.query, rec.Code, rec.Body.String())
		}
		page := decodeBody[eventsResponse](t, rec)
		if page.Returned != len(tc.wantSequences) || len(page.Events) != len(tc.wantSequences) {
			t.Errorf("query %q returned %d events, want %d: %+v", tc.query, len(page.Events), len(tc.wantSequences), page)
		}
		for index, sequence := range tc.wantSequences {
			if page.Events[index].Sequence != sequence {
				t.Errorf("query %q event[%d] = %d, want %d", tc.query, index, page.Events[index].Sequence, sequence)
			}
		}
		if page.HasMore != tc.wantHasMore {
			t.Errorf("query %q has_more = %v, want %v", tc.query, page.HasMore, tc.wantHasMore)
		}
		requests := admission.recorded()
		if len(requests) != before+1 {
			t.Fatalf("query %q requests = %d, want %d", tc.query, len(requests), before+1)
		}
		last := requests[len(requests)-1]
		if last.path != "/events" || last.rawQuery != "limit="+tc.wantUpLimit {
			t.Errorf("query %q upstream request = %+v, want /events?limit=%s", tc.query, last, tc.wantUpLimit)
		}
		if last.auth != "Bearer "+testBearer {
			t.Errorf("query %q upstream auth = %q", tc.query, last.auth)
		}
	}
	if !strings.Contains(serve(handler, http.MethodGet, "/api/events?limit=2&offset=6").Body.String(), `"events":[]`) {
		t.Fatal("empty page is not an empty events array")
	}

	for _, tc := range []struct {
		query   string
		wantErr string
	}{
		{"?limit=0", "invalid_limit"},
		{"?limit=201", "invalid_limit"},
		{"?limit=-1", "invalid_limit"},
		{"?limit=abc", "invalid_limit"},
		{"?offset=-1", "invalid_offset"},
		{"?offset=abc", "invalid_offset"},
		{"?limit=200&offset=301", "invalid_page"},
		{"?unknown=1", "invalid_query"},
		{"?limit=1&limit=2", "invalid_query"},
	} {
		rec := serve(handler, http.MethodGet, "/api/events"+tc.query)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("query %q status = %d, want 400", tc.query, rec.Code)
			continue
		}
		if decoded := decodeBody[errorResponse](t, rec); decoded.Error != tc.wantErr {
			t.Errorf("query %q error = %q, want %q", tc.query, decoded.Error, tc.wantErr)
		}
	}

	t.Run("empty events", func(t *testing.T) {
		handlers := standardHandlers(testBearer)
		handlers["/events"] = requireBearer(testBearer, jsonHandler(`{"events":[]}`))
		admission := newFakeAdmission(t, handlers)
		server := newTestServer(t, admission.server.URL)
		rec := serve(server.Handler(), http.MethodGet, "/api/events")
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"events":[]`) {
			t.Fatalf("empty events = %d %s", rec.Code, rec.Body.String())
		}
		body := decodeBody[eventsResponse](t, rec)
		if !body.Available || body.Events == nil || len(body.Events) != 0 || body.Returned != 0 || body.HasMore {
			t.Fatalf("empty events decoded = %+v", body)
		}
	})

	for _, tc := range []struct {
		name       string
		statusCode int
		wantStatus int
		wantCode   string
		wantState  string
	}{
		{"not found", http.StatusNotFound, http.StatusOK, "", "unavailable"},
		{"forbidden", http.StatusForbidden, http.StatusOK, "", "unavailable"},
		{"unavailable", http.StatusServiceUnavailable, http.StatusServiceUnavailable, "upstream_unavailable", ""},
		{"unauthorized", http.StatusUnauthorized, http.StatusBadGateway, "upstream_unauthorized", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handlers := standardHandlers(testBearer)
			handlers["/events"] = requireBearer(testBearer, func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, "events error "+testBearer, tc.statusCode)
			})
			admission := newFakeAdmission(t, handlers)
			server := newTestServer(t, admission.server.URL)
			rec := serve(server.Handler(), http.MethodGet, "/api/events")
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tc.wantStatus)
			}
			if strings.Contains(rec.Body.String(), testBearer) {
				t.Fatal("events response leaked token")
			}
			if tc.wantState != "" {
				body := decodeBody[eventsResponse](t, rec)
				if body.Available || body.State != tc.wantState || !strings.Contains(body.Message, "/events") || !strings.Contains(body.Message, fmt.Sprintf("%d", tc.statusCode)) {
					t.Fatalf("degraded body = %+v", body)
				}
				if !strings.Contains(rec.Body.String(), `"events":null`) {
					t.Fatalf("degraded events not null: %s", rec.Body.String())
				}
			} else {
				body := decodeBody[errorResponse](t, rec)
				if body.Error != tc.wantCode {
					t.Fatalf("code = %q, want %q", body.Error, tc.wantCode)
				}
			}
		})
	}

	t.Run("invalid payloads", func(t *testing.T) {
		for _, payload := range []string{`{}`, `{"events":null}`, `not json`} {
			handlers := standardHandlers(testBearer)
			handlers["/events"] = requireBearer(testBearer, jsonHandler(payload))
			admission := newFakeAdmission(t, handlers)
			server := newTestServer(t, admission.server.URL)
			rec := serve(server.Handler(), http.MethodGet, "/api/events")
			if rec.Code != http.StatusBadGateway {
				t.Errorf("payload %q status = %d, want 502", payload, rec.Code)
				continue
			}
			if decoded := decodeBody[errorResponse](t, rec); decoded.Error != "upstream_invalid_response" {
				t.Errorf("payload %q error = %q", payload, decoded.Error)
			}
		}
	})
}

type componentRecorder struct {
	mu       sync.Mutex
	requests []recordedRequest
	server   *httptest.Server
}

func newComponentServer(t *testing.T, handler http.HandlerFunc) *componentRecorder {
	t.Helper()
	recorder := &componentRecorder{}
	recorder.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recorder.mu.Lock()
		recorder.requests = append(recorder.requests, recordedRequest{method: r.Method, path: r.URL.Path, auth: r.Header.Get("Authorization")})
		recorder.mu.Unlock()
		handler(w, r)
	}))
	t.Cleanup(recorder.server.Close)
	return recorder
}

func (c *componentRecorder) recorded() []recordedRequest {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]recordedRequest(nil), c.requests...)
}

func TestComponentsReadiness(t *testing.T) {
	alpha := newComponentServer(t, func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(10 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	})
	beta := newComponentServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "warming up", http.StatusServiceUnavailable)
	})
	gamma := newComponentServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/base/readyz" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	admission := newFakeAdmission(t, standardHandlers(testBearer))
	server := newTestServer(t, admission.server.URL, func(cfg *Config) {
		cfg.Components = []Component{
			{Name: "alpha", URL: alpha.server.URL},
			{Name: "beta", URL: beta.server.URL},
			{Name: "gamma", URL: gamma.server.URL + "/base"},
		}
	})
	rec := serve(server.Handler(), http.MethodGet, "/api/components")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/components = %d %s", rec.Code, rec.Body.String())
	}
	got := decodeBody[componentsResponse](t, rec)
	if got.Total != 3 || got.Ready != 2 || got.AllReady || len(got.Components) != 3 {
		t.Fatalf("components = %+v", got)
	}
	if got.Components[0].Name != "alpha" || !got.Components[0].Ready || got.Components[0].StatusCode != http.StatusOK || got.Components[0].Error != "" {
		t.Fatalf("alpha = %+v", got.Components[0])
	}
	if got.Components[1].Name != "beta" || got.Components[1].Ready || got.Components[1].StatusCode != http.StatusServiceUnavailable || !strings.Contains(got.Components[1].Error, "warming up") {
		t.Fatalf("beta = %+v", got.Components[1])
	}
	if got.Components[2].Name != "gamma" || !got.Components[2].Ready {
		t.Fatalf("gamma = %+v", got.Components[2])
	}
	for _, component := range got.Components {
		if component.LatencyMillis < 0 {
			t.Errorf("component %s latency = %d", component.Name, component.LatencyMillis)
		}
	}
	for name, recorder := range map[string]*componentRecorder{"alpha": alpha, "beta": beta, "gamma": gamma} {
		requests := recorder.recorded()
		if len(requests) != 1 {
			t.Errorf("%s requests = %+v, want one", name, requests)
			continue
		}
		if requests[0].method != http.MethodGet {
			t.Errorf("%s method = %s, want GET", name, requests[0].method)
		}
		if requests[0].auth != "" {
			t.Errorf("%s received client credentials: %q", name, requests[0].auth)
		}
	}
	if len(gamma.recorded()) != 1 || gamma.recorded()[0].path != "/base/readyz" {
		t.Fatalf("gamma path = %+v, want /base/readyz", gamma.recorded())
	}

	t.Run("none configured", func(t *testing.T) {
		server := newTestServer(t, admission.server.URL)
		rec := serve(server.Handler(), http.MethodGet, "/api/components")
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"components":[]`) {
			t.Fatalf("none configured = %d %s", rec.Code, rec.Body.String())
		}
		body := decodeBody[componentsResponse](t, rec)
		if body.Total != 0 || body.Ready != 0 || !body.AllReady || body.Components == nil {
			t.Fatalf("none configured decoded = %+v", body)
		}
	})

	t.Run("timeout and redaction", func(t *testing.T) {
		slow := newComponentServer(t, func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(300 * time.Millisecond):
			}
		})
		echo := newComponentServer(t, func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "auth failure "+testBearer, http.StatusUnauthorized)
		})
		server := newTestServer(t, admission.server.URL, func(cfg *Config) {
			cfg.Timeout = 30 * time.Millisecond
			cfg.Components = []Component{{Name: "slow", URL: slow.server.URL}, {Name: "echo", URL: echo.server.URL}}
		})
		rec := serve(server.Handler(), http.MethodGet, "/api/components")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d", rec.Code)
		}
		body := decodeBody[componentsResponse](t, rec)
		if body.Total != 2 || body.Ready != 0 || body.AllReady {
			t.Fatalf("components = %+v", body)
		}
		if body.Components[0].Ready || body.Components[0].StatusCode != 0 || !strings.Contains(body.Components[0].Error, "timed out") {
			t.Fatalf("slow component = %+v", body.Components[0])
		}
		if body.Components[1].Ready || body.Components[1].StatusCode != http.StatusUnauthorized || !strings.Contains(body.Components[1].Error, "[redacted]") {
			t.Fatalf("echo component = %+v", body.Components[1])
		}
		if strings.Contains(rec.Body.String(), testBearer) {
			t.Fatal("component response leaked token")
		}
	})
}

func TestUpstreamTimeoutsReturnGatewayTimeout(t *testing.T) {
	slow := func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(300 * time.Millisecond):
		}
	}
	handlers := map[string]http.HandlerFunc{
		"/readyz": func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) },
		"/status": requireBearer(testBearer, slow),
		"/cards":  requireBearer(testBearer, slow),
		"/events": requireBearer(testBearer, slow),
	}
	admission := newFakeAdmission(t, handlers)
	server := newTestServer(t, admission.server.URL, func(cfg *Config) { cfg.Timeout = 30 * time.Millisecond })
	for _, path := range []string{"/api/overview", "/api/leases", "/api/leases/lease-a", "/api/cards", "/api/topology", "/api/events"} {
		start := time.Now()
		rec := serve(server.Handler(), http.MethodGet, path)
		if elapsed := time.Since(start); elapsed > 250*time.Millisecond {
			t.Errorf("GET %s took %s, timeout was 30ms", path, elapsed)
		}
		if rec.Code != http.StatusGatewayTimeout {
			t.Errorf("GET %s status = %d, want 504; body = %s", path, rec.Code, rec.Body.String())
			continue
		}
		decoded := decodeBody[errorResponse](t, rec)
		if decoded.Error != "upstream_timeout" || !strings.Contains(decoded.Message, "timed out") {
			t.Errorf("GET %s error = %+v, want upstream_timeout", path, decoded)
		}
	}
}

func TestUpstreamResponseSizeLimit(t *testing.T) {
	handlers := standardHandlers(testBearer)
	handlers["/cards"] = requireBearer(testBearer, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, strings.Repeat("x", maxUpstreamResponseBytes+1))
	})
	admission := newFakeAdmission(t, handlers)
	server := newTestServer(t, admission.server.URL)
	rec := serve(server.Handler(), http.MethodGet, "/api/cards")
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", rec.Code)
	}
	decoded := decodeBody[errorResponse](t, rec)
	if decoded.Error != "upstream_response_too_large" {
		t.Fatalf("error = %q, want upstream_response_too_large", decoded.Error)
	}
}

func TestUpstreamRedirectsAreNotFollowed(t *testing.T) {
	var followed bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		followed = true
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()
	handlers := standardHandlers(testBearer)
	handlers["/status"] = requireBearer(testBearer, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/status", http.StatusFound)
	})
	admission := newFakeAdmission(t, handlers)
	server := newTestServer(t, admission.server.URL)
	rec := serve(server.Handler(), http.MethodGet, "/api/leases")
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502 for redirect response", rec.Code)
	}
	if followed {
		t.Fatal("panel followed an upstream redirect")
	}
	if strings.Contains(rec.Body.String(), target.URL) {
		t.Fatal("redirect target leaked into response")
	}
}

func TestTokenNeverAppearsInUserVisibleResponses(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"/readyz": func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "probe failure "+testBearer, http.StatusServiceUnavailable)
		},
		"/status": requireBearer(testBearer, jsonHandler(standardStatusJSON)),
		"/cards": requireBearer(testBearer, func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "cards failure "+testBearer, http.StatusNotFound)
		}),
		"/events": requireBearer(testBearer, func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "events failure "+testBearer, http.StatusForbidden)
		}),
		"/catalog": requireBearer(testBearer, func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "catalog failure "+testBearer, http.StatusInternalServerError)
		}),
	}
	admission := newFakeAdmission(t, handlers)
	server := newTestServer(t, admission.server.URL)
	handler := server.Handler()
	paths := []string{
		"/", "/overview", "/leases", "/cards", "/catalog", "/topology", "/components", "/events", "/operations",
		"/static/app.js", "/static/style.css", "/healthz",
		"/api/overview", "/api/leases", "/api/leases/lease-b", "/api/cards", "/api/catalog", "/api/topology", "/api/events", "/api/components", "/api/operations",
	}
	for _, path := range paths {
		rec := serve(handler, http.MethodGet, path)
		if rec.Code != http.StatusOK && rec.Code < 400 {
			t.Errorf("GET %s status = %d", path, rec.Code)
		}
		body := rec.Body.String()
		if strings.Contains(body, testBearer) {
			t.Errorf("GET %s leaked token in body", path)
		}
		for header, values := range rec.Header() {
			for _, value := range values {
				if strings.Contains(value, testBearer) {
					t.Errorf("GET %s leaked token in header %s", path, header)
				}
			}
		}
		if rec.Header().Get("Authorization") != "" || rec.Header().Get("Set-Cookie") != "" {
			t.Errorf("GET %s returned credential-related headers", path)
		}
	}
	overview := serve(handler, http.MethodGet, "/api/overview")
	if !strings.Contains(overview.Body.String(), "[redacted]") {
		t.Fatalf("overview did not redact readyz detail: %s", overview.Body.String())
	}
}

func TestConcurrentRequests(t *testing.T) {
	handlers := standardHandlers(testBearer)
	admission := newFakeAdmission(t, handlers)
	server := newTestServer(t, admission.server.URL, func(cfg *Config) {
		cfg.Components = []Component{{Name: "admission", URL: admission.server.URL}}
	})
	panelServer := httptest.NewServer(server.Handler())
	defer panelServer.Close()
	client := &http.Client{Timeout: 3 * time.Second}
	paths := []string{
		"/api/overview", "/api/leases", "/api/leases/lease-b", "/api/cards", "/api/topology",
		"/api/events?limit=2", "/api/components", "/overview", "/topology", "/static/app.js", "/healthz",
	}
	var wait sync.WaitGroup
	errors := make(chan error, 12)
	for worker := 0; worker < 12; worker++ {
		wait.Add(1)
		go func(worker int) {
			defer wait.Done()
			for iteration := 0; iteration < 4; iteration++ {
				for _, path := range paths {
					response, err := client.Get(panelServer.URL + path)
					if err != nil {
						errors <- fmt.Errorf("worker %d GET %s: %w", worker, path, err)
						return
					}
					_, _ = io.Copy(io.Discard, response.Body)
					_ = response.Body.Close()
					if response.StatusCode != http.StatusOK {
						errors <- fmt.Errorf("worker %d GET %s status = %d", worker, path, response.StatusCode)
						return
					}
				}
			}
		}(worker)
	}
	wait.Wait()
	close(errors)
	for err := range errors {
		t.Error(err)
	}
}

func TestOverviewJSONEnvelope(t *testing.T) {
	admission := newFakeAdmission(t, standardHandlers(testBearer))
	server := newTestServer(t, admission.server.URL)
	rec := serve(server.Handler(), http.MethodGet, "/api/overview")
	if rec.Header().Get("Content-Type") != "application/json; charset=utf-8" {
		t.Fatalf("Content-Type = %q", rec.Header().Get("Content-Type"))
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatalf("overview is not a JSON object: %v", err)
	}
	if _, ok := raw["degraded_reasons"]; !ok {
		t.Fatal("overview missing degraded_reasons")
	}
}

func TestEmptyLeasesAndCardsState(t *testing.T) {
	handlers := standardHandlers(testBearer)
	handlers["/status"] = requireBearer(testBearer, jsonHandler(`{"epoch":1,"revision":1,"leases":[]}`))
	handlers["/cards"] = requireBearer(testBearer, jsonHandler(`{"cards":[]}`))
	admission := newFakeAdmission(t, handlers)
	server := newTestServer(t, admission.server.URL)
	handler := server.Handler()

	rec := serve(handler, http.MethodGet, "/api/leases")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"leases":[]`) {
		t.Fatalf("GET /api/leases = %d %s", rec.Code, rec.Body.String())
	}
	list := decodeBody[leaseListResponse](t, rec)
	if list.Total != 0 || list.Matched != 0 || list.Leases == nil || len(list.Leases) != 0 ||
		list.Counts != (leaseCounts{}) {
		t.Fatalf("empty lease list = %+v", list)
	}

	overviewRec := serve(handler, http.MethodGet, "/api/overview")
	if overviewRec.Code != http.StatusOK {
		t.Fatalf("GET /api/overview = %d %s", overviewRec.Code, overviewRec.Body.String())
	}
	overview := decodeBody[overviewResponse](t, overviewRec)
	if overview.Degraded || len(overview.DegradedReasons) != 0 {
		t.Fatalf("empty overview degraded = %v reasons = %v", overview.Degraded, overview.DegradedReasons)
	}
	if overview.LeaseCounts != (leaseCounts{}) {
		t.Fatalf("empty overview lease counts = %+v", overview.LeaseCounts)
	}
	if !overview.Cards.Available || overview.Cards.Summary == nil || overview.Cards.Summary.Total != 0 {
		t.Fatalf("empty overview cards = %+v", overview.Cards)
	}
}

func TestTopologyGroupingAndDegradedStates(t *testing.T) {
	payload := `{"cards":[
		{"id":"node-a/card-1","node":"node-a","zone":"zone-a","declared_free_mib":4096,"measured_free_mib":3072,"measured_at_millis":999000,"stale":false,"live_leases":1},
		{"id":"node-a/card-2","node":"node-a","zone":"zone-a","declared_free_mib":2048,"measured_free_mib":2048,"measured_at_millis":900000,"stale":true,"live_leases":0},
		{"id":"node-b/card-1","node":"node-b","zone":"zone-b","declared_free_mib":8192,"measured_free_mib":4096,"measured_at_millis":999000,"stale":false,"live_leases":0},
		{"id":"node-c/card-1","node":"node-c","declared_free_mib":1024,"measured_free_mib":1024,"measured_at_millis":999000,"stale":false,"live_leases":0}
	]}`
	handlers := standardHandlers(testBearer)
	handlers["/cards"] = requireBearer(testBearer, jsonHandler(payload))
	admission := newFakeAdmission(t, handlers)
	server := newTestServer(t, admission.server.URL)
	rec := serve(server.Handler(), http.MethodGet, "/api/topology")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/topology = %d %s", rec.Code, rec.Body.String())
	}
	got := decodeBody[topologyResponse](t, rec)
	if !got.Available || got.NodeCount != 3 || got.ZoneCount != 3 || len(got.Nodes) != 3 || len(got.Zones) != 3 {
		t.Fatalf("topology = %+v", got)
	}
	if got.Nodes[0].Node != "node-a" || got.Nodes[0].Zone != "zone-a" || got.Nodes[0].Cards != 2 ||
		got.Nodes[0].Stale != 1 || got.Nodes[0].GapPositive != 1 || got.Nodes[0].GapTotalMiB != 1024 ||
		got.Nodes[0].DeclaredFreeMiB != 6144 || got.Nodes[0].MeasuredFreeMiB != 5120 || got.Nodes[0].LiveLeases != 1 {
		t.Fatalf("node-a summary = %+v", got.Nodes[0])
	}
	if got.Nodes[1].Node != "node-b" || got.Nodes[1].GapTotalMiB != 4096 || got.Nodes[1].Zone != "zone-b" {
		t.Fatalf("node-b summary = %+v", got.Nodes[1])
	}
	if got.Nodes[2].Node != "node-c" || got.Nodes[2].Zone != "" {
		t.Fatalf("node-c summary = %+v", got.Nodes[2])
	}
	zones := make(map[string]topologyZone, len(got.Zones))
	for _, zone := range got.Zones {
		zones[zone.Zone] = zone
	}
	if zones["zone-a"].Nodes != 1 || zones["zone-a"].Cards != 2 || zones["zone-a"].Stale != 1 ||
		zones["zone-a"].GapTotalMiB != 1024 || zones["zone-a"].LiveLeases != 1 {
		t.Fatalf("zone-a = %+v", zones["zone-a"])
	}
	if zones["zone-b"].Cards != 1 || zones["zone-b"].GapTotalMiB != 4096 {
		t.Fatalf("zone-b = %+v", zones["zone-b"])
	}
	if zones[""].Nodes != 1 || zones[""].Cards != 1 {
		t.Fatalf("unassigned zone = %+v", zones[""])
	}
	if strings.Contains(rec.Body.String(), testBearer) {
		t.Fatal("topology response leaked token")
	}
	requests := admission.recorded()
	if len(requests) != 1 || requests[0].path != "/cards" || requests[0].method != http.MethodGet || requests[0].auth != "Bearer "+testBearer {
		t.Fatalf("topology upstream requests = %+v", requests)
	}

	if rec := serve(server.Handler(), http.MethodGet, "/api/topology?unknown=1"); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid topology query status = %d, want 400", rec.Code)
	}

	notFoundHandlers := standardHandlers(testBearer)
	notFoundHandlers["/cards"] = requireBearer(testBearer, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "cards unavailable", http.StatusNotFound)
	})
	notFoundAdmission := newFakeAdmission(t, notFoundHandlers)
	notFoundServer := newTestServer(t, notFoundAdmission.server.URL)
	unavailableRec := serve(notFoundServer.Handler(), http.MethodGet, "/api/topology")
	if unavailableRec.Code != http.StatusOK {
		t.Fatalf("unavailable topology status = %d %s", unavailableRec.Code, unavailableRec.Body.String())
	}
	unavailable := decodeBody[topologyResponse](t, unavailableRec)
	if unavailable.Available || unavailable.State != "unavailable" || !strings.Contains(unavailable.Message, "/cards") {
		t.Fatalf("unavailable topology = %+v", unavailable)
	}

	invalidHandlers := standardHandlers(testBearer)
	invalidHandlers["/cards"] = requireBearer(testBearer, jsonHandler(`{"cards":null}`))
	invalidAdmission := newFakeAdmission(t, invalidHandlers)
	invalidServer := newTestServer(t, invalidAdmission.server.URL)
	invalidRec := serve(invalidServer.Handler(), http.MethodGet, "/api/topology")
	if invalidRec.Code != http.StatusBadGateway {
		t.Fatalf("invalid topology upstream status = %d, want 502", invalidRec.Code)
	}
}

func TestCatalogProjectionAndDegradedStates(t *testing.T) {
	admission := newFakeAdmission(t, standardHandlers(testBearer))
	server := newTestServer(t, admission.server.URL)
	handler := server.Handler()

	rec := serve(handler, http.MethodGet, "/api/catalog")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/catalog = %d %s", rec.Code, rec.Body.String())
	}
	got := decodeBody[catalogResponse](t, rec)
	if !got.Available || got.State != "" || got.Message != "" || got.GeneratedAtMillis != testNowMS ||
		len(got.Entries) != 1 || len(got.Differences) != 1 || got.Summary == nil {
		t.Fatalf("catalog response = %+v", got)
	}
	entry := got.Entries[0]
	if entry.Cluster != "local" || entry.Node != "node-a" || entry.Zone != "zone-a" || entry.CardID != "node-a/card-a" ||
		entry.Status != "ok" || entry.AvailableFreeMiB != 4096 || entry.AvailableFreeSlices != 2 ||
		entry.LeaseMemoryMiB != 4096 || entry.LeaseSlices != 2 || entry.GapMiB != 2048 {
		t.Fatalf("catalog entry = %+v", entry)
	}
	difference := got.Differences[0]
	if difference.Kind != "measured_exceeds_lease" || difference.CardID != "node-a/card-b" ||
		difference.Resource != "memory_mib" || difference.Catalog != 2048 {
		t.Fatalf("catalog difference = %+v", difference)
	}
	if got.Summary.Total != 1 || got.Summary.OK != 1 || got.Summary.AvailableFreeMiB != 4096 ||
		got.Summary.PositiveGapEntries != 1 {
		t.Fatalf("catalog summary = %+v", *got.Summary)
	}
	requests := admission.recorded()
	if len(requests) != 1 || requests[0].path != "/catalog" || requests[0].method != http.MethodGet || requests[0].auth != "Bearer "+testBearer {
		t.Fatalf("catalog upstream requests = %+v", requests)
	}
	if strings.Contains(rec.Body.String(), testBearer) {
		t.Fatal("catalog response leaked token")
	}
	if rec := serve(handler, http.MethodGet, "/api/catalog?node=node-a&status=ok&limit=1&offset=0"); rec.Code != http.StatusOK {
		t.Fatalf("filtered catalog query status = %d, body = %s", rec.Code, rec.Body.String())
	} else {
		filtered := decodeBody[catalogResponse](t, rec)
		if filtered.Filters.Node != "node-a" || filtered.Filters.Status != "ok" ||
			filtered.TotalEntries != 1 || filtered.MatchedEntries != 1 || len(filtered.Entries) != 1 ||
			filtered.TotalDifferences != 1 || filtered.MatchedDifferences != 1 {
			t.Fatalf("filtered catalog = %+v", filtered)
		}
	}
	if rec := serve(handler, http.MethodGet, "/api/catalog?node=missing"); rec.Code != http.StatusOK {
		t.Fatalf("empty filtered catalog status = %d, body = %s", rec.Code, rec.Body.String())
	} else {
		filtered := decodeBody[catalogResponse](t, rec)
		if filtered.TotalEntries != 1 || filtered.MatchedEntries != 0 || len(filtered.Entries) != 0 || len(filtered.Differences) != 0 {
			t.Fatalf("empty filtered catalog = %+v", filtered)
		}
	}
	for _, query := range []string{"?bogus=1", "?limit=0", "?offset=-1", "?status=invalid", "?kind=invalid"} {
		if rec := serve(handler, http.MethodGet, "/api/catalog"+query); rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid catalog query %s status = %d, want 400", query, rec.Code)
		}
	}

	emptyHandlers := standardHandlers(testBearer)
	emptyHandlers["/catalog"] = requireBearer(testBearer, jsonHandler(`{"catalog":{"generated_at_millis":999,"entries":[],"differences":[],"summary":{"total":0}}}`))
	emptyAdmission := newFakeAdmission(t, emptyHandlers)
	emptyServer := newTestServer(t, emptyAdmission.server.URL)
	emptyRec := serve(emptyServer.Handler(), http.MethodGet, "/api/catalog")
	if emptyRec.Code != http.StatusOK || !strings.Contains(emptyRec.Body.String(), `"entries":[]`) ||
		!strings.Contains(emptyRec.Body.String(), `"differences":[]`) {
		t.Fatalf("empty catalog = %d %s", emptyRec.Code, emptyRec.Body.String())
	}
	empty := decodeBody[catalogResponse](t, emptyRec)
	if !empty.Available || empty.GeneratedAtMillis != 999 || empty.Entries == nil || empty.Differences == nil {
		t.Fatalf("empty catalog decoded = %+v", empty)
	}

	for _, testCase := range []struct {
		name       string
		statusCode int
		wantStatus int
		wantCode   string
		wantState  string
	}{
		{"not found", http.StatusNotFound, http.StatusOK, "", "unavailable"},
		{"forbidden", http.StatusForbidden, http.StatusOK, "", "unavailable"},
		{"unavailable", http.StatusServiceUnavailable, http.StatusServiceUnavailable, "upstream_unavailable", ""},
		{"unauthorized", http.StatusUnauthorized, http.StatusBadGateway, "upstream_unauthorized", ""},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			handlers := standardHandlers(testBearer)
			handlers["/catalog"] = requireBearer(testBearer, func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, "catalog error "+testBearer, testCase.statusCode)
			})
			admission := newFakeAdmission(t, handlers)
			server := newTestServer(t, admission.server.URL)
			rec := serve(server.Handler(), http.MethodGet, "/api/catalog")
			if rec.Code != testCase.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, testCase.wantStatus)
			}
			if strings.Contains(rec.Body.String(), testBearer) {
				t.Fatal("catalog response leaked token")
			}
			if testCase.wantState != "" {
				body := decodeBody[catalogResponse](t, rec)
				if body.Available || body.State != testCase.wantState || !strings.Contains(body.Message, "/catalog") {
					t.Fatalf("degraded body = %+v", body)
				}
				if !strings.Contains(rec.Body.String(), `"entries":[]`) || !strings.Contains(rec.Body.String(), `"differences":[]`) {
					t.Fatalf("degraded catalog arrays not empty: %s", rec.Body.String())
				}
			} else {
				body := decodeBody[errorResponse](t, rec)
				if body.Error != testCase.wantCode {
					t.Fatalf("code = %q, want %q", body.Error, testCase.wantCode)
				}
			}
		})
	}

	for _, payload := range []string{`{}`, `{"catalog":null}`, `not json`} {
		handlers := standardHandlers(testBearer)
		handlers["/catalog"] = requireBearer(testBearer, jsonHandler(payload))
		admission := newFakeAdmission(t, handlers)
		server := newTestServer(t, admission.server.URL)
		rec := serve(server.Handler(), http.MethodGet, "/api/catalog")
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("payload %q status = %d, want 502", payload, rec.Code)
		}
		if decoded := decodeBody[errorResponse](t, rec); decoded.Error != "upstream_invalid_response" {
			t.Fatalf("payload %q error = %q", payload, decoded.Error)
		}
	}
}
