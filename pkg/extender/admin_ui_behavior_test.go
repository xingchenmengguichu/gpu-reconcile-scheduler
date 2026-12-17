package extender

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func decodeAdminState(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var state map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &state); err != nil {
		t.Fatalf("decode response %q: %v", rec.Body.String(), err)
	}
	return state
}

func TestAdminConfigToggleAndPartialUpdates(t *testing.T) {
	h := newTestHandler()
	mux := h.AdminMux("secret")

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/admin/config", nil)
	req.Header.Set("Authorization", "Bearer secret")
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /admin/config status = %d, want 200", rec.Code)
	}
	initial := decodeAdminState(t, rec)
	if initial["reconcile_enabled"] != true || initial["margin_mib"] != float64(512) || initial["revision"] != float64(1) {
		t.Fatalf("unexpected initial state: %v", initial)
	}

	rec = adminRequest(t, mux, http.MethodPut, "/admin/config", `{"reconcile_enabled":false}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("toggle gate status = %d, body = %s", rec.Code, rec.Body.String())
	}
	updated := decodeAdminState(t, rec)
	if updated["reconcile_enabled"] != false || updated["margin_mib"] != float64(512) || updated["revision"] != float64(2) {
		t.Fatalf("unexpected state after toggle: %v", updated)
	}
	weights, ok := updated["weights"].(map[string]any)
	if !ok || weights["interference"] != float64(1) || weights["gap"] != float64(1) || weights["packing"] != float64(0.5) {
		t.Fatalf("weights changed on a partial update: %v", updated["weights"])
	}
	entries := h.store.Audit()
	if len(entries) != 1 || entries[0].Actor != "admin" || entries[0].Revision != 2 {
		t.Fatalf("unexpected audit entries: %+v", entries)
	}
	if len(entries[0].Fields) != 1 || entries[0].Fields[0] != "reconcile_enabled" {
		t.Fatalf("audit fields = %v, want [reconcile_enabled]", entries[0].Fields)
	}

	rec = adminRequest(t, mux, http.MethodPut, "/admin/config", `{"margin_mib":0,"max_age_ms":0,"weights":{"interference":0,"gap":0,"packing":0.25}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("zero boundary update status = %d, body = %s", rec.Code, rec.Body.String())
	}
	boundary := decodeAdminState(t, rec)
	if boundary["margin_mib"] != float64(0) || boundary["max_age_ms"] != float64(0) || boundary["reconcile_enabled"] != false || boundary["revision"] != float64(3) {
		t.Fatalf("unexpected boundary state: %v", boundary)
	}
	weights = boundary["weights"].(map[string]any)
	if weights["interference"] != float64(0) || weights["gap"] != float64(0) || weights["packing"] != float64(0.25) {
		t.Fatalf("unexpected boundary weights: %v", weights)
	}

	rec = adminRequest(t, mux, http.MethodPut, "/admin/config", `{"reconcile_enabled":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("toggle gate back status = %d, body = %s", rec.Code, rec.Body.String())
	}
	final := decodeAdminState(t, rec)
	if final["reconcile_enabled"] != true || final["margin_mib"] != float64(0) || final["max_age_ms"] != float64(0) || final["revision"] != float64(4) {
		t.Fatalf("unexpected final state: %v", final)
	}
	weights = final["weights"].(map[string]any)
	if weights["packing"] != float64(0.25) {
		t.Fatalf("partial toggle lost weights: %v", weights)
	}
	if entries := h.store.Audit(); len(entries) != 3 || entries[2].Revision != 4 {
		t.Fatalf("unexpected audit history: %+v", entries)
	}
}

func TestAdminConfigRejectsInvalidPatchBoundaries(t *testing.T) {
	h := newTestHandler()
	mux := h.AdminMux("secret")
	revision := h.store.Snapshot().Revision
	auditBefore := len(h.store.Audit())

	cases := []struct {
		name     string
		body     string
		wantBody string
	}{
		{"empty patch", `{}`, "empty patch"},
		{"negative margin", `{"margin_mib":-1}`, "margin_mib"},
		{"negative max age", `{"max_age_ms":-1}`, "max_age_ms"},
		{"fractional margin", `{"margin_mib":1.5}`, ""},
		{"boolean margin", `{"margin_mib":true}`, ""},
		{"negative weight", `{"weights":{"interference":-0.1,"gap":1,"packing":1}}`, "weights"},
		{"zero weights", `{"weights":{"interference":0,"gap":0,"packing":0}}`, "at least one weight"},
		{"overflowing weight sum", `{"weights":{"interference":1e308,"gap":1e308,"packing":1}}`, "sum must be finite"},
		{"string weight", `{"weights":{"interference":"1","gap":1,"packing":1}}`, ""},
		{"non-finite weight literal", `{"weights":{"interference":NaN,"gap":1,"packing":1}}`, ""},
		{"unknown field", `{"unknown":true}`, "unknown field"},
		{"trailing json", `{"margin_mib":1}{}`, ""},
		{"not json", `not-json`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := adminRequest(t, mux, http.MethodPut, "/admin/config", tc.body)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body = %s", rec.Code, rec.Body.String())
			}
			if tc.wantBody != "" && !strings.Contains(rec.Body.String(), tc.wantBody) {
				t.Fatalf("body = %q, want it to contain %q", rec.Body.String(), tc.wantBody)
			}
			if got := h.store.Snapshot().Revision; got != revision {
				t.Fatalf("revision changed from %d to %d", revision, got)
			}
			if got := len(h.store.Audit()); got != auditBefore {
				t.Fatalf("audit length changed from %d to %d", auditBefore, got)
			}
		})
	}
}

func TestAdminRoutesMethodAndAuthEdgeCases(t *testing.T) {
	h := newTestHandler()
	mux := h.AdminMux("secret")

	for _, method := range []string{http.MethodPost, http.MethodDelete, http.MethodPatch} {
		rec := adminRequest(t, mux, method, "/admin/config", ``)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("%s /admin/config status = %d, want 405", method, rec.Code)
		}
		if allow := rec.Header().Get("Allow"); allow != "GET, PUT" {
			t.Fatalf("%s /admin/config Allow = %q, want %q", method, allow, "GET, PUT")
		}
	}
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		rec := adminRequest(t, mux, method, "/admin/audit", ``)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("%s /admin/audit status = %d, want 405", method, rec.Code)
		}
		if allow := rec.Header().Get("Allow"); allow != http.MethodGet {
			t.Fatalf("%s /admin/audit Allow = %q, want %q", method, allow, http.MethodGet)
		}
	}

	for _, header := range []string{
		"", "Bearer", "Bearer wrong", "bearer secret", "secret", "Bearer secret extra",
	} {
		req := httptest.NewRequest(http.MethodGet, "/admin/config", nil)
		if header != "" {
			req.Header.Set("Authorization", header)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("Authorization %q status = %d, want 401", header, rec.Code)
		}
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/admin/config", nil)
	req.Header.Set("Authorization", "Bearer secret")
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("valid token status = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("admin config Cache-Control = %q, want no-store", got)
	}
}
