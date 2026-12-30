package client

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func validLeaseView(state string) admission.LeaseView {
	return admission.LeaseView{
		ID: "lease-1", PodID: "default/pod-1", Node: "node-a", CardID: "card-a",
		State: state, StartMillis: 1000, EndMillis: 1500, LastActiveMillis: 1200,
		MemoryMiB: 1024, Slices: 1, RequestID: "req-1",
	}
}

func leaseJSON(t *testing.T, view admission.LeaseView) string {
	t.Helper()
	data, err := json.Marshal(admission.LeaseResponse{Lease: view})
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func responseServer(t *testing.T, status int, body string) *Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(server.Close)
	c, err := New(server.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestClientPreservesActivationMillis(t *testing.T) {
	view := validLeaseView(string(model.LeaseActive))
	view.ActivationMillis = 1100
	c := responseServer(t, http.StatusOK, leaseJSON(t, view))
	lease, err := c.ActivateLeaseWithRequestID(context.Background(), "lease-1", "req-1")
	if err != nil {
		t.Fatalf("ActivateLeaseWithRequestID: %v", err)
	}
	if lease.ActivationMillis != 1100 {
		t.Fatalf("activation = %d, want 1100", lease.ActivationMillis)
	}
}

func TestClientRejectsInvalidLeaseResponses(t *testing.T) {
	valid := validLeaseView(string(model.LeasePending))
	active := valid
	active.State = string(model.LeaseActive)
	ctx := context.Background()
	pod := model.Pod{ID: "default/pod-1", Slices: 1, MemoryMiB: 1024}

	mutations := map[string]func(*admission.LeaseView){
		"empty id":                func(v *admission.LeaseView) { v.ID = "" },
		"missing pod":             func(v *admission.LeaseView) { v.PodID = "" },
		"missing node":            func(v *admission.LeaseView) { v.Node = "" },
		"missing card":            func(v *admission.LeaseView) { v.CardID = "" },
		"invalid state":           func(v *admission.LeaseView) { v.State = "weird" },
		"released state":          func(v *admission.LeaseView) { v.State = string(model.LeaseReleased) },
		"negative start":          func(v *admission.LeaseView) { v.StartMillis = -1 },
		"negative activation":     func(v *admission.LeaseView) { v.ActivationMillis = -1 },
		"activation before start": func(v *admission.LeaseView) { v.ActivationMillis = 999 },
		"activation after end":    func(v *admission.LeaseView) { v.ActivationMillis = 2000 },
		"negative end":            func(v *admission.LeaseView) { v.EndMillis = -1 },
		"negative active":         func(v *admission.LeaseView) { v.LastActiveMillis = -1 },
		"negative pod bound":      func(v *admission.LeaseView) { v.PodBoundMillis = -1 },
		"pod bound without uid":   func(v *admission.LeaseView) { v.PodBoundMillis = 1100 },
		"pod bound before start":  func(v *admission.LeaseView) { v.PodUID = "pod-uid-1"; v.PodBoundMillis = 999 },
		"pod bound after end":     func(v *admission.LeaseView) { v.PodUID = "pod-uid-1"; v.PodBoundMillis = 1600 },
		"end before start":        func(v *admission.LeaseView) { v.EndMillis = 500 },
		"negative memory":         func(v *admission.LeaseView) { v.MemoryMiB = -1 },
		"negative slices":         func(v *admission.LeaseView) { v.Slices = -1 },
		"wrong pod":               func(v *admission.LeaseView) { v.PodID = "default/other" },
		"wrong node":              func(v *admission.LeaseView) { v.Node = "node-b" },
		"wrong card":              func(v *admission.LeaseView) { v.CardID = "card-b" },
		"wrong slices":            func(v *admission.LeaseView) { v.Slices = 2 },
		"wrong memory":            func(v *admission.LeaseView) { v.MemoryMiB = 2048 },
	}
	for name, mutate := range mutations {
		t.Run(name, func(t *testing.T) {
			view := valid
			mutate(&view)
			c := responseServer(t, http.StatusOK, leaseJSON(t, view))
			lease, err := c.ReservePod(ctx, pod, "node-a", "card-a", "req-1")
			if err == nil {
				t.Fatalf("ReservePod accepted %s response: %+v", name, lease)
			}
			if !errors.Is(err, ErrInvalidResponse) {
				t.Fatalf("ReservePod error = %v, want ErrInvalidResponse", err)
			}
			if lease.ID != "" || lease.State != "" {
				t.Fatalf("ReservePod returned partial lease %+v on error", lease)
			}
		})
	}
	for name, body := range map[string]string{
		"empty object":       `{}`,
		"missing lease":      `{"replayed":true}`,
		"null lease":         `{"lease":null}`,
		"empty lease object": `{"lease":{}}`,
		"unknown field":      `{"lease":{"id":"lease-1","extra":1}}`,
	} {
		t.Run(name, func(t *testing.T) {
			c := responseServer(t, http.StatusOK, body)
			if _, err := c.ReservePod(ctx, pod, "node-a", "card-a", "req-1"); err == nil || !errors.Is(err, ErrInvalidResponse) {
				t.Fatalf("ReservePod error = %v, want ErrInvalidResponse for %s", err, name)
			}
			if _, err := c.Reserve(ctx, admission.AdmitRequest{
				Pod: protocolPod(pod), Node: "node-a", CardID: "card-a", RequestID: "req-1",
			}); err == nil || !errors.Is(err, ErrInvalidResponse) {
				t.Fatalf("Reserve error = %v, want ErrInvalidResponse for %s", err, name)
			}
		})
	}

	// Active is acceptable for a Reserve replay of a lease that was already
	// activated; pending stays acceptable for a fresh reservation.
	for _, state := range []model.LeaseState{model.LeasePending, model.LeaseActive} {
		view := valid
		view.State = string(state)
		c := responseServer(t, http.StatusOK, leaseJSON(t, view))
		got, err := c.ReservePod(ctx, pod, "node-a", "card-a", "req-1")
		if err != nil || got.State != state || got.ID != "lease-1" {
			t.Fatalf("ReservePod state %s = %+v, err=%v", state, got, err)
		}
	}
	// Admit only accepts an active lease.
	pendingClient := responseServer(t, http.StatusOK, leaseJSON(t, valid))
	if _, err := pendingClient.Admit(ctx, admission.AdmitRequest{
		Pod: protocolPod(pod), Node: "node-a", CardID: "card-a", RequestID: "req-1",
	}); err == nil || !errors.Is(err, ErrInvalidResponse) {
		t.Fatalf("Admit pending error = %v, want ErrInvalidResponse", err)
	}
	_ = active
}

func TestClientRejectsTransitionStateAndIdentityViolations(t *testing.T) {
	ctx := context.Background()
	base := validLeaseView(string(model.LeaseActive))
	cases := []struct {
		name string
		call func(*Client) (model.Lease, error)
		view admission.LeaseView
	}{
		{
			name: "activate wrong id",
			call: func(c *Client) (model.Lease, error) { return c.ActivateLease(ctx, "lease-1") },
			view: func() admission.LeaseView { v := base; v.ID = "lease-other"; return v }(),
		},
		{
			name: "activate pending",
			call: func(c *Client) (model.Lease, error) { return c.ActivateLease(ctx, "lease-1") },
			view: func() admission.LeaseView { v := base; v.State = string(model.LeasePending); return v }(),
		},
		{
			name: "activate empty",
			call: func(c *Client) (model.Lease, error) { return c.ActivateLease(ctx, "lease-1") },
			view: admission.LeaseView{},
		},
		{
			name: "complete not released",
			call: func(c *Client) (model.Lease, error) { return c.CompleteLease(ctx, "lease-1") },
			view: base,
		},
		{
			name: "abort not failed",
			call: func(c *Client) (model.Lease, error) { return c.AbortLease(ctx, "lease-1") },
			view: base,
		},
		{
			name: "heartbeat terminal",
			call: func(c *Client) (model.Lease, error) { return c.HeartbeatLease(ctx, "lease-1") },
			view: func() admission.LeaseView { v := base; v.State = string(model.LeaseFailed); return v }(),
		},
		{
			name: "unreserve wrong id",
			call: func(c *Client) (model.Lease, error) { return c.UnreserveLease(ctx, "lease-1") },
			view: func() admission.LeaseView {
				v := base
				v.ID = "lease-other"
				v.State = string(model.LeaseFailed)
				return v
			}(),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := responseServer(t, http.StatusOK, leaseJSON(t, tc.view))
			lease, err := tc.call(c)
			if err == nil || !errors.Is(err, ErrInvalidResponse) {
				t.Fatalf("error = %v, want ErrInvalidResponse", err)
			}
			if lease.ID != "" {
				t.Fatalf("returned lease on error: %+v", lease)
			}
		})
	}

	// Expected states succeed when identities match.
	released := base
	released.State = string(model.LeaseReleased)
	c := responseServer(t, http.StatusOK, leaseJSON(t, released))
	if got, err := c.CompleteLease(ctx, "lease-1"); err != nil || got.State != model.LeaseReleased {
		t.Fatalf("CompleteLease valid = %+v, err=%v", got, err)
	}
	failed := base
	failed.State = string(model.LeaseFailed)
	c = responseServer(t, http.StatusOK, leaseJSON(t, failed))
	if got, err := c.AbortLease(ctx, "lease-1"); err != nil || got.State != model.LeaseFailed {
		t.Fatalf("AbortLease valid = %+v, err=%v", got, err)
	}
	if got, err := c.UnreserveLease(ctx, "lease-1"); err != nil || got.State != model.LeaseFailed {
		t.Fatalf("UnreserveLease valid = %+v, err=%v", got, err)
	}
}

func TestAPIErrorRejectionClassification(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"capacity 409", &APIError{StatusCode: http.StatusConflict, Message: "feasibility: slices"}, true},
		{"ownership 409", &APIError{StatusCode: http.StatusConflict, Code: admission.ErrorCodeCardOwnership}, true},
		{"form 400", &APIError{StatusCode: http.StatusBadRequest, Message: "unknown form"}, true},
		{"card missing 404", &APIError{StatusCode: http.StatusNotFound, Message: "card not found"}, true},
		{"unauthorized 401", &APIError{StatusCode: http.StatusUnauthorized}, false},
		{"forbidden 403", &APIError{StatusCode: http.StatusForbidden}, false},
		{"rate limited 429", &APIError{StatusCode: http.StatusTooManyRequests, Code: admission.ErrorCodeRateLimited}, false},
		{"server 500", &APIError{StatusCode: http.StatusInternalServerError}, false},
		{"commit uncertain", &APIError{StatusCode: http.StatusInternalServerError, Code: admission.ErrorCodeCommitUncertain}, false},
		{"unavailable 503", &APIError{StatusCode: http.StatusServiceUnavailable, Code: "outcome_unknown"}, false},
		{"transport", errors.New("connection refused"), false},
		{"invalid response", ErrInvalidResponse, false},
		{"nil", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsRejection(tc.err); got != tc.want {
				t.Fatalf("IsRejection(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
	var nilErr *APIError
	if nilErr.IsRejection() || IsCommitUncertain(nil) {
		t.Fatal("nil APIError classification must be false")
	}
	apiErr := &APIError{StatusCode: http.StatusInternalServerError, Code: admission.ErrorCodeCommitUncertain}
	if IsRejection(apiErr) || !IsCommitUncertain(apiErr) {
		t.Fatalf("commit_uncertain classification: rejection=%v uncertain=%v", IsRejection(apiErr), IsCommitUncertain(apiErr))
	}
}
