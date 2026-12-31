package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	admissionclient "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission/client"
)

func validSelectionResponse(request selectionRequest) admission.LeaseResponse {
	return admission.LeaseResponse{Lease: admission.LeaseView{
		ID: "lease-1", PodID: request.Pod.ID, Node: "node-a", CardID: "card-a",
		DeviceID: "node-a/gpu-0", ClaimID: request.ClaimID, AllocationID: request.AllocationID,
		Source: request.Source, State: "pending", Slices: request.Pod.Slices, MemoryMiB: request.Pod.MemoryMiB,
	}}
}

func TestSelectionHTTPClientPostsAgreedContract(t *testing.T) {
	request := selectionRequest{
		Pod:     selectionPod{ID: "default/gpu-pod", Slices: 1, MemoryMiB: 1024},
		ClaimID: "default/gpu-reconcile-claim", AllocationID: "multicard-dra-alloc",
		RequestID: "multicard-dra-select-1", Source: "multicard-dra",
	}
	var received map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/reserve-selection" {
			t.Errorf("request = %s %s, want POST /reserve-selection", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer owner-token" {
			t.Errorf("Authorization = %q, want owner token", got)
		}
		if got := r.Header.Get("Content-Type"); got != "application/json" {
			t.Errorf("Content-Type = %q", got)
		}
		if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
			t.Errorf("decode request: %v", err)
		}
		_ = json.NewEncoder(w).Encode(validSelectionResponse(request))
	}))
	defer server.Close()
	client, err := newSelectionHTTPClient(server.URL, "owner-token", nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := client.ReserveSelection(context.Background(), request)
	if err != nil {
		t.Fatalf("ReserveSelection: %v", err)
	}
	if response.Lease.ID != "lease-1" || response.Lease.State != "pending" || response.Lease.DeviceID != "node-a/gpu-0" {
		t.Fatalf("response = %+v", response)
	}
	pod, ok := received["pod"].(map[string]any)
	if !ok {
		t.Fatalf("request pod = %#v", received["pod"])
	}
	if pod["id"] != "default/gpu-pod" || pod["slices"] != float64(1) || pod["memory_mib"] != float64(1024) {
		t.Fatalf("request pod = %#v", pod)
	}
	for key, want := range map[string]any{
		"claim_id": "default/gpu-reconcile-claim", "allocation_id": "multicard-dra-alloc",
		"request_id": "multicard-dra-select-1", "source": "multicard-dra",
	} {
		if received[key] != want {
			t.Fatalf("request %s = %#v, want %#v", key, received[key], want)
		}
	}
	if len(received) != 5 {
		t.Fatalf("request keys = %v, want exactly pod, claim_id, allocation_id, request_id, source", received)
	}
}

