package admission

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestReserveSelectionZoneFilter(t *testing.T) {
	cardA := selectionCard("card-a", 8192)
	cardB := selectionCard("card-b", 8192)
	cardB.Node = "node-b"
	devices := StaticDeviceSource{
		selectionDevice("node-a", "gpu-0", "card-a"),
		selectionDevice("node-b", "gpu-1", "card-b"),
	}
	handler, _, _ := newSelectionHandler(t, []model.Card{cardA, cardB}, devices, func(cfg *Config) {
		cfg.NodeZones = map[string]string{"node-a": "zone-a", "node-b": "zone-b"}
	})
	mux := handler.Mux()

	request := selectionRequest("ns/pod-b", "ns/claim-b", "allocation-b", "request-b")
	request.Zone = "zone-b"
	selected := decodeLeaseResponse(t, doJSON(t, mux, http.MethodPost, "/reserve-selection", request, ""))
	if selected.Lease.Node != "node-b" || selected.Lease.CardID != "card-b" || selected.Lease.DeviceID != "node-b/gpu-1" {
		t.Fatalf("zone-b selection = %+v", selected.Lease)
	}

	second := selectionRequest("ns/pod-c", "ns/claim-c", "allocation-c", "request-c")
	second.Zone = "zone-a"
	next := decodeLeaseResponse(t, doJSON(t, mux, http.MethodPost, "/reserve-selection", second, ""))
	if next.Lease.Node != "node-a" || next.Lease.CardID != "card-a" {
		t.Fatalf("zone-a selection = %+v", next.Lease)
	}

	missing := selectionRequest("ns/pod-d", "ns/claim-d", "allocation-d", "request-d")
	missing.Zone = "zone-c"
	rec := doJSON(t, mux, http.MethodPost, "/reserve-selection", missing, "")
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "zone-c") {
		t.Fatalf("unknown zone status=%d body=%s, want 409", rec.Code, rec.Body.String())
	}
}

func TestReserveSelectionZoneRequiresCatalog(t *testing.T) {
	handler, _, _ := newSelectionHandler(t, []model.Card{selectionCard("card-a", 8192)}, StaticDeviceSource{
		selectionDevice("node-a", "gpu-0", "card-a"),
	}, nil)
	request := selectionRequest("ns/pod-a", "ns/claim-a", "allocation-a", "request-a")
	request.Zone = "zone-a"
	rec := doJSON(t, handler.Mux(), http.MethodPost, "/reserve-selection", request, "")
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "zone filtering is not configured") {
		t.Fatalf("unconfigured zone status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestCardsViewIncludesConfiguredZone(t *testing.T) {
	cardA := selectionCard("card-a", 8192)
	cardB := selectionCard("card-b", 8192)
	cardB.Node = "node-b"
	handler, _, _ := newSelectionHandler(t, []model.Card{cardA, cardB}, nil, func(cfg *Config) {
		cfg.NodeZones = map[string]string{"node-a": "zone-a", "node-b": "zone-b"}
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/cards", nil)
	handler.Mux().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /cards status = %d body = %s", rec.Code, rec.Body.String())
	}
	var response CardsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if len(response.Cards) != 2 || response.Cards[0].Zone != "zone-a" || response.Cards[1].Zone != "zone-b" {
		t.Fatalf("cards view = %+v", response.Cards)
	}
}

func TestLoadNodeZonesFileStrictValidation(t *testing.T) {
	dir := t.TempDir()
	validPath := filepath.Join(dir, "zones.json")
	if err := os.WriteFile(validPath, []byte(`{"zones":{"node-a":"zone-a","node-b":"zone-b"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	zones, err := LoadNodeZonesFile(validPath)
	if err != nil || zones["node-a"] != "zone-a" || zones["node-b"] != "zone-b" {
		t.Fatalf("LoadNodeZonesFile = %+v, %v", zones, err)
	}
	for name, body := range map[string]string{
		"unknown field": `{"zones":{"node-a":"zone-a"},"extra":true}`,
		"empty zone":    `{"zones":{"node-a":""}}`,
		"space zone":    `{"zones":{"node-a":" zone-a"}}`,
		"control zone":  `{"zones":{"node-a":"zone\u0001"}}`,
		"trailing":      `{"zones":{"node-a":"zone-a"}} {}`,
	} {
		path := filepath.Join(dir, strings.ReplaceAll(name, " ", "-")+".json")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadNodeZonesFile(path); err == nil {
			t.Fatalf("%s: LoadNodeZonesFile accepted invalid file", name)
		}
	}
}
