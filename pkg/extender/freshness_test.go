package extender

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func TestValidateFreshnessOptions(t *testing.T) {
	if err := validateFreshnessOptions(Options{}); err != nil {
		t.Fatalf("default options rejected: %v", err)
	}
	if err := validateFreshnessOptions(Options{DeclaredMaxAgeMillis: -1}); err == nil || !strings.Contains(err.Error(), "declared max age") {
		t.Fatalf("negative declared max age error = %v", err)
	}
	if err := validateFreshnessOptions(Options{RequireFreshness: true}); err == nil || !strings.Contains(err.Error(), "RequireFreshness") {
		t.Fatalf("strict freshness without max age error = %v", err)
	}
	if err := validateFreshnessOptions(Options{RequireFreshness: true, AllowNoMaxAge: true}); err != nil {
		t.Fatalf("AllowNoMaxAge override rejected: %v", err)
	}
	if err := validateFreshnessOptions(Options{RequireFreshness: true, MaxAge: 5 * time.Second}); err != nil {
		t.Fatalf("strict freshness with max age rejected: %v", err)
	}
}

func TestNewHandlerCheckedRejectsNegativeDeclaredMaxAge(t *testing.T) {
	if _, err := NewHandlerChecked(reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000, DeclaredMaxAgeMillis: -1}, nil); err == nil || !strings.Contains(err.Error(), "declared max age") {
		t.Fatalf("NewHandlerChecked error = %v, want declared max age rejection", err)
	}
}

func TestExtenderStrictFreshnessRejectsZeroDecisionClock(t *testing.T) {
	h := NewHandler(reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000}, metrics.New())
	h.now = func() int64 { return 0 }
	h.requireFreshness = true
	rec := post(t, h.filter, protocol.FilterRequest{
		Pod: protocol.Pod{ID: "pod-zero-clock", Slices: 1, MemoryMiB: 1024},
		Cards: []protocol.Card{{
			ID: "card-a", Node: "node-a", SliceCount: 2, MemoryMiB: 2048,
			DeclaredFreeMiB: 2048, MeasuredFreeMiB: 2048, MeasuredAtMillis: 1000,
		}},
	})
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("strict zero clock filter code = %d, body = %s, want 503", rec.Code, rec.Body.String())
	}

	// Default-off legacy behavior with MaxAgeMillis=0 and a zero clock remains
	// unchanged.
	legacy := NewHandler(reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 0}, metrics.New())
	legacy.now = func() int64 { return 0 }
	rec = post(t, legacy.filter, protocol.FilterRequest{
		Pod: protocol.Pod{ID: "pod-legacy-clock", Slices: 1, MemoryMiB: 1024},
		Cards: []protocol.Card{{
			ID: "card-a", Node: "node-a", SliceCount: 2, MemoryMiB: 2048,
			DeclaredFreeMiB: 2048, MeasuredFreeMiB: 2048, MeasuredAtMillis: 1000,
		}},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("legacy zero clock filter code = %d, body = %s, want 200", rec.Code, rec.Body.String())
	}
}

func TestExtenderStrictFreshnessRejectsRuntimeZeroMaxAge(t *testing.T) {
	h := NewHandler(reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 0}, metrics.New())
	h.now = func() int64 { return 1500 }
	h.requireFreshness = true
	rec := post(t, h.filter, protocol.FilterRequest{
		Pod: protocol.Pod{ID: "pod-runtime", Slices: 1, MemoryMiB: 1024},
		Cards: []protocol.Card{{
			ID: "card-a", Node: "node-a", SliceCount: 2, MemoryMiB: 2048,
			DeclaredFreeMiB: 2048, MeasuredFreeMiB: 2048, MeasuredAtMillis: 1000,
		}},
	})
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("strict runtime zero max age code = %d, body = %s, want 503", rec.Code, rec.Body.String())
	}
}

func TestExtenderDeclaredFreshnessAndCardMapping(t *testing.T) {
	mapped := toCard(protocol.Card{DeclaredSampledAtMillis: 1234})
	if mapped.DeclaredSampledAtMillis != 1234 {
		t.Fatalf("toCard declared timestamp = %d, want 1234", mapped.DeclaredSampledAtMillis)
	}
	if err := validateCard(protocol.Card{ID: "card-a", DeclaredSampledAtMillis: -1}); err == nil || !strings.Contains(err.Error(), "negative") {
		t.Fatalf("negative declared timestamp error = %v", err)
	}

	h := NewHandler(reconcile.Gate{
		MarginMiB: 0, MaxAgeMillis: 1000, DeclaredMaxAgeMillis: 1000,
	}, metrics.New())
	h.now = func() int64 { return 1500 }
	base := protocol.Card{
		ID: "card-a", Node: "node-a", SliceCount: 2, MemoryMiB: 2048,
		DeclaredFreeMiB: 2048, MeasuredFreeMiB: 2048, MeasuredAtMillis: 1400,
	}
	cases := []struct {
		name     string
		declared int64
		admit    bool
	}{
		{"fresh declared timestamp", 1400, true},
		{"missing declared timestamp", 0, false},
		{"old declared timestamp", 499, false},
		{"future declared timestamp", 1600, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			card := base
			card.DeclaredSampledAtMillis = tc.declared
			rec := post(t, h.filter, protocol.FilterRequest{
				Pod: protocol.Pod{ID: "pod-declared", Slices: 1, MemoryMiB: 1024}, Cards: []protocol.Card{card},
			})
			if rec.Code != http.StatusOK {
				t.Fatalf("filter code = %d, body = %s", rec.Code, rec.Body.String())
			}
			var resp protocol.FilterResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatal(err)
			}
			if tc.admit {
				if len(resp.Cards) != 1 || resp.Cards[0] != "card-a" || resp.Reason != "" {
					t.Fatalf("filter response = %+v, want admitted", resp)
				}
			} else if len(resp.Cards) != 0 || resp.Reason != reconcile.ReasonDeclaredStale {
				t.Fatalf("filter response = %+v, want declared_stale", resp)
			}
		})
	}

	// Absent declared timestamp is accepted when the opt-in declared freshness
	// check is off.
	legacy := NewHandler(reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000}, metrics.New())
	legacy.now = func() int64 { return 1500 }
	card := base
	card.DeclaredSampledAtMillis = 0
	rec := post(t, legacy.filter, protocol.FilterRequest{
		Pod: protocol.Pod{ID: "pod-legacy-declared", Slices: 1, MemoryMiB: 1024}, Cards: []protocol.Card{card},
	})
	var resp protocol.FilterResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusOK || len(resp.Cards) != 1 || resp.Cards[0] != "card-a" {
		t.Fatalf("legacy absent declared filter = %d %+v, want admitted", rec.Code, resp)
	}
}

