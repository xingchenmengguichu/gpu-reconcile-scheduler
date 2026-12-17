package admission

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func newCallerHandler(t *testing.T, callers []Caller) (*Handler, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := lease.OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(Config{
		Store:             store,
		Gate:              reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		AllowRequestCards: true,
		Callers:           callers,
		Now:               func() int64 { return 1500 },
	})
	if err != nil {
		t.Fatal(err)
	}
	return handler, path
}

func TestAdmissionCallerIdentityTenantAndOwnership(t *testing.T) {
	handler, path := newCallerHandler(t, []Caller{
		{Name: "scheduler-a", Token: "token-a", Tenants: []string{"team-a"}},
		{Name: "scheduler-b", Token: "token-b", Tenants: []string{"team-b"}},
	})
	mux := handler.Mux()
	card := testCard()

	if rec := doJSON(t, mux, http.MethodPost, "/admit", AdmitRequest{
		Pod: protocol.Pod{ID: "pod-no-token", Slices: 1, MemoryMiB: 1024, Tenant: "team-a"}, Card: card,
	}, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated admit code = %d, want 401", rec.Code)
	}
	if rec := doJSON(t, mux, http.MethodPost, "/admit", AdmitRequest{
		Pod: protocol.Pod{ID: "pod-bad-token", Slices: 1, MemoryMiB: 1024, Tenant: "team-a"}, Card: card,
	}, "token-unknown"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unknown caller code = %d, want 401", rec.Code)
	}
	if rec := doJSON(t, mux, http.MethodPost, "/admit", AdmitRequest{
		Pod: protocol.Pod{ID: "pod-wrong-tenant", Slices: 1, MemoryMiB: 1024, Tenant: "team-b"}, Card: card,
	}, "token-a"); rec.Code != http.StatusForbidden {
		t.Fatalf("tenant restriction code = %d, want 403", rec.Code)
	}

	rec := doJSON(t, mux, http.MethodPost, "/admit", AdmitRequest{
		Pod: protocol.Pod{ID: "pod-a", Slices: 1, MemoryMiB: 1024, Tenant: "team-a"}, Card: card,
	}, "token-a")
	if rec.Code != http.StatusOK {
		t.Fatalf("caller-a admit code = %d, body = %s", rec.Code, rec.Body.String())
	}
	var admitted LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &admitted); err != nil {
		t.Fatal(err)
	}
	if admitted.Lease.Caller != "scheduler-a" {
		t.Fatalf("lease caller = %q, want scheduler-a", admitted.Lease.Caller)
	}

	if rec := doJSON(t, mux, http.MethodPost, "/complete", LeaseIDRequest{LeaseID: admitted.Lease.ID}, "token-b"); rec.Code != http.StatusForbidden {
		t.Fatalf("complete by another caller code = %d, want 403, body = %s", rec.Code, rec.Body.String())
	}
	if rec := doJSON(t, mux, http.MethodPost, "/heartbeat", LeaseIDRequest{LeaseID: admitted.Lease.ID}, "token-b"); rec.Code != http.StatusForbidden {
		t.Fatalf("heartbeat by another caller code = %d, want 403, body = %s", rec.Code, rec.Body.String())
	}
	if rec := doJSON(t, mux, http.MethodPost, "/heartbeat", LeaseIDRequest{LeaseID: admitted.Lease.ID}, "token-a"); rec.Code != http.StatusOK {
		t.Fatalf("owner heartbeat code = %d, body = %s", rec.Code, rec.Body.String())
	}
	if rec := doJSON(t, mux, http.MethodPost, "/complete", LeaseIDRequest{LeaseID: admitted.Lease.ID}, "token-a"); rec.Code != http.StatusOK {
		t.Fatalf("owner complete code = %d, body = %s", rec.Code, rec.Body.String())
	}

	reopened, err := lease.OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := reopened.Manager().Get(admitted.Lease.ID)
	if !ok || got.Caller != "scheduler-a" || got.State != model.LeaseReleased {
		t.Fatalf("reopened lease = %+v", got)
	}
}

