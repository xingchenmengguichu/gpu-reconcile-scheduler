package client

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func testCard() protocol.Card {
	return protocol.Card{
		ID: "card-a", Node: "node-a", SliceCount: 2, MemoryMiB: 2048,
		DeclaredFreeMiB: 2048, MeasuredFreeMiB: 2048, MeasuredUsedMiB: 0,
		MeasuredAtMillis: 1000,
	}
}

func newServer(t *testing.T) (*httptest.Server, string) {
	t.Helper()
	journal := filepath.Join(t.TempDir(), "leases.json")
	store, err := lease.OpenStore(journal)
	if err != nil {
		t.Fatal(err)
	}
	now := int64(1500)
	handler, err := admission.NewHandler(admission.Config{
		Store:             store,
		Gate:              reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		AllowRequestCards: true,
		Token:             "secret",
		Now:               func() int64 { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler.Mux())
	t.Cleanup(server.Close)
	return server, journal
}

func TestClientRejectsInvalidConfig(t *testing.T) {
	for _, base := range []string{
		"", "not-a-url", "ftp://example.invalid", "http://user:pass@example.test",
		"http://example.test?x=1", "http://example.test/#frag", "http://:80", "http:///path",
	} {
		if _, err := New(base, ""); err == nil {
			t.Errorf("New(%q) succeeded, want error", base)
		}
	}
}

func TestClientRejectsRedirects(t *testing.T) {
	var targetHits int
	var targetAuth string
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits++
		targetAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(target.Close)
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/status", http.StatusTemporaryRedirect)
	}))
	t.Cleanup(redirect.Close)
	c, err := NewWithConfig(Config{BaseURL: redirect.URL, Token: "secret", HTTPClient: &http.Client{}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Status(context.Background())
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusTemporaryRedirect {
		t.Fatalf("redirect status error = %v, want 307 APIError", err)
	}
	if targetHits != 0 || targetAuth != "" {
		t.Fatalf("redirect was followed: hits=%d auth=%q", targetHits, targetAuth)
	}
}

func TestClientRejectsEmptyOrUnknownJSONResponses(t *testing.T) {
	for name, body := range map[string]string{
		"empty":          "",
		"unknown field":  `{"leaves":[]}`,
		"trailing value": `{"epoch":1}{}`,
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, body)
			}))
			defer server.Close()
			c, err := New(server.URL, "")
			if err != nil {
				t.Fatal(err)
			}
			status, err := c.Status(context.Background())
			if err == nil {
				t.Fatalf("Status accepted %s response: %+v", name, status)
			}
		})
	}
	// Ready has no response body to decode and still accepts an empty 204.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	c, err := New(server.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Ready(context.Background()); err != nil {
		t.Fatalf("Ready rejected 204: %v", err)
	}
}

func TestClientExposesCommitUncertainCode(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `{"error":"lease: journal committed but directory sync failed","code":"commit_uncertain"}`)
	}))
	defer server.Close()
	c, err := New(server.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Admit(context.Background(), admission.AdmitRequest{})
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("error = %v, want *APIError", err)
	}
	if apiErr.StatusCode != http.StatusInternalServerError || apiErr.Code != admission.ErrorCodeCommitUncertain {
		t.Fatalf("api error = %+v, want 500 with commit_uncertain code", apiErr)
	}
	if !apiErr.IsCommitUncertain() {
		t.Fatal("APIError.IsCommitUncertain = false, want true")
	}
	if apiErr.Message != "lease: journal committed but directory sync failed" {
		t.Fatalf("api error message = %q", apiErr.Message)
	}

	legacy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_, _ = io.WriteString(w, `{"error":"conflict"}`)
	}))
	defer legacy.Close()
	legacyClient, err := New(legacy.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	_, err = legacyClient.Admit(context.Background(), admission.AdmitRequest{})
	var legacyErr *APIError
	if !errors.As(err, &legacyErr) || legacyErr.Code != "" || legacyErr.IsCommitUncertain() {
		t.Fatalf("legacy api error = %+v, want empty code", legacyErr)
	}
}