func TestExtenderStrictJSONAcceptsDeclaredTimestampAndKeepsUnknownRejected(t *testing.T) {
	h := NewHandler(reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000}, metrics.New())
	h.now = func() int64 { return 1500 }
	raw := `{"pod":{"id":"pod-raw","slices":1,"memory_mib":1024},"cards":[{"id":"card-a","node":"node-a","form":"timeslice","slice_count":2,"used_slices":0,"memory_mib":2048,"declared_free_mib":2048,"declared_sampled_at_millis":1400,"measured_free_mib":2048,"measured_used_mib":0,"measured_at_millis":1400,"stale":false}]}`
	req := httptest.NewRequest(http.MethodPost, "/filter", strings.NewReader(raw))
	rec := httptest.NewRecorder()
	h.filter(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("raw declared timestamp filter code = %d, body = %s", rec.Code, rec.Body.String())
	}

	legacyRaw := `{"pod":{"id":"pod-raw","slices":1,"memory_mib":1024},"cards":[{"id":"card-a","node":"node-a","slice_count":2,"used_slices":0,"memory_mib":2048,"declared_free_mib":2048,"measured_free_mib":2048,"measured_used_mib":0,"measured_at_millis":1400,"stale":false}]}`
	req = httptest.NewRequest(http.MethodPost, "/filter", strings.NewReader(legacyRaw))
	rec = httptest.NewRecorder()
	h.filter(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("legacy raw filter code = %d, body = %s", rec.Code, rec.Body.String())
	}

	unknownRaw := `{"pod":{"id":"pod-raw","slices":1,"memory_mib":1024},"cards":[],"unknown":true}`
	req = httptest.NewRequest(http.MethodPost, "/filter", strings.NewReader(unknownRaw))
	rec = httptest.NewRecorder()
	h.filter(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown field filter code = %d, body = %s, want 400", rec.Code, rec.Body.String())
	}
}

func TestStandardExtenderDeclaredFreshnessFromSnapshot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "snapshot.json")
	writeStandardSnapshot(t, path, []map[string]any{{
		"id": "card-declared", "node": "node-a", "slice_count": 4, "used_slices": 0,
		"memory_mib": 4096, "free_mib": 4096, "used_mib": 0,
		"declared_free_mib": 4096, "declared_sampled_at_millis": standardStamp - 500,
		"sampled_at_millis": standardStamp,
	}})
	h := NewHandler(reconcile.Gate{
		MarginMiB: 0, MaxAgeMillis: 1000, DeclaredMaxAgeMillis: 1000,
	}, metrics.New())
	h.now = func() int64 { return standardStamp }
	h.snapshotPath = path

	body := map[string]any{
		"Pod":       gpuPod("train", 1, 1024),
		"NodeNames": []string{"node-a"},
	}
	rec := postPath(t, h.Mux(), "/extender/filter", body)
	if rec.Code != http.StatusOK {
		t.Fatalf("standard filter code = %d, body = %s", rec.Code, rec.Body.String())
	}
	var result ExtenderFilterResult
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.NodeNames == nil || len(*result.NodeNames) != 1 || (*result.NodeNames)[0] != "node-a" {
		t.Fatalf("standard filter result = %+v, want node-a", result)
	}

	// Remove the declared timestamp: the same snapshot now fails the opt-in
	// declared freshness check with declared_stale.
	writeStandardSnapshot(t, path, []map[string]any{{
		"id": "card-declared", "node": "node-a", "slice_count": 4, "used_slices": 0,
		"memory_mib": 4096, "free_mib": 4096, "used_mib": 0,
		"declared_free_mib": 4096, "sampled_at_millis": standardStamp,
	}})
	rec = postPath(t, h.Mux(), "/extender/filter", body)
	if rec.Code != http.StatusOK {
		t.Fatalf("standard filter missing declared code = %d, body = %s", rec.Code, rec.Body.String())
	}
	result = ExtenderFilterResult{}
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.FailedNodes["node-a"] != reconcile.ReasonDeclaredStale {
		t.Fatalf("standard filter failed reason = %q, want declared_stale", result.FailedNodes["node-a"])
	}
}
