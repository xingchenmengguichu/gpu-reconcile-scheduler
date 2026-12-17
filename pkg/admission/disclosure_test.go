package admission

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func TestAdmissionNamedCallerDisclosureMinimized(t *testing.T) {
	handler, _ := newCallerHandler(t, []Caller{
		{Name: "scheduler-a", Token: "token-a", Tenants: []string{"team-a"}},
		{Name: "scheduler-b", Token: "token-b", Tenants: []string{"team-b"}},
		{Name: "observer", Token: "token-o"},
	})
	mux := handler.Mux()
	card := testCard()
	rec := doJSON(t, mux, http.MethodPost, "/admit", AdmitRequest{
		Pod:  protocol.Pod{ID: "pod-a", Slices: 1, MemoryMiB: 1024, Tenant: "team-a"},
		Card: card,
	}, "token-a")
	if rec.Code != http.StatusOK {
		t.Fatalf("admit code = %d, body = %s", rec.Code, rec.Body.String())
	}
	var admitted LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &admitted); err != nil {
		t.Fatal(err)
	}
	leaseID := admitted.Lease.ID

	// A foreign lease ID and a nonexistent lease ID must look the same to a
	// named caller.
	foreign := doJSON(t, mux, http.MethodPost, "/complete", LeaseIDRequest{LeaseID: leaseID}, "token-b")
	missing := doJSON(t, mux, http.MethodPost, "/complete", LeaseIDRequest{LeaseID: "lease-does-not-exist"}, "token-b")
	if foreign.Code != http.StatusForbidden || missing.Code != http.StatusForbidden {
		t.Fatalf("foreign/missing status = %d/%d, want 403/403; bodies = %s / %s",
			foreign.Code, missing.Code, foreign.Body.String(), missing.Body.String())
	}
	if !strings.Contains(missing.Body.String(), "not allowed to mutate") || strings.Contains(missing.Body.String(), "unknown lease") {
		t.Fatalf("missing lease response leaks existence: %s", missing.Body.String())
	}
	normalizedForeign := strings.ReplaceAll(foreign.Body.String(), leaseID, "<id>")
	normalizedMissing := strings.ReplaceAll(missing.Body.String(), "lease-does-not-exist", "<id>")
	if normalizedForeign != normalizedMissing {
		t.Fatalf("foreign and missing responses differ: %q vs %q", foreign.Body.String(), missing.Body.String())
	}

	// A duplicate-pod conflict must not disclose the existing lease ID.
	dup := doJSON(t, mux, http.MethodPost, "/admit", AdmitRequest{
		Pod:  protocol.Pod{ID: "pod-a", Slices: 1, MemoryMiB: 1024, Tenant: "team-b"},
		Card: testCard(),
	}, "token-b")
	if dup.Code != http.StatusConflict {
		t.Fatalf("duplicate pod code = %d, body = %s", dup.Code, dup.Body.String())
	}
	if strings.Contains(dup.Body.String(), leaseID) {
		t.Fatalf("duplicate pod conflict leaked lease ID %q: %s", leaseID, dup.Body.String())
	}
	if !strings.Contains(dup.Body.String(), "already has a live lease") {
		t.Fatalf("duplicate pod conflict = %s", dup.Body.String())
	}

	// Tenant allow-lists scope /status; an empty tenant list keeps the full
	// view but does not grant ownership of another caller's lease.
	statusB := doJSON(t, mux, http.MethodGet, "/status", nil, "token-b")
	var scoped StatusResponse
	if err := json.Unmarshal(statusB.Body.Bytes(), &scoped); err != nil {
		t.Fatal(err)
	}
	if len(scoped.Leases) != 0 || scoped.Live != 0 {
		t.Fatalf("tenant-b status = %+v, want empty", scoped)
	}
	statusObserver := doJSON(t, mux, http.MethodGet, "/status", nil, "token-o")
	var full StatusResponse
	if err := json.Unmarshal(statusObserver.Body.Bytes(), &full); err != nil {
		t.Fatal(err)
	}
	if len(full.Leases) != 1 || full.Live != 1 || full.Leases[0].ID != leaseID {
		t.Fatalf("observer status = %+v, want the live lease", full)
	}
	if rec := doJSON(t, mux, http.MethodPost, "/complete", LeaseIDRequest{LeaseID: leaseID}, "token-o"); rec.Code != http.StatusForbidden {
		t.Fatalf("empty-tenant named caller complete code = %d, want 403", rec.Code)
	}
}

func TestSharedTokenIsAdminCompatibilityMode(t *testing.T) {
	handler, _ := newCallerHandler(t, []Caller{
		{Name: "scheduler-a", Token: "token-a", Tenants: []string{"team-a"}},
		{Name: "scheduler-b", Token: "token-b", Tenants: []string{"team-b"}},
	})
	mux := handler.Mux()
	rec := doJSON(t, mux, http.MethodPost, "/admit", AdmitRequest{
		Pod:  protocol.Pod{ID: "pod-b", Slices: 1, MemoryMiB: 1024, Tenant: "team-b"},
		Card: testCard(),
	}, "token-b")
	if rec.Code != http.StatusOK {
		t.Fatalf("named admit code = %d, body = %s", rec.Code, rec.Body.String())
	}
	var admitted LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &admitted); err != nil {
		t.Fatal(err)
	}

	admin, err := NewHandler(Config{
		Store:             handler.store,
		Gate:              reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		AllowRequestCards: true,
		Token:             "shared",
		Now:               func() int64 { return 1500 },
	})
	if err != nil {
		t.Fatal(err)
	}
	adminMux := admin.Mux()
	status := doJSON(t, adminMux, http.MethodGet, "/status", nil, "shared")
	if status.Code != http.StatusOK {
		t.Fatalf("shared status code = %d, body = %s", status.Code, status.Body.String())
	}
	var full StatusResponse
	if err := json.Unmarshal(status.Body.Bytes(), &full); err != nil {
		t.Fatal(err)
	}
	if len(full.Leases) != 1 || full.Leases[0].ID != admitted.Lease.ID || full.Live != 1 {
		t.Fatalf("shared status = %+v, want full live view", full)
	}
	if rec := doJSON(t, adminMux, http.MethodPost, "/complete", LeaseIDRequest{LeaseID: admitted.Lease.ID}, "shared"); rec.Code != http.StatusOK {
		t.Fatalf("shared complete of foreign lease code = %d, body = %s", rec.Code, rec.Body.String())
	}
	if rec := doJSON(t, adminMux, http.MethodPost, "/complete", LeaseIDRequest{LeaseID: "lease-missing"}, "shared"); rec.Code != http.StatusNotFound {
		t.Fatalf("shared unknown lease code = %d, want 404", rec.Code)
	}
	if rec := doJSON(t, adminMux, http.MethodPost, "/admit", AdmitRequest{
		Pod:  protocol.Pod{ID: "pod-other-tenant", Slices: 1, MemoryMiB: 1024, Tenant: "team-other"},
		Card: testCard(),
	}, "shared"); rec.Code != http.StatusOK {
		t.Fatalf("shared admit for any tenant code = %d, body = %s", rec.Code, rec.Body.String())
	}
}
