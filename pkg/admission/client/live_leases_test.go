package client

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestClientLiveLeasesDecodeFilterAndConversion(t *testing.T) {
	server, _ := newServer(t)
	ctx := context.Background()
	c, err := New(server.URL, "secret")
	if err != nil {
		t.Fatal(err)
	}
	cardA := testCard()
	cardB := testCard()
	cardB.ID = "card-b"
	cardB.Node = "node-b"
	active, err := c.Admit(ctx, admission.AdmitRequest{
		Pod:       protocol.Pod{ID: "pod-live-active", Slices: 1, MemoryMiB: 1024, Tenant: "team-a"},
		Card:      cardA,
		RequestID: "live-req-active",
	})
	if err != nil {
		t.Fatalf("admit active: %v", err)
	}
	pending, err := c.Reserve(ctx, admission.AdmitRequest{
		Pod:       protocol.Pod{ID: "pod-live-pending", Slices: 2, MemoryMiB: 1024, Tenant: "team-b"},
		Card:      cardB,
		RequestID: "live-req-pending",
	})
	if err != nil {
		t.Fatalf("reserve pending: %v", err)
	}
	terminal, err := c.Admit(ctx, admission.AdmitRequest{
		Pod:  protocol.Pod{ID: "pod-live-done", Slices: 1, MemoryMiB: 1024},
		Card: cardA,
	})
	if err != nil {
		t.Fatalf("admit terminal: %v", err)
	}
	if _, err := c.CompleteLease(ctx, terminal.Lease.ID); err != nil {
		t.Fatalf("complete terminal: %v", err)
	}

	leases, err := c.LiveLeases(ctx, "")
	if err != nil {
		t.Fatalf("LiveLeases all: %v", err)
	}
	if len(leases) != 2 || leases[0].ID != active.Lease.ID || leases[1].ID != pending.Lease.ID {
		t.Fatalf("LiveLeases all = %+v, want active then pending", leases)
	}
	first := leases[0]
	if first.Placement != (model.Placement{Node: "node-a", CardID: "card-a"}) ||
		first.State != model.LeaseActive || first.StartMillis != 1500 ||
		first.Slices != 1 || first.MemoryMiB != 1024 {
		t.Fatalf("active converted lease = %+v", first)
	}
	if first.PodID != "pod-live-active" || first.Tenant != "" || first.Caller != "" || first.RequestID != "" ||
		first.EndMillis != 0 || first.LastActiveMillis != 0 || first.Sensitive {
		t.Fatalf("active lease fields = %+v", first)
	}
	if leases[1].Placement != (model.Placement{Node: "node-b", CardID: "card-b"}) ||
		leases[1].State != model.LeasePending || leases[1].Slices != 2 {
		t.Fatalf("pending converted lease = %+v", leases[1])
	}

	filtered, err := c.LiveLeases(ctx, "node-b")
	if err != nil {
		t.Fatalf("LiveLeases node-b: %v", err)
	}
	if len(filtered) != 1 || filtered[0].ID != pending.Lease.ID || filtered[0].Placement.Node != "node-b" {
		t.Fatalf("LiveLeases node-b = %+v", filtered)
	}
	empty, err := c.LiveLeases(ctx, "node-missing")
	if err != nil {
		t.Fatalf("LiveLeases missing node: %v", err)
	}
	if empty == nil || len(empty) != 0 {
		t.Fatalf("LiveLeases missing node = %#v, want non-nil empty", empty)
	}
}

func TestClientLiveLeasesDecodesPodUID(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/live-leases" {
			t.Errorf("path = %q, want /live-leases", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"leases":[{"id":"l-b","pod_id":"pod-b","node":"node-b","card_id":"card-b","pod_uid":"pod-uid-b","pod_bound_millis":100,"claim_uid":"claim-uid-b","state":"active","start_millis":100,"activation_millis":100,"slices":1,"memory_mib":1024},{"id":"l-a","pod_id":"pod-a","node":"node-a","card_id":"card-a","state":"pending","start_millis":50,"slices":2,"memory_mib":2048}]}`)
	}))
	t.Cleanup(server.Close)
	c, err := New(server.URL, "token")
	if err != nil {
		t.Fatal(err)
	}
	leases, err := c.LiveLeases(context.Background(), "")
	if err != nil {
		t.Fatalf("LiveLeases: %v", err)
	}
	if len(leases) != 2 ||
		leases[0].PodID != "pod-b" || leases[0].PodUID != "pod-uid-b" ||
		leases[0].PodBoundMillis != 100 || leases[0].ClaimUID != "claim-uid-b" ||
		leases[1].PodID != "pod-a" || leases[1].PodUID != "" {
		t.Fatalf("leases = %+v, want live identity fields preserved", leases)
	}
}

func TestClientLiveLeasesQueryEscaping(t *testing.T) {
	var gotPath, gotNode string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotNode = r.URL.Query().Get("node")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"leases":[]}`)
	}))
	t.Cleanup(server.Close)
	c, err := New(server.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	node := "node a&b/c"
	leases, err := c.LiveLeases(context.Background(), node)
	if err != nil {
		t.Fatalf("LiveLeases: %v", err)
	}
	if len(leases) != 0 {
		t.Fatalf("leases = %+v, want empty", leases)
	}
	if gotPath != "/live-leases" || gotNode != node {
		t.Fatalf("request path/node = %q %q, want /live-leases %q", gotPath, gotNode, node)
	}
}

