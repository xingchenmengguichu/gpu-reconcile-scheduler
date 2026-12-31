package admission

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestCatalogEndpointReconcilesCardsAndLiveLeases(t *testing.T) {
	cardA := model.Card{
		ID: "card-a", Node: "node-a", UUID: "GPU-A", PCIAddress: "0000:01:00.0",
		Form: model.FormTimeSlice, SliceCount: 4, UsedSlices: 1,
		MemoryMiB: 8192, DeclaredFreeMiB: 7168, DeclaredKnown: true,
		DeclaredSource: model.DeclaredSourceAllocator, AllocatorID: "allocator-a",
		AllocatorEpoch: 2, AllocatorSequence: 5, DeclaredSampledAtMillis: 1400,
		MeasuredFreeMiB: 6144, MeasuredUsedMiB: 2048, MeasuredAtMillis: 1400,
		MeasuredUsedSlices: 2, MeasuredSliceKnown: true,
	}
	cardB := model.Card{
		ID: "card-b", Node: "node-b", Form: model.FormWhole, SliceCount: 1,
		MemoryMiB: 4096, DeclaredFreeMiB: 4096, DeclaredKnown: true,
		DeclaredSource:  model.DeclaredSourceStaticCapacity,
		MeasuredFreeMiB: 4096, MeasuredUsedMiB: 0, MeasuredAtMillis: 1400,
	}
	handler, _ := newReadOnlyViewHandler(t, []model.Card{cardB, cardA}, nil, func(cfg *Config) {
		cfg.NodeZones = map[string]string{"node-a": "zone-a", "node-b": "zone-b"}
	})
	mux := handler.Mux()
	if rec := doJSON(t, mux, http.MethodPost, "/reserve", AdmitRequest{
		Pod:       protocol.Pod{ID: "ns/pod-card-a", Slices: 2, MemoryMiB: 2048},
		CardID:    "card-a",
		Node:      "node-a",
		RequestID: "reserve-card-a",
	}, "owner-token"); rec.Code != http.StatusOK {
		t.Fatalf("reserve card-a = %d %s", rec.Code, rec.Body.String())
	}

	rec := doJSON(t, mux, http.MethodGet, "/catalog", nil, "readonly-token")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /catalog = %d %s", rec.Code, rec.Body.String())
	}
	var response CatalogResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	snapshot := response.Catalog
	if snapshot.GeneratedAtMillis != 1500 || len(snapshot.Entries) != 2 || len(snapshot.Differences) != 0 {
		t.Fatalf("catalog snapshot = %+v", snapshot)
	}
	first := snapshot.Entries[0]
	if first.Cluster != "local" || first.Node != "node-a" || first.Zone != "zone-a" || first.CardID != "card-a" ||
		first.Status != "ok" || !first.DeclaredPresent || !first.MeasuredPresent || first.DeclaredStale || first.MeasuredStale ||
		first.DeclaredFreeMiB != 7168 || first.MeasuredFreeMiB != 6144 || first.MeasuredUsedMiB != 2048 ||
		first.GapMiB != 1024 || first.AvailableFreeMiB != 6144 ||
		first.DeclaredFreeSlices != 3 || first.MeasuredUsedSlices != 2 || !first.MeasuredSliceKnown ||
		first.AvailableFreeSlices != 2 || first.LeaseMemoryMiB != 2048 || first.LeaseSlices != 2 ||
		first.LeaseMemoryDifferenceMiB != 0 || first.LeaseSliceDifference != 0 || len(first.Conflicts) != 0 {
		t.Fatalf("card-a entry = %+v", first)
	}
	second := snapshot.Entries[1]
	if second.Node != "node-b" || second.Zone != "zone-b" || second.CardID != "card-b" ||
		second.Status != "ok" || second.DeclaredStale || second.DeclaredFreeMiB != 4096 ||
		second.AvailableFreeMiB != 4096 || second.AvailableFreeSlices != 0 || second.MeasuredSliceKnown {
		t.Fatalf("card-b static entry = %+v", second)
	}
	if snapshot.Summary.Total != 2 || snapshot.Summary.OK != 2 || snapshot.Summary.AvailableFreeMiB != 10240 ||
		snapshot.Summary.PositiveGapEntries != 1 || snapshot.Summary.Conflicts != 0 {
		t.Fatalf("catalog summary = %+v", snapshot.Summary)
	}
	body := rec.Body.String()
	for _, forbidden := range []string{"tenant", "caller", "pod_id", "claim_id", "allocation_id"} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("GET /catalog leaked %q: %s", forbidden, body)
		}
	}

	if rec := doJSON(t, mux, http.MethodGet, "/catalog", nil, "owner-token"); rec.Code != http.StatusOK {
		t.Fatalf("owner GET /catalog = %d %s", rec.Code, rec.Body.String())
	}
	for _, testCase := range []struct {
		name   string
		token  string
		method string
		path   string
		want   int
		allow  string
	}{
		{name: "tenant scoped", token: "tenant-token", method: http.MethodGet, path: "/catalog", want: http.StatusForbidden},
		{name: "observer", token: "observer-token", method: http.MethodGet, path: "/catalog", want: http.StatusForbidden},
		{name: "unauthenticated", token: "", method: http.MethodGet, path: "/catalog", want: http.StatusUnauthorized},
		{name: "wrong method", token: "readonly-token", method: http.MethodPost, path: "/catalog", want: http.StatusMethodNotAllowed, allow: http.MethodGet},
		{name: "query rejected", token: "readonly-token", method: http.MethodGet, path: "/catalog?node=node-a", want: http.StatusBadRequest},
	} {
		rec := doJSON(t, mux, testCase.method, testCase.path, nil, testCase.token)
		if rec.Code != testCase.want {
			t.Fatalf("%s = %d %s, want %d", testCase.name, rec.Code, rec.Body.String(), testCase.want)
		}
		if testCase.allow != "" && rec.Header().Get("Allow") != testCase.allow {
			t.Fatalf("%s Allow = %q, want %q", testCase.name, rec.Header().Get("Allow"), testCase.allow)
		}
	}
	withBody := httptest.NewRequest(http.MethodGet, "/catalog", strings.NewReader(`{}`))
	withBody.Header.Set("Authorization", "Bearer readonly-token")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, withBody)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("GET /catalog with body = %d %s, want 400", rec.Code, rec.Body.String())
	}
}