func TestClientLifecycleAndErrors(t *testing.T) {
	server, journal := newServer(t)
	ctx := context.Background()

	unauth, err := New(server.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := unauth.Ready(ctx); err != nil {
		t.Fatalf("Ready without token: %v", err)
	}
	_, err = unauth.Status(ctx)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status error = %v, want 401 APIError", err)
	}

	wrong, err := New(server.URL, "wrong")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := wrong.Status(ctx); !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong-token status error = %v, want 401 APIError", err)
	}

	c, err := New(server.URL, "secret")
	if err != nil {
		t.Fatal(err)
	}
	pod := model.Pod{ID: "pod-remote", Slices: 1, MemoryMiB: 1024, Tenant: "team-a"}
	request := admission.AdmitRequest{
		Pod:       protocol.Pod{ID: pod.ID, Slices: pod.Slices, MemoryMiB: pod.MemoryMiB, Tenant: pod.Tenant, Sensitive: pod.Sensitive},
		Card:      testCard(),
		RequestID: "client-1",
	}
	reserved, err := c.Reserve(ctx, request)
	if err != nil {
		t.Fatalf("reserve: %v", err)
	}
	if reserved.Lease.State != string(model.LeasePending) || reserved.Lease.RequestID != "client-1" || reserved.Lease.Caller != "default" {
		t.Fatalf("reserved = %+v", reserved)
	}
	replay, err := c.Reserve(ctx, request)
	if err != nil {
		t.Fatalf("reserve replay: %v", err)
	}
	if !replay.Replayed || replay.Lease.ID != reserved.Lease.ID {
		t.Fatalf("reserve replay = %+v", replay)
	}

	activated, err := c.ActivateLease(ctx, reserved.Lease.ID)
	if err != nil {
		t.Fatalf("activate: %v", err)
	}
	if activated.State != model.LeaseActive {
		t.Fatalf("activated state = %q", activated.State)
	}
	heartbeat, err := c.HeartbeatLease(ctx, reserved.Lease.ID)
	if err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	if heartbeat.LastActiveMillis != 1500 {
		t.Fatalf("heartbeat last active = %d", heartbeat.LastActiveMillis)
	}
	completed, err := c.CompleteLease(ctx, reserved.Lease.ID)
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	if completed.State != model.LeaseReleased {
		t.Fatalf("completed state = %q", completed.State)
	}

	status, err := c.Status(ctx)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if status.Live != 0 || status.Terminal != 1 || len(status.Leases) != 1 {
		t.Fatalf("status = %+v", status)
	}

	conflict := request
	conflict.Pod.ID = "pod-too-big"
	conflict.Pod.Slices = 5
	conflict.RequestID = "client-2"
	if _, err := c.Admit(ctx, conflict); !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusConflict {
		t.Fatalf("oversized admit error = %v, want 409 APIError", err)
	}
	if _, err := c.Complete(ctx, "lease-missing"); !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusNotFound {
		t.Fatalf("missing lease error = %v, want 404 APIError", err)
	}

	reopened, err := lease.OpenStore(journal)
	if err != nil {
		t.Fatal(err)
	}
	leases := reopened.Manager().List()
	if len(leases) != 1 || leases[0].RequestID != "client-1" || leases[0].Caller != "default" || leases[0].State != model.LeaseReleased {
		t.Fatalf("reopened leases = %+v", leases)
	}
}

type staticCards []model.Card

func (s staticCards) Cards(int64) ([]model.Card, error) {
	return append([]model.Card(nil), s...), nil
}

