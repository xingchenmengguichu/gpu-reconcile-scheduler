package extender

import (
	"bytes"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/telemetry"
)

func TestValidateCardRejectsOverflowingMemorySplit(t *testing.T) {
	card := protocol.Card{
		ID: "card-a", Node: "node-a", SliceCount: 4,
		MemoryMiB: math.MaxInt64, DeclaredFreeMiB: math.MaxInt64,
		MeasuredFreeMiB: math.MaxInt64, MeasuredUsedMiB: math.MaxInt64,
	}
	if err := validateCard(card); err == nil {
		t.Fatal("validateCard accepted an overflowing memory split")
	}
}

func TestAdminTelemetryRejectsStaleSnapshot(t *testing.T) {
	h := NewHandler(reconcile.Gate{}, nil)
	h.snapshotDir = t.TempDir()
	mux := h.AdminMux("secret")
	now := time.Now().UnixMilli()
	post := func(sampled int64, free int64) *httptest.ResponseRecorder {
		body, err := json.Marshal(map[string]any{
			"sampled_at_millis": sampled,
			"cards": []map[string]any{{
				"id": "card-a", "node": "node-a", "slice_count": 4,
				"memory_mib": 8192, "free_mib": free, "used_mib": 8192 - free,
				"sampled_at_millis": sampled,
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/admin/telemetry?node=node-a", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer secret")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	if rec := post(now-1000, 6144); rec.Code != http.StatusOK {
		t.Fatalf("new snapshot status = %d, body=%s", rec.Code, rec.Body.String())
	}
	if rec := post(now-2000, 1024); rec.Code != http.StatusConflict {
		t.Fatalf("older snapshot status = %d, want 409, body=%s", rec.Code, rec.Body.String())
	}
	if rec := post(now-1000, 2048); rec.Code != http.StatusConflict {
		t.Fatalf("same-timestamp snapshot status = %d, want 409, body=%s", rec.Code, rec.Body.String())
	}
	path := filepath.Join(h.snapshotDir, nodeFileName("node-a"))
	cards, _, err := telemetry.Load(path, now, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(cards) != 1 || cards[0].MeasuredFreeMiB != 6144 {
		t.Fatalf("stored snapshot was overwritten: %+v", cards)
	}
}

func TestStandardCatalogDoesNotFreezeFutureStaleness(t *testing.T) {
	dir := t.TempDir()
	future := time.Now().Add(time.Minute).UnixMilli()
	writeStandardSnapshot(t, filepath.Join(dir, "node-a.json"), []map[string]any{{
		"id": "card-a", "node": "node-a", "slice_count": 4,
		"memory_mib": 8192, "free_mib": 6144, "used_mib": 2048,
		"sampled_at_millis": future,
	}})
	h := NewHandler(reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 10_000}, nil)
	h.snapshotDir = dir
	catalog, err := h.standardCatalog()
	if err != nil {
		t.Fatal(err)
	}
	card := catalog["node-a"][0]
	if card.Stale {
		t.Fatalf("catalog froze future staleness: %+v", card)
	}
	if !cardStaleForGate(card, h.standardGate()) {
		t.Fatal("future sample is not rejected by the dynamic gate staleness check")
	}
}
