package extender

import (
	"bytes"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func adminRequest(t *testing.T, h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewReader([]byte(body)))
	req.Header.Set("Authorization", "Bearer secret")
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestAdminUpdateRejectsMalformedJSON(t *testing.T) {
	h := NewHandler(reconcile.Gate{}, nil)
	mux := h.AdminMux("secret")
	revision := h.store.Snapshot().Revision
	for _, body := range []string{
		`{"margin_mib":1}{"margin_mib":2}`,
		`{"margin_mib":1}{}`,
		`{"margin_mib":1,"unknown":true}`,
		`{"margin_mib":1} trailing`,
	} {
		rec := adminRequest(t, mux, http.MethodPut, "/admin/config", body)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("config body %q status = %d, want 400; body = %s", body, rec.Code, rec.Body.String())
		}
		if got := h.store.Snapshot().Revision; got != revision {
			t.Fatalf("config body %q changed revision from %d to %d", body, revision, got)
		}
	}
}

func TestAdminTelemetryRejectsMalformedOrOverflowingSnapshots(t *testing.T) {
	h := NewHandler(reconcile.Gate{}, nil)
	h.snapshotDir = t.TempDir()
	mux := h.AdminMux("secret")
	now := time.Now().UnixMilli()
	validCard := func() map[string]any {
		return map[string]any{
			"id": "card-a", "node": "node-a", "slice_count": 4,
			"memory_mib": 8192, "free_mib": 6144, "used_mib": 2048,
			"sampled_at_millis": now,
		}
	}
	cases := []struct {
		name string
		body string
	}{
		{
			name: "trailing json",
			body: `{"sampled_at_millis":` + jsonInt(now) + `,"cards":[]}{"sampled_at_millis":1,"cards":[]}`,
		},
		{
			name: "unknown field",
			body: `{"sampled_at_millis":` + jsonInt(now) + `,"cards":` + jsonCards(map[string]any{
				"id": "card-a", "node": "node-a", "slice_count": 4,
				"memory_mib": 8192, "free_mib": 6144, "used_mib": 2048,
				"sampled_at_millis": now, "unknown": true,
			}) + `}`,
		},
		{
			name: "overflowing memory split",
			body: `{"sampled_at_millis":` + jsonInt(now) + `,"cards":` + jsonCards(map[string]any{
				"id": "card-a", "node": "node-a", "slice_count": 4,
				"memory_mib":        int64(math.MaxInt64),
				"free_mib":          int64(math.MaxInt64),
				"used_mib":          int64(math.MaxInt64),
				"sampled_at_millis": now,
			}) + `}`,
		},
		{
			name: "negative card timestamp",
			body: `{"sampled_at_millis":` + jsonInt(now) + `,"cards":` + jsonCards(map[string]any{
				"id": "card-a", "node": "node-a", "slice_count": 4,
				"memory_mib": 8192, "free_mib": 6144, "used_mib": 2048,
				"sampled_at_millis": -1,
			}) + `}`,
		},
		{
			name: "whitespace card id",
			body: `{"sampled_at_millis":` + jsonInt(now) + `,"cards":` + jsonCards(map[string]any{
				"id": " card-a", "node": "node-a", "slice_count": 4,
				"memory_mib": 8192, "free_mib": 6144, "used_mib": 2048,
				"sampled_at_millis": now,
			}) + `}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := adminRequest(t, mux, http.MethodPost, "/admin/telemetry?node=node-a", tc.body)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body = %s", rec.Code, rec.Body.String())
			}
		})
	}
	if entries, err := os.ReadDir(h.snapshotDir); err != nil || len(entries) != 0 {
		t.Fatalf("rejected telemetry wrote files: %+v, err=%v", entries, err)
	}

	valid := `{"sampled_at_millis":` + jsonInt(now) + `,"cards":` + jsonCards(validCard()) + `}`
	if rec := adminRequest(t, mux, http.MethodPost, "/admin/telemetry?node=node-a", valid); rec.Code != http.StatusOK {
		t.Fatalf("valid telemetry status = %d, body = %s", rec.Code, rec.Body.String())
	}
}

func jsonInt(value int64) string {
	data, _ := json.Marshal(value)
	return string(data)
}

func jsonCards(card map[string]any) string {
	data, _ := json.Marshal([]map[string]any{card})
	return string(data)
}