func TestAdmissionRequestIDIdempotency(t *testing.T) {
	handler, path := newCallerHandler(t, []Caller{{Name: "scheduler-a", Token: "token-a"}})
	mux := handler.Mux()
	card := testCard()
	req := AdmitRequest{
		Pod:       protocol.Pod{ID: "pod-idem", Slices: 1, MemoryMiB: 1024, Tenant: "team-a"},
		Card:      card,
		RequestID: "attempt-1",
	}
	rec := doJSON(t, mux, http.MethodPost, "/admit", req, "token-a")
	if rec.Code != http.StatusOK {
		t.Fatalf("first admit code = %d, body = %s", rec.Code, rec.Body.String())
	}
	var first LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &first); err != nil {
		t.Fatal(err)
	}
	if first.Replayed {
		t.Fatalf("first admit replayed = true")
	}
	revision := handler.store.Revision()

	rec = doJSON(t, mux, http.MethodPost, "/admit", req, "token-a")
	if rec.Code != http.StatusOK {
		t.Fatalf("replay admit code = %d, body = %s", rec.Code, rec.Body.String())
	}
	var replay LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &replay); err != nil {
		t.Fatal(err)
	}
	if !replay.Replayed || replay.Lease.ID != first.Lease.ID || replay.Lease.RequestID != "attempt-1" {
		t.Fatalf("replay response = %+v", replay)
	}
	if handler.store.Revision() != revision {
		t.Fatalf("idempotent replay changed revision from %d to %d", revision, handler.store.Revision())
	}

	conflict := req
	conflict.Pod.ID = "pod-other"
	if rec := doJSON(t, mux, http.MethodPost, "/admit", conflict, "token-a"); rec.Code != http.StatusConflict {
		t.Fatalf("request_id reuse code = %d, want 409, body = %s", rec.Code, rec.Body.String())
	}
	duplicate := req
	duplicate.RequestID = "attempt-2"
	if rec := doJSON(t, mux, http.MethodPost, "/admit", duplicate, "token-a"); rec.Code != http.StatusConflict {
		t.Fatalf("duplicate live pod code = %d, want 409, body = %s", rec.Code, rec.Body.String())
	}
	bad := req
	bad.RequestID = "contains space"
	if rec := doJSON(t, mux, http.MethodPost, "/admit", bad, "token-a"); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid request_id code = %d, want 400, body = %s", rec.Code, rec.Body.String())
	}
	tooLong := req
	tooLong.RequestID = strings.Repeat("x", 129)
	if rec := doJSON(t, mux, http.MethodPost, "/admit", tooLong, "token-a"); rec.Code != http.StatusBadRequest {
		t.Fatalf("oversized request_id code = %d, want 400, body = %s", rec.Code, rec.Body.String())
	}

	reopened, err := lease.OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	leases := reopened.Manager().List()
	if len(leases) != 1 || leases[0].RequestID != "attempt-1" {
		t.Fatalf("reopened leases = %+v", leases)
	}
}

func TestNewHandlerRejectsInvalidCallerConfig(t *testing.T) {
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name    string
		token   string
		callers []Caller
	}{
		{name: "token and callers", token: "secret", callers: []Caller{{Name: "a", Token: "a"}}},
		{name: "empty name", callers: []Caller{{Name: "", Token: "a"}}},
		{name: "reserved default name", callers: []Caller{{Name: "default", Token: "a"}}},
		{name: "empty token", callers: []Caller{{Name: "a", Token: ""}}},
		{name: "duplicate name", callers: []Caller{{Name: "a", Token: "a1"}, {Name: "a", Token: "a2"}}},
		{name: "duplicate token", callers: []Caller{{Name: "a", Token: "same"}, {Name: "b", Token: "same"}}},
		{name: "empty tenant", callers: []Caller{{Name: "a", Token: "a", Tenants: []string{""}}}},
		{name: "duplicate tenant", callers: []Caller{{Name: "a", Token: "a", Tenants: []string{"t", "t"}}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := NewHandler(Config{
				Store: store, AllowRequestCards: true, Token: tc.token, Callers: tc.callers,
			}); err == nil {
				t.Fatal("NewHandler accepted an invalid caller configuration")
			}
		})
	}
}

