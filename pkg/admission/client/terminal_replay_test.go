package client

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestClientCreateTerminalReplayReturnsTypedError(t *testing.T) {
	ctx := context.Background()
	pod := model.Pod{ID: "default/pod-1", Slices: 1, MemoryMiB: 1024}
	createRequest := admission.AdmitRequest{
		Pod: protocolPod(pod), Node: "node-a", CardID: "card-a", RequestID: "req-1",
	}
	for _, state := range []model.LeaseState{model.LeaseReleased, model.LeaseExpired, model.LeaseFailed} {
		view := validLeaseView(string(state))
		c := responseServer(t, http.StatusOK, replayedLeaseJSON(t, view, true))
		_, err := c.Reserve(ctx, createRequest)
		var terminal *admission.TerminalLeaseError
		if !errors.As(err, &terminal) {
			t.Fatalf("Reserve state %s error = %v, want *admission.TerminalLeaseError", state, err)
		}
		if errors.Is(err, ErrInvalidResponse) {
			t.Fatalf("Reserve state %s error also matched ErrInvalidResponse", state)
		}
		if !reflect.DeepEqual(terminal.Lease, view) {
			t.Fatalf("Reserve state %s terminal lease = %+v, want %+v", state, terminal.Lease, view)
		}
	}

	view := validLeaseView(string(model.LeaseExpired))
	c := responseServer(t, http.StatusOK, replayedLeaseJSON(t, view, true))
	_, err := c.Admit(ctx, createRequest)
	var terminal *admission.TerminalLeaseError
	if !errors.As(err, &terminal) || !reflect.DeepEqual(terminal.Lease, view) {
		t.Fatalf("Admit terminal replay error = %v, want TerminalLeaseError with lease %+v", err, view)
	}
	c = responseServer(t, http.StatusOK, replayedLeaseJSON(t, view, true))
	_, err = c.ReservePod(ctx, pod, "node-a", "card-a", "req-1")
	if !errors.As(err, &terminal) || !reflect.DeepEqual(terminal.Lease, view) {
		t.Fatalf("ReservePod terminal replay error = %v, want TerminalLeaseError with lease %+v", err, view)
	}
}

func TestClientCreateNonReplayedTerminalLeaseIsInvalidResponse(t *testing.T) {
	ctx := context.Background()
	pod := model.Pod{ID: "default/pod-1", Slices: 1, MemoryMiB: 1024}
	createRequest := admission.AdmitRequest{
		Pod: protocolPod(pod), Node: "node-a", CardID: "card-a", RequestID: "req-1",
	}
	for _, state := range []model.LeaseState{model.LeaseReleased, model.LeaseExpired, model.LeaseFailed} {
		view := validLeaseView(string(state))
		c := responseServer(t, http.StatusOK, replayedLeaseJSON(t, view, false))
		calls := map[string]func() error{
			"Reserve": func() error {
				_, err := c.Reserve(ctx, createRequest)
				return err
			},
			"Admit": func() error {
				_, err := c.Admit(ctx, createRequest)
				return err
			},
			"ReservePod": func() error {
				_, err := c.ReservePod(ctx, pod, "node-a", "card-a", "req-1")
				return err
			},
		}
		for name, call := range calls {
			err := call()
			var terminal *admission.TerminalLeaseError
			if !errors.Is(err, ErrInvalidResponse) || errors.As(err, &terminal) {
				t.Fatalf("%s state %s error = %v, want ErrInvalidResponse only", name, state, err)
			}
		}
	}

	mismatched := validLeaseView(string(model.LeaseExpired))
	mismatched.PodID = "default/other-pod"
	c := responseServer(t, http.StatusOK, replayedLeaseJSON(t, mismatched, true))
	_, err := c.Reserve(ctx, createRequest)
	var terminal *admission.TerminalLeaseError
	if !errors.Is(err, ErrInvalidResponse) || errors.As(err, &terminal) {
		t.Fatalf("mismatched terminal replay error = %v, want ErrInvalidResponse only", err)
	}
}

func TestClientCompactReplayReturnsCodeAndLeaseID(t *testing.T) {
	ctx := context.Background()
	createRequest := admission.AdmitRequest{
		Pod:  protocolPod(model.Pod{ID: "default/pod-1", Slices: 1, MemoryMiB: 1024}),
		Node: "node-a", CardID: "card-a", RequestID: "req-1",
	}
	c := responseServer(t, http.StatusConflict, `{"error":"lease: request_id refers to a compacted lease: request_id \"req-1\" belongs to lease \"lease-7\"","code":"request_compacted","lease_id":"lease-7"}`)
	_, err := c.Reserve(ctx, createRequest)
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("Reserve compacted replay error = %v, want *APIError", err)
	}
	if apiErr.StatusCode != http.StatusConflict || !apiErr.IsRequestCompacted() ||
		apiErr.Code != admission.ErrorCodeRequestCompacted || apiErr.LeaseID != "lease-7" {
		t.Fatalf("Reserve compacted replay APIError = %+v, want request_compacted lease-7", apiErr)
	}
	if !IsRequestCompacted(err) || !strings.Contains(apiErr.Message, "compacted lease") {
		t.Fatalf("Reserve compacted replay classification = %v message %q", IsRequestCompacted(err), apiErr.Message)
	}

	legacy := responseServer(t, http.StatusConflict, `{"error":"lease: request_id refers to a compacted lease"}`)
	_, err = legacy.Reserve(ctx, createRequest)
	var legacyErr *APIError
	if !errors.As(err, &legacyErr) {
		t.Fatalf("legacy compacted replay error = %v, want *APIError", err)
	}
	if legacyErr.IsRequestCompacted() || IsRequestCompacted(err) || legacyErr.LeaseID != "" || legacyErr.Code != "" {
		t.Fatalf("legacy compacted replay APIError = %+v, want empty code and lease id", legacyErr)
	}
	var nilErr *APIError
	if nilErr.IsRequestCompacted() || IsRequestCompacted(nil) {
		t.Fatal("nil compacted classification must be false")
	}
}

func replayedLeaseJSON(t *testing.T, view admission.LeaseView, replayed bool) string {
	t.Helper()
	response := admission.LeaseResponse{Lease: view, Replayed: replayed}
	data, err := json.Marshal(response)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
