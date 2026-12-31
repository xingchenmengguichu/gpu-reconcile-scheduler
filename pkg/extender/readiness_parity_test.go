package extender

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func timedStandardHandler(t *testing.T, path string, maxAge int64) *Handler {
	t.Helper()
	h := NewHandler(reconcile.Gate{MarginMiB: 0, MaxAgeMillis: maxAge}, metrics.New())
	h.snapshotPath = path
	return h
}

// overviewReadinessFor returns the /readyz status and the overview readiness
// object for one handler so tests can assert that both surfaces agree.
func overviewReadinessFor(t *testing.T, h *Handler) (int, map[string]any) {
	t.Helper()
	readyRec := readyStatus(t, h)
	overviewRec := adminRequest(t, h.AdminMux("secret"), http.MethodGet, "/admin/overview", "")
	if overviewRec.Code != http.StatusOK {
		t.Fatalf("overview status = %d, body = %s", overviewRec.Code, overviewRec.Body.String())
	}
	body := decodeAdminState(t, overviewRec)
	readiness, ok := body["readiness"].(map[string]any)
	if !ok {
		t.Fatalf("overview readiness = %v, want object", body["readiness"])
	}
	return readyRec.Code, readiness
}

func assertReadinessParity(t *testing.T, h *Handler, wantReady bool, reasonPart string) map[string]any {
	t.Helper()
	readyCode, readiness := overviewReadinessFor(t, h)
	wantCode := http.StatusOK
	wantState := "ready"
	if !wantReady {
		wantCode = http.StatusServiceUnavailable
		wantState = "not_ready"
	}
	if readyCode != wantCode {
		t.Fatalf("/readyz status = %d, want %d", readyCode, wantCode)
	}
	if readiness["ready"] != wantReady || readiness["state"] != wantState {
		t.Fatalf("overview readiness = %v, want ready=%v state=%s", readiness, wantReady, wantState)
	}
	if reasonPart != "" {
		reason, _ := readiness["reason"].(string)
		if !strings.Contains(reason, reasonPart) {
			t.Fatalf("overview readiness reason = %q, want substring %q", reason, reasonPart)
		}
		readyRec := readyStatus(t, h)
		if !strings.Contains(readyRec.Body.String(), reasonPart) {
			t.Fatalf("/readyz body = %q, want substring %q", readyRec.Body.String(), reasonPart)
		}
	}
	return readiness
}

func overviewTelemetryFor(t *testing.T, h *Handler) map[string]any {
	t.Helper()
	rec := adminRequest(t, h.AdminMux("secret"), http.MethodGet, "/admin/overview", "")
	body := decodeAdminState(t, rec)
	telemetry, ok := body["telemetry"].(map[string]any)
	if !ok {
		t.Fatalf("overview telemetry = %v, want object", body["telemetry"])
	}
	return telemetry
}

func TestOverviewReadinessMatchesReadyzWhenAllCardsStale(t *testing.T) {
	path := standardSnapshot(t, []map[string]any{
		standardCard("card-a", "node-a", 0, 10240, 10240, 0),
	})
	h := timedStandardHandler(t, path, 1000)
	h.now = func() int64 { return standardStamp + 5000 }
	assertReadinessParity(t, h, false, "stale")
	telemetry := overviewTelemetryFor(t, h)
	if telemetry["fresh_cards"] != float64(0) || telemetry["stale_cards"] != float64(1) {
		t.Fatalf("telemetry = %v, want 0 fresh and 1 stale", telemetry)
	}
}

func TestOverviewReadinessMatchesReadyzAfterOwnershipFilter(t *testing.T) {
	path := standardSnapshot(t, []map[string]any{
		ownershipStandardSnapshotCard("card-lease", "node-lease", "GPU-LEASE", "0000:01:00.0"),
		ownershipStandardSnapshotCard("card-dra", "node-dra", "GPU-DRA", "0000:02:00.0"),
	})
	h := timedStandardHandler(t, path, 1000)
	if err := h.ConfigureOwnership(extenderOwnershipPolicy(t)); err != nil {
		t.Fatal(err)
	}
	h.now = func() int64 { return standardStamp }

	// One fresh lease card remains after filtering: both surfaces are ready and
	// telemetry counts only the eligible card.
	assertReadinessParity(t, h, true, "")
	telemetry := overviewTelemetryFor(t, h)
	if telemetry["fresh_cards"] != float64(1) || telemetry["stale_cards"] != float64(0) {
		t.Fatalf("telemetry = %v, want 1 fresh eligible card", telemetry)
	}

	// Only a DRA-owned card remains: both surfaces report no eligible cards.
	draOnly := standardSnapshot(t, []map[string]any{
		ownershipStandardSnapshotCard("card-dra", "node-dra", "GPU-DRA", "0000:02:00.0"),
	})
	draHandler := timedStandardHandler(t, draOnly, 1000)
	if err := draHandler.ConfigureOwnership(extenderOwnershipPolicy(t)); err != nil {
		t.Fatal(err)
	}
	draHandler.now = func() int64 { return standardStamp }
	assertReadinessParity(t, draHandler, false, "no eligible")
	telemetry = overviewTelemetryFor(t, draHandler)
	if telemetry["fresh_cards"] != float64(0) || telemetry["stale_cards"] != float64(0) {
		t.Fatalf("telemetry after filtering = %v, want 0 cards", telemetry)
	}
}

func TestOverviewReadinessUsesHandlerClock(t *testing.T) {
	path := standardSnapshot(t, []map[string]any{
		standardCard("card-a", "node-a", 0, 10240, 10240, 0),
	})
	h := timedStandardHandler(t, path, 1000)

	h.now = func() int64 { return standardStamp }
	assertReadinessParity(t, h, true, "")

	// Moving the handler clock past the max age makes the same snapshot stale
	// on both surfaces.
	h.now = func() int64 { return standardStamp + 1001 }
	assertReadinessParity(t, h, false, "stale")
}

func TestOverviewReadinessMatchesReadyzForFreshSnapshot(t *testing.T) {
	now := time.Now().UnixMilli()
	card := standardCard("card-a", "node-a", 0, 10240, 10240, 0)
	card["sampled_at_millis"] = now
	path := writeTimedSnapshot(t, []map[string]any{card}, now)
	h := NewHandler(reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 10_000}, metrics.New())
	h.snapshotPath = path
	h.now = func() int64 { return now }
	assertReadinessParity(t, h, true, "")
}

func TestOverviewReadinessMatchesStrictFreshnessFailures(t *testing.T) {
	path := standardSnapshot(t, []map[string]any{
		standardCard("card-a", "node-a", 0, 10240, 10240, 0),
	})

	t.Run("zero decision clock", func(t *testing.T) {
		h := timedStandardHandler(t, path, 1000)
		h.now = func() int64 { return 0 }
		h.requireFreshness = true
		assertReadinessParity(t, h, false, "positive decision clock")
	})

	t.Run("zero max age", func(t *testing.T) {
		h := timedStandardHandler(t, path, 0)
		h.now = func() int64 { return standardStamp }
		h.requireFreshness = true
		assertReadinessParity(t, h, false, "max age > 0")
	})
}