func TestClientReservePodAbortLease(t *testing.T) {
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	handler, err := admission.NewHandler(admission.Config{
		Store: store,
		Gate:  reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		Cards: staticCards{model.Card{
			ID: "card-a", Node: "node-a", SliceCount: 2, MemoryMiB: 2048,
			DeclaredFreeMiB: 2048, MeasuredFreeMiB: 2048, MeasuredUsedMiB: 0,
			MeasuredAtMillis: 1000,
		}},
		Token: "secret",
		Now:   func() int64 { return 1500 },
	})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler.Mux())
	t.Cleanup(server.Close)
	ctx := context.Background()
	c, err := New(server.URL, "secret")
	if err != nil {
		t.Fatal(err)
	}
	pod := model.Pod{ID: "pod-abort", Slices: 1, MemoryMiB: 1024}
	reserved, err := c.ReservePod(ctx, pod, "node-a", "card-a", "client-abort-1")
	if err != nil {
		t.Fatalf("ReservePod: %v", err)
	}
	if reserved.ID == "" || reserved.State != model.LeasePending {
		t.Fatalf("ReservePod lease = %+v", reserved)
	}
	aborted, err := c.AbortLease(ctx, reserved.ID)
	if err != nil {
		t.Fatalf("AbortLease: %v", err)
	}
	if aborted.State != model.LeaseFailed {
		t.Fatalf("aborted state = %q, want failed", aborted.State)
	}
}

func TestClientTransitionRequestIDs(t *testing.T) {
	server, _ := newServer(t)
	ctx := context.Background()
	c, err := New(server.URL, "secret")
	if err != nil {
		t.Fatal(err)
	}
	admitted, err := c.Admit(ctx, admission.AdmitRequest{
		Pod:       protocol.Pod{ID: "pod-client-idem", Slices: 1, MemoryMiB: 1024},
		Card:      testCard(),
		RequestID: "client-create-idem",
	})
	if err != nil {
		t.Fatalf("admit: %v", err)
	}
	first, err := c.CompleteWithRequestID(ctx, admitted.Lease.ID, "client-complete-idem")
	if err != nil {
		t.Fatalf("complete with request id: %v", err)
	}
	if first.Replayed || first.Lease.State != string(model.LeaseReleased) {
		t.Fatalf("complete response = %+v", first)
	}
	second, err := c.CompleteWithRequestID(ctx, admitted.Lease.ID, "client-complete-idem")
	if err != nil {
		t.Fatalf("complete replay: %v", err)
	}
	if !second.Replayed || second.Lease.EndMillis != first.Lease.EndMillis {
		t.Fatalf("complete replay = %+v", second)
	}
	lease, err := c.CompleteLeaseWithRequestID(ctx, admitted.Lease.ID, "client-complete-idem")
	if err != nil || lease.State != model.LeaseReleased {
		t.Fatalf("model complete replay = %+v err=%v", lease, err)
	}
	firstID, err := NewRequestID()
	if err != nil {
		t.Fatal(err)
	}
	secondID, err := NewRequestID()
	if err != nil {
		t.Fatal(err)
	}
	if len(firstID) != 32 || firstID == secondID {
		t.Fatalf("request ids = %q, %q", firstID, secondID)
	}
}

func TestClientReportsOversizedResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, strings.Repeat("x", maxResponseBytes+1))
	}))
	t.Cleanup(server.Close)
	c, err := New(server.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Status(context.Background())
	if !errors.Is(err, ErrResponseTooLarge) {
		t.Fatalf("oversized response error = %v, want ErrResponseTooLarge", err)
	}
}

func TestClientReportsRateLimitedAPIError(t *testing.T) {
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	handler, err := admission.NewHandler(admission.Config{
		Store:             store,
		Gate:              reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		AllowRequestCards: true,
		Token:             "secret",
		RateLimit:         admission.RateLimit{PerSecond: 1, Burst: 1},
		Now:               func() int64 { return 1500 },
	})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler.Mux())
	t.Cleanup(server.Close)
	c, err := New(server.URL, "secret")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Status(context.Background()); err != nil {
		t.Fatalf("first status: %v", err)
	}
	_, err = c.Status(context.Background())
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("second status error = %v, want *APIError", err)
	}
	if apiErr.StatusCode != http.StatusTooManyRequests || apiErr.Code != "rate_limited" || apiErr.Message != "rate limit exceeded" {
		t.Fatalf("rate limited api error = %+v, want 429 rate_limited", apiErr)
	}
}