func TestLoadCallersFile(t *testing.T) {
	dir := t.TempDir()
	valid := filepath.Join(dir, "callers.json")
	if err := os.WriteFile(valid, []byte(`{"callers":[{"name":"scheduler-a","token":"token-a","tenants":["team-a"]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	callers, err := LoadCallersFile(valid)
	if err != nil {
		t.Fatal(err)
	}
	if len(callers) != 1 || callers[0].Name != "scheduler-a" || len(callers[0].Tenants) != 1 {
		t.Fatalf("loaded callers = %+v", callers)
	}
	for name, body := range map[string]string{
		"unknown field":  `{"callers":[],"extra":true}`,
		"duplicate":      `{"callers":[{"name":"a","token":"t"},{"name":"a","token":"u"}]}`,
		"empty":          `{"callers":[]}`,
		"trailing":       `{"callers":[{"name":"a","token":"t"}]}{}`,
		"trailing bytes": `{"callers":[{"name":"a","token":"t"}]} garbage`,
		"trailing json":  `{"callers":[{"name":"a","token":"t"}]} []`,
	} {
		path := filepath.Join(dir, strings.ReplaceAll(name, " ", "-")+".json")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadCallersFile(path); err == nil {
			t.Errorf("LoadCallersFile accepted %s config", name)
		}
	}
	if _, err := LoadCallersFile(filepath.Join(dir, "missing.json")); err == nil {
		t.Error("LoadCallersFile accepted a missing file")
	}
	if _, err := LoadCallersFile(""); err == nil {
		t.Error("LoadCallersFile accepted an empty path")
	}
}

func TestAdmissionStatusScopesLeasesToCallerTenants(t *testing.T) {
	handler, _ := newCallerHandler(t, []Caller{
		{Name: "scheduler-a", Token: "token-a", Tenants: []string{"team-a"}},
		{Name: "scheduler-b", Token: "token-b", Tenants: []string{"team-b"}},
	})
	mux := handler.Mux()
	card := testCard()
	for _, tc := range []struct {
		token, pod, tenant string
	}{
		{"token-a", "pod-a", "team-a"},
		{"token-b", "pod-b", "team-b"},
	} {
		rec := doJSON(t, mux, http.MethodPost, "/admit", AdmitRequest{
			Pod:  protocol.Pod{ID: tc.pod, Slices: 1, MemoryMiB: 1024, Tenant: tc.tenant},
			Card: card,
		}, tc.token)
		if rec.Code != http.StatusOK {
			t.Fatalf("admit %s code = %d, body = %s", tc.pod, rec.Code, rec.Body.String())
		}
	}

	for _, tc := range []struct {
		token, tenant, pod string
	}{
		{"token-a", "team-a", "pod-a"},
		{"token-b", "team-b", "pod-b"},
	} {
		rec := doJSON(t, mux, http.MethodGet, "/status", nil, tc.token)
		if rec.Code != http.StatusOK {
			t.Fatalf("status %s code = %d, body = %s", tc.token, rec.Code, rec.Body.String())
		}
		var status StatusResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
			t.Fatal(err)
		}
		if len(status.Leases) != 1 || status.Leases[0].Tenant != tc.tenant || status.Leases[0].PodID != tc.pod {
			t.Fatalf("status %s leases = %+v", tc.token, status.Leases)
		}
		if status.Live != 1 || status.Terminal != 0 {
			t.Fatalf("status %s counts = live %d terminal %d", tc.token, status.Live, status.Terminal)
		}
	}
}

func TestAdmissionNamedCallerCannotMutateUnownedLease(t *testing.T) {
	handler, _ := newCallerHandler(t, []Caller{
		{Name: "scheduler-a", Token: "token-a", Tenants: []string{"team-a"}},
	})
	store := handler.store
	pod := model.Pod{ID: "legacy-pod", Slices: 1, MemoryMiB: 1024, Tenant: "team-a"}
	placement := model.Placement{Node: "node-a", CardID: "card-a"}
	card := model.Card{
		ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096,
		DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096, MeasuredAtMillis: 1000,
	}
	created, replayed, err := store.AdmitWithOptions(pod, placement, card, 1100, lease.CreateOptions{RequestID: "legacy-req"})
	if err != nil || replayed {
		t.Fatalf("unowned lease create = %+v replayed=%v err=%v", created, replayed, err)
	}

	if rec := doJSON(t, handler.Mux(), http.MethodPost, "/complete", LeaseIDRequest{LeaseID: created.ID}, "token-a"); rec.Code != http.StatusForbidden {
		t.Fatalf("named caller transition of unowned lease code = %d, body = %s", rec.Code, rec.Body.String())
	}
	replay := AdmitRequest{
		Pod:       protocol.Pod{ID: "legacy-pod", Slices: 1, MemoryMiB: 1024, Tenant: "team-a"},
		Card:      protocol.Card{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096, DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096, MeasuredAtMillis: 1000},
		RequestID: "legacy-req",
	}
	if rec := doJSON(t, handler.Mux(), http.MethodPost, "/admit", replay, "token-a"); rec.Code != http.StatusForbidden {
		t.Fatalf("named caller replay of unowned lease code = %d, body = %s", rec.Code, rec.Body.String())
	}

	admin, err := NewHandler(Config{
		Store:             store,
		Gate:              reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		AllowRequestCards: true,
		Token:             "shared",
		Now:               func() int64 { return 1500 },
	})
	if err != nil {
		t.Fatal(err)
	}
	if rec := doJSON(t, admin.Mux(), http.MethodPost, "/complete", LeaseIDRequest{LeaseID: created.ID}, "shared"); rec.Code != http.StatusOK {
		t.Fatalf("shared-token transition of unowned lease code = %d, body = %s", rec.Code, rec.Body.String())
	}
}