func TestClientLiveLeasesRejectsInvalidResponsesAndOversize(t *testing.T) {
	for name, body := range map[string]string{
		"empty":                     "",
		"invalid json":              "{",
		"missing leases":            `{}`,
		"null leases":               `{"leases":null}`,
		"unknown top field":         `{"leases":[],"extra":1}`,
		"unknown lease field":       `{"leases":[{"id":"l","node":"n","card_id":"c","state":"pending","start_millis":1,"slices":1,"memory_mib":1,"tenant":"t"}]}`,
		"trailing value":            `{"leases":[]}{}`,
		"terminal state":            `{"leases":[{"id":"l","node":"n","card_id":"c","state":"released","start_millis":1,"slices":1,"memory_mib":1}]}`,
		"unknown state":             `{"leases":[{"id":"l","node":"n","card_id":"c","state":"weird","start_millis":1,"slices":1,"memory_mib":1}]}`,
		"missing identity":          `{"leases":[{"id":"","node":"n","card_id":"c","state":"pending","start_millis":1,"slices":1,"memory_mib":1}]}`,
		"missing card":              `{"leases":[{"id":"l","node":"n","card_id":"","state":"pending","start_millis":1,"slices":1,"memory_mib":1}]}`,
		"negative slices":           `{"leases":[{"id":"l","node":"n","card_id":"c","state":"pending","start_millis":1,"slices":-1,"memory_mib":1}]}`,
		"negative start":            `{"leases":[{"id":"l","node":"n","card_id":"c","state":"pending","start_millis":-1,"slices":1,"memory_mib":1}]}`,
		"duplicate id":              `{"leases":[{"id":"l","node":"n","card_id":"c","state":"pending","start_millis":1,"slices":1,"memory_mib":1},{"id":"l","node":"n","card_id":"c","state":"active","start_millis":2,"slices":1,"memory_mib":1}]}`,
		"invalid json in leases":    `{"leases":[{"id":1}]}`,
		"non-object leases value":   `{"leases":{}}`,
		"invalid pod uid":           `{"leases":[{"id":"l","node":"n","card_id":"c","pod_uid":"bad uid","state":"pending","start_millis":1,"slices":1,"memory_mib":1}]}`,
		"invalid pod id":            `{"leases":[{"id":"l","pod_id":"bad id","node":"n","card_id":"c","state":"pending","start_millis":1,"slices":1,"memory_mib":1}]}`,
		"invalid claim uid":         `{"leases":[{"id":"l","node":"n","card_id":"c","claim_uid":"bad uid","state":"pending","start_millis":1,"slices":1,"memory_mib":1}]}`,
		"negative pod bound time":   `{"leases":[{"id":"l","node":"n","card_id":"c","pod_uid":"u","pod_bound_millis":-1,"state":"pending","start_millis":1,"slices":1,"memory_mib":1}]}`,
		"pod bound without pod uid": `{"leases":[{"id":"l","node":"n","card_id":"c","pod_bound_millis":2,"state":"pending","start_millis":1,"slices":1,"memory_mib":1}]}`,
		"pod bound before start":    `{"leases":[{"id":"l","node":"n","card_id":"c","pod_uid":"u","pod_bound_millis":1,"state":"pending","start_millis":2,"slices":1,"memory_mib":1}]}`,
		"unknown nested extra data": `{"leases":[{"id":"l","node":"n","card_id":"c","state":"pending","start_millis":1,"slices":1,"memory_mib":1,"extra":true}]}`,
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
			leases, err := c.LiveLeases(context.Background(), "")
			if err == nil {
				t.Fatalf("LiveLeases accepted %s response: %+v", name, leases)
			}
		})
	}

	oversized := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, strings.Repeat("x", maxResponseBytes+1))
	}))
	t.Cleanup(oversized.Close)
	c, err := New(oversized.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.LiveLeases(context.Background(), ""); !errors.Is(err, ErrResponseTooLarge) {
		t.Fatalf("oversized live-leases error = %v, want ErrResponseTooLarge", err)
	}

	forbidden := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"error":"caller is not allowed to read all live leases"}`)
	}))
	t.Cleanup(forbidden.Close)
	scoped, err := New(forbidden.URL, "tenant-token")
	if err != nil {
		t.Fatal(err)
	}
	_, err = scoped.LiveLeases(context.Background(), "")
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusForbidden {
		t.Fatalf("tenant-scoped live-leases error = %v, want 403 APIError", err)
	}
}