func TestCatalogEndpointUnavailableBranches(t *testing.T) {
	card := model.Card{
		ID: "card-a", Node: "node-a", Form: model.FormWhole, SliceCount: 1,
		MemoryMiB: 4096, DeclaredFreeMiB: 4096, DeclaredKnown: true,
		DeclaredSource:  model.DeclaredSourceStaticCapacity,
		MeasuredFreeMiB: 4096, MeasuredAtMillis: 1000,
	}
	t.Run("missing card source", func(t *testing.T) {
		handler, _ := newReadOnlyViewHandler(t, []model.Card{card}, nil, func(cfg *Config) {
			cfg.Cards = nil
			cfg.AllowRequestCards = true
		})
		rec := doJSON(t, handler.Mux(), http.MethodGet, "/catalog", nil, "readonly-token")
		if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "card source") {
			t.Fatalf("missing source = %d %s", rec.Code, rec.Body.String())
		}
	})
	t.Run("zero gate max age", func(t *testing.T) {
		handler, _ := newReadOnlyViewHandler(t, []model.Card{card}, nil, func(cfg *Config) {
			cfg.Gate.MaxAgeMillis = 0
		})
		rec := doJSON(t, handler.Mux(), http.MethodGet, "/catalog", nil, "readonly-token")
		if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "max age") {
			t.Fatalf("zero max age = %d %s", rec.Code, rec.Body.String())
		}
	})
	t.Run("invalid card source sample", func(t *testing.T) {
		invalid := card
		invalid.Form = ""
		handler, _ := newReadOnlyViewHandler(t, []model.Card{invalid}, nil, nil)
		rec := doJSON(t, handler.Mux(), http.MethodGet, "/catalog", nil, "readonly-token")
		if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "catalog reconciliation") {
			t.Fatalf("invalid sample = %d %s", rec.Code, rec.Body.String())
		}
	})
}