func TestSelectionHTTPClientValidatesResponse(t *testing.T) {
	request := selectionRequest{
		Pod:     selectionPod{ID: "default/gpu-pod", Slices: 1, MemoryMiB: 1024},
		ClaimID: "default/gpu-reconcile-claim", AllocationID: "multicard-dra-alloc",
		RequestID: "multicard-dra-select-1", Source: "multicard-dra",
	}
	encode := func(t *testing.T, response any) []byte {
		t.Helper()
		data, err := json.Marshal(response)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	cases := []struct {
		name         string
		body         func(t *testing.T) []byte
		wantInvalid  bool
		wantTerminal bool
		wantMessage  string
	}{
		{name: "empty body", body: func(*testing.T) []byte { return nil }, wantInvalid: true},
		{name: "unknown field", body: func(t *testing.T) []byte { return []byte(`{"lease":{},"extra":true}`) }, wantInvalid: true},
		{name: "wrong pod", body: func(t *testing.T) []byte {
			response := validSelectionResponse(request)
			response.Lease.PodID = "default/other"
			return encode(t, response)
		}, wantInvalid: true, wantMessage: "belongs to pod"},
		{name: "wrong claim", body: func(t *testing.T) []byte {
			response := validSelectionResponse(request)
			response.Lease.ClaimID = "default/other-claim"
			return encode(t, response)
		}, wantInvalid: true, wantMessage: "claim"},
		{name: "wrong allocation", body: func(t *testing.T) []byte {
			response := validSelectionResponse(request)
			response.Lease.AllocationID = "other-allocation"
			return encode(t, response)
		}, wantInvalid: true, wantMessage: "allocation"},
		{name: "missing device", body: func(t *testing.T) []byte {
			response := validSelectionResponse(request)
			response.Lease.DeviceID = ""
			return encode(t, response)
		}, wantInvalid: true, wantMessage: "device_id"},
		{name: "missing card", body: func(t *testing.T) []byte {
			response := validSelectionResponse(request)
			response.Lease.CardID = ""
			return encode(t, response)
		}, wantInvalid: true, wantMessage: "node, card_id, or device_id"},
		{name: "wrong node", body: func(t *testing.T) []byte {
			response := validSelectionResponse(request)
			response.Lease.Node = ""
			return encode(t, response)
		}, wantInvalid: true, wantMessage: "node, card_id, or device_id"},
		{name: "wrong slices", body: func(t *testing.T) []byte {
			response := validSelectionResponse(request)
			response.Lease.Slices = 2
			return encode(t, response)
		}, wantInvalid: true, wantMessage: "resources"},
		{name: "wrong memory", body: func(t *testing.T) []byte {
			response := validSelectionResponse(request)
			response.Lease.MemoryMiB = 2048
			return encode(t, response)
		}, wantInvalid: true, wantMessage: "resources"},
		{name: "wrong source", body: func(t *testing.T) []byte {
			response := validSelectionResponse(request)
			response.Lease.Source = "placement"
			return encode(t, response)
		}, wantInvalid: true, wantMessage: "source"},
		{name: "active without identities", body: func(t *testing.T) []byte {
			response := validSelectionResponse(request)
			response.Lease.State = "active"
			return encode(t, response)
		}, wantInvalid: true, wantMessage: "active lease"},
		{name: "released without replay", body: func(t *testing.T) []byte {
			response := validSelectionResponse(request)
			response.Lease.State = "released"
			return encode(t, response)
		}, wantInvalid: true, wantMessage: "terminal state"},
		{name: "released replay", body: func(t *testing.T) []byte {
			response := validSelectionResponse(request)
			response.Lease.State = "released"
			response.Replayed = true
			return encode(t, response)
		}, wantTerminal: true},
		{name: "active replay allowed", body: func(t *testing.T) []byte {
			response := validSelectionResponse(request)
			response.Lease.State = "active"
			response.Lease.PodUID = "pod-uid-1"
			response.Lease.ClaimUID = "claim-uid-1"
			response.Replayed = true
			return encode(t, response)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write(tc.body(t))
			}))
			defer server.Close()
			client, err := newSelectionHTTPClient(server.URL, "", nil)
			if err != nil {
				t.Fatal(err)
			}
			_, err = client.ReserveSelection(context.Background(), request)
			if tc.wantInvalid {
				if !errors.Is(err, admissionclient.ErrInvalidResponse) {
					t.Fatalf("error = %v, want ErrInvalidResponse", err)
				}
				if tc.wantMessage != "" && !strings.Contains(err.Error(), tc.wantMessage) {
					t.Fatalf("error = %v, want substring %q", err, tc.wantMessage)
				}
				return
			}
			if tc.wantTerminal {
				var terminal *admission.TerminalLeaseError
				if !errors.As(err, &terminal) {
					t.Fatalf("error = %v, want TerminalLeaseError", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("ReserveSelection: %v", err)
			}
		})
	}
}

func TestSelectionHTTPClientMapsAPIErrors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":"card_occupied: no free card","code":"card_occupied"}`))
	}))
	defer server.Close()
	client, err := newSelectionHTTPClient(server.URL, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.ReserveSelection(context.Background(), selectionRequest{
		Pod:     selectionPod{ID: "default/pod", Slices: 1, MemoryMiB: 1024},
		ClaimID: "default/claim", AllocationID: "alloc", RequestID: "req", Source: "multicard-dra",
	})
	var apiError *admissionclient.APIError
	if !errors.As(err, &apiError) {
		t.Fatalf("error = %v, want APIError", err)
	}
	if apiError.StatusCode != http.StatusConflict || apiError.Code != "card_occupied" || !admissionclient.IsRejection(err) {
		t.Fatalf("APIError = %+v", apiError)
	}
}

func TestSelectionHTTPClientRejectsInvalidConfiguration(t *testing.T) {
	for _, rawURL := range []string{"", "not-a-url", "ftp://host", "http://user:pass@host", "http://host?query=1"} {
		if _, err := newSelectionHTTPClient(rawURL, "", nil); err == nil {
			t.Fatalf("newSelectionHTTPClient(%q) accepted an invalid URL", rawURL)
		}
	}
}
